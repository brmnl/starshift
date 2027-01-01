package trafficswitch

import (
	"testing"

	caddycmd "github.com/caddyserver/caddy/v2/cmd"

	"github.com/brmnl/starshift/caddy/internal/probe"
)

// The module registers the readiness probe as a subcommand of Caddy, with
// the flags that starshift gives it.
//
// Spec: ING-031, SVC-016, TLS-005
func TestProbeCommand(t *testing.T) {
	command, registered := caddycmd.Commands()[probe.Name]
	if !registered {
		t.Fatalf("commands of Caddy: got no command %s, want the probe of the module", probe.Name)
	}
	for _, name := range []string{"address", "connect", "certificate", "root", "method", "path", "header", "timeout"} {
		if command.Flags == nil || command.Flags.Lookup(name) == nil {
			t.Errorf("flags of %s: got no flag --%s, want it", probe.Name, name)
		}
	}
}
