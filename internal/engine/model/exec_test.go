package model

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// scripted answers the execs of the tests: "cat" returns its standard
// input, "sleep" runs for a minute, "hang" never ends, and "false" ends
// with the exit status 1 and a line on standard error.
func scripted(command []string, stdin []byte) ExecResult {
	switch command[0] {
	case "cat":
		return ExecResult{Stdout: stdin}
	case "sleep":
		return ExecResult{After: time.Minute}
	case "hang":
		return ExecResult{Never: true}
	default:
		return ExecResult{Stderr: []byte("failed\n"), Code: 1}
	}
}

// The answers of the creation of an exec: 404 for an unknown container,
// 409 for one that does not run or that restarts, 400 for an empty
// command (F-659).
func TestExecCreate_Answers(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		policy  engine.RestartPolicy
		process Process
		start   bool
		command []string
		want    string
	}{
		{name: "running", start: true, command: []string{"cat"}, want: wantOK},
		{name: "created", command: []string{"cat"}, want: wantNotRunning},
		{name: "exited", process: Process{Exit: &Exit{}}, start: true, command: []string{"cat"}, want: wantNotRunning},
		{name: "restarting", policy: engine.RestartAlways, process: Process{Exit: &Exit{}}, start: true, command: []string{"cat"}, want: wantNotRunning},
		{name: "empty_command", start: true, want: wantResponse400},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := create(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: test.policy}, test.process)
			if test.start {
				expect(t, "ContainerStart", s.ContainerStart(ctx, id), wantOK)
			}
			_, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: test.command})
			expect(t, "ExecCreate", err, test.want)
		})
	}
	t.Run("unknown_container", func(t *testing.T) {
		s := newServer(t)
		_, err := s.ExecCreate(ctx, "4f1c", engine.ExecSpec{Command: []string{"cat"}})
		expect(t, "ExecCreate", err, wantNotFound)
	})
}

// An exec runs its process and delivers the output; its exit status is
// null until the process has ended and is read from the inspection
// afterwards (F-662). A second start answers 409, an unknown exec 404
// (F-664).
func TestExec_Run(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		command []string
		stdin   string
		stdout  string
		stderr  string
		code    int
		passed  time.Duration
	}{
		{name: "standard_input_and_output", command: []string{"cat"}, stdin: "content of a file", stdout: "content of a file"},
		{name: "exit_status_and_standard_error", command: []string{"false"}, stderr: "failed\n", code: 1},
		{name: "process_that_takes_time", command: []string{"sleep", "60"}, passed: time.Minute},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{Exec: scripted})
			execID, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: test.command, Stdin: test.stdin != ""})
			if err != nil {
				t.Fatalf("ExecCreate: got %v, want no error", err)
			}
			before, err := s.ExecInspect(ctx, execID)
			if err != nil || before.Running || before.ExitCode != nil {
				t.Errorf("ExecInspect before the start: got %+v and %v, want an exec that does not run and has no exit status", before, err)
			}
			var stdout, stderr bytes.Buffer
			began := s.Clock().Now()
			err = s.ExecStart(ctx, execID, engine.Streams{Stdin: strings.NewReader(test.stdin), Stdout: &stdout, Stderr: &stderr})
			expect(t, "ExecStart", err, wantOK)
			if got := s.Clock().Now().Sub(began); got != test.passed {
				t.Errorf("time on the clock: got %v, want %v", got, test.passed)
			}
			if stdout.String() != test.stdout || stderr.String() != test.stderr {
				t.Errorf("output: got %q and %q, want %q and %q", stdout.String(), stderr.String(), test.stdout, test.stderr)
			}
			after, err := s.ExecInspect(ctx, execID)
			if err != nil || after.Running || after.ExitCode == nil || *after.ExitCode != test.code {
				t.Errorf("ExecInspect after the stream ended: got %+v and %v, want the exit status %d", after, err, test.code)
			}
			// A second start is not refused: the engine writes its
			// message into the standard output (F-664).
			stdout.Reset()
			expect(t, "ExecStart a second time", s.ExecStart(ctx, execID, engine.Streams{Stdout: &stdout}), wantOK)
			if want := "exec command " + execID + " has already run\r\n"; stdout.String() != want {
				t.Errorf("output of the second start: got %q, want %q", stdout.String(), want)
			}
		})
	}
	t.Run("unknown_exec", func(t *testing.T) {
		s := newServer(t)
		expect(t, "ExecStart", s.ExecStart(ctx, "4f1c", engine.Streams{}), wantNotFound)
		_, err := s.ExecInspect(ctx, "4f1c")
		expect(t, "ExecInspect", err, wantNotFound)
	})
}

// The process of an exec is not ended when its client is gone (F-516):
// after a start without an answer it runs on, and its exit status can be
// read later.
func TestExec_RunsOnWithoutItsClient(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{Exec: scripted})
	execID, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: []string{"sleep", "60"}})
	if err != nil {
		t.Fatalf("ExecCreate: got %v, want no error", err)
	}
	limited, cancel := s.Clock().WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err = s.ExecStart(limited, execID, engine.Streams{})
	expect(t, "ExecStart with a deadline", err, wantNoAnswer)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ExecStart: got %v, want an error that wraps context.DeadlineExceeded", err)
	}
	running, err := s.ExecInspect(ctx, execID)
	if err != nil || !running.Running || running.ExitCode != nil {
		t.Errorf("ExecInspect after the deadline: got %+v and %v, want a process that runs", running, err)
	}
	s.Clock().Advance(50 * time.Second)
	ended, err := s.ExecInspect(ctx, execID)
	if err != nil || ended.Running || ended.ExitCode == nil || *ended.ExitCode != 0 {
		t.Errorf("ExecInspect after a minute: got %+v and %v, want the exit status 0", ended, err)
	}
}

// The record of an exec is kept for at least five minutes after its
// process ended, and only while its container exists (F-663). A forced
// removal of the container ends the process and takes the record with it
// (F-665), and an exec of a removed container cannot be started (F-664).
// When the process of the container ends, an exec that has not exited is
// unregistered at once (F-663).
func TestExec_Record(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		process Process
		command []string
		start   bool
		// then is what happens after the creation, and the start, of the
		// exec.
		then func(t *testing.T, s *Server, container string)
		want string
	}{
		{name: "four_minutes_after_the_exit", command: []string{"cat"}, start: true, then: func(_ *testing.T, s *Server, _ string) {
			s.Clock().Advance(4 * time.Minute)
		}, want: wantOK},
		{name: "five_minutes_after_the_exit", command: []string{"cat"}, start: true, then: func(_ *testing.T, s *Server, _ string) {
			s.Clock().Advance(5 * time.Minute)
		}, want: wantNotFound},
		{name: "container_removed_after_the_exit", command: []string{"cat"}, start: true, then: func(t *testing.T, s *Server, container string) {
			t.Helper()
			expect(t, "ContainerRemove", s.ContainerRemove(ctx, container, engine.RemoveOptions{Force: true}), wantOK)
		}, want: wantNotFound},
		{name: "container_removed_before_the_start", command: []string{"cat"}, then: func(t *testing.T, s *Server, container string) {
			t.Helper()
			expect(t, "ContainerRemove", s.ContainerRemove(ctx, container, engine.RemoveOptions{Force: true}), wantOK)
		}, want: wantNotFound},
		{name: "container_exited_before_the_start", process: Process{Exit: &Exit{After: time.Second}}, command: []string{"cat"}, then: func(_ *testing.T, s *Server, _ string) {
			s.Clock().Advance(time.Second)
		}, want: wantNotFound},
		{name: "container_exited_after_the_exit_of_the_exec", process: Process{Exit: &Exit{After: time.Second}}, command: []string{"cat"}, start: true, then: func(_ *testing.T, s *Server, _ string) {
			s.Clock().Advance(time.Second)
		}, want: wantOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			test.process.Exec = scripted
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, test.process)
			execID, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: test.command})
			if err != nil {
				t.Fatalf("ExecCreate: got %v, want no error", err)
			}
			if test.start {
				expect(t, "ExecStart", s.ExecStart(ctx, execID, engine.Streams{}), wantOK)
			}
			test.then(t, s, id)
			_, err = s.ExecInspect(ctx, execID)
			expect(t, "ExecInspect", err, test.want)
			if !test.start {
				expect(t, "ExecStart afterwards", s.ExecStart(ctx, execID, engine.Streams{}), wantNotFound)
			}
		})
	}
}

// A process of an exec that does not end is killed with its container:
// the stream of its client ends, and the record is gone (F-663, F-665).
func TestExec_EndsWithItsContainer(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{Exec: scripted, Exit: &Exit{After: 30 * time.Second, Code: 1}})
	execID, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: []string{"hang"}})
	if err != nil {
		t.Fatalf("ExecCreate: got %v, want no error", err)
	}
	began := s.Clock().Now()
	expect(t, "ExecStart", s.ExecStart(ctx, execID, engine.Streams{}), wantOK)
	if got := s.Clock().Now().Sub(began); got != 30*time.Second {
		t.Errorf("time on the clock: got %v, want 30s", got)
	}
	_, err = s.ExecInspect(ctx, execID)
	expect(t, "ExecInspect", err, wantNotFound)
}

// A process of an exec that does not end, in a container that does not
// end, needs a deadline.
func TestExec_NoEnd(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a"}, Process{Exec: scripted})
	execID, err := s.ExecCreate(ctx, id, engine.ExecSpec{Command: []string{"hang"}})
	if err != nil {
		t.Fatalf("ExecCreate: got %v, want no error", err)
	}
	if err := s.ExecStart(ctx, execID, engine.Streams{}); !errors.Is(err, ErrNoEnd) {
		t.Errorf("ExecStart: got %v, want ErrNoEnd", err)
	}
}
