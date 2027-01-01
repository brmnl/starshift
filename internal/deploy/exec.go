package deploy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"

	// The package is named ending here, because the tests of this package
	// have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// ExecRequest is a command that runs in the current container of a
// service (docs/spec/10-tasks-and-commands.md, TSK-021).
type ExecRequest struct {
	// Target names the project and environment and the service, and
	// Container is its current container.
	Target
	Container Held
	// Command is the program and its arguments. Each reaches the container
	// as one argument, and no shell interprets them.
	Command []string
	// User is the user of the container as whom the command runs, and
	// WorkingDir its working directory. Empty means those of the container
	// (TSK-024).
	User       string
	WorkingDir string
	// Streams takes the output of the command and gives its standard
	// input. Without a Stdin the command has no input.
	Streams engine.Streams
}

// ExecRun is the run of a command in a container.
type ExecRun struct {
	// Outcome is audit.Exited, audit.Unknown, audit.Failed for a command
	// that could not be started in the container, or audit.NotStarted for
	// one that was refused before.
	Outcome audit.Outcome
	// ExitStatus is the exit status of the command, or nil unless the
	// outcome is audit.Exited.
	ExitStatus *int
	// Cut is the error that ended the output of the command before its
	// end, or nil. A part of the output is then missing, whatever the
	// outcome is.
	Cut error
	// Started and Finished are the times at which the start was sent and
	// at which the end was observed, on the clock of the procedure, or the
	// zero time.
	Started  time.Time
	Finished time.Time
}

// execPause is the time between two reads of the state of a command whose
// streams have closed and which still runs.
const execPause = time.Second

// Exec runs a command in the current container of a service and waits for
// its end. It takes no lock, creates and starts no container and changes
// nothing that a record or a label states (TSK-021, TSK-025).
//
// The command is started at most once, and nothing starts it again
// (TSK-026). Its outcome is read from the engine after its streams have
// closed, also when they closed because a signal or the limit of the
// invocation ended the work: a command that has ended by then is reported
// with its exit status. The engine has no request that ends a command, so
// one that still runs then runs on, and the error says so.
//
// The error is nil for the outcome audit.Exited, and otherwise an
// *exit.StructuredError, or an *UnknownError when the server was lost
// before the start of the command was sent.
func (s *Server) Exec(ctx context.Context, request ExecRequest) (ExecRun, error) {
	out := ExecRun{Outcome: audit.NotStarted}
	if err := request.validate(); err != nil {
		return out, err
	}
	switch {
	case s.Engine == nil || s.Clock == nil:
		return out, &InputError{Field: "server", Problem: "the engine or the clock is missing"}
	case len(request.Command) == 0 || request.Container.ID == "":
		return out, &InputError{Field: "exec", Problem: "the command or the container is missing"}
	}
	r := &run{server: s, target: request.Target}
	requestCtx, cancel := r.deadline(ctx)
	id, err := s.Engine.ExecCreate(requestCtx, request.Container.ID, engine.ExecSpec{
		Command:    request.Command,
		Stdin:      request.Streams.Stdin != nil,
		User:       request.User,
		WorkingDir: request.WorkingDir,
	})
	cancel()
	var missing *engine.NotFoundError
	var conflict *engine.ConflictError
	var unanswered *engine.NoAnswerError
	switch reason := halted(ctx); {
	case err == nil:
	case reason != nil:
		return out, r.execEnded(reason, "the command was not started, and nothing was changed", false)
	case errors.As(err, &missing), errors.As(err, &conflict):
		return out, r.containerEnded(request.Container, err)
	case errors.As(err, &unanswered):
		// The creation prepares a command and starts none.
		return out, r.unknown(stepExec, err)
	default:
		out.Outcome = audit.Failed
		return out, r.execNotStarted(request.Container, err.Error())
	}

	out.Started = s.Clock.Now()
	startErr := s.Engine.ExecStart(ctx, id, request.Streams)
	if startErr != nil && !errors.As(startErr, &unanswered) {
		// The engine refused the start: the command did not run.
		out.Outcome = audit.Failed
		return out, r.execNotStarted(request.Container, startErr.Error())
	}
	out.Cut = startErr
	return r.execOutcome(ctx, request.Container, id, out, startErr)
}

// stepExec is the step that runs a command in a container.
const stepExec = "exec"

// execOutcome reads how a command ended after its streams have closed.
// startErr is the error of a start that the engine did not answer to its
// end, or nil.
func (r *run) execOutcome(ctx context.Context, c Held, id string, out ExecRun, startErr error) (ExecRun, error) {
	out.Outcome = audit.Unknown
	for {
		// The state is read also when a signal has ended the work.
		readCtx, cancel := r.deadline(context.WithoutCancel(ctx))
		state, err := r.server.Engine.ExecInspect(readCtx, id)
		cancel()
		var missing *engine.NotFoundError
		switch {
		case err == nil && state.ExitCode != nil && state.Started:
			out.Outcome, out.ExitStatus, out.Finished = audit.Exited, state.ExitCode, r.server.Clock.Now()
			return out, nil
		case err == nil && state.ExitCode != nil:
			// The engine wrote the reason into the output (F-786).
			out.Outcome = audit.Failed
			return out, r.execNotStarted(c, fmt.Sprintf("the engine could not start the command and states the exit status %d; its message is part of the output above", *state.ExitCode))
		}
		if reason := halted(ctx); reason != nil {
			return out, r.execEnded(reason, mayRun, true)
		}
		switch {
		case errors.As(err, &missing):
			// The record of a command that did not end by itself goes with
			// the end of its container (F-663, F-665).
			return out, r.execUnknown(c, "the container "+c.Name+" was stopped or removed while the command ran", "the command ended with its container, and its exit status cannot be read")
		case err != nil:
			return out, r.execUnknown(c, "the state of the command could not be read: "+err.Error(), mayRun)
		case startErr != nil:
			return out, r.execUnknown(c, "the output of the command ended early: "+startErr.Error(), mayRun)
		case !state.Running:
			return out, r.execUnknown(c, "the engine states neither that the command runs nor how it ended", mayRun)
		}
		// The command has closed its output and runs on.
		if r.server.Clock.Sleep(ctx, execPause) != nil {
			if reason := halted(ctx); reason != nil {
				return out, r.execEnded(reason, mayRun, true)
			}
			return out, r.execUnknown(c, "the wait for the command was ended", mayRun)
		}
	}
}

// mayRun states what is known of a command whose end was not observed
// (TSK-026).
const mayRun = "the command may still be running in the container, and it ends at the latest when the container stops; starshift does not run it again"

// containerEnded returns the refusal of a command whose container stopped
// running after it was observed.
func (r *run) containerEnded(c Held, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceNotRunning,
		Message:  "the container " + c.Name + " of " + r.target.Name + " does not run any more on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    err.Error(),
		Observed: "the command was not started, and nothing was changed",
		Next: []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "then run the command again: it acts on the container that is current then"},
		},
	}
}

// execNotStarted returns the error of a command that could not be started
// in the container.
func (r *run) execNotStarted(c Held, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.ExecNotStarted,
		Message:  "the command could not be started in the container " + c.Name + " on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    cause,
		Observed: "the command did not run, and the container is as before",
		Next:     []exit.Action{{Action: "name a program that the image holds, and a user and a directory that exist in the container; a shell is used only where the command names one"}},
	}
}

// execUnknown returns the error of a command whose outcome is not known.
func (r *run) execUnknown(c Held, cause, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.ExecOutcomeUnknown,
		Message:  "the outcome of the command in the container " + c.Name + " on " + r.server.Name + " is not known",
		Scope:    r.scope(),
		Cause:    cause,
		Observed: observed,
		Next: []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "find out in the service whether the command did its work before it is run again"},
		},
	}
}

// execEnded returns the error of a command because of which a signal or
// the limit of the invocation ended the work. started states that the
// start of the command was sent.
func (r *run) execEnded(reason *ending.EndError, observed string, started bool) *exit.StructuredError {
	class := exit.Failed
	if started {
		class = exit.Partial
	}
	ended := &exit.StructuredError{
		Class:    class,
		Code:     exit.TimeoutInvocation,
		Message:  "the work on the command in " + r.target.Name + " on " + r.server.Name + " ended, because the limit of --timeout was reached",
		Scope:    r.scope(),
		Cause:    reason.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: "give the command more time with --timeout, or leave the option out"}},
	}
	if reason.Signal != 0 {
		ended.Class, ended.Code = reason.Signal.Class(), exit.InterruptedSignal
		ended.Message = "the work on the command in " + r.target.Name + " on " + r.server.Name + " ended, because a signal arrived"
		ended.Next = []exit.Action{{Action: "find out in the service whether the command did its work before it is run again"}}
	}
	return ended
}
