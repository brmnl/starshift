package check

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// The firewall backend that the engine reports: iptables is supported,
// nftables is a warning, and no backend or an unknown one is a warning
// that states that the backend could not be determined. Each lets the
// operation continue.
//
// Spec: NET-032
func TestFirewall(t *testing.T) {
	tests := []struct {
		backend string
		id      string
		words   string
	}{
		{"iptables", "", ""},
		{"nftables", NetFirewallExperimental, "nftables"},
		{"", NetFirewallNone, "could not be determined"},
		{"ebpf", NetFirewallNone, `"ebpf"`},
	}
	for _, tt := range tests {
		got := Firewall("web1", engine.Info{FirewallBackend: tt.backend})
		switch {
		case tt.id == "" && got != nil:
			t.Errorf("backend %q: got %+v, want no finding", tt.backend, got)
		case tt.id != "" && (got == nil || got.ID != tt.id || got.Result != Warn || got.Blocking() || !strings.Contains(got.Observed, tt.words) || got.Server != "web1"):
			t.Errorf("backend %q: got %+v, want the warning %s that names %s", tt.backend, got, tt.id, tt.words)
		}
	}
	// The findings of the preflight phase hold it, as warnings.
	observed := Observed{Server: "web1", Info: engine.Info{FirewallBackend: "nftables"}}
	var found bool
	for _, finding := range Server(observed) {
		found = found || finding.ID == NetFirewallExperimental
	}
	if !found {
		t.Errorf("findings of the preflight phase: got no %s, want it", NetFirewallExperimental)
	}
}
