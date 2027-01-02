package cli

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// commandRemove is the command that removes what was deployed.
const commandRemove = "remove"

// optionStateful is the option of the command remove that names the
// stateful services to remove as well
// (docs/spec/14-operations.md, OPR-030).
const optionStateful = "stateful"

func removeCommand() command {
	return command{
		name:     commandRemove,
		group:    groupDiagnosis,
		purpose:  "Remove what was deployed",
		synopsis: "starshift remove [--servers <selection>] [--services <selection>] [--stateful <names>] [--dry-run] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Removes what starshift deployed for the project and the selected\n" +
			"environment from the targeted servers. The command changes servers and\n" +
			"asks for a confirmation, which --yes gives.\n" +
			"\n" +
			"With --services it acts in the service scope: for each named service it\n" +
			"removes the current container, also the kept container of a service\n" +
			"that is stopped on purpose, the leftovers, the task containers and the\n" +
			"record of the service. Networks, images, release records and all other\n" +
			"services stay. A name can be that of a service which the configuration\n" +
			"no longer declares, or has disabled, and which a record on a targeted\n" +
			"server names; the plan marks it. The word all and a pattern select the\n" +
			"enabled application services of the configuration. A stateful service is\n" +
			"removed only when its name is given in full.\n" +
			"\n" +
			"Without --services it acts on the project and environment as a whole:\n" +
			"it removes every container of every application service and every task\n" +
			"container. Where no stateful service remains on a server, it also\n" +
			"removes the networks of the project and environment, the images that\n" +
			"only its release records name, and its release records, its gates of\n" +
			"hook entries and its kept log tails in the state directory, the release\n" +
			"records last. A stateful service stays with its container, its record\n" +
			"and the rest of the project and environment, and the result says so,\n" +
			"unless --stateful names it: it is then removed with its container and\n" +
			"its record. Its volumes stay in every case.\n" +
			"\n" +
			"The command reaches and checks every targeted server, observes what\n" +
			"each holds, and prints the impact plan: per server what is removed, what\n" +
			"is kept and why, and which services stop. With --dry-run it ends there.\n" +
			"After the confirmation it takes the lock on every targeted server, or\n" +
			"on none, and computes the plan again: a plan that deletes an object\n" +
			"which was not shown ends the command with nothing changed. It then\n" +
			"processes the servers one after another. A running container gets its\n" +
			"stop signal and the stop timeout of its service, and a container that\n" +
			"the command has stopped never starts again. When a step fails, the\n" +
			"command stops and does not start the next server; the same command\n" +
			"again observes what is left and completes the removal.\n" +
			"\n" +
			"The command never deletes a volume, a bind-mounted directory, the audit\n" +
			"log of a server, an image in a registry, or anything of another project\n" +
			"or environment. An object is deleted by the identifier that the server\n" +
			"reported. A container, a network or a volume that has a name of the\n" +
			"project and environment without its labels is listed as not managed by\n" +
			"starshift and stays. An image that a container of any project uses\n" +
			"stays, and no image is deleted on a server without the containerd image\n" +
			"store. The directory of the state of the project and environment is\n" +
			"deleted last, with the files of its lock; the two empty lock files\n" +
			"stay, and no command deletes them.\n" +
			"\n" +
			"This version removes services without a route. A service whose record\n" +
			"names routes, --skip-hook and a configuration with on-failure or\n" +
			"finally entries are refused before a server is changed, and the error\n" +
			"names the part.",
		options: []option{
			{name: optionStateful, kind: kindList, value: "names", def: "none", meaning: "Also remove those stateful services; not with --services; may be repeated"},
			{name: optionDryRun, kind: kindSwitch, def: "off", meaning: "Print the impact plan and change nothing"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment", optionServices: "none: the project and environment as a whole"},
		examples: []string{
			"starshift remove --dry-run",
			"starshift remove --services worker --yes",
			"starshift remove --stateful db --dry-run",
			"starshift remove --servers web3 --environment staging --yes",
			"starshift remove --dry-run --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Everything in scope was removed, or there was nothing to remove; the plan of a dry run was printed"},
			{class: exit.Failed, when: "A step failed before anything was changed on any server, or the plan of a dry run could not be written"},
			{class: exit.Usage, when: "The command line or a selection is not valid, or a name is known neither to the configuration nor to a record of a targeted server"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached or fails a check, a plan that grew after the confirmation, a hook entry with an unknown outcome, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "The removal was completed in part: a step failed, or a server or its lock was lost, after the first change"},
			{class: exit.LiveWithFailures, when: "The removal is complete on every targeted server, and a later step failed, such as an audit entry or writing the result"},
		}, signalClasses("the removal before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaRemove,
			Description: "The result of the command remove: the lifecycle phases, one entry for each targeted server with its outcome and with the objects that were deleted and those of the plan that remain, and the impact plan with the objects that are removed, the objects that are kept with their reasons, and the services that stop, per server.",
			Type:        reflect.TypeFor[operations.RemoveDocument](),
		}},
		run: runRemove,
	}
}

// removeOptions is what the command line asks of the command remove.
type removeOptions struct {
	dryRun bool
	// stateful holds the names that --stateful gives.
	stateful []string
	// unbuilt names the options of the command line that select a part
	// which this version does not hold yet.
	unbuilt []string
}

// readRemoveOptions reads the options of the command and reports the
// usage errors that need no configuration
// (docs/spec/14-operations.md, OPR-030).
func readRemoveOptions(a *app, cmd *cobra.Command) (removeOptions, error) {
	var o removeOptions
	if set, err := cmd.Flags().GetBool(optionDryRun); err == nil && set {
		o.dryRun = true
	}
	for _, value := range a.line.given[optionStateful] {
		for _, name := range strings.Split(value, ",") {
			if !state.ValidName(name) || name == "all" {
				return o, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(name), optionStateful),
					"the option takes the names of stateful services, each written in full and separated by commas")
			}
			if !slices.Contains(o.stateful, name) {
				o.stateful = append(o.stateful, name)
			}
		}
	}
	if len(o.stateful) > 0 && len(a.line.given[optionServices]) > 0 {
		return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", optionStateful, optionServices),
			"--"+optionStateful+" belongs to a removal of the project and environment as a whole; with --"+optionServices+" a stateful service is named in the selection")
	}
	if len(a.line.given[optionSkipHook]) > 0 {
		o.unbuilt = append(o.unbuilt, "--"+optionSkipHook+": hook entries")
	}
	return o, nil
}

// removeNotBuilt returns the refusal of a removal that needs a part which
// this version does not hold yet. No server was contacted.
func removeNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RemoveNotBuilt,
		Message:  "the removal needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line or the configuration, or use a later version of starshift, then run the command again"}},
	}
}

func runRemove(a *app, cmd *cobra.Command) error {
	options, err := readRemoveOptions(a, cmd)
	if err != nil {
		return err
	}
	if len(options.unbuilt) > 0 {
		return removeNotBuilt(options.unbuilt)
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		services := a.line.given[optionServices]
		// A selection that is malformed is reported before a server is
		// contacted, and so is a name that no record can make selectable
		// (docs/spec/15-cli-and-output.md, CLI-007).
		recorded, err := r.inventory.RecordedServices(services)
		if err != nil {
			return err
		}
		if len(services) > 0 && len(recorded) == 0 {
			if _, err := r.inventory.SelectServices(services, nil); err != nil {
				return err
			}
		}
		// The command "remove" runs the entries of the hook points
		// on-failure and finally, which is not built yet.
		if parts := endEntries(r.effective); len(parts) > 0 {
			return removeNotBuilt(parts)
		}
		return a.operate(ctx, r, operating{
			command: commandRemove,
			skipped: []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish},
			output:  true,
			run: func(ctx context.Context, s *session) finished {
				return a.removed(operations.Remove(ctx, operations.RemoveRequest{
					Operation:   s.operation,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Servers:     r.servers,
					Services:    services,
					Stateful:    options.stateful,
					DryRun:      options.dryRun,
					Yes:         len(a.line.given[optionYes]) > 0,
					Answers:     a.inv.Stdin,
					Operator:    a.operatorOf(),
					ToolVersion: a.inv.Build.Version,
					LockWait:    a.lockWait(),
					Reach:       s.reached,
					Events:      s.presentation,
					Engines:     s.engines,
				}))
			},
		})
	})
}

// endEntries names the hook points on-failure and finally that have
// entries, for a command that runs them and no other.
func endEntries(effective *config.Effective) []string {
	var parts []string
	for _, point := range []string{"on-failure", "finally"} {
		if entries := valueAt(effective.Document, "hooks", point); filled(entries) {
			parts = append(parts, fmt.Sprintf("the hook point %s has %d entries, and this command does not run them yet", point, len(entries.Items)))
		}
	}
	return parts
}

// removed returns how the command remove ended: with the plan of a dry
// run or, per server, what was removed, what remains and what is kept
// (OPR-034, OPR-035), and with the error that carries the exit class.
func (a *app) removed(result operations.RemoveResult) finished {
	done := standingOf(result.Result, "the removal is complete", result.DryRun)
	return finished{
		standing: &done,
		final:    result.Final(),
		document: func(summary output.Summary) any {
			return operations.NewRemoveDocument(a.inv.Build.Version, summary, result)
		},
		text: func(summary output.Summary) string {
			var text strings.Builder
			for _, line := range result.Lines() {
				text.WriteString(lock.Shown(line) + "\n")
			}
			if len(result.Lines()) > 0 {
				text.WriteString("\n")
			}
			fmt.Fprintf(&text, "%s: %s (exit class %d)\n", summary.Command, summary.Outcome, summary.Class)
			return text.String()
		},
		err: ended(result.Result),
	}
}
