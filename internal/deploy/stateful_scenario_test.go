package deploy

import (
	"context"
	"strings"
	"testing"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The fault-injection scenarios of the procedure of a stateful service
// (plan 0002, "Fault injection"; docs/design/design.md, section 5.4): the
// procedure from each starting state that applies to it. As for the
// procedures of an application service, a scenario that begins with a
// service as an uninterrupted run left it, or with nothing, runs with
// every kind of interruption at every boundary, and one that begins with
// what an interrupted run left runs with the sample or without an
// interruption. The creation from the record of a container that was lost
// runs with the sample as well: its boundaries are those of a first
// creation without the volume and the record. The flag -full runs the
// complete matrix.

// The boundaries of the procedure, as the run without an interruption
// shows them.
const (
	// observeDB lists the containers of the service and reads its record.
	observeDB = "ContainerList state-read"
	// checkDB reads the containers and the volumes of the server for the
	// checks of a creation: the name of the container, the volumes, and
	// another writer to them.
	checkDB = "ContainerList VolumeList ContainerList"
	// createDB creates the container, starts it, waits until it is ready
	// and makes it current.
	createDB = "ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write"
)

// deployDB returns the procedure DeployStateful for a definition.
func deployDB(c rendered.Container) func(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		out, err := s.DeployStateful(ctx, w.database(c))
		return out.Outcome, err
	}
}

// Spec: DAT-007, DAT-008, DAT-022, DAT-039, REL-023, STA-020, STA-021, SVC-025
func TestScenario_Stateful(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	// The configuration has changed since the service was created: another
	// image and a further variable. No starting state with a record lets a
	// run apply it.
	changed := renderService(t, dbChanged, dbName, dbLaterImage)
	tests := []struct {
		name  string
		world func(tb testing.TB) *world
		setup func(w *world)
		// wanted is the definition of the configuration.
		wanted rendered.Container
		kinds  []fault.Kind
		// want are the boundaries of the run without an interruption.
		want string
	}{
		{
			// A first creation on a server that holds nothing of the
			// project and environment: the volume is created, the record
			// is written with the mark, and the container is created from
			// it and made current.
			name: "no_service", world: newBareDatabaseWorld, setup: func(*world) {}, wanted: recorded,
			want: observeDB + " state-read " + checkDB + " VolumeCreate state-mkdir state-write " + createDB,
		},
		{
			name: "existing_service_with_the_same_definition", world: newDatabaseWorld, setup: dbServing(recorded), wanted: recorded,
			want: observeDB,
		},
		{
			// Invariant 7: the service is left as it is, whatever the
			// configuration says now.
			name: "existing_service_with_another_definition", world: newDatabaseWorld, setup: dbServing(recorded), wanted: changed,
			want: observeDB,
		},
		{
			name: "volume_without_a_container", world: newDatabaseWorld, setup: dbVolumeOnly, wanted: recorded, kinds: sample(),
			want: observeDB + " state-read " + checkDB + " state-mkdir state-write " + createDB,
		},
		{
			// The creation continues from the record, never from the
			// configuration.
			name: "creation_interrupted_after_its_record", world: newDatabaseWorld, setup: dbMarked(recorded), wanted: changed, kinds: sample(),
			want: observeDB + " " + checkDB + " " + createDB,
		},
		{
			name: "creation_interrupted_before_the_start", world: newDatabaseWorld, setup: dbLeftover(recorded, false), wanted: changed, kinds: reference(),
			want: observeDB + " ContainerLogs ContainerRemove " + checkDB + " " + createDB,
		},
		{
			name: "creation_interrupted_before_the_container_was_current", world: newDatabaseWorld, setup: dbLeftover(recorded, true), wanted: changed, kinds: sample(),
			want: observeDB + " " + clearSteps + " " + checkDB + " " + createDB,
		},
		{
			// A container that was lost is created again from the record.
			name: "container_lost", world: newDatabaseWorld, setup: dbLost(recorded), wanted: changed, kinds: sample(),
			want: observeDB + " " + checkDB + " " + createDB,
		},
		{
			name: "stopped_service", world: newDatabaseWorld, setup: dbStopped(recorded, false), wanted: changed, kinds: reference(),
			want: observeDB,
		},
		{
			// The stop that the record states is completed, and nothing is
			// created.
			name: "stop_interrupted", world: newDatabaseWorld, setup: dbStopped(recorded, true), wanted: changed, kinds: sample(),
			want: observeDB + " ContainerInspect ContainerUpdate ContainerKill ContainerWait",
		},
		{
			// A service with an open update is left as it is: its mark is
			// there before and after the run.
			name: "update_open", world: newDatabaseWorld, setup: dbUpdating(recorded), wanted: changed,
			want: observeDB,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenarioIn(tt.world, tt.setup, deployDB(tt.wanted)), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// The wrong variants of the procedure of a stateful service. Each makes
// one mistake, and the helper of the scenarios must find it.
const (
	// wrongUpdate writes the definition of the configuration over the
	// authorised one, as an update does, without the option of one.
	wrongUpdate = "update_without_the_option"
	// wrongVolume removes the volume of a service that it creates again.
	wrongVolume = "volume_removed"
	// wrongOpenUpdate creates the container of a service whose update is
	// open.
	wrongOpenUpdate = "creation_while_an_update_is_open"
	// wrongMark leaves the mark of a creation: the new container is never
	// made current.
	wrongMark = "mark_of_a_creation_left"
)

// wrongDB returns a procedure of a stateful service with one mistake. It
// is the procedure of this package up to the mistake.
func wrongDB(mistake string, wanted rendered.Container) func(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		service := w.database(wanted)
		r, err := s.begun(service)
		if err != nil {
			return Outcome{}, err
		}
		obs, err := r.observeStateful(ctx)
		if err != nil {
			return r.out, err
		}
		switch mistake {
		case wrongUpdate:
			// The record takes the definition of the configuration, and a
			// container of it replaces the current one.
			current, err := service.authorised(s.Operation, s.now())
			if err != nil {
				return r.out, err
			}
			changed := *obs.record
			changed.Current, changed.Container, changed.Replacing = current, nil, true
			if err := r.writeStateful(ctx, obs, changed); err != nil {
				return r.out, err
			}
			if err := r.retire(ctx, subjectOf(*obs.current)); err != nil {
				return r.out, err
			}
		case wrongVolume:
			if err := r.allowed(ctx, stepVolume); err != nil {
				return r.out, err
			}
			if err := s.Engine.VolumeRemove(ctx, dbVolume); err != nil {
				return r.out, r.unknown(stepVolume, err)
			}
			if err := r.provide(ctx, []string{dbVolume}); err != nil {
				return r.out, err
			}
		case wrongOpenUpdate, wrongMark:
		}
		definition, err := r.recorded(obs.file, obs.record.Current, StatefulService{})
		if err != nil {
			return r.out, err
		}
		container, err := r.createNamed(ctx, definition, statefulName(r.target), "")
		if err != nil || mistake == wrongMark {
			return r.out, err
		}
		promoted := *obs.record
		promoted.Container, promoted.Replacing, promoted.Updating = &state.Container{ID: container.id, Name: container.name}, false, false
		return r.out, r.writeStateful(ctx, obs, promoted)
	}
}

// A procedure of a stateful service with one mistake does not pass: the
// helper finds a procedure that updates a service without the option of
// an update, one that removes a volume, one that creates the container of
// a service whose update is open, and one that leaves the mark of a
// creation. The last two are what the helper accepts of a service with an
// open update: its mark, and nothing that a run does for it.
//
// Spec: DAT-008, DAT-039
func TestScenario_Stateful_FindsWrongVariants(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	changed := renderService(t, dbChanged, dbName, dbLaterImage)
	tests := []struct {
		mistake string
		setup   func(w *world)
		// want are parts of findings that must be among the findings of
		// the run without an interruption.
		want []string
	}{
		{wrongUpdate, dbServing(recorded), []string{
			"invariant 7 on jobs1 at boundary 3: the definition in the record of the stateful service shop/production/db changes without an explicit update",
		}},
		{wrongVolume, dbLost(recorded), []string{
			"invariant 8 on jobs1 at boundary 3: the run deletes the volume shop-production-pgdata",
		}},
		{wrongOpenUpdate, dbUpdating(recorded), []string{
			"invariant 7 on jobs1 at boundary 3: ContainerCreate for the stateful service shop/production/db while its update is open",
			"invariant 7 on jobs1 at boundary 8: the open update of the stateful service shop/production/db is closed by a run that is neither an explicit update nor \"service start\"",
		}},
		{wrongMark, dbMarked(recorded), []string{
			"the command leaves something open: jobs1: mark: shop/production/db is being replaced",
			"the command leaves something open: jobs1: leftover: the container shop-production-db of shop/production/db, running",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.mistake, func(t *testing.T) {
			t.Parallel()
			s := scenarioIn(newDatabaseWorld, tt.setup, wrongDB(tt.mistake, changed))
			// The run without an interruption shows each mistake.
			s.Kinds = reference()
			result := fault.Explore(t.Context(), t, s)
			var findings []string
			for _, failure := range result.Failures {
				findings = append(findings, failure.String())
			}
			all := strings.Join(findings, "\n")
			for _, want := range tt.want {
				if !strings.Contains(all, want) {
					t.Errorf("findings: got\n%s\nwant one that contains %q", all, want)
				}
			}
		})
	}
}
