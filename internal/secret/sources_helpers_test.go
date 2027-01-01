package secret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// testKillDelay is the kill delay of the resolvers of the tests.
const testKillDelay = 300 * time.Millisecond

// project is a project folder of a test with an environment of its own.
// Nothing of the environment or of the home directory of the account that
// runs the tests takes part: the lookup, the folders and the search path
// are those of the test.
type project struct {
	t *testing.T
	// root is the folder of the configuration file, home the home
	// directory, and bin a folder of the search path for the scripts of
	// the test.
	root string
	home string
	bin  string

	mu sync.Mutex
	// variables is the environment of the starshift process of the test.
	variables map[string]string
	// looked holds the names that were looked up.
	looked []string
}

// newProject returns a project with empty folders and a search path that
// holds the scripts of the test and the basic utilities.
func newProject(t *testing.T) *project {
	t.Helper()
	base := t.TempDir()
	p := &project{
		t:         t,
		root:      filepath.Join(base, "project"),
		home:      filepath.Join(base, "home"),
		bin:       filepath.Join(base, "bin"),
		variables: map[string]string{},
	}
	for _, folder := range []string{p.root, p.home, p.bin} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatalf("create the folder %s: got error %v, want none", folder, err)
		}
	}
	p.variables["PATH"] = p.bin + ":/usr/bin:/bin"
	p.variables["HOME"] = p.home
	return p
}

// set sets a variable of the environment of the test.
func (p *project) set(name, value string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.variables[name] = value
}

// unset removes a variable of the environment of the test.
func (p *project) unset(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.variables, name)
}

// lookup is the lookup that the resolver receives.
func (p *project) lookup(name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.looked = append(p.looked, name)
	value, set := p.variables[name]
	return value, set
}

// environ returns the environment of the test as os.Environ would.
func (p *project) environ() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var entries []string
	for name, value := range p.variables {
		entries = append(entries, name+"="+value)
	}
	return entries
}

// lookedUp returns the names that were looked up so far.
func (p *project) lookedUp() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.looked)
}

// options returns the options of a resolver of the project.
func (p *project) options(definitions ...Definition) Options {
	return Options{
		Definitions: definitions,
		Root:        p.root,
		Home:        p.home,
		Lookup:      p.lookup,
		Environ:     p.environ,
		Project:     "shop",
		Environment: "staging",
		Operation:   "0123456789abcdef0123456789abcdef",
		Known:       &Set{},
	}
}

// resolver returns a resolver of the project with a short kill delay.
func (p *project) resolver(definitions ...Definition) *Resolver {
	r := NewResolver(p.options(definitions...))
	r.killDelay = testKillDelay
	return r
}

// write writes a file below the project root with the given mode and
// returns its path.
func (p *project) write(name string, content []byte, mode os.FileMode) string {
	p.t.Helper()
	return writeFile(p.t, filepath.Join(p.root, filepath.FromSlash(name)), content, mode)
}

// fetcher is the name of the script of a test, which stands for a program
// that fetches a secret.
const fetcher = "fetch-secret"

// script writes the text as the executable script fetcher into the
// folder of the search path.
func (p *project) script(text string) {
	p.t.Helper()
	writeFile(p.t, filepath.Join(p.bin, fetcher), []byte("#!/bin/sh\n"+text+"\n"), 0o700)
}

// writeFile writes a file with exactly the given mode, whatever the mask
// of the process, and creates its folder.
func writeFile(t *testing.T, path string, content []byte, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create the folder of %s: got error %v, want none", path, err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write %s: got error %v, want none", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("set the mode of %s: got error %v, want none", path, err)
	}
	return path
}

// resolveOne resolves one secret and returns its value, or its failure.
// Exactly one of the two is set.
func resolveOne(t *testing.T, r *Resolver, name string) (Value, *exit.StructuredError) {
	t.Helper()
	report, err := r.Resolve(t.Context(), name)
	if err != nil {
		t.Fatalf("Resolve(%s): got error %v, want none", name, err)
	}
	value, resolved := r.Value(name)
	switch {
	case len(report.Failures) == 0 && resolved:
		return value, nil
	case len(report.Failures) == 1 && !resolved:
		failure := report.Failures[0]
		if !slices.Equal(failure.Secrets, []string{name}) {
			t.Fatalf("Resolve(%s): got a failure for %v, want one for %s", name, failure.Secrets, name)
		}
		return Value{}, failure.Err
	}
	t.Fatalf("Resolve(%s): got %d failures and a value: %t, want a value or one failure", name, len(report.Failures), resolved)
	return Value{}, nil
}

// wantValue checks that a secret resolved to exactly the given bytes.
func wantValue(t *testing.T, r *Resolver, name string, want []byte) {
	t.Helper()
	value, failure := resolveOne(t, r, name)
	if failure != nil {
		t.Fatalf("Resolve(%s): got the failure %v, want a value", name, failure)
	}
	if got := value.Reveal(); !bytes.Equal(got, want) {
		t.Errorf("value of %s: got %d bytes that differ from the wanted %d bytes (%s)", name, len(got), len(want), difference(got, want))
	}
}

// difference describes where two test values differ.
func difference(got, want []byte) string {
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			return "first difference at byte " + strconv.Itoa(i) + ": got " + strconv.Quote(string(got[i:min(i+8, len(got))])) +
				", want " + strconv.Quote(string(want[i:min(i+8, len(want))]))
		}
	}
	return "one is the start of the other; got ends with " + strconv.Quote(string(got[max(0, len(got)-8):])) +
		", want ends with " + strconv.Quote(string(want[max(0, len(want)-8):]))
}

// wantFailure checks that a secret failed with the code, as an error of
// the exit class 4 whose code is declared, and that the error names the
// secret and every given text.
func wantFailure(t *testing.T, r *Resolver, name string, code exit.Code, mentions ...string) {
	t.Helper()
	if _, failure := resolveOne(t, r, name); failure != nil {
		checkFailure(t, failure, code, append([]string{name}, mentions...)...)
		return
	}
	t.Fatalf("Resolve(%s): got a value, want the failure %s", name, code)
}

// failureOf resolves a secret that fails and returns its failure, checked
// as wantFailure checks it.
func failureOf(t *testing.T, r *Resolver, name string, code exit.Code, mentions ...string) *exit.StructuredError {
	t.Helper()
	_, failure := resolveOne(t, r, name)
	if failure == nil {
		t.Fatalf("Resolve(%s): got a value, want the failure %s", name, code)
	}
	checkFailure(t, failure, code, append([]string{name}, mentions...)...)
	return failure
}

// checkFailure checks the code, the class and the texts of a failure.
func checkFailure(t *testing.T, failure *exit.StructuredError, code exit.Code, mentions ...string) {
	t.Helper()
	if failure.Code != code {
		t.Errorf("code: got %s, want %s (message: %s)", failure.Code, code, failure.Message)
	}
	if failure.Class != exit.Refused {
		t.Errorf("exit class of %s: got %d, want %d", failure.Code, failure.Class, exit.Refused)
	}
	declared, ok := exit.LookupCode(failure.Code)
	if !ok || !slices.Contains(declared.Classes, failure.Class) {
		t.Errorf("declaration of %s: got %v, %t, want a declared code with the class %d", failure.Code, declared.Classes, ok, failure.Class)
	}
	if failure.Message == "" || failure.Cause == "" || failure.Observed == "" || len(failure.Next) == 0 {
		t.Errorf("error %s: got %+v, want a message, a cause, an observed state and a next action", failure.Code, *failure)
	}
	all := textsOf(failure)
	for _, mention := range mentions {
		if !strings.Contains(all, mention) {
			t.Errorf("error %s: got %q, want a text that names %q", failure.Code, all, mention)
		}
	}
}

// textsOf returns every text of an error, joined.
func textsOf(failure *exit.StructuredError) string {
	texts := []string{failure.Error(), failure.Message, failure.Cause, failure.Observed}
	for _, next := range failure.Next {
		texts = append(texts, next.Action, next.Command)
	}
	return strings.Join(texts, "\n")
}

// renderings returns an error in every form that the package fmt gives
// it, and its texts.
func renderings(failure *exit.StructuredError) string {
	var all strings.Builder
	all.WriteString(textsOf(failure))
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T", "%p"} {
		fmt.Fprintf(&all, "\n"+verb+"\n"+verb, failure, *failure)
	}
	return all.String()
}

// gone reports whether a process no longer runs: it does not exist, or
// it has ended and only waits to be collected by its parent.
func gone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	switch {
	case err == nil:
	case !errors.Is(err, os.ErrNotExist):
		return false
	case procExists():
		return true
	default:
		return endedByPs(pid)
	}
	// The state follows the name of the program, which stands in
	// brackets and may hold a bracket itself.
	text := string(stat)
	end := strings.LastIndex(text, ") ")
	return end >= 0 && strings.HasPrefix(text[end+2:], "Z")
}

// endedByPs reports what ps states of the process on a system without
// /proc, such as macOS: no process with the identifier, or a zombie.
func endedByPs(pid int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // The program is ps, and the one value is a process identifier.
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		// ps ends with a failure when no process has the identifier.
		return len(bytes.TrimSpace(out)) == 0
	}
	return err == nil && bytes.HasPrefix(bytes.TrimSpace(out), []byte("Z"))
}

// procExists reports whether the system has the folder /proc.
func procExists() bool {
	_, err := os.Stat("/proc/self/stat")
	return err == nil
}

// waitGone waits for processes to end and fails the test for one that
// still runs after a short time: the resolution returns when the process
// group of a command that it ended is gone.
func waitGone(t *testing.T, pids ...int) {
	t.Helper()
	const limit = 2 * time.Second
	deadline := time.Now().Add(limit)
	for _, pid := range pids {
		for !gone(pid) {
			if time.Now().After(deadline) {
				// The test leaves no process behind.
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("process %d: got a process that still runs after %s, want none", pid, limit)
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// readPids reads the process identifiers that a script of a test wrote
// to a file, one per line, and waits until the file holds the wanted
// number.
func readPids(t *testing.T, path string, want int) []int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var pids []int
		content, err := os.ReadFile(path) //nolint:gosec // The file lies in a temporary directory of the test.
		if err == nil {
			for _, line := range strings.Fields(string(content)) {
				if pid, err := strconv.Atoi(line); err == nil {
					pids = append(pids, pid)
				}
			}
		}
		if len(pids) >= want {
			return pids
		}
		if time.Now().After(deadline) {
			t.Fatalf("process identifiers in %s: got %d, want %d", path, len(pids), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// lines returns the lines of a file that a script of a test wrote, and
// none for a file that does not exist.
func lines(t *testing.T, path string) []string {
	t.Helper()
	content, err := os.ReadFile(path) //nolint:gosec // The file lies in a temporary directory of the test.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", path, err)
	}
	return strings.Fields(string(content))
}

// cancelled returns a context that is cancelled already.
func cancelled(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}
