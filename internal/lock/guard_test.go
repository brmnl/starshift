package lock

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// wantLost fails the test unless the guard is lost and Check says so.
func wantLost(t *testing.T, guard *Guard) *LostError {
	t.Helper()
	if got := guard.State(); got != Lost {
		t.Errorf("state of %s: got %s, want lost", guard.Server(), got)
	}
	var lost *LostError
	if err := guard.Check(within(t)); !errors.As(err, &lost) || lost.Server != guard.Server() {
		t.Fatalf("Check on %s: got %v, want a LostError", guard.Server(), err)
	}
	return lost
}

// A fixed script of the holder changes files while the lock is held, and
// what the operation may not change is refused before a script runs.
//
// Spec: STA-008
func TestGuard_ChangesFilesUnderTheLock(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	namespace := shop(t)
	set := mustTake(t, requestOf(t, operation), servers...)
	guard := set.Guards()[0]
	path := namespace.ServicesDir() + "/web.json"

	if err := guard.MakeDir(within(t), namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir: got %v, want no error", err)
	}
	if err := guard.WriteFile(within(t), path, []byte("{}")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	if got, _ := sites[0].read(path); got != "{}" {
		t.Errorf("content: got %q, want %q", got, "{}")
	}
	if err := guard.RemoveFile(within(t), path); err != nil {
		t.Errorf("RemoveFile: got %v, want no error", err)
	}
	if _, exists := sites[0].read(path); exists {
		t.Errorf("got the file after RemoveFile, want it deleted")
	}

	// The lock of the project and environment covers nothing else.
	for _, outside := range []string{"projects/blog/production/services/web.json", "projects/shop/staging/freeze", "projects/shop/productions", "freeze", state.LiveFile} {
		var uncovered *NotCoveredError
		if err := guard.WriteFile(within(t), outside, []byte("{}")); !errors.As(err, &uncovered) || uncovered.Path != outside {
			t.Errorf("WriteFile of %q: got %v, want a NotCoveredError", outside, err)
		}
		if _, exists := sites[0].read(outside); exists {
			t.Errorf("got the file %q, want none", outside)
		}
	}
	if got := guard.State(); got != Locked {
		t.Errorf("state: got %s, want locked", got)
	}
}

// When a fixed script reports the lock as lost, the server is lost: the
// change is not made, and no further changing request goes to the server.
//
// Spec: STA-012
func TestGuard_FixedScriptReportsTheLoss(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	namespace := shop(t)
	// No heartbeat is sent during the test, so that the fixed script is
	// the first to find the loss.
	timing := quick()
	timing.beat = time.Hour
	set, err := timing.take(within(t), requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks", err)
	}
	releaseAtEnd(t, set)
	guards := set.Guards()

	// The session on web1 is killed, and another operation takes the lock.
	if err := syscall.Kill(sites[0].runner.shells()[0], syscall.SIGKILL); err != nil {
		t.Fatalf("kill the shell: got %v, want no error", err)
	}
	await(t, "free lock on web1", func() bool { return sites[0].free(namespace.Lock().File) })
	mustTake(t, requestOf(t, otherOperation), servers[0])
	if got := guards[0].State(); got != Locked {
		t.Fatalf("state of web1 before a fixed script ran: got %s, want locked", got)
	}

	path := namespace.Dir() + "/marker"
	err = guards[0].WriteFile(within(t), path, []byte("late"))
	var lost *LostError
	var reported *script.LockLostError
	if !errors.As(err, &lost) || lost.Server != "web1" || !errors.As(err, &reported) || reported.Reason != script.LostHolder {
		t.Fatalf("WriteFile: got %v, want a LostError for web1 with the report of the fixed script", err)
	}
	if _, exists := sites[0].read(path); exists {
		t.Errorf("got the file, want no change after the loss")
	}
	lost = wantLost(t, guards[0])
	if lost.Server != "web1" {
		t.Errorf("lost server: got %q, want web1", lost.Server)
	}
	if err := guards[0].MakeDir(within(t), namespace.ServicesDir()); !errors.As(err, &lost) {
		t.Errorf("MakeDir after the loss: got %v, want a LostError", err)
	}

	// The other server is not affected.
	if err := guards[1].WriteFile(within(t), path, []byte("on web2")); err != nil {
		t.Errorf("WriteFile on web2: got %v, want no error", err)
	}
	// On the lost server there is nothing to release, and the lock of the
	// other operation is left as it is.
	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	sites[0].wantHeld(namespace.Lock(), holderOf(otherOperation))
	sites[1].wantFree(namespace.Lock())
}

// A session that does not answer a heartbeat in time is lost, as after a
// suspended operator machine or a lost connection: the server is lost,
// the other servers stay locked, and the release ends every session.
//
// Spec: STA-012
func TestGuard_NoAnswer(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	lock := shop(t).Lock()
	timing := quick()
	timing.answer = 2 * time.Second
	timing.closing = time.Second
	set, err := timing.take(within(t), requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks", err)
	}
	releaseAtEnd(t, set)
	guards := set.Guards()

	// The shell of the session on web2 is stopped: it holds the lock and
	// answers nothing.
	shell := sites[1].runner.shells()[0]
	if err := syscall.Kill(shell, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop the shell: got %v, want no error", err)
	}
	await(t, "lost server", func() bool { return guards[1].State() == Lost })
	lost := wantLost(t, guards[1])
	var silent *NoAnswerError
	if !errors.As(lost, &silent) || silent.After != 2*time.Second {
		t.Errorf("cause: got %v, want a NoAnswerError after the 2s of this test", lost.Cause)
	}
	if err := guards[1].WriteFile(within(t), shop(t).Dir()+"/marker", []byte("late")); !errors.As(err, &lost) {
		t.Errorf("WriteFile after the loss: got %v, want a LostError", err)
	}
	if _, exists := sites[1].read(shop(t).Dir() + "/marker"); exists {
		t.Errorf("got the file, want no change after the loss")
	}
	if err := guards[0].Check(within(t)); err != nil || guards[0].State() != Locked {
		t.Errorf("Check on web1: got %v in the state %s, want no error in the state locked", err, guards[0].State())
	}

	// The session that does not end is killed, and the kernel frees its
	// lock.
	await(t, "free lock on web2", func() bool { return sites[1].free(lock.File) })
	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	sites[0].wantFree(lock)
	noSurvivor(t, shell)
}

// A session that ends, by an eviction or by a signal, is lost at the next
// heartbeat.
//
// Spec: STA-012
func TestGuard_SessionEnds(t *testing.T) {
	lock := shop(t).Lock()
	tests := []struct {
		name string
		end  func(t *testing.T, s *site)
		// holder is the holder file afterwards.
		holder string
		check  func(t *testing.T, cause error)
	}{
		{
			name: "eviction",
			end: func(_ *testing.T, s *site) {
				s.write(lock.EvictFile, `{"format": 1, "operation": "`+operation+`", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}`)
			},
			check: func(t *testing.T, cause error) {
				t.Helper()
				var ended *script.SessionEndedError
				if !errors.As(cause, &ended) || ended.Reason != script.EndEvicted || ended.Stale {
					t.Errorf("cause: got %v, want the end of the session by an eviction", cause)
				}
			},
		},
		{
			name: "signal",
			end: func(t *testing.T, s *site) {
				t.Helper()
				if err := syscall.Kill(s.runner.shells()[0], syscall.SIGKILL); err != nil {
					t.Fatalf("kill the shell: got %v, want no error", err)
				}
			},
			holder: holderOf(operation),
			check: func(t *testing.T, cause error) {
				t.Helper()
				var failed *script.FailedError
				if !errors.As(cause, &failed) {
					t.Errorf("cause: got %v, want the failure of the session", cause)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sites, servers := newSites(t, "web1")
			set := mustTake(t, requestOf(t, operation), servers...)
			guard := set.Guards()[0]
			tt.end(t, sites[0])
			await(t, "lost server", func() bool { return guard.State() == Lost })
			tt.check(t, wantLost(t, guard).Cause)
			await(t, "free lock", func() bool { return sites[0].free(lock.File) })
			if got, _ := sites[0].read(lock.HolderFile); got != tt.holder {
				t.Errorf("holder file: got %q, want %q", got, tt.holder)
			}
			if err := set.Release(within(t)); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
			if got := guard.State(); got != None {
				t.Errorf("state after the release: got %s, want none", got)
			}
		})
	}
}

// When the context of the operation ends before the release, the sessions
// end with it and the server is lost.
//
// Spec: STA-012
func TestGuard_ContextOfTheOperationEnds(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	set, err := quick().take(ctx, requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("take: got %v, want the lock", err)
	}
	releaseAtEnd(t, set)
	guard := set.Guards()[0]
	cancel()
	await(t, "lost server", func() bool { return guard.State() == Lost })
	if lost := wantLost(t, guard); !errors.Is(lost, context.Canceled) {
		t.Errorf("cause: got %v, want the end of the context", lost.Cause)
	}
	await(t, "free lock", func() bool { return sites[0].free(shop(t).Lock().File) })
}

// A project operation takes the server-wide lock after its lock, changes
// the ingress configuration under both, and gives the server-wide lock up
// while it keeps its lock.
//
// Spec: STA-013
func TestGuard_ServerWideLock(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1")
	lock, serverLock := shop(t).Lock(), state.ServerLock()
	set := mustTake(t, requestOf(t, operation), servers...)
	guard := set.Guards()[0]

	if err := guard.TakeServerWide(within(t)); err != nil {
		t.Fatalf("TakeServerWide: got %v, want the lock", err)
	}
	sites[0].wantHeld(lock, holderOf(operation))
	sites[0].wantHeld(serverLock, holderOf(operation))
	var twice *AlreadyHeldError
	if err := guard.TakeServerWide(within(t)); !errors.As(err, &twice) {
		t.Errorf("second TakeServerWide: got %v, want an AlreadyHeldError", err)
	}

	generation := state.Generation(1)
	if err := guard.MakeDir(within(t), generation.SitesDir()); err != nil {
		t.Fatalf("MakeDir below ingress: got %v, want no error", err)
	}
	if err := guard.WriteFile(within(t), generation.MainFile(), []byte("{}\n")); err != nil {
		t.Fatalf("WriteFile below ingress: got %v, want no error", err)
	}
	if got, _ := sites[0].read(generation.MainFile()); got != "{}\n" {
		t.Errorf("content: got %q, want %q", got, "{}\n")
	}
	if err := guard.Check(within(t)); err != nil {
		t.Errorf("Check with both locks: got %v, want no error", err)
	}

	if err := guard.ReleaseServerWide(within(t)); err != nil {
		t.Fatalf("ReleaseServerWide: got %v, want no error", err)
	}
	sites[0].wantFree(serverLock)
	sites[0].wantHeld(lock, holderOf(operation))
	if got := guard.State(); got != Locked {
		t.Errorf("state after the release of the server-wide lock: got %s, want locked", got)
	}
	var uncovered *NotCoveredError
	if err := guard.WriteFile(within(t), generation.MainFile(), []byte("late")); !errors.As(err, &uncovered) {
		t.Errorf("WriteFile below ingress without the server-wide lock: got %v, want a NotCoveredError", err)
	}
	if err := guard.ReleaseServerWide(within(t)); err != nil {
		t.Errorf("second ReleaseServerWide: got %v, want no error", err)
	}
	// The lock can be taken for the next change.
	if err := guard.TakeServerWide(within(t)); err != nil {
		t.Fatalf("TakeServerWide for a second change: got %v, want the lock", err)
	}
	if err := set.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	sites[0].wantFree(serverLock)
	sites[0].wantFree(lock)
}

// Changes of the shared ingress take place one after another: while one
// operation holds the server-wide lock, another one waits for it, takes
// it after the release, and is refused with the holder when the wait
// ends.
//
// Spec: STA-013
func TestGuard_ServerWideLockHeld(t *testing.T) {
	serverLock := state.ServerLock()
	blog, err := state.NewNamespace("blog", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	// start returns a site on which the operation of the project shop
	// holds the server-wide lock, and the guard of another project.
	start := func(t *testing.T) (*site, *Guard, *Guard) {
		t.Helper()
		sites, servers := newSites(t, "web1")
		first := mustTake(t, requestOf(t, operation), servers...).Guards()[0]
		if err := first.TakeServerWide(within(t)); err != nil {
			t.Fatalf("TakeServerWide of the first operation: got %v, want the lock", err)
		}
		request := requestOf(t, otherOperation)
		request.Namespace = blog
		return sites[0], first, mustTake(t, request, servers...).Guards()[0]
	}

	t.Run("the_holder_releases", func(t *testing.T) {
		t.Parallel()
		s, first, second := start(t)
		result := make(chan error, 1)
		go func() { result <- second.TakeServerWide(within(t)) }()
		select {
		case err := <-result:
			t.Fatalf("TakeServerWide while the lock is held: got %v, want it to wait", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := first.ReleaseServerWide(within(t)); err != nil {
			t.Fatalf("ReleaseServerWide: got %v, want no error", err)
		}
		if err := <-result; err != nil {
			t.Fatalf("TakeServerWide after the release: got %v, want the lock", err)
		}
		s.wantHeld(serverLock, holderOf(otherOperation))
	})
	t.Run("the_wait_ends", func(t *testing.T) {
		t.Parallel()
		s, _, second := start(t)
		begin := time.Now()
		err := second.TakeServerWide(within(t))
		var failed *TakeError
		if !errors.As(err, &failed) || !failed.ServerWide || len(failed.Failures) != 1 || failed.Failures[0].Holder == nil {
			t.Fatalf("TakeServerWide: got %v, want a TakeError with the holder of the server-wide lock", err)
		}
		// The session counts whole seconds of the clock.
		if waited := time.Since(begin); waited < time.Second {
			t.Errorf("waited %s, want the 2s of this test to within one second", waited)
		}
		refusal := failed.Refusal()
		if refusal.Class != exit.Refused || refusal.Code != exit.LockHeld {
			t.Errorf("got class %d and code %q, want class 4 and %q", refusal.Class, refusal.Code, exit.LockHeld)
		}
		if want := "the server-wide lock is held on web1"; refusal.Message != want {
			t.Errorf("message: got %q, want %q", refusal.Message, want)
		}
		if !strings.Contains(refusal.Cause, "operation "+operation) {
			t.Errorf("cause: got %q, want the operation that holds the lock named", refusal.Cause)
		}
		// The step has failed with the ingress unchanged, and the operation
		// keeps its own lock.
		s.wantHeld(serverLock, holderOf(operation))
		s.wantHeld(blog.Lock(), holderOf(otherOperation))
		if got := second.State(); got != Locked {
			t.Errorf("state: got %s, want locked", got)
		}
	})
	t.Run("command_that_takes_only_this_lock", func(t *testing.T) {
		t.Parallel()
		s, first, _ := start(t)
		request := requestOf(t, otherOperation)
		request.Kind = "ingress upgrade"
		request.Namespace = state.Namespace{}
		var failed *TakeError
		if _, err := quick().takeServerWide(within(t), request, s.server()); !errors.As(err, &failed) || !failed.ServerWide {
			t.Fatalf("takeServerWide: got %v, want a TakeError for the server-wide lock", err)
		}
		if err := first.ReleaseServerWide(within(t)); err != nil {
			t.Fatalf("ReleaseServerWide: got %v, want no error", err)
		}
		guard, err := quick().takeServerWide(within(t), request, s.server())
		if err != nil {
			t.Fatalf("takeServerWide after the release: got %v, want the lock", err)
		}
		releaseAtEnd(t, &Set{guards: []*Guard{guard}})
		if got, _ := s.read(serverLock.HolderFile); !strings.Contains(got, "kind=ingress upgrade\n") {
			t.Errorf("holder file: got %q, want the command named", got)
		}
		// The command changes the ingress configuration and nothing of a
		// project.
		if err := guard.MakeDir(within(t), state.GenerationsDir); err != nil {
			t.Errorf("MakeDir below ingress: got %v, want no error", err)
		}
		var uncovered *NotCoveredError
		if err := guard.WriteFile(within(t), "projects/shop/production/freeze", nil); !errors.As(err, &uncovered) {
			t.Errorf("WriteFile of a project: got %v, want a NotCoveredError", err)
		}
		if err := guard.ReleaseServerWide(within(t)); err != nil || s.free(serverLock.File) {
			t.Errorf("ReleaseServerWide: got %v and a free lock: %t, want the lock kept until Release", err, s.free(serverLock.File))
		}
		if err := guard.Release(within(t)); err != nil {
			t.Errorf("Release: got %v, want no error", err)
		}
		s.wantFree(serverLock)
	})
}

// A release that fails is reported and frees the lock all the same.
//
// Spec: STA-011
func TestGuard_ReleaseThatFails(t *testing.T) {
	t.Parallel()
	sites, servers := newSites(t, "web1", "web2")
	lock := shop(t).Lock()
	timing := quick()
	timing.endWait = time.Second
	set, err := timing.take(within(t), requestOf(t, operation), servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks", err)
	}
	releaseAtEnd(t, set)
	// A fixed script of an earlier operation holds the step lock on web1:
	// the session there cannot write its holder file empty.
	sites[0].hold(lock.StepFile, syscall.LOCK_SH)

	err = set.Release(within(t))
	var failed *ReleaseError
	var ended *script.SessionEndedError
	if !errors.As(err, &failed) || failed.Server != "web1" || failed.ServerWide || !errors.As(err, &ended) || !ended.Stale {
		t.Fatalf("Release: got %v, want a ReleaseError for web1 with a stale holder file", err)
	}
	if !sites[0].free(lock.File) {
		t.Errorf("web1: got a held kernel lock after the release, want it free")
	}
	if got, _ := sites[0].read(lock.HolderFile); got != holderOf(operation) {
		t.Errorf("web1: holder file: got %q, want the stale one", got)
	}
	sites[1].wantFree(lock)
}

// memory is a lock session in memory: it takes its lock at once, answers
// the heartbeats as its function says, and ends on a release and at the
// end of its input. It stands for a server in the tests of the times,
// which run on a clock that the test controls.
type memory struct {
	// answer returns, for the heartbeat with the given number, after which
	// time it is answered. With false the heartbeat is not answered, and
	// with a line the session writes that line and ends.
	answer func(number int) (delay time.Duration, answered bool, last string)
	// acquire is the time that the session takes to report its lock.
	acquire time.Duration

	mu    sync.Mutex
	beats []time.Time
}

func (m *memory) Run(context.Context, script.Script, []byte) (script.Output, error) {
	return script.Output{Stdout: []byte("starshift done\n")}, nil
}

func (m *memory) Start(context.Context, script.Script, []byte) (script.Stream, error) {
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	stream := &memoryStream{inWrite: inWrite, outRead: outRead, done: make(chan struct{})}
	go func() {
		defer close(stream.done)
		m.serve(inRead, outWrite)
	}()
	return stream, nil
}

// serve is the session: it ends when its input ends or cannot be read,
// which Kill brings about.
func (m *memory) serve(in *io.PipeReader, out *io.PipeWriter) {
	last := "starshift ended input\n"
	defer func() {
		_, _ = io.WriteString(out, last) // a killed session writes nothing
		_ = out.Close()                  // a pipe in memory
		_ = in.Close()                   // a pipe in memory
	}()
	time.Sleep(m.acquire)
	if _, err := io.WriteString(out, "starshift acquired\n"); err != nil {
		return
	}
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		line := lines.Text()
		if line == "release" {
			last = "starshift ended released\n"
			return
		}
		number, err := strconv.Atoi(strings.TrimPrefix(line, "beat "))
		if err != nil {
			last = "starshift ended protocol\n"
			return
		}
		m.mu.Lock()
		m.beats = append(m.beats, time.Now())
		m.mu.Unlock()
		delay, answered, end := m.answer(number)
		if end != "" {
			last = end
			return
		}
		if !answered {
			continue
		}
		time.Sleep(delay)
		if _, err := io.WriteString(out, "starshift alive "+strconv.Itoa(number)+"\n"); err != nil {
			return
		}
	}
}

// sent returns the times of the heartbeats that the session received,
// as seconds after begin.
func (m *memory) sent(begin time.Time) []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	seconds := make([]int, 0, len(m.beats))
	for _, beat := range m.beats {
		seconds = append(seconds, int(beat.Sub(begin)/time.Second))
	}
	return seconds
}

type memoryStream struct {
	inWrite *io.PipeWriter
	outRead *io.PipeReader
	done    chan struct{}
}

func (s *memoryStream) Write(p []byte) (int, error) { return s.inWrite.Write(p) }
func (s *memoryStream) Read(p []byte) (int, error)  { return s.outRead.Read(p) }
func (s *memoryStream) CloseInput() error           { return s.inWrite.Close() }

func (s *memoryStream) Kill() error {
	killed := errors.New("killed")
	_ = s.inWrite.CloseWithError(killed) // a pipe in memory
	_ = s.outRead.CloseWithError(killed) // a pipe in memory
	return nil
}

func (s *memoryStream) Wait() (script.Output, error) {
	<-s.done
	return script.Output{}, nil
}

// always answers every heartbeat at once.
func always(int) (time.Duration, bool, string) { return 0, true, "" }

// The times of the product, on a clock that the test controls: a
// heartbeat is sent every 10s; a changing request is sent only when a
// heartbeat was answered at most 20s ago, and otherwise after the answer
// to a new one; without an answer within 20s the server is lost, and no
// further changing request goes to it.
//
// Spec: STA-012
func TestGuard_TimesOfTheProduct(t *testing.T) {
	// take returns the guard of a server whose session is in memory, and
	// the time of the acquisition.
	take := func(t *testing.T, session *memory) (*Set, *Guard, time.Time) {
		t.Helper()
		set, err := Take(t.Context(), requestOf(t, operation), []Server{{Name: "web1", Runner: session}})
		if err != nil {
			t.Fatalf("Take: got %v, want the lock", err)
		}
		return set, set.Guards()[0], time.Now()
	}
	// at waits until the given number of seconds after begin.
	at := func(begin time.Time, seconds int) {
		time.Sleep(time.Until(begin.Add(time.Duration(seconds) * time.Second)))
		synctest.Wait()
	}

	t.Run("heartbeats_every_10s", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			session := &memory{answer: always}
			set, guard, begin := take(t, session)
			for _, second := range []int{0, 9, 15, 29, 45} {
				at(begin, second)
				if err := guard.Check(t.Context()); err != nil {
					t.Errorf("Check after %ds: got %v, want no error", second, err)
				}
			}
			if got, want := session.sent(begin), []int{10, 20, 30, 40}; !slices.Equal(got, want) {
				t.Errorf("heartbeats after seconds: got %v, want %v", got, want)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("no_answer_within_20s", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The heartbeat after 10s is answered, and none after it.
			session := &memory{answer: func(number int) (time.Duration, bool, string) { return 0, number == 1, "" }}
			set, guard, begin := take(t, session)

			// After 30s the last answer is 20s old: the request is sent.
			at(begin, 30)
			if err := guard.Check(t.Context()); err != nil {
				t.Errorf("Check after 30s: got %v, want no error", err)
			}
			// After 31s it is older. Check waits for the answer to the
			// heartbeat that was sent after 20s, which does not come: after
			// 40s the server is lost.
			at(begin, 31)
			if got := guard.State(); got != Locked {
				t.Errorf("state after 31s: got %s, want locked", got)
			}
			err := guard.Check(t.Context())
			var lost *LostError
			var silent *NoAnswerError
			if !errors.As(err, &lost) || !errors.As(err, &silent) || silent.After != 20*time.Second {
				t.Errorf("Check after 31s: got %v, want a LostError for a heartbeat without an answer within 20s", err)
			}
			if waited := time.Since(begin); waited != 40*time.Second {
				t.Errorf("Check returned after %s, want 40s: 20s after the heartbeat that was not answered", waited)
			}
			if got := guard.State(); got != Lost {
				t.Errorf("state after 40s: got %s, want lost", got)
			}
			if got, want := session.sent(begin), []int{10, 20}; !slices.Equal(got, want) {
				t.Errorf("heartbeats after seconds: got %v, want %v", got, want)
			}
			// No changing request goes to the lost server, at any later
			// time, and no further heartbeat.
			at(begin, 300)
			if err := guard.Check(t.Context()); !errors.As(err, &lost) {
				t.Errorf("Check after 300s: got %v, want a LostError", err)
			}
			if err := guard.WriteFile(t.Context(), "projects/shop/production/marker", nil); !errors.As(err, &lost) {
				t.Errorf("WriteFile after 300s: got %v, want a LostError", err)
			}
			if got := len(session.sent(begin)); got != 2 {
				t.Errorf("got %d heartbeats, want none after the loss", got)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("late_answer_to_a_new_heartbeat", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The heartbeat after 20s is answered after 19s.
			session := &memory{answer: func(number int) (time.Duration, bool, string) {
				if number == 2 {
					return 19 * time.Second, true, ""
				}
				return 0, true, ""
			}}
			set, guard, begin := take(t, session)
			at(begin, 31)
			if err := guard.Check(t.Context()); err != nil {
				t.Errorf("Check after 31s: got %v, want no error after the answer", err)
			}
			if waited := time.Since(begin); waited != 39*time.Second {
				t.Errorf("Check returned after %s, want 39s: with the answer to the heartbeat", waited)
			}
			if got := guard.State(); got != Locked {
				t.Errorf("state: got %s, want locked", got)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("the_session_ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			session := &memory{answer: func(number int) (time.Duration, bool, string) {
				if number == 3 {
					return 0, false, "starshift ended evicted\n"
				}
				return 0, true, ""
			}}
			set, guard, begin := take(t, session)
			at(begin, 29)
			if err := guard.Check(t.Context()); err != nil {
				t.Errorf("Check after 29s: got %v, want no error", err)
			}
			at(begin, 30)
			var lost *LostError
			var ended *script.SessionEndedError
			if err := guard.Check(t.Context()); !errors.As(err, &lost) || !errors.As(err, &ended) || ended.Reason != script.EndEvicted {
				t.Errorf("Check after 30s: got %v, want a LostError for an eviction", err)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})

	t.Run("suspended_operator_machine", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The machine is suspended for 2 minutes between the second
			// heartbeat and its answer: only the wall clock shows it.
			var mu sync.Mutex
			var suspended time.Duration
			timing := product()
			timing.now = func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				return time.Now().Round(0).Add(suspended)
			}
			session := &memory{answer: func(number int) (time.Duration, bool, string) {
				if number == 2 {
					mu.Lock()
					suspended = 2 * time.Minute
					mu.Unlock()
				}
				return 0, true, ""
			}}
			set, err := timing.take(t.Context(), requestOf(t, operation), []Server{{Name: "web1", Runner: session}})
			if err != nil {
				t.Fatalf("take: got %v, want the lock", err)
			}
			guard, begin := set.Guards()[0], time.Now()
			at(begin, 21)
			var lost *LostError
			var silent *NoAnswerError
			if err := guard.Check(t.Context()); !errors.As(err, &lost) || !errors.As(err, &silent) || silent.After != 2*time.Minute {
				t.Errorf("Check after the suspension: got %v, want a LostError for an answer after 2m", err)
			}
			if err := set.Release(t.Context()); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
		})
	})
}
