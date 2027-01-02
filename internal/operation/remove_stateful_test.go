package operation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// deployedWithDatabase returns a world on which one release was deployed,
// with the stateful service db.
func deployedWithDatabase(tb testing.TB) *world {
	tb.Helper()
	w := statefulWorld(tb, shopStateful)
	// The number of the deployment is none of the runs of a test.
	if run := w.attempt(tb.Context(), 91, versioned(versionOne), plain(), withDatabase(taggedOne)); run.result.Class != exit.Success {
		tb.Fatalf("deployment: got the class %d with %s, want 0", run.result.Class, codes(run.result))
	}
	return w
}

// putDatabaseRecord replaces the record of the stateful service, or
// removes it for nil.
func (w *world) putDatabaseRecord(record *state.Stateful) {
	w.tb.Helper()
	file, err := w.namespace.StatefulFile(database)
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	path := filepath.Join(w.servers[web1].Files().Root(), file)
	if record == nil {
		if err := os.Remove(path); err != nil {
			w.tb.Fatalf("remove the record of db: got %v, want no error", err)
		}
		return
	}
	content, err := record.Encode()
	if err == nil {
		err = os.WriteFile(path, content, 0o600)
	}
	if err != nil {
		w.tb.Fatalf("write the record of db: got %v, want no error", err)
	}
}

// A removal that names the stateful service removes it with its container
// and its record and keeps its volume, in the service scope and, with the
// whole project and environment, in the project scope. A service that the
// configuration does not declare any more, or has disabled, is removed by
// its name as well, and the plan marks it. The next deployment creates the
// service from the configuration on the kept volume.
//
// Cases DAT-039-1, DAT-039-2, DAT-004-5, OPR-030-5 and OPR-034-2.
//
// Spec: DAT-004, DAT-039, OPR-030, OPR-034, CLI-007
func TestRemove_NamedStatefulService(t *testing.T) {
	t.Parallel()
	disabled := strings.Replace(shopStateful, "    stateful: true\n", "    stateful: true\n    enabled: false\n", 1)
	tests := []struct {
		name, configuration string
		change              func(request *RemoveRequest)
		whole               bool
		mark                string
	}{
		{name: "project_scope", configuration: shopStateful, change: func(r *RemoveRequest) { r.Stateful = []string{database} }, whole: true},
		{name: "service_scope", configuration: shopStateful, change: func(r *RemoveRequest) { r.Services = []string{database} }},
		{name: "not_declared", configuration: shop, change: func(r *RemoveRequest) { r.Stateful = []string{database} }, whole: true, mark: ", not in the configuration"},
		{name: "disabled", configuration: disabled, change: func(r *RemoveRequest) { r.Services = []string{database} }, mark: ", disabled in the configuration"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := deployedWithDatabase(t)
			effective, inv := configured(t, tt.configuration)
			result, events := w.removeOnce(1, func(request *RemoveRequest) {
				request.Effective, request.Inventory = effective, inv
				tt.change(request)
			})
			if result.Class != exit.Success {
				t.Fatalf("removal: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
			}
			text := result.Removal.Text()
			for _, want := range []string{
				"container shop-default-db (db, current container" + tt.mark + ")",
				"volume " + databaseVolume + ": volume; removed by starshift volume remove",
				"the service db stops",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("plan: got no %q in\n%s", want, text)
				}
			}
			got := w.holds(web1)
			if record, _ := w.databaseRecord(); record != nil || strings.Contains(got, "db:") || !strings.Contains(w.volumes(web1), databaseVolume) {
				t.Errorf("after the removal: got %q with the volumes %s, want db gone and its volume kept", got, w.volumes(web1))
			}
			if rest := strings.Contains(got, "network:") || strings.Contains(got, "file:"); rest == tt.whole {
				t.Errorf("after the removal: got %q, want the rest of the project gone: %t", got, tt.whole)
			}
			if tt.name != "project_scope" {
				return
			}
			again := w.attempt(t.Context(), 2, versioned(versionOne), plain(), withDatabase(taggedOne))
			if again.result.Class != exit.Success || databaseResult(again.result) != "create:done" {
				t.Errorf("deployment after the removal: got the class %d with %s and db %q, want db created from the configuration", again.result.Class, codes(again.result), databaseResult(again.result))
			}
			if mounts := w.databaseContainer().Mounts; len(mounts) != 1 || mounts[0].Source != databaseVolume {
				t.Errorf("mounts of db: got %+v, want the kept volume", mounts)
			}
		})
	}
}

// A stateful service whose record holds routes is not removed: the
// withdrawal of routes is not built. The removal is refused with nothing
// changed.
//
// Spec: OPR-030
func TestRemove_StatefulServiceWithRoutes(t *testing.T) {
	t.Parallel()
	w := deployedWithDatabase(t)
	record, _ := w.databaseRecord()
	record.Current.Routes = []byte(`[{"host":"db.example.com"}]`)
	w.putDatabaseRecord(record)
	before := w.holds(web1)
	result, _ := w.removeOnce(1, func(request *RemoveRequest) { request.Stateful = []string{database} })
	if got, want := codes(result.Result), "remove.not_built/4"; got != want || !strings.Contains(result.Errors[0].Cause, "the stateful service db on "+web1+" has routes") {
		t.Errorf("removal: got %q, want %q for the routes of db", got, want)
	}
	if got := w.holds(web1); got != before {
		t.Errorf("what %s holds after the refusal: got %q, want %q", web1, got, before)
	}
}

// A removal that was interrupted after it recorded the service as removed
// is completed by the same command, in the project scope with the rest of
// the project and environment.
//
// Spec: DAT-039, OPR-030, OPR-035, STA-020, STA-021
func TestScenario_RemoveStatefulService(t *testing.T) {
	t.Parallel()
	s := removalScenarioOf(shopStateful, func(w *world) {
		w.seed(0, w.one())
		w.statefulRecord()
	}, func(request *RemoveRequest) { request.Stateful = []string{database} })
	// The sample takes the write that records each service as removed, and
	// the removal of each container, on the server of db.
	result := runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.LostAfter, fault.Signal}, only: func(call fault.Call) bool {
		return call.Server == web1 && (call.Op == "state-write" || call.Op == "ContainerRemove")
	}})
	if got := boundariesOf(result.Calls, web1); strings.Count(got, serviceRemoval) != 3 || !strings.HasSuffix(got, restRemoval+" "+removalEntry) {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the removal of three services and of the rest", web1, got)
	}
}
