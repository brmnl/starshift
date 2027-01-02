package operation

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The flags of the tests of this package: -full runs every scenario with
// every kind of interruption at every boundary, and -update writes the
// golden files again.
const (
	fullFlag   = "full"
	updateFlag = "update"
)

// TestMain adds the flags of this package.
func TestMain(m *testing.M) {
	flag.Bool(fullFlag, false, "run the complete matrix of the fault-injection scenarios")
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// full reports whether the complete matrix was asked for.
func full() bool {
	return flag.Lookup(fullFlag).Value.String() == "true"
}

// The versions, the manifest hashes and the images of the tests, and the
// identifiers of the releases that the time of the tests gives.
const (
	versionOne  = "4f2a91c"
	versionTwo  = "9d0e3b7"
	manifestOne = "sha256:3f9a1c2b00000000000000000000000000000000000000000000000000000001"
	manifestTwo = "sha256:7c4d2e9a00000000000000000000000000000000000000000000000000000002"
	imageOne    = "registry.example.com/shop@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	imageTwo    = "registry.example.com/shop@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	releaseOne  = "20261229-143015-3f9a1c2b"
	releaseTwo  = "20261229-143015-7c4d2e9a"
	operator    = "ana@laptop"
	toolVersion = "1.0.0"
	account     = "deploy"
)

// The servers and the services of the tests.
const (
	web1   = "web1"
	web2   = "web2"
	web3   = "web3"
	web    = "web"
	worker = "worker"
)

// shop is the configuration of the tests: three servers in batches of
// two, the service web, which is replaced with overlap, and the service
// worker, which needs web and is replaced stop-first.
const shop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
  web3: {host: 203.0.113.13, user: deploy}
deploy:
  batch_size: 2
services:
  web:
    servers: [web1, web2, web3]
    command: [bin/web]
  worker:
    servers: [web1, web2, web3]
    command: [bin/worker]
    replacement: stop-first
    needs: [web]
`

// word names a release of the tests by its version: one or two. The time
// in a release identifier depends on the pauses of the runs before it,
// and the manifest hash at its end does not.
func word(release string) string {
	switch {
	case strings.HasSuffix(release, releaseOne[len(releaseOne)-8:]):
		return "one"
	case strings.HasSuffix(release, releaseTwo[len(releaseTwo)-8:]):
		return "two"
	}
	return release
}

// operationOf returns the operation identifier of a run of a test.
func operationOf(run int) string {
	return fmt.Sprintf("%032x", run)
}

// healthy is the process of a container of the images of the tests: it
// writes two lines, passes its health check after two seconds and ends
// one second after SIGTERM. failing is a process that ends by itself
// before its health check passes.
func healthy() model.Process {
	return model.Process{
		Health:      engine.HealthHealthy,
		HealthAfter: 2 * time.Second,
		Signals:     map[string]model.Reaction{engine.SignalTerminate: {After: time.Second}},
		Output:      []string{"starts", "listens"},
	}
}

func failing() model.Process {
	return model.Process{
		Health:      engine.HealthHealthy,
		HealthAfter: 10 * time.Second,
		Exit:        &model.Exit{After: time.Second, Code: 1},
		Output:      []string{"missing DATABASE_URL"},
	}
}

// servedImage is the image of the tests as a server holds it: its process
// is healthy, and its file system holds /run and nothing else, so a
// secret file is delivered into /run/secrets, which is created.
func servedImage() model.Image {
	return model.Image{Process: healthy(), StartPeriod: true, Paths: map[string]engine.PathStat{"/run": {Name: "run", Mode: fs.ModeDir | 0o755}}, Complete: true}
}

// world is the three model servers of the tests with the configuration
// of the project shop. Each server has a clock of its own, so that the
// requests to one server do not depend on the work on another one, and
// the operation has a further one.
type world struct {
	tb        testing.TB
	effective *config.Effective
	inventory *inventory.Inventory
	namespace state.Namespace
	names     []string
	servers   map[string]*model.Server
	clock     *model.Clock
	// busy names the servers whose lock another operation of the test
	// holds.
	busy map[string]bool
	// sockets holds, for each server, the path of the Unix socket that
	// stands for the socket of its engine: the fixed script of the facts
	// looks at it.
	sockets map[string]string
	// unwatched states that placed runs without the monitor of the
	// invariants, because the test gave a server a state that breaks one.
	unwatched bool
}

// engineSocket creates a Unix socket that stands for the socket of the
// engine of a model server, and returns its path. The path of a Unix
// socket is short, so the socket lies in a directory of its own below
// the temporary directory of the system.
func engineSocket(tb testing.TB) string {
	tb.Helper()
	dir, err := os.MkdirTemp("", "engine")
	if err != nil {
		tb.Fatalf("create the directory of the socket: got %v, want no error", err)
	}
	socket := filepath.Join(dir, "docker.sock")
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", socket)
	if err != nil {
		tb.Fatalf("listen on the socket: got %v, want no error", err)
	}
	tb.Cleanup(func() {
		// Closing the listener removes the socket.
		_ = listener.Close()
		if err := os.RemoveAll(dir); err != nil {
			tb.Errorf("remove the directory of the socket: got %v, want no error", err)
		}
	})
	return socket
}

// newWorld returns the servers of the configuration as "server setup"
// leaves them, each with the images of both versions. The images declare
// a health check with a start period. No server holds a network of the
// project: the first deployment creates it.
func newWorld(tb testing.TB, text string) *world {
	tb.Helper()
	return newWorldOf(tb, text, shape{})
}

// shape states how the servers of a world differ from those of newWorld.
type shape struct {
	// options returns the properties of the model of a server. Nil means
	// the default of the model.
	options func(server string) model.Options
	// registry puts the images of both versions into the registry of
	// every server, under their digests and under the tags of their
	// versions, and not into its image store: a deployment pulls them.
	registry bool
}

// The references by which the registry of a world holds the images of
// the two versions under their tags.
const (
	repositoryShop = "registry.example.com/shop"
	taggedOne      = repositoryShop + ":" + versionOne
	taggedTwo      = repositoryShop + ":" + versionTwo
)

// newWorldOf returns a world as newWorld does, in the given shape.
func newWorldOf(tb testing.TB, text string, built shape) *world {
	tb.Helper()
	scripttest.Require(tb)
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: toolVersion})
	if err != nil {
		tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	namespace, err := state.NewNamespace("shop", effective.Environment)
	if err != nil {
		tb.Fatalf("NewNamespace: got %v, want no error", err)
	}
	w := &world{tb: tb, effective: effective, inventory: inv, namespace: namespace, servers: map[string]*model.Server{}, clock: model.NewClock(), sockets: map[string]string{}}
	for _, entry := range inv.Servers {
		var options model.Options
		if built.options != nil {
			options = built.options(entry.Name)
		}
		server := model.New(tb, model.NewClock(), options)
		// The file system of the images holds /run and nothing else, so a
		// secret file is delivered into /run/secrets, which is created.
		image := servedImage()
		if built.registry {
			server.Publish(image, imageOne, taggedOne)
			server.Publish(image, imageTwo, taggedTwo)
		} else {
			server.AddImage(image, imageOne)
			server.AddImage(image, imageTwo)
		}
		// The state directory, with the directory of the lock files and
		// the file VERSION, which "server setup" creates.
		server.SetUp(tb)
		w.sockets[entry.Name] = engineSocket(tb)
		w.names = append(w.names, entry.Name)
		w.servers[entry.Name] = server
	}
	return w
}

// fleet reaches the servers of a world: the given links, and an error
// for a server that is down.
type fleet struct {
	links map[string]Link
	down  map[string]error
}

func (f fleet) Server(_ context.Context, server inventory.Server) (Link, error) {
	if err := f.down[server.Name]; err != nil {
		return Link{}, err
	}
	link, known := f.links[server.Name]
	if !known {
		return Link{}, errors.New("the test has no server " + server.Name)
	}
	return link, nil
}

// direct reaches the servers themselves, without an injector.
func (w *world) direct() fleet {
	f := fleet{links: map[string]Link{}, down: map[string]error{}}
	for _, name := range w.names {
		server := w.servers[name]
		f.links[name] = Link{Engine: server, Runner: server.Runner(), Account: account, Root: server.Files().Root(), Socket: w.sockets[name], clock: server.Clock()}
	}
	return f
}

// through reaches the servers as a run of a scenario sees them: every
// request and every fixed script passes the injector of the run.
func (w *world) through(servers []fault.Server) fleet {
	f := fleet{links: map[string]Link{}, down: map[string]error{}}
	for _, server := range servers {
		runner, starts := server.Runner.(lock.Runner)
		if !starts {
			w.tb.Fatalf("runner of %s: got %T, want one that starts lock sessions", server.Name, server.Runner)
		}
		inner := w.servers[server.Name]
		f.links[server.Name] = Link{Engine: server.Engine, Runner: runner, Account: account, Root: inner.Files().Root(), Socket: w.sockets[server.Name], clock: inner.Clock()}
	}
	return f
}

// targets returns the servers of the world as a scenario names them.
func (w *world) targets() []fault.Target {
	targets := make([]fault.Target, 0, len(w.names))
	for _, name := range w.names {
		server := w.servers[name]
		targets = append(targets, fault.Target{Name: name, Engine: server, Runner: server.Runner(), Files: server.Files()})
	}
	return targets
}

// release returns a release of the tests: every service with the image.
// The image declares a health check with a start period, so that a
// container is ready when Docker first reports it as healthy.
func (w *world) release(version, manifest, image string) planner.Release {
	images := map[string]definition.Image{}
	for _, service := range w.inventory.Services {
		if !service.Stateful {
			images[service.Name] = definition.Image{Reference: image, HealthCheck: true, StartPeriod: true}
		}
	}
	return planner.Release{Version: version, ManifestHash: manifest, Images: images, Operator: operator, ToolVersion: toolVersion}
}

// request returns the request of a deployment of a release to every
// server of the world, with the option --yes, for the run with a number.
func (w *world) request(run int, release planner.Release, reach Reach, events Reporter) Request {
	w.tb.Helper()
	scope, err := w.inventory.Scope(nil, nil)
	if err != nil {
		w.tb.Fatalf("Scope: got error %v, want a scope", err)
	}
	return Request{
		Operation: operationOf(run),
		Plan:      planner.Request{Effective: w.effective, Inventory: w.inventory, Scope: scope, Release: release},
		Yes:       true,
		Servers:   reach,
		Events:    events,
		Clock:     w.clock,
	}
}

// one and two return the releases of the two versions of the tests.
func (w *world) one() planner.Release { return w.release(versionOne, manifestOne, imageOne) }
func (w *world) two() planner.Release { return w.release(versionTwo, manifestTwo, imageTwo) }

// recorder is a reporter that keeps the events of an operation. It
// answers a question that is asked with the answers that a test gave.
type recorder struct {
	mu     sync.Mutex
	events []output.Event
	// interactive states that a question can be asked.
	interactive bool
	questions   []output.Confirmation
}

func (r *recorder) Emit(e output.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) Confirm(ctx context.Context, c output.Confirmation, stdin io.Reader) (output.Answer, error) {
	r.mu.Lock()
	r.questions = append(r.questions, c)
	r.mu.Unlock()
	return output.AskContext(ctx, c, r.interactive, stdin, io.Discard)
}

// errorsOf returns the errors that were reported, in their order.
func (r *recorder) errorsOf() []*exit.StructuredError {
	r.mu.Lock()
	defer r.mu.Unlock()
	var reported []*exit.StructuredError
	for _, e := range r.events {
		if failure, is := e.(output.Errored); is {
			reported = append(reported, failure.Err)
		}
	}
	return reported
}

// phases describes the phases that were reported in one line: the name
// of each phase with the state of its end.
func (r *recorder) phases() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var parts []string
	for _, e := range r.events {
		if finished, is := e.(output.PhaseFinished); is {
			parts = append(parts, string(finished.Phase)+":"+finished.State.String())
		}
	}
	return strings.Join(parts, " ")
}

// deployOnce runs one deployment of a release against the servers
// themselves and returns its result with what it reported.
func (w *world) deployOnce(run int, release planner.Release) (Result, *recorder) {
	w.tb.Helper()
	events := &recorder{}
	return Deploy(w.tb.Context(), w.request(run, release, w.direct(), events)), events
}

// deployed brings every server of the world to the first release of the
// tests, as a deployment that succeeded leaves it.
func (w *world) deployed() {
	w.tb.Helper()
	result, events := w.deployOnce(0, w.one())
	if result.Class != exit.Success {
		w.tb.Fatalf("deployment of the starting state: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
	}
}

// outcomes describes the outcome of every server of a result in one
// line.
func outcomes(result Result) string {
	var parts []string
	for _, server := range result.Servers {
		parts = append(parts, server.Name+":"+string(server.Outcome))
	}
	return strings.Join(parts, " ")
}

// servicesOf describes the outcome of every service of a server of a
// result in one line.
func servicesOf(result Result, name string) string {
	var parts []string
	for _, server := range result.Servers {
		if server.Name != name {
			continue
		}
		for _, service := range server.Services {
			parts = append(parts, service.Name+":"+string(service.Outcome))
		}
	}
	return strings.Join(parts, " ")
}

// codes describes the errors of a result in one line: the code and the
// exit class of each, with its server.
func codes(result Result) string {
	var parts []string
	for _, reported := range result.Errors {
		part := fmt.Sprintf("%s/%d", reported.Code, reported.Class)
		if reported.Scope.Server != "" {
			part += "@" + reported.Scope.Server
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// records describes the release records of a server in one line: the
// sequence number, the release and the status of each, with the reason
// of a failed one.
func (w *world) records(name string) string {
	w.tb.Helper()
	files := w.servers[name].Files()
	names, err := files.ReadDir(w.tb.Context(), w.namespace.ReleasesDir())
	if err != nil {
		return ""
	}
	slices.Sort(names)
	var parts []string
	for _, file := range names {
		data, err := files.ReadFile(w.tb.Context(), w.namespace.ReleasesDir()+"/"+file)
		if err != nil {
			w.tb.Fatalf("read %s: got %v, want no error", file, err)
		}
		record, err := state.DecodeRelease(file, data)
		if err != nil {
			parts = append(parts, "unreadable:"+file)
			continue
		}
		part := fmt.Sprintf("%d:%s:%s", record.Seq, word(record.Release), record.Status)
		if record.Reason != nil {
			part += "/" + *record.Reason
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// serving describes the containers of the project on a server in one
// line: the service, the release and the state of each, in the order of
// the services.
func (w *world) serving(name string) string {
	w.tb.Helper()
	listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var parts []string
	for _, c := range listed {
		parts = append(parts, c.Labels[deploy.LabelService]+":"+word(c.Labels[deploy.LabelRelease])+":"+string(c.State))
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// entries describes the entries of an operation in the audit log of a
// server in one line: the event of each, with the outcome, the exit
// class and the error code of an end entry.
func (w *world) entries(name string, run int) string {
	w.tb.Helper()
	return w.entriesIn(w.tb.Context(), name, run)
}

// entriesIn describes the entries as entries does, for a caller that has
// a context of its own.
func (w *world) entriesIn(ctx context.Context, name string, run int) string {
	w.tb.Helper()
	server := w.servers[name]
	log, err := audit.Read(ctx, server.Runner(), server.Files().Root())
	if err != nil {
		w.tb.Fatalf("read the audit log of %s: got %v, want no error", name, err)
	}
	var parts []string
	for _, entry := range log.Entries {
		if entry.Operation != operationOf(run) {
			continue
		}
		part := entry.Event
		if entry.Release != "" {
			part += ":" + word(entry.Release)
		}
		if entry.Event == state.EventEnd {
			part += ":" + entry.Outcome
			if entry.ExitClass != nil {
				part += fmt.Sprintf(":%d", *entry.ExitClass)
			}
			if len(entry.Error) > 0 {
				part += ":" + strings.Trim(string(entry.Error), `"`)
			}
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// free reports whether nobody holds the lock of the project and
// environment on a server: the kernel lock on its lock file can be
// taken. A lock file that does not exist is free.
func (w *world) free(name string) bool {
	w.tb.Helper()
	path := filepath.Join(w.servers[name].Files().Root(), filepath.FromSlash(w.namespace.Lock().File))
	file, err := os.Open(path) //nolint:gosec // a file of the state directory of the test
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		w.tb.Fatalf("open the lock file of %s: got %v, want no error", name, err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			w.tb.Errorf("close the lock file of %s: got %v, want no error", name, err)
		}
	}()
	// A child process that a test started at this moment can hold a copy
	// of the descriptor of a lock that has just ended, for a moment.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			if err := syscall.Flock(int(file.Fd()), syscall.LOCK_UN); err != nil {
				w.tb.Errorf("give the lock of %s up again: got %v, want no error", name, err)
			}
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// holder returns the content of the holder file of the lock of a server,
// or the empty text when the file does not exist.
func (w *world) holder(ctx context.Context, name string) string {
	w.tb.Helper()
	data, err := w.servers[name].Files().ReadFile(ctx, w.namespace.Lock().HolderFile)
	if err != nil {
		return ""
	}
	return string(data)
}

// locksFree fails the test unless the lock of every server is free and
// its holder file names nobody.
func (w *world) locksFree(ctx context.Context) {
	w.tb.Helper()
	for _, name := range w.names {
		if w.busy[name] {
			continue
		}
		if !w.free(name) {
			w.tb.Errorf("lock of %s after the operation: got a held lock, want a free one", name)
		}
		if holder := w.holder(ctx, name); strings.TrimSpace(holder) != "" {
			w.tb.Errorf("holder file of %s after the operation: got %q, want an empty file", name, holder)
		}
	}
}

// counting is the runner of a server that tells a test of every fixed
// script before it runs, with the number of the script among the scripts
// of its name, from 1.
type counting struct {
	lock.Runner
	mu     sync.Mutex
	seen   map[string]int
	before func(script string, number int)
}

func (c *counting) Run(ctx context.Context, s script.Script, values []byte) (script.Output, error) {
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[string]int{}
	}
	c.seen[s.Name()]++
	number := c.seen[s.Name()]
	c.mu.Unlock()
	c.before(s.Name(), number)
	return c.Runner.Run(ctx, s, values)
}

// pausing is a clock that tells a test of every pause before it waits.
type pausing struct {
	deploy.Clock
	before func(d time.Duration)
}

func (p pausing) Sleep(ctx context.Context, d time.Duration) error {
	p.before(d)
	return p.Clock.Sleep(ctx, d)
}
