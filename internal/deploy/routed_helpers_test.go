package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/ingress/caddymodel"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The image of the ingress of the tests, and the values of the service
// with a route.
const (
	ingressImage = "registry.example.com/starshift-ingress@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	routePort    = 8080
	routeHost    = "shop.example.com"
	drainTimeout = 30 * time.Second
	app          = project + "-" + environment
)

// wide is the server-wide lock of a run of a test: a hold on the model
// server, taken and released as a procedure asks.
type wide struct {
	w    *world
	run  int
	hold *model.Hold
	// taken counts how often the lock was taken.
	taken int
}

func (l *wide) TakeServerWide(context.Context) error {
	l.hold = l.w.server.Files().Hold(l.w.tb, state.ServerLock(), operationOf(l.run))
	l.taken++
	return nil
}

func (l *wide) ReleaseServerWide(context.Context) error {
	if l.hold == nil {
		return nil
	}
	hold := l.hold
	l.hold = nil
	return hold.Release()
}

// covered changes the files of the state directory as the guard of an
// operation does: a file of the project and environment under its lock,
// and a file of the ingress configuration under that lock and the
// server-wide lock, which the run must hold.
type covered struct {
	project script.Directory
	wide    *wide
	server  string
}

func (c covered) under(path string) (script.Directory, error) {
	if path != state.IngressDir && !strings.HasPrefix(path, state.IngressDir+"/") {
		return c.project, nil
	}
	if c.wide.hold == nil || !c.wide.hold.Held() {
		return script.Directory{}, &lock.NotCoveredError{Server: c.server, Path: path}
	}
	both := c.project
	serverLock := state.ServerLock()
	both.Locks = append(append([]script.Lock{}, c.project.Locks...), script.Lock{File: serverLock.File, StepFile: serverLock.StepFile, HolderFile: serverLock.HolderFile})
	return both, nil
}

func (c covered) MakeDir(ctx context.Context, path string) error {
	d, err := c.under(path)
	if err != nil {
		return err
	}
	return d.MakeDir(ctx, path)
}

func (c covered) WriteFile(ctx context.Context, path string, content []byte) error {
	d, err := c.under(path)
	if err != nil {
		return err
	}
	return d.WriteFile(ctx, path, content)
}

func (c covered) RemoveFile(ctx context.Context, path string) error {
	d, err := c.under(path)
	if err != nil {
		return err
	}
	return d.RemoveFile(ctx, path)
}

func (c covered) RemoveDirectory(ctx context.Context, path string) error {
	d, err := c.under(path)
	if err != nil {
		return err
	}
	return d.RemoveDirectory(ctx, path)
}

// withIngress gives a server of a test the shared ingress and the
// server-wide lock of its run.
func (w *world) withIngress(s *Server, run int) *Server {
	serverWide := &wide{w: w, run: run}
	directory := covered{project: s.Directory.(script.Directory), wide: serverWide, server: serverName}
	s.Directory, s.Wide = directory, serverWide
	s.Ingress = &ingress.Server{
		Name: serverName, Engine: s.Engine, Lock: s.Lock, Directory: directory, Reader: s.Reader,
		Clock: w.clock, Operation: operationOf(run), Root: w.server.Files().Root(),
	}
	return s
}

// newRoutedWorld returns a world as newWorld does, on whose server the
// ingress is installed: its image, the edge network, its volumes, a
// configuration without routes and the container, and the ingress network
// of the project and environment with the ingress attached to it.
func newRoutedWorld(tb testing.TB) *world {
	tb.Helper()
	w := newWorld(tb)
	w.caddy = caddymodel.New(w.server.Files().Root(), w.clock.Now)
	w.server.AddImage(w.caddy.Image(), ingressImage)
	s := w.direct(0)
	ctx := tb.Context()
	if err := s.Wide.TakeServerWide(ctx); err != nil {
		tb.Fatalf("TakeServerWide: got %v, want no error", err)
	}
	settings := ingress.NewSettings(ingress.Defaults(), ingress.Image{Reference: ingressImage, Line: ingress.Line}, false)
	if err := s.Ingress.Create(ctx, settings); err != nil {
		tb.Fatalf("create the ingress: got %v, want no error", err)
	}
	observed, err := s.Ingress.Observe(ctx)
	if err != nil || observed.State != ingress.Running {
		tb.Fatalf("observe the ingress: got the state %q and the error %v, want %q", observed.State, err, ingress.Running)
	}
	network, err := s.Ingress.EnsureNetwork(ctx, w.namespace, false)
	if err != nil {
		tb.Fatalf("create the ingress network: got %v, want no error", err)
	}
	if err := s.Ingress.Attach(ctx, observed.Container.ID, network); err != nil {
		tb.Fatalf("attach the ingress: got %v, want no error", err)
	}
	if err := s.Wide.ReleaseServerWide(ctx); err != nil {
		tb.Fatalf("ReleaseServerWide: got %v, want no error", err)
	}
	w.unlock()
	return w
}

// unlock releases the lock of the run that built the starting state, so
// that the run of a scenario takes the lock itself.
func (w *world) unlock() {
	w.tb.Helper()
	if w.hold == nil {
		return
	}
	if err := w.hold.Release(); err != nil {
		w.tb.Fatalf("release the lock of the starting state: got %v, want no error", err)
	}
	w.hold = nil
}

// routedDefinition returns the definition of the service with one route
// in a release.
func routedDefinition(release, image, hash string, hosts ...string) Definition {
	if len(hosts) == 0 {
		hosts = []string{routeHost}
	}
	d := definition(release, image, hash)
	network := rendered.IngressNetwork(project, environment)
	d.Networks = []engine.Attachment{{Network: network}}
	d.IngressNetwork = network
	d.Routes = []ingress.Route{{
		Hosts: hosts, Paths: []string{}, Port: routePort, TLS: rendered.TLSOff,
		ConnectTimeout: "3s", ResponseHeaderTimeout: "0s", Snippets: []string{}, Files: []string{},
	}}
	d.Drain = drainTimeout
	d.Readiness = Readiness{
		Check: CheckHTTP, Timeout: readyTimeout, Interval: time.Second, Limit: 5 * time.Second, Host: hosts[0], Ports: []int{routePort},
		Probe: &rendered.Probe{Path: "/", Port: routePort, Method: rendered.MethodGet, Headers: map[string]string{}, Status: []string{"200-399"}, Passes: 1},
	}
	return d
}

// routed returns the wanted state of the service with a route: the new
// release, or the old one.
func (w *world) routed(d Definition) Service {
	return Service{Target: w.target(), Mode: StartFirst, Definition: d}
}

// deployRouted is the procedure Deploy for the new release of the
// service with a route, and deployRoutedOld the one for the old release.
func deployRouted(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Deploy(ctx, w.routed(routedDefinition(newRelease, newImage, newHash)))
}

func deployRoutedOld(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Deploy(ctx, w.routed(routedDefinition(oldRelease, oldImage, oldHash)))
}

// servingRouted is the state before a replacement of the service with a
// route: a run deployed the old release, and the ingress forwards to its
// container.
func servingRouted(w *world) {
	w.tb.Helper()
	out, err := deployRoutedOld(w.tb.Context(), w, w.direct(0))
	if err != nil || out.Result != state.ResultDone {
		w.tb.Fatalf("deploy the old release: got the result %q and the error %v, want %q and no error", out.Result, err, state.ResultDone)
	}
	// The container has served for a while.
	w.clock.Advance(time.Minute)
	w.unlock()
}

// pointer returns the upstream alias that the pointer file of the
// service holds, or an empty text.
func (w *world) pointer() string {
	w.tb.Helper()
	content, err := w.server.Files().ReadFile(w.tb.Context(), ingress.PointerFile(w.namespace, serviceName))
	if err != nil {
		return ""
	}
	alias, _ := ingress.ParsePointer(content)
	return alias
}

// live returns the number of the live generation of the ingress.
func (w *world) live() state.Generation {
	w.tb.Helper()
	observed, err := w.ingress().Observe(w.tb.Context())
	if err != nil {
		w.tb.Fatalf("observe the ingress: got %v, want no error", err)
	}
	return observed.Live
}

// ingress returns the ingress of the server for a read of a test.
func (w *world) ingress() *ingress.Server {
	return &ingress.Server{
		Name: serverName, Engine: w.server, Reader: script.Reader{Runner: w.server.Runner(), Root: w.server.Files().Root()},
		Clock: w.clock, Operation: operationOf(0), Root: w.server.Files().Root(),
	}
}

// entry returns the entry of the service in the site record of the live
// generation.
func (w *world) entry() (ingress.Entry, bool) {
	w.tb.Helper()
	site, found, err := w.ingress().Site(w.tb.Context(), w.live(), w.namespace)
	if err != nil {
		w.tb.Fatalf("read the site record: got %v, want no error", err)
	}
	entry, has := site.Services[serviceName]
	return entry, found && has
}

// aliases returns the upstream aliases of the containers of the service
// that run.
func (w *world) aliases() []string {
	w.tb.Helper()
	var aliases []string
	for _, c := range w.containers() {
		if c.State == engine.StateRunning {
			aliases = append(aliases, aliasOf(w.target(), c.Name))
		}
	}
	return aliases
}

// unknownOf returns the *UnknownError of a procedure, or fails the test.
func unknownOf(t *testing.T, err error) *UnknownError {
	t.Helper()
	var unknown *UnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("error: got %v, want an *UnknownError", err)
	}
	return unknown
}

// successor creates a container of a definition on the server itself and
// starts it, as a run left it that died after its new container became
// ready: the name has a suffix as a procedure forms it.
func (w *world) successor(d Definition, suffix string) *state.Container {
	w.tb.Helper()
	name := containerName(w.target(), d.Release, suffix)
	id, err := w.server.ContainerCreate(w.tb.Context(), d.spec(w.target(), name, operationOf(0)))
	if err != nil {
		w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if err := w.server.ContainerStart(w.tb.Context(), id); err != nil {
		w.tb.Fatalf("ContainerStart: got %v, want no error", err)
	}
	w.clock.Advance(time.Minute)
	return &state.Container{ID: id, Name: name}
}
