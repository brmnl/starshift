package inventory

import (
	"fmt"
	"strings"
	"testing"
)

// option writes the uses of an option as a command line holds them.
func option(name, line string) string {
	if line == "" {
		return "(no " + name + ")"
	}
	return name + " " + strings.ReplaceAll(line, " ", " "+name+" ")
}

// The golden files hold every part of the errors of this package: the
// class, the code, the message, the cause, the observed state and the
// next action.
//
// Spec: HST-007, HST-008, CLI-007
func TestErrors_Golden(t *testing.T) {
	var servers strings.Builder
	for _, tt := range refusedServers() {
		_, err := load(t, tt.text, "").SelectServers(values(tt.line))
		if err == nil {
			t.Fatalf("SelectServers(%q): got no error", tt.line)
		}
		fmt.Fprintf(&servers, "== %s: %s\n%s\n", tt.name, option("--servers", tt.line), describe(structured(t, err)))
	}
	golden(t, "errors/servers.golden", []byte(servers.String()))

	var services strings.Builder
	inv := load(t, project, "")
	for _, tt := range refusedServices() {
		_, err := inv.SelectServices(values(tt.line), nil)
		if err == nil {
			t.Fatalf("SelectServices(%q): got no error", tt.line)
		}
		fmt.Fprintf(&services, "== %s: %s\n%s\n", tt.name, option("--services", tt.line), describe(structured(t, err)))
	}
	golden(t, "errors/services.golden", []byte(services.String()))

	var commands strings.Builder
	for _, tt := range []struct {
		name     string
		text     string
		servers  string
		services string
		call     func(inv *Inventory, servers, services []string) error
	}{
		{
			name: "one_server_and_a_selection_of_several", text: example, servers: "web",
			call: func(inv *Inventory, servers, _ []string) error { _, err := inv.OneServer(servers); return err },
		},
		{
			name: "one_server_and_no_selection", text: example,
			call: func(inv *Inventory, servers, _ []string) error { _, err := inv.OneServer(servers); return err },
		},
		{
			name: "several_servers_and_no_selection", text: example,
			call: func(inv *Inventory, servers, _ []string) error { _, err := inv.ExplicitServers(servers); return err },
		},
		{
			name: "service_on_none_of_the_selected_servers", text: project, servers: "web-1", services: "worker",
			call: func(inv *Inventory, servers, services []string) error {
				_, err := inv.Scope(servers, services)
				return err
			},
		},
		{
			name: "servers_that_no_service_uses", text: example, servers: "tools",
			call: func(inv *Inventory, servers, services []string) error {
				_, err := inv.Scope(servers, services)
				return err
			},
		},
		{
			name: "services_without_a_server", text: project,
			call: func(inv *Inventory, servers, _ []string) error {
				_, err := inv.ScopeOf(servers, []Service{{Name: "old"}})
				return err
			},
		},
	} {
		err := tt.call(load(t, tt.text, ""), values(tt.servers), values(tt.services))
		if err == nil {
			t.Fatalf("%s: got no error", tt.name)
		}
		fmt.Fprintf(&commands, "== %s: %s, %s\n%s\n", tt.name, option("--servers", tt.servers), option("--services", tt.services), describe(structured(t, err)))
	}
	golden(t, "errors/commands.golden", []byte(commands.String()))
}

func TestListed(t *testing.T) {
	tests := []struct {
		names []string
		want  string
	}{
		{want: "none"},
		{names: []string{"a"}, want: "a"},
		{names: []string{"a", "b"}, want: "a and b"},
		{names: []string{"a", "b", "c"}, want: "a, b and c"},
	}
	for _, tt := range tests {
		if got := listed(tt.names); got != tt.want {
			t.Errorf("listed(%q): got %q, want %q", tt.names, got, tt.want)
		}
	}
}
