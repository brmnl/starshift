package hook

import (
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The error of an entry that failed or timed out names the hook point,
// the entry, its exit status or timed_out, and its duration, and has the
// class that the command states. Every other status has no error.
//
// Spec: HKS-012
func TestResult_Failure(t *testing.T) {
	tests := []struct {
		name   string
		result Result
		code   exit.Code
		// message is the whole message of the error.
		message string
	}{
		{
			name:    "exit_status",
			result:  Result{Point: PostBuild, Entry: "scan", Status: StatusFailed, Exited: true, ExitStatus: 2, Duration: 3*time.Second + 400*time.Millisecond},
			code:    exit.HookFailed,
			message: "the entry scan of the hook point post-build failed: it ended with the exit status 2 after 3s",
		},
		{
			name:    "signal",
			result:  Result{Point: PreDeploy, Entry: "pre-deploy[2]", Status: StatusFailed, Signal: syscall.SIGKILL, Duration: 250 * time.Millisecond},
			code:    exit.HookFailed,
			message: "the entry pre-deploy[2] of the hook point pre-deploy failed: it was ended by the signal 9 after 250ms",
		},
		{
			name:    "not_started",
			result:  Result{Point: PreBuild, Entry: "pre-build[1]", Status: StatusFailed, Cause: "the entry could not be started: no such file or directory"},
			code:    exit.HookFailed,
			message: "the entry pre-build[1] of the hook point pre-build failed: it did not run",
		},
		{
			name:    "timeout_of_the_entry",
			result:  Result{Point: PreDeploy, Entry: "wait", Status: StatusTimedOut, Timeout: 5 * time.Second, Duration: 5*time.Second + 20*time.Millisecond},
			code:    exit.HookTimedOut,
			message: "the entry wait of the hook point pre-deploy is timed_out: it was ended after 5s by its timeout of 5s",
		},
		{
			name: "limit_of_the_caller",
			result: Result{
				Point: Finally, Entry: "notify", Status: StatusTimedOut, Timeout: time.Minute, Duration: 12 * time.Second,
				Limit: "the limit of 5m for the hook points on-failure and finally",
			},
			code:    exit.HookTimedOut,
			message: "the entry notify of the hook point finally is timed_out: it was ended after 12s by the limit of 5m for the hook points on-failure and finally, before its timeout of 1m had passed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The classes of the table of HKS-012.
			for _, class := range []exit.Class{exit.Failed, exit.Partial, exit.LiveWithFailures} {
				failure := tt.result.Failure(class)
				checkFailure(t, failure, tt.code, class)
				if failure.Message != tt.message {
					t.Errorf("message:\n got %q\nwant %q", failure.Message, tt.message)
				}
				if tt.result.Cause != "" && failure.Cause != tt.result.Cause {
					t.Errorf("cause: got %q, want the cause of the result, %q", failure.Cause, tt.result.Cause)
				}
			}
		})
	}
	for _, status := range []Status{StatusSucceeded, StatusCancelled, StatusSkipped, StatusNotRun, StatusAlreadyCompleted, StatusUnknown} {
		t.Run(string(status), func(t *testing.T) {
			if failure := (Result{Point: PreBuild, Entry: "check", Status: status}).Failure(exit.Failed); failure != nil {
				t.Errorf("Failure of an entry with the status %s: got %v, want none", status, failure)
			}
		})
	}
}

// The words of the statuses are those of the table of HKS-016.
//
// Spec: HKS-016
func TestStatus_Words(t *testing.T) {
	want := map[Status]string{
		StatusSucceeded: "succeeded", StatusFailed: "failed", StatusTimedOut: "timed_out", StatusCancelled: "cancelled",
		StatusSkipped: "skipped", StatusNotRun: "not_run", StatusAlreadyCompleted: "already_completed", StatusUnknown: "unknown",
	}
	if len(want) != 8 {
		t.Fatalf("statuses in the test: got %d, want the 8 of HKS-016", len(want))
	}
	for status, word := range want {
		if string(status) != word {
			t.Errorf("status: got %q, want %q", status, word)
		}
	}
}

// A hook point has succeeded when the command may continue past it.
//
// Spec: HKS-011
func TestPointResult(t *testing.T) {
	of := func(statuses ...Status) PointResult {
		result := PointResult{Point: PreSwitch}
		for i, status := range statuses {
			result.Entries = append(result.Entries, Result{Point: PreSwitch, Entry: string(rune('a' + i)), Status: status})
		}
		return result
	}
	tests := []struct {
		name      string
		result    PointResult
		succeeded bool
		// stopped is the entry that stopped the hook point, or empty.
		stopped string
	}{
		{name: "no_entries", result: of(), succeeded: true},
		{name: "all_succeeded", result: of(StatusSucceeded, StatusSucceeded), succeeded: true},
		{name: "skipped_and_completed_before", result: of(StatusAlreadyCompleted, StatusSkipped, StatusSucceeded), succeeded: true},
		{name: "failed", result: of(StatusSucceeded, StatusFailed, StatusNotRun), stopped: "b"},
		{name: "timed_out", result: of(StatusTimedOut, StatusNotRun), stopped: "a"},
		{name: "cancelled", result: of(StatusSucceeded, StatusSucceeded, StatusCancelled), stopped: "c"},
		{name: "not_run_without_a_failure", result: of(StatusSucceeded, StatusNotRun)},
		{name: "unknown_outcome", result: of(StatusAlreadyCompleted, StatusUnknown, StatusNotRun)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.result.Succeeded(); got != tt.succeeded {
				t.Errorf("Succeeded: got %t, want %t", got, tt.succeeded)
			}
			stopped, found := tt.result.Stopped()
			if found != (tt.stopped != "") || stopped.Entry != tt.stopped {
				t.Errorf("Stopped: got the entry %q and %t, want %q", stopped.Entry, found, tt.stopped)
			}
		})
	}
}

// Spec: HKS-012
func TestSpanOf(t *testing.T) {
	tests := []struct {
		span time.Duration
		want string
	}{
		{span: 0, want: "0s"},
		{span: 400 * time.Microsecond, want: "0s"},
		{span: 250*time.Millisecond + 600*time.Microsecond, want: "251ms"},
		{span: time.Second, want: "1s"},
		{span: 3*time.Second + 400*time.Millisecond, want: "3s"},
		{span: 3*time.Second + 500*time.Millisecond, want: "4s"},
		{span: 10 * time.Minute, want: "10m"},
		{span: time.Hour + 2*time.Minute + 3*time.Second, want: "1h2m3s"},
	}
	for _, tt := range tests {
		if got := spanOf(tt.span); got != tt.want {
			t.Errorf("spanOf(%s): got %q, want %q", tt.span, got, tt.want)
		}
	}
}
