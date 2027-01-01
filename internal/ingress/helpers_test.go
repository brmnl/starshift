package ingress

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/ingress/caddymodel"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The server, the images and the project of the tests.
const (
	serverName  = "web1"
	repository  = "registry.example.com/starshift-ingress"
	firstDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	nextDigest  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	firstImage  = repository + "@" + firstDigest
	nextImage   = repository + "@" + nextDigest
	operation   = "0123456789abcdef0123456789abcdef"
)

// requireTools skips a test on a machine without the programs that the
// fixed scripts start.
func requireTools(tb testing.TB) {
	tb.Helper()
	for _, tool := range []string{"bash", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			tb.Skipf("%s is not installed: %v", tool, err)
		}
	}
}

// held is the lock of an operation of a test: a hold on the model server.
type held struct{ hold *model.Hold }

func (h held) Check(context.Context) error {
	if !h.hold.Held() {
		return errors.New("the lock of the test is not held any more")
	}
	return nil
}

// world is one model server that was set up, with the program of the
// ingress image, whose image the registry of the model holds under the
// tag of the line.
type world struct {
	tb        testing.TB
	clock     *model.Clock
	server    *model.Server
	caddy     *caddymodel.Caddy
	namespace state.Namespace
	shared    *Server
}

// newWorld returns a server without an ingress. The returned world holds
// the server-wide lock for its operation.
func newWorld(tb testing.TB) *world {
	tb.Helper()
	requireTools(tb)
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		tb.Fatalf("NewNamespace: got %v, want no error", err)
	}
	clock := model.NewClock()
	w := &world{tb: tb, clock: clock, server: model.New(tb, clock, model.Options{}), namespace: namespace}
	w.server.SetUp(tb)
	w.caddy = caddymodel.New(w.server.Files().Root(), clock.Now)
	w.server.Publish(w.caddy.Image(), repository+":"+LineTag(Line), firstImage)
	hold := w.server.Files().Hold(tb, state.ServerLock(), operation)
	lock := state.ServerLock()
	w.shared = &Server{
		Name: serverName, Engine: w.server, Lock: held{hold: hold},
		Directory: script.Directory{
			Runner: w.server.Runner(), Root: w.server.Files().Root(), Operation: operation,
			Locks: []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}},
		},
		Reader: script.Reader{Runner: w.server.Runner(), Root: w.server.Files().Root()},
		Clock:  clock, Operation: operation, Root: w.server.Files().Root(),
	}
	return w
}

// settings returns the settings of a new ingress with the defaults.
func settings() Settings {
	return NewSettings(Defaults(), Image{Reference: firstImage, Line: Line}, true)
}

// installed returns a world whose server has an ingress.
func installed(tb testing.TB) *world {
	tb.Helper()
	w := newWorld(tb)
	if err := w.shared.Create(tb.Context(), settings()); err != nil {
		tb.Fatalf("Create: got %v, want no error", err)
	}
	w.clock.Advance(time.Minute)
	return w
}

// observe returns the state of the ingress, or fails the test.
func (w *world) observe() Observed {
	w.tb.Helper()
	observed, err := w.shared.Observe(w.tb.Context())
	if err != nil {
		w.tb.Fatalf("Observe: got %v, want no error", err)
	}
	return observed
}

// marker returns the marker of the last activation, or fails the test.
func (w *world) marker() Marker {
	w.tb.Helper()
	content, err := w.server.Files().ReadFile(w.tb.Context(), state.ActivationFile)
	if err != nil {
		w.tb.Fatalf("read the marker: got %v, want no error", err)
	}
	marker, err := DecodeMarker(content)
	if err != nil {
		w.tb.Fatalf("decode the marker: got %v, want no error", err)
	}
	return marker
}

// route returns an activation that gives the service web of the project
// one route, with the pointer file of its container.
func (w *world) route(host, alias string) Activation {
	const service = "web"
	return Activation{
		Namespace: w.namespace,
		Change: func(site *Site) {
			if site.Services == nil {
				site.Services = map[string]Entry{}
			}
			site.Services[service] = Entry{Upstream: &Upstream{Port: 8080}, Routes: []Route{{Hosts: []string{host}, Port: 8080, TLS: tlsOff, ConnectTimeout: "3s"}}}
		},
		Pointers: map[string]string{service: alias},
	}
}

// findingOf returns the finding of an error, or fails the test.
func findingOf(t *testing.T, err error, id string) check.Finding {
	t.Helper()
	var finding *FindingError
	if !errors.As(err, &finding) || finding.Finding.ID != id {
		t.Fatalf("error: got %v, want the finding %s", err, id)
	}
	f := finding.Finding
	if f.Server == "" || f.Observed == "" || f.Expected == "" || f.Remediation == "" {
		t.Errorf("finding: got %+v, want the server, the observed value, the expected value and a remedy", f)
	}
	return f
}

// inspect returns the ingress container as the engine reports it.
func (w *world) inspect() engine.Container {
	w.tb.Helper()
	observed := w.observe()
	if observed.Container == nil {
		w.tb.Fatalf("ingress container: got none, want one")
	}
	inspected, err := w.server.ContainerInspect(w.tb.Context(), observed.Container.ID)
	if err != nil {
		w.tb.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	return inspected
}
