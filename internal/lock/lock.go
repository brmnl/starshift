// Package lock takes, holds and releases the locks of an operation on its
// servers, as docs/design/locking.md states.
//
// A lock is a kernel lock that a lock session holds on the server: one
// session of package script per lock. This package starts the sessions,
// sends their heartbeats and knows the state of every server as the
// operation sees it: none, locked or lost.
//
// # Use
//
// An operation creates its operation identifier with NewOperation and
// takes the lock of its project and environment on all its servers with
// Take, before it changes anything. Take returns a Set with one Guard for
// each server. Before every changing request to a server, the operation
// asks the Guard of that server with Check and sends the request only
// when Check returns nil. It changes the files of the state directory
// through the Guard, which makes the check itself and learns from the
// fixed scripts when a lock is lost. A project operation takes the
// server-wide lock for one change of the ingress configuration with
// Guard.TakeServerWide and gives it up with Guard.ReleaseServerWide. At
// its end, whatever its outcome, the operation calls Set.Release.
//
// A command that works on the shared ingress only takes the server-wide
// lock of one server with TakeServerWide.
//
// # Limits
//
// The locks bind invocations of starshift only. A person or program that
// uses Docker or the ingress on a server directly is not held back, every
// account with access to the state directory can change its files, and
// the lock of one server says nothing about another server: an
// environment is protected because an operation takes the locks of all
// its servers first.
package lock

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The times of the locks. They are constants of the product: no option,
// file or environment variable changes them.
const (
	// HeartbeatInterval is the time between two heartbeats to a lock
	// session.
	HeartbeatInterval = 10 * time.Second
	// AnswerLimit is the time within which a heartbeat must be answered,
	// and the greatest age of the last answered heartbeat, counted from
	// its sending, at which a changing request is sent. It is shorter than
	// Lifetime by 10 seconds, the time that a request has to arrive while
	// the lock is held.
	AnswerLimit = 20 * time.Second
	// Lifetime is the time without a heartbeat after which a lock session
	// ends itself.
	Lifetime = 30 * time.Second
	// ServerWideWait is the time for which the server-wide lock is tried
	// again while it is held.
	ServerWideWait = 30 * time.Second
	// StepLockWait is the time for which an acquisition waits for the step
	// lock, and StepLockEndWait the time for which the end of a session
	// does.
	StepLockWait    = 60 * time.Second
	StepLockEndWait = 5 * time.Second
	// ShortestPause and LongestPause bound the pause between two attempts
	// on the complete set of servers with --lock-wait.
	ShortestPause = time.Second
	LongestPause  = 5 * time.Second
)

// timing holds the times of the locks and the clock. The product uses
// product(); only the tests of this package use other values.
type timing struct {
	beat           time.Duration
	answer         time.Duration
	lifetime       time.Duration
	serverWideWait time.Duration
	stepWait       time.Duration
	endWait        time.Duration
	// closing is the time that a session has to end before it is killed.
	closing time.Duration
	// now returns the time, sleep waits or returns the error of ctx, and
	// pause returns the time to wait before the next attempt on the
	// complete set of servers.
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
	pause func() time.Duration
}

// product returns the times of the design and the clock of the system.
func product() timing {
	return timing{
		beat:           HeartbeatInterval,
		answer:         AnswerLimit,
		lifetime:       Lifetime,
		serverWideWait: ServerWideWait,
		stepWait:       StepLockWait,
		endWait:        StepLockEndWait,
		closing:        StepLockEndWait + script.Deadline,
		now:            time.Now,
		sleep:          sleep,
		pause: func() time.Duration {
			// The pause only spreads the attempts of operations that wait
			// for the same lock; nothing depends on its secrecy.
			return ShortestPause + rand.N(LongestPause-ShortestPause+1) //nolint:gosec // see above
		},
	}
}

// sleep waits for d or until ctx ends, whichever comes first.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// elapsed returns the time from since to now. It is the greater of the
// difference on the monotonic clock and the one on the wall clock: the
// monotonic clock can stand still while the machine is suspended, and the
// wall clock can be set back.
func elapsed(since, now time.Time) time.Duration {
	return max(now.Sub(since), now.Round(0).Sub(since.Round(0)))
}

// Runner runs the fixed scripts and starts the lock sessions on one
// server.
type Runner interface {
	script.Runner
	script.StreamRunner
}

// Server is one server on which an operation takes locks.
type Server struct {
	// Name is the name of the server in the inventory.
	Name string
	// Account is the account under which the operation works on the
	// server. The holder file states it.
	Account string
	// Runner reaches the server.
	Runner Runner
	// Root is the absolute path of the state directory. An empty Root
	// means state.Dir.
	Root string
}

func (s Server) root() string {
	if s.Root == "" {
		return state.Dir
	}
	return s.Root
}

// Request states for which operation locks are taken.
type Request struct {
	// Operation is the operation identifier, from NewOperation.
	Operation string
	// Namespace is the project and environment whose lock is taken.
	// TakeServerWide does not use it.
	Namespace state.Namespace
	// Kind is the command, for example "deploy". Release is the release
	// identifier, where the operation knows it before it takes the lock;
	// an operation that decides its release under the lock, as a
	// deployment does, leaves it empty. Operator names the person and
	// the operator machine, Started is the start of the operation, and
	// ToolVersion the version of starshift. The holder file states them,
	// so that everyone who is refused learns who holds the lock.
	Kind        string
	Release     string
	Operator    string
	Started     time.Time
	ToolVersion string
	// LockCommand is true for the lock commands, which a freeze does not
	// refuse.
	LockCommand bool
	// Wait is the value of --lock-wait: the time for which Take tries the
	// complete set of servers again while a lock is held. Zero means that
	// a held lock refuses at once.
	Wait time.Duration
	// Waiting is called before every pause of a Take that waits. It may be
	// nil.
	Waiting func(Waiting)
}

// Waiting is what a command shows while it waits for a lock.
type Waiting struct {
	// Failures names every server whose lock is held, with the holder.
	Failures []Failure
	// First is true for the first call of one Take: the holder is shown
	// once, and the remaining time at every call.
	First bool
	// Remaining is the time that is left of --lock-wait.
	Remaining time.Duration
}

// Take takes the lock of the project and environment of the request on
// every server, in the order given, each attempt without waiting, and
// returns the Set of the locks. It takes all or none: when a lock cannot
// be taken, Take releases those it took and returns a *TakeError, which
// names every server that refused and why. With Request.Wait it then
// pauses for 1 to 5 seconds, chosen at random, and tries the complete set
// again, until all locks are taken or the time has passed. It does not
// wait for a freeze or for a server that cannot be reached.
//
// ctx is the context of the operation. The locks are held while it lasts:
// when it ends before Set.Release, the lock sessions are ended and every
// server is lost.
func Take(ctx context.Context, request Request, servers []Server) (*Set, error) {
	return product().take(ctx, request, servers)
}

// TakeServerWide takes the server-wide lock of one server for a command
// that takes no other lock, and returns the Guard of the server. While
// the lock is held, it is tried again for 30 seconds. An error is a
// *TakeError. ctx is the context of the operation, as for Take.
func TakeServerWide(ctx context.Context, request Request, server Server) (*Guard, error) {
	return product().takeServerWide(ctx, request, server)
}

func (t timing) take(ctx context.Context, request Request, servers []Server) (*Set, error) {
	if err := request.check(true); err != nil {
		return nil, err
	}
	var deadline time.Time
	if request.Wait > 0 {
		deadline = t.now().Add(request.Wait)
	}
	first := true
	for {
		set, failed := t.attempt(ctx, request, servers)
		if failed == nil {
			return set, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if request.Wait <= 0 || !failed.onlyHeld() {
			return nil, failed
		}
		remaining := deadline.Sub(t.now())
		if remaining <= 0 {
			failed.Waited = request.Wait
			return nil, failed
		}
		if request.Waiting != nil {
			request.Waiting(Waiting{Failures: failed.Failures, First: first, Remaining: remaining})
		}
		first = false
		if err := t.sleep(ctx, min(t.pause(), remaining)); err != nil {
			return nil, err
		}
	}
}

// attempt tries the lock on every server once. When one or more cannot be
// taken, it releases those it took and returns the error.
func (t timing) attempt(ctx context.Context, request Request, servers []Server) (*Set, *TakeError) {
	set := &Set{}
	var failures []Failure
	for _, server := range servers {
		guard := newGuard(t, request, server)
		if err := guard.acquire(ctx, false, 0); err != nil {
			failures = append(failures, failureOf(server.Name, false, err))
			continue
		}
		set.guards = append(set.guards, guard)
	}
	if len(failures) == 0 {
		return set, nil
	}
	failed := &TakeError{Request: request, Failures: failures}
	// The context of the operation may have ended; the locks are released
	// all the same.
	if err := set.Release(context.WithoutCancel(ctx)); err != nil {
		failed.ReleaseErr = err
	}
	return nil, failed
}

func (t timing) takeServerWide(ctx context.Context, request Request, server Server) (*Guard, error) {
	if err := request.check(false); err != nil {
		return nil, err
	}
	guard := newGuard(t, request, server)
	if err := guard.acquire(ctx, true, t.serverWideWait); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &TakeError{Request: request, ServerWide: true, Failures: []Failure{failureOf(server.Name, true, err)}}
	}
	return guard, nil
}

// check refuses a request that cannot be written to a holder file.
func (r Request) check(namespace bool) error {
	if !state.ValidOperation(r.Operation) {
		return &RequestError{Field: "Operation"}
	}
	if namespace && (r.Namespace.Project() == "" || r.Namespace.Environment() == "") {
		return &RequestError{Field: "Namespace"}
	}
	for field, value := range map[string]string{"Kind": r.Kind, "Release": r.Release, "Operator": r.Operator, "ToolVersion": r.ToolVersion} {
		if !printable(value) {
			return &RequestError{Field: field}
		}
	}
	if r.Wait < 0 {
		return &RequestError{Field: "Wait"}
	}
	return nil
}

// Set holds the locks of one operation: the Guard of every server.
type Set struct {
	guards []*Guard
}

// Guards returns the Guard of every server, in the order of Take.
func (s *Set) Guards() []*Guard {
	return append([]*Guard(nil), s.guards...)
}

// Guard returns the Guard of the named server. It reports false for a
// server that the Set does not hold.
func (s *Set) Guard(server string) (*Guard, bool) {
	for _, guard := range s.guards {
		if guard.server.Name == server {
			return guard, true
		}
	}
	return nil, false
}

// Release releases the locks on every server, in the reverse order of
// Take. It tries every server and returns the failures together. A
// failure is reported beside the outcome of the operation and never
// replaces it: the kernel has freed, or will free, the lock in every
// case.
func (s *Set) Release(ctx context.Context) error {
	var failures []error
	for i := len(s.guards) - 1; i >= 0; i-- {
		if err := s.guards[i].Release(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
