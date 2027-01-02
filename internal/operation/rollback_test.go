package operation

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// shopLater is the configuration at the time of a rollback: the commands
// of both services have changed since the releases of the tests were
// deployed. A rollback takes nothing of it into a container.
const shopLater = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
  web3: {host: 203.0.113.13, user: deploy}
deploy:
  batch_size: 2
services:
  web:
    servers: [web1, web2, web3]
    command: [bin/web, --later]
  worker:
    servers: [web1, web2, web3]
    command: [bin/worker, --later]
    replacement: stop-first
    needs: [web]
`

// The boundaries of one server in a rollback from the second release to
// the first one, by their number on that server: the run of
// TestScenario_RollbackInterrupted has 55 on each server. A rollback
// reads every release record, so it reads one record more than the
// deployment over a previous release.
const (
	atRollbackWebCurrent = 24 // the write that makes the restored container of web current
	atRollbackWorkerMark = 32 // the point of no return of worker
	atRollbackEndEntry   = 55 // the end entry of the audit log
)

// The steps of a rollback from the second release to the first one on a
// server: the reading of every release record, the lookup of the one
// image of both services, which the plan states and which is not looked
// up a second time before the rollout, the comparison of the two
// services, and the retention after the record was closed.
const (
	rollbackRead      = "state-list state-read state-read state-list " + imageSteps + " " + compareSteps + " " + compareSteps
	rollbackRetention = "state-list state-read state-read state-read ContainerList state-list state-read state-read state-list state-list"
	rollbackSteps     = startSteps + " " + rollbackRead + " " + routeSteps + " state-write " + overlapSteps + " " + stopFirstSteps + " state-write " + rollbackRetention + " " + endSteps
)

// The records of the servers after a rollback from the second release to
// the first one.
const rolledBack = "1:one:succeeded 2:two:succeeded 3:one:succeeded"

// configured returns the effective configuration and the inventory of a
// text: the configuration at the time of a rollback.
func (w *world) configured(text string) (*config.Effective, *inventory.Inventory) {
	w.tb.Helper()
	dir := w.tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		w.tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: toolVersion})
	if err != nil {
		w.tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		w.tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		w.tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	return effective, inv
}

// rollbackRequest returns the request of a rollback on every server of
// the world, with the option --yes, for the run with a number. release
// is the release that the command line names, or empty. The images of
// the tests declare a health check with a start period, which no record
// holds.
func (w *world) rollbackRequest(run int, release string, reach Reach, events Reporter) RollbackRequest {
	w.tb.Helper()
	declared := definition.Image{HealthCheck: true, StartPeriod: true}
	return RollbackRequest{
		Operation: operationOf(run),
		Plan: planner.RollbackRequest{
			Effective:   w.effective,
			Inventory:   w.inventory,
			Servers:     slices.Clone(w.inventory.Servers),
			Release:     release,
			Operator:    operator,
			ToolVersion: toolVersion,
			Images:      map[string]definition.Image{imageOne: declared, imageTwo: declared},
		},
		Yes:     true,
		Servers: reach,
		Events:  events,
		Clock:   w.clock,
	}
}

// rollback runs one rollback with an interruption, as attempt runs a
// deployment: through an injector, with the monitor of the invariants on
// every server. change changes the request before the run, or is nil.
func (w *world) rollback(ctx context.Context, run int, release string, interruption fault.Interruption, change func(*RollbackRequest)) attempt {
	w.tb.Helper()
	return w.watched(ctx, interruption, func(ctx context.Context, reach fleet, events *recorder, held *locks) Result {
		request := w.rollbackRequest(run, release, reach, events)
		request.take = held.take
		if change != nil {
			change(&request)
		}
		return Rollback(ctx, request)
	})
}

// rollbackOnce runs one rollback against the servers themselves and
// returns its result with what it reported. No lock stays held, and the
// result agrees with itself.
func (w *world) rollbackOnce(run int, release string, change func(*RollbackRequest)) (Result, *recorder) {
	w.tb.Helper()
	events := &recorder{}
	request := w.rollbackRequest(run, release, w.direct(), events)
	if change != nil {
		change(&request)
	}
	result := Rollback(w.tb.Context(), request)
	w.locksFree(w.tb.Context())
	w.consistent(result)
	return result, events
}

// asked makes a rollback ask its question, with the answer of a person
// at a terminal.
func asked(answer string) func(*RollbackRequest) {
	return func(request *RollbackRequest) {
		request.Yes = false
		request.Events.(*recorder).interactive = true
		request.Answers = strings.NewReader(answer)
	}
}

// plansOf returns the plans of a rollback that were shown, in their
// order.
func (r *recorder) plansOf() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var plans []string
	for _, e := range r.events {
		if notice, is := e.(output.Notice); is && strings.HasPrefix(notice.Text, "Plan of the rollback") {
			plans = append(plans, notice.Text)
		}
	}
	return plans
}

// upgraded brings every server of the world to the first release of the
// tests and then to the second one, by two deployments.
func (w *world) upgraded() {
	w.tb.Helper()
	w.deployed()
	result, events := w.deployOnce(90, w.two())
	if result.Class != exit.Success {
		w.tb.Fatalf("deployment of the starting state: got the exit class %d with %v, want 0", result.Class, events.errorsOf())
	}
}

// history returns the release records of a server that can be read, the
// newest first.
func (w *world) history(name string) []state.Release {
	w.tb.Helper()
	files := w.servers[name].Files()
	names, err := files.ReadDir(w.tb.Context(), w.namespace.ReleasesDir())
	if err != nil {
		return nil
	}
	var records []state.Release
	for _, file := range names {
		data, err := files.ReadFile(w.tb.Context(), w.namespace.ReleasesDir()+"/"+file)
		if err != nil {
			w.tb.Fatalf("read %s: got %v, want no error", file, err)
		}
		if record, err := state.DecodeRelease(file, data); err == nil {
			records = append(records, record)
		}
	}
	slices.SortFunc(records, func(a, b state.Release) int {
		switch {
		case a.Seq > b.Seq:
			return -1
		case a.Seq < b.Seq:
			return 1
		}
		return 0
	})
	return records
}

// returned fails the test unless every server is back on the first
// release of the tests: its current release is that release, no record
// is pending, one running container of each service was created from the
// definitions of the release, and nothing is left open. A server that the
// run before never reached keeps the record of its deployment as the
// newest succeeded one.
func (w *world) returned() {
	w.tb.Helper()
	release, word := releaseOne, word(releaseOne)
	for _, name := range w.names {
		server := w.servers[name]
		open, err := fault.Settled(w.tb.Context(), server, server.Files())
		if err != nil {
			w.tb.Fatalf("observe %s: got %v, want no error", name, err)
		}
		for _, line := range open {
			w.tb.Errorf("%s after the rollback: got %s, want nothing left open", name, line)
		}
		if got, want := w.serving(name), "web:"+word+":running worker:"+word+":running"; got != want {
			w.tb.Errorf("containers of %s: got %q, want %q", name, got, want)
		}
		history := w.history(name)
		if derived := state.DeriveServer(history, nil); derived.Current != release {
			w.tb.Errorf("current release of %s: got %q with the records %q, want %q", name, derived.Current, w.records(name), release)
		}
		for _, record := range history {
			if record.Status == state.StatusPending {
				w.tb.Errorf("records of %s: got %q, want no pending record", name, w.records(name))
			}
		}
	}
}

// created describes the containers of the two services on a server by
// what they were created from: the image, the command, the release and
// the definition hash of each.
func (w *world) created(name string) string {
	w.tb.Helper()
	server := w.servers[name]
	listed, err := server.ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var parts []string
	for _, summary := range listed {
		container, err := server.ContainerInspect(w.tb.Context(), summary.ID)
		if err != nil {
			w.tb.Fatalf("ContainerInspect: got %v, want no error", err)
		}
		labels := container.Labels
		parts = append(parts, labels[deploy.LabelService]+" "+container.Image+" "+strings.Join(container.Command, ",")+" "+word(labels[deploy.LabelRelease])+" "+labels[deploy.LabelHash])
	}
	slices.Sort(parts)
	return strings.Join(parts, "; ")
}

// identities returns the identifiers of the containers of the project on
// a server, with the state of each.
func (w *world) identities(name string) string {
	w.tb.Helper()
	listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelProject: "shop"})
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var parts []string
	for _, c := range listed {
		parts = append(parts, c.ID+":"+string(c.State))
	}
	slices.Sort(parts)
	return strings.Join(parts, " ")
}

// A rollback brings every server back to the previous release: every
// server runs the containers of the stored definitions of that release
// again, whatever the configuration states at the time of the rollback,
// and has a new record of the kind rollback with the identifier of the
// restored release. The steps of one story, on the same servers:
//
//   - With one release only, no previous release exists: the rollback is
//     refused with nothing changed.
//   - Without --yes and without a terminal, the plan is printed, and the
//     rollback ends with exit class 4 before a lock is taken.
//   - With the answer of a person, the plan is shown before the lock and
//     again under it, and the servers return to the first release.
//   - The same rollback a second time changes nothing: every server is
//     unchanged, and no container is created or removed.
//   - A second rollback without an identifier names the release that was
//     current before the first one.
//   - A rollback that is limited to a service restores that service
//     alone, and its record describes the other one as it keeps running.
//
// Cases REL-038-1 without the requests to a routed service, REL-038-4,
// REL-038-5 and REL-040-1 without the hook entry.
//
// Spec: REL-038, REL-039, REL-040, REL-004, REL-005, REL-006, REL-007, REL-019, REL-034, STA-025, CLI-014
func TestRollback_ToThePreviousRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	first := map[string]string{}
	for _, name := range w.names {
		first[name] = w.created(name)
	}

	// No previous release exists.
	result, _ := w.rollbackOnce(1, "", nil)
	if result.Class != exit.Refused || codes(result) != "rollback.no_previous_release/4" || result.StateAfter != output.AfterUnchanged || result.Release != "" {
		t.Fatalf("rollback without a previous release: got the class %d, %q and the state %s, want 4, the code rollback.no_previous_release and unchanged", result.Class, codes(result), result.StateAfter)
	}
	if failure := result.Errors[0]; !strings.Contains(failure.Cause, "web1: none, current release "+releaseOne) || failure.Observed != "nothing was changed" || !strings.Contains(failure.Next[len(failure.Next)-1].Command, "starshift rollback <release>") {
		t.Errorf("error: got %+v, want the previous release of every server, nothing changed and the request for an identifier", failure)
	}
	for _, name := range w.names {
		if got := w.records(name); got != untouched {
			t.Errorf("records of %s: got %q, want %q", name, got, untouched)
		}
		if got, want := w.entries(name, 1), "start end:not_started:4:rollback.no_previous_release"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
		if got := w.created(name); got != first[name] {
			t.Errorf("containers of %s: got %q, want them untouched", name, got)
		}
	}

	w.seed(90, w.two())

	// No terminal and no --yes: the plan is printed, and nothing is asked.
	result, events := w.rollbackOnce(2, "", func(request *RollbackRequest) { request.Yes = false })
	if result.Class != exit.Refused || codes(result) != "confirmation.required/4" || len(events.plansOf()) != 1 || len(events.questions) != 1 {
		t.Errorf("rollback without --yes and without a terminal: got the class %d and %q with %d plans and %d confirmations, want 4, confirmation.required, one plan and one confirmation", result.Class, codes(result), len(events.plansOf()), len(events.questions))
	}
	if got := w.entries(web1, 2); got != "" || w.records(web1) != completed {
		t.Errorf("after the refusal: got the audit entries %q and the records %q of %s, want no lock taken and nothing changed", got, w.records(web1), web1)
	}

	// The rollback, confirmed by a person. The configuration of that
	// moment states other commands for both services.
	effective, inv := w.configured(shopLater)
	run := w.rollback(t.Context(), 3, "", plain(), func(request *RollbackRequest) {
		asked("y\n")(request)
		request.Plan.Effective, request.Plan.Inventory = effective, inv
	})
	result = run.result
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded || result.StateAfter != output.AfterChanged {
		t.Fatalf("result: got the class %d, the outcome %s and the state %s with %s, want 0, succeeded and changed", result.Class, result.Outcome, result.StateAfter, codes(result))
	}
	// The target is resolved once and named with its identifier.
	if result.Release != releaseOne || result.Version != versionOne || result.Rollback == nil || result.Rollback.Target.Release != releaseOne || result.Rollback.Target.Named || result.Mixed {
		t.Errorf("result: got the release %q and the version %q with the plan %+v, want the previous release %q with its version", result.Release, result.Version, result.Rollback, releaseOne)
	}
	for index, name := range w.names {
		// The engine of a server is asked first. The servers are read
		// before the lock is taken, and again under it.
		if got, want := run.boundaries(name), identifySteps+" "+rollbackRead+" "+strings.TrimPrefix(rollbackSteps, identifySteps+" "); got != want {
			t.Errorf("boundaries of %s:\n got %q\nwant %q", name, got, want)
		}
		if server := result.Servers[index]; server.Outcome != output.ServerSucceeded || server.Before != releaseTwo || server.Current != releaseOne {
			t.Errorf("result of %s: got %+v, want a server that succeeded from %s to %s", name, server, releaseTwo, releaseOne)
		}
		if got, want := servicesOf(result, name), "web:done worker:done"; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
		// The containers are those of the definitions of the first
		// release: its image, its command and its definition hash.
		if got := w.created(name); got != first[name] || !strings.Contains(got, "web "+imageOne+" bin/web one ") || strings.Contains(got, "--later") {
			t.Errorf("containers of %s:\n got %q\nwant those of the first release, %q", name, got, first[name])
		}
		if got := w.records(name); got != rolledBack {
			t.Errorf("records of %s: got %q, want %q", name, got, rolledBack)
		}
		if got, want := w.entries(name, 3), "start end:one:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
		// The record of the rollback: its kind, the identifier, the
		// version and the manifest hash of the restored release, the
		// release that was current before, and the stored definitions.
		history := w.history(name)
		newest, source := history[0], history[2]
		if newest.Kind != state.ReleaseRollback || newest.Release != releaseOne || newest.Version != versionOne || newest.ManifestHash != manifestOne ||
			newest.Previous == nil || *newest.Previous != releaseTwo || !newest.Scope.All || newest.Operation != operationOf(3) {
			t.Errorf("record of the rollback on %s: got %+v, want a record of the kind rollback of %s with the scope all", name, newest, releaseOne)
		}
		if source.Kind != state.ReleaseDeploy || source.Status != state.StatusSucceeded || source.Seq != 1 {
			t.Errorf("record 1 of %s: got the kind %s and the status %s, want the unchanged record of the deployment", name, source.Kind, source.Status)
		}
		for _, service := range []string{web, worker} {
			got, want := newest.Services[service], source.Services[service]
			if got.Image != want.Image || got.DefinitionHash != want.DefinitionHash || string(got.Definition) != string(want.Definition) || got.Mode != want.Mode || got.Result == nil || *got.Result != state.ResultDone {
				t.Errorf("entry of %s in the record of the rollback on %s: got %+v, want the image, the definition and the mode of the record of the release, with the result done", service, name, got)
			}
		}
	}
	w.returned()
	// The plan was shown before the question and again under the lock:
	// with the target and its identifier, the checks, and what a rollback
	// does not restore. The question names the target.
	plans := run.events.plansOf()
	if len(plans) != 2 {
		t.Fatalf("plans that were shown: got %d, want 2", len(plans))
	}
	for _, plan := range plans {
		for _, part := range []string{"Target: release " + releaseOne, "Checks before anything changes:", "Never restored or changed by a rollback:", "stateful services", "starshift rollback " + releaseOne} {
			if !strings.Contains(plan, part) {
				t.Errorf("plan: got %q, want %q in it", plan, part)
			}
		}
	}
	if !strings.Contains(plans[0], "the previous release of every targeted server") || !strings.Contains(plans[1], "as it was resolved before the lock was taken") {
		t.Errorf("plans: got the targets of %q and %q, want the previous release, resolved once", plans[0], plans[1])
	}
	if questions := run.events.questions; len(questions) != 1 || questions[0].Preset || !strings.Contains(questions[0].Question, releaseOne) || !strings.Contains(strings.Join(questions[0].Impact, "\n"), "Not rolled back: data in volumes") {
		t.Errorf("confirmations: got %+v, want one question that names the target and states what is not rolled back", questions)
	}

	// The same rollback a second time.
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.identities(name)
	}
	result, events = w.rollbackOnce(4, releaseOne, nil)
	if result.Class != exit.Success || result.Outcome != output.OutcomeUnchanged || result.StateAfter != output.AfterUnchanged || outcomes(result) != "web1:unchanged web2:unchanged web3:unchanged" {
		t.Errorf("second rollback: got the class %d, the outcome %s and %q with %s, want 0, unchanged and every server unchanged", result.Class, result.Outcome, outcomes(result), codes(result))
	}
	if got, want := events.phases(), "lock:done preflight:done prepare:skipped rollout:skipped finalise:done"; got != want {
		t.Errorf("phases of the second rollback: got %q, want %q", got, want)
	}
	for _, name := range w.names {
		if got := w.identities(name); got != before[name] {
			t.Errorf("containers of %s after the second rollback: got %q, want the same containers, %q", name, got, before[name])
		}
		if got := w.records(name); got != rolledBack {
			t.Errorf("records of %s after the second rollback: got %q, want %q", name, got, rolledBack)
		}
		if got, want := w.entries(name, 4), "start end:one:unchanged:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
	}

	// A second rollback without an identifier: its target is relative to
	// the current release.
	result, events = w.rollbackOnce(5, "", asked("\n"))
	if result.Class != exit.Refused || result.Outcome != output.OutcomeDeclined || len(events.questions) != 1 || !strings.Contains(events.questions[0].Question, releaseTwo) {
		t.Errorf("rollback without an identifier after the first one: got the class %d and the outcome %s with %+v, want a declined question that names %s", result.Class, result.Outcome, events.questions, releaseTwo)
	}

	// The return of web alone to the second release.
	result, _ = w.rollbackOnce(6, releaseTwo, func(request *RollbackRequest) { request.Plan.Services = []string{web} })
	if result.Class != exit.Success || outcomes(result) != "web1:succeeded web2:succeeded web3:succeeded" {
		t.Fatalf("rollback that is limited to web: got the class %d and %q with %s, want 0 and every server succeeded", result.Class, outcomes(result), codes(result))
	}
	for _, name := range w.names {
		if got, want := w.serving(name), "web:two:running worker:one:running"; got != want {
			t.Errorf("containers of %s: got %q, want %q", name, got, want)
		}
		if got, want := servicesOf(result, name), "web:done"; got != want {
			t.Errorf("services of %s: got %q, want %q", name, got, want)
		}
		newest := w.history(name)[0]
		if newest.Kind != state.ReleaseRollback || newest.Release != releaseTwo || newest.Scope.All || !slices.Equal(newest.Scope.Services, []string{web}) || newest.Seq != 4 {
			t.Errorf("record of the limited rollback on %s: got %+v, want record 4 of the kind rollback of %s with the scope web", name, newest, releaseTwo)
		}
		// The record describes the container of worker that keeps
		// running.
		if entry := newest.Services[worker]; entry.Image != imageOne || entry.Result != nil {
			t.Errorf("entry of worker in the limited record on %s: got %+v, want the image of the container that keeps running and no result", name, entry)
		}
		if entry := newest.Services[web]; entry.Image != imageTwo || entry.Result == nil || *entry.Result != state.ResultDone {
			t.Errorf("entry of web in the limited record on %s: got %+v, want the image of the restored release with the result done", name, entry)
		}
		open, err := fault.Settled(t.Context(), w.servers[name], w.servers[name].Files())
		if err != nil || len(open) > 0 {
			t.Errorf("%s after the limited rollback: got %v and %v, want nothing left open", name, open, err)
		}
	}
}

// After a deployment that failed on one server of its first batch, one
// server is on the new release and two are on the previous one. A
// rollback without an identifier is refused, because the previous
// releases of the servers are not one release: it lists them and changes
// nothing. The rollback with the identifier that the failed deployment
// printed brings the one server back and leaves the others unchanged.
//
// Cases REL-038-2 and REL-038-3, and the rollback of case REL-035-1.
//
// Spec: REL-038, REL-006, REL-028, REL-034, REL-035, REL-019, STA-025
func TestRollback_AfterAFailedDeployment(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	w.broken(web2, imageTwo)
	failed, _ := w.deployOnce(90, w.two())
	if failed.Class != exit.Partial || outcomes(failed) != "web1:succeeded web2:failed web3:not_started" {
		t.Fatalf("deployment of the starting state: got the class %d and %q, want 5 with one server on the new release", failed.Class, outcomes(failed))
	}
	// The failed deployment printed the rollback that returns web1.
	printed := false
	for _, next := range failed.Next {
		printed = printed || next.Command == "starshift rollback "+releaseOne+" --servers web1"
	}
	if !printed {
		t.Fatalf("next actions of the failed deployment: got %+v, want the rollback of web1 with the identifier %s", failed.Next, releaseOne)
	}
	records := map[string]string{
		web1: completed,
		web2: "1:one:succeeded 2:two:failed/error",
		web3: notStarted,
	}

	result, _ := w.rollbackOnce(1, "", nil)
	if result.Class != exit.Refused || codes(result) != "rollback.previous_releases_differ/4" || result.StateAfter != output.AfterUnchanged {
		t.Fatalf("rollback without an identifier: got the class %d, %q and the state %s, want 4, the code rollback.previous_releases_differ and unchanged", result.Class, codes(result), result.StateAfter)
	}
	for _, part := range []string{"web1: " + releaseOne + ", current release " + releaseTwo, "web2: none, current release " + releaseOne, "web3: none, current release " + releaseOne} {
		if !strings.Contains(result.Errors[0].Cause, part) {
			t.Errorf("error: got the cause %q, want %q in it", result.Errors[0].Cause, part)
		}
	}
	for _, name := range w.names {
		if got := w.records(name); got != records[name] {
			t.Errorf("records of %s after the refusal: got %q, want %q", name, got, records[name])
		}
	}
	if got, want := w.serving(web1), "web:two:running worker:two:running"; got != want {
		t.Errorf("containers of %s after the refusal: got %q, want %q", web1, got, want)
	}

	run := w.rollback(t.Context(), 2, releaseOne, plain(), nil)
	result = run.result
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded || outcomes(result) != "web1:succeeded web2:unchanged web3:unchanged" || result.Mixed {
		t.Fatalf("rollback to %s: got the class %d, the outcome %s and %q with %s, want 0, succeeded and web1 alone changed", releaseOne, result.Class, result.Outcome, outcomes(result), codes(result))
	}
	if target := result.Rollback.Target; !target.Named || target.Release != releaseOne {
		t.Errorf("target: got %+v, want the named release %s", target, releaseOne)
	}
	records[web1] = rolledBack
	audit := map[string]string{web1: "start end:one:succeeded:0", web2: "start end:one:unchanged:0", web3: "start end:one:unchanged:0"}
	for _, name := range w.names {
		if got := w.records(name); got != records[name] {
			t.Errorf("records of %s: got %q, want %q", name, got, records[name])
		}
		if got := w.entries(name, 2); got != audit[name] {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, audit[name])
		}
	}
	// A server that is unchanged is read and nothing else.
	if got, want := run.boundaries(web3), startSteps+" "+rollbackRead+" "+routeSteps+" "+endSteps; got != want {
		t.Errorf("boundaries of %s:\n got %q\nwant %q", web3, got, want)
	}
	// With --yes the plan is computed under the lock, printed and carried
	// out: the confirmation is printed and not asked.
	if plans, questions := run.events.plansOf(), run.events.questions; len(plans) != 1 || len(questions) != 1 || !questions[0].Preset {
		t.Errorf("plans and confirmations: got %d plans and %+v, want one plan and one confirmation that --yes answers", len(plans), questions)
	}
	w.returned()
}

// A rollback has read the records, shown its plan and asked, and a
// deployment by another operator completes before the rollback takes the
// locks: the plan that is computed under the lock differs from the one
// that was shown, and the rollback ends with exit class 4 with no
// service replaced. A rollback to the release then finds every container
// matching and another release current: it writes a record of the kind
// rollback and changes no container.
//
// Case REL-038-6.
//
// Spec: REL-038, REL-019, CLI-014, STA-008
func TestRollback_PlanChangedBeforeTheLock(t *testing.T) {
	t.Parallel()
	w := seeded(t, shop)
	other := ""
	result, events := w.rollbackOnce(1, "", func(request *RollbackRequest) {
		request.Yes = false
		request.Events.(*recorder).interactive = true
		request.Answers = &answering{answer: "y\n", meantime: func() {
			// Another operator deploys the first version again, which
			// creates a new release.
			w.clock.Advance(time.Second)
			w.seed(91, w.one())
			other = w.history(web1)[0].Release
		}}
	})
	if result.Class != exit.Refused || result.Outcome != output.OutcomeRefused || codes(result) != "plan.not_confirmed/4" {
		t.Fatalf("result: got the class %d, the outcome %s and %q, want 4, refused and the code plan.not_confirmed", result.Class, result.Outcome, codes(result))
	}
	failure := result.Errors[0]
	if !strings.Contains(failure.Message, "another current release on web1") || failure.Observed != "nothing was changed" || !strings.Contains(failure.Next[0].Command, "starshift rollback "+releaseOne) {
		t.Errorf("error: got %+v, want the current release of web1 that was not shown, nothing changed, and the rollback with its identifier", failure)
	}
	if other == "" || other == releaseOne || other == releaseTwo || len(events.plansOf()) != 2 {
		t.Fatalf("the deployment in the meantime: got the release %q and %d plans, want a new release and the plan shown twice", other, len(events.plansOf()))
	}
	created := map[string]string{}
	for _, name := range w.names {
		created[name] = w.identities(name)
		if got, want := w.records(name), "1:one:succeeded 2:two:succeeded 3:one:succeeded"; got != want || w.history(name)[0].Kind != state.ReleaseDeploy {
			t.Errorf("records of %s: got %q, want %q with the record of the deployment as the newest", name, got, want)
		}
		if got, want := w.entries(name, 1), "start end:one:not_started:4:plan.not_confirmed"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
	}

	// The containers run the definitions of the first release, under
	// another release.
	result, _ = w.rollbackOnce(2, releaseOne, nil)
	if result.Class != exit.Success || outcomes(result) != "web1:succeeded web2:succeeded web3:succeeded" {
		t.Fatalf("rollback to %s: got the class %d and %q with %s, want 0 and every server succeeded", releaseOne, result.Class, outcomes(result), codes(result))
	}
	for index, name := range w.names {
		if got := w.identities(name); got != created[name] {
			t.Errorf("containers of %s: got %q, want no container changed, %q", name, got, created[name])
		}
		newest := w.history(name)[0]
		if newest.Kind != state.ReleaseRollback || newest.Release != releaseOne || newest.Seq != 4 || newest.Status != state.StatusSucceeded || newest.Previous == nil || *newest.Previous != other {
			t.Errorf("newest record of %s: got %+v, want a succeeded record of the kind rollback of %s", name, newest, releaseOne)
		}
		if server := result.Servers[index]; server.Before != other || server.Current != releaseOne || servicesOf(result, name) != "web:done worker:done" {
			t.Errorf("result of %s: got %+v, want the server from %s to %s", name, server, other, releaseOne)
		}
	}
	if !recordOnly(result) {
		t.Errorf("plan: got %+v, want every server with only the record of the release written", result.Plan.Servers)
	}
	w.returned()
}

// recordOnly reports whether the plan of a result holds no change to a
// container on any server and a record on every one.
func recordOnly(result Result) bool {
	for _, server := range result.Plan.Servers {
		if server.Status != planner.StatusRollout || !server.RecordOnly {
			return false
		}
	}
	return len(result.Plan.Servers) > 0
}

// Before a rollback changes anything, with the lock held on every
// targeted server, the source record of the release must exist on every
// one of them in a form that this version reads. The record of the first
// release is no longer kept on one server and cannot be parsed on
// another: the rollback ends with exit class 4, every failed check is
// reported with its server, and no service on any server is touched,
// also not on the server whose record is sound.
//
// Case REL-039-3.
//
// Spec: REL-039, REL-038, REL-029, STA-005
func TestRollback_ChecksBeforeAnythingChanges(t *testing.T) {
	t.Parallel()
	w := seeded(t, shop)
	file, err := w.namespace.ReleaseFile(1, releaseOne)
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	w.servers[web2].Files().WriteFile(t, file, []byte(`{"format": 1, "rel`))
	if err := os.Remove(filepath.Join(w.servers[web3].Files().Root(), filepath.FromSlash(file))); err != nil {
		t.Fatalf("remove the record: got %v, want no error", err)
	}
	before := map[string]string{}
	for _, name := range w.names {
		before[name] = w.identities(name) + " | " + w.records(name)
	}

	result, events := w.rollbackOnce(1, releaseOne, nil)
	if result.Class != exit.Refused || result.Outcome != output.OutcomeRefused || result.StateAfter != output.AfterUnchanged ||
		codes(result) != "rollback.record_unreadable/4@web2 rollback.record_missing/4@web3" || outcomes(result) != "web1:not_started web2:not_started web3:not_started" {
		t.Fatalf("result: got the class %d, the outcome %s, %q and %q, want 4, refused and one error for each of web2 and web3", result.Class, result.Outcome, codes(result), outcomes(result))
	}
	for _, failure := range result.Errors {
		if !strings.Contains(failure.Message, failure.Scope.Server) || !strings.Contains(failure.Message, releaseOne) || failure.Observed != "nothing was changed on any server" || failure.Scope.Phase != string(output.PhasePreflight) {
			t.Errorf("error: got %+v, want the server and the release in the message, nothing changed, and the preflight phase", failure)
		}
	}
	if got, want := events.phases(), "lock:done preflight:failed finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	// The plan with its checks is shown before the refusal.
	plans := events.plansOf()
	if len(plans) != 1 || !strings.Contains(plans[0], "The rollback is refused: a check failed.") || !strings.Contains(plans[0], "web3: refused") || !strings.Contains(plans[0], "web1: passed: record 1") {
		t.Errorf("plans: got %q, want one plan that states the refusal and the result of the check on every server", plans)
	}
	audit := map[string]string{
		web1: "start end:one:not_started:4:rollback.record_unreadable",
		web2: "start end:one:not_started:4:rollback.record_unreadable",
		web3: "start end:one:not_started:4:rollback.record_missing",
	}
	for _, name := range w.names {
		if got := w.identities(name) + " | " + w.records(name); got != before[name] {
			t.Errorf("%s after the refusal:\n got %q\nwant nothing changed, %q", name, got, before[name])
		}
		if got := w.entries(name, 1); got != audit[name] {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, audit[name])
		}
	}
}

// A rollback runs the hook points of a deployment without pre-switch
// (HKS-004): an entry at pre-switch does not concern it. A plan that
// holds what this version does not carry out, here an entry at another
// hook point for a caller that runs no entries, is refused before anything changes, and the error
// proposes the rollback with its identifier. A rollback that is limited
// to servers neither contacts nor changes the others.
//
// Spec: REL-038, REL-029, HKS-004
func TestRollback_PlanThatIsNotBuilt(t *testing.T) {
	t.Parallel()
	const shopNotified = shop + `hooks:
  post-deploy:
    - {run: bin/notify}
`
	tests := []struct {
		name  string
		text  string
		class exit.Class
		code  string
		audit string
	}{
		{name: "entry_at_pre_switch", text: shopHook, class: exit.Success, audit: "start end:one:succeeded:0"},
		{name: "entry_at_post_deploy", text: shopNotified, class: exit.Refused, code: "plan.not_built/4", audit: "start end:one:not_started:4:plan.not_built"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := seeded(t, shop)
			effective, inv := w.configured(tt.text)
			events := &recorder{}
			request := w.rollbackRequest(1, "", w.direct(), events)
			request.Plan.Effective, request.Plan.Inventory = effective, inv
			// One server suffices here.
			request.Plan.Servers, request.Plan.LimitedToServers = request.Plan.Servers[:1], true
			result := Rollback(t.Context(), request)
			w.locksFree(t.Context())
			if len(result.Servers) != 1 || result.Class != tt.class || codes(result) != tt.code {
				t.Fatalf("result: got the class %d and %q for %d servers, want %d and %q for web1", result.Class, codes(result), len(result.Servers), tt.class, tt.code)
			}
			if got := w.entries(web1, 1); got != tt.audit {
				t.Errorf("audit entries of %s: got %q, want %q", web1, got, tt.audit)
			}
			if got := w.records(web2); got != completed || w.entries(web2, 1) != "" {
				t.Errorf("%s, which is not targeted: got the records %q and the audit entries %q, want it neither contacted nor changed", web2, got, w.entries(web2, 1))
			}
			plan := events.plansOf()[0]
			if strings.Contains(plan, "pre-switch: 1 entry") || !strings.Contains(plan, "Not targeted: web2, web3") {
				t.Errorf("plan: got %q, want no entry of pre-switch among its hook points, and the servers that are not targeted", plan)
			}
			if tt.class == exit.Success {
				if got := w.records(web1); got != rolledBack {
					t.Errorf("records of %s: got %q, want %q", web1, got, rolledBack)
				}
				return
			}
			failure := result.Errors[0]
			if !strings.Contains(failure.Cause, "the hook point post-deploy has 1 entries") || failure.Observed != "nothing was changed" || failure.Next[0].Command != "starshift rollback "+releaseOne+" --servers web1" {
				t.Errorf("error: got %+v, want the hook point, nothing changed and the rollback with its identifier", failure)
			}
			if got := w.records(web1); got != completed {
				t.Errorf("records of %s: got %q, want %q", web1, got, completed)
			}
		})
	}
}

// A request of a rollback that cannot be run is an internal error:
// nothing is reached.
//
// Spec: OPR-027
func TestRollback_RequestThatIsNotValid(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	tests := []struct {
		name   string
		change func(request *RollbackRequest)
	}{
		{name: "nothing_reaches_the_servers", change: func(request *RollbackRequest) { request.Servers = nil }},
		{name: "no_server", change: func(request *RollbackRequest) { request.Plan.Servers = nil }},
		{name: "operation_identifier", change: func(request *RollbackRequest) { request.Operation = "1" }},
		{name: "plan_of_a_dry_run", change: func(request *RollbackRequest) { request.Plan.DryRun = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := w.rollbackRequest(1, "", w.direct(), &recorder{})
			tt.change(&request)
			result := Rollback(t.Context(), request)
			if result.Class != exit.Failed || len(result.Errors) != 1 || result.Errors[0].Code != exit.InternalUnexpected {
				t.Errorf("Rollback: got the class %d with %s, want 1 with the code internal.unexpected", result.Class, codes(result))
			}
			if got := w.entries(web1, 1); got != "" {
				t.Errorf("audit entries of %s: got %q, want none", web1, got)
			}
		})
	}
}

// A deployment of a second release over a first one died at several
// points on a server of its first batch: after its pending record was
// written, after the write that made the new container of web current,
// and after the point of no return of worker. The rollback to the first
// release, in place of the second run of the deployment, reaches the
// previous release on every server (plan 0002, "The test of one
// scenario", step 6): no leftover, no mark, no pending record, and the
// containers of the definitions of the first release. With the flag
// -full, every kind of interruption is applied at every boundary of
// every server.
//
// Spec: REL-038, REL-040, REL-037, STA-020, STA-021, REL-032, REL-033
func TestRollback_AfterAnInterruptedDeployment(t *testing.T) {
	t.Parallel()
	interruptions := []fault.Interruption{
		at(fault.DeathAfter, web2, atPending),
		at(fault.DeathAfter, web2, atWebCurrent),
		at(fault.DeathAfter, web2, atWorkerMark),
	}
	if full() {
		interruptions = nil
		for _, server := range []string{web1, web2, web3} {
			for boundary := 1; boundary <= atEndEntry; boundary++ {
				for _, kind := range []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostBefore, fault.LostAfter, fault.LockLost, fault.Signal, fault.SignalTwice} {
					// A lock that is lost after the last boundary changes
					// nothing.
					if kind != fault.LockLost || boundary < atEndEntry {
						interruptions = append(interruptions, at(kind, server, boundary))
					}
				}
			}
		}
	}
	for _, interruption := range interruptions {
		t.Run(interruption.String(), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			w.attempt(t.Context(), 1, w.two(), interruption, nil)
			run := w.rollback(t.Context(), 2, releaseOne, plain(), nil)
			if run.result.Class != exit.Success || run.result.Release != releaseOne {
				t.Fatalf("rollback after the interrupted deployment: got the class %d and the release %q with %q and %s, want 0 and %s", run.result.Class, run.result.Release, outcomes(run.result), codes(run.result), releaseOne)
			}
			w.returned()
		})
	}
}

// The fault-injection scenario of a rollback from a second release to a
// first one, across three servers in two batches: the rollback without
// an interruption, then with an interruption at a boundary of a server
// of the first batch, followed by the checks of the invariants on every
// server, by the same rollback again, named by its identifier, and by
// the comparison of the final states. The sample: the process dies and a
// signal arrives after the write that makes the restored container of
// web current, and the connection and the lock are lost after the point
// of no return of worker. With the flag -full, every kind is applied at
// every boundary of every server.
//
// Spec: REL-038, REL-032, REL-033, REL-034, REL-005, STA-011, STA-012, STA-020, STA-021, STA-025, CLI-032, CLI-029
func TestScenario_RollbackInterrupted(t *testing.T) {
	t.Parallel()
	s := scenarioOf(shop, func(w *world) { w.seed(0, w.one()); w.seed(90, w.two()) },
		func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
			request := w.rollbackRequest(attempt, releaseOne, reach, events)
			request.take = held.take
			return Rollback(ctx, request)
		})
	result := run(t, s,
		part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal}, only: on(web2, atRollbackWebCurrent)},
		part{kinds: []fault.Kind{fault.LostAfter, fault.LockLost}, only: on(web2, atRollbackWorkerMark)},
	)
	for _, name := range []string{web1, web2, web3} {
		got := boundariesOf(result.Calls, name)
		if got != rollbackSteps {
			t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant %q", name, got, rollbackSteps)
		}
		if steps := strings.Fields(got); len(steps) != atRollbackEndEntry || steps[atRollbackWebCurrent-1] != "state-write" || steps[atRollbackWorkerMark-1] != "state-write" {
			t.Errorf("boundaries of %s: got %d, want %d with a write of the state directory at %d and at %d", name, len(steps), atRollbackEndEntry, atRollbackWebCurrent, atRollbackWorkerMark)
		}
	}
}

// The output of a rollback, as the presentation of a command writes it
// with a fixed clock: the plain lines of the progress with the plan, the
// final summary, and the JSON document of the kind operation with the
// plan of the rollback as its member. The servers are rolled out one
// after another, so that the events have one order.
//
// Spec: REL-038, REL-039, REL-040, REL-035, REL-036, CLI-018, CLI-020, CLI-023
func TestRollback_Golden(t *testing.T) {
	t.Parallel()
	w := seeded(t, shopOneByOne())
	var stdout, stderr bytes.Buffer
	fixed := time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC)
	events := output.NewRun(output.RunSetup{
		Header: output.Header{
			ToolVersion: toolVersion,
			Command:     "rollback",
			Arguments:   []string{"rollback", "--yes"},
			Project:     "shop",
			Environment: w.effective.Environment,
			Platform:    "linux/amd64",
			Operation:   operationOf(1),
		},
		Settings: output.Settings{Progress: output.PlainLines},
		Stdout:   &stdout,
		Stderr:   &stderr,
		Now:      func() time.Time { return fixed },
	})
	result := Rollback(t.Context(), w.rollbackRequest(1, "", w.direct(), events))
	summary, err := events.Finish(result.Final())
	if err != nil {
		t.Fatalf("Finish: got %v, want no error", err)
	}
	if result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("result: got the class %d and the outcome %s with %s, want 0 and succeeded", result.Class, result.Outcome, codes(result))
	}
	document := NewDocument(toolVersion, summary, result)
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("encode the document: got %v, want no error", err)
	}
	text := normalised("--- standard error ---\n" + stderr.String() + "--- standard output ---\n" + stdout.String())
	golden(t, filepath.Join("rollback", "succeeded.txt"), []byte(text))
	golden(t, filepath.Join("rollback", "succeeded.json"), []byte(normalised(string(encoded))+"\n"))

	// What the two forms have in common: the release acted on is the
	// restored one, and the plan is that of the rollback with its target,
	// its sources and its checks.
	if document.Release == nil || *document.Release != releaseOne || document.Version == nil || *document.Version != versionOne || document.Command == nil || *document.Command != "rollback" {
		t.Errorf("document: got the release %v, the version %v and the command %v, want the restored release with its version", document.Release, document.Version, document.Command)
	}
	plan := document.Plan
	if plan == nil || plan.Mode != "rollback" || plan.Rollback == nil || plan.Rollback.Target.Release != releaseOne || len(plan.Rollback.Sources) != 3 || len(plan.Rollback.Checks) != 6 || plan.Release.Kind != "restored" {
		t.Fatalf("plan of the document: got %+v, want the plan of the rollback with its target, 3 sources and 6 checks", plan)
	}
	if !strings.Contains(text, "rollback: project shop") || !strings.Contains(text, "Target: release "+releaseOne) {
		t.Errorf("text: got %q, want the command and the target", text)
	}
	for _, dash := range []string{"\u2013", "\u2014"} {
		if strings.Contains(text, dash) {
			t.Errorf("text: got a dash %q, want none", dash)
		}
	}
}
