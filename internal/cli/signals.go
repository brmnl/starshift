package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/stop"
)

const (
	// stopLimit is the time that the orderly stop may take. At the limit
	// the invocation ends as after a second signal.
	stopLimit = 60 * time.Second
	// lineLimit is the time that the frame waits for a line about a signal
	// to be written, so that a standard error that takes nothing does not
	// keep the invocation from ending.
	lineLimit = time.Second
)

// frameHooks lets a test follow the frame of an invocation and take the
// place of its clock.
type frameHooks struct {
	// noted is called each time the frame has taken a signal: the line of
	// the signal is written and, for the signal that begins the orderly
	// stop, the context of the work has ended.
	noted func()
	// ended is called when the goroutine of the command has ended, also
	// after Run has returned without waiting for it.
	ended func()
	// after returns the channel that states that the limit of the orderly
	// stop is reached.
	after func(limit time.Duration) <-chan time.Time
	// timeLimit returns the context of the work that the limit of
	// --timeout ends, as stop.WithTimeout does, and the function that
	// releases it.
	timeLimit func(ctx context.Context, limit time.Duration, text string) (context.Context, context.CancelFunc)
	// ingressRepository is the repository from which an ingress is
	// created where the configuration fixes no image. Empty means the
	// repository of the image of the project. A test names a registry of
	// its own here, because a test contacts no public registry.
	ingressRepository string
	// build, when set, takes the place of the build with Buildx and of the
	// check of Buildx and of the builder among the prerequisites, and
	// returns the image ID of an image that the local image store holds.
	// A test of a deployment that builds sets it where the machine of the
	// test has no Buildx of the minimum version.
	build func(ctx context.Context, request buildRequest) (string, error)
	// acme names the ACME test server of a test and the file of its root
	// certificate below the directory of the ingress configuration, which
	// certificates of the mode auto come from in place of Let's Encrypt.
	// Nil means Let's Encrypt.
	acme *ingress.ACME
	// lookup, when set, takes the place of the resolver of the operator
	// machine for the host names of routes: a test asks no name server.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// connect, when set, takes the place of the TCP connections to the
	// addresses of a host name whose certificate is pending.
	connect func(ctx context.Context, to netip.AddrPort) error
}

// ending is the state of the end of one invocation. The frame, which
// receives the signals, and the command share it.
type ending struct {
	// emit writes the line of an event of the stop through the gate of
	// standard error, and last that of the event that ends the invocation
	// at once, to the given writer. An invocation that presents itself
	// through an output.Run gives its events to that Run instead.
	emit func(output.Event)
	last func(output.Event, io.Writer)

	mu sync.Mutex
	// orderly states that the command ends in an orderly way: the first
	// signal ends the context of its work, and the frame waits for it.
	orderly bool
	// atOnce states that the invocation has ended at once.
	atOnce bool
	// closing states that the command is past its work on the servers and
	// runs the hook entries that follow it. The bound of the orderly stop
	// does not count them.
	closing bool

	// begun is closed when the orderly stop has begun.
	begun     chan struct{}
	beginOnce sync.Once
}

// send writes the line of an event of the stop through the presentation
// of the invocation.
func (e *ending) send(event output.Event) {
	e.mu.Lock()
	emit := e.emit
	e.mu.Unlock()
	emit(event)
}

// sendLast writes the line of the event that ends the invocation at once.
// The gates are shut by then, and the line passes through w.
func (e *ending) sendLast(event output.Event, w io.Writer) {
	e.mu.Lock()
	last := e.last
	e.mu.Unlock()
	last(event, w)
}

// present makes the events of the stop reach the presentation of a
// command, and returns the function that gives them back to the lines of
// the frame.
func (e *ending) present(run *output.Run) (restore func()) {
	e.mu.Lock()
	emit, last := e.emit, e.last
	e.emit, e.last = run.Emit, run.EmitLast
	e.mu.Unlock()
	return func() {
		e.mu.Lock()
		e.emit, e.last = emit, last
		e.mu.Unlock()
	}
}

// enter states that the command ends in an orderly way from now on. It
// reports false when the invocation has ended at once: the command then
// starts nothing.
func (e *ending) enter() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.orderly = !e.atOnce
	return e.orderly
}

// stops reports whether the command ends in an orderly way. When it does
// not, the invocation has ended at once from here on.
func (e *ending) stops() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.atOnce = !e.orderly
	return e.orderly
}

// after states that only the hook entries that run after the operation,
// and the result, are left (docs/spec/15-cli-and-output.md, CLI-032).
func (e *ending) after() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closing = true
}

// closes reports whether after was called.
func (e *ending) closes() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closing
}

// giveUp states that the invocation has ended at once.
func (e *ending) giveUp() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.atOnce = true
}

// begin states that the orderly stop has begun.
func (e *ending) begin() {
	e.beginOnce.Do(func() { close(e.begun) })
}

// gate is a standard stream of an invocation. It passes one write at a
// time to the stream, and none that begins after it was shut: from the
// end at once on, the command writes nothing more, whatever it still does.
// The gate cuts no write that had begun before: the stream takes it
// completely, or it is cut where the process ends while the stream still
// takes it. Nothing waits for it.
type gate struct {
	w    io.Writer
	mu   sync.Mutex
	shut atomic.Bool
	// ended states that the invocation has ended: the line of the frame
	// passes no more either.
	ended atomic.Bool
	// failed is the error of the first write that failed, and passed
	// states that the stream took something.
	failed error
	passed bool
}

// failure returns the error of the first write that failed, or nil, and
// whether the stream took anything.
func (g *gate) failure() (err error, passed bool) { //nolint:revive // The error is the first question, and no error of the method.
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.failed, g.passed
}

// Write writes to the stream, or drops what was written to a shut gate.
func (g *gate) Write(p []byte) (int, error) {
	if g.shut.Load() {
		return len(p), nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.shut.Load() {
		return len(p), nil
	}
	n, err := g.w.Write(p)
	g.passed = g.passed || n > 0
	if err != nil && g.failed == nil {
		g.failed = err
	}
	return n, err
}

// pastGate writes the line of the frame to the stream of a gate that is
// shut for the command. The line follows a write that had begun, so that
// neither is torn.
type pastGate struct{ gate *gate }

// Write writes to the stream, or drops what is written after the end of
// the invocation.
func (p pastGate) Write(text []byte) (int, error) {
	p.gate.mu.Lock()
	defer p.gate.mu.Unlock()
	if p.gate.ended.Load() {
		return len(text), nil
	}
	return p.gate.w.Write(text)
}

// guard prepares the invocation for its end: the standard streams pass
// through gates, and the lines about signals are written to standard
// error at every verbosity.
func (a *app) guard() {
	a.stdout, a.stderr = &gate{w: a.inv.Stdout}, &gate{w: a.inv.Stderr}
	a.inv.Stdout, a.inv.Stderr = a.stdout, a.stderr
	lines := output.NewMessages(a.stderr, output.Settings{})
	terminal := a.inv.Terminals.Stderr
	a.ending = &ending{
		begun: make(chan struct{}),
		last: func(e output.Event, w io.Writer) {
			_ = output.NewMessages(w, output.Settings{}).Stopping(e, "", terminal)
		},
		emit: func(e output.Event) {
			// A line that cannot be written changes nothing: the invocation
			// ends as the signal demands. This invocation has no operation
			// identifier.
			_ = lines.Stopping(e, "", terminal)
		},
	}
}

// supervise runs the work of the invocation and ends it as the signals
// demand. It is the one place that receives the signals of the
// invocation.
//
// The work runs with a context that carries the child processes of the
// invocation. Until the command states that it ends in an orderly way,
// which a command that contacts servers does before it creates anything,
// the first signal ends the invocation at once and without a line on
// standard error: such a command has nothing to bring to an end. From
// then on the first signal is stated on standard error and ends the
// context of the work with the signal as its
// reason, and the frame waits for the command, which reports what it has
// done and returns its exit class. A second signal, and the limit of the
// orderly stop, end the invocation at once: the standard streams are shut
// for the command, one line is written past them, the child processes are ended with SIGKILL,
// and supervise returns the exit class of the first signal without
// waiting for the command. The caller ends the process.
func (a *app) supervise(ctx context.Context, work func(ctx context.Context) error) error {
	ctx, control := stop.NewContext(ctx)
	ctx, end := context.WithCancelCause(ctx)
	defer end(nil)

	done := make(chan error, 1)
	// The frame waits for this goroutine on every path but the end at
	// once, after which the process ends.
	go func() {
		done <- work(ctx)
		if a.inv.hooks.ended != nil {
			a.inv.hooks.ended()
		}
	}()

	var first stop.Signal
	received := 0
	begun := a.ending.begun
	var limit <-chan time.Time
	// take takes one signal. It reports true when the invocation ends at
	// once.
	take := func(incoming os.Signal) bool {
		signal, known := stop.FromOS(incoming)
		if !known {
			return false
		}
		received++
		if first == 0 {
			first = signal
		}
		if received == 1 {
			// A command that has nothing to stop ends at once and writes
			// no line about stopping.
			if a.ending.stops() {
				// The line is written before the work is ended, so that it
				// precedes what the command reports about its end.
				a.say(output.SignalReceived{Signal: signal.String(), Count: 1})
				end(&stop.EndError{Signal: signal})
				a.ending.begin()
				a.noted()
				return false
			}
			return true
		}
		a.sayLast(output.SignalReceived{Signal: signal.String(), Count: received})
		return true
	}
	for {
		// A signal that waits is taken before the end of the work is
		// looked at, so that two signals in a row end the invocation at
		// once.
		var incoming os.Signal
		select {
		case incoming = <-a.inv.Signals:
		default:
			select {
			case err := <-done:
				return err
			case incoming = <-a.inv.Signals:
			case <-begun:
				begun = nil
				limit = a.after(stopLimit)
				continue
			case <-limit:
				if a.ending.closes() {
					// The limits of the hook entries bound what is left.
					limit = nil
					continue
				}
				a.sayLast(output.StopLimitReached{Limit: stopLimit})
				return a.endAtOnce(control, end, first)
			}
		}
		if take(incoming) {
			return a.endAtOnce(control, end, first)
		}
	}
}

// endAtOnce ends the invocation at once: nothing more is written to the
// standard streams, the child processes are ended with SIGKILL, and what
// the invocation would leave on the operator machine is removed without
// waiting. It returns the error that carries the exit class: that of the
// first signal, or the class of a limit of --timeout that began the stop
// when no signal was received.
func (a *app) endAtOnce(control *stop.Control, end context.CancelCauseFunc, first stop.Signal) error {
	a.ending.giveUp()
	a.shut()
	a.stderr.ended.Store(true)
	control.EndAtOnce()
	end(stop.ErrEnded)
	a.noted()
	if first == 0 {
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.TimeoutInvocation,
			Message:  "the time limit of the invocation was reached, and the orderly stop did not end within its limit",
			Cause:    fmt.Sprintf("the orderly stop that the limit of --timeout began did not end within %ds", stopLimit/time.Second),
			Observed: "the command was ended at once; the state on servers can be incomplete",
			Next:     []exit.Action{{Action: "see what the servers hold", Command: "starshift status"}},
		}
	}
	return &exit.StructuredError{
		Class:    first.Class(),
		Code:     exit.InterruptedSignal,
		Message:  fmt.Sprintf("the command was ended at once after %s", first),
		Cause:    "a second signal was received, the limit of the orderly stop was reached, or the command has nothing to stop in an orderly way",
		Observed: "the command was ended at once; where it had begun to change servers, their state can be incomplete",
		Next:     []exit.Action{{Action: "run the command again"}},
	}
}

// shut ends the output of the command: no write of it that begins from
// here on reaches a standard stream.
func (a *app) shut() {
	a.stdout.shut.Store(true)
	a.stderr.shut.Store(true)
}

// say writes the line of an event of the stop and waits for it, at most
// for lineLimit.
func (a *app) say(e output.Event) {
	waitForLine(func() { a.ending.send(e) })
}

// sayLast writes the line of the event that ends the invocation at once,
// and waits for it as say does. The output of the command is shut before:
// the command still runs while the line is written, and what it then
// finishes is no longer reported (docs/spec/15-cli-and-output.md,
// CLI-033).
func (a *app) sayLast(e output.Event) {
	a.shut()
	waitForLine(func() { a.ending.sendLast(e, pastGate{a.stderr}) })
}

// waitForLine writes a line and waits for it, at most for lineLimit.
func waitForLine(write func()) {
	written := make(chan struct{})
	// A write that a full pipe holds stays behind; the gate of the stream
	// drops it when the invocation has ended at once.
	go func() {
		defer close(written)
		write()
	}()
	timer := time.NewTimer(lineLimit)
	defer timer.Stop()
	select {
	case <-written:
	case <-timer.C:
	}
}

// noted tells a test that the frame has taken a signal.
func (a *app) noted() {
	if a.inv.hooks.noted != nil {
		a.inv.hooks.noted()
	}
}

// after returns the channel that states that the limit of the orderly
// stop is reached.
func (a *app) after(limit time.Duration) <-chan time.Time {
	if a.inv.hooks.after != nil {
		return a.inv.hooks.after(limit)
	}
	return time.After(limit)
}

// withTimeLimit returns the context of the work that the limit of
// --timeout ends, and the function that releases it.
func (a *app) withTimeLimit(ctx context.Context, limit timeLimit) (context.Context, context.CancelFunc) {
	if a.inv.hooks.timeLimit != nil {
		return a.inv.hooks.timeLimit(ctx, limit.duration, limit.text)
	}
	return stop.WithTimeout(ctx, limit.duration, limit.text)
}

// What the one error of the end states where the step in progress is not
// known.
const (
	stepAtWork       = "the command was at work"
	observedCutShort = "the command ended before its work was complete"
)

// stopped returns the error of work that did not complete. When a signal
// or the limit of --timeout ended the context of the work, and err is not
// a structured error, which states its condition already, the result is
// the one error that states that end: interrupted.signal with the exit
// class of the signal, or timeout.invocation. step names the step that
// was in progress, and observed what the command had done. Every other
// error is returned as it is.
func stopped(ctx context.Context, err error, server, step, observed string) error {
	if err == nil {
		return nil
	}
	if errors.As(err, new(*exit.StructuredError)) {
		return err
	}
	reason, ended := stop.Reason(ctx)
	if !ended {
		return err
	}
	return stopError(reason, server, step, observed)
}

// stopError returns the one error of a command whose work a signal or
// the limit of --timeout ended before it was complete.
func stopError(reason *stop.EndError, server, step, observed string) *exit.StructuredError {
	if reason.Signal != 0 {
		return &exit.StructuredError{
			Class:    reason.Signal.Class(),
			Code:     exit.InterruptedSignal,
			Message:  fmt.Sprintf("the command was interrupted by %s", reason.Signal),
			Scope:    exit.Scope{Server: server},
			Cause:    fmt.Sprintf("the signal %s was received while %s", reason.Signal, step),
			Observed: observed,
			Next:     []exit.Action{{Action: "run the command again"}},
		}
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  fmt.Sprintf("the time limit of the invocation was reached: --timeout %s", reason.LimitText),
		Scope:    exit.Scope{Server: server},
		Cause:    fmt.Sprintf("the limit of %s that --timeout sets for the work of the invocation ended it while %s", reason.LimitText, step),
		Observed: observed,
		Next:     []exit.Action{{Action: "run the command again with a longer --timeout, or without the option"}},
	}
}
