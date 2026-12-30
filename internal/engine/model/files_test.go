package model

import (
	"context"
	"errors"
	"io/fs"
	osexec "os/exec"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// operation is the operation that holds the lock in the tests.
const operation = "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"

// requireTools skips a test on a machine without the programs that the
// fixed scripts start.
func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "flock"} {
		if _, err := osexec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed: %v", tool, err)
		}
	}
}

// The fixed scripts run unchanged in the state directory of the model: a
// change is made while the operation holds the lock, and is refused with
// the lock reported as lost after the hold has ended.
func TestFiles_FixedScripts(t *testing.T) {
	requireTools(t)
	ctx := context.Background()
	s := newServer(t)
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	files := s.Files()
	files.MakeDirs(t, namespace)
	lock := namespace.Lock()
	hold := files.Hold(t, lock, operation)
	directory := script.Directory{
		Runner:    s.Runner(),
		Root:      files.Root(),
		Operation: operation,
		Locks:     []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}},
	}
	record := namespace.ServicesDir() + "/web.json"

	if err := directory.WriteFile(ctx, record, []byte("first\n")); err != nil {
		t.Fatalf("WriteFile under the lock: got %v, want no error", err)
	}
	if got, err := files.ReadFile(ctx, record); err != nil || string(got) != "first\n" {
		t.Errorf("ReadFile: got %q and %v, want the written content", got, err)
	}
	if !hold.Held() {
		t.Error("Held: got false, want true")
	}

	if err := hold.Release(); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	if err := hold.Release(); err != nil {
		t.Errorf("Release a second time: got %v, want no error", err)
	}
	if hold.Held() {
		t.Error("Held after the release: got true, want false")
	}
	var lost *script.LockLostError
	if err := directory.WriteFile(ctx, record, []byte("second\n")); !errors.As(err, &lost) {
		t.Errorf("WriteFile after the release: got %v, want a LockLostError", err)
	}
	if got, err := files.ReadFile(ctx, record); err != nil || string(got) != "first\n" {
		t.Errorf("ReadFile after the refused change: got %q and %v, want the content as before", got, err)
	}

	// The next operation takes the lock, as its lock session would.
	const next = "9b8c7d6e5d6e7f8091a2b3c4d5e6f708"
	files.Hold(t, lock, next)
	directory.Operation = next
	if err := directory.WriteFile(ctx, record, []byte("third\n")); err != nil {
		t.Errorf("WriteFile by the next holder: got %v, want no error", err)
	}
}

// The state directory is read by paths relative to it. A missing file or
// directory is told apart from every other failure.
func TestFiles_Read(t *testing.T) {
	ctx := context.Background()
	files := newServer(t).Files()
	files.WriteFile(t, "projects/shop/production/services/worker.json", []byte("{}\n"))
	files.WriteFile(t, "projects/shop/production/services/web.json", []byte("{}\n"))

	names, err := files.ReadDir(ctx, "projects/shop/production/services")
	if err != nil || !slices.Equal(names, []string{"web.json", "worker.json"}) {
		t.Errorf("ReadDir: got %v and %v, want the two files in ascending order", names, err)
	}
	if _, err := files.ReadDir(ctx, "projects/blog"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadDir of a missing directory: got %v, want fs.ErrNotExist", err)
	}
	if _, err := files.ReadFile(ctx, "VERSION"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile of a missing file: got %v, want fs.ErrNotExist", err)
	}
	if _, err := files.ReadFile(ctx, "../outside"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFile of a path outside the state directory: got %v, want a refusal", err)
	}
	ended, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := files.ReadFile(ended, "VERSION"); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadFile with an ended context: got %v, want context.Canceled", err)
	}
	if _, err := files.ReadDir(ended, "projects"); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadDir with an ended context: got %v, want context.Canceled", err)
	}
}

// A lock session of package script takes and gives up the lock in the
// state directory of the model, through the runner of the server: a test
// may hold a lock with the real session in the place of Hold.
func TestFiles_LockSession(t *testing.T) {
	requireTools(t)
	ctx := context.Background()
	s := newServer(t)
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	files := s.Files()
	files.MakeDirs(t, namespace)
	lock := namespace.Lock()
	locks := []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}}
	session, err := script.StartSession(ctx, s.Runner(), script.SessionRequest{
		Root:             files.Root(),
		Operation:        operation,
		Info:             []string{"kind=deploy"},
		Lock:             locks[0],
		EvictFile:        lock.EvictFile,
		FreezeFile:       lock.FreezeFile,
		ServerFreezeFile: state.ServerLock().FreezeFile,
		Dirs:             namespace.Dirs(),
		Lifetime:         30 * time.Second,
		StepWait:         5 * time.Second,
		EndWait:          5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartSession: got %v, want no error", err)
	}
	if err := session.Acquire(ctx); err != nil {
		t.Fatalf("Acquire: got %v, want no error", err)
	}
	directory := script.Directory{Runner: s.Runner(), Root: files.Root(), Operation: operation, Locks: locks}
	record := namespace.ServicesDir() + "/web.json"
	if err := directory.WriteFile(ctx, record, []byte("first\n")); err != nil {
		t.Errorf("WriteFile under the lock of the session: got %v, want no error", err)
	}
	if err := session.Release(ctx); err != nil {
		t.Fatalf("Release: got %v, want no error", err)
	}
	var lost *script.LockLostError
	if err := directory.WriteFile(ctx, record, []byte("second\n")); !errors.As(err, &lost) {
		t.Errorf("WriteFile after the release: got %v, want a LockLostError", err)
	}
	// The lock that the session gave up can be held by the test.
	if hold := files.Hold(t, lock, operation); !hold.Held() {
		t.Error("Held after the session: got false, want true")
	}
}
