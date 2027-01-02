package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
)

// testKillDelay is the kill delay in the tests of a process that ignores
// SIGTERM, which wait for it.
const testKillDelay = 50 * time.Millisecond

// standing is the kill delay of the other tests, which do not wait for
// it. It is long enough for a loaded machine, and far below the limit of
// the package.
const standing = time.Minute

// long is the timeout of an entry whose timeout no test waits for.
const long = 10 * time.Minute

// operation is the operation identifier of the tests.
const operation = "0123456789abcdef0123456789abcdef"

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
	// values holds the resolved secrets by name, definitions the
	// definitions of the secrets, and known the set of the secret values
	// of the invocation.
	values      map[string]secret.Value
	definitions []secret.Definition
	known       *secret.Set
	// filtered states that the filter for known secret values stands
	// before the output.
	filtered bool
	// events holds the events that the runner emitted, in their order.
	events []output.Event
	// watchers are called with every event.
	watchers []func(output.Event)
	// clock is the clock of the runner, or nil for the time of the
	// system.
	clock func() time.Time
	// expired stands in for the timeout of an entry when it is not nil:
	// the timeout passes when the test closes it. timeouts holds the
	// timeouts that the runner asked for.
	expired  chan time.Time
	timeouts []time.Duration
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
		values:    map[string]secret.Value{},
		known:     &secret.Set{},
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

// lookup is the lookup that the runner receives.
func (p *project) lookup(name string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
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

// resolved makes a secret of the test resolved: the runner finds its
// value, and the set of the invocation knows it.
func (p *project) resolved(name string, content []byte) {
	value := secret.New(content)
	p.values[name] = value
	p.known.Add(name, value)
}

// valueOf is the function through which the runner reads a secret.
func (p *project) valueOf(name string) (secret.Value, bool) {
	value, resolved := p.values[name]
	return value, resolved
}

// emit is the function that receives the events of the runner.
func (p *project) emit(event output.Event) {
	p.mu.Lock()
	p.events = append(p.events, event)
	watchers := slices.Clone(p.watchers)
	p.mu.Unlock()
	for _, watcher := range watchers {
		watcher(event)
	}
}

// onLine calls do once, when the entry has written the line.
func (p *project) onLine(line string, do func()) {
	var once sync.Once
	p.watch(func(event output.Event) {
		if written, ok := event.(output.HookOutput); ok && written.Line == line {
			once.Do(do)
		}
	})
}

// watch calls watcher with every event.
func (p *project) watch(watcher func(output.Event)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watchers = append(p.watchers, watcher)
}

// emitted returns the events so far.
func (p *project) emitted() []output.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events)
}

// lines returns the lines that the entries wrote, in their order.
func (p *project) lines() []string {
	var lines []string
	for _, event := range p.emitted() {
		if written, ok := event.(output.HookOutput); ok {
			lines = append(lines, written.Line)
		}
	}
	return lines
}

// child is a command of an entry that starts a process, which notes its
// identifier, writes the line "ready" and never ends. The line comes from
// the process itself, after it runs a program of its own. A shell that
// starts a process holds SIGTERM back for a moment: when the signal
// reaches the group then, the shell ends and the process, which did not
// exist yet, lives on. So the line that lets a test end an entry never
// comes from the shell that starts a process.
const child = "sh -c 'echo $$ >>pids; echo ready; exec sleep 600'"

// watchRun fails the test when it still runs shortly before the kill
// delay of its runner has passed, and states the processes of the entries
// then. Without it, a process that lives on after SIGTERM would only
// appear as the limit of the package, without a word about the process.
func (p *project) watchRun() {
	done := make(chan struct{})
	timer := time.AfterFunc(standing-standing/4, func() {
		defer close(done)
		p.t.Errorf("the test stands: an entry has not ended. Processes of the entries:\n%s", p.processes())
	})
	p.t.Cleanup(func() {
		if !timer.Stop() {
			<-done
		}
	})
}

// processes lists the children of the test, the processes that the
// entries noted in the file pids, and every other process of their groups.
func (p *project) processes() string {
	ctx, cancel := context.WithTimeout(p.t.Context(), 5*time.Second)
	defer cancel()
	listed, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,args=").Output()
	if err != nil {
		return "the list of processes cannot be read: " + err.Error()
	}
	noted, _ := os.ReadFile(p.path("pids"))
	own := strconv.Itoa(syscall.Getpgrp())
	groups := map[string]bool{}
	rows := strings.Split(strings.TrimSpace(string(listed)), "\n")
	for _, row := range rows {
		if fields := strings.Fields(row); len(fields) > 3 && fields[2] != own && (fields[1] == strconv.Itoa(os.Getpid()) || slices.Contains(strings.Fields(string(noted)), fields[0])) {
			groups[fields[2]] = true
		}
	}
	found := []string{"pid, parent, group, state, command"}
	for _, row := range rows {
		if fields := strings.Fields(row); len(fields) > 3 && groups[fields[2]] {
			found = append(found, row)
		}
	}
	return strings.Join(found, "\n")
}

// runner returns a runner of the project. No test waits for its kill
// delay: an entry that ends on SIGTERM has the time to do so on a loaded
// machine as well, and is not ended by SIGKILL before it has written its
// last line.
// A test of a process that ignores SIGTERM sets testKillDelay.
func (p *project) runner() *Runner {
	options := Options{
		Directory:   p.root,
		Lookup:      p.lookup,
		Environ:     p.environ,
		Definitions: p.definitions,
		Secret:      p.valueOf,
		Emit:        p.emit,
		Now:         p.clock,
	}
	if p.filtered {
		options.Filter = func(out io.Writer) io.WriteCloser { return secret.NewFilter(out, p.known) }
	}
	r := New(options)
	r.killDelay = standing
	p.watchRun()
	if p.expired != nil {
		r.after = func(timeout time.Duration) (<-chan time.Time, func()) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.timeouts = append(p.timeouts, timeout)
			return p.expired, func() {}
		}
	}
	return r
}

// byHand makes the timeout of the entries pass when the test calls the
// returned function, and at no other time.
func (p *project) byHand() (expire func()) {
	p.expired = make(chan time.Time)
	var once sync.Once
	return func() { once.Do(func() { close(p.expired) }) }
}

// script writes the text as an executable script into the folder of the
// search path.
func (p *project) script(name, text string) {
	p.t.Helper()
	writeFile(p.t, filepath.Join(p.bin, name), []byte("#!/bin/sh\n"+text+"\n"), 0o700)
}

// path returns the path of a file below the project root.
func (p *project) path(name string) string {
	return filepath.Join(p.root, filepath.FromSlash(name))
}

// exists reports whether a file below the project root exists.
func (p *project) exists(name string) bool {
	_, err := os.Stat(p.path(name))
	return err == nil
}

// read returns the content of a file below the project root that an
// entry wrote.
func (p *project) read(name string) []byte {
	p.t.Helper()
	content, err := os.ReadFile(p.path(name))
	if err != nil {
		p.t.Fatalf("read %s: got error %v, want the file that the entry wrote", name, err)
	}
	return content
}

// pids returns the process identifiers that an entry wrote to a file
// below the project root, one per line.
func (p *project) pids(name string) []int {
	p.t.Helper()
	var pids []int
	for _, field := range strings.Fields(string(p.read(name))) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			p.t.Fatalf("content of %s: got %q, want process identifiers", name, field)
		}
		pids = append(pids, pid)
	}
	if len(pids) == 0 {
		p.t.Fatalf("content of %s: got no process identifier, want one or more", name)
	}
	return pids
}

// writeFile writes a file with exactly the given mode and creates its
// folder.
func writeFile(t *testing.T, path string, content []byte, mode os.FileMode) {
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
}

// local returns an entry that runs on the operator machine, with a
// timeout that no test waits for.
func local(id, run string) Entry {
	return Entry{ID: id, Run: run, In: InLocal, Timeout: long}
}

// started is the start of the invocation of the tests.
func started() time.Time {
	return time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC)
}

// known returns what the command of a test knows: the values that every
// hook point has.
func known(p *project) Variables {
	return Variables{
		Command:     "deploy",
		Operation:   operation,
		Project:     "shop",
		Environment: "production",
		ConfigFile:  filepath.Join(p.root, "starshift.yaml"),
		StartedAt:   started(),
	}
}

// place is the place of the events of the tests.
func place() output.Place {
	return output.Place{Phase: output.PhaseBuild}
}

// runOne runs one entry at the hook point pre-build and returns its
// result.
func runOne(t *testing.T, p *project, entry Entry) Result {
	t.Helper()
	return p.runner().RunEntry(t.Context(), PreBuild, entry, known(p), place())
}

// wantStatus checks the status of a result.
func wantStatus(t *testing.T, got Result, want Status) {
	t.Helper()
	if got.Status != want {
		t.Fatalf("status of the entry %s: got %s (cause %q, exit status %d, signal %d), want %s", got.Entry, got.Status, got.Cause, got.ExitStatus, got.Signal, want)
	}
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

// procExists reports whether the system has the folder /proc.
func procExists() bool {
	_, err := os.Stat("/proc/self/stat")
	return err == nil
}

// requireProc skips a test that reads the arguments, the state or the
// open files of a process from /proc, on a system without it, such as
// macOS. Linux verifies what the test checks.
func requireProc(t *testing.T) {
	t.Helper()
	if !procExists() {
		t.Skip("the test reads a process from /proc, which this system does not have")
	}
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

// wantGone waits for processes to end and fails the test for one that
// still runs after a generous time: the run of an entry returns when the
// process group that it ended is gone, or directly after the SIGKILL.
func wantGone(t *testing.T, pids ...int) {
	t.Helper()
	const limit = 10 * time.Second
	deadline := time.Now().Add(limit)
	for _, pid := range pids {
		for !gone(pid) {
			if time.Now().After(deadline) {
				// The test leaves no process behind.
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("process %d: got a process that still runs after %s, want none", pid, limit)
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// endOwn ends a process that an entry of the test left behind on
// purpose, and waits until it is gone.
func endOwn(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Errorf("end the process %d of the test: got error %v, want none", pid, err)
	}
	wantGone(t, pid)
}

// checkFailure checks an error of the package: its code is declared with
// its class, it is complete, and its texts name what is wanted.
func checkFailure(t *testing.T, failure *exit.StructuredError, code exit.Code, class exit.Class, mentions ...string) {
	t.Helper()
	if failure == nil {
		t.Fatalf("error: got none, want %s", code)
	}
	if failure.Code != code || failure.Class != class {
		t.Errorf("error: got the code %s and the class %d, want %s and %d (message: %s)", failure.Code, failure.Class, code, class, failure.Message)
	}
	declared, ok := exit.LookupCode(failure.Code)
	if !ok || !slices.Contains(declared.Classes, failure.Class) {
		t.Errorf("declaration of %s: got %v, %t, want a declared code with the class %d", failure.Code, declared.Classes, ok, failure.Class)
	}
	if failure.Message == "" || failure.Cause == "" || failure.Observed == "" || len(failure.Next) == 0 {
		t.Errorf("error %s: got %+v, want a message, a cause, an observed state and a next action", failure.Code, *failure)
	}
	all := allTexts(failure)
	for _, mention := range mentions {
		if !strings.Contains(all, mention) {
			t.Errorf("error %s: got %q, want a text that names %q", failure.Code, all, mention)
		}
	}
}

// allTexts returns every text of an error, joined.
func allTexts(failure *exit.StructuredError) string {
	texts := []string{failure.Error(), failure.Message, failure.Cause, failure.Observed}
	for _, next := range failure.Next {
		texts = append(texts, next.Action, next.Command)
	}
	return strings.Join(texts, "\n")
}

// renderings returns a value in every form that the package fmt gives
// it.
func renderings(values ...any) string {
	var all bytes.Buffer
	for _, value := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			fmt.Fprintf(&all, verb+"\n", value)
		}
	}
	return all.String()
}

// cancelOn returns a context that is cancelled when the entry has
// written the line.
func cancelOn(t *testing.T, p *project, line string) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	p.onLine(line, cancel)
	return ctx
}
