package cli

import (
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
)

// runConfiguration is a project of three servers with a service on two
// of them, a stateful service and a named task.
const runConfiguration = `version: 1
project: shop
servers:
  web1: {host: 192.0.2.11, user: deploy}
  web2: {host: 192.0.2.12, user: deploy}
  db1: {host: 192.0.2.13, user: deploy}
services:
  web:
    image: registry.example.com/shop/web:1.4.0
    servers: [web1, web2]
    command: [bin/web]
  db:
    image: registry.example.com/shop/db:18
    servers: [db1]
    stateful: true
tasks:
  migrate: {service: web, command: [bin/migrate]}
`

// The usage errors of run end the command with exit class 2 before a
// server is contacted: a first argument that names neither a task nor a
// service, with the list of both, a service without a command, an
// argument that is no option before "--", --release together with
// --version, a release for a stateful base service, and a server that is
// named in full and on which the base service does not run.
//
// Spec: TSK-005, TSK-006, TSK-008, CLI-001
func TestRun_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names []string
	}{
		{"no_argument", []string{"run"}, exit.UsageMissingArgument, []string{"a task or of a service"}},
		{"neither_a_task_nor_a_service", []string{"run", "migrat"}, exit.UsageUnknownTarget, []string{"migrat", "migrate", "web", "db"}},
		{"service_without_a_command", []string{"run", "web"}, exit.UsageMissingArgument, []string{"web", "--"}},
		{"second_argument_before_the_end_of_the_options", []string{"run", "web", "bin/console"}, exit.UsageUnexpectedArgument, []string{"bin/console"}},
		{"release_together_with_version", []string{"run", "migrate", "--release", "20261229-143015-3f9a1c2b", "--version", "1.4.0"}, exit.UsageConflictingOptions, []string{"--release", "--version"}},
		{"release_without_its_form", []string{"run", "migrate", "--release", "latest"}, exit.UsageInvalidValue, []string{"latest"}},
		{"release_for_a_stateful_service", []string{"run", "db", "--release", "20261229-143015-3f9a1c2b", "--", "bin/check"}, exit.UsageConflictingOptions, []string{"--release", "db"}},
		{"server_that_does_not_run_the_base_service", []string{"run", "migrate", "--servers", "db1"}, exit.UsageUnknownTarget, []string{"db1", "web1, web2"}},
		{"selection_without_a_server_of_the_base_service", []string{"run", "migrate", "--servers", "db*"}, exit.UsageEmptySelection, []string{"web1, web2"}},
		{"server_that_is_not_declared", []string{"run", "migrate", "--servers", "web9"}, exit.UsageUnknownTarget, []string{"web9"}},
		{"limit_that_is_no_duration", []string{"run", "migrate", "--timeout", "soon"}, exit.UsageInvalidValue, []string{"--timeout"}},
		{"option_of_deploy", []string{"run", "migrate", "--recreate"}, exit.UsageUnknownOption, []string{"--recreate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": runConfiguration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.code) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and %q, want 2 and the code %s", got.class, codeOf(got.err), got.stderr, tt.code)
			}
			for _, want := range tt.names {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in %q", want, got.stderr)
				}
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// The value 0s of --timeout is accepted by run, for which it means no
// time limit, and by no other command: there the option limits the work
// of the invocation.
//
// Spec: CLI-009, TSK-011
func TestRun_TimeLimitOfZero(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": runConfiguration}, nil)
	if got := s.run(invocation{args: []string{"rollback", "--timeout", "0s"}}); got.class != exit.Usage || codeOf(got.err) != string(exit.UsageInvalidValue) {
		t.Errorf("rollback --timeout 0s: got the class %d and the code %q, want 2 and usage.invalid_value", got.class, codeOf(got.err))
	}
	// The command line of run is accepted, and the usage error that
	// follows is that of its selection.
	if got := s.run(invocation{args: []string{"run", "migrate", "--timeout", "0s", "--servers", "db1"}}); codeOf(got.err) != string(exit.UsageUnknownTarget) {
		t.Errorf("run --timeout 0s: got the code %q with %q, want a command line that is accepted", codeOf(got.err), got.stderr)
	}
}

// What the command line asks of run and this version does not hold yet
// is refused before a server is contacted, and the error names every
// such option.
//
// Spec: TSK-005
func TestRun_NotBuilt(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": runConfiguration}, nil)
	tests := [][]string{
		{"run", "--list"},
		{"run", "--status", "0000000a0001"},
		{"run", "--logs", "0000000a0001"},
		{"run", "--wait", "0000000a0001"},
		{"run", "--cancel", "0000000a0001"},
		{"run", "--remove", "0000000a0001"},
		{"run", "migrate", "--detach"},
		{"run", "migrate", "-d"},
		{"run", "web", "-it", "--", "bin/console"},
		{"run", "migrate", "--raw"},
		{"run", "migrate", "--env", "MODE=dry"},
		{"run", "migrate", "--env-from-secret", "TOKEN=token"},
		{"run", "migrate", "--version", "1.4.0"},
	}
	for _, args := range tests {
		t.Run(strings.Join(args[1:], "_"), func(t *testing.T) {
			got := s.run(invocation{args: args})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.RunNotBuilt) || got.stdout != "" || !strings.Contains(got.stderr, "no server was contacted") {
				t.Errorf("got the class %d, the code %q and %q, want 4, %s and a statement that no server was contacted", got.class, codeOf(got.err), got.stderr, exit.RunNotBuilt)
			}
		})
	}
	if contacted := s.contacted(); len(contacted) != 0 {
		t.Errorf("servers that were contacted: got %v, want none", contacted)
	}
}

// The help of run states its two forms, that the command changes a
// server and asks for no confirmation, and what stopping a task part-way
// can leave.
//
// Spec: CLI-002, TSK-005, TSK-011
func TestRun_Help(t *testing.T) {
	got := run(t, nil, "run", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift run <task>",
		"starshift run <service> [options] -- <command>",
		"The command changes a server",
		"asks for no confirmation",
		"can leave its work half done",
		"--timeout",
		"0s means no limit",
		"--allow-concurrent",
		"130",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}

// fullOnce is a stream whose first write fails as on a full disk.
type fullOnce struct {
	kept   strings.Builder
	failed bool
}

func (f *fullOnce) String() string { return f.kept.String() }

func (f *fullOnce) Write(p []byte) (int, error) {
	if !f.failed {
		f.failed = true
		return 0, syscall.ENOSPC
	}
	return f.kept.Write(p)
}

// The output of a task is written line by line: every known form of a
// resolved secret is replaced, a line of a run on several servers begins
// with the name of its server, a line that arrives in pieces is written
// once, a last line without a line ending is written when the run ends,
// and a line that grows beyond what is held back is written on. With JSON output the standard output of the task goes to the
// standard error of starshift.
//
// Spec: TSK-010, TSK-007, TSK-021, SCT-028
func TestTaskOutput(t *testing.T) {
	redact := func(text string) string { return strings.ReplaceAll(text, "the-secret", "[redacted]") }
	t.Run("one_server", func(t *testing.T) {
		var stdout, stderr strings.Builder
		a := &app{inv: Invocation{Stdout: &stdout, Stderr: &stderr}, form: outputText}
		shown := a.taskOutput(false, redact)
		streams := shown.of("web1")
		for _, piece := range []string{"first li", "ne\nvalue=the-secret\nlast line without an end"} {
			if n, err := streams.Stdout.Write([]byte(piece)); err != nil || n != len(piece) {
				t.Fatalf("Write: got %d and %v, want the whole piece taken", n, err)
			}
		}
		if _, err := streams.Stderr.Write([]byte("to the standard error\n")); err != nil {
			t.Fatalf("Write: got %v, want no error", err)
		}
		if got, want := stdout.String(), "first line\nvalue=[redacted]\n"; got != want {
			t.Errorf("standard output before the end: got %q, want %q", got, want)
		}
		shown.end()
		if got, want := stdout.String(), "first line\nvalue=[redacted]\nlast line without an end"; got != want {
			t.Errorf("standard output: got %q, want %q", got, want)
		}
		if got, want := stderr.String(), "to the standard error\n"; got != want {
			t.Errorf("standard error: got %q, want %q", got, want)
		}
	})
	// Each stream states what it could not write, also a last line that is
	// written at the end, and takes the rest of the output all the same.
	for _, stream := range []string{"stdout", "stderr"} {
		t.Run("nothing_is_written_to_"+stream, func(t *testing.T) {
			full := &fullOnce{}
			a := &app{inv: Invocation{Stdout: io.Discard, Stderr: io.Discard}, form: outputText}
			if stream == "stdout" {
				a.inv.Stdout = full
			} else {
				a.inv.Stderr = full
			}
			shown := a.taskOutput(false, redact)
			to := shown.of("web1").Stdout
			if stream == "stderr" {
				to = shown.of("web1").Stderr
			}
			for _, piece := range []string{"lost\n", "written\n", "the end"} {
				if n, err := to.Write([]byte(piece)); err != nil || n != len(piece) {
					t.Fatalf("Write: got %d and %v, want the whole piece taken", n, err)
				}
			}
			if err := shown.finish(); !errors.Is(err, syscall.ENOSPC) || full.String() != "written\nthe end" {
				t.Errorf("finish: got %v after the output %q, want the first error and everything after it", err, full)
			}
		})
	}
	t.Run("last_line_that_is_not_written", func(t *testing.T) {
		a := &app{inv: Invocation{Stdout: &fullOnce{}, Stderr: io.Discard}, form: outputText}
		shown := a.taskOutput(false, redact)
		if _, err := shown.of("web1").Stdout.Write([]byte("no line ending")); err != nil {
			t.Fatalf("Write: got %v, want no error", err)
		}
		if err := shown.finish(); !errors.Is(err, syscall.ENOSPC) {
			t.Errorf("finish: got %v, want the error of the last line", err)
		}
	})
	t.Run("several_servers_at_the_same_time", func(t *testing.T) {
		var stdout, stderr strings.Builder
		a := &app{inv: Invocation{Stdout: &stdout, Stderr: &stderr}, form: outputText}
		shown := a.taskOutput(true, redact)
		var writers sync.WaitGroup
		for _, server := range []string{"web1", "web2"} {
			streams := shown.of(server)
			writers.Go(func() {
				for range 50 {
					_, _ = streams.Stdout.Write([]byte("a line of the task\n"))
				}
			})
		}
		writers.Wait()
		shown.end()
		lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
		counts := map[string]int{}
		for _, line := range lines {
			counts[line]++
		}
		if len(lines) != 100 || counts["web1: a line of the task"] != 50 || counts["web2: a line of the task"] != 50 {
			t.Errorf("standard output: got %d lines with the counts %v, want 50 whole lines of each server with its name", len(lines), counts)
		}
	})
	t.Run("json_output", func(t *testing.T) {
		var stdout, stderr strings.Builder
		a := &app{inv: Invocation{Stdout: &stdout, Stderr: &stderr}, form: outputJSON}
		shown := a.taskOutput(false, redact)
		if _, err := shown.of("web1").Stdout.Write([]byte("output of the task\n")); err != nil {
			t.Fatalf("Write: got %v, want no error", err)
		}
		shown.end()
		if stdout.Len() != 0 || stderr.String() != "output of the task\n" {
			t.Errorf("streams: got %q on the standard output and %q on the standard error, want the output of the task on the standard error alone", stdout.String(), stderr.String())
		}
	})
	t.Run("line_that_is_longer_than_what_is_held_back", func(t *testing.T) {
		var stdout strings.Builder
		a := &app{inv: Invocation{Stdout: &stdout, Stderr: &stdout}, form: outputText}
		shown := a.taskOutput(false, redact)
		long := strings.Repeat("x", maxOutputLine+10)
		if _, err := shown.of("web1").Stdout.Write([]byte(long)); err != nil {
			t.Fatalf("Write: got %v, want no error", err)
		}
		if stdout.String() != long {
			t.Errorf("standard output: got %d bytes, want the %d of a line that is not held back for its end any longer", stdout.Len(), len(long))
		}
		shown.end()
		if stdout.String() != long {
			t.Errorf("standard output at the end: got %d bytes, want nothing added to the %d of the line", stdout.Len(), len(long))
		}
	})
}

// The command ends with the exit status of the command of its task where
// one run was waited for and its command ran to its end, which is no
// error of starshift, and otherwise with the error that carries the exit
// class. The final line of each run is the last that the command states.
//
// Spec: TSK-012, TSK-010, CLI-028
func TestRun_End(t *testing.T) {
	status := func(n int) *int { return &n }
	began := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	exited := func(server string, n int) operations.TaskRun {
		return operations.TaskRun{Server: server, Run: "0000000a0001", Service: "web", Outcome: audit.Exited, ExitStatus: status(n), Started: began, Finished: began.Add(3 * time.Second), Followed: true}
	}
	timedOut := &exit.StructuredError{Class: exit.Failed, Code: exit.TaskTimedOut, Message: "the run timed out"}
	unknown := &exit.StructuredError{Class: exit.Partial, Code: exit.TaskOutcomeUnknown, Message: "the outcome is not known"}
	tests := []struct {
		name   string
		result operations.TaskResult
		class  exit.Class
		// status states that the command ends with the exit status of the
		// command of the task.
		status bool
		code   exit.Code
		line   string
	}{
		{
			name:   "status_0",
			result: operations.TaskResult{Runs: []operations.TaskRun{exited("web1", 0)}, Class: 0, Outcome: output.OutcomeExited},
			line:   "run 0000000a0001 on web1: exited with status 0 after 3s",
		},
		{
			name:   "status_4_which_equals_an_exit_class",
			result: operations.TaskResult{Runs: []operations.TaskRun{exited("web1", 4)}, Class: 4, Outcome: output.OutcomeExited},
			class:  4, status: true, line: "run 0000000a0001 on web1: exited with status 4 after 3s",
		},
		{
			name:   "status_255",
			result: operations.TaskResult{Runs: []operations.TaskRun{exited("web1", 255)}, Class: 255, Outcome: output.OutcomeExited},
			class:  255, status: true, line: "exited with status 255",
		},
		{
			name: "timed_out",
			result: operations.TaskResult{
				Runs:  []operations.TaskRun{{Server: "web1", Run: "0000000a0001", Outcome: audit.TimedOut, Err: timedOut}},
				Class: exit.Failed, Outcome: output.OutcomeFailed, Errors: []*exit.StructuredError{timedOut},
			},
			class: exit.Failed, code: exit.TaskTimedOut, line: "run 0000000a0001 on web1: timed out",
		},
		{
			name: "several_servers_of_which_one_is_not_known",
			result: operations.TaskResult{
				Runs:  []operations.TaskRun{exited("web1", 0), {Server: "web2", Run: "0000000a0001", Outcome: audit.Unknown, Err: unknown}},
				Class: exit.Partial, Outcome: output.OutcomeUnknown, Errors: []*exit.StructuredError{unknown},
			},
			class: exit.Partial, code: exit.TaskOutcomeUnknown, line: "run 0000000a0001 on web2: outcome unknown",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &app{}
			done := a.ran(tt.result)
			if got := exit.ClassOf(done.err); got != tt.class || done.final.Class != tt.class || done.final.Outcome != tt.result.Outcome {
				t.Errorf("end: got the exit status %d and the final values %+v, want %d and the outcome %s", got, done.final, tt.class, tt.result.Outcome)
			}
			var asStatus *exit.StatusError
			if errors.As(done.err, &asStatus) != tt.status {
				t.Errorf("error: got %v, want the exit status of the command of the task: %t", done.err, tt.status)
			}
			if tt.code != "" && codeOf(done.err) != string(tt.code) {
				t.Errorf("error: got the code %q, want %s", codeOf(done.err), tt.code)
			}
			if len(done.notices) == 0 || !strings.Contains(done.notices[len(done.notices)-1], tt.line) {
				t.Errorf("final lines: got %q, want %q last", done.notices, tt.line)
			}
		})
	}
	t.Run("output_that_was_not_followed", func(t *testing.T) {
		run := exited("web1", 0)
		run.Followed = false
		done := (&app{}).ran(operations.TaskResult{Runs: []operations.TaskRun{run}, Outcome: output.OutcomeExited})
		if len(done.notices) != 2 || !strings.Contains(done.notices[0], "was not followed to its end") {
			t.Errorf("final lines: got %q, want the statement that the output was not followed before the final line", done.notices)
		}
	})
}
