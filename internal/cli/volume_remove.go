package cli

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

const (
	// commandVolume is the command whose subcommand deletes volumes.
	commandVolume = "volume"
	// commandVolumeRemove is the only command that deletes a volume.
	commandVolumeRemove = commandVolume + " remove"

	// optionIngress names the volumes of the ingress instead of volumes
	// of the project.
	optionIngress = "ingress"
)

func volumeRemoveCommand() command {
	return command{
		name:    commandVolumeRemove,
		group:   groupServices,
		purpose: "Delete volumes with their data",
		synopsis: "starshift volume remove <volume>... [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]\n" +
			"       starshift volume remove --ingress [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--environment <name>] [--config <file>]",
		description: "Deletes the named volumes that starshift created for the project and the\n" +
			"selected environment, with all data in them. It does nothing else, and no\n" +
			"other command deletes a volume. The deletion cannot be undone, and\n" +
			"starshift keeps no copy.\n" +
			"\n" +
			"A volume is named as in the configuration, such as pgdata, also when the\n" +
			"configuration no longer declares it, and the asset volume of a service as\n" +
			"<service>-assets. The full name that Docker shows is not taken, no option\n" +
			"selects all volumes, and no pattern is matched. The command acts on every\n" +
			"selected server that holds a named volume, by default on every server of\n" +
			"the environment.\n" +
			"\n" +
			"It refuses, and deletes nothing, when a name is that of an external\n" +
			"volume or is a path, when no server holds a volume of the name, when a\n" +
			"volume does not carry the labels of the project and environment, and when\n" +
			"a container, running or stopped, references a volume. The message names\n" +
			"the containers and what removes them.\n" +
			"\n" +
			"The command reaches and checks every selected server and prints the plan:\n" +
			"for each volume its server, the time of its creation, what declares it,\n" +
			"and its size. With --dry-run it ends there. The confirmation is the text\n" +
			"<project>-<environment>, which has to be typed; --yes gives it. The\n" +
			"command then takes the lock on every server that holds a named volume, or\n" +
			"on none, and makes every check again. A volume that was created again\n" +
			"under the same name since the plan was shown is refused.\n" +
			"\n" +
			"The volumes are deleted one after another. The first error ends the\n" +
			"command on every server, and its message lists what was deleted, what was\n" +
			"kept and what is not known, and the command that continues.\n" +
			"\n" +
			"The entries of the hook points on-failure and finally run after\n" +
			"everything else, when the lock is released. A dry run runs none. This\n" +
			"version does not delete the volumes of the ingress and does not skip\n" +
			"hook entries: --ingress and --skip-hook are refused before a server is\n" +
			"contacted.",
		options: []option{
			{name: optionIngress, kind: kindSwitch, def: "off", meaning: "Delete the volumes of a removed ingress instead"},
			{name: optionDryRun, kind: kindSwitch, def: "off", meaning: "Print the plan and delete nothing"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "Skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "every server of the environment that holds a named volume"},
		maxArguments:   math.MaxInt,
		examples: []string{
			"starshift volume remove pgdata --dry-run",
			"starshift volume remove pgdata uploads --servers db1",
			"starshift volume remove web-assets --yes --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every named volume was deleted; the plan of a dry run was printed"},
			{class: exit.Failed, when: "The engine of a server refused the first deletion, or the audit log could not be written: nothing was deleted; or the plan of a dry run could not be written"},
			{class: exit.Usage, when: "No volume is named, a name is given together with --ingress, or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a name that matches no volume, an external volume, a path, a volume without the labels, a volume that a container references, a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "Some volumes were deleted and others were not, a server was lost, or the outcome of a deletion is not known"},
			{class: exit.LiveWithFailures, when: "Every named volume was deleted, and a later step failed, such as an audit entry or writing the result"},
		}, signalClasses("the deletion before its work was complete")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaVolumeRemove,
			Description: "The result of the command volume remove: the lifecycle phases, and one entry for each targeted server with its outcome, the named volumes that it holds, and what became of each.",
			Type:        reflect.TypeFor[operations.VolumeRemoveDocument](),
		}},
		run: runVolumeRemove,
	}
}

// volumeNotBuilt returns the refusal of a deletion that needs a part
// which this version does not hold yet. No server was contacted.
func volumeNotBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.VolumeNotBuilt,
		Message:  "the deletion needs what this version of starshift does not hold yet",
		Cause:    strings.Join(parts, "; "),
		Observed: "no server was contacted, and nothing was changed",
		Next:     []exit.Action{{Action: "remove what the cause names from the command line, or use a later version of starshift, then run the command again"}},
	}
}

// volumesNamed checks that the command line names volumes of the project
// or those of the ingress, and not both (DAT-040).
func (a *app) volumesNamed(ingress bool) error {
	names := a.line.arguments
	missing := func(message, cause string) error {
		return &exit.StructuredError{
			Class: exit.Usage, Code: exit.UsageMissingArgument, Message: message, Cause: cause,
			Observed: nothingDone, Next: helpOf(a.line.command),
		}
	}
	switch {
	case ingress && len(names) > 0:
		return conflictingOptions(a.line.command, fmt.Sprintf("the volume %s is named together with --%s", quote(names[0]), optionIngress),
			"the command deletes either the named volumes of the project or those of the ingress")
	case ingress:
		return nil
	case len(names) == 0:
		return missing("volume remove needs the name of a volume", "the command line names none, and no option selects all volumes")
	case slices.Contains(names, ""):
		return missing("volume remove needs the name of a volume", "one of the names is empty")
	}
	return nil
}

func runVolumeRemove(a *app, cmd *cobra.Command) error {
	dryRun, err := cmd.Flags().GetBool(optionDryRun)
	if err != nil {
		return err
	}
	ingress, err := cmd.Flags().GetBool(optionIngress)
	if err != nil {
		return err
	}
	if err := a.volumesNamed(ingress); err != nil {
		return err
	}
	var unbuilt []string
	if ingress {
		unbuilt = append(unbuilt, "--"+optionIngress+": deleting the volumes of the ingress")
	}
	if len(a.line.given[optionSkipHook]) > 0 {
		unbuilt = append(unbuilt, "--"+optionSkipHook+": skipping hook entries")
	}
	if len(unbuilt) > 0 {
		return volumeNotBuilt(unbuilt)
	}
	names := slices.Clone(a.line.arguments)
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		return a.operate(ctx, r, operating{
			command: commandVolumeRemove,
			skipped: []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish},
			output:  true,
			offline: operations.VolumesForbidden(r.effective, names),
			// A dry run runs no hook entry (docs/spec/13-hooks.md, HKS-004).
			hooks: !dryRun,
			run: func(ctx context.Context, s *session) finished {
				return a.volumesRemoved(s, operations.VolumeRemove(ctx, operations.VolumeRemoveRequest{
					Operation:   s.operation,
					Names:       names,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Servers:     r.servers,
					Selected:    len(a.line.given[optionServers]) > 0,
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

// volumesRemoved returns how the command volume remove ended: with the
// plan of a dry run or, per server, what became of each named volume, and
// with the error that carries the exit class.
func (a *app) volumesRemoved(s *session, result operations.VolumeRemoveResult) finished {
	done := standingOf(result.Result, "the named volumes are deleted", result.DryRun)
	return finished{
		standing: &done,
		final:    result.Final(),
		ending:   result.Ending(),
		document: func(summary output.Summary) any {
			// The hook entries ran after the operation.
			result.Hooks = s.hooks.Results()
			return operations.NewVolumeRemoveDocument(a.inv.Build.Version, summary, result)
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
