// Package stop holds what the orderly end of an invocation is made of: the
// interrupt and termination signals, the reason for which the work of an
// invocation ends before it is complete, and the child processes that are
// ended when the invocation ends at once.
//
// The command line receives the signals and ends the context of the work
// with a reason: a signal, or the limit of the option --timeout. Every
// package that reports the end of its work reads the reason from its
// context with Reason, so that the two are told apart wherever they are
// reported. Work that must be completed in spite of the reason, such as
// the closing of connections, runs under context.WithoutCancel, which
// keeps the values of the context.
//
// The package receives no signal itself: only the main function does.
package stop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Signal is an interrupt or termination signal. The zero value is no
// signal.
type Signal int

// The signals that end an invocation.
const (
	// Interrupt is SIGINT.
	Interrupt Signal = iota + 1
	// Terminate is SIGTERM.
	Terminate
	// Hangup is SIGHUP, which is treated as SIGTERM.
	Hangup
)

// FromOS returns the signal that a signal of the operating system stands
// for. It reports false for every signal that does not end an invocation.
func FromOS(received os.Signal) (Signal, bool) {
	switch received {
	case os.Interrupt:
		return Interrupt, true
	case syscall.SIGTERM:
		return Terminate, true
	case syscall.SIGHUP:
		return Hangup, true
	default:
		return 0, false
	}
}

// String returns the name of the signal, such as "SIGINT".
func (s Signal) String() string {
	switch s {
	case Interrupt:
		return "SIGINT"
	case Terminate:
		return "SIGTERM"
	case Hangup:
		return "SIGHUP"
	default:
		return "no signal"
	}
}

// Class returns the exit class of an invocation that the signal ended:
// 130 after SIGINT, and 143 after SIGTERM or SIGHUP.
func (s Signal) Class() exit.Class {
	if s == Interrupt {
		return exit.Interrupted
	}
	return exit.Terminated
}

// EndError is the reason for which the work of an invocation ended before
// it was complete. It is the cause of the context of that work. Exactly
// one of Signal and Limit is set.
type EndError struct {
	// Signal is the signal that ended the work.
	Signal Signal
	// Limit is the value of the option --timeout whose limit ended the
	// work, and LimitText that value as it was typed.
	Limit     time.Duration
	LimitText string
}

// Error states the reason.
func (e *EndError) Error() string {
	if e.Signal != 0 {
		return fmt.Sprintf("the signal %s ended the work of the invocation", e.Signal)
	}
	return fmt.Sprintf("the limit of --timeout %s ended the work of the invocation", e.LimitText)
}

// Reason returns the reason for which the context of the work of an
// invocation ended. It reports false while the context has not ended and
// for a context that ended for another reason, such as the deadline of a
// single step.
func Reason(ctx context.Context) (*EndError, bool) {
	var reason *EndError
	if errors.As(context.Cause(ctx), &reason) {
		return reason, true
	}
	return nil, false
}

// WithTimeout returns a context that ends when the limit of the option
// --timeout is reached, with that reason. The text is the value of the
// option as it was typed. The caller calls the returned function when the
// work has ended.
func WithTimeout(ctx context.Context, limit time.Duration, text string) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, limit, &EndError{Limit: limit, LimitText: text})
}

// ErrEnded reports that the invocation has ended at once: nothing is
// started for it any more.
var ErrEnded = errors.New("stop: the invocation has ended at once")

// Control holds what an invocation ends when it ends at once, without
// waiting for a step: its child processes, and the functions that remove
// what it would otherwise leave on the operator machine. The context of
// the invocation carries it, also behind context.WithoutCancel.
type Control struct {
	mu        sync.Mutex
	ended     bool
	sequence  int
	processes map[int]child
	functions map[int]func()
}

// child is a noted child process.
type child struct {
	process *os.Process
	// group states that the process leads a process group of its own,
	// which is ended as a whole.
	group bool
}

// controlKey is the key of the Control in a context.
type controlKey struct{}

// NewContext returns a context that carries a new Control, and the
// Control.
func NewContext(ctx context.Context) (context.Context, *Control) {
	control := &Control{processes: map[int]child{}, functions: map[int]func(){}}
	return context.WithValue(ctx, controlKey{}, control), control
}

// controlOf returns the Control that the context carries, or nil.
func controlOf(ctx context.Context) *Control {
	control, _ := ctx.Value(controlKey{}).(*Control)
	return control
}

// Start starts a child process of the invocation through start and notes
// it, so that it is ended when the invocation ends at once. The caller
// calls the returned function when it has waited for the process. After
// the invocation has ended at once, nothing is started and the error is
// ErrEnded. A context without a Control starts the process and notes
// nothing.
func Start(ctx context.Context, start func() (*os.Process, error)) (forget func(), err error) {
	return note(ctx, start, false)
}

// StartGroup starts a child process of the invocation that leads a
// process group of its own, as Start does, and notes the group: when the
// invocation ends at once, every process of the group is ended with
// SIGKILL, not its leader alone. A hook entry and a secret command run in
// such a group (docs/spec/13-hooks.md, HKS-014; docs/spec/12-secrets.md,
// SCT-004). The caller calls the returned function when the group is
// gone or is left to itself: the group is known by the identifier of its
// leader, which is free for another process once the leader was waited
// for and the group has no member.
func StartGroup(ctx context.Context, start func() (*os.Process, error)) (forget func(), err error) {
	return note(ctx, start, true)
}

// note starts a child process through start and notes it, as a process
// or as the leader of a process group.
func note(ctx context.Context, start func() (*os.Process, error), group bool) (forget func(), err error) {
	control := controlOf(ctx)
	if control == nil {
		_, err := start()
		return func() {}, err
	}
	// The lock is held while the process is started: an end at once either
	// finds the process or prevents its start.
	control.mu.Lock()
	defer control.mu.Unlock()
	if control.ended {
		return nil, ErrEnded
	}
	process, err := start()
	if err != nil {
		return nil, err
	}
	control.sequence++
	key := control.sequence
	control.processes[key] = child{process: process, group: group}
	return func() {
		control.mu.Lock()
		defer control.mu.Unlock()
		delete(control.processes, key)
	}, nil
}

// AtOnce notes a function that runs when the invocation ends at once,
// after its child processes were ended. The function must not wait: it
// removes what the invocation would leave on the operator machine. The
// caller calls the returned function when the orderly way has done that
// work. After the invocation has ended at once, the function is not
// noted: it runs before AtOnce returns.
func AtOnce(ctx context.Context, f func()) (forget func()) {
	control := controlOf(ctx)
	if control == nil {
		return func() {}
	}
	control.mu.Lock()
	if control.ended {
		control.mu.Unlock()
		f()
		return func() {}
	}
	defer control.mu.Unlock()
	control.sequence++
	key := control.sequence
	control.functions[key] = f
	return func() {
		control.mu.Lock()
		defer control.mu.Unlock()
		delete(control.functions, key)
	}
}

// EndAtOnce ends the noted child processes with SIGKILL and runs the
// noted functions, in the order in which they were noted. It waits for no
// process. From then on Start starts nothing. A second call does nothing.
func (c *Control) EndAtOnce() {
	for _, f := range c.end() {
		f()
	}
}

// end ends the noted child processes and returns the noted functions.
// The functions run without the lock, so that one of them may be
// forgotten while it runs.
func (c *Control) end() []func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ended {
		return nil
	}
	c.ended = true
	for _, noted := range c.processes {
		// A process that has ended needs no signal, and the invocation
		// ends whether or not the signal could be sent.
		if noted.group {
			// The processes that the leader started and that stayed in
			// its group end with it.
			_ = syscall.Kill(-noted.process.Pid, syscall.SIGKILL)
		}
		_ = noted.process.Kill()
	}
	var functions []func()
	for key := 1; key <= c.sequence; key++ {
		if f, noted := c.functions[key]; noted {
			functions = append(functions, f)
		}
	}
	c.processes, c.functions = map[int]child{}, map[int]func(){}
	return functions
}
