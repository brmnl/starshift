package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// results describes the results of the services of a release record in
// one line, in the order of the names. A service without a result has
// none after its name.
func results(record state.Release) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(record.Services)) {
		result := ""
		if got := record.Services[name].Result; got != nil {
			result = *got
		}
		parts = append(parts, name+":"+result)
	}
	return strings.Join(parts, " ")
}

// compact returns a JSON value of a record without the white space that
// the encoding of the record adds. A value that is missing or null is
// "null".
func compact(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return "no JSON value: " + err.Error()
	}
	return out.String()
}

// reported describes the services of a report in one line, in the order
// in which the run handled them.
func reported(report Report) string {
	var parts []string
	for _, service := range report.Services {
		parts = append(parts, service.Name+":"+service.Result)
	}
	return strings.Join(parts, " ")
}

// record returns the release record with a sequence number, or fails the
// test.
func (w *world) release(seq uint64) state.Release {
	w.tb.Helper()
	records, _ := w.releases()
	for _, record := range records {
		if record.Seq == seq {
			return record
		}
	}
	w.tb.Fatalf("release records: got %s, want one with the sequence number %d", w.statuses(), seq)
	return state.Release{}
}

// failing returns the definition of the new release with an image whose
// process ends three seconds after its start.
func (w *world) failing() Definition {
	d := newDefinition()
	d.Image = w.image(model.Process{Exit: &model.Exit{After: 3 * time.Second, Code: 1}, Output: []string{"cannot start"}})
	return d
}

// A first deployment creates the directories of the records, writes the
// record with the sequence number 1 before the first container, handles
// each service after the one that it needs, and closes the record. The
// same deployment again changes nothing and writes no record.
//
// Spec: REL-004, REL-005, REL-017, REL-019, REL-024, SVC-031, STA-021
func TestRollout_FirstDeployment(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareWorld(t)
	plan := w.plan()

	server := w.direct(1)
	var created []string
	server.Engine = hooked{Engine: w.server, before: func(op, subject string) {
		if op != "ContainerCreate" {
			return
		}
		created = append(created, subject)
		// The record is pending before the first container is created.
		if got := w.statuses(); got != "1:new:pending " {
			t.Errorf("records at the creation of %s: got %q, want the pending record of the run", subject, got)
		}
	}}
	records, err := server.Records(t.Context(), plan.Namespace)
	if err != nil || !records.Missing || records.Highest != 0 || records.Newest != nil || records.Current != nil {
		t.Fatalf("Records: got %+v and %v, want a server without the directory of the records", records, err)
	}
	rollout, err := server.Open(t.Context(), plan, records)
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	report, err := rollout.Run(t.Context())
	if err != nil {
		t.Fatalf("Run: got %v, want no error", err)
	}
	if report.Outcome != ServerSucceeded || report.Status != state.StatusSucceeded || report.Seq != 1 ||
		report.Before != "" || report.BeforeUnknown || report.Current != newRelease || report.CurrentUnknown ||
		report.Server != serverName || report.Release != newRelease || len(report.Later) != 0 || len(report.Superseded) != 0 {
		t.Errorf("report: got %+v, want a server that succeeded with the record 1 and the new release as its current one", report)
	}
	if got, want := reported(report), "web:done worker:done cache:done"; got != want {
		t.Errorf("services of the report: got %q, want %q: each service after the one that it needs", got, want)
	}
	for i, service := range []string{webName, serviceName, cacheName} {
		if i >= len(created) || !strings.HasPrefix(created[i], project+"-"+environment+"-"+service+"-"+newRelease+"-") {
			t.Fatalf("containers in the order of their creation: got %v, want one of web, of worker and of cache", created)
		}
	}
	if _, repeated := rollout.Run(t.Context()); repeated == nil {
		t.Errorf("second Run of one rollout: got no error, want an InputError")
	}

	record := w.release(1)
	if record.Kind != state.ReleaseDeploy || record.Status != state.StatusSucceeded || record.Reason != nil || record.Previous != nil ||
		!record.Scope.All || record.ManifestHash != manifestHash || record.Version != version || record.Operation != operationOf(1) ||
		record.Operator != operator || record.ToolVersion != toolVersion || record.Finished == nil || compact(record.Error) != "null" {
		t.Errorf("record: got %+v, want the closed record of the deployment by the operation", record)
	}
	if got, want := results(record), "cache:done web:done worker:done"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	worker := record.Services[serviceName]
	if worker.Image != newImage || worker.DefinitionHash != newHash || worker.Platform != platform || worker.Mode != state.ModeStopFirst ||
		compact(worker.Definition) != `{"command":["serve","worker"]}` || compact(worker.Files) != "[]" || compact(worker.Routes) != "[]" || compact(worker.Assets) != "null" {
		t.Errorf("entry of worker: got %+v, want its image, its definition hash, its rendered definition and its mode", worker)
	}
	// A record holds no identifier of a container (REL-004).
	file, err := w.namespace.ReleaseFile(1, newRelease)
	if err != nil {
		t.Fatalf("ReleaseFile: got %v, want no error", err)
	}
	content, err := w.server.Files().ReadFile(t.Context(), file)
	if err != nil {
		t.Fatalf("read the record: got %v, want no error", err)
	}
	for _, name := range []string{webName, serviceName, cacheName} {
		containers := w.containersOf(name)
		if len(containers) != 1 || containers[0].State != engine.StateRunning || containers[0].Labels[LabelRelease] != newRelease {
			t.Fatalf("containers of %s: got %+v, want one that runs with the label of the release", name, containers)
		}
		if strings.Contains(string(content), containers[0].ID) || strings.Contains(string(content), containers[0].Name) {
			t.Errorf("record: got the identifier or the name of the container of %s in it, want neither", name)
		}
	}

	// The same deployment again: the plan holds no change, and the server
	// gets no record.
	before := w.containersOf(webName)[0].ID
	again, err := roll(t.Context(), w.direct(2), plan)
	if err != nil || again.Outcome != serverUnchanged {
		t.Errorf("second deployment: got the outcome %q and %v, want unchanged and no error", again.Outcome, err)
	}
	if got := w.statuses(); got != "1:new:succeeded " {
		t.Errorf("records after the second deployment: got %q, want the one record", got)
	}
	if got := w.containersOf(webName); len(got) != 1 || got[0].ID != before {
		t.Errorf("container of web after the second deployment: got %+v, want the same container", got)
	}
}

// A deployment over a release that is live replaces the services one
// after another and leaves a service alone whose definition did not
// change.
//
// Spec: REL-004, REL-005, REL-007, REL-017, REL-019, SVC-031
func TestRollout_Replaces(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	cache := w.containersOf(cacheName)[0]
	started := w.inspect(cache.ID).StartedAt

	server := w.direct(1)
	server.Engine = hooked{Engine: w.server, before: func(op, subject string) {
		if op != "ContainerCreate" || !strings.Contains(subject, "-"+serviceName+"-") {
			return
		}
		// The replacement of web is complete before that of worker
		// begins: its former container is gone (case REL-017-2).
		web := w.containersOf(webName)
		if len(web) != 1 || web[0].Labels[LabelRelease] != newRelease || web[0].State != engine.StateRunning {
			t.Errorf("containers of web at the creation of the new worker: got %+v, want the new container only", web)
		}
	}}
	report, err := roll(t.Context(), server, w.plan())
	if err != nil {
		t.Fatalf("deployment: got %v, want no error", err)
	}
	if report.Outcome != ServerSucceeded || report.Seq != 2 || report.Before != oldRelease || report.Current != newRelease {
		t.Errorf("report: got %+v, want a server that succeeded with the record 2, from the old release to the new one", report)
	}
	if got, want := w.statuses(), "1:old:succeeded 2:new:succeeded "; got != want {
		t.Errorf("records: got %q, want %q", got, want)
	}
	record := w.release(2)
	if record.Previous == nil || *record.Previous != oldRelease {
		t.Errorf("previous release of the record: got %v, want the old release", record.Previous)
	}
	actions := map[string]Action{}
	for _, service := range report.Services {
		actions[service.Name] = service.Outcome.Action
	}
	if actions[webName] != ActionReplace || actions[serviceName] != ActionReplace || actions[cacheName] != ActionUnchanged {
		t.Errorf("actions: got %v, want web and worker replaced and cache unchanged", actions)
	}
	// The container of cache is untouched and carries the release that
	// created it (cases REL-019-2 and REL-007-2).
	after := w.containersOf(cacheName)
	if len(after) != 1 || after[0].ID != cache.ID || after[0].Labels[LabelRelease] != oldRelease || !w.inspect(cache.ID).StartedAt.Equal(started) {
		t.Errorf("container of cache: got %+v, want the container of the old release, untouched", after)
	}
	// The record of the old release is as it was (case REL-005-2).
	if old := w.release(1); old.Status != state.StatusSucceeded || old.Operation != operationOf(0) {
		t.Errorf("record of the old release: got %+v, want it unchanged", old)
	}
}

// A service that is stopped on purpose gets no container and counts as
// brought to the release with the result stopped.
//
// Spec: REL-006, REL-013, REL-019
func TestRollout_StoppedService(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	kept := w.containersOf(cacheName)[0]
	w.stopped(&state.Container{ID: kept.ID, Name: kept.Name})
	w.putService(cacheName, state.WantedStopped, oldRelease, &state.Container{ID: kept.ID, Name: kept.Name}, false)

	report, err := roll(t.Context(), w.direct(1), w.plan())
	if err != nil || report.Outcome != ServerSucceeded {
		t.Fatalf("deployment: got %+v and %v, want a server that succeeded", report, err)
	}
	if got, want := reported(report), "web:done worker:done cache:stopped"; got != want {
		t.Errorf("services of the report: got %q, want %q", got, want)
	}
	if got, want := results(w.release(2)), "cache:stopped web:done worker:done"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	// Case REL-013-4: no container is created, and the kept container
	// stays as it is.
	if got := w.containersOf(cacheName); len(got) != 1 || got[0].ID != kept.ID || got[0].State == engine.StateRunning {
		t.Errorf("containers of cache: got %+v, want the kept container, which does not run", got)
	}
	// The same deployment again finds the server unchanged.
	again, err := roll(t.Context(), w.direct(2), w.plan())
	if err != nil || again.Outcome != serverUnchanged {
		t.Errorf("second deployment: got the outcome %q and %v, want unchanged and no error", again.Outcome, err)
	}
}

// When a service fails, no further service is handled, the record is
// closed as failed, and the same deployment continues the release under
// a new record.
//
// Spec: REL-003, REL-006, REL-017, REL-030, REL-034, REL-037, SVC-031
func TestRollout_ServiceFails(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	plan := w.plan()
	// The new container of web does not become ready.
	broken := w.plan()
	broken.Members[1].Service.Definition = w.failing()

	report, err := roll(t.Context(), w.direct(1), broken)
	failure := structured(t, err)
	if failure.Code != exit.RolloutNotReady || failure.Class != exit.Failed || failure.Scope.Service != webName {
		t.Errorf("error: got %+v, want the failed readiness of web with the exit class 1", failure)
	}
	if report.Outcome != ServerFailed || report.Status != state.StatusFailed || report.Current != oldRelease {
		t.Errorf("report: got %+v, want a failed server on which the old release is current", report)
	}
	// Case REL-017-1: the later services keep their containers and get the
	// result not_started.
	if got, want := reported(report), "web:failed worker:not_started cache:not_started"; got != want {
		t.Errorf("services of the report: got %q, want %q", got, want)
	}
	record := w.release(2)
	if record.Status != state.StatusFailed || record.Reason == nil || *record.Reason != state.ReasonError || record.Finished == nil {
		t.Errorf("record: got %+v, want a failed record with the reason error", record)
	}
	if got, want := results(record), "cache:not_started web:failed worker:not_started"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	var recorded recordError
	if err := json.Unmarshal(record.Error, &recorded); err != nil {
		t.Fatalf("error of the record: got %v, want an object", err)
	}
	if recorded.Phase != phaseRollout || recorded.Service == nil || *recorded.Service != webName || recorded.Class != int(exit.Failed) ||
		recorded.ErrorCode == nil || *recorded.ErrorCode != string(exit.RolloutNotReady) || recorded.Message != failure.Message {
		t.Errorf("error of the record: got %s, want the phase, the service, the class, the code and the message", record.Error)
	}
	for _, name := range []string{webName, serviceName, cacheName} {
		containers := w.containersOf(name)
		if len(containers) != 1 || containers[0].Labels[LabelRelease] != oldRelease || containers[0].State != engine.StateRunning {
			t.Errorf("containers of %s after the failure: got %+v, want the container of the old release, running", name, containers)
		}
	}

	// The same deployment with the cause repaired: the release is
	// continued under its identifier, with a new record.
	report, err = roll(t.Context(), w.direct(2), plan)
	if err != nil || report.Outcome != ServerSucceeded || report.Seq != 3 {
		t.Fatalf("second deployment: got %+v and %v, want a server that succeeded with the record 3", report, err)
	}
	if got, want := w.statuses(), "1:old:succeeded 2:new:failed/error 3:new:succeeded "; got != want {
		t.Errorf("records: got %q, want %q", got, want)
	}
	if record := w.release(2); record.Operation != operationOf(1) || record.Status != state.StatusFailed {
		t.Errorf("failed record after the second deployment: got %+v, want it unchanged", record)
	}
}

// A service that fails after another one was made current leaves the
// server partial: nothing is reverted, and the next run of the release
// replaces only what does not match.
//
// Spec: REL-016, REL-030, REL-034, REL-037
func TestRollout_Partial(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	plan := w.plan()
	// The new container of worker does not become ready.
	broken := w.plan()
	broken.Members[0].Service.Definition = w.failing()

	report, err := roll(t.Context(), w.direct(1), broken)
	failure := structured(t, err)
	// The stop-first replacement of worker failed, and a container of the
	// old release serves again: exit class 1 on its own (case REL-016-2).
	if failure.Code != exit.RolloutNotReady || failure.Class != exit.Failed || failure.Scope.Service != serviceName {
		t.Errorf("error: got %+v, want the failed readiness of worker with the exit class 1", failure)
	}
	// Case REL-030-2: web serves the new release, worker the old one.
	if report.Outcome != ServerPartial || report.Status != state.StatusFailed || report.Current != oldRelease {
		t.Errorf("report: got %+v, want a partial server on which the old release is current", report)
	}
	if got, want := reported(report), "web:done worker:failed cache:not_started"; got != want {
		t.Errorf("services of the report: got %q, want %q", got, want)
	}
	if got, want := results(w.release(2)), "cache:not_started web:done worker:failed"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	web := w.containersOf(webName)
	worker := w.containersOf(serviceName)
	if len(web) != 1 || web[0].Labels[LabelRelease] != newRelease || len(worker) != 1 || worker[0].Labels[LabelRelease] != oldRelease || worker[0].State != engine.StateRunning {
		t.Fatalf("containers: got web %+v and worker %+v, want web on the new release and worker on the old one", web, worker)
	}

	// Case REL-037-2: the deployment of the release again replaces only
	// worker.
	report, err = roll(t.Context(), w.direct(2), plan)
	if err != nil || report.Outcome != ServerSucceeded {
		t.Fatalf("second deployment: got %+v and %v, want a server that succeeded", report, err)
	}
	if got := w.containersOf(webName); len(got) != 1 || got[0].ID != web[0].ID {
		t.Errorf("container of web after the second deployment: got %+v, want the same container", got)
	}
	if got := w.containersOf(serviceName); len(got) != 1 || got[0].Labels[LabelRelease] != newRelease {
		t.Errorf("container of worker after the second deployment: got %+v, want one of the new release", got)
	}
	if got, want := w.statuses(), "1:old:succeeded 2:new:failed/error 3:new:succeeded "; got != want {
		t.Errorf("records: got %q, want %q", got, want)
	}
}

// A service that needs a stateful service which the run leaves as it is
// is held back, with every service that needs it, and the others proceed.
//
// Spec: REL-017, REL-023, REL-029, REL-034, SVC-031
func TestRollout_HeldBack(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	plan := w.plan()
	plan.Stateful = []Stateful{{Name: "db", Action: "none", Left: true}, {Name: "search", Action: "none"}}
	plan.Members[1].Needs = []string{"db"}
	plan.Members[2].Needs = []string{"search"}
	// The definition of cache changed, so that a service is made current.
	plan.Members[2].Service.Definition = newDefinition()

	report, err := roll(t.Context(), w.direct(1), plan)
	failure := structured(t, err)
	// A service was made current and others were held back: exit class 5.
	if failure.Code != exit.RolloutHeldBack || failure.Class != exit.Partial || failure.Scope.Service != webName || failure.Scope.Phase != phaseRollout {
		t.Errorf("error: got %+v, want the code %s with the exit class 5", failure, exit.RolloutHeldBack)
	}
	commands := ""
	for _, next := range failure.Next {
		commands += next.Command + "; "
	}
	if !strings.Contains(commands, "starshift service update db; ") || !strings.Contains(commands, "starshift service update db --previous; ") ||
		!strings.Contains(failure.Message, webName) || !strings.Contains(failure.Message, serviceName) || !strings.Contains(failure.Cause, "db") {
		t.Errorf("error: got %+v, want the services that were held back, the stateful service and both commands of its update", failure)
	}
	if report.Outcome != ServerPartial || report.Status != state.StatusFailed {
		t.Errorf("report: got %+v, want a partial server", report)
	}
	if got, want := reported(report), "web:not_started worker:not_started cache:done"; got != want {
		t.Errorf("services of the report: got %q, want %q", got, want)
	}
	for _, service := range report.Services {
		if held := service.Name != cacheName; held != (service.HeldBy == "db") {
			t.Errorf("service %s: got it held back by %q, want web and worker held back by db", service.Name, service.HeldBy)
		}
	}
	record := w.release(2)
	if got, want := results(record), "cache:done web:not_started worker:not_started"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	if record.Stateful["db"].Action != "none" || record.Stateful["db"].Result != nil || len(record.Stateful) != 2 {
		t.Errorf("stateful services of the record: got %+v, want both with their action", record.Stateful)
	}
	if got := w.containersOf(webName); len(got) != 1 || got[0].Labels[LabelRelease] != oldRelease {
		t.Errorf("container of web: got %+v, want the container of the old release", got)
	}

	// Without a service that was made current, the class is 1.
	rollout := &Rollout{server: w.direct(2), plan: plan, held: map[string]string{webName: "db"}}
	if got := rollout.heldBackError([]string{webName}, false); got.Class != exit.Failed || got.Code != exit.RolloutHeldBack {
		t.Errorf("error without a service that was made current: got %+v, want the exit class 1", got)
	}
}

// A pending record of another release is closed as superseded before the
// run writes its own, and a pending record of the release itself is taken
// over.
//
// Spec: REL-005, REL-006, REL-037, STA-020, STA-021
func TestRollout_PendingRecords(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()

	t.Run("of_another_release", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		otherPending(w)
		server := w.direct(1)
		server.Engine = hooked{Engine: w.server, before: func(op, _ string) {
			if got, want := w.statuses(), "1:old:succeeded 2:other:failed/superseded 3:new:pending "; op == "ContainerCreate" && got != want {
				t.Errorf("records at the creation of a container: got %q, want %q", got, want)
			}
		}}
		report, err := roll(t.Context(), server, w.plan())
		if err != nil || report.Outcome != ServerSucceeded || report.Seq != 3 || !slices.Equal(report.Superseded, []string{otherRelease}) || report.Before != oldRelease {
			t.Fatalf("deployment: got %+v and %v, want a server that succeeded with the record 3 after the record of the other release was closed", report, err)
		}
		if got, want := w.statuses(), "1:old:succeeded 2:other:failed/superseded 3:new:succeeded "; got != want {
			t.Errorf("records: got %q, want %q", got, want)
		}
		superseded := w.release(2)
		if superseded.Finished == nil || superseded.Operation != operationOf(0) || compact(superseded.Error) != "null" {
			t.Errorf("superseded record: got %+v, want it closed and otherwise as its run wrote it", superseded)
		}
		// The container that the other run left is removed (REL-037).
		for _, c := range w.containersOf(webName) {
			if c.Labels[LabelRelease] == otherRelease {
				t.Errorf("containers of web: got one of the other release, want it removed as a leftover")
			}
		}
	})

	t.Run("of_the_release_itself", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		diedInWeb(w)
		// The interrupted run recorded the intent to recreate cache.
		interrupted := w.past(2, newRelease, state.StatusPending)
		entry := interrupted.Services[cacheName]
		entry.Recreate = true
		interrupted.Services[cacheName] = entry
		w.putRelease(interrupted)
		cache := w.containersOf(cacheName)[0]

		report, err := roll(t.Context(), w.direct(1), w.plan())
		if err != nil || report.Outcome != ServerSucceeded || report.Seq != 2 || len(report.Superseded) != 0 {
			t.Fatalf("deployment: got %+v and %v, want a server that succeeded with the record 2 of the interrupted run", report, err)
		}
		if got, want := w.statuses(), "1:old:succeeded 2:new:succeeded "; got != want {
			t.Errorf("records: got %q, want %q", got, want)
		}
		record := w.release(2)
		if record.Operation != operationOf(1) || !record.Services[cacheName].Recreate || record.Services[webName].Recreate {
			t.Errorf("record: got %+v, want the record of the run that continued, with the recorded intent to recreate cache", record)
		}
		// The intent is kept: cache gets a container of the release although
		// its definition did not change (REL-020).
		if got := w.containersOf(cacheName); len(got) != 1 || got[0].ID == cache.ID || got[0].Labels[LabelRelease] != newRelease {
			t.Errorf("container of cache: got %+v, want a new container of the release", got)
		}
		// One container of each service runs, and no leftover remains (case
		// STA-021-2).
		for _, name := range []string{webName, serviceName, cacheName} {
			if got := w.containersOf(name); len(got) != 1 || got[0].State != engine.StateRunning {
				t.Errorf("containers of %s: got %+v, want exactly one that runs", name, got)
			}
		}
	})
}

// The record of a server whose services the run does not handle is closed
// as failed with the reason not_started.
//
// Spec: REL-006, REL-028, REL-029, REL-034
func TestRollout_NotStarted(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	server := w.direct(1)
	records, err := server.Records(t.Context(), w.namespace)
	if err != nil {
		t.Fatalf("Records: got %v, want no error", err)
	}
	rollout, err := server.Open(t.Context(), w.plan(), records)
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	if got, want := w.statuses(), "1:old:succeeded 2:new:pending "; got != want {
		t.Errorf("records after Open: got %q, want %q", got, want)
	}
	cause := &exit.StructuredError{Class: exit.Failed, Code: exit.RolloutNotReady, Message: "a hook entry failed", Scope: exit.Scope{Phase: "rollout"}}
	report, err := rollout.NotStarted(t.Context(), cause)
	if err != nil || report.Outcome != ServerNotStarted || report.Status != state.StatusFailed || report.Current != oldRelease {
		t.Errorf("NotStarted: got %+v and %v, want a server that was not started", report, err)
	}
	if got, want := reported(report), "web:not_started worker:not_started cache:not_started"; got != want {
		t.Errorf("services of the report: got %q, want %q", got, want)
	}
	record := w.release(2)
	if record.Reason == nil || *record.Reason != state.ReasonNotStarted || !strings.Contains(compact(record.Error), `"message":"a hook entry failed"`) || !strings.Contains(compact(record.Error), `"service":null`) {
		t.Errorf("record: got %+v with the error %s, want the reason not_started and the cause", record, record.Error)
	}
	if got, want := results(record), "cache:not_started web:not_started worker:not_started"; got != want {
		t.Errorf("results of the record: got %q, want %q", got, want)
	}
	for _, name := range []string{webName, serviceName, cacheName} {
		if got := w.containersOf(name); len(got) != 1 || got[0].Labels[LabelRelease] != oldRelease {
			t.Errorf("containers of %s: got %+v, want the container of the old release, untouched", name, got)
		}
	}
	if _, err := rollout.NotStarted(t.Context(), nil); err == nil {
		t.Errorf("second closing of one rollout: got no error, want an InputError")
	}
}

// When the lock is lost, the run makes no further change, reports the
// server as unknown and leaves its record pending.
//
// Spec: REL-032, REL-034, STA-012, STA-020
func TestRollout_LockLost(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	live(w)
	server := w.direct(1)
	server.Engine = hooked{Engine: w.server, before: func(op, _ string) {
		// The new container of web waits for its readiness when the lock
		// ends.
		if op == "ContainerStart" {
			if err := w.hold.Release(); err != nil {
				t.Errorf("end the lock: got %v, want no error", err)
			}
		}
	}}
	report, err := roll(t.Context(), server, w.plan())
	var stopped *UnknownError
	if !errors.As(err, &stopped) || !stopped.Changed || stopped.Server != serverName {
		t.Fatalf("deployment: got %v, want an UnknownError of a run that had changed the server", err)
	}
	if report.Outcome != ServerUnknown || report.Status != state.StatusPending || !report.CurrentUnknown || report.Before != oldRelease {
		t.Errorf("report: got %+v, want an unknown server whose record is pending", report)
	}
	// Case STA-020-1: the record of the release is pending.
	if got, want := w.statuses(), "1:old:succeeded 2:new:pending "; got != want {
		t.Errorf("records: got %q, want %q", got, want)
	}
	// The former container of web still serves (case REL-032-1).
	if record := w.serviceRecord(webName); record == nil || record.Container == nil || w.inspect(record.Container.ID).Labels[LabelRelease] != oldRelease {
		t.Errorf("record of web: got %+v, want the container of the old release as the current one", record)
	}
}

// A plan that is not valid, and a record that could not be read again,
// change nothing.
//
// Spec: REL-004, STA-005
func TestOpen_Refuses(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareWorld(t)
	server := w.direct(1)

	invalid := map[string]func(p *Plan){
		"release":                      func(p *Plan) { p.Release.ID = "latest" },
		"manifest_hash":                func(p *Plan) { p.Release.ManifestHash = "" },
		"service_twice":                func(p *Plan) { p.Members = append(p.Members, p.Members[0]) },
		"other_namespace":              func(p *Plan) { p.Members[0].Service.Namespace = state.Namespace{} },
		"definition_of_a_service":      func(p *Plan) { p.Members[0].Service.Definition.Image = "" },
		"release_of_a_definition":      func(p *Plan) { p.Members[0].Service.Definition.Release = oldRelease },
		"not_selected_without_a_limit": func(p *Plan) { p.Members[0].NotSelected = true },
		"value_that_is_no_json":        func(p *Plan) { p.Members[0].Rendered = json.RawMessage(`{"command": `) },
		"stateful_name":                func(p *Plan) { p.Stateful = []Stateful{{Name: "DB", Action: "none"}} },
		"stateful_action":              func(p *Plan) { p.Stateful = []Stateful{{Name: "db"}} },
		"stateful_named_as_a_service":  func(p *Plan) { p.Stateful = []Stateful{{Name: webName, Action: "none"}} },
	}
	for name, change := range invalid {
		plan := w.plan()
		change(&plan)
		var input *InputError
		if _, err := server.Open(t.Context(), plan, Records{Missing: true}); !errors.As(err, &input) {
			t.Errorf("%s: got %v, want an InputError", name, err)
		}
	}
	cyclic := w.plan()
	cyclic.Members[1].Needs = []string{serviceName}
	var cycle *CycleError
	if _, err := server.Open(t.Context(), cyclic, Records{Missing: true}); !errors.As(err, &cycle) {
		t.Errorf("services that need each other: got %v, want a CycleError", err)
	}

	// A record that would exceed what is read of a state file is refused
	// before anything changes.
	large := w.plan()
	large.Members[0].Rendered = json.RawMessage(`{"environment": "` + strings.Repeat("x", script.MaxFile) + `"}`)
	_, err := server.Open(t.Context(), large, Records{Missing: true})
	refusal := structured(t, err)
	if refusal.Code != exit.StateRecordTooLarge || refusal.Class != exit.Refused {
		t.Errorf("record above the limit: got %+v, want the code %s with the exit class 4", refusal, exit.StateRecordTooLarge)
	}
	if names, err := w.server.Files().ReadDir(t.Context(), w.namespace.Dir()); err != nil || !slices.Equal(names, []string{"holder"}) {
		t.Errorf("directory of the project and environment after the refusals: got %v and %v, want the holder file only", names, err)
	}

	// A limited plan records its scope and describes the service that it
	// does not select (case REL-004-3).
	limited := w.plan()
	limited.Limited = true
	limited.Members[2].NotSelected = true
	limited.Members[2].Service.Definition = oldDefinition()
	rollout := &Rollout{server: server, plan: limited, members: map[string]Member{}, recreate: map[string]bool{}}
	record := rollout.pending(Records{Highest: 41}, nil)
	if record.Scope.All || !slices.Equal(record.Scope.Services, []string{serviceName, webName}) || record.Seq != 42 || record.Status != state.StatusPending {
		t.Errorf("record of a limited plan: got %+v, want the scope of the selected services and the sequence number 42", record)
	}
	if cache := record.Services[cacheName]; cache.Image != oldImage || cache.DefinitionHash != oldHash {
		t.Errorf("entry of a service that is not selected: got %+v, want the definition of the container that keeps running", cache)
	}
}

// Spec: REL-003, REL-005, REL-006, STA-004
func TestRecords(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	broken := []byte(`{"format": 1, "rel`)
	tests := []struct {
		name  string
		setup func(w *world)
		// want describes the records: the highest number, the newest
		// record, the newer ones, the current release and the number of
		// records that cannot be read.
		want string
		// refused is set for a record of a later format.
		refused bool
	}{
		{name: "no_record", setup: func(*world) {}, want: "highest 0, newest none, newer [], current none, unreadable 0"},
		{
			name: "one_release", setup: func(w *world) { w.putRelease(w.past(1, oldRelease, state.StatusSucceeded)) },
			want: "highest 1, newest 1, newer [], current old, unreadable 0",
		},
		{
			// The order is that of the sequence numbers, not of the names:
			// 10 is newer than 9.
			name: "failed_and_pending_records_above_the_current_release",
			setup: func(w *world) {
				w.putRelease(w.past(8, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(9, newRelease, state.StatusFailed))
				w.putRelease(w.past(10, newRelease, state.StatusPending))
				w.putRelease(w.past(7, otherRelease, state.StatusSucceeded))
			},
			want: "highest 10, newest 10, newer [10:pending 9:failed], current old, unreadable 0",
		},
		{
			// Case REL-006-6: the older release is not taken as the
			// current one.
			name: "newest_record_cannot_be_read",
			setup: func(w *world) {
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/42-"+newRelease+".json", broken)
			},
			want: "highest 42, newest none, newer [], current unknown, unreadable 1",
		},
		{
			// Case REL-006-7.
			name: "older_record_cannot_be_read",
			setup: func(w *world) {
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/40-"+otherRelease+".json", broken)
				w.putRelease(w.past(41, oldRelease, state.StatusSucceeded))
				w.putRelease(w.past(42, newRelease, state.StatusSucceeded))
			},
			want: "highest 42, newest 42, newer [], current new, unreadable 0",
		},
		{
			name: "record_under_the_name_of_another",
			setup: func(w *world) {
				w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
				content, err := w.past(1, oldRelease, state.StatusSucceeded).Encode()
				if err != nil {
					w.tb.Fatalf("encode the record: got %v, want no error", err)
				}
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/2-"+newRelease+".json", content)
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/notes.txt", []byte("notes\n"))
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/03-"+newRelease+".json", content)
			},
			want: "highest 2, newest none, newer [], current unknown, unreadable 1",
		},
		{
			name: "record_of_a_later_format", refused: true,
			setup: func(w *world) {
				w.server.Files().WriteFile(w.tb, w.namespace.ReleasesDir()+"/1-"+oldRelease+".json", []byte(`{"format": 2}`))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			records, err := w.direct(1).Records(t.Context(), w.namespace)
			if tt.refused {
				var unsupported *state.UnsupportedFormatError
				if !errors.As(err, &unsupported) {
					t.Errorf("got %v, want an UnsupportedFormatError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("got %v, want no error", err)
			}
			name := func(release string) string {
				return map[string]string{oldRelease: "old", newRelease: "new", otherRelease: "other"}[release]
			}
			newest := "none"
			if records.Newest != nil {
				newest = strconv.FormatUint(records.Newest.Seq, 10)
			}
			var newer []string
			for _, record := range records.Newer {
				newer = append(newer, fmt.Sprintf("%d:%s", record.Seq, record.Status))
			}
			current := "none"
			switch release, known := records.CurrentRelease(); {
			case known:
				current = name(release)
			case records.CurrentUnknown:
				current = "unknown"
			}
			got := fmt.Sprintf("highest %d, newest %s, newer [%s], current %s, unreadable %d",
				records.Highest, newest, strings.Join(newer, " "), current, len(records.Unreadable))
			if got != tt.want || records.Missing {
				t.Errorf("records:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Compare states what Deploy would do, and changes nothing.
//
// Spec: REL-013, REL-019, STA-001
func TestCompare(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	tests := []struct {
		name      string
		setup     func(w *world)
		service   func(w *world) Service
		action    Action
		leftovers int
		// stopped states that the service is stopped on purpose.
		stopped bool
	}{
		{name: "no_container", setup: func(*world) {}, action: ActionCreate},
		{name: "container_of_another_definition", setup: serving, action: ActionReplace},
		{
			name: "container_of_the_definition", setup: serving, action: ActionUnchanged,
			service: func(w *world) Service {
				return Service{Target: w.target(), Mode: StartFirst, Definition: oldDefinition()}
			},
		},
		{name: "leftovers_beside_the_current_container", setup: diedBeforeCurrent, action: ActionReplace, leftovers: 2},
		{name: "former_container_beside_the_current_one", setup: diedAfterCurrent, action: ActionUnchanged, leftovers: 1},
		{name: "being_replaced", setup: diedAfterMark, action: ActionCreate, leftovers: 2},
		{name: "stop_that_was_interrupted", setup: stopInterrupted, action: ActionStop, stopped: true},
		{name: "stopped_with_another_definition", setup: keptStopped, action: ActionRecord, stopped: true},
		{
			// REL-013-4: the comparison says that the service is stopped
			// on purpose, so that the plan does not show it as unchanged.
			name: "stopped_with_the_definition", setup: keptStopped, action: ActionUnchanged, stopped: true,
			service: func(w *world) Service {
				return Service{Target: w.target(), Mode: StartFirst, Definition: oldDefinition()}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			tt.setup(w)
			service := w.wanted(StartFirst)
			if tt.service != nil {
				service = tt.service(w)
			}
			before, record := w.containers(), w.record()
			got, err := w.direct(1).Compare(t.Context(), service)
			if err != nil {
				t.Fatalf("Compare: got %v, want no error", err)
			}
			if got.Action != tt.action || got.Leftovers != tt.leftovers || got.Settled() != (tt.action == ActionUnchanged && tt.leftovers == 0) {
				t.Errorf("got %+v, want the action %s and %d leftovers", got, tt.action, tt.leftovers)
			}
			if got.Stopped != tt.stopped {
				t.Errorf("stopped on purpose: got %t, want %t", got.Stopped, tt.stopped)
			}
			after := w.containers()
			if len(after) != len(before) || (record == nil) != (w.record() == nil) {
				t.Errorf("containers and record after the comparison: got %d containers, want the %d of before and the same record", len(after), len(before))
			}
			for i := range min(len(before), len(after)) {
				if before[i].ID != after[i].ID || before[i].State != after[i].State {
					t.Errorf("container %s: got the state %s, want it as before, %s", after[i].Name, after[i].State, before[i].State)
				}
			}
		})
	}

	t.Run("containers_without_a_record", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		w.container(oldDefinition(), true)
		var missing *MissingRecordError
		if _, err := w.direct(1).Compare(t.Context(), w.wanted(StartFirst)); !errors.As(err, &missing) {
			t.Errorf("got %v, want a MissingRecordError", err)
		}
	})
}

// Spec: REL-019
func TestPlan_Unchanged(t *testing.T) {
	w := &world{tb: t}
	namespace, err := state.NewNamespace(project, environment)
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	w.namespace = namespace
	plan := w.plan()
	current := w.past(2, newRelease, state.StatusSucceeded)
	old := w.past(1, oldRelease, state.StatusSucceeded)
	pending := w.past(3, newRelease, state.StatusPending)
	failed := w.past(3, newRelease, state.StatusFailed)
	settled := map[string]Comparison{
		serviceName: {Action: ActionUnchanged}, webName: {Action: ActionUnchanged}, cacheName: {Action: ActionUnchanged},
	}
	with := func(name string, c Comparison) map[string]Comparison {
		changed := maps.Clone(settled)
		changed[name] = c
		return changed
	}
	limited := w.plan()
	limited.Limited = true
	limited.Members[2].NotSelected = true

	tests := []struct {
		name        string
		plan        Plan
		records     Records
		comparisons map[string]Comparison
		want        bool
	}{
		{name: "everything_as_wanted", plan: plan, records: Records{Current: &current}, comparisons: settled, want: true},
		{name: "another_release_is_current", plan: plan, records: Records{Current: &old}, comparisons: settled},
		{name: "no_release_is_current", plan: plan, records: Records{}, comparisons: settled},
		{name: "current_release_is_not_known", plan: plan, records: Records{Current: &current, CurrentUnknown: true}, comparisons: settled},
		{name: "a_record_is_pending", plan: plan, records: Records{Current: &current, Newer: []state.Release{pending}}, comparisons: settled},
		{name: "a_newer_record_failed", plan: plan, records: Records{Current: &current, Newer: []state.Release{failed}}, comparisons: settled, want: true},
		{name: "a_service_is_replaced", plan: plan, records: Records{Current: &current}, comparisons: with(webName, Comparison{Action: ActionReplace})},
		// Case REL-019-9.
		{name: "a_leftover_exists", plan: plan, records: Records{Current: &current}, comparisons: with(webName, Comparison{Action: ActionUnchanged, Leftovers: 1})},
		// Case REL-019-8.
		{name: "a_stop_is_unfinished", plan: plan, records: Records{Current: &current}, comparisons: with(serviceName, Comparison{Action: ActionStop})},
		{name: "a_service_was_not_compared", plan: plan, records: Records{Current: &current}, comparisons: map[string]Comparison{webName: {Action: ActionUnchanged}}},
		{
			name: "a_service_that_is_not_selected_differs", plan: limited, records: Records{Current: &current}, want: true,
			comparisons: with(cacheName, Comparison{Action: ActionReplace}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.plan.Unchanged(tt.records, tt.comparisons); got != tt.want {
				t.Errorf("got %t, want %t", got, tt.want)
			}
		})
	}
}

// Spec: REL-017, REL-023
func TestPlan_HeldBack(t *testing.T) {
	plan := Plan{Stateful: []Stateful{{Name: "db", Action: "none", Left: true}, {Name: "search", Action: "none"}}}
	needs := map[string][]string{
		"web":     {"search", "db"},
		"worker":  {"web"},
		"mailer":  {"worker"},
		"cache":   {"search"},
		"reports": {"cache", "elsewhere"},
	}
	order, err := Order([]string{"mailer", "worker", "web", "cache", "reports"}, needs)
	if err != nil {
		t.Fatalf("Order: got %v, want no error", err)
	}
	got := plan.heldBack(order, needs)
	want := map[string]string{"web": "db", "worker": "db", "mailer": "db"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v: the services that need db, directly or through others", got, want)
	}
	if got := (Plan{Stateful: []Stateful{{Name: "db", Action: "none"}}}).heldBack(order, needs); len(got) != 0 {
		t.Errorf("without a stateful service that is left: got %v, want no service held back", got)
	}
}

// Spec: REL-003, REL-020
func TestKept(t *testing.T) {
	done, failed := state.ResultDone, state.ResultFailed
	record := func(release, status string) *state.Release {
		return &state.Release{Release: release, Status: status, Services: map[string]state.ReleaseService{
			"web":    {Recreate: true, Result: &done},
			"worker": {Recreate: true, Result: &failed},
			"cache":  {Recreate: true},
			"api":    {},
		}}
	}
	tests := []struct {
		name   string
		newest *state.Release
		want   []string
	}{
		{name: "no_record"},
		{name: "pending_record_of_the_release", newest: record(newRelease, state.StatusPending), want: []string{"cache", "worker"}},
		{name: "failed_record_of_the_release", newest: record(newRelease, state.StatusFailed), want: []string{"cache", "worker"}},
		{name: "succeeded_record_of_the_release", newest: record(newRelease, state.StatusSucceeded)},
		{name: "record_of_another_release", newest: record(oldRelease, state.StatusFailed)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := slices.Sorted(maps.Keys(kept(Records{Newest: tt.newest}, newRelease)))
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// Spec: REL-004, SEC-017
func TestErrorOf(t *testing.T) {
	reported := &exit.StructuredError{Class: exit.Partial, Code: exit.RolloutCreateFailed, Message: "the new container of web could not be created or started", Cause: "output of the engine"}
	got := errorOf(phaseRollout, webName, reported)
	if got.Phase != phaseRollout || got.Service == nil || *got.Service != webName || got.Class != 5 || got.ErrorCode == nil || *got.ErrorCode != "rollout.create_failed" || got.Message != reported.Message {
		t.Errorf("structured error: got %+v, want the phase, the service, the class, the code and the message without the cause", got)
	}
	typed := errorOf(phaseRollout, "", &MissingRecordError{Server: serverName, Service: webName, File: "projects/shop/production/services/web.json", Containers: 1})
	if typed.Service != nil || typed.ErrorCode != nil || typed.Class != 1 || !strings.Contains(typed.Message, "is missing") {
		t.Errorf("error of another type: got %+v, want the class 1, no code and the text of the error", typed)
	}
	long := errorOf("", "", errors.New(strings.Repeat("é", 400)+"\xff"))
	if len(long.Message) > maxRecordMessage || !json.Valid([]byte(`"`+long.Message+`"`)) || strings.Contains(long.Message, "\xff") {
		t.Errorf("long message: got %d bytes, want at most %d bytes of valid text", len(long.Message), maxRecordMessage)
	}
	if phased := errorOf("", "", &exit.StructuredError{Class: exit.Failed, Code: exit.RolloutNotReady, Message: "m", Scope: exit.Scope{Phase: "prepare"}}); phased.Phase != "prepare" {
		t.Errorf("phase of an error that names one: got %q, want it", phased.Phase)
	}
}

// Spec: STA-012
func TestUnknownError_OfARun(t *testing.T) {
	err := &UnknownError{Server: serverName, Step: stepRecord, Changed: true, Cause: errors.New("the lock is lost")}
	if got, want := err.Error(), "the work on jobs1 stopped at the step write_record, and no further change is made; the server was changed before: the lock is lost"; got != want {
		t.Errorf("message:\n got %q\nwant %q", got, want)
	}
}

// The times of a release record come from the clock of the server, not
// from the clock of the operator machine. The operation reads the clock
// of the server once, and the times follow it by what has passed since
// (case REL-004-4).
//
// Spec: REL-004
func TestRollout_TimesOfTheClockOfTheServer(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newBareWorld(t)
	plan := w.plan()

	// The clock of the server is 90 minutes ahead of the clock of the
	// procedures, as for an operator machine whose clock is wrong.
	read := w.clock.Now()
	ahead := 90 * time.Minute
	w.clock.Advance(7 * time.Second)
	server := w.direct(1)
	server.Epoch = Epoch{Server: read.Add(ahead), Local: read}
	opened := w.clock.Now().Add(ahead).UTC().Truncate(time.Second)

	records, err := server.Records(t.Context(), plan.Namespace)
	if err != nil {
		t.Fatalf("Records: got %v, want no error", err)
	}
	rollout, err := server.Open(t.Context(), plan, records)
	if err != nil {
		t.Fatalf("Open: got %v, want no error", err)
	}
	if got := w.release(1); !got.Created.Equal(opened) || got.Finished != nil {
		t.Errorf("pending record: got the creation time %s, want %s on the clock of the server", got.Created, opened)
	}
	if _, err := rollout.Run(t.Context()); err != nil {
		t.Fatalf("Run: got %v, want no error", err)
	}
	closed := w.clock.Now().Add(ahead).UTC().Truncate(time.Second)
	record := w.release(1)
	if !record.Created.Equal(opened) || record.Finished == nil || record.Finished.Before(opened) || record.Finished.After(closed) {
		t.Errorf("closed record: got the times %s and %v, want %s and a closing time up to %s, both on the clock of the server", record.Created, record.Finished, opened, closed)
	}
}
