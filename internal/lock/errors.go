package lock

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// Failure states why a lock was not taken on one server.
type Failure struct {
	// Server is the name of the server.
	Server string
	// ServerWide is true for the server-wide lock.
	ServerWide bool
	// Err is the cause: a *script.HeldError for a held lock, a
	// *script.FrozenError for a freeze, a *script.StepLockBusyError for a
	// file change of an earlier operation that is still in progress, and
	// any other error for a server that could not be reached or a session
	// that failed.
	Err error
	// Holder is what the holder file states, for a held lock whose holder
	// file can be read.
	Holder *Holder
	// Freeze is what the freeze file states, for a freeze.
	Freeze *Freeze
}

// failureOf returns the failure of one server for the error of its lock
// session.
func failureOf(server string, serverWide bool, err error) Failure {
	failure := Failure{Server: server, ServerWide: serverWide, Err: err}
	var held *script.HeldError
	var frozen *script.FrozenError
	switch {
	case errors.As(err, &held):
		if holder, ok := ParseHolder(held.Holder); ok {
			failure.Holder = &holder
		}
	case errors.As(err, &frozen):
		freeze := ParseFreeze(frozen.Content, frozen.ServerWide)
		failure.Freeze = &freeze
	}
	return failure
}

// The kinds of a failure.
const (
	failedHeld = iota
	failedFrozen
	failedBusy
	failedOther
)

func (f Failure) kind() int {
	var held *script.HeldError
	var frozen *script.FrozenError
	var busy *script.StepLockBusyError
	switch {
	case errors.As(f.Err, &held):
		return failedHeld
	case errors.As(f.Err, &frozen):
		return failedFrozen
	case errors.As(f.Err, &busy):
		return failedBusy
	default:
		return failedOther
	}
}

// describe returns the failure in the words of a message. It repeats data
// from a server only with its control characters replaced.
func (f Failure) describe(stepWait time.Duration) string {
	switch f.kind() {
	case failedHeld:
		if f.Holder == nil {
			return f.Server + ": held; the record of the holder cannot be read"
		}
		return f.Server + ": held by " + f.Holder.describe()
	case failedFrozen:
		return f.Server + ": " + f.Freeze.describe()
	case failedBusy:
		return f.Server + ": the step lock was not obtained within " + seconds(stepWait)
	default:
		return f.Server + ": " + shown(f.Err.Error())
	}
}

// seconds writes a time in whole seconds.
func seconds(d time.Duration) string {
	return strconv.FormatInt(int64(d/time.Second), 10) + "s"
}

// TakeError reports that the locks of an operation were not taken. The
// locks that were taken before are released: the operation holds none and
// has changed nothing.
type TakeError struct {
	// Request is the request that was refused.
	Request Request
	// ServerWide is true when the server-wide lock was not taken, and
	// false for the lock of the project and environment.
	ServerWide bool
	// Failures names every server that refused, in the order of the
	// servers, each with its cause.
	Failures []Failure
	// Waited is the time of --lock-wait that passed without success. It
	// is zero when the operation did not wait.
	Waited time.Duration
	// ReleaseErr states what failed while the locks that were taken were
	// released. It is reported beside the refusal and does not replace it.
	ReleaseErr error
}

// what names the lock.
func (e *TakeError) what() string {
	if e.ServerWide {
		return "the server-wide lock"
	}
	return "the lock of " + e.Request.Namespace.Project() + "/" + e.Request.Namespace.Environment()
}

// servers names the servers that refused.
func (e *TakeError) servers() string {
	names := make([]string, 0, len(e.Failures))
	for _, failure := range e.Failures {
		names = append(names, failure.Server)
	}
	if len(names) > 1 {
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
	return strings.Join(names, "")
}

// onlyHeld reports whether every failure is a held lock: the one case in
// which waiting helps.
func (e *TakeError) onlyHeld() bool {
	for _, failure := range e.Failures {
		if failure.kind() != failedHeld {
			return false
		}
	}
	return true
}

// Error names the lock and the servers.
func (e *TakeError) Error() string {
	return e.what() + " was not taken on " + e.servers()
}

// Unwrap returns the cause of every failure.
func (e *TakeError) Unwrap() []error {
	causes := make([]error, 0, len(e.Failures))
	for _, failure := range e.Failures {
		causes = append(causes, failure.Err)
	}
	return causes
}

// Refusal returns the error with which a command ends that could not take
// its locks: exit class 4, before any change. The code is that of the
// first server that refused, and the cause names every such server: for a
// held lock the holder with operation identifier, command, operator and
// start time, and the release where the holder stated one, for a freeze
// who set it, when and why. A
// structured error of the transport, for a server that cannot be reached,
// is returned as it is.
func (e *TakeError) Refusal() *exit.StructuredError {
	first := e.Failures[0]
	var structured *exit.StructuredError
	if errors.As(first.Err, &structured) {
		return structured
	}
	causes := make([]string, 0, len(e.Failures))
	for _, failure := range e.Failures {
		causes = append(causes, failure.describe(StepLockWait))
	}
	observed := "nothing was changed, and the operation holds no lock"
	if e.ReleaseErr != nil {
		observed = "nothing was changed; a lock that the operation took was not released in an orderly way and becomes free by itself: " + shown(e.ReleaseErr.Error())
	}
	refusal := &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.LockSessionFailed,
		Message:  e.what() + " could not be taken on " + e.servers(),
		Scope:    exit.Scope{Server: first.Server, Operation: e.Request.Operation},
		Cause:    strings.Join(causes, "; "),
		Observed: observed,
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check"},
		},
	}
	switch first.kind() {
	case failedHeld:
		refusal.Code = exit.LockHeld
		refusal.Message = e.what() + " is held on " + e.servers()
		if e.Waited > 0 {
			refusal.Message = e.what() + " is still held on " + e.servers() + " after " + seconds(e.Waited)
		}
		refusal.Next = []exit.Action{
			{Action: "run the command again when the operation has ended, or let it wait with --lock-wait <duration>"},
			{Action: "see who holds the locks", Command: "starshift lock status"},
		}
	case failedFrozen:
		unfreeze := "starshift lock unfreeze"
		if first.Freeze.ServerWide {
			unfreeze += " --server-wide"
		}
		refusal.Code = exit.LockFrozen
		refusal.Message = "a freeze refuses the command on " + e.servers()
		refusal.Next = []exit.Action{
			{Action: "remove the freeze when its reason has ended", Command: unfreeze},
		}
	case failedBusy:
		refusal.Code = exit.LockChangeInProgress
		refusal.Message = "a file change of an earlier operation is still in progress on " + e.servers()
		refusal.Next = []exit.Action{
			{Action: "run the command again; if it is refused again, look on the server for the process that holds the step lock, for example with lslocks"},
		}
	}
	return refusal
}

// LostError reports that the operation has lost a lock on a server. It
// makes no further change on that server and reports the server as
// unknown.
type LostError struct {
	// Server is the name of the server.
	Server string
	// Cause states how the loss was found: a *NoAnswerError, the error of
	// a lock session that ended, the *script.LockLostError of a fixed
	// script, or an error that wraps a *transport.ConnectionLostError for
	// a connection that ended while a fixed script or the start of a lock
	// session was in progress.
	Cause error
}

// Error names the server and the cause.
func (e *LostError) Error() string {
	if e.Cause == nil {
		return "the lock on " + e.Server + " is lost"
	}
	return "the lock on " + e.Server + " is lost: " + shown(e.Cause.Error())
}

// Unwrap returns the cause.
func (e *LostError) Unwrap() error { return e.Cause }

// NoAnswerError reports that a lock session did not answer a heartbeat
// within 20 seconds.
type NoAnswerError struct {
	// After is the time that passed without an answer.
	After time.Duration
}

// Error states the time.
func (e *NoAnswerError) Error() string {
	return "the lock session did not answer a heartbeat within " + seconds(e.After)
}

// NotLockedError reports a changing request to a server on which the
// operation holds no lock. None is sent without the lock.
type NotLockedError struct {
	// Server is the name of the server.
	Server string
}

// Error names the server.
func (e *NotLockedError) Error() string {
	return "the operation holds no lock on " + e.Server
}

// NotCoveredError reports a file change that no lock of the operation on
// the server covers: a file of another project and environment, or a file
// outside the project and environment without the server-wide lock.
type NotCoveredError struct {
	// Server is the name of the server.
	Server string
	// Path is the path of the file, relative to the state directory.
	Path string
}

// Error names the path in quoted form.
func (e *NotCoveredError) Error() string {
	return fmt.Sprintf("no lock that the operation holds on %s covers %q", e.Server, e.Path)
}

// AlreadyHeldError reports a second attempt of one operation to take the
// server-wide lock of a server.
type AlreadyHeldError struct {
	// Server is the name of the server.
	Server string
}

// Error names the server.
func (e *AlreadyHeldError) Error() string {
	return "the operation holds the server-wide lock on " + e.Server + " already"
}

// ReleaseError reports that a lock was not released in an orderly way.
// The kernel has freed the lock, or frees it when its session ends; the
// holder file may still name the operation, which the next operation
// corrects.
type ReleaseError struct {
	// Server is the name of the server.
	Server string
	// ServerWide is true for the server-wide lock.
	ServerWide bool
	// Cause states how the session ended.
	Cause error
}

// Error names the server and the cause.
func (e *ReleaseError) Error() string {
	lock := "the lock"
	if e.ServerWide {
		lock = "the server-wide lock"
	}
	return lock + " on " + e.Server + " was not released in an orderly way: " + shown(e.Cause.Error())
}

// Unwrap returns the cause.
func (e *ReleaseError) Unwrap() error { return e.Cause }

// RequestError reports a request that cannot be used to take a lock.
type RequestError struct {
	// Field is the field of the Request that is not valid.
	Field string
}

// Error names the field.
func (e *RequestError) Error() string {
	return "the request for a lock has no valid " + e.Field
}
