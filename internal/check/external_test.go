package check

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
)

// A container is attached to an external network only when the server holds it
// as a bridge network that is none of the shared ingress. Every network that
// does not fit is reported, and every finding refuses the command.
//
// Spec: NET-024, NET-041
func TestExternalNetworks(t *testing.T) {
	ingress := func(name, project, environment string) engine.Network {
		return engine.Network{Name: name, Driver: "bridge", Scope: "local", Internal: true, Labels: map[string]string{labelProject: project, labelEnvironment: environment}}
	}
	listed := []engine.Network{
		{Name: "monitoring", Driver: "bridge", Scope: "local"},
		{Name: "internal", Driver: "bridge", Scope: "local", Internal: true},
		{Name: "spanning", Driver: "overlay", Scope: "swarm"},
		{Name: "shared", Driver: "bridge", Scope: "swarm"},
		{Name: "flat", Driver: "macvlan", Scope: "local"},
		{Name: "metrics-ingress", Driver: "bridge", Scope: "local"},
		{Name: "proxy", Driver: "bridge", Scope: "local", Labels: map[string]string{labelComponent: componentIngress}},
		ingress("blog-default-ingress", "blog", "default"),
		ingress("blog-default-default", "blog", "default"),
	}
	tests := []struct {
		name, networks, want, text string
	}{
		{name: "bridge_network", networks: "monitoring"},
		{name: "internal_network", networks: "internal"},
		{name: "default_network_of_another_project", networks: "blog-default-default"},
		{name: "name_that_ends_like_an_ingress_network", networks: "metrics-ingress"},
		{name: "no_external_network"},
		{name: "missing", networks: "backup", want: NetExternalMissing, text: "backup does not exist on web1"},
		{name: "overlay", networks: "spanning", want: NetExternalUnsupported, text: "has the driver overlay"},
		{name: "macvlan", networks: "flat", want: NetExternalUnsupported, text: "has the driver macvlan"},
		{name: "bridge_of_a_swarm", networks: "shared", want: NetExternalUnsupported, text: "the scope swarm"},
		{name: "ingress_network_of_another_project", networks: "blog-default-ingress", want: NetExternalReserved, text: "the ingress network of the project blog, environment default"},
		{name: "edge_network", networks: "proxy", want: NetExternalReserved, text: "its edge network"},
		{name: "several", networks: "monitoring backup flat", want: NetExternalMissing + " " + NetExternalUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ids []string
			text := ""
			for _, finding := range ExternalNetworks("web1", "api", strings.Fields(tt.networks), listed) {
				ids = append(ids, finding.ID)
				text += finding.Observed
				if !finding.Blocking() || finding.Server != "web1" || finding.Service != "api" || finding.Remediation == "" {
					t.Errorf("finding: got %+v, want a blocking one of api on web1 with a remedy", finding)
				}
			}
			if got := strings.Join(ids, " "); got != tt.want || !strings.Contains(text, tt.text) {
				t.Errorf("findings: got %q with %q, want %q with %q", got, text, tt.want, tt.text)
			}
		})
	}
}
