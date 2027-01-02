package operation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/dial"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lookup"
	"github.com/brmnl/starshift/internal/state"
)

// automaticShop is routedShop with routes of the TLS mode auto: the host
// name of web on the first server, and that of worker on the second.
const automaticShop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: edge.example.com, user: deploy}
services:
  web:
    servers: [web1]
    command: [bin/web]
    port: 8080
    routes:
      - hosts: [shop.example.com]
  worker:
    servers: [web2]
    command: [bin/worker]
    port: 8080
    routes:
      - hosts: [api.example.com]
        tls: auto
`

// records is a resolver of the operator machine that holds the addresses
// of names. It keeps the names that it was asked for.
type records struct {
	mu    sync.Mutex
	names map[string][]string
	// failing holds the names about which it gives no answer.
	failing map[string]error
	asked   []string
	// closed holds the addresses with their port that give no connection,
	// and opened those to which one was tried.
	closed map[string]error
	opened []string
}

// connect answers in the place of an address.
func (r *records) connect(_ context.Context, to netip.AddrPort) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.opened = append(r.opened, to.String())
	return r.closed[to.String()]
}

func (r *records) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, host)
	if err := r.failing[host]; err != nil {
		return nil, err
	}
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address}, nil
	}
	if len(r.names[host]) == 0 {
		return nil, fmt.Errorf("the test: %w", lookup.ErrNoRecord)
	}
	var found []netip.Addr
	for _, text := range r.names[host] {
		found = append(found, netip.MustParseAddr(text))
	}
	return found, nil
}

// resolving sets what shared sets, with the resolver of the test.
func (r *records) resolving(change func(*Ingress)) func(*Request, fleet) {
	return func(request *Request, reach fleet) {
		shared(request, reach)
		request.Ingress.Lookup, request.Ingress.Connect = r.lookup, r.connect
		if change != nil {
			change(&request.Ingress)
		}
	}
}

// about returns the warnings of a run about the host names of routes.
func about(events *recorder) []string {
	_, warnings := texts(events)
	return slices.DeleteFunc(warnings, func(text string) bool { return !strings.HasPrefix(text, "tls.") })
}

// correct returns the records that point each host name to its server.
func correct() map[string][]string {
	return map[string][]string{
		"shop.example.com": {"203.0.113.11"},
		"api.example.com":  {"203.0.113.12"},
		"edge.example.com": {"203.0.113.12"},
	}
}

// The preflight phase compares the records of the host names of the mode
// auto with the addresses of the server on which the route is, and states
// what does not fit as a warning: the deployment proceeds and ends with
// exit class 0.
//
// Spec: TLS-006, TLS-032
func TestDeploy_RecordsOfHostNames(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		names   map[string][]string
		failing map[string]error
		change  func(*Ingress)
		want    []string
	}{
		{name: "records_that_fit"},
		{name: "no_record", names: map[string][]string{"shop.example.com": nil}, want: []string{check.TLSNoRecord + " web1: the name shop.example.com has neither"}},
		{
			name: "another_address", names: map[string][]string{"shop.example.com": {"198.51.100.4", "2001:db8::4"}},
			want: []string{check.TLSMismatch + " web1: the name shop.example.com resolves to 198.51.100.4, 2001:db8::4, and none of these is an address of web1"},
		},
		{
			name: "a_stale_aaaa_record", names: map[string][]string{"shop.example.com": {"203.0.113.11", "2001:db8::4"}},
			want: []string{check.TLSStaleAAAA + " web1: the A record of shop.example.com, 203.0.113.11, points to web1, and its AAAA record, 2001:db8::4, to an address"},
		},
		{name: "a_second_a_record", names: map[string][]string{"shop.example.com": {"203.0.113.11", "198.51.100.4"}}},
		{
			name: "a_resolver_that_does_not_answer", failing: map[string]error{"api.example.com": errors.New("server misbehaving")},
			want: []string{check.TLSUnresolved + " web2: the records of api.example.com could not be compared with the addresses of web2 from this machine: server misbehaving"},
		},
		{
			name: "another_port", change: func(i *Ingress) { i.Config.HTTPSPort = 8443 },
			want: []string{
				check.TLSChallengePorts + " web1: the ingress of web1 does not publish the ports 80 and 443 on a public address (ingress.https_port is 8443), and a certificate for shop.example.com needs one of them: port 80 or 443 of the public address must be forwarded to the ingress",
				check.TLSChallengePorts + " web2: ",
			},
		},
		{
			name: "no_published_port", change: func(i *Ingress) { i.Config.Publish = false },
			want: []string{check.TLSChallengePorts + " web1: ", check.TLSChallengePorts + " web2: "},
		},
		{
			name: "loopback_addresses", change: func(i *Ingress) { i.Config.Bind = "loopback" },
			want: []string{check.TLSChallengePorts + " web1: ", check.TLSChallengePorts + " web2: "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorldOf(t, automaticShop, edgeRepository)
			resolver := &records{names: correct(), failing: tt.failing}
			maps.Copy(resolver.names, tt.names)
			got := w.attempt(t.Context(), 1, w.one(), plain(), resolver.resolving(tt.change))
			if got.result.Class != exit.Success {
				t.Fatalf("result: got the class %d with %s, want 0: the findings of TLS-006 never block", got.result.Class, codes(got.result))
			}
			warnings := about(got.events)
			if len(warnings) != len(tt.want) {
				t.Fatalf("warnings: got %q, want %q", warnings, tt.want)
			}
			for i, want := range tt.want {
				if !strings.HasPrefix(warnings[i], want) {
					t.Errorf("warning %d: got %q, want it to begin with %q", i+1, warnings[i], want)
				}
			}
		})
	}
}

// Only the host names for which the server holds no certificate yet are
// resolved: a deployment to an ingress that holds them all asks the
// resolver nothing, and one whose ingress lacks a certificate asks for
// that name and compares it.
//
// Spec: TLS-006
func TestDeploy_RecordsOnlyWithoutACertificate(t *testing.T) {
	t.Parallel()
	w := newRoutedWorldOf(t, automaticShop, edgeRepository)
	resolver := &records{names: correct()}
	if first := w.attempt(t.Context(), 1, w.one(), plain(), resolver.resolving(nil)); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	slices.Sort(resolver.asked)
	if want := []string{"203.0.113.11", "api.example.com", "edge.example.com", "shop.example.com"}; !slices.Equal(resolver.asked, want) {
		t.Errorf("names that the first deployment resolved: got %q, want %q, each once", resolver.asked, want)
	}

	resolver.asked, resolver.names = nil, nil
	second := w.attempt(t.Context(), 2, w.two(), plain(), resolver.resolving(nil))
	if second.result.Class != exit.Success || len(resolver.asked) != 0 || len(about(second.events)) != 0 {
		t.Errorf("second deployment: got the class %d, the questions %q and the warnings %q, want 0, no question and no warning", second.result.Class, resolver.asked, about(second.events))
	}

	w.caddies[web1].Certificate = func(string, string) bool { return false }
	resolver.asked = nil
	third := w.attempt(t.Context(), 3, w.one(), plain(), resolver.resolving(nil))
	warnings := about(third.events)
	if third.result.Class != exit.Success || len(warnings) != 1 || !strings.HasPrefix(warnings[0], check.TLSNoRecord+" web1: the name shop.example.com ") {
		t.Errorf("deployment without a certificate on web1: got the class %d and the warnings %q, want 0 and %s for shop.example.com", third.result.Class, warnings, check.TLSNoRecord)
	}
	if slices.Contains(resolver.asked, "api.example.com") {
		t.Errorf("questions: got %q, want none for api.example.com, whose certificate web2 holds", resolver.asked)
	}
}

// A certificate that is still pending after the wait gives the results of
// TCP connections from the operator machine to the ports 80 and 443 of
// each address of the host name. Nothing is connected to while the
// certificates are present, and nothing where the name has no record.
//
// Spec: TLS-005, SEC-020
func TestDeploy_ConnectionsWhileACertificateIsPending(t *testing.T) {
	t.Parallel()
	pending := func(got attempt) []string {
		return slices.DeleteFunc(about(got.events), func(text string) bool { return !strings.HasPrefix(text, "tls.certificate_pending ") })
	}
	tests := []struct {
		name    string
		held    bool
		names   []string
		failing error
		closed  map[string]error
		want    string
		opened  []string
	}{
		{name: "held", held: true, names: []string{"203.0.113.11"}},
		{
			name: "two_addresses", names: []string{"203.0.113.11", "2001:db8::11"},
			closed: map[string]error{"203.0.113.11:443": dial.ErrRefused, "[2001:db8::11]:80": dial.ErrNoAnswer, "[2001:db8::11]:443": dial.ErrNoAnswer},
			want:   "TCP connections from this machine: 203.0.113.11:80 connected, 203.0.113.11:443 refused, [2001:db8::11]:80 no answer within 5s, [2001:db8::11]:443 no answer within 5s",
			opened: []string{"203.0.113.11:443", "203.0.113.11:80", "[2001:db8::11]:443", "[2001:db8::11]:80"},
		},
		{name: "no_record", want: "shop.example.com has neither an A nor an AAAA record, so no connection to it was tried"},
		{name: "no_resolver", failing: errors.New("no name server answers"), want: "could not be resolved on this machine, so no connection to it was tried: no name server answers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorldOf(t, automaticShop, edgeRepository)
			w.caddies[web1].Certificate = func(string, string) bool { return tt.held }
			resolver := &records{names: correct(), closed: tt.closed, failing: map[string]error{"shop.example.com": tt.failing}}
			resolver.names["shop.example.com"] = tt.names
			got := w.attempt(t.Context(), 1, w.one(), plain(), resolver.resolving(nil))
			warnings := pending(got)
			if got.result.Class != exit.Success || (len(warnings) == 1) == tt.held || len(warnings) > 1 {
				t.Fatalf("deployment: got the class %d with %s and the warnings %q, want 0 and one warning for a pending certificate", got.result.Class, codes(got.result), warnings)
			}
			if !tt.held && !strings.HasSuffix(warnings[0], tt.want) {
				t.Errorf("warning: got %q, want %q at its end", warnings[0], tt.want)
			}
			slices.Sort(resolver.opened)
			if !slices.Equal(resolver.opened, tt.opened) {
				t.Errorf("connections: got %q, want %q", resolver.opened, tt.opened)
			}
		})
	}
}

// A server that is lost while it is asked for the addresses of its
// interfaces ends the deployment before anything on a server changes, as
// every server that is lost in the preflight phase does.
//
// Spec: TLS-006, REL-032
func TestDeploy_LostBeforeTheComparison(t *testing.T) {
	t.Parallel()
	resolver := &records{names: correct()}
	const reading = "server-addresses"
	whole := newRoutedWorldOf(t, automaticShop, edgeRepository)
	calls := whole.attempt(t.Context(), 1, whole.one(), plain(), resolver.resolving(nil)).calls[web1]
	boundary := slices.Index(calls, reading)
	if boundary < 0 {
		t.Fatalf("boundaries of %s: got %q, want %q among them", web1, calls, reading)
	}
	w := newRoutedWorldOf(t, automaticShop, edgeRepository)
	got := w.attempt(t.Context(), 1, w.one(), at(fault.LostBefore, web1, boundary+1), resolver.resolving(nil))
	if got.result.Class != exit.Refused || w.records(web1) != "" || w.records(web2) != "" {
		t.Errorf("result: got the class %d with %s and the records %q and %q, want 4 and no record", got.result.Class, codes(got.result), w.records(web1), w.records(web2))
	}
}

// sharedHost is a configuration with two services that have routes for one
// host name on the first server: web for every path, and api for /api.
const sharedHost = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
services:
  web:
    servers: [web1]
    command: [bin/web]
    port: 8080
    routes:
      - hosts: [shop.example.com]
        tls: MODE
  api:
    servers: [web1]
    command: [bin/api]
    port: 8080
    routes:
      - hosts: [shop.example.com]
        paths: [/api]
        tls: MODE
  worker:
    servers: [web2]
    command: [bin/worker]
`

// modes returns the modes of the routes of web and api in a generation of
// the ingress of the first server.
func (w *routedWorld) modes(generation state.Generation) map[string]string {
	w.tb.Helper()
	site, found, err := w.edgeOf(web1).Site(w.tb.Context(), generation, w.namespace)
	if err != nil || !found {
		w.tb.Fatalf("site record of the generation %d: got found %t and %v, want the record", generation, found, err)
	}
	modes := map[string]string{}
	for name, entry := range site.Services {
		for _, route := range entry.Routes {
			modes[name] += route.TLS
		}
	}
	return modes
}

// A changed setting of a host name takes effect for the routes of both
// services with the first change of the ingress configuration. A
// deployment that is limited to one of the services is refused before
// anything changes, because the other one keeps its routes.
//
// Spec: TLS-002, TLS-032
func TestDeploy_SettingOfASharedHostName(t *testing.T) {
	t.Parallel()
	w := newRoutedWorldOf(t, strings.ReplaceAll(sharedHost, "MODE", "internal"), edgeRepository)
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	before := w.seen(web1).Live
	limited := func(services ...string) func(*Request, fleet) {
		return func(request *Request, reach fleet) {
			shared(request, reach)
			scope, err := w.inventory.Scope(nil, services)
			if err != nil {
				t.Fatalf("Scope: got error %v, want a scope", err)
			}
			request.Plan.Scope, request.Plan.Options.LimitedToServices = scope, true
		}
	}

	w.reconfigure(strings.ReplaceAll(sharedHost, "MODE", `"off"`))
	refused := w.attempt(t.Context(), 2, w.two(), plain(), limited(web, "worker"))
	if refused.result.Class != exit.Refused || codes(refused.result) != "tls.host_setting_conflict/4@web1" {
		t.Fatalf("limited deployment: got the class %d with %s, want 4 with tls.host_setting_conflict", refused.result.Class, codes(refused.result))
	}
	observed := refused.result.Errors[0].Cause + " " + refused.result.Errors[0].Message
	for _, word := range []string{"shop.example.com", "tls", web, "api"} {
		if !strings.Contains(observed, word) {
			t.Errorf("finding: got %q, want it to name %q", observed, word)
		}
	}
	if got := w.seen(web1).Live; got != before {
		t.Errorf("live generation after the refusal: got %d, want %d", got, before)
	}

	both := w.attempt(t.Context(), 3, w.two(), plain(), limited(web, "api", "worker"))
	if both.result.Class != exit.Success {
		t.Fatalf("deployment of both services: got the class %d with %s, want 0", both.result.Class, codes(both.result))
	}
	want := map[string]string{web: "off", "api": "off"}
	if got := w.modes(before + 1); !maps.Equal(got, want) {
		t.Errorf("modes after the first change of the configuration: got %v, want %v", got, want)
	}
	if got := w.modes(w.seen(web1).Live); !maps.Equal(got, want) {
		t.Errorf("modes after the deployment: got %v, want %v", got, want)
	}
}

// A route without TLS gives a warning on an ingress that clients can
// reach directly, and none where the ports are not published or are bound
// to private addresses alone.
//
// Spec: TLS-013
func TestDeploy_PlainRoute(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*ingress.Config)
		warned bool
	}{
		{"public_addresses", func(*ingress.Config) {}, true},
		{"one_public_address", func(c *ingress.Config) { c.Bind = "10.0.0.2,203.0.113.11" }, true},
		{"private_addresses", func(c *ingress.Config) { c.Bind = "10.0.0.2,fd00::2,fe80::2,127.0.0.1" }, false},
		{"loopback_addresses", func(c *ingress.Config) { c.Bind = "loopback" }, false},
		{"no_published_port", func(c *ingress.Config) { c.Publish = false }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t, edgeRepository)
			got := w.attempt(t.Context(), 1, w.one(), plain(), func(request *Request, reach fleet) {
				shared(request, reach)
				tt.change(&request.Ingress.Config)
			})
			if got.result.Class != exit.Success {
				t.Fatalf("result: got the class %d with %s, want 0", got.result.Class, codes(got.result))
			}
			var want []string
			if tt.warned {
				for _, name := range w.names {
					want = append(want, check.TLSPlainHTTP+" "+name+`: the route of web for shop.example.com has tls: "off"`)
				}
			}
			warnings := about(got.events)
			if len(warnings) != len(want) {
				t.Fatalf("warnings: got %q, want %q", warnings, want)
			}
			for i := range want {
				if !strings.HasPrefix(warnings[i], want[i]) {
					t.Errorf("warning %d: got %q, want it to begin with %q", i+1, warnings[i], want[i])
				}
			}
		})
	}
}
