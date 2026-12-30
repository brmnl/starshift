package model

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// Files is the state directory of a model server: a temporary directory of
// the machine of the test. The fixed scripts change it through the runner
// of the server. A test reads it here, and sets up a starting state here
// without the scripts.
type Files struct {
	path string
	root *os.Root
}

// Root returns the absolute path of the state directory, which a
// script.Directory names as its root.
func (f Files) Root() string { return f.path }

// ReadFile returns the content of a file. The path is relative to the
// state directory. A missing file is an error that wraps fs.ErrNotExist.
func (f Files) ReadFile(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.root.ReadFile(name)
}

// ReadDir returns the names of the entries of a directory in ascending
// order. A missing directory is an error that wraps fs.ErrNotExist.
func (f Files) ReadDir(ctx context.Context, name string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	directory, err := f.root.Open(name)
	if err != nil {
		return nil, err
	}
	names, err := directory.Readdirnames(-1)
	if closeErr := directory.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// WriteFile writes a file of a starting state, with every missing
// directory on the way to it. It makes no check of a lock: a test uses it
// before the run that it examines.
func (f Files) WriteFile(tb testing.TB, name string, content []byte) {
	tb.Helper()
	if err := f.root.MkdirAll(path.Dir(name), 0o750); err != nil {
		tb.Fatalf("create the directory of %s: got %v, want no error", name, err)
	}
	if err := f.root.WriteFile(name, content, 0o600); err != nil {
		tb.Fatalf("write %s: got %v, want no error", name, err)
	}
}

// MakeDirs creates the directories of a project and environment and the
// directory of its lock files, as an earlier operation left them.
func (f Files) MakeDirs(tb testing.TB, namespace state.Namespace) {
	tb.Helper()
	for _, directory := range append(namespace.Dirs(), namespace.LockDir()) {
		if err := f.root.MkdirAll(directory, 0o750); err != nil {
			tb.Fatalf("create %s: got %v, want no error", directory, err)
		}
	}
}

// Hold is a lock that an operation holds on a model server, as its lock
// session holds it: the kernel lock on the lock file, and the holder file
// that names the operation.
type Hold struct {
	files Files
	lock  state.Lock

	mu   sync.Mutex
	file *os.File
}

// Hold takes a lock for an operation, as a lock session leaves it after
// its acquisition (docs/design/locking.md, section 3): the lock files
// exist, the holder file names the operation in its first line, and the
// kernel lock is held. The test fails when another hold has the lock. The
// lock is released when the test ends, unless Release was called before.
func (f Files) Hold(tb testing.TB, lock state.Lock, operation string) *Hold {
	tb.Helper()
	for _, name := range []string{lock.File, lock.StepFile, lock.HolderFile} {
		if err := f.root.MkdirAll(path.Dir(name), 0o750); err != nil {
			tb.Fatalf("create the directory of %s: got %v, want no error", name, err)
		}
	}
	for _, name := range []string{lock.File, lock.StepFile} {
		file, err := f.root.OpenFile(name, os.O_CREATE|os.O_RDONLY, 0o600)
		if err != nil {
			tb.Fatalf("create %s: got %v, want no error", name, err)
		}
		if err := file.Close(); err != nil {
			tb.Fatalf("close %s: got %v, want no error", name, err)
		}
	}
	file, err := f.root.Open(lock.File)
	if err != nil {
		tb.Fatalf("open %s: got %v, want no error", lock.File, err)
	}
	if err := lockFile(file); err != nil {
		tb.Fatalf("take the kernel lock on %s: got %v, want no error", lock.File, err)
	}
	if err := f.root.WriteFile(lock.HolderFile, []byte(operation+"\n"), 0o600); err != nil {
		tb.Fatalf("write %s: got %v, want no error", lock.HolderFile, err)
	}
	hold := &Hold{files: f, lock: lock, file: file}
	tb.Cleanup(func() {
		if err := hold.Release(); err != nil {
			tb.Errorf("release the lock %s: got %v, want no error", lock.File, err)
		}
	})
	return hold
}

// lockWait is the real time for which lockFile tries to take a kernel
// lock.
const lockWait = 5 * time.Second

// lockFile takes the exclusive kernel lock on an open file without
// waiting for another holder. It tries again for a short time, because
// the lock of a hold that has just ended can outlive it by a moment: a
// child process that the test started at that moment, for example the
// shell of a fixed script, holds a copy of the descriptor until it
// replaces its program.
func lockFile(file *os.File) error {
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(time.Millisecond)
	}
}

// Release ends the hold as the end of a lock session does: the holder
// file is written empty and the kernel lock is freed. From then on every
// fixed script of the operation reports the lock as lost. A second call
// does nothing.
func (h *Hold) Release() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.file == nil {
		return nil
	}
	file := h.file
	h.file = nil
	err := h.files.root.WriteFile(h.lock.HolderFile, nil, 0o600)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// Held reports whether the hold has not been released.
func (h *Hold) Held() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.file != nil
}
