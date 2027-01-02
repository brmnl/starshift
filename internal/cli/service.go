package cli

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// The commands that act on one service (docs/spec/08-services.md,
// SVC-050).
const (
	commandService     = "service"
	commandServiceStop = "service stop"
)

func serviceStopCommand() command {
	return command{
		name:     commandServiceStop,
		group:    groupServices,
		purpose:  "Stop a service on purpose",
		synopsis: "starshift service stop <service> [--servers <selection>] [--skip-hook <name>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Stops one service on purpose on the targeted servers. On each server the\n" +
			"command records the service as stopped before anything else changes. The\n" +
			"routes of a service with routes then answer 503, and the requests in\n" +
			"progress have the drain timeout of the service to end. After that the\n" +
			"container gets its stop signal, and is killed when its stop timeout has\n" +
			"passed.\n" +
			"\n" +
			"The service stays stopped: no deployment, no rollback, no recover, no\n" +
			"restart of the Docker daemon and no reboot starts it. The container is\n" +
			"kept, so that starshift logs still shows its log. The command removes no\n" +
			"image, no volume and no release record, and it changes no other service.\n" +
			"When a service that the named service needs is not ready on a targeted\n" +
			"server, the command says so in a warning and proceeds.\n" +
			"\n" +
			"The command reaches and checks every targeted server and observes the\n" +
			"service there. When the service was never deployed to one of them, or\n" +
			"its record cannot be read, nothing is changed on any server. The command\n" +
			"takes the lock on every targeted server, or on none, and processes the\n" +
			"servers one after another. It starts no further server after one on\n" +
			"which it failed. The same command run again observes what is left and\n" +
			"completes the stop.\n" +
			"\n" +
			"The result holds one line for each server with the service, the release\n" +
			"that is recorded for it there, and the result. It is unchanged only when\n" +
			"the service was already stopped completely.\n" +
			"\n" +
			"This version stops application services. A stateful service and\n" +
			"--skip-hook are refused before a server is contacted, and the error\n" +
			"names the part.\n" +
			"\n" +
			"The entries of the hook points on-failure and finally run after\n" +
			"everything else, when the lock is released.",
		maxArguments: 1,
		options: []option{
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "every server on which the service is placed"},
		globalMeanings: map[string]string{optionYes: "Confirm the command where the environment sets confirm: true"},
		examples: []string{
			"starshift service stop worker",
			"starshift service stop web --servers web2",
			"starshift service stop web --environment staging --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The service is stopped on every targeted server, also where it was stopped before"},
			{class: exit.Failed, when: "The command failed on the first server, and what is being served there is what was served before"},
			{class: exit.Usage, when: "The command line is not valid, the service is not declared, or --servers selects no server on which it is placed"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a held lock, a freeze, a disabled service, a service that was never deployed to a targeted server, a record that is missing or cannot be read, an ingress that does not run, a server that cannot be reached or fails a check, a missing or declined confirmation, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "The service is stopped on some servers and not on another, its routes could not be changed, or its container could not be stopped after its routes answered 503"},
			{class: exit.LiveWithFailures, when: "The service is stopped on every targeted server, and a later step failed, such as an audit entry or writing the result"},
		}, signalClasses("the command before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runServiceStop,
	}
}

// serviceNotBuilt returns the refusal of a service command that needs a
// part which this version does not hold yet. No server was contacted.
func serviceNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceNotBuilt,
		Message:  "the command needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line or the configuration, or use a later version of starshift, then run the command again"}},
	}
}

func runServiceStop(a *app, cmd *cobra.Command) error {
	return a.serve(cmd, "the service is stopped", operations.StopService)
}

// serve runs a command for the one service that its command line names
// (docs/spec/08-services.md, SVC-050). change states what the command has
// changed when it is complete.
func (a *app) serve(cmd *cobra.Command, change string, run func(context.Context, operations.ServiceRequest) operations.ServiceResult) error {
	if len(a.line.arguments) == 0 {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageMissingArgument,
			Message:  a.line.command.name + " needs the name of a service",
			Cause:    "the command line names none",
			Observed: nothingDone,
			Next:     helpOf(a.line.command),
		}
	}
	name := a.line.arguments[0]
	if len(a.line.given[optionSkipHook]) > 0 {
		return serviceNotBuilt([]string{"--" + optionSkipHook + ": skipping hook entries"})
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		service, err := a.oneService(r, name)
		if err != nil {
			return err
		}
		scope, err := r.inventory.ScopeOf(a.line.given[optionServers], []inventory.Service{service})
		if err != nil {
			return err
		}
		if service.Stateful {
			return serviceNotBuilt([]string{"the service " + name + " is a stateful service"})
		}
		// The command acts on the servers on which the service is placed.
		r.servers = scope.Servers
		return a.operate(ctx, r, operating{
			command:   a.line.command.name,
			skipped:   []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish},
			output:    true,
			hooks:     true,
			variables: hook.Variables{Services: []string{name}},
			run: func(ctx context.Context, s *session) finished {
				return a.served(s, change, run(ctx, operations.ServiceRequest{
					Operation:   s.operation,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Service:     name,
					Servers:     r.servers,
					Given:       operations.Given{Servers: a.line.given[optionServers], Environment: a.line.given[optionEnvironment], Config: a.line.given[optionConfig]},
					Confirm:     confirms(r.effective),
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

// oneService returns the service with the given name. A name that the
// configuration does not declare is a usage error that lists the services
// (SVC-050), and a pattern or the word all is such a name: the command
// acts on one service. A disabled service is refused.
func (a *app) oneService(r *remote, name string) (inventory.Service, error) {
	service, declared := r.inventory.Service(name)
	if declared && service.Enabled {
		return service, nil
	}
	if declared {
		// The selection of the inventory states the refusal of a disabled
		// service for every command.
		if _, err := r.inventory.SelectServices([]string{name}, nil); err != nil {
			return inventory.Service{}, err
		}
		return inventory.Service{}, fmt.Errorf("the service %s is disabled and has no server", name)
	}
	names := make([]string, 0, len(r.inventory.Services))
	for _, known := range r.inventory.Services {
		names = append(names, known.Name)
	}
	if len(names) == 0 {
		names = []string{"none"}
	}
	return inventory.Service{}, &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageUnknownTarget,
		Message:  quote(name) + " names no service of the environment " + r.environment,
		Cause:    "the services are: " + strings.Join(names, ", "),
		Observed: nothingDone,
		Next:     helpOf(a.line.command),
	}
}

// served returns how a command for one service ended: with one line for
// each targeted server, and with the error that carries the exit class.
func (a *app) served(s *session, change string, result operations.ServiceResult) finished {
	done := standingOf(result.Result, change, false)
	return finished{
		standing: &done,
		final:    result.Final(),
		ending:   result.Ending(),
		document: func(summary output.Summary) any {
			// The hook entries ran after the operation.
			result.Hooks = s.hooks.Results()
			return operations.NewDocument(a.inv.Build.Version, summary, result.Result)
		},
		text: func(summary output.Summary) string {
			var text strings.Builder
			for _, line := range result.Lines() {
				text.WriteString(lock.Shown(line) + "\n")
			}
			fmt.Fprintf(&text, "%s: %s (exit class %d)\n", summary.Command, summary.Outcome, summary.Class)
			return text.String()
		},
		err: ended(result.Result),
	}
}
