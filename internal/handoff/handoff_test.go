package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The release of the tests.
const (
	version  = "4f2a91c"
	manifest = "sha256:3f9a1c2b00000000000000000000000000000000000000000000000000000001"
	image    = "registry.example.com/shop@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	release  = "20261229-143015-3f9a1c2b"
)

// shop is the configuration of the tests: two servers, and three
// services of which worker is declared first, needs web and is replaced
// stop-first.
const shop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11}
  web2: {host: 203.0.113.12}
services:
  worker:
    servers: [web1, web2]
    command: [bin/worker]
    replacement: stop-first
    needs: [web]
  web:
    servers: [web1, web2]
    command: [bin/web]
  api:
    servers: [web1]
    command: [bin/api]
`

// request returns the request of a deployment of the configuration of
// the tests, for the values of --services and for what the servers hold.
func request(t *testing.T, services []string, observed map[string]planner.Observation) planner.Request {
	t.Helper()
	return requestOf(t.Context(), t, shop, services, observed)
}

// requestOf returns the request of a deployment of a configuration, with
// the image of the tests for every service.
func requestOf(ctx context.Context, t *testing.T, text string, services []string, observed map[string]planner.Observation) planner.Request {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(ctx, config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		t.Fatalf("Load: got error %v, want a configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		t.Fatalf("Resolve: got error %v, want an effective configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		t.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	scope, err := inv.Scope(nil, services)
	if err != nil {
		t.Fatalf("Scope: got error %v, want a scope", err)
	}
	r := planner.Request{
		Mode:      planner.ModeDeploy,
		Effective: effective,
		Inventory: inv,
		Scope:     scope,
		Options:   planner.Options{LimitedToServices: len(services) > 0},
		Release:   planner.Release{Version: version, ManifestHash: manifest, Images: map[string]definition.Image{}, Operator: "ana@laptop", ToolVersion: "1.0.0"},
		Now:       time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC),
		Observed:  observed,
	}
	for _, service := range inv.Services {
		r.Release.Images[service.Name] = definition.Image{Reference: image}
	}
	return r
}

// nothing returns the observation of servers that hold nothing yet.
func nothing(servers ...string) map[string]planner.Observation {
	observed := map[string]planner.Observation{}
	for _, server := range servers {
		observed[server] = Observation(deploy.Records{Missing: true})
	}
	return observed
}

// recordOf returns the succeeded record that a run of a plan writes on a
// server, with the entry of each member as the run fills it.
func recordOf(plan deploy.Plan, seq uint64) state.Release {
	record := state.Release{
		Format: state.Format, Release: plan.Release.ID, Seq: seq, Kind: state.ReleaseDeploy, Status: state.StatusSucceeded,
		ManifestHash: plan.Release.ManifestHash, Version: plan.Release.Version, Scope: state.Scope{All: true},
		Services: map[string]state.ReleaseService{}, Stateful: map[string]state.ReleaseStateful{},
		Operation: strings.Repeat("0", 32), Created: time.Date(2026, time.December, 29, 14, 31, 0, 0, time.UTC),
	}
	for _, member := range plan.Members {
		done := state.ResultDone
		record.Services[member.Service.Name] = state.ReleaseService{
			Image: member.Service.Definition.Image, Platform: member.Platform, DefinitionHash: member.Service.Definition.Hash,
			Definition: member.Rendered, Files: json.RawMessage("[]"), Assets: json.RawMessage("null"), Routes: json.RawMessage("[]"),
			Mode: string(member.Service.Mode), Result: &done,
		}
	}
	return record
}

// The run of a server takes what the planner returned for it: the
// release, every member with its wanted state in the order of the
// configuration, and the order of the run is the order of the plan.
//
// Spec: REL-004, REL-013, SVC-031
func TestPlan(t *testing.T) {
	draft, err := planner.Prepare(request(t, nil, nothing("web1", "web2")))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	if len(draft.Runs) != 2 {
		t.Fatalf("runs: got %d, want one for each server", len(draft.Runs))
	}
	run := draft.Runs[0]
	plan, err := Plan(run, nil)
	if err != nil {
		t.Fatalf("Plan: got error %v, want the plan of the run", err)
	}
	if plan.Namespace.Project() != "shop" || plan.Namespace.Environment() != "default" || plan.Limited {
		t.Errorf("plan: got the namespace %s/%s and limited %t, want shop/default and no limit", plan.Namespace.Project(), plan.Namespace.Environment(), plan.Limited)
	}
	if want := (deploy.Release{ID: release, ManifestHash: manifest, Version: version, Operator: "ana@laptop", ToolVersion: "1.0.0"}); plan.Release != want {
		t.Errorf("release: got %+v, want %+v", plan.Release, want)
	}
	var names []string
	needs := map[string][]string{}
	for _, member := range plan.Members {
		service := member.Service
		names = append(names, service.Name)
		needs[service.Name] = member.Needs
		d := service.Definition
		if d.Release != release || d.Image != image || !strings.HasPrefix(d.Hash, "1:") || d.RestartPolicy == "" || d.StopTimeout <= 0 || d.Readiness.Timeout <= 0 {
			t.Errorf("definition of %s: got %+v, want the definition of the release", service.Name, d)
		}
		rendered, err := definition.Decode(member.Rendered)
		if err != nil || rendered.Hash() != d.Hash || member.Platform != "linux/amd64" || member.NotSelected {
			t.Errorf("member %s: got the platform %q and a rendered definition with error %v, want the definition of the hash %s", service.Name, member.Platform, err, d.Hash)
		}
		if service.Namespace != plan.Namespace || service.Recreate || service.Former != nil {
			t.Errorf("service %s: got %+v, want the namespace of the plan, no recreation and no former definition on a first deployment", service.Name, service)
		}
	}
	if !slices.Equal(names, []string{"worker", "web", "api"}) || plan.Members[0].Service.Mode != deploy.StopFirst || plan.Members[1].Service.Mode != deploy.StartFirst {
		t.Errorf("members: got %q, want the services in the order of the configuration with their replacement modes", names)
	}
	// The run of the server orders the members as the plan shows them.
	order, err := deploy.Order(names, needs)
	if err != nil || !slices.Equal(order, run.Order) || !slices.Equal(order, []string{"web", "worker", "api"}) {
		t.Errorf("order: got %q from the run and %q from the plan (error %v), want web, worker, api from both", order, run.Order, err)
	}
	services, err := Services(run)
	if err != nil || len(services) != 3 || services[0].Name != "web" || services[1].Name != "worker" || services[2].Name != "api" {
		t.Errorf("Services: got %+v and error %v, want the wanted state of each member in the order of the run", services, err)
	}
}

// A server is unchanged for the planner exactly when it is unchanged for
// its run, and a stop-first member of a later run has the former
// definition of the records.
//
// Spec: REL-016, REL-019, REL-026
func TestPlan_AgainstTheRecordsOfARun(t *testing.T) {
	first, err := planner.Prepare(request(t, nil, nothing("web1", "web2")))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	records := map[string]deploy.Records{}
	observed := map[string]planner.Observation{}
	for _, run := range first.Runs {
		plan, err := Plan(run, nil)
		if err != nil {
			t.Fatalf("Plan: got error %v, want the plan of the run", err)
		}
		if plan.Unchanged(deploy.Records{Missing: true}, nil) {
			t.Errorf("first deployment on %s: got an unchanged server, want a run", run.Server)
		}
		record := recordOf(plan, 1)
		records[run.Server] = deploy.Records{Highest: 1, Newest: &record, Current: &record}
		observed[run.Server] = Observation(records[run.Server])
	}

	// The same deployment again, on servers that hold what it left. On
	// web2 the container of worker has exited.
	again, err := planner.Prepare(request(t, nil, observed))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	if !again.Decision.Continued || again.Decision.Release != release {
		t.Fatalf("decision: got %+v, want the continuation of %s", again.Decision, release)
	}
	compared := map[string]map[string]planner.Compared{}
	comparisons := map[string]map[string]deploy.Comparison{}
	for _, run := range again.Runs {
		compared[run.Server], comparisons[run.Server] = map[string]planner.Compared{}, map[string]deploy.Comparison{}
		for _, name := range run.Order {
			comparison := deploy.Comparison{Action: deploy.ActionUnchanged, Current: &state.Container{ID: "c1", Name: "shop-default-" + name}}
			if run.Server == "web2" && name == "worker" {
				comparison.Action = deploy.ActionReplace
			}
			comparisons[run.Server][name] = comparison
			compared[run.Server][name] = Compared(comparison)
		}
	}
	plan, err := again.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	for _, run := range again.Runs {
		converted, err := Plan(run, nil)
		if err != nil {
			t.Fatalf("Plan: got error %v, want the plan of the run", err)
		}
		_, runs := plan.Run(run.Server)
		if unchanged := converted.Unchanged(records[run.Server], comparisons[run.Server]); unchanged == runs || unchanged != (run.Server == "web1") {
			t.Errorf("%s: got unchanged %t for the run and a run %t in the plan, want web1 alone unchanged for both", run.Server, unchanged, runs)
		}
		worker := converted.Members[0].Service
		if worker.Former == nil || worker.Former.Release != release || worker.Former.Hash != worker.Definition.Hash {
			t.Errorf("former definition of worker on %s: got %+v, want the definition of the record", run.Server, worker.Former)
		}
	}

	// A run that is limited to a service describes the others from the
	// records.
	limited, err := planner.Prepare(request(t, []string{"web"}, observed))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	converted, err := Plan(limited.Runs[1], nil)
	if err != nil {
		t.Fatalf("Plan: got error %v, want the plan of the run", err)
	}
	if !converted.Limited || len(converted.Members) != 2 || !converted.Members[0].NotSelected || converted.Members[1].NotSelected {
		t.Fatalf("plan of a limited run: got %+v, want worker as not selected and web as selected", converted.Members)
	}
	kept := records["web2"].Current.Services["worker"]
	if got := converted.Members[0]; got.Service.Definition.Hash != kept.DefinitionHash || got.Service.Definition.Image != kept.Image || string(got.Rendered) != string(kept.Definition) {
		t.Errorf("member worker of a limited run: got %+v, want what the record holds", got)
	}
}

// A run that holds what the run of a server cannot carry out yet is not
// converted.
//
// Spec: REL-013, REL-022
func TestPlan_NotBuilt(t *testing.T) {
	draft, err := planner.Prepare(request(t, nil, nothing("web1", "web2")))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	tests := map[string]func(run *planner.Run){
		"service_that_is_not_planned": func(run *planner.Run) {
			run.Unplanned = []planner.Unplanned{{Service: "web", Key: "routes", Feature: "routes and the ingress", Milestone: "M6"}}
		},
		"removal": func(run *planner.Run) {
			run.Removals = []planner.Removal{{Service: "reports", Release: release}}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			run := draft.Runs[0]
			change(&run)
			var notBuilt *NotBuiltError
			if _, err := Plan(run, nil); !errors.As(err, &notBuilt) || notBuilt.Server != "web1" || len(notBuilt.Parts) != 1 || !strings.Contains(err.Error(), "web1") {
				t.Errorf("Plan: got error %v, want a *NotBuiltError for web1 with one part", err)
			}
		})
	}
	t.Run("release_without_an_identifier", func(t *testing.T) {
		run := draft.Runs[0]
		run.Release = ""
		if _, err := Plan(run, nil); err == nil {
			t.Errorf("Plan: got no error, want one for a run without a release identifier")
		}
	})
}

// Spec: CLI-014, REL-013
func TestConfirmationAndNotice(t *testing.T) {
	draft, err := planner.Prepare(request(t, nil, nothing("web1", "web2")))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	compared := map[string]map[string]planner.Compared{}
	for _, run := range draft.Runs {
		compared[run.Server] = map[string]planner.Compared{}
		for _, name := range run.Order {
			compared[run.Server][name] = Compared(deploy.Comparison{Action: deploy.ActionCreate})
		}
	}
	plan, err := draft.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	impact := plan.Impact()
	confirmation := Confirmation(impact, true)
	if !slices.Equal(confirmation.Impact, impact.Lines) || confirmation.Question != impact.Question || !confirmation.Preset || confirmation.Typed != "" {
		t.Errorf("Confirmation: got %+v, want the lines and the question of the impact, answered in advance", confirmation)
	}
	if !strings.Contains(strings.Join(confirmation.Impact, "\n"), "Project shop, environment default") || !strings.Contains(confirmation.Impact[1], "web1, web2") {
		t.Errorf("impact: got %q, want the project, the environment and the servers", confirmation.Impact)
	}
	notice := Notice(plan)
	if notice.Phase != output.PhasePreflight || notice.Text != plan.Text() || !strings.Contains(notice.Text, "create") {
		t.Errorf("Notice: got the phase %q and the text %q, want the text of the plan in the preflight phase", notice.Phase, notice.Text)
	}
	if got := Compared(deploy.Comparison{Action: deploy.ActionStop, Leftovers: 2, Stopped: true, Current: &state.Container{ID: "c1", Name: "shop-default-web"}}); got != (planner.Compared{Action: "stop", Leftovers: 2, Stopped: true}) {
		t.Errorf("Compared: got %+v, want the action and the leftovers", got)
	}
}

// shopDatabase is a configuration with a stateful service that web needs.
const shopDatabase = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11}
services:
  web:
    command: [bin/web]
    needs: [db]
  search:
    stateful: true
    image: "search:9"
    needs: [db]
  db:
    stateful: true
    image: "postgres:17"
    volumes:
      - pgdata:/var/lib/postgresql/data
`

// A run hands its stateful services to their comparison and to the run of
// its server: each with the definition that the configuration renders,
// which names no release, and each comparison goes back to the planner as
// it was made.
//
// Spec: REL-013, REL-023, DAT-007
func TestStateful(t *testing.T) {
	r := requestOf(t.Context(), t, shopDatabase, nil, nothing("web1"))
	draft, err := planner.Prepare(r)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	wanted, err := Stateful(draft.Runs[0])
	if err != nil || len(wanted) != 2 || wanted[0].Name != "search" || wanted[1].Name != "db" {
		t.Fatalf("Stateful: got %+v and error %v, want the two stateful services in the order of the run", wanted, err)
	}
	for _, service := range wanted {
		c := service.Container
		if !c.Stateful || c.Service != service.Name || c.Server != "web1" || c.Release != "" || c.Image != image || service.Operator != "ana@laptop" ||
			service.Namespace.Project() != "shop" || service.Namespace.Environment() != config.DefaultEnvironment {
			t.Errorf("wanted state of %s: got %+v, want the definition of the configuration without a release, for the project and environment", service.Name, service)
		}
	}

	comparison := deploy.StatefulComparison{
		Action: deploy.ActionCreate, State: deploy.StatefulNotDeployed, Leftovers: 1, Left: true, Differs: []string{deploy.DiffersImage},
		Volumes: []deploy.VolumeUse{{Name: "shop-default-pgdata", Exists: true}, {Name: "legacy", External: true}},
	}
	compared := ComparedStateful(comparison)
	if compared.Action != "create" || compared.Leftovers != 1 || compared.Stateful == nil || compared.Stateful.State != "not_deployed" || !compared.Stateful.Left ||
		!slices.Equal(compared.Stateful.Differs, []string{"image"}) ||
		!slices.Equal(compared.Stateful.Volumes, []planner.Volume{{Name: "shop-default-pgdata", Exists: true}, {Name: "legacy", External: true}}) {
		t.Errorf("ComparedStateful: got %+v with %+v, want every field of the comparison", compared, compared.Stateful)
	}

	// The plan of the run of the server names the wanted state of each
	// stateful service with the action of the plan.
	created := ComparedStateful(deploy.StatefulComparison{Action: deploy.ActionCreate, State: deploy.StatefulNotDeployed})
	plan, err := draft.Plan(map[string]map[string]planner.Compared{"web1": {
		"web": {Action: "create"}, "db": created, "search": created,
	}})
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	run, runs := plan.Run("web1")
	if !runs {
		t.Fatalf("run of web1: got none, want one")
	}
	converted, err := Plan(run, nil)
	if err != nil || len(converted.Stateful) != 2 {
		t.Fatalf("Plan: got %+v and error %v, want the plan of the run with two stateful services", converted.Stateful, err)
	}
	search, db := converted.Stateful[0], converted.Stateful[1]
	if search.Name != "search" || search.Action != "create" || search.Service == nil || search.Service.Name != "search" || !slices.Equal(search.Needs, []string{"db"}) ||
		db.Name != "db" || db.Service == nil || db.Left || len(db.Needs) != 0 {
		t.Errorf("stateful services of the plan: got %+v and %+v, want search, which needs db, and db, each with its wanted state", search, db)
	}

	// A stateful service whose image the command did not give is listed
	// and not handled.
	delete(r.Release.Images, "db")
	draft, err = planner.Prepare(r)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	if wanted, err := Stateful(draft.Runs[0]); err != nil || len(wanted) != 1 || wanted[0].Name != "search" {
		t.Errorf("Stateful without the image of db: got %+v and error %v, want search alone", wanted, err)
	}
	converted, err = Plan(draft.Runs[0], nil)
	if err != nil || len(converted.Stateful) != 2 || converted.Stateful[1].Name != "db" || converted.Stateful[1].Service != nil || converted.Stateful[1].Action != "none" {
		t.Errorf("Plan without the image of db: got %+v and error %v, want db listed without a wanted state", converted.Stateful, err)
	}
}

// held is the lock of the operation of a test, which is never lost.
type held struct{}

func (held) Check(context.Context) error { return nil }

// A deployment of a configuration with a stateful service, from the plan
// to the run of the server, against the model server: the comparison of
// the stateful service gives the plan its action, the run creates the
// stateful service in its prepare phase, before the service that needs
// it, and the same deployment again finds an unchanged server.
//
// Spec: REL-013, REL-019, REL-023, DAT-007, DAT-008
func TestStateful_FromThePlanToTheRun(t *testing.T) {
	for _, tool := range []string{"bash", "flock"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed: %v", tool, err)
		}
	}
	ctx := t.Context()
	clock := model.NewClock()
	server := model.New(t, clock, model.Options{})
	server.AddImage(model.Image{Volumes: []string{"/var/lib/postgresql/data"}}, image)
	if _, err := server.NetworkCreate(ctx, engine.NetworkSpec{Name: "shop-default-default"}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	namespace, err := state.NewNamespace("shop", config.DefaultEnvironment)
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	const operation = "00000000000000000000000000000001"
	server.Files().Hold(t, namespace.Lock(), operation)
	lock := namespace.Lock()
	reached := &deploy.Server{
		Name:   "web1",
		Engine: server,
		Lock:   held{},
		Directory: script.Directory{
			Runner:    server.Runner(),
			Root:      server.Files().Root(),
			Operation: operation,
			Locks:     []script.Lock{{File: lock.File, StepFile: lock.StepFile, HolderFile: lock.HolderFile}},
		},
		Reader:    script.Reader{Runner: server.Runner(), Root: server.Files().Root()},
		Clock:     clock,
		Operation: operation,
	}
	// deployment makes the steps of a command on the one server and
	// returns the plan and, where the plan holds a change, the report of
	// the run.
	deployment := func() (*planner.Plan, *deploy.Report) {
		records, err := reached.Records(ctx, namespace)
		if err != nil {
			t.Fatalf("Records: got %v, want no error", err)
		}
		r := requestOf(ctx, t, shopDatabase, nil, map[string]planner.Observation{"web1": Observation(records)})
		// The model has no service search.
		delete(r.Release.Images, "search")
		draft, err := planner.Prepare(r)
		if err != nil {
			t.Fatalf("Prepare: got error %v, want a draft", err)
		}
		compared := map[string]planner.Compared{}
		stateful, err := Stateful(draft.Runs[0])
		if err != nil {
			t.Fatalf("Stateful: got error %v, want the stateful services", err)
		}
		for _, service := range stateful {
			comparison, err := reached.CompareStateful(ctx, service)
			if err != nil {
				t.Fatalf("CompareStateful of %s: got %v, want no error", service.Name, err)
			}
			compared[service.Name] = ComparedStateful(comparison)
		}
		services, err := Services(draft.Runs[0])
		if err != nil {
			t.Fatalf("Services: got error %v, want the services", err)
		}
		for _, service := range services {
			comparison, err := reached.Compare(ctx, service)
			if err != nil {
				t.Fatalf("Compare of %s: got %v, want no error", service.Name, err)
			}
			compared[service.Name] = Compared(comparison)
		}
		plan, err := draft.Plan(map[string]map[string]planner.Compared{"web1": compared})
		if err != nil {
			t.Fatalf("Plan: got error %v, want a plan", err)
		}
		run, runs := plan.Run("web1")
		if !runs {
			return plan, nil
		}
		converted, err := Plan(run, nil)
		if err != nil {
			t.Fatalf("Plan: got error %v, want the plan of the run", err)
		}
		rollout, err := reached.Open(ctx, converted, records)
		if err != nil {
			t.Fatalf("Open: got %v, want no error", err)
		}
		if _, err := rollout.Prepare(ctx); err != nil {
			t.Fatalf("Prepare: got %v, want no error", err)
		}
		// The stateful service is current before an application service
		// is touched.
		if listed, err := server.ContainerList(ctx, nil); err != nil || len(listed) != 1 || listed[0].Name != "shop-default-db" || listed[0].State != engine.StateRunning {
			t.Errorf("containers after the prepare phase: got %+v and error %v, want the container of db alone, running", listed, err)
		}
		report, err := rollout.Run(ctx)
		if err != nil {
			t.Fatalf("Run: got %v, want no error", err)
		}
		return plan, &report
	}

	plan, report := deployment()
	if text := plan.Text(); !strings.Contains(text, "stateful service db: create from the configuration") || !strings.Contains(text, "volume shop-default-pgdata: new and empty") ||
		!strings.Contains(text, "stateful service search: left as it is: no image was given for the service") {
		t.Errorf("text of the plan: got\n%s\nwant the creation of db with its new volume, and search left as it is", text)
	}
	if report == nil || report.Outcome != deploy.ServerSucceeded || len(report.Stateful) != 2 {
		t.Fatalf("report: got %+v, want a succeeded server with two stateful services", report)
	}
	// db comes first: search needs it.
	if db, search := report.Stateful[0], report.Stateful[1]; search.Name != "search" || search.Action != "none" || search.Result != "" ||
		db.Name != "db" || db.Action != "create" || db.Result != state.ResultDone {
		t.Errorf("stateful services of the report: got %+v, want search listed and db created", report.Stateful)
	}
	volumes, err := server.VolumeList(ctx, map[string]string{deploy.LabelProject: "shop", deploy.LabelEnvironment: config.DefaultEnvironment})
	if err != nil || len(volumes) != 1 || volumes[0].Name != "shop-default-pgdata" {
		t.Errorf("volumes of the project and environment: got %+v and error %v, want the volume of db", volumes, err)
	}

	// The same deployment again: nothing needs to change.
	plan, report = deployment()
	if report != nil || !plan.Unchanged() || !strings.Contains(plan.Text(), "stateful service db: left as it is: its container exists and runs") {
		t.Errorf("second deployment: got the report %+v and the plan\n%s\nwant an unchanged server on which db is left as it is", report, plan.Text())
	}
}
