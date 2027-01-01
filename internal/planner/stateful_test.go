package planner

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/definition"
)

// The digests of the images of the stateful services of the tests.
const (
	digestDatabase = "sha256:5555555555555555555555555555555555555555555555555555555555555555"
	digestLater    = "sha256:6666666666666666666666666666666666666666666666666666666666666666"
)

// shopStorage is a project with stateful services on its one server: web
// needs db, worker needs search, and search needs db.
const shopStorage = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
services:
  web:
    command: [bin/web]
    needs: [db]
  worker:
    command: [bin/worker]
    needs: [search]
  search:
    stateful: true
    image: "search:9"
    needs: [db]
  db:
    stateful: true
    image: "postgres:17"
    volumes:
      - pgdata:/var/lib/postgresql/data
      - {source: legacy_reports, target: /reports, external: true, read_only: true}
  queue:
    stateful: true
    image: "queue:3"
  cache:
    stateful: true
    image: "cache:7"
`

// withStateful adds to a request the image of every stateful service, by
// the digest that its reference resolves to.
func withStateful(r Request, digest string) Request {
	images := map[string]definition.Image{}
	for name, image := range r.Release.Images {
		images[name] = image
	}
	for _, service := range r.Inventory.Services {
		if service.Stateful {
			images[service.Name] = definition.Image{Reference: "registry.example.com/library/" + service.Name + "@" + digest}
		}
	}
	r.Release.Images = images
	return r
}

// imageOfStateful returns the image that the record of a stateful service
// of the tests holds.
func imageOfStateful(service string) string {
	return "registry.example.com/library/" + service + "@" + digestDatabase
}

// only returns the one server of a plan of the tests of this file.
func only(t *testing.T, plan *Plan) Server {
	t.Helper()
	if len(plan.Servers) != 1 {
		t.Fatalf("servers of the plan: got %d, want one", len(plan.Servers))
	}
	return plan.Servers[0]
}

// statefulOf returns a stateful service of the one server of a plan.
func statefulOf(t *testing.T, plan *Plan, service string) Stateful {
	t.Helper()
	for _, entry := range only(t, plan).Stateful {
		if entry.Name == service {
			return entry
		}
	}
	t.Fatalf("stateful service %s of the plan: got none, want one", service)
	return Stateful{}
}

// newVolumes are the volumes of db on a server that holds neither.
func newVolumes() []Volume {
	return []Volume{{Name: "legacy_reports", External: true, Exists: true}, {Name: "shop-default-pgdata"}}
}

// plannedWith prepares a request and returns the plan for servers that
// hold what their records state, with the comparisons of the stateful
// services of web1.
func plannedWith(t *testing.T, r Request, stateful map[string]Compared) (*Draft, *Plan) {
	t.Helper()
	draft, err := Prepare(r)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	compared := seen(draft)
	for name, found := range stateful {
		compared["web1"][name] = found
	}
	plan, err := draft.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	return draft, plan
}

// running is the comparison of a stateful service whose container exists
// and runs, with what differs in the configuration.
func running(differs ...string) Compared {
	return Compared{Action: statefulNone, Stateful: &Found{State: foundRunning, Differs: differs}}
}

// The action of a stateful service follows from its comparison: it is
// created, created again from its record, or left as it is, with the
// reason and with what is not applied.
//
// Spec: REL-013, REL-023, DAT-007, DAT-008
func TestPlan_ActionOfAStatefulService(t *testing.T) {
	tests := []struct {
		name     string
		compared Compared
		action   string
		code     string
		words    string
	}{
		{name: "nothing_on_the_server", compared: Compared{Action: statefulCreate, Stateful: &Found{State: foundNotDeployed}}, action: statefulCreate, code: whyFirstCreation, words: "create from the configuration"},
		{name: "record_without_a_container", compared: Compared{Action: statefulFromRecord, Stateful: &Found{State: foundNoContainer}}, action: statefulFromRecord, code: whyNoContainer, words: "create again from its record"},
		{name: "container_runs", compared: running(), action: statefulNone, code: whyRuns, words: "left as it is"},
		{name: "container_does_not_run", compared: Compared{Action: statefulNone, Stateful: &Found{State: foundDown}}, action: statefulNone, code: whyDown, words: "left as it is"},
		{name: "stopped_on_purpose", compared: Compared{Action: statefulNone, Stateful: &Found{State: foundStopped}}, action: statefulNone, code: whyStopped, words: "left as it is"},
		{name: "stop_interrupted", compared: Compared{Action: statefulStop, Stateful: &Found{State: foundStopped}}, action: statefulStop, code: whyStop, words: "complete the stop"},
		{name: "update_interrupted", compared: Compared{Action: statefulNone, Stateful: &Found{State: foundUpdate, Left: true}}, action: statefulNone, code: whyUpdate, words: "left as it is"},
		{name: "record_missing", compared: Compared{Action: statefulNone, Stateful: &Found{State: foundNoRecord}}, action: statefulNone, code: whyNoRecord, words: "left as it is"},
		{name: "removal_interrupted", compared: Compared{Action: statefulNone, Stateful: &Found{State: foundRemoval}}, action: statefulNone, code: whyRemoval, words: "left as it is"},
		{name: "state_that_the_planner_does_not_know", compared: Compared{Action: statefulNone, Stateful: &Found{State: "paused"}}, action: statefulNone, code: reasonMatches, words: "left as it is"},
		{name: "action_that_the_planner_does_not_know", compared: Compared{Action: "update", Stateful: &Found{}}, action: statefulUnknown, code: reasonUnobserved, words: "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			action, code, reason := statefulReason("db", tt.compared)
			if action != tt.action || code != tt.code || reason == "" {
				t.Errorf("statefulReason: got the action %s with the reason %s (%q), want %s with %s and a sentence", action, code, reason, tt.action, tt.code)
			}
			if got := (Stateful{Action: action}).words(); got != tt.words {
				t.Errorf("words of the action %s: got %q, want %q", action, got, tt.words)
			}
		})
	}
	// The reason of an interrupted update names both commands that settle
	// it.
	_, _, reason := statefulReason("db", Compared{Action: statefulNone, Stateful: &Found{State: foundUpdate}})
	if !strings.Contains(reason, "starshift service update db,") || !strings.Contains(reason, "starshift service update db --previous") {
		t.Errorf("reason of an interrupted update: got %q, want both commands of the update", reason)
	}
}

// A plan lists every stateful service with what the run does for it: a
// service that the server lacks is created, with each volume as new or
// reused and with the notice for new, empty storage, and the run of the
// server takes the definition of the service.
//
// Spec: REL-013, REL-023, DAT-007, DAT-022, DAT-023
func TestPlan_StatefulService_Created(t *testing.T) {
	r := withStateful(load(t, shopStorage).request(t, nil, nil), digestDatabase)
	created := func(volumes ...Volume) Compared {
		return Compared{Action: statefulCreate, Stateful: &Found{State: foundNotDeployed, Volumes: volumes, Image: "registry.example.com/library/db@" + digestDatabase}}
	}
	draft, plan := plannedWith(t, r, map[string]Compared{
		"db": created(newVolumes()...), "search": created(), "queue": created(), "cache": created(),
	})
	db := statefulOf(t, plan, "db")
	if db.Action != statefulCreate || db.Why != whyFirstCreation || !db.Compared || db.Left || !slices.Equal(db.Volumes, newVolumes()) || db.Container == nil {
		t.Errorf("db: got %+v, want a compared service that is created with its volumes", db)
	}
	if search := statefulOf(t, plan, "search"); !slices.Equal(search.Needs, []string{"db"}) {
		t.Errorf("search: got the needs %v, want db", search.Needs)
	}
	// The run of the server takes the definition of each stateful service
	// that it handles. The definition names no release.
	run, runs := plan.Run("web1")
	if !runs || len(run.Stateful) != 4 {
		t.Fatalf("run of web1: got %+v, want a run with four stateful services", run.Stateful)
	}
	for _, entry := range run.Stateful {
		c := entry.Container
		if c == nil || !c.Stateful || c.Release != "" || c.Version != "" || c.Service != entry.Name || c.Server != "web1" || len(entry.Rendered) == 0 || entry.Action != statefulCreate {
			t.Errorf("stateful service %s of the run: got %+v, want its definition without a release and the action create", entry.Name, entry)
		}
	}
	if draft.Runs[0].Stateful[0].Container == nil || draft.Runs[0].Stateful[0].Action != statefulNone {
		t.Errorf("stateful service of the draft: got %+v, want its definition and no action yet", draft.Runs[0].Stateful[0])
	}
	// A creation with a new, empty managed volume carries a notice of its
	// own; a creation without one carries none.
	var notices []string
	for _, note := range plan.Notes {
		if note.Kind == "empty_volume" {
			notices = append(notices, note.Service+": "+note.Text)
		}
	}
	if len(notices) != 1 || !strings.HasPrefix(notices[0], "db: ") || !strings.Contains(notices[0], "shop-default-pgdata") || strings.Contains(notices[0], "legacy_reports") {
		t.Errorf("notices for empty volumes: got %q, want one for db that names its managed volume", notices)
	}
	text := plan.Text()
	for _, want := range []string{
		"stateful service db: create from the configuration: ",
		"  image registry.example.com/library/db@" + digestDatabase,
		"  volume shop-default-pgdata: new and empty",
		"  external volume legacy_reports: exists and is mounted as it is",
		"stateful service search: create from the configuration: the server holds neither a record nor a container of the service; needs db",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text of the plan: got\n%s\nwant %q in it", text, want)
		}
	}
	// A volume of the project and environment that exists is reused.
	_, plan = plannedWith(t, r, map[string]Compared{
		"db": created(Volume{Name: "legacy_reports", External: true, Exists: true}, Volume{Name: "shop-default-pgdata", Exists: true}), "search": created(), "queue": created(), "cache": created(),
	})
	if text := plan.Text(); !strings.Contains(text, "  volume shop-default-pgdata: exists and is reused") || strings.Contains(text, "new, empty storage") {
		t.Errorf("text of the plan with an existing volume: got\n%s\nwant the volume reused and no notice for empty storage", text)
	}
}

// A server on which every application service is settled is unchanged
// only while the run changes nothing for a stateful service either.
//
// Spec: REL-019, REL-023, DAT-008
func TestPlan_StatefulService_UnchangedServer(t *testing.T) {
	first := withStateful(load(t, shopStorage).request(t, nil, nil), digestDatabase)
	left := map[string]Compared{"db": running(), "search": running(), "queue": running(), "cache": running()}
	_, plan := plannedWith(t, first, left)
	again := withStateful(later(t, Request{Observed: deployed(first, plan)}, shopStorage, nil, nil), digestLater)
	with := func(name string, found Compared) map[string]Compared {
		all := map[string]Compared{}
		for service, compared := range left {
			all[service] = compared
		}
		all[name] = found
		return all
	}
	tests := []struct {
		name     string
		compared map[string]Compared
		status   Status
		// only states that the run only writes the record of the release.
		only bool
	}{
		{name: "every_stateful_service_runs", compared: left, status: StatusUnchanged},
		// A difference that is not applied changes nothing.
		{name: "configuration_differs", compared: with("db", running("definition", "image")), status: StatusUnchanged},
		{name: "container_does_not_run", compared: with("db", Compared{Action: statefulNone, Stateful: &Found{State: foundDown}}), status: StatusUnchanged},
		{name: "created_again_from_its_record", compared: with("db", Compared{Action: statefulFromRecord, Stateful: &Found{State: foundNoContainer}}), status: StatusRollout},
		{name: "created", compared: with("queue", Compared{Action: statefulCreate, Stateful: &Found{State: foundNotDeployed}}), status: StatusRollout},
		{name: "stop_completed", compared: with("cache", Compared{Action: statefulStop, Stateful: &Found{State: foundStopped}}), status: StatusRollout},
		{name: "leftover_removed", compared: with("cache", Compared{Action: statefulNone, Leftovers: 1, Stateful: &Found{State: foundRunning}}), status: StatusRollout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, plan := plannedWith(t, again, tt.compared)
			server := only(t, plan)
			if server.Status != tt.status || server.RecordOnly != tt.only {
				t.Errorf("web1: got the status %s and record only %t, want %s and %t", server.Status, server.RecordOnly, tt.status, tt.only)
			}
			if _, runs := plan.Run("web1"); runs != (tt.status == StatusRollout) {
				t.Errorf("run of web1: got one: %t, want one only for a server that is rolled out", runs)
			}
		})
	}
	// What differs is listed as not applied, with the command of an
	// update.
	_, plan = plannedWith(t, again, with("db", running("definition", "image")))
	if db := statefulOf(t, plan, "db"); !slices.Equal(db.Differs, []string{"definition", "image"}) || db.Action != statefulNone {
		t.Errorf("db: got %+v, want it left as it is with the differences", db)
	}
	if text := plan.Text(); !strings.Contains(text, "the configuration differs from the record of the service and is not applied (definition, image); an update applies it: starshift service update db") {
		t.Errorf("text of the plan: got\n%s\nwant the differences of db as not applied, with the command of an update", text)
	}
}

// A stateful service that is left as it is after an update that was
// interrupted holds back the services that need it, directly or through
// other services, and the others proceed.
//
// Spec: REL-017, REL-023, SVC-031
func TestPlan_StatefulService_HoldsBack(t *testing.T) {
	r := withStateful(load(t, shopStorage).request(t, nil, nil), digestDatabase)
	_, plan := plannedWith(t, r, map[string]Compared{
		"db": running(), "queue": running(), "cache": running(),
		"search": {Action: statefulNone, Stateful: &Found{State: foundUpdate, Left: true}},
	})
	if search := statefulOf(t, plan, "search"); !search.Left || search.Why != whyUpdate || search.Action != statefulNone {
		t.Errorf("search: got %+v, want it left as it is after an interrupted update", search)
	}
	if step := stepOf(t, plan, "web1", "worker"); step.Action != ActionHeld || step.HeldBy != "search" {
		t.Errorf("step of worker: got %+v, want held by search", step)
	}
	if step := stepOf(t, plan, "web1", "web"); step.Action != ActionCreate {
		t.Errorf("step of web: got %+v, want create", step)
	}
	run, _ := plan.Run("web1")
	for _, entry := range run.Stateful {
		if entry.Left != (entry.Name == "search") {
			t.Errorf("stateful service %s of the run: got left %t, want it for search only", entry.Name, entry.Left)
		}
	}
}

// A run handles a stateful service only where the command gave its image
// and compared it. Without the image the service is listed and left as it
// is, and so is one that --services does not name. A service that the run
// handles and that was not compared gives no plan.
//
// Spec: REL-013, REL-023, REL-026
func TestPlan_StatefulService_NotCompared(t *testing.T) {
	f := load(t, shopStorage)
	t.Run("image_not_given", func(t *testing.T) {
		draft, plan := planned(t, f.request(t, nil, nil))
		for _, entry := range only(t, plan).Stateful {
			if entry.Action != statefulNone || entry.Compared || entry.Container != nil || entry.Why != whyNoImage || entry.Reason == "" {
				t.Errorf("stateful service %s: got %+v, want it left as it is and not compared", entry.Name, entry)
			}
		}
		if draft.Runs[0].Stateful[0].Container != nil {
			t.Errorf("stateful service of the draft: got %+v, want no definition", draft.Runs[0].Stateful[0])
		}
	})
	t.Run("not_named_with_services", func(t *testing.T) {
		r := withStateful(f.request(t, nil, []string{"web", "db"}), digestDatabase)
		_, plan := plannedWith(t, r, map[string]Compared{"db": running()})
		if db := statefulOf(t, plan, "db"); !db.Compared || db.Why != whyRuns {
			t.Errorf("db: got %+v, want it compared", db)
		}
		if search := statefulOf(t, plan, "search"); search.Compared || search.Why != reasonNotNamed || search.Container != nil {
			t.Errorf("search: got %+v, want it left as it is, because --services does not name it", search)
		}
	})
	t.Run("comparison_missing", func(t *testing.T) {
		draft, err := Prepare(withStateful(f.request(t, nil, nil), digestDatabase))
		if err != nil {
			t.Fatalf("Prepare: got error %v, want a draft", err)
		}
		for name, compared := range map[string]map[string]Compared{
			"none":                      {},
			"of_an_application_service": {"db": {Action: comparedUnchanged}},
		} {
			all := seen(draft)
			for service, found := range compared {
				all["web1"][service] = found
			}
			var invalid *InputError
			if _, err := draft.Plan(all); !errors.As(err, &invalid) || invalid.Field != "compared" {
				t.Errorf("Plan with the comparison %s: got error %v, want an InputError for the comparison", name, err)
			}
		}
	})
	t.Run("server_not_observed", func(t *testing.T) {
		r := withStateful(f.request(t, nil, nil), digestDatabase)
		r.Mode = ModeDryRun
		r.Observed["web1"] = Observation{Unobserved: true, Cause: "the connection timed out"}
		_, plan := planned(t, r)
		if db := statefulOf(t, plan, "db"); db.Action != statefulUnknown || db.Compared || db.Why != reasonUnobserved {
			t.Errorf("db: got %+v, want an unknown action on a server that was not observed", db)
		}
	})
	t.Run("offline", func(t *testing.T) {
		r := withStateful(f.request(t, nil, nil), digestDatabase)
		r.Mode, r.Observed = ModeOffline, nil
		plan, err := Offline(r)
		if err != nil {
			t.Fatalf("Offline: got error %v, want a plan", err)
		}
		if db := statefulOf(t, plan, "db"); db.Action != statefulUnknown || db.Compared || db.Why != reasonOffline {
			t.Errorf("db: got %+v, want an unknown action in an offline plan", db)
		}
	})
}

// A stateful service that uses a feature which is not planned yet has no
// definition: its server has no run, as for an application service.
//
// Spec: REL-013
func TestPlan_StatefulService_FeatureNotPlanned(t *testing.T) {
	const text = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
services:
  web:
    command: [bin/web]
  db:
    stateful: true
    image: "postgres:17"
    environment:
      POSTGRES_PASSWORD: {secret: db_password}
    secrets: [db_password]
`
	_, plan := planned(t, withStateful(load(t, text).request(t, nil, nil), digestDatabase))
	server := only(t, plan)
	if server.Status != StatusNotPlanned {
		t.Errorf("web1: got the status %s, want %s", server.Status, StatusNotPlanned)
	}
	if db := statefulOf(t, plan, "db"); db.Container != nil || db.Compared || db.Why != reasonFeature || !strings.Contains(db.Reason, "secret files of a stateful service") {
		t.Errorf("db: got %+v, want it not planned because of its secret", db)
	}
	if _, runs := plan.Run("web1"); runs {
		t.Errorf("run of web1: got one, want none")
	}
}
