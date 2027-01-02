package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/transport"
)

// The generated configuration of a command that can create a stateful
// service holds the servers that the command did not select as well, with
// their jump servers. One whose values are not valid is left out and does
// not end the command: its error is kept for the case that the server is
// needed.
//
// Spec: DAT-044, HST-011, HST-015
func TestRemote_FurtherServers(t *testing.T) {
	web1 := inventory.Server{Name: "web1", Host: "192.0.2.11", User: "deploy"}
	web2 := inventory.Server{Name: "web2", Host: "192.0.2.12", User: "deploy", Jump: []inventory.Hop{{User: "ops", Host: "bastion.example.com", Port: 2222}}}
	web3 := inventory.Server{Name: "web3", Host: "two words", User: "deploy"}
	r := &remote{
		inventory: &inventory.Inventory{Servers: []inventory.Server{web1, web2, web3}},
		servers:   []inventory.Server{web1},
		invalid:   map[string]*exit.StructuredError{},
	}
	settings := transport.Settings{Profile: transport.ProfileIsolated}
	further := r.further(settings)
	if len(further) != 1 || further[0].Name != "web2" {
		t.Fatalf("further servers: got %+v, want web2 alone", further)
	}
	configuration, err := transport.NewConfiguration(settings, append(further, transportServer(web1)))
	if err != nil {
		t.Fatalf("NewConfiguration: got error %v, want none", err)
	}
	if content := string(configuration.Content("web2")); !strings.Contains(content, "ProxyJump") {
		t.Errorf("configuration of web2: got no ProxyJump in\n%s", content)
	}
	if kept := r.invalid["web3"]; len(r.invalid) != 1 || kept == nil || kept.Class != exit.InvalidConfiguration {
		t.Errorf("errors that are kept: got %v, want that of web3 with the exit class 3", r.invalid)
	}
}
