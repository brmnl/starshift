package ingress

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// updateFlag is the flag that writes the golden files again.
const updateFlag = "update"

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// golden compares a text with a golden file of testdata. With the flag
// -update it writes the file first.
func golden(t *testing.T, name, got string) {
	t.Helper()
	file := filepath.Join("testdata", name)
	if update := flag.Lookup(updateFlag); update != nil && update.Value.String() == "true" {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(file, []byte(got), 0o600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	want, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatalf("golden file: %v; run the test with -update", err)
	}
	if got != string(want) {
		t.Errorf("%s:\n got %s\nwant %s", name, got, want)
	}
}

// shop is a site with every kind of route that this version writes.
func shop() Site {
	forward := func(port int, hosts ...string) Route {
		return Route{Hosts: hosts, Port: port, TLS: tlsOff, ConnectTimeout: "3s", ResponseHeaderTimeout: "0s"}
	}
	api := forward(9000, "shop.example.com")
	api.Paths, api.StripPrefix = []string{"/api", "/api/v2"}, true
	secure := Route{Hosts: []string{"secure.shop.test"}, Port: 8080, TLS: tlsInternal, RedirectToHTTPS: true, ConnectTimeout: "3s", ResponseHeaderTimeout: "10s"}
	both := Route{Hosts: []string{"both.shop.test"}, Port: 8080, TLS: tlsInternal, ConnectTimeout: "500ms"}
	admin := forward(8081, "admin.shop.test")
	admin.Paths = []string{"/admin"}
	return Site{
		Format: state.Format, Project: "shop", Environment: "production", Network: "shop-production-ingress",
		Services: map[string]Entry{
			"web":     {Upstream: &Upstream{Port: 8080}, Routes: []Route{forward(8080, "shop.example.com", "2001:db8::1"), secure, both}},
			"api":     {Upstream: &Upstream{Port: 9000}, Routes: []Route{api}},
			"admin":   {Upstream: &Upstream{Port: 8081}, Routes: []Route{admin}},
			"pending": {Routes: []Route{forward(7000, "pending.shop.test")}},
			"closed":  {Upstream: &Upstream{Port: 7001}, Maintenance: []byte(`{"message":"x"}`), Routes: []Route{forward(7001, "closed.shop.test")}},
			"stopped": {Upstream: &Upstream{Port: 7002}, Stopped: true, Routes: []Route{forward(7002, "stopped.shop.test")}},
		},
	}
}

// The generated main file names the line of the switch module and the
// place of its directive, imports the site files of its own generation,
// has no admin section and resumes no saved configuration.
//
// Spec: ING-014, ING-015, ING-009, ING-026, ING-029
func TestMainFile(t *testing.T) {
	settings := Settings{Operation: "0123456789abcdef0123456789abcdef", HTTP3: true, LogLevel: "info"}
	got := MainFile(42, settings)
	golden(t, "main.caddy", got)
	for _, want := range []string{
		"# starshift generation 42; operation 0123456789abcdef0123456789abcdef; manual changes are overwritten\n",
		"\tpersist_config off\n", "\torder starshift before reverse_proxy\n", "\tstarshift {\n\t\tline 1\n\t}\n",
		"import /etc/caddy/gen/42/sites/*.caddy\n", "\t\tprotocols h1 h2 h3\n", ":80 {\n\trespond 421\n}\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("main file: got no %q, want it", want)
		}
	}
	if strings.Contains(got, "admin") {
		t.Errorf("main file: got an admin section, want none: the endpoint stays on the loopback address of the container")
	}
	if n, ok := generationOf([]byte(got)); !ok || n != 42 {
		t.Errorf("generationOf: got %d, %t, want 42", n, ok)
	}
	quiet := MainFile(7, Settings{Operation: "op", LogLevel: "warn"})
	golden(t, "main_without_http3.caddy", quiet)
	if !strings.Contains(quiet, "\t\tprotocols h1 h2\n") || !strings.Contains(quiet, "\t\tlevel WARN\n") {
		t.Errorf("main file without HTTP/3 and with the level warn: got %s", quiet)
	}
}

// A site file names services and no container: the handler of a route
// names its service to the switch module and takes the upstream alias
// from the placeholder of the module.
//
// Spec: ING-014, ING-022, ING-023, ING-024, ING-049, TLS-013, TLS-014, TLS-025
func TestSiteFile(t *testing.T) {
	got := SiteFile(42, shop(), 443)
	golden(t, "site.caddy", got)
	for _, want := range []string{
		"# starshift generation 42; shop production\n",
		"\t\tstarshift shop-production web\n\t\treverse_proxy {starshift.upstream}:8080 {\n\t\t\tlb_try_duration 5s\n",
		"\t@p0 path /api/v2 /api/v2/*\n\thandle @p0 {\n\t\turi strip_prefix /api/v2\n",
		"http://[2001:db8::1]:80 {\n",
		"https://secure.shop.test:443 {\n\ttls internal\n",
		"http://secure.shop.test:80 {\n\tredir https://secure.shop.test{uri} 308\n}\n",
		"http://pending.shop.test:80 {\n\thandle {\n\t\trespond 503\n\t}\n}\n",
		"http://closed.shop.test:80 {\n\thandle {\n\t\trespond \"Service unavailable.\" 503\n\t}\n}\n",
		"http://admin.shop.test:80 {\n\t@p0 path /admin /admin/*\n\thandle @p0 {\n\t\tstarshift shop-production admin\n",
		"\thandle {\n\t\trespond 404\n\t}\n",
		"\t\t\t\tresponse_header_timeout 10s\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("site file: got no %q, want it", want)
		}
	}
	for _, unwanted := range []string{"health_", "lb_policy", "web-2026"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("site file: got %q, want no health check of Caddy, no load balancing and no container", unwanted)
		}
	}
	// A host name that redirects names the port of the server where it
	// is not 443.
	if other := SiteFile(42, shop(), 8443); !strings.Contains(other, "\tredir https://secure.shop.test:8443{uri} 308\n") {
		t.Errorf("site file with the HTTPS port 8443: got no redirect that names the port")
	}
	// The text is the same for the same site.
	if again := SiteFile(42, shop(), 443); again != got {
		t.Errorf("site file: got another text for the same site")
	}
}
