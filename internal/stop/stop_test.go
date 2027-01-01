package stop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// childVariable makes the test binary a child process that stays until it
// is ended. A test starts it and ends it; no test sends a signal to a
// process that it did not start.
const childVariable = "STARSHIFT_STOP_TEST_CHILD"

// leaderMode is the value of childVariable for a child that starts a
// second child, a member of its process group, before it stays.
const leaderMode = "leader"

// pipeMode is the value of childVariable for a child that writes to a
// closed pipe.
const pipeMode = "pipe"

func TestMain(m *testing.M) {
	if os.Getenv(childVariable) == leaderMode {
		if err := startMember(); err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
		return
	}
	if os.Getenv(childVariable) == pipeMode {
		// The standard output is a pipe that nobody reads.
		defer KeepPipes()()
		_, err := os.Stdout.WriteString("lost\n")
		if !errors.Is(err, syscall.EPIPE) {
			panic(err)
		}
		if _, err := os.Stderr.WriteString("went on\n"); err != nil {
			panic(err)
		}
		return
	}
	if os.Getenv(childVariable) != "" {
		// The child states that it runs and then stays.
		if _, err := os.Stdout.WriteString("running\n"); err != nil {
			panic(err)
		}
		time.Sleep(time.Minute)
		return
	}
	m.Run()
}

// startMember starts the test binary once more, as a child of a leader,
// and states the process identifier of that member. The member states
// itself that it runs.
func startMember() error {
	program, err := os.Executable()
	if err != nil {
		return err
	}
	member := exec.CommandContext(context.Background(), program) //nolint:gosec // The program is the test binary itself.
	member.Env = []string{childVariable + "=member"}
	member.Stdout = os.Stdout
	if err := member.Start(); err != nil {
		return err
	}
	_, err = os.Stdout.WriteString("member " + strconv.Itoa(member.Process.Pid) + "\n")
	return err
}

// startGroup starts the test binary as the leader of a session and of a
// process group of its own, noted as a group of the invocation of ctx,
// and waits until the leader and the member that it starts run. It
// returns the leader, the process identifier of the member and the
// function that forgets the group.
func startGroup(ctx context.Context, t *testing.T) (*exec.Cmd, int, func()) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), program) //nolint:gosec // The program is the test binary itself.
	cmd.Env = []string{childVariable + "=" + leaderMode}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	stated, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open the output of the leader: got error %v, want none", err)
	}
	forget, err := StartGroup(ctx, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	if err != nil {
		t.Fatalf("StartGroup: got error %v, want the leader", err)
	}
	member, running := 0, false
	lines := bufio.NewScanner(stated)
	for (member == 0 || !running) && lines.Scan() {
		if number, found := strings.CutPrefix(lines.Text(), "member "); found {
			if member, err = strconv.Atoi(number); err != nil {
				t.Fatalf("line %q of the leader: got error %v, want a process identifier", lines.Text(), err)
			}
		}
		running = running || lines.Text() == "running"
	}
	if member == 0 || !running {
		t.Fatalf("output of the group: got its end, want the member and the line that states that it runs")
	}
	return cmd, member, forget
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

// wantGone waits for a process to end and fails the test for one that
// still runs after a generous time.
func wantGone(t *testing.T, pid int) {
	t.Helper()
	const limit = 10 * time.Second
	deadline := time.Now().Add(limit)
	for !gone(pid) {
		if time.Now().After(deadline) {
			t.Errorf("process %d: got a process that still runs after %s, want none", pid, limit)
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// startChild starts the test binary as a child process of the invocation
// of ctx and waits until it runs.
func startChild(ctx context.Context, t *testing.T) (*exec.Cmd, func()) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: got error %v, want none", err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), program) //nolint:gosec // The program is the test binary itself.
	cmd.Env = []string{childVariable + "=1"}
	running, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("open the output of the child: got error %v, want none", err)
	}
	forget, err := Start(ctx, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	if err != nil {
		t.Fatalf("Start: got error %v, want the child process", err)
	}
	if n, err := running.Read(make([]byte, 8)); n == 0 {
		t.Fatalf("output of the child: got error %v, want the line that states that it runs", err)
	}
	return cmd, forget
}

// endedBy returns the signal that ended a process that was waited for.
func endedBy(t *testing.T, err error) syscall.Signal {
	t.Helper()
	var ended *exec.ExitError
	if !errors.As(err, &ended) {
		t.Fatalf("Wait: got error %v, want the end of the process by a signal", err)
	}
	status, ok := ended.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		t.Fatalf("Wait: got the status %v, want the end of the process by a signal", ended)
	}
	return status.Signal()
}

// A process whose standard output is a pipe that was closed goes on after
// a write to it, and the write states the reason.
//
// Spec: TSK-021
func TestKeepPipes(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: got %v, want no error", err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("Pipe: got %v, want no error", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("Close: got %v, want no error", err)
	}
	defer func() { _ = writer.Close() }()
	var stderr strings.Builder
	child := exec.CommandContext(t.Context(), program) //nolint:gosec // The program is the test binary itself.
	child.Env = []string{childVariable + "=" + pipeMode}
	child.Stdout, child.Stderr = writer, &stderr
	if err := child.Run(); err != nil || stderr.String() != "went on\n" {
		t.Errorf("process with a closed standard output: got %v and %q, want its regular end after the write", err, &stderr)
	}
}

// Spec: CLI-032
func TestSignal(t *testing.T) {
	tests := []struct {
		received  os.Signal
		want      Signal
		wantName  string
		wantClass exit.Class
	}{
		{received: os.Interrupt, want: Interrupt, wantName: "SIGINT", wantClass: exit.Interrupted},
		{received: syscall.SIGINT, want: Interrupt, wantName: "SIGINT", wantClass: exit.Interrupted},
		{received: syscall.SIGTERM, want: Terminate, wantName: "SIGTERM", wantClass: exit.Terminated},
		// SIGHUP is treated as SIGTERM.
		{received: syscall.SIGHUP, want: Hangup, wantName: "SIGHUP", wantClass: exit.Terminated},
	}
	for _, tt := range tests {
		t.Run(tt.wantName, func(t *testing.T) {
			got, known := FromOS(tt.received)
			if !known || got != tt.want {
				t.Fatalf("FromOS: got %v and %t, want %v", got, known, tt.want)
			}
			if got.String() != tt.wantName || got.Class() != tt.wantClass {
				t.Errorf("signal: got the name %q and the class %d, want %q and %d", got.String(), got.Class(), tt.wantName, tt.wantClass)
			}
		})
	}
	for _, other := range []os.Signal{syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGPIPE} {
		if got, known := FromOS(other); known {
			t.Errorf("FromOS of %v: got %v, want no signal that ends an invocation", other, got)
		}
	}
}

// The reason of a context tells a signal and the limit of --timeout
// apart, also in a context that was derived from the one that ended.
//
// Spec: CLI-032
// Spec: CLI-009
func TestReason(t *testing.T) {
	t.Run("context_that_has_not_ended", func(t *testing.T) {
		if reason, ended := Reason(context.Background()); ended {
			t.Errorf("Reason: got %v, want none", reason)
		}
	})
	t.Run("signal", func(t *testing.T) {
		ctx, end := context.WithCancelCause(context.Background())
		derived, cancel := context.WithTimeout(ctx, time.Hour)
		defer cancel()
		end(&EndError{Signal: Terminate})
		reason, ended := Reason(derived)
		if !ended || reason.Signal != Terminate || reason.Limit != 0 {
			t.Fatalf("Reason: got %+v and %t, want the signal SIGTERM", reason, ended)
		}
		if got, want := reason.Error(), "the signal SIGTERM ended the work of the invocation"; got != want {
			t.Errorf("Error: got %q, want %q", got, want)
		}
	})
	t.Run("limit_of_the_invocation", func(t *testing.T) {
		ctx, cancel := WithTimeout(context.Background(), time.Nanosecond, "1ns")
		defer cancel()
		<-ctx.Done()
		reason, ended := Reason(ctx)
		if !ended || reason.Signal != 0 || reason.Limit != time.Nanosecond || reason.LimitText != "1ns" {
			t.Fatalf("Reason: got %+v and %t, want the limit of 1ns", reason, ended)
		}
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Errorf("Err: got %v, want the error of a deadline", ctx.Err())
		}
		if got, want := reason.Error(), "the limit of --timeout 1ns ended the work of the invocation"; got != want {
			t.Errorf("Error: got %q, want %q", got, want)
		}
	})
	t.Run("signal_before_the_limit", func(t *testing.T) {
		ctx, end := context.WithCancelCause(context.Background())
		limited, cancel := WithTimeout(ctx, time.Hour, "1h")
		defer cancel()
		end(&EndError{Signal: Interrupt})
		if reason, ended := Reason(limited); !ended || reason.Signal != Interrupt {
			t.Errorf("Reason: got %+v and %t, want the signal SIGINT", reason, ended)
		}
	})
	t.Run("limit_that_was_not_reached", func(t *testing.T) {
		ctx, cancel := WithTimeout(context.Background(), time.Hour, "1h")
		cancel()
		if reason, ended := Reason(ctx); ended {
			t.Errorf("Reason: got %+v, want none for work that ended by itself", reason)
		}
	})
	t.Run("deadline_of_a_single_step", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer cancel()
		<-ctx.Done()
		if reason, ended := Reason(ctx); ended {
			t.Errorf("Reason: got %+v, want none for the deadline of a step", reason)
		}
	})
}

// An invocation that ends at once ends its child processes with SIGKILL,
// also one that was started for work that outlives the context of the
// work, and starts nothing afterwards.
//
// Spec: CLI-033
func TestControl_EndAtOnceEndsTheChildProcesses(t *testing.T) {
	ctx, control := NewContext(context.Background())
	// The work that closes connections runs under a context like this.
	ctx, end := context.WithCancelCause(ctx)
	end(&EndError{Signal: Interrupt})
	closing := context.WithoutCancel(ctx)

	first, forgetFirst := startChild(closing, t)
	second, forgetSecond := startChild(closing, t)
	control.EndAtOnce()
	for _, child := range []*exec.Cmd{first, second} {
		if got := endedBy(t, child.Wait()); got != syscall.SIGKILL {
			t.Errorf("end of a child process: got the signal %v, want SIGKILL", got)
		}
	}
	forgetFirst()
	forgetSecond()

	forget, err := Start(closing, func() (*os.Process, error) {
		t.Errorf("Start after the end at once: got a start, want none")
		return nil, errors.New("not started")
	})
	if !errors.Is(err, ErrEnded) || forget != nil {
		t.Errorf("Start after the end at once: got the error %v, want ErrEnded", err)
	}
	// A second end does nothing.
	control.EndAtOnce()
}

// An invocation that ends at once ends every process of a noted process
// group, not its leader alone: no process of a hook entry or of a secret
// command remains.
//
// Spec: CLI-033
// Spec: HKS-014
func TestControl_EndAtOnceEndsAProcessGroup(t *testing.T) {
	ctx, control := NewContext(context.Background())
	leader, member, forget := startGroup(ctx, t)
	control.EndAtOnce()
	if got := endedBy(t, leader.Wait()); got != syscall.SIGKILL {
		t.Errorf("end of the leader: got the signal %v, want SIGKILL", got)
	}
	wantGone(t, member)
	forget()
}

// A process group that was forgotten is not ended: the end at once sends
// it no signal.
//
// Spec: CLI-033
func TestControl_ForgottenGroupIsNotEnded(t *testing.T) {
	ctx, control := NewContext(context.Background())
	leader, member, forget := startGroup(ctx, t)
	forget()
	control.EndAtOnce()
	if gone(member) {
		t.Errorf("member of a forgotten group after the end at once: got none, want it to run on")
	}
	// The group still runs. The test ends it itself.
	if err := syscall.Kill(-leader.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatalf("end the group of the test: got error %v, want the group still running", err)
	}
	if got := endedBy(t, leader.Wait()); got != syscall.SIGTERM {
		t.Errorf("end of the leader: got the signal %v, want SIGTERM, which the test sent", got)
	}
	wantGone(t, member)
}

// A child process that was waited for is forgotten: the end at once sends
// it no signal.
//
// Spec: CLI-033
func TestControl_ForgottenProcessIsNotEnded(t *testing.T) {
	ctx, control := NewContext(context.Background())
	kept, forget := startChild(ctx, t)
	forget()
	control.EndAtOnce()
	// The process still runs. The test ends it itself.
	if err := kept.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("end the child of the test: got error %v, want the process still running", err)
	}
	if got := endedBy(t, kept.Wait()); got != syscall.SIGTERM {
		t.Errorf("end of the child process: got the signal %v, want SIGTERM, which the test sent", got)
	}
}

// Spec: CLI-033
func TestStart(t *testing.T) {
	t.Run("context_without_a_control", func(t *testing.T) {
		started := false
		forget, err := Start(context.Background(), func() (*os.Process, error) {
			started = true
			return nil, nil
		})
		if err != nil || !started || forget == nil {
			t.Fatalf("Start: got started %t and the error %v, want the start", started, err)
		}
		forget()
	})
	t.Run("start_that_fails", func(t *testing.T) {
		ctx, control := NewContext(context.Background())
		failed := errors.New("no such program")
		forget, err := Start(ctx, func() (*os.Process, error) { return nil, failed })
		if !errors.Is(err, failed) || forget != nil {
			t.Errorf("Start: got the error %v, want the error of the start", err)
		}
		control.EndAtOnce()
	})
}

// The functions that an invocation notes for its end at once run in the
// order in which they were noted, each once. A function that was
// forgotten does not run, and one that is noted after the end runs at
// once.
//
// Spec: CLI-033
// Spec: HST-011
func TestAtOnce(t *testing.T) {
	ctx, control := NewContext(context.Background())
	var ran []string
	note := func(name string) func() {
		return AtOnce(context.WithoutCancel(ctx), func() { ran = append(ran, name) })
	}
	note("first")
	forget := note("forgotten")
	var forgetItself func()
	forgetItself = AtOnce(ctx, func() {
		ran = append(ran, "second")
		// A function may be forgotten while it runs.
		forgetItself()
	})
	forget()
	control.EndAtOnce()
	control.EndAtOnce()
	if want := []string{"first", "second"}; !slices.Equal(ran, want) {
		t.Errorf("functions that ran: got %q, want %q", ran, want)
	}
	note("late")()
	if want := []string{"first", "second", "late"}; !slices.Equal(ran, want) {
		t.Errorf("functions that ran after the end: got %q, want %q", ran, want)
	}

	// A context without a control notes nothing.
	AtOnce(context.Background(), func() { t.Errorf("function of a context without a control: got a run, want none") })()
}
