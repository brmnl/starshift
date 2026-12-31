package table

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// patience bounds every wait of a test for something that must happen. It
// is no measure of speed: the tests run beside other work.
const patience = 30 * time.Second

func newInstance(t *testing.T) *Instance {
	t.Helper()
	instance, err := NewInstance()
	if err != nil {
		t.Fatal(err)
	}
	return instance
}

// load makes the upstream the current target of the service.
func load(t *testing.T, s *Service, upstream string) Switch {
	t.Helper()
	change, fault, err := s.Load(t.Context(), func() (string, *Fault) { return upstream, nil })
	if fault != nil || err != nil {
		t.Fatalf("Load(%s): got fault %v and error %v, want none", upstream, fault, err)
	}
	if change.Current.Upstream != upstream {
		t.Fatalf("Load(%s): got the current target %+v, want the upstream", upstream, change.Current)
	}
	return change
}

// admit admits one request, which must succeed.
func admit(t *testing.T, s *Service) Lease {
	t.Helper()
	lease, ok := s.Admit()
	if !ok {
		t.Fatal("Admit(): got no lease, want one")
	}
	return lease
}

// idleNow answers for the identity without a wait.
func idleNow(t *testing.T, s *Service, identity string) Idle {
	t.Helper()
	return s.AwaitIdle(t.Context(), identity, 0)
}

func TestInstance(t *testing.T) {
	first, second := newInstance(t), newInstance(t)
	if first.Value() == second.Value() {
		t.Errorf("values of two instances: got %q twice, want two values", first.Value())
	}
	if len(first.Value()) != 16 || strings.Trim(first.Value(), "0123456789abcdef") != "" {
		t.Errorf("Value(): got %q, want 16 hexadecimal digits", first.Value())
	}
	one, two := first.next(), first.next()
	if one != first.Value()+"-1" || two != first.Value()+"-2" {
		t.Errorf("identities: got %q and %q, want the value with the numbers 1 and 2", one, two)
	}

	tests := []struct {
		name               string
		identity           string
		wellFormed, issued bool
	}{
		{name: "given_out", identity: one, wellFormed: true, issued: true},
		{name: "last_given_out", identity: two, wellFormed: true, issued: true},
		{name: "not_given_out_yet", identity: first.Value() + "-3", wellFormed: true},
		{name: "of_another_instance", identity: second.Value() + "-77", wellFormed: true, issued: true},
		{name: "largest_number", identity: second.Value() + "-18446744073709551615", wellFormed: true, issued: true},
		{name: "empty", identity: ""},
		{name: "alias", identity: "web-r2-k3x9"},
		{name: "no_number", identity: first.Value() + "-"},
		{name: "no_hyphen", identity: first.Value() + "1"},
		{name: "number_zero", identity: first.Value() + "-0"},
		{name: "leading_zero", identity: first.Value() + "-01"},
		{name: "signed_number", identity: first.Value() + "-+1"},
		{name: "number_too_large", identity: first.Value() + "-18446744073709551616"},
		{name: "short_value", identity: "abc-1"},
		{name: "upper_case_value", identity: strings.ToUpper(first.Value()) + "-1"},
		{name: "value_with_other_characters", identity: "../../../etc/pas-1"},
		{name: "text_after_the_number", identity: one + "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WellFormed(tt.identity); got != tt.wellFormed {
				t.Errorf("WellFormed(%q): got %t, want %t", tt.identity, got, tt.wellFormed)
			}
			if got := first.Possible(tt.identity); got != tt.issued {
				t.Errorf("Possible(%q): got %t, want %t", tt.identity, got, tt.issued)
			}
		})
	}
}

// Spec: ING-049
func TestService_NoTarget(t *testing.T) {
	s := NewService(newInstance(t))
	s.Attach()
	if _, ok := s.Admit(); ok {
		t.Errorf("Admit() without a current target: got a lease, want none")
	}
	if got := s.State(); got.Current != nil || len(got.Draining) != 0 || got.Fault != nil {
		t.Errorf("State(): got %+v, want an empty service", got)
	}
}

// A request that was admitted before a switch keeps its target, which is not
// idle until the request has ended. A request that is admitted after the
// switch belongs to the new target.
//
// Spec: ING-030, ING-032, ING-049
func TestService_RequestAcrossASwitch(t *testing.T) {
	s := NewService(newInstance(t))
	s.Attach()
	first := load(t, s, "web-r1")
	held := admit(t, s)

	second := load(t, s, "web-r2")
	if second.Replaced == nil || *second.Replaced != (Target{Identity: first.Current.Identity, Upstream: "web-r1", Leases: 1}) {
		t.Fatalf("replaced target: got %+v, want the first target with 1 lease", second.Replaced)
	}
	if len(second.Draining) != 1 || second.Draining[0] != *second.Replaced {
		t.Errorf("draining targets: got %+v, want the replaced target", second.Draining)
	}
	if got := held.Upstream(); got != "web-r1" {
		t.Errorf("upstream of the lease after the switch: got %q, want %q", got, "web-r1")
	}
	if got, want := idleNow(t, s, first.Current.Identity), (Idle{Known: true, Leases: 1}); got != want {
		t.Errorf("idle of the replaced target: got %+v, want %+v", got, want)
	}

	later := admit(t, s)
	if got := later.Upstream(); got != "web-r2" {
		t.Errorf("upstream of a lease after the switch: got %q, want %q", got, "web-r2")
	}
	if got, want := idleNow(t, s, second.Current.Identity), (Idle{Known: true, Current: true, Leases: 1}); got != want {
		t.Errorf("idle of the current target: got %+v, want %+v", got, want)
	}
	if got := idleNow(t, s, first.Current.Identity); got.Leases != 1 {
		t.Errorf("leases of the replaced target after a later admission: got %d, want 1", got.Leases)
	}

	if s.Release(held) {
		t.Errorf("Release(): got an orphaned service, want a service that a handler names")
	}
	if got, want := idleNow(t, s, first.Current.Identity), (Idle{Idle: true}); got != want {
		t.Errorf("idle of the replaced target after its request ended: got %+v, want %+v", got, want)
	}
	if got := s.State(); len(got.Draining) != 0 || got.Current == nil || got.Current.Leases != 1 {
		t.Errorf("State(): got %+v, want no draining target and 1 lease on the current one", got)
	}
	s.Release(later)
	if got := s.State(); got.Current.Leases != 0 {
		t.Errorf("leases of the current target: got %d, want 0", got.Current.Leases)
	}
}

// Spec: ING-049
func TestService_Identity(t *testing.T) {
	instance := newInstance(t)
	s := NewService(instance)
	s.Attach()

	first := load(t, s, "web-r1")
	if !instance.Possible(first.Current.Identity) {
		t.Errorf("identity %q: got one that the instance did not give, want one it gave", first.Current.Identity)
	}
	if first.Replaced != nil {
		t.Errorf("first load: got the replaced target %+v, want none", first.Replaced)
	}

	// A load of the upstream that is current changes nothing.
	again := load(t, s, "web-r1")
	if again.Current.Identity != first.Current.Identity || again.Replaced != nil {
		t.Errorf("load of the current upstream: got %+v, want the same target and nothing replaced", again)
	}

	held := admit(t, s)
	second := load(t, s, "web-r2")
	if second.Current.Identity == first.Current.Identity {
		t.Errorf("identity of the second target: got that of the first, want another")
	}

	// The first upstream returns while its earlier target drains: it is a
	// target of its own, and the earlier one keeps its lease.
	third := load(t, s, "web-r1")
	if third.Current.Identity == first.Current.Identity || third.Current.Leases != 0 {
		t.Errorf("target of an upstream that returns: got %+v, want a new identity without a lease", third.Current)
	}
	if third.Replaced == nil || third.Replaced.Identity != second.Current.Identity || third.Replaced.Leases != 0 {
		t.Errorf("replaced target: got %+v, want the second target without a lease", third.Replaced)
	}
	if len(third.Draining) != 1 || third.Draining[0].Identity != first.Current.Identity {
		t.Errorf("draining targets: got %+v, want the first target only", third.Draining)
	}
	if got, want := idleNow(t, s, first.Current.Identity), (Idle{Known: true, Leases: 1}); got != want {
		t.Errorf("idle of the earlier target of the upstream: got %+v, want %+v", got, want)
	}
	if got, want := idleNow(t, s, third.Current.Identity), (Idle{Known: true, Current: true}); got != want {
		t.Errorf("idle of the new target of the upstream: got %+v, want %+v", got, want)
	}
	// A target that was replaced without a lease is not kept.
	if got, want := idleNow(t, s, second.Current.Identity), (Idle{Idle: true}); got != want {
		t.Errorf("idle of a target that was replaced without a lease: got %+v, want %+v", got, want)
	}
	// An identity of an earlier process: its requests ended with it.
	if got, want := idleNow(t, s, newInstance(t).next()), (Idle{Idle: true}); got != want {
		t.Errorf("idle of a target of another instance: got %+v, want %+v", got, want)
	}

	s.Release(held)
	if got, want := idleNow(t, s, first.Current.Identity), (Idle{Idle: true}); got != want {
		t.Errorf("idle of the earlier target after its request ended: got %+v, want %+v", got, want)
	}

	// Another service of the same instance never shares an identity.
	other := NewService(instance)
	if got := load(t, other, "web-r1").Current.Identity; got == first.Current.Identity || got == third.Current.Identity {
		t.Errorf("identity in another service: got %q, which a target of the first service has", got)
	}
}

// Spec: ING-032
func TestService_AwaitIdle(t *testing.T) {
	// waiter asks for the identity beside the test.
	waiter := func(ctx context.Context, s *Service, identity string, wait time.Duration) <-chan Idle {
		answered := make(chan Idle, 1)
		go func() { answered <- s.AwaitIdle(ctx, identity, wait) }()
		return answered
	}
	receive := func(t *testing.T, answered <-chan Idle) Idle {
		t.Helper()
		select {
		case answer := <-answered:
			return answer
		case <-time.After(patience):
			t.Fatalf("no answer within %s", patience)
			return Idle{}
		}
	}
	// arrange returns a service whose first target drains with two leases.
	arrange := func(t *testing.T) (s *Service, identity string, leases [2]Lease) {
		t.Helper()
		s = NewService(newInstance(t))
		s.Attach()
		identity = load(t, s, "web-r1").Current.Identity
		leases = [2]Lease{admit(t, s), admit(t, s)}
		load(t, s, "web-r2")
		return s, identity, leases
	}

	t.Run("ends_with_the_last_lease", func(t *testing.T) {
		s, identity, leases := arrange(t)
		answered := waiter(t.Context(), s, identity, patience)
		s.Release(leases[0])
		select {
		case answer := <-answered:
			t.Fatalf("answer while a lease is left: got %+v, want none yet", answer)
		case <-time.After(50 * time.Millisecond):
		}
		s.Release(leases[1])
		if got, want := receive(t, answered), (Idle{Idle: true}); got != want {
			t.Errorf("answer after the last lease: got %+v, want %+v", got, want)
		}
	})

	t.Run("ends_with_its_time", func(t *testing.T) {
		s, identity, leases := arrange(t)
		const wait = 100 * time.Millisecond
		began := time.Now()
		got := s.AwaitIdle(t.Context(), identity, wait)
		if want := (Idle{Known: true, Leases: 2}); got != want {
			t.Errorf("answer at the end of the wait: got %+v, want %+v", got, want)
		}
		if waited := time.Since(began); waited < wait {
			t.Errorf("the wait lasted %s, want %s or more", waited, wait)
		}
		s.Release(leases[0])
		s.Release(leases[1])
	})

	t.Run("ends_with_its_context", func(t *testing.T) {
		s, identity, leases := arrange(t)
		ctx, cancel := context.WithCancel(t.Context())
		answered := waiter(ctx, s, identity, patience)
		cancel()
		if got, want := receive(t, answered), (Idle{Known: true, Leases: 2}); got != want {
			t.Errorf("answer when the context ended: got %+v, want %+v", got, want)
		}
		s.Release(leases[0])
		s.Release(leases[1])
	})

	t.Run("does_not_wait_for_the_current_target", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		identity := load(t, s, "web-r1").Current.Identity
		lease := admit(t, s)
		// The wait would last for the patience of the test.
		answered := waiter(t.Context(), s, identity, patience)
		if got, want := receive(t, answered), (Idle{Known: true, Current: true, Leases: 1}); got != want {
			t.Errorf("answer for the current target: got %+v, want %+v", got, want)
		}
		s.Release(lease)
	})

	t.Run("ends_when_the_target_becomes_idle_among_others", func(t *testing.T) {
		s, first, leases := arrange(t)
		// A second target drains as well.
		later := admit(t, s)
		second := s.State().Current.Identity
		load(t, s, "web-r3")
		answered := waiter(t.Context(), s, second, patience)
		s.Release(leases[0])
		s.Release(leases[1])
		// The first target is idle now. The wait concerns the second.
		if got := idleNow(t, s, first); !got.Idle {
			t.Errorf("idle of the first target: got %+v, want idle", got)
		}
		select {
		case answer := <-answered:
			t.Fatalf("answer while the lease of the second target is left: got %+v, want none yet", answer)
		case <-time.After(50 * time.Millisecond):
		}
		s.Release(later)
		if got, want := receive(t, answered), (Idle{Idle: true}); got != want {
			t.Errorf("answer after the last lease of the second target: got %+v, want %+v", got, want)
		}
	})
}

// Spec: ING-019, ING-049
func TestService_Load(t *testing.T) {
	t.Run("a_fault_changes_no_target", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		first := load(t, s, "web-r1")
		lease := admit(t, s)

		damaged := &Fault{Code: "pointer_malformed", Detail: "pointer file shop/web: no line feed at the end"}
		change, fault, err := s.Load(t.Context(), func() (string, *Fault) { return "", damaged })
		if err != nil || fault != damaged || change.Replaced != nil || change.Current != (Target{}) {
			t.Errorf("Load() of a damaged file: got %+v, fault %v and error %v, want the fault and no change", change, fault, err)
		}
		state := s.State()
		if state.Current == nil || state.Current.Identity != first.Current.Identity || state.Current.Leases != 1 {
			t.Errorf("current target after the fault: got %+v, want the first target with its lease", state.Current)
		}
		if state.Fault == nil || *state.Fault != *damaged {
			t.Errorf("fault of the service: got %+v, want %+v", state.Fault, damaged)
		}
		if got := admit(t, s).Upstream(); got != "web-r1" {
			t.Errorf("upstream of a request after the fault: got %q, want %q", got, "web-r1")
		}

		// A load that succeeds clears the fault, also when it changes
		// nothing else.
		load(t, s, "web-r1")
		if got := s.State().Fault; got != nil {
			t.Errorf("fault after a load that succeeded: got %+v, want none", got)
		}
		s.Release(lease)
	})

	t.Run("a_fault_at_the_start_leaves_no_target", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		missing := &Fault{Code: "pointer_missing", Detail: "pointer file shop/web: the file does not exist"}
		if _, fault, err := s.Load(t.Context(), func() (string, *Fault) { return "", missing }); fault != missing || err != nil {
			t.Fatalf("Load(): got fault %v and error %v, want the fault", fault, err)
		}
		if _, ok := s.Admit(); ok {
			t.Errorf("Admit() after a fault at the start: got a lease, want none")
		}
	})

	t.Run("loads_run_one_after_the_other", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		reading, proceed := make(chan struct{}), make(chan struct{})
		first := make(chan Switch, 1)
		go func() {
			change, _, _ := s.Load(context.WithoutCancel(t.Context()), func() (string, *Fault) {
				close(reading)
				<-proceed
				return "web-r1", nil
			})
			first <- change
		}()
		<-reading

		// A second load waits for the first. Its wait ends with its
		// context.
		ctx, cancel := context.WithCancel(t.Context())
		interrupted := make(chan error, 1)
		go func() {
			_, _, err := s.Load(ctx, func() (string, *Fault) {
				t.Error("the second load read while the first was reading")
				return "web-r9", nil
			})
			interrupted <- err
		}()
		select {
		case err := <-interrupted:
			t.Fatalf("second load while the first reads: ended with error %v, want it to wait", err)
		case <-time.After(50 * time.Millisecond):
		}
		cancel()
		select {
		case err := <-interrupted:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("second load after its context ended: got error %v, want %v", err, context.Canceled)
			}
		case <-time.After(patience):
			t.Fatalf("the second load did not end with its context within %s", patience)
		}

		// A third load waits and then decides.
		third := make(chan Switch, 1)
		go func() {
			change, _, _ := s.Load(context.WithoutCancel(t.Context()), func() (string, *Fault) { return "web-r2", nil })
			third <- change
		}()
		close(proceed)
		if got := (<-first).Current.Upstream; got != "web-r1" {
			t.Errorf("first load: got the upstream %q, want %q", got, "web-r1")
		}
		change := <-third
		if change.Current.Upstream != "web-r2" || change.Replaced == nil || change.Replaced.Upstream != "web-r1" {
			t.Errorf("third load: got %+v, want the switch from web-r1 to web-r2", change)
		}
	})
}

// A service stays in the table while a handler names it or a lease is left.
//
// Spec: ING-049
func TestService_Place(t *testing.T) {
	t.Run("kept_by_a_lease", func(t *testing.T) {
		s := NewService(newInstance(t))
		if s.Attach() {
			t.Errorf("first Attach(): got a surplus place, want none")
		}
		identity := load(t, s, "web-r1").Current.Identity
		lease := admit(t, s)

		// The configuration no longer names the service. Its request runs.
		if !s.Detach() {
			t.Fatalf("Detach() with a lease: got a place to give up, want the place kept")
		}
		if got, want := idleNow(t, s, identity), (Idle{Known: true, Current: true, Leases: 1}); got != want {
			t.Errorf("idle while the service is kept by its lease: got %+v, want %+v", got, want)
		}
		// A request that still arrives through the former handler is
		// counted as well.
		straggler := admit(t, s)
		if s.Release(lease) {
			t.Errorf("Release() while another lease is left: got an orphaned service, want it kept")
		}
		if !s.Release(straggler) {
			t.Errorf("Release() of the last lease: got a kept service, want it orphaned")
		}
		// The service has left the table: nothing is counted on it again.
		if _, ok := s.Admit(); ok {
			t.Errorf("Admit() on a service that left the table: got a lease, want none")
		}
	})

	t.Run("returns_while_a_lease_is_left", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		identity := load(t, s, "web-r1").Current.Identity
		lease := admit(t, s)
		if !s.Detach() {
			t.Fatalf("Detach() with a lease: got a place to give up, want the place kept")
		}
		// The route returns: the handler takes a place, and the place that
		// the service kept is surplus.
		if !s.Attach() {
			t.Errorf("Attach() of a kept service: got no surplus place, want one")
		}
		if got := idleNow(t, s, identity); got.Leases != 1 {
			t.Errorf("leases after the route returned: got %d, want 1", got.Leases)
		}
		if s.Release(lease) {
			t.Errorf("Release() while a handler names the service: got an orphaned service")
		}
		if s.Detach() {
			t.Errorf("Detach() without a lease: got the place kept, want it given up")
		}
	})

	t.Run("two_handlers", func(t *testing.T) {
		s := NewService(newInstance(t))
		s.Attach()
		load(t, s, "web-r1")
		// A reload: the handler of the new configuration is attached before
		// the handler of the old one is detached.
		if s.Attach() {
			t.Errorf("second Attach(): got a surplus place, want none")
		}
		lease := admit(t, s)
		if s.Detach() {
			t.Errorf("Detach() while another handler is left: got the place kept, want it given up")
		}
		if s.Release(lease) {
			t.Errorf("Release(): got an orphaned service, want a service that a handler names")
		}
	})
}

// Many requests are admitted from many goroutines while switches are made.
// Every request is counted on one target, which was current when the request
// was admitted, and no count is left at the end.
//
// Spec: ING-049
func TestService_AdmissionAndSwitchTogether(t *testing.T) {
	const (
		workers  = 16
		requests = 1000
		switches = 100
	)
	s := NewService(newInstance(t))
	s.Attach()
	first := load(t, s, "web-a")

	// replaced holds the identity of every target that a completed switch
	// replaced. A request that is admitted after it has read the set must
	// not hold one of them.
	var replaced sync.Map
	identities := []string{first.Current.Identity}
	var admitted atomic.Int64
	var work sync.WaitGroup
	stop := make(chan struct{})
	for range workers {
		work.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				known := map[string]bool{}
				replaced.Range(func(key, _ any) bool {
					known[key.(string)] = true
					return true
				})
				lease, ok := s.Admit()
				if !ok {
					t.Error("Admit(): got no lease, want one")
					return
				}
				if known[lease.target.identity] {
					t.Errorf("a request was admitted to the target %s after it was replaced", lease.target.identity)
				}
				if upstream := lease.Upstream(); upstream != "web-a" && upstream != "web-b" {
					t.Errorf("upstream of a lease: got %q, want one of the two", upstream)
				}
				// The target of a lease is always known to the service.
				if got := idleNow(t, s, lease.target.identity); !got.Known || got.Leases < 1 || got.Idle {
					t.Errorf("idle of a target with a lease: got %+v, want it known with a lease", got)
				}
				s.Release(lease)
				admitted.Add(1)
			}
		})
	}
	for i := range switches {
		upstream := "web-b"
		if i%2 == 1 {
			upstream = "web-a"
		}
		change := load(t, s, upstream)
		if change.Replaced == nil {
			t.Fatalf("switch %d: got nothing replaced, want the former target", i+1)
		}
		replaced.Store(change.Replaced.Identity, true)
		identities = append(identities, change.Current.Identity)
		// Requests are admitted between the switches.
		for target := admitted.Load() + requests/switches; admitted.Load() < target; {
			time.Sleep(50 * time.Microsecond)
		}
	}
	close(stop)
	work.Wait()

	if got := admitted.Load(); got < requests {
		t.Errorf("requests admitted: got %d, want %d or more", got, requests)
	}
	state := s.State()
	if state.Current == nil || state.Current.Leases != 0 || len(state.Draining) != 0 {
		t.Errorf("State() after the last request: got %+v, want no lease and no draining target", state)
	}
	current := identities[len(identities)-1]
	for _, identity := range identities {
		got := idleNow(t, s, identity)
		if identity == current {
			if want := (Idle{Known: true, Current: true}); got != want {
				t.Errorf("idle of the current target: got %+v, want %+v", got, want)
			}
			continue
		}
		if want := (Idle{Idle: true}); got != want {
			t.Errorf("idle of the former target %s: got %+v, want %+v", identity, got, want)
		}
	}
	if s.Detach() {
		t.Errorf("Detach() after the last request: got the place kept, want it given up")
	}
}

// BenchmarkAdmission measures the admission of a request and the end of its
// lease: what the module adds to the path of every request, apart from the
// value that it sets for the reverse proxy.
func BenchmarkAdmission(b *testing.B) {
	arrange := func(b *testing.B) *Service {
		b.Helper()
		instance, err := NewInstance()
		if err != nil {
			b.Fatal(err)
		}
		s := NewService(instance)
		s.Attach()
		if _, fault, err := s.Load(b.Context(), func() (string, *Fault) { return "web-r1", nil }); fault != nil || err != nil {
			b.Fatalf("Load(): got fault %v and error %v, want none", fault, err)
		}
		return s
	}
	b.Run("one_goroutine", func(b *testing.B) {
		s := arrange(b)
		b.ReportAllocs()
		for b.Loop() {
			lease, ok := s.Admit()
			if !ok {
				b.Fatal("Admit(): got no lease, want one")
			}
			s.Release(lease)
		}
	})
	b.Run("all_processors", func(b *testing.B) {
		s := arrange(b)
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				lease, ok := s.Admit()
				if !ok {
					b.Error("Admit(): got no lease, want one")
					return
				}
				s.Release(lease)
			}
		})
	})
}
