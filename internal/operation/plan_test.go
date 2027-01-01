package operation

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/stop"
)

// answering is a standard input that gives one answer. Before it gives
// the answer, it calls a function of the test: what happens while the
// command waits for the person.
type answering struct {
	answer   string
	meantime func()
	once     sync.Once
	rest     io.Reader
}

func (a *answering) Read(p []byte) (int, error) {
	a.once.Do(func() {
		if a.meantime != nil {
			a.meantime()
		}
		a.rest = strings.NewReader(a.answer)
	})
	return a.rest.Read(p)
}

// The plan is computed under the lock from what the servers hold at that
// moment, and shown. Where a confirmation is needed, the servers are read
// without a lock first, the plan is shown and the question is asked
// before a lock is taken; the plan that is computed under the lock is
// then checked against the one that was shown.
//
// Spec: REL-013, CLI-014, REL-012, REL-029, STA-008, CLI-025
func TestDeploy_Confirmation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// yes is the option --yes, and interactive states that a question
		// can be asked. answer is the answer of the person.
		yes, interactive bool
		answer           string
		// meantime changes a server while the question waits. Without it
		// the deployment is the first one, on servers that hold nothing.
		meantime func(w *world)
		// questions is the number of confirmations that were printed, and
		// asked the number of them that --yes did not answer in advance.
		questions, asked int
		class            exit.Class
		outcome          output.Outcome
		errors           string
		// audit are the entries of web1: none when no lock was taken.
		audit string
		// records are the records of web1 afterwards.
		records string
	}{
		{
			// Case CLI-014-1: the answer lets the command proceed.
			name: "confirmed", interactive: true, answer: "YES\n", questions: 1, asked: 1,
			class: exit.Success, outcome: output.OutcomeSucceeded, audit: "start end:one:succeeded:0", records: firstCompleted,
		},
		{
			// Case CLI-014-6: the impact is printed, and nothing is asked.
			name: "option_yes", yes: true, questions: 1,
			class: exit.Success, outcome: output.OutcomeSucceeded, audit: "start end:one:succeeded:0", records: firstCompleted,
		},
		{
			// Case CLI-014-3: no terminal and no --yes.
			name: "not_interactive", questions: 1, asked: 1,
			class: exit.Refused, outcome: output.OutcomeRefused, errors: "confirmation.required/4",
		},
		{
			// Case CLI-014-2: the return key alone declines.
			name: "declined", interactive: true, answer: "\n", questions: 1, asked: 1,
			class: exit.Refused, outcome: output.OutcomeDeclined, errors: "confirmation.declined/4",
		},
		{
			// Cases CLI-014-8 and REL-013-2: the container of worker on
			// web1 ends while the question waits. Under the lock the plan
			// replaces worker stop-first, which interrupts it and was not
			// shown.
			name: "plan_changed_before_the_lock", interactive: true, answer: "y\n", questions: 1, asked: 1,
			meantime: func(w *world) {
				server := w.servers[web1]
				listed, err := server.ContainerList(w.tb.Context(), map[string]string{deploy.LabelService: worker})
				if err != nil || len(listed) != 1 {
					w.tb.Fatalf("containers of worker: got %v and %v, want one", listed, err)
				}
				if err := server.ContainerKill(w.tb.Context(), listed[0].ID, engine.SignalKill); err != nil {
					w.tb.Fatalf("ContainerKill: got %v, want no error", err)
				}
				server.Clock().Advance(time.Minute)
			},
			class: exit.Refused, outcome: output.OutcomeRefused, errors: "plan.not_confirmed/4",
			audit: "start end:one:not_started:4:plan.not_confirmed", records: untouched,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			// The plan that changes shows the first release again, on
			// servers that hold it: nothing needs to change.
			if tt.meantime != nil {
				w.deployed()
			}
			run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
				request.Confirm, request.Yes = true, tt.yes
				request.Events.(*recorder).interactive = tt.interactive
				input := &answering{answer: tt.answer}
				if tt.meantime != nil {
					input.meantime = func() { tt.meantime(w) }
				}
				request.Answers = input
			})
			result := run.result
			if result.Class != tt.class || result.Outcome != tt.outcome || codes(result) != tt.errors {
				t.Errorf("result: got the class %d, the outcome %s and %q, want %d, %s and %q", result.Class, result.Outcome, codes(result), tt.class, tt.outcome, tt.errors)
			}
			questions := run.events.questions
			asked := 0
			for _, question := range questions {
				if !question.Preset {
					asked++
				}
				// The impact names the project, the servers, and what is
				// removed, interrupted and kept.
				impact := strings.Join(question.Impact, "\n")
				for _, part := range []string{"Project shop", "Servers: web1, web2, web3", "Removed: none", "Interrupted by a stop-first replacement: ", "Kept: "} {
					if !strings.Contains(impact, part) {
						t.Errorf("impact: got %q, want %q in it", impact, part)
					}
				}
			}
			if len(questions) != tt.questions || asked != tt.asked {
				t.Errorf("confirmations: got %d of which %d asked, want %d of which %d asked", len(questions), asked, tt.questions, tt.asked)
			}
			if got := w.entries(web1, 1); got != tt.audit {
				t.Errorf("audit entries of %s: got %q, want %q", web1, got, tt.audit)
			}
			if got := w.records(web1); got != tt.records {
				t.Errorf("records of %s: got %q, want %q", web1, got, tt.records)
			}
			// A plan is shown before the question, and again under the
			// lock.
			plans := 0
			for _, e := range run.events.events {
				if notice, is := e.(output.Notice); is && strings.HasPrefix(notice.Text, "Plan of the deployment") {
					plans++
				}
			}
			want := 1
			if tt.asked > 0 && (tt.class == exit.Success || tt.meantime != nil) {
				want = 2
			}
			if plans != want {
				t.Errorf("plans that were shown: got %d, want %d", plans, want)
			}
			if tt.meantime != nil {
				failure := result.Errors[0]
				if !strings.Contains(failure.Message, "the interruption of worker on web1") || !strings.Contains(failure.Observed, "nothing was changed") {
					t.Errorf("error: got %+v, want the interruption of worker on web1 that was not confirmed, with nothing changed", failure)
				}
				// Nothing was changed: the container that ended is still
				// there, and no container was created.
				if got, want := w.serving(web1), "web:one:running worker:one:exited"; got != want {
					t.Errorf("containers of %s: got %q, want %q", web1, got, want)
				}
			}
		})
	}
}

// waiting is an input that gives no answer: its first read tells the
// test that the question waits, and every read blocks until the test
// ends.
type waiting struct {
	asked chan struct{}
	once  sync.Once
	done  <-chan struct{}
}

func (w *waiting) Read([]byte) (int, error) {
	w.once.Do(func() { close(w.asked) })
	<-w.done
	return 0, io.EOF
}

// A confirmation that waits for its answer is ended by the end of the
// work of the invocation: a signal, or the limit of --timeout. No lock
// was taken, and nothing was changed.
//
// Spec: REL-033, CLI-014, CLI-032
func TestDeploy_ConfirmationEndedWhileItWaits(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name    string
		reason  *stop.EndError
		class   exit.Class
		outcome output.Outcome
		errors  string
	}{
		{
			// Cases REL-033-4 and CLI-032-9.
			name: "signal", reason: &stop.EndError{Signal: stop.Interrupt},
			class: exit.Interrupted, outcome: output.OutcomeInterrupted, errors: "interrupted.signal/130",
		},
		{
			name: "limit_of_the_invocation", reason: &stop.EndError{Limit: 10 * time.Minute, LimitText: "10m"},
			class: exit.Failed, outcome: output.OutcomeFailed, errors: "timeout.invocation/1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			ctx, end := context.WithCancelCause(t.Context())
			defer end(nil)
			done := make(chan struct{})
			defer close(done)
			input := &waiting{asked: make(chan struct{}), done: done}
			// The signal arrives when the question waits for its answer.
			go func() {
				select {
				case <-input.asked:
					end(tt.reason)
				case <-done:
				}
			}()
			run := w.attempt(ctx, 1, w.one(), plain(), func(request *Request, _ fleet) {
				request.Confirm, request.Yes = true, false
				request.Events.(*recorder).interactive = true
				request.Answers = input
			})
			result := run.result
			if result.Class != tt.class || result.Outcome != tt.outcome || codes(result) != tt.errors {
				t.Errorf("result: got the class %d, the outcome %s and %q, want %d, %s and %q", result.Class, result.Outcome, codes(result), tt.class, tt.outcome, tt.errors)
			}
			if got := len(run.events.questions); got != 1 {
				t.Errorf("confirmations: got %d, want the one that waited", got)
			}
			// No lock was taken, so the audit log holds no entry, and no
			// record was written.
			for _, name := range w.names {
				if got := w.entries(name, 1); got != "" {
					t.Errorf("audit entries of %s: got %q, want none", name, got)
				}
				if got := w.records(name); got != "" {
					t.Errorf("records of %s: got %q, want none", name, got)
				}
			}
			for _, server := range result.Servers {
				if server.Outcome != output.ServerNotStarted {
					t.Errorf("outcome of %s: got %s, want not_started", server.Name, server.Outcome)
				}
			}
		})
	}
}

// Without a confirmation to ask for, a deployment without --yes reads
// the servers before the lock and proceeds without a question.
//
// Spec: REL-013, CLI-014
func TestDeploy_NoConfirmationNeeded(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) { request.Yes = false })
	if run.result.Class != exit.Success || len(run.events.questions) != 0 {
		t.Errorf("result: got the class %d with %d confirmations and %s, want 0 without a confirmation", run.result.Class, len(run.events.questions), codes(run.result))
	}
	// Every server is read once more, before its lock is taken and after
	// its engine was asked.
	read := "state-list state-list " + compareSteps + " " + compareSteps
	if got := run.boundaries(web1); !strings.HasPrefix(got, identifySteps+" "+read+" "+auditSteps+" "+checkSteps+" "+read+" ") {
		t.Errorf("boundaries of %s: got %q, want the reading of the server before the start entry and after it", web1, got)
	}
	w.settled(releaseOne)
}

// The configurations of a plan that holds what is not carried out yet.
const (
	// shopHook is shop with a pre-switch entry that runs in a container
	// of the new release.
	shopHook = shop + `hooks:
  pre-switch:
    - {run: bin/migrate, in: release, service: web}
`
	// shopSealed is shop with a service that receives a secret as a
	// file.
	shopSealed = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
services:
  web:
    command: [bin/web]
  worker:
    command: [bin/worker]
    read_only: true
    secrets: [db_password]
`
)

// A plan that holds what this version does not carry out yet is refused
// before anything changes: a service of a later milestone, and hook
// entries. The operation never acts on a service that is not planned.
//
// Spec: REL-013, REL-029, CLI-028
func TestDeploy_PlanThatIsNotBuilt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		text string
		// yes is the option --yes: without it the plan is refused before
		// a lock is taken.
		yes   bool
		cause string
		audit string
	}{
		{
			name: "hook_entries", text: shopHook, yes: true,
			cause: "the pre-switch entry pre-switch[1] runs in a container of the new release, which this version does not hold yet",
			audit: "start end:one:not_started:4:plan.not_built",
		},
		{
			name: "hook_entries_before_the_lock", text: shopHook,
			cause: "the pre-switch entry pre-switch[1] runs in a container of the new release, which this version does not hold yet",
		},
		{
			name: "service_with_a_secret_file", text: shopSealed, yes: true,
			cause: "worker on web1: the service uses the key secrets: secret files of a service with a read-only root filesystem are not planned yet (milestone Release 1)",
			audit: "start end:one:not_started:4:plan.not_built",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, tt.text)
			run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
				request.Yes = tt.yes
				request.Hooks = w.hookRun(w.effective, "deploy", 1, request.Events, nil).hooks
			})
			result := run.result
			if result.Class != exit.Refused || codes(result) != "plan.not_built/4" || result.StateAfter != output.AfterUnchanged {
				t.Fatalf("result: got the class %d, %q and the state %s, want 4, the code plan.not_built and unchanged", result.Class, codes(result), result.StateAfter)
			}
			if failure := result.Errors[0]; !strings.Contains(failure.Cause, tt.cause) || failure.Observed != "nothing was changed" {
				t.Errorf("error: got %+v, want the cause %q and nothing changed", failure, tt.cause)
			}
			// The plan is shown before the refusal.
			shown := false
			for _, e := range run.events.events {
				if notice, is := e.(output.Notice); is && strings.Contains(notice.Text, "Not planned yet:") {
					shown = true
				}
			}
			if !shown {
				t.Errorf("plan: got none before the refusal, want the plan that names what is not planned")
			}
			for _, name := range w.names {
				if got := w.serving(name); got != "" {
					t.Errorf("containers of %s: got %q, want none", name, got)
				}
				if got := w.records(name); got != "" {
					t.Errorf("records of %s: got %q, want none", name, got)
				}
				if got := w.entries(name, 1); got != tt.audit {
					t.Errorf("audit entries of %s: got %q, want %q", name, got, tt.audit)
				}
			}
		})
	}
}

// A request that cannot be run is an internal error: nothing is reached.
//
// Spec: OPR-027
func TestDeploy_RequestThatIsNotValid(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	events := &recorder{}
	request := w.request(1, w.one(), nil, events)
	request.Operation = "not an operation identifier"
	request.Servers = w.direct()
	result := Deploy(t.Context(), request)
	if result.Class != exit.Failed || len(result.Errors) != 1 || result.Errors[0].Code != exit.InternalUnexpected {
		t.Fatalf("result: got the class %d with %s, want 1 with an internal error", result.Class, codes(result))
	}
	if got, want := outcomes(result), "web1:not_started web2:not_started web3:not_started"; got != want {
		t.Errorf("outcomes: got %q, want %q", got, want)
	}
	if failure := result.Errors[0]; !strings.Contains(failure.Cause, "operation identifier") || failure.Observed != "nothing was changed" {
		t.Errorf("error: got %+v, want the cause and nothing changed", failure)
	}
}

// barrier is the engine of a server of the first batch: the creation of
// its first container waits until the other server of the batch has
// reached its own, so that the test passes only when both servers are
// rolled out at the same time.
type barrier struct {
	engine.Engine
	arrive  chan<- string
	proceed <-chan struct{}
	name    string
	once    *sync.Once
}

func (b barrier) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	b.once.Do(func() {
		b.arrive <- b.name
		<-b.proceed
	})
	return b.Engine.ContainerCreate(ctx, spec)
}

// The servers of a batch are rolled out at the same time, each by its
// own run, and a later batch begins when every server of the batch
// before it has ended.
//
// Spec: REL-027, REL-017
func TestDeploy_ServersOfABatchAtTheSameTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	arrive := make(chan string, 2)
	proceed := make(chan struct{})
	reach := w.direct()
	for _, name := range []string{web1, web2} {
		link := reach.links[name]
		link.Engine = barrier{Engine: link.Engine, arrive: arrive, proceed: proceed, name: name, once: &sync.Once{}}
		reach.links[name] = link
	}
	events := &recorder{}
	done := make(chan Result, 1)
	go func() { done <- Deploy(t.Context(), w.request(1, w.one(), reach, events)) }()

	// Both servers of the first batch reach the creation of their first
	// container while the other one waits there.
	var arrived []string
	for range 2 {
		select {
		case name := <-arrive:
			arrived = append(arrived, name)
		case result := <-done:
			t.Fatalf("deployment: got the result %s before both servers of the batch created a container, want both at the same time", outcomes(result))
		case <-time.After(30 * time.Second):
			t.Fatalf("servers that reached the creation of a container: got %v after 30 seconds, want both servers of the batch at the same time", arrived)
		}
	}
	// The server of the second batch has not begun.
	if got := w.records(web3); got != "1:one:pending" {
		t.Errorf("records of %s while the first batch runs: got %q, want its pending record", web3, got)
	}
	if got := w.serving(web3); got != "" {
		t.Errorf("containers of %s while the first batch runs: got %q, want none", web3, got)
	}
	close(proceed)
	result := <-done
	if result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %s, want 0", result.Class, codes(result))
	}
	w.locksFree(t.Context())
	w.settled(releaseOne)
}

// A deployment with --recreate creates a new release of the same version
// and replaces every selected service. Its identifier is composed from
// the time: when a targeted server holds that identifier already, the
// operation waits one second and decides again.
//
// Spec: REL-020, REL-001, REL-003
func TestDeploy_RecreateWaitsForAFreeIdentifier(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.deployed()
	before := w.clock.Now()
	run := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, _ fleet) {
		request.Plan.Options.Recreate = true
	})
	result := run.result
	if result.Class != exit.Success || outcomes(result) != "web1:succeeded web2:succeeded web3:succeeded" {
		t.Fatalf("result: got the class %d with %s and %s, want every server succeeded", result.Class, outcomes(result), codes(result))
	}
	// The first release was created at the same second, with the same
	// manifest hash.
	if want := "20261229-143016-3f9a1c2b"; result.Release != want {
		t.Errorf("release: got %q, want %q, one second after %q", result.Release, want, releaseOne)
	}
	if got := w.clock.Now().Sub(before); got != time.Second {
		t.Errorf("time that the operation waited: got %s, want 1s", got)
	}
	for _, name := range w.names {
		if got, want := w.records(name), "1:one:succeeded 2:one:succeeded"; got != want {
			t.Errorf("records of %s: got %q, want %q", name, got, want)
		}
		if got, want := servicesOf(result, name), "web:done worker:done"; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
		// Every container is one of the new release.
		listed, err := w.servers[name].ContainerList(t.Context(), nil)
		if err != nil {
			t.Fatalf("ContainerList: got %v, want no error", err)
		}
		for _, c := range listed {
			if c.Labels[deploy.LabelRelease] != result.Release {
				t.Errorf("release of the container %s on %s: got %q, want %q", c.Name, name, c.Labels[deploy.LabelRelease], result.Release)
			}
		}
	}
}

// The retention of a server whose record is succeeded is a later step:
// its failure changes neither the outcome nor the record of the server,
// is reported apart, and the command ends with the exit class 6.
//
// Spec: REL-031, REL-008, REL-034, CLI-029
func TestDeploy_RetentionFails(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	// The connection to web2 is lost when its retention begins, after
	// its record was closed.
	const atRetention = 38
	run := w.attempt(t.Context(), 1, w.one(), at(fault.LostBefore, web2, atRetention), nil)
	w.check(t, run, expectation{
		outcomes: "web1:succeeded web2:succeeded web3:succeeded", class: exit.LiveWithFailures, outcome: output.OutcomeLiveWithFailures, state: output.AfterChanged,
		errors:  "retention.failed/6@web2",
		records: map[string]string{web1: firstCompleted, web2: firstCompleted, web3: firstCompleted},
		audit:   map[string]string{web1: "start end:one:succeeded:6", web2: "start", web3: "start end:one:succeeded:6"},
	})
	if got := strings.Fields(run.boundaries(web2)); len(got) < atRetention || got[atRetention-2] != "state-write" || got[atRetention-1] != "state-list" {
		t.Errorf("boundaries of %s: got %q, want the listing of the records after the closing of the record at the boundary %d", web2, got, atRetention)
	}
	w.settled(releaseOne)
}
