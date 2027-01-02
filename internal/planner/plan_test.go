package planner

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/tools/jsonschema"
)

// stepOf returns the step of a service on a server of a plan.
func stepOf(t *testing.T, plan *Plan, server, service string) Step {
	t.Helper()
	for _, held := range plan.Servers {
		for _, step := range held.Steps {
			if held.Name == server && step.Service == service {
				return step
			}
		}
	}
	t.Fatalf("step of %s on %s: got none, want one", service, server)
	return Step{}
}

// serverOf returns a server of a plan.
func serverOf(t *testing.T, plan *Plan, name string) Server {
	t.Helper()
	for _, server := range plan.Servers {
		if server.Name == name {
			return server
		}
	}
	t.Fatalf("server %s of the plan: got none, want one", name)
	return Server{}
}

// The action of a service follows from its comparison alone, row by row
// of the first table of REL-013.
//
// Spec: REL-013, REL-019, REL-020, REL-024
func TestPlan_ActionOfAService(t *testing.T) {
	tests := []struct {
		name     string
		compared Compared
		first    bool
		recreate bool
		changes  []string
		action   Action
		code     string
	}{
		{name: "no_container_on_a_first_deployment", compared: Compared{Action: comparedCreate}, first: true, action: ActionCreate, code: reasonFirst},
		// REL-013-2: the container was removed by hand after a dry run.
		{name: "no_container", compared: Compared{Action: comparedCreate}, action: ActionCreate, code: reasonNoContainer},
		{name: "definition_changed", compared: Compared{Action: comparedReplace}, changes: []string{"environment"}, action: ActionReplace, code: reasonChanged},
		// REL-013-9: the container has exited and matches the release.
		{name: "matching_container_that_does_not_run", compared: Compared{Action: comparedReplace}, action: ActionReplace, code: reasonNoMatch},
		{name: "recreated", compared: Compared{Action: comparedReplace}, recreate: true, changes: []string{"environment"}, action: ActionReplace, code: reasonRecreate},
		// REL-013-4 and REL-013-5.
		{name: "stopped_on_purpose", compared: Compared{Action: comparedRecord}, action: ActionRecord, code: reasonStopped},
		// REL-013-8.
		{name: "stopped_on_purpose_and_running", compared: Compared{Action: comparedStop}, action: ActionRecord, code: reasonStop},
		// REL-013-4, second run: the stop is complete, and the plan still
		// tells the service from one that runs.
		{name: "stopped_on_purpose_and_settled", compared: Compared{Action: comparedUnchanged, Stopped: true}, action: ActionRecord, code: reasonStoppedKept},
		{name: "stopped_on_purpose_and_settled_with_a_leftover", compared: Compared{Action: comparedUnchanged, Stopped: true, Leftovers: 1}, action: ActionRecord, code: reasonStoppedKept},
		{name: "matches", compared: Compared{Action: comparedUnchanged}, action: ActionUnchanged, code: reasonMatches},
		{name: "matches_with_a_leftover", compared: Compared{Action: comparedUnchanged, Leftovers: 2}, action: ActionUnchanged, code: reasonLeftovers},
		{name: "action_that_the_planner_does_not_know", compared: Compared{Action: "rename"}, action: ActionUnknown, code: reasonUnobserved},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			action, code, reason := reasoned(tt.compared, Member{Recreate: tt.recreate}, tt.first, tt.changes)
			if action != tt.action || code != tt.code || reason == "" {
				t.Errorf("reasoned: got the action %s with the reason %s (%q), want %s with %s and a sentence", action, code, reason, tt.action, tt.code)
			}
		})
	}
}

// A server is unchanged only when every condition of REL-019 holds. One
// that is not takes part in the run, also where no service is replaced.
//
// Spec: REL-012, REL-019, REL-037
func TestPlan_UnchangedServer(t *testing.T) {
	tests := []struct {
		name string
		// change changes what web1 holds, or what its comparison returns.
		change     func(obs *Observation, compared map[string]Compared)
		status     Status
		recordOnly bool
	}{
		{name: "everything_matches", change: func(*Observation, map[string]Compared) {}, status: StatusUnchanged},
		{
			// REL-013-4: a service that is stopped on purpose
			// and has reached the stopped state leaves the server
			// unchanged, although its action is record.
			name: "stopped_service_that_is_settled",
			change: func(_ *Observation, compared map[string]Compared) {
				compared["worker"] = Compared{Action: comparedUnchanged, Stopped: true}
			},
			status: StatusUnchanged,
		},
		{
			// REL-019-9.
			name: "leftover",
			change: func(_ *Observation, compared map[string]Compared) {
				compared["web"] = Compared{Action: comparedUnchanged, Leftovers: 1}
			},
			status: StatusRollout,
		},
		{
			// REL-019-6: the run ended before its record was closed.
			name: "pending_record",
			change: func(obs *Observation, _ map[string]Compared) {
				pending := *obs.Records.Current
				pending.Seq, pending.Status = 2, state.StatusPending
				*obs = after(*obs, pending)
			},
			status: StatusRollout, recordOnly: true,
		},
		{
			// REL-019-5: the current release is another one.
			name: "current_release_is_not_that_of_the_run",
			change: func(obs *Observation, _ map[string]Compared) {
				current := *obs.Records.Current
				current.Release = "20261220-101500-9b8c7d6e"
				obs.Records.Current, obs.Records.Newest = &current, &current
			},
			status: StatusRollout, recordOnly: true,
		},
		{
			name: "current_release_is_not_known",
			change: func(obs *Observation, _ map[string]Compared) {
				obs.Records.CurrentUnknown, obs.Records.Unreadable = true, []string{"projects/shop/default/releases/000002-x.json"}
			},
			status: StatusRollout, recordOnly: true,
		},
		{
			// REL-019-8.
			name: "stop_that_is_not_complete",
			change: func(_ *Observation, compared map[string]Compared) {
				compared["worker"] = Compared{Action: comparedStop}
			},
			status: StatusRollout,
		},
		{
			name: "service_to_replace",
			change: func(_ *Observation, compared map[string]Compared) {
				compared["worker"] = Compared{Action: comparedReplace}
			},
			status: StatusRollout,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := later(t, history(t, shop), shop, nil, nil)
			// The release is continued whatever web1 holds: web2 and web3
			// name it.
			obs := r.Observed["web1"]
			compared := map[string]Compared{"web": {Action: comparedUnchanged}, "worker": {Action: comparedUnchanged}}
			tt.change(&obs, compared)
			r.Observed["web1"] = obs
			draft, err := Prepare(r)
			if err != nil {
				t.Fatalf("Prepare: got error %v, want a draft", err)
			}
			all := seen(draft)
			all["web1"] = compared
			plan, err := draft.Plan(all)
			if err != nil {
				t.Fatalf("Plan: got error %v, want a plan", err)
			}
			if draft.Decision.Release != releaseOne {
				t.Fatalf("release: got %s, want the continuation of %s", draft.Decision.Release, releaseOne)
			}
			server := serverOf(t, plan, "web1")
			if server.Status != tt.status || server.RecordOnly != tt.recordOnly {
				t.Errorf("web1: got the status %s and record only %t, want %s and %t", server.Status, server.RecordOnly, tt.status, tt.recordOnly)
			}
			_, runs := plan.Run("web1")
			inBatch := len(plan.Batches.List) == 1 && slices.Contains(plan.Batches.List[0], "web1")
			if want := tt.status == StatusRollout; runs != want || inBatch != want || (server.Batch == 1) != want {
				t.Errorf("web1: got a run %t, a place in a batch %t and the batch %d, want each exactly for a server in the rollout", runs, inBatch, server.Batch)
			}
			if plan.Unchanged() != (tt.status == StatusUnchanged) {
				t.Errorf("Unchanged: got %t, want it exactly when every server is unchanged", plan.Unchanged())
			}
			if tt.name == "stopped_service_that_is_settled" {
				for _, step := range server.Steps {
					if want := map[string]Action{"web": ActionUnchanged, "worker": ActionRecord}[step.Service]; step.Action != want {
						t.Errorf("%s: got the action %s, want %s", step.Service, step.Action, want)
					}
				}
			}
		})
	}
}

// The first deployment on a server creates every service, from the same
// call as every later one.
//
// Spec: REL-024
func TestPlan_FirstDeployment(t *testing.T) {
	_, plan := planned(t, load(t, shop).request(t, nil, nil))
	for _, server := range plan.Servers {
		if !server.First || server.Current != "" || server.CurrentUnknown || server.Status != StatusRollout {
			t.Errorf("%s: got %+v, want a first deployment without a current release in the rollout", server.Name, server)
		}
		for _, step := range server.Steps {
			if step.Action != ActionCreate || step.Why != reasonFirst {
				t.Errorf("%s on %s: got %s (%s), want create on a first deployment", step.Service, server.Name, step.Action, step.Why)
			}
		}
	}
}

// What the run of a server takes: the members in the order of the
// configuration with their definitions of the release, their order, and
// for a stop-first service the definition that the records hold.
//
// Spec: REL-004, REL-016, REL-026, SVC-031
func TestPlan_RunOfAServer(t *testing.T) {
	first := history(t, shop)
	r := newVersion(later(t, first, shop, nil, []string{"worker"}))
	draft, plan := planned(t, r)
	run, runs := plan.Run("web2")
	if !runs {
		t.Fatalf("run of web2: got none, want one")
	}
	if !reflect.DeepEqual(run, draft.Runs[1]) {
		t.Errorf("run of the plan: got %+v, want the run of the draft, %+v", run, draft.Runs[1])
	}
	if run.Release != releaseTwo || run.ManifestHash != manifestTwo || run.Version != versionTwo || run.Project != "shop" || run.Environment != "default" || !run.Limited {
		t.Errorf("run: got %+v, want the release of the decision, the namespace and the limit to services", run)
	}
	if len(run.Members) != 2 || run.Members[0].Name != "web" || run.Members[1].Name != "worker" || !slices.Equal(run.Order, []string{"worker"}) {
		t.Fatalf("members: got %+v with the order %q, want web and worker in the order of the configuration and worker alone in the order", run.Members, run.Order)
	}
	web, worker := run.Members[0], run.Members[1]
	old := first.Observed["web2"].Records.Current.Services
	// REL-004-3: the entry of a service outside the scope describes the
	// container that keeps running.
	if !web.NotSelected || web.Container.Hash != old["web"].DefinitionHash || web.Container.Image != old["web"].Image || !sameJSON(web.Rendered, old["web"].Definition) {
		t.Errorf("member web: got %+v, want the definition that the record of the server holds", web)
	}
	if worker.NotSelected || worker.Container.Release != releaseTwo || worker.Container.Definition.ImageDigest != digestTwo || worker.Platform != "linux/amd64" {
		t.Errorf("member worker: got %+v, want the definition of the new release", worker)
	}
	rendered, err := definition.Decode(worker.Rendered)
	if err != nil || rendered.Hash() != worker.Container.Hash {
		t.Errorf("rendered definition of worker: got the hash %s and error %v, want the definition of the hash %s", rendered.Hash(), err, worker.Container.Hash)
	}
	if worker.Former == nil || worker.Former.Hash != old["worker"].DefinitionHash || worker.Former.Release != releaseOne || worker.Former.Definition.ImageDigest != digestOne {
		t.Errorf("former definition of worker: got %+v, want the definition of the record of %s", worker.Former, releaseOne)
	}
	if !slices.Equal(worker.Needs, []string{"web"}) {
		t.Errorf("needs of worker: got %q, want web", worker.Needs)
	}
}

// A service that uses a feature of a later milestone is not planned, and
// its server has no run: nothing is left out silently.
//
// Spec: REL-013
func TestPlan_ServiceThatIsNotPlanned(t *testing.T) {
	draft, plan := planned(t, load(t, shopSealed).request(t, nil, nil))
	step := stepOf(t, plan, "web1", "worker")
	if step.Action != ActionNotPlanned || !strings.Contains(step.Reason, "secret files of a service with a read-only root filesystem") || !strings.Contains(step.Reason, "Release 1") {
		t.Errorf("step of worker: got %+v, want not_planned with the feature and its milestone", step)
	}
	if server := serverOf(t, plan, "web1"); server.Status != StatusNotPlanned || server.Batch != 0 {
		t.Errorf("web1: got %+v, want a server that is not planned and in no batch", server)
	}
	if _, runs := plan.Run("web1"); runs {
		t.Errorf("run of web1: got one, want none")
	}
	if len(draft.Runs[0].Unplanned) != 1 || draft.Runs[0].Unplanned[0].Service != "worker" {
		t.Errorf("run of the draft: got the unplanned services %+v, want worker", draft.Runs[0].Unplanned)
	}
	var features []string
	for _, entry := range plan.NotPlanned {
		features = append(features, entry.Feature)
		if entry.Milestone == "" || entry.Detail == "" {
			t.Errorf("not planned %q: got no milestone or no detail, want both", entry.Feature)
		}
	}
	for _, want := range []string{"parts of routes and of the ingress", "secret files of a stateful service", "stateful services", "hooks", "builds"} {
		if !slices.Contains(features, want) {
			t.Errorf("not planned: got %q, want %q among them", features, want)
		}
	}
}

// A service that is disabled for the environment and that a record of a
// server still names is not removed by a deployment: its container is
// left as it is, and a warning names the command that removes it.
//
// Spec: REL-022, CFG-028
func TestPlan_DisabledServiceIsKept(t *testing.T) {
	// Case REL-022-3.
	const shopReportsDisabled = shopReports + "    enabled: false\n"
	before := history(t, shopReports)
	disabled := later(t, before, shopReportsDisabled, nil, nil)
	disabled.Release.ManifestHash = manifestTwo
	draft, computed := planned(t, disabled)

	for _, server := range computed.Servers {
		for _, step := range server.Steps {
			if step.Service == "reports" {
				t.Errorf("step of reports on %s: got %+v, want none: the service is neither deployed nor removed", server.Name, step)
			}
		}
	}
	if run := draft.Runs[0]; len(run.Removals) != 0 {
		t.Errorf("run of web1: got the removals %+v, want none", run.Removals)
	}
	if impact := computed.Impact(); impact.Needed {
		t.Errorf("impact: got a needed confirmation, want none: nothing is removed")
	}
	warned := false
	for _, warning := range computed.Warnings {
		if warning.Condition != warnDisabledKept {
			continue
		}
		warned = true
		if warning.Server != "web1" || warning.Service != "reports" || !strings.Contains(warning.Message, "starshift remove --services reports") {
			t.Errorf("warning: got %+v, want reports on web1 and the command that removes it", warning)
		}
	}
	if !warned {
		t.Errorf("warnings: got %+v, want one with the condition %s", computed.Warnings, warnDisabledKept)
	}
}

// A plan with a remove action needs confirmation, and a plan that was
// computed under the lock must not remove or interrupt what the confirmed
// plan did not show.
//
// Spec: REL-013, REL-022, REL-026, REL-029, CLI-014
func TestPlan_RemovalAndItsConfirmation(t *testing.T) {
	before := history(t, shopReports)
	removal := later(t, before, shop, nil, nil)
	removal.Release.ManifestHash = manifestTwo
	draft, computed := planned(t, removal)

	step := stepOf(t, computed, "web1", "reports")
	if step.Action != ActionRemove || step.Why != reasonUndeclared || step.Place != 3 {
		t.Errorf("step of reports: got %+v, want remove after the other services of the server", step)
	}
	impact := computed.Impact()
	if !impact.Needed || !strings.Contains(strings.Join(impact.Lines, "\n"), "Removed: reports on web1") || impact.Question == "" {
		t.Errorf("impact: got %+v, want a needed confirmation that names the removal of reports on web1", impact)
	}
	if run := draft.Runs[0]; len(run.Removals) != 1 || run.Removals[0].Service != "reports" {
		t.Errorf("run of web1: got the removals %+v, want reports", run.Removals)
	}

	// The plan that was shown held no removal.
	_, shown := planned(t, later(t, history(t, shop), shop, nil, nil))
	if impact := shown.Impact(); impact.Needed {
		t.Errorf("impact of a plan without a removal: got a needed confirmation, want none")
	}
	err := Confirmed(shown, computed)
	var refused *exit.StructuredError
	if !errors.As(err, &refused) {
		t.Fatalf("Confirmed: got error %v, want an *exit.StructuredError", err)
	}
	if refused.Class != exit.Refused || refused.Code != exit.PlanNotConfirmed || !strings.Contains(refused.Message, "the removal of reports on web1") || refused.Observed != "nothing was changed" {
		t.Errorf("error: got %+v, want the class refused, the code plan.not_confirmed and the removal that was not shown", refused)
	}
	if err := Confirmed(computed, computed); err != nil {
		t.Errorf("Confirmed with the plan that was shown: got error %v, want none", err)
	}
	if err := Confirmed(computed, shown); err != nil {
		t.Errorf("Confirmed with a plan that removes less: got error %v, want none", err)
	}

	// A run that is limited to services removes nothing.
	limited := later(t, before, shop, nil, []string{"web"})
	limited.Release.ManifestHash = manifestTwo
	_, plan := planned(t, limited)
	for _, server := range plan.Servers {
		for _, step := range server.Steps {
			if step.Action == ActionRemove {
				t.Errorf("%s on %s in a run that is limited to services: got remove, want no removal", step.Service, server.Name)
			}
		}
	}

	// A service that is placed on fewer servers is removed where it is
	// no longer placed.
	fewer := strings.Replace(shop, "    servers: [web1, web2, web3]\n    command: [bin/worker]", "    servers: [web1]\n    command: [bin/worker]", 1)
	moved := later(t, history(t, shop), fewer, nil, nil)
	_, plan = planned(t, moved)
	if step := stepOf(t, plan, "web2", "worker"); step.Action != ActionRemove || step.Why != reasonUnplaced {
		t.Errorf("step of worker on web2: got %+v, want remove of a service that is no longer placed there", step)
	}
	if step := stepOf(t, plan, "web1", "worker"); step.Action != ActionUnchanged {
		t.Errorf("step of worker on web1: got %+v, want unchanged", step)
	}
}

// A limit to servers leaves the other servers out of the plan and warns
// about the pre-switch entries.
//
// Spec: REL-013, REL-025
func TestPlan_LimitToServers(t *testing.T) {
	_, plan := planned(t, newVersion(later(t, history(t, shop), shopHook, []string{"web1"}, nil)))
	if len(plan.Servers) != 1 || plan.Servers[0].Name != "web1" || !slices.Equal(plan.Outside, []string{"web2", "web3"}) {
		t.Errorf("servers: got %+v and outside %q, want web1 alone and the two others outside", plan.Servers, plan.Outside)
	}
	warned := slices.ContainsFunc(plan.Warnings, func(w Warning) bool { return w.Condition == warnPreSwitch })
	if !warned || len(plan.Hooks) != 1 || plan.Hooks[0].Point != "pre-switch" || len(plan.Hooks[0].Entries) != 1 {
		t.Errorf("warnings %+v and hooks %+v: want the warning about the pre-switch entries and the hook point", plan.Warnings, plan.Hooks)
	}
	// REL-025-4 does not arise without a limit.
	_, plan = planned(t, newVersion(later(t, history(t, shop), shopHook, nil, nil)))
	if slices.ContainsFunc(plan.Warnings, func(w Warning) bool { return w.Condition == warnPreSwitch }) || len(plan.Outside) != 0 {
		t.Errorf("plan without a limit: got the warnings %+v and outside %q, want neither", plan.Warnings, plan.Outside)
	}
}

// A service that needs a stateful service which is left as it is is held
// back, and the others proceed.
//
// Spec: REL-017, REL-023
func TestPlan_HeldBack(t *testing.T) {
	r := newVersion(later(t, history(t, shopDatabase), shopDatabase, nil, nil))
	obs := r.Observed["web1"]
	obs.Left = []string{"db"}
	r.Observed["web1"] = obs
	draft, plan := planned(t, r)
	if step := stepOf(t, plan, "web1", "worker"); step.Action != ActionHeld || step.HeldBy != "db" {
		t.Errorf("step of worker: got %+v, want held by db", step)
	}
	if step := stepOf(t, plan, "web1", "web"); step.Action != ActionReplace {
		t.Errorf("step of web: got %+v, want replace", step)
	}
	if want := []Stateful{{Name: "db", Action: "none", Left: true}}; !reflect.DeepEqual(draft.Runs[0].Stateful, want) {
		t.Errorf("stateful services of the run: got %+v, want %+v", draft.Runs[0].Stateful, want)
	}
}

// The notices of a plan about what a replacement interrupts and about
// the restart policy.
//
// Spec: REL-015, REL-016, SVC-023, SVC-024, SVC-029, SVC-043
func TestPlan_Notices(t *testing.T) {
	text := shop + `    volumes: ["data:/data"]
    restart: "no"
    cap_add: [NET_BIND_SERVICE]
    pids_limit: 8192
  mailer:
    servers: [web1]
    command: [bin/mailer]
    restart: on-failure:3
`
	_, plan := planned(t, newVersion(later(t, history(t, text), text, nil, nil)))
	var codes []string
	for _, note := range plan.Notes {
		codes = append(codes, note.Service+":"+note.Kind)
		if !strings.HasPrefix(note.Text, note.Service+" ") {
			t.Errorf("notice %s: got %q, want a sentence about the service", note.Kind, note.Text)
		}
	}
	want := []string{"web:runs_twice", "worker:interrupted", "worker:writes_storage", "worker:restart_no", "mailer:runs_twice", "mailer:restart_on_failure"}
	if !slices.Equal(codes, want) {
		t.Errorf("notices: got %q, want %q", codes, want)
	}
	safety := map[string][]string{}
	for _, entry := range plan.Safety {
		safety[entry.Service] = entry.Exceptions
	}
	if len(safety["web"]) != 0 || !slices.Equal(safety["worker"], []string{"pids_limit: 8192", "cap_add: NET_BIND_SERVICE"}) {
		t.Errorf("safety exceptions: got %q, want none for web and the two of worker", safety)
	}

	// A plan that replaces nothing has no notice about a replacement, and
	// an exception that the current release does not hold is a change.
	weaker := strings.Replace(text, "pids_limit: 8192", "pids_limit: unlimited", 1)
	r := later(t, history(t, text), weaker, []string{"web1"}, []string{"worker"})
	r.Release.ManifestHash = manifestTwo
	_, plan = planned(t, r)
	for _, entry := range plan.Safety {
		if want := []string{"pids_limit: unlimited (change)", "cap_add: NET_BIND_SERVICE"}; !slices.Equal(entry.Exceptions, want) {
			t.Errorf("safety exceptions of %s: got %q, want %q", entry.Service, entry.Exceptions, want)
		}
	}
	_, plan = planned(t, later(t, history(t, text), text, nil, nil))
	for _, note := range plan.Notes {
		if note.Kind == "runs_twice" || note.Kind == "interrupted" || note.Kind == "writes_storage" {
			t.Errorf("notices of a plan that replaces nothing: got %s for %s, want none about a replacement", note.Kind, note.Service)
		}
	}
}

// The definition that a failed stop-first replacement returns to is
// withheld where it names a secret that the configuration no longer gives
// to the service on the server: the plan states it for each such service
// and server, naming the secret, in its warnings, in its document and in
// the impact before the confirmation, and the run goes ahead without it.
// Where the configuration still gives the secret, the definition is the
// former one, and the plan states nothing of the kind.
//
// Cases REL-016-7 and SCT-026-7 as far as the plan shows them.
//
// Spec: REL-016, SCT-026, REL-013
func TestPlan_FormerDefinitionWithheld(t *testing.T) {
	declared := strings.Replace(shop, "services:\n", "secrets:\n  token: {environment: SHOP_TOKEN}\nservices:\n", 1)
	// withToken gives the secret to worker, the last service of shop.
	withToken := declared + "    environment:\n      TOKEN: {secret: token}\n"
	tests := []struct {
		name string
		// text is the configuration of the second deployment.
		text     string
		withheld bool
	}{
		{name: "secret_no_longer_given", text: declared, withheld: true},
		{name: "secret_no_longer_declared", text: shop, withheld: true},
		{name: "secret_still_given", text: withToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, plan := planned(t, newVersion(later(t, history(t, withToken), tt.text, nil, nil)))
			var warned []string
			for _, warning := range plan.Warnings {
				if warning.Condition == warnNoReturn {
					warned = append(warned, warning.Service+"@"+warning.Server)
					if !strings.Contains(warning.Message, "names the secret token") || !strings.Contains(warning.Message, "does not start the former definition again") {
						t.Errorf("warning: got %q, want the statement that names the secret", warning.Message)
					}
				}
			}
			for _, server := range []string{"web1", "web2", "web3"} {
				run, runs := plan.Run(server)
				if !runs {
					t.Fatalf("run of %s: got none, want one", server)
				}
				worker := run.Members[1]
				if step := stepOf(t, plan, server, "worker"); step.Action != ActionReplace || step.Replacement != state.ModeStopFirst {
					t.Fatalf("step of worker on %s: got %+v, want a stop-first replacement", server, step)
				}
				switch {
				case tt.withheld && (worker.Former != nil || !slices.Equal(worker.Withheld, []string{"token"})):
					t.Errorf("worker on %s: got the former definition %v and the withheld secrets %q, want none and token", server, worker.Former, worker.Withheld)
				case !tt.withheld && (worker.Former == nil || len(worker.Withheld) != 0):
					t.Errorf("worker on %s: got the former definition %v and the withheld secrets %q, want the former definition and none", server, worker.Former, worker.Withheld)
				}
			}
			impact := strings.Join(plan.Impact().Lines, "\n")
			document, err := json.Marshal(plan.Document())
			if err != nil {
				t.Fatalf("document: got error %v, want JSON", err)
			}
			if !tt.withheld {
				if len(warned) != 0 || strings.Contains(impact, "Not returned") || strings.Contains(string(document), warnNoReturn) {
					t.Errorf("plan: got the warnings %q and the impact %q, want no statement of a withheld definition", warned, impact)
				}
				return
			}
			if want := []string{"worker@web1", "worker@web2", "worker@web3"}; !slices.Equal(warned, want) {
				t.Errorf("warnings: got %q, want %q", warned, want)
			}
			if !strings.Contains(impact, "Not returned to the former definition after a failed stop-first replacement: worker on web1, worker on web2, worker on web3") {
				t.Errorf("impact: got %q, want the services that are not returned to their former definition", impact)
			}
			if !strings.Contains(string(document), `"code":"`+warnNoReturn+`","message":"worker on web1: a failed stop-first replacement does not start the former definition again, because it names the secret token`) {
				t.Errorf("document: got %s, want the warning of worker on web1 with the secret", document)
			}
			if !strings.Contains(plan.Text(), "worker on web2: a failed stop-first replacement does not start the former definition again") {
				t.Errorf("text: got %s, want the warning", plan.Text())
			}
			// A plan under the lock that withholds what the shown plan did
			// not was not confirmed.
			_, shown := planned(t, newVersion(later(t, history(t, withToken), withToken, nil, nil)))
			var refused *exit.StructuredError
			if err := Confirmed(shown, plan); !errors.As(err, &refused) || refused.Code != exit.PlanNotConfirmed || !strings.Contains(refused.Message, "without a return to its former definition") {
				t.Errorf("Confirmed: got %v, want the refusal that names the replacement without a return", err)
			}
			if err := Confirmed(plan, plan); err != nil {
				t.Errorf("Confirmed of the same plan: got %v, want none", err)
			}
		})
	}
}

// The offline plan holds what REL-042 lists and states that it cannot
// show what will change.
//
// Spec: REL-042
func TestOffline(t *testing.T) {
	r := load(t, shopHook).request(t, nil, nil)
	r.Mode, r.Observed = ModeOffline, nil
	r.Release.ManifestHash = ""
	delete(r.Release.Images, "worker")
	plan, err := Offline(r)
	if err != nil {
		t.Fatalf("Offline: got error %v, want a plan", err)
	}
	if plan.Decision.Release != "" || len(plan.Batches.List) != 1 || len(plan.Batches.List[0]) != 3 || plan.Unchanged() {
		t.Errorf("plan: got the release %q and the batches %q, want no release and one batch of the three servers", plan.Decision.Release, plan.Batches.List)
	}
	for _, server := range plan.Servers {
		if server.Status != StatusOffline || server.Batch != 1 || !slices.Equal(server.Order, []string{"web", "worker"}) {
			t.Errorf("%s: got %+v, want a server that was not read, in batch 1, with the order of its services", server.Name, server)
		}
		if _, runs := plan.Run(server.Name); runs {
			t.Errorf("run of %s: got one, want none in an offline plan", server.Name)
		}
		for _, step := range server.Steps {
			var rendered map[string]any
			if err := json.Unmarshal(step.Definition, &rendered); err != nil || step.Action != ActionUnknown || step.Why != reasonOffline || step.Replacement == "" {
				t.Errorf("%s on %s: got %+v, want an unknown action with the rendered definition and the replacement mode", step.Service, server.Name, step)
			}
			wantImage, wantDigest := repository+"@"+digestOne, any(digestOne)
			if step.Service == "worker" {
				wantImage, wantDigest = unresolved, unresolved
			}
			if step.Image != wantImage || rendered["image_digest"] != wantDigest {
				t.Errorf("%s on %s: got the image %q and the digest %v, want %q and %v", step.Service, server.Name, step.Image, rendered["image_digest"], wantImage, wantDigest)
			}
		}
	}
	text := plan.Text()
	for _, want := range []string{"No server was read, so this plan cannot show what will change.", "pre-switch: pre-switch[1] on the operator machine; no secrets", "image unresolved", "default safety settings"} {
		if !strings.Contains(text, want) {
			t.Errorf("text of the offline plan: got no %q, want it", want)
		}
	}
	if doc := plan.Document(); doc.Observed || doc.Mode != "offline" || doc.Release.ID != nil || doc.Release.Kind != unknown {
		t.Errorf("document: got %+v, want a plan that is not observed and names no release", doc.Release)
	}
	if _, err := Prepare(r); err == nil {
		t.Errorf("Prepare of an offline request: got no error, want an *InputError")
	}
}

// A request that is not valid is refused before anything is computed.
func TestPrepare_Input(t *testing.T) {
	tests := map[string]func(r *Request){
		"mode":                func(r *Request) { r.Mode = 0 },
		"configuration":       func(r *Request) { r.Effective = nil },
		"inventory":           func(r *Request) { r.Inventory = nil },
		"no_server":           func(r *Request) { r.Scope.Servers = nil },
		"unknown_server":      func(r *Request) { r.Scope.Servers[0].Name = "web9" },
		"unknown_service":     func(r *Request) { r.Scope.Services[0].Name = "cron" },
		"version":             func(r *Request) { r.Release.Version = "" },
		"manifest_hash":       func(r *Request) { r.Release.ManifestHash = "sha256:abc" },
		"time":                func(r *Request) { r.Now = time.Time{} },
		"missing_observation": func(r *Request) { delete(r.Observed, "web2") },
		"missing_image":       func(r *Request) { delete(r.Release.Images, "web") },
		"image_without_a_digest": func(r *Request) {
			r.Release.Images["web"] = definition.Image{Reference: repository + ":latest"}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			r := load(t, shop).request(t, nil, nil)
			change(&r)
			var input *InputError
			if _, err := Prepare(r); !errors.As(err, &input) || input.Error() == "" {
				t.Errorf("Prepare: got error %v, want an *InputError", err)
			}
		})
	}
	t.Run("missing_comparison", func(t *testing.T) {
		draft, err := Prepare(load(t, shop).request(t, nil, nil))
		if err != nil {
			t.Fatalf("Prepare: got error %v, want a draft", err)
		}
		compared := seen(draft)
		delete(compared["web3"], "worker")
		var input *InputError
		if _, err := draft.Plan(compared); !errors.As(err, &input) || !strings.Contains(input.Problem, "worker on web3") {
			t.Errorf("Plan: got error %v, want an *InputError that names worker on web3", err)
		}
	})
}

// planSchema returns the schema of the JSON form of a plan.
func planSchema(t *testing.T) *jsonschema.Validator {
	t.Helper()
	var actions, statuses []string
	for _, action := range Actions() {
		actions = append(actions, string(action))
	}
	for _, status := range Statuses() {
		statuses = append(statuses, string(status))
	}
	schema, err := jsonschema.Generate(reflect.TypeFor[Document](), map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[Action]():          jsonschema.Closed(actions...),
		reflect.TypeFor[Status]():          jsonschema.Closed(statuses...),
		reflect.TypeFor[json.RawMessage](): jsonschema.Any("The rendered definition of a service in an offline plan, or null."),
	})
	if err != nil {
		t.Fatalf("schema of the plan: got error %v, want a type that follows the conventions of the documents", err)
	}
	encoded, err := schema.Encode()
	if err != nil {
		t.Fatalf("schema of the plan: got error %v, want none", err)
	}
	validator, err := jsonschema.NewValidator(encoded)
	if err != nil {
		t.Fatalf("schema of the plan: got error %v, want a schema", err)
	}
	return validator
}

// The JSON form of every plan follows the conventions of all documents:
// every member is present, lists are never null, and the actions and the
// states are those that the package declares.
//
// Spec: CLI-023
func TestDocument_FollowsTheConventions(t *testing.T) {
	validator := planSchema(t)
	for name, build := range scenarios() {
		t.Run(name, func(t *testing.T) {
			plan := build(t)
			encoded := indented(t, plan.Document())
			for _, problem := range validator.ValidateClosed(encoded) {
				t.Errorf("document against the schema of its type: %s", problem)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("document: got error %v, want JSON", err)
			}
			for _, member := range []string{"not_targeted", "services", "servers", "order", "warnings", "notices", "safety", "hooks", "not_planned"} {
				if _, isList := decoded[member].([]any); !isList {
					t.Errorf("member %s: got %v, want a list", member, decoded[member])
				}
			}
			// The text and the document state the same servers and
			// actions.
			text := plan.Text()
			for _, server := range plan.Servers {
				for _, step := range server.Steps {
					if !strings.Contains(text, step.Service) || !strings.Contains(text, string(step.Action)) {
						t.Errorf("text: got no %s with the action %s, want what the document holds", step.Service, step.Action)
					}
				}
			}
		})
	}
}

// A volume path of an image is covered by a mount whose target equals it
// after normalisation, and by no mount above or below it.
//
// Spec: DAT-029
func TestVolumePaths(t *testing.T) {
	member := Member{Name: "web"}
	member.Container.Definition.Mounts = []definition.Mount{
		{Type: definition.MountVolume, Source: "shop-default-uploads", Target: "/app/uploads"},
		{Type: definition.MountVolume, Source: "shop-default-data", Target: "/data"},
		{Type: definition.MountBind, Source: "/srv/cache", Target: "/var/cache/app"},
	}
	var got []string
	for _, warning := range VolumePaths("web1", member, []string{"/app/uploads/", "/data/inner", "/var/cache", "/app/tmp"}) {
		if warning.Condition != warnVolumePath || warning.Server != "web1" || warning.Service != "web" {
			t.Errorf("warning: got %+v, want %s of web on web1", warning, warnVolumePath)
		}
		got = append(got, strings.Split(warning.Message, `"`)[1])
	}
	if want := []string{"/data/inner", "/var/cache", "/app/tmp"}; !slices.Equal(got, want) {
		t.Errorf("paths that are not covered: got %q, want %q", got, want)
	}
}

// A path is covered by a target that equals it after normalisation, and by
// no target above or below it. Each path is named once.
//
// Spec: DAT-030
func TestUncoveredPaths(t *testing.T) {
	targets := []string{"/var/lib/postgresql", "/data/inner", "/srv/"}
	got := UncoveredPaths(targets, []string{"/var/lib/postgresql/data", "/data", "/srv", "/data/", "/var//lib/postgresql/"})
	if want := []string{"/var/lib/postgresql/data", "/data"}; !slices.Equal(got, want) {
		t.Errorf("paths that are not covered: got %q, want %q", got, want)
	}
	if got := UncoveredPaths(nil, nil); len(got) != 0 {
		t.Errorf("an image without volume paths: got %q, want none", got)
	}
}
