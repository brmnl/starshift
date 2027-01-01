package deploy

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress/caddymodel"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// fullFlag is the flag that runs every scenario with every kind of
// interruption, and a late request at every boundary of the second run.
const fullFlag = "full"

// TestMain adds the flag -full to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(fullFlag, false, "run the complete matrix of the fault-injection scenarios")
	m.Run()
}

// full reports whether the complete matrix was asked for.
func full() bool {
	return flag.Lookup(fullFlag).Value.String() == "true"
}

// The server, the project and environment, the releases, the images and
// the definition hashes of the tests.
const (
	serverName  = "jobs1"
	project     = "shop"
	environment = "production"
	serviceName = "worker"
	oldRelease  = "20261220-101500-9b8c7d6e"
	// earlierRelease is a release before oldRelease, and earlierHash a
	// definition hash that no other definition of the tests has.
	earlierRelease = "20261210-090000-5a6b7c8d"
	earlierHash    = "1:0000000000000000000000000000000000000000000000000000000000000000"
	newRelease     = "20261229-143015-3f9a1c2b"
	oldImage       = "registry.example.com/shop/worker@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	newImage       = "registry.example.com/shop/worker@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	plainImage     = "registry.example.com/shop/plain@sha256:3333333333333333333333333333333333333333333333333333333333333333"
	oldHash        = "1:1111111111111111111111111111111111111111111111111111111111111111"
	newHash        = "1:2222222222222222222222222222222222222222222222222222222222222222"
	stopTimeout    = 30 * time.Second
	readyTimeout   = 30 * time.Second
	healthyAfter   = 2 * time.Second
	stopsAfter     = time.Second
)

// operationOf returns the operation identifier of a run: the operation
// that set up the starting state has the number 0.
func operationOf(run int) string {
	return fmt.Sprintf("%032x", run)
}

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

// world is one model server with the state of the project "shop" and the
// environment "production", and the service "worker" in it.
type world struct {
	tb        testing.TB
	clock     *model.Clock
	server    *model.Server
	namespace state.Namespace
	// suffix counts the containers of the starting state, so that each
	// gets a name of its own.
	suffix int
	// hold is the lock of the last run that direct began.
	hold *model.Hold
	// caddy is the program of the ingress of a world that has one, or
	// nil.
	caddy *caddymodel.Caddy
}

// newWorld returns a server that holds the images of the tests and the
// directories of the project and environment. The process of a container
// of the old or the new image writes two lines, passes its health check
// after two seconds and ends one second after SIGTERM, and each of the
// two images declares a volume path, so that each container has an
// anonymous volume. The plain image has no health check.
func newWorld(tb testing.TB) *world {
	tb.Helper()
	w := newBareWorld(tb)
	w.server.Files().MakeDirs(tb, w.namespace)
	return w
}

// newBareWorld returns a server as newWorld does, without the directories
// of the project and environment: nothing was deployed there yet.
func newBareWorld(tb testing.TB) *world {
	tb.Helper()
	namespace, err := state.NewNamespace(project, environment)
	if err != nil {
		tb.Fatalf("NewNamespace: got %v, want no error", err)
	}
	clock := model.NewClock()
	w := &world{tb: tb, clock: clock, server: model.New(tb, clock, model.Options{}), namespace: namespace}
	process := model.Process{
		Health:      engine.HealthHealthy,
		HealthAfter: healthyAfter,
		Signals:     map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}},
		Output:      []string{"worker starts", "worker waits for jobs"},
	}
	w.server.AddImage(model.Image{Volumes: []string{"/cache"}, Process: process}, oldImage)
	w.server.AddImage(model.Image{Volumes: []string{"/cache"}, Process: process}, newImage)
	w.server.AddImage(model.Image{Process: model.Process{Output: []string{"plain starts"}}}, plainImage)
	return w
}

// target returns the service of the tests.
func (w *world) target() Target {
	return Target{Namespace: w.namespace, Name: serviceName}
}

// definition returns the definition of the service in a release.
func definition(release, image, hash string) Definition {
	return Definition{
		Release:       release,
		Image:         image,
		Hash:          hash,
		RestartPolicy: engine.RestartUnlessStopped,
		StopTimeout:   stopTimeout,
		Readiness:     Readiness{Check: CheckHealth, Timeout: readyTimeout},
	}
}

// oldDefinition and newDefinition return the definitions of the two
// releases of the tests.
func oldDefinition() Definition { return definition(oldRelease, oldImage, oldHash) }
func newDefinition() Definition { return definition(newRelease, newImage, newHash) }

// wanted returns the wanted state of the service: the new release.
func (w *world) wanted(mode Mode) Service {
	return Service{Target: w.target(), Mode: mode, Definition: newDefinition()}
}

// container creates a container of the service on the server itself, as
// an earlier run left it, and starts it when running is set. The suffix
// of its name is none that a procedure forms.
func (w *world) container(d Definition, running bool) *state.Container {
	w.tb.Helper()
	w.suffix++
	name := containerName(w.target(), d.Release, fmt.Sprintf("OLD%d", w.suffix))
	id, err := w.server.ContainerCreate(w.tb.Context(), d.spec(w.target(), name, operationOf(0)))
	if err != nil {
		w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if running {
		if err := w.server.ContainerStart(w.tb.Context(), id); err != nil {
			w.tb.Fatalf("ContainerStart: got %v, want no error", err)
		}
		// The container has passed its health check long ago.
		w.clock.Advance(time.Minute)
	}
	return &state.Container{ID: id, Name: name}
}

// stopped stops a container of the starting state as a completed stop
// leaves it: with the restart policy "no" and an exited process.
func (w *world) stopped(c *state.Container) {
	w.tb.Helper()
	ctx := w.tb.Context()
	if err := w.server.ContainerUpdate(ctx, c.ID, engine.RestartNo); err != nil {
		w.tb.Fatalf("ContainerUpdate: got %v, want no error", err)
	}
	if err := w.server.ContainerKill(ctx, c.ID, engine.SignalTerminate); err != nil {
		w.tb.Fatalf("ContainerKill: got %v, want no error", err)
	}
	w.clock.Advance(time.Minute)
}

// file returns the path of the record of the service.
func (w *world) file() string {
	w.tb.Helper()
	file, err := w.namespace.ServiceFile(serviceName)
	if err != nil {
		w.tb.Fatalf("ServiceFile: got %v, want no error", err)
	}
	return file
}

// put writes the record of the service of the starting state, without a
// fixed script.
func (w *world) put(wanted, release string, c *state.Container, replacing bool) {
	w.tb.Helper()
	record := state.Service{
		Format:    state.Format,
		Service:   serviceName,
		Wanted:    wanted,
		Release:   release,
		Container: c,
		Replacing: replacing,
		Operation: operationOf(0),
		Time:      time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC),
	}
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("encode the record: got %v, want no error", err)
	}
	w.server.Files().WriteFile(w.tb, w.file(), content)
}

// record returns the record of the service, or nil when it has none.
func (w *world) record() *state.Service {
	w.tb.Helper()
	data, err := w.server.Files().ReadFile(w.tb.Context(), w.file())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		w.tb.Fatalf("read the record: got %v, want no error", err)
	}
	record, err := state.DecodeService(w.file(), data)
	if err != nil {
		w.tb.Fatalf("decode the record: got %v, want no error", err)
	}
	return &record
}

// containers returns the containers of the service on the server.
func (w *world) containers() []engine.ContainerSummary {
	w.tb.Helper()
	listed, err := w.server.ContainerList(w.tb.Context(), w.target().selection())
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	return listed
}

// inspect returns one container of the server.
func (w *world) inspect(id string) engine.Container {
	w.tb.Helper()
	inspected, err := w.server.ContainerInspect(w.tb.Context(), id)
	if err != nil {
		w.tb.Fatalf("ContainerInspect: got %v, want no error", err)
	}
	return inspected
}

// tails returns the names of the kept log tails of the project and
// environment.
func (w *world) tails() []string {
	w.tb.Helper()
	names, err := w.server.Files().ReadDir(w.tb.Context(), w.namespace.LogsDir())
	if err != nil {
		w.tb.Fatalf("read the directory of the kept log tails: got %v, want no error", err)
	}
	return names
}

// errNotHeld is the answer of the lock of a test after its loss.
var errNotHeld = errors.New("the lock of the test is not held any more")

// held is the lock of an operation of a test: a hold on the model
// server.
type held struct {
	hold *model.Hold
}

// Check reports whether the hold lasts.
func (h held) Check(context.Context) error {
	if !h.hold.Held() {
		return errNotHeld
	}
	return nil
}

// direct returns the server as a procedure reaches it without an
// injector, for the run of an operation that holds the lock. The lock of
// the run before it is released first.
func (w *world) direct(run int) *Server {
	w.tb.Helper()
	if w.hold != nil {
		if err := w.hold.Release(); err != nil {
			w.tb.Fatalf("release the lock of the run before: got %v, want no error", err)
		}
	}
	w.hold = w.server.Files().Hold(w.tb, w.namespace.Lock(), operationOf(run))
	return w.reach(w.server, w.server.Runner(), w.hold, run)
}

// reach returns the server as a procedure reaches it: through the given
// engine and runner, under the given hold. The procedure reads the state
// directory through the runner as well, so that each of its reads is a
// step boundary of a scenario.
func (w *world) reach(eng engine.Engine, runner script.Runner, hold *model.Hold, run int) *Server {
	lock := w.namespace.Lock()
	s := &Server{
		Name:   serverName,
		Engine: eng,
		Lock:   held{hold: hold},
		Directory: script.Directory{
			Runner:    runner,
			Root:      w.server.Files().Root(),
			Operation: operationOf(run),
			Locks:     []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}},
		},
		Reader:    script.Reader{Runner: runner, Root: w.server.Files().Root()},
		Clock:     w.clock,
		Operation: operationOf(run),
	}
	if w.caddy != nil {
		return w.withIngress(s, run)
	}
	return s
}

// errLockGone is the error of a run that ended without its lock. A
// command reports such a server as unknown (STA-012).
var errLockGone = errors.New("the run ended without its lock")

// scenario returns the scenario of a procedure from a starting state:
// setup builds the state in a new world, and procedure runs the command
// once.
func scenario(setup func(w *world), procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)) fault.Scenario {
	return scenarioIn(newWorld, setup, procedure)
}

// scenarioIn returns a scenario as scenario does, in a world that the
// given function returns.
func scenarioIn(build func(tb testing.TB) *world, setup func(w *world), procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)) fault.Scenario {
	return fault.Scenario{
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := build(tb)
			setup(w)
			var mu sync.Mutex
			var hold *model.Hold
			return fault.Stage{
				Targets: []fault.Target{{
					Name:   serverName,
					Engine: w.server,
					Runner: w.server.Runner(),
					Files:  w.server.Files(),
				}},
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					mu.Lock()
					hold = w.server.Files().Hold(tb, w.namespace.Lock(), operationOf(attempt))
					mine := hold
					mu.Unlock()
					out, err := procedure(ctx, w, w.reach(servers[0].Engine, servers[0].Runner, mine, attempt))
					if err == nil && out.Retirement != nil {
						err = out.Retirement
					}
					if err == nil && !mine.Held() {
						err = errLockGone
					}
					if releaseErr := mine.Release(); err == nil {
						err = releaseErr
					}
					return err
				},
				LoseLock: func(string) {
					mu.Lock()
					defer mu.Unlock()
					if err := hold.Release(); err != nil {
						tb.Errorf("end the lock: got %v, want no error", err)
					}
				},
			}
		},
		Outcome: survived,
	}
}

// survived checks the result of a run whose process survived its
// interruption. A lost connection and a lost lock stop the procedure: it
// makes no further change and reports that the state of the server is
// not known (REL-032, STA-012). Only a run that had sent its last
// changing request before it lost its lock ends without that error.
func survived(interruption fault.Interruption, err error) error {
	var unknown *UnknownError
	switch {
	case errors.As(err, &unknown):
		return nil
	case interruption.Kind == fault.LockLost && errors.Is(err, errLockGone):
		return nil
	default:
		return fmt.Errorf("got the error %q, want an *UnknownError", fmt.Sprint(err))
	}
}

// explore runs the test of one scenario of the plan with the scenario
// helper as it is: every finding of the helper is an error of the test.
//
// Without the flag -full, only the given kinds of interruption are
// applied, at the boundaries that the scenario accepts; nil means every
// kind. With it, every kind is applied at every boundary, and a late
// request takes effect after each boundary of the second run in turn. It
// returns the boundaries of the run without an interruption.
func explore(t *testing.T, s fault.Scenario, kinds []fault.Kind) string {
	t.Helper()
	requireTools(t)
	if kinds == nil || full() {
		kinds = fault.Kinds()
	}
	if full() {
		s.Only = nil
	}
	s.Kinds = kinds
	s.LateEverywhere = full()
	result := fault.Test(t, s)
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d, third runs after a late request: %d",
		result.Boundaries, result.Cases, result.Runs, result.ThirdRuns)
	return ops(result.Calls)
}

// ops returns the names of the calls of a run, in their order.
func ops(calls []fault.Call) string {
	names := make([]string, 0, len(calls))
	for _, call := range calls {
		names = append(names, call.Op)
	}
	return strings.Join(names, " ")
}

// structured returns the structured error of a procedure, or fails the
// test.
func structured(t *testing.T, err error) *exit.StructuredError {
	t.Helper()
	var reported *exit.StructuredError
	if !errors.As(err, &reported) {
		t.Fatalf("error: got %v, want a structured error", err)
	}
	// Every error states its cause, the observed state and one next
	// action or more (OPR-027).
	if reported.Message == "" || reported.Cause == "" || reported.Observed == "" || len(reported.Next) == 0 {
		t.Errorf("error: got %+v, want a message, a cause, an observed state and a next action", reported)
	}
	if declaration, ok := exit.LookupCode(reported.Code); !ok || !slices.Contains(declaration.Classes, reported.Class) {
		t.Errorf("error: got the code %q with the class %d, want a class that the declaration of the code names", reported.Code, reported.Class)
	}
	return reported
}
