package cli

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// commandRollback is the command that returns servers to a release that
// succeeded on them earlier.
const commandRollback = "rollback"

func rollbackCommand() command {
	return command{
		name:     commandRollback,
		group:    groupEveryday,
		purpose:  "Return to an earlier release",
		synopsis: "starshift rollback [<release>] [--servers <selection>] [--services <selection>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Brings the targeted servers of the selected environment back to a\n" +
			"release that succeeded on them earlier, from the release records on the\n" +
			"servers: it builds nothing and takes no definition of a service from\n" +
			"the configuration. Without <release> the target is the previous release\n" +
			"of the targeted servers, which must be one release; otherwise the\n" +
			"command lists the previous release of every server and asks for an\n" +
			"identifier. The target is resolved once, and the plan, the question and\n" +
			"every proposal to run the rollback again name its identifier.\n" +
			"\n" +
			"The command reaches and checks every targeted server, reads its\n" +
			"records, looks up the images that they name and prints the plan: one\n" +
			"action for each application service of the release on each server, and\n" +
			"the checks that precede every change. It always asks before it takes\n" +
			"the lock, which --yes answers; without --yes and without a terminal it\n" +
			"changes nothing. Under the lock it computes the plan again, which must\n" +
			"hold nothing that was not shown, pulls an image that a server does not\n" +
			"hold, resolves the secrets that the recorded definitions name, and\n" +
			"replaces the services as a deployment does, in the same batches. Each\n" +
			"server that it changes gets a record of the kind rollback with the\n" +
			"identifier of the restored release. A server on which everything\n" +
			"matches and whose current release is the restored one is unchanged.\n" +
			"Running the command again after an interruption completes the rollback.\n" +
			"\n" +
			"A rollback restores the image and the stored definition of each\n" +
			"application service. It restores no data, no database schema and no\n" +
			"stateful service: an existing one is left as it is, and one that has\n" +
			"a record and no container is created again from that record, unless\n" +
			"--services limits the rollback.\n" +
			"\n" +
			"The values of secrets are those that their sources\n" +
			"return at the time of the rollback: a credential that was revoked at\n" +
			"its source is not brought back. A secret that a record names is\n" +
			"delivered only where the configuration gives it to the same service on\n" +
			"the same server.\n" +
			"\n" +
			"This version restores application services without a route. A release\n" +
			"whose record holds a part which this version does not hold yet, and the\n" +
			"removal of a service that the record does not hold, are refused before a\n" +
			"server is changed, and the error names the part. The entries of the\n" +
			"hook points run as in a deployment, without those of pre-switch.",
		options: []option{
			{name: optionDryRun, kind: kindSwitch, def: "off", meaning: "Print the checks and the plan, change nothing"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
			{name: optionSkipCapacityCheck, kind: kindSwitch, def: "off", meaning: "Turn the refusals of the capacity check into warnings"},
			{name: optionAllowIPv6Hazard, kind: kindSwitch, def: "off", meaning: "Lower the finding about the IPv6 default route from blocking to warning"},
		},
		globalDefaults: map[string]string{optionServers: "all servers", optionServices: "every application service that the record of the release holds"},
		maxArguments:   1,
		examples: []string{
			"starshift rollback",
			"starshift rollback 20261229-143015-3f9a1c2b --yes",
			"starshift rollback 20261229-143015-3f9a1c2b --servers web3,web4 --yes",
			"starshift rollback 20261229-143015-3f9a1c2b --services web --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every targeted server serves the restored release, or nothing needed to change"},
			{class: exit.Failed, when: "A step failed, and what is being served is what was served before"},
			{class: exit.Usage, when: "The command line or a selection is not valid, or the release identifier has not its form"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: the previous releases of the targeted servers are not one release, a check failed on a server, a held lock, a freeze, a missing confirmation, a server that cannot be reached, an image that cannot be pulled, a secret that cannot be resolved or that the configuration does not give to the service, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "Targeted servers were left on different releases, a service is left without a container, or a server or its lock was lost after the first change there"},
			{class: exit.LiveWithFailures, when: "Every targeted server serves the restored release, and a later step failed, such as writing the result"},
		}, signalClasses("the rollback before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runRollback,
	}
}

// rollbackOptions is what the command line asks of the command rollback.
type rollbackOptions struct {
	// release is the release identifier that the command line names, or
	// empty for the previous release of the targeted servers.
	release string
	// allowRouteHazard is the option --allow-ipv6-route-hazard (NET-036).
	allowRouteHazard bool
	// unbuilt names the options of the command line that select a part
	// which this version does not hold yet.
	unbuilt []string
}

// readRollbackOptions reads the argument and the options of the command
// and reports the usage errors that need no configuration
// (docs/spec/04-deployment-and-releases.md, REL-038).
func readRollbackOptions(a *app, cmd *cobra.Command) (rollbackOptions, error) {
	var o rollbackOptions
	if len(a.line.arguments) > 0 {
		o.release = a.line.arguments[0]
		if !state.ValidRelease(o.release) {
			return o, invalidValue(a.line.command, quote(o.release)+" is not a release identifier",
				"a release identifier has the form YYYYMMDD-HHMMSS-<8 hexadecimal characters>, such as 20261229-143015-3f9a1c2b; identifiers are not abbreviated")
		}
	}
	for name, part := range map[string]string{
		optionDryRun:            "the dry run of a rollback, which reads the servers",
		optionSkipCapacityCheck: "the capacity check",
	} {
		if set, err := cmd.Flags().GetBool(name); err == nil && set {
			o.unbuilt = append(o.unbuilt, "--"+name+": "+part)
		}
	}
	if set, err := cmd.Flags().GetBool(optionAllowIPv6Hazard); err == nil {
		o.allowRouteHazard = set
	}
	if len(a.line.given[optionSkipHook]) > 0 {
		o.unbuilt = append(o.unbuilt, "--"+optionSkipHook+": hook entries")
	}
	slices.Sort(o.unbuilt)
	return o, nil
}

// rollbackNotBuilt returns the refusal of a rollback that needs a part
// which this version does not hold yet. No server was contacted.
func rollbackNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RollbackNotBuilt,
		Message:  "the rollback needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line, or use a later version of starshift, then run the rollback again"}},
	}
}

func runRollback(a *app, cmd *cobra.Command) error {
	options, err := readRollbackOptions(a, cmd)
	if err != nil {
		return err
	}
	if len(options.unbuilt) > 0 {
		return rollbackNotBuilt(options.unbuilt)
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		services, err := rollbackServices(a, r)
		if err != nil {
			return err
		}
		// A rollback targets every server of the environment, or those that
		// --servers selects: what it restores on each comes from the
		// records of that server, and not from the placement that the
		// configuration states today (REL-038, REL-040).
		return a.operate(ctx, r, operating{
			command:   commandRollback,
			hooks:     true,
			variables: hook.Variables{Services: services},
			run: func(ctx context.Context, s *session) finished {
				return a.operated(s, operations.Rollback(ctx, operations.RollbackRequest{
					Operation: s.operation,
					Plan: planner.RollbackRequest{
						Effective:        r.effective,
						Inventory:        r.inventory,
						Servers:          r.servers,
						Release:          options.release,
						Services:         services,
						LimitedToServers: len(a.line.given[optionServers]) > 0,
						Operator:         a.operatorOf(),
						ToolVersion:      a.inv.Build.Version,
					},
					LockWait:    a.lockWait(),
					Yes:         len(a.line.given[optionYes]) > 0,
					Answers:     a.inv.Stdin,
					Servers:     s.reached,
					Events:      s.presentation,
					Credentials: credentialsOf(r.effective, s.resolver),
					Secrets:     resolved{resolver: s.resolver, messages: a.messages},
					Engines:     s.engines,
					Redact:      redactor(s.known),
					Hooks:       s.hooks,

					AllowRouteHazard: options.allowRouteHazard,
				}))
			},
		})
	})
}

// rollbackServices returns the names of the services that --services
// selects for a rollback, each written in full, or none without the
// option: a rollback then restores every application service that the
// record of the release holds. A name that the configuration does not
// declare, or declares as disabled, is accepted here: the plan refuses it
// with a usage error unless a record of the release on a targeted server
// holds it (REL-038, docs/spec/15-cli-and-output.md, CLI-007). No server
// is contacted.
func rollbackServices(a *app, r *remote) ([]string, error) {
	values := a.line.given[optionServices]
	if len(values) == 0 {
		return nil, nil
	}
	recorded, err := r.inventory.RecordedServices(values)
	if err != nil {
		return nil, err
	}
	selection, err := r.inventory.SelectServices(values, recorded)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, service := range selection.Services {
		if service.Stateful {
			return nil, invalidValue(a.line.command, fmt.Sprintf("--%s names the stateful service %s", optionServices, service.Name),
				"a rollback restores application services; a stateful service is left as it is, and starshift service update "+service.Name+" --previous returns one to its previous definition")
		}
		names = append(names, service.Name)
	}
	names = append(names, selection.Disabled...)
	names = append(names, selection.Undeclared...)
	return names, nil
}
