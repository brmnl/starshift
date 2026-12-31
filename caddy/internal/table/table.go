// Package table holds what the switch module knows about the services of a
// server while the ingress runs: for each service its current target, the
// former targets that still serve requests, and the leases of those
// requests.
//
// A target is one container of a service as the module knows it: its
// upstream alias and an identity. A lease is the count that one admitted
// request holds on its target, from the admission until the request has
// ended completely. The admission and the switch to another target share one
// short critical section of the service, so every request is admitted either
// before a switch or after it, and a former target never gains a lease.
//
// The package reads no file and knows nothing of Caddy. The package
// trafficswitch keeps the services in the memory of the process, outside any
// one configuration.
package table

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// instanceBytes is the number of random bytes in the value of an instance.
const instanceBytes = 8

// Instance gives the targets of one run of the module their identities. An
// identity is the value of the instance, which is drawn at random when the
// instance is made, a hyphen and a number that counts the switches of the
// instance. An identity therefore names one target of one run: a target of
// an earlier process, and a target of a service that left the table and
// returned, never shares an identity with another.
type Instance struct {
	value  string
	serial atomic.Uint64
}

// NewInstance draws the value of a new instance.
func NewInstance() (*Instance, error) {
	value := make([]byte, instanceBytes)
	if _, err := rand.Read(value); err != nil {
		return nil, fmt.Errorf("draw the value of the instance: %w", err)
	}
	return &Instance{value: hex.EncodeToString(value)}, nil
}

// Value returns the value of the instance: 16 hexadecimal digits.
func (i *Instance) Value() string {
	return i.value
}

// next returns the identity of the next target.
func (i *Instance) next() string {
	return i.value + "-" + strconv.FormatUint(i.serial.Add(1), 10)
}

// Possible reports whether the text can be the identity of a target: it has
// the form of an identity, and when it carries the value of this instance,
// its number was given out. An identity of another instance is possible: it
// names a target of an earlier process.
func (i *Instance) Possible(identity string) bool {
	value, serial, ok := splitIdentity(identity)
	return ok && (value != i.value || serial <= i.serial.Load())
}

// WellFormed reports whether the text has the form of an identity: 16
// hexadecimal digits in lower case, a hyphen and a number above zero without
// leading zeros.
func WellFormed(identity string) bool {
	_, _, ok := splitIdentity(identity)
	return ok
}

// splitIdentity returns the value of the instance and the number of an
// identity.
func splitIdentity(identity string) (value string, serial uint64, ok bool) {
	value, number, found := strings.Cut(identity, "-")
	if !found || len(value) != 2*instanceBytes || number == "" || number[0] == '0' {
		return "", 0, false
	}
	for i := range len(value) {
		if c := value[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", 0, false
		}
	}
	for i := range len(number) {
		if c := number[i]; c < '0' || c > '9' {
			return "", 0, false
		}
	}
	serial, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return "", 0, false
	}
	return value, serial, true
}

// target is one container of a service. Its count is guarded by the mutex of
// the service.
type target struct {
	identity string
	upstream string
	leases   int
}

// Lease is the count that one admitted request holds on its target. The zero
// value holds nothing.
type Lease struct {
	target *target
}

// Upstream returns the upstream alias of the target of the lease. It is the
// same for the whole life of the lease.
func (l Lease) Upstream() string {
	return l.target.upstream
}

// Target describes one target at one moment.
type Target struct {
	// Identity names the target, as an Instance gives it.
	Identity string
	// Upstream is the upstream alias of the container.
	Upstream string
	// Leases is the number of requests that hold a lease on the target.
	Leases int
}

// Fault describes the last reading of the current target of a service that
// failed.
type Fault struct {
	// Code is a stable code of the kind of the failure.
	Code string
	// Detail says what was found.
	Detail string
}

// State describes a service at one moment.
type State struct {
	// Current is the target that admits requests, or nil.
	Current *Target
	// Draining holds the former targets that still have a lease, in the
	// order in which they were replaced.
	Draining []Target
	// Fault is the failure of the last load, or nil after a load that
	// succeeded.
	Fault *Fault
}

// Idle is the answer to the question whether a target still serves a
// request.
type Idle struct {
	// Known is true when the identity names the current target of the
	// service or a former target that still has a lease.
	Known bool
	// Current is true when the identity names the current target, which
	// admits requests and is therefore never idle.
	Current bool
	// Leases is the number of requests that hold a lease on the target.
	Leases int
	// Idle is true when the target is not current and no lease on it is
	// left. No request is admitted to such a target again.
	Idle bool
}

// Service is the entry of one service in the table.
type Service struct {
	instance *Instance
	// loading lets one load of the service run at a time. It holds one
	// value while no load runs.
	loading chan struct{}

	// mu guards the fields below. It is held for a few instructions only,
	// and never while a file is read or a request is served.
	mu sync.Mutex
	// current is the target that admits requests, or nil.
	current *target
	// draining holds the former targets that still have a lease. A target
	// in this list never admits a request, and it leaves the list when its
	// last lease ends.
	draining []*target
	// fault is the failure of the last load, or nil.
	fault *Fault
	// released is closed, and replaced, whenever a former target loses its
	// last lease. It wakes those that wait for the answer "idle".
	released chan struct{}
	// users is the number of handlers of the loaded configurations that
	// name the service, and leases the number of leases on all its targets.
	users  int
	leases int
	// held is true while the service keeps its own place in the table: no
	// configuration names it, and a lease is left.
	held bool
}

// NewService returns the entry of a service without a current target.
func NewService(instance *Instance) *Service {
	s := &Service{instance: instance, loading: make(chan struct{}, 1), released: make(chan struct{})}
	s.loading <- struct{}{}
	return s
}

// Attach counts a handler of a configuration that names the service. The
// caller has taken a place of the service in the table for the handler. The
// result is true when the service held a place for its leases until now:
// the caller then gives that place up.
func (s *Service) Attach() (surplus bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users++
	surplus = s.held
	s.held = false
	return surplus
}

// Detach ends the count of a handler. The result is true when no handler is
// left and a lease is: the service then keeps the place of the handler in
// the table for its leases, and the caller does not give it up. Otherwise
// the caller gives the place up.
func (s *Service) Detach() (kept bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users--
	if s.users == 0 && s.leases > 0 {
		s.held = true
	}
	return s.held
}

// Admit is the admission of one request: in one critical section it chooses
// the current target and counts the request against it. The caller passes
// the lease to Release, once, when the request has ended. The result is
// false, and nothing is counted, when the service has no current target, or
// when it has left the table: no configuration names it and no lease keeps
// it.
func (s *Service) Admit() (Lease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || (s.users == 0 && s.leases == 0) {
		return Lease{}, false
	}
	s.current.leases++
	s.leases++
	return Lease{target: s.current}, true
}

// Release ends a lease that Admit gave. The result is true when it was the
// last lease of a service that kept its own place in the table: the caller
// then gives that place up.
func (s *Service) Release(l Lease) (orphaned bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := l.target
	t.leases--
	s.leases--
	if t.leases == 0 && t != s.current {
		for i, d := range s.draining {
			if d == t {
				s.draining = append(s.draining[:i], s.draining[i+1:]...)
				break
			}
		}
		close(s.released)
		s.released = make(chan struct{})
	}
	if s.leases == 0 && s.held {
		s.held = false
		return true
	}
	return false
}

// Switch is the result of a load that succeeded.
type Switch struct {
	// Current is the current target after the load.
	Current Target
	// Replaced is the target that the load replaced, or nil when the load
	// changed nothing or the service had no current target.
	Replaced *Target
	// Draining holds the former targets that still have a lease.
	Draining []Target
}

// Load makes the upstream alias that read returns the current target of the
// service. Loads of one service run one after the other, so the load that
// began last decides, and read is called while no other load of the service
// runs. A failure of read changes no target: it is recorded as the fault of
// the service and returned. The wait for an earlier load ends with the
// context.
func (s *Service) Load(ctx context.Context, read func() (string, *Fault)) (Switch, *Fault, error) {
	select {
	case <-s.loading:
	case <-ctx.Done():
		return Switch{}, nil, context.Cause(ctx)
	}
	defer func() { s.loading <- struct{}{} }()

	upstream, fault := read()
	if fault != nil {
		s.mu.Lock()
		s.fault = fault
		s.mu.Unlock()
		return Switch{}, fault, nil
	}
	return s.switchTo(upstream), nil, nil
}

// switchTo makes the upstream the current target and the former one
// draining. It shares the mutex with Admit, so every request admitted before
// it belongs to the former target and every request admitted after it to the
// new one. A switch to the upstream that is current changes nothing. An
// upstream that becomes current again while an earlier target of it drains
// is a target of its own, with its own identity.
func (s *Service) switchTo(upstream string) Switch {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = nil
	var result Switch
	if s.current == nil || s.current.upstream != upstream {
		if old := s.current; old != nil {
			replaced := describe(old)
			result.Replaced = &replaced
			if old.leases > 0 {
				s.draining = append(s.draining, old)
			}
		}
		s.current = &target{identity: s.instance.next(), upstream: upstream}
	}
	result.Current = describe(s.current)
	result.Draining = s.drainingLocked()
	return result
}

// describe returns the description of a target. The mutex of the service is
// held.
func describe(t *target) Target {
	return Target{Identity: t.identity, Upstream: t.upstream, Leases: t.leases}
}

// drainingLocked returns the descriptions of the draining targets. The mutex
// is held.
func (s *Service) drainingLocked() []Target {
	draining := make([]Target, 0, len(s.draining))
	for _, d := range s.draining {
		draining = append(draining, describe(d))
	}
	return draining
}

// State returns the description of the service.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := State{Draining: s.drainingLocked()}
	if s.current != nil {
		current := describe(s.current)
		state.Current = &current
	}
	if s.fault != nil {
		fault := *s.fault
		state.Fault = &fault
	}
	return state
}

// idle answers for the identity at this moment. The second result is closed
// when a former target of the service loses its last lease.
func (s *Service) idle(identity string) (Idle, <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current.identity == identity {
		return Idle{Known: true, Current: true, Leases: s.current.leases}, s.released
	}
	for _, d := range s.draining {
		if d.identity == identity {
			return Idle{Known: true, Leases: d.leases}, s.released
		}
	}
	// A former target without a lease is not kept: it is idle, as is a
	// target of an earlier process.
	return Idle{Idle: true}, s.released
}

// AwaitIdle answers whether the target with the identity is idle. When it is
// neither idle nor current, the answer is delayed until its last lease ends,
// at most for the given time and not longer than the context lasts. The
// answer for the current target is not delayed: it is not idle while it is
// current.
func (s *Service) AwaitIdle(ctx context.Context, identity string, wait time.Duration) Idle {
	answer, released := s.idle(identity)
	if answer.Idle || answer.Current || wait <= 0 {
		return answer
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-released:
		case <-timer.C:
			answer, _ = s.idle(identity)
			return answer
		case <-ctx.Done():
			answer, _ = s.idle(identity)
			return answer
		}
		answer, released = s.idle(identity)
		if answer.Idle || answer.Current {
			return answer
		}
	}
}
