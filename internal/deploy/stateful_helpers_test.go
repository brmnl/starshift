package deploy

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// The stateful service of the tests, its images, its volume and the
// network that its container is attached to.
const (
	dbName         = "db"
	dbImage        = "registry.example.com/library/postgres@sha256:5555555555555555555555555555555555555555555555555555555555555555"
	dbLaterImage   = "registry.example.com/library/postgres@sha256:6666666666666666666666666666666666666666666666666666666666666666"
	dbVolume       = "shop-production-pgdata"
	dbContainer    = "shop-production-db"
	dbData         = "/var/lib/postgresql/data"
	defaultNetwork = "shop-production-default"
)

// dbConfig is the configuration of the stateful service of the tests on
// the server of the tests: one managed volume at the volume path of its
// image, and a command check.
const dbConfig = `version: 1
project: shop
environments:
  production: {}
servers:
  jobs1: {host: 203.0.113.10}
services:
  db:
    stateful: true
    image: "postgres:17"
    health:
      command: [pg_isready]
    volumes:
      - pgdata:/var/lib/postgresql/data
`

// dbChanged is dbConfig with a further environment variable: a change of
// the definition that a deployment does not apply.
const dbChanged = dbConfig + `    environment:
      POSTGRES_DB: shop
`

// renderService returns the complete definition of the container of a
// service on the server of the tests, from a configuration that is
// written to a directory of the test.
func renderService(tb testing.TB, text, service, image string) rendered.Container {
	tb.Helper()
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		tb.Fatalf("Load: got error %v, want a configuration", err)
	}
	effective, err := cfg.Resolve(environment, nil)
	if err != nil {
		tb.Fatalf("Resolve: got error %v, want an effective configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	c, err := rendered.Build(rendered.Request{
		Effective: effective,
		Inventory: inv,
		Service:   service,
		Server:    serverName,
		Image:     rendered.Image{Reference: image},
		Release:   rendered.Release{ID: newRelease, Version: renderedVersion},
	})
	if err != nil {
		tb.Fatalf("Build: got error %v, want a definition", err)
	}
	return c
}

// withDatabase adds to a world what the stateful service of the tests
// needs beside its own objects: its images, whose process passes its
// health check after two seconds and which declare the path of the data
// as a volume, and the default network of the project and environment.
func withDatabase(tb testing.TB, w *world) *world {
	tb.Helper()
	process := model.Process{
		Health:      engine.HealthHealthy,
		HealthAfter: healthyAfter,
		Signals:     map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}},
		Output:      []string{"database starts", "database accepts connections"},
	}
	w.server.AddImage(model.Image{Volumes: []string{dbData}, Process: process}, dbImage)
	w.server.AddImage(model.Image{Volumes: []string{dbData}, Process: process}, dbLaterImage)
	if _, err := w.server.NetworkCreate(context.Background(), engine.NetworkSpec{Name: defaultNetwork}); err != nil {
		tb.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	return w
}

// newDatabaseWorld returns a world with what the stateful service of the
// tests needs, and newBareDatabaseWorld one in which nothing was deployed
// yet.
func newDatabaseWorld(tb testing.TB) *world {
	tb.Helper()
	return withDatabase(tb, newWorld(tb))
}

func newBareDatabaseWorld(tb testing.TB) *world {
	tb.Helper()
	return withDatabase(tb, newBareWorld(tb))
}

// database returns the wanted state of the stateful service of the tests
// for a definition.
func (w *world) database(c rendered.Container) StatefulService {
	return StatefulService{Target: w.targetOf(dbName), Container: c, Platform: platform, Operator: operator}
}

// dbFile returns the path of the record of the stateful service.
func (w *world) dbFile() string {
	w.tb.Helper()
	file, err := w.namespace.StatefulFile(dbName)
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	return file
}

// putVolume creates a volume on the server itself, as an earlier operation
// left it. Without labels it is one that was created outside starshift.
func (w *world) putVolume(name string, labels map[string]string) {
	w.tb.Helper()
	if _, err := w.server.VolumeCreate(context.Background(), engine.VolumeSpec{Name: name, Labels: labels}); err != nil {
		w.tb.Fatalf("VolumeCreate: got %v, want no error", err)
	}
}

// managed returns the labels of a managed volume of the project and
// environment.
func (w *world) managed() map[string]string {
	return map[string]string{LabelProject: project, LabelEnvironment: environment, LabelOperation: operationOf(0)}
}

// dbRecord returns the record that a first creation of the stateful
// service from a definition writes: the mark and no container.
func (w *world) dbRecord(c rendered.Container) state.Stateful {
	w.tb.Helper()
	current, err := w.database(c).authorised(operationOf(0), time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC))
	if err != nil {
		w.tb.Fatalf("authorised: got %v, want no error", err)
	}
	return state.Stateful{Format: state.Format, Service: dbName, Wanted: state.WantedRunning, Current: current, Replacing: true}
}

// putDB writes the record of the stateful service of a starting state,
// without a fixed script.
func (w *world) putDB(record state.Stateful) {
	w.tb.Helper()
	content, err := record.Encode()
	if err != nil {
		w.tb.Fatalf("encode the record: got %v, want no error", err)
	}
	w.server.Files().WriteFile(w.tb, w.dbFile(), content)
}

// readDB returns the record of the stateful service and its content, or
// nil when it has none.
func (w *world) readDB() (*state.Stateful, []byte) {
	w.tb.Helper()
	data, err := w.server.Files().ReadFile(context.Background(), w.dbFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		w.tb.Fatalf("read the record: got %v, want no error", err)
	}
	record, err := state.DecodeStateful(w.dbFile(), data)
	if err != nil {
		w.tb.Fatalf("decode the record: got %v, want no error", err)
	}
	return &record, data
}

// dbCreated creates the container of the stateful service on the server
// itself, from the definition of a record, as an earlier run left it, and
// starts it when running is set.
func (w *world) dbCreated(record state.Stateful, running bool) *state.Container {
	w.tb.Helper()
	r := &run{server: &Server{Name: serverName}, target: w.targetOf(dbName)}
	definition, err := r.recorded(w.dbFile(), record.Current, StatefulService{})
	if err != nil {
		w.tb.Fatalf("recorded: got %v, want a definition", err)
	}
	id, err := w.server.ContainerCreate(context.Background(), definition.spec(w.targetOf(dbName), dbContainer, operationOf(0)))
	if err != nil {
		w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
	}
	if running {
		if err := w.server.ContainerStart(context.Background(), id); err != nil {
			w.tb.Fatalf("ContainerStart: got %v, want no error", err)
		}
		// The container has passed its health check long ago.
		w.clock.Advance(time.Minute)
	}
	return &state.Container{ID: id, Name: dbContainer}
}

// The starting states of the stateful service. Each is what a run left,
// or the state before a first run.

// dbServing is a stateful service as an uninterrupted creation left it:
// its volume, its record, and its container, which runs and is current.
func dbServing(c rendered.Container) func(w *world) {
	return func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(c)
		record.Container, record.Replacing = w.dbCreated(record, true), false
		w.putDB(record)
	}
}

// dbVolumeOnly is a creation that died after it created the volume, or a
// service that was removed with its volume kept: the volume exists, and
// neither a record nor a container does.
func dbVolumeOnly(w *world) {
	w.putVolume(dbVolume, w.managed())
}

// dbMarked is a creation that died after it wrote the record, or one that
// failed: the record carries the mark, and no container exists.
func dbMarked(c rendered.Container) func(w *world) {
	return func(w *world) {
		w.putVolume(dbVolume, w.managed())
		w.putDB(w.dbRecord(c))
	}
}

// dbLeftover is a creation that died after it created the container and
// before the container was current: the record carries the mark, and the
// container is a leftover, which runs when running is set.
func dbLeftover(c rendered.Container, running bool) func(w *world) {
	return func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(c)
		w.dbCreated(record, running)
		w.putDB(record)
	}
}

// dbLost is a service whose container was removed outside starshift: the
// record names a container that does not exist any more.
func dbLost(c rendered.Container) func(w *world) {
	return func(w *world) {
		dbServing(c)(w)
		record, _ := w.readDB()
		if err := w.server.ContainerRemove(context.Background(), record.Container.ID, engine.RemoveOptions{Force: true, Volumes: true}); err != nil {
			w.tb.Fatalf("ContainerRemove: got %v, want no error", err)
		}
	}
}

// dbStopped is a service that is stopped on purpose. Its kept container
// still runs when interrupted is set: the stop died after it wrote the
// record.
func dbStopped(c rendered.Container, interrupted bool) func(w *world) {
	return func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(c)
		kept := w.dbCreated(record, true)
		if !interrupted {
			w.stopped(kept)
		}
		record.Wanted, record.Container, record.Replacing = state.WantedStopped, kept, false
		w.putDB(record)
	}
}

// dbUpdating is a service with an open update: its record shows the
// update and carries the mark, and no container exists.
func dbUpdating(c rendered.Container) func(w *world) {
	return func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(c)
		record.Updating = true
		w.putDB(record)
	}
}

// dbContainers returns the containers of the stateful service on the
// server.
func (w *world) dbContainers() []engine.ContainerSummary {
	return w.containersOf(dbName)
}

// volumes returns the names of the named volumes of the server.
func (w *world) volumes() []string {
	w.tb.Helper()
	listed, err := w.server.VolumeList(context.Background(), nil)
	if err != nil {
		w.tb.Fatalf("VolumeList: got %v, want no error", err)
	}
	var names []string
	for _, v := range listed {
		if _, anonymous := v.Labels["com.docker.volume.anonymous"]; !anonymous {
			names = append(names, v.Name)
		}
	}
	return names
}
