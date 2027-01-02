package operation

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script"
)

// advertised is the runner of a server whose script of the
// routes answers with a line of the test, or with the status 84 for none.
type advertised struct {
	lock.Runner
	line string
}

func (a advertised) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	if s.Name() == script.ServerRoutes().Name() {
		if a.line == "" {
			return script.Output{Status: 84, Stdout: []byte("starshift failed routes\n")}, nil
		}
		return script.Output{Stdout: []byte("starshift routes " + a.line + "\n")}, nil
	}
	return a.Runner.Run(ctx, s, values)
}

// advertising gives web1 the line of the routes.
func advertising(reach fleet, line string) fleet {
	link := reach.links[web1]
	link.Runner = advertised{Runner: link.Runner, line: line}
	reach.links[web1] = link
	return reach
}

// networksOf returns the names of the networks of a server.
func (w *world) networksOf(name string) []string {
	w.tb.Helper()
	listed, err := w.servers[name].NetworkList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatalf("networks of %s: got %v, want them", name, err)
	}
	var names []string
	for _, network := range listed {
		names = append(names, network.Name)
	}
	return names
}

// hazards returns the warnings of a run about the IPv6 default route.
func hazards(events *recorder) []string {
	_, warnings := texts(events)
	return slices.DeleteFunc(warnings, func(text string) bool { return !strings.HasPrefix(text, check.NetIPv6RouteHazard+" ") })
}

const (
	onlySix  = "no ipv6 eth0 1 0"
	bothFour = "yes ipv4 eth0 1 0"
)

// The first deployment to an IPv6-only server whose default route comes
// from a router advertisement is refused before a network is created. The
// option lowers the finding to a warning. A deployment that creates no
// network warns only.
//
// Spec: NET-036, REL-029
func TestDeploy_RouteHazard(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	deploy := func(run int, line string, allow bool) (Result, *recorder) {
		events := &recorder{}
		request := w.request(run, w.one(), advertising(w.direct(), line), events)
		request.AllowRouteHazard = allow
		return Deploy(t.Context(), request), events
	}

	result, _ := deploy(1, onlySix, false)
	if result.Class != exit.Refused || result.StateAfter != output.AfterUnchanged || codes(result) != "net.ipv6_route_hazard/4@web1" {
		t.Fatalf("first deployment: got the class %d, %s and %q, want 4, unchanged and the finding", result.Class, result.StateAfter, codes(result))
	}
	for _, want := range []string{"set accept_ra to 2 for eth0", "configure the IPv6 default route statically", "--allow-ipv6-route-hazard"} {
		if !strings.Contains(result.Errors[0].Next[0].Action, want) {
			t.Errorf("next step: got %q, want %q in it", result.Errors[0].Next[0].Action, want)
		}
	}
	for _, name := range w.names {
		if got := w.networksOf(name); slices.Contains(got, "shop-default-default") {
			t.Errorf("networks of %s: got %q, want none of the project", name, got)
		}
		if !w.free(name) {
			t.Errorf("lock of %s: got it held, want it released", name)
		}
	}

	// The server does not state its routes: nothing is assumed.
	if result, _ = deploy(2, "", false); result.Class != exit.Refused || result.StateAfter != output.AfterUnchanged {
		t.Errorf("deployment to a server that does not state its routes: got the class %d and %s, want 4 and unchanged", result.Class, result.StateAfter)
	}

	result, events := deploy(3, onlySix, true)
	if got := hazards(events); result.Class != exit.Success || len(got) != 1 || !strings.Contains(got[0], "--allow-ipv6-route-hazard") {
		t.Fatalf("deployment with the option: got the class %d with %s and the warnings %q, want 0 and one that names the option", result.Class, codes(result), got)
	}

	// The networks exist now.
	result, events = deploy(4, onlySix, false)
	if got := hazards(events); result.Class != exit.Success || len(got) != 1 {
		t.Errorf("deployment that creates no network: got the class %d with %s and the warnings %q, want 0 and one warning", result.Class, codes(result), got)
	}
	if result, events = deploy(5, "no ipv6 eth0 2 0", false); result.Class != exit.Success || len(hazards(events)) != 0 {
		t.Errorf("deployment with accept_ra 2: got the class %d and the warnings %q, want 0 and none", result.Class, hazards(events))
	}
}

// A server with an IPv4 default route that is reached over IPv4 gets the
// warning and the release.
//
// Spec: NET-036
func TestDeploy_RouteHazardOverIPv4(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	events := &recorder{}
	result := Deploy(t.Context(), w.request(1, w.one(), advertising(w.direct(), bothFour), events))
	if got := hazards(events); result.Class != exit.Success || len(got) != 1 || !strings.Contains(got[0], "set accept_ra to 2") {
		t.Errorf("deployment: got the class %d with %s and the warnings %q, want 0 and one warning with the remedies", result.Class, codes(result), got)
	}
}

// The networks of the ingress count as well: a deployment that adds the
// first route to a project whose default network exists is refused.
//
// Spec: NET-036, NET-002
func TestDeploy_RouteHazardOfTheIngress(t *testing.T) {
	t.Parallel()
	w := newRoutedWorld(t, edgeRepository)
	w.reconfigure(strings.Replace(routedShop, "    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n", "", 1))
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("deployment without a route: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	w.reconfigure(routedShop)
	second := w.attempt(t.Context(), 2, w.two(), plain(), func(request *Request, reach fleet) {
		shared(request, reach)
		advertising(reach, onlySix)
	})
	if second.result.Class != exit.Refused || codes(second.result) != "net.ipv6_route_hazard/4@web1" {
		t.Errorf("deployment with the first route: got the class %d and %q, want 4 and the finding", second.result.Class, codes(second.result))
	}
	if got := w.networksOf(web1); slices.Contains(got, "starshift-edge") || slices.Contains(got, "shop-default-ingress") {
		t.Errorf("networks of web1: got %q, want none of the ingress", got)
	}
}

// A rollback makes the same check and takes the same option.
//
// Spec: NET-036, REL-039
func TestRollback_RouteHazard(t *testing.T) {
	t.Parallel()
	w := seeded(t, shop)
	// The network of the project was removed by hand on web1, with what
	// used it.
	w.emptied(web1)
	back := func(run int, allow bool) (Result, *recorder) {
		events := &recorder{}
		request := w.rollbackRequest(run, "", advertising(w.direct(), onlySix), events)
		request.AllowRouteHazard = allow
		return Rollback(t.Context(), request), events
	}
	if result, _ := back(3, false); result.Class != exit.Refused || codes(result) != "net.ipv6_route_hazard/4@web1" {
		t.Fatalf("rollback: got the class %d and %q, want 4 and the finding", result.Class, codes(result))
	}
	if result, events := back(4, true); result.Class != exit.Success || len(hazards(events)) != 1 {
		t.Errorf("rollback with the option: got the class %d with %s and the warnings %q, want 0 and one warning", result.Class, codes(result), hazards(events))
	}
}

// emptied removes every container and network of a server.
func (w *world) emptied(name string) {
	w.tb.Helper()
	server := w.servers[name]
	containers, err := server.ContainerList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatal(err)
	}
	for _, container := range containers {
		if err := server.ContainerRemove(w.tb.Context(), container.ID, engine.RemoveOptions{Force: true}); err != nil {
			w.tb.Fatal(err)
		}
	}
	networks, err := server.NetworkList(w.tb.Context(), nil)
	if err != nil {
		w.tb.Fatal(err)
	}
	for _, network := range networks {
		if err := server.NetworkRemove(w.tb.Context(), network.ID); err != nil {
			w.tb.Fatal(err)
		}
	}
}
