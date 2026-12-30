package lock

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The times of the product are those of the design.
//
// Spec: STA-010, STA-011, STA-012, STA-013
func TestProductTimes(t *testing.T) {
	p := product()
	tests := []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{name: "heartbeat", got: p.beat, want: 10 * time.Second},
		{name: "answer", got: p.answer, want: 20 * time.Second},
		{name: "lifetime", got: p.lifetime, want: 30 * time.Second},
		{name: "wait_for_the_server_wide_lock", got: p.serverWideWait, want: 30 * time.Second},
		{name: "step_lock_at_the_acquisition", got: p.stepWait, want: 60 * time.Second},
		{name: "step_lock_at_the_end", got: p.endWait, want: 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %s, want %s", tt.got, tt.want)
			}
		})
	}
	t.Run("pause_between_two_attempts", func(t *testing.T) {
		seen := map[time.Duration]bool{}
		for range 1000 {
			pause := p.pause()
			if pause < time.Second || pause > 5*time.Second {
				t.Fatalf("got a pause of %s, want 1s to 5s", pause)
			}
			seen[pause.Truncate(time.Second)] = true
		}
		if len(seen) < 4 {
			t.Errorf("got pauses in %d of the seconds from 1 to 5, want them spread at random", len(seen))
		}
	})
	t.Run("the_lifetime_exceeds_the_answer_limit", func(t *testing.T) {
		if p.lifetime <= p.answer || p.answer <= p.beat {
			t.Errorf("got heartbeat %s, answer %s and lifetime %s, want them ascending", p.beat, p.answer, p.lifetime)
		}
	})
}

// An operation takes the lock on three servers, holds it, and releases
// it on all of them.
//
// Spec: STA-008, STA-009, STA-011
func TestTake_ThreeServers(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2", "web3")
	lock := shop(t).Lock()
	set, err := quick().take(within(t), requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks", err)
	}
	releaseAtEnd(t, set)

	guards := set.Guards()
	if len(guards) != 3 {
		t.Fatalf("got %d guards, want 3", len(guards))
	}
	for i, s := range sites {
		s.wantHeld(lock, holderOf(operation))
		if guards[i].Server() != s.name || guards[i].State() != Locked {
			t.Errorf("guard %d: got %s in the state %s, want %s in the state locked", i, guards[i].Server(), guards[i].State(), s.name)
		}
		if err := guards[i].Check(within(t)); err != nil {
			t.Errorf("Check on %s: got %v, want no error", s.name, err)
		}
		if found, ok := set.Guard(s.name); !ok || found != guards[i] {
			t.Errorf("Guard(%q): got another guard, want the one of the server", s.name)
		}
	}
	if _, ok := set.Guard("web4"); ok {
		t.Errorf("Guard(%q): got a guard, want none for a server without a lock", "web4")
	}

	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	for i, s := range sites {
		s.wantFree(lock)
		if guards[i].State() != None {
			t.Errorf("state of %s after the release: got %s, want none", s.name, guards[i].State())
		}
		var notLocked *NotLockedError
		if err := guards[i].Check(within(t)); !errors.As(err, &notLocked) || notLocked.Server != s.name {
			t.Errorf("Check on %s after the release: got %v, want a NotLockedError", s.name, err)
		}
		for _, group := range s.runner.shells() {
			noSurvivor(t, group)
		}
	}
	// A second release finds nothing to release.
	if err := set.Release(within(t)); err != nil {
		t.Errorf("second Release: got %v, want no error", err)
	}
}

// A lock that is held on one of three servers refuses the operation: the
// error names that server and the holder, and the locks on the other two
// servers are free afterwards.
//
// Spec: STA-009
func TestTake_AllOrNone(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2", "web3")
	lock := shop(t).Lock()
	mustTake(t, requestOf(t, otherOperation), servers[1])

	set, err := quick().take(within(t), requestOf(t, operation), servers)
	var failed *TakeError
	if !errors.As(err, &failed) || set != nil {
		t.Fatalf("take: got %v, want a TakeError and no locks", err)
	}
	if len(failed.Failures) != 1 || failed.Failures[0].Server != "web2" || failed.Failures[0].ServerWide {
		t.Fatalf("got the failures %+v, want one for the lock on web2", failed.Failures)
	}
	want := Holder{
		Operation: otherOperation, Kind: "deploy", Release: "20261229-143015-3f9a1c2b",
		Operator: "ana@laptop", Account: "deploy", Started: started(), ToolVersion: "1.0.0",
	}
	if got := failed.Failures[0].Holder; got == nil || *got != want {
		t.Errorf("holder: got %+v, want %+v", got, want)
	}
	var held *script.HeldError
	if !errors.As(err, &held) {
		t.Errorf("got %v, want the HeldError of the session as a cause", err)
	}
	sites[0].wantFree(lock)
	sites[1].wantHeld(lock, holderOf(otherOperation))
	sites[2].wantFree(lock)
	for _, s := range []*site{sites[0], sites[2]} {
		for _, group := range s.runner.shells() {
			noSurvivor(t, group)
		}
	}

	refusal := failed.Refusal()
	if refusal.Class != exit.Refused || refusal.Code != exit.LockHeld {
		t.Errorf("got class %d and code %q, want class 4 and %q", refusal.Class, refusal.Code, exit.LockHeld)
	}
	if refusal.Scope.Server != "web2" || refusal.Scope.Operation != operation {
		t.Errorf("scope: got %+v, want the server web2 and the operation", refusal.Scope)
	}
	if want := "the lock of shop/production is held on web2"; refusal.Message != want {
		t.Errorf("message: got %q, want %q", refusal.Message, want)
	}
	wantCause := "web2: held by operation " + otherOperation + ", command deploy, release 20261229-143015-3f9a1c2b, operator ana@laptop, since 2026-12-29T14:30:20Z"
	if refusal.Cause != wantCause {
		t.Errorf("cause: got %q, want %q", refusal.Cause, wantCause)
	}
	if refusal.Observed == "" || len(refusal.Next) == 0 {
		t.Errorf("got the observed state %q and %d next actions, want both", refusal.Observed, len(refusal.Next))
	}
}

// Two operations with overlapping sets of servers start at the same
// moment: at most one of them takes its locks, neither waits, and all
// locks are free when both have ended.
//
// Spec: STA-009
func TestTake_OverlappingSetsOfServers(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2", "web3")
	lock := shop(t).Lock()
	sets := [][]Server{{servers[0], servers[1]}, {servers[1], servers[2]}}
	operations := []string{operation, otherOperation}
	requests := []Request{requestOf(t, operation), requestOf(t, otherOperation)}
	ctx := within(t)
	won := 0
	for round := range 10 {
		results := make([]*Set, 2)
		errs := make([]error, 2)
		var group sync.WaitGroup
		for i := range sets {
			group.Add(1)
			go func() {
				defer group.Done()
				results[i], errs[i] = quick().take(ctx, requests[i], sets[i])
			}()
		}
		group.Wait()
		taken := 0
		for i, set := range results {
			var failed *TakeError
			switch {
			case errs[i] == nil:
				taken++
				// The first operation holds web1 and web2, the second one
				// web2 and web3.
				for _, s := range sites[i : i+2] {
					s.wantHeld(lock, holderOf(operations[i]))
				}
				if err := set.Release(ctx); err != nil {
					t.Fatalf("round %d: Release: got %v, want no error", round, err)
				}
			case !errors.As(errs[i], &failed) || !failed.onlyHeld():
				t.Fatalf("round %d: got %v, want the locks or a TakeError for a held lock", round, errs[i])
			}
		}
		if taken > 1 {
			t.Fatalf("round %d: got %d operations that hold their locks, want at most one", round, taken)
		}
		won += taken
		for _, s := range sites {
			s.wantFree(lock)
		}
	}
	if won == 0 {
		t.Errorf("got no operation that took its locks in 10 rounds, want some")
	}
}

// A server that cannot be reached refuses the operation, and the lock on
// the server that was reached is free afterwards.
//
// Spec: STA-009
func TestTake_ServerNotReached(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		code exit.Code
	}{
		{
			name: "error_of_the_transport",
			err: &exit.StructuredError{
				Class: exit.Refused, Code: exit.SSHClientMissing, Message: "web2 cannot be reached",
				Scope: exit.Scope{Server: "web2"}, Cause: "connection refused", Observed: "nothing was changed",
				Next: []exit.Action{{Action: "check the address"}},
			},
			code: exit.SSHClientMissing,
		},
		{name: "another_error", err: errors.New("no route to host\x1b[31m"), code: exit.LockSessionFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sites, servers := newSites(t, "web1", "web2")
			sites[1].runner.refuse = tt.err

			_, err := quick().take(within(t), requestOf(t, operation), servers)
			var failed *TakeError
			if !errors.As(err, &failed) || len(failed.Failures) != 1 || failed.Failures[0].Server != "web2" {
				t.Fatalf("take: got %v, want a TakeError for web2", err)
			}
			if !errors.Is(err, tt.err) {
				t.Errorf("got %v, want the error of the runner as a cause", err)
			}
			sites[0].wantFree(shop(t).Lock())
			if got := len(sites[1].runner.shells()); got != 0 {
				t.Errorf("got %d sessions on the server that was not reached, want none", got)
			}
			refusal := failed.Refusal()
			if refusal.Class != exit.Refused || refusal.Code != tt.code || refusal.Scope.Server != "web2" {
				t.Errorf("got class %d, code %q and server %q, want class 4, %q and web2", refusal.Class, refusal.Code, refusal.Scope.Server, tt.code)
			}
			if !strings.Contains(refusal.Message+refusal.Cause, "web2") {
				t.Errorf("got %q and %q, want the server named", refusal.Message, refusal.Cause)
			}
			if strings.ContainsRune(refusal.Message+refusal.Cause+refusal.Observed, '\x1b') {
				t.Errorf("got a control character in %q, want it replaced", refusal.Cause)
			}
		})
	}
}

// A freeze refuses every command that takes a lock, at once also with
// --lock-wait, and shows who set it, when and why. The lock commands take
// the lock all the same.
//
// Spec: STA-009, STA-010
func TestTake_Freeze(t *testing.T) {
	t.Parallel()
	const freeze = `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}` + "\n"
	lock := shop(t).Lock()
	tests := []struct {
		name string
		file string
		// content is the content of the freeze file.
		content string
		cause   string
		next    string
	}{
		{
			name: "freeze_of_the_project_and_environment", file: lock.FreezeFile, content: freeze,
			cause: "web2: frozen by ana@laptop at 2026-12-29T09:00:00Z: database migration window",
			next:  "starshift lock unfreeze",
		},
		{
			name: "freeze_of_the_server", file: state.ServerLock().FreezeFile, content: freeze,
			cause: "web2: frozen for the whole server by ana@laptop at 2026-12-29T09:00:00Z: database migration window",
			next:  "starshift lock unfreeze --server-wide",
		},
		{
			name: "freeze_that_cannot_be_parsed", file: lock.FreezeFile, content: "{not json",
			cause: "web2: frozen; the freeze cannot be read and counts as set",
			next:  "starshift lock unfreeze",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sites, servers := newSites(t, "web1", "web2")
			sites[1].mkdir(shop(t).Dir())
			sites[1].write(tt.file, tt.content)

			timing := quick()
			timing.sleep = func(context.Context, time.Duration) error {
				t.Errorf("got a pause before a new attempt, want none for a freeze")
				return nil
			}
			request := requestOf(t, operation)
			request.Wait = 5 * time.Minute
			request.Waiting = func(Waiting) { t.Errorf("got a notice of waiting, want none for a freeze") }
			_, err := timing.take(within(t), request, servers)
			var failed *TakeError
			if !errors.As(err, &failed) || len(failed.Failures) != 1 || failed.Failures[0].Freeze == nil {
				t.Fatalf("take: got %v, want a TakeError with one freeze", err)
			}
			refusal := failed.Refusal()
			if refusal.Class != exit.Refused || refusal.Code != exit.LockFrozen || refusal.Cause != tt.cause {
				t.Errorf("got class %d, code %q and the cause %q, want class 4, %q and %q", refusal.Class, refusal.Code, refusal.Cause, exit.LockFrozen, tt.cause)
			}
			if len(refusal.Next) != 1 || refusal.Next[0].Command != tt.next {
				t.Errorf("next actions: got %+v, want the command %q", refusal.Next, tt.next)
			}
			for _, s := range sites {
				s.wantFree(lock)
			}

			// A lock command takes the lock while the freeze is set.
			request.LockCommand = true
			set, err := timing.take(within(t), request, servers)
			if err != nil {
				t.Fatalf("take of a lock command: got %v, want the locks", err)
			}
			if err := set.Release(within(t)); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	}
}

// A file change of an earlier operation that is still in progress when
// the wait for the step lock ends refuses the operation.
//
// Spec: STA-009
func TestTake_ChangeInProgress(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	lock := shop(t).Lock()
	sites[1].mkdir(shop(t).LockDir())
	sites[1].write(lock.File, "")
	sites[1].write(lock.StepFile, "")
	sites[1].hold(lock.StepFile, syscall.LOCK_SH)

	timing := quick()
	timing.stepWait = time.Second
	request := requestOf(t, operation)
	request.Wait = time.Minute
	_, err := timing.take(within(t), request, servers)
	var failed *TakeError
	var busy *script.StepLockBusyError
	if !errors.As(err, &failed) || !errors.As(err, &busy) {
		t.Fatalf("take: got %v, want a TakeError for a step lock that was not obtained", err)
	}
	refusal := failed.Refusal()
	if refusal.Class != exit.Refused || refusal.Code != exit.LockChangeInProgress || refusal.Scope.Server != "web2" {
		t.Errorf("got class %d, code %q and server %q, want class 4, %q and web2", refusal.Class, refusal.Code, refusal.Scope.Server, exit.LockChangeInProgress)
	}
	if want := "a file change of an earlier operation is still in progress on web2"; refusal.Message != want {
		t.Errorf("message: got %q, want %q", refusal.Message, want)
	}
	if want := "web2: the step lock was not obtained within 60s"; refusal.Cause != want {
		t.Errorf("cause: got %q, want %q", refusal.Cause, want)
	}
	sites[0].wantFree(lock)
}

// clock is a clock that a test moves: sleeping advances it and waits for
// nothing.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	pauses []time.Duration
	// asleep is called at every pause, with its number from 1.
	asleep func(number int)
}

func (c *clock) time() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) sleep(_ context.Context, d time.Duration) error {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.pauses = append(c.pauses, d)
	number := len(c.pauses)
	c.mu.Unlock()
	if c.asleep != nil {
		c.asleep(number)
	}
	return nil
}

// With --lock-wait, an operation that finds a lock held releases the
// locks it took, pauses and tries the complete set again. It takes the
// locks when the holder has released, and it shows the holder once and
// the remaining time at every pause.
//
// Spec: STA-010
func TestTake_LockWaitSucceeds(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2", "web3")
	lock := shop(t).Lock()
	holder := mustTake(t, requestOf(t, otherOperation), servers[1])

	fake := &clock{now: started()}
	fake.asleep = func(number int) {
		// Between two attempts the operation holds no lock.
		sites[0].wantFree(lock)
		sites[2].wantFree(lock)
		if number == 3 {
			if err := holder.Release(within(t)); err != nil {
				t.Errorf("Release of the holder: got %v, want no error", err)
			}
		}
	}
	timing := quick()
	timing.now, timing.sleep = fake.time, fake.sleep
	timing.pause = func() time.Duration { return 4 * time.Second }
	var notices []Waiting
	request := requestOf(t, operation)
	request.Wait = 5 * time.Minute
	request.Waiting = func(w Waiting) { notices = append(notices, w) }

	set, err := timing.take(within(t), request, servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks after the holder has released", err)
	}
	releaseAtEnd(t, set)
	for _, s := range sites {
		s.wantHeld(lock, holderOf(operation))
	}
	if want := []time.Duration{4 * time.Second, 4 * time.Second, 4 * time.Second}; !slices.Equal(fake.pauses, want) {
		t.Errorf("pauses: got %v, want %v", fake.pauses, want)
	}
	if len(notices) != 3 {
		t.Fatalf("got %d notices of waiting, want 3", len(notices))
	}
	for i, notice := range notices {
		if notice.First != (i == 0) {
			t.Errorf("notice %d: got first %t, want the holder shown once, with the first notice", i+1, notice.First)
		}
		if want := 5*time.Minute - time.Duration(i)*4*time.Second; notice.Remaining != want {
			t.Errorf("notice %d: got %s remaining, want %s", i+1, notice.Remaining, want)
		}
		if len(notice.Failures) != 1 || notice.Failures[0].Server != "web2" || notice.Failures[0].Holder == nil || notice.Failures[0].Holder.Operation != otherOperation {
			t.Errorf("notice %d: got %+v, want the holder on web2", i+1, notice.Failures)
		}
	}
}

// With --lock-wait, an operation gives up when the time has passed: it
// has tried the complete set until then, holds no lock and has changed
// nothing.
//
// Spec: STA-010
func TestTake_LockWaitExpires(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	lock := shop(t).Lock()
	mustTake(t, requestOf(t, otherOperation), servers[1])

	fake := &clock{now: started()}
	timing := quick()
	timing.now, timing.sleep = fake.time, fake.sleep
	timing.pause = func() time.Duration { return 3 * time.Second }
	request := requestOf(t, operation)
	request.Wait = 20 * time.Second

	_, err := timing.take(within(t), request, servers)
	var failed *TakeError
	if !errors.As(err, &failed) || failed.Waited != 20*time.Second {
		t.Fatalf("take: got %v, want a TakeError after 20s of waiting", err)
	}
	// Six pauses of 3s and one of the 2s that were left.
	want := []time.Duration{3 * time.Second, 3 * time.Second, 3 * time.Second, 3 * time.Second, 3 * time.Second, 3 * time.Second, 2 * time.Second}
	if !slices.Equal(fake.pauses, want) {
		t.Errorf("pauses: got %v, want %v", fake.pauses, want)
	}
	if got := fake.time().Sub(started()); got != 20*time.Second {
		t.Errorf("waited %s, want 20s", got)
	}
	if got := len(sites[0].runner.shells()); got != 8 {
		t.Errorf("got %d attempts on web1, want 8: one at once and one after each pause", got)
	}
	refusal := failed.Refusal()
	if refusal.Class != exit.Refused || refusal.Code != exit.LockHeld {
		t.Errorf("got class %d and code %q, want class 4 and %q", refusal.Class, refusal.Code, exit.LockHeld)
	}
	if want := "the lock of shop/production is still held on web2 after 20s"; refusal.Message != want {
		t.Errorf("message: got %q, want %q", refusal.Message, want)
	}
	sites[0].wantFree(lock)
	sites[1].wantHeld(lock, holderOf(otherOperation))
}

// Without --lock-wait, a held lock refuses at once.
//
// Spec: STA-010
func TestTake_NoLockWait(t *testing.T) {
	t.Parallel()
	_, servers := newSites(t, "web1")
	mustTake(t, requestOf(t, otherOperation), servers...)
	timing := quick()
	timing.sleep = func(context.Context, time.Duration) error {
		t.Errorf("got a pause, want none without --lock-wait")
		return nil
	}
	var failed *TakeError
	if _, err := timing.take(within(t), requestOf(t, operation), servers); !errors.As(err, &failed) || failed.Waited != 0 {
		t.Errorf("take: got %v, want a TakeError at once", err)
	}
}

// A request that cannot be written to a holder file is refused before a
// session starts.
func TestTake_RefusesTheRequest(t *testing.T) {
	tests := []struct {
		name   string
		change func(r *Request)
		field  string
	}{
		{name: "no_operation", change: func(r *Request) { r.Operation = "" }, field: "Operation"},
		{name: "operation_in_upper_case", change: func(r *Request) { r.Operation = strings.ToUpper(operation) }, field: "Operation"},
		{name: "no_namespace", change: func(r *Request) { r.Namespace = state.Namespace{} }, field: "Namespace"},
		{name: "kind_with_a_line_feed", change: func(r *Request) { r.Kind = "deploy\n" + otherOperation }, field: "Kind"},
		{name: "operator_with_an_escape_sequence", change: func(r *Request) { r.Operator = "ana\x1b[31m" }, field: "Operator"},
		{name: "release_that_is_no_text", change: func(r *Request) { r.Release = "\xff" }, field: "Release"},
		{name: "tool_version_too_long", change: func(r *Request) { r.ToolVersion = strings.Repeat("1", 257) }, field: "ToolVersion"},
		{name: "negative_wait", change: func(r *Request) { r.Wait = -time.Second }, field: "Wait"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := requestOf(t, operation)
			tt.change(&request)
			var refused *RequestError
			if _, err := Take(t.Context(), request, []Server{{Name: "web1"}}); !errors.As(err, &refused) || refused.Field != tt.field {
				t.Errorf("Take: got %v, want a RequestError for %s", err, tt.field)
			}
		})
	}
	t.Run("server_wide_lock_without_a_namespace", func(t *testing.T) {
		request := requestOf(t, "")
		request.Namespace = state.Namespace{}
		var refused *RequestError
		if _, err := TakeServerWide(t.Context(), request, Server{Name: "web1"}); !errors.As(err, &refused) || refused.Field != "Operation" {
			t.Errorf("TakeServerWide: got %v, want a RequestError for the operation only", err)
		}
	})
}

// The lock of one project and environment blocks no other, and neither
// blocks the server-wide lock.
//
// Spec: STA-008
func TestTake_LocksAreIndependent(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	mustTake(t, requestOf(t, operation), servers...)

	blog, err := state.NewNamespace("blog", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	other := requestOf(t, otherOperation)
	other.Namespace = blog
	mustTake(t, other, servers...)
	staging, err := state.NewNamespace("shop", "staging")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	other.Namespace = staging
	mustTake(t, other, servers...)

	guard, err := quick().takeServerWide(within(t), other, servers[0])
	if err != nil {
		t.Fatalf("takeServerWide: got %v, want the lock", err)
	}
	releaseAtEnd(t, &Set{guards: []*Guard{guard}})
	sites[0].wantHeld(shop(t).Lock(), holderOf(operation))
	sites[0].wantHeld(blog.Lock(), holderOf(otherOperation))
	sites[0].wantHeld(staging.Lock(), holderOf(otherOperation))
	sites[0].wantHeld(state.ServerLock(), holderOf(otherOperation))
	if err := guard.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	sites[0].wantFree(state.ServerLock())
}

// The locks bind invocations of starshift only: a change of a file that
// does not go through the locks is not held back, and the lock of one
// server says nothing about another server.
//
// Spec: STA-015
func TestLimitsOfTheLocks(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	lock := shop(t).Lock()
	mustTake(t, requestOf(t, operation), servers[0])

	// A program that does not ask for the lock changes a file of the
	// project and environment.
	sites[0].write(shop(t).Dir()+"/drift", "changed directly")
	if got, _ := sites[0].read(shop(t).Dir() + "/drift"); got != "changed directly" {
		t.Errorf("direct change under a held lock: got %q, want it made", got)
	}

	// The same lock on another server is free.
	set := mustTake(t, requestOf(t, otherOperation), servers[1])
	sites[1].wantHeld(lock, holderOf(otherOperation))
	sites[0].wantHeld(lock, holderOf(operation))
	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
}
