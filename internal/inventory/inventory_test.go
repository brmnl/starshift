package inventory

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
)

// full is an inventory that sets every key of a server entry in one entry
// or another, with services that are placed by server, by group, by both
// and not at all.
const full = `version: 1
project: myapp
secrets:
  deploy_key: {environment: DEPLOY_KEY}
  deploy_certificate: {environment: DEPLOY_CERTIFICATE}
servers:
  web1:
    host: 203.0.113.10
    user: deploy
    groups: [web, eu]
  web2:
    host: web2.example.com
    user: deploy
    port: 2222
    groups: [web]
    platform: linux/arm64
    allow_unmanaged_firewall: true
    identity: {file: /home/deploy/.ssh/id_ed25519}
  db1:
    host: "2001:db8::20"
    user: root
    jump: deploy@bastion.example.com
    groups: [data, eu]
    identity: {secret: deploy_key, certificate_secret: deploy_certificate}
  db2:
    host: 10.0.0.20
    jump: ["ops@[2001:db8::1]:2200", "inner.example.com:2022", "last.example.com"]
    allow_unmanaged_firewall: false
  tools: 198.51.100.7
services:
  web: {servers: [web]}
  api: {servers: [eu, web1, web]}
  worker: {servers: [tools, web2]}
  db: {servers: [db1]}
  demo: {enabled: false, servers: [data]}
`

// dump writes an inventory for a golden file: every server with every
// key, the groups and the services.
func dump(inv *Inventory) string {
	var b strings.Builder
	none := func(text string) string {
		if text == "" {
			return "(none)"
		}
		return text
	}
	fmt.Fprintf(&b, "environment: %s\n", inv.Environment)
	for _, server := range inv.Servers {
		port := ""
		if server.Port != 0 {
			port = strconv.Itoa(server.Port)
		}
		var jump []string
		for _, hop := range server.Jump {
			jump = append(jump, fmt.Sprintf("user=%s host=%s port=%d", none(hop.User), hop.Host, hop.Port))
		}
		fmt.Fprintf(&b, "\nserver %s\n", server.Name)
		fmt.Fprintf(&b, "  host:     %s\n", server.Host)
		fmt.Fprintf(&b, "  user:     %s\n", none(server.User))
		fmt.Fprintf(&b, "  port:     %s\n", none(port))
		fmt.Fprintf(&b, "  jump:     %s\n", none(strings.Join(jump, "; ")))
		fmt.Fprintf(&b, "  groups:   %s\n", none(strings.Join(server.Groups, ", ")))
		fmt.Fprintf(&b, "  identity: file=%s secret=%s certificate_secret=%s\n",
			none(server.Identity.File), none(server.Identity.Secret), none(server.Identity.CertificateSecret))
		fmt.Fprintf(&b, "  platform: %s\n", server.Platform)
		fmt.Fprintf(&b, "  allow_unmanaged_firewall: %t\n", server.AllowUnmanagedFirewall)
	}
	b.WriteString("\n")
	for _, group := range inv.Groups {
		fmt.Fprintf(&b, "group %s: %s\n", group.Name, strings.Join(group.Servers, ", "))
	}
	b.WriteString("\n")
	for _, service := range inv.Services {
		fmt.Fprintf(&b, "service %s enabled=%t stateful=%t: %s\n", service.Name, service.Enabled, service.Stateful, none(strings.Join(service.Servers, ", ")))
	}
	return b.String()
}

// Spec: HST-001, HST-002, HST-003, HST-020, SVC-009
func TestNew_Golden(t *testing.T) {
	tests := []struct {
		name        string
		text        string
		environment string
	}{
		// HST-001-1: four entries, one of them in the short form.
		{name: "example", text: example},
		{name: "full", text: full},
		{name: "single", text: single},
		{
			// The inventory is the one after the overrides of the
			// environment (HST-001, CFG-026).
			name: "environment",
			text: `version: 1
project: myapp
servers:
  web1: {host: 203.0.113.10, user: deploy, groups: [web]}
services:
  web: {servers: [web]}
  demo: {servers: [web1]}
environments:
  staging:
    servers:
      web1: {host: staging.example.com, groups: [web, staging]}
      web2: {host: 203.0.113.99, port: 2200, groups: [web]}
    services:
      demo: {enabled: false}
`,
			environment: "staging",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			golden(t, "inventory/"+tt.name+".golden", []byte(dump(load(t, tt.text, tt.environment))))
		})
	}
}

// Spec: HST-001
func TestNew_ServersInTheOrderOfTheEntries(t *testing.T) {
	inv := load(t, example, "")
	// HST-001-1: the inventory holds the four servers of the key servers.
	if got, want := names(inv.Servers), []string{"web1", "web2", "db1", "tools"}; !reflect.DeepEqual(got, want) {
		t.Errorf("servers: got %v, want %v", got, want)
	}
	// HST-001-4: the short form holds the host, and no other key is set.
	tools, found := inv.Server("tools")
	want := Server{Name: "tools", Host: "198.51.100.7", Platform: "linux/amd64"}
	if !found || !reflect.DeepEqual(tools, want) {
		t.Errorf("Server(tools): got %+v, %t, want %+v", tools, found, want)
	}
	if !tools.Identity.IsZero() {
		t.Errorf("identity of tools: got %+v, want none", tools.Identity)
	}
	if _, found := inv.Server("web"); found {
		t.Errorf("Server(web): got a server, want none for the name of a group")
	}
}

// Spec: HST-003
func TestNew_Groups(t *testing.T) {
	inv := load(t, example, "")
	// HST-003-1: the group web has the members web1 and web2.
	web, found := inv.Group("web")
	if want := (Group{Name: "web", Servers: []string{"web1", "web2"}}); !found || !reflect.DeepEqual(web, want) {
		t.Errorf("Group(web): got %+v, %t, want %+v", web, found, want)
	}
	if got, want := inv.Groups, []Group{{Name: "web", Servers: []string{"web1", "web2"}}, {Name: "data", Servers: []string{"db1"}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("groups: got %+v, want %+v", got, want)
	}
	if _, found := inv.Group("web1"); found {
		t.Errorf("Group(web1): got a group, want none for the name of a server")
	}

	// The groups stand in the order in which the inventory first names
	// them, and the servers of each in the order of the inventory.
	inv = load(t, regions, "")
	want := []Group{
		{Name: "web", Servers: []string{"web1", "web2"}},
		{Name: "eu", Servers: []string{"web1", "db1"}},
		{Name: "ap", Servers: []string{"web2"}},
		{Name: "data", Servers: []string{"db1"}},
	}
	if !reflect.DeepEqual(inv.Groups, want) {
		t.Errorf("groups: got %+v, want %+v", inv.Groups, want)
	}
}

// Spec: HST-002, HST-020
func TestNew_KeysOfAServerEntry(t *testing.T) {
	inv := load(t, full, "")
	// named returns the identity that names two declared secrets.
	named := func(key, certificate string) Identity {
		return Identity{Secret: key, CertificateSecret: certificate}
	}
	tests := []struct {
		name string
		want Server
	}{
		{name: "web1", want: Server{Name: "web1", Host: "203.0.113.10", User: "deploy", Groups: []string{"web", "eu"}, Platform: "linux/amd64"}},
		{name: "web2", want: Server{
			Name: "web2", Host: "web2.example.com", User: "deploy", Port: 2222, Groups: []string{"web"},
			Identity: Identity{File: "/home/deploy/.ssh/id_ed25519"}, Platform: "linux/arm64", AllowUnmanagedFirewall: true,
		}},
		{name: "db1", want: Server{
			Name: "db1", Host: "2001:db8::20", User: "root", Jump: []Hop{{User: "deploy", Host: "bastion.example.com"}}, Groups: []string{"data", "eu"},
			Identity: named("deploy_key", "deploy_certificate"), Platform: "linux/amd64",
		}},
		{name: "db2", want: Server{
			Name: "db2", Host: "10.0.0.20",
			Jump:     []Hop{{User: "ops", Host: "2001:db8::1", Port: 2200}, {Host: "inner.example.com", Port: 2022}, {Host: "last.example.com"}},
			Platform: "linux/amd64",
		}},
		{name: "tools", want: Server{Name: "tools", Host: "198.51.100.7", Platform: "linux/amd64"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := inv.Server(tt.name)
			if !found || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Server(%s): got %+v, %t, want %+v", tt.name, got, found, tt.want)
			}
			if got, want := got.Identity.IsZero(), tt.want.Identity == (Identity{}); got != want {
				t.Errorf("Identity.IsZero of %s: got %t, want %t", tt.name, got, want)
			}
		})
	}
}

// Spec: IMG-018
func TestNew_PlatformOfAServer(t *testing.T) {
	const servers = "version: 1\nproject: myapp\nservers:\n  a: {host: 192.0.2.1, platform: linux/arm64}\n  b: 192.0.2.2\nservices:\n  web: {servers: [a]}\n"
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "key_of_the_entry_and_the_default", text: servers, want: []string{"linux/arm64", "linux/amd64"}},
		{name: "single_entry_of_build_platforms", text: servers + "build: {platforms: [linux/arm64]}\n", want: []string{"linux/arm64", "linux/arm64"}},
		{name: "build_without_platforms", text: servers + "build: {context: .}\n", want: []string{"linux/arm64", "linux/amd64"}},
		{
			name: "several_build_platforms",
			text: strings.Replace(servers, "b: 192.0.2.2", "b: {host: 192.0.2.2, platform: linux/amd64}", 1) + "build: {platforms: [linux/amd64, linux/arm64]}\n",
			want: []string{"linux/arm64", "linux/amd64"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, server := range load(t, tt.text, "").Servers {
				got = append(got, server.Platform)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("platforms: got %v, want %v", got, tt.want)
			}
		})
	}
}

// Spec: SVC-009, SVC-010, CFG-028
func TestNew_PlacementOfServices(t *testing.T) {
	inv := load(t, full, "")
	want := []Service{
		{Name: "web", Enabled: true, Servers: []string{"web1", "web2"}},
		// A server that is named more than once counts once, and the
		// servers stand in the order of the inventory.
		{Name: "api", Enabled: true, Servers: []string{"web1", "web2", "db1"}},
		{Name: "worker", Enabled: true, Servers: []string{"web2", "tools"}},
		{Name: "db", Enabled: true, Servers: []string{"db1"}},
		{Name: "demo", Enabled: false, Servers: []string{"db1"}},
	}
	if !reflect.DeepEqual(inv.Services, want) {
		t.Errorf("services: got %+v, want %+v", inv.Services, want)
	}
	if got, found := inv.Service("demo"); !found || got.Enabled {
		t.Errorf("Service(demo): got %+v, %t, want the disabled service", got, found)
	}
	if _, found := inv.Service("nosuch"); found {
		t.Errorf("Service(nosuch): got a service, want none")
	}

	// A service without the key servers runs on the one server of the
	// inventory.
	inv = load(t, single, "")
	if want := []Service{{Name: "web", Enabled: true, Servers: []string{"web1"}}}; !reflect.DeepEqual(inv.Services, want) {
		t.Errorf("services of an inventory with one server: got %+v, want %+v", inv.Services, want)
	}

	// A stateful service is marked.
	inv = load(t, strings.Replace(example, "db: {servers: [db1]}", "db: {stateful: true, image: \"postgres:17\", servers: [db1]}", 1), "")
	if got, found := inv.Service("db"); !found || !got.Stateful || !reflect.DeepEqual(got.Servers, []string{"db1"}) {
		t.Errorf("Service(db): got %+v, %t, want a stateful service on db1", got, found)
	}
}

// Spec: HST-001
func TestNew_ConfigurationThatIsNotValid(t *testing.T) {
	changed := func(change func(e *config.Effective)) *config.Effective {
		effective := resolve(t, example, "")
		change(effective)
		return effective
	}
	scalar := func(text string) *config.Node {
		return &config.Node{Kind: config.KindScalar, Text: text, Style: config.StylePlain}
	}
	withServer := func(entries ...config.Entry) *config.Effective {
		return &config.Effective{
			Environment: config.DefaultEnvironment,
			Document: &config.Node{Kind: config.KindMap, Entries: []config.Entry{{Key: "servers", Value: &config.Node{
				Kind:    config.KindMap,
				Entries: []config.Entry{{Key: "a", Value: &config.Node{Kind: config.KindMap, Entries: entries}}},
			}}}},
			Placement: config.Placement{Servers: []string{"a"}},
		}
	}
	list := &config.Node{Kind: config.KindList, Items: []*config.Node{scalar("x")}}
	tests := []struct {
		name      string
		effective *config.Effective
	}{
		{name: "no_configuration"},
		{name: "no_document", effective: &config.Effective{}},
		{name: "placement_with_another_number_of_servers", effective: changed(func(e *config.Effective) { e.Placement.Servers = e.Placement.Servers[:2] })},
		{name: "placement_with_another_server", effective: changed(func(e *config.Effective) { e.Placement.Servers[1] = "other" })},
		{name: "group_with_a_place_outside_the_inventory", effective: changed(func(e *config.Effective) { e.Placement.Groups[0].Servers = []int{9} })},
		{name: "service_with_a_place_outside_the_inventory", effective: changed(func(e *config.Effective) { e.Placement.Services[0].Servers = []int{-1} })},
		{name: "entry_without_a_host", effective: withServer(config.Entry{Key: "user", Value: scalar("deploy")})},
		{name: "host_that_is_no_string", effective: withServer(config.Entry{Key: "host", Value: list})},
		{name: "port_that_is_no_port", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "port", Value: scalar("70000")})},
		{name: "boolean_that_is_none", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "allow_unmanaged_firewall", Value: scalar("yes")})},
		{name: "jump_that_is_a_map", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "jump", Value: &config.Node{Kind: config.KindMap}})},
		{name: "jump_of_another_form", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "jump", Value: scalar("@h")})},
		{name: "groups_that_are_no_list", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "groups", Value: scalar("web")})},
		{name: "identity_that_is_no_map", effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "identity", Value: scalar("key")})},
		{
			name: "identity_with_a_part_that_is_no_string",
			effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "identity", Value: &config.Node{
				Kind: config.KindMap, Entries: []config.Entry{{Key: "file", Value: list}},
			}}),
		},
		{
			name: "jump_with_an_item_that_is_no_string",
			effective: withServer(config.Entry{Key: "host", Value: scalar("h")}, config.Entry{Key: "jump", Value: &config.Node{
				Kind: config.KindList, Items: []*config.Node{list},
			}}),
		},
		{
			name: "entry_without_a_value",
			effective: &config.Effective{
				Document: &config.Node{Kind: config.KindMap, Entries: []config.Entry{{Key: "servers", Value: &config.Node{
					Kind: config.KindMap, Entries: []config.Entry{{Key: "a"}},
				}}}},
				Placement: config.Placement{Servers: []string{"a"}},
			},
		},
		{
			name: "server_without_a_platform_and_several_build_platforms",
			effective: func() *config.Effective {
				e := withServer(config.Entry{Key: "host", Value: scalar("h")})
				e.Document.Entries = append(e.Document.Entries, config.Entry{Key: "build", Value: &config.Node{Kind: config.KindMap, Entries: []config.Entry{{
					Key: "platforms", Value: &config.Node{Kind: config.KindList, Items: []*config.Node{scalar("linux/amd64"), scalar("linux/arm64")}},
				}}}})
				return e
			}(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv, err := New(tt.effective)
			if inv != nil || !errors.Is(err, ErrNotValid) {
				t.Errorf("New: got %v, %v, want no inventory and an error that wraps ErrNotValid", inv, err)
			}
		})
	}
}

func TestParseHop(t *testing.T) {
	tests := []struct {
		text string
		want Hop
		ok   bool
	}{
		{text: "bastion.example.com", want: Hop{Host: "bastion.example.com"}, ok: true},
		{text: "ops@bastion.example.com", want: Hop{User: "ops", Host: "bastion.example.com"}, ok: true},
		{text: "ops@bastion.example.com:2222", want: Hop{User: "ops", Host: "bastion.example.com", Port: 2222}, ok: true},
		{text: "192.0.2.1:22", want: Hop{Host: "192.0.2.1", Port: 22}, ok: true},
		{text: "[2001:db8::1]", want: Hop{Host: "2001:db8::1"}, ok: true},
		{text: "ops@[2001:db8::1]:2200", want: Hop{User: "ops", Host: "2001:db8::1", Port: 2200}, ok: true},
		{text: ""},
		{text: "@host"},
		{text: "ops@"},
		{text: "host:"},
		{text: "host:0"},
		{text: "host:65536"},
		{text: "host:ssh"},
		{text: "[2001:db8::1"},
		{text: "[2001:db8::1]2200"},
		{text: "[]:22"},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			got, ok := parseHop(tt.text)
			if got != tt.want || ok != tt.ok {
				t.Errorf("parseHop(%q): got %+v, %t, want %+v, %t", tt.text, got, ok, tt.want, tt.ok)
			}
		})
	}
}

// Spec: HST-015
func TestServer_Route(t *testing.T) {
	for want, jump := range map[string][]Hop{
		"":                nil,
		"one.example.com": {{Host: "one.example.com"}},
		"ops@one.example.com:2200, then [2001:db8::1]:22, then ops@two.example.com": {{User: "ops", Host: "one.example.com", Port: 2200}, {Host: "2001:db8::1", Port: 22}, {User: "ops", Host: "two.example.com"}},
	} {
		if got := (Server{Name: "web1", Host: "192.0.2.1", Jump: jump}).Route(); got != want {
			t.Errorf("route: got %q, want %q", got, want)
		}
	}
}
