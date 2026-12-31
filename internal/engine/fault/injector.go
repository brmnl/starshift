package fault

import (
	"context"
	"slices"
	"sync"
)

// Interface names one of the interfaces through which a run reaches a
// server.
type Interface int

// The interfaces. A request to the ingress container is a request to the
// engine.
const (
	// EngineRequest is a request to Docker Engine.
	EngineRequest Interface = iota + 1
	// FixedScript is a fixed script.
	FixedScript
)

// Call is one call of a run through an interface: one step boundary.
type Call struct {
	// Number is the number of the boundary in its run, counted from 1,
	// and Local its number among the boundaries of its server.
	Number int
	Local  int
	// Server is the name of the server.
	Server    string
	Interface Interface
	// Op is the name of the method of the engine interface, or the name
	// of the fixed script.
	Op string
	// Container, Network, Volume, Image and Exec are the objects that the
	// request names, where it names one.
	Container string
	Network   string
	Volume    string
	Image     string
	Exec      string
	// Labels are the labels of the container that the request creates.
	Labels map[string]string
	// Path is the path of the file or directory that a fixed script
	// changes or reads, relative to the state directory.
	Path string
	// Changes states that the call changes the server.
	Changes bool
	// Late states that the daemon may carry the request out after its
	// client is gone, so that the interruption Late applies to it.
	Late bool

	// Done states that the call reached the server and was carried out.
	Done bool
	// Created is the identifier that the server answered to a creation.
	Created string
	// Err is the error that the server answered, when the call was
	// carried out.
	Err error
}

// Observer sees the calls of a run that reach a server. A Monitor is one.
type Observer interface {
	// Before is called when a call is about to be carried out, or to be
	// sent and carried out late.
	Before(ctx context.Context, call Call)
	// After is called when a call was carried out, with its answer.
	After(ctx context.Context, call Call)
}

// Injector numbers the step boundaries of one run and applies one
// interruption to it. A run reaches its servers only through the wrappers
// that Engine and Runner return. An Injector serves one run and is safe
// for use by several goroutines; it carries out one call at a time.
type Injector struct {
	plan Interruption

	mu    sync.Mutex
	calls []Call
	// local counts the boundaries of each server.
	local map[string]int
	fired bool
	dead  bool
	// second states that a second signal arrives before the next
	// boundary.
	second     bool
	lost       map[string]bool
	unlocked   map[string]bool
	late       []lateRequest
	observers  []Observer
	after      map[int][]func()
	loseLock   func(server string)
	cancel     context.CancelCauseFunc
	violations []Violation
}

// lateRequest is a request that the daemon carries out after its client
// is gone: the number of its boundary, and what carries it out.
type lateRequest struct {
	number int
	do     func() (string, error)
}

// NewInjector returns an injector that applies the interruption. With the
// kind None it only numbers the boundaries.
func NewInjector(plan Interruption) *Injector {
	return &Injector{
		plan:     plan,
		local:    map[string]int{},
		lost:     map[string]bool{},
		unlocked: map[string]bool{},
		after:    map[int][]func(){},
	}
}

// Context returns the context of the run: a context that is cancelled
// with the cause ErrProcessDied when the process dies, and with
// SignalReason when a signal arrives. The returned function must be
// called.
func (i *Injector) Context(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	i.mu.Lock()
	i.cancel = cancel
	i.mu.Unlock()
	return ctx, func() { cancel(context.Canceled) }
}

// Observe adds an observer of the calls of the run.
func (i *Injector) Observe(o Observer) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.observers = append(i.observers, o)
}

// OnLockLost sets what ends the lock of the run on a server when the
// interruption LockLost is applied: what a failed heartbeat of the lock
// session leaves.
func (i *Injector) OnLockLost(lose func(server string)) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.loseLock = lose
}

// AfterBoundary calls f once the boundary with the number was carried
// out, before its caller continues.
func (i *Injector) AfterBoundary(number int, f func()) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.after[number] = append(i.after[number], f)
}

// Boundaries returns the number of boundaries of the run so far.
func (i *Injector) Boundaries() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return len(i.calls)
}

// Calls returns the calls of the run so far, in their order.
func (i *Injector) Calls() []Call {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.calls)
}

// Fired reports whether the interruption was applied: whether the run
// reached its boundary.
func (i *Injector) Fired() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.fired
}

// Violations returns the changing requests that the run sent after it had
// lost its lock.
func (i *Injector) Violations() []Violation {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.violations)
}

// DeliverLate carries out the requests that the interruption Late held
// back, and returns their calls with the answers of the server, which no
// client received. The scenario helper calls it after the next run has
// begun.
func (i *Injector) DeliverLate() []Call {
	i.mu.Lock()
	late := i.late
	i.late = nil
	i.mu.Unlock()
	var delivered []Call
	for _, request := range late {
		created, err := request.do()
		i.mu.Lock()
		call := &i.calls[request.number-1]
		call.Done, call.Created, call.Err = true, created, err
		delivered = append(delivered, *call)
		i.mu.Unlock()
	}
	return delivered
}

// LateObserver is an Observer that also learns of the requests of an
// earlier run that the daemon carried out while its own run was under
// way. A Monitor is one.
type LateObserver interface {
	// CarriedOut is called when a request of an earlier run was carried
	// out, with its answer, which no client received.
	CarriedOut(ctx context.Context, call Call)
}

// carriedOut tells the observers of the run of the requests of an earlier
// run that were carried out late. It is called from a function of
// AfterBoundary, which runs while the injector carries out a call.
func (i *Injector) carriedOut(ctx context.Context, calls []Call) {
	for _, o := range i.observers {
		late, ok := o.(LateObserver)
		if !ok {
			continue
		}
		for _, call := range calls {
			late.CarriedOut(ctx, call)
		}
	}
}

// step is one boundary: it numbers the call, applies the interruption
// when the call is its boundary, and carries the call out otherwise. It
// returns nil when the caller receives the answer of the server, and the
// cause of the failure otherwise.
func (i *Injector) step(ctx context.Context, call Call, do func(ctx context.Context) (created string, err error)) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	// Nothing reaches a server after the death of the process, and a dead
	// process makes no call that could be counted.
	if i.dead {
		return ErrProcessDied
	}
	call.Number = len(i.calls) + 1
	i.local[call.Server]++
	call.Local = i.local[call.Server]
	i.calls = append(i.calls, call)
	recorded := &i.calls[len(i.calls)-1]
	if i.second {
		// The second signal ends the process before this request is sent.
		i.die()
		return ErrProcessDied
	}
	if i.lost[call.Server] {
		return ErrConnectionLost
	}
	if i.unlocked[call.Server] && call.Changes && call.Interface == EngineRequest {
		i.violations = append(i.violations, Violation{
			Invariant: 1,
			Server:    call.Server,
			Boundary:  call.Number,
			Message:   call.Op + " was sent after the lock was lost",
		})
		return ErrLockLost
	}

	kind := None
	at := call.Number
	if i.plan.Server != "" {
		at = call.Local
	}
	if !i.fired && i.plan.At == at && (i.plan.Server == "" || i.plan.Server == call.Server) {
		kind = i.plan.Kind
		i.fired = kind != None
	}
	switch kind {
	case DeathBefore:
		i.die()
		return ErrProcessDied
	case LostBefore:
		i.lost[call.Server] = true
		return ErrConnectionLost
	case Late:
		// The process sent the request, so the observers see it now. The
		// daemon carries it out later, without its client.
		for _, o := range i.observers {
			o.Before(ctx, call)
		}
		detached := context.WithoutCancel(ctx)
		i.late = append(i.late, lateRequest{number: call.Number, do: func() (string, error) { return do(detached) }})
		i.lost[call.Server] = true
		return ErrConnectionLost
	}

	for _, o := range i.observers {
		o.Before(ctx, call)
	}
	recorded.Created, recorded.Err = do(ctx)
	recorded.Done = true
	for _, o := range i.observers {
		o.After(ctx, *recorded)
	}
	for _, f := range i.after[call.Number] {
		f()
	}
	delete(i.after, call.Number)

	switch kind {
	case DeathAfter:
		i.die()
		return ErrProcessDied
	case LostAfter:
		i.lost[call.Server] = true
		return ErrConnectionLost
	case LockLost:
		i.unlocked[call.Server] = true
		if i.loseLock != nil {
			i.loseLock(call.Server)
		}
	case Signal, SignalTwice:
		// The answer of the request arrived before the signal.
		if i.cancel != nil {
			i.cancel(SignalReason())
		}
		i.second = kind == SignalTwice
	}
	return nil
}

// unreachable returns the cause for which nothing reaches a server any
// more: the death of the process or the loss of the connection. It
// returns nil for a server that the run still reaches.
func (i *Injector) unreachable(server string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	switch {
	case i.dead:
		return ErrProcessDied
	case i.lost[server]:
		return ErrConnectionLost
	}
	return nil
}

// die marks the process as dead and cancels the context of the run. The
// caller holds the lock.
func (i *Injector) die() {
	i.dead = true
	if i.cancel != nil {
		i.cancel(ErrProcessDied)
	}
}
