package ingress

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// Every limit for clients is written, also a default and also for the
// settings of an earlier version, which hold none. A limit that is turned
// off is a negative duration, because Caddy replaces a zero by its own
// default (F-2951).
//
// Spec: TLS-024
func TestMainFile_ClientLimits(t *testing.T) {
	defaults := DefaultLimits()
	tests := []struct {
		name   string
		limits *ClientLimits
		want   string
	}{
		{"earlier_version", nil, "read_header 1m0s read_body_idle 1m0s write_idle 1m0s idle 5m0s } max_header_size 16384"},
		{"defaults", &defaults, "read_header 1m0s read_body_idle 1m0s write_idle 1m0s idle 5m0s } max_header_size 16384"},
		{"limits_turned_off", &ClientLimits{Idle: 30 * time.Second, MaxHeaderSize: 1 << 20}, "read_header -1s read_body_idle -1s write_idle -1s idle 30s } max_header_size 1048576"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := strings.Join(strings.Fields(MainFile(1, Settings{Limits: tt.limits})), " ")
			if !strings.Contains(got, "timeouts { "+tt.want+" }") {
				t.Errorf("main file: got %s, want the limits %q", got, tt.want)
			}
		})
	}
}

// A site file names services and no container: the handler of a route
// names its service to the switch module and takes the upstream alias
// from the placeholder of the module.
//
// Spec: ING-014, ING-022, ING-023, ING-024, ING-049, TLS-013, TLS-014, TLS-025
func TestSiteFile(t *testing.T) {
	got := SiteFile(42, shop(), 443, false)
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
	if other := SiteFile(42, shop(), 8443, false); !strings.Contains(other, "\tredir https://secure.shop.test:8443{uri} 308\n") {
		t.Errorf("site file with the HTTPS port 8443: got no redirect that names the port")
	}
	// The text is the same for the same site.
	if again := SiteFile(42, shop(), 443, false); again != got {
		t.Errorf("site file: got another text for the same site")
	}
}

// With the access log of the server, every block of a host name whose
// access log is not off writes one JSON object for each request: the
// headers are left out, and the handler of a route appends the project,
// the environment, the service and the headers that the host name
// names. A host name can mask the address fields and remove the query.
// Without the access log of the server no block writes one.
//
// Spec: TLS-028, TLS-029
func TestSiteFile_AccessLog(t *testing.T) {
	site := shop()
	secure := site.Services["web"]
	secure.Routes[0].AccessLog = AccessLog{RequestHeaders: []string{"X-Request-Id"}, ResponseHeaders: []string{"X-Served-By"}, MaskClientAddress: true, RedactQuery: true}
	site.Services["web"] = secure
	admin := site.Services["admin"]
	admin.Routes[0].AccessLog = AccessLog{Off: true}
	site.Services["admin"] = admin
	got := SiteFile(42, site, 443, true)
	golden(t, "site_access_log.caddy", got)
	for _, want := range []string{
		"\tlog {\n\t\toutput stderr\n\t\tformat filter {\n\t\t\twrap json\n\t\t\tfields {\n\t\t\t\trequest>headers delete\n\t\t\t\tresp_headers delete\n",
		"\t\t\t\trequest>remote_ip ip_mask {\n\t\t\t\t\tipv4 24\n\t\t\t\t\tipv6 48\n\t\t\t\t}\n",
		"\t\t\t\trequest>uri regexp \\?.*$ \"\"\n",
		"\t\tlog_append project shop\n\t\tlog_append environment production\n\t\tlog_append service web\n",
		"\t\tlog_append request_header.X-Request-Id {http.request.header.X-Request-Id}\n",
		"\t\tlog_append response_header.X-Served-By {http.reverse_proxy.header.X-Served-By}\n",
		"http://secure.shop.test:80 {\n\tlog {\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("site file: got no %q, want it", want)
		}
	}
	if strings.Contains(got, "http://admin.shop.test:80 {\n\tlog {") {
		t.Errorf("site file: got an access log for admin.shop.test, whose access log is off")
	}
	if quiet := SiteFile(42, site, 443, false); strings.Contains(quiet, "log") {
		t.Errorf("site file without the access log of the server: got %s, want no access log", quiet)
	}
}

// A host name of the TLS mode auto names the ACME issuer, so that the
// certificate authority is Let's Encrypt alone, and redirects over HTTP.
// The main file names the certificate authority of a test only where the
// seam gives one.
//
// Spec: TLS-003, TLS-014
func TestSiteFile_Auto(t *testing.T) {
	site := Site{
		Format: state.Format, Project: "shop", Environment: "production", Network: "shop-production-ingress",
		Services: map[string]Entry{"web": {Upstream: &Upstream{Port: 8080}, Routes: []Route{{Hosts: []string{"shop.example.com"}, Port: 8080, TLS: tlsAuto, RedirectToHTTPS: true, ConnectTimeout: "3s"}}}},
	}
	got := SiteFile(42, site, 443, false)
	for _, want := range []string{
		"https://shop.example.com:443 {\n\ttls {\n\t\tissuer acme\n\t}\n",
		"http://shop.example.com:80 {\n\tredir https://shop.example.com{uri} 308\n}\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("site file: got %s, want %q in it", got, want)
		}
	}
	settings := Settings{Operation: "op", HTTP3: true, LogLevel: "info"}
	if plain := MainFile(1, settings); strings.Contains(plain, "acme_ca") {
		t.Errorf("main file: got %s, want no certificate authority of a test", plain)
	}
	seam := mainFile(1, settings, &ACME{Directory: "https://pebble:14000/dir", Root: "/etc/caddy/acme-root.pem"})
	if !strings.Contains(seam, "\tacme_ca https://pebble:14000/dir\n\tacme_ca_root /etc/caddy/acme-root.pem\n") {
		t.Errorf("main file with the seam: got %s, want the directory and the root of the test", seam)
	}
}
