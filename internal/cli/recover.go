package cli

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// commandRecover is the command that reports and completes interrupted
// runs (docs/spec/05-state-locking-and-recovery.md, STA-022 to STA-024).
const commandRecover = "recover"

// The options of the command recover.
const (
	optionResume = "resume"
	optionAbort  = "abort"
	optionHooks  = "hooks"
)

func recoverCommand() command {
	return command{
		name:     commandRecover,
		group:    groupReleases,
		purpose:  "State the outcome of hook entries that an interrupted run left",
		synopsis: "starshift recover --hooks completed|rerun [--servers <selection>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]",
		description: "States the outcome of hook entries whose outcome is not known. The\n" +
			"command changes records on servers. It starts no hook entry and no\n" +
			"container, and it asks no question: the value of --hooks is the answer.\n" +
			"\n" +
			"A pre-switch entry has an unknown outcome when it was started and its\n" +
			"end was not recorded, for example because starshift was killed while\n" +
			"the entry ran. deploy, rollback and remove are refused while there is\n" +
			"one, because starshift never runs such an entry again by itself and\n" +
			"never counts it as completed. Establish first what the entry did, then\n" +
			"give the answer:\n" +
			"\n" +
			"With the value completed the entry did its work: it is recorded as\n" +
			"completed, and no deployment of the release runs it again. With the\n" +
			"value rerun the entry did not do its work, or can run again: it is\n" +
			"recorded as failed, and the next deployment of the release runs it.\n" +
			"\n" +
			"The answer holds for every such entry on the targeted servers. An entry\n" +
			"whose outcome is known keeps it. Where the record of a release cannot be\n" +
			"read, the entries are not named. With --hooks completed no pre-switch\n" +
			"entry of that release runs any more, also one that had not started\n" +
			"before the interruption. Give --hooks rerun where this is not certain\n" +
			"and the entries can run twice: every entry of the release then runs,\n" +
			"except one that another targeted server records as completed.\n" +
			"\n" +
			"The command takes the lock on every targeted server, or on none, and\n" +
			"writes the audit log. Where the outcome of every entry is known it\n" +
			"takes no lock, changes nothing and says so.\n" +
			"\n" +
			"This version does not hold the report of interrupted runs, --resume and\n" +
			"--abort: without --hooks the command is refused before a server is\n" +
			"contacted. starshift status shows what an interrupted run left, and\n" +
			"running the interrupted command again completes it.",
		options: []option{
			{name: optionHooks, kind: kindValue, value: "completed|rerun", def: "none", meaning: "State the outcome of the hook entries whose outcome is not known", check: oneOf(string(audit.HooksCompleted), string(audit.HooksRerun))},
			{name: optionResume, kind: kindSwitch, def: "off", meaning: "Continue an interrupted run; not with --abort"},
			{name: optionAbort, kind: kindSwitch, def: "off", meaning: "Return to the current release; not with --resume"},
			{name: optionSkipHook, kind: kindList, value: "hook point or entry", def: "none", meaning: "With --resume or --abort: skip those hook entries; may be repeated"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment"},
		examples: []string{
			"starshift recover --hooks completed",
			"starshift recover --hooks rerun --servers web1",
			"starshift recover --hooks rerun --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The outcome of every hook entry on the targeted servers is known, because the answer was recorded or because it was known before"},
			{class: exit.Failed, when: "The audit log of a server could not be written, and nothing was changed"},
			{class: exit.Usage, when: "The command line or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "Refused before any change: a held lock, a freeze, a server that cannot be reached or fails a check, or a part that this version does not hold yet"},
			{class: exit.Partial, when: "The answer could not be recorded on a server, or the lock on it was lost"},
			{class: exit.LiveWithFailures, when: "The outcome of every hook entry is recorded on every targeted server, and a later step failed, such as an audit entry or writing the result"},
		}, signalClasses("the command before the answer was recorded")...),
		documents: []output.Declaration{{
			Schema:      operations.SchemaOperation,
			Description: "The result of a command that changes servers: the release and the version acted on, what is being served afterwards, the lifecycle phases, one entry for each targeted server with its outcome and its services, the commands that settle a mixed state, and the plan.",
			Type:        reflect.TypeFor[operations.Document](),
		}},
		run: runRecover,
	}
}

// recoverNotBuilt returns the refusal of a part of the command that this
// version does not hold yet. No server was contacted.
func recoverNotBuilt(part string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RecoverNotBuilt,
		Message:  "recover needs what this version of starshift does not hold yet",
		Cause:    part,
		Observed: "no server was contacted, and nothing was changed",
		Next: []exit.Action{
			{Action: "see what an interrupted run left", Command: "starshift status"},
			{Action: "run the interrupted command again: it completes the run", Command: "starshift deploy"},
			{Action: "or return to the previous release", Command: "starshift rollback"},
			{Action: "or state the outcome of a hook entry", Command: "starshift recover --hooks completed"},
		},
	}
}

func runRecover(a *app, cmd *cobra.Command) error {
	given := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	resume, abort := given(optionResume), given(optionAbort)
	if resume && abort {
		return conflictingOptions(a.line.command, "--"+optionResume+" is given together with --"+optionAbort,
			"--"+optionResume+" continues the interrupted run, and --"+optionAbort+" returns to the current release")
	}
	switch answers := a.line.given[optionHooks]; {
	case resume:
		return recoverNotBuilt("--" + optionResume + ": the continuation of an interrupted run")
	case abort:
		return recoverNotBuilt("--" + optionAbort + ": the return to the current release")
	case len(a.line.given[optionSkipHook]) > 0:
		return recoverNotBuilt("--" + optionSkipHook + ": hook entries of --" + optionResume + " and --" + optionAbort)
	case len(answers) == 0:
		return recoverNotBuilt("without --" + optionHooks + ": the report of interrupted runs")
	default:
		return a.recovery(cmd.Context(), audit.Hooks(answers[len(answers)-1]))
	}
}

// recovery records the answer of the operator on the targeted servers.
func (a *app) recovery(ctx context.Context, answer audit.Hooks) error {
	return a.withServers(ctx, func(ctx context.Context, r *remote) error {
		return a.operate(ctx, r, operating{
			command: commandRecover,
			skipped: []output.Phase{output.PhaseBuild, output.PhaseCheck, output.PhasePublish},
			output:  true,
			run: func(ctx context.Context, s *session) finished {
				return a.recovered(operations.Recover(ctx, operations.RecoverRequest{
					Operation:   s.operation,
					Effective:   r.effective,
					Inventory:   r.inventory,
					Servers:     r.servers,
					Hooks:       answer,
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

// recovered returns how the command recover ended.
func (a *app) recovered(result operations.RecoverResult) finished {
	done := standingOf(result.Result, "the outcome of every hook entry is recorded", false)
	return finished{
		standing: &done,
		final:    result.Final(),
		document: func(summary output.Summary) any {
			return operations.NewDocument(a.inv.Build.Version, summary, result.Result)
		},
		text: func(summary output.Summary) string {
			var text strings.Builder
			for _, line := range result.Lines() {
				text.WriteString(lock.Shown(line) + "\n")
			}
			fmt.Fprintf(&text, "\n%s: %s (exit class %d)\n", summary.Command, summary.Outcome, summary.Class)
			return text.String()
		},
		err: ended(result.Result),
	}
}
