package operation

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// twoVersionsWithDatabase returns a world on which two releases were
// deployed after each other, with the stateful service db.
// It returns the identifier of the first release as well.
func twoVersionsWithDatabase(tb testing.TB) (w *world, first string) {
	tb.Helper()
	w = statefulWorld(tb, shopStateful)
	// The numbers of the deployments are not those of the runs of a test.
	for index, release := range []struct{ version, tag string }{{versionOne, taggedOne}, {versionTwo, taggedTwo}} {
		run := w.attempt(tb.Context(), 91+index, versioned(release.version), plain(), withDatabase(release.tag))
		if run.result.Class != exit.Success {
			tb.Fatalf("deployment of %s: got the class %d with %s, want 0", release.version, run.result.Class, codes(run.result))
		}
		if first == "" {
			first = run.result.Release
		}
	}
	return w, first
}

// loseDatabase removes the container of the stateful service, as a person
// does on the server.
func (w *world) loseDatabase() {
	w.tb.Helper()
	if err := w.servers[web1].ContainerRemove(w.tb.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		w.tb.Fatalf("ContainerRemove: got %v, want no error", err)
	}
}

// secretOfDatabase gives a rollback the secret of the stateful service.
func secretOfDatabase(request *RollbackRequest) {
	request.Secrets = &vault{values: map[string]string{"db_password": databaseSecret}}
}

// A rollback leaves a stateful service that runs as it is, and creates
// one that has a record and no container again from its record, with the
// recorded digest and on the volume that exists.
//
// Cases DAT-008-2 and DAT-007-7 for a rollback.
//
// Spec: DAT-007, DAT-008, REL-040, SCT-026
func TestRollback_StatefulService(t *testing.T) {
	t.Parallel()
	w, target := twoVersionsWithDatabase(t)
	before := w.databaseContainer()
	first, _ := w.rollbackOnce(3, target, secretOfDatabase)
	if first.Class != exit.Success || databaseResult(first) != "none:" || w.databaseContainer().ID != before.ID {
		t.Fatalf("rollback with db running: got the class %d with %s and db %q, want 0 and the container of db untouched", first.Class, codes(first), databaseResult(first))
	}

	w.moved(databaseTwo)
	w.loseDatabase()
	volumes := w.volumes(web1)
	second, events := w.rollbackOnce(4, target, secretOfDatabase)
	if second.Class != exit.Success || databaseResult(second) != "create_from_record:done" {
		t.Fatalf("rollback without the container of db: got the class %d with %s and db %q, want 0 and db created from its record", second.Class, codes(second), databaseResult(second))
	}
	after := w.databaseContainer()
	if after.State != engine.StateRunning || after.Image != databaseOne || w.volumes(web1) != volumes {
		t.Errorf("db after the rollback: got %s with the image %s and the volumes %s, want it running with %s and %s", after.State, after.Image, w.volumes(web1), databaseOne, volumes)
	}
	if got := strings.Join(summaryOf(events), "; "); got != "db on web1: created again from its record" {
		t.Errorf("summary: got %q, want one line for db", got)
	}
	if got, _ := w.environmentOf(t, web1, database, "POSTGRES_PASSWORD"); got != databaseSecret {
		t.Errorf("variable POSTGRES_PASSWORD of db: got another value, want that of the secret")
	}
}

// What a rollback does not create: a stateful service without a record,
// whose first creation is the work of a deployment, one whose update is
// open, and one that is stopped on purpose.
//
// Case DAT-007-9 for a rollback.
//
// Spec: DAT-007, DAT-008
func TestRollback_StatefulServiceNotCreated(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(record *state.Stateful) *state.Stateful
		reason string
	}{
		{name: "without_a_record", change: func(*state.Stateful) *state.Stateful { return nil }, reason: "starshift deploy"},
		{name: "open_update", change: func(r *state.Stateful) *state.Stateful { r.Updating = true; return r }, reason: "starshift service update db"},
		{name: "stopped_on_purpose", change: func(r *state.Stateful) *state.Stateful { r.Wanted = state.WantedStopped; return r }, reason: "stopped on purpose"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, target := twoVersionsWithDatabase(t)
			w.loseDatabase()
			record, _ := w.databaseRecord()
			w.putDatabaseRecord(tt.change(record))
			result, events := w.rollbackOnce(3, target, secretOfDatabase)
			if result.Class != exit.Success || !strings.HasPrefix(databaseResult(result), "none:") {
				t.Errorf("rollback: got the class %d with %s and db %q, want 0 and db not created", result.Class, codes(result), databaseResult(result))
			}
			if text := strings.Join(events.plansOf(), "\n"); !strings.Contains(text, tt.reason) {
				t.Errorf("plan: got\n%s\nwant %q as a part of the reason of db", text, tt.reason)
			}
			listed, err := w.servers[web1].ContainerList(t.Context(), map[string]string{deploy.LabelService: database})
			if err != nil || len(listed) != 0 {
				t.Errorf("containers of db: got %d and %v, want none", len(listed), err)
			}
		})
	}
}

// The creation in a rollback is interrupted at the start of the container
// and at every later place on the server of the service: running the
// rollback again completes it.
//
// Spec: DAT-007, REL-038, STA-012
func TestScenario_RollbackCreatesAStatefulService(t *testing.T) {
	t.Parallel()
	// The worlds of the interrupted runs are built side by side.
	var targets sync.Map
	s := scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		w, target := twoVersionsWithDatabase(tb)
		targets.Store(w, target)
		w.loseDatabase()
		return w
	}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		target, _ := targets.Load(w)
		request := w.rollbackRequest(attempt, target.(string), reach, events) //nolint:forcetypeassert // Only strings are stored.
		request.take = held.take
		secretOfDatabase(&request)
		return Rollback(ctx, request)
	})
	run(t, s, part{kinds: fault.Kinds(), only: firstOf(web1, "ContainerStart")})
}
