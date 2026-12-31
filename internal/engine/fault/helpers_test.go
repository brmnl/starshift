package fault

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The server, the project and environment, the releases, the images and
// the definition hashes of the tests.
const (
	serverName  = "web1"
	project     = "shop"
	environment = "production"
	oldRelease  = "20261220-101500-9b8c7d6e"
	newRelease  = "20261229-143015-3f9a1c2b"
	oldImage    = "registry.example.com/shop/web@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	newImage    = "registry.example.com/shop/web@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	oldHash     = "1:1111111111111111111111111111111111111111111111111111111111111111"
	newHash     = "1:2222222222222222222222222222222222222222222222222222222222222222"
	stopTimeout = 30 * time.Second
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
// environment "production".
type world struct {
	tb        testing.TB
	clock     *model.Clock
	server    *model.Server
	namespace state.Namespace
	// suffix counts the containers, so that each gets a name of its own.
	suffix int
}

// newWorld returns a server that holds the two images of the tests and
// the directories of the project and environment. The process of a
// container of these images writes one line, passes its health check
// after two seconds and ends one second after SIGTERM. Each image declares a volume path, so
// that each container has an anonymous volume.
func newWorld(tb testing.TB) *world {
	tb.Helper()
	namespace, err := state.NewNamespace(project, environment)
	if err != nil {
		tb.Fatalf("NewNamespace: got %v, want no error", err)
	}
	clock := model.NewClock()
	w := &world{tb: tb, clock: clock, server: model.New(tb, clock, model.Options{}), namespace: namespace}
	process := model.Process{
		Health:      engine.HealthHealthy,
		HealthAfter: 2 * time.Second,
		Signals:     map[string]model.Reaction{engine.SignalTerminate: {After: time.Second}},
		Output:      []string{"web listens"},
	}
	definition := model.Image{Volumes: []string{"/cache"}, Process: process}
	w.server.AddImage(definition, oldImage)
	w.server.AddImage(definition, newImage)
	w.server.Files().MakeDirs(tb, namespace)
	return w
}

// target returns the server as a scenario names it.
func (w *world) target() Target {
	return Target{Name: serverName, Engine: w.server, Runner: w.server.Runner(), Files: w.server.Files()}
}

// labels returns the labels of a container of a service.
func (w *world) labels(service, release, hash string, run int) map[string]string {
	return map[string]string{
		labelProject:     project,
		labelEnvironment: environment,
		labelService:     service,
		labelRelease:     release,
		labelHash:        hash,
		labelOperation:   operationOf(run),
	}
}

// spec returns what a container of a service is created from, with a
// name that no other container of the world has.
func (w *world) spec(service, release, image, hash string, run int) engine.ContainerSpec {
	w.suffix++
	return engine.ContainerSpec{
		Name:          fmt.Sprintf("%s-%s-%s-%s-a%03d", project, environment, service, release, w.suffix),
		Image:         image,
		Hostname:      service,
		Labels:        w.labels(service, release, hash, run),
		RestartPolicy: engine.RestartUnlessStopped,
		StopTimeout:   stopTimeout,
	}
}

// container creates a container of a service on the server itself, as an
// earlier run left it, and starts it when running is set. It returns the
// identifier and the name.
func (w *world) container(ctx context.Context, service, release, image, hash string, running bool) (id, name string) {
	w.tb.Helper()
	spec := w.spec(service, release, image, hash, 0)
	id, err := w.server.ContainerCreate(ctx, spec)
	if err != nil {
		w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if running {
		if err := w.server.ContainerStart(ctx, id); err != nil {
			w.tb.Fatalf("ContainerStart: got %v, want no error", err)
		}
		// The container has passed its health check long ago.
		w.clock.Advance(time.Minute)
	}
	return id, spec.Name
}

// webRecord returns the record of the application service "web".
func webRecord(wanted, release, containerID, containerName string, replacing bool, run int) state.Service {
	record := state.Service{
		Format:    state.Format,
		Service:   "web",
		Wanted:    wanted,
		Release:   release,
		Replacing: replacing,
		Operation: operationOf(run),
		Time:      time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC),
	}
	if containerID != "" {
		record.Container = &state.Container{ID: containerID, Name: containerName}
	}
	return record
}

// dbRecord returns the record of the stateful service "db".
func dbRecord(image, hash, containerID, containerName string) state.Stateful {
	record := state.Stateful{
		Format:  state.Format,
		Service: "db",
		Wanted:  state.WantedRunning,
		Current: state.Definition{
			Image:          image,
			Platform:       "linux/amd64",
			DefinitionHash: hash,
			Definition:     json.RawMessage(`{}`),
			Files:          json.RawMessage(`[]`),
			Routes:         json.RawMessage(`[]`),
			Operation:      operationOf(0),
			Operator:       "ana@laptop",
			Time:           time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC),
		},
		Replacing: containerID == "",
	}
	if containerID != "" {
		record.Container = &state.Container{ID: containerID, Name: containerName}
	}
	return record
}

// thirdRelease is a release that no container and no record of a service
// of the tests names.
const thirdRelease = "20261210-090000-0a1b2c3d"

// releaseRecordOf returns a release record without services.
func releaseRecordOf(seq uint64, release, status string, run int) state.Release {
	created := time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC)
	record := state.Release{
		Format:       state.Format,
		Release:      release,
		Seq:          seq,
		Kind:         state.ReleaseDeploy,
		Status:       status,
		ManifestHash: "sha256:" + newHash[2:],
		Version:      "4f2a91c",
		Scope:        state.Scope{All: true},
		Services:     map[string]state.ReleaseService{},
		Stateful:     map[string]state.ReleaseStateful{},
		Operation:    operationOf(run),
		Operator:     "ana@laptop",
		ToolVersion:  "1.0.0",
		Created:      created,
	}
	if status != state.StatusPending {
		finished := created.Add(time.Minute)
		record.Finished = &finished
	}
	if status == state.StatusFailed {
		reason := state.ReasonError
		record.Reason = &reason
	}
	return record
}

// releaseFile returns the path of a release record.
func (w *world) releaseFile(seq uint64, release string) string {
	w.tb.Helper()
	file, err := w.namespace.ReleaseFile(seq, release)
	if err != nil {
		w.tb.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	return file
}

// encoder is a record that encodes itself as the content of its file.
type encoder interface {
	Encode() ([]byte, error)
}

// encode returns the content of the file of a record.
func encode(tb testing.TB, record encoder) []byte {
	tb.Helper()
	content, err := record.Encode()
	if err != nil {
		tb.Fatalf("encode the record: got %v, want no error", err)
	}
	return content
}

// tail returns the path of a kept log tail of a container of a service.
func (w *world) tail(service, container string) string {
	w.tb.Helper()
	file, err := w.namespace.LogFile(w.clock.Now(), service, container)
	if err != nil {
		w.tb.Fatalf("LogFile: got %v, want no error", err)
	}
	return file
}

// serviceFile returns the path of the record of an application service.
func (w *world) serviceFile(name string) string {
	w.tb.Helper()
	file, err := w.namespace.ServiceFile(name)
	if err != nil {
		w.tb.Fatalf("ServiceFile: got %v, want no error", err)
	}
	return file
}

// dbFile returns the path of the record of the stateful service "db".
func (w *world) dbFile() string {
	w.tb.Helper()
	file, err := w.namespace.StatefulFile("db")
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	return file
}

// put writes a state file of the starting state, without a fixed script.
func (w *world) put(file string, content []byte) {
	w.tb.Helper()
	w.server.Files().WriteFile(w.tb, file, content)
}

// directory returns the state directory as an operation changes it: with
// the fixed scripts, through the given runner, under the lock of the
// project and environment.
func (w *world) directory(runner script.Runner, run int) script.Directory {
	lock := w.namespace.Lock()
	return script.Directory{
		Runner:    runner,
		Root:      w.server.Files().Root(),
		Operation: operationOf(run),
		Locks:     []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}},
	}
}

// hold takes the lock of the project and environment for a run.
func (w *world) hold(run int) *model.Hold {
	w.tb.Helper()
	return w.server.Files().Hold(w.tb, w.namespace.Lock(), operationOf(run))
}
