package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// standing is what a command has done when it writes its result. It is
// what the error of a result that cannot be written states, and it decides
// the exit class of a command that had succeeded until then
// (docs/spec/15-cli-and-output.md, CLI-028).
type standing struct {
	// complete states that the command changes servers and that its change
	// is complete on every targeted server: the exit class is then 6, and
	// otherwise 1.
	complete bool
	// observed states what was done.
	observed string
	// next holds the next actions of a command that is not to be repeated.
	// Without it the command is to be run again.
	next  []exit.Action
	scope exit.Scope
}

// stands notes what the command has done, before it writes its result.
func (a *app) stands(s standing) { a.standing = s }

// unwritten returns the error of a result that could not be written to
// standard output. It states what the command has done: by default that it
// changed nothing, which is so for every command that only reads.
func (a *app) unwritten(cause error) *exit.StructuredError {
	a.reportedUnwritten = true
	s := a.standing
	if s.observed == "" {
		s.observed = "the command only reads: it changed nothing on a server or on this machine"
	}
	e := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.OutputNotWritten,
		Message:  "the result of the command could not be written to standard output",
		Scope:    s.scope,
		Cause:    cause.Error(),
		Observed: s.observed + "; what standard output holds is not complete",
		Next:     []exit.Action{{Action: "correct the cause, for example a full disk, then run the command again"}},
	}
	if s.next != nil {
		e.Next = s.next
	}
	if s.complete {
		e.Class = exit.LiveWithFailures
		e.Next = []exit.Action{{Action: "correct the cause, for example a full disk; the command itself is complete and is not to be repeated"}, {Action: "see what the servers hold", Command: "starshift status"}}
	}
	return e
}

// written reports a result that could not be written to standard output,
// where the command did not report it itself, and returns the error with
// which the invocation ends. A command that had ended with an error keeps
// its exit class. Without JSON output, standard output of exec holds the
// output of the command and no result: the failure is then a part of it
// that is missing, which the command reports
// (docs/spec/10-tasks-and-commands.md, TSK-021). The command run ends as
// TSK-012 states.
func (a *app) written(err error) error {
	cause, passed := a.stdout.failure()
	if cause == nil {
		return err
	}
	if command := a.line.command; command != nil && (command.name == commandRun || command.name == commandExec && a.form != outputJSON) {
		return err
	}
	if !a.reportedUnwritten {
		e := a.unwritten(cause)
		// Standard error is the last place to report to: a failure to
		// write there cannot be reported anywhere.
		_ = writeErrors(a.inv.Stderr, []*exit.StructuredError{e}, a.line.synopsis(), a.settings.Color(output.Stderr))
		if err == nil {
			err = e
			if a.form == outputJSON && !passed {
				// Nothing was written: the document of the error may still
				// find its place.
				_ = output.WriteDocument(a.inv.Stdout, a.newDocument(output.SchemaError, a.line.command, []*exit.StructuredError{e}))
			}
		}
	}
	return err
}

// ranStanding returns what a command that runs a command of the user has
// done: with exit class 0, and where the outcome is that the command
// exited, the command itself completed.
func ranStanding(class exit.Class, outcome output.Outcome) *standing {
	s := &standing{observed: fmt.Sprintf("starshift had ended with the exit class %d before, which stays", class)}
	if class == exit.Success || outcome == output.OutcomeExited {
		s.observed = fmt.Sprintf("the command itself completed and exited with status %d", class)
		s.next = []exit.Action{{Action: "correct the cause, for example a full disk; the work of the command is done and is not to be repeated for its result"}}
	}
	return s
}

// standingOf returns what an operation on servers has done. change states
// it for an operation that is complete, such as "the removal".
func standingOf(result operations.Result, change string, preview bool) standing {
	s := standing{scope: exit.Scope{Release: result.Release, Operation: result.Operation}}
	var names, outcomes []string
	for _, server := range result.Servers {
		names = append(names, server.Name)
		outcomes = append(outcomes, server.Name+" "+string(server.Outcome))
	}
	where := " on every targeted server"
	if len(names) > 0 {
		where += " (" + strings.Join(names, ", ") + ")"
	}
	switch {
	case preview && result.Class == exit.Success:
		s.observed = "the command only computed what it would do: no server was changed"
	case result.Class == exit.Success, result.Class == exit.LiveWithFailures:
		s.complete = true
		s.observed = change + where
		if !slices.ContainsFunc(result.Servers, func(server operations.Server) bool { return server.Outcome != output.ServerUnchanged }) {
			s.observed += ", and nothing needed to change"
		}
	default:
		s.observed = fmt.Sprintf("the command had ended with the exit class %d before, which stays", result.Class)
		if len(outcomes) > 0 {
			s.observed += "; outcomes of the servers: " + strings.Join(outcomes, ", ")
		}
	}
	return s
}
