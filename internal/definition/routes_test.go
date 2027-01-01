package definition

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// routedKeys are the keys of a service with two routes and a probe of
// its own.
const routedKeys = `    port: 8080
    drain_timeout: 45s
    health:
      path: /healthz?deep=1
      method: HEAD
      headers: {X-Probe: "1"}
      status: ["200", "204", "300-399"]
      passes: 3
      interval: 2s
      timeout: 4s
    routes:
      - hosts: [Shop.Example.com, www.shop.example.com]
        tls: "off"
      - hosts: [shop.example.com]
        paths: [/api, /api/v2]
        strip_prefix: true
        port: 9000
        tls: "off"
        timeouts: {connect: 500ms, response_header: 10s}
`

// A service with a route gets the ingress network of its project and
// environment beside its default network, with no alias there: the
// upstream alias belongs to one container. Its readiness check is the
// HTTP probe, whose settings enter the definition and its hash. Its
// routes are no part of the definition.
//
// Spec: ING-020, ING-021, ING-022, ING-023, NET-004, NET-012, SVC-015, SVC-016, REL-002, TLS-001, TLS-013, TLS-025
func TestBuild_Routes(t *testing.T) {
	c := one(t, routedKeys)
	want := []Route{
		{Hosts: []string{"shop.example.com", "www.shop.example.com"}, Port: 8080, TLS: TLSOff, ConnectTimeout: Duration(3 * time.Second), AccessLog: AccessLog{RequestHeaders: []string{}, ResponseHeaders: []string{}}},
		{
			Hosts: []string{"shop.example.com"}, Paths: []string{"/api", "/api/v2"}, StripPrefix: true, Port: 9000, TLS: TLSOff,
			ConnectTimeout: Duration(500 * time.Millisecond), ResponseHeaderTimeout: Duration(10 * time.Second),
			AccessLog: AccessLog{RequestHeaders: []string{}, ResponseHeaders: []string{}},
		},
	}
	if !reflect.DeepEqual(c.Routes, want) {
		t.Errorf("routes:\n got %+v\nwant %+v", c.Routes, want)
	}
	if c.Drain != 45*time.Second {
		t.Errorf("drain timeout: got %s, want 45s", c.Drain)
	}
	networks := spec(t, c).Networks
	wantNetworks := []engine.Attachment{
		{Network: "shop-default-default", Aliases: []string{"app"}, GatewayPriority: 100},
		{Network: "shop-default-ingress", Aliases: []string{}},
	}
	if !reflect.DeepEqual(networks, wantNetworks) {
		t.Errorf("networks of a service with a route:\n got %+v\nwant %+v", networks, wantNetworks)
	}
	probe := &Probe{Path: "/healthz?deep=1", Port: 8080, Method: MethodHead, Headers: map[string]string{"X-Probe": "1"}, Status: []string{"200", "204", "300-399"}, Passes: 3}
	if !reflect.DeepEqual(c.Definition.Health.HTTP, probe) {
		t.Errorf("probe of the definition: got %+v, want %+v", c.Definition.Health.HTTP, probe)
	}
	if c.Readiness.Check != CheckHTTP || c.Readiness.Interval != 2*time.Second || c.Readiness.Limit != 4*time.Second || c.Readiness.Command ||
		!reflect.DeepEqual(c.Readiness.Probe, probe) || c.Readiness.Timeout != 30*time.Second {
		t.Errorf("readiness: got %+v, want the HTTP probe every 2s with 4s for each", c.Readiness)
	}
	// The health check of the image is not part of the readiness check,
	// and no health check is written into the container.
	if check := c.HealthCheck; len(check.Command) != 0 || check.Disable {
		t.Errorf("health check of the container: got %+v, want that of the image", check)
	}
	for status, passes := range map[int]bool{200: true, 204: true, 301: true, 399: true, 201: false, 400: false, 503: false} {
		if probe.Accepts(status) != passes {
			t.Errorf("probe answered with %d: got passes %t, want %t", status, !passes, passes)
		}
	}

	// The defaults of the probe of a service with a route.
	plain := one(t, "    port: 3000\n    routes: [{hosts: [shop.example.com], tls: internal}]\n")
	wantProbe := &Probe{Path: "/", Port: 3000, Method: MethodGet, Headers: map[string]string{}, Status: []string{"200-399"}, Passes: 1}
	if !reflect.DeepEqual(plain.Definition.Health.HTTP, wantProbe) || plain.Readiness.Interval != time.Second || plain.Readiness.Limit != 5*time.Second {
		t.Errorf("default probe: got %+v every %s with %s, want %+v every 1s with 5s", plain.Definition.Health.HTTP, plain.Readiness.Interval, plain.Readiness.Limit, wantProbe)
	}
	if route := plain.Routes[0]; route.TLS != TLSInternal || !route.RedirectToHTTPS || route.Port != 3000 {
		t.Errorf("route with the mode internal: got %+v, want a redirect to HTTPS and the port of the service", route)
	}
	if plain.Drain != 30*time.Second {
		t.Errorf("default drain timeout: got %s, want 30s", plain.Drain)
	}
	// A declared command is the health check of the container beside the
	// probe (SVC-015).
	both := one(t, "    port: 3000\n    health: {command: [check]}\n    routes: [{hosts: [shop.example.com], tls: false}]\n")
	if !both.Readiness.Command || both.Readiness.Check != CheckHTTP || strings.Join(both.HealthCheck.Command, " ") != "check" {
		t.Errorf("readiness with a command and a route: got %+v and the health check %+v, want the probe and the command check", both.Readiness, both.HealthCheck)
	}
}

// The hash of a definition covers the ingress network and the settings of
// the probe, and not the routes. The hash of a service without a route is
// the one of scheme 1 as it was: its canonical form holds no member of
// the probe.
//
// Spec: REL-002, REL-021, NET-004
func TestHash_Routes(t *testing.T) {
	route := "    port: 8080\n    routes: [{hosts: [shop.example.com], tls: \"off\"}]\n"
	base := one(t, route)
	if strings.Contains(string(one(t, "    port: 8080\n").Definition.Canonical()), `"http"`) {
		t.Errorf("canonical form of a service without a route: got the member http, want none")
	}
	if !strings.Contains(string(base.Definition.Canonical()), `"http":{"headers":{},"method":"GET","passes":1,"path":"/","port":8080,"status":["200-399"]}`) {
		t.Errorf("canonical form of a service with a route: got %s, want the settings of the probe", base.Definition.Canonical())
	}
	tests := []struct {
		name    string
		keys    string
		changes bool
	}{
		{"another host name", "    port: 8080\n    routes: [{hosts: [other.example.com], tls: \"off\"}]\n", false},
		{"a further route", "    port: 8080\n    routes: [{hosts: [shop.example.com], tls: \"off\"}, {hosts: [shop.example.com], paths: [/api], tls: \"off\"}]\n", false},
		{"another TLS mode", "    port: 8080\n    routes: [{hosts: [shop.example.com], tls: internal}]\n", false},
		{"another path of the probe", "    port: 8080\n    health: {path: /ready}\n    routes: [{hosts: [shop.example.com], tls: \"off\"}]\n", true},
		{"more passes of the probe", "    port: 8080\n    health: {passes: 2}\n    routes: [{hosts: [shop.example.com], tls: \"off\"}]\n", true},
		{"no route left", "    port: 8080\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := one(t, tt.keys).Hash != base.Hash; got != tt.changes {
				t.Errorf("hash changed: got %t, want %t", got, tt.changes)
			}
		})
	}
}

// The route definitions are a part of the manifest of a release, so a
// change of a route gives another release.
//
// Spec: REL-001, REL-021
func TestNewManifest_Routes(t *testing.T) {
	image := Image{Reference: "registry.example.com/shop@sha256:" + strings.Repeat("1", 64)}
	manifest := func(keys string) Manifest {
		loaded := resolve(t, header+"services:\n  app:\n"+keys)
		m, err := NewManifest(ManifestRequest{Effective: loaded.effective, Inventory: loaded.inventory, Version: "1", Images: map[string]Image{"app": image}})
		if err != nil {
			t.Fatalf("NewManifest: got %v, want a manifest", err)
		}
		return m
	}
	one := manifest("    port: 8080\n    routes: [{hosts: [shop.example.com], tls: \"off\"}]\n")
	if want := `"routes":[{"access_log":{"mask_client_address":false,"off":false,"redact_query":false,"request_headers":[],"response_headers":[]},"connect_timeout":"3s","hosts":["shop.example.com"],"paths":[],"port":8080,"redirect_to_https":false,"response_header_timeout":"0s","service":"app","strip_prefix":false,"tls":"off"}]`; !strings.Contains(string(one.Canonical), want) {
		t.Errorf("canonical manifest: got %s, want %s in it", one.Canonical, want)
	}
	if other := manifest("    port: 8080\n    routes: [{hosts: [other.example.com], tls: \"off\"}]\n"); other.Hash == one.Hash {
		t.Errorf("manifest hash with another host name: got the same hash, want another")
	}
}

// The key access_log of a route, as a boolean and as a map, is read into
// the access log of its host names (TLS-028, TLS-029).
//
// Spec: TLS-028, TLS-029
func TestBuild_AccessLog(t *testing.T) {
	route := func(keys string) string {
		return "    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n" + keys
	}
	tests := []struct {
		name string
		keys string
		want AccessLog
	}{
		{"default", route(""), AccessLog{RequestHeaders: []string{}, ResponseHeaders: []string{}}},
		{"off", route("        access_log: false\n"), AccessLog{Off: true, RequestHeaders: []string{}, ResponseHeaders: []string{}}},
		{
			"map", route("        access_log:\n          request_headers: [X-Request-Id]\n          response_headers: [X-Served-By]\n          mask_client_address: true\n          redact_query: true\n"),
			AccessLog{RequestHeaders: []string{"X-Request-Id"}, ResponseHeaders: []string{"X-Served-By"}, MaskClientAddress: true, RedactQuery: true},
		},
		{"map that turns it off", route("        access_log: {enabled: false}\n"), AccessLog{Off: true, RequestHeaders: []string{}, ResponseHeaders: []string{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := one(t, tt.keys)
			if len(c.Routes) != 1 || !reflect.DeepEqual(c.Routes[0].AccessLog, tt.want) {
				t.Errorf("access log: got %+v, want %+v", c.Routes, tt.want)
			}
		})
	}
}

// The keys of a route whose part of the ingress configuration is not
// built are refused by name, and so are a route of a stateful service
// and of a service that is replaced stop-first.
//
// Spec: ING-020, ING-024, ING-027, TLS-001
func TestBuild_RoutesNotBuilt(t *testing.T) {
	route := func(keys string) string {
		return "    port: 8080\n    routes:\n      - hosts: [shop.example.com]\n        tls: \"off\"\n" + keys
	}
	tests := []struct {
		name string
		keys string
		key  string
	}{
		{"snippets", route("        snippets: [filter]\n"), "routes[0].snippets"},
		{"an allow-list", route("        allow_ips: [192.0.2.0/24]\n"), "routes[0].allow_ips"},
		{"buffering", route("        buffering: {request: 1MiB}\n"), "routes[0].buffering"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loaded, err := try(t, header+"ingress:\n  snippets:\n    filter: |\n      header X-Filter 1\nservices:\n  app:\n"+tt.keys)
			if err != nil {
				t.Fatalf("the configuration of the test: got %v, want a valid configuration", err)
			}
			_, err = Build(loaded.request("app", "app-1"))
			var refused *UnsupportedError
			if !errors.As(err, &refused) || refused.Key != tt.key || refused.Requirement == "" {
				t.Errorf("Build: got %v, want an *UnsupportedError for the key %s with its requirement", err, tt.key)
			}
		})
	}
}

// The TLS mode auto is the default of a route, and a route with it is
// redirected to HTTPS unless it says otherwise (TLS-001, TLS-003,
// TLS-014).
//
// Spec: TLS-001, TLS-003, TLS-014
func TestBuild_TLSModeAuto(t *testing.T) {
	tests := []struct {
		name     string
		keys     string
		redirect bool
	}{
		{"default", "    port: 8080\n    routes: [{hosts: [shop.example.com]}]\n", true},
		{"named", "    port: 8080\n    routes: [{hosts: [shop.example.com], tls: auto}]\n", true},
		{"map", "    port: 8080\n    routes: [{hosts: [shop.example.com], tls: {mode: auto}, redirect_to_https: false}]\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := one(t, tt.keys)
			if len(c.Routes) != 1 || c.Routes[0].TLS != TLSAuto || c.Routes[0].RedirectToHTTPS != tt.redirect {
				t.Errorf("routes: got %+v, want the mode auto with the redirect %t", c.Routes, tt.redirect)
			}
		})
	}
}
