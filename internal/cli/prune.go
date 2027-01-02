package cli

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// commandPrune is the command that deletes what is no longer needed.
const commandPrune = "prune"

func pruneCommand() command {
	return command{
		name:     commandPrune,
		group:    groupDiagnosis,
		purpose:  "Delete what is no longer needed",
		synopsis: "starshift prune [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "Deletes from the targeted servers what the project and the selected\n" +
			"environment no longer need. The command changes servers and asks for a\n" +
			"confirmation, which --yes gives. It creates no container, changes no\n" +
			"route and stops nothing that is current.\n" +
			"\n" +
			"It deletes the leftovers of services, which are containers that an\n" +
			"interrupted run left and that are not current; the task containers that\n" +
			"have exited; the release records beyond the retention limits of\n" +
			"deploy.keep_releases, and those that cannot be read; the recorded\n" +
			"state of the pre-switch entries of a release without a record, unless\n" +
			"the outcome of an entry is not known; the images that\n" +
			"only deleted release records name; and the kept log tails beyond the\n" +
			"limit of 20. A running leftover gets its stop signal and its stop\n" +
			"timeout first, after the requests that the ingress still forwards to it\n" +
			"have ended or the drain timeout has passed. An anonymous volume is\n" +
			"removed with its container.\n" +
			"\n" +
			"It never deletes a current container, also one that is stopped on\n" +
			"purpose, the releases kept for rollback with their images, a pending\n" +
			"release record, a volume of starshift or an external volume, a network,\n" +
			"the ingress, the audit log, or anything of another project or\n" +
			"environment. It leaves, and lists with the reason, every container of a\n" +
			"service that is being replaced, a container whose service has no\n" +
			"record, a task container that has not exited, an image that a container\n" +
			"or a record of any project uses, and whatever it cannot decide because\n" +
			"a record or the state of the ingress cannot be read. On a server\n" +
			"without the containerd image store it deletes no image.\n" +
			"\n" +
			"The command reaches and checks every targeted server, observes what\n" +
			"each holds, and prints the list. With --dry-run, and where nothing can\n" +
			"be deleted, it ends there. After the confirmation it takes the lock on\n" +
			"every targeted server, or on none, computes the list again, and deletes\n" +
			"only what both lists hold. An object that appeared since is reported\n" +
			"and stays. The servers are processed one after another. A deletion that\n" +
			"fails does not keep the others from being made, and the summary states\n" +
			"what was deleted and what was not. The same command again lists what\n" +
			"is left.\n" +
			"\n" +
			"The entries of the hook points on-failure and finally run after\n" +
			"everything else, when the lock is released. A dry run runs none. This\n" +
			"version does not skip entries: --skip-hook is refused before a server\n" +
			"is contacted.",
		options: []option{
			{name: optionDryRun, kind: kindSwitch, def: "off", meaning: "Print what would be deleted and change nothing"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment"},
		examples: []string{
			"starshift prune --dry-run",
			"starshift prune --servers web1,web2 --yes",
			"starshift prune --dry-run --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Everything listed was deleted, or there was nothing to delete; the list of a dry run was printed"},
			{class: exit.Failed, when: "A deletion failed, or a server was lost while the command deleted; the summary lists what was deleted and what was not; or the list of a dry run could not be written"},
			{class: exit.Usage, when: "The command line or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached or fails a check, or --skip-hook, which this version does not hold yet"},
			{class: exit.LiveWithFailures, when: "Everything listed was deleted, and a later step failed, such as an audit entry or writing the result"},
		}, signalClasses("the clean-up before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaPrune,
			Description: "The result of the command prune: the lifecycle phases, and one entry for each targeted server with its outcome, the objects that the command deletes, those that were deleted, those that remain, and the objects that it leaves with their reasons.",
			Type:        reflect.TypeFor[operations.PruneDocument](),
		}},
		run: runPrune,
	}
}

// pruneNotBuilt returns the refusal of a clean-up that needs a part which
// this version does not hold yet. No server was contacted.
func pruneNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PruneNotBuilt,
		Message:  "the clean-up needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line, or use a later version of starshift, then run the command again"}},
	}
}

func runPrune(a *app, cmd *cobra.Command) error {
	dryRun, err := cmd.Flags().GetBool(optionDryRun)
	if err != nil {
		return err
	}
	if len(a.line.given[optionSkipHook]) > 0 {
		return pruneNotBuilt([]string{"--" + optionSkipHook + ": skipping hook entries"})
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		return a.operate(ctx, r, operating{
			command: commandPrune,
			skipped: []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish},
			output:  true,
			// A dry run runs no hook entry (docs/spec/13-hooks.md, HKS-004).
			hooks: !dryRun,
			run: func(ctx context.Context, s *session) finished {
				return a.pruned(s, operations.Prune(ctx, operations.PruneRequest{
					Operation:   s.operation,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Servers:     r.servers,
					DryRun:      dryRun,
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

// pruned returns how the command prune ended: with the list of a dry run
// or, per server, what was deleted, what remains and what is kept, and
// with the error that carries the exit class.
func (a *app) pruned(s *session, result operations.PruneResult) finished {
	done := standingOf(result.Result, "the clean-up is complete", result.DryRun)
	return finished{
		standing: &done,
		final:    result.Final(),
		ending:   result.Ending(),
		document: func(summary output.Summary) any {
			// The hook entries ran after the operation.
			result.Hooks = s.hooks.Results()
			return operations.NewPruneDocument(a.inv.Build.Version, summary, result)
		},
		text: func(summary output.Summary) string {
			var text strings.Builder
			for _, line := range result.Lines() {
				text.WriteString(lock.Shown(line) + "\n")
			}
			if text.Len() > 0 {
				text.WriteString("\n")
			}
			fmt.Fprintf(&text, "%s: %s (exit class %d)\n", summary.Command, summary.Outcome, summary.Class)
			return text.String()
		},
		err: ended(result.Result),
	}
}
