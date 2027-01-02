package deploy

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// watched is an engine that keeps the requests that change a server, and
// fails the test for the removal of a volume: no procedure sends one
// (design, invariant 8).
type watched struct {
	engine.Engine
	tb      testing.TB
	changes *[]string
}

func (e watched) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	*e.changes = append(*e.changes, "ContainerCreate "+spec.Name)
	return e.Engine.ContainerCreate(ctx, spec)
}

func (e watched) ContainerStart(ctx context.Context, id string) error {
	*e.changes = append(*e.changes, "ContainerStart")
	return e.Engine.ContainerStart(ctx, id)
}

func (e watched) ContainerKill(ctx context.Context, id, signal string) error {
	*e.changes = append(*e.changes, "ContainerKill")
	return e.Engine.ContainerKill(ctx, id, signal)
}

func (e watched) ContainerUpdate(ctx context.Context, id string, policy engine.RestartPolicy) error {
	*e.changes = append(*e.changes, "ContainerUpdate")
	return e.Engine.ContainerUpdate(ctx, id, policy)
}

func (e watched) ContainerRemove(ctx context.Context, id string, options engine.RemoveOptions) error {
	*e.changes = append(*e.changes, "ContainerRemove")
	return e.Engine.ContainerRemove(ctx, id, options)
}

func (e watched) VolumeCreate(ctx context.Context, spec engine.VolumeSpec) (engine.Volume, error) {
	*e.changes = append(*e.changes, "VolumeCreate "+spec.Name)
	return e.Engine.VolumeCreate(ctx, spec)
}

func (e watched) VolumeRemove(ctx context.Context, name string) error {
	e.tb.Errorf("VolumeRemove %s: got the request, want none: no procedure removes a volume", name)
	return e.Engine.VolumeRemove(ctx, name)
}

// watch returns the server of a run whose changing requests are kept.
func (w *world) watch(run int) (*Server, *[]string) {
	server := w.direct(run)
	changes := &[]string{}
	server.Engine = watched{Engine: w.server, tb: w.tb, changes: changes}
	return server, changes
}

// same reports whether the stateful service has the one container with
// the identifier and the start time of an inspection that was made
// before.
func (w *world) same(before engine.Container) bool {
	w.tb.Helper()
	listed := w.dbContainers()
	if len(listed) != 1 || listed[0].ID != before.ID {
		return false
	}
	after := w.inspect(before.ID)
	return after.StartedAt.Equal(before.StartedAt) && after.State == before.State
}

// A deployment creates a stateful service that the server does not hold
// from the configuration: its managed volume, its record, and its
// container under the one name of the service, with the labels of the
// project and environment and without those of a release. A second run
// leaves the service as it is.
//
// Spec: DAT-001, DAT-003, DAT-004, DAT-007, DAT-008, DAT-022, DAT-039, REL-023
func TestDeployStateful_FirstCreation(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareDatabaseWorld(t)
	c := renderService(t, dbConfig, dbName, dbImage)
	service := w.database(c)

	// The plan of the creation: the volume is new and empty.
	compared, err := w.direct(1).CompareStateful(t.Context(), service)
	if err != nil {
		t.Fatalf("CompareStateful: got %v, want no error", err)
	}
	if compared.Action != ActionCreate || compared.State != StatefulNotDeployed || compared.Settled() ||
		!slices.Equal(compared.Volumes, []VolumeUse{{Name: dbVolume}}) || compared.Differs != nil {
		t.Errorf("comparison: got %+v, want a creation with the new volume %s", compared, dbVolume)
	}
	if got := w.volumes(); len(got) != 0 || len(w.dbContainers()) != 0 {
		t.Fatalf("after the comparison: got the volumes %v and %d containers, want nothing changed", got, len(w.dbContainers()))
	}

	server, changes := w.watch(2)
	out, err := server.DeployStateful(t.Context(), service)
	if err != nil {
		t.Fatalf("DeployStateful: got %v, want no error", err)
	}
	if out.Action != ActionCreate || out.Result != state.ResultDone || out.State != StatefulNotDeployed || out.Current == nil || !out.Changed {
		t.Fatalf("outcome: got %+v, want the service created and its container current", out)
	}
	// The volume comes before the record, and the record before the
	// container.
	if want := []string{"VolumeCreate " + dbVolume, "ContainerCreate " + dbContainer, "ContainerStart"}; !slices.Equal(*changes, want) {
		t.Errorf("changing requests: got %v, want %v", *changes, want)
	}

	current := w.inspect(out.Current.ID)
	if current.Name != dbContainer || current.State != engine.StateRunning || current.Health != engine.HealthHealthy {
		t.Errorf("container: got the name %q, the state %q and the health %q, want %q, running and healthy", current.Name, current.State, current.Health, dbContainer)
	}
	wantLabels := map[string]string{
		LabelProject: project, LabelEnvironment: environment, LabelService: dbName,
		LabelHash: c.Hash, LabelOperation: operationOf(2),
	}
	if !mapsEqual(current.Labels, wantLabels) {
		t.Errorf("labels of the container: got %v, want %v", current.Labels, wantLabels)
	}
	if current.Image != dbImage {
		t.Errorf("image of the container: got %q, want %q", current.Image, dbImage)
	}
	for _, variable := range current.Environment {
		if variable.Name == "STARSHIFT_RELEASE" || variable.Name == "STARSHIFT_VERSION" {
			t.Errorf("environment: got the variable %s, want none of a release", variable.Name)
		}
	}
	if want := (engine.Mount{Type: engine.MountVolume, Source: dbVolume, Target: dbData}); !slices.Contains(current.Mounts, want) || len(current.Mounts) != 1 {
		t.Errorf("mounts of the container: got %+v, want the volume %s alone: the mount covers the volume path of the image", current.Mounts, dbVolume)
	}

	// The managed volume carries the labels of the project and
	// environment.
	volume, err := w.server.VolumeInspect(t.Context(), dbVolume)
	if err != nil {
		t.Fatalf("VolumeInspect: got %v, want the volume", err)
	}
	if want := map[string]string{LabelProject: project, LabelEnvironment: environment, LabelOperation: operationOf(2), LabelHash: volumeHash(dbVolume), LabelCreated: "2026-12-29T14:30:15Z"}; !mapsEqual(volume.Labels, want) {
		t.Errorf("labels of the volume: got %v, want %v", volume.Labels, want)
	}

	// The record holds the authorised definition and no secret value: the
	// definition has none.
	record, content := w.readDB()
	if record == nil {
		t.Fatal("record: got none, want the record of the service")
	}
	encoded, err := c.Definition.Encode()
	if err != nil {
		t.Fatalf("Encode: got %v, want no error", err)
	}
	if record.Wanted != state.WantedRunning || record.Previous != nil || record.Earlier != nil || record.Returning != nil || record.Updating || record.Replacing ||
		record.Container == nil || record.Container.ID != current.ID || record.Container.Name != dbContainer {
		t.Errorf("record: got %s, want the service wanted running, no previous definition, no open update and the container", content)
	}
	held := record.Current
	if held.Image != dbImage || held.Platform != platform || held.DefinitionHash != c.Hash || compact(held.Definition) != string(encoded) ||
		compact(held.Files) != "[]" || compact(held.Routes) != "[]" || held.Operation != operationOf(2) || held.Operator != operator || held.Time.IsZero() {
		t.Errorf("authorised definition of the record: got %s, want the image by its digest, the platform, the hash, the rendered definition, no files, no routes, the operation, the operator and the time", content)
	}

	// A second run leaves the service as it is.
	again, changes := w.watch(3)
	second, err := again.DeployStateful(t.Context(), service)
	if err != nil || second.Action != ActionNone || second.Result != state.ResultDone || second.State != StatefulRunning || second.Changed || len(*changes) != 0 {
		t.Errorf("second run: got %+v, the requests %v and error %v, want the service left as it is", second, *changes, err)
	}
	if !w.same(current) {
		t.Errorf("container after the second run: got %+v, want the same container, not started again", w.dbContainers())
	}
	settled, err := w.direct(4).CompareStateful(t.Context(), service)
	if err != nil || !settled.Settled() || settled.State != StatefulRunning || settled.Current == nil || settled.Current.ID != current.ID {
		t.Errorf("comparison after the creation: got %+v and error %v, want a settled service with its container", settled, err)
	}
}

// mapsEqual reports whether two maps of strings are equal.
func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if other, held := b[key]; !held || other != value {
			return false
		}
	}
	return true
}

// A volume of the project and environment that exists is reused, and an
// external volume is mounted as it is: it is never created and never
// labelled.
//
// Spec: DAT-007, DAT-022, DAT-023, DAT-039
func TestDeployStateful_ReusesVolumes(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newDatabaseWorld(t)
	w.putVolume(dbVolume, w.managed())
	w.putVolume("legacy_reports", nil)
	const text = dbConfig + "      - {source: legacy_reports, target: /reports, external: true, read_only: true}\n"
	service := w.database(renderService(t, text, dbName, dbImage))

	compared, err := w.direct(1).CompareStateful(t.Context(), service)
	want := []VolumeUse{{Name: "legacy_reports", External: true, Exists: true}, {Name: dbVolume, Exists: true}}
	if err != nil || compared.Action != ActionCreate || !slices.Equal(compared.Volumes, want) {
		t.Fatalf("comparison: got %+v and error %v, want a creation that reuses both volumes", compared, err)
	}
	server, changes := w.watch(2)
	out, err := server.DeployStateful(t.Context(), service)
	if err != nil || out.Result != state.ResultDone || !slices.Equal(out.Volumes, want) {
		t.Fatalf("DeployStateful: got %+v and error %v, want the service created with both volumes reused", out, err)
	}
	if slices.ContainsFunc(*changes, func(change string) bool { return strings.HasPrefix(change, "VolumeCreate") }) {
		t.Errorf("changing requests: got %v, want no volume created", *changes)
	}
	mounts := w.inspect(out.Current.ID).Mounts
	for _, mount := range []engine.Mount{
		{Type: engine.MountVolume, Source: dbVolume, Target: dbData},
		{Type: engine.MountVolume, Source: "legacy_reports", Target: "/reports", ReadOnly: true},
	} {
		if !slices.Contains(mounts, mount) {
			t.Errorf("mounts of the container: got %+v, want %+v among them", mounts, mount)
		}
	}
	external, err := w.server.VolumeInspect(t.Context(), "legacy_reports")
	if err != nil || len(external.Labels) != 0 {
		t.Errorf("external volume: got the labels %v and error %v, want the volume without a label", external.Labels, err)
	}
}

// While a container of a stateful service exists, a deployment does not
// stop, start, replace or reconfigure it, whatever has changed in the
// configuration: the differences are named and not applied.
//
// Spec: DAT-003, DAT-004, DAT-008, REL-023
func TestDeployStateful_LeftAsItIs(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	tests := []struct {
		name   string
		wanted rendered.Container
		// exited lets the process of the container end before the run.
		exited  bool
		state   StatefulState
		differs []string
	}{
		{name: "same_definition", wanted: recorded, state: StatefulRunning},
		{name: "changed_environment", wanted: renderService(t, dbChanged, dbName, dbImage), state: StatefulRunning, differs: []string{DiffersDefinition}},
		{name: "newer_image", wanted: renderService(t, dbConfig, dbName, dbLaterImage), state: StatefulRunning, differs: []string{DiffersImage}},
		{name: "changed_environment_and_newer_image", wanted: renderService(t, dbChanged, dbName, dbLaterImage), state: StatefulRunning, differs: []string{DiffersDefinition, DiffersImage}},
		// A container that does not run is reported and not started.
		{name: "container_has_exited", wanted: recorded, exited: true, state: StatefulDown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			dbServing(recorded)(w)
			record, before := w.readDB()
			if tt.exited {
				if err := w.server.ContainerKill(t.Context(), record.Container.ID, engine.SignalKill); err != nil {
					t.Fatalf("ContainerKill: got %v, want no error", err)
				}
			}
			container := w.inspect(record.Container.ID)
			service := w.database(tt.wanted)

			compared, err := w.direct(1).CompareStateful(t.Context(), service)
			if err != nil || compared.Action != ActionNone || compared.State != tt.state || compared.Left || !compared.Settled() || !slices.Equal(compared.Differs, tt.differs) {
				t.Errorf("comparison: got %+v and error %v, want the service left as it is in the state %s with the differences %v", compared, err, tt.state, tt.differs)
			}
			server, changes := w.watch(2)
			out, err := server.DeployStateful(t.Context(), service)
			if err != nil || out.Action != ActionNone || out.Result != state.ResultDone || out.State != tt.state || out.Left || out.Changed || !slices.Equal(out.Differs, tt.differs) {
				t.Errorf("outcome: got %+v and error %v, want the service left as it is in the state %s with the differences %v", out, err, tt.state, tt.differs)
			}
			if len(*changes) != 0 {
				t.Errorf("changing requests: got %v, want none", *changes)
			}
			if !w.same(container) {
				t.Errorf("container: got %+v, want the same container with the same start time", w.dbContainers())
			}
			if _, after := w.readDB(); !bytes.Equal(before, after) {
				t.Errorf("record:\n got %s\nwant %s", after, before)
			}
		})
	}
}

// A stateful service whose container is gone, and whose record shows no
// open update, is created again from the authorised definition of its
// record, never from the configuration: what differs stays a pending
// change. A leftover of an interrupted creation is removed without being
// started.
//
// Spec: DAT-003, DAT-004, DAT-007, DAT-039, REL-023
func TestDeployStateful_CreatesAgainFromTheRecord(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	changed := renderService(t, dbChanged, dbName, dbLaterImage)
	tests := []struct {
		name  string
		setup func(w *world)
		// cleared is the number of leftovers that the run removes.
		cleared int
	}{
		{name: "container_removed_outside", setup: dbLost(recorded)},
		{name: "first_creation_failed_before", setup: dbMarked(recorded)},
		{name: "creation_interrupted_before_the_start", setup: dbLeftover(recorded, false), cleared: 1},
		{name: "creation_interrupted_after_the_start", setup: dbLeftover(recorded, true), cleared: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			tt.setup(w)
			leftovers := w.dbContainers()
			before, _ := w.readDB()
			service := w.database(changed)

			compared, err := w.direct(1).CompareStateful(t.Context(), service)
			differs := []string{DiffersDefinition, DiffersImage}
			if err != nil || compared.Action != ActionCreateFromRecord || compared.State != StatefulNoContainer || compared.Leftovers != tt.cleared ||
				!slices.Equal(compared.Differs, differs) || !slices.Equal(compared.Volumes, []VolumeUse{{Name: dbVolume, Exists: true}}) {
				t.Errorf("comparison: got %+v and error %v, want a creation from the record with the kept volume and the differences %v", compared, err, differs)
			}
			server, changes := w.watch(2)
			out, err := server.DeployStateful(t.Context(), service)
			if err != nil || out.Action != ActionCreateFromRecord || out.Result != state.ResultDone || out.Cleared != tt.cleared || !slices.Equal(out.Differs, differs) {
				t.Fatalf("outcome: got %+v and error %v, want the container created again from the record", out, err)
			}
			// A leftover is removed, and only the new container is started.
			starts := 0
			for _, change := range *changes {
				if change == "ContainerStart" {
					starts++
				}
			}
			if starts != 1 {
				t.Errorf("changing requests: got %v, want one start", *changes)
			}
			for _, leftover := range leftovers {
				if leftover.ID == out.Current.ID {
					t.Errorf("current container: got the leftover %s, want a new container", leftover.ID)
				}
			}
			current := w.inspect(out.Current.ID)
			if current.Image != dbImage || current.Labels[LabelHash] != recorded.Hash || len(w.dbContainers()) != 1 {
				t.Errorf("new container: got the image %q and the hash %q among %d containers, want the recorded image %q and hash %q alone",
					current.Image, current.Labels[LabelHash], len(w.dbContainers()), dbImage, recorded.Hash)
			}
			for _, variable := range current.Environment {
				if variable.Name == "POSTGRES_DB" {
					t.Errorf("environment of the new container: got the variable POSTGRES_DB of the configuration, want the recorded definition")
				}
			}
			if want := (engine.Mount{Type: engine.MountVolume, Source: dbVolume, Target: dbData}); !slices.Contains(current.Mounts, want) {
				t.Errorf("mounts of the new container: got %+v, want the kept volume", current.Mounts)
			}
			// The authorised definition is unchanged, and the record names
			// the new container.
			after, content := w.readDB()
			beforeDefinition, _ := before.Current.MarshalJSON()
			afterDefinition, _ := after.Current.MarshalJSON()
			if !bytes.Equal(beforeDefinition, afterDefinition) || after.Container == nil || after.Container.ID != current.ID || after.Replacing || after.Updating {
				t.Errorf("record: got %s, want the unchanged definition and the new container", content)
			}
		})
	}
}

// A creation whose container does not become ready leaves no container:
// the container is removed and its log tail kept, the record and the
// volume stay, and the message names the two commands that create the
// container and warns of partly initialised data. A deployment that runs
// again creates the container from the record.
//
// Spec: DAT-007, DAT-039, REL-023
func TestDeployStateful_CreationFails(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name    string
		process model.Process
		code    exit.Code
		// within states that the failure is found before the readiness
		// timeout.
		within bool
	}{
		{name: "exits_during_its_start", process: model.Process{Exit: &model.Exit{Code: 1}, Output: []string{"database cannot start"}}, code: exit.RolloutNotReady, within: true},
		{name: "never_becomes_ready", process: model.Process{Health: engine.HealthStarting, Output: []string{"database recovers"}}, code: exit.RolloutNotReady},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			const broken = "registry.example.com/library/postgres@sha256:7777777777777777777777777777777777777777777777777777777777777777"
			w.server.AddImage(model.Image{Volumes: []string{dbData}, Process: tt.process}, broken)
			service := w.database(renderService(t, dbConfig, dbName, broken))

			var out StatefulOutcome
			var err error
			took := w.elapsed(func() { out, err = w.direct(1).DeployStateful(t.Context(), service) })
			failure := structured(t, err)
			if failure.Class != exit.Failed || failure.Code != tt.code || out.Result != state.ResultFailed || out.Action != ActionCreate {
				t.Fatalf("failure: got the class %d and the code %s with the outcome %+v, want the class 1 and the code %s", failure.Class, failure.Code, out, tt.code)
			}
			if tt.within != (took < readyTimeout) {
				t.Errorf("time of the creation: got %s, want it below the readiness timeout: %t", took, tt.within)
			}
			var commands []string
			for _, next := range failure.Next {
				commands = append(commands, next.Command)
			}
			for _, want := range []string{"starshift service start db", "starshift service update db", "starshift logs db --kept"} {
				if !slices.Contains(commands, want) {
					t.Errorf("next actions: got %v, want %q among them", commands, want)
				}
			}
			if !strings.Contains(failure.Observed, "partly initialised data") || !strings.Contains(failure.Observed, out.KeptLogs[0]) {
				t.Errorf("observed state: got %q, want the kept log tail %q and the warning of partly initialised data", failure.Observed, out.KeptLogs)
			}
			// The container is removed, and the record and the volume
			// stay: the record carries the mark and shows no open update.
			record, content := w.readDB()
			if len(w.dbContainers()) != 0 || record == nil || !record.Replacing || record.Updating || record.Container != nil || !slices.Contains(w.volumes(), dbVolume) {
				t.Errorf("after the failure: got %d containers, the record %s and the volumes %v, want no container, the record with the mark and the volume", len(w.dbContainers()), content, w.volumes())
			}
			if _, tail := w.tail(); !bytes.Contains(tail, []byte(tt.process.Output[0])) {
				t.Errorf("kept log tail: got %q, want the output of the container", tail)
			}

			// The next deployment creates the container from the record:
			// the image of the record is ready now.
			w.server.AddImage(model.Image{Volumes: []string{dbData}, Process: model.Process{Health: engine.HealthHealthy, HealthAfter: healthyAfter}}, broken)
			compared, err := w.direct(2).CompareStateful(t.Context(), w.database(renderService(t, dbChanged, dbName, dbLaterImage)))
			if err != nil || compared.Action != ActionCreateFromRecord {
				t.Fatalf("comparison after the failure: got %+v and error %v, want a creation from the record", compared, err)
			}
			again, err := w.direct(3).DeployStateful(t.Context(), w.database(renderService(t, dbChanged, dbName, dbLaterImage)))
			if err != nil || again.Action != ActionCreateFromRecord || again.Result != state.ResultDone || w.inspect(again.Current.ID).Image != broken {
				t.Errorf("second run: got %+v and error %v, want the container created from the record", again, err)
			}
		})
	}
}

// A service that is stopped on purpose gets no container. Where its kept
// container still runs after an interrupted stop, the stop is completed:
// the container is stopped and kept. A service whose record shows an open
// update is left as it is, with every container that the update left, and
// holds back the services that need it.
//
// Spec: DAT-007, DAT-008, REL-023
func TestDeployStateful_StoppedAndUpdating(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	changed := renderService(t, dbChanged, dbName, dbLaterImage)
	updatingWithContainer := func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(recorded)
		record.Updating = true
		w.dbCreated(record, true)
		w.putDB(record)
	}
	stoppedWithoutContainer := func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(recorded)
		record.Wanted, record.Replacing = state.WantedStopped, false
		w.putDB(record)
	}
	removal := func(w *world) {
		w.putVolume(dbVolume, w.managed())
		record := w.dbRecord(recorded)
		record.Wanted, record.Replacing = state.WantedRemoved, false
		w.putDB(record)
	}
	tests := []struct {
		name    string
		setup   func(w *world)
		action  Action
		state   StatefulState
		result  string
		left    bool
		changes []string
		// containers and running are the containers of the service after
		// the run, and those of them that run.
		containers, running int
	}{
		{name: "stopped", setup: dbStopped(recorded, false), action: ActionNone, state: StatefulStopped, result: state.ResultStopped, containers: 1},
		{name: "stopped_without_a_container", setup: stoppedWithoutContainer, action: ActionNone, state: StatefulStopped, result: state.ResultStopped},
		{
			name: "stop_interrupted", setup: dbStopped(recorded, true), action: ActionStop, state: StatefulStopped, result: state.ResultStopped,
			changes: []string{"ContainerUpdate", "ContainerKill"}, containers: 1,
		},
		{name: "update_open", setup: dbUpdating(recorded), action: ActionNone, state: StatefulUpdateInterrupted, result: state.ResultDone, left: true},
		{
			// The old container of an interrupted update may still run.
			// It is not removed.
			name: "update_open_with_a_container", setup: updatingWithContainer, action: ActionNone, state: StatefulUpdateInterrupted, result: state.ResultDone, left: true,
			containers: 1, running: 1,
		},
		{name: "removal_interrupted", setup: removal, action: ActionNone, state: StatefulRemoval, result: state.ResultDone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			tt.setup(w)
			_, before := w.readDB()
			service := w.database(changed)

			compared, err := w.direct(1).CompareStateful(t.Context(), service)
			if err != nil || compared.Action != tt.action || compared.State != tt.state || compared.Left != tt.left || compared.Settled() != (tt.action == ActionNone) {
				t.Errorf("comparison: got %+v and error %v, want the action %s in the state %s", compared, err, tt.action, tt.state)
			}
			server, changes := w.watch(2)
			out, err := server.DeployStateful(t.Context(), service)
			if err != nil || out.Action != tt.action || out.State != tt.state || out.Result != tt.result || out.Left != tt.left {
				t.Errorf("outcome: got %+v and error %v, want the action %s, the state %s and the result %s", out, err, tt.action, tt.state, tt.result)
			}
			if !slices.Equal(*changes, tt.changes) {
				t.Errorf("changing requests: got %v, want %v", *changes, tt.changes)
			}
			running := 0
			for _, c := range w.dbContainers() {
				if c.State == engine.StateRunning {
					running++
				}
			}
			if len(w.dbContainers()) != tt.containers || running != tt.running {
				t.Errorf("containers: got %d, of which %d run, want %d, of which %d run", len(w.dbContainers()), running, tt.containers, tt.running)
			}
			if _, after := w.readDB(); !bytes.Equal(before, after) {
				t.Errorf("record:\n got %s\nwant %s", after, before)
			}
		})
	}
}

// A record that cannot be read, or that is missing while a container of
// the service exists, lets no command create, replace or remove the
// container. A deployment that would have to create one ends with the
// error that names the file; one that finds a container leaves it
// untouched.
//
// Spec: DAT-004
func TestDeployStateful_RecordMissingOrUnreadable(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	t.Run("unreadable_without_a_container", func(t *testing.T) {
		t.Parallel()
		w := newDatabaseWorld(t)
		w.server.Files().WriteFile(t, w.dbFile(), []byte(`{"format": 1, "service": "d`))
		for run, procedure := range []func(*Server) error{
			func(s *Server) error { _, err := s.CompareStateful(t.Context(), w.database(recorded)); return err },
			func(s *Server) error { _, err := s.DeployStateful(t.Context(), w.database(recorded)); return err },
		} {
			server, changes := w.watch(run + 1)
			err := procedure(server)
			var unreadable *state.UnreadableError
			if !errors.As(err, &unreadable) || unreadable.File != w.dbFile() || unreadable.Kind != state.KindStateful || len(unreadable.Repair()) == 0 {
				t.Errorf("error: got %v, want an UnreadableError that names %s and its repair", err, w.dbFile())
			}
			if len(*changes) != 0 || len(w.dbContainers()) != 0 || len(w.volumes()) != 0 {
				t.Errorf("after the refusal: got the requests %v, %d containers and the volumes %v, want nothing created", *changes, len(w.dbContainers()), w.volumes())
			}
		}
	})
	for name, content := range map[string][]byte{"missing_with_a_container": nil, "unreadable_with_a_container": []byte("{}\n")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			w.putVolume(dbVolume, w.managed())
			container := w.inspect(w.dbCreated(w.dbRecord(recorded), true).ID)
			if content != nil {
				w.server.Files().WriteFile(t, w.dbFile(), content)
			}
			compared, err := w.direct(1).CompareStateful(t.Context(), w.database(recorded))
			if err != nil || compared.Action != ActionNone || compared.State != StatefulRecordMissing || compared.Leftovers != 0 {
				t.Errorf("comparison: got %+v and error %v, want the service left as it is with its record missing", compared, err)
			}
			server, changes := w.watch(2)
			out, err := server.DeployStateful(t.Context(), w.database(recorded))
			if err != nil || out.Action != ActionNone || out.State != StatefulRecordMissing || out.Changed || len(*changes) != 0 || !w.same(container) {
				t.Errorf("outcome: got %+v, the requests %v and error %v, want the container untouched", out, *changes, err)
			}
		})
	}
}

// The checks before a creation refuse it with nothing created: in the
// comparison of the preflight phase with exit class 4, and in the
// procedure, which makes them again, with exit class 1.
//
// Spec: DAT-007, DAT-008, DAT-023, DAT-025, DAT-027, DAT-028
func TestDeployStateful_ChecksRefuse(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	const withExternal = dbConfig + "      - {source: legacy_reports, target: /reports, external: true}\n"
	// writer starts a container of another project that mounts the volume
	// of the service.
	writer := func(readOnly bool) func(w *world) {
		return func(w *world) {
			w.putVolume(dbVolume, w.managed())
			spec := engine.ContainerSpec{
				Name: "backup", Image: plainImage,
				Mounts: []engine.Mount{{Type: engine.MountVolume, Source: dbVolume, Target: "/data", ReadOnly: readOnly}},
			}
			id, err := w.server.ContainerCreate(context.Background(), spec)
			if err != nil {
				w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
			}
			if err := w.server.ContainerStart(context.Background(), id); err != nil {
				w.tb.Fatalf("ContainerStart: got %v, want no error", err)
			}
		}
	}
	tests := []struct {
		name   string
		setup  func(w *world)
		wanted rendered.Container
		// code is the code of the refusal, or empty for a creation that
		// the checks allow.
		code exit.Code
		// cause are parts of the cause of the refusal.
		cause []string
	}{
		{
			name: "external_volume_missing", setup: func(*world) {}, wanted: renderService(t, withExternal, dbName, dbImage),
			code: exit.VolumeMissing, cause: []string{`"legacy_reports"`, serverName},
		},
		{
			// The record names a volume that no longer exists.
			name: "volume_of_the_record_missing", setup: func(w *world) { w.putDB(w.dbRecord(recorded)) }, wanted: recorded,
			code: exit.VolumeMissing, cause: []string{`"` + dbVolume + `"`, "the record of the service names"},
		},
		{
			name: "volume_without_labels", setup: func(w *world) { w.putVolume(dbVolume, nil) }, wanted: recorded,
			code: exit.NameCollision, cause: []string{`"` + dbVolume + `"`, "carries no labels of starshift", "external: true"},
		},
		{
			name: "volume_of_another_environment", wanted: recorded,
			setup: func(w *world) {
				w.putVolume(dbVolume, map[string]string{LabelProject: project, LabelEnvironment: "staging"})
			},
			code: exit.NameCollision, cause: []string{`"` + dbVolume + `"`, `the project "shop" and the environment "staging"`, `the project "shop" and the environment "production"`},
		},
		{
			name: "container_name_held_by_another_object", wanted: recorded,
			setup: func(w *world) {
				if _, err := w.server.ContainerCreate(context.Background(), engine.ContainerSpec{Name: dbContainer, Image: plainImage}); err != nil {
					w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
				}
			},
			code: exit.NameCollision, cause: []string{`"` + dbContainer + `"`},
		},
		{
			name: "another_container_writes_to_the_volume", setup: writer(false), wanted: recorded,
			code: exit.MountInUse, cause: []string{`"backup"`, `"` + dbVolume + `"`},
		},
		{name: "another_container_reads_the_volume", setup: writer(true), wanted: recorded},
		{
			name: "service_exists_as_an_application_service", wanted: recorded,
			setup: func(w *world) {
				w.putService(dbName, state.WantedRunning, oldRelease, w.containerOf(dbName, oldDefinition(), true), false)
			},
			code: exit.ServiceKindChanged, cause: []string{"application service"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			tt.setup(w)
			_, record := w.readDB()
			all := func() int {
				listed, err := w.server.ContainerList(t.Context(), nil)
				if err != nil {
					t.Fatalf("ContainerList: got %v, want no error", err)
				}
				return len(listed)
			}
			volumes, containers := w.volumes(), all()
			service := w.database(tt.wanted)

			_, err := w.direct(1).CompareStateful(t.Context(), service)
			if tt.code == "" {
				if err != nil {
					t.Fatalf("CompareStateful: got %v, want no refusal", err)
				}
				out, err := w.direct(2).DeployStateful(t.Context(), service)
				if err != nil || out.Result != state.ResultDone {
					t.Errorf("DeployStateful: got %+v and error %v, want the service created", out, err)
				}
				return
			}
			refusal := structured(t, err)
			if refusal.Class != exit.Refused || refusal.Code != tt.code || !strings.Contains(refusal.Observed, "nothing was changed") {
				t.Errorf("refusal of the comparison: got the class %d, the code %s and the observed state %q, want the class 4 and the code %s with nothing changed", refusal.Class, refusal.Code, refusal.Observed, tt.code)
			}
			for _, part := range tt.cause {
				if !strings.Contains(refusal.Cause, part) {
					t.Errorf("cause of the refusal: got %q, want %q in it", refusal.Cause, part)
				}
			}

			server, changes := w.watch(2)
			out, err := server.DeployStateful(t.Context(), service)
			failure := structured(t, err)
			if failure.Class != exit.Failed || failure.Code != tt.code || out.Result != state.ResultFailed {
				t.Errorf("failure of the procedure: got the class %d and the code %s with the outcome %+v, want the class 1 and the code %s", failure.Class, failure.Code, out, tt.code)
			}
			// Nothing was created: no container, no volume and no record.
			if slices.ContainsFunc(*changes, func(change string) bool { return change != "ContainerCreate "+dbContainer }) {
				t.Errorf("changing requests: got %v, want none that was carried out", *changes)
			}
			_, after := w.readDB()
			if !slices.Equal(w.volumes(), volumes) || all() != containers || !bytes.Equal(record, after) {
				t.Errorf("after the refusal: got the volumes %v, %d containers and the record %s, want the volumes %v, %d containers and the record %s",
					w.volumes(), all(), after, volumes, containers, record)
			}
		})
	}
}

// What a deployment does for a stateful service follows from its record
// and its containers alone.
//
// Spec: DAT-007, DAT-008
func TestStatefulDecide(t *testing.T) {
	container := &state.Container{ID: "c1", Name: dbContainer}
	record := func(wanted string, updating bool) *state.Stateful {
		return &state.Stateful{Wanted: wanted, Updating: updating, Container: container}
	}
	listed := func(s engine.State) *engine.ContainerSummary { return &engine.ContainerSummary{ID: "c1", State: s} }
	other := []engine.ContainerSummary{{ID: "c2"}}
	unreadable := &state.UnreadableError{File: "stateful/db.json", Kind: state.KindStateful, Reason: "no JSON"}
	tests := []struct {
		name string
		obs  statefulObservation
		want statefulDecision
		err  bool
	}{
		{name: "nothing", want: statefulDecision{action: ActionCreate, state: StatefulNotDeployed}},
		{name: "container_without_a_record", obs: statefulObservation{others: other}, want: statefulDecision{action: ActionNone, state: StatefulRecordMissing}},
		{name: "unreadable_record_and_a_container", obs: statefulObservation{unreadable: unreadable, others: other}, want: statefulDecision{action: ActionNone, state: StatefulRecordMissing}},
		{name: "unreadable_record_alone", obs: statefulObservation{unreadable: unreadable}, err: true},
		{name: "running", obs: statefulObservation{record: record(state.WantedRunning, false), current: listed(engine.StateRunning)}, want: statefulDecision{action: ActionNone, state: StatefulRunning, clears: true}},
		{name: "exited", obs: statefulObservation{record: record(state.WantedRunning, false), current: listed(engine.StateExited)}, want: statefulDecision{action: ActionNone, state: StatefulDown, clears: true}},
		{name: "created", obs: statefulObservation{record: record(state.WantedRunning, false), current: listed(engine.StateCreated)}, want: statefulDecision{action: ActionNone, state: StatefulDown, clears: true}},
		{name: "no_container", obs: statefulObservation{record: record(state.WantedRunning, false)}, want: statefulDecision{action: ActionCreateFromRecord, state: StatefulNoContainer, clears: true}},
		{name: "no_current_container_and_a_leftover", obs: statefulObservation{record: record(state.WantedRunning, false), others: other}, want: statefulDecision{action: ActionCreateFromRecord, state: StatefulNoContainer, clears: true}},
		{name: "update_open", obs: statefulObservation{record: record(state.WantedRunning, true)}, want: statefulDecision{action: ActionNone, state: StatefulUpdateInterrupted, left: true}},
		{name: "update_open_and_stopped", obs: statefulObservation{record: record(state.WantedStopped, true), others: other}, want: statefulDecision{action: ActionNone, state: StatefulUpdateInterrupted, left: true}},
		{name: "stopped", obs: statefulObservation{record: record(state.WantedStopped, false), current: listed(engine.StateExited)}, want: statefulDecision{action: ActionNone, state: StatefulStopped, clears: true}},
		{name: "stopped_and_running", obs: statefulObservation{record: record(state.WantedStopped, false), current: listed(engine.StateRunning)}, want: statefulDecision{action: ActionStop, state: StatefulStopped, clears: true}},
		{name: "stopped_and_restarting", obs: statefulObservation{record: record(state.WantedStopped, false), current: listed(engine.StateRestarting)}, want: statefulDecision{action: ActionStop, state: StatefulStopped, clears: true}},
		{name: "stopped_without_a_container", obs: statefulObservation{record: record(state.WantedStopped, false)}, want: statefulDecision{action: ActionNone, state: StatefulStopped, clears: true}},
		{name: "removed", obs: statefulObservation{record: record(state.WantedRemoved, false), others: other}, want: statefulDecision{action: ActionNone, state: StatefulRemoval}},
	}
	target := Target{Name: dbName}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.obs.decide(target, serverName)
			if (err != nil) != tt.err || got != tt.want {
				t.Errorf("decide: got %+v and error %v, want %+v and an error: %t", got, err, tt.want, tt.err)
			}
		})
	}
}

// The differences between the configuration and a record: the image, and
// everything else of the definition. A recorded hash of an earlier scheme
// is not compared as it is.
//
// Spec: DAT-004, REL-002
func TestDifferences(t *testing.T) {
	recorded := renderService(t, dbConfig, dbName, dbImage)
	w := &world{tb: t, namespace: namespace(t)}
	current := w.dbRecord(recorded).Current
	earlierScheme := current
	earlierScheme.DefinitionHash = "0:" + strings.Repeat("a", 64)
	unreadable := current
	unreadable.Definition = []byte(`[]`)
	tests := []struct {
		name    string
		wanted  rendered.Container
		current state.Definition
		want    []string
	}{
		{name: "equal", wanted: recorded, current: current},
		{name: "environment", wanted: renderService(t, dbChanged, dbName, dbImage), current: current, want: []string{DiffersDefinition}},
		{name: "image", wanted: renderService(t, dbConfig, dbName, dbLaterImage), current: current, want: []string{DiffersImage}},
		{name: "both", wanted: renderService(t, dbChanged, dbName, dbLaterImage), current: current, want: []string{DiffersDefinition, DiffersImage}},
		{name: "hash_of_an_earlier_scheme", wanted: recorded, current: earlierScheme},
		{name: "definition_that_cannot_be_read_with_the_same_hash", wanted: recorded, current: unreadable},
		{name: "definition_that_cannot_be_read_with_another_hash", wanted: renderService(t, dbChanged, dbName, dbImage), current: unreadable, want: []string{DiffersDefinition}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := differences(w.database(tt.wanted), tt.current); !slices.Equal(got, tt.want) {
				t.Errorf("differences: got %v, want %v", got, tt.want)
			}
		})
	}
}

// The wanted state of a stateful service is checked before anything
// reaches a server.
func TestStatefulService_Validate(t *testing.T) {
	recorded := renderService(t, dbConfig, dbName, dbImage)
	w := &world{tb: t, namespace: namespace(t)}
	server := &Server{Name: serverName}
	if err := w.database(recorded).validate(server); err != nil {
		t.Fatalf("validate: got %v, want a valid service", err)
	}
	application := renderService(t, strings.Replace(dbConfig, "    stateful: true\n", "    replacement: stop-first\n", 1), dbName, dbImage)
	search := renderService(t, dbConfig+"  search:\n    stateful: true\n    image: \"search:9\"\n", "search", dbImage)
	tests := map[string]func(s *StatefulService){
		"name":                 func(s *StatefulService) { s.Name = "DB" },
		"application_service":  func(s *StatefulService) { s.Container = application },
		"another_service":      func(s *StatefulService) { s.Container = search },
		"another_project":      func(s *StatefulService) { s.Container.Project = "blog" },
		"another_environment":  func(s *StatefulService) { s.Container.Environment = "staging" },
		"another_server":       func(s *StatefulService) { s.Container.Server = "db2" },
		"release":              func(s *StatefulService) { s.Container.Release = newRelease },
		"version":              func(s *StatefulService) { s.Container.Version = version },
		"image_without_digest": func(s *StatefulService) { s.Container.Image = "postgres:17" },
		"image_of_another_digest": func(s *StatefulService) {
			s.Container.Image = dbLaterImage
		},
		"files_no_json":      func(s *StatefulService) { s.Files = []byte("{") },
		"routes_no_json":     func(s *StatefulService) { s.Routes = []byte("{") },
		"no_restart_policy":  func(s *StatefulService) { s.Container.Definition.Restart.Policy = "" },
		"no_stop_timeout":    func(s *StatefulService) { s.Container.Definition.Stop.Timeout = 0 },
		"no_readiness_check": func(s *StatefulService) { s.Container.Readiness = rendered.Readiness{} },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			service := w.database(recorded)
			change(&service)
			var invalid *InputError
			if err := service.validate(server); !errors.As(err, &invalid) {
				t.Errorf("validate: got %v, want an InputError", err)
			}
			// Nothing reaches a server for such a service.
			if _, err := (&Server{Name: serverName}).DeployStateful(t.Context(), service); err == nil {
				t.Errorf("DeployStateful: got no error, want one")
			}
		})
	}
	// A definition whose environment refers to a secret is valid: the
	// value is no part of the definition.
	sealed := renderService(t, "secrets:\n  token: {environment: SHOP_TOKEN}\n"+dbConfig+"    environment:\n      POSTGRES_PASSWORD: {secret: token}\n", dbName, dbImage)
	if err := w.database(sealed).validate(server); err != nil {
		t.Errorf("validate of a definition with a secret: got %v, want no error", err)
	}
}

// The record of a first creation that could not be read again is refused
// before anything is created.
//
// Spec: DAT-004
func TestDeployStateful_RecordTooLarge(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newDatabaseWorld(t)
	service := w.database(renderService(t, dbConfig, dbName, dbImage))
	service.Files = []byte(`["` + strings.Repeat("x", script.MaxFile) + `"]`)
	_, err := w.direct(1).CompareStateful(t.Context(), service)
	if refusal := structured(t, err); refusal.Class != exit.Refused || refusal.Code != exit.StateRecordTooLarge {
		t.Errorf("refusal of the comparison: got the class %d and the code %s, want the class 4 and the code %s", refusal.Class, refusal.Code, exit.StateRecordTooLarge)
	}
	server, changes := w.watch(2)
	_, err = server.DeployStateful(t.Context(), service)
	if failure := structured(t, err); failure.Class != exit.Failed || failure.Code != exit.StateRecordTooLarge {
		t.Errorf("failure of the procedure: got the class %d and the code %s, want the class 1 and the code %s", failure.Class, failure.Code, exit.StateRecordTooLarge)
	}
	if record, _ := w.readDB(); record != nil || len(*changes) != 0 || len(w.volumes()) != 0 {
		t.Errorf("after the refusal: got the record %+v, the requests %v and the volumes %v, want nothing written and nothing created", record, *changes, w.volumes())
	}
}

// The name of the container of a stateful service is the same for every
// creation.
//
// Spec: DAT-001
func TestStatefulName(t *testing.T) {
	if got := statefulName(Target{Namespace: namespace(t), Name: dbName}); got != dbContainer {
		t.Errorf("statefulName: got %q, want %q", got, dbContainer)
	}
}

// When the work of the invocation ends, nothing is begun for a stateful
// service any more, and a creation under the mark is completed, so that
// no service is left being replaced. The new container of a service whose
// container was lost is removed where it is not yet current.
//
// Spec: REL-033, CLI-032, DAT-007
func TestDeployStateful_WorkEnds(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	t.Run("before_a_first_creation", func(t *testing.T) {
		t.Parallel()
		w := newDatabaseWorld(t)
		ctx, end := context.WithCancelCause(t.Context())
		end(interrupt())
		server, changes := w.watch(1)
		out, err := server.DeployStateful(ctx, w.database(recorded))
		failure := structured(t, err)
		if failure.Code != exit.InterruptedSignal || failure.Class != exit.Interrupted || failure.Scope.Phase != phasePrepare || out.Result != state.ResultFailed {
			t.Errorf("error: got %+v with the outcome %+v, want the interruption by a signal in the prepare phase", failure, out)
		}
		if record, _ := w.readDB(); record != nil || len(*changes) != 0 || len(w.volumes()) != 0 {
			t.Errorf("after the end of the work: got the record %+v, the requests %v and the volumes %v, want nothing changed", record, *changes, w.volumes())
		}
	})
	t.Run("during_a_first_creation", func(t *testing.T) {
		t.Parallel()
		w := newDatabaseWorld(t)
		// The work ends while the new container waits for its readiness.
		ctx, eng := endingAt(t, w.server, "ContainerInspect", 1, terminate())
		server := w.direct(1)
		server.Engine = eng
		out, err := server.DeployStateful(ctx, w.database(recorded))
		if err != nil || out.Result != state.ResultDone || halted(ctx) == nil {
			t.Fatalf("DeployStateful: got %+v and error %v, want the creation completed after the work ended", out, err)
		}
		record, content := w.readDB()
		if record == nil || record.Replacing || record.Container == nil || w.inspect(record.Container.ID).State != engine.StateRunning {
			t.Errorf("record: got %s, want the new container current and no mark", content)
		}
	})
	t.Run("during_the_creation_of_a_lost_container", func(t *testing.T) {
		t.Parallel()
		w := newDatabaseWorld(t)
		dbLost(recorded)(w)
		_, before := w.readDB()
		ctx, eng := endingAt(t, w.server, "ContainerInspect", 1, limit())
		server := w.direct(1)
		server.Engine = eng
		out, err := server.DeployStateful(ctx, w.database(recorded))
		failure := structured(t, err)
		if failure.Code != exit.TimeoutInvocation || failure.Class != exit.Failed || out.Result != state.ResultFailed {
			t.Errorf("error: got %+v with the outcome %+v, want the limit of --timeout with exit class 1", failure, out)
		}
		// The new container is removed, and the record is as it was.
		if _, after := w.readDB(); len(w.dbContainers()) != 0 || !bytes.Equal(before, after) {
			t.Errorf("after the end of the work: got %d containers and the record %s, want no container and the unchanged record", len(w.dbContainers()), after)
		}
		again, err := w.direct(2).DeployStateful(t.Context(), w.database(recorded))
		if err != nil || again.Action != ActionCreateFromRecord || again.Result != state.ResultDone {
			t.Errorf("second run: got %+v and error %v, want the container created again from the record", again, err)
		}
	})
}
