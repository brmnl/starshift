package check

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
)

// The finding of an IPv6 default route from a router advertisement: where
// it exists, what it states, and when it blocks.
//
// Spec: NET-036, OPR-023
func TestRouteHazard(t *testing.T) {
	routes := func(four bool, family, accept string) script.Routes {
		return script.Routes{IPv4: four, Family: family, Advertised: []script.AdvertisedRoute{{Interface: "eth0", AcceptRA: accept, Forwarding: "0"}}}
	}
	tests := []struct {
		name            string
		routes          script.Routes
		creates, option bool
		want            Severity
		text            string
	}{
		{name: "ipv6_only", routes: routes(false, script.FamilyIPv6, "1"), creates: true, want: Blocking, text: "has no IPv4 default route"},
		{name: "reached_over_ipv6", routes: routes(true, script.FamilyIPv6, "1"), creates: true, want: Blocking, text: "over IPv6"},
		{name: "reached_over_an_unknown_family", routes: routes(true, script.FamilyUnknown, "1"), creates: true, want: Blocking, text: "does not state"},
		{name: "the_option", routes: routes(false, script.FamilyIPv6, "1"), creates: true, option: true, want: Warning, text: "--allow-ipv6-route-hazard"},
		{name: "no_network_is_created", routes: routes(false, script.FamilyIPv6, "1"), want: Warning},
		{name: "reached_over_ipv4", routes: routes(true, script.FamilyIPv4, "1"), creates: true, want: Warning},
		{name: "accept_ra_2", routes: routes(false, script.FamilyIPv6, "2"), creates: true},
		{name: "accept_ra_0", routes: routes(false, script.FamilyIPv6, "0"), creates: true},
		{name: "no_such_route", routes: script.Routes{Family: script.FamilyIPv6}, creates: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			finding := RouteHazard("web1", tt.routes, tt.creates, tt.option)
			if finding == nil {
				if tt.want != "" {
					t.Errorf("RouteHazard: got no finding, want one with the severity %s", tt.want)
				}
				return
			}
			text := finding.Observed + " " + finding.Remediation
			if finding.ID != NetIPv6RouteHazard || finding.Severity() != tt.want || !strings.Contains(text, tt.text) {
				t.Errorf("RouteHazard: got %+v, want %s with the severity %q and %q", *finding, NetIPv6RouteHazard, tt.want, tt.text)
			}
			for _, want := range []string{"the interface eth0 (accept_ra is 1, forwarding is 0)", "set accept_ra to 2 for eth0", "configure the IPv6 default route statically"} {
				if !strings.Contains(text, want) {
					t.Errorf("RouteHazard: got %q, want %q in it", text, want)
				}
			}
			// A warning is shown by what was observed alone.
			if finding.Severity() == Warning && !strings.Contains(finding.Observed, "set accept_ra to 2") {
				t.Errorf("RouteHazard: got the warning %q, want the remedies in it", finding.Observed)
			}
			if finding.Blocking() {
				if refusal := finding.Refusal(); refusal.Class != exit.Refused || refusal.Code != exit.NetIPv6RouteHazard {
					t.Errorf("Refusal: got %+v, want the class 4 and %s", refusal, exit.NetIPv6RouteHazard)
				}
			}
		})
	}
}
