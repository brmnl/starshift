package hook

import (
	"strconv"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
)

// Status is the status of an entry in the result of a command (HKS-016).
type Status string

// The statuses of an entry. A Runner gives the first four and
// StatusNotRun; the others belong to the parts of a command that decide
// whether an entry runs.
const (
	// StatusSucceeded: the entry ended with the exit status 0.
	StatusSucceeded Status = "succeeded"
	// StatusFailed: the entry ended with another exit status, was ended
	// by a signal that starshift did not send, or could not be started.
	StatusFailed Status = "failed"
	// StatusTimedOut: the entry was ended at its timeout, or at a time
	// limit of the caller.
	StatusTimedOut Status = "timed_out"
	// StatusCancelled: the entry was ended because of a signal to
	// starshift.
	StatusCancelled Status = "cancelled"
	// StatusSkipped: the entry did not run because of --skip-hook.
	StatusSkipped Status = "skipped"
	// StatusNotRun: the entry did not run because an earlier entry did
	// not succeed, a time limit was reached or the command was
	// interrupted.
	StatusNotRun Status = "not_run"
	// StatusAlreadyCompleted: the entry did not run because it is
	// recorded as completed for the release.
	StatusAlreadyCompleted Status = "already_completed"
	// StatusUnknown: the outcome of the entry could not be observed.
	StatusUnknown Status = "unknown"
)

// Result is the result of one entry of a hook point. It holds nothing
// that the entry wrote and no value of a secret.
type Result struct {
	// Point is the hook point, and Entry the identifier of the entry.
	Point Point
	Entry string
	// In states where the entry runs: InLocal or InRelease.
	In string
	// Status is the status of the entry.
	Status Status
	// Exited states that the shell of the entry ended with an exit
	// status, and ExitStatus is then that status. It can be set for an
	// entry that was ended: a shell that handles SIGTERM ends with a
	// status of its own.
	Exited     bool
	ExitStatus int
	// Signal is the signal that ended the shell of the entry, and 0 for a
	// shell that ended with an exit status or did not run. For an entry
	// that was ended it tells whether SIGTERM was enough.
	Signal syscall.Signal
	// Timeout is the timeout of the entry.
	Timeout time.Duration
	// Limit names the time limit of the caller that ended an entry with
	// StatusTimedOut before its own timeout had passed. It is empty when
	// the timeout of the entry applied.
	Limit string
	// Started is the time at which the entry started, and Duration the
	// time until it had ended. Both are zero for an entry with
	// StatusNotRun.
	Started  time.Time
	Duration time.Duration
	// Cause states why an entry with StatusFailed did not run to an exit
	// status: why it was not started. It is empty otherwise.
	Cause string
}

// PointResult is the result of one hook point: the result of each of its
// entries, in the order of the list.
type PointResult struct {
	Point   Point
	Entries []Result
}

// Succeeded reports whether the command may continue past the hook
// point: no entry failed, timed out or was cancelled, none has an unknown
// outcome and none was left out because of another. A hook point without
// entries has succeeded.
func (p PointResult) Succeeded() bool {
	for _, entry := range p.Entries {
		switch entry.Status {
		case StatusSucceeded, StatusSkipped, StatusAlreadyCompleted:
		default:
			return false
		}
	}
	return true
}

// Stopped returns the result of the entry that stopped the hook point:
// the first one that failed, timed out or was cancelled. It reports false
// when no entry did, which is also the case when the context of the
// caller ended between two entries and the remaining ones did not run.
func (p PointResult) Stopped() (Result, bool) {
	for _, entry := range p.Entries {
		switch entry.Status {
		case StatusFailed, StatusTimedOut, StatusCancelled:
			return entry, true
		}
	}
	return Result{}, false
}

// Failure returns the error of an entry that failed or timed out, as
// HKS-012 states it: it names the hook point, the entry, its exit status
// or timed_out, and its duration. It returns nil for every other status.
//
// class is the exit class that the failure leads to on its own, which
// follows from the hook point and from what the command had changed
// (HKS-012): the command that runs the hook point states it. At the hook
// points on-failure and finally a failure is a warning and no error
// (HKS-013).
func (r Result) Failure(class exit.Class) *exit.StructuredError {
	subject := "the entry " + r.Entry + " of the hook point " + string(r.Point)
	took := spanOf(r.Duration)
	switch r.Status {
	case StatusFailed:
		failure := &exit.StructuredError{
			Class:    class,
			Code:     exit.HookFailed,
			Cause:    "an entry succeeds with the exit status 0",
			Observed: "the entry ran for " + took + " on the operator machine, and no further entry of the hook point ran",
			Next:     []exit.Action{{Action: "correct the command of the entry, or what it needs to run without input and without a terminal, then run the command again"}},
		}
		switch {
		case r.Cause != "":
			failure.Message = subject + " failed: it did not run"
			failure.Cause = r.Cause
			failure.Observed = "the entry did not run, and no further entry of the hook point ran"
		case r.Signal != 0:
			failure.Message = subject + " failed: it was ended by the signal " + strconv.Itoa(int(r.Signal)) + " after " + took
		default:
			failure.Message = subject + " failed: it ended with the exit status " + strconv.Itoa(r.ExitStatus) + " after " + took
		}
		return failure
	case StatusTimedOut:
		limit := "its timeout of " + duration.Format(r.Timeout)
		if r.Limit != "" {
			limit = r.Limit + ", before its timeout of " + duration.Format(r.Timeout) + " had passed"
		}
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.HookTimedOut,
			Message:  subject + " is timed_out: it was ended after " + took + " by " + limit,
			Cause:    "every entry is limited by its timeout; at the limit the entry and the processes that it started receive SIGTERM and, after " + duration.Format(killDelay) + ", SIGKILL",
			Observed: "the entry ran for " + took + " on the operator machine and was ended, and no further entry of the hook point ran",
			Next:     []exit.Action{{Action: "make sure that the entry needs no input and no terminal, or give it a longer timeout, then run the command again"}},
		}
	}
	return nil
}

// spanOf writes the duration of an entry for a message: in whole seconds
// from one second on, and in milliseconds below.
func spanOf(d time.Duration) string {
	if d >= time.Second {
		return duration.Format(d.Round(time.Second))
	}
	return duration.Format(d.Round(time.Millisecond))
}
