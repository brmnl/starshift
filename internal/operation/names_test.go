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
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lookup"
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
		request.Ingress.Lookup = r.lookup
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
