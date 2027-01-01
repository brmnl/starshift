package deploy

import (
	"fmt"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/exit"

	// The package is named ending here, because the tests of this
	// package have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// The steps of a procedure, as an error names them. They are the step
// names of the operation log (docs/spec/15-cli-and-output.md, CLI-025).
const (
	stepObserve = "observe"
	stepPull    = "pull_image"
	stepCreate  = "create_container"
	stepStart   = "start_container"
	stepReady   = "wait_ready"
	// stepCopy copies the secret files into a container that was created
	// and not started (rule R3, step 3).
	stepCopy   = "copy_secrets"
	stepStop   = "stop_container"
	stepRemove = "remove_container"
	stepRecord = "write_record"
)

// UnknownError reports that a procedure stopped before its end and made no
// further change on the server: the connection to the server or the lock
// on it was lost, or a change of the state directory was not confirmed.
// What the server holds for the service is not known; a request that the
// server had already received is not held back, and the next run finds
// what it left (docs/spec/05-state-locking-and-recovery.md, STA-012 and
// STA-020).
type UnknownError struct {
	// Server and Service name the server and the service. Service is
	// empty for a step of the run of a server that belongs to no service,
	// such as the writing of its release record.
	Server  string
	Service string
	// Step names the step that was not completed.
	Step string
	// Changed states that the procedure had sent a changing request to
	// the server, or had made a change of its state directory that was
	// not refused, before it stopped. Without it the procedure changed
	// nothing.
	Changed bool
	// Cause is the error of the lock, of the request or of the fixed
	// script.
	Cause error
}

// Error names the server, the service, the step and the cause.
func (e *UnknownError) Error() string {
	changed := "nothing was changed before"
	if e.Changed {
		changed = "the server was changed before"
	}
	subject := e.Service + " of " + e.Server
	if e.Service == "" {
		// The step belongs to the run of the server, not to one service.
		subject = e.Server
	}
	return fmt.Sprintf("the work on %s stopped at the step %s, and no further change is made; %s: %v", subject, e.Step, changed, e.Cause)
}

// Unwrap returns the cause.
func (e *UnknownError) Unwrap() error { return e.Cause }

// MissingRecordError reports a service that has containers on the server
// and no record. The containers are not cleared, and a procedure that
// handles the service is refused with nothing changed (design, section
// 3.4).
type MissingRecordError struct {
	// Server and Service name the server and the service.
	Server  string
	Service string
	// File is the path of the missing record, relative to the state
	// directory.
	File string
	// Containers is the number of containers of the service on the
	// server.
	Containers int
}

// Error names the service, the server and the file.
func (e *MissingRecordError) Error() string {
	return fmt.Sprintf("the record %q of %s is missing on %s while %d containers of the service exist; nothing was changed", e.File, e.Service, e.Server, e.Containers)
}

// The kinds of a failed step, each with the error code of its own.
const (
	failedCreate = iota + 1
	failedReady
	failedCollision
	failedRemoval
	failedHalted
	// failedVolume is a volume that a container needs and that does not
	// exist, and failedSource the source of a bind mount that does not.
	failedVolume
	failedSource
	// failedIngress is a step of a change of the shared ingress that
	// failed, failedRejected a configuration that Caddy rejected, and
	// failedFinding a condition that the specification names as a
	// finding of the ingress.
	failedIngress
	failedRejected
	failedFinding
)

// failure states why a step of a rule failed, before the procedure that
// applied the rule gives the failure its exit class.
type failure struct {
	kind int
	// text states what went wrong, with the message of the engine where
	// there is one.
	text string
	// note states what became of the new container, for a failure of
	// rule R3.
	note string
	// reason is the reason for which the work of the invocation ended,
	// for a step that was stopped because of it.
	reason *ending.EndError
	// finding is the finding of a failedFinding.
	finding *check.Finding
	// message replaces the message of the error of a failedCreate, where
	// it is not empty.
	message string
}

// Error returns the text.
func (f *failure) Error() string { return f.text }

// failed returns the error of a service that has failed in a procedure,
// with the code of the failed step. class is the exit class that the
// failure leads to on its own, and observed states what is serving now.
func (r *run) failed(f *failure, class exit.Class, observed string, next []exit.Action) *exit.StructuredError {
	switch f.kind {
	case failedHalted:
		// The replacement was stopped, and what served before serves. A
		// signal gives the class of the signal; the limit of --timeout
		// gives the class that the stopped step has on its own.
		scope := r.scope()
		scope.Phase = phaseRollout
		message := "the replacement of " + r.target.Name + " on " + r.server.Name + " was stopped, because "
		if f.reason != nil && f.reason.Signal != 0 {
			return &exit.StructuredError{
				Class:    f.reason.Signal.Class(),
				Code:     exit.InterruptedSignal,
				Message:  message + "a signal arrived",
				Scope:    scope,
				Cause:    f.text,
				Observed: observed,
				Next:     next,
			}
		}
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.TimeoutInvocation,
			Message:  message + "the limit of --timeout was reached",
			Scope:    scope,
			Cause:    f.text,
			Observed: observed,
			Next:     next,
		}
	case failedReady:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.RolloutNotReady,
			Message:  "the new container of " + r.target.Name + " did not become ready",
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     next,
		}
	case failedCollision:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.NameCollision,
			Message:  "a name that the new container of " + r.target.Name + " needs is in use",
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     []exit.Action{{Action: "remove or rename the named container on the server, then run the command again"}},
		}
	case failedFinding:
		e := f.finding.Refusal()
		e.Class, e.Scope, e.Observed = class, r.scope(), observed
		return e
	case failedRejected:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.IngressChangeRejected,
			Message:  "Caddy rejected the ingress configuration with the routes of " + r.target.Name + " on " + r.server.Name,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed + "; the ingress configuration is unchanged",
			Next:     next,
		}
	case failedIngress:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.IngressChangeFailed,
			Message:  "the change of the ingress for " + r.target.Name + " on " + r.server.Name + " failed",
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed + "; the ingress configuration is unchanged",
			Next:     next,
		}
	case failedRemoval:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.ContainerNotRemoved,
			Message:  "the removal of a container of " + r.target.Name + " was not confirmed",
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     next,
		}
	default:
		message := "the new container of " + r.target.Name + " could not be created or started"
		if f.message != "" {
			message = f.message
		}
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.RolloutCreateFailed,
			Message:  message,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     next,
		}
	}
}

// scope returns the scope of the errors of the run.
func (r *run) scope() exit.Scope {
	return exit.Scope{Server: r.server.Name, Service: r.target.Name, Release: r.release, Operation: r.server.Operation}
}

// again returns the next actions after a failure that left what is served
// as it was: the kept log tail of the failed container, where one was
// kept, and the next deployment.
func (r *run) again() []exit.Action {
	var next []exit.Action
	if len(r.out.KeptLogs) > 0 {
		next = append(next, exit.Action{Action: "read the kept log tail of the removed container", Command: "starshift logs " + r.target.Name + " --kept"})
	}
	return append(next, exit.Action{Action: "correct the cause and deploy again", Command: "starshift deploy"})
}

// withoutContainer returns the next actions for a service that a
// stop-first replacement left without a container: the three commands
// that the message must name (design, section 12, item 12).
func (r *run) withoutContainer() []exit.Action {
	var next []exit.Action
	if len(r.out.KeptLogs) > 0 {
		next = append(next, exit.Action{Action: "read the kept log tail of the removed container", Command: "starshift logs " + r.target.Name + " --kept"})
	}
	return append(next,
		exit.Action{Action: "create a container of the recorded release", Command: "starshift service start " + r.target.Name},
		exit.Action{Action: "or return to the previous release", Command: "starshift rollback"},
		exit.Action{Action: "or continue the interrupted replacement", Command: "starshift recover --resume"},
	)
}

// removeFirst returns the next actions after a removal that was not
// confirmed.
func removeFirst() []exit.Action {
	return []exit.Action{
		{Action: "see what the server holds", Command: "starshift status"},
		{Action: "run the command again: it removes the container first"},
	}
}
