// Package fault interrupts a run at its step boundaries and checks what
// the interruption leaves, as docs/plans/0002-implementation-and-tests.md,
// section "Fault injection", states.
//
// The package is test support. No product code imports it, which a test
// of package engine checks. It works on every implementation of the
// engine interface and of the runner of the fixed scripts: on the model
// server, and on a real server.
//
// # Step boundaries
//
// Everything that a run changes or reads on a server passes the engine
// interface or a fixed script. An Injector wraps both for every server of
// a run and numbers their calls in order: each call is one step boundary.
// A fixed script that reads the state directory is a boundary as well.
// A lock session is started through the same wrapper and is no boundary:
// it is the lock of the run, whose loss is an interruption of its own.
//
// # Interruptions
//
// An Injector applies one Interruption at one boundary:
//
//   - The process dies before the request is sent, or after it was
//     carried out. Nothing after the boundary reaches a server. A process
//     cannot be stopped from outside in a test, so its death is modelled:
//     from then on every call fails without reaching a server, and the
//     context of the run is cancelled. Nothing is compared with the result
//     of such a run.
//   - The connection to the server of the boundary is lost before the
//     request arrived, or after it was carried out. The request and every
//     later one to that server fail. The loss before the request also
//     stands for the loss after a request that was sent and not carried
//     out: neither the server nor the process can tell the two apart.
//   - The request is carried out late: the connection is lost, and the
//     request takes effect after the next run has begun. This applies only
//     to the requests that the design names as indeterminate or as running
//     to completion (docs/design/design.md, section 2, item 7).
//   - The lock is lost after the boundary. From then on no changing
//     request may be sent to that server: one that is sent is recorded as
//     a violation of invariant 1 and is not carried out. A fixed script is
//     carried out, because it makes the check of the lock itself.
//   - A signal arrives after the boundary: the context of the run ends
//     with the reason of package stop, and the orderly stop of the command
//     begins (docs/spec/15-cli-and-output.md, CLI-032). With a second
//     signal the process ends at once, which is its death before the next
//     boundary (CLI-033). These two kinds apply to a command that handles
//     signals; a scenario names them in its kinds (SignalKinds).
//
// # Several servers
//
// A command that works on several servers at the same time makes its
// requests to one server in a fixed order, and the order between the
// servers is free. An Interruption that names a server counts the
// boundaries of that server only, so that it names the same request in
// every run (Scenario.PerServer).
//
// # Invariants
//
// A Monitor checks the invariants of docs/design/design.md, section 10,
// while a run makes its requests and when it has ended. It also checks
// the rules of the release records, which that section does not list
// (design, section 3.3 and section 7.2, rule 2), and the rules of the
// task containers (design, section 9.1).
//
// # Scenarios
//
// A scenario is a command and a starting state. Its test gives a
// Scenario to Test, which runs the test of one scenario of the plan: the
// command without an interruption, then with every interruption at every
// boundary, each followed by the checks of the invariants, by a second
// run and by the comparison of the final states.
//
// Setup of the Scenario builds the starting state and returns a Stage:
// the servers as Targets, and Run, which runs the command once against
// the servers that it is given. On a model server the command takes its
// time from the clock of the model: its deadlines from Clock.WithTimeout
// and its pauses from Clock.Sleep, so that no run waits in real time.
//
//	fault.Test(t, fault.Scenario{
//		Setup: func(tb testing.TB) fault.Stage {
//			clock := model.NewClock()
//			server := model.New(tb, clock, model.Options{})
//			// Create the containers and write the state files of the
//			// starting state here, on the server itself.
//			return fault.Stage{
//				Targets: []fault.Target{{Name: "web1", Engine: server, Runner: server.Runner(), Files: server.Files()}},
//				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
//					// Take the lock, run the command with
//					// servers[0].Engine and servers[0].Runner, and
//					// release the lock.
//					return nil
//				},
//			}
//		},
//	})
package fault

import (
	"errors"
	"fmt"

	"github.com/brmnl/starshift/internal/stop"
)

// Kind is a kind of interruption.
type Kind int

// The kinds of interruption.
const (
	// None is no interruption.
	None Kind = iota
	// DeathBefore lets the process die before the request of the boundary
	// is sent.
	DeathBefore
	// DeathAfter lets the process die after the request of the boundary
	// was carried out, before its answer arrived.
	DeathAfter
	// LostBefore loses the connection before the request of the boundary
	// is carried out.
	LostBefore
	// LostAfter loses the connection after the request of the boundary
	// was carried out, before its answer arrived.
	LostAfter
	// Late loses the connection and carries the request of the boundary
	// out after the next run has begun.
	Late
	// LockLost loses the lock after the request of the boundary was
	// answered.
	LockLost
	// Signal lets an interrupt signal arrive after the request of the
	// boundary was answered: the context of the run ends with the reason
	// of package stop, and the process lives on.
	Signal
	// SignalTwice lets an interrupt signal arrive as Signal does, and a
	// second one before the next request is sent: the process ends at
	// once, as by its death.
	SignalTwice
)

// String returns the name of the kind, as the name of a subtest.
func (k Kind) String() string {
	switch k {
	case None:
		return "none"
	case DeathBefore:
		return "death_before"
	case DeathAfter:
		return "death_after"
	case LostBefore:
		return "lost_before"
	case LostAfter:
		return "lost_after"
	case Late:
		return "late"
	case LockLost:
		return "lock_lost"
	case Signal:
		return "signal"
	case SignalTwice:
		return "signal_twice"
	default:
		return fmt.Sprintf("kind_%d", int(k))
	}
}

// Kinds returns every kind of interruption that applies to every
// command: the kinds that a scenario applies when it names none.
func Kinds() []Kind {
	return []Kind{DeathBefore, DeathAfter, LostBefore, LostAfter, Late, LockLost}
}

// SignalKinds returns the kinds of interruption by a signal. They apply
// to a command that stops in an orderly way when the context of its run
// ends with the reason of package stop.
func SignalKinds() []Kind {
	return []Kind{Signal, SignalTwice}
}

// survives reports whether the process lives on after an interruption of
// the kind, so that its result can be compared with what it should
// report.
func (k Kind) survives() bool {
	return k != DeathBefore && k != DeathAfter && k != SignalTwice
}

// SignalReason returns the reason with which the context of a run ends
// when the interruption Signal or SignalTwice is applied: an interrupt
// signal.
func SignalReason() *stop.EndError {
	return &stop.EndError{Signal: stop.Interrupt}
}

// Interruption is one interruption of a run.
type Interruption struct {
	Kind Kind
	// At is the number of the boundary, counted from 1.
	At int
	// Server names the server whose boundaries At counts. Empty means
	// that At counts the boundaries of the run, whatever their server.
	Server string
}

// String names the interruption, as the name of a subtest.
func (i Interruption) String() string {
	switch {
	case i.Kind == None:
		return i.Kind.String()
	case i.Server != "":
		return fmt.Sprintf("%s/%s/%d", i.Kind, i.Server, i.At)
	}
	return fmt.Sprintf("%s/%d", i.Kind, i.At)
}

// The causes with which a call fails after an interruption. A call of the
// engine interface wraps its cause in an engine.NoAnswerError.
var (
	// ErrProcessDied is the cause after the death of the process. A real
	// process would not see it: it is dead.
	ErrProcessDied = errors.New("fault: the process has died")
	// ErrConnectionLost is the cause after the loss of the connection.
	ErrConnectionLost = errors.New("fault: the connection to the server is lost")
	// ErrLockLost is the error of a changing request that a run sent
	// after it had lost its lock. The run has broken invariant 1.
	ErrLockLost = errors.New("fault: a changing request was sent after the lock was lost")
)

// Violation is one breach of an invariant of the design, of a rule of the
// release records, or of a rule of the task containers.
type Violation struct {
	// Invariant is the number of the invariant in docs/design/design.md,
	// section 10. It is 0 for a breach of a rule of the release records
	// or of the task containers, which that section does not list.
	Invariant int
	// Rule names the rule of the release records that was broken, with
	// the place that states it. It is empty for a breach of an invariant.
	Rule string
	// Task states that Rule is a rule of the task containers and none of
	// the release records.
	Task bool
	// Server is the server on which it was found.
	Server string
	// Boundary is the number of the boundary at which it was found, or 0
	// for a check of what a run left.
	Boundary int
	// Message states what was found.
	Message string
}

// String names the invariant, the place and what was found.
func (v Violation) String() string {
	place := "after the run"
	if v.Boundary != 0 {
		place = fmt.Sprintf("at boundary %d", v.Boundary)
	}
	switch {
	case v.Invariant == 0 && v.Task:
		return fmt.Sprintf("rule of the task containers (%s) on %s %s: %s", v.Rule, v.Server, place, v.Message)
	case v.Invariant == 0:
		return fmt.Sprintf("rule of the release records (%s) on %s %s: %s", v.Rule, v.Server, place, v.Message)
	}
	return fmt.Sprintf("invariant %d on %s %s: %s", v.Invariant, v.Server, place, v.Message)
}
