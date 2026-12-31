package planner

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// shopPerServer is shop with a variable of worker that web2 alone
// receives: the definition hash of worker on web2 differs, and nothing
// else.
const shopPerServer = shop + `    server_environment:
      web2: {QUEUES: slow}
`

// partly returns what the servers hold after the second version of the
// tests succeeded on web1 and web2 and failed on web3, where web was
// made current and worker failed.
func partly(t *testing.T, recreate bool) Request {
	t.Helper()
	first := history(t, shop)
	second := later(t, first, shop, nil, nil)
	if recreate {
		second.Options.Recreate = true
	} else {
		second = newVersion(second)
	}
	_, plan := planned(t, second)
	for _, name := range []string{"web1", "web2", "web3"} {
		run, runs := plan.Run(name)
		if !runs {
			t.Fatalf("run of %s: got none, want one", name)
		}
		record := recordOf(run, 2, state.StatusSucceeded, nil)
		if name == "web3" {
			record = recordOf(run, 2, state.StatusFailed, map[string]string{"worker": state.ResultFailed})
		}
		second.Observed[name] = after(first.Observed[name], record)
	}
	second.Now = secondTime().AddDate(0, 0, 1)
	return second
}

// The decision between a new release and the continuation of one, row by
// row of REL-003 and case by case.
//
// Spec: REL-001, REL-003, REL-020, REL-037
func TestPrepare_DecidesTheRelease(t *testing.T) {
	type want struct {
		release   string
		continued bool
		recreate  bool
		code      string
		// status holds the status of each server in the plan, and actions
		// the action of every service on every server, as
		// "server/service=action".
		status  map[string]Status
		actions []string
	}
	recreated := "20261230-091500-3f9a1c2b"
	tests := []struct {
		name    string
		request func(t *testing.T) Request
		want    want
	}{
		{
			name: "no_record_on_any_server",
			request: func(t *testing.T) Request {
				t.Helper()
				return load(t, shop).request(t, nil, nil)
			},
			want: want{
				release: releaseOne, code: decidedNoRecord,
				status: map[string]Status{"web1": StatusRollout, "web2": StatusRollout, "web3": StatusRollout},
			},
		},
		{
			// REL-003-3.
			name: "configuration_changed_since_the_last_deployment",
			request: func(t *testing.T) Request {
				t.Helper()
				r := later(t, history(t, shop), shopChanged, nil, nil)
				r.Release.ManifestHash = manifestTwo
				return r
			},
			want: want{release: releaseTwo, code: decidedNoRecord, actions: []string{"web1/web=unchanged", "web1/worker=replace"}},
		},
		{
			// REL-003-1 and REL-037-2: the release is continued under its
			// identifier, the server that is done is unchanged, and only
			// the service that does not match is replaced.
			name: "succeeded_on_two_servers_and_failed_on_one",
			request: func(t *testing.T) Request {
				t.Helper()
				return partly(t, false)
			},
			want: want{
				release: releaseTwo, continued: true, code: decidedContinued,
				status:  map[string]Status{"web1": StatusUnchanged, "web2": StatusUnchanged, "web3": StatusRollout},
				actions: []string{"web3/web=unchanged", "web3/worker=replace"},
			},
		},
		{
			// REL-003-2.
			name: "recreate_of_a_release_that_is_current_everywhere",
			request: func(t *testing.T) Request {
				t.Helper()
				r := later(t, history(t, shop), shop, nil, nil)
				r.Options.Recreate = true
				return r
			},
			want: want{
				release: recreated, recreate: true, code: decidedRecreate,
				actions: []string{"web1/web=replace", "web1/worker=replace", "web2/web=replace", "web3/worker=replace"},
			},
		},
		{
			// REL-003-4, without --recreate: the release keeps its intent.
			// The servers that are done are not replaced a second time, and
			// the service on web3 gets a new container although its
			// definition hash equals that of the container there.
			name: "release_created_with_recreate_is_continued",
			request: func(t *testing.T) Request {
				t.Helper()
				return partly(t, true)
			},
			want: want{
				release: recreated, continued: true, recreate: true, code: decidedResumed,
				status:  map[string]Status{"web1": StatusUnchanged, "web2": StatusUnchanged, "web3": StatusRollout},
				actions: []string{"web3/web=unchanged", "web3/worker=replace"},
			},
		},
		{
			// REL-003-4, with --recreate given again.
			name: "release_created_with_recreate_is_continued_with_recreate",
			request: func(t *testing.T) Request {
				t.Helper()
				r := partly(t, true)
				r.Options.Recreate = true
				return r
			},
			want: want{
				release: recreated, continued: true, recreate: true, code: decidedResumed,
				status: map[string]Status{"web1": StatusUnchanged, "web2": StatusUnchanged, "web3": StatusRollout},
			},
		},
		{
			// REL-003-5: the manifest hash is that of the current release,
			// and the run would record another definition hash on web2.
			name: "server_gets_other_values_from_server_environment",
			request: func(t *testing.T) Request {
				t.Helper()
				return later(t, history(t, shop), shopPerServer, nil, nil)
			},
			want: want{
				release: recreated, code: decidedDiffers,
				actions: []string{"web1/web=unchanged", "web1/worker=unchanged", "web2/web=unchanged", "web2/worker=replace", "web3/worker=unchanged"},
			},
		},
		{
			// REL-003-6: a run that was limited to web succeeded, and a
			// run for worker would record another definition for worker.
			name: "run_limited_to_another_service_succeeded",
			request: func(t *testing.T) Request {
				t.Helper()
				first := history(t, shop)
				limited := newVersion(later(t, first, shop, nil, []string{"web"}))
				_, plan := planned(t, limited)
				limited.Observed = deployed(limited, plan)
				again := newVersion(later(t, limited, shop, nil, []string{"worker"}))
				again.Now = secondTime().AddDate(0, 0, 1)
				return again
			},
			want: want{
				release: "20261231-091500-7c4d2e9a", code: decidedDiffers,
				actions: []string{"web1/web=not_selected", "web1/worker=replace"},
			},
		},
		{
			// The newest records name two releases of the manifest: the
			// one whose identifier is greatest in lexical order.
			name: "several_releases_of_the_manifest",
			request: func(t *testing.T) Request {
				t.Helper()
				r := partly(t, false)
				run := Run{Release: "20261230-101500-7c4d2e9a", ManifestHash: manifestTwo, Version: versionTwo}
				r.Observed["web3"] = after(r.Observed["web3"], recordOf(run, 3, state.StatusFailed, nil))
				return r
			},
			want: want{release: "20261230-101500-7c4d2e9a", continued: true, code: decidedContinued},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			draft, plan := planned(t, tt.request(t))
			got := draft.Decision
			if got.Release != tt.want.release || got.Continued != tt.want.continued || got.Recreate != tt.want.recreate || got.Rule != tt.want.code {
				t.Errorf("decision: got %+v, want the release %s, continued %t, recreate %t and the rule %s",
					got, tt.want.release, tt.want.continued, tt.want.recreate, tt.want.code)
			}
			if !state.ValidRelease(got.Release) || got.Reason == "" || got.Taken {
				t.Errorf("decision: got %+v, want an identifier of the form of REL-001, a reason and no taken identifier", got)
			}
			for _, server := range plan.Servers {
				if want, stated := tt.want.status[server.Name]; stated && server.Status != want {
					t.Errorf("status of %s: got %s, want %s", server.Name, server.Status, want)
				}
			}
			var actions []string
			for _, server := range plan.Servers {
				for _, step := range server.Steps {
					actions = append(actions, server.Name+"/"+step.Service+"="+string(step.Action))
				}
			}
			for _, want := range tt.want.actions {
				if !slices.Contains(actions, want) {
					t.Errorf("actions: got %q, want %s among them", actions, want)
				}
			}
			for _, run := range draft.Runs {
				for _, member := range run.Members {
					if !member.NotSelected && (member.Container.Release != got.Release || member.Recreate != got.Recreate) {
						t.Errorf("member %s on %s: got the release %s and recreate %t, want those of the decision", member.Name, run.Server, member.Container.Release, member.Recreate)
					}
				}
			}
		})
	}
}

// A new identifier that equals one of a targeted server is not used: the
// command waits one second and decides again.
//
// Spec: REL-001
func TestPrepare_IdentifierThatIsTaken(t *testing.T) {
	r := later(t, history(t, shop), shop, nil, nil)
	r.Options.Recreate = true
	// The time of the first run gives the identifier of the first release.
	r.Now = firstTime()
	draft, err := Prepare(r)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	if !draft.Decision.Taken || draft.Decision.Release != releaseOne || len(draft.Runs) != 0 {
		t.Errorf("draft: got the decision %+v and %d runs, want the identifier %s as taken and no run", draft.Decision, len(draft.Runs), releaseOne)
	}
	var input *InputError
	if _, err := draft.Plan(nil); !errors.As(err, &input) {
		t.Errorf("Plan of a draft with a taken identifier: got error %v, want an *InputError", err)
	}
	r.Now = firstTime().Add(1e9)
	draft, err = Prepare(r)
	if err != nil || draft.Decision.Taken || draft.Decision.Release != "20261229-143016-3f9a1c2b" {
		t.Errorf("Prepare one second later: got the decision %+v and error %v, want the identifier of that second", draft.Decision, err)
	}
}

// A release is decided from the servers that were read. The decision
// names the servers that were not, and a deployment has no plan without
// them.
//
// Spec: REL-003, REL-013, REL-043
func TestPrepare_ServerThatWasNotObserved(t *testing.T) {
	r := newVersion(later(t, history(t, shop), shop, nil, nil))
	r.Observed["web2"] = Observation{Unobserved: true, Cause: "the connection was refused"}

	t.Run("deployment", func(t *testing.T) {
		_, err := Prepare(r)
		var reported *exit.StructuredError
		if !errors.As(err, &reported) {
			t.Fatalf("Prepare: got error %v, want an *exit.StructuredError", err)
		}
		if reported.Class != exit.Refused || reported.Code != exit.PlanNotObserved || !strings.Contains(reported.Message, "web2") || !strings.Contains(reported.Cause, "the connection was refused") {
			t.Errorf("error: got %+v, want the class refused, the code plan.not_observed, the server web2 and its cause", reported)
		}
	})
	t.Run("dry_run", func(t *testing.T) {
		r.Mode = ModeDryRun
		draft, plan := planned(t, r)
		if !slices.Equal(draft.Decision.Unread, []string{"web2"}) || len(draft.Runs) != 2 {
			t.Errorf("draft: got the unread servers %q and %d runs, want web2 and the runs of the two other servers", draft.Decision.Unread, len(draft.Runs))
		}
		for _, server := range plan.Servers {
			want := StatusRollout
			if server.Name == "web2" {
				want = StatusUnobserved
			}
			if server.Status != want {
				t.Errorf("status of %s: got %s, want %s", server.Name, server.Status, want)
			}
			for _, step := range server.Steps {
				if (step.Action == ActionUnknown) != (server.Name == "web2") {
					t.Errorf("action of %s on %s: got %s, want unknown exactly on the server that was not observed", step.Service, server.Name, step.Action)
				}
			}
		}
		if _, runs := plan.Run("web2"); runs || plan.Unchanged() {
			t.Errorf("plan: got a run of web2 or an unchanged plan, want neither")
		}
	})
}

// Hashes of different schemes are not compared as they are.
//
// Spec: REL-002
func TestSameHash(t *testing.T) {
	_, plan := planned(t, load(t, shop).request(t, []string{"web1"}, nil))
	run, _ := plan.Run("web1")
	member := run.Members[0]
	entry := recordOf(run, 1, state.StatusSucceeded, nil).Services[member.Name]
	tests := []struct {
		name   string
		change func(*state.ReleaseService)
		want   bool
	}{
		{name: "same_scheme_and_same_hash", change: func(*state.ReleaseService) {}, want: true},
		{name: "same_scheme_and_other_hash", change: func(e *state.ReleaseService) { e.DefinitionHash = "1:" + strings.Repeat("0", 64) }},
		{name: "later_scheme", change: func(e *state.ReleaseService) { e.DefinitionHash = "2:" + strings.TrimPrefix(e.DefinitionHash, "1:") }},
		{name: "no_hash", change: func(e *state.ReleaseService) { e.DefinitionHash = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			changed := entry
			tt.change(&changed)
			if got := sameHash(changed, member.Container.Hash); got != tt.want {
				t.Errorf("sameHash(%s): got %t, want %t", changed.DefinitionHash, got, tt.want)
			}
		})
	}
}
