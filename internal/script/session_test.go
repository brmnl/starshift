package script

import (
	"context"
	"errors"
	"maps"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The further lines of the holder file that the sessions of the tests
// write.
func holderInfo() []string {
	return []string{"kind=deploy", "release=20261229-143015-3f9a1c2b", "operator=ana@laptop"}
}

// holderOf returns the content of the holder file of an operation.
func holderOf(operation string) string {
	return operation + "\n" + strings.Join(holderInfo(), "\n") + "\n"
}

// request returns the request of a session for the lock of the project
// and environment of the fixture, with the times of the product except
// for the waits for the step lock, which are short.
func (f *fixture) request(operation string) SessionRequest {
	lock := f.namespace.Lock()
	return SessionRequest{
		Root:             f.root,
		Operation:        operation,
		Info:             holderInfo(),
		Lock:             lockOf(lock),
		EvictFile:        lock.EvictFile,
		FreezeFile:       lock.FreezeFile,
		ServerFreezeFile: state.ServerLock().FreezeFile,
		Dirs:             f.namespace.Dirs(),
		Lifetime:         30 * time.Second,
		StepWait:         5 * time.Second,
		EndWait:          5 * time.Second,
	}
}

// serverRequest returns the request of a session for the server-wide
// lock.
func (f *fixture) serverRequest(operation string) SessionRequest {
	lock := state.ServerLock()
	request := f.request(operation)
	request.Lock = lockOf(lock)
	request.EvictFile = lock.EvictFile
	request.FreezeFile = ""
	request.ServerFreezeFile = lock.FreezeFile
	request.Dirs = []string{state.IngressDir, state.GenerationsDir}
	return request
}

// within returns a context that ends after a time in which every step of
// a test ends, and with the test.
func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// start starts a session with the runner of the fixture. When the test
// ends, the session is ended, and the test fails if a process of the
// session survives.
func (f *fixture) start(request SessionRequest) *Session {
	f.t.Helper()
	s, err := StartSession(f.t.Context(), f.dir.Runner.(StreamRunner), request)
	if err != nil {
		f.t.Fatalf("StartSession: got %v, want no error", err)
	}
	group := pidOf(f.t, s)
	f.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.Close(ctx) // the test has stated how the session ends; here it only must end
		noSurvivor(f.t, group)
	})
	return s
}

// pidOf returns the process identifier of the shell of a session, which
// is the identifier of its process group.
func pidOf(t *testing.T, s *Session) int {
	t.Helper()
	local, ok := s.stream.(*LocalStream)
	if !ok {
		t.Fatalf("got a stream of the type %T, want a *LocalStream", s.stream)
	}
	return local.Pid()
}

// noSurvivor fails the test unless every process of a process group has
// ended.
func noSurvivor(t *testing.T, group int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := syscall.Kill(-group, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("process group %d: got %v from a signal 0 after 10 seconds, want no process left", group, err)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// acquire starts a session that must take its lock.
func (f *fixture) acquire(request SessionRequest) *Session {
	f.t.Helper()
	s := f.start(request)
	if err := s.Acquire(within(f.t)); err != nil {
		f.t.Fatalf("Acquire: got %v, want the lock", err)
	}
	return s
}

// await fails the test unless the condition holds within 20 seconds.
func await(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("got no %s within 20 seconds, want it", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// wantHolder fails the test unless the holder file of a lock has the
// content.
func (f *fixture) wantHolder(lock Lock, want string) {
	f.t.Helper()
	if got, _ := f.read(lock.HolderFile); got != want {
		f.t.Errorf("holder file %s: got %q, want %q", lock.HolderFile, got, want)
	}
}

// wantEnded fails the test unless err states that a session ended for the
// reason, with or without a stale holder file.
func wantEnded(t *testing.T, err error, reason string, stale bool) {
	t.Helper()
	var ended *SessionEndedError
	if !errors.As(err, &ended) || ended.Reason != reason || ended.Stale != stale {
		t.Errorf("got %v, want a SessionEndedError with the reason %q (stale: %t)", err, reason, stale)
	}
}

// A session takes a lock that is free: the lock files exist afterwards,
// the kernel lock is held, the holder file names the operation, and the
// step lock is free again. A release leaves the lock free and the holder
// file empty.
//
// Spec: STA-008, STA-011, STA-013
func TestSession_AcquireAndRelease(t *testing.T) {
	tests := []struct {
		name    string
		request func(f *fixture) SessionRequest
	}{
		{name: "lock_of_a_project_and_environment", request: func(f *fixture) SessionRequest { return f.request(operation) }},
		{name: "server_wide_lock", request: func(f *fixture) SessionRequest { return f.serverRequest(operation) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			request := tt.request(f)
			lock := request.Lock
			s := f.acquire(request)

			if f.free(lock.File) {
				t.Errorf("got a free kernel lock on %s, want it held by the session", lock.File)
			}
			if !f.free(lock.StepFile) {
				t.Errorf("got a held step lock after the acquisition, want it free")
			}
			f.wantHolder(lock, holderOf(operation))
			for _, file := range []string{lock.File, lock.StepFile, lock.HolderFile} {
				if got := f.mode(file); got != state.FileMode {
					t.Errorf("mode of %s: got %s, want %s", file, got, state.FileMode)
				}
			}
			if content, _ := f.read(lock.File); content != "" {
				t.Errorf("lock file: got %q, want it empty", content)
			}
			if dir := strings.TrimSuffix(lock.File, "/lock"); dir != lock.File {
				for _, directory := range []string{dir, f.namespace.Dir()} {
					if got := f.mode(directory); got != state.DirMode {
						t.Errorf("mode of %s: got %s, want %s", directory, got, state.DirMode)
					}
				}
			}

			if err := s.Beat(within(t)); err != nil {
				t.Errorf("Beat: got %v, want an answer", err)
			}
			if err := s.Release(within(t)); err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
			if !f.free(lock.File) {
				t.Errorf("got a held kernel lock after the release, want it free")
			}
			f.wantHolder(lock, "")
			if _, exists := f.read(path.Dir(lock.HolderFile) + "/." + path.Base(lock.HolderFile) + ".tmp"); exists {
				t.Errorf("got a temporary file beside the holder file, want none")
			}
			// A second end of the session states the same and does nothing.
			wantEnded(t, s.Close(within(t)), EndReleased, false)
		})
	}
}

// A lock whose holder file names an operation while nobody holds the
// kernel lock is stale: the next session takes it, and the lock files are
// the same files as before.
//
// Spec: STA-011
func TestSession_AcquiresAStaleLock(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.mkdir(f.namespace.LockDir())
	f.mkdir(f.namespace.Dir())
	f.write(f.lock.File, "")
	f.write(f.lock.StepFile, "")
	f.write(f.lock.HolderFile, holderOf(otherOperation))
	before, err := f.files.Stat(f.lock.File)
	if err != nil {
		t.Fatalf("inspect the lock file: got %v, want no error", err)
	}

	f.acquire(f.request(operation))
	f.wantHolder(f.lock, holderOf(operation))
	after, err := f.files.Stat(f.lock.File)
	if err != nil {
		t.Fatalf("inspect the lock file: got %v, want no error", err)
	}
	if !os.SameFile(before, after) {
		t.Errorf("got another lock file after the acquisition, want the same file")
	}
}

// A session that finds the lock held takes nothing, changes nothing and
// reports the holder file of the holder.
//
// Spec: STA-009
func TestSession_HeldLockIsReportedWithItsHolder(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	first := f.acquire(f.request(operation))
	before := f.snapshot()

	second := f.start(f.request(otherOperation))
	err := second.Acquire(within(t))
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("Acquire: got %v, want a HeldError", err)
	}
	if string(held.Holder) != holderOf(operation) || held.Lock != f.lock {
		t.Errorf("got the holder %q of the lock %v, want %q of %v", held.Holder, held.Lock, holderOf(operation), f.lock)
	}
	f.unchanged(before)
	if !f.free(f.lock.StepFile) {
		t.Errorf("got a held step lock after the failed attempt, want it free")
	}
	if err := first.Beat(within(t)); err != nil {
		t.Errorf("Beat of the holder: got %v, want an answer", err)
	}
}

// Of two sessions that start at the same moment, exactly one takes the
// lock, and the other one is told the holder file of that one.
//
// Spec: STA-009
func TestSession_TwoContenders(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	const rounds = 25
	operations := []string{operation, otherOperation}
	for round := range rounds {
		sessions := make([]*Session, len(operations))
		results := make([]error, len(operations))
		for i, op := range operations {
			sessions[i] = f.start(f.request(op))
		}
		var group sync.WaitGroup
		for i := range sessions {
			group.Add(1)
			go func() {
				defer group.Done()
				results[i] = sessions[i].Acquire(within(t))
			}()
		}
		group.Wait()

		// The session that took the lock, and the holder file that it
		// wrote.
		var winner *Session
		var holder string
		for i, err := range results {
			if err == nil {
				if winner != nil {
					t.Fatalf("round %d: got two sessions that hold the lock, want exactly one", round)
				}
				winner, holder = sessions[i], holderOf(operations[i])
			}
		}
		if winner == nil {
			t.Fatalf("round %d: got %v and %v, want exactly one session that holds the lock", round, results[0], results[1])
		}
		for _, err := range results {
			var held *HeldError
			if err != nil && (!errors.As(err, &held) || string(held.Holder) != holder) {
				t.Fatalf("round %d: got %v, want a HeldError with the holder file of the winner", round, err)
			}
		}
		f.wantHolder(f.lock, holder)
		if err := winner.Release(within(t)); err != nil {
			t.Fatalf("round %d: Release: got %v, want no error", round, err)
		}
		f.wantHolder(f.lock, "")
	}
}

// A session that may repeat the acquisition takes the lock when the holder
// releases it, and gives up when the time has passed.
//
// Spec: STA-013
func TestSession_RepeatedAcquisition(t *testing.T) {
	t.Run("the_holder_releases", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		first := f.acquire(f.serverRequest(operation))
		request := f.serverRequest(otherOperation)
		request.Repeat = 30 * time.Second
		second := f.start(request)
		result := make(chan error, 1)
		go func() { result <- second.Acquire(within(t)) }()

		// The waiting session has tried once when the step lock was taken
		// and released; the holder file is still that of the holder.
		select {
		case err := <-result:
			t.Fatalf("Acquire while the lock is held: got %v, want it to wait", err)
		case <-time.After(300 * time.Millisecond):
		}
		if err := first.Release(within(t)); err != nil {
			t.Fatalf("Release: got %v, want no error", err)
		}
		if err := <-result; err != nil {
			t.Fatalf("Acquire after the release: got %v, want the lock", err)
		}
		f.wantHolder(request.Lock, holderOf(otherOperation))
	})
	t.Run("the_time_passes", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.acquire(f.serverRequest(operation))
		request := f.serverRequest(otherOperation)
		request.Repeat = 2 * time.Second
		second := f.start(request)
		start := time.Now()
		err := second.Acquire(within(t))
		var held *HeldError
		if !errors.As(err, &held) || string(held.Holder) != holderOf(operation) {
			t.Fatalf("Acquire: got %v, want a HeldError with the holder", err)
		}
		// The session counts whole seconds of the clock.
		if waited := time.Since(start); waited < time.Second || waited > 10*time.Second {
			t.Errorf("waited %s, want 2s to within one second", waited)
		}
		f.wantHolder(request.Lock, holderOf(operation))
	})
	t.Run("the_input_ends_while_it_waits", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.acquire(f.serverRequest(operation))
		request := f.serverRequest(otherOperation)
		request.Repeat = 30 * time.Second
		second := f.start(request)
		wantEnded(t, second.Close(within(t)), EndInput, false)
		f.wantHolder(request.Lock, holderOf(operation))
	})
}

// A freeze file refuses the lock: the session closes the lock, writes no
// holder file and reports the file. The lock commands take the lock all
// the same. A held lock is reported before a freeze.
//
// Spec: STA-009
func TestSession_Freeze(t *testing.T) {
	const freeze = `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}` + "\n"
	serverFreeze := state.ServerLock().FreezeFile
	tests := []struct {
		name string
		// prepare sets the freeze and returns the request.
		prepare func(f *fixture) SessionRequest
		// file is the freeze file that applies; empty when the lock is
		// taken.
		file       string
		serverWide bool
		content    string
	}{
		{
			name: "freeze_of_the_project_and_environment",
			prepare: func(f *fixture) SessionRequest {
				f.mkdir(f.namespace.Dir())
				f.write(f.namespace.Lock().FreezeFile, freeze)
				return f.request(operation)
			},
			file: "projects/shop/production/freeze", content: freeze,
		},
		{
			name: "freeze_of_the_server",
			prepare: func(f *fixture) SessionRequest {
				f.write(serverFreeze, freeze)
				return f.request(operation)
			},
			file: serverFreeze, serverWide: true, content: freeze,
		},
		{
			name: "freeze_of_the_server_for_the_server_wide_lock",
			prepare: func(f *fixture) SessionRequest {
				f.write(serverFreeze, freeze)
				return f.serverRequest(operation)
			},
			file: serverFreeze, serverWide: true, content: freeze,
		},
		{
			name: "freeze_of_another_project",
			prepare: func(f *fixture) SessionRequest {
				f.mkdir("projects/blog/production")
				f.write("projects/blog/production/freeze", freeze)
				return f.request(operation)
			},
		},
		{
			name: "freeze_of_a_project_for_the_server_wide_lock",
			prepare: func(f *fixture) SessionRequest {
				f.mkdir(f.namespace.Dir())
				f.write(f.namespace.Lock().FreezeFile, freeze)
				return f.serverRequest(operation)
			},
		},
		{
			name: "freeze_that_is_empty",
			prepare: func(f *fixture) SessionRequest {
				f.write(serverFreeze, "")
				return f.request(operation)
			},
			file: serverFreeze, serverWide: true,
		},
		{
			name: "freeze_that_is_a_directory",
			prepare: func(f *fixture) SessionRequest {
				f.mkdir(serverFreeze)
				return f.request(operation)
			},
			file: serverFreeze, serverWide: true,
		},
		{
			name: "freeze_that_is_a_dangling_link",
			prepare: func(f *fixture) SessionRequest {
				if err := f.files.Symlink("missing", serverFreeze); err != nil {
					f.t.Fatalf("create a symbolic link: got %v, want no error", err)
				}
				return f.request(operation)
			},
			file: serverFreeze, serverWide: true,
		},
		{
			name: "lock_command",
			prepare: func(f *fixture) SessionRequest {
				f.write(serverFreeze, freeze)
				request := f.request(operation)
				request.IgnoreFreeze = true
				return request
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			request := tt.prepare(f)
			s := f.start(request)
			err := s.Acquire(within(t))
			if tt.file == "" {
				if err != nil {
					t.Fatalf("Acquire: got %v, want the lock", err)
				}
				f.wantHolder(request.Lock, holderOf(operation))
				return
			}
			var frozen *FrozenError
			if !errors.As(err, &frozen) {
				t.Fatalf("Acquire: got %v, want a FrozenError", err)
			}
			if frozen.File != tt.file || frozen.ServerWide != tt.serverWide || string(frozen.Content) != tt.content {
				t.Errorf("got the freeze %q (server-wide: %t) with %q, want %q (server-wide: %t) with %q",
					frozen.File, frozen.ServerWide, frozen.Content, tt.file, tt.serverWide, tt.content)
			}
			if !f.free(request.Lock.File) || !f.free(request.Lock.StepFile) {
				t.Errorf("got a held lock or step lock after the refusal, want both free")
			}
			if _, exists := f.read(request.Lock.HolderFile); exists {
				t.Errorf("got a holder file after the refusal, want none")
			}
		})
	}

	t.Run("held_lock_is_reported_before_a_freeze", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.acquire(f.request(operation))
		f.write(serverFreeze, freeze)
		var held *HeldError
		if err := f.start(f.request(otherOperation)).Acquire(within(t)); !errors.As(err, &held) {
			t.Errorf("Acquire: got %v, want a HeldError", err)
		}
	})
}

// At the end of its input the session writes the holder file empty and
// frees the lock.
//
// Spec: STA-011
func TestSession_EndOfInput(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	s := f.acquire(f.request(operation))
	wantEnded(t, s.Close(within(t)), EndInput, false)
	if !f.free(f.lock.File) {
		t.Errorf("got a held kernel lock after the end of the input, want it free")
	}
	f.wantHolder(f.lock, "")
}

// A session without a heartbeat ends itself after its lifetime, and a
// session that receives heartbeats lives on.
//
// Spec: STA-011, STA-012
func TestSession_Lifetime(t *testing.T) {
	t.Run("missed_heartbeat", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		request := f.request(operation)
		request.Lifetime = time.Second
		s := f.acquire(request)
		start := time.Now()
		await(t, "free lock", func() bool { return f.free(f.lock.File) })
		if lived := time.Since(start); lived < 900*time.Millisecond {
			t.Errorf("the session ended after %s, want it to live for its lifetime of 1s", lived)
		}
		// The heartbeat that follows is not answered: the session has ended.
		wantEnded(t, s.Beat(within(t)), EndExpired, false)
		f.wantHolder(f.lock, "")
	})
	t.Run("heartbeats_keep_the_session", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		request := f.request(operation)
		request.Lifetime = 2 * time.Second
		s := f.acquire(request)
		for start := time.Now(); time.Since(start) < 3500*time.Millisecond; time.Sleep(200 * time.Millisecond) {
			if err := s.Beat(within(t)); err != nil {
				t.Fatalf("Beat after %s: got %v, want an answer", time.Since(start), err)
			}
		}
		if f.free(f.lock.File) {
			t.Errorf("got a free lock after 3.5s with heartbeats and a lifetime of 2s, want it held")
		}
		f.wantHolder(f.lock, holderOf(operation))
	})
}

// killShell kills the shell of a session and nothing else, as a signal on
// the server does.
func killShell(t *testing.T, s *Session) {
	t.Helper()
	if err := syscall.Kill(pidOf(t, s), syscall.SIGKILL); err != nil {
		t.Fatalf("kill the shell: got %v, want no error", err)
	}
}

// A session that is killed leaves a stale lock: the kernel frees the lock
// at once, and the holder file still names the operation. A fixed script
// of the dead operation changes nothing, before and after the next
// session has taken the lock.
//
// Spec: STA-011, STA-012
func TestSession_Killed(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	s := f.acquire(f.request(operation))
	f.mkdir(f.namespace.ServicesDir())
	path := f.namespace.ServicesDir() + "/web.json"
	if err := f.dir.WriteFile(within(t), path, []byte("of the holder")); err != nil {
		t.Fatalf("WriteFile of the holder: got %v, want no error", err)
	}

	killShell(t, s)
	await(t, "free lock", func() bool { return f.free(f.lock.File) })
	f.wantHolder(f.lock, holderOf(operation))
	var failed *FailedError
	if err := s.Beat(within(t)); !errors.As(err, &failed) || failed.Stage != StageShell {
		t.Errorf("Beat after the kill: got %v, want a FailedError of the shell", err)
	}

	var lost *LockLostError
	err := f.dir.WriteFile(within(t), path, []byte("of the dead operation"))
	if !errors.As(err, &lost) || lost.Reason != LostFree {
		t.Errorf("WriteFile of the dead operation: got %v, want a LockLostError with the reason %q", err, LostFree)
	}

	f.acquire(f.request(otherOperation))
	f.wantHolder(f.lock, holderOf(otherOperation))
	err = f.dir.WriteFile(within(t), path, []byte("of the dead operation"))
	if !errors.As(err, &lost) || lost.Reason != LostHolder {
		t.Errorf("WriteFile of the dead operation: got %v, want a LockLostError with the reason %q", err, LostHolder)
	}
	if got, _ := f.read(path); got != "of the holder" {
		t.Errorf("content: got %q, want what the holder wrote while it held the lock", got)
	}
}

// A fixed script of the holder changes a file while the session holds the
// lock, and a fixed script of another operation is refused.
//
// Spec: STA-008, STA-012
func TestSession_CheckOfEveryFileChange(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	s := f.acquire(f.request(operation))
	path := f.namespace.Dir() + "/services/web.json"

	if err := f.dir.MakeDir(within(t), f.namespace.ServicesDir()); err != nil {
		t.Fatalf("MakeDir of the holder: got %v, want no error", err)
	}
	if err := f.dir.WriteFile(within(t), path, []byte("of the holder")); err != nil {
		t.Fatalf("WriteFile of the holder: got %v, want no error", err)
	}
	other := f.dir
	other.Operation = otherOperation
	var lost *LockLostError
	if err := other.WriteFile(within(t), path, []byte("of another operation")); !errors.As(err, &lost) || lost.Reason != LostHolder {
		t.Errorf("WriteFile of another operation: got %v, want a LockLostError with the reason %q", err, LostHolder)
	}
	if got, _ := f.read(path); got != "of the holder" {
		t.Errorf("content: got %q, want what the holder wrote", got)
	}

	// After the release, the former holder is refused too.
	if err := s.Release(within(t)); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	if err := f.dir.RemoveFile(within(t), path); !errors.As(err, &lost) || lost.Reason != LostHolder {
		t.Errorf("RemoveFile after the release: got %v, want a LockLostError with the reason %q", err, LostHolder)
	}
}

// A removal deletes the directory of the project and environment, with
// the holder file, while its session holds the lock. The end of the
// session then writes no holder file and creates no directory, whether it
// is a release or the end of the input; the lock is free and its files
// stay. The next session creates the directory and writes its holder
// file, with the same lock files.
//
// Spec: STA-006, STA-011
func TestSession_EndAfterTheRemovalOfTheDirectory(t *testing.T) {
	tests := []struct {
		name   string
		end    func(ctx context.Context, s *Session) error
		reason string
	}{
		{name: "release", end: func(ctx context.Context, s *Session) error { return s.Release(ctx) }},
		{name: "end_of_the_input", end: func(ctx context.Context, s *Session) error { return s.Close(ctx) }, reason: EndInput},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			s := f.acquire(f.request(operation))
			inodes := map[string]uint64{}
			for _, file := range []string{f.lock.File, f.lock.StepFile} {
				inodes[file] = inodeOf(t, f, file)
			}
			if err := f.dir.RemoveDirectory(within(t), f.namespace.Dir()); err != nil {
				t.Fatalf("RemoveDirectory: got %v, want no error", err)
			}
			err := tt.end(within(t), s)
			if tt.reason == "" && err != nil {
				t.Errorf("Release: got %v, want no error", err)
			}
			if tt.reason != "" {
				wantEnded(t, err, tt.reason, false)
			}
			if !f.free(f.lock.File) {
				t.Errorf("got a held kernel lock after the end, want it free")
			}
			after := f.snapshot()
			want := map[string]string{"locks": "directory", "locks/shop": "directory", f.namespace.LockDir(): "directory", f.lock.File: "file:", f.lock.StepFile: "file:", "projects": "directory", "projects/shop": "directory"}
			if !maps.Equal(after, want) {
				t.Errorf("state directory after the end: got %v, want %v", after, want)
			}

			next := f.acquire(f.request(otherOperation))
			f.wantHolder(f.lock, holderOf(otherOperation))
			for file, inode := range inodes {
				if got := inodeOf(t, f, file); got != inode {
					t.Errorf("inode of %s: got %d, want %d, the same file", file, got, inode)
				}
			}
			if err := next.Release(within(t)); err != nil {
				t.Errorf("Release of the next session: got %v, want no error", err)
			}
			f.wantHolder(f.lock, "")
		})
	}
}

// inodeOf returns the inode number of a file of the fixture.
func inodeOf(t *testing.T, f *fixture, path string) uint64 {
	t.Helper()
	info, err := f.files.Lstat(path)
	if err != nil {
		t.Fatalf("inspect %s: got %v, want no error", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("inspect %s: got no inode number, want one", path)
	}
	return stat.Ino
}

// An eviction file that names the operation ends the session at its next
// heartbeat. A file that names another operation, or that cannot be read,
// is ignored.
//
// Spec: STA-012
func TestSession_Eviction(t *testing.T) {
	evictionOf := func(operation string) string {
		return `{"format": 1, "operation": "` + operation + `", "operator": "ben@laptop", "account": "ops", "time": "2026-12-29T15:00:00Z"}` + "\n"
	}
	tests := []struct {
		name    string
		write   func(f *fixture, file string)
		evicted bool
	}{
		{name: "names_the_operation", write: func(f *fixture, file string) { f.write(file, evictionOf(operation)) }, evicted: true},
		{
			name: "names_the_operation_in_another_layout",
			write: func(f *fixture, file string) {
				f.write(file, "{\n  \"format\": 1,\n  \"operation\" :\t\""+operation+"\"\n}\n")
			},
			evicted: true,
		},
		{name: "names_another_operation", write: func(f *fixture, file string) { f.write(file, evictionOf(otherOperation)) }},
		{name: "names_a_longer_identifier", write: func(f *fixture, file string) { f.write(file, evictionOf(operation+"00")) }},
		{name: "is_empty", write: func(f *fixture, file string) { f.write(file, "") }},
		{name: "is_no_json", write: func(f *fixture, file string) { f.write(file, operation+"\n") }},
		{name: "is_a_directory", write: func(f *fixture, file string) { f.mkdir(file) }},
		{name: "is_missing", write: func(*fixture, string) {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			request := f.request(operation)
			s := f.acquire(request)
			if err := s.Beat(within(t)); err != nil {
				t.Fatalf("Beat before the eviction: got %v, want an answer", err)
			}
			tt.write(f, request.EvictFile)
			err := s.Beat(within(t))
			if !tt.evicted {
				if err != nil {
					t.Errorf("Beat: got %v, want an answer", err)
				}
				f.wantHolder(f.lock, holderOf(operation))
				return
			}
			wantEnded(t, err, EndEvicted, false)
			if !f.free(f.lock.File) {
				t.Errorf("got a held kernel lock after the eviction, want it free")
			}
			f.wantHolder(f.lock, "")
			if _, exists := f.read(request.EvictFile); !exists {
				t.Errorf("got no eviction file after the eviction, want the session to leave it")
			}
		})
	}

	t.Run("server_wide_lock", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		request := f.serverRequest(operation)
		s := f.acquire(request)
		f.write(request.EvictFile, evictionOf(operation))
		wantEnded(t, s.Beat(within(t)), EndEvicted, false)
		f.wantHolder(request.Lock, "")
	})
}

// While a fixed script of an earlier operation holds the shared step
// lock, no session takes the lock, and a session that ends then leaves
// the holder file as it is.
//
// Spec: STA-009, STA-011
func TestSession_StepLockHeld(t *testing.T) {
	t.Run("acquisition", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		f.mkdir(f.namespace.LockDir())
		f.write(f.lock.File, "")
		f.write(f.lock.StepFile, "")
		f.hold(f.lock.StepFile, syscall.LOCK_SH)
		before := f.snapshot()
		request := f.request(operation)
		request.StepWait = time.Second
		var busy *StepLockBusyError
		if err := f.start(request).Acquire(within(t)); !errors.As(err, &busy) || busy.Lock != f.lock {
			t.Fatalf("Acquire: got %v, want a StepLockBusyError for the lock", err)
		}
		f.unchanged(before)
		if !f.free(f.lock.File) {
			t.Errorf("got a held kernel lock, want it free")
		}
	})
	t.Run("end", func(t *testing.T) {
		t.Parallel()
		f := bareFixture(t)
		request := f.request(operation)
		request.EndWait = time.Second
		s := f.acquire(request)
		f.hold(f.lock.StepFile, syscall.LOCK_SH)
		wantEnded(t, s.Release(within(t)), EndReleased, true)
		if !f.free(f.lock.File) {
			t.Errorf("got a held kernel lock after the end, want it free")
		}
		f.wantHolder(f.lock, holderOf(operation))
	})
}

// A child of the session keeps the step lock and never the lock: when the
// session is killed while its child writes the holder file, the kernel
// lock is free at once, and no session takes the lock before the child
// has ended.
//
// Spec: STA-011
func TestSession_ChildrenKeepTheStepLockOnly(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	// The lock files exist, so that the first flush of a directory is the
	// one of the holder file.
	f.mkdir(f.namespace.LockDir())
	f.mkdir(f.namespace.Dir())
	f.write(f.lock.File, "")
	f.write(f.lock.StepFile, "")
	blocked := blockSync(t, f, "directory")
	stuck := *f
	stuck.dir.Runner = blocked.dir.Runner
	s := stuck.start(f.request(operation))
	blocked.wait()

	if f.free(f.lock.File) {
		t.Fatalf("got a free kernel lock while the session writes its holder file, want it held")
	}
	killShell(t, s)
	await(t, "free lock", func() bool { return f.free(f.lock.File) })
	if f.free(f.lock.StepFile) {
		t.Errorf("got a free step lock while the child of the killed session runs, want it held")
	}
	request := f.request(otherOperation)
	request.StepWait = time.Second
	var busy *StepLockBusyError
	if err := f.start(request).Acquire(within(t)); !errors.As(err, &busy) {
		t.Errorf("Acquire while the child runs: got %v, want a StepLockBusyError", err)
	}

	// The child ends with its process group, and the lock can be taken.
	if err := s.stream.Kill(); err != nil {
		t.Fatalf("kill the process group: got %v, want no error", err)
	}
	await(t, "free step lock", func() bool { return f.free(f.lock.StepFile) })
	f.acquire(f.request(otherOperation))
	f.wantHolder(f.lock, holderOf(otherOperation))
}

// The session runs with Bash, flock and five core file utilities on the
// search path, and with nothing else.
//
// Spec: HST-037
func TestSession_NeedsOnlyTheStatedUtilities(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	f.dir.Runner = LocalRunner{Path: toolDir(t, "bash", "flock", "mkdir", "chmod", "sync", "mv", "rm")}
	f.write(state.ServerLock().EvictFile, "{}")
	s := f.acquire(f.request(operation))
	if err := s.Beat(within(t)); err != nil {
		t.Errorf("Beat: got %v, want an answer", err)
	}
	var held *HeldError
	if err := f.start(f.request(otherOperation)).Acquire(within(t)); !errors.As(err, &held) {
		t.Errorf("Acquire of a second session: got %v, want a HeldError", err)
	}
	if err := s.Release(within(t)); err != nil {
		t.Errorf("Release: got %v, want no error", err)
	}
	f.wantHolder(f.lock, "")
}

// A line that the session does not know ends it as a release does, with
// the reason of a broken protocol. No line is read as a command.
//
// Spec: HST-036, SEC-015
func TestSession_UnknownLine(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{name: "empty", line: ""},
		{name: "heartbeat_without_a_number", line: "beat"},
		{name: "heartbeat_with_an_empty_number", line: "beat "},
		{name: "heartbeat_with_letters", line: "beat x"},
		{name: "heartbeat_with_two_numbers", line: "beat 1 2"},
		{name: "heartbeat_with_a_sign", line: "beat -1"},
		{name: "heartbeat_with_19_digits", line: "beat 1234567890123456789"},
		{name: "release_in_upper_case", line: "RELEASE"},
		{name: "command", line: "touch marker"},
		{name: "command_substitution", line: "beat $(touch marker)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			s := f.acquire(f.request(operation))
			if _, err := s.stream.Write([]byte(tt.line + "\n")); err != nil {
				t.Fatalf("write the line: got %v, want no error", err)
			}
			wantEnded(t, s.Close(within(t)), EndProtocol, false)
			f.wantHolder(f.lock, "")
			for found := range f.snapshot() {
				if strings.HasSuffix(found, "marker") {
					t.Errorf("got the file %q, want no line read as a command", found)
				}
			}
		})
	}
}
