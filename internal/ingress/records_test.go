package ingress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/state"
)

// A pointer file holds the upstream alias of one container and a line
// feed, and nothing else: a file without the final line feed was cut
// short and counts as damaged.
//
// Spec: ING-014, ING-019, NET-012
func TestParsePointer(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
		ok      bool
	}{
		{"an upstream alias", "web-20261229-143015-3f9a1c2b-k7q2\n", "web-20261229-143015-3f9a1c2b-k7q2", true},
		{"an alias of a stateful service", "db-a1b2\n", "db-a1b2", true},
		{"without the final line feed", "web-20261229-143015-3f9a1c2b-k7q2", "", false},
		{"empty", "", "", false},
		{"only a line feed", "\n", "", false},
		{"two lines", "web-a\nweb-b\n", "", false},
		{"a container name with upper case", "Web-a\n", "", false},
		{"an address", "10.0.0.7\n", "", false},
		{"a path", "../web\n", "", false},
		{"white space", " web-a\n", "", false},
		{"more than 63 characters", strings.Repeat("a", 64) + "\n", "", false},
		{"63 characters", strings.Repeat("a", 63) + "\n", strings.Repeat("a", 63), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParsePointer([]byte(tt.content))
			if got != tt.want || ok != tt.ok {
				t.Errorf("ParsePointer(%q): got %q, %t, want %q, %t", tt.content, got, ok, tt.want, tt.ok)
			}
			if tt.ok && string(Pointer(got)) != tt.content {
				t.Errorf("Pointer(%q): got %q, want %q", got, Pointer(got), tt.content)
			}
		})
	}
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	if got, want := PointerFile(namespace, "web"), "ingress/upstreams/shop-production/web"; got != want {
		t.Errorf("PointerFile: got %q, want %q", got, want)
	}
}

// The records of a generation are read back as they were written, and a
// file that is not of its form is unreadable and never read as a default.
//
// Spec: ING-014, ING-019
func TestRecords(t *testing.T) {
	previous := state.Generation(41)
	marker := Marker{Format: state.Format, Operation: operation, Kind: KindReload, Generation: 42, Previous: &previous, State: MarkerStarted, Written: time.Date(2026, 12, 29, 14, 30, 15, 0, time.UTC)}
	content, err := marker.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	read, err := DecodeMarker(content)
	if err != nil || read.Generation != 42 || read.Previous == nil || *read.Previous != 41 || read.State != MarkerStarted || !read.Written.Equal(marker.Written) {
		t.Errorf("DecodeMarker: got %+v and the error %v, want the marker that was written", read, err)
	}
	if !strings.HasSuffix(string(content), "}\n") || !strings.Contains(string(content), "\n  \"kind\": \"reload\"") {
		t.Errorf("marker: got %q, want one JSON object, indented by two spaces and ended by a line feed", content)
	}
	for name, text := range map[string]string{
		"no object":          "[]",
		"another format":     `{"format":2,"kind":"reload","generation":1,"state":"done"}`,
		"an unknown kind":    `{"format":1,"kind":"other","generation":1,"state":"done"}`,
		"an unknown state":   `{"format":1,"kind":"reload","generation":1,"state":"maybe"}`,
		"no generation":      `{"format":1,"kind":"reload","state":"done"}`,
		"a previous of zero": `{"format":1,"kind":"reload","generation":2,"previous":0,"state":"done"}`,
	} {
		if _, err := DecodeMarker([]byte(text)); !errors.Is(err, ErrUnreadable) {
			t.Errorf("DecodeMarker of a marker with %s: got %v, want an error that wraps ErrUnreadable", name, err)
		}
	}

	wanted := settings()
	wanted.Operation = operation
	content, err = wanted.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	got, err := DecodeSettings("gen/1/settings.json", content)
	if err != nil || got.Image != firstImage || got.ImageSetting != nil || got.ImageLine != 1 || got.Stop() != 30*time.Second || len(got.Ports()) != 6 {
		t.Errorf("DecodeSettings: got %+v and the error %v, want the settings that were written", got, err)
	}
	if strings.Contains(string(content), "secret") || !strings.Contains(string(content), `"image_setting": null`) {
		t.Errorf("settings: got %q, want the recorded digest, no fixed image and no secret value", content)
	}
	for name, text := range map[string]string{
		"an image by a tag alone": `{"format":1,"image":"ghcr.io/brmnl/starshift-ingress:line-1","http_port":80,"https_port":443,"stop_timeout":"30s"}`,
		"no stop timeout":         `{"format":1,"image":"` + firstImage + `","http_port":80,"https_port":443}`,
		"a port of zero":          `{"format":1,"image":"` + firstImage + `","http_port":0,"https_port":443,"stop_timeout":"30s"}`,
	} {
		if _, err := DecodeSettings("gen/1/settings.json", []byte(text)); !errors.Is(err, ErrUnreadable) {
			t.Errorf("DecodeSettings of settings with %s: got %v, want an error that wraps ErrUnreadable", name, err)
		}
	}
	closed := settings()
	closed.Publish, closed.Addresses = false, nil
	if ports := closed.Ports(); len(ports) != 0 {
		t.Errorf("ports with publish: false: got %v, want none", ports)
	}

	site := shop()
	text := []byte(SiteFile(42, site, 443, true))
	site.SHA256 = digestOf(text)
	record, err := site.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	back, err := DecodeSite("sites/shop-production.json", record, text)
	if err != nil || !sameEntries(back, site) || back.App() != "shop-production" {
		t.Errorf("DecodeSite: got %+v and the error %v, want the site that was written", back, err)
	}
	if hosts := back.Hosts(); len(hosts) != 8 || hosts[0] != "2001:db8::1" {
		t.Errorf("Hosts: got %v, want the 8 host names of the site in ascending order", hosts)
	}
	// A site file that does not belong to its record is recognised.
	if _, err := DecodeSite("sites/shop-production.json", record, append(text, '\n')); !errors.Is(err, ErrUnreadable) {
		t.Errorf("DecodeSite with a changed site file: got %v, want an error that wraps ErrUnreadable", err)
	}
	if !SameEntry(site.Services["web"], back.Services["web"]) || SameEntry(site.Services["web"], site.Services["api"]) {
		t.Errorf("SameEntry: got another answer than the entries give")
	}
}

// The addresses that the ports of the ingress are bound to, and the split
// of a reference that names a digest.
//
// Spec: ING-005, ING-010, NET-027, ING-003
func TestAddressesAndReferences(t *testing.T) {
	for _, tt := range []struct {
		bind string
		ipv6 bool
		want string
	}{
		{"public", true, "0.0.0.0 ::"},
		{"public", false, "0.0.0.0"},
		{"loopback", true, "127.0.0.1 ::1"},
		{"loopback", false, "127.0.0.1"},
		{"192.0.2.10,2001:db8::10", true, "192.0.2.10 2001:db8::10"},
	} {
		if got := strings.Join(Addresses(tt.bind, tt.ipv6), " "); got != tt.want {
			t.Errorf("Addresses(%q, %t): got %q, want %q", tt.bind, tt.ipv6, got, tt.want)
		}
	}
	for _, tt := range []struct{ reference, repository, digest string }{
		{firstImage, repository, firstDigest},
		{repository + ":2.11.9-1.0.0-20270104T0915Z@" + firstDigest, repository + ":2.11.9-1.0.0-20270104T0915Z", firstDigest},
		{repository + ":line-1", repository + ":line-1", ""},
		{repository + "@sha256:abc", repository + "@sha256:abc", ""},
		{"@" + firstDigest, "@" + firstDigest, ""},
	} {
		if repo, digest := SplitReference(tt.reference); repo != tt.repository || digest != tt.digest {
			t.Errorf("SplitReference(%q): got %q and %q, want %q and %q", tt.reference, repo, digest, tt.repository, tt.digest)
		}
	}
	if LineTag(1) != "line-1" || Lines()[0] != Line || Repository != "ghcr.io/brmnl/starshift-ingress" {
		t.Errorf("the line of this build: got the tag %q, the lines %v and the repository %q", LineTag(1), Lines(), Repository)
	}
	for version, below := range map[string]bool{"2.11.9": false, "2.11.10": false, "2.12.0": false, "3.0.0": false, "2.11.8": true, "2.9.1": true, "1.99.99": true, "": true, "devel": true, "2.11.9-beta.1": false} {
		if older(version, MinimumCaddy) != below {
			t.Errorf("older(%q, %q): got %t, want %t", version, MinimumCaddy, !below, below)
		}
	}
}

// settingsOf loads a configuration and returns the settings of the shared
// ingress that it expresses.
func settingsOf(t *testing.T, text string) (Config, []string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte("version: 1\nproject: shop\nservers:\n  web1: {host: 203.0.113.10}\nservices:\n  web: {}\n"+text), 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	loaded, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := loaded.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		t.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	settings, unsupported, err := ConfigOf(effective.Document)
	if err != nil {
		t.Fatalf("ConfigOf: got %v, want no error", err)
	}
	return settings, unsupported
}

// A configuration without the key ingress expresses no settings, and a
// new ingress is created with the defaults. A key that this version does
// not apply is named when the configuration gives it another value than
// its default.
//
// Spec: ING-010, ING-011, ING-012, TLS-028, TLS-030
func TestConfigOf(t *testing.T) {
	none, unsupported := settingsOf(t, "")
	if none != Defaults() || none.Declared || len(unsupported) != 0 {
		t.Errorf("without the key ingress: got %+v and %v, want the defaults and nothing refused", none, unsupported)
	}
	if d := Defaults(); !d.Publish || d.Bind != "public" || d.HTTPPort != 80 || d.HTTPSPort != 443 || !d.HTTP3 || d.StopTimeout != 30*time.Second || d.MemLimit != 0 || d.LogLevel != "info" || d.LogMaxSize != 20<<20 || d.LogMaxFiles != 5 {
		t.Errorf("defaults: got %+v, want those of ING-010 and TLS-030", d)
	}
	set, unsupported := settingsOf(t, "ingress:\n  image: "+firstImage+"\n  bind: [192.0.2.10, 127.0.0.1]\n  http_port: 8080\n  https_port: 8443\n  http3: false\n  stop_timeout: 1m\n  mem_limit: 256MiB\n  log_level: warn\n  log_max_size: 5MiB\n  log_max_files: 3\n  access_log: false\n  timeouts: {read_header: 0s, idle: 30s}\n  max_header_size: 8KiB\n")
	want := Config{
		Declared: true, Image: firstImage, Publish: true, Bind: "192.0.2.10,127.0.0.1", HTTPPort: 8080, HTTPSPort: 8443, StopTimeout: time.Minute, MemLimit: 256 << 20, LogLevel: "warn", LogMaxSize: 5 << 20, LogMaxFiles: 3, AccessLog: false,
		Limits: ClientLimits{ReadBodyIdle: time.Minute, WriteIdle: time.Minute, Idle: 30 * time.Second, MaxHeaderSize: 8 << 10},
	}
	if set != want || len(unsupported) != 0 {
		t.Errorf("with the keys that this version applies: got %+v and %v, want %+v and nothing refused", set, unsupported, want)
	}
	closed, _ := settingsOf(t, "ingress:\n  publish: false\n")
	if closed.Publish || closed.HTTP3 {
		t.Errorf("publish: false: got %+v, want no published port and no HTTP/3", closed)
	}
	_, unsupported = settingsOf(t, "ingress:\n  stream_close_delay: 10s\n  health_host: health.example.com\n  trusted_proxies: [192.0.2.0/24]\n  global_options: |\n    order example first\n")
	joined := strings.Join(unsupported, "\n")
	for _, key := range []string{"ingress.stream_close_delay (ING-034", "ingress.health_host (ING-028", "ingress.trusted_proxies (TLS-018", "ingress.global_options (ING-013"} {
		if !strings.Contains(joined, key) {
			t.Errorf("keys that are not applied: got %q, want %q among them", joined, key)
		}
	}
	if len(unsupported) != 4 {
		t.Errorf("keys that are not applied: got %v, want the four that the configuration sets and no default", unsupported)
	}
}

// The status that wget reports for a response.
//
// Spec: SVC-016, ING-031
func TestStatusOf(t *testing.T) {
	for _, tt := range []struct {
		stderr string
		want   int
	}{
		{"  HTTP/1.1 200 OK\n  Content-Type: text/plain\n  \n", 200},
		{"  HTTP/1.1 404 Not Found\nwget: server returned error: HTTP/1.1 404 Not Found\n", 404},
		{"wget: server returned error: HTTP/1.1 422 Unprocessable Entity\n", 422},
		{"  HTTP/1.1 308 Permanent Redirect\n  Location: https://shop.test/\n  \nwget: bad address 'shop.test'\n", 308},
		{"wget: can't connect to remote host (web-a): Connection refused\n", 0},
		{"wget: download timed out\n", 0},
		{"  HTTP/1.1 999 Odd\n", 0},
		{"", 0},
	} {
		if got := statusOf([]byte(tt.stderr)); got != tt.want {
			t.Errorf("statusOf(%q): got %d, want %d", tt.stderr, got, tt.want)
		}
	}
}

// The parsers of the files of the ingress configuration accept what they
// wrote and never fail on other input.
func FuzzDecode(f *testing.F) {
	previous := state.Generation(1)
	marker, _ := Marker{Format: state.Format, Operation: operation, Kind: KindReload, Generation: 2, Previous: &previous, State: MarkerDone}.Encode()
	settingsText, _ := settings().Encode()
	site := shop()
	text := []byte(SiteFile(2, site, 443, true))
	site.SHA256 = digestOf(text)
	record, _ := site.Encode()
	for _, seed := range [][]byte{marker, settingsText, record, text, []byte("web-r1-k3x9\n"), []byte(MainFile(2, settings())), []byte("{}"), []byte("null"), nil} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if m, err := DecodeMarker(data); err == nil {
			if _, err := m.Encode(); err != nil {
				t.Errorf("a marker that was read is not written: %v", err)
			}
		} else if !errors.Is(err, ErrUnreadable) {
			t.Errorf("DecodeMarker: got %v, want an error that wraps ErrUnreadable", err)
		}
		if s, err := DecodeSettings("settings.json", data); err == nil {
			if _, digest := SplitReference(s.Image); digest == "" || s.Stop() <= 0 {
				t.Errorf("settings that were read name no digest or no stop timeout: %+v", s)
			}
		} else if !errors.Is(err, ErrUnreadable) {
			t.Errorf("DecodeSettings: got %v, want an error that wraps ErrUnreadable", err)
		}
		if s, err := DecodeSite("site.json", data, text); err == nil {
			if _, err := s.Encode(); err != nil {
				t.Errorf("a site record that was read is not written: %v", err)
			}
			_ = SiteFile(1, s, 443, true)
		} else if !errors.Is(err, ErrUnreadable) {
			t.Errorf("DecodeSite: got %v, want an error that wraps ErrUnreadable", err)
		}
		if alias, ok := ParsePointer(data); ok && (!ValidAlias(alias) || string(Pointer(alias)) != string(data)) {
			t.Errorf("ParsePointer(%q): got %q, which is no upstream alias or is not the content", data, alias)
		}
		if n, ok := generationOf(data); ok && n == 0 {
			t.Errorf("generationOf(%q): got the generation 0", data)
		}
		if status := statusOf(data); status != 0 && (status < 100 || status > 599) {
			t.Errorf("statusOf(%q): got %d, want a status from 100 to 599 or none", data, status)
		}
	})
}

// The limits for clients are read from settings.json as they were
// written, a file of an earlier version means the defaults, and limits
// that no version writes make the file unreadable.
//
// Spec: TLS-024, ING-019
func TestSettings_ClientLimits(t *testing.T) {
	set := ClientLimits{ReadBodyIdle: 90 * time.Second, WriteIdle: time.Hour, Idle: 30 * time.Second, MaxHeaderSize: 8 << 10}
	settings := NewSettings(Defaults(), Image{Reference: firstImage}, true)
	settings.Limits = &set
	data, err := settings.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	back, err := DecodeSettings("settings.json", data)
	if err != nil || back.ClientLimits() != set {
		t.Errorf("limits that were read back: got %+v and %v, want %+v", back.ClientLimits(), err, set)
	}
	if got := (Settings{}).ClientLimits(); got != DefaultLimits() {
		t.Errorf("limits of an earlier version: got %+v, want the defaults", got)
	}
	for old, damaged := range map[string]string{`"1m30s"`: `"soon"`, `"1h0m0s"`: `"-1s"`, `8192`: `0`} {
		if _, err := DecodeSettings("settings.json", []byte(strings.Replace(string(data), old, damaged, 1))); !errors.Is(err, ErrUnreadable) {
			t.Errorf("settings with %s: got %v, want an error that wraps ErrUnreadable", damaged, err)
		}
	}
}
