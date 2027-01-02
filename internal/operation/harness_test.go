package operation

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// errLockEnded is the cause with which a test ends the lock of a run.
var errLockEnded = errors.New("the test ended the lock session")

// locks holds the locks of the run of a test, so that an interruption
// can end the lock on one server as a failed heartbeat does.
type locks struct {
	mu  sync.Mutex
	set *lock.Set
	// early holds the servers whose lock an interruption ended before
	// the run took it: at a request that a run sends to a server before
	// its lock, such as the checks of the server. A lock that is not held
	// cannot be lost, so the lock of such a server ends as soon as the
	// run has taken it.
	early map[string]bool
}

// take takes the locks as the product does and keeps them. It ends the
// lock of every server whose lock an interruption ended before.
func (l *locks) take(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error) {
	set, err := lock.Take(ctx, request, servers)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set = set
	if set != nil {
		for server := range l.early {
			if guard, held := set.Guard(server); held {
				guard.Lose(errLockEnded)
			}
		}
		l.early = nil
	}
	return set, err
}

// lose ends the lock on a server and lets the run know. Before the run
// has taken its locks, it notes the server, and take ends its lock.
func (l *locks) lose(server string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.set == nil {
		if l.early == nil {
			l.early = map[string]bool{}
		}
		l.early[server] = true
		return
	}
	if guard, held := l.set.Guard(server); held {
		guard.Lose(errLockEnded)
	}
}

// attempt is one run of a deployment in a test: through an injector,
// with the monitor of the invariants on every server.
type attempt struct {
	result Result
	events *recorder
	// calls holds the names of the boundaries of each server, in their
	// order.
	calls map[string][]string
}

// boundaries returns the boundaries of a server in one line.
func (a attempt) boundaries(server string) string {
	return strings.Join(a.calls[server], " ")
}

// plain is no interruption.
func plain() fault.Interruption { return fault.Interruption{} }

// at returns an interruption of a kind at a boundary of a server,
// counted among the boundaries of that server.
func at(kind fault.Kind, server string, boundary int) fault.Interruption {
	return fault.Interruption{Kind: kind, Server: server, At: boundary}
}

// attempt runs one deployment of a release with an interruption. change
// changes the request and the way to the servers before the run, or is
// nil. The run fails the test when it breaks an invariant of the design
// on a server, when it sends a changing request after it lost its lock,
// when the model server does not model one of its requests, and when it
// leaves a lock held.
func (w *world) attempt(ctx context.Context, run int, release planner.Release, interruption fault.Interruption, change func(*Request, fleet)) attempt {
	w.tb.Helper()
	return w.watched(ctx, interruption, func(ctx context.Context, reach fleet, events *recorder, held *locks) Result {
		request := w.request(run, release, reach, events)
		request.take = held.take
		if change != nil {
			change(&request, reach)
		}
		return Deploy(ctx, request)
	})
}

// watched runs one command of a test with an interruption: through an
// injector, with the monitor of the invariants on every server, and with
// the checks that attempt states. command runs the command once, against
// the servers and with the reporter and the locks that it is given.
func (w *world) watched(ctx context.Context, interruption fault.Interruption, command func(ctx context.Context, reach fleet, events *recorder, held *locks) Result) attempt {
	w.tb.Helper()
	var result Result
	a := w.injected(ctx, interruption, fault.Options{Release: true}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		result = command(ctx, reach, events, held)
	})
	a.result = result
	w.consistent(result)
	return a
}

// injected runs one command of a test with an interruption, through an
// injector and with the monitor of the invariants on every server, and
// returns what the command reported and the boundaries of each server.
// options states which invariants the monitors hold the servers against.
func (w *world) injected(ctx context.Context, interruption fault.Interruption, options fault.Options, command func(ctx context.Context, reach fleet, events *recorder, held *locks)) attempt {
	w.tb.Helper()
	// What the test observes does not end with the work of the run.
	observing := context.WithoutCancel(ctx)
	injector := fault.NewInjector(interruption)
	var monitors []*fault.Monitor
	var servers []fault.Server
	for _, target := range w.targets() {
		monitor, err := fault.NewMonitor(observing, target.Name, target.Engine, target.Files, options)
		if err != nil {
			w.tb.Fatalf("observe %s before the run: got %v, want no error", target.Name, err)
		}
		injector.Observe(monitor)
		monitors = append(monitors, monitor)
		servers = append(servers, fault.Server{
			Name:   target.Name,
			Engine: injector.Engine(target.Name, target.Engine),
			Runner: injector.Runner(target.Name, target.Runner),
		})
	}
	held := &locks{}
	injector.OnLockLost(held.lose)
	events := &recorder{}
	runCtx, cancel := injector.Context(ctx)
	command(runCtx, w.through(servers), events, held)
	cancel()

	a := attempt{events: events, calls: map[string][]string{}}
	if interruption.Kind != fault.None && !injector.Fired() {
		w.tb.Errorf("interruption %s: got a run that did not reach its boundary, want it applied", interruption)
	}
	for _, monitor := range monitors {
		if err := monitor.Check(observing); err != nil {
			w.tb.Fatalf("observe a server after the run: got %v, want no error", err)
		}
		for _, violation := range monitor.Violations() {
			w.tb.Errorf("invariants: got %s, want none broken", violation)
		}
	}
	for _, violation := range injector.Violations() {
		w.tb.Errorf("invariants: got %s, want none broken", violation)
	}
	for _, call := range injector.Calls() {
		a.calls[call.Server] = append(a.calls[call.Server], call.Op)
		var notModelled *model.NotModelledError
		if errors.As(call.Err, &notModelled) {
			w.tb.Errorf("%s on %s: got the answer %v, want a request that the model server models", call.Op, call.Server, call.Err)
		}
	}
	w.locksFree(observing)
	return a
}

// consistent fails the test unless a result agrees with itself: the exit
// class, the outcome and the state after follow from the outcomes of
// the servers as the tables of the specification state, every error has
// the four items of an error and a class that its code declares, and
// the errors of the result are those that were reported.
func (w *world) consistent(result Result) {
	w.tb.Helper()
	if len(result.Servers) != len(w.names) {
		w.tb.Errorf("servers of the result: got %d, want one for each of the %d targeted servers", len(result.Servers), len(w.names))
	}
	w.agrees(result)
}

// agrees makes the checks of consistent for an operation that targets a
// part of the servers.
func (w *world) agrees(result Result) {
	w.tb.Helper()
	for _, server := range result.Servers {
		if server.Outcome == "" {
			w.tb.Errorf("outcome of %s: got none, want one for every targeted server", server.Name)
		}
	}
	if got := result.Class == exit.Success; got != (len(result.Errors) == 0) {
		w.tb.Errorf("result: got the exit class %d with %d errors (%s), want errors exactly for a class other than 0", result.Class, len(result.Errors), codes(result))
	}
	for _, reported := range result.Errors {
		if reported.Message == "" || reported.Cause == "" || reported.Observed == "" || len(reported.Next) == 0 {
			w.tb.Errorf("error: got %+v, want a message, a cause, an observed state and a next action", reported)
		}
		declaration, declared := exit.LookupCode(reported.Code)
		if !declared || !containsClass(declaration.Classes, reported.Class) {
			w.tb.Errorf("error: got the code %q with the class %d, want a class that the declaration of the code names", reported.Code, reported.Class)
		}
		if reported.Scope.Operation != result.Operation {
			w.tb.Errorf("error %s: got the operation %q in its scope, want %q", reported.Code, reported.Scope.Operation, result.Operation)
		}
	}
	// The error of the command carries the exit class of the command.
	if got := exit.ClassOf(result.Err()); got != result.Class {
		w.tb.Errorf("error of the command: got the exit class %d, want %d", got, result.Class)
	}
	if result.Release != "" && !state.ValidRelease(result.Release) {
		w.tb.Errorf("release of the result: got %q, want a release identifier", result.Release)
	}
}

// containsClass reports whether the classes hold a class.
func containsClass(classes []exit.Class, class exit.Class) bool {
	for _, declared := range classes {
		if declared == class {
			return true
		}
	}
	return false
}

// settled fails the test unless every server serves the release with one
// running container of each service, holds no leftover, no mark and no
// pending record, and has the release as its current one: what a
// deployment that completed leaves.
func (w *world) settled(release string) {
	w.tb.Helper()
	word := word(release)
	for _, name := range w.names {
		server := w.servers[name]
		open, err := fault.Settled(w.tb.Context(), server, server.Files())
		if err != nil {
			w.tb.Fatalf("observe %s: got %v, want no error", name, err)
		}
		for _, line := range open {
			w.tb.Errorf("%s after the deployment: got %s, want nothing left open", name, line)
		}
		if got, want := w.serving(name), "web:"+word+":running worker:"+word+":running"; got != want {
			w.tb.Errorf("containers of %s: got %q, want %q", name, got, want)
		}
		if got := w.records(name); !strings.HasSuffix(got, ":"+word+":succeeded") {
			w.tb.Errorf("records of %s: got %q, want a succeeded record of the release as the newest", name, got)
		}
	}
}
