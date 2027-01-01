package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The first deployment of a service with a route: its container is
// created with its upstream alias on the ingress network, its readiness
// is probed from inside the ingress container, its pointer file is
// written first, and its routes are then added by one change of the
// ingress configuration. No drain follows.
//
// Spec: ING-030, ING-023, ING-014, ING-031, NET-012, NET-004, SVC-016
func TestDeployRouted_FirstDeployment(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	before := w.live()
	out, err := deployRouted(t.Context(), w, w.direct(1))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionCreate || out.Result != state.ResultDone || out.Current == nil {
		t.Fatalf("outcome: got the action %q, the result %q and the current container %v, want create, done and a container", out.Action, out.Result, out.Current)
	}
	alias := aliasOf(w.target(), out.Current.Name)
	if got := w.pointer(); got != alias || !strings.HasPrefix(alias, serviceName+"-"+newRelease+"-") {
		t.Errorf("pointer file: got %q, want the upstream alias %q of the new container, formed from the service, the release and a suffix", got, alias)
	}
	inspected := w.inspect(out.Current.ID)
	var aliases []string
	for _, attachment := range inspected.Networks {
		aliases = append(aliases, attachment.Aliases...)
	}
	if len(aliases) != 1 || aliases[0] != alias {
		t.Errorf("aliases of the new container: got %v, want the upstream alias %q on the ingress network and no other", aliases, alias)
	}
	if got := w.live(); got != before+1 {
		t.Errorf("live generation: got %d, want %d: the routes are added by one change of the configuration", got, before+1)
	}
	entry, found := w.entry()
	if !found || !entry.Forwards() || len(entry.Routes) != 1 || entry.Routes[0].Hosts[0] != routeHost {
		t.Errorf("entry of the site record: got %+v (found %t), want one that forwards the route of %s", entry, found, routeHost)
	}
	if got := w.caddy.Current(app, serviceName); got != alias {
		t.Errorf("target of the switch module: got %q, want %q", got, alias)
	}
	if record := w.record(); record == nil || record.Container == nil || record.Container.ID != out.Current.ID || record.Release != newRelease {
		t.Errorf("record of the service: got %+v, want the new container and the release", record)
	}
	// A second run finds nothing to do, and loads nothing new.
	reloads := w.caddy.Reloads()
	again, err := deployRouted(t.Context(), w, w.direct(2))
	if err != nil || again.Action != ActionUnchanged || again.Changed {
		t.Errorf("second run: got the action %q, changed %t and the error %v, want unchanged and no change", again.Action, again.Changed, err)
	}
	if got := w.caddy.Reloads(); got != reloads {
		t.Errorf("reloads after the second run: got %d, want %d: a change that would produce the configuration in effect is not made", got, reloads)
	}
}

// The replacement of a service with a route is a traffic switch: the
// pointer file is replaced by one that names the new container, the
// switch module confirms it, and only then is the former container
// drained and retired. It is no change of the ingress configuration:
// no generation is written and nothing is reloaded.
//
// Spec: ING-030, ING-016, ING-032, ING-034, ING-049, REL-014
func TestDeployRouted_Replacement(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	live, reloads, loads := w.live(), w.caddy.Reloads(), w.caddy.Loads()

	out, err := deployRouted(t.Context(), w, w.direct(1))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionReplace || out.Result != state.ResultDone || out.Current == nil || out.Current.ID == old.ID {
		t.Fatalf("outcome: got the action %q, the result %q and the current container %v, want replace, done and a new container", out.Action, out.Result, out.Current)
	}
	alias := aliasOf(w.target(), out.Current.Name)
	if got := w.pointer(); got != alias {
		t.Errorf("pointer file: got %q, want %q", got, alias)
	}
	if got := w.caddy.Current(app, serviceName); got != alias {
		t.Errorf("target of the switch module: got %q, want %q", got, alias)
	}
	if got := w.live(); got != live {
		t.Errorf("live generation: got %d, want %d: a traffic switch writes no generation", got, live)
	}
	if got := w.caddy.Reloads(); got != reloads {
		t.Errorf("reloads: got %d, want %d: a traffic switch reloads nothing", got, reloads)
	}
	if got := w.caddy.Loads(); got <= loads {
		t.Errorf("requests load: got %d, want more than %d", got, loads)
	}
	if got := w.aliases(); len(got) != 1 || got[0] != alias {
		t.Errorf("running containers: got %v, want the new container alone: the former one was retired", got)
	}
}

// The drain ends at the first answer of the switch module that no
// admitted request is left, and at the drain timeout otherwise, which is
// no failure.
//
// Spec: ING-032
func TestDeployRouted_Drain(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		// held is the time for which requests stay on the old container;
		// zero means until the end of the test.
		held       time.Duration
		least, max time.Duration
	}{
		{"requests that end", 12 * time.Second, 12 * time.Second, drainTimeout},
		{"requests that outlast the drain timeout", 0, drainTimeout, drainTimeout + stopTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newRoutedWorld(t)
			servingRouted(w)
			old := w.record().Container
			w.caddy.Hold(app, serviceName, aliasOf(w.target(), old.Name), 3, tt.held)
			s := w.direct(1)
			// The former container is stopped only after the drain.
			var stopped time.Time
			s.Engine = hooked{Engine: s.Engine, before: func(op, id string) {
				if strings.HasPrefix(op, "ContainerKill") && id == old.ID && stopped.IsZero() {
					stopped = w.clock.Now()
				}
			}}
			s.Ingress.Engine = s.Engine
			begin := w.clock.Now()
			out, err := deployRouted(t.Context(), w, s)
			if err != nil || out.Result != state.ResultDone {
				t.Fatalf("Deploy: got the result %q and the error %v, want done and no error", out.Result, err)
			}
			if stopped.IsZero() {
				t.Fatalf("former container: got no stop signal, want one after the drain")
			}
			if waited := stopped.Sub(begin); waited < tt.least || waited > tt.max+readyTimeout {
				t.Errorf("time until the former container was stopped: got %s, want at least %s", waited, tt.least)
			}
			if got := len(w.running()); got != 1 {
				t.Errorf("running containers: got %d, want 1", got)
			}
		})
	}
}

// A new container that never becomes ready leaves the traffic on the
// former one: the pointer file and the ingress are untouched, the new
// container is removed, and the report names the last result of the
// probe.
//
// Spec: ING-033, ING-031, SVC-016, SVC-020, REL-015
func TestDeployRouted_NotReady(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	oldAlias := aliasOf(w.target(), old.Name)
	live, loads := w.live(), w.caddy.Loads()
	w.caddy.Probe = func(alias string, _ int, _ string) int {
		if alias == oldAlias {
			return 200
		}
		return 503
	}
	out, err := deployRouted(t.Context(), w, w.direct(1))
	reported := structured(t, err)
	if reported.Class != exit.Failed || reported.Code != exit.RolloutNotReady {
		t.Errorf("error: got the class %d and the code %q, want 1 and %q", reported.Class, reported.Code, exit.RolloutNotReady)
	}
	if !strings.Contains(reported.Cause, "status 503") {
		t.Errorf("cause: got %q, want the last result of the probe", reported.Cause)
	}
	if out.Result != state.ResultFailed {
		t.Errorf("result: got %q, want failed", out.Result)
	}
	if got := w.pointer(); got != oldAlias {
		t.Errorf("pointer file: got %q, want the former container %q", got, oldAlias)
	}
	if got := w.caddy.Current(app, serviceName); got != oldAlias {
		t.Errorf("target of the switch module: got %q, want %q", got, oldAlias)
	}
	if got := w.live(); got != live {
		t.Errorf("live generation: got %d, want %d", got, live)
	}
	// The run asked the module to load the pointer file once, before it
	// cleared anything, and made no switch.
	if got := w.caddy.Loads(); got != loads+1 {
		t.Errorf("requests load: got %d, want %d", got, loads+1)
	}
	if got := w.aliases(); len(got) != 1 || got[0] != oldAlias {
		t.Errorf("running containers: got %v, want the former container alone", got)
	}
	if got := w.inspect(old.ID); got.State != engine.StateRunning {
		t.Errorf("former container: got the state %q, want running", got.State)
	}
}

// Caddy rejects the configuration with the routes of a first deployment:
// what is served is unchanged, the active generation stays, the new
// container is removed, and the report holds the message of Caddy.
//
// Spec: ING-016, ING-033
func TestDeployRouted_RejectedConfiguration(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	live := w.live()
	w.caddy.Reject = func(text string) string {
		if strings.Contains(text, routeHost) {
			return "/etc/caddy/gen/2/sites/shop-production.caddy:2: the host name is refused by the test"
		}
		return ""
	}
	out, err := deployRouted(t.Context(), w, w.direct(1))
	reported := structured(t, err)
	if reported.Class != exit.Failed || reported.Code != exit.IngressChangeRejected {
		t.Errorf("error: got the class %d and the code %q, want 1 and %q", reported.Class, reported.Code, exit.IngressChangeRejected)
	}
	if !strings.Contains(reported.Cause, "shop-production.caddy:2") {
		t.Errorf("cause: got %q, want the message of Caddy with file and line", reported.Cause)
	}
	if out.Result != state.ResultFailed || len(w.running()) != 0 {
		t.Errorf("result: got %q with %d running containers, want failed and none", out.Result, len(w.running()))
	}
	if got := w.live(); got != live {
		t.Errorf("live generation: got %d, want %d", got, live)
	}
	if _, found := w.entry(); found {
		t.Errorf("entry of the site record: got one, want none")
	}
}

// A release that changes only the routes of a service replaces no
// container: one change of the ingress configuration applies them.
//
// Spec: REL-021, ING-023
func TestDeployRouted_RoutesOnly(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	out, err := deployRouted(t.Context(), w, w.direct(1))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	current, reloads := out.Current.ID, w.caddy.Reloads()
	changed := w.routed(routedDefinition(newRelease, newImage, newHash, routeHost, "www.shop.example.com"))
	compared, err := w.direct(2).Compare(t.Context(), changed)
	if err != nil || compared.Action != ActionRoutes {
		t.Fatalf("Compare: got the action %q and the error %v, want routes", compared.Action, err)
	}
	out, err = w.direct(3).Deploy(t.Context(), changed)
	if err != nil || out.Action != ActionRoutes || out.Result != state.ResultDone {
		t.Fatalf("Deploy: got the action %q, the result %q and the error %v, want routes and done", out.Action, out.Result, err)
	}
	if out.Current == nil || out.Current.ID != current || len(w.running()) != 1 {
		t.Errorf("containers: got the current container %v and %d running, want the same container alone", out.Current, len(w.running()))
	}
	if got := w.caddy.Reloads(); got != reloads+1 {
		t.Errorf("reloads: got %d, want %d", got, reloads+1)
	}
	entry, _ := w.entry()
	if len(entry.Routes) != 1 || len(entry.Routes[0].Hosts) != 2 {
		t.Errorf("entry: got %+v, want both host names", entry)
	}
}

// Every run that handles a service asks the ingress to load its pointer
// file before it retires a container of that service. A run that died
// between the rename of the pointer file and its own request left the
// module forwarding to the former container: the next run makes the
// module agree with the file, drains the former container and retires
// it.
//
// Spec: ING-030, ING-032, ING-018
func TestDeployRouted_AfterAnInterruptedSwitch(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	oldAlias := aliasOf(w.target(), old.Name)
	// The interrupted run: the new container is ready, and the pointer
	// file names it.
	d := routedDefinition(newRelease, newImage, newHash)
	created := w.successor(d, "k7q2")
	alias := aliasOf(w.target(), created.Name)
	w.server.Files().WriteFile(t, ingress.PointerFile(w.namespace, serviceName), ingress.Pointer(alias))
	if got := w.caddy.Current(app, serviceName); got != oldAlias {
		t.Fatalf("target of the switch module before the run: got %q, want the former container %q", got, oldAlias)
	}
	w.caddy.Hold(app, serviceName, oldAlias, 2, 8*time.Second)
	live, reloads := w.live(), w.caddy.Reloads()

	s := w.direct(1)
	order := []string{}
	s.Engine = hooked{Engine: s.Engine, before: func(op, id string) {
		if id == old.ID && strings.HasPrefix(op, "ContainerKill") {
			order = append(order, op+" while the module forwards to "+w.caddy.Current(app, serviceName))
		}
	}}
	s.Ingress.Engine = s.Engine
	begin := w.clock.Now()
	out, err := deployRouted(t.Context(), w, s)
	if err != nil || out.Result != state.ResultDone || out.Action != ActionUnchanged {
		t.Fatalf("Deploy: got the action %q, the result %q and the error %v, want unchanged, done and no error", out.Action, out.Result, err)
	}
	if len(order) == 0 {
		t.Fatalf("former container: got no stop, want it retired")
	}
	for _, step := range order {
		if !strings.HasSuffix(step, alias) {
			t.Errorf("order: got %q, want the request load before the former container is retired", step)
		}
	}
	if waited := w.clock.Now().Sub(begin); waited < 8*time.Second {
		t.Errorf("time of the run: got %s, want at least the 8s of the drain of the former container", waited)
	}
	if got := w.aliases(); len(got) != 1 || got[0] != alias {
		t.Errorf("running containers: got %v, want %q alone", got, alias)
	}
	if record := w.record(); record.Container == nil || record.Container.ID != created.ID || record.Release != newRelease {
		t.Errorf("record of the service: got %+v, want the container that the pointer file names", record)
	}
	if w.live() != live || w.caddy.Reloads() != reloads {
		t.Errorf("ingress: got the generation %d and %d reloads, want %d and %d: a traffic switch leaves nothing to settle", w.live(), w.caddy.Reloads(), live, reloads)
	}
}

// An ingress that is installed and does not run is not created, started
// or repaired by an operation of a project.
//
// Spec: ING-001, ING-033
func TestDeployRouted_IngressNotRunning(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	observed, err := w.ingress().Observe(t.Context())
	if err != nil {
		t.Fatalf("Observe: got %v, want no error", err)
	}
	if err := w.server.ContainerRemove(t.Context(), observed.Container.ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	out, err := deployRouted(t.Context(), w, w.direct(1))
	reported := structured(t, err)
	if reported.Class != exit.Refused || reported.Code != exit.IngNotRunning {
		t.Errorf("error: got the class %d and the code %q, want 4 and %q", reported.Class, reported.Code, exit.IngNotRunning)
	}
	if !strings.Contains(reported.Next[0].Action, "starshift ingress setup") {
		t.Errorf("next action: got %q, want the command starshift ingress setup", reported.Next[0].Action)
	}
	if out.Changed || len(w.containers()) != 0 {
		t.Errorf("server: got changed %t and %d containers, want nothing changed", out.Changed, len(w.containers()))
	}
	again, err := w.ingress().Observe(context.WithoutCancel(t.Context()))
	if err != nil || again.State != ingress.NotRunning || again.Container != nil {
		t.Errorf("ingress afterwards: got the state %q and the container %v, want not running and no container", again.State, again.Container)
	}
}

// A pointer file that is missing or does not hold exactly one upstream
// alias refuses a run that handles the service, with nothing changed: a
// running ingress keeps forwarding to the container that it read last.
//
// Spec: ING-019, ING-048
func TestDeployRouted_PointerUnreadable(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		harm func(t *testing.T, w *world)
	}{
		{"a file that was cut short", func(t *testing.T, w *world) {
			t.Helper()
			w.server.Files().WriteFile(t, ingress.PointerFile(w.namespace, serviceName), []byte("worker-"))
		}},
		{"two lines", func(t *testing.T, w *world) {
			t.Helper()
			w.server.Files().WriteFile(t, ingress.PointerFile(w.namespace, serviceName), []byte("worker-a\nworker-b\n"))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newRoutedWorld(t)
			servingRouted(w)
			old := w.record().Container
			tt.harm(t, w)
			for _, run := range []func(s *Server) error{
				func(s *Server) error { _, err := deployRouted(t.Context(), w, s); return err },
				func(s *Server) error {
					_, err := s.Compare(t.Context(), w.routed(routedDefinition(newRelease, newImage, newHash)))
					return err
				},
			} {
				reported := structured(t, run(w.direct(1)))
				if reported.Class != exit.Refused || reported.Code != exit.IngPointerUnreadable {
					t.Errorf("error: got the class %d and the code %q, want 4 and %q", reported.Class, reported.Code, exit.IngPointerUnreadable)
				}
			}
			if got := w.running(); len(got) != 1 || got[0].ID != old.ID {
				t.Errorf("running containers: got %v, want the former container alone", got)
			}
			if got := w.caddy.Current(app, serviceName); got != aliasOf(w.target(), old.Name) {
				t.Errorf("target of the switch module: got %q, want the container that it read last", got)
			}
		})
	}
}

// A traffic switch that the ingress does not confirm within 60s stops
// neither container: the pointer file names the new container, which is
// current, and the run ends with an unknown outcome for the server. The
// next run asks the ingress to load the pointer file, drains the former
// container and retires it.
//
// Spec: ING-030, ING-033, ING-018
func TestDeployRouted_SwitchNotConfirmed(t *testing.T) {
	scripttest.Require(t)
	w := newRoutedWorld(t)
	servingRouted(w)
	old := w.record().Container
	oldAlias := aliasOf(w.target(), old.Name)
	live, reloads := w.live(), w.caddy.Reloads()
	w.caddy.Stuck = func(alias string) bool { return alias != oldAlias }
	begin := w.clock.Now()
	out, err := deployRouted(t.Context(), w, w.direct(1))
	unknown := unknownOf(t, err)
	var unconfirmed *ingress.UnconfirmedError
	if !errors.As(unknown, &unconfirmed) || !unknown.Changed {
		t.Fatalf("error: got %v, want an *UnknownError of a run that changed the server, with the switch that was not confirmed as its cause", err)
	}
	if waited := w.clock.Now().Sub(begin); waited < time.Minute {
		t.Errorf("time of the run: got %s, want at least the 60s for which the confirmation is awaited", waited)
	}
	if out.Current == nil || out.Current.ID == old.ID {
		t.Fatalf("current container: got %v, want the new container, which the pointer file names", out.Current)
	}
	alias := aliasOf(w.target(), out.Current.Name)
	if got := w.pointer(); got != alias {
		t.Errorf("pointer file: got %q, want %q", got, alias)
	}
	if got := w.aliases(); len(got) != 2 {
		t.Errorf("running containers: got %v, want both: neither is stopped", got)
	}
	if got := w.caddy.Current(app, serviceName); got != oldAlias {
		t.Errorf("target of the switch module: got %q, want the former container %q", got, oldAlias)
	}
	// The run that completes. The ingress container is not replaced
	// because of a switch.
	ingressBefore, err := w.ingress().Observe(t.Context())
	if err != nil {
		t.Fatalf("Observe: got %v, want no error", err)
	}
	w.caddy.Stuck = nil
	again, err := deployRouted(t.Context(), w, w.direct(2))
	if err != nil || again.Result != state.ResultDone {
		t.Fatalf("second run: got the result %q and the error %v, want done and no error", again.Result, err)
	}
	if got := w.aliases(); len(got) != 1 || got[0] != alias {
		t.Errorf("running containers after the second run: got %v, want %q alone", got, alias)
	}
	if got := w.caddy.Current(app, serviceName); got != alias {
		t.Errorf("target of the switch module after the second run: got %q, want %q", got, alias)
	}
	ingressAfter, err := w.ingress().Observe(t.Context())
	if err != nil || ingressAfter.Container == nil || ingressAfter.Container.ID != ingressBefore.Container.ID || w.live() != live || w.caddy.Reloads() != reloads {
		t.Errorf("ingress: got the container %v, the generation %d and %d reloads, want the same container, the generation %d and %d reloads", ingressAfter.Container, w.live(), w.caddy.Reloads(), live, reloads)
	}
}
