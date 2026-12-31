package secret

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/stop"
)

// commandOf returns the definition of a secret with a command.
func commandOf(name, text string) Definition {
	return Definition{Name: name, Kind: SourceCommand, Source: text}
}

// Spec: SCT-004, SCT-006
func TestResolve_Command_Output(t *testing.T) {
	tests := []struct {
		name    string
		command string
		format  Format
		want    string
	}{
		// SCT-004-1.
		{name: "printed_text", command: "printf 'p4ss w0rd'", want: "p4ss w0rd"},
		// SCT-006-1.
		{name: "one_line_feed_is_removed", command: "echo hunter2", want: "hunter2"},
		// SCT-006-3.
		{name: "second_line_feed_is_kept", command: `printf 'value\n\n'`, want: "value\n"},
		{name: "carriage_return_and_line_feed_are_removed", command: `printf 'value\r\n'`, want: "value"},
		{name: "carriage_return_alone_is_kept", command: `printf 'value\r'`, want: "value\r"},
		{name: "nothing_else_is_trimmed", command: `printf '  value \t\n'`, want: "  value \t"},
		{name: "leading_line_feed_is_kept", command: `printf '\nvalue\n'`, want: "\nvalue"},
		{name: "binary_keeps_the_line_feed", command: "echo hunter2", format: FormatBinary, want: "hunter2\n"},
		{name: "several_lines", command: `printf 'one\ntwo\nthree\n'`, want: "one\ntwo\nthree"},
		{name: "standard_error_is_no_part_of_the_value", command: "echo noise-on-standard-error >&2; printf value-on-standard-output", want: "value-on-standard-output"},
		{name: "written_in_parts", command: "printf first-; sleep 0.05; printf second", want: "first-second"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			definition := commandOf("db_password", tt.command)
			definition.Format = tt.format
			wantValue(t, p.resolver(definition), "db_password", []byte(tt.want))
		})
	}
}

// The command string is the one operand of the shell after "-c" and
// "--": the shell receives no further argument and no option, and the
// string reaches it as the configuration writes it. A string that begins
// with "-" is therefore the command, and the shell reads no part of it
// as its own options (SCT-004-8).
//
// Spec: SCT-004, SEC-015, SEC-016
func TestResolve_Command_TextUnchanged(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    string
	}{
		{name: "no_further_argument", command: `printf '%s:%s' "$#" "$0"`, want: "0:" + shell},
		{name: "expansion_by_the_shell", command: `printf '%s' "$HOME"`, want: "HOME-OF-THE-TEST"},
		{name: "default_of_an_unset_variable", command: `printf '%s' "${NOT_SET_ANYWHERE:-default}"`, want: "default"},
		{name: "quotes_and_a_substitution", command: `printf '%s|%s' 'a "b" $c' "$(printf '%s' "it's")"`, want: `a "b" $c|it's`},
		{name: "several_lines_and_a_pipe", command: "printf 'one two' |\n  tr ' ' '-'\nprintf '!'", want: "one-two!"},
		{name: "begins_with_a_dash", command: "-starshift-no-such-program 2>/dev/null; printf ran", want: "ran"},
		{name: "begins_with_letters_of_shell_options", command: "-eu 2>/dev/null; printf ran", want: "ran"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.set("HOME", "HOME-OF-THE-TEST")
			wantValue(t, p.resolver(commandOf("db_password", tt.command)), "db_password", []byte(tt.want))
		})
	}
}

// Spec: SCT-004
func TestResolve_Command_WorkingDirectory(t *testing.T) {
	p := newProject(t)
	root, err := filepath.EvalSymlinks(p.root)
	if err != nil {
		t.Fatalf("resolve the project root: got error %v, want none", err)
	}
	wantValue(t, p.resolver(commandOf("where", "pwd -P")), "where", []byte(root))
}

// SCT-004-2: the standard input is the null device, so a command that
// reads meets the end of the input at once.
//
// Spec: SCT-004
func TestResolve_Command_NoInput(t *testing.T) {
	p := newProject(t)
	r := p.resolver(
		commandOf("asks", `read answer && printf '%s' "$answer"`),
		commandOf("copies", `cat; printf '<end>'`),
	)
	started := time.Now()
	wantFailure(t, r, "asks", exit.SecretCommandFailed, "the command read answer", "exit status 1")
	wantValue(t, r, "copies", []byte("<end>"))
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("time of two commands that read their input: got %s, want commands that do not wait", took)
	}
}

// The command has no terminal: it leads a new session and a process
// group of its own.
//
// Spec: SCT-004
func TestResolve_Command_NoTerminal(t *testing.T) {
	p := newProject(t)
	r := p.resolver(
		commandOf("terminal", `if (: </dev/tty) 2>/dev/null; then printf terminal; else printf none; fi`),
		commandOf("session", `ps -o pid= -o pgid= -o sid= -p $$`),
	)
	wantValue(t, r, "terminal", []byte("none"))

	value, failure := resolveOne(t, r, "session")
	if failure != nil {
		t.Skipf("the program ps does not print the session of a process here: %v", failure)
	}
	fields := strings.Fields(string(value.Reveal()))
	if len(fields) != 3 {
		t.Fatalf("output of ps: got %q, want the process, its group and its session", fields)
	}
	if fields[0] != fields[1] || fields[0] != fields[2] {
		t.Errorf("process, group and session of the command: got %v, want three equal identifiers: the shell leads a session and a group of its own", fields)
	}
	if fields[2] == strconv.Itoa(syscall.Getpid()) || fields[1] == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("group and session of the command: got those of the test (%v), want its own", fields)
	}
}

// Spec: SCT-004, SCT-014
func TestResolve_Command_Failures(t *testing.T) {
	tests := []struct {
		name     string
		command  string
		code     exit.Code
		mentions []string
	}{
		{name: "status_1", command: "exit 1", code: exit.SecretCommandFailed, mentions: []string{"the command exit 1", "exit status 1", "secrets check --show-command-output db_password"}},
		{name: "status_3_after_output", command: "printf partial-output; exit 3", code: exit.SecretCommandFailed, mentions: []string{"exit status 3"}},
		{name: "status_255", command: "exit 255", code: exit.SecretCommandFailed, mentions: []string{"exit status 255"}},
		{name: "program_not_found", command: "program-that-does-not-exist-anywhere", code: exit.SecretCommandFailed, mentions: []string{"exit status 127"}},
		{name: "syntax_error", command: "if then", code: exit.SecretCommandFailed, mentions: []string{"the command if then", "exit status"}},
		{name: "ended_by_a_signal", command: "kill -KILL $$", code: exit.SecretCommandFailed, mentions: []string{"signal 9"}},
		// SCT-006-4.
		{name: "prints_nothing", command: "true", code: exit.SecretEmpty, mentions: []string{"the command true", "zero bytes"}},
		{name: "prints_a_line_feed_only", command: "echo", code: exit.SecretEmpty, mentions: []string{"the command echo"}},
		{name: "prints_more_than_the_limit", command: "head -c 1048577 /dev/zero", code: exit.SecretTooLarge, mentions: []string{"the command head -c 1048577 /dev/zero", "1 MiB"}},
		{name: "prints_without_end", command: "while :; do printf '%1024s' x; done", code: exit.SecretTooLarge, mentions: []string{"1 MiB"}},
		{name: "prints_bytes_that_are_no_text", command: `printf '\377\376'`, code: exit.SecretValueInvalid, mentions: []string{"UTF-8", "format: binary"}},
		{name: "prints_a_nul_byte", command: `printf 'a\000b'`, code: exit.SecretValueInvalid, mentions: []string{"NUL", "format: binary"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			definition := commandOf("db_password", tt.command)
			definition.Timeout = 20 * time.Second
			started := time.Now()
			wantFailure(t, p.resolver(definition), "db_password", tt.code, tt.mentions...)
			if took := time.Since(started); took > 10*time.Second {
				t.Errorf("time of the failed command: got %s, want an end without the timeout", took)
			}
		})
	}
}

// Exactly 1 MiB of output is taken as the content.
//
// Spec: SCT-004
func TestRunCommand_OutputAtTheLimit(t *testing.T) {
	p := newProject(t)
	definition := commandOf("large", "head -c 1048576 /dev/zero | tr '\\000' 'x'")
	content, failed, err := p.resolver(definition).runCommand(t.Context(), definition)
	if failed != nil || err != nil {
		t.Fatalf("a command that prints exactly 1 MiB: got the fault %v and the error %v, want its output", failed, err)
	}
	if len(content) != maxContent || bytes.Count(content, []byte("x")) != maxContent {
		t.Errorf("content: got %d bytes, want %d bytes of the output", len(content), maxContent)
	}
}

// A command that cannot be started is a failed command.
//
// Spec: SCT-004
func TestResolve_Command_NotStarted(t *testing.T) {
	p := newProject(t)
	p.root = filepath.Join(p.root, "folder-that-does-not-exist")
	wantFailure(t, p.resolver(commandOf("db_password", "printf value")), "db_password", exit.SecretCommandFailed,
		"the command printf value", "could not be started")
}

// SCT-004-3 and SCT-014-1: the error of a failed command names the
// secret, the kind of source, the command string and the status, and
// nothing that the command wrote.
//
// Spec: SCT-004, SCT-014
func TestResolve_Command_ErrorHoldsNoOutput(t *testing.T) {
	tests := []struct {
		name     string
		script   string
		timeout  time.Duration
		code     exit.Code
		mentions []string
		absent   []string
	}{
		{
			name:     "standard_error_of_a_failed_command",
			script:   "echo 'token expired for key-7c41d9' >&2\nexit 3",
			timeout:  time.Minute,
			code:     exit.SecretCommandFailed,
			mentions: []string{"the command ", "exit status 3", "secrets check --show-command-output"},
			absent:   []string{"token expired", "key-7c41d9"},
		},
		{
			name:     "both_streams_of_a_failed_command",
			script:   "echo 'permission denied for path prod/db' >&2\nprintf 'half-a-value-51d0'\nexit 1",
			timeout:  time.Minute,
			code:     exit.SecretCommandFailed,
			mentions: []string{"exit status 1"},
			absent:   []string{"permission denied", "prod/db", "half-a-value-51d0"},
		},
		{
			name:     "output_of_a_command_that_timed_out",
			script:   "echo 'waiting for the store at store.test' >&2\nprintf 'half-a-value-51d0'\nexec sleep 30",
			timeout:  500 * time.Millisecond,
			code:     exit.SecretCommandTimeout,
			mentions: []string{"timeout of 500ms"},
			absent:   []string{"waiting for the store", "store.test", "half-a-value-51d0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			p.script(tt.script)
			definition := commandOf("db_password", "fetch-secret")
			definition.Timeout = tt.timeout
			r := p.resolver(definition)
			failure := failureOf(t, r, "db_password", tt.code, append(tt.mentions, "the command fetch-secret")...)
			all := renderings(failure)
			for _, text := range tt.absent {
				if strings.Contains(all, text) {
					t.Errorf("error %s: got %q of the output of the command in it, want nothing that the command wrote", failure.Code, text)
				}
			}
			if _, resolved := r.Value("db_password"); resolved {
				t.Errorf("Value(db_password) after a failure: got a value, want none: what was captured is discarded")
			}
		})
	}
}

// SCT-004-5, with a shorter timeout: the command is ended when its
// timeout has passed, and no process that it started remains.
//
// Spec: SCT-004
func TestResolve_Command_Timeout(t *testing.T) {
	tests := []struct {
		name   string
		script string
		// pids is the number of processes whose end the test checks.
		pids int
		// slow is true where a process ends by SIGKILL only.
		slow bool
	}{
		{name: "one_process", script: "echo $$ >\"$PIDS\"\nexec sleep 30", pids: 1},
		{name: "children_in_the_background", script: "sleep 30 &\necho $! >>\"$PIDS\"\nsleep 30 &\necho $! >>\"$PIDS\"\necho $$ >>\"$PIDS\"\nwait", pids: 3},
		{
			name:   "child_of_a_child",
			script: "(sleep 30 & echo $! >>\"$PIDS\"; wait) &\necho $! >>\"$PIDS\"\necho $$ >>\"$PIDS\"\nsleep 30",
			pids:   3,
		},
		{
			name:   "ignores_the_first_signal",
			script: "trap '' TERM\necho $$ >\"$PIDS\"\nwhile :; do sleep 0.05; done",
			pids:   1,
			slow:   true,
		},
		{
			name:   "child_ignores_the_first_signal_and_the_shell_does_not",
			script: "(trap '' TERM; echo started >\"$PIDS.ready\"; while :; do sleep 0.05; done) &\necho $! >>\"$PIDS\"\necho $$ >>\"$PIDS\"\nwhile [ ! -e \"$PIDS.ready\" ]; do sleep 0.01; done\nexec sleep 30",
			pids:   2,
			slow:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			pids := filepath.Join(p.home, "pids")
			p.set("PIDS", pids)
			p.script(tt.script)
			definition := commandOf("db_password", "fetch-secret")
			definition.Timeout = time.Second
			definition.PassEnvironment = []string{"PIDS"}
			r := p.resolver(definition)

			started := time.Now()
			wantFailure(t, r, "db_password", exit.SecretCommandTimeout,
				"the command fetch-secret", "timeout of 1s", "secrets check --show-command-output db_password")
			took := time.Since(started)
			if took < definition.Timeout {
				t.Errorf("time of the resolution: got %s, want the timeout of %s or more", took, definition.Timeout)
			}
			if limit := definition.Timeout + testKillDelay + 5*time.Second; took > limit {
				t.Errorf("time of the resolution: got %s, want less than %s", took, limit)
			}
			if tt.slow && took < definition.Timeout+testKillDelay {
				t.Errorf("time of the resolution: got %s, want the timeout and the kill delay (%s), because a process ignored the first signal",
					took, definition.Timeout+testKillDelay)
			}
			// The resolution returns when the process group is gone.
			waitGone(t, readPids(t, pids, tt.pids)...)
		})
	}
}

// A process that the command left behind and that holds its standard
// output keeps the output open: the command has not ended, and the
// timeout ends the process.
//
// Spec: SCT-004
func TestResolve_Command_ChildHoldsTheOutput(t *testing.T) {
	p := newProject(t)
	pids := filepath.Join(p.home, "pids")
	p.set("PIDS", pids)
	p.script("(sleep 30; echo late) &\necho $! >\"$PIDS\"\nprintf early")
	definition := commandOf("db_password", "fetch-secret")
	definition.Timeout = time.Second
	definition.PassEnvironment = []string{"PIDS"}
	wantFailure(t, p.resolver(definition), "db_password", exit.SecretCommandTimeout, "timeout of 1s")
	waitGone(t, readPids(t, pids, 1)...)
}

// A process that the command left behind and that does not hold its
// standard output does not delay the value. A command that ended by
// itself is not signalled.
//
// Spec: SCT-004
func TestResolve_Command_ChildOutlivesTheCommand(t *testing.T) {
	p := newProject(t)
	pids := filepath.Join(p.home, "pids")
	p.set("PIDS", pids)
	p.script("sleep 30 >/dev/null 2>&1 &\necho $! >\"$PIDS\"\nprintf value-with-an-agent")
	definition := commandOf("db_password", "fetch-secret")
	definition.Timeout = 20 * time.Second
	definition.PassEnvironment = []string{"PIDS"}

	started := time.Now()
	wantValue(t, p.resolver(definition), "db_password", []byte("value-with-an-agent"))
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("time of the resolution: got %s, want a value without waiting for the process in the background", took)
	}
	child := readPids(t, pids, 1)[0]
	if gone(child) {
		t.Errorf("process in the background of a command that succeeded: got none, want it to run on")
	}
	if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
		t.Errorf("end the process in the background: got error %v, want none", err)
	}
	waitGone(t, child)
}

// A command that writes more than the limit is ended at once, with the
// processes that it started.
//
// Spec: SCT-004
func TestResolve_Command_TooLargeEndsTheCommand(t *testing.T) {
	p := newProject(t)
	pids := filepath.Join(p.home, "pids")
	p.set("PIDS", pids)
	p.script("echo $$ >\"$PIDS\"\nwhile :; do printf '%4096s' x; done")
	definition := commandOf("db_password", "fetch-secret")
	definition.Timeout = 20 * time.Second
	definition.PassEnvironment = []string{"PIDS"}
	started := time.Now()
	wantFailure(t, p.resolver(definition), "db_password", exit.SecretTooLarge)
	if took := time.Since(started); took > 10*time.Second {
		t.Errorf("time of the resolution: got %s, want an end without the timeout", took)
	}
	waitGone(t, readPids(t, pids, 1)...)
}

// The deadline of the caller ends a command before its own timeout, and
// the error names the limit that applied where the caller states it.
//
// Spec: SCT-004, SCT-013
func TestResolve_Command_DeadlineOfTheCaller(t *testing.T) {
	tests := []struct {
		name  string
		cause error
		want  string
	}{
		{name: "limit_without_a_name", want: "a time limit of the operation"},
		{name: "limit_with_a_name", cause: errors.New("the limit of 30s for the hook points after an interruption"), want: "the limit of 30s for the hook points after an interruption"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProject(t)
			pids := filepath.Join(p.home, "pids")
			p.set("PIDS", pids)
			p.script("echo $$ >\"$PIDS\"\nexec sleep 30")
			slow := commandOf("slow", "fetch-secret")
			slow.Timeout = 10 * time.Minute
			slow.PassEnvironment = []string{"PIDS"}
			r := p.resolver(slow, commandOf("later", "printf never-run"))

			ctx, cancel := context.WithTimeoutCause(t.Context(), time.Second, tt.cause)
			defer cancel()
			report, err := r.Resolve(ctx, "slow", "later")
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("Resolve: got error %v, want the deadline of the caller, because the secret later was not resolved", err)
			}
			if len(report.Failures) != 1 || !slices.Equal(report.Failures[0].Secrets, []string{"slow"}) {
				t.Fatalf("failures: got %+v, want one for the secret slow", report.Failures)
			}
			checkFailure(t, report.Failures[0].Err, exit.SecretCommandTimeout, "slow", "the command fetch-secret", tt.want, "timeout of 10m")
			waitGone(t, readPids(t, pids, 1)...)

			// The failure is final, and the secret that was not reached
			// can still be resolved.
			again, err := r.Resolve(t.Context(), "slow", "later")
			if err != nil || len(again.Failures) != 1 || again.Failures[0].Err.Code != exit.SecretCommandTimeout {
				t.Errorf("Resolve again: got %+v, %v, want the same failure of slow and no error", again.Failures, err)
			}
			if value, resolved := r.Value("later"); !resolved || string(value.Reveal()) != "never-run" {
				t.Errorf("Value(later): got resolved %t, want the value of its command", resolved)
			}
			if got := len(readPids(t, pids, 1)); got != 1 {
				t.Errorf("runs of the command of slow: got %d, want 1", got)
			}
		})
	}
}

// The cancellation of the caller ends a command with its children. The
// secret then counts as not resolved, and a later call reads its source
// again.
//
// Spec: SCT-004, SCT-011
func TestResolve_Command_Cancelled(t *testing.T) {
	p := newProject(t)
	pids := filepath.Join(p.home, "pids")
	release := filepath.Join(p.home, "release")
	p.set("PIDS", pids)
	p.set("RELEASE", release)
	p.script("sleep 30 >/dev/null 2>&1 &\necho $! >>\"$PIDS\"\necho $$ >>\"$PIDS\"\nif [ -e \"$RELEASE\" ]; then printf value-of-the-second-run; exit 0; fi\nwait")
	definition := commandOf("db_password", "fetch-secret")
	definition.Timeout = 10 * time.Minute
	definition.PassEnvironment = []string{"PIDS", "RELEASE"}
	r := p.resolver(definition)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var report Report
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		report, err = r.Resolve(ctx, "db_password")
	}()
	first := readPids(t, pids, 2)
	cancel()
	<-done
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Resolve: got error %v, want the cancellation", err)
	}
	if len(report.Failures) != 0 {
		t.Errorf("failures: got %+v, want none: the secret is not resolved", report.Failures)
	}
	if _, resolved := r.Value("db_password"); resolved {
		t.Errorf("Value(db_password) after the cancellation: got a value, want none")
	}
	waitGone(t, first...)

	writeFile(t, release, nil, 0o600)
	wantValue(t, r, "db_password", []byte("value-of-the-second-run"))
	// The second run left its child in the background.
	all := readPids(t, pids, 4)
	for _, pid := range all[2:] {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// A secret command is a child process of the invocation: when the
// invocation ends at once, the command is killed with every process that
// it started, without the kill delay, also where it ignores SIGTERM.
//
// Spec: SCT-004, CLI-033
func TestResolve_Command_InvocationEndsAtOnce(t *testing.T) {
	p := newProject(t)
	pids := filepath.Join(p.home, "pids")
	p.set("PIDS", pids)
	p.script("trap '' TERM\nsleep 30 >/dev/null 2>&1 &\necho $! >>\"$PIDS\"\necho $$ >>\"$PIDS\"\nwait")
	definition := commandOf("db_password", "fetch-secret")
	definition.Timeout = 10 * time.Minute
	definition.PassEnvironment = []string{"PIDS"}
	r := p.resolver(definition)
	// Only the end at once ends the command: no test waits for this
	// kill delay.
	r.killDelay = time.Hour

	ctx, control := stop.NewContext(t.Context())
	var report Report
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		report, err = r.Resolve(ctx, "db_password")
	}()
	started := readPids(t, pids, 2)
	control.EndAtOnce()
	<-done
	if err != nil || len(report.Failures) != 1 {
		t.Fatalf("Resolve: got %+v and the error %v, want one failure of the command that was killed", report.Failures, err)
	}
	checkFailure(t, report.Failures[0].Err, exit.SecretCommandFailed, "db_password", "the command fetch-secret", "signal 9")
	waitGone(t, started...)

	// Nothing is started afterwards.
	later := commandOf("later", "fetch-secret")
	later.PassEnvironment = []string{"PIDS"}
	again := p.resolver(later)
	if report, err := again.Resolve(ctx, "later"); err != nil || len(report.Failures) != 1 {
		t.Errorf("Resolve after the end at once: got %+v and the error %v, want a command that was not started", report.Failures, err)
	}
	if got := len(readPids(t, pids, 2)); got != 2 {
		t.Errorf("processes that the commands started: got %d, want the 2 of the first command", got)
	}
}

// A context that has ended starts no command and reads nothing.
//
// Spec: SCT-011
func TestResolve_ContextEnded(t *testing.T) {
	p := newProject(t)
	marker := filepath.Join(p.home, "ran")
	p.set("MARKER", marker)
	p.set("API_KEY", "value-of-a-variable")
	p.write("key", []byte("value-of-a-file"), 0o600)
	command := commandOf("c", `echo ran >>"$MARKER"; printf value`)
	command.PassEnvironment = []string{"MARKER"}
	r := p.resolver(command,
		Definition{Name: "v", Kind: SourceEnvironment, Source: "API_KEY"},
		Definition{Name: "f", Kind: SourceFile, Source: "key"},
	)
	report, err := r.Resolve(cancelled(t), "c", "v", "f")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Resolve: got error %v, want the cancellation", err)
	}
	if len(report.Failures) != 0 || len(report.Unfiltered) != 0 {
		t.Errorf("report: got %+v, want an empty one", report)
	}
	for _, name := range []string{"c", "v", "f"} {
		if _, resolved := r.Value(name); resolved {
			t.Errorf("Value(%s): got a value, want none", name)
		}
	}
	if ran := lines(t, marker); len(ran) != 0 {
		t.Errorf("runs of the command: got %d, want none", len(ran))
	}
	if slices.Contains(p.lookedUp(), "API_KEY") {
		t.Errorf("lookups: got one of API_KEY, want none")
	}
}

// One command runs at a time, in the order of the secrets in the
// configuration, whatever the order of the names and however many calls
// resolve at the same time.
//
// Spec: SCT-004
func TestResolve_Command_OneAtATime(t *testing.T) {
	p := newProject(t)
	log := filepath.Join(p.home, "log")
	lock := filepath.Join(p.home, "lock")
	p.set("LOG", log)
	p.set("LOCK", lock)
	p.script(`if ! mkdir "$LOCK" 2>/dev/null; then echo overlap >>"$LOG"; fi
echo "$1" >>"$LOG"
sleep 0.05
rmdir "$LOCK" 2>/dev/null
printf 'value-of-%s' "$1"`)
	names := []string{"first", "second", "third", "fourth", "fifth", "sixth"}
	var definitions []Definition
	for _, name := range names {
		definition := commandOf(name, "fetch-secret "+name)
		definition.PassEnvironment = []string{"LOG", "LOCK"}
		definitions = append(definitions, definition)
	}

	t.Run("order_of_the_configuration", func(t *testing.T) {
		r := p.resolver(definitions...)
		if report, err := r.Resolve(t.Context(), "fifth", "second", "sixth", "first", "fourth", "third", "second"); err != nil || len(report.Failures) != 0 {
			t.Fatalf("Resolve: got %+v, %v, want no failure", report.Failures, err)
		}
		if got := lines(t, log); !slices.Equal(got, names) {
			t.Errorf("order of the commands: got %v, want %v", got, names)
		}
	})

	t.Run("several_calls_at_the_same_time", func(t *testing.T) {
		if err := os.Remove(log); err != nil {
			t.Fatalf("remove the log: got error %v, want none", err)
		}
		r := p.resolver(definitions...)
		var calls sync.WaitGroup
		for i := range 8 {
			calls.Go(func() {
				needed := []string{names[i%len(names)], names[(i+1)%len(names)], names[(i+3)%len(names)]}
				if report, err := r.Resolve(t.Context(), needed...); err != nil || len(report.Failures) != 0 {
					t.Errorf("Resolve(%v): got %+v, %v, want no failure", needed, report.Failures, err)
				}
			})
		}
		calls.Wait()
		got := lines(t, log)
		if slices.Contains(got, "overlap") {
			t.Errorf("commands of several calls: got %v, want no two commands at the same time", got)
		}
		slices.Sort(got)
		want := slices.Clone(names)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("commands that ran: got %v, want each of %v once", got, want)
		}
		for _, name := range names {
			if value, resolved := r.Value(name); !resolved || string(value.Reveal()) != "value-of-"+name {
				t.Errorf("Value(%s): got resolved %t, want the value of its command", name, resolved)
			}
		}
	})
}

// A definition without a timeout has the default of 30s.
//
// Spec: SCT-001
func TestResolver_DefaultTimeout(t *testing.T) {
	if DefaultTimeout != 30*time.Second {
		t.Errorf("DefaultTimeout: got %s, want 30s", DefaultTimeout)
	}
	if killDelay != 5*time.Second {
		t.Errorf("kill delay: got %s, want 5s", killDelay)
	}
	p := newProject(t)
	r := NewResolver(p.options(commandOf("a", "printf value"), Definition{Name: "b", Kind: SourceCommand, Source: "printf value", Timeout: 30 * time.Second}))
	if r.killDelay != killDelay {
		t.Errorf("kill delay of a resolver: got %s, want %s", r.killDelay, killDelay)
	}
	if r.secrets[0].origin != r.secrets[1].origin {
		t.Errorf("one read for a command without a timeout and the same command with 30s: got two reads, want one")
	}
}
