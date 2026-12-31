// Package subprocess holds what the places that run a declared command on
// the operator machine share: the start of a command without a terminal,
// as the leader of a session and of a process group of its own, the one
// way in which such a group is ended, and the variables that a declared
// command takes over from the environment of starshift.
//
// A hook entry (docs/spec/13-hooks.md, HKS-005, HKS-006, HKS-014) and a
// secret command (docs/spec/12-secrets.md, SCT-004, SCT-005) are declared
// commands, and the requirements state these parts in the same words for
// both. The package names no program and holds no text of a command: the
// place that runs a declared command creates the command itself, with the
// program that its requirement names, and hands it to Start.
//
// A command that Start started is a child process of the invocation: it
// is noted with the package stop, so that its whole process group is
// ended when the invocation ends at once (docs/spec/15-cli-and-output.md,
// CLI-033).
package subprocess

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/stop"
)

// KillDelay is the time between the SIGTERM and the SIGKILL that end the
// process group of a declared command (HKS-014, SCT-004).
const KillDelay = 5 * time.Second

// groupPoll is the interval at which a process group that is being ended
// is looked at.
const groupPoll = 10 * time.Millisecond

// Group is a command that runs as the leader of a session and of a
// process group of its own, together with the processes that it started
// and that stayed in its group. Its methods are safe for concurrent use.
type Group struct {
	cmd *exec.Cmd
	// id is the identifier of the process group, which is that of its
	// leader.
	id int
	// waiting starts the wait for the leader once.
	waiting sync.Once
	// done is closed when the leader was waited for. err is then the
	// result of the wait.
	done chan struct{}
	err  error
	// leaving forgets the group as a child of the invocation once.
	leaving sync.Once
	forget  func()
}

// Start starts a command in a new session, so that it has no terminal
// and leads a process group of its own. The command is one that the
// caller created and did not start; Start sets its process attributes and
// nothing else of it.
//
// The group is a child of the invocation of ctx: when the invocation
// ends at once, every process of the group is ended with SIGKILL. After
// that moment nothing is started, and the error is stop.ErrEnded. The
// context ends nothing else: the caller ends the group with End.
//
// The caller waits for the command with Wait or with End, and calls
// Leave when the command has ended: the group holds a process of the
// system and a note of the invocation until then.
func Start(ctx context.Context, cmd *exec.Cmd) (*Group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	forget, err := stop.StartGroup(ctx, func() (*os.Process, error) {
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return cmd.Process, nil
	})
	if err != nil {
		return nil, err
	}
	return &Group{cmd: cmd, id: cmd.Process.Pid, done: make(chan struct{}), forget: forget}, nil
}

// Leave leaves the group to itself: from now on the invocation ends none
// of its processes, also when it ends at once. The caller calls it when
// the command has ended. A process that the command left behind keeps
// running. A second call does nothing.
func (g *Group) Leave() {
	g.leaving.Do(g.forget)
}

// Done returns a channel that is closed when the leader of the group has
// ended and was waited for. The first call starts the wait. A process
// that the leader started can still run then.
func (g *Group) Done() <-chan struct{} {
	g.waiting.Do(func() {
		go func() {
			g.err = g.cmd.Wait()
			close(g.done)
		}()
	})
	return g.done
}

// Wait waits for the leader of the group and returns the result of the
// wait, as the method Wait of the command returns it. It sends no signal:
// a process that the leader left behind keeps running.
func (g *Group) Wait() error {
	<-g.Done()
	return g.err
}

// End ends the group in the one way of HKS-014 and SCT-004: the group
// receives SIGTERM and, where it still exists after the delay, SIGKILL.
// End returns the result of the wait for the leader, when the group is
// gone or directly after the SIGKILL.
func (g *Group) End(delay time.Duration) error {
	select {
	case <-g.done:
		// The leader was waited for, so its identifier is free for
		// another process once the group has no member. The group is
		// looked at directly before the signal.
		if g.exists() {
			_ = syscall.Kill(-g.id, syscall.SIGTERM)
		}
	default:
		// The wait for the leader has not returned: while the leader is
		// not waited for, the group cannot be that of another process.
		_ = syscall.Kill(-g.id, syscall.SIGTERM)
	}
	done := g.Done()
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		return g.kill(done)
	}
	// The leader has ended. A process that it started can remain in its
	// group, which exists for as long as it has a member.
	poll := time.NewTicker(groupPoll)
	defer poll.Stop()
	for g.exists() {
		select {
		case <-timer.C:
			return g.kill(done)
		case <-poll.C:
		}
	}
	return g.err
}

// kill sends SIGKILL to the group and returns the result of the wait for
// the leader. A group whose leader was waited for is looked at again
// directly before the signal, so that the signal reaches the group of the
// command only.
func (g *Group) kill(done <-chan struct{}) error {
	select {
	case <-done:
		if g.exists() {
			_ = syscall.Kill(-g.id, syscall.SIGKILL)
		}
	default:
		_ = syscall.Kill(-g.id, syscall.SIGKILL)
		<-done
	}
	return g.err
}

// exists reports whether the process group has a member.
func (g *Group) exists() bool {
	return syscall.Kill(-g.id, 0) == nil
}
