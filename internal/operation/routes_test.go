package operation

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
)

// reconfigure replaces the configuration of a world, as an operator
// changes the file between two deployments.
func (w *world) reconfigure(text string) {
	w.tb.Helper()
	dir := w.tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		w.tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: toolVersion})
	if err != nil {
		w.tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		w.tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		w.tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	w.effective, w.inventory = effective, inv
}

// A release whose configuration no longer names the route of web
// withdraws it on every server: web is replaced by a container without a
// route, the site of the project and environment is gone, and the host
// name is free (REL-021-3).
//
// Spec: REL-021, ING-023, ING-025
func TestDeploy_WithdrawsARoute(t *testing.T) {
	t.Parallel()
	w := newRoutedWorld(t, edgeRepository)
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	w.reconfigure(strings.Replace(routedShop, "    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n", "", 1))
	second := w.attempt(t.Context(), 2, w.two(), plain(), shared)
	if second.result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", second.result.Class, codes(second.result))
	}
	for _, name := range w.names {
		observed := w.seen(name)
		if _, found, err := w.edgeOf(name).Site(t.Context(), observed.Live, w.namespace); err != nil || found {
			t.Errorf("site of %s: got found %t and the error %v, want none: the route is withdrawn", name, found, err)
		}
		if got := w.pointerOf(name); got != "" {
			t.Errorf("pointer file of %s: got %q, want none", name, got)
		}
		if got, want := servicesOf(second.result, name), map[string]string{web1: "web:done worker:done", web2: "web:done"}[name]; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
	}
}

// A service with a route that is replaced stop-first is planned and
// deployed: its routes answer 503 while it has no container, and
// forward to the new container afterwards.
//
// Spec: ING-024
func TestDeploy_StopFirstWithARoute(t *testing.T) {
	t.Parallel()
	text := strings.Replace(routedShop, "    port: 8080\n", "    port: 8080\n    replacement: stop-first\n", 1)
	w := newRoutedWorld(t, edgeRepository)
	w.reconfigure(text)
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.pointerOf(name)
	}
	second := w.attempt(t.Context(), 2, w.two(), plain(), shared)
	if second.result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0", second.result.Class, codes(second.result))
	}
	for _, name := range w.names {
		alias := w.pointerOf(name)
		if alias == "" || alias == before[name] || w.caddies[name].Current("shop-default", web) != alias {
			t.Errorf("pointer file of %s: got %q (before %q), want a new container that the switch module forwards to", name, alias, before[name])
		}
	}
}

// A network of the ingress whose options differ is found in the preflight
// phase, before a record is written: an ingress network that is not
// internal refuses the deployment with exit class 4, and an edge network
// without IPv6 on a server with IPv6 is a warning. Neither is changed.
//
// Spec: NET-003, NET-029, REL-029
func TestDeploy_NetworksOfTheIngressThatDiffer(t *testing.T) {
	t.Parallel()
	w := newRoutedWorld(t, edgeRepository)
	create := func(spec engine.NetworkSpec) {
		if _, err := w.servers[web1].NetworkCreate(t.Context(), spec); err != nil {
			t.Fatalf("NetworkCreate: got %v, want no error", err)
		}
	}
	create(engine.NetworkSpec{Name: ingress.EdgeNetwork, Labels: map[string]string{ingress.LabelComponent: ingress.ComponentIngress}, IPv4Prefix: 24, GatewayMode: engine.GatewayNAT})
	first := w.attempt(t.Context(), 1, w.one(), plain(), shared)
	if first.result.Class != exit.Success {
		t.Fatalf("deployment with an edge network without IPv6: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	_, warnings := texts(first.events)
	if found := slices.ContainsFunc(warnings, func(text string) bool {
		return strings.HasPrefix(text, check.NetIPv6Mismatch+" web1: the network starshift-edge ")
	}); found != kernelIPv6() {
		t.Errorf("warnings: got %q, want the edge network of web1 in them: %t", warnings, kernelIPv6())
	}

	w = newRoutedWorld(t, edgeRepository)
	create(engine.NetworkSpec{
		Name:   ingress.NetworkName(w.namespace),
		Labels: map[string]string{ingress.LabelProject: w.namespace.Project(), ingress.LabelEnvironment: w.namespace.Environment()}, IPv4Prefix: 24, IPv6Prefix: 64,
	})
	refused := w.attempt(t.Context(), 1, w.one(), plain(), shared)
	if refused.result.Class != exit.Refused || codes(refused.result) != "net.ingress_network_not_internal/4@web1" || w.records(web1) != "" {
		t.Errorf("deployment with an ingress network that is not internal: got the class %d with %s and the records %q, want 4, the finding and no record", refused.result.Class, codes(refused.result), w.records(web1))
	}
}
