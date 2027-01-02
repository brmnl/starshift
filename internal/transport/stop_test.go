package transport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/stop"
)

// The error of work that was ended tells a signal and the limit of the
// option --timeout apart by the reason of the context, whatever the two
// have in common otherwise.
//
// Spec: CLI-032
// Spec: CLI-009
func TestDialer_EndedBySignalOrByTheLimitOfTheInvocation(t *testing.T) {
	t.Run("signal", func(t *testing.T) {
		// The invocation has a limit as well, which is not reached.
		f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{Timeout: 10 * time.Minute}, exampleServers(2))
		ctx, end := context.WithCancelCause(context.Background())
		defer end(nil)
		ctx, cancel := stop.WithTimeout(ctx, 10*time.Minute, "10m")
		defer cancel()
		timer := time.AfterFunc(300*time.Millisecond, func() { end(&stop.EndError{Signal: stop.Interrupt}) })
		defer timer.Stop()
		for _, result := range f.dialer.ConnectAll(ctx, []Target{{Server: "web1"}, {Server: "web2"}}) {
			var reason *stop.EndError
			if !errors.As(result.Err, &reason) || reason.Signal != stop.Interrupt || code(result.Err) != "" {
				t.Errorf("%s: got the error %v, want one that wraps the signal as its reason and has no code", result.Server, result.Err)
			}
			if result.Connection != nil {
				t.Errorf("%s: got a connection, want none", result.Server)
			}
		}
	})
	t.Run("limit_of_the_invocation", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{}, exampleServers(1))
		ctx, cancel := stop.WithTimeout(context.Background(), 300*time.Millisecond, "300ms")
		defer cancel()
		_, err := f.dialer.Connect(ctx, Target{Server: "web1"})
		e := structured(t, err)
		if e.Code != exit.TimeoutInvocation || e.Class != exit.Failed || e.Scope.Server != "web1" {
			t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1", e.Code, e.Class, e.Scope.Server, exit.TimeoutInvocation, exit.Failed)
		}
		if text := e.Message + " " + e.Cause; !strings.Contains(text, "--timeout") || !strings.Contains(text, "300ms") {
			t.Errorf("error: got %q, want the option --timeout and its value 300ms", text)
		}
	})
}

// An invocation that ends at once ends a client that is establishing a
// connection, although nothing ended the context of the call, and starts
// no client afterwards.
//
// Spec: CLI-033
func TestDialer_EndAtOnceEndsTheClients(t *testing.T) {
	f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{}, exampleServers(1))
	ctx, control := stop.NewContext(context.Background())

	var call sync.WaitGroup
	var err error
	call.Go(func() { _, err = f.dialer.Connect(ctx, Target{Server: "web1"}) })
	// The client has been started when it has recorded its start. Its
	// first start reported the version.
	deadline := time.Now().Add(30 * time.Second)
	for len(starts(t, f.directory)) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("start of the client: got none within 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	begin := time.Now()
	control.EndAtOnce()
	call.Wait()
	// The time limit of the attempt is 45s: the call ended because its
	// client was ended.
	if elapsed := time.Since(begin); err == nil || elapsed > 20*time.Second {
		t.Errorf("Connect: got the error %v after %s, want an error at once", err, elapsed.Round(time.Millisecond))
	}
	before := len(starts(t, f.directory))
	if _, err := f.dialer.Connect(ctx, Target{Server: "web1"}); err == nil {
		t.Errorf("Connect after the end at once: got no error, want one")
	}
	if after := len(starts(t, f.directory)); after != before {
		t.Errorf("starts of the client after the end at once: got %d more, want none", after-before)
	}
}

// Spec: HST-039
func TestDialer_Parallel(t *testing.T) {
	tests := []struct {
		name     string
		settings Settings
		want     int
	}{
		{name: "default", settings: Settings{}, want: DefaultConnectParallel},
		{name: "one", settings: Settings{ConnectParallel: 1}, want: 1},
		{name: "many", settings: Settings{ConnectParallel: 64}, want: 64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(t, behaviour{}, tt.settings, exampleServers(1))
			if got := f.dialer.Parallel(); got != tt.want {
				t.Errorf("Parallel: got %d, want %d", got, tt.want)
			}
		})
	}
}

// A signal leaves the project file as it was or with the whole change. A
// context that has ended begins no change and creates nothing. A context
// that ends while the lock is awaited ends the wait. A context that ends
// after the lock was taken does not end the change, which is completed.
//
// Spec: HST-023
// Spec: CLI-032
func TestProjectTrust_ContextThatEnds(t *testing.T) {
	key := exampleKey(t, 1)
	reason := &stop.EndError{Signal: stop.Interrupt}
	// hold takes the lock as another invocation does and returns the
	// function that gives it up.
	hold := func(t *testing.T, root string) func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(root, projectFolder), 0o750); err != nil {
			t.Fatalf("creating the folder of the project: %v", err)
		}
		lock, err := os.OpenFile(filepath.Join(root, projectFolder, projectTrustLock), os.O_RDONLY|os.O_CREATE, 0o600) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil {
			t.Fatalf("opening the lock file: %v", err)
		}
		if free, err := lockExclusive(lock); err != nil || !free {
			t.Fatalf("taking the lock: got %t and the error %v, want the lock", free, err)
		}
		return func() {
			if err := lock.Close(); err != nil {
				t.Errorf("closing the lock file: %v", err)
			}
		}
	}

	t.Run("ended_before_the_change", func(t *testing.T) {
		project, root := newProject(t)
		ctx, end := context.WithCancelCause(context.Background())
		end(reason)
		for name, change := range map[string]func(context.Context, string, []HostKey, string) (bool, error){"Add": project.Add, "Replace": project.Replace} {
			changed, err := change(ctx, "web1.example.com", []HostKey{key}, "web1")
			if changed || !errors.Is(err, reason) {
				t.Errorf("%s: got changed %t and the error %v, want no change and the reason of the context", name, changed, err)
			}
		}
		if _, err := os.Stat(filepath.Join(root, projectFolder)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("folder of the project: got the error %v, want no folder created", err)
		}
	})

	t.Run("ended_while_the_lock_is_awaited", func(t *testing.T) {
		project, root := newProject(t)
		before := exampleLine(t, "old.example.com", 2) + "\n"
		writeProjectFile(t, root, before)
		defer hold(t, root)()
		ctx, end := context.WithCancelCause(context.Background())
		defer end(nil)
		// The signal arrives in the first wait for the lock.
		waiting := project.WithSleep(func(ctx context.Context, _ time.Duration) error {
			end(reason)
			return ctx.Err()
		})
		changed, err := waiting.Add(ctx, "web1.example.com", []HostKey{key}, "web1")
		if changed || !errors.Is(err, reason) {
			t.Errorf("Add: got changed %t and the error %v, want no change and the reason of the context", changed, err)
		}
		if got, _ := readProjectFile(t, root); got != before {
			t.Errorf("project file: got %q, want the previous content, %q", got, before)
		}
		if got := strings.Join(entries(t, root), " "); got != "known_hosts trust.lock" {
			t.Errorf("folder of the project: got %q, want the project file and the lock file only", got)
		}
	})

	t.Run("ended_after_the_lock_was_taken", func(t *testing.T) {
		project, root := newProject(t)
		before := exampleLine(t, "old.example.com", 2) + "\n"
		writeProjectFile(t, root, before)
		release := hold(t, root)
		ctx, end := context.WithCancelCause(context.Background())
		defer end(nil)
		// The other writer gives the lock up, and the signal arrives
		// before the lock is tried again: the change then holds the lock
		// under a context that has ended.
		waiting := project.WithSleep(func(context.Context, time.Duration) error {
			release()
			end(reason)
			return nil
		})
		changed, err := waiting.Add(ctx, "web1.example.com", []HostKey{key}, "web1")
		if !changed || err != nil {
			t.Fatalf("Add: got changed %t and the error %v, want the whole change", changed, err)
		}
		want := before + recordLine("web1.example.com", key, "web1") + "\n"
		if got, _ := readProjectFile(t, root); got != want {
			t.Errorf("project file: got %q, want %q", got, want)
		}
		if got := strings.Join(entries(t, root), " "); got != "known_hosts trust.lock" {
			t.Errorf("folder of the project: got %q, want the project file and the lock file only", got)
		}
	})
}

// The runtime directory is removed once, whoever removes it: the orderly
// end of the invocation, and the end at once while the work still runs.
//
// Spec: HST-011
func TestRuntimeDir_RemovedFromTwoGoroutines(t *testing.T) {
	runtime, err := NewRuntimeDir(environment(t, nil))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	if _, err := runtime.WriteFile("ssh_config", []byte("Host *\n")); err != nil {
		t.Fatalf("WriteFile: got the error %v, want none", err)
	}
	problems := make([]error, 8)
	var group sync.WaitGroup
	for i := range problems {
		group.Go(func() { problems[i] = runtime.Remove() })
	}
	group.Wait()
	if err := errors.Join(problems...); err != nil {
		t.Errorf("Remove: got the error %v, want none", err)
	}
	if exists(t, runtime.Path()) {
		t.Errorf("runtime directory: got it after Remove, want none")
	}
}

// The processes that a client started for the jump servers end with the
// invocation as well.
//
// Spec: HST-015, CLI-033
func TestDialer_EndAtOnceEndsTheJumpProcesses(t *testing.T) {
	f := newFake(t, behaviour{Attempts: []attempt{{JumpLog: startedTwoLog + reachedOne, JumpProcess: true, Hang: true}}}, Settings{}, twoJumps())
	ctx, control := stop.NewContext(context.Background())
	var call sync.WaitGroup
	call.Go(func() {
		if _, err := f.dialer.Connect(ctx, Target{Server: "web1"}); err == nil {
			t.Error("Connect: got no error, want one")
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for !exists(t, filepath.Join(f.directory, jumpProcessFile)) {
		if time.Now().After(deadline) {
			t.Fatal("the client started no process for a jump server within 30s")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The transport looks for the processes of the client at an interval.
	time.Sleep(3 * time.Second)
	control.EndAtOnce()
	call.Wait()
	wantNoJumpProcess(t, f)
}
