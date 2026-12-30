package lock

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The operation of the tests, and another one.
const (
	operation      = "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"
	otherOperation = "9b8c7d6e5d6e7f8091a2b3c4d5e6f708"
)

// requireTools skips a test on a machine without bash or flock. The lock
// sessions run with the real programs or not at all.
func requireTools(tb testing.TB) {
	tb.Helper()
	for _, tool := range []string{"bash", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			tb.Skipf("%s is not installed: %v", tool, err)
		}
	}
}

// quick returns the times of the product with a short interval between
// the heartbeats, short waits for the step lock and for the server-wide
// lock, and a generous time for an answer, so that a test neither waits
// nor fails on a slow machine.
func quick() timing {
	t := product()
	t.beat = 20 * time.Millisecond
	t.stepWait = 5 * time.Second
	t.endWait = 5 * time.Second
	t.serverWideWait = 2 * time.Second
	t.closing = 20 * time.Second
	return t
}

// tracking is the runner of a site: the local runner, which remembers the
// shell of every session that it started. With an error in refuse, it
// starts nothing: the server cannot be reached.
type tracking struct {
	script.LocalRunner

	mu      sync.Mutex
	refuse  error
	streams []*script.LocalStream
}

func (r *tracking) Start(ctx context.Context, s script.Script, values []byte) (script.Stream, error) {
	r.mu.Lock()
	refuse := r.refuse
	r.mu.Unlock()
	if refuse != nil {
		return nil, refuse
	}
	stream, err := r.LocalRunner.Start(ctx, s, values)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.streams = append(r.streams, stream.(*script.LocalStream))
	return stream, nil
}

// shells returns the process identifiers of the shells of all sessions
// that were started, in the order of their start.
func (r *tracking) shells() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	pids := make([]int, 0, len(r.streams))
	for _, stream := range r.streams {
		pids = append(pids, stream.Pid())
	}
	return pids
}

// site is a temporary directory that stands for the state directory of
// one server, as "server setup" leaves it.
type site struct {
	t      *testing.T
	name   string
	root   string
	files  *os.Root
	runner *tracking
}

// newSite returns a site. When the test ends, the site fails the test if
// a process of one of its sessions survives.
func newSite(t *testing.T, name string) *site {
	t.Helper()
	requireTools(t)
	root := t.TempDir()
	files, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open the site: got %v, want no error", err)
	}
	s := &site{t: t, name: name, root: root, files: files, runner: &tracking{LocalRunner: script.LocalRunner{Path: os.Getenv("PATH")}}}
	// This function is registered first and so runs last, after the test
	// has released its locks.
	t.Cleanup(func() {
		for _, group := range s.runner.shells() {
			noSurvivor(t, group)
		}
		noProcessIn(t, root)
		if err := files.Close(); err != nil {
			t.Errorf("close the site: got %v, want no error", err)
		}
	})
	s.mkdir(state.LocksDir)
	return s
}

// newSites returns one site for each name, and the servers of the sites.
func newSites(t *testing.T, names ...string) ([]*site, []Server) {
	t.Helper()
	sites := make([]*site, 0, len(names))
	servers := make([]Server, 0, len(names))
	for _, name := range names {
		s := newSite(t, name)
		sites = append(sites, s)
		servers = append(servers, s.server())
	}
	return sites, servers
}

// server returns the site as a server of an operation.
func (s *site) server() Server {
	return Server{Name: s.name, Account: "deploy", Runner: s.runner, Root: s.root}
}

// noSurvivor fails the test unless every process of a process group has
// ended.
func noSurvivor(t *testing.T, group int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		err := syscall.Kill(-group, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("process group %d: got %v from a signal 0 after 15 seconds, want no process left", group, err)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *site) mkdir(path string) {
	s.t.Helper()
	if err := s.files.MkdirAll(path, 0o750); err != nil {
		s.t.Fatalf("create %s on %s: got %v, want no error", path, s.name, err)
	}
}

func (s *site) write(path, content string) {
	s.t.Helper()
	if err := s.files.WriteFile(path, []byte(content), 0o600); err != nil {
		s.t.Fatalf("write %s on %s: got %v, want no error", path, s.name, err)
	}
}

// read returns the content of a file of the site, and false when the file
// does not exist.
func (s *site) read(path string) (string, bool) {
	s.t.Helper()
	content, err := s.files.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		s.t.Fatalf("read %s on %s: got %v, want no error", path, s.name, err)
	}
	return string(content), true
}

// free reports whether nobody holds a kernel lock on a lock file of the
// site. A lock file that does not exist is free.
func (s *site) free(path string) bool {
	s.t.Helper()
	file, err := s.files.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		s.t.Fatalf("open %s on %s: got %v, want no error", path, s.name, err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			s.t.Errorf("close the lock file: got %v, want no error", err)
		}
	}()
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}

// hold takes a kernel lock on a file of the site, as the process of the
// test, until the test ends.
func (s *site) hold(path string, how int) {
	s.t.Helper()
	file, err := s.files.Open(path)
	if err != nil {
		s.t.Fatalf("open %s on %s: got %v, want no error", path, s.name, err)
	}
	s.t.Cleanup(func() {
		if err := file.Close(); err != nil {
			s.t.Errorf("close the lock file: got %v, want no error", err)
		}
	})
	if err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB); err != nil {
		s.t.Fatalf("take the kernel lock on %s: got %v, want no error", path, err)
	}
}

// shop returns the namespace of the tests.
func shop(t *testing.T) state.Namespace {
	t.Helper()
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return namespace
}

// started is the start time of the operations of the tests.
func started() time.Time {
	return time.Date(2026, time.December, 29, 14, 30, 20, 0, time.UTC)
}

// requestOf returns the request of a deployment with the given operation
// identifier.
func requestOf(t *testing.T, operation string) Request {
	t.Helper()
	return Request{
		Operation:   operation,
		Namespace:   shop(t),
		Kind:        "deploy",
		Release:     "20261229-143015-3f9a1c2b",
		Operator:    "ana@laptop",
		Started:     started(),
		ToolVersion: "1.0.0",
	}
}

// holderOf returns the holder file that requestOf leaves.
func holderOf(operation string) string {
	return operation + "\nkind=deploy\nrelease=20261229-143015-3f9a1c2b\noperator=ana@laptop\naccount=deploy\n" +
		"started=2026-12-29T14:30:20Z\ntool_version=1.0.0\n"
}

// wantFree fails the test unless the lock of the project and environment
// is free on the site and its holder file names nobody.
func (s *site) wantFree(lock state.Lock) {
	s.t.Helper()
	if !s.free(lock.File) {
		s.t.Errorf("%s: got a held kernel lock on %s, want it free", s.name, lock.File)
	}
	if got, _ := s.read(lock.HolderFile); got != "" {
		s.t.Errorf("%s: holder file %s: got %q, want it empty or missing", s.name, lock.HolderFile, got)
	}
}

// wantHeld fails the test unless the lock is held on the site and its
// holder file has the content.
func (s *site) wantHeld(lock state.Lock, holder string) {
	s.t.Helper()
	if s.free(lock.File) {
		s.t.Errorf("%s: got a free kernel lock on %s, want it held", s.name, lock.File)
	}
	if got, _ := s.read(lock.HolderFile); got != holder {
		s.t.Errorf("%s: holder file %s: got %q, want %q", s.name, lock.HolderFile, got, holder)
	}
}

// within returns a context that ends after a time in which every step of
// a test ends, and with the test.
func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// releaseAtEnd releases a Set when the test ends, if the test has not
// done so.
func releaseAtEnd(t *testing.T, set *Set) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		_ = set.Release(ctx) // the test has stated how the locks end; here they only must end
	})
}

// mustTake takes the lock of the request on the servers and releases it
// when the test ends.
func mustTake(t *testing.T, request Request, servers ...Server) *Set {
	t.Helper()
	set, err := quick().take(within(t), request, servers)
	if err != nil {
		t.Fatalf("take: got %v, want the locks", err)
	}
	releaseAtEnd(t, set)
	return set
}

// await fails the test unless the condition holds within 30 seconds.
func await(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("got no %s within 30 seconds, want it", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// noProcessIn fails the test unless every process whose working directory
// is the given directory, or lies below it, has ended. Every script makes
// the state directory its working directory, and the utilities that it
// starts inherit it, so a process that survives a fixed script or a
// session is found here. On a system without /proc nothing is checked.
func noProcessIn(t *testing.T, directory string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		found := processesIn(directory)
		if len(found) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("got the processes %v with a working directory in %s after 15 seconds, want none left", found, directory)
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
