package audit

import (
	"bytes"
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
	release        = "20261229-143015-3f9a1c2b"
)

// requireTools skips a test on a machine without bash or flock. The fixed
// scripts run with the real programs or not at all.
func requireTools(tb testing.TB) {
	tb.Helper()
	for _, tool := range []string{"bash", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			tb.Skipf("%s is not installed: %v", tool, err)
		}
	}
}

// tracking is the runner of a site: the local runner, which remembers the
// shell of every script that it started through Start.
type tracking struct {
	script.LocalRunner

	mu     sync.Mutex
	shells []int
}

func (r *tracking) Start(ctx context.Context, s script.Script, values []byte) (script.Stream, error) {
	stream, err := r.LocalRunner.Start(ctx, s, values)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shells = append(r.shells, stream.(*script.LocalStream).Pid())
	return stream, nil
}

// site is a temporary directory that stands for the state directory of
// one server, as "server setup" leaves it, together with the clock of
// that server.
type site struct {
	t      *testing.T
	name   string
	root   string
	files  *os.Root
	runner *tracking
	// clock is the directory of the stand-in of date, or empty for the
	// clock of this machine.
	clock string
}

// newSite returns a site whose clock is that of this machine. When the
// test ends, the site fails the test if a process of one of its scripts
// survives.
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
	// has ended what it started.
	t.Cleanup(func() {
		s.runner.mu.Lock()
		shells := s.runner.shells
		s.runner.mu.Unlock()
		for _, group := range shells {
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

// newSiteAt returns a site whose clock shows the given time, in the form
// of an audit line. A test that knows the time of the server knows every
// byte of an entry.
func newSiteAt(t *testing.T, name, clock string) *site {
	t.Helper()
	s := newSite(t, name)
	s.clock = t.TempDir()
	s.setClock(clock)
	text := "#!/bin/sh\nread -r now <\"${0%/*}/now\"\necho \"$now\"\n"
	if err := os.WriteFile(s.clock+"/date", []byte(text), 0o700); err != nil { //nolint:gosec // a program of the test, which the script of the test runs
		t.Fatalf("write the clock of the site: got %v, want no error", err)
	}
	s.runner.Path = s.clock + string(os.PathListSeparator) + os.Getenv("PATH")
	return s
}

// setClock sets the clock of a site of newSiteAt.
func (s *site) setClock(clock string) {
	s.t.Helper()
	if err := os.WriteFile(s.clock+"/now", []byte(clock+"\n"), 0o600); err != nil {
		s.t.Fatalf("set the clock of the site: got %v, want no error", err)
	}
}

// server returns the site as a server of an operation, with the account
// "deploy".
func (s *site) server() Server {
	return Server{Name: s.name, Account: "deploy", Runner: s.runner, Root: s.root}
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

// names returns the names of everything in the state directory of the
// site and below it.
func (s *site) names() []string {
	s.t.Helper()
	var found []string
	err := fs.WalkDir(s.files.FS(), ".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != "." {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		s.t.Fatalf("list %s: got %v, want no error", s.name, err)
	}
	return found
}

// lines returns the lines of the audit log of the site. It fails the test
// unless the file consists of whole lines.
func (s *site) lines() []string {
	s.t.Helper()
	content, exists := s.read(state.AuditFile)
	if !exists || content == "" {
		return nil
	}
	if !strings.HasSuffix(content, "\n") {
		s.t.Errorf("audit log of %s: got a last line without its line feed, want whole lines", s.name)
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

// entries returns the entries of the audit log of the site. It fails the
// test for a line that is no entry.
func (s *site) entries() []state.AuditEntry {
	s.t.Helper()
	var entries []state.AuditEntry
	for _, line := range s.lines() {
		entry, err := state.DecodeAuditEntry(state.AuditFile, []byte(line))
		if err != nil {
			s.t.Fatalf("audit log of %s: got the line %q, which is no entry: %v", s.name, line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

// wantNowhere fails the test when a file of the site holds the text.
func (s *site) wantNowhere(text string) {
	s.t.Helper()
	for _, name := range s.names() {
		if strings.Contains(name, text) {
			s.t.Errorf("got the name %q on %s, want %q nowhere", name, s.name, text)
		}
		info, err := s.files.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		content, err := s.files.ReadFile(name)
		if err != nil {
			s.t.Fatalf("read %s on %s: got %v, want no error", name, s.name, err)
		}
		if bytes.Contains(content, []byte(text)) {
			s.t.Errorf("got %q in the file %s on %s, want it nowhere", text, name, s.name)
		}
	}
}

// shop returns the namespace of the tests.
func shop(tb testing.TB) state.Namespace {
	tb.Helper()
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		tb.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return namespace
}

// deployment returns the description of a deployment to two servers with
// the given operation identifier.
func deployment(tb testing.TB, id string) Operation {
	tb.Helper()
	return Operation{
		ID:          id,
		Kind:        KindDeploy,
		Namespace:   shop(tb),
		Release:     release,
		Servers:     []string{"web1", "web2"},
		Services:    []string{"web", "worker"},
		Operator:    "ana@laptop",
		ToolVersion: "1.0.0",
	}
}

// at returns the time that a text in the form of an audit line states.
func at(t *testing.T, text string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatalf("parse the time %q: got %v, want no error", text, err)
	}
	return parsed
}

// filler returns a content of exactly the given size that consists of
// whole lines, none of which is an entry.
func filler(size int) string {
	const line = "an earlier line, which stands for an entry of the audit log....\n"
	content := strings.Repeat(line, size/len(line))
	if rest := size - len(content); rest > 0 {
		content += strings.Repeat("x", rest-1) + "\n"
	}
	return content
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
