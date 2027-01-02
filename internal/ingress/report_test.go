package ingress

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/state"
)

// identifiers returns the identifiers of findings.
func identifiers(findings []check.Finding) []string {
	var ids []string
	for _, f := range findings {
		ids = append(ids, f.ID)
	}
	return ids
}

// reported returns a world with two projects at the ingress, of which one
// has a route of each TLS mode, and the question about that project.
func reported(t *testing.T) (*world, Question) {
	t.Helper()
	w := installed(t)
	other := *w
	namespace, err := state.NewNamespace("desk", "default")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	other.namespace = namespace
	own := w.route("shop.example.com", "web-r1-k3x9")
	own.Change = func(site *Site) {
		route := func(host, mode string) Route {
			return Route{Hosts: []string{host}, Port: 8080, TLS: mode, ConnectTimeout: "3s"}
		}
		site.Services = map[string]Entry{
			"web": {Upstream: &Upstream{Port: 8080}, Routes: []Route{
				route("shop.example.com", "auto"), route("new.example.com", "auto"), route("intranet.example.com", tlsInternal), route("plain.example.com", tlsOff),
			}},
			"api": {Upstream: &Upstream{Port: 8080}, Stopped: true, Routes: []Route{route("api.example.com", tlsOff)}},
		}
	}
	for _, activation := range []Activation{other.route("desk.example.com", "web-r1-d3sk"), own} {
		if _, err := w.shared.Activate(t.Context(), w.observe(), activation); err != nil {
			t.Fatalf("Activate: got %v, want no error", err)
		}
	}
	w.caddy.Certificate = func(host, _ string) bool { return host == "shop.example.com" }
	// A report holds no lock and has no way to change a file: a change
	// would end the test.
	w.shared.Lock, w.shared.Directory = nil, nil
	return w, Question{Config: Defaults(), Namespace: w.namespace, Repository: repository}
}

// The report of a running ingress holds its container, its program, the
// host names of every project, and for the project in question where the
// routes lead and the state of each certificate. A module that is part of
// neither the Caddy distribution nor the switch module is listed.
//
// Cases ING-040-1 and ING-040-4, and TLS-005-3 for the state of a
// certificate that was pending.
//
// Spec: ING-040, ING-002, TLS-005
func TestReport_Running(t *testing.T) {
	w, asked := reported(t)
	w.caddy.Further = []string{"dns.providers.example v0.3.1"}
	report, err := w.shared.Report(t.Context(), asked)
	if err != nil || len(report.Missed) != 0 || len(report.Findings) != 0 {
		t.Fatalf("Report: got the error %v, the unread sources %v and the findings %v, want none", err, report.Missed, report.Findings)
	}
	if report.State != Running || report.Live != 3 || report.Started().IsZero() || len(report.Bindings) != 6 {
		t.Errorf("ingress: got the state %q, the generation %d, the start %s and the bindings %q, want running, 3, a time and six bindings", report.State, report.Live, report.Started(), report.Bindings)
	}
	if report.Program.Caddy != MinimumCaddy || report.Program.Module.Line != Line || !slices.Equal(report.Further, []Component{{"dns.providers.example", "v0.3.1"}}) {
		t.Errorf("program: got %+v and the further modules %v, want Caddy %s, the line %d and the one further module", report.Program, report.Further, MinimumCaddy, Line)
	}
	if _, digest := SplitReference(firstImage); report.Latest != digest {
		t.Errorf("digest of the tag of the line: got %q, want %q", report.Latest, digest)
	}
	var hosts []string
	for _, site := range report.Sites {
		hosts = append(hosts, site.Project+": "+strings.Join(site.Hosts(), " "))
	}
	if want := []string{"desk: desk.example.com", "shop: api.example.com intranet.example.com new.example.com plain.example.com shop.example.com"}; !slices.Equal(hosts, want) {
		t.Errorf("host names: got %q, want %q", hosts, want)
	}
	if len(report.Upstreams) != 1 || report.Upstreams["web"] != (Upstreamed{Alias: "web-r1-k3x9"}) {
		t.Errorf("upstreams: got %v, want the alias of web, without a container of that name, and none of the stopped api", report.Upstreams)
	}
	states := func(report Report) string {
		var found []string
		for _, held := range report.Certificates {
			found = append(found, held.Host+" "+string(held.State))
		}
		return strings.Join(found, ", ")
	}
	if got, want := states(report), "api.example.com none, intranet.example.com internal, new.example.com pending, plain.example.com none, shop.example.com issued"; got != want {
		t.Errorf("certificates: got %q, want %q", got, want)
	}
	w.caddy.Certificate = nil
	if report, err = w.shared.Report(t.Context(), asked); err != nil || !strings.Contains(states(report), "new.example.com issued") {
		t.Errorf("certificates after the issuance: got %q and the error %v, want the state issued", states(report), err)
	}
}

// What is wrong with an ingress is a finding or a state of the report, and
// never changes the server: a container that does not run, an unknown
// outcome of the last change, a pointer file that is damaged, a host name
// that another project has, a newer image of the line, and settings that
// differ from the configuration, which are warnings.
//
// Cases ING-040-2, ING-040-5 and ING-011-1 for "ingress status".
//
// Spec: ING-040, ING-011, ING-048, ING-019
func TestReport_Problems(t *testing.T) {
	tests := []struct {
		name  string
		harm  func(t *testing.T, w *world, asked *Question)
		state State
		want  []string
		words string
	}{
		{"a container that is stopped", func(t *testing.T, w *world, _ *Question) {
			t.Helper()
			if err := w.server.ContainerKill(t.Context(), w.observe().Container.ID, "SIGKILL"); err != nil {
				t.Fatalf("ContainerKill: got %v, want no error", err)
			}
		}, NotRunning, []string{check.IngNotRunning}, "starshift ingress setup"},
		{"a change with an unknown outcome", func(t *testing.T, w *world, _ *Question) {
			t.Helper()
			w.server.Files().WriteFile(t, state.ActivationFile, []byte("{"))
		}, Interrupted, nil, ""},
		{"a damaged pointer file", func(t *testing.T, w *world, _ *Question) {
			t.Helper()
			w.server.Files().WriteFile(t, PointerFile(w.namespace, "web"), []byte("two words\n"))
		}, Running, []string{check.IngPointerUnreadable}, "starshift recover"},
		{"a host name of another project", func(_ *testing.T, _ *world, asked *Question) {
			asked.Hosts = []string{"desk.example.com"}
		}, Running, []string{check.IngHostConflict}, "desk.example.com"},
		{"other settings", func(_ *testing.T, _ *world, asked *Question) {
			asked.Config.Declared, asked.Config.Image, asked.Config.StopTimeout = true, nextImage, time.Minute
		}, Running, []string{check.IngImageDiffers, check.IngSettingsDiffer}, "ingress.stop_timeout is 30s"},
		{"a newer image of the line", func(_ *testing.T, w *world, _ *Question) {
			w.server.Publish(w.caddy.Image(), repository+":"+LineTag(Line), nextImage)
		}, Running, []string{check.IngImageUpdateAvailable}, "starshift ingress upgrade"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, asked := reported(t)
			tt.harm(t, w, &asked)
			report, err := w.shared.Report(t.Context(), asked)
			if err != nil || report.State != tt.state || !slices.Equal(identifiers(report.Findings), tt.want) {
				t.Fatalf("Report: got the state %q, the findings %v and the error %v, want %q and %q", report.State, report.Findings, err, tt.state, tt.want)
			}
			texts := ""
			for _, f := range report.Findings {
				texts += f.Observed + " " + f.Remediation + "\n"
				if warning := f.ID == check.IngImageDiffers || f.ID == check.IngSettingsDiffer; warning && f.Severity() != check.Warning {
					t.Errorf("finding %s: got the severity %s, want a warning", f.ID, f.Severity())
				}
			}
			if !strings.Contains(texts, tt.words) {
				t.Errorf("findings: got %q, want %q in them", texts, tt.words)
			}
		})
	}
}

// Only a configuration with the key ingress expresses settings, an image
// that follows the line never differs, and the order of the addresses has
// no meaning.
//
// Spec: ING-011
func TestDifferences(t *testing.T) {
	inEffect := settings()
	config := Defaults()
	config.HTTPPort = 8080
	if got := Differences(config, inEffect); got != nil {
		t.Errorf("without the key ingress: got %v, want none", got)
	}
	config.Declared = true
	if got := Differences(config, inEffect); !slices.Equal(got, []Difference{{Key: "http_port", Configured: "8080", InEffect: "80"}}) {
		t.Errorf("another port: got %v, want the one key with both values", got)
	}
	config = Defaults()
	config.Declared, config.Bind, inEffect.Bind = true, "192.0.2.2,192.0.2.1", "192.0.2.1,192.0.2.2"
	if got := Differences(config, inEffect); got != nil {
		t.Errorf("addresses in another order: got %v, want none", got)
	}
	inEffect.ImageSetting = &[]string{firstImage}[0]
	if got := Differences(config, inEffect); len(got) != 1 || got[0].Key != KeyImage || got[0].InEffect != firstImage {
		t.Errorf("an image that is fixed on the server alone: got %v, want the key image", got)
	}
}
