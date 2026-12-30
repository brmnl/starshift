//go:build integration

package remote

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// twoPlaces returns a site with a state directory on each of the two test
// servers.
func (w *world) twoPlaces(ctx context.Context, t *testing.T) (first, second *place) {
	t.Helper()
	s := w.newSite(t, w.both(ctx, t)...)
	return newPlace(ctx, t, s, web1), newPlace(ctx, t, s, web2)
}

// An operation takes the lock on both servers over their connections,
// changes files under it and releases it.
//
// Spec: STA-008, STA-009, STA-011
func (w *world) testTakeAndRelease(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	first, second := w.twoPlaces(ctx, t)
	request := requestOf(t, newOperation(t))
	files := request.Namespace.Lock()

	set := take(ctx, t, request, first.server(), second.server())
	guards := set.Guards()
	if len(guards) != 2 || guards[0].Server() != web1 || guards[1].Server() != web2 {
		t.Fatalf("guards: got %d, want one for %s and one for %s, in this order", len(guards), web1, web2)
	}
	for i, p := range []*place{first, second} {
		if got := guards[i].State(); got != lock.Locked {
			t.Errorf("%s: state: got %s, want locked", p.name, got)
		}
		if err := guards[i].Check(ctx); err != nil {
			t.Errorf("%s: Check: got %v, want no error", p.name, err)
		}
		p.wantHeld(ctx, files, holderOf(request.Operation))
		path := request.Namespace.Dir() + "/changed"
		if err := guards[i].WriteFile(ctx, path, []byte(p.name)); err != nil {
			t.Errorf("%s: WriteFile: got %v, want no error", p.name, err)
		}
		if got, _ := p.read(ctx, path); got != p.name {
			t.Errorf("%s: content: got %q, want %q", p.name, got, p.name)
		}
	}

	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	for i, p := range []*place{first, second} {
		if got := guards[i].State(); got != lock.None {
			t.Errorf("%s: state after the release: got %s, want none", p.name, got)
		}
		var notLocked *lock.NotLockedError
		if err := guards[i].WriteFile(ctx, request.Namespace.Dir()+"/changed", []byte("later")); !errors.As(err, &notLocked) {
			t.Errorf("%s: WriteFile after the release: got %v, want a refusal: the operation holds no lock", p.name, err)
		}
		p.wantFree(ctx, files)
	}

	// A free lock needs no command to clear it: the next operation takes
	// it at once.
	next := requestOf(t, newOperation(t))
	again := take(ctx, t, next, first.server(), second.server())
	first.wantHeld(ctx, files, holderOf(next.Operation))
	if err := again.Release(ctx); err != nil {
		t.Errorf("Release of the next operation: got %v, want no error", err)
	}
}

// The ends of a lock session over the connection: each frees the lock and
// writes the holder file empty.
//
// Spec: STA-011
func (w *world) testSessionEnds(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	namespace := shop(t)
	files := namespace.Lock()
	request := func(operation string, lifetime time.Duration) script.SessionRequest {
		return script.SessionRequest{
			Root:             p.root,
			Operation:        operation,
			Info:             []string{"kind=deploy"},
			Lock:             lockOf(files),
			EvictFile:        files.EvictFile,
			FreezeFile:       files.FreezeFile,
			ServerFreezeFile: state.ServerLock().FreezeFile,
			Dirs:             namespace.Dirs(),
			Lifetime:         lifetime,
			StepWait:         5 * time.Second,
			EndWait:          5 * time.Second,
		}
	}
	acquire := func(t *testing.T, operation string, lifetime time.Duration) *script.Session {
		t.Helper()
		session, err := script.StartSession(ctx, p.runner, request(operation, lifetime))
		if err != nil {
			t.Fatalf("StartSession: got %v, want a session", err)
		}
		t.Cleanup(func() { _ = session.Close(context.WithoutCancel(ctx)) }) // the test has stated how the session ends
		if err := session.Acquire(ctx); err != nil {
			t.Fatalf("Acquire: got %v, want the lock", err)
		}
		p.wantHeld(ctx, files, operation+"\nkind=deploy\n")
		return session
	}
	wantEnded := func(t *testing.T, err error, reason string) {
		t.Helper()
		var ended *script.SessionEndedError
		if !errors.As(err, &ended) || ended.Reason != reason || ended.Stale {
			t.Errorf("end of the session: got %v, want an orderly end for the reason %q", err, reason)
		}
		p.wantFree(ctx, files)
	}

	t.Run("release", func(t *testing.T) {
		session := acquire(t, newOperation(t), lock.Lifetime)
		for range 3 {
			if err := session.Beat(ctx); err != nil {
				t.Fatalf("Beat: got %v, want an answer", err)
			}
		}
		if err := session.Release(ctx); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
		p.wantFree(ctx, files)
	})

	t.Run("end_of_the_input", func(t *testing.T) {
		session := acquire(t, newOperation(t), lock.Lifetime)
		wantEnded(t, session.Close(ctx), script.EndInput)
	})

	t.Run("lifetime_without_a_heartbeat", func(t *testing.T) {
		// The lifetime of this session is 2 seconds, so that the test does
		// not wait for the 30 seconds of the product.
		session := acquire(t, newOperation(t), 2*time.Second)
		freed := await(t, "free lock after the lifetime", 20*time.Second, func() bool { return p.free(ctx, files.File) })
		t.Logf("a session with a lifetime of 2s freed its lock %s after the lock was seen held", freed.Round(10*time.Millisecond))
		wantEnded(t, session.Beat(ctx), script.EndExpired)
	})

	t.Run("eviction", func(t *testing.T) {
		operation := newOperation(t)
		session := acquire(t, operation, lock.Lifetime)
		if err := session.Beat(ctx); err != nil {
			t.Fatalf("Beat: got %v, want an answer", err)
		}
		p.store(ctx, files.EvictFile, `{"format": 1, "operation": "`+operation+`"}`+"\n")
		wantEnded(t, session.Beat(ctx), script.EndEvicted)
	})

	t.Run("eviction_of_another_operation", func(t *testing.T) {
		// The eviction file of the case before names an operation that has
		// ended. It does not end the session of another one.
		session := acquire(t, newOperation(t), lock.Lifetime)
		if err := session.Beat(ctx); err != nil {
			t.Errorf("Beat: got %v, want an answer", err)
		}
		if err := session.Release(ctx); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
	})

	t.Run("held_by_another_session", func(t *testing.T) {
		operation := newOperation(t)
		session := acquire(t, operation, lock.Lifetime)
		other, err := script.StartSession(ctx, p.runner, request(newOperation(t), lock.Lifetime))
		if err != nil {
			t.Fatalf("StartSession: got %v, want a session", err)
		}
		var held *script.HeldError
		if err := other.Acquire(ctx); !errors.As(err, &held) || string(held.Holder) != operation+"\nkind=deploy\n" {
			t.Errorf("Acquire of a held lock: got %v, want the lock reported as held with its holder file", err)
		}
		if err := other.Close(ctx); !errors.As(err, &held) {
			t.Errorf("Close of the refused session: got %v, want the same refusal", err)
		}
		p.wantHeld(ctx, files, operation+"\nkind=deploy\n")
		if err := session.Release(ctx); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
	})
}

// An operation that finds the lock held on one of its two servers takes
// none: it reports the holder and leaves the lock of the other server
// free.
//
// Spec: STA-009
func (w *world) testHeldLock(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	first, second := w.twoPlaces(ctx, t)
	holder := requestOf(t, newOperation(t))
	files := holder.Namespace.Lock()
	held := take(ctx, t, holder, second.server())

	request := requestOf(t, newOperation(t))
	request.Kind = "rollback"
	begin := time.Now()
	_, err := lock.Take(ctx, request, []lock.Server{first.server(), second.server()})
	var failed *lock.TakeError
	if !errors.As(err, &failed) || len(failed.Failures) != 1 {
		t.Fatalf("Take while %s is locked: got %v, want a TakeError with one failure", web2, err)
	}
	if elapsed := time.Since(begin); elapsed > 20*time.Second {
		t.Errorf("Take while %s is locked: got an answer after %s, want a refusal at once", web2, elapsed.Round(time.Millisecond))
	}
	failure := failed.Failures[0]
	if failure.Server != web2 || failure.Holder == nil {
		t.Fatalf("failure: got the server %s and the holder %v, want %s with its holder", failure.Server, failure.Holder, web2)
	}
	want := lock.Holder{
		Operation: holder.Operation, Kind: "deploy", Release: holder.Release, Operator: holder.Operator,
		Account: testserver.Account, Started: started(), ToolVersion: "1.0.0",
	}
	got := *failure.Holder
	if !got.Started.Equal(want.Started) {
		t.Errorf("start of the holder: got %s, want %s", got.Started, want.Started)
	}
	got.Started = want.Started
	if got != want {
		t.Errorf("holder: got %+v, want %+v", got, want)
	}
	if failed.ReleaseErr != nil {
		t.Errorf("release of the lock that was taken on %s: got %v, want no error", web1, failed.ReleaseErr)
	}
	refusal := failed.Refusal()
	if refusal.Class != exit.Refused || refusal.Code != exit.LockHeld || refusal.Scope.Server != web2 {
		t.Errorf("refusal: got the class %d, the code %s and the server %q, want 4, %s and %s", refusal.Class, refusal.Code, refusal.Scope.Server, exit.LockHeld, web2)
	}

	// All or none: the lock of the first server is free again, and the
	// holder of the second one is untouched.
	first.wantFree(ctx, files)
	second.wantHeld(ctx, files, holderOf(holder.Operation))
	if err := held.Guards()[0].Check(ctx); err != nil {
		t.Errorf("Check of the holder: got %v, want no error", err)
	}
	if err := held.Release(ctx); err != nil {
		t.Errorf("Release of the holder: got %v, want no error", err)
	}

	// With the lock free, the same request takes both.
	set := take(ctx, t, request, first.server(), second.server())
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
}

// A server whose connection has ended refuses the operation, and the lock
// that was taken on the other server is released.
//
// Spec: STA-009, HST-041
func (w *world) testServerNotReached(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	// The state directory of the second server is looked at over a
	// connection of its own, which stays.
	witness := w.newSite(t, w.direct(web2, 1))
	seen := newPlace(ctx, t, witness, web2)
	second, path := w.relayed(ctx, t, web2, 1)
	s := w.newSite(t, w.direct(web1, 0), second)
	first := newPlace(ctx, t, s, web1)
	connection := s.connect(ctx, web2)
	unreached := lock.Server{Name: web2, Account: testserver.Account, Runner: runner(t, connection), Root: seen.root}

	path.cut()
	select {
	case <-connection.Lost():
	case <-time.After(time.Minute):
		t.Fatalf("Lost: got an open channel a minute after the connection was cut, want a lost connection")
	}

	request := requestOf(t, newOperation(t))
	files := request.Namespace.Lock()
	_, err := lock.Take(ctx, request, []lock.Server{first.server(), unreached})
	var failed *lock.TakeError
	if !errors.As(err, &failed) || len(failed.Failures) != 1 || failed.Failures[0].Server != web2 {
		t.Fatalf("Take with a lost connection to %s: got %v, want a TakeError that names %s", web2, err, web2)
	}
	var lost *transport.ConnectionLostError
	if !errors.As(err, &lost) || lost.Server != web2 {
		t.Errorf("cause: got %v, want a lost connection to %s", failed.Failures[0].Err, web2)
	}
	first.wantFree(ctx, files)
	seen.wantFree(ctx, files)

	// Nothing can be sent on the lost connection.
	var again *transport.ConnectionLostError
	if _, err := unreached.Runner.Run(ctx, script.LockSession(), nil); !errors.As(err, &again) {
		t.Errorf("Run on the lost connection: got %v, want a lost connection", err)
	}
	if _, err := unreached.Runner.Start(ctx, script.LockSession(), nil); !errors.As(err, &again) {
		t.Errorf("Start on the lost connection: got %v, want a lost connection", err)
	}
}

// Spec: STA-009, STA-010
func (w *world) testFreeze(t *testing.T) {
	t.Parallel()
	ctx := within(t, 3*time.Minute)
	first, second := w.twoPlaces(ctx, t)
	request := requestOf(t, newOperation(t))
	files := request.Namespace.Lock()
	const freeze = `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}` + "\n"
	second.store(ctx, files.FreezeFile, freeze)

	// A freeze refuses at once, also with --lock-wait.
	request.Wait = 5 * time.Minute
	request.Waiting = func(lock.Waiting) { t.Errorf("got a notice of waiting, want none for a freeze") }
	begin := time.Now()
	_, err := lock.Take(ctx, request, []lock.Server{first.server(), second.server()})
	var failed *lock.TakeError
	if !errors.As(err, &failed) || len(failed.Failures) != 1 || failed.Failures[0].Freeze == nil {
		t.Fatalf("Take with a freeze on %s: got %v, want a TakeError with one freeze", web2, err)
	}
	if elapsed := time.Since(begin); elapsed > 20*time.Second {
		t.Errorf("Take with a freeze: got an answer after %s, want a refusal at once", elapsed.Round(time.Millisecond))
	}
	want := lock.Freeze{Readable: true, Operator: "ana@laptop", Account: "deploy", Time: "2026-12-29T09:00:00Z", Reason: "database migration window"}
	if got := *failed.Failures[0].Freeze; got != want || failed.Failures[0].Server != web2 {
		t.Errorf("freeze: got %+v on %s, want %+v on %s", got, failed.Failures[0].Server, want, web2)
	}
	if refusal := failed.Refusal(); refusal.Class != exit.Refused || refusal.Code != exit.LockFrozen {
		t.Errorf("refusal: got the class %d and the code %s, want 4 and %s", refusal.Class, refusal.Code, exit.LockFrozen)
	}
	first.wantFree(ctx, files)
	second.wantFree(ctx, files)

	// A lock command takes the lock while the freeze is set.
	request.LockCommand = true
	set := take(ctx, t, request, first.server(), second.server())
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
}

// With --lock-wait, an operation that finds the lock held tries the
// complete set of servers again, with the pauses of the product, until the
// lock is free or the time has passed.
//
// Spec: STA-010
func (w *world) testLockWait(t *testing.T) {
	t.Parallel()
	ctx := within(t, 4*time.Minute)
	first, second := w.twoPlaces(ctx, t)
	holder := requestOf(t, newOperation(t))
	files := holder.Namespace.Lock()
	held := take(ctx, t, holder, second.server())

	t.Run("time_passes", func(t *testing.T) {
		request := requestOf(t, newOperation(t))
		request.Wait = 4 * time.Second
		var notices []lock.Waiting
		request.Waiting = func(waiting lock.Waiting) { notices = append(notices, waiting) }
		begin := time.Now()
		_, err := lock.Take(ctx, request, []lock.Server{first.server(), second.server()})
		elapsed := time.Since(begin)
		var failed *lock.TakeError
		if !errors.As(err, &failed) || failed.Waited != 4*time.Second {
			t.Fatalf("Take with a wait of 4s: got %v, want a TakeError after a wait of 4s", err)
		}
		if elapsed < 4*time.Second || elapsed > 30*time.Second {
			t.Errorf("Take with a wait of 4s: got an answer after %s, want one after about 4s", elapsed.Round(100*time.Millisecond))
		}
		if len(notices) == 0 || !notices[0].First || len(notices[0].Failures) != 1 || notices[0].Failures[0].Holder == nil ||
			notices[0].Failures[0].Holder.Operation != holder.Operation {
			t.Fatalf("notices of waiting: got %+v, want a first one that names the holder", notices)
		}
		for i, notice := range notices {
			if notice.First != (i == 0) || notice.Remaining <= 0 || notice.Remaining > 4*time.Second {
				t.Errorf("notice %d: got first %t and %s remaining, want the holder shown once and a remaining time of at most 4s", i+1, notice.First, notice.Remaining)
			}
		}
		if refusal := failed.Refusal(); refusal.Code != exit.LockHeld || refusal.Class != exit.Refused {
			t.Errorf("refusal: got the class %d and the code %s, want 4 and %s", refusal.Class, refusal.Code, exit.LockHeld)
		}
		first.wantFree(ctx, files)
		second.wantHeld(ctx, files, holderOf(holder.Operation))
	})

	t.Run("lock_becomes_free", func(t *testing.T) {
		request := requestOf(t, newOperation(t))
		request.Wait = 2 * time.Minute
		// The holder releases when the waiting operation has shown it.
		var once sync.Once
		released := make(chan error, 1)
		request.Waiting = func(lock.Waiting) {
			once.Do(func() { go func() { released <- held.Release(ctx) }() })
		}
		begin := time.Now()
		set, err := lock.Take(ctx, request, []lock.Server{first.server(), second.server()})
		if err != nil {
			t.Fatalf("Take with a wait of 2m: got %v, want the locks after the holder has released", err)
		}
		releaseAtEnd(ctx, t, set)
		elapsed := time.Since(begin)
		// The pause between two attempts is 1 to 5 seconds.
		if elapsed < time.Second || elapsed > 60*time.Second {
			t.Errorf("Take with a wait of 2m: got the locks after %s, want them after one pause of 1s to 5s or a few", elapsed.Round(100*time.Millisecond))
		}
		t.Logf("the waiting operation took the locks %s after its first attempt", elapsed.Round(100*time.Millisecond))
		select {
		case err := <-released:
			if err != nil {
				t.Errorf("Release of the holder: got %v, want no error", err)
			}
		case <-time.After(time.Minute):
			t.Errorf("Release of the holder: got none within a minute, want it before the waiting operation took the lock")
		}
		first.wantHeld(ctx, files, holderOf(request.Operation))
		second.wantHeld(ctx, files, holderOf(request.Operation))
		if err := set.Release(ctx); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
	})
}

// A lock has no time limit while its operation runs: the heartbeats of the
// product, one every 10 seconds, keep the session beyond its lifetime of
// 30 seconds.
//
// Spec: STA-011
func (w *world) testHeartbeats(t *testing.T) {
	t.Parallel()
	ctx := within(t, 4*time.Minute)
	s := w.newSite(t, w.direct(web1, 0))
	p := newPlace(ctx, t, s, web1)
	request := requestOf(t, newOperation(t))
	files := request.Namespace.Lock()
	set := take(ctx, t, request, p.server())
	guard := set.Guards()[0]

	hold := lock.Lifetime + lock.HeartbeatInterval + 2*time.Second
	begin := time.Now()
	for time.Since(begin) < hold {
		time.Sleep(time.Second)
		if got := guard.State(); got != lock.Locked {
			t.Fatalf("state %s after the lock was taken: got %s, want locked", time.Since(begin).Round(time.Second), got)
		}
	}
	if err := guard.Check(ctx); err != nil {
		t.Errorf("Check after %s: got %v, want no error", hold, err)
	}
	p.wantHeld(ctx, files, holderOf(request.Operation))
	path := request.Namespace.Dir() + "/late"
	if err := guard.WriteFile(ctx, path, []byte("still locked")); err != nil {
		t.Errorf("WriteFile after %s: got %v, want no error", hold, err)
	}
	t.Logf("the operation held the lock for %s, beyond the lifetime of %s of a session without heartbeats", time.Since(begin).Round(time.Second), lock.Lifetime)
	if err := set.Release(ctx); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	p.wantFree(ctx, files)
}
