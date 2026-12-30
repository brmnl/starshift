package config

import (
	"reflect"
	"testing"
)

// Spec: HST-001, HST-003, SVC-009, SVC-010
func TestResolve_Placement(t *testing.T) {
	const several = "version: 1\nproject: myapp\nservers:\n" +
		"  web1: {host: 192.0.2.1, groups: [web, eu]}\n" +
		"  web2: {host: 192.0.2.2, groups: [web]}\n" +
		"  db1: {host: 192.0.2.3, groups: [data, eu]}\n" +
		"  tools: 192.0.2.4\n" +
		"services:\n" +
		"  web: {servers: [web]}\n" +
		"  api: {servers: [tools, eu, web1, web]}\n" +
		"  db: {stateful: true, image: \"postgres:17\", servers: [data]}\n" +
		"  demo: {enabled: false, servers: [web2]}\n" +
		"  gone: {enabled: false, servers: [nosuch]}\n" +
		"  idle: {enabled: false}\n"
	tests := []struct {
		name        string
		text        string
		environment string
		want        Placement
	}{
		{
			name: "one_server",
			text: minimal,
			want: Placement{
				Servers: []string{"web-1"},
				// A service without the key servers runs on the one
				// server of the inventory.
				Services: []PlacedService{{Name: "web", Enabled: true, Servers: []int{0}}},
			},
		},
		{
			name: "servers_groups_and_services",
			text: several,
			want: Placement{
				Servers: []string{"web1", "web2", "db1", "tools"},
				// The groups stand in the order in which the inventory
				// first names them.
				Groups: []PlacedGroup{
					{Name: "web", Servers: []int{0, 1}},
					{Name: "eu", Servers: []int{0, 2}},
					{Name: "data", Servers: []int{2}},
				},
				Services: []PlacedService{
					{Name: "web", Enabled: true, Servers: []int{0, 1}},
					// A server that is named more than once counts once.
					{Name: "api", Enabled: true, Servers: []int{0, 1, 2, 3}},
					{Name: "db", Enabled: true, Stateful: true, Servers: []int{2}},
					// A disabled service is not checked for its placement.
					{Name: "demo", Servers: []int{1}},
					{Name: "gone"},
					{Name: "idle"},
				},
			},
		},
		{
			name: "inventory_of_the_environment",
			text: "version: 1\nproject: myapp\nservers:\n  web1: {host: 192.0.2.1, groups: [web]}\nservices:\n  web: {servers: [web]}\n" +
				"environments:\n  staging:\n    servers:\n      web2: {host: 192.0.2.2, groups: [canary, web]}\n      web1: {groups: [web]}\n",
			environment: "staging",
			want: Placement{
				Servers:  []string{"web1", "web2"},
				Groups:   []PlacedGroup{{Name: "web", Servers: []int{0, 1}}, {Name: "canary", Servers: []int{1}}},
				Services: []PlacedService{{Name: "web", Enabled: true, Servers: []int{0, 1}}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			environment := tt.environment
			if environment == "" {
				environment = DefaultEnvironment
			}
			effective, diags := validateIn(t, tt.text, environment, nil)
			if effective == nil {
				t.Fatalf("Resolve: got the diagnostics %v, want an effective configuration", diags)
			}
			if !reflect.DeepEqual(effective.Placement, tt.want) {
				t.Errorf("placement:\n got %+v\nwant %+v", effective.Placement, tt.want)
			}
		})
	}
}
