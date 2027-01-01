package operation

import (
	"errors"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// The outcomes of a server, in short.
const (
	succeeded = output.ServerSucceeded
	unchanged = output.ServerUnchanged
	failed    = output.ServerFailed
	partial   = output.ServerPartial
	unstarted = output.ServerNotStarted
	unknown   = output.ServerUnknown
)

// The exit class follows from the outcomes of all targeted servers and
// from what the command had changed when it stopped: every row of the
// table of CLI-029 that a deployment of application services can reach,
// with every outcome of REL-034.
//
// Spec: REL-034, CLI-029, CLI-028, REL-031, CLI-032
func TestClassOf(t *testing.T) {
	tests := []struct {
		name     string
		outcomes []output.ServerOutcome
		// changed and later are what the command had done, and first is
		// the class of the error because of which it ended early.
		changed, later bool
		// stateful states that a stateful service was created.
		stateful bool
		first    exit.Class
		signal   stop.Signal
		want     exit.Class
	}{
		// Row 7: the command completed its work.
		{name: "every_server_succeeded", outcomes: []output.ServerOutcome{succeeded, succeeded}, changed: true, want: exit.Success},
		// Case CLI-029-18.
		{name: "every_server_unchanged", outcomes: []output.ServerOutcome{unchanged, unchanged}, want: exit.Success},
		{name: "unchanged_and_succeeded", outcomes: []output.ServerOutcome{unchanged, succeeded}, changed: true, want: exit.Success},

		// Row 1: a server is partial or unknown.
		{name: "partial_server", outcomes: []output.ServerOutcome{partial}, changed: true, want: exit.Partial},
		// Case CLI-029-3.
		{name: "succeeded_and_partial", outcomes: []output.ServerOutcome{succeeded, partial}, changed: true, want: exit.Partial},
		{name: "unknown_server", outcomes: []output.ServerOutcome{unknown}, changed: true, want: exit.Partial},
		{name: "unknown_and_not_started", outcomes: []output.ServerOutcome{unstarted, unknown, unstarted}, changed: true, want: exit.Partial},
		// Row 1: the command left the targeted servers on different
		// releases. Cases CLI-029-1, REL-028-1 and REL-034-1.
		{name: "succeeded_failed_and_not_started", outcomes: []output.ServerOutcome{succeeded, failed, unstarted}, changed: true, want: exit.Partial},
		{name: "succeeded_and_failed", outcomes: []output.ServerOutcome{succeeded, failed}, changed: true, want: exit.Partial},
		{name: "succeeded_and_not_started", outcomes: []output.ServerOutcome{succeeded, unstarted}, changed: true, want: exit.Partial},
		// Case REL-034-3: a later step failed on the server that
		// succeeded, and another server failed.
		{name: "later_step_and_a_failed_server", outcomes: []output.ServerOutcome{succeeded, failed}, changed: true, later: true, want: exit.Partial},

		// Row 2: a stateful service was created, and the command failed
		// before every targeted server served the release.
		{name: "stateful_service_created_and_a_failed_server", outcomes: []output.ServerOutcome{failed, unstarted}, changed: true, stateful: true, want: exit.Partial},
		{name: "stateful_service_created_and_nothing_started", outcomes: []output.ServerOutcome{unstarted}, changed: true, stateful: true, want: exit.Partial},
		{name: "stateful_service_created_and_every_server_succeeded", outcomes: []output.ServerOutcome{succeeded}, changed: true, stateful: true, want: exit.Success},

		// Row 3: every targeted server serves the release, and a later
		// step failed. Cases CLI-029-8 and REL-031-4.
		{name: "later_step_after_every_server_succeeded", outcomes: []output.ServerOutcome{succeeded, succeeded}, changed: true, later: true, want: exit.LiveWithFailures},
		{name: "later_step_with_an_unchanged_server", outcomes: []output.ServerOutcome{unchanged, succeeded}, changed: true, later: true, want: exit.LiveWithFailures},
		// A deployment with nothing to change whose end entry is missing.
		{name: "later_step_after_nothing_changed", outcomes: []output.ServerOutcome{unchanged}, later: true, want: exit.LiveWithFailures},

		// Row 6: the command failed, and nothing that is served changed.
		// Case CLI-029-2.
		{name: "failed_and_not_started", outcomes: []output.ServerOutcome{failed, unstarted}, changed: true, want: exit.Failed},
		{name: "failed_server", outcomes: []output.ServerOutcome{failed}, changed: true, want: exit.Failed},
		{name: "unchanged_and_failed", outcomes: []output.ServerOutcome{unchanged, failed}, changed: true, want: exit.Failed},
		// The records were written and closed as not started.
		{name: "not_started_after_the_prepare_phase", outcomes: []output.ServerOutcome{unstarted, unstarted}, changed: true, first: exit.Refused, want: exit.Failed},
		// A failure before anything changed, such as a start entry that
		// cannot be appended.
		{name: "failure_before_any_change", outcomes: []output.ServerOutcome{unstarted, unstarted}, first: exit.Failed, want: exit.Failed},
		// Row 6: a refusal before any change. Case CLI-028-2.
		{name: "refusal_before_any_change", outcomes: []output.ServerOutcome{unstarted, unstarted}, first: exit.Refused, want: exit.Refused},
		{name: "refusal_with_an_unchanged_server", outcomes: []output.ServerOutcome{unchanged, unstarted}, first: exit.Refused, want: exit.Refused},
		// An order of the servers that no batch size satisfies is found
		// when the plan is computed: the configuration is not valid.
		{name: "invalid_configuration_before_any_change", outcomes: []output.ServerOutcome{unstarted, unstarted}, first: exit.InvalidConfiguration, want: exit.InvalidConfiguration},
		{name: "failed_servers_whatever_the_first_error", outcomes: []output.ServerOutcome{failed, unstarted}, changed: true, first: exit.Refused, want: exit.Failed},

		// A command that a signal ended has the class of the signal,
		// whatever the servers hold.
		{name: "interrupt", outcomes: []output.ServerOutcome{succeeded, failed, unstarted}, changed: true, signal: stop.Interrupt, want: exit.Interrupted},
		{name: "termination", outcomes: []output.ServerOutcome{succeeded, partial}, changed: true, signal: stop.Terminate, want: exit.Terminated},
		{name: "hangup", outcomes: []output.ServerOutcome{unstarted}, signal: stop.Hangup, want: exit.Terminated},
		{name: "interrupt_after_every_server_succeeded", outcomes: []output.ServerOutcome{succeeded}, changed: true, later: true, signal: stop.Interrupt, want: exit.Interrupted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classOf(tt.outcomes, tt.changed, tt.stateful, tt.first, tt.later, tt.signal); got != tt.want {
				t.Errorf("classOf(%v, changed %t, first error %d, later %t, %s): got %d, want %d", tt.outcomes, tt.changed, tt.first, tt.later, tt.signal, got, tt.want)
			}
		})
	}
}

// What is being served after a deployment follows from the outcomes of
// its servers.
//
// Spec: CLI-023, CLI-032
func TestStateAfter(t *testing.T) {
	tests := []struct {
		name     string
		outcomes []output.ServerOutcome
		stateful bool
		want     output.StateAfter
	}{
		{name: "every_change_made", outcomes: []output.ServerOutcome{succeeded, succeeded}, want: output.AfterChanged},
		{name: "every_change_made_beside_an_unchanged_server", outcomes: []output.ServerOutcome{unchanged, succeeded}, want: output.AfterChanged},
		{name: "nothing_to_change", outcomes: []output.ServerOutcome{unchanged, unchanged}, want: output.AfterUnchanged},
		// Case CLI-023-1.
		{name: "failed_before_a_service_was_made_current", outcomes: []output.ServerOutcome{failed, unstarted}, want: output.AfterUnchanged},
		{name: "not_started", outcomes: []output.ServerOutcome{unstarted, unstarted}, want: output.AfterUnchanged},
		{name: "unchanged_and_failed", outcomes: []output.ServerOutcome{unchanged, failed}, want: output.AfterUnchanged},
		// Case CLI-032-3.
		{name: "some_servers_reached_the_release", outcomes: []output.ServerOutcome{succeeded, unstarted}, want: output.AfterPartial},
		{name: "succeeded_and_failed", outcomes: []output.ServerOutcome{succeeded, failed, unstarted}, want: output.AfterPartial},
		{name: "partial_server", outcomes: []output.ServerOutcome{partial, unstarted}, want: output.AfterPartial},
		{name: "succeeded_and_partial", outcomes: []output.ServerOutcome{succeeded, partial}, want: output.AfterPartial},
		{name: "stateful_service_created_and_a_failed_server", outcomes: []output.ServerOutcome{failed, unstarted}, stateful: true, want: output.AfterPartial},
		{name: "stateful_service_created", outcomes: []output.ServerOutcome{succeeded}, stateful: true, want: output.AfterChanged},
		// Case CLI-023-4.
		{name: "unknown_server", outcomes: []output.ServerOutcome{succeeded, unknown}, want: output.AfterUnknown},
		{name: "unknown_and_partial", outcomes: []output.ServerOutcome{partial, unknown}, want: output.AfterUnknown},
		{name: "no_server", want: output.AfterUnchanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := stateAfter(tt.outcomes, tt.stateful); got != tt.want {
				t.Errorf("stateAfter(%v): got %s, want %s", tt.outcomes, got, tt.want)
			}
		})
	}
}

// The outcome of the command in its JSON document goes with its exit
// class, with the three distinctions of CLI-023.
//
// Spec: CLI-023
func TestOutcomeOf(t *testing.T) {
	tests := []struct {
		name     string
		class    exit.Class
		outcomes []output.ServerOutcome
		declined bool
		want     output.Outcome
	}{
		{name: "succeeded", class: exit.Success, outcomes: []output.ServerOutcome{unchanged, succeeded}, want: output.OutcomeSucceeded},
		{name: "unchanged", class: exit.Success, outcomes: []output.ServerOutcome{unchanged, unchanged}, want: output.OutcomeUnchanged},
		{name: "failed", class: exit.Failed, outcomes: []output.ServerOutcome{failed}, want: output.OutcomeFailed},
		{name: "refused", class: exit.Refused, outcomes: []output.ServerOutcome{unstarted}, want: output.OutcomeRefused},
		{name: "declined", class: exit.Refused, outcomes: []output.ServerOutcome{unstarted}, declined: true, want: output.OutcomeDeclined},
		{name: "partial", class: exit.Partial, outcomes: []output.ServerOutcome{succeeded, failed}, want: output.OutcomePartial},
		{name: "unknown", class: exit.Partial, outcomes: []output.ServerOutcome{succeeded, unknown}, want: output.OutcomeUnknown},
		{name: "live_with_failures", class: exit.LiveWithFailures, outcomes: []output.ServerOutcome{succeeded}, want: output.OutcomeLiveWithFailures},
		{name: "interrupted", class: exit.Interrupted, outcomes: []output.ServerOutcome{succeeded, unknown}, want: output.OutcomeInterrupted},
		{name: "terminated", class: exit.Terminated, outcomes: []output.ServerOutcome{unstarted}, want: output.OutcomeInterrupted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outcomeOf(tt.class, tt.outcomes, tt.declined); got != tt.want {
				t.Errorf("outcomeOf(%d, %v, %t): got %s, want %s", tt.class, tt.outcomes, tt.declined, got, tt.want)
			}
		})
	}
}

// The error with which the command ends carries the exit class of the
// command, and wraps the error because of which the operation ended: the
// first one with that class, otherwise the first one, which keeps its
// own class.
//
// Spec: CLI-029, CLI-028
func TestResult_Err(t *testing.T) {
	notReady := &exit.StructuredError{Class: exit.Failed, Code: exit.RolloutNotReady, Message: "the new container of web did not become ready"}
	lost := &exit.StructuredError{Class: exit.Partial, Code: exit.ServerLost, Message: "the connection to web2 is lost"}
	tests := []struct {
		name   string
		result Result
		// want is the error that the error of the command wraps, or nil
		// for no error.
		want *exit.StructuredError
	}{
		{name: "succeeded", result: Result{Class: exit.Success}},
		{name: "error_with_the_class_of_the_command", result: Result{Class: exit.Failed, Errors: []*exit.StructuredError{notReady}}, want: notReady},
		// Servers that were left on different releases: the class of the
		// command is 5, and its error keeps the class 1.
		{name: "class_from_the_outcomes_of_the_servers", result: Result{Class: exit.Partial, Errors: []*exit.StructuredError{notReady}}, want: notReady},
		{name: "first_error_with_the_class", result: Result{Class: exit.Partial, Errors: []*exit.StructuredError{notReady, lost}}, want: lost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.result.Err()
			if tt.want == nil {
				if err != nil {
					t.Errorf("Err: got %v, want no error", err)
				}
				return
			}
			var wrapped *exit.StructuredError
			if !errors.As(err, &wrapped) || wrapped != tt.want {
				t.Errorf("Err: got %v, want an error that wraps %v", err, tt.want)
			}
			if got := exit.ClassOf(err); got != tt.result.Class {
				t.Errorf("class of the error: got %d, want %d", got, tt.result.Class)
			}
			if wrapped != nil && wrapped.Class != tt.want.Class {
				t.Errorf("class of the wrapped error: got %d, want its own class %d", wrapped.Class, tt.want.Class)
			}
		})
	}
}

// When the targeted servers do not all have the same current release
// afterwards, the report prints the deployment that continues the
// release on the servers that did not reach it, and the rollback, with
// its release identifier, that returns the servers that reached it.
// After a rollback, the command that brings the other servers to the
// release is the rollback with the identifier of its target.
//
// Spec: REL-035, REL-037, REL-038
func TestSettle(t *testing.T) {
	const earlier = "20261201-090000-0a1b2c3d"
	on := func(name string, outcome output.ServerOutcome, before, current string) Server {
		return Server{Name: name, Outcome: outcome, Before: before, Current: current}
	}
	tests := []struct {
		name        string
		release     string
		environment string
		servers     []Server
		rollback    bool
		mixed       bool
		want        []string
	}{
		{
			// A rollback from the second release to the first one reached
			// web1 and failed on web2.
			name: "rollback_that_reached_one_server", release: releaseOne, rollback: true,
			servers: []Server{on(web1, succeeded, releaseTwo, releaseOne), on(web2, failed, releaseTwo, releaseTwo)},
			mixed:   true,
			want: []string{
				"starshift rollback " + releaseOne + " --servers web2",
				"starshift rollback " + releaseTwo + " --servers web1",
			},
		},
		{
			// Case REL-035-1.
			name: "succeeded_and_failed", release: releaseTwo,
			servers: []Server{on(web1, succeeded, releaseOne, releaseTwo), on(web2, failed, releaseOne, releaseOne)},
			mixed:   true,
			want: []string{
				"starshift deploy --version " + versionTwo + " --servers web2",
				"starshift rollback " + releaseOne + " --servers web1",
			},
		},
		{
			name: "several_servers_on_each_side", release: releaseTwo,
			servers: []Server{
				on(web1, succeeded, releaseOne, releaseTwo), on(web2, succeeded, releaseOne, releaseTwo),
				on(web3, failed, releaseOne, releaseOne), on("web4", unstarted, releaseOne, releaseOne),
			},
			mixed: true,
			want: []string{
				"starshift deploy --version " + versionTwo + " --servers web3,web4",
				"starshift rollback " + releaseOne + " --servers web1,web2",
			},
		},
		{
			// The servers that reached the release had different releases
			// before: each release has its own rollback.
			name: "different_releases_before", release: releaseTwo,
			servers: []Server{
				on(web1, succeeded, releaseOne, releaseTwo), on(web2, succeeded, earlier, releaseTwo), on(web3, failed, releaseOne, releaseOne),
			},
			mixed: true,
			want: []string{
				"starshift deploy --version " + versionTwo + " --servers web3",
				"starshift rollback " + releaseOne + " --servers web1",
				"starshift rollback " + earlier + " --servers web2",
			},
		},
		{
			// A first deployment has no release to return to.
			name: "first_deployment", release: releaseOne,
			servers: []Server{on(web1, succeeded, "", releaseOne), on(web2, failed, "", "")},
			mixed:   true,
			want:    []string{"starshift deploy --version " + versionTwo + " --servers web2"},
		},
		{
			name: "server_whose_release_is_not_known", release: releaseTwo,
			servers: []Server{on(web1, succeeded, releaseOne, releaseTwo), {Name: web2, Outcome: unknown, Before: releaseOne, CurrentUnknown: true}},
			mixed:   true,
			want: []string{
				"starshift deploy --version " + versionTwo + " --servers web2",
				"starshift rollback " + releaseOne + " --servers web1",
			},
		},
		{
			// An unchanged server ran the release before: it is not
			// returned.
			name: "unchanged_server", release: releaseTwo,
			servers: []Server{on(web1, unchanged, releaseTwo, releaseTwo), on(web2, failed, releaseOne, releaseOne)},
			mixed:   true,
			want:    []string{"starshift deploy --version " + versionTwo + " --servers web2"},
		},
		{
			name: "named_environment", release: releaseTwo, environment: "staging",
			servers: []Server{on(web1, succeeded, releaseOne, releaseTwo), on(web2, failed, releaseOne, releaseOne)},
			mixed:   true,
			want: []string{
				"starshift deploy --environment staging --version " + versionTwo + " --servers web2",
				"starshift rollback " + releaseOne + " --environment staging --servers web1",
			},
		},
		{
			name: "every_server_on_the_release", release: releaseTwo,
			servers: []Server{on(web1, succeeded, releaseOne, releaseTwo), on(web2, unchanged, releaseTwo, releaseTwo)},
		},
		{
			name: "no_server_reached_the_release", release: releaseTwo,
			servers: []Server{on(web1, failed, releaseOne, releaseOne), on(web2, unstarted, releaseOne, releaseOne)},
		},
		{
			name:    "release_not_decided",
			servers: []Server{on(web1, unstarted, "", ""), on(web2, unstarted, "", "")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mixed, next := settle(tt.release, versionTwo, tt.environment, tt.servers, tt.rollback)
			var commands []string
			for _, action := range next {
				commands = append(commands, action.Command)
				if action.Action == "" {
					t.Errorf("next action: got no sentence for %q, want one", action.Command)
				}
			}
			if mixed != tt.mixed || strings.Join(commands, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("settle: got mixed %t with\n%s\nwant mixed %t with\n%s", mixed, strings.Join(commands, "\n"), tt.mixed, strings.Join(tt.want, "\n"))
			}
		})
	}
}

// The outcome of a service follows from its result in the release
// record. A service without a result was being handled when its server
// was lost: its outcome is unknown, not failed.
//
// Spec: CLI-023, REL-035
func TestServiceOutcome(t *testing.T) {
	tests := []struct {
		result string
		want   output.ServiceOutcome
	}{
		{result: state.ResultDone, want: output.ServiceDone},
		{result: state.ResultStopped, want: output.ServiceStopped},
		{result: state.ResultNotStarted, want: output.ServiceNotStarted},
		{result: state.ResultFailed, want: output.ServiceFailed},
		// Case CLI-023-8.
		{result: "", want: output.ServiceUnknown},
	}
	for _, tt := range tests {
		if got := serviceOutcome(tt.result); got != tt.want {
			t.Errorf("serviceOutcome(%q): got %s, want %s", tt.result, got, tt.want)
		}
	}
}
