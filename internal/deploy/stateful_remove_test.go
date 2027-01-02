package deploy

import (
	"context"
	"errors"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// removeDB is the procedure that removes the stateful service.
func removeDB(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.RemoveStateful(ctx, w.targetOf(dbName))
}

// The removal of a stateful service removes its containers and its record
// from every state that a run or a person can leave it in, and never its
// volume: the engine of the test fails the test for the removal of one. A
// second removal finds nothing and changes nothing.
//
// Spec: DAT-039, OPR-030, STA-021
func TestRemoveStateful(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	tests := []struct {
		name  string
		setup func(w *world)
	}{
		{name: "running", setup: dbServing(recorded)},
		{name: "stopped", setup: dbStopped(recorded, false)},
		{name: "container_lost", setup: dbLost(recorded)},
		{name: "creation_failed", setup: dbMarked(recorded)},
		{name: "leftover", setup: dbLeftover(recorded, true)},
		{name: "update_open", setup: dbUpdating(recorded)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newDatabaseWorld(t)
			tt.setup(w)
			server, _ := w.watch(1)
			out, err := removeDB(t.Context(), w, server)
			if err != nil || out.Action != ActionRemove || out.Result != state.ResultDone || !out.Changed || out.Current != nil {
				t.Fatalf("RemoveStateful: got %+v and %v, want a removal with the result done", out, err)
			}
			record, _ := w.readDB()
			if listed := w.dbContainers(); len(listed) != 0 || record != nil {
				t.Errorf("after the removal: got %d containers and the record %+v, want neither", len(listed), record)
			}
			if got := w.volumes(); len(got) != 1 || got[0] != dbVolume {
				t.Errorf("volumes after the removal: got %q, want %s alone", got, dbVolume)
			}
			again, changes := w.watch(2)
			out, err = removeDB(t.Context(), w, again)
			if err != nil || out.Action != ActionUnchanged || out.Changed || len(*changes) != 0 {
				t.Errorf("second removal: got %+v with the changes %q and %v, want unchanged", out, *changes, err)
			}
		})
	}
}

// Without a record that can be read, the removal changes nothing: no
// command removes the container of such a service.
//
// Spec: DAT-039, STA-005
func TestRemoveStateful_RecordMissingOrUnreadable(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	recorded := renderService(t, dbConfig, dbName, dbImage)
	w := newDatabaseWorld(t)
	w.dbCreated(w.dbRecord(recorded), true)
	server, changes := w.watch(1)
	out, err := removeDB(t.Context(), w, server)
	var missing *MissingRecordError
	if !errors.As(err, &missing) || missing.File != w.dbFile() || missing.Containers != 1 || out.Changed {
		t.Errorf("container without a record: got %+v and %v, want a MissingRecordError for the file", out, err)
	}
	w.server.Files().WriteFile(t, w.dbFile(), []byte(`{"format": 1, "service": "db"`))
	server, more := w.watch(2)
	out, err = removeDB(t.Context(), w, server)
	var unreadable *state.UnreadableError
	if !errors.As(err, &unreadable) || unreadable.Kind != state.KindStateful || out.Changed {
		t.Errorf("record that cannot be parsed: got %+v and %v, want a state.UnreadableError", out, err)
	}
	if listed := w.dbContainers(); len(listed) != 1 || len(*changes)+len(*more) != 0 {
		t.Errorf("after the refusals: got %d containers and the changes %q and %q, want the container untouched", len(listed), *changes, *more)
	}
}

// The removal of a stateful service, interrupted at every boundary: the
// second run completes it, and the volume stays.
//
// Spec: DAT-039, STA-020, STA-021
func TestScenario_RemoveStateful(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	retired := "ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove"
	tests := []struct {
		name  string
		setup func(w *world)
		kinds []fault.Kind
		want  string
	}{
		{name: "running_service", setup: dbServing(recorded), want: observeDB + " state-write " + retired + " state-remove"},
		{name: "stopped_service", setup: dbStopped(recorded, false), kinds: reference(), want: observeDB + " state-write ContainerInspect ContainerUpdate ContainerRemove state-remove"},
		{name: "creation_interrupted", setup: dbLeftover(recorded, true), kinds: reference(), want: observeDB + " " + clearSteps + " state-write state-remove"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenarioIn(newDatabaseWorld, tt.setup, removeDB), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}
