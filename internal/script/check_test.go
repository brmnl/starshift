package script

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// changes returns one change of each script, as functions that a test of
// the check runs against a fixture. Each would change the file "web.json"
// of the service records or the directory beside it.
func changes(t *testing.T, f *fixture) map[string]func() error {
	t.Helper()
	services := f.namespace.ServicesDir()
	return map[string]func() error{
		"write_new":  func() error { return f.dir.WriteFile(t.Context(), services+"/new.json", []byte("new")) },
		"replace":    func() error { return f.dir.WriteFile(t.Context(), services+"/web.json", []byte("new")) },
		"remove":     func() error { return f.dir.RemoveFile(t.Context(), services+"/web.json") },
		"make_dir":   func() error { return f.dir.MakeDir(t.Context(), f.namespace.ReleasesDir()) },
		"make_dirs":  func() error { return f.dir.MakeDir(t.Context(), "projects/blog/staging") },
		"write_top":  func() error { return f.dir.WriteFile(t.Context(), "freeze", []byte("{}")) },
		"remove_top": func() error { return f.dir.RemoveFile(t.Context(), state.VersionFile) },
	}
}

// prepared returns a fixture with a service record and the file VERSION,
// which the changes of the tests would replace or delete.
func prepared(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.mkdir(f.namespace.ServicesDir())
	f.write(f.namespace.ServicesDir()+"/web.json", "old")
	f.write(state.VersionFile, "{\"format\": 1}\n")
	return f
}

// Spec: STA-012
func TestCheck_LockLost(t *testing.T) {
	tests := []struct {
		name string
		// lose brings the lock of the fixture into the state of the case.
		lose   func(f *fixture)
		reason string
	}{
		{
			name: "holder_file_names_another_operation",
			lose: func(f *fixture) {
				f.write(f.lock.HolderFile, otherOperation+"\nkind=deploy\n")
			},
			reason: LostHolder,
		},
		{
			name: "holder_file_names_the_operation_in_its_second_line",
			lose: func(f *fixture) {
				f.write(f.lock.HolderFile, otherOperation+"\n"+operation+"\n")
			},
			reason: LostHolder,
		},
		{
			name:   "holder_file_is_empty",
			lose:   func(f *fixture) { f.write(f.lock.HolderFile, "") },
			reason: LostHolder,
		},
		{
			name:   "holder_file_has_another_first_line",
			lose:   func(f *fixture) { f.write(f.lock.HolderFile, " "+operation+"\n") },
			reason: LostHolder,
		},
		{
			name:   "holder_file_cannot_be_parsed",
			lose:   func(f *fixture) { f.write(f.lock.HolderFile, "\x00\xff\n\n"+operation+"\n") },
			reason: LostHolder,
		},
		{
			name: "holder_file_is_missing",
			lose: func(f *fixture) {
				if err := f.files.Remove(f.lock.HolderFile); err != nil {
					f.t.Fatalf("remove the holder file: got %v, want no error", err)
				}
			},
			reason: LostHolder,
		},
		{
			name: "holder_file_is_a_directory",
			lose: func(f *fixture) {
				if err := f.files.Remove(f.lock.HolderFile); err != nil {
					f.t.Fatalf("remove the holder file: got %v, want no error", err)
				}
				f.mkdir(f.lock.HolderFile)
			},
			reason: LostHolder,
		},
		{
			// The state "stale": the session was killed, and the holder
			// file still names the operation.
			name:   "nobody_holds_the_lock_file",
			lose:   func(f *fixture) { f.release() },
			reason: LostFree,
		},
		{
			name: "the_lock_file_is_held_in_shared_mode_only",
			lose: func(f *fixture) {
				f.release()
				f.hold(f.lock.File, syscall.LOCK_SH)
			},
			reason: LostFree,
		},
		{
			name: "lock_file_is_missing",
			lose: func(f *fixture) {
				if err := f.files.Remove(f.lock.File); err != nil {
					f.t.Fatalf("remove the lock file: got %v, want no error", err)
				}
			},
			reason: LostMissing,
		},
		{
			name: "step_lock_file_is_missing",
			lose: func(f *fixture) {
				if err := f.files.Remove(f.lock.StepFile); err != nil {
					f.t.Fatalf("remove the step lock file: got %v, want no error", err)
				}
			},
			reason: LostMissing,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := prepared(t)
			tt.lose(f)
			before := f.snapshot()
			for name, change := range changes(t, f) {
				err := change()
				var lost *LockLostError
				if !errors.As(err, &lost) {
					t.Fatalf("%s: got %v, want a LockLostError", name, err)
				}
				if lost.Lock != f.lock || lost.Reason != tt.reason {
					t.Errorf("%s: got the lock %+v and the reason %q, want %+v and %q", name, lost.Lock, lost.Reason, f.lock, tt.reason)
				}
			}
			f.unchanged(before)
			if _, exists := f.read(f.lock.StepFile); exists && !f.free(f.lock.StepFile) {
				t.Errorf("got a step lock that is still held, want it free after the scripts")
			}
		})
	}
}

// Spec: STA-012, STA-013
func TestCheck_BothLocks(t *testing.T) {
	server := lockOf(state.ServerLock())

	t.Run("both_held", func(t *testing.T) {
		f := prepared(t)
		f.addServerLock()
		f.mkdir(state.IngressDir)
		if err := f.dir.WriteFile(t.Context(), state.LiveFile, []byte("live")); err != nil {
			t.Fatalf("WriteFile: got %v, want no error", err)
		}
		if got, _ := f.read(state.LiveFile); got != "live" {
			t.Errorf("content: got %q, want %q", got, "live")
		}
	})

	tests := []struct {
		name   string
		lose   func(f *fixture, releaseServer func())
		lock   func(f *fixture) Lock
		reason string
	}{
		{
			name:   "server_wide_lock_is_free",
			lose:   func(_ *fixture, releaseServer func()) { releaseServer() },
			lock:   func(*fixture) Lock { return server },
			reason: LostFree,
		},
		{
			name:   "server_wide_lock_has_another_holder",
			lose:   func(f *fixture, _ func()) { f.write(server.HolderFile, otherOperation+"\n") },
			lock:   func(*fixture) Lock { return server },
			reason: LostHolder,
		},
		{
			name:   "lock_of_the_project_is_free",
			lose:   func(f *fixture, _ func()) { f.release() },
			lock:   func(f *fixture) Lock { return f.lock },
			reason: LostFree,
		},
		{
			name: "both_are_lost",
			lose: func(f *fixture, releaseServer func()) {
				f.write(f.lock.HolderFile, otherOperation+"\n")
				releaseServer()
			},
			lock:   func(f *fixture) Lock { return f.lock },
			reason: LostHolder,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := prepared(t)
			releaseServer := f.addServerLock()
			f.mkdir(state.IngressDir)
			tt.lose(f, releaseServer)
			before := f.snapshot()
			err := f.dir.WriteFile(t.Context(), state.LiveFile, []byte("live"))
			var lost *LockLostError
			if !errors.As(err, &lost) || lost.Lock != tt.lock(f) || lost.Reason != tt.reason {
				t.Errorf("WriteFile: got %v, want a LockLostError for %+v with the reason %q", err, tt.lock(f), tt.reason)
			}
			f.unchanged(before)
		})
	}
}

// A script waits for a step lock that an acquisition or the end of a
// session holds, and then changes nothing. The test sends a wait of one
// second in place of the five seconds of every other caller; the text of
// the script is the same.
func TestCheck_StepLockHeld(t *testing.T) {
	t.Parallel()
	f := prepared(t)
	f.dir.wait = 1
	f.hold(f.lock.StepFile, syscall.LOCK_EX)
	before := f.snapshot()

	start := time.Now()
	err := f.dir.WriteFile(t.Context(), f.namespace.ServicesDir()+"/web.json", []byte("new"))
	waited := time.Since(start)

	var busy *StepLockBusyError
	if !errors.As(err, &busy) || busy.Lock != f.lock {
		t.Errorf("WriteFile: got %v, want a StepLockBusyError for %+v", err, f.lock)
	}
	var lost *LockLostError
	if errors.As(err, &lost) {
		t.Errorf("WriteFile: got a LockLostError, want an error that differs from a lost lock")
	}
	if waited < 900*time.Millisecond || waited > 15*time.Second {
		t.Errorf("waited %s, want about 1 second", waited)
	}
	f.unchanged(before)
}

// recordingRunner keeps the values of the script that it was given and
// reports success.
type recordingRunner struct {
	values *[]byte
}

func (r recordingRunner) Run(_ context.Context, _ Script, values []byte) (Output, error) {
	*r.values = values
	return Output{Stdout: []byte("starshift done\n")}, nil
}

// Every script is told to wait 5 seconds for a step lock.
func TestDirectory_StepLockWait(t *testing.T) {
	lock := Lock{File: "locks/server.lock", StepFile: "locks/server.step.lock", HolderFile: "server.holder"}
	var sent []byte
	d := Directory{Runner: recordingRunner{values: &sent}, Root: "/var/lib/starshift", Operation: operation, Locks: []Lock{lock}}
	calls := map[string]func() error{
		"WriteFile":  func() error { return d.WriteFile(t.Context(), "freeze", []byte("content")) },
		"MakeDir":    func() error { return d.MakeDir(t.Context(), "freeze") },
		"RemoveFile": func() error { return d.RemoveFile(t.Context(), "freeze") },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			if err := call(); err != nil {
				t.Fatalf("got %v, want no error", err)
			}
			want := "\x005\x001\x00" + lock.File + "\x00" + lock.StepFile + "\x00" + lock.HolderFile + "\x00"
			if !strings.Contains(string(sent), want) {
				t.Errorf("values: got %q, want the wait of 5 seconds before the one lock", sent)
			}
		})
	}
}

// The step lock is shared between the scripts of an operation: one that
// holds it does not keep another from its change.
func TestCheck_StepLockShared(t *testing.T) {
	f := prepared(t)
	f.hold(f.lock.StepFile, syscall.LOCK_SH)
	if err := f.dir.WriteFile(t.Context(), f.namespace.ServicesDir()+"/web.json", []byte("new")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	if got, _ := f.read(f.namespace.ServicesDir() + "/web.json"); got != "new" {
		t.Errorf("content: got %q, want %q", got, "new")
	}
}

// While a script changes a file, it holds the step lock, so that no new
// holder acquires the lock before the change has ended.
func TestCheck_StepLockIsKeptDuringTheChange(t *testing.T) {
	f := prepared(t)
	blocked := blockSync(t, f, "file")
	ctx, kill := context.WithCancel(t.Context())
	defer kill()
	result := make(chan error, 1)
	go func() {
		result <- blocked.dir.WriteFile(ctx, f.namespace.ServicesDir()+"/web.json", []byte("new"))
	}()
	blocked.wait()
	if f.free(f.lock.StepFile) {
		t.Errorf("got a free step lock while the script changes the file, want it held")
	}
	kill()
	if err := <-result; err == nil {
		t.Errorf("WriteFile: got no error, want the error of the killed script")
	}
}

// flockStandIn returns a directory that holds one executable file with
// the name flock and the given text: a program that takes the place of
// flock on the search path of a test.
func flockStandIn(t *testing.T, text string) string {
	t.Helper()
	directory := t.TempDir()
	files, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatalf("open the directory of the stand-in: got %v, want no error", err)
	}
	defer func() {
		if err := files.Close(); err != nil {
			t.Errorf("close the directory of the stand-in: got %v, want no error", err)
		}
	}()
	if err := files.WriteFile("flock", []byte(text), 0o600); err != nil {
		t.Fatalf("write the stand-in: got %v, want no error", err)
	}
	if err := files.Chmod("flock", 0o700); err != nil {
		t.Fatalf("make the stand-in executable: got %v, want no error", err)
	}
	return directory
}

// A flock that fails, that is missing or that answers the same to every
// call never makes a script change a file: only the two answers of the
// real program, the step lock granted and the lock file refused, do.
//
// Spec: STA-012
func TestCheck_FlockThatFails(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		// flock is the text of the stand-in; empty for a search path
		// without flock.
		flock string
		// want is the stage of a FailedError, "lost" or "busy".
		want string
	}{
		// As a flock that does not know the option for the status.
		{name: "always_status_1", flock: "#!/bin/sh\nexit 1\n", want: StageLock},
		{name: "always_a_usage_error", flock: "#!/bin/sh\nexit 64\n", want: StageLock},
		{name: "always_success", flock: "#!/bin/sh\nexit 0\n", want: "lost"},
		{name: "always_the_status_of_a_held_lock", flock: "#!/bin/sh\nexit 90\n", want: "busy"},
		{name: "killed_by_a_signal", flock: "#!/bin/sh\nkill -KILL $$\n", want: StageLock},
		{name: "missing", want: StageLock},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := prepared(t)
			path := toolDir(t, "bash", "head", "wc", "chmod", "sync", "mv", "rm", "mkdir")
			if tt.flock != "" {
				path = flockStandIn(t, tt.flock) + string(os.PathListSeparator) + os.Getenv("PATH")
			}
			f.dir.Runner = LocalRunner{Path: path}
			before := f.snapshot()
			for name, change := range changes(t, f) {
				err := change()
				var failed *FailedError
				var lost *LockLostError
				var busy *StepLockBusyError
				got := "no error"
				switch {
				case errors.As(err, &failed):
					got = failed.Stage
				case errors.As(err, &lost):
					got = "lost"
				case errors.As(err, &busy):
					got = "busy"
				}
				if got != tt.want {
					t.Errorf("%s: got %s (%v), want %s", name, got, err, tt.want)
				}
			}
			f.unchanged(before)
		})
	}
}
