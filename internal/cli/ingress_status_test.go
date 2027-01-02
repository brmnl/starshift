package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	checks "github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
)

// ingressDigest is the digest of the image of the ingress in the tests.
const ingressDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// ingressSightOf returns a reachable server with the report.
func ingressSightOf(name string, placed bool, report ingress.Report) *ingressSight {
	return &ingressSight{
		watched: &watched{contact: &contact{server: inventory.Server{Name: name}, started: true}},
		at:      statusTime(), reachable: true, placed: placed, report: report, findings: report.Findings,
	}
}

// runningIngress returns the report of a running ingress with two projects,
// of which myapp has a service that runs, one that is stopped and one in
// maintenance mode.
func runningIngress() ingress.Report {
	config := ingress.Defaults()
	settings := ingress.NewSettings(config, ingress.Image{Reference: ingress.Repository + "@" + ingressDigest, Line: ingress.Line}, true)
	config.Declared, config.StopTimeout = true, time.Minute
	route := func(host, mode string) []ingress.Route {
		return []ingress.Route{{Hosts: []string{host}, Port: 8080, TLS: mode}}
	}
	own := ingress.Site{Project: "myapp", Environment: "default", Services: map[string]ingress.Entry{
		"web":  {Upstream: &ingress.Upstream{Port: 8080}, Routes: route("shop.example.com", "auto")},
		"api":  {Upstream: &ingress.Upstream{Port: 8080}, Stopped: true, Routes: route("api.example.com", "off")},
		"docs": {Upstream: &ingress.Upstream{Port: 8080}, Maintenance: []byte(`{"since": "2026-12-29T10:00:00Z"}`), Routes: route("docs.example.com", "internal")},
	}}
	return ingress.Report{
		Observed:  ingress.Observed{State: ingress.Running, Live: 4, Settings: &settings, Container: &engine.ContainerSummary{ID: "c1"}},
		Inspected: &engine.Container{StartedAt: statusTime(), RestartCount: 2},
		Bindings:  []string{"0.0.0.0:443->443/tcp", "0.0.0.0:80->80/tcp"},
		Program:   ingress.Program{Caddy: "2.11.9", Module: ingress.Module{Line: 1, Version: "v1.0.0"}},
		Further:   []ingress.Component{{Name: "dns.providers.example", Version: "v0.3.1"}},
		Tag:       "2.11.9-1.0.0-20270104T0915Z",
		Sites: []ingress.Site{
			{Project: "desk", Environment: "default", Services: map[string]ingress.Entry{"web": {Routes: route("desk.example.com", "auto")}}}, own,
		},
		Own:       &own,
		Upstreams: map[string]ingress.Upstreamed{"web": {Alias: "web-r1-k3x9", Container: "myapp-default-web-r1-k3x9"}},
		Certificates: []ingress.CertificateOf{
			{Host: "api.example.com", State: ingress.CertificateNone},
			{Host: "docs.example.com", State: ingress.CertificateInternal},
			{Host: "shop.example.com", State: ingress.CertificatePending, Errors: []string{"no such host"}},
		},
		Differences: ingress.Differences(config, settings),
	}
}

// The exit class follows from what was read: 5 wins over 7, a finding that
// is no blocking one is no problem, and a missing ingress is one only
// where the configuration places a route.
//
// Cases ING-040-2, ING-040-3 and ING-040-5.
//
// Spec: ING-040, CLI-029
func TestIngressStatus_Class(t *testing.T) {
	t.Parallel()
	warned, blocked, missed := runningIngress(), runningIngress(), runningIngress()
	warned.Findings = []checks.Finding{{ID: checks.IngSettingsDiffer, Result: checks.Warn}, {ID: checks.IngImageUpdateAvailable, Result: checks.Pass}}
	blocked.Findings = []checks.Finding{{ID: checks.IngModuleIncompatible, Result: checks.Fail}}
	missed.Missed = []ingress.Missed{{Source: "the routes of the ingress", Err: errors.New("the file is damaged")}}
	in := func(s ingress.State, problem string) ingress.Report {
		return ingress.Report{Observed: ingress.Observed{State: s, Problem: problem}}
	}
	unreachable := ingressSightOf("web2", true, ingress.Report{})
	unreachable.reachable, unreachable.reason = false, "the connection to web2 timed out after 15s"
	unread := ingressSightOf("web2", true, ingress.Report{})
	unread.err = errors.New("the state directory does not answer")
	for _, test := range []struct {
		name   string
		sights []*ingressSight
		class  exit.Class
		code   exit.Code
		words  string
	}{
		{"running", []*ingressSight{ingressSightOf("web1", true, runningIngress())}, exit.Success, "", ""},
		{"warnings", []*ingressSight{ingressSightOf("web1", true, warned)}, exit.Success, "", ""},
		{"blocking_finding", []*ingressSight{ingressSightOf("web1", true, blocked)}, exit.ProblemsFound, exit.IngressProblems, checks.IngModuleIncompatible},
		{"missing_with_a_route", []*ingressSight{ingressSightOf("web1", true, in(ingress.NotInstalled, ""))}, exit.ProblemsFound, exit.IngressProblems, "no ingress is installed"},
		{"missing_without_a_route", []*ingressSight{ingressSightOf("db1", false, in(ingress.NotInstalled, ""))}, exit.Success, "", ""},
		{"not_running", []*ingressSight{ingressSightOf("web1", false, in(ingress.NotRunning, "its container is absent"))}, exit.ProblemsFound, exit.IngressProblems, "its container is absent"},
		{"interrupted", []*ingressSight{ingressSightOf("web1", true, in(ingress.Interrupted, "the outcome was not recorded"))}, exit.ProblemsFound, exit.IngressProblems, "replaces its container first"},
		{"source_that_was_not_read", []*ingressSight{ingressSightOf("web1", true, missed)}, exit.Partial, exit.StatusUnobserved, "the file is damaged"},
		{"unreachable_server", []*ingressSight{ingressSightOf("web1", true, blocked), unreachable}, exit.Partial, exit.StatusUnobserved, "timed out"},
		{"state_that_was_not_read", []*ingressSight{unread}, exit.Partial, exit.StatusUnobserved, "does not answer"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			errs, class := judgeIngresses(t.Context(), test.sights)
			if class != test.class || (len(errs) > 0) != (test.code != "") {
				t.Fatalf("run: got the exit class %d and the errors %v, want %d and the code %q", class, errs, test.class, test.code)
			}
			if len(errs) > 0 && (errs[0].Code != test.code || !strings.Contains(errs[0].Cause, test.words)) {
				t.Errorf("error: got %q with the cause %q, want %q with %q", errs[0].Code, errs[0].Cause, test.code, test.words)
			}
		})
	}
}

// The text and the document show every item of a running ingress, a server
// without one, and one that could not be reached, whose values are
// unknown. The document is valid against its published schema.
//
// Cases ING-040-1, ING-040-3, ING-040-4 and ING-040-7 for the form of the
// result.
//
// Spec: ING-040, CLI-024
func TestIngressStatus_Result(t *testing.T) {
	t.Parallel()
	unreachable := ingressSightOf("web2", true, ingress.Report{})
	unreachable.reachable, unreachable.reason = false, "the connection to web2 timed out after 15s"
	replaced := runningIngress()
	former := ingress.Repository + "@" + strings.Replace(ingressDigest, "a", "b", 64)
	replaced.Settings.ImageReplaced, replaced.Latest = &former, ingressDigest
	sights := []*ingressSight{ingressSightOf("web1", true, replaced), unreachable, ingressSightOf("db1", false, ingress.Report{Observed: ingress.Observed{State: ingress.NotInstalled}})}
	var servers []ingressServer
	for _, s := range sights {
		servers = append(servers, s.entry())
	}
	var shown, written bytes.Buffer
	if err := writeIngressStatus(&printer{w: &shown}, sights, servers); err != nil {
		t.Fatalf("write the text: got %v, want no error", err)
	}
	for _, want := range []string{
		"web1: running, observed at ", "restarted 2 times", "@" + ingressDigest + ", tag 2.11.9-1.0.0-20270104T0915Z",
		"line-1, which names " + ingressDigest + " now", "Replaced image:", "2.11.9, at least ", "line 1, version v1.0.0, supported lines 1",
		"dns.providers.example v0.3.1", "0.0.0.0:443->443/tcp", "Generation:      4", "stop_timeout 30s (configured: 1m)",
		"desk default: desk.example.com", "myapp default: api.example.com, docs.example.com, shop.example.com",
		"  api      api.example.com   -      unavailable  -                          -            off       none",
		"  docs     docs.example.com  -      maintenance  -                          -            internal  internal",
		"  web      shop.example.com  -      active       myapp-default-web-r1-k3x9  web-r1-k3x9  auto      pending",
		"Issuance error of shop.example.com: no such host",
		"web2: unknown, observed at ", "timed out after 15s", "db1: not installed, observed at ",
	} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("text: got\n%s\nwant %q in it", shown.String(), want)
		}
	}
	doc := ingressStatusDocument{
		Document: output.NewDocument(output.Common{Schema: schemaIngressStatus, ToolVersion: "1.4.2", Started: statusTime(), Finished: statusTime(), Class: exit.Partial}),
		Servers:  servers,
	}
	if err := output.WriteDocument(&written, doc); err != nil {
		t.Fatalf("write the document: got %v, want no error", err)
	}
	if problems := schemaValidators(t)[string(schemaIngressStatus)].Validate(written.Bytes()); len(problems) != 0 {
		t.Errorf("document: got %q, want it valid against the schema\n%s", problems, written.String())
	}
}

// A server whose engine does not answer is unreachable, and the option
// that needs a later part is refused before a server is contacted.
//
// Spec: ING-040
func TestIngressStatus_Run(t *testing.T) {
	s := statusSite(t)
	got := s.run(invocation{args: []string{"ingress", "status", "--servers", "web1"}, env: isolated()})
	if got.class != exit.Partial || codeOf(got.err) != string(exit.StatusUnobserved) || !strings.Contains(got.stdout, "web1: unknown, observed at ") {
		t.Errorf("run: got the exit class %d, the code %q and %q, want %d, %q and the state unknown\nstandard error: %s", got.class, codeOf(got.err), got.stdout, exit.Partial, exit.StatusUnobserved, got.stderr)
	}
	s = statusSite(t)
	got = s.run(invocation{args: []string{"ingress", "status", "--internal-ca", "--output", "json"}, env: isolated()})
	if got.class != exit.Usage || codeOf(got.err) != string(exit.UsageConflictingOptions) {
		t.Errorf("run with --internal-ca and --output json: got the exit class %d and the code %q, want %d and %q", got.class, codeOf(got.err), exit.Usage, exit.UsageConflictingOptions)
	}
	s = statusSite(t)
	got = s.run(invocation{args: []string{"ingress", "status", "--internal-ca"}, env: isolated()})
	if got.class != exit.Refused || codeOf(got.err) != string(exit.IngressNotBuilt) || got.stdout != "" || len(s.contacted()) != 0 {
		t.Errorf("run with --internal-ca: got the exit class %d, the code %q and the servers %q, want %d, %q and none", got.class, codeOf(got.err), s.contacted(), exit.Refused, exit.IngressNotBuilt)
	}
}

// ingressStatusDocuments returns runs of ingress status that write its
// document.
func ingressStatusDocuments(t *testing.T) []written {
	t.Helper()
	args := []string{"ingress", "status", "--servers", "web", "--output", "json"}
	return []written{{name: "starshift_" + strings.Join(args, "_"), got: statusSite(t).run(invocation{args: args, env: isolated()})}}
}
