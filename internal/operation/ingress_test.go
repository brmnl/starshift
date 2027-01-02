package operation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/ingress/caddymodel"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// routedShop is the configuration of the tests of the ingress: two
// servers, the service web with one route on both, and the service
// worker without a route on the first.
const routedShop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
services:
  web:
    servers: [web1, web2]
    command: [bin/web]
    port: 8080
    routes:
      - hosts: [shop.example.com]
        tls: "off"
  worker:
    servers: [web1]
    command: [bin/worker]
`

// The images of the ingress of the tests.
const (
	edgeRepository = "registry.example.com/starshift-ingress"
	edgeFirst      = edgeRepository + "@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	edgeNext       = edgeRepository + "@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	edgeLine       = edgeRepository + ":line-1"
)

// routedWorld is a world whose registry holds the image of the ingress
// under the tag of the line, with the program of that image on each
// server.
type routedWorld struct {
	*world
	caddies map[string]*caddymodel.Caddy
}

// newRoutedWorld returns the servers of routedShop, none of which has an
// ingress. repository is the repository under which the registry of each
// server holds the image of the ingress.
func newRoutedWorld(tb testing.TB, repository string) *routedWorld {
	tb.Helper()
	return newRoutedWorldOf(tb, routedShop, repository)
}

// newRoutedWorldOf returns what newRoutedWorld returns, for another
// configuration with the same servers.
func newRoutedWorldOf(tb testing.TB, config, repository string) *routedWorld {
	tb.Helper()
	w := &routedWorld{world: newWorld(tb, config), caddies: map[string]*caddymodel.Caddy{}}
	digest := strings.TrimPrefix(edgeFirst, edgeRepository)
	for _, name := range w.names {
		server := w.servers[name]
		caddy := caddymodel.New(server.Files().Root(), server.Clock().Now)
		server.Publish(caddy.Image(), repository+":line-1", repository+digest)
		w.caddies[name] = caddy
	}
	return w
}

// shared sets what the command states about the ingress: the defaults,
// and the repository of the tests.
func shared(r *Request, _ fleet) {
	r.Ingress = Ingress{Config: ingress.Defaults(), Repository: edgeRepository}
}

// edgeOf returns the ingress of a server for a read of a test.
func (w *routedWorld) edgeOf(name string) *ingress.Server {
	server := w.servers[name]
	return &ingress.Server{
		Name: name, Engine: server, Reader: script.Reader{Runner: server.Runner(), Root: server.Files().Root()},
		Clock: server.Clock(), Operation: operationOf(0), Root: server.Files().Root(),
	}
}

// seen returns the state of the ingress of a server.
func (w *routedWorld) seen(name string) ingress.Observed {
	w.tb.Helper()
	observed, err := w.edgeOf(name).Observe(w.tb.Context())
	if err != nil {
		w.tb.Fatalf("observe the ingress of %s: got %v, want no error", name, err)
	}
	return observed
}

// pointerOf returns the upstream alias that the pointer file of web
// holds on a server.
func (w *routedWorld) pointerOf(name string) string {
	w.tb.Helper()
	alias, _, err := w.edgeOf(name).Pointer(w.tb.Context(), w.namespace, web)
	if err != nil {
		w.tb.Fatalf("read the pointer file of %s: got %v, want no error", name, err)
	}
	return alias
}

// texts returns the texts of the notices and the warnings of a run.
func texts(events *recorder) (notices, warnings []string) {
	events.mu.Lock()
	defer events.mu.Unlock()
	for _, e := range events.events {
		switch event := e.(type) {
		case output.Notice:
			notices = append(notices, event.Text)
		case output.Warned:
			warnings = append(warnings, string(event.Code)+" "+event.Server+": "+event.Message)
		}
	}
	return notices, warnings
}

// The first deployment of a service with a route to servers without an
// ingress: the image of the supported line is resolved once, through the
// engine of one server, and the same digest is used on both; each server
// records it, gets its ingress in the prepare phase, and the routes are
// added after the new container passed its probes. The second
// deployment is a traffic switch, and an existing ingress keeps its
// image when the tag of the line has moved: the final report shows the
// notice.
//
// Spec: ING-002, ING-012, ING-030, ING-001, ING-011, NET-002, NET-005, REL-014
func TestDeploy_ServiceWithARoute(t *testing.T) {
	t.Parallel()
	w := newRoutedWorld(t, edgeRepository)
	first := w.attempt(t.Context(), 1, w.one(), plain(), shared)
	result := first.result
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("first deployment: got the class %d and the outcome %s with %s, want 0 and succeeded", result.Class, result.Outcome, codes(result))
	}
	if got, want := first.events.phases(), "lock:done preflight:done prepare:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	notices, warnings := texts(first.events)
	if joined := strings.Join(notices, "\n"); !strings.Contains(joined, "the ingress of web1, web2 is created from the image "+edgeFirst+"; its signature was not verified: cosign was not found on this machine") {
		t.Errorf("notices: got %q, want the image of the ingress with the statement on its signature", joined)
	}
	if others := slices.DeleteFunc(warnings, func(text string) bool { return strings.HasPrefix(text, check.TLSPlainHTTP+" ") }); len(others) != 0 {
		t.Errorf("warnings of the first deployment: got %v, want none besides that of the route without TLS", others)
	}
	// One question to the registry, through the engine of one server.
	asked := map[string]int{}
	for _, name := range w.names {
		for _, request := range w.servers[name].Requests() {
			if request.Op == "ImageResolve" && request.Reference == edgeLine {
				asked[name]++
			}
		}
	}
	if asked[web1] != 1 || asked[web2] != 0 {
		t.Errorf("questions for the tag of the line: got %v, want one through web1 and none through web2", asked)
	}
	aliases := map[string]string{}
	for _, name := range w.names {
		observed := w.seen(name)
		if observed.State != ingress.Running || observed.Settings == nil || observed.Settings.Image != edgeFirst || observed.Settings.ImageSetting != nil || observed.Settings.ImageLine != 1 {
			t.Errorf("ingress of %s: got the state %q and the settings %+v, want running with the recorded digest of the line 1", name, observed.State, observed.Settings)
		}
		// The creation wrote generation 1, and the first route generation 2.
		if observed.Live != 2 {
			t.Errorf("live generation of %s: got %d, want 2", name, observed.Live)
		}
		aliases[name] = w.pointerOf(name)
		if aliases[name] == "" || w.caddies[name].Current("shop-default", web) != aliases[name] {
			t.Errorf("pointer file of %s: got %q, and the switch module forwards to %q, want one upstream alias in both", name, aliases[name], w.caddies[name].Current("shop-default", web))
		}
		if got, want := servicesOf(result, name), map[string]string{web1: "web:done worker:done", web2: "web:done"}[name]; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
	}

	// A newer image is published under the tag of the line.
	for _, name := range w.names {
		w.servers[name].Publish(w.caddies[name].Image(), edgeLine, edgeNext)
	}
	reloads := map[string]int{web1: w.caddies[web1].Reloads(), web2: w.caddies[web2].Reloads()}
	second := w.attempt(t.Context(), 2, w.two(), plain(), shared)
	if second.result.Class != exit.Success {
		t.Fatalf("second deployment: got the class %d with %s, want 0: the notice never changes an exit class", second.result.Class, codes(second.result))
	}
	_, warnings = texts(second.events)
	for _, name := range w.names {
		observed := w.seen(name)
		if observed.Settings == nil || observed.Settings.Image != edgeFirst || observed.Live != 2 {
			t.Errorf("ingress of %s after the second deployment: got the settings %+v and the generation %d, want the recorded image kept and the generation 2", name, observed.Settings, observed.Live)
		}
		if got := w.caddies[name].Reloads(); got != reloads[name] {
			t.Errorf("reloads of %s: got %d, want %d: a traffic switch reloads nothing", name, got, reloads[name])
		}
		if alias := w.pointerOf(name); alias == aliases[name] || w.caddies[name].Current("shop-default", web) != alias {
			t.Errorf("pointer file of %s: got %q after %q, want the upstream alias of the new container, which the module forwards to", name, alias, aliases[name])
		}
		found := false
		for _, warning := range warnings {
			if strings.HasPrefix(warning, check.IngImageUpdateAvailable+" "+name+": ") && strings.Contains(warning, "sha256:bbbb") && strings.Contains(warning, "sha256:aaaa") && strings.Contains(warning, "starshift ingress upgrade") {
				found = true
			}
		}
		if !found {
			t.Errorf("final report: got %v, want the notice %s for %s with both digests and the command that applies it", warnings, check.IngImageUpdateAvailable, name)
		}
	}
}

// The checks of the ingress run in the preflight phase, before anything
// is created: an image without the switch module, an image of another
// line, a registry that does not answer, and an ingress that is
// installed and does not run refuse the deployment with nothing changed.
//
// Spec: ING-002, ING-003, ING-001, ING-012, ING-048, REL-029
func TestDeploy_IngressRefusedInThePreflightPhase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, w *routedWorld)
		code  exit.Code
	}{
		{"an image without the switch module", func(_ *testing.T, w *routedWorld) { w.caddies[web2].Module = false }, exit.IngModuleMissing},
		{"a switch module of another line", func(_ *testing.T, w *routedWorld) { w.caddies[web2].Line = 2 }, exit.IngModuleIncompatible},
		{"a version of Caddy below the minimum", func(_ *testing.T, w *routedWorld) { w.caddies[web1].Version = "2.9.1" }, exit.IngVersionBelowMinimum},
		{"a registry that does not answer", func(_ *testing.T, w *routedWorld) { w.servers[web1].RefuseRegistry("registry.example.com") }, exit.IngImageUnresolved},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t, edgeRepository)
			tt.setup(t, w)
			got := w.attempt(t.Context(), 1, w.one(), plain(), shared)
			if got.result.Class != exit.Refused || !strings.Contains(codes(got.result), string(tt.code)+"/4") {
				t.Errorf("result: got the class %d with %s, want 4 with the code %s", got.result.Class, codes(got.result), tt.code)
			}
			for _, name := range w.names {
				listed, err := w.servers[name].ContainerList(t.Context(), nil)
				if err != nil || len(listed) != 0 {
					t.Errorf("containers of %s: got %d and the error %v, want none: nothing was created", name, len(listed), err)
				}
				if w.seen(name).State != ingress.NotInstalled || w.records(name) != "" {
					t.Errorf("server %s: got the state %q of the ingress and the records %q, want no ingress and no record", name, w.seen(name).State, w.records(name))
				}
			}
		})
	}
	t.Run("an ingress that does not run", func(t *testing.T) {
		t.Parallel()
		w := newRoutedWorld(t, edgeRepository)
		if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
			t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
		}
		id := w.seen(web2).Container.ID
		if err := w.servers[web2].ContainerKill(t.Context(), id, engine.SignalKill); err != nil {
			t.Fatalf("ContainerKill: got %v, want no error", err)
		}
		if err := w.servers[web2].ContainerUpdate(t.Context(), id, engine.RestartNo); err != nil {
			t.Fatalf("ContainerUpdate: got %v, want no error", err)
		}
		pointer := w.pointerOf(web1)
		got := w.attempt(t.Context(), 2, w.two(), plain(), shared)
		if got.result.Class != exit.Refused || !strings.Contains(codes(got.result), string(exit.IngNotRunning)+"/4") {
			t.Errorf("result: got the class %d with %s, want 4 with the code %s", got.result.Class, codes(got.result), exit.IngNotRunning)
		}
		var named bool
		for _, reported := range got.result.Errors {
			for _, next := range reported.Next {
				named = named || strings.Contains(next.Action+next.Command, "starshift ingress setup")
			}
		}
		if !named {
			t.Errorf("errors: got %s, want the command starshift ingress setup named", codes(got.result))
		}
		if w.seen(web2).State != ingress.NotRunning || w.pointerOf(web1) != pointer {
			t.Errorf("servers: got the state %q of the ingress of web2 and the pointer %q of web1, want the ingress untouched and nothing switched", w.seen(web2).State, w.pointerOf(web1))
		}
	})
}

// An image of the ingress with a reserved label that the containers of the
// ingress do not set refuses the deployment before a container is created
// from it on any server. Labels that they replace are a warning, once.
//
// Cases SEC-022-5 and SEC-022-6.
//
// Spec: SEC-022
func TestDeploy_LabelsOfTheIngressImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		label  string
		class  exit.Class
		warned int
	}{
		{"inherited", ingress.LabelProject, exit.Refused, 0},
		{"replaced", ingress.LabelComponent, exit.Success, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t, edgeRepository)
			for _, name := range w.names {
				image := w.caddies[name].Image()
				image.Labels = map[string]string{tt.label: "other"}
				w.servers[name].Publish(image, edgeRepository+":line-1", edgeFirst)
			}
			got := w.attempt(t.Context(), 1, w.one(), plain(), shared)
			if got.result.Class != tt.class {
				t.Fatalf("result: got the class %d with %s, want %d", got.result.Class, codes(got.result), tt.class)
			}
			_, warnings := texts(got.events)
			warned := 0
			for _, text := range warnings {
				if strings.Contains(text, edgeFirst) && strings.Contains(text, tt.label) {
					warned++
				}
			}
			if warned != tt.warned {
				t.Errorf("warnings of the labels: got %d in %q, want %d", warned, warnings, tt.warned)
			}
			for _, name := range w.names {
				listed, err := w.servers[name].ContainerList(t.Context(), nil)
				if err != nil {
					t.Fatalf("ContainerList: got %v, want no error", err)
				}
				if tt.class == exit.Success {
					if c := w.seen(name).Container; c == nil || c.Labels[ingress.LabelComponent] != ingress.ComponentIngress {
						t.Errorf("ingress container of %s: got %+v, want the label of the ingress", name, c)
					}
					continue
				}
				if len(listed) != 0 {
					t.Errorf("containers of %s: got %d, want none", name, len(listed))
				}
			}
			for _, reported := range got.result.Errors {
				if reported.Code != exit.ImageReservedLabels || !strings.Contains(reported.Message, edgeFirst) || !strings.Contains(reported.Message, tt.label) || !strings.Contains(reported.Message, "the containers of the ingress") {
					t.Errorf("error: got %s with %q, want image.reserved_labels with the image and the label", reported.Code, reported.Message)
				}
			}
		})
	}
}

// The signature of an image of the project is verified on the operator
// machine where that is possible, and the output states the result. An
// image whose signature is not confirmed is not used.
//
// Spec: ING-002, DST-043
func TestDeploy_SignatureOfTheIngressImage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(r *Request)
		class  exit.Class
		code   exit.Code
		notice string
	}{
		{"cosign confirms the signature", func(r *Request) {
			r.Ingress.Verify = func(context.Context, string) error { return nil }
		}, exit.Success, "", "its signature was verified"},
		{"cosign is not installed", func(*Request) {}, exit.Success, "", "its signature was not verified: cosign was not found on this machine"},
		{"cosign does not confirm the signature", func(r *Request) {
			r.Ingress.Verify = func(context.Context, string) error { return errors.New("no matching signatures") }
		}, exit.Refused, exit.IngImageSignatureInvalid, ""},
		{"cosign confirms the signature and is named", func(r *Request) {
			r.Ingress.Cosign = "/usr/local/bin/cosign"
			r.Ingress.Verify = func(context.Context, string) error { return nil }
		}, exit.Success, "", "its signature was verified by /usr/local/bin/cosign"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newRoutedWorld(t, ingress.Repository)
			verified := ""
			got := w.attempt(t.Context(), 1, w.one(), plain(), func(r *Request, _ fleet) {
				r.Ingress = Ingress{Config: ingress.Defaults()}
				tt.change(r)
				if verify := r.Ingress.Verify; verify != nil {
					r.Ingress.Verify = func(ctx context.Context, reference string) error {
						verified = reference
						return verify(ctx, reference)
					}
				}
			})
			if got.result.Class != tt.class || (tt.code != "" && !strings.Contains(codes(got.result), string(tt.code))) {
				t.Errorf("result: got the class %d with %s, want %d with the code %q", got.result.Class, codes(got.result), tt.class, tt.code)
			}
			notices, _ := texts(got.events)
			if tt.notice != "" && !strings.Contains(strings.Join(notices, "\n"), tt.notice) {
				t.Errorf("notices: got %q, want %q", notices, tt.notice)
			}
			want := ingress.Repository + "@sha256:" + strings.Repeat("a", 64)
			if tt.class == exit.Refused {
				for _, name := range w.names {
					if w.seen(name).State != ingress.NotInstalled {
						t.Errorf("ingress of %s: got the state %q, want not installed: nothing was created", name, w.seen(name).State)
					}
				}
			} else if w.seen(web1).Settings.Image != want {
				t.Errorf("recorded image: got %q, want %q", w.seen(web1).Settings.Image, want)
			}
			if tt.code == exit.IngImageSignatureInvalid || strings.HasPrefix(tt.notice, "its signature was verified") {
				if verified != want {
					t.Errorf("verified reference: got %q, want the reference with the digest, %q", verified, want)
				}
			}
		})
	}
}

// A host name that another project and environment has on a server is
// found in the preflight phase.
//
// Spec: ING-025, ING-048
func TestDeploy_HostConflict(t *testing.T) {
	t.Parallel()
	w := newRoutedWorld(t, edgeRepository)
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	// The site of the project is recorded as that of another project.
	live := w.seen(web2).Live
	files := w.servers[web2].Files()
	other, err := state.NewNamespace("blog", "default")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	site, _, err := w.edgeOf(web2).Site(t.Context(), live, w.namespace)
	if err != nil {
		t.Fatalf("Site: got %v, want no error", err)
	}
	text, err := files.ReadFile(t.Context(), live.SiteFile(w.namespace))
	if err != nil {
		t.Fatalf("read the site file: got %v, want no error", err)
	}
	site.Project = "blog"
	record, err := site.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	files.WriteFile(t, live.SiteFile(other), text)
	files.WriteFile(t, live.SiteRecordFile(other), record)
	findings, err := w.edgeOf(web2).Conflicts(t.Context(), live, w.namespace, []string{"shop.example.com"})
	if err != nil || len(findings) != 1 || findings[0].ID != check.IngHostConflict || !strings.Contains(findings[0].Observed, "blog default") {
		t.Fatalf("Conflicts: got %+v and the error %v, want the finding %s that names blog default", findings, err, check.IngHostConflict)
	}
	got := w.attempt(t.Context(), 2, w.two(), plain(), shared)
	if got.result.Class != exit.Refused || !strings.Contains(codes(got.result), string(exit.IngHostConflict)+"/4") {
		t.Errorf("result: got the class %d with %s, want 4 with the code %s", got.result.Class, codes(got.result), exit.IngHostConflict)
	}
}

// The deployment of a service with a route, interrupted at every step
// boundary of one server, is completed by the next run: the ingress is
// created or settled, the pointer file is loaded before a container is
// retired, and the servers end as an uninterrupted run leaves them. The
// sample covers, on the second server, the death of the process at the
// writes of the pointer file and of live.caddy in a first deployment, the
// death of the process at every boundary of a traffic switch, and a lost
// and a late answer at the rename of its pointer file; the complete
// matrix covers every kind at every boundary, and the scenarios of
// internal/deploy cover the boundaries of one service more closely.
//
// Spec: ING-018, ING-030, ING-032, ING-033, REL-032, STA-020
func TestScenario_ServiceWithARoute(t *testing.T) {
	t.Parallel()
	build := func(tb testing.TB) *world {
		tb.Helper()
		return newRoutedWorld(tb, edgeRepository).world
	}
	deployment := func(release func(w *world) planner.Release) func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		return func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
			request := w.request(attempt, release(w), reach, events)
			request.take = held.take
			shared(&request, reach)
			return Deploy(ctx, request)
		}
	}
	// The boundaries of the sample: the writes of the pointer file, of
	// live.caddy and of the marker, every process that is started in the
	// ingress container, and the retirement of a container, on the second
	// server.
	switching := func(call fault.Call) bool {
		if call.Server != web2 {
			return false
		}
		switch {
		case strings.HasPrefix(call.Path, ingress.UpstreamsDir+"/"), call.Path == state.LiveFile, call.Path == state.ActivationFile:
			return call.Changes
		}
		return call.Op == "ExecStart" || call.Op == "ContainerRemove"
	}
	// The complete matrix applies every kind at the boundaries of the
	// ingress on the second server: the scenarios of internal/deploy apply
	// it at every boundary of the procedure of the service, and the other
	// boundaries of a run are those of every deployment, which the other
	// scenarios of this package cover.
	t.Run("first deployment", func(t *testing.T) {
		t.Parallel()
		s := scenarioIn(build, deployment((*world).one))
		s.Only = switching
		run(t, s, part{kinds: []fault.Kind{fault.DeathAfter}, only: func(call fault.Call) bool {
			return switching(call) && call.Path != "" && call.Path != state.ActivationFile
		}})
	})
	t.Run("traffic switch", func(t *testing.T) {
		t.Parallel()
		over := func(tb testing.TB) *world {
			tb.Helper()
			w := build(tb)
			events := &recorder{}
			request := w.request(90, w.one(), w.direct(), events)
			shared(&request, fleet{})
			if result := Deploy(tb.Context(), request); result.Class != exit.Success {
				tb.Fatalf("the deployment of the starting state: got the class %d with %s, want 0", result.Class, codes(result))
			}
			return w
		}
		s := scenarioIn(over, deployment((*world).two))
		s.Only = switching
		run(t, s,
			part{kinds: []fault.Kind{fault.DeathAfter}, only: switching},
			part{kinds: []fault.Kind{fault.LostAfter, fault.Late}, only: func(call fault.Call) bool { return switching(call) && call.Path != "" }})
	})
}
