package script

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The operation that holds the locks of a fixture, and another one.
const (
	operation      = "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"
	otherOperation = "9b8c7d6e5d6e7f8091a2b3c4d5e6f708"
)

// requireTools skips a test on a machine without bash or flock. The
// scripts run with the real programs or not at all.
func requireTools(tb testing.TB) {
	tb.Helper()
	for _, tool := range []string{"bash", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			tb.Skipf("%s is not installed: %v", tool, err)
		}
	}
}

// fixture is a temporary directory that stands for the state directory of
// a server, with the lock of the project "shop" and the environment
// "production" held by the operation, as a lock session leaves it.
type fixture struct {
	t *testing.T
	// root is the path of the directory, and files gives access to it.
	root      string
	files     *os.Root
	namespace state.Namespace
	lock      Lock
	// release ends the hold of the kernel lock.
	release func()
	dir     Directory
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := bareFixture(t)
	f.mkdir(f.namespace.LockDir())
	f.mkdir(f.namespace.Dir())
	f.release = f.prepareLock(f.lock, operation)
	return f
}

// bareFixture returns a fixture as "server setup" leaves a state
// directory: with the directory of the lock files and nothing else. Nobody
// holds a lock.
func bareFixture(t *testing.T) *fixture {
	t.Helper()
	requireTools(t)
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	root := t.TempDir()
	files, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open the fixture: got %v, want no error", err)
	}
	// This function is registered first and so runs last, after the test
	// has ended what it started.
	t.Cleanup(func() {
		noProcessIn(t, root)
		if err := files.Close(); err != nil {
			t.Errorf("close the fixture: got %v, want no error", err)
		}
	})
	f := &fixture{t: t, root: root, files: files, namespace: namespace, lock: lockOf(namespace.Lock())}
	f.mkdir(state.LocksDir)
	f.release = func() {}
	f.dir = Directory{
		Runner:    LocalRunner{Path: os.Getenv("PATH")},
		Root:      f.root,
		Operation: operation,
		Locks:     []Lock{f.lock},
	}
	return f
}

// lockOf returns the files of a lock of the layout that a script needs.
func lockOf(lock state.Lock) Lock {
	return Lock{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}
}

// prepareLock creates the files of a lock, names the holder and holds the
// kernel lock exclusively. It returns the function that ends the hold.
func (f *fixture) prepareLock(lock Lock, holder string) func() {
	f.t.Helper()
	f.write(lock.File, "")
	f.write(lock.StepFile, "")
	f.write(lock.HolderFile, holder+"\nkind=deploy\nrelease=20261229-143015-3f9a1c2b\noperator=ana@laptop\n")
	return f.hold(lock.File, syscall.LOCK_EX)
}

// addServerLock adds the server-wide lock, held by the operation, to the
// locks of the fixture. It returns the function that ends the hold.
func (f *fixture) addServerLock() func() {
	f.t.Helper()
	server := lockOf(state.ServerLock())
	release := f.prepareLock(server, operation)
	f.dir.Locks = append(f.dir.Locks, server)
	return release
}

// hold takes a kernel lock on a file of the fixture, as the process of
// the test. It returns the function that releases it.
func (f *fixture) hold(path string, how int) func() {
	f.t.Helper()
	file, err := f.files.Open(path)
	if err != nil {
		f.t.Fatalf("open the lock file: got %v, want no error", err)
	}
	if err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB); err != nil {
		f.t.Fatalf("take the kernel lock on %s: got %v, want no error", path, err)
	}
	released := false
	release := func() {
		if !released {
			released = true
			if err := file.Close(); err != nil {
				f.t.Errorf("close the lock file: got %v, want no error", err)
			}
		}
	}
	f.t.Cleanup(release)
	return release
}

// free reports whether nobody holds a kernel lock on a file of the
// fixture.
func (f *fixture) free(path string) bool {
	f.t.Helper()
	file, err := f.files.Open(path)
	if err != nil {
		f.t.Fatalf("open the lock file: got %v, want no error", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			f.t.Errorf("close the lock file: got %v, want no error", err)
		}
	}()
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

func (f *fixture) mkdir(path string) {
	f.t.Helper()
	if err := f.files.MkdirAll(path, 0o750); err != nil {
		f.t.Fatalf("create %s: got %v, want no error", path, err)
	}
}

func (f *fixture) write(path, content string) {
	f.t.Helper()
	if err := f.files.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatalf("write %s: got %v, want no error", path, err)
	}
}

// read returns the content of a file of the fixture, and false when the
// file does not exist.
func (f *fixture) read(path string) (string, bool) {
	f.t.Helper()
	content, err := f.files.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		f.t.Fatalf("read %s: got %v, want no error", path, err)
	}
	return string(content), true
}

// mode returns the mode of a file or directory of the fixture.
func (f *fixture) mode(path string) fs.FileMode {
	f.t.Helper()
	info, err := f.files.Lstat(path)
	if err != nil {
		f.t.Fatalf("inspect %s: got %v, want no error", path, err)
	}
	return info.Mode()
}

// snapshot returns every file and directory of the fixture with its
// content, so that a test can state that nothing was changed.
func (f *fixture) snapshot() map[string]string {
	f.t.Helper()
	found := map[string]string{}
	f.list(".", found)
	return found
}

// list adds the entries of a directory of the fixture to found.
func (f *fixture) list(directory string, found map[string]string) {
	f.t.Helper()
	opened, err := f.files.Open(directory)
	if err != nil {
		f.t.Fatalf("open %s: got %v, want no error", directory, err)
	}
	entries, err := opened.ReadDir(-1)
	if closeErr := opened.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		f.t.Fatalf("list %s: got %v, want no error", directory, err)
	}
	for _, entry := range entries {
		path := directory + "/" + entry.Name()
		if directory == "." {
			path = entry.Name()
		}
		switch {
		case entry.IsDir():
			found[path] = "directory"
			f.list(path, found)
		case entry.Type()&fs.ModeSymlink != 0:
			found[path] = "symbolic link"
		default:
			content, _ := f.read(path)
			found[path] = "file:" + content
		}
	}
}

// unchanged fails the test when the fixture differs from a snapshot.
func (f *fixture) unchanged(before map[string]string) {
	f.t.Helper()
	after := f.snapshot()
	for path, content := range after {
		if was, existed := before[path]; !existed || was != content {
			f.t.Errorf("%q: got %q, want it as before (%q, existed: %t)", path, content, was, existed)
		}
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			f.t.Errorf("%q: got no such file, want it as before", path)
		}
	}
}

// noProcessIn fails the test unless every process whose working directory
// is the given directory, or lies below it, has ended. Every script makes
// the state directory its working directory, and the utilities that it
// starts inherit it, so a process that survives a script is found here.
// On a system without /proc nothing is checked.
func noProcessIn(t *testing.T, directory string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		found := processesIn(directory)
		if len(found) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("got the processes %v with a working directory in %s after 10 seconds, want none left", found, directory)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processesIn returns the identifiers of the processes whose working
// directory is the given directory or lies below it.
func processesIn(directory string) []string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var found []string
	for _, entry := range entries {
		name := entry.Name()
		if name[0] < '0' || name[0] > '9' {
			continue
		}
		// A process of another account, and one that has just ended, cannot
		// be read; neither is a process of this test.
		cwd, err := os.Readlink("/proc/" + name + "/cwd")
		if err != nil {
			continue
		}
		cwd = strings.TrimSuffix(cwd, " (deleted)")
		if cwd == directory || strings.HasPrefix(cwd, directory+"/") {
			found = append(found, name)
		}
	}
	return found
}
