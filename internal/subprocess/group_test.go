package subprocess

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/stop"
)

// standing is a delay that no test waits for. It is long enough for a
// loaded machine, and far below the limit of the package.
const standing = time.Minute

// started is a command of a test that runs as a group.
type started struct {
	group *Group
	// pids holds the process identifiers that the script printed before
	// it printed "ready", the shell first.
	pids []int
}

// child is a command of a script that starts a process, which prints its
// identifier and "ready" and never ends. The lines come from the process
// itself, after it runs a program of its own. A shell that starts a
// process holds SIGTERM back for a moment: when the signal reaches the
// group then, the shell ends and the process, which did not exist yet,
// lives on.
const child = `sh -c 'echo "pid $$"; echo ready; exec sleep 600'`

// end ends the group of the command as its caller does, with a delay that
// no test waits for. A group that still exists shortly before the delay
// has passed fails the test, which states its members.
func (s started) end(t *testing.T) error {
	t.Helper()
	done := make(chan struct{})
	timer := time.AfterFunc(standing-standing/4, func() {
		defer close(done)
		t.Errorf("End stands: the group has not ended. Its members:\n%s", s.members())
	})
	err := s.group.End(standing)
	if !timer.Stop() {
		<-done
	}
	return err
}

// members lists the processes of the group.
func (s started) members() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listed, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,args=").Output()
	if err != nil {
		return "the list of processes cannot be read: " + err.Error()
	}
	found := []string{"pid, parent, group, state, command"}
	for row := range strings.Lines(string(listed)) {
		if fields := strings.Fields(row); len(fields) > 3 && fields[2] == strconv.Itoa(s.group.id) {
			found = append(found, strings.TrimSpace(row))
		}
	}
	return strings.Join(found, "\n")
}

// start starts a script of the test as a group and waits until it has
// printed "ready" as often as the script says so. A line "pid <n>" before
// the last one names a process of the script. The script receives no environment but a search path.
func start(t *testing.T, script string) started {
	t.Helper()
	return startIn(t.Context(), t, script)
}

// startIn starts a script as start does, as a child of the invocation
// of ctx.
func startIn(ctx context.Context, t *testing.T, script string) started {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create a pipe: got error %v, want none", err)
	}
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "/bin/sh", "-c", script) //nolint:gosec // The script is a text of the test.
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdout = writer
	group, err := Start(ctx, cmd)
	_ = writer.Close()
	if err != nil {
		t.Fatalf("Start: got error %v, want none", err)
	}
	t.Cleanup(func() {
		// The test leaves no process behind.
		if group.exists() {
			_ = syscall.Kill(-group.id, syscall.SIGKILL)
		}
		_ = group.Wait()
		group.Leave()
		_ = reader.Close()
	})
	s := started{group: group, pids: []int{group.id}}
	waiting := strings.Count(script, "echo ready")
	lines := bufio.NewScanner(reader)
	for lines.Scan() {
		line := lines.Text()
		if line == "ready" {
			if waiting--; waiting == 0 {
				return s
			}
		}
		if number, found := strings.CutPrefix(line, "pid "); found {
			pid, err := strconv.Atoi(number)
			if err != nil {
				t.Fatalf("line %q of the script: got error %v, want a process identifier", line, err)
			}
			s.pids = append(s.pids, pid)
		}
	}
	t.Fatalf("output of the script: got its end, want the line ready")
	return s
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

// wantGone waits for processes to end and fails the test for one that
// still runs after a generous time.
func wantGone(t *testing.T, pids ...int) {
	t.Helper()
	const limit = 10 * time.Second
	deadline := time.Now().Add(limit)
	for _, pid := range pids {
		for !gone(pid) {
			if time.Now().After(deadline) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Errorf("process %d: got a process that still runs after %s, want none", pid, limit)
				break
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// signalOf returns the signal that ended the leader of a group, from the
// result of its wait, and 0 for a leader that ended with an exit status.
func signalOf(t *testing.T, waited error) syscall.Signal {
	t.Helper()
	var ended *exec.ExitError
	if !errors.As(waited, &ended) {
		t.Fatalf("result of the wait: got %v, want the end of a process that did not succeed", waited)
	}
	state, ok := ended.Sys().(syscall.WaitStatus)
	if !ok {
		t.Fatalf("state of the process: got %T, want a wait status", ended.Sys())
	}
	if !state.Signaled() {
		return 0
	}
	return state.Signal()
}

// A command that Start started leads a session and a process group of
// its own, so it has no terminal.
//
// Spec: HKS-005, SCT-004
func TestStart_NewSession(t *testing.T) {
	s := start(t, "echo ready; exec sleep 600")
	group, err := syscall.Getpgid(s.group.id)
	if err != nil || group != s.group.id || group == syscall.Getpgrp() {
		t.Errorf("process group of the command %d: got %d and %v, want its own identifier", s.group.id, group, err)
	}
	if !procExists() {
		// The session and the terminal of a process are read from /proc,
		// which macOS does not have; Linux verifies them.
		_ = s.end(t)
		return
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(s.group.id) + "/stat")
	if err != nil {
		t.Fatalf("read the state of the command: got error %v, want none", err)
	}
	_, rest, found := strings.Cut(string(stat), ") ")
	fields := strings.Fields(rest)
	if !found || len(fields) < 5 {
		t.Fatalf("state of the command: got %q, want the fields of a process", stat)
	}
	// The fields after the name: state, parent, process group, session,
	// terminal.
	own := strconv.Itoa(s.group.id)
	if fields[2] != own || fields[3] != own {
		t.Errorf("process group and session of the command %s: got %s and %s, want its own identifier for both", own, fields[2], fields[3])
	}
	if fields[4] != "0" {
		t.Errorf("terminal of the command: got %s, want 0, which is none", fields[4])
	}
	if fields[2] == strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("process group of the command: got that of the test, want its own")
	}
	_ = s.end(t)
}

// A command that cannot be started gives the error of the start.
func TestStart_Fails(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "true")
	cmd.Env = []string{}
	cmd.Dir = t.TempDir() + "/folder-that-does-not-exist"
	group, err := Start(t.Context(), cmd)
	if err == nil || group != nil {
		t.Fatalf("Start in a folder that does not exist: got a group and the error %v, want no group and an error", err)
	}
}

// Wait returns how the leader ended and signals nothing: a process that
// the leader left behind keeps running.
//
// Spec: SCT-004
func TestGroup_Wait(t *testing.T) {
	s := start(t, "sleep 600 >/dev/null 2>&1 &\necho \"pid $!\"\necho ready\nexit 3")
	waited := s.group.Wait()
	var ended *exec.ExitError
	if !errors.As(waited, &ended) || ended.ExitCode() != 3 {
		t.Errorf("Wait: got %v, want the exit status 3", waited)
	}
	if again := s.group.Wait(); !errors.Is(again, waited) {
		t.Errorf("Wait a second time: got %v, want the same result %v", again, waited)
	}
	select {
	case <-s.group.Done():
	default:
		t.Errorf("Done after Wait: got an open channel, want a closed one")
	}
	child := s.pids[1]
	if gone(child) {
		t.Errorf("process that the leader left behind: got none, want it to run on")
	}
	// End reaches what is left of the group.
	if err := s.end(t); !errors.Is(err, waited) {
		t.Errorf("End after the leader ended: got %v, want the result of the wait %v", err, waited)
	}
	wantGone(t, child)
}

// End sends SIGTERM to the whole group and returns when the group is
// gone, without the delay.
//
// Spec: HKS-014, SCT-004
func TestGroup_End(t *testing.T) {
	tests := []struct {
		name   string
		script string
	}{
		{name: "one_process", script: "echo ready; exec sleep 600"},
		{name: "children_in_the_background", script: child + " &\n" + child + " &\nwait"},
		{name: "child_of_a_child", script: `sh -c 'echo "pid $$"; sh -c "echo pid \$\$; echo ready; exec sleep 600" & wait' &` + "\nwait"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := start(t, tt.script)
			if got := signalOf(t, s.end(t)); got != syscall.SIGTERM {
				t.Errorf("signal that ended the leader: got %d, want SIGTERM (%d)", got, syscall.SIGTERM)
			}
			if want := strings.Count(tt.script, "pid ") + 1; len(s.pids) != want {
				t.Errorf("processes of the script: got %v, want %d", s.pids, want)
			}
			wantGone(t, s.pids...)
			if s.group.exists() {
				t.Errorf("group after End: got one that exists, want none")
			}
		})
	}
}

// A group that still exists after the delay receives SIGKILL: a leader
// that ignores SIGTERM, and a process that the leader started and that
// ignores it while the leader does not.
//
// Spec: HKS-014, SCT-004
func TestGroup_End_AfterTheDelay(t *testing.T) {
	const delay = 50 * time.Millisecond
	tests := []struct {
		name   string
		script string
		// leader is the signal that ends the leader.
		leader syscall.Signal
	}{
		{name: "leader_ignores_the_first_signal", script: "trap '' TERM\necho ready\nsleep 600", leader: syscall.SIGKILL},
		{
			name:   "child_ignores_the_first_signal",
			script: "sh -c 'trap \"\" TERM; echo \"pid $$\"; echo ready; exec sleep 600' &\nwait",
			leader: syscall.SIGTERM,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := start(t, tt.script)
			begun := time.Now()
			waited := s.group.End(delay)
			took := time.Since(begun)
			if got := signalOf(t, waited); got != tt.leader {
				t.Errorf("signal that ended the leader: got %d, want %d", got, tt.leader)
			}
			// A process that ignores SIGTERM ends by SIGKILL only, which
			// is sent after the delay.
			if took < delay {
				t.Errorf("time of End: got %s, want the delay of %s or more", took, delay)
			}
			wantGone(t, s.pids...)
		})
	}
}

// A group is a child of the invocation: when the invocation ends at
// once, every process of the group is killed, without the delay, and
// nothing is started afterwards. A group that was left is not ended.
//
// Spec: HKS-014, CLI-033
func TestGroup_InvocationEndsAtOnce(t *testing.T) {
	const ignoring = "sh -c 'trap \"\" TERM; echo \"pid $$\"; echo ready; exec sleep 600' &\ntrap '' TERM\nwait"
	t.Run("running_group", func(t *testing.T) {
		ctx, control := stop.NewContext(t.Context())
		s := startIn(ctx, t, ignoring)
		control.EndAtOnce()
		// Only the end at once ends the group: no test waits for the
		// delay.
		if got := signalOf(t, s.end(t)); got != syscall.SIGKILL {
			t.Errorf("signal that ended the leader: got %d, want SIGKILL (%d)", got, syscall.SIGKILL)
		}
		wantGone(t, s.pids...)
		s.group.Leave()

		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "true")
		cmd.Env = []string{}
		if group, err := Start(ctx, cmd); !errors.Is(err, stop.ErrEnded) || group != nil {
			t.Errorf("Start after the end at once: got a group and the error %v, want no group and stop.ErrEnded", err)
		}
	})
	t.Run("group_that_was_left", func(t *testing.T) {
		ctx, control := stop.NewContext(t.Context())
		s := startIn(ctx, t, "sleep 600 >/dev/null 2>&1 &\necho \"pid $!\"\necho ready")
		if waited := s.group.Wait(); waited != nil {
			t.Fatalf("Wait: got %v, want the exit status 0", waited)
		}
		s.group.Leave()
		s.group.Leave()
		control.EndAtOnce()
		child := s.pids[1]
		if gone(child) {
			t.Errorf("process of a group that was left, after the end at once: got none, want it to run on")
		}
		if err := syscall.Kill(child, syscall.SIGKILL); err != nil {
			t.Errorf("end the process of the test: got error %v, want none", err)
		}
		wantGone(t, child)
	})
}

// A group whose leader was waited for and that has no member is not
// signalled, and End returns at once.
func TestGroup_End_GroupIsGone(t *testing.T) {
	s := start(t, "echo ready")
	waited := s.group.Wait()
	if waited != nil {
		t.Fatalf("Wait: got %v, want the exit status 0", waited)
	}
	if err := s.end(t); err != nil {
		t.Errorf("End of a group that is gone: got %v, want the result of the wait", err)
	}
}

// Spec: HKS-014, SCT-004
func TestKillDelay(t *testing.T) {
	if KillDelay != 5*time.Second {
		t.Errorf("KillDelay: got %s, want 5s", KillDelay)
	}
}
