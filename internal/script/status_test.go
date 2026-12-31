package script

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// statusLockOf returns the files of a lock of the layout from which its
// status is read.
func statusLockOf(lock state.Lock) StatusLock {
	return StatusLock{Lock: lockOf(lock), EvictFile: lock.EvictFile, FreezeFile: lock.FreezeFile}
}

// bothLocks returns the lock of the project and environment of the
// fixture and the server-wide lock.
func (f *fixture) bothLocks() []StatusLock {
	return []StatusLock{statusLockOf(f.namespace.Lock()), statusLockOf(state.ServerLock())}
}

// describeStatus names the error of a read of locks by its type and its
// distinguishing fields.
func describeStatus(err error) string {
	var missing *NoStateDirError
	var refused *RefusedError
	var busy *StepLockBusyError
	var failed *FailedError
	var value *ValueError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &missing):
		// A server without a state directory is never taken for a file
		// that is missing in one.
		if errors.Is(err, fs.ErrNotExist) {
			return "no state directory, which wraps fs.ErrNotExist"
		}
		return "no state directory " + missing.Root
	case errors.As(err, &refused):
		return "refused " + refused.Path + " " + refused.Reason
	case errors.As(err, &busy):
		return "busy " + busy.Lock.StepFile
	case errors.As(err, &failed):
		return "failed " + failed.Stage
	case errors.As(err, &value):
		return "value " + value.Name
	default:
		return "another error: " + err.Error()
	}
}

// file returns a file of a lock that exists and was read.
func file(content string) StatusFile {
	return StatusFile{Exists: true, Readable: true, Content: []byte(content)}
}

// sameFile reports whether two files of a lock are the same.
func sameFile(a, b StatusFile) bool {
	return a.Exists == b.Exists && a.Readable == b.Readable && string(a.Content) == string(b.Content)
}

// wantState fails the test unless a lock has the status.
func wantState(t *testing.T, name string, got, want LockState) {
	t.Helper()
	if got.Held != want.Held || !sameFile(got.Holder, want.Holder) || !sameFile(got.Evict, want.Evict) || !sameFile(got.Freeze, want.Freeze) {
		t.Errorf("%s: got %+v, want %+v", name, got, want)
	}
}

// The status of a lock is read from the lock itself. A lock that no
// session ever took is free and its files are not created; a held lock
// is reported with its holder file; a lock whose session was killed is
// free, and its holder file is returned as it was left. The read changes
// nothing, and a holder keeps its lock.
//
// Spec: STA-016, STA-001, STA-008
func TestReader_ReadLocks(t *testing.T) {
	t.Run("never_taken", func(t *testing.T) {
		f := bareFixture(t)
		before := f.snapshot()
		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 {
			t.Fatalf("ReadLocks: got %d locks and %v, want 2 and no error", len(got), err)
		}
		wantState(t, "lock", got[0], LockState{})
		wantState(t, "server-wide lock", got[1], LockState{})
		f.unchanged(before)
	})

	t.Run("state_directory_without_the_directory_of_the_lock_files", func(t *testing.T) {
		f := bareFixture(t)
		if err := f.files.Remove(state.LocksDir); err != nil {
			t.Fatalf("remove the directory of the lock files: got %v, want no error", err)
		}
		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 || got[0].Held || got[1].Held {
			t.Errorf("ReadLocks: got %+v and %v, want two free locks and no error", got, err)
		}
		if len(f.snapshot()) != 0 {
			t.Errorf("state directory: got %v, want nothing created", f.snapshot())
		}
	})

	t.Run("held_and_free", func(t *testing.T) {
		f := newFixture(t)
		server := lockOf(state.ServerLock())
		releaseServer := f.prepareLock(server, otherOperation)
		before := f.snapshot()
		holder := "\nkind=deploy\nrelease=20261229-143015-3f9a1c2b\noperator=ana@laptop\n"

		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 {
			t.Fatalf("ReadLocks: got %d locks and %v, want 2 and no error", len(got), err)
		}
		wantState(t, "lock", got[0], LockState{Held: true, Holder: file(operation + holder)})
		wantState(t, "server-wide lock", got[1], LockState{Held: true, Holder: file(otherOperation + holder)})
		if f.free(f.lock.File) || f.free(server.File) {
			t.Errorf("got a free lock after the read, want both held as before")
		}

		// The process that held the server-wide lock is gone: the kernel
		// lock is free, and the holder file still names the operation.
		releaseServer()
		got, err = f.reader().ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 {
			t.Fatalf("ReadLocks after the holder is gone: got %d locks and %v, want 2 and no error", len(got), err)
		}
		wantState(t, "lock", got[0], LockState{Held: true, Holder: file(operation + holder)})
		wantState(t, "server-wide lock of a holder that is gone", got[1], LockState{Holder: file(otherOperation + holder)})

		// One lock alone, the second of the two.
		got, err = f.reader().ReadLocks(t.Context(), f.bothLocks()[1:])
		if err != nil || len(got) != 1 {
			t.Fatalf("ReadLocks of one lock: got %d locks and %v, want 1 and no error", len(got), err)
		}
		wantState(t, "server-wide lock alone", got[0], LockState{Holder: file(otherOperation + holder)})
		f.unchanged(before)
		if f.free(f.lock.File) {
			t.Errorf("got a free lock after the reads, want it held as before")
		}
	})

	t.Run("files_of_a_lock", func(t *testing.T) {
		f := newFixture(t)
		f.release()
		lock := f.namespace.Lock()
		freeze := `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}` + "\n"
		eviction := `{"format": 1, "operation": "` + operation + `"}`
		f.write(lock.HolderFile, "")
		f.write(lock.EvictFile, eviction)
		f.write(lock.FreezeFile, freeze)
		// The files of the server-wide lock are not what they must be.
		server := state.ServerLock()
		f.mkdir(server.HolderFile)
		if err := f.files.Symlink(lock.FreezeFile, server.FreezeFile); err != nil {
			t.Fatalf("create a symbolic link: got %v, want no error", err)
		}
		f.write(server.EvictFile, "before\x00after")
		before := f.snapshot()

		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 {
			t.Fatalf("ReadLocks: got %d locks and %v, want 2 and no error", len(got), err)
		}
		wantState(t, "lock", got[0], LockState{Holder: file(""), Evict: file(eviction), Freeze: file(freeze)})
		wantState(t, "server-wide lock", got[1], LockState{
			Holder: StatusFile{Exists: true},
			Evict:  file("before"),
			Freeze: StatusFile{Exists: true},
		})
		f.unchanged(before)
	})

	t.Run("file_beyond_the_limit", func(t *testing.T) {
		f := newFixture(t)
		long := strings.Repeat("0123456789abcdef", MaxStatusFile/16)
		f.write(f.lock.HolderFile, long+"beyond")
		f.write(f.namespace.Lock().FreezeFile, long)
		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks()[:1])
		if err != nil || len(got) != 1 {
			t.Fatalf("ReadLocks: got %d locks and %v, want 1 and no error", len(got), err)
		}
		wantState(t, "lock", got[0], LockState{Held: true, Holder: file(long), Freeze: file(long)})
	})

	t.Run("directory_of_the_project_that_is_a_link", func(t *testing.T) {
		f := newFixture(t)
		if err := f.files.Rename("projects/shop", "projects/real"); err != nil {
			t.Fatalf("rename the directory: got %v, want no error", err)
		}
		if err := f.files.Symlink("real", "projects/shop"); err != nil {
			t.Fatalf("create a symbolic link: got %v, want no error", err)
		}
		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks()[:1])
		if err != nil || len(got) != 1 {
			t.Fatalf("ReadLocks: got %d locks and %v, want 1 and no error", len(got), err)
		}
		unreadable := StatusFile{Exists: true}
		wantState(t, "lock", got[0], LockState{Held: true, Holder: unreadable, Evict: unreadable, Freeze: unreadable})
	})
}

// A state directory that does not exist is told apart from one that is
// not what it must be, and a lock file that is no regular file is
// refused. Nothing is created.
//
// Spec: STA-016, STA-002, SEC-018
func TestReader_ReadLocks_Refuses(t *testing.T) {
	f := newFixture(t)
	f.release()
	if err := os.Symlink(f.root, f.root+"-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(f.root + "-link"); err != nil {
			t.Errorf("remove the symbolic link: got %v, want no error", err)
		}
	})
	f.write(state.VersionFile, "{\"format\": 1}\n")
	before := f.snapshot()

	roots := []struct {
		name string
		root string
		want string
	}{
		{name: "missing", root: f.root + "/missing", want: "no state directory " + f.root + "/missing"},
		{name: "missing_with_its_parent", root: f.root + "/missing/starshift", want: "no state directory " + f.root + "/missing/starshift"},
		{name: "relative", root: "var/lib/starshift", want: "refused var/lib/starshift root"},
		{name: "empty", root: "", want: "refused  root"},
		{name: "the_root_directory", root: "/", want: "refused / root"},
		{name: "slash_at_the_end", root: f.root + "/", want: "refused " + f.root + "/ root"},
		{name: "symbolic_link", root: f.root + "-link", want: "refused " + f.root + "-link root"},
		{name: "file", root: f.root + "/VERSION", want: "refused " + f.root + "/VERSION root"},
	}
	for _, tt := range roots {
		t.Run("root_"+tt.name, func(t *testing.T) {
			r := Reader{Runner: f.reader().Runner, Root: tt.root}
			_, err := r.ReadLocks(t.Context(), f.bothLocks())
			if got := describeStatus(err); got != tt.want {
				t.Errorf("ReadLocks: got %q (%v), want %q", got, err, tt.want)
			}
		})
	}
	f.unchanged(before)

	lock := f.namespace.Lock()
	files := []struct {
		name string
		// spoil makes a lock file of a new fixture what it must not be.
		spoil func(t *testing.T, f *fixture)
		want  string
	}{
		{
			name: "lock_file_that_is_a_link",
			spoil: func(t *testing.T, f *fixture) {
				t.Helper()
				replaceByLink(t, f, lock.File, "step.lock")
			},
			want: "refused " + lock.File + " file",
		},
		{
			name: "step_lock_that_is_a_link",
			spoil: func(t *testing.T, f *fixture) {
				t.Helper()
				replaceByLink(t, f, lock.StepFile, "lock")
			},
			want: "refused " + lock.File + " file",
		},
		{
			name: "lock_file_that_is_a_directory",
			spoil: func(t *testing.T, f *fixture) {
				t.Helper()
				if err := f.files.Remove(lock.File); err != nil {
					t.Fatalf("remove the lock file: got %v, want no error", err)
				}
				f.mkdir(lock.File)
			},
			want: "refused " + lock.File + " file",
		},
		{
			name: "directory_of_the_lock_files_that_is_a_link",
			spoil: func(t *testing.T, f *fixture) {
				t.Helper()
				if err := f.files.Rename("locks/shop", "locks/real"); err != nil {
					t.Fatalf("rename the directory: got %v, want no error", err)
				}
				if err := f.files.Symlink("real", "locks/shop"); err != nil {
					t.Fatalf("create a symbolic link: got %v, want no error", err)
				}
			},
			want: "refused " + lock.File + " file",
		},
	}
	for _, tt := range files {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.release()
			tt.spoil(t, f)
			before := f.snapshot()
			_, err := f.reader().ReadLocks(t.Context(), f.bothLocks())
			if got := describeStatus(err); got != tt.want {
				t.Errorf("ReadLocks: got %q (%v), want %q", got, err, tt.want)
			}
			f.unchanged(before)
		})
	}
}

// replaceByLink replaces a file of a fixture by a symbolic link.
func replaceByLink(t *testing.T, f *fixture, path, target string) {
	t.Helper()
	if err := f.files.Remove(path); err != nil {
		t.Fatalf("remove %s: got %v, want no error", path, err)
	}
	if err := f.files.Symlink(target, path); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
}

// The locks are read under the shared step lock: a fixed script that
// changes a file holds it as well and does not keep a read waiting, and
// an acquisition or the end of a session, which hold it exclusively, keep
// the read from trying the lock at all.
//
// Spec: STA-016
func TestReader_ReadLocks_StepLock(t *testing.T) {
	t.Run("shared", func(t *testing.T) {
		f := newFixture(t)
		release := f.hold(f.lock.StepFile, syscall.LOCK_SH)
		defer release()
		got, err := f.reader().ReadLocks(t.Context(), f.bothLocks()[:1])
		if err != nil || len(got) != 1 || !got[0].Held {
			t.Errorf("ReadLocks: got %+v and %v, want the held lock and no error", got, err)
		}
	})
	t.Run("exclusive", func(t *testing.T) {
		f := newFixture(t)
		f.release()
		release := f.hold(f.lock.StepFile, syscall.LOCK_EX)
		before := f.snapshot()
		r := f.reader()
		r.wait = 1
		_, err := r.ReadLocks(t.Context(), f.bothLocks())
		if got, want := describeStatus(err), "busy "+f.lock.StepFile; got != want {
			t.Errorf("ReadLocks: got %q (%v), want %q", got, err, want)
		}
		// The read did not try the lock file: a session that acquires at
		// this moment finds the lock free.
		if !f.free(f.lock.File) {
			t.Errorf("got a held lock file after the read, want it free")
		}
		f.unchanged(before)

		release()
		got, err := r.ReadLocks(t.Context(), f.bothLocks())
		if err != nil || len(got) != 2 || got[0].Held {
			t.Errorf("ReadLocks after the step lock is free: got %+v and %v, want the free lock and no error", got, err)
		}
	})
}

// A lock session keeps its lock while any number of reads look at it at
// the same time: every read reports the lock as held with the holder file
// of the session, every heartbeat is answered, and after the release the
// lock is free and the holder file empty.
//
// Spec: STA-016, STA-008, STA-011
func TestReader_ReadLocks_LeavesTheSessionItsLock(t *testing.T) {
	f := bareFixture(t)
	s := f.acquire(f.request(operation))
	locks := f.bothLocks()

	const readers, reads = 8, 6
	var group sync.WaitGroup
	problems := make(chan string, readers*reads)
	for range readers {
		group.Go(func() {
			for range reads {
				got, err := f.reader().ReadLocks(t.Context(), locks)
				switch {
				case err != nil:
					problems <- "ReadLocks: got " + err.Error() + ", want no error"
				case !got[0].Held || string(got[0].Holder.Content) != holderOf(operation):
					problems <- fmt.Sprintf("ReadLocks: got %+v, want the lock held with the holder file of the session", got[0])
				case got[1].Held:
					problems <- "ReadLocks: got a held server-wide lock, want it free"
				}
			}
		})
	}
	// The session is asked for its heartbeats while the reads run.
	for range 5 {
		if err := s.Beat(within(t)); err != nil {
			t.Fatalf("Beat while the lock is read: got %v, want an answer", err)
		}
	}
	group.Wait()
	close(problems)
	for problem := range problems {
		t.Error(problem)
	}
	if f.free(f.lock.File) {
		t.Errorf("got a free kernel lock after the reads, want it held by the session")
	}
	if err := s.Beat(within(t)); err != nil {
		t.Errorf("Beat after the reads: got %v, want an answer", err)
	}

	if err := s.Release(within(t)); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	got, err := f.reader().ReadLocks(t.Context(), locks)
	if err != nil || len(got) != 2 {
		t.Fatalf("ReadLocks after the release: got %d locks and %v, want 2 and no error", len(got), err)
	}
	wantState(t, "lock after the release", got[0], LockState{Holder: file("")})
}

// A session that is killed leaves the kernel lock free and the holder
// file as it was: the read reports the lock as free with that file.
//
// Spec: STA-016, STA-011
func TestReader_ReadLocks_KilledSession(t *testing.T) {
	f := bareFixture(t)
	s := f.acquire(f.request(operation))
	if err := syscall.Kill(-pidOf(t, s), syscall.SIGKILL); err != nil {
		t.Fatalf("kill the session: got %v, want no error", err)
	}
	await(t, "free lock after the session was killed", func() bool { return f.free(f.lock.File) })
	got, err := f.reader().ReadLocks(t.Context(), f.bothLocks()[:1])
	if err != nil || len(got) != 1 {
		t.Fatalf("ReadLocks: got %d locks and %v, want 1 and no error", len(got), err)
	}
	wantState(t, "lock of a killed session", got[0], LockState{Holder: file(holderOf(operation))})
}

// The script runs with Bash and flock on the search path, and with
// nothing else.
//
// Spec: HST-037
func TestLockStatus_NeedsOnlyTheStatedUtilities(t *testing.T) {
	f := newFixture(t)
	r := Reader{Runner: LocalRunner{Path: toolDir(t, "bash", "flock")}, Root: f.root}
	got, err := r.ReadLocks(t.Context(), f.bothLocks())
	if err != nil || len(got) != 2 || !got[0].Held || got[1].Held {
		t.Errorf("ReadLocks: got %+v and %v, want the held lock, the free server-wide lock and no error", got, err)
	}
	if LockStatus().Name() != "lock-status" {
		t.Errorf("name: got %q, want lock-status", LockStatus().Name())
	}
	if want := "-n " + fmt.Sprint(MaxStatusFile) + " content"; strings.Count(LockStatus().Text(), want) != 1 {
		t.Errorf("lock-status: got a text without %q, want the limit of the package in it", want)
	}
}

// A value that the framing cannot carry, and a number of locks other than
// one or two, start no script.
//
// Spec: HST-036, SEC-015
func TestReader_ReadLocks_RefusesValuesItCannotSend(t *testing.T) {
	r := Reader{Runner: noRunner{t: t}, Root: "/var/lib/starshift"}
	lock := statusLockOf(state.ServerLock())
	spoiled := lock
	spoiled.EvictFile = "server\x00.evict"
	tests := []struct {
		name  string
		locks []StatusLock
		want  string
	}{
		{name: "no_lock", want: "value locks"},
		{name: "three_locks", locks: []StatusLock{lock, lock, lock}, want: "value locks"},
		{name: "nul_byte", locks: []StatusLock{spoiled}, want: "value value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := r.ReadLocks(t.Context(), tt.locks); describeStatus(err) != tt.want {
				t.Errorf("ReadLocks: got %v, want %q", err, tt.want)
			}
		})
	}
}

// Values outside their form are refused before the state directory is
// entered.
//
// Spec: SEC-015
func TestLockStatus_RefusesValuesOutsideTheirForm(t *testing.T) {
	f := newFixture(t)
	lock, server := f.namespace.Lock(), state.ServerLock()
	valid := []string{f.root, "5", "1", lock.File, lock.StepFile, lock.HolderFile, lock.EvictFile, lock.FreezeFile}
	with := func(index int, value string) []string {
		values := append([]string{}, valid...)
		values[index] = value
		return values
	}
	tests := []struct {
		name   string
		values []string
	}{
		{name: "no_wait", values: with(1, "")},
		{name: "wait_of_zero", values: with(1, "0")},
		{name: "wait_of_three_digits", values: with(1, "100")},
		{name: "wait_that_is_no_number", values: with(1, "5;touch marker")},
		{name: "no_lock", values: with(2, "0")},
		{name: "three_locks", values: with(2, "3")},
		{name: "lock_file_outside_locks", values: with(3, "projects/shop/production/lock")},
		{name: "lock_file_that_leaves_the_state_directory", values: with(3, "locks/../../lock")},
		{name: "absolute_lock_file", values: with(3, "/etc/passwd")},
		{name: "step_lock_in_another_directory", values: with(4, server.StepFile)},
		{name: "step_lock_that_is_the_lock_file", values: with(4, lock.File)},
		{name: "holder_file_below_locks", values: with(5, "locks/holder")},
		{name: "holder_file_that_leaves_the_state_directory", values: with(5, "../holder")},
		{name: "empty_eviction_file", values: with(6, "")},
		{name: "temporary_file_as_the_freeze_file", values: with(7, "projects/.freeze.tmp")},
		{name: "values_that_end_early", values: valid[:6]},
	}
	runner := LocalRunner{Path: os.Getenv("PATH")}
	before := f.snapshot()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values, err := frame(tt.values...)
			if err != nil {
				t.Fatalf("frame the values: got %v, want no error", err)
			}
			out, err := runner.Run(t.Context(), LockStatus(), values)
			if err != nil || out.Status != statusMalformed || string(out.Stdout) != "starshift malformed\n" {
				t.Errorf("got the status %d, the output %q and %v, want the line malformed with its status", out.Status, out.Stdout, err)
			}
		})
	}
	f.unchanged(before)
	if f.free(f.lock.File) {
		t.Errorf("got a free lock, want it held as before")
	}
}

// A script whose text or values arrive cut returns no status, at whatever
// byte the input ends, and bytes that follow the values are never read as
// commands.
//
// Spec: HST-036, SEC-015
func TestLockStatus_CutInputAndBytesAfterTheValues(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	s := LockStatus()
	lock, server := f.namespace.Lock(), state.ServerLock()
	values, err := frame(f.root, "5", "2",
		lock.File, lock.StepFile, lock.HolderFile, lock.EvictFile, lock.FreezeFile,
		server.File, server.StepFile, server.HolderFile, server.EvictFile, server.FreezeFile)
	if err != nil {
		t.Fatalf("frame the values: got %v, want no error", err)
	}
	input := s.text + string(values)
	before := f.snapshot()

	var cuts []int
	for cut := 0; cut < len(s.text)-200; cut += 29 {
		cuts = append(cuts, cut)
	}
	for cut := len(s.text) - 200; cut < len(input); cut++ {
		cuts = append(cuts, cut)
	}
	runner := LocalRunner{Path: os.Getenv("PATH")}
	for _, cut := range cuts {
		text, rest := input[:min(cut, len(s.text))], ""
		if cut > len(s.text) {
			rest = input[len(s.text):cut]
		}
		out, err := runner.Run(t.Context(), Script{name: s.name, text: text}, []byte(rest))
		if err != nil {
			t.Fatalf("cut at byte %d of %d: got %v, want a script that runs to its end", cut, len(input), err)
		}
		if _, ok := parseStatus(out, 2); ok {
			t.Errorf("cut at byte %d of %d: got a status, want none", cut, len(input))
		}
	}

	trailing := "\ntouch marker\n: >marker\n{ touch marker; }\n"
	out, err := runner.Run(t.Context(), s, append(values, trailing...))
	if _, ok := parseStatus(out, 2); err != nil || !ok {
		t.Errorf("whole input with bytes after the values: got %v and no status, want a status", err)
	}
	f.unchanged(before)
}

// The answer of the script is taken only from a result line, an exit
// status and a number of bytes that agree. Everything else is a failure
// of the shell, so that no output of a server is mistaken for the status
// of a lock.
func TestReader_ReadLocks_Interpret(t *testing.T) {
	locks := []StatusLock{statusLockOf(state.ServerLock())}
	two := append([]StatusLock{{Lock: Lock{File: "locks/shop/production/lock", StepFile: "locks/shop/production/step.lock", HolderFile: "projects/shop/production/holder"}, EvictFile: "projects/shop/production/evict", FreezeFile: "projects/shop/production/freeze"}}, locks...)
	tests := []struct {
		name   string
		locks  []StatusLock
		status int
		stdout string
		// want is the description of the error, and held and holder the
		// status of the first lock where there is no error.
		want   string
		held   bool
		holder string
	}{
		{name: "free", locks: locks, stdout: "starshift status free - - -\n"},
		{name: "held_with_its_holder", locks: locks, stdout: "starshift status held 4 - -\nabc\n", held: true, holder: "abc\n"},
		{name: "two_locks", locks: two, stdout: "starshift status held 2 x 0 free 1 - 3\nabcdef", held: true, holder: "ab"},
		{name: "holder_that_holds_a_result_line", locks: locks, stdout: "starshift status held 18 - -\nstarshift missing\n", held: true, holder: "starshift missing\n"},
		{name: "no_output", locks: locks, want: "failed shell"},
		{name: "status_without_its_line", locks: locks, status: 91, want: "failed shell"},
		{name: "line_without_its_status", locks: locks, status: 1, stdout: "starshift status free - - -\n", want: "failed shell"},
		{name: "one_lock_for_two", locks: two, stdout: "starshift status free - - -\n", want: "failed shell"},
		{name: "two_locks_for_one", locks: locks, stdout: "starshift status free - - - free - - -\n", want: "failed shell"},
		{name: "state_that_is_none", locks: locks, stdout: "starshift status stale - - -\n", want: "failed shell"},
		{name: "fewer_bytes_than_announced", locks: locks, stdout: "starshift status held 4 - -\nabc", want: "failed shell"},
		{name: "more_bytes_than_announced", locks: locks, stdout: "starshift status held 2 - -\nabc", want: "failed shell"},
		{name: "size_beyond_the_limit", locks: locks, stdout: "starshift status held 8193 - -\n" + strings.Repeat("a", 8193), want: "failed shell"},
		{name: "size_with_a_sign", locks: locks, stdout: "starshift status held -1 - -\n", want: "failed shell"},
		{name: "size_with_a_leading_zero", locks: locks, stdout: "starshift status held 01 - -\na", want: "failed shell"},
		{name: "no_line_feed", locks: locks, stdout: "starshift status free - - -", want: "failed shell"},
		{name: "missing", locks: locks, status: 91, stdout: "starshift missing\n", want: "no state directory /var/lib/starshift"},
		{name: "missing_with_bytes_after_the_line", locks: locks, status: 91, stdout: "starshift missing\nmore", want: "failed shell"},
		{name: "refused_root", locks: locks, status: 82, stdout: "starshift refused root\n", want: "refused /var/lib/starshift root"},
		{name: "refused_lock_file", locks: two, status: 82, stdout: "starshift refused file 2\n", want: "refused locks/server.lock file"},
		{name: "refused_lock_file_of_a_lock_that_was_not_asked_for", locks: locks, status: 82, stdout: "starshift refused file 2\n", want: "failed shell"},
		{name: "step_lock_busy", locks: two, status: 81, stdout: "starshift step-lock-busy 1\n", want: "busy locks/shop/production/step.lock"},
		{name: "step_lock_busy_without_a_number", locks: locks, status: 81, stdout: "starshift step-lock-busy\n", want: "failed shell"},
		{name: "malformed", locks: locks, status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "failed_flock", locks: locks, status: 84, stdout: "starshift failed flock\n", want: "failed flock"},
		{name: "failed_open", locks: locks, status: 84, stdout: "starshift failed open\n", want: "failed open"},
		{name: "failed_at_a_stage_of_another_script", locks: locks, status: 84, stdout: "starshift failed rename\n", want: "failed shell"},
		{name: "status_of_the_shell", locks: locks, status: 70, want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Reader{Runner: fixedRunner{out: Output{Status: tt.status, Stdout: []byte(tt.stdout), Stderr: []byte("flock: \x1b[31mfailed")}}, Root: "/var/lib/starshift"}
			got, err := r.ReadLocks(t.Context(), tt.locks)
			if described := describeStatus(err); described != tt.want {
				t.Fatalf("ReadLocks: got %q (%v), want %q", described, err, tt.want)
			}
			if err != nil {
				if strings.ContainsRune(err.Error(), 0x1b) {
					t.Errorf("message: got %q, want no control character of the server in it", err.Error())
				}
				return
			}
			if len(got) != len(tt.locks) || got[0].Held != tt.held || string(got[0].Holder.Content) != tt.holder {
				t.Errorf("ReadLocks: got %+v, want %d locks, the first held: %t, with the holder file %q", got, len(tt.locks), tt.held, tt.holder)
			}
		})
	}
}

// What a server answers to the script is parsed without a failure of the
// program, and what is accepted is exactly what the result line
// announces.
//
// Spec: SEC-032
func FuzzReader_ReadLocksOutput(f *testing.F) {
	f.Add(0, 1, []byte("starshift status free - - -\n"))
	f.Add(0, 1, []byte("starshift status held 4 - -\nabc\n"))
	f.Add(0, 2, []byte("starshift status held 2 x 0 free 1 - 3\nabcdef"))
	f.Add(0, 2, []byte("starshift status free - - -\n"))
	f.Add(0, 1, []byte("starshift status held 99999999999999999999 - -\n"))
	f.Add(0, 1, []byte("starshift status held -1 - -\n"))
	f.Add(91, 1, []byte("starshift missing\n"))
	f.Add(81, 2, []byte("starshift step-lock-busy 2\n"))
	f.Add(82, 1, []byte("starshift refused file 1\n"))
	lock := statusLockOf(state.ServerLock())
	f.Fuzz(func(t *testing.T, status, count int, stdout []byte) {
		locks := []StatusLock{lock}
		if count%2 == 0 {
			locks = append(locks, lock)
		}
		r := Reader{Runner: fixedRunner{out: Output{Status: status, Stdout: stdout}}, Root: "/var/lib/starshift"}
		states, err := r.ReadLocks(t.Context(), locks)
		if err != nil {
			return
		}
		line, contents := "starshift status", ""
		for _, state := range states {
			if state.Held {
				line += " held"
			} else {
				line += " free"
			}
			for _, file := range []StatusFile{state.Holder, state.Evict, state.Freeze} {
				switch {
				case !file.Exists:
					line += " -"
				case !file.Readable:
					line += " x"
				default:
					line += fmt.Sprintf(" %d", len(file.Content))
					contents += string(file.Content)
				}
				if len(file.Content) > MaxStatusFile {
					t.Errorf("ReadLocks: got a file of %d bytes, want at most %d", len(file.Content), MaxStatusFile)
				}
			}
		}
		if want := line + "\n" + contents; status != 0 || len(states) != len(locks) || string(stdout) != want {
			t.Errorf("ReadLocks: got %d locks from the status %d and %.80q, want none", len(states), status, stdout)
		}
	})
}
