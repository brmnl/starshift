package deploy

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// unrouted returns the definition of the service without a route in a
// release, with the drain timeout of the deployment.
func unrouted(release, image, hash string) Definition {
	d := definition(release, image, hash)
	d.Drain = drainTimeout
	return d
}

// withdrawRouted is the procedure Deploy for the new release of the
// service, which names no route any more.
func withdrawRouted(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Deploy(ctx, Service{Target: w.target(), Mode: StartFirst, Definition: unrouted(newRelease, newImage, newHash), RoutedBefore: true})
}

// stopFirstRouted is the procedure Deploy for the new release of the
// service with a route, replaced stop-first, with the definition of the
// old release as the one that the records hold.
func stopFirstRoutedNew(ctx context.Context, w *world, s *Server) (Outcome, error) {
	former := routedDefinition(oldRelease, oldImage, oldHash)
	return s.Deploy(ctx, Service{Target: w.target(), Mode: StopFirst, Definition: routedDefinition(newRelease, newImage, newHash), Former: &former})
}

// stopRouted is the procedure Stop of the service.
func stopService(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Stop(ctx, w.target(), drainTimeout)
}

// stoppedRouted is the state of a service with a route that was stopped
// on purpose: it served the old release, and its container is kept.
func stoppedRouted(w *world) {
	w.tb.Helper()
	servingRouted(w)
	out, err := stopService(w.tb.Context(), w, w.direct(0))
	if err != nil || out.Result != state.ResultStopped {
		w.tb.Fatalf("stop the service: got the result %q and the error %v, want stopped and no error", out.Result, err)
	}
	w.unlock()
}

// A release that names no route for the service withdraws its route: the
// new container is created and named by the record, the activation that
// drops the entry makes it current, and the former container is drained
// and retired. The site of the project and environment is gone, the host
// name is free, and the pointer file is deleted.
//
// Spec: REL-021, ING-023, ING-025, ING-032
func TestDeploy_WithdrawsTheRoute(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	comparison, err := w.direct(1).Compare(t.Context(), Service{Target: w.target(), Mode: StartFirst, Definition: unrouted(newRelease, newImage, newHash), RoutedBefore: true})
	if err != nil || comparison.Action != ActionReplace || comparison.Current == nil || comparison.Current.ID != old.ID {
		t.Fatalf("Compare: got %+v and the error %v, want a replacement of the container of the entry", comparison, err)
	}
	live := w.live()
	out, err := withdrawRouted(t.Context(), w, w.direct(2))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionReplace || out.Result != state.ResultDone || out.Current == nil || out.Current.ID == old.ID {
		t.Fatalf("outcome: got the action %q, the result %q and the current container %v, want replace, done and a new container", out.Action, out.Result, out.Current)
	}
	if _, found := w.entry(); found {
		t.Errorf("entry of the site record: got one, want none")
	}
	if got := w.live(); got != live+1 {
		t.Errorf("live generation: got %d, want %d: one activation drops the entry", got, live+1)
	}
	if got := w.pointer(); got != "" {
		t.Errorf("pointer file: got %q, want it deleted", got)
	}
	if record := w.record(); record == nil || record.Container == nil || record.Container.ID != out.Current.ID || record.Release != newRelease {
		t.Errorf("record of the service: got %+v, want the new container", record)
	}
	running := []string{}
	for _, c := range w.containers() {
		if c.State == engine.StateRunning {
			running = append(running, c.ID)
		}
	}
	if len(running) != 1 || running[0] != out.Current.ID {
		t.Errorf("running containers: got %v, want the new container alone", running)
	}
	// A second run finds a service without a route and nothing to do.
	again, err := withdrawRouted(t.Context(), w, w.direct(3))
	if err != nil || again.Action != ActionUnchanged {
		t.Errorf("second run: got the action %q and the error %v, want unchanged", again.Action, err)
	}
}

// A stop-first replacement of a service with a route marks the entry
// first, so that its routes answer 503, drains and retires the old
// container, creates the new one, probes it from the ingress container,
// and then writes the pointer file and gives the entry its upstream
// again.
//
// Spec: ING-024, ING-031, ING-032, SVC-016
func TestDeploy_StopFirstWithARoute(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	live := w.live()
	var steps []string
	s := w.direct(1)
	s.Watch = func(p Progress) {
		if p.Step != "" && !p.Ended {
			steps = append(steps, p.Step)
		}
	}
	out, err := stopFirstRoutedNew(t.Context(), w, s)
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionReplace || out.Result != state.ResultDone || out.Current == nil || out.Current.ID == old.ID {
		t.Fatalf("outcome: got the action %q, the result %q and the current container %v, want replace, done and a new container", out.Action, out.Result, out.Current)
	}
	alias := aliasOf(w.target(), out.Current.Name)
	entry, found := w.entry()
	if !found || !entry.Forwards() || entry.Replacing || w.pointer() != alias {
		t.Errorf("entry and pointer file: got %+v (found %t) and %q, want an entry that forwards to %q", entry, found, w.pointer(), alias)
	}
	if got := w.live(); got != live+2 {
		t.Errorf("live generation: got %d, want %d: the mark and the upstream are two activations", got, live+2)
	}
	if got := w.caddy.Current(app, serviceName); got != alias {
		t.Errorf("target of the switch module: got %q, want %q", got, alias)
	}
	want := []string{stepRoute, stepStop, stepRemove, stepCreate, stepStart, stepReady, stepRoute}
	var seen []string
	for _, step := range steps {
		if step == stepRoute || step == stepStop || step == stepRemove || step == stepCreate || step == stepStart || step == stepReady {
			if len(seen) == 0 || seen[len(seen)-1] != step {
				seen = append(seen, step)
			}
		}
	}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Errorf("steps: got %v, want %v: the routes answer 503 before the old container is stopped", seen, want)
	}
	if got := w.aliases(); len(got) != 1 || got[0] != alias {
		t.Errorf("running containers: got %v, want the new container alone", got)
	}
}

// A new container that never becomes ready after the point of no return:
// a container of the previous release is created, probed and made
// current, and the service has failed. Without a previous definition the
// routes keep answering 503 and the service is left without a container.
//
// Spec: ING-024, REL-016
func TestDeploy_StopFirstWithARouteNotReady(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name   string
		former bool
		class  exit.Class
	}{
		{"previous release serves again", true, exit.Failed},
		{"no previous definition", false, exit.Partial},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newRoutedWorld(t)
			servingRouted(w)
			w.caddy.Probe = func(alias string, _ int, _ string) int {
				if strings.HasPrefix(alias, serviceName+"-"+newRelease+"-") {
					return 503
				}
				return 200
			}
			service := Service{Target: w.target(), Mode: StopFirst, Definition: routedDefinition(newRelease, newImage, newHash)}
			if tt.former {
				former := routedDefinition(oldRelease, oldImage, oldHash)
				service.Former = &former
			}
			out, err := w.direct(1).Deploy(t.Context(), service)
			reported := structured(t, err)
			if reported.Class != tt.class || out.Result != state.ResultFailed {
				t.Fatalf("error: got the class %d and the result %q, want %d and failed", reported.Class, out.Result, tt.class)
			}
			entry, found := w.entry()
			switch {
			case tt.former:
				alias := w.pointer()
				if !found || !entry.Forwards() || !strings.HasPrefix(alias, serviceName+"-"+oldRelease+"-") || w.caddy.Current(app, serviceName) != alias {
					t.Errorf("entry: got %+v (found %t) and the pointer %q, want one that forwards to a new container of the old release", entry, found, alias)
				}
			case !found || entry.Upstream != nil || !entry.Replacing:
				t.Errorf("entry: got %+v (found %t), want the mark without an upstream: the routes answer 503", entry, found)
			}
		})
	}
}

// A service with a route is stopped on purpose: its routes answer 503
// while the entry keeps its upstream, and its container is stopped and
// kept. A deployment of a new release creates nothing, takes the kept
// container out by an entry without an upstream and removes it; a
// release without a route drops the entry.
//
// Spec: ING-024, REL-021
func TestDeploy_StoppedWithARoute(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	stoppedRouted(w)
	kept := w.record().Container
	entry, found := w.entry()
	if !found || !entry.Stopped || entry.Upstream == nil || entry.Forwards() {
		t.Fatalf("entry after the stop: got %+v (found %t), want a stopped entry that keeps its upstream", entry, found)
	}
	if got := w.inspect(kept.ID); got.State == engine.StateRunning {
		t.Fatalf("kept container: got the state %q, want stopped", got.State)
	}
	out, err := deployRouted(t.Context(), w, w.direct(1))
	if err != nil || out.Result != state.ResultStopped || out.Action != ActionRecord {
		t.Fatalf("Deploy of a stopped service: got the action %q, the result %q and the error %v, want record, stopped and no error", out.Action, out.Result, err)
	}
	entry, found = w.entry()
	if !found || !entry.Stopped || entry.Upstream != nil {
		t.Errorf("entry after the deployment: got %+v (found %t), want a stopped entry without an upstream", entry, found)
	}
	if record := w.record(); record.Container != nil || record.Release != newRelease || record.Wanted != state.WantedStopped {
		t.Errorf("record: got %+v, want the new release, no container and wanted stopped", record)
	}
	if containers := w.containers(); len(containers) != 0 {
		t.Errorf("containers: got %d, want none: the kept container of another definition is removed", len(containers))
	}
	out, err = withdrawRouted(t.Context(), w, w.direct(2))
	if err != nil || out.Result != state.ResultStopped {
		t.Fatalf("Deploy without a route: got the result %q and the error %v, want stopped and no error", out.Result, err)
	}
	if _, found := w.entry(); found || w.pointer() != "" {
		t.Errorf("entry and pointer file: got an entry (%t) and %q, want neither", found, w.pointer())
	}
}

// The fault-injection scenarios of the withdrawal of a route, of a
// stop-first replacement with a route, and of a service with a route
// that is stopped on purpose (design, sections 5.2, 5.3, 5.6 and 5.7):
// each runs without an interruption, then with the death of the process
// after every boundary that changes the server, each followed by the
// checks of the invariants, a second run and the comparison of the final
// states. With the flag -full every kind is applied at every boundary.
//
// Spec: ING-023, ING-024, REL-021, REL-032, STA-020
func TestScenario_RoutesWithdrawnStoppedAndStopFirst(t *testing.T) {
	changes := func(call fault.Call) bool { return call.Changes }
	tests := []struct {
		name      string
		setup     func(w *world)
		procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)
	}{
		{name: "withdrawal of the route", setup: servingRouted, procedure: withdrawRouted},
		{name: "stop-first replacement with a route", setup: servingRouted, procedure: stopFirstRoutedNew},
		{name: "stop of a service with a route", setup: servingRouted, procedure: stopService},
		{name: "deployment of a stopped service with a route", setup: stoppedRouted, procedure: deployRouted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := scenarioIn(newRoutedWorld, tt.setup, tt.procedure)
			s.Only = changes
			steps := explore(t, s, sample())
			t.Logf("boundaries of the run without an interruption: %s", steps)
		})
	}
}

// The requests to the container of a service that is stopped have the drain
// timeout that the caller gives, which is that of the service.
//
// Spec: SVC-052, ING-032
func TestStop_DrainsForTheTimeoutOfTheService(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name  string
		drain time.Duration
		// held is the time for which the requests stay; zero means until
		// the end of the test.
		held, least, most time.Duration
	}{
		{name: "requests_that_end", drain: time.Minute, held: 40 * time.Second, least: 40 * time.Second, most: 50 * time.Second},
		// SVC-052-7.
		{name: "requests_that_outlast_a_short_timeout", drain: 5 * time.Second, least: 5 * time.Second, most: 15 * time.Second},
		{name: "no_drain", drain: 0, most: 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t)
			servingRouted(w)
			kept := w.record().Container
			w.caddy.Hold(app, serviceName, aliasOf(w.target(), kept.Name), 1, tt.held)
			s := w.direct(1)
			var signalled time.Time
			s.Engine = hooked{Engine: s.Engine, before: func(op, id string) {
				if strings.HasPrefix(op, "ContainerKill") && id == kept.ID && signalled.IsZero() {
					signalled = w.clock.Now()
				}
			}}
			s.Ingress.Engine = s.Engine
			begin := w.clock.Now()
			out, err := s.Stop(t.Context(), w.target(), tt.drain)
			if err != nil || out.Result != state.ResultStopped {
				t.Fatalf("Stop: got the result %q and the error %v, want stopped and no error", out.Result, err)
			}
			if signalled.IsZero() {
				t.Fatal("container: got no stop signal, want one after the drain")
			}
			if waited := signalled.Sub(begin); waited < tt.least || waited > tt.most {
				t.Errorf("time until the stop signal: got %s, want %s to %s", waited, tt.least, tt.most)
			}
		})
	}
}

// Routes that cannot be changed leave the container running and serving,
// while the service is recorded as stopped on purpose. That is the exit
// class 5, and the next stop completes the work (SVC-052-4).
//
// Spec: SVC-052, CLI-029
func TestStop_RoutesThatCannotBeChanged(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newRoutedWorld(t)
	servingRouted(w)
	kept := w.record().Container
	live := w.live()
	w.caddy.Reject = func(string) string { return "the configuration is refused by the test" }
	out, err := stopService(t.Context(), w, w.direct(1))
	reported := structured(t, err)
	if reported.Class != exit.Partial || reported.Code != exit.IngressChangeRejected {
		t.Errorf("error: got the class %d and the code %q, want 5 and %q", reported.Class, reported.Code, exit.IngressChangeRejected)
	}
	if last := reported.Next[len(reported.Next)-1].Command; last != "starshift service stop "+serviceName {
		t.Errorf("next action: got %q, want the stop again", last)
	}
	if out.Result == state.ResultStopped {
		t.Error("result: got stopped, want a stop that is not complete")
	}
	if got := w.inspect(kept.ID).State; got != engine.StateRunning {
		t.Errorf("container: got the state %s, want it running", got)
	}
	if entry, found := w.entry(); !found || entry.Stopped || w.live() != live {
		t.Errorf("routes: got the entry %+v in the generation %d, want them forwarding in %d", entry, w.live(), live)
	}
	if got := w.record().Wanted; got != state.WantedStopped {
		t.Errorf("record: got wanted %s, want stopped", got)
	}

	w.caddy.Reject = nil
	w.unlock()
	out, err = stopService(t.Context(), w, w.direct(2))
	if err != nil || out.Action != ActionStop || out.Result != state.ResultStopped {
		t.Errorf("stop run again: got %+v and the error %v, want the stop completed", out, err)
	}
	if entry, found := w.entry(); !found || !entry.Stopped || w.inspect(kept.ID).State != engine.StateExited {
		t.Errorf("after the second stop: got the entry %+v and the container %s, want 503 and exited", entry, w.inspect(kept.ID).State)
	}
}

// A container that cannot be stopped after its routes answer 503 leaves
// the stop half done, which is the exit class 5 (SVC-052-8).
//
// Spec: SVC-052, CLI-029
func TestStop_RoutedContainerThatCannotBeStopped(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newRoutedWorld(t)
	servingRouted(w)
	kept := w.record().Container
	s := w.direct(1)
	refused := &engine.ResponseError{Status: 500, Message: "cannot kill container"}
	s.Engine = answers{Engine: w.server, killErr: map[string]error{engine.SignalTerminate: refused, engine.SignalKill: refused}}
	out, err := stopService(t.Context(), w, s)
	reported := structured(t, err)
	if reported.Class != exit.Partial || reported.Code != exit.ContainerNotStopped {
		t.Errorf("error: got the class %d and the code %q, want 5 and %q", reported.Class, reported.Code, exit.ContainerNotStopped)
	}
	if !strings.Contains(reported.Observed, kept.Name) || !strings.Contains(reported.Observed, "503") || out.Result == state.ResultStopped {
		t.Errorf("error: got the observed state %q and the result %q, want the container, the answer 503 and no result stopped", reported.Observed, out.Result)
	}
	w.unlock()
	out, err = stopService(t.Context(), w, w.direct(2))
	if err != nil || out.Result != state.ResultStopped || w.inspect(kept.ID).State != engine.StateExited {
		t.Errorf("stop run again: got %+v and the error %v, want the stop completed", out, err)
	}
}

// After the activation that adds a host name of the TLS mode auto, the
// run waits up to 60s until the ingress holds a certificate for it, as a
// check in the ingress container finds; a certificate that is still
// pending is a warning and fails nothing.
//
// Spec: TLS-005, TLS-003
func TestDeploy_WaitsForCertificates(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name    string
		held    bool
		warning bool
	}{
		{"certificate held", true, false},
		{"certificate pending", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newRoutedWorld(t)
			asked := 0
			// No certificate authority of a test is named, so the check
			// trusts the roots of the container only.
			var roots []string
			w.caddy.Certificate = func(host, root string) bool {
				asked++
				roots = append(roots, root)
				return tt.held && host == routeHost
			}
			d := routedDefinition(newRelease, newImage, newHash)
			d.Routes[0].TLS = rendered.TLSAuto
			d.Routes[0].RedirectToHTTPS = true
			begin := w.clock.Now()
			out, err := w.direct(1).Deploy(t.Context(), w.routed(d))
			if err != nil || out.Result != state.ResultDone {
				t.Fatalf("Deploy: got the result %q and the error %v, want done: a certificate is never a condition", out.Result, err)
			}
			if asked == 0 {
				t.Errorf("certificate checks: got none, want the check in the ingress container")
			}
			if i := slices.IndexFunc(roots, func(root string) bool { return root != "" }); i >= 0 {
				t.Errorf("certificate checks: got the root file %q, want the roots of the container only", roots[i])
			}
			switch {
			case tt.warning && (len(out.Warnings) != 1 || out.Warnings[0].Code != "tls.certificate_pending" || !strings.Contains(out.Warnings[0].Message, routeHost)):
				t.Errorf("warnings: got %+v, want tls.certificate_pending for %s", out.Warnings, routeHost)
			case !tt.warning && len(out.Warnings) != 0:
				t.Errorf("warnings: got %+v, want none", out.Warnings)
			}
			if waited := w.clock.Now().Sub(begin); tt.warning && waited < time.Minute {
				t.Errorf("wait: got %s, want at least 60s for a pending certificate", waited)
			}
			// A second run adds no host name and waits for nothing.
			asked = 0
			if _, err := w.direct(2).Deploy(t.Context(), w.routed(d)); err != nil || asked != 0 {
				t.Errorf("second run: got %d checks and the error %v, want none", asked, err)
			}
		})
	}
}
