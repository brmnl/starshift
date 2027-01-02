package hook

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
)

// HKS-022-1 at the level of the package: one event before the entry
// runs, each line of both streams in the order in which the entry wrote
// it, and one event after it ended.
//
// Spec: HKS-005, HKS-022
func TestRunEntry_Succeeds(t *testing.T) {
	p := newProject(t)
	begun := time.Now()
	result := runOne(t, p, local("scan", "echo '3 findings'\necho 'to standard error' >&2\necho last"))
	wantStatus(t, result, StatusSucceeded)
	if !result.Exited || result.ExitStatus != 0 || result.Signal != 0 || result.Cause != "" || result.Limit != "" {
		t.Errorf("result: got %+v, want the exit status 0 and nothing else", result)
	}
	if result.Point != PreBuild || result.Entry != "scan" || result.In != InLocal || result.Timeout != long {
		t.Errorf("result: got %+v, want the hook point, the entry, where it ran and its timeout", result)
	}
	if result.Started.Before(begun) || result.Duration <= 0 || result.Duration > time.Since(begun) {
		t.Errorf("times of the result: got the start %s and the duration %s, want the time of the run", result.Started, result.Duration)
	}
	if failure := result.Failure(exit.Failed); failure != nil {
		t.Errorf("Failure of an entry that succeeded: got %v, want none", failure)
	}
	want := []output.Event{
		output.HookStarted{Place: place(), Point: "pre-build", Entry: "scan", In: "local"},
		output.HookOutput{Place: place(), Point: "pre-build", Entry: "scan", Line: "3 findings"},
		output.HookOutput{Place: place(), Point: "pre-build", Entry: "scan", Line: "to standard error"},
		output.HookOutput{Place: place(), Point: "pre-build", Entry: "scan", Line: "last"},
		output.HookFinished{Place: place(), Point: "pre-build", Entry: "scan", State: output.StateDone, Status: output.HookSucceeded, Exited: true},
	}
	if got := p.emitted(); !reflect.DeepEqual(got, want) {
		t.Errorf("events:\n got %+v\nwant %+v", got, want)
	}
}

// Any other status than 0, the end by a signal and a program that does
// not exist are failures. The error names the hook point, the entry, the
// exit status and the duration.
//
// Spec: HKS-005, HKS-002, HKS-012
func TestRunEntry_Fails(t *testing.T) {
	tests := []struct {
		name   string
		run    string
		status int
		signal syscall.Signal
		// mentions are texts of the error.
		mentions []string
	}{
		{name: "status_1", run: "false", status: 1, mentions: []string{"exit status 1"}},
		{name: "status_3_after_output", run: "echo partial; exit 3", status: 3, mentions: []string{"exit status 3"}},
		{name: "status_255", run: "exit 255", status: 255, mentions: []string{"exit status 255"}},
		// HKS-002-5: a script that the text names and that does not
		// exist fails the entry when it runs.
		{name: "script_that_does_not_exist", run: ".starshift/hooks/missing.sh", status: 127, mentions: []string{"exit status 127"}},
		{name: "program_that_does_not_exist", run: "program-that-does-not-exist-anywhere --flag", status: 127},
		{name: "ended_by_a_signal", run: "kill -KILL $$", signal: syscall.SIGKILL, mentions: []string{"signal 9"}},
		{name: "ended_by_its_own_termination_signal", run: "kill -TERM $$", signal: syscall.SIGTERM, mentions: []string{"signal 15"}},
		// HKS-005-3: an entry that asks a question meets the end of its
		// input at once.
		{name: "reads_an_answer", run: "read answer", status: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			result := runOne(t, p, local("check", tt.run))
			wantStatus(t, result, StatusFailed)
			if result.ExitStatus != tt.status || result.Signal != tt.signal || result.Exited != (tt.signal == 0) || result.Cause != "" {
				t.Errorf("result: got exited %t, the status %d, the signal %d and the cause %q, want the status %d and the signal %d",
					result.Exited, result.ExitStatus, result.Signal, result.Cause, tt.status, tt.signal)
			}
			checkFailure(t, result.Failure(exit.Failed), exit.HookFailed, exit.Failed,
				append([]string{"pre-build", "check", "after " + spanOf(result.Duration)}, tt.mentions...)...)

			events := p.emitted()
			finished, ok := events[len(events)-1].(output.HookFinished)
			want := output.HookFinished{Place: place(), Point: "pre-build", Entry: "check", State: output.StateFailed, Status: output.HookFailed, Exited: tt.signal == 0, ExitCode: tt.status}
			if !ok || finished != want {
				t.Errorf("last event: got %+v, want %+v", events[len(events)-1], want)
			}
		})
	}
}

// A syntax error of the text fails the entry.
//
// Spec: HKS-005
func TestRunEntry_SyntaxError(t *testing.T) {
	p := newProject(t)
	result := runOne(t, p, local("check", "if then"))
	wantStatus(t, result, StatusFailed)
	if !result.Exited || result.ExitStatus == 0 {
		t.Errorf("result: got exited %t and the status %d, want a status other than 0", result.Exited, result.ExitStatus)
	}
}

// The text of run is the one operand of the shell after "-c" and "--":
// the shell receives no option and no further argument, and the text
// reaches it as it is written, byte for byte.
//
// Spec: HKS-005, SEC-015, SEC-016
func TestRunEntry_TextUnchanged(t *testing.T) {
	// The first line writes the arguments of the shell to a file. The
	// lines after it make sure that the shell stays the process that
	// reads them.
	const first = "cat /proc/$$/cmdline >arguments\n"
	tests := []struct {
		name string
		rest string
	}{
		{name: "plain", rest: ": done"},
		{name: "quotes_and_a_substitution", rest: `: 'a "b" $c' "$(printf '%s' "it's")" ` + "`echo back`" + ` \\ \$HOME`},
		{name: "several_lines_and_a_pipe", rest: "printf 'one two' |\n  tr ' ' '-' >/dev/null\n\n: last"},
		{name: "white_space_at_both_ends", rest: "  \t: indented  \t\n\n"},
		{name: "not_ascii", rest: ": 'Zürich 北京 ✓'"},
		{name: "words_that_look_like_options", rest: ": -e -x -- -c"},
		{name: "references_that_the_loader_does_not_replace", rest: `: "${STARSHIFT_VERSION}" "${NOT_SET_ANYWHERE:-default}" "$$"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requireProc(t)
			p := newProject(t)
			run := first + tt.rest
			wantStatus(t, runOne(t, p, local("pre-build[1]", run)), StatusSucceeded)
			want := "/bin/sh\x00-c\x00--\x00" + run + "\x00"
			if got := string(p.read("arguments")); got != want {
				t.Errorf("arguments of the shell:\n got %q\nwant %q", got, want)
			}
		})
	}
	t.Run("no_further_argument", func(t *testing.T) {
		p := newProject(t)
		wantStatus(t, runOne(t, p, local("pre-build[1]", `printf '%s:%s\n' "$#" "$0"`)), StatusSucceeded)
		if got, want := p.lines(), []string{"0:" + shell}; !slices.Equal(got, want) {
			t.Errorf("number of arguments and name of the shell: got %q, want %q", got, want)
		}
	})
	t.Run("expansion_by_the_shell", func(t *testing.T) {
		p := newProject(t)
		p.set("HOME", "HOME-OF-THE-TEST")
		wantStatus(t, runOne(t, p, local("pre-build[1]", `echo "$HOME" "${NOT_SET_ANYWHERE:-default}"`)), StatusSucceeded)
		if got, want := p.lines(), []string{"HOME-OF-THE-TEST default"}; !slices.Equal(got, want) {
			t.Errorf("output: got %q, want %q", got, want)
		}
	})
}

// HKS-005-6: a text that begins with "-" is the command of the entry.
// The shell reads no part of it as its own options, because the text
// follows "--".
//
// Spec: HKS-005, SEC-016
func TestRunEntry_TextThatBeginsWithADash(t *testing.T) {
	tests := []struct {
		name string
		run  string
	}{
		// Without "--" the shell takes each text for its options and
		// ends with a usage error before it runs anything.
		{name: "a_word_that_is_no_option", run: "-starshift-no-such-program 2>/dev/null; printf ran >marker"},
		{name: "letters_of_shell_options", run: "-eu 2>/dev/null; printf ran >marker"},
		{name: "two_dashes", run: "-- 2>/dev/null; printf ran >marker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			wantStatus(t, runOne(t, p, local("pre-build[1]", tt.run)), StatusSucceeded)
			if got := string(p.read("marker")); got != "ran" {
				t.Errorf("marker of the entry: got %q, want %q: the text ran as a command", got, "ran")
			}
		})
	}
}

// HKS-005-1 at the level of the package: the working directory is the
// folder of the configuration file, whatever the working directory of
// starshift.
//
// Spec: HKS-005
func TestRunEntry_WorkingDirectory(t *testing.T) {
	p := newProject(t)
	root, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		t.Fatalf("resolve the project root: got error %v, want none", err)
	}
	own, err := os.Getwd()
	if err != nil || own == root {
		t.Fatalf("working directory of the test: got %q and the error %v, want another folder than the project root", own, err)
	}
	wantStatus(t, runOne(t, p, local("where", "pwd -P; echo here >relative-file")), StatusSucceeded)
	if got, want := p.lines(), []string{root}; !slices.Equal(got, want) {
		t.Errorf("working directory of the entry: got %q, want %q", got, want)
	}
	if !p.exists("relative-file") {
		t.Errorf("file that the entry wrote by a relative path: got none in the project root, want one")
	}
}

// The standard input is the null device, and the entry has no terminal:
// it leads a new session and a process group of its own.
//
// Spec: HKS-005
func TestRunEntry_NoInputAndNoTerminal(t *testing.T) {
	p := newProject(t)
	begun := time.Now()
	text := []string{
		`if read answer; then echo "answer: $answer"; else echo no-answer; fi`,
		`cat; echo end-of-input`,
		`if [ -t 0 ] || [ -t 1 ] || [ -t 2 ]; then echo terminal; else echo no-terminal; fi`,
		`if (: </dev/tty) 2>/dev/null; then echo controlling-terminal; else echo no-controlling-terminal; fi`,
	}
	// The group, the session and the terminal of the shell are read from
	// /proc, which macOS does not have; Linux verifies them.
	withProc := procExists()
	if withProc {
		text = append(text, `read -r pid name state parent group session terminal rest </proc/$$/stat; echo "$pid $group $session $terminal"`)
	}
	result := runOne(t, p, local("asks", strings.Join(text, "\n")))
	wantStatus(t, result, StatusSucceeded)
	if took := time.Since(begun); took > time.Minute {
		t.Errorf("time of an entry that reads its input: got %s, want an entry that does not wait", took)
	}
	lines := p.lines()
	if want := []string{"no-answer", "end-of-input", "no-terminal", "no-controlling-terminal"}; len(lines) != len(text) || !slices.Equal(lines[:4], want) {
		t.Fatalf("output: got %q, want %q and the process of the entry", lines, want)
	}
	if !withProc {
		return
	}
	fields := strings.Fields(lines[4])
	if len(fields) != 4 || fields[0] != fields[1] || fields[0] != fields[2] || fields[3] != "0" {
		t.Errorf("process, group, session and terminal of the entry: got %q, want three equal identifiers and no terminal", fields)
	}
	if len(fields) == 4 && (fields[1] == strconv.Itoa(syscall.Getpgrp()) || fields[0] == strconv.Itoa(os.Getpid())) {
		t.Errorf("group of the entry: got that of the test (%q), want its own", fields)
	}
}

// An entry receives the three standard streams and no other open file
// of starshift: no handle to a connection, an agent or a lock.
//
// Spec: SEC-011
func TestRunEntry_NoOtherOpenFile(t *testing.T) {
	requireProc(t)
	p := newProject(t)
	// An open file of the process that runs the entry.
	opened, err := os.Open(p.root)
	if err != nil {
		t.Fatalf("open a file in the test: got error %v, want none", err)
	}
	defer func() { _ = opened.Close() }()
	// Another program lists the open files of the shell, so that the
	// list holds no file of the listing itself.
	wantStatus(t, runOne(t, p, local("files", "ls /proc/$$/fd\n: done")), StatusSucceeded)
	// A descriptor that the test process itself received from its parent
	// without the close-on-exec mark is no file of starshift: every child
	// receives it, whatever the program does.
	permitted := append([]string{"0", "1", "2"}, inheritable(t)...)
	held := strconv.Itoa(int(opened.Fd()))
	for _, descriptor := range p.lines() {
		if descriptor == held {
			t.Errorf("open files of the entry: got the descriptor %s of a file that the process opened, want it closed", descriptor)
		}
		if !slices.Contains(permitted, descriptor) {
			t.Errorf("open files of the entry: got the descriptor %s, want only the standard streams and what the process itself inherited (%q)", descriptor, permitted)
		}
	}
	for _, descriptor := range []string{"0", "1", "2"} {
		if !slices.Contains(p.lines(), descriptor) {
			t.Errorf("open files of the entry: got %q, want the standard stream %s among them", p.lines(), descriptor)
		}
	}
}

// inheritable returns the descriptors above the standard streams that the
// test process holds without the close-on-exec mark. The Go runtime sets
// the mark on every file it opens, so these come from the parent of the
// test process.
func inheritable(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("list the open files of the test: got error %v, want none", err)
	}
	var found []string
	for _, entry := range entries {
		number, err := strconv.Atoi(entry.Name())
		if err != nil || number < 3 {
			continue
		}
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(number), syscall.F_GETFD, 0)
		if errno != 0 {
			// The descriptor of the listing itself is closed by now.
			continue
		}
		if flags&syscall.FD_CLOEXEC == 0 {
			found = append(found, entry.Name())
		}
	}
	return found
}

// An entry that does not run on the operator machine, and one without a
// timeout, do not run: nothing is started.
//
// Spec: HKS-005, HKS-009, HKS-003
func TestRunEntry_Refused(t *testing.T) {
	tests := []struct {
		name   string
		change func(entry *Entry)
		cause  string
	}{
		{name: "in_release", change: func(entry *Entry) { entry.In, entry.Service = InRelease, "web" }, cause: "in: release"},
		{name: "unknown_place", change: func(entry *Entry) { entry.In = "server" }, cause: "in: server"},
		{name: "no_timeout", change: func(entry *Entry) { entry.Timeout = 0 }, cause: "no timeout"},
		{name: "timeout_below_zero", change: func(entry *Entry) { entry.Timeout = -time.Second }, cause: "no timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			entry := local("migrate", "echo ran >ran")
			tt.change(&entry)
			result := runOne(t, p, entry)
			wantStatus(t, result, StatusFailed)
			if !strings.Contains(result.Cause, tt.cause) || result.Exited {
				t.Errorf("result: got the cause %q and exited %t, want a cause that names %q and no exit status", result.Cause, result.Exited, tt.cause)
			}
			if p.exists("ran") {
				t.Errorf("file that the entry writes: got one, want none, because the entry does not run")
			}
			checkFailure(t, result.Failure(exit.Failed), exit.HookFailed, exit.Failed, "migrate", "pre-build", "did not run", tt.cause)
			want := []output.Event{output.HookFinished{Place: place(), Point: "pre-build", Entry: "migrate", State: output.StateFailed, Status: output.HookFailed}}
			if got := p.emitted(); !reflect.DeepEqual(got, want) {
				t.Errorf("events: got %+v, want %+v", got, want)
			}
		})
	}
}

// An entry that cannot be started has failed.
//
// Spec: HKS-005
func TestRunEntry_NotStarted(t *testing.T) {
	p := newProject(t)
	p.root = filepath.Join(p.root, "folder-that-does-not-exist")
	result := runOne(t, p, local("check", "echo ran"))
	wantStatus(t, result, StatusFailed)
	if !strings.Contains(result.Cause, "could not be started") || result.Exited || result.Signal != 0 {
		t.Errorf("result: got %+v, want the cause that the entry could not be started", result)
	}
	checkFailure(t, result.Failure(exit.Failed), exit.HookFailed, exit.Failed, "check", "pre-build", "could not be started")
	want := []output.Event{
		output.HookStarted{Place: place(), Point: "pre-build", Entry: "check", In: "local"},
		output.HookFinished{Place: place(), Point: "pre-build", Entry: "check", State: output.StateFailed, Status: output.HookFailed},
	}
	if got := p.emitted(); !reflect.DeepEqual(got, want) {
		t.Errorf("events: got %+v, want %+v", got, want)
	}
}

// HKS-009-1 and HKS-009-2 at the level of the package: when the timeout
// has passed, the entry is ended with every process that it started, and
// it is timed_out. The timeout of these entries passes when the entry
// has stated that it runs.
//
// Spec: HKS-009, HKS-014
func TestRunEntry_Timeout(t *testing.T) {
	tests := []struct {
		name string
		run  string
	}{
		{name: "one_process", run: "echo $$ >pids\necho ready\nexec sleep 600"},
		{name: "waits_for_ever_for_a_background_process", run: "echo $$ >>pids\n" + child + " &\nwait"},
		{name: "child_of_a_child", run: "echo $$ >>pids\nsh -c 'echo $$ >>pids; ./child & wait' &\nwait"},
		{name: "prints_without_end", run: "echo $$ >pids\necho ready\nwhile :; do echo more; done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			writeFile(t, p.path("child"), []byte("#!/bin/sh\n"+child+"\n"), 0o700)
			p.onLine("ready", p.byHand())
			entry := local("slow", tt.run)
			entry.Timeout = 5 * time.Second
			result := runOne(t, p, entry)
			wantStatus(t, result, StatusTimedOut)
			if result.Signal != syscall.SIGTERM || result.Exited || result.Timeout != entry.Timeout || result.Limit != "" {
				t.Errorf("result: got %+v, want the end by SIGTERM at the timeout of the entry", result)
			}
			if !slices.Equal(p.timeouts, []time.Duration{entry.Timeout}) {
				t.Errorf("timeouts that the run waited for: got %v, want the timeout of the entry, %s", p.timeouts, entry.Timeout)
			}
			// The run returns when the process group is gone.
			wantGone(t, p.pids("pids")...)
			checkFailure(t, result.Failure(exit.Failed), exit.HookTimedOut, exit.Failed, "slow", "pre-build", "timed_out", "timeout of 5s", "after "+spanOf(result.Duration))

			events := p.emitted()
			want := output.HookFinished{Place: place(), Point: "pre-build", Entry: "slow", State: output.StateFailed, Status: output.HookTimedOut}
			if finished, ok := events[len(events)-1].(output.HookFinished); !ok || finished != want {
				t.Errorf("last event: got %+v, want %+v", events[len(events)-1], want)
			}
		})
	}
}

// The timeout is measured on the clock: an entry with a short timeout
// that never ends is ended after it.
//
// Spec: HKS-009
func TestRunEntry_TimeoutOnTheClock(t *testing.T) {
	const timeout = 30 * time.Millisecond
	p := newProject(t)
	entry := local("slow", "exec sleep 600")
	entry.Timeout = timeout
	begun := time.Now()
	result := runOne(t, p, entry)
	wantStatus(t, result, StatusTimedOut)
	if took := time.Since(begun); took < timeout || result.Duration < timeout {
		t.Errorf("time of the run: got %s and the duration %s, want the timeout of %s or more", took, result.Duration, timeout)
	}
}

// HKS-014-4 at the level of the package: an entry that ignores SIGTERM
// receives SIGKILL after the kill delay, at its timeout and after a
// cancellation alike.
//
// Spec: HKS-014, HKS-009
func TestRunEntry_IgnoresTheTerminationSignal(t *testing.T) {
	const ignoring = "trap '' TERM\necho $$ >pids\necho ready\nsleep 600"
	tests := []struct {
		name string
		// cancelled states that a cancellation ends the entry, and not
		// its timeout.
		cancelled bool
		want      Status
	}{
		{name: "at_the_timeout", want: StatusTimedOut},
		{name: "after_a_cancellation", cancelled: true, want: StatusCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			ctx := t.Context()
			// The time is taken before the entry is ended, so that the
			// kill delay lies between it and the end of the run.
			var before time.Time
			p.onLine("ready", func() { before = time.Now() })
			if tt.cancelled {
				ctx = cancelOn(t, p, "ready")
			} else {
				p.onLine("ready", p.byHand())
			}
			r := p.runner()
			r.killDelay = testKillDelay
			result := r.RunEntry(ctx, PreBuild, local("stubborn", ignoring), known(p), place())
			took := time.Since(before)
			wantStatus(t, result, tt.want)
			if result.Signal != syscall.SIGKILL {
				t.Errorf("signal that ended the shell: got %d, want SIGKILL (%d), because it ignores SIGTERM", result.Signal, syscall.SIGKILL)
			}
			// SIGKILL is the only signal that ends the entry, and it is
			// sent after the kill delay.
			if took < testKillDelay {
				t.Errorf("time from the line ready to the end of the run: got %s, want the kill delay of %s or more", took, testKillDelay)
			}
			wantGone(t, p.pids("pids")...)
		})
	}
}

// The kill delay is 5s.
//
// Spec: HKS-014
func TestRunner_KillDelay(t *testing.T) {
	if killDelay != 5*time.Second {
		t.Errorf("kill delay: got %s, want 5s", killDelay)
	}
	if r := New(Options{}); r.killDelay != killDelay {
		t.Errorf("kill delay of a runner: got %s, want %s", r.killDelay, killDelay)
	}
}

// An entry that handles SIGTERM and ends by itself is ended all the
// same: it has the status of the reason for which it was signalled, and
// the result holds the exit status of its shell.
//
// Spec: HKS-014
func TestRunEntry_HandlesTheTerminationSignal(t *testing.T) {
	p := newProject(t)
	ctx := cancelOn(t, p, "ready")
	// The line "ready" comes from the child. Before the child runs its own
	// program it still has the trap of the shell, would take the SIGTERM
	// and live on.
	run := "trap 'echo cleaning-up; exit 7' TERM\nsh -c 'echo $$ >pids; echo ready; exec sleep 600' &\nwait"
	result := p.runner().RunEntry(ctx, PreBuild, local("tidy", run), known(p), place())
	wantStatus(t, result, StatusCancelled)
	if !result.Exited || result.ExitStatus != 7 || result.Signal != 0 {
		t.Errorf("result: got exited %t, the status %d and the signal %d, want the exit status 7 of the shell", result.Exited, result.ExitStatus, result.Signal)
	}
	// What the entry wrote while it was ended is not lost.
	if got, want := p.lines(), []string{"ready", "cleaning-up"}; !slices.Equal(got, want) {
		t.Errorf("output: got %q, want %q", got, want)
	}
	if failure := result.Failure(exit.Failed); failure != nil {
		t.Errorf("Failure of a cancelled entry: got %v, want none: the command reports the interruption", failure)
	}
	events := p.emitted()
	want := output.HookFinished{Place: place(), Point: "pre-build", Entry: "tidy", State: output.StateFailed, Status: output.HookCancelled}
	if finished, ok := events[len(events)-1].(output.HookFinished); !ok || finished != want {
		t.Errorf("last event: got %+v, want %+v", events[len(events)-1], want)
	}
	wantGone(t, p.pids("pids")...)
}

// A process that the entry left behind and that does not hold its output
// does not delay the entry and is not signalled.
//
// Spec: HKS-005, HKS-014
func TestRunEntry_ChildOutlivesTheEntry(t *testing.T) {
	p := newProject(t)
	result := runOne(t, p, local("starts-a-helper", "sleep 600 >/dev/null 2>&1 &\necho $! >pids\necho started"))
	wantStatus(t, result, StatusSucceeded)
	child := p.pids("pids")[0]
	if gone(child) {
		t.Errorf("process in the background of an entry that succeeded: got none, want it to run on")
	}
	endOwn(t, child)
}

// A process that the entry left behind and that holds its output keeps
// the output open: the entry has not ended, and its timeout ends the
// process.
//
// Spec: HKS-005, HKS-009
func TestRunEntry_ChildHoldsTheOutput(t *testing.T) {
	p := newProject(t)
	p.onLine("early", p.byHand())
	result := runOne(t, p, local("leaves-a-writer", "sh -c 'echo $$ >pids; echo early; exec sleep 600' &"))
	wantStatus(t, result, StatusTimedOut)
	if got, want := p.lines(), []string{"early"}; !slices.Equal(got, want) {
		t.Errorf("output: got %q, want %q", got, want)
	}
	wantGone(t, p.pids("pids")...)
}

// A process that left the group of the entry and holds its output
// survives the end of the entry. The run does not wait for it.
//
// Spec: HKS-014
func TestRunEntry_HolderOutsideTheGroup(t *testing.T) {
	if _, err := os.Stat("/usr/bin/setsid"); err != nil {
		t.Skipf("the utility setsid is not at /usr/bin/setsid: %v", err)
	}
	p := newProject(t)
	p.onLine("ready", p.byHand())
	run := "echo $$ >pids\n/usr/bin/setsid sh -c 'echo $$ >outside; echo ready; exec sleep 600' &\nwait"
	result := runOne(t, p, local("detaches", run))
	wantStatus(t, result, StatusTimedOut)
	wantGone(t, p.pids("pids")...)
	outside := p.pids("outside")[0]
	if gone(outside) {
		t.Errorf("process outside the group of the entry: got none, want it to run on: only the group is ended")
	}
	endOwn(t, outside)
}

// HKS-005-2 and HKS-011-1 at the level of the package: the entries of a
// hook point run one at a time in the order of the list, and an entry
// that fails stops the hook point at every hook point.
//
// Spec: HKS-005, HKS-011, HKS-016
func TestRunPoint(t *testing.T) {
	// Each entry notes that it runs and reports an entry that runs at
	// the same time.
	const noting = `if ! mkdir lock 2>/dev/null; then echo overlap >>log; fi; echo "$STARSHIFT_HOOK_NAME" >>log; rmdir lock`
	entries := func(point Point, second string) []Entry {
		return []Entry{
			local(string(point)+"[1]", noting),
			local("second", noting+"\n"+second),
			local(string(point)+"[3]", noting),
			local("fourth", noting),
		}
	}
	for _, point := range Points() {
		t.Run("all_succeed_at_"+string(point), func(t *testing.T) {
			p := newProject(t)
			result := p.runner().RunPoint(t.Context(), point, entries(point, "true"), known(p), place())
			want := []string{string(point) + "[1]", "second", string(point) + "[3]", "fourth"}
			if got := strings.Fields(string(p.read("log"))); !slices.Equal(got, want) {
				t.Errorf("entries that ran: got %q, want %q, one at a time", got, want)
			}
			if !result.Succeeded() || result.Point != point || len(result.Entries) != 4 {
				t.Fatalf("result: got %+v, want four entries that succeeded", result)
			}
			for i, entry := range result.Entries {
				if entry.Status != StatusSucceeded || entry.Entry != want[i] || entry.Point != point {
					t.Errorf("result of entry %d: got %+v, want %s succeeded", i+1, entry, want[i])
				}
			}
			if stopped, found := result.Stopped(); found {
				t.Errorf("Stopped: got %+v, want none", stopped)
			}
		})
		t.Run("second_fails_at_"+string(point), func(t *testing.T) {
			p := newProject(t)
			result := p.runner().RunPoint(t.Context(), point, entries(point, "exit 4"), known(p), place())
			if got, want := strings.Fields(string(p.read("log"))), []string{string(point) + "[1]", "second"}; !slices.Equal(got, want) {
				t.Errorf("entries that ran: got %q, want %q: the entries after the failing one do not run", got, want)
			}
			var statuses []Status
			for _, entry := range result.Entries {
				statuses = append(statuses, entry.Status)
			}
			if want := []Status{StatusSucceeded, StatusFailed, StatusNotRun, StatusNotRun}; !slices.Equal(statuses, want) {
				t.Fatalf("statuses: got %q, want %q", statuses, want)
			}
			if result.Succeeded() {
				t.Errorf("Succeeded: got true, want false")
			}
			stopped, found := result.Stopped()
			if !found || stopped.Entry != "second" || stopped.ExitStatus != 4 {
				t.Errorf("Stopped: got %+v and %t, want the entry second with the exit status 4", stopped, found)
			}
			last := result.Entries[3]
			if last.Entry != "fourth" || last.Point != point || last.In != InLocal || !last.Started.IsZero() || last.Duration != 0 {
				t.Errorf("result of an entry that did not run: got %+v, want its identifier and no times", last)
			}
			// An entry that did not run has no start, and its end states
			// that it did not run (HKS-016).
			var ends []string
			for _, event := range p.emitted() {
				switch e := event.(type) {
				case output.HookStarted:
					if e.Entry != string(point)+"[1]" && e.Entry != "second" {
						t.Errorf("event: got the start of %s, want none for an entry that did not run", e.Entry)
					}
				case output.HookFinished:
					ends = append(ends, e.Entry+":"+string(e.Status))
				}
			}
			if want := []string{string(point) + "[1]:succeeded", "second:failed", string(point) + "[3]:not_run", "fourth:not_run"}; !slices.Equal(ends, want) {
				t.Errorf("ends of the entries: got %q, want %q", ends, want)
			}
		})
	}
}

// HKS-001-2 at the level of the package: a hook point without entries
// does nothing and emits nothing.
//
// Spec: HKS-001
func TestRunPoint_NoEntries(t *testing.T) {
	p := newProject(t)
	result := p.runner().RunPoint(t.Context(), PreDeploy, nil, known(p), place())
	if !result.Succeeded() || result.Point != PreDeploy || len(result.Entries) != 0 {
		t.Errorf("result: got %+v, want a hook point that succeeded without entries", result)
	}
	if events := p.emitted(); len(events) != 0 {
		t.Errorf("events: got %+v, want none", events)
	}
}

// A cancellation between two entries: the entries that have not started
// do not run.
//
// Spec: HKS-014, HKS-011
func TestRunPoint_CancelledBetweenTwoEntries(t *testing.T) {
	p := newProject(t)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	p.watch(func(event output.Event) {
		if finished, ok := event.(output.HookFinished); ok && finished.Entry == "first" {
			cancel(&stop.EndError{Signal: stop.Interrupt})
		}
	})
	entries := []Entry{local("first", "echo first >>log"), local("second", "echo second >>log"), local("third", "echo third >>log")}
	result := p.runner().RunPoint(ctx, PreDeploy, entries, known(p), place())
	var statuses []Status
	for _, entry := range result.Entries {
		statuses = append(statuses, entry.Status)
	}
	if want := []Status{StatusSucceeded, StatusNotRun, StatusNotRun}; !slices.Equal(statuses, want) {
		t.Fatalf("statuses: got %q, want %q", statuses, want)
	}
	if got, want := strings.Fields(string(p.read("log"))), []string{"first"}; !slices.Equal(got, want) {
		t.Errorf("entries that ran: got %q, want %q", got, want)
	}
	if result.Succeeded() {
		t.Errorf("Succeeded: got true, want false: the hook point is not complete")
	}
	if stopped, found := result.Stopped(); found {
		t.Errorf("Stopped: got %+v, want none: no entry stopped the hook point", stopped)
	}
}

// HKS-014-1 at the level of the package: a cancellation while an entry
// runs ends the entry with the processes that it started. The entry is
// cancelled, and no further entry of the hook point runs.
//
// Spec: HKS-014
func TestRunPoint_CancelledDuringAnEntry(t *testing.T) {
	tests := []struct {
		name   string
		reason error
	}{
		{name: "signal", reason: &stop.EndError{Signal: stop.Interrupt}},
		{name: "limit_of_the_invocation", reason: &stop.EndError{Limit: time.Minute, LimitText: "1m"}},
		{name: "cancellation_without_a_reason"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			p.onLine("ready", func() { cancel(tt.reason) })
			entries := []Entry{
				local("first", "echo first >>log"),
				local("second", "echo $$ >>pids\n"+child+" &\nwait\necho after-the-wait >>log"),
				local("third", "echo third >>log"),
			}
			result := p.runner().RunPoint(ctx, PreDeploy, entries, known(p), place())
			var statuses []Status
			for _, entry := range result.Entries {
				statuses = append(statuses, entry.Status)
			}
			if want := []Status{StatusSucceeded, StatusCancelled, StatusNotRun}; !slices.Equal(statuses, want) {
				t.Fatalf("statuses: got %q, want %q", statuses, want)
			}
			if second := result.Entries[1]; second.Signal != syscall.SIGTERM || second.Exited {
				t.Errorf("result of the cancelled entry: got %+v, want the end by SIGTERM", second)
			}
			if got, want := strings.Fields(string(p.read("log"))), []string{"first"}; !slices.Equal(got, want) {
				t.Errorf("entries that ran to their end: got %q, want %q", got, want)
			}
			wantGone(t, p.pids("pids")...)
			if stopped, found := result.Stopped(); !found || stopped.Entry != "second" {
				t.Errorf("Stopped: got %+v and %t, want the entry second", stopped, found)
			}
		})
	}
}

// An entry that has not started when the context has ended does not run.
//
// Spec: HKS-014, HKS-013
func TestRunEntry_ContextEnded(t *testing.T) {
	limited, release := context.WithTimeoutCause(t.Context(), time.Nanosecond, errors.New("the limit of 5m for the hook points on-failure and finally"))
	defer release()
	<-limited.Done()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, ctx := range map[string]context.Context{"deadline": limited, "cancellation": cancelled} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			result := p.runner().RunEntry(ctx, Finally, local("notify", "echo ran >ran"), known(p), place()) //nolint:contextcheck // The list of processes of a run that stands has a limit of its own.
			wantStatus(t, result, StatusNotRun)
			want := []output.Event{output.HookFinished{Place: place(), Point: "finally", Entry: "notify", State: output.StateFailed, Status: output.HookNotRun}}
			if got := p.emitted(); p.exists("ran") || !reflect.DeepEqual(got, want) {
				t.Errorf("an entry after the end of the context: got a run or the events %+v, want no run and %+v", got, want)
			}
		})
	}
}

// The status of an entry that the end of the context ended: cancelled
// where the work of the invocation ended, by a signal or at the limit of
// --timeout, and after any other cancellation; timed_out at another
// deadline, whose cause names the limit.
//
// Spec: HKS-014, HKS-013, CLI-009
func TestEndedWith(t *testing.T) {
	passed := func(cause error) context.Context {
		ctx, release := context.WithTimeoutCause(t.Context(), time.Nanosecond, cause)
		t.Cleanup(release)
		<-ctx.Done()
		return ctx
	}
	cancelledWith := func(cause error) context.Context {
		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(cause)
		return ctx
	}
	limited, release := stop.WithTimeout(t.Context(), time.Nanosecond, "1ns")
	defer release()
	<-limited.Done()
	// A step below the work of the invocation, with a deadline of its
	// own that has not passed.
	below, releaseBelow := context.WithTimeout(cancelledWith(&stop.EndError{Signal: stop.Interrupt}), time.Hour)
	defer releaseBelow()

	tests := []struct {
		name string
		// ended returns the context that has ended.
		ended func() context.Context
		want  Status
		limit string
	}{
		{name: "signal", ended: func() context.Context { return cancelledWith(&stop.EndError{Signal: stop.Terminate}) }, want: StatusCancelled},
		{name: "signal_above_a_deadline", ended: func() context.Context { return below }, want: StatusCancelled},
		{name: "limit_of_the_invocation", ended: func() context.Context { return limited }, want: StatusCancelled},
		{name: "cancellation_without_a_reason", ended: func() context.Context { return cancelledWith(nil) }, want: StatusCancelled},
		{
			name:  "cancellation_with_another_reason",
			ended: func() context.Context { return cancelledWith(errors.New("another step failed")) }, want: StatusCancelled,
		},
		{
			name: "limit_with_a_name",
			ended: func() context.Context {
				return passed(errors.New("the limit of 5m for the hook points on-failure and finally"))
			},
			want: StatusTimedOut, limit: "the limit of 5m for the hook points on-failure and finally",
		},
		{name: "limit_without_a_name", ended: func() context.Context { return passed(nil) }, want: StatusTimedOut, limit: "a time limit of the operation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, limit := endedWith(tt.ended())
			if status != tt.want || limit != tt.limit {
				t.Errorf("endedWith: got %s and the limit %q, want %s and %q", status, limit, tt.want, tt.limit)
			}
		})
	}
}

// A deadline of the caller that passes while an entry runs ends the
// entry as its own timeout does. The entry is timed_out, and the error
// names the limit that applied.
//
// Spec: HKS-013, HKS-014
func TestRunEntry_DeadlineOfTheCaller(t *testing.T) {
	p := newProject(t)
	ctx := &handContext{done: make(chan struct{})}
	p.onLine("ready", func() { close(ctx.done) })
	entry := local("notify", "echo $$ >pids\necho ready\nexec sleep 600")
	entry.Timeout = time.Minute
	result := p.runner().RunEntry(ctx, Finally, entry, known(p), place())
	wantStatus(t, result, StatusTimedOut)
	if result.Limit != "a time limit of the operation" || result.Signal != syscall.SIGTERM {
		t.Errorf("result: got the limit %q and the signal %d, want a time limit of the operation and SIGTERM", result.Limit, result.Signal)
	}
	wantGone(t, p.pids("pids")...)
	checkFailure(t, result.Failure(exit.Failed), exit.HookTimedOut, exit.Failed,
		"notify", "finally", "timed_out", "a time limit of the operation", "before its timeout of 1m")
}

// handContext is a context whose deadline passes when the test closes
// done. It carries no value.
type handContext struct {
	done chan struct{}
}

func (c *handContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c *handContext) Value(any) any { return nil }

func (c *handContext) Done() <-chan struct{} { return c.done }

func (c *handContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// HKS-014-2 at the level of the package: when the invocation ends at
// once, a running entry is killed with every process that it started,
// without the kill delay, and no further entry runs.
//
// Spec: HKS-014, CLI-033
func TestRunPoint_InvocationEndsAtOnce(t *testing.T) {
	p := newProject(t)
	invocation, control := stop.NewContext(t.Context())
	ctx, cancel := context.WithCancelCause(invocation)
	defer cancel(nil)
	p.onLine("ready", func() {
		// The first signal ends the work, and the second one the
		// invocation.
		cancel(&stop.EndError{Signal: stop.Interrupt})
		control.EndAtOnce()
	})
	// Only the end at once ends the entry: no test waits for the kill
	// delay of this runner.
	r := p.runner()
	entries := []Entry{
		local("stubborn", "trap '' TERM\nsleep 600 &\necho $! >>pids\necho $$ >>pids\necho ready\nwait"),
		local("later", "echo ran >ran"),
	}
	result := r.RunPoint(ctx, Finally, entries, known(p), place())
	if got, want := []Status{result.Entries[0].Status, result.Entries[1].Status}, []Status{StatusCancelled, StatusNotRun}; !slices.Equal(got, want) {
		t.Fatalf("statuses: got %q, want %q", got, want)
	}
	if result.Entries[0].Signal != syscall.SIGKILL {
		t.Errorf("signal that ended the shell: got %d, want SIGKILL (%d)", result.Entries[0].Signal, syscall.SIGKILL)
	}
	wantGone(t, p.pids("pids")...)
	if p.exists("ran") {
		t.Errorf("entry after the end at once: got a run, want none")
	}

	// Nothing is started afterwards, also for work that outlives the
	// context of the work.
	late := r.RunEntry(context.WithoutCancel(ctx), Finally, local("late", "echo ran >ran"), known(p), place())
	wantStatus(t, late, StatusNotRun)
	if p.exists("ran") {
		t.Errorf("entry that was started after the end at once: got a run, want none")
	}
}

// silentContext is a context that has ended when the test says so and
// that never tells: its channel is never closed. The Runner then does not
// end an entry because of it.
type silentContext struct {
	ended atomic.Bool
}

func (c *silentContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c *silentContext) Value(any) any { return nil }

func (c *silentContext) Done() <-chan struct{} { return nil }

func (c *silentContext) Err() error {
	if c.ended.Load() {
		return context.Canceled
	}
	return nil
}

// An entry whose shell a signal ended when the context had ended is
// cancelled, also when the Runner did not send the signal: the end at
// once of the invocation kills an entry before the Runner ends it.
//
// Spec: HKS-014
func TestRunEntry_SignalAfterTheEndOfTheContext(t *testing.T) {
	tests := []struct {
		name   string
		run    string
		want   Status
		signal syscall.Signal
	}{
		{name: "ended_by_a_signal", run: "echo ready\nkill -KILL $$", want: StatusCancelled, signal: syscall.SIGKILL},
		// An entry that ran to its end has its own result.
		{name: "ended_with_the_status_0", run: "echo ready", want: StatusSucceeded},
		{name: "ended_with_another_status", run: "echo ready\nexit 3", want: StatusFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			ctx := &silentContext{}
			p.onLine("ready", func() { ctx.ended.Store(true) })
			result := p.runner().RunEntry(ctx, PreDeploy, local("check", tt.run), known(p), place())
			wantStatus(t, result, tt.want)
			if result.Signal != tt.signal {
				t.Errorf("signal that ended the shell: got %d, want %d", result.Signal, tt.signal)
			}
		})
	}
}

// An entry that has ended is no child of the invocation any more: the
// end at once does not reach a process that the entry left behind.
//
// Spec: HKS-014, CLI-033
func TestRunEntry_LeftBehindIsNotEndedAtOnce(t *testing.T) {
	p := newProject(t)
	ctx, control := stop.NewContext(t.Context())
	result := p.runner().RunEntry(ctx, PreBuild, local("starts-a-helper", "sleep 600 >/dev/null 2>&1 &\necho $! >pids"), known(p), place())
	wantStatus(t, result, StatusSucceeded)
	control.EndAtOnce()
	child := p.pids("pids")[0]
	if gone(child) {
		t.Errorf("process that an entry left behind, after the end at once: got none, want it to run on")
	}
	endOwn(t, child)
}
