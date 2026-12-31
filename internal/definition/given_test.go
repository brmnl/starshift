package definition

import (
	"strings"
	"testing"
)

// The configuration gives a secret to a service on a server through its
// environment, through its server_environment for that server and
// through its secrets list, and to no other service and on no other
// server.
//
// Spec: SCT-010, SCT-026
func TestGiven(t *testing.T) {
	t.Parallel()
	loaded, err := try(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
  app-2: {host: 203.0.113.11}
  app-3: {host: 203.0.113.12}
secrets:
  token: {environment: SHOP_TOKEN}
  key: {environment: SHOP_KEY}
  file: {environment: SHOP_FILE}
  mapped: {environment: SHOP_MAPPED}
  other: {environment: SHOP_OTHER}
services:
  web:
    image: registry.example.com/web:1
    servers: [app-1, app-2]
    environment:
      MODE: plain
      TOKEN: {secret: token}
    server_environment:
      app-2:
        KEY: {secret: key}
    secrets:
      - file
      - {source: mapped, target: mapped.txt}
  worker:
    image: registry.example.com/worker:1
    servers: [app-1]
    environment:
      OTHER: {secret: other}
  paused:
    image: registry.example.com/paused:1
    servers: [app-1]
    enabled: false
    environment:
      TOKEN: {secret: token}
`)
	if err != nil {
		t.Fatalf("load the configuration: got error %v, want none", err)
	}
	tests := []struct {
		name    string
		service string
		server  string
		want    string
	}{
		{name: "environment_and_secrets_list", service: "web", server: "app-1", want: "file mapped token"},
		{name: "server_environment_of_that_server", service: "web", server: "app-2", want: "file key mapped token"},
		{name: "server_on_which_the_service_is_not_placed", service: "web", server: "app-3", want: ""},
		{name: "another_service", service: "worker", server: "app-1", want: "other"},
		{name: "disabled_service", service: "paused", server: "app-1", want: ""},
		{name: "service_that_is_not_declared", service: "gone", server: "app-1", want: ""},
		{name: "server_that_is_not_declared", service: "web", server: "app-9", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Join(Given(loaded.effective, loaded.inventory, tt.service, tt.server), " "); got != tt.want {
				t.Errorf("Given(%s, %s): got %q, want %q", tt.service, tt.server, got, tt.want)
			}
		})
	}
	if got := Given(nil, loaded.inventory, "web", "app-1"); len(got) != 0 {
		t.Errorf("Given without a configuration: got %v, want none", got)
	}
}
