package operation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// The boundaries of one server in a deployment over a previous release,
// by their number on that server: the run of TestDeploy_OverAPreviousRelease
// has 48 on each server.
const (
	atStartEntry   = 4  // the start entry of the audit log
	atRecords      = 6  // the listing of the release records
	atPending      = 15 // the pending release record
	atWebStart     = 19 // the start of the new container of web
	atWebReadiness = 20 // the first look at the new container of web
	atWebCurrent   = 23 // the write that makes the new container of web current
	atWorkerMark   = 31 // the point of no return of worker
	atClosed       = 43 // the closing of the release record
	atEndEntry     = 48 // the end entry of the audit log
)

// The boundaries of one server in a first deployment, by their number on
// that server: the run of TestDeploy_FirstDeployment has 42 on each
// server. A server that is not started ends after the two writes of its
// release record, between which its network is created.
const (
	atFirstEndEntry      = 42 // the end entry of the audit log
	atNotStartedEndEntry = 21 // the end entry of a server that was not started
)

// The records of the servers of a first deployment that completed.
const firstCompleted = "1:one:succeeded"

// shopPaused returns shop with a pause between its two batches.
func shopPaused() string {
	return strings.Replace(shop, "  batch_size: 2\n", "  batch_size: 2\n  batch_pause: 30s\n", 1)
}

// expectation is what an interrupted deployment over a previous release
// reports and leaves.
type expectation struct {
	outcomes string
	class    exit.Class
	outcome  output.Outcome
	state    output.StateAfter
	errors   string
	// records and audit are what the servers hold afterwards. A server
	// without an entry is not looked at.
	records map[string]string
	audit   map[string]string
	// again are the outcomes of the same deployment when it runs again,
	// or empty when it is not run again.
	again string
}

// check compares an attempt with what is expected of it.
func (w *world) check(t *testing.T, run attempt, want expectation) {
	t.Helper()
	result := run.result
	if got := outcomes(result); got != want.outcomes {
		t.Errorf("outcomes: got %q, want %q", got, want.outcomes)
	}
	if result.Class != want.class || result.Outcome != want.outcome || result.StateAfter != want.state {
		t.Errorf("result: got the class %d, the outcome %s and the state %s, want %d, %s and %s", result.Class, result.Outcome, result.StateAfter, want.class, want.outcome, want.state)
	}
	if got := codes(result); got != want.errors {
		t.Errorf("errors: got %q, want %q", got, want.errors)
	}
	for name, records := range want.records {
		if got := w.records(name); got != records {
			t.Errorf("records of %s: got %q, want %q", name, got, records)
		}
	}
	for name, entries := range want.audit {
		if got := w.entries(name, 1); got != entries {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, entries)
		}
	}
}

// again runs the same deployment a second time, without an interruption,
// and checks that it completes the release on every server.
func (w *world) again(t *testing.T, want string) {
	t.Helper()
	if want == "" {
		return
	}
	second := w.attempt(t.Context(), 2, w.two(), plain(), nil)
	if got := outcomes(second.result); got != want || second.result.Class != exit.Success || word(second.result.Release) != "two" {
		t.Errorf("second deployment: got %q with the class %d, the release %q and %s, want %q, 0 and the release of the second version", got, second.result.Class, second.result.Release, codes(second.result), want)
	}
	w.settled(releaseTwo)
}

// The records of the servers of a deployment over the first release that
// was not begun, completed, left open and closed as not started.
const (
	untouched  = "1:one:succeeded"
	completed  = "1:one:succeeded 2:two:succeeded"
	leftOpen   = "1:one:succeeded 2:two:pending"
	notStarted = "1:one:succeeded 2:two:failed/not_started"
)

// When the connection to a server is lost, no further change is made
// there. In the lock or preflight phase nothing was changed, and the
// command is refused. From the prepare phase on the server is unknown and
// its pending record stays; the other server of its batch runs to its
// end, and no later batch starts. Running the command again settles it.
//
// Spec: REL-032, REL-025, REL-029, REL-034, REL-037, STA-009, STA-020, STA-021, OPR-027, CLI-023, CLI-029
func TestDeploy_ConnectionLost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		interruption fault.Interruption
		// down is a server that cannot be reached at all.
		down string
		// bare starts from servers on which nothing is deployed.
		bare bool
		want expectation
	}{
		{
			// Case REL-032-1 and CLI-023-4.
			name: "while_a_new_container_waits_for_readiness", interruption: at(fault.LostBefore, web2, atWebReadiness),
			want: expectation{
				outcomes: "web1:succeeded web2:unknown web3:not_started", class: exit.Partial, outcome: output.OutcomeUnknown, state: output.AfterUnknown,
				errors:  "server.lost/5@web2",
				records: map[string]string{web1: completed, web2: leftOpen, web3: notStarted},
				audit: map[string]string{
					web1: "start end:two:succeeded:5",
					web2: "start",
					web3: "start end:two:not_started:5:server.lost",
				},
				again: "web1:unchanged web2:succeeded web3:succeeded",
			},
		},
		{
			name: "while_the_pending_record_is_written", interruption: at(fault.LostAfter, web2, atPending),
			want: expectation{
				outcomes: "web1:not_started web2:unknown web3:not_started", class: exit.Partial, outcome: output.OutcomeUnknown, state: output.AfterUnknown,
				errors:  "server.lost/5@web2",
				records: map[string]string{web1: notStarted, web2: leftOpen, web3: notStarted},
			},
		},
		{
			// Case REL-032-2, on servers that hold nothing yet: no pending
			// record exists on any server.
			name: "in_the_preflight_phase", interruption: at(fault.LostBefore, web2, atRecords), bare: true,
			want: expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
				errors:  "plan.not_observed/4@web2",
				records: map[string]string{web1: "", web2: "", web3: ""},
				audit: map[string]string{
					web1: "start end:not_started:4:plan.not_observed",
					web2: "start",
					web3: "start end:not_started:4:plan.not_observed",
				},
			},
		},
		{
			// Cases REL-025-2 and STA-009-4, on servers that hold nothing
			// yet.
			name: "server_that_cannot_be_reached", down: web3, bare: true,
			want: expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
				errors:  "server.unreachable/4@web3",
				records: map[string]string{web1: "", web2: "", web3: ""},
				audit:   map[string]string{web1: "", web2: "", web3: ""},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			release := w.one()
			if !tt.bare {
				w.deployed()
				release = w.two()
			}
			run := w.attempt(t.Context(), 1, release, tt.interruption, func(_ *Request, reach fleet) {
				if tt.down != "" {
					reach.down[tt.down] = errors.New("ssh: connect to host 203.0.113.13 port 22: no route to host")
				}
			})
			w.check(t, run, tt.want)
			failure := run.result.Errors[0]
			switch {
			case tt.down != "":
				// The message names the server and --servers, and nothing
				// was sent to any server.
				if !strings.Contains(failure.Message, tt.down) || !strings.Contains(failure.Next[1].Action, "--servers") || failure.Scope.Phase != string(output.PhaseLock) {
					t.Errorf("error: got %+v, want the server and --servers in the lock phase", failure)
				}
				for _, name := range w.names {
					if got := run.boundaries(name); got != "" {
						t.Errorf("boundaries of %s: got %q, want none", name, got)
					}
				}
			case run.result.Class == exit.Partial:
				// Case OPR-027-3: the first next action names starshift
				// status, and the report says how the state is settled.
				next := failure.Next
				if next[0].Command != "starshift status" || !strings.Contains(next[1].Command, "starshift deploy") || !strings.Contains(next[2].Command, "starshift rollback") || !strings.Contains(next[3].Command, "starshift recover") {
					t.Errorf("next actions: got %+v, want status first, then the command again, rollback and recover", next)
				}
				// The former containers of the lost server still serve.
				if got := w.serving(web2); !strings.Contains(got, "web:one:running") || !strings.Contains(got, "worker:one:running") {
					t.Errorf("containers of %s: got %q, want the containers of the first release, running", web2, got)
				}
			}
			w.again(t, tt.want.again)
		})
	}
}

// An operation that loses its lock on a server makes no further change
// there and reports the server as unknown, with the exit class 5. A lock
// that is lost before anything was changed refuses the operation, with
// the exit class 4.
//
// Spec: STA-012, REL-032, REL-034, STA-020, STA-021, CLI-029
func TestDeploy_LockLost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		interruption fault.Interruption
		// bare starts from servers on which nothing is deployed.
		bare bool
		want expectation
	}{
		{
			// Case STA-012-2, for a lock that ends during the rollout.
			name: "during_the_rollout", interruption: at(fault.LockLost, web2, atWebCurrent),
			want: expectation{
				outcomes: "web1:succeeded web2:unknown web3:not_started", class: exit.Partial, outcome: output.OutcomeUnknown, state: output.AfterUnknown,
				errors:  "lock.lost/5@web2",
				records: map[string]string{web1: completed, web2: leftOpen, web3: notStarted},
				audit: map[string]string{
					web1: "start end:two:succeeded:5",
					web2: "start end:two:unknown:5:lock.lost",
					web3: "start end:two:not_started:5:lock.lost",
				},
				again: "web1:unchanged web2:succeeded web3:succeeded",
			},
		},
		{
			// Case STA-012-3, on servers that hold nothing yet.
			name: "before_anything_was_changed", interruption: at(fault.LockLost, web2, atStartEntry), bare: true,
			want: expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
				errors:  "lock.lost/4@web2",
				records: map[string]string{web1: "", web2: "", web3: ""},
				audit: map[string]string{
					web1: "start end:one:not_started:4:lock.lost",
					web2: "start end:one:not_started:4:lock.lost",
					web3: "start end:one:not_started:4:lock.lost",
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			release := w.one()
			if !tt.bare {
				w.deployed()
				release = w.two()
			}
			run := w.attempt(t.Context(), 1, release, tt.interruption, nil)
			w.check(t, run, tt.want)
			if next := run.result.Errors[0].Next; next[0].Command != "starshift status" {
				t.Errorf("next actions: got %+v, want starshift status first", next)
			}
			w.again(t, tt.want.again)
		})
	}
}

// A lock that another operation holds on one server refuses the
// deployment before any change: the error names the holder, and the
// locks that were taken on the other servers are released. A freeze
// refuses in the same way, and --lock-wait tries a held lock again.
//
// Spec: STA-009, STA-010, STA-011, REL-029, OPR-027, CLI-028
func TestDeploy_LockHeld(t *testing.T) {
	t.Parallel()
	// other takes the lock of the project and environment on web2 for
	// another operation.
	other := func(t *testing.T, w *world) *lock.Set {
		t.Helper()
		server := w.servers[web2]
		request := lock.Request{
			Operation: operationOf(99), Namespace: w.namespace, Kind: "deploy", Release: releaseOne, Operator: "ben@desk",
			Started: time.Date(2026, time.December, 29, 14, 0, 0, 0, time.UTC), ToolVersion: toolVersion,
		}
		set, err := lock.Take(t.Context(), request, []lock.Server{{Name: web2, Account: account, Runner: server.Runner(), Root: server.Files().Root()}})
		if err != nil {
			t.Fatalf("lock of the other operation: got %v, want the lock", err)
		}
		w.busy = map[string]bool{web2: true}
		return set
	}
	// The servers of these tests hold nothing yet.
	refused := expectation{
		outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Refused, outcome: output.OutcomeRefused, state: output.AfterUnchanged,
		records: map[string]string{web1: "", web2: "", web3: ""},
		audit:   map[string]string{web1: "", web2: "", web3: ""},
	}

	// Cases STA-009-2, REL-029-3, OPR-027-1 and CLI-028-2.
	t.Run("held", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		holder := other(t, w)
		run := w.attempt(t.Context(), 1, w.two(), plain(), nil)
		want := refused
		want.errors = "lock.held/4@web2"
		w.check(t, run, want)
		failure := run.result.Errors[0]
		for _, part := range []string{operationOf(99), "deploy", releaseOne, "ben@desk", "2026-12-29T14:00:00Z"} {
			if !strings.Contains(failure.Cause, part) {
				t.Errorf("cause: got %q, want the holder with %q", failure.Cause, part)
			}
		}
		if !strings.Contains(failure.Observed, "nothing was changed") || failure.Next[1].Command != "starshift lock status" || failure.Scope.Phase != string(output.PhaseLock) {
			t.Errorf("error: got %+v, want nothing changed, starshift lock status and the lock phase", failure)
		}
		// The lock of the other operation is untouched.
		if w.free(web2) || !strings.HasPrefix(w.holder(t.Context(), web2), operationOf(99)) {
			t.Errorf("lock of %s: got a free lock or the holder %q, want the other operation", web2, w.holder(t.Context(), web2))
		}
		if err := holder.Release(t.Context()); err != nil {
			t.Fatalf("release of the other operation: got %v, want no error", err)
		}
		w.busy = nil
		w.locksFree(t.Context())
	})

	// Case STA-010-1: the holder ends while the deployment waits.
	t.Run("held_and_waited_for", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		holder := other(t, w)
		waited := 0
		run := w.attempt(t.Context(), 1, w.two(), plain(), func(request *Request, _ fleet) {
			request.LockWait = 5 * time.Minute
			inner := request.take
			request.take = func(ctx context.Context, r lock.Request, servers []lock.Server) (*lock.Set, error) {
				waiting := r.Waiting
				r.Waiting = func(state lock.Waiting) {
					waiting(state)
					// The other operation ends while this one waits.
					if waited++; waited == 1 {
						if err := holder.Release(context.WithoutCancel(ctx)); err != nil {
							t.Errorf("release of the other operation: got %v, want no error", err)
						}
						w.busy = nil
					}
				}
				return inner(ctx, r, servers)
			}
		})
		if run.result.Class != exit.Success || waited != 1 {
			t.Fatalf("result: got the class %d after %d waits with %s, want 0 after one wait", run.result.Class, waited, codes(run.result))
		}
		// The holder is shown once, with the time that is left.
		shown := ""
		for _, e := range run.events.events {
			if notice, is := e.(output.Notice); is && strings.Contains(notice.Text, "the lock is held on") {
				shown = notice.Text
			}
		}
		for _, part := range []string{web2, "trying again for", operationOf(99), "ben@desk"} {
			if !strings.Contains(shown, part) {
				t.Errorf("notice of the wait: got %q, want %q in it", shown, part)
			}
		}
		w.settled(releaseTwo)
	})

	// Case STA-010-3: a freeze refuses at once, also with --lock-wait.
	t.Run("frozen", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		freeze := `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}`
		w.servers[web1].Files().WriteFile(t, w.namespace.Lock().FreezeFile, []byte(freeze))
		run := w.attempt(t.Context(), 1, w.two(), plain(), func(request *Request, _ fleet) { request.LockWait = 5 * time.Minute })
		want := refused
		want.errors = "lock.frozen/4@web1"
		w.check(t, run, want)
		for _, part := range []string{"ana@laptop", "2026-12-29T09:00:00Z", "database migration window"} {
			if !strings.Contains(run.result.Errors[0].Cause, part) {
				t.Errorf("cause: got %q, want %q in it", run.result.Errors[0].Cause, part)
			}
		}
	})
}

// On the first signal no further batch, server or service begins, the
// service in hand is brought to its end, every server is closed as after
// a failure, and the command ends with the exit class of the signal. A
// signal that arrives when the work has finished changes nothing.
//
// Spec: REL-033, CLI-032, CLI-033, REL-034, REL-035, REL-037, STA-011, STA-020, STA-025, CLI-029
func TestDeploy_Signal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// interruption is a signal after a boundary of a server. Without
		// one, pause lets the signal arrive in the pause between the
		// batches, and before lets it arrive before the operation begins.
		interruption fault.Interruption
		pause        bool
		before       bool
		// bare starts from servers on which nothing is deployed.
		bare bool
		want expectation
		// serving is what web3 serves afterwards.
		serving string
	}{
		{
			// Case CLI-032-3: the servers of the first batch are complete,
			// and the second batch is not started.
			name: "between_the_batches", pause: true,
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:not_started", class: exit.Interrupted, outcome: output.OutcomeInterrupted, state: output.AfterPartial,
				errors:  "interrupted.signal/130",
				records: map[string]string{web1: completed, web2: completed, web3: notStarted},
				audit: map[string]string{
					web1: "start end:two:succeeded:130",
					web3: "start end:two:not_started:130:interrupted.signal",
				},
				again: "web1:unchanged web2:unchanged web3:succeeded",
			},
			serving: "web:one:running worker:one:running",
		},
		{
			// Cases REL-033-1 and CLI-032-2: the new container of web on
			// web3 is not yet current and is removed.
			name: "during_a_service", interruption: at(fault.Signal, web3, atWebStart),
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:failed", class: exit.Interrupted, outcome: output.OutcomeInterrupted, state: output.AfterPartial,
				errors:  "interrupted.signal/130",
				records: map[string]string{web1: completed, web2: completed, web3: "1:one:succeeded 2:two:failed/error"},
				audit:   map[string]string{web3: "start end:two:failed:130:interrupted.signal"},
			},
			serving: "web:one:running worker:one:running",
		},
		{
			// Cases REL-033-2 and CLI-032-5: worker on web3 is past its
			// point of no return and is completed.
			name: "past_the_point_of_no_return", interruption: at(fault.Signal, web3, atWorkerMark),
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:succeeded", class: exit.Interrupted, outcome: output.OutcomeInterrupted, state: output.AfterChanged,
				errors:  "interrupted.signal/130",
				records: map[string]string{web1: completed, web2: completed, web3: completed},
				audit:   map[string]string{web3: "start end:two:succeeded:130"},
				again:   "web1:unchanged web2:unchanged web3:unchanged",
			},
			serving: "web:two:running worker:two:running",
		},
		{
			name: "before_the_operation_begins", before: true,
			want: expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Interrupted, outcome: output.OutcomeInterrupted, state: output.AfterUnchanged,
				errors:  "interrupted.signal/130",
				records: map[string]string{web1: "", web2: "", web3: ""},
				audit:   map[string]string{web1: "", web2: "", web3: ""},
			},
		},
		{
			// Case CLI-032-4, in a first deployment: the work has finished.
			name: "after_the_work_has_finished", interruption: at(fault.Signal, web3, atFirstEndEntry), bare: true,
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:succeeded", class: exit.Success, outcome: output.OutcomeSucceeded, state: output.AfterChanged,
				records: map[string]string{web1: firstCompleted, web2: firstCompleted, web3: firstCompleted},
				audit:   map[string]string{web3: "start end:one:succeeded:0"},
			},
			serving: "web:one:running worker:one:running",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text := shop
			if tt.pause {
				text = shopPaused()
			}
			w := newWorld(t, text)
			ctx, end := context.WithCancelCause(t.Context())
			defer end(nil)
			release := w.one()
			switch {
			case tt.before:
				// The servers hold nothing yet, and nothing reaches them.
				end(&stop.EndError{Signal: stop.Interrupt})
			case !tt.bare:
				w.deployed()
				release = w.two()
			}
			run := w.attempt(ctx, 1, release, tt.interruption, func(request *Request, _ fleet) {
				if tt.pause {
					request.Clock = pausing{Clock: w.clock, before: func(time.Duration) { end(&stop.EndError{Signal: stop.Interrupt}) }}
				}
			})
			w.check(t, run, tt.want)
			if got := w.serving(web3); got != tt.serving {
				t.Errorf("containers of %s: got %q, want %q", web3, got, tt.serving)
			}
			if tt.before {
				for _, name := range w.names {
					if got := run.boundaries(name); got != "" {
						t.Errorf("boundaries of %s: got %q, want none", name, got)
					}
				}
			}
			if tt.pause {
				// Case REL-035-1, after a signal: the report states the
				// mixed state with the two commands.
				var next []string
				for _, action := range run.result.Next {
					next = append(next, action.Command)
				}
				want := "starshift deploy --version " + versionTwo + " --servers web3\nstarshift rollback " + releaseOne + " --servers web1,web2"
				if got := strings.Join(next, "\n"); got != want || !run.result.Mixed {
					t.Errorf("mixed state: got %t with the commands\n%s\nwant true with\n%s", run.result.Mixed, got, want)
				}
			}
			w.again(t, tt.want.again)
		})
	}
}

// A second signal ends the process at once, in the middle of the orderly
// stop. What it leaves is an interrupted run: no lock stays held, and
// running the same command again completes the release.
//
// Spec: CLI-033, REL-033, STA-011, STA-020, STA-021, REL-037
func TestDeploy_SecondSignal(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.deployed()
	w.attempt(t.Context(), 1, w.two(), at(fault.SignalTwice, web3, atWebStart), nil)
	// The first signal arrived when the new container of web on web3 was
	// started, and the process ended before its next request: the
	// container runs as a leftover, and the record is pending.
	if got, want := w.records(web3), leftOpen; got != want {
		t.Errorf("records of %s: got %q, want %q", web3, got, want)
	}
	if got, want := w.serving(web3), "web:one:running web:two:running worker:one:running"; got != want {
		t.Errorf("containers of %s: got %q, want %q", web3, got, want)
	}
	if got, want := w.entries(web3, 1), "start"; got != want {
		t.Errorf("audit entries of %s: got %q, want %q", web3, got, want)
	}
	w.again(t, "web1:unchanged web2:unchanged web3:succeeded")
}

// The limit of --timeout stops the operation as a first signal does. The
// error has the code timeout.invocation and names the phase, and the exit
// class follows from what was changed: 1 when nothing that is served
// changed, 5 when servers were left on different releases, and 6 when
// every server serves the release and a later step was not begun.
//
// Spec: CLI-009, REL-031, REL-034, CLI-029, CLI-032
func TestDeploy_LimitOfTheInvocation(t *testing.T) {
	t.Parallel()
	reason := &stop.EndError{Limit: 10 * time.Minute, LimitText: "10m"}
	tests := []struct {
		name string
		// pause lets the limit be reached in the pause between the
		// batches, closing while the record of web3 is closed, and before
		// before the operation begins.
		pause, closing, before bool
		want                   expectation
		phase                  output.Phase
	}{
		{
			// Case CLI-009-5.
			name: "between_the_batches", pause: true, phase: output.PhaseRollout,
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:not_started", class: exit.Partial, outcome: output.OutcomePartial, state: output.AfterPartial,
				errors:  "timeout.invocation/5",
				records: map[string]string{web1: completed, web2: completed, web3: notStarted},
				audit:   map[string]string{web3: "start end:two:not_started:5:timeout.invocation"},
			},
		},
		{
			// Cases REL-031-3 and CLI-009-4, for the retention of a first
			// deployment: every server serves the release, and a later
			// step is not begun.
			name: "during_a_later_step", closing: true, phase: output.PhaseFinalise,
			want: expectation{
				outcomes: "web1:succeeded web2:succeeded web3:succeeded", class: exit.LiveWithFailures, outcome: output.OutcomeLiveWithFailures, state: output.AfterChanged,
				errors:  "timeout.invocation/6",
				records: map[string]string{web1: firstCompleted, web2: firstCompleted, web3: firstCompleted},
				audit:   map[string]string{web3: "start end:one:succeeded:6"},
			},
		},
		{
			// Case CLI-009-1, for a limit that is reached before a server
			// was changed.
			name: "before_the_operation_begins", before: true, phase: output.PhaseLock,
			want: expectation{
				outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Failed, outcome: output.OutcomeFailed, state: output.AfterUnchanged,
				errors:  "timeout.invocation/1",
				records: map[string]string{web1: "", web2: "", web3: ""},
				audit:   map[string]string{web1: "", web2: "", web3: ""},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text := shop
			if tt.pause {
				text = shopPaused()
			}
			w := newWorld(t, text)
			ctx, end := context.WithCancelCause(t.Context())
			defer end(nil)
			release := w.one()
			switch {
			case tt.before:
				// The servers hold nothing yet, and nothing reaches them.
				end(reason)
			case tt.pause:
				w.deployed()
				release = w.two()
			}
			run := w.attempt(ctx, 1, release, plain(), func(request *Request, reach fleet) {
				if tt.pause {
					request.Clock = pausing{Clock: w.clock, before: func(time.Duration) { end(reason) }}
				}
				if tt.closing {
					// The sixth write on web3 closes its release record:
					// the pending record and two records for each service
					// come before it.
					link := reach.links[web3]
					link.Runner = &counting{Runner: link.Runner, before: func(script string, number int) {
						if script == "state-write" && number == 6 {
							end(reason)
						}
					}}
					reach.links[web3] = link
				}
			})
			w.check(t, run, tt.want)
			failure := run.result.Errors[0]
			if failure.Scope.Phase != string(tt.phase) || !strings.Contains(failure.Cause, "--timeout 10m") {
				t.Errorf("error: got %+v, want the phase %s and the limit in the cause", failure, tt.phase)
			}
			w.again(t, tt.want.again)
		})
	}
}

// The start entry of the audit log is appended on every server before
// the first change, and the end entry when the operation ends there. A
// start entry that cannot be appended ends the operation with the exit
// class 1 before it changes anything. An end entry that cannot be
// appended is a later step: a deployment that had succeeded ends with
// the exit class 6.
//
// Spec: STA-025, REL-031, REL-029, CLI-029
func TestDeploy_AuditLog(t *testing.T) {
	t.Parallel()
	// Case STA-025-3.
	t.Run("start_entry_not_appended", func(t *testing.T) {
		t.Parallel()
		// The servers hold nothing yet. The audit log of web2 cannot be
		// written: a directory has its name.
		w := newWorld(t, shop)
		log := filepath.Join(w.servers[web2].Files().Root(), state.AuditFile)
		if err := os.Mkdir(log, 0o750); err != nil {
			t.Fatalf("create a directory in the place of the audit log: got %v, want no error", err)
		}
		run := w.attempt(t.Context(), 1, w.two(), plain(), nil)
		w.check(t, run, expectation{
			outcomes: "web1:not_started web2:not_started web3:not_started", class: exit.Failed, outcome: output.OutcomeFailed, state: output.AfterUnchanged,
			errors:  "audit.start_failed/1@web2",
			records: map[string]string{web1: "", web2: "", web3: ""},
			audit: map[string]string{
				web1: "start end:not_started:1:audit.start_failed",
				web3: "start end:not_started:1:audit.start_failed",
			},
		})
		for _, name := range w.names {
			if got := w.serving(name); got != "" {
				t.Errorf("containers of %s: got %q, want none", name, got)
			}
		}
		if got, want := run.events.phases(), "lock:failed finalise:done"; got != want {
			t.Errorf("phases: got %q, want %q", got, want)
		}
	})

	t.Run("end_entry_not_appended", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t, shop)
		run := w.attempt(t.Context(), 1, w.one(), at(fault.LostBefore, web2, atFirstEndEntry), nil)
		w.check(t, run, expectation{
			outcomes: "web1:succeeded web2:succeeded web3:succeeded", class: exit.LiveWithFailures, outcome: output.OutcomeLiveWithFailures, state: output.AfterChanged,
			errors:  "audit.end_failed/6@web2",
			records: map[string]string{web1: firstCompleted, web2: firstCompleted, web3: firstCompleted},
			audit:   map[string]string{web1: "start end:one:succeeded:0", web2: "start", web3: "start end:one:succeeded:0"},
		})
		w.settled(releaseOne)
	})

	// An end entry that is missing after a deployment that did not
	// succeed is a warning, and changes no exit class.
	t.Run("end_entry_not_appended_after_a_failure", func(t *testing.T) {
		t.Parallel()
		// A first deployment whose container fails on web1. The server of
		// the second batch is not started.
		w := newWorld(t, shop)
		w.broken(web1, imageOne)
		run := w.attempt(t.Context(), 1, w.one(), at(fault.LostBefore, web3, atNotStartedEndEntry), nil)
		if run.result.Class != exit.Partial || codes(run.result) != "rollout.not_ready/1@web1" {
			t.Errorf("result: got the class %d with %s, want 5 with the failure of web1 only", run.result.Class, codes(run.result))
		}
		warned := false
		for _, e := range run.events.events {
			if warning, is := e.(output.Warned); is && warning.Code == warningEndEntry && warning.Server == web3 {
				warned = true
			}
		}
		if !warned {
			t.Errorf("warnings: got none for the end entry of %s, want one", web3)
		}
	})
}
