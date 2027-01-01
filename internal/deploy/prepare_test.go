package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// databasePlan returns the plan of the new release with the stateful
// service of the tests: "web" needs it, and the other members need
// nothing. Every member is replaced with overlap.
func (w *world) databasePlan(c rendered.Container, others ...string) Plan {
	member := func(name string, needs ...string) Member {
		return Member{
			Service:  Service{Target: w.targetOf(name), Mode: StartFirst, Definition: definitionOf(name, newRelease)},
			Needs:    needs,
			Platform: platform,
			Rendered: json.RawMessage(`{"command": ["serve", "` + name + `"]}`),
		}
	}
	service := w.database(c)
	plan := Plan{
		Namespace: w.namespace,
		Release:   Release{ID: newRelease, ManifestHash: manifestHash, Version: version, Operator: operator, ToolVersion: toolVersion},
		Members:   []Member{member(webName, dbName)},
		Stateful:  []Stateful{{Name: dbName, Action: string(ActionNone), Service: &service}},
	}
	for _, name := range others {
		plan.Members = append(plan.Members, member(name))
	}
	return plan
}

// rollDatabase makes the steps of a deployment of a plan with stateful
// services on one server, as a command makes them under its lock: it
// reads the release records and compares the stateful services for its
// plan, leaves a server alone on which the plan holds no change, and
// otherwise opens the run, handles the stateful services in the prepare
// phase and then the application services.
func rollDatabase(ctx context.Context, s *Server, plan Plan) (Report, error) {
	records, err := s.Records(ctx, plan.Namespace)
	if err != nil {
		return Report{}, err
	}
	settled := true
	plan.Stateful = slices.Clone(plan.Stateful)
	for i, stateful := range plan.Stateful {
		if stateful.Service == nil {
			continue
		}
		comparison, err := s.CompareStateful(ctx, *stateful.Service)
		if err != nil {
			return Report{}, err
		}
		plan.Stateful[i].Action, plan.Stateful[i].Left = string(comparison.Action), comparison.Left
		settled = settled && comparison.Settled()
	}
	if current, known := records.CurrentRelease(); known && current == plan.Release.ID && settled {
		comparisons := map[string]Comparison{}
		for _, member := range plan.Members {
			comparison, err := s.Compare(ctx, member.Service)
			if err != nil {
				return Report{}, err
			}
			comparisons[member.Service.Name] = comparison
		}
		if plan.Unchanged(records, comparisons) {
			return Report{Server: s.Name, Release: plan.Release.ID, Outcome: serverUnchanged, Before: current, Current: current}, nil
		}
	}
	rollout, err := s.Open(ctx, plan, records)
	if err != nil {
		return Report{}, err
	}
	if report, err := rollout.Prepare(ctx); err != nil {
		return report, err
	}
	return rollout.Run(ctx)
}

// statefulOf describes the stateful services of a report in one line.
func statefulOf(report Report) string {
	var parts []string
	for _, stateful := range report.Stateful {
		part := stateful.Name + ":" + stateful.Action + ":" + stateful.Result
		if stateful.HeldBy != "" {
			part += ":held by " + stateful.HeldBy
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// recordedStateful describes the stateful services of a release record in
// one line, in the order of their names.
func recordedStateful(record state.Release) string {
	var parts []string
	for name, entry := range record.Stateful {
		result := "null"
		if entry.Result != nil {
			result = *entry.Result
		}
		parts = append(parts, name+":"+entry.Action+":"+result)
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// A deployment creates a missing stateful service in its prepare phase,
// before any application service is touched: the container of the
// stateful service is ready before the first container of an application
// service is created. The record of the release lists the service with
// what the run did.
//
// Spec: REL-004, REL-023, DAT-007, SVC-030
func TestRollout_Prepare_CreatesTheStatefulServiceFirst(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareDatabaseWorld(t)
	c := renderService(t, dbConfig, dbName, dbImage)
	plan := w.databasePlan(c, serviceName)

	server := w.direct(1)
	var created []string
	server.Engine = hooked{Engine: w.server, before: func(op, subject string) {
		if op != "ContainerCreate" {
			return
		}
		created = append(created, subject)
		if subject == dbContainer {
			return
		}
		// The stateful service runs and is current before an application
		// service is created.
		record, _ := w.readDB()
		if record == nil || record.Container == nil || w.inspect(record.Container.ID).Health != engine.HealthHealthy {
			t.Errorf("stateful service at the creation of %s: got the record %+v, want its container current and ready", subject, record)
		}
	}}
	report, err := rollDatabase(t.Context(), server, plan)
	if err != nil {
		t.Fatalf("deployment: got %v, want no error", err)
	}
	if len(created) != 3 || created[0] != dbContainer {
		t.Errorf("containers in the order of their creation: got %v, want %s first", created, dbContainer)
	}
	if report.Outcome != ServerSucceeded || statefulOf(report) != "db:create:done" || reported(report) != "web:done worker:done" {
		t.Errorf("report: got the outcome %s, the stateful services %q and the services %q, want a succeeded server with db created", report.Outcome, statefulOf(report), reported(report))
	}
	if out := report.Stateful[0].Outcome; out.State != StatefulNotDeployed || !slices.Equal(out.Volumes, []VolumeUse{{Name: dbVolume}}) {
		t.Errorf("outcome of db: got %+v, want a first creation with the new volume", out)
	}
	if got := recordedStateful(w.release(1)); got != "db:create:done" {
		t.Errorf("stateful services of the record: got %q, want db created", got)
	}

	// The same deployment again changes nothing and writes no record.
	again, err := rollDatabase(t.Context(), w.direct(2), plan)
	if err != nil || again.Outcome != serverUnchanged || w.statuses() != "1:new:succeeded " {
		t.Errorf("second deployment: got %+v and error %v with the records %q, want an unchanged server", again, err, w.statuses())
	}
}

// A deployment leaves an existing stateful service as it is and replaces
// the application services: the container of the stateful service is the
// same container afterwards, and what differs in the configuration is
// reported and not applied.
//
// Spec: REL-023, DAT-008
func TestRollout_Prepare_LeavesAnExistingStatefulService(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newDatabaseWorld(t)
	live(w)
	dbServing(renderService(t, dbConfig, dbName, dbImage))(w)
	record, before := w.readDB()
	container := w.inspect(record.Container.ID)

	report, err := rollDatabase(t.Context(), w.direct(1), w.databasePlan(renderService(t, dbChanged, dbName, dbLaterImage), serviceName))
	if err != nil {
		t.Fatalf("deployment: got %v, want no error", err)
	}
	if report.Outcome != ServerSucceeded || statefulOf(report) != "db:none:done" || reported(report) != "web:done worker:done" {
		t.Errorf("report: got the outcome %s, the stateful services %q and the services %q, want a succeeded server with db left as it is", report.Outcome, statefulOf(report), reported(report))
	}
	if differs := report.Stateful[0].Outcome.Differs; !slices.Equal(differs, []string{DiffersDefinition, DiffersImage}) {
		t.Errorf("differences of db: got %v, want the definition and the image", differs)
	}
	if _, after := w.readDB(); !w.same(container) || string(before) != string(after) {
		t.Errorf("stateful service after the deployment: got the containers %+v and the record %s, want the same container and the same record", w.dbContainers(), after)
	}
	if got := recordedStateful(w.release(2)); got != "db:none:done" {
		t.Errorf("stateful services of the record: got %q, want db left as it is", got)
	}
}

// A stateful service that cannot be created ends the run before any
// application service is touched: the record is closed as failed, every
// application service keeps its container with the result not_started,
// and the error has exit class 1.
//
// Spec: REL-023, REL-034, DAT-007
func TestRollout_Prepare_FailedCreationEndsTheRun(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newDatabaseWorld(t)
	live(w)
	const broken = "registry.example.com/library/postgres@sha256:7777777777777777777777777777777777777777777777777777777777777777"
	w.server.AddImage(model.Image{Volumes: []string{dbData}, Process: model.Process{Exit: &model.Exit{Code: 1}, Output: []string{"database cannot start"}}}, broken)
	plan := w.databasePlan(renderService(t, dbConfig, dbName, broken), serviceName)
	before := map[string]string{}
	for _, name := range []string{webName, serviceName} {
		before[name] = w.containersOf(name)[0].ID
	}

	server := w.direct(1)
	records, err := server.Records(t.Context(), plan.Namespace)
	if err != nil {
		t.Fatalf("Records: got %v, want no error", err)
	}
	rollout, err := server.Open(t.Context(), plan, records)
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	report, err := rollout.Prepare(t.Context())
	failure := structured(t, err)
	if failure.Class != exit.Failed || failure.Code != exit.RolloutNotReady || failure.Scope.Service != dbName {
		t.Errorf("error: got %+v, want the failed creation of db with exit class 1", failure)
	}
	if report.Outcome != ServerFailed || report.Status != state.StatusFailed || report.Current != oldRelease ||
		statefulOf(report) != "db:create:failed" || reported(report) != "web:not_started worker:not_started" {
		t.Errorf("report: got %+v, want a failed server on which no application service was started", report)
	}
	record := w.release(2)
	var recorded recordError
	if err := json.Unmarshal(record.Error, &recorded); err != nil {
		t.Fatalf("error of the record: got %s, want a JSON object", record.Error)
	}
	if record.Status != state.StatusFailed || *record.Reason != state.ReasonError || recorded.Phase != phasePrepare || recorded.Service == nil || *recorded.Service != dbName || recorded.Class != int(exit.Failed) ||
		recordedStateful(record) != "db:create:failed" || results(record) != "web:not_started worker:not_started" {
		t.Errorf("record: got the status %s, the error %s, the stateful services %q and the results %q, want a failed record of the prepare phase", record.Status, record.Error, recordedStateful(record), results(record))
	}
	// The application services of the previous release keep running.
	for name, id := range before {
		if listed := w.containersOf(name); len(listed) != 1 || listed[0].ID != id || listed[0].State != engine.StateRunning {
			t.Errorf("containers of %s: got %+v, want the container of the old release, untouched", name, listed)
		}
	}
	// The run has ended.
	var ended *InputError
	if _, err := rollout.Run(t.Context()); !errors.As(err, &ended) {
		t.Errorf("Run after a failed prepare phase: got %v, want an InputError", err)
	}
	if _, err := rollout.Prepare(t.Context()); !errors.As(err, &ended) {
		t.Errorf("Prepare after a failed prepare phase: got %v, want an InputError", err)
	}
}

// A stateful service with an open update is left as it is and does not
// fail the run by itself. The services that need it are held back with
// the result not_started, and the others proceed.
//
// Spec: REL-017, REL-023, REL-029, REL-034, DAT-007, DAT-008
func TestRollout_Prepare_OpenUpdateHoldsBack(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newDatabaseWorld(t)
	live(w)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	dbUpdating(recorded)(w)
	_, before := w.readDB()

	report, err := rollDatabase(t.Context(), w.direct(1), w.databasePlan(recorded, serviceName))
	failure := structured(t, err)
	// "worker" was made current and "web" was held back: exit class 5.
	if failure.Code != exit.RolloutHeldBack || failure.Class != exit.Partial || !strings.Contains(failure.Message, webName) || !strings.Contains(failure.Cause, dbName) {
		t.Errorf("error: got %+v, want web held back by db with exit class 5", failure)
	}
	var commands []string
	for _, next := range failure.Next {
		commands = append(commands, next.Command)
	}
	for _, want := range []string{"starshift service update db", "starshift service update db --previous"} {
		if !slices.Contains(commands, want) {
			t.Errorf("next actions: got %v, want %q among them", commands, want)
		}
	}
	if report.Outcome != ServerPartial || statefulOf(report) != "db:none:done" || !report.Stateful[0].Left || reported(report) != "web:not_started worker:done" ||
		report.Services[0].HeldBy != dbName || report.Stateful[0].Outcome.State != StatefulUpdateInterrupted {
		t.Errorf("report: got %+v, want web held back by db, which is left with its open update, and worker done", report)
	}
	if listed := w.containersOf(webName); len(listed) != 1 || listed[0].Labels[LabelRelease] != oldRelease {
		t.Errorf("containers of web: got %+v, want the container of the old release", listed)
	}
	if listed := w.containersOf(serviceName); len(listed) != 1 || listed[0].Labels[LabelRelease] != newRelease {
		t.Errorf("containers of worker: got %+v, want the container of the new release", listed)
	}
	if _, after := w.readDB(); len(w.dbContainers()) != 0 || string(before) != string(after) {
		t.Errorf("stateful service: got %d containers and the record %s, want no container and the unchanged record", len(w.dbContainers()), after)
	}
}

// Stateful services are handled in the order of their dependencies. One
// that needs a service with an open update is not created, and holds back
// the members that need it in its turn. A run that ends before its
// prepare phase records every stateful service as not started.
//
// Spec: REL-023, SVC-030
func TestRollout_Prepare_OrderAmongStatefulServices(t *testing.T) {
	scripttest.Require(t)
	const searchName = "search"
	const both = dbConfig + "  search:\n    stateful: true\n    image: \"search:9\"\n    needs: [db]\n    health:\n      command: [search-ready]\n"
	recorded := renderService(t, both, dbName, dbImage)
	search := renderService(t, both, searchName, dbLaterImage)
	build := func(w *world) Plan {
		plan := w.databasePlan(recorded)
		plan.Members[0].Needs = []string{searchName}
		wanted := StatefulService{Target: w.targetOf(searchName), Container: search, Platform: platform, Operator: operator}
		// The plan names the service that needs the other one first.
		plan.Stateful = []Stateful{{Name: searchName, Action: string(ActionNone), Service: &wanted, Needs: []string{dbName}}, plan.Stateful[0]}
		return plan
	}
	t.Run("created_in_the_order_of_their_needs", func(t *testing.T) {
		t.Parallel()
		w := newBareDatabaseWorld(t)
		report, err := rollDatabase(t.Context(), w.direct(1), build(w))
		if err != nil || statefulOf(report) != "db:create:done search:create:done" || reported(report) != "web:done" {
			t.Errorf("deployment: got the stateful services %q, the services %q and error %v, want db created before search", statefulOf(report), reported(report), err)
		}
	})
	t.Run("held_back_by_an_open_update", func(t *testing.T) {
		t.Parallel()
		w := newDatabaseWorld(t)
		dbUpdating(recorded)(w)
		report, err := rollDatabase(t.Context(), w.direct(1), build(w))
		failure := structured(t, err)
		if failure.Code != exit.RolloutHeldBack || failure.Class != exit.Failed || !strings.Contains(failure.Message, searchName) || !strings.Contains(failure.Message, webName) {
			t.Errorf("error: got %+v, want search and web held back with exit class 1", failure)
		}
		if statefulOf(report) != "db:none:done search:create:not_started:held by db" || reported(report) != "web:not_started" || report.Services[0].HeldBy != dbName {
			t.Errorf("report: got the stateful services %q and the services %+v, want search and web held back by db", statefulOf(report), report.Services)
		}
		if len(w.containersOf(searchName)) != 0 {
			t.Errorf("containers of search: got %d, want none", len(w.containersOf(searchName)))
		}
	})
	t.Run("run_that_ends_before_its_prepare_phase", func(t *testing.T) {
		t.Parallel()
		w := newBareDatabaseWorld(t)
		server := w.direct(1)
		records, err := server.Records(t.Context(), w.namespace)
		if err != nil {
			t.Fatalf("Records: got %v, want no error", err)
		}
		rollout, err := server.Open(t.Context(), build(w), records)
		if err != nil {
			t.Fatalf("Open: got %v, want no error", err)
		}
		// The pending record states what the plan states.
		if got := recordedStateful(w.release(1)); got != "db:none:null search:none:null" {
			t.Errorf("stateful services of the pending record: got %q, want both with the action of the plan", got)
		}
		report, err := rollout.NotStarted(t.Context(), nil)
		if err != nil || report.Outcome != ServerNotStarted || statefulOf(report) != "db:none:not_started search:none:not_started" ||
			recordedStateful(w.release(1)) != "db:none:not_started search:none:not_started" {
			t.Errorf("NotStarted: got %+v and error %v with the record %q, want both stateful services not started", report, err, recordedStateful(w.release(1)))
		}
	})
	t.Run("stateful_services_that_need_each_other", func(t *testing.T) {
		t.Parallel()
		w := newBareDatabaseWorld(t)
		plan := build(w)
		plan.Stateful[1].Needs = []string{searchName}
		var cycle *CycleError
		if _, err := w.direct(1).Open(t.Context(), plan, Records{Missing: true}); !errors.As(err, &cycle) {
			t.Errorf("Open: got %v, want a CycleError", err)
		}
		if names, err := w.server.Files().ReadDir(t.Context(), w.namespace.ReleasesDir()); err == nil {
			t.Errorf("directory of the release records after the refusal: got %v, want none", names)
		}
	})
}

// The prepare phase runs once, and a plan names the wanted state of the
// stateful service that it lists.
func TestRollout_Prepare_Input(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareDatabaseWorld(t)
	c := renderService(t, dbConfig, dbName, dbImage)
	server := w.direct(1)
	for name, change := range map[string]func(p *Plan){
		"wanted_state_of_another_service": func(p *Plan) { p.Stateful[0].Service.Name = "search" },
		"wanted_state_of_another_project": func(p *Plan) {
			other, err := state.NewNamespace("blog", environment)
			if err != nil {
				t.Fatalf("NewNamespace: got %v, want no error", err)
			}
			p.Stateful[0].Service.Namespace = other
		},
	} {
		plan := w.databasePlan(c)
		change(&plan)
		var invalid *InputError
		if _, err := server.Open(t.Context(), plan, Records{Missing: true}); !errors.As(err, &invalid) {
			t.Errorf("Open with the %s: got %v, want an InputError", name, err)
		}
	}
	rollout, err := server.Open(t.Context(), w.databasePlan(c), Records{Missing: true})
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	if _, err := rollout.Prepare(t.Context()); err != nil {
		t.Fatalf("Prepare: got %v, want no error", err)
	}
	var again *InputError
	if _, err := rollout.Prepare(t.Context()); !errors.As(err, &again) {
		t.Errorf("second Prepare: got %v, want an InputError", err)
	}
	report, err := rollout.Run(t.Context())
	if err != nil || report.Outcome != ServerSucceeded || statefulOf(report) != "db:create:done" {
		t.Errorf("Run after Prepare: got %+v and error %v, want a succeeded server", report, err)
	}
	if _, err := rollout.Prepare(t.Context()); !errors.As(err, &again) {
		t.Errorf("Prepare after Run: got %v, want an InputError", err)
	}
}

// The fault-injection scenarios of the run of a release with one stateful
// service and one application service that needs it (plan 0002, "Fault
// injection"; design, sections 5.4 and 7.2, rule 6): the stateful service
// is created first, left as it is, and holds the application service back
// while its update is open. "cache" needs nothing and is unchanged.

// ofTheDatabase accepts the boundaries that the stateful service adds to
// a run: the requests for its volume, and the fixed scripts that read or
// change its record or create the directory of it.
func ofTheDatabase(call fault.Call) bool {
	stateful := state.ProjectsDir + "/" + project + "/" + environment + "/stateful"
	return call.Volume != "" || call.Op == "VolumeList" || call.Path == stateful || strings.HasPrefix(call.Path, stateful+"/")
}

// databaseScenario returns the scenario of a deployment of the plan with
// the stateful service from a starting state. held states that the run is
// to end with the services held back that need the stateful service,
// which is what the scenario then takes as the end of the command.
func databaseScenario(build func(tb testing.TB) *world, setup func(w *world), c rendered.Container, held bool) fault.Scenario {
	s := scenarioIn(build, setup, func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		report, err := rollDatabase(ctx, s, w.databasePlan(c, cacheName))
		var stopped *UnknownError
		var reported *exit.StructuredError
		switch {
		case held && errors.As(err, &reported) && reported.Code == exit.RolloutHeldBack && reported.Class == exit.Failed:
			// The run without an interruption ends this way: nothing was
			// made current, and "web" was held back.
			if report.Outcome != ServerFailed || len(report.Services) != 2 || report.Services[0].HeldBy != dbName || report.Services[1].Result != state.ResultDone {
				w.tb.Errorf("report of a run that held web back: got %+v, want web held back by db and cache done", report)
			}
			err = nil
		case held && err == nil:
			err = errors.New("the run ended without an error, want web held back")
		case err == nil && report.Outcome != ServerSucceeded && report.Outcome != serverUnchanged:
			w.tb.Errorf("outcome of a run without an error: got %s, want succeeded or unchanged", report.Outcome)
		case errors.As(err, &stopped) && report.Outcome != ServerUnknown && report.Outcome != "":
			w.tb.Errorf("outcome of a run that stopped: got %s, want unknown", report.Outcome)
		}
		var out Outcome
		if len(report.Later) > 0 {
			out.Retirement = report.Later[0]
		}
		return out, err
	})
	s.Options = fault.Options{Release: true}
	return s
}

// The boundaries of the comparison and of the procedure of the stateful
// service in a run.
const (
	// compareNew compares a service that the server does not hold, and
	// createNew creates it.
	compareNew = observeDB + " state-read " + checkDB
	createNew  = observeDB + " state-read " + checkDB + " VolumeCreate state-mkdir state-write " + createDB
)

// Spec: REL-023, DAT-007, DAT-008, REL-032, STA-020, STA-021
func TestScenario_StatefulRelease(t *testing.T) {
	scripttest.Require(t)
	recorded := renderService(t, dbConfig, dbName, dbImage)
	changed := renderService(t, dbChanged, dbName, dbLaterImage)
	t.Run("nothing_deployed", func(t *testing.T) {
		// The stateful service is created in the prepare phase, after the
		// pending record and before "web", which needs it. The run is
		// interrupted at the boundaries that the stateful service adds to
		// it: the scenario of a release without one interrupts the others.
		t.Parallel()
		s := databaseScenario(newBareDatabaseWorld, func(*world) {}, recorded, false)
		s.Only = ofTheDatabase
		want := "state-list " + compareNew + " state-mkdir state-mkdir state-mkdir state-write " +
			createNew + " " + createSteps + " " + createSteps + " state-write"
		if got := exploreRelease(t, s, sample()); got != want {
			t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
		}
	})
	t.Run("stateful_service_exists", func(t *testing.T) {
		// The stateful service is left as it is, whatever the
		// configuration says now, and "web" is replaced.
		t.Parallel()
		s := databaseScenario(newDatabaseWorld, func(w *world) {
			live(w)
			dbServing(recorded)(w)
		}, changed, false)
		s.Only = changes
		want := "state-list state-read " + observeDB + " state-write " + observeDB + " " + overlapSteps + " " + unchangedSteps + " state-write"
		if got := exploreRelease(t, s, sample()); got != want {
			t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
		}
	})
	t.Run("update_open", func(t *testing.T) {
		// The stateful service is left with its open update, "web" is
		// held back, and "cache" is handled.
		t.Parallel()
		s := databaseScenario(newDatabaseWorld, func(w *world) {
			live(w)
			dbUpdating(recorded)(w)
		}, changed, true)
		// Such a run closes its record as failed, and a run after it
		// writes a record of its own, which it closes as failed as well: a
		// failed run is not unchanged. The failed records are history.
		s.History = true
		want := "state-list state-read " + observeDB + " state-write " + observeDB + " " + unchangedSteps + " state-write"
		if got := explore(t, s, sample()); got != want {
			t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
		}
	})
}

// The record of a run that takes over the record of an interrupted run
// states the creation that the interrupted run was to make.
func TestContinued(t *testing.T) {
	tests := []struct {
		earlier, now, want string
	}{
		{"", "none", "none"},
		{"", "create", "create"},
		{"none", "create", "create"},
		{"create", "none", "create"},
		{"create", "create_from_record", "create"},
		{"create", "create", "create"},
		{"create_from_record", "none", "create_from_record"},
		{"create_from_record", "create", "create"},
		{"create_from_record", "create_from_record", "create_from_record"},
		{"none", "create_from_record", "create_from_record"},
		{"create", "stop", "stop"},
		{"unknown", "none", "none"},
	}
	for _, tt := range tests {
		if got := continued(tt.earlier, tt.now); got != tt.want {
			t.Errorf("continued(%q, %q): got %q, want %q", tt.earlier, tt.now, got, tt.want)
		}
	}
}

// When the work of the invocation has ended, the prepare phase begins no
// stateful service: the record is closed as the record of a server that
// was not started, and nothing is created.
//
// Spec: REL-033, CLI-032
func TestRollout_Prepare_WorkEnded(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareDatabaseWorld(t)
	server := w.direct(1)
	rollout, err := server.Open(t.Context(), w.databasePlan(renderService(t, dbConfig, dbName, dbImage)), Records{Missing: true})
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	ctx, end := context.WithCancelCause(t.Context())
	end(interrupt())
	report, err := rollout.Prepare(ctx)
	failure := structured(t, err)
	if failure.Code != exit.InterruptedSignal || failure.Class != exit.Interrupted || failure.Scope.Phase != phasePrepare {
		t.Errorf("error: got %+v, want the interruption by a signal in the prepare phase", failure)
	}
	if report.Outcome != ServerNotStarted || statefulOf(report) != "db:none:not_started" || reported(report) != "web:not_started" || w.statuses() != "1:new:failed/not_started " {
		t.Errorf("report: got %+v with the records %q, want a server that was not started", report, w.statuses())
	}
	if record, _ := w.readDB(); record != nil || len(w.dbContainers()) != 0 || len(w.volumes()) != 0 {
		t.Errorf("after the end of the work: got the record %+v, %d containers and the volumes %v, want nothing created", record, len(w.dbContainers()), w.volumes())
	}
}
