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

// The third version of the tests of a rollback, and the identifiers that
// the times of the story of a test give to its releases.
const (
	versionTri = "c81f02d"
	releaseP   = "20261229-143015-3f9a1c2b"
	releaseQ   = "20261230-143015-7c4d2e9a"
	releaseR   = "20261231-143015-a1b2c3d4"
)

// story is the release records of the servers of a test, by the name of
// each server and the newest first: what a sequence of deployments and
// rollbacks left on servers that hold exactly what their records state.
type story struct {
	t       *testing.T
	records map[string][]state.Release
	runs    int
}

// newStory returns servers that hold nothing.
func newStory(t *testing.T) *story {
	t.Helper()
	return &story{t: t, records: map[string][]state.Release{}}
}

// recordsOf returns what the release records of a server state for a
// run.
func recordsOf(history []state.Release) Records {
	if len(history) == 0 {
		return Records{Missing: true}
	}
	records := Records{Highest: history[0].Seq, Newest: &history[0]}
	for i := range history {
		if history[i].Status == state.StatusSucceeded {
			records.Current = &history[i]
			break
		}
		records.Newer = append(records.Newer, history[i])
	}
	return records
}

// ended is how the run of a server ended in a story: the status of its
// record and the results that are not done. An empty status means that
// the run wrote no record.
type ended struct {
	status  string
	results map[string]string
}

// deploy deploys a version of a configuration to the servers of the
// story and writes the record of every server on which the plan holds a
// change. outcome states how the run of a server ended, or is nil when
// every run succeeded.
func (s *story) deploy(text, version, manifest, digest string, services []string, outcome map[string]ended) *Plan {
	s.t.Helper()
	f := load(s.t, text)
	r := f.request(s.t, nil, services)
	r.Release = f.release(version, manifest, digest)
	r.Now = firstTime().AddDate(0, 0, s.runs)
	s.runs++
	for name := range r.Observed {
		r.Observed[name] = Observation{Records: recordsOf(s.records[name])}
	}
	_, plan := planned(s.t, r)
	for name := range r.Observed {
		run, runs := plan.Run(name)
		how, stated := outcome[name]
		if !stated {
			how = ended{status: state.StatusSucceeded}
		}
		if runs && how.status != "" {
			s.write(name, run, how, r.Now)
		}
	}
	return plan
}

// write writes the record of a run on a server.
func (s *story) write(server string, run Run, how ended, now time.Time) {
	s.t.Helper()
	seq := uint64(1)
	if held := s.records[server]; len(held) > 0 {
		seq = held[0].Seq + 1
	}
	record := recordOf(run, seq, how.status, how.results)
	record.Created = now
	if run.Rollback {
		record.Kind = state.ReleaseRollback
	}
	if current, known := recordsOf(s.records[server]).current(); known {
		record.Previous = &current
	}
	s.records[server] = append([]state.Release{record}, s.records[server]...)
}

// request returns the request of a rollback against what the servers of
// the story hold, with the present configuration of a text.
func (s *story) request(text string, servers []string, release string, services ...string) RollbackRequest {
	s.t.Helper()
	f := load(s.t, text)
	targeted, err := f.inventory.SelectServers(servers)
	if err != nil {
		s.t.Fatalf("SelectServers: got error %v, want the servers", err)
	}
	r := RollbackRequest{
		Effective:        f.effective,
		Inventory:        f.inventory,
		Servers:          targeted,
		Release:          release,
		Services:         services,
		LimitedToServers: len(servers) > 0,
		Operator:         "ana@laptop",
		ToolVersion:      "1.0.0",
		Observed:         map[string]Past{},
	}
	for _, server := range targeted {
		history := slices.Clone(s.records[server.Name])
		r.Observed[server.Name] = Past{Records: recordsOf(history), History: history}
	}
	return r
}

// rolledBack prepares a rollback and returns its plan for servers that
// hold what their records state.
func rolledBack(t *testing.T, r RollbackRequest) (*RollbackDraft, *Rollback) {
	t.Helper()
	draft, err := PrepareRollback(r)
	if err != nil {
		t.Fatalf("PrepareRollback: got error %v, want a draft", err)
	}
	plan, err := draft.Plan(seen(draft.inner))
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	return draft, plan
}

// rollback runs a rollback on the servers of the story: it writes the
// record of the kind rollback on every server on which the plan holds a
// change.
func (s *story) rollback(r RollbackRequest) *Rollback {
	s.t.Helper()
	_, plan := rolledBack(s.t, r)
	now := firstTime().AddDate(0, 0, s.runs)
	s.runs++
	for _, server := range r.Servers {
		if run, runs := plan.Plan.Run(server.Name); runs {
			s.write(server.Name, run, ended{status: state.StatusSucceeded}, now)
		}
	}
	return plan
}

// twoReleases returns servers on which release P and then release Q were
// deployed with success.
func twoReleases(t *testing.T) *story {
	t.Helper()
	s := newStory(t)
	s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
	s.deploy(shop, versionTwo, manifestTwo, digestTwo, nil, nil)
	return s
}

// partial returns servers on which release P was deployed and release Q
// succeeded on web1, failed on web2 after web was made current, and was
// not started on web3.
func partial(t *testing.T) *story {
	t.Helper()
	s := newStory(t)
	s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
	notStarted := state.ReasonNotStarted
	s.deploy(shop, versionTwo, manifestTwo, digestTwo, nil, map[string]ended{
		"web2": {status: state.StatusFailed, results: map[string]string{"worker": state.ResultFailed}},
		"web3": {status: state.StatusFailed, results: map[string]string{"web": state.ResultNotStarted, "worker": state.ResultNotStarted}},
	})
	s.records["web3"][0].Reason = &notStarted
	return s
}

// withSecret returns the record with the definition of a service changed
// so that its environment names a secret.
func withSecret(t *testing.T, record state.Release, service, variable, secret string) state.Release {
	t.Helper()
	entry := record.Services[service]
	held, err := definition.Decode(entry.Definition)
	if err != nil {
		t.Fatalf("Decode: got error %v, want the definition of the record", err)
	}
	held.Environment = append(held.Environment, definition.Variable{Name: variable, Secret: secret})
	encoded, err := held.Encode()
	if err != nil {
		t.Fatalf("Encode: got error %v, want the definition", err)
	}
	entry.Definition, entry.DefinitionHash = encoded, held.Hash()
	services := map[string]state.ReleaseService{}
	for name, other := range record.Services {
		services[name] = other
	}
	services[service] = entry
	record.Services = services
	return record
}

// rollbackScenarios returns the plans of rollbacks against recorded
// observations, by the name of their golden files.
func rollbackScenarios() map[string]func(t *testing.T) *Rollback {
	return map[string]func(t *testing.T) *Rollback{
		// Case REL-038-1: P and then Q on all servers, and a rollback
		// without an identifier.
		"after_a_succeeded_deployment": func(t *testing.T) *Rollback {
			t.Helper()
			_, plan := rolledBack(t, twoReleases(t).request(shop, nil, ""))
			return plan
		},
		// A release that is neither the current nor the previous one, with
		// a present configuration that differs from the one of that time.
		"to_a_named_release": func(t *testing.T) *Rollback {
			t.Helper()
			s := twoReleases(t)
			s.deploy(shopChanged, versionTri, manifestTri, digestTwo, nil, nil)
			_, plan := rolledBack(t, s.request(shopChanged, nil, releaseP))
			return plan
		},
		// Cases REL-038-3 and REL-035-1: a mixed environment.
		"after_a_partial_deployment": func(t *testing.T) *Rollback {
			t.Helper()
			_, plan := rolledBack(t, partial(t).request(shop, nil, releaseP))
			return plan
		},
		"limit_to_servers": func(t *testing.T) *Rollback {
			t.Helper()
			_, plan := rolledBack(t, twoReleases(t).request(shopHook, []string{"web2"}, ""))
			return plan
		},
		// Case REL-008-5: a rollback that is limited to services.
		"limit_to_services": func(t *testing.T) *Rollback {
			t.Helper()
			_, plan := rolledBack(t, twoReleases(t).request(shop, nil, releaseP, "web"))
			return plan
		},
		// Case REL-038-4: the same rollback a second time.
		"nothing_to_change": func(t *testing.T) *Rollback {
			t.Helper()
			s := twoReleases(t)
			s.rollback(s.request(shop, nil, releaseP))
			_, plan := rolledBack(t, s.request(shop, nil, releaseP))
			return plan
		},
		// Everything matches, and the current release is another one:
		// only the record of the kind rollback is written.
		"record_only": func(t *testing.T) *Rollback {
			t.Helper()
			s := newStory(t)
			s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
			s.deploy(shopHook, versionOne, manifestTwo, digestOne, nil, nil)
			_, plan := rolledBack(t, s.request(shopHook, nil, ""))
			return plan
		},
		// Case REL-039-3: the record of the release is no longer kept on
		// a server.
		"refused_record_missing": func(t *testing.T) *Rollback {
			t.Helper()
			s := twoReleases(t)
			s.records["web3"] = s.records["web3"][:1]
			_, plan := rolledBack(t, s.request(shop, nil, releaseP))
			return plan
		},
		"refused_record_unreadable": func(t *testing.T) *Rollback {
			t.Helper()
			s := twoReleases(t)
			r := s.request(shop, nil, releaseP)
			past := r.Observed["web2"]
			past.History = past.History[:1]
			past.Uncounted = []Uncounted{{File: "projects/shop/default/releases/00000000000000000001-" + releaseP + ".json", Seq: 1, Release: releaseP, Later: true}}
			r.Observed["web2"] = past
			_, plan := rolledBack(t, r)
			return plan
		},
		// Case REL-038-9: the release only ever ran for selected services.
		"refused_limited_to_services": func(t *testing.T) *Rollback {
			t.Helper()
			s := newStory(t)
			s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
			s.deploy(shop, versionTwo, manifestTwo, digestTwo, []string{"web"}, nil)
			s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
			_, plan := rolledBack(t, s.request(shop, nil, releaseQ))
			return plan
		},
		// Case REL-039-2: an image exists neither on a server nor in the
		// registry.
		"refused_image_unavailable": func(t *testing.T) *Rollback {
			t.Helper()
			r := twoReleases(t).request(shop, []string{"web1", "web2"}, releaseP)
			for name, missing := range map[string]bool{"web1": false, "web2": true} {
				past := r.Observed[name]
				past.Images = map[string]Stored{repository + "@" + digestOne: {Missing: missing}}
				if missing {
					past.Images[repository+"@"+digestOne] = Stored{Missing: true, Cause: "the registry answered that it holds no manifest of the digest"}
				}
				r.Observed[name] = past
			}
			_, plan := rolledBack(t, r)
			return plan
		},
		// A recorded definition names a secret that the configuration
		// does not declare (SCT-026).
		"refused_secret_not_declared": func(t *testing.T) *Rollback {
			t.Helper()
			s := twoReleases(t)
			at := len(s.records["web1"]) - 1
			s.records["web1"][at] = withSecret(t, s.records["web1"][at], "worker", "DATABASE_PASSWORD", "db_password")
			_, plan := rolledBack(t, s.request(shop, []string{"web1"}, releaseP))
			return plan
		},
		// Case REL-040-3, as far as a plan shows it: a stateful service
		// is listed and left as it is.
		"with_a_stateful_service": func(t *testing.T) *Rollback {
			t.Helper()
			s := newStory(t)
			s.deploy(shopDatabase, versionOne, manifestOne, digestOne, nil, nil)
			s.deploy(shopDatabase, versionTwo, manifestTwo, digestTwo, nil, nil)
			_, plan := rolledBack(t, s.request(shopDatabase, nil, ""))
			return plan
		},
		// Case REL-040-3 is the one above. Here the container of the
		// stateful service is gone: it is created again from its record
		// (DAT-007).
		"with_a_stateful_service_without_a_container": func(t *testing.T) *Rollback {
			t.Helper()
			s := newStory(t)
			s.deploy(shopDatabase, versionOne, manifestOne, digestOne, nil, nil)
			s.deploy(shopDatabase, versionTwo, manifestTwo, digestTwo, nil, nil)
			return withoutDatabase(t, s.request(shopDatabase, nil, ""))
		},
		"dry_run_with_a_server_that_was_not_observed": func(t *testing.T) *Rollback {
			t.Helper()
			r := twoReleases(t).request(shop, nil, "")
			r.DryRun = true
			r.Observed["web3"] = Past{Unobserved: true, Cause: "the connection to 203.0.113.13 timed out"}
			_, plan := rolledBack(t, r)
			return plan
		},
	}
}

// rollbackSchema returns the schema of the JSON form of the plan of a
// rollback.
func rollbackSchema(t *testing.T) *jsonschema.Validator {
	t.Helper()
	var actions, statuses []string
	for _, action := range Actions() {
		actions = append(actions, string(action))
	}
	for _, status := range Statuses() {
		statuses = append(statuses, string(status))
	}
	schema, err := jsonschema.Generate(reflect.TypeFor[RollbackDocument](), map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[Action]():          jsonschema.Closed(actions...),
		reflect.TypeFor[Status]():          jsonschema.Closed(statuses...),
		reflect.TypeFor[json.RawMessage](): jsonschema.Any("Null: the plan of a rollback holds no rendered definition."),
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

// The text and the JSON form of the plans of rollbacks against recorded
// observations, against the stored expected plans: after a succeeded
// deployment, to a named release, in a mixed environment, with a limit
// to servers and to services, and with each refusal that the records
// decide. Every plan states that data and stateful services are not
// rolled back, and every form of the target names its identifier.
//
// Spec: REL-038, REL-039, REL-040, REL-006, REL-043, SCT-026, HKS-004, CLI-014, CLI-023
func TestRollback_Golden(t *testing.T) {
	validator := rollbackSchema(t)
	for name, build := range rollbackScenarios() {
		t.Run(name, func(t *testing.T) {
			plan := build(t)
			text := plan.Text()
			encoded := indented(t, plan.Document())
			golden(t, "rollback/"+name+".txt", []byte(text))
			golden(t, "rollback/"+name+".json", encoded)
			for _, dash := range []string{"\u2013", "\u2014"} {
				if strings.Contains(text, dash) {
					t.Errorf("text of the plan: got a dash %q, want none", dash)
				}
			}
			for _, problem := range validator.ValidateClosed(encoded) {
				t.Errorf("document against the schema of its type: %s", problem)
			}
			// REL-040: the plan states what is not rolled back. REL-038:
			// the target is stated with its identifier, also in the
			// confirmation and in the command that runs it again.
			impact := plan.Impact()
			for _, part := range []string{"stateful services", "data in volumes", "the values of secrets"} {
				if !strings.Contains(text, part) {
					t.Errorf("text of the plan: got none of %q, want what a rollback does not restore", part)
				}
			}
			target := plan.Target.Release
			if !state.ValidRelease(target) || !strings.Contains(text, "Target: release "+target) || !strings.Contains(text, "starshift rollback "+target) {
				t.Errorf("text of the plan: got the target %q in %q, want its identifier and the command that names it", target, text)
			}
			if !impact.Needed || !strings.Contains(impact.Question, target) || !strings.Contains(strings.Join(impact.Lines, "\n"), "Not rolled back: data in volumes") {
				t.Errorf("impact: got %+v, want a confirmation that is always needed, names the target and states what is not rolled back", impact)
			}
			if plan.Refused() != (len(plan.Refusals) > 0) || plan.Refused() != strings.Contains(text, "The rollback is refused") {
				t.Errorf("refusals: got %d with the text %q, want the text to state a refused rollback exactly when a check failed", len(plan.Refusals), text)
			}
			for _, refusal := range plan.Refusals {
				if refusal.Class != exit.Refused || refusal.Scope.Server == "" || refusal.Cause == "" || refusal.Observed == "" || len(refusal.Next) == 0 {
					t.Errorf("refusal: got %+v, want the class refused, the server and the four items of an error", refusal)
				}
				// Every failed check is listed with its server.
				if !strings.Contains(text, refusal.Message) {
					t.Errorf("text of the plan: got no %q, want every failed check with its server", refusal.Message)
				}
				if _, runs := plan.Plan.Run(refusal.Scope.Server); runs {
					t.Errorf("run of %s: got one, want none for a server on which a check failed", refusal.Scope.Server)
				}
			}
			// The record of the run of a rollback has the kind rollback
			// and the identifier of the restored release.
			for _, server := range plan.Plan.Servers {
				if run, runs := plan.Plan.Run(server.Name); runs && (!run.Rollback || run.Release != target || run.Version != plan.Target.Version) {
					t.Errorf("run of %s: got %+v, want the run of a rollback to %s", server.Name, run, target)
				}
			}
			// No hook point of a rollback is pre-switch (HKS-004).
			for _, hook := range plan.Plan.Hooks {
				if hook.Point == "pre-switch" {
					t.Errorf("hook points: got pre-switch, want none for a rollback")
				}
			}
		})
	}
}

// The target of a rollback: the named release, or the previous release
// of the targeted servers, which must be one release. If the previous
// releases differ, or the current release of a server is not known, the
// rollback is refused: the error lists the previous release of every
// server and asks for an identifier.
//
// Spec: REL-038, REL-006
func TestChoose(t *testing.T) {
	on := func(server, current, previous string) standing {
		return standing{server: server, releases: state.ServerReleases{Current: current, Previous: previous}}
	}
	unknown := standing{
		server:     "web2",
		releases:   state.ServerReleases{CurrentUnknown: true, PreviousUnknown: true},
		unreadable: []string{"projects/shop/default/releases/00000000000000000003-" + releaseR + ".json"},
	}
	tests := []struct {
		name            string
		named, resolved string
		servers         []standing
		want            string
		rule            string
		code            exit.Code
		// listed are parts of the cause of a refusal.
		listed []string
	}{
		{name: "named", named: releaseP, servers: []standing{on("web1", releaseQ, releaseP)}, want: releaseP, rule: targetNamed},
		{name: "named_whatever_the_servers_hold", named: releaseR, servers: []standing{on("web1", releaseQ, releaseP), on("web2", releaseP, "")}, want: releaseR, rule: targetNamed},
		// The current release of a server is not known: a named release
		// is still accepted.
		{name: "named_with_an_unknown_current_release", named: releaseP, servers: []standing{unknown}, want: releaseP, rule: targetNamed},
		{name: "resolved_before_the_lock", resolved: releaseP, servers: []standing{on("web1", releaseR, releaseQ)}, want: releaseP, rule: targetResolved},
		{name: "one_server", servers: []standing{on("web1", releaseQ, releaseP)}, want: releaseP, rule: targetPrevious},
		{name: "every_server_has_the_same_previous_release", servers: []standing{on("web1", releaseQ, releaseP), on("web2", releaseQ, releaseP), on("web3", releaseQ, releaseP)}, want: releaseP, rule: targetPrevious},
		// The current releases differ and the previous ones do not.
		{name: "same_previous_release_under_different_current_ones", servers: []standing{on("web1", releaseQ, releaseP), on("web2", releaseR, releaseP)}, want: releaseP, rule: targetPrevious},
		{
			// Case REL-038-2.
			name: "previous_releases_differ", servers: []standing{on("web1", releaseQ, releaseP), on("web2", releaseP, releaseR)},
			code: exit.RollbackPreviousReleasesDiffer, listed: []string{"web1: " + releaseP + ", current release " + releaseQ, "web2: " + releaseR + ", current release " + releaseP},
		},
		{
			// After a failed deployment: one server reached the release,
			// and the others have no previous release.
			name: "one_server_has_none", servers: []standing{on("web1", releaseQ, releaseP), on("web2", releaseP, ""), on("web3", releaseP, "")},
			code: exit.RollbackPreviousReleasesDiffer, listed: []string{"web1: " + releaseP, "web2: none, current release " + releaseP, "web3: none"},
		},
		{
			name: "no_previous_release", servers: []standing{on("web1", releaseP, ""), on("web2", releaseP, "")},
			code: exit.RollbackNoPreviousRelease, listed: []string{"web1: none, current release " + releaseP, "web2: none"},
		},
		{
			name: "nothing_deployed", servers: []standing{on("web1", "", "")},
			code: exit.RollbackNoPreviousRelease, listed: []string{"web1: none, no current release"},
		},
		{
			// Case REL-006-4: the record is named, and the release below
			// it is not taken as the current one.
			name: "current_release_unknown", servers: []standing{on("web1", releaseQ, releaseP), unknown},
			code: exit.RollbackCurrentReleaseUnknown, listed: []string{"web1: " + releaseP, "web2: unknown", unknown.unreadable[0]},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target, refused := choose(tt.named, tt.resolved, tt.servers)
			if tt.code == "" {
				if refused != nil || target.Release != tt.want || target.Rule != tt.rule || target.Named != (tt.named != "") || target.Reason == "" {
					t.Fatalf("choose: got %+v and %v, want the release %s by the rule %s", target, refused, tt.want, tt.rule)
				}
				return
			}
			if refused == nil || refused.Code != tt.code || refused.Class != exit.Refused || target.Release != "" {
				t.Fatalf("choose: got %+v and %+v, want a refusal with the code %s and no target", target, refused, tt.code)
			}
			for _, part := range tt.listed {
				if !strings.Contains(refused.Cause, part) && !strings.Contains(refused.Message, part) {
					t.Errorf("refusal: got the message %q and the cause %q, want %q in one of them", refused.Message, refused.Cause, part)
				}
			}
			// The error asks for a release identifier.
			asks := false
			for _, next := range refused.Next {
				asks = asks || strings.Contains(next.Command, "starshift rollback <release>")
			}
			if !asks || refused.Observed == "" {
				t.Errorf("refusal: got %+v, want a next action that names a release identifier", refused)
			}
		})
	}
}

// The previous release of a server is derived from its records, in the
// order of their sequence numbers: after a rollback to P from Q it is Q,
// so that a second rollback without an identifier names Q. A record that
// cannot be read and is newer than the newest succeeded record makes it
// unknown.
//
// Spec: REL-038, REL-006, REL-005
func TestPrepareRollback_Target(t *testing.T) {
	t.Run("previous_release_of_every_server", func(t *testing.T) {
		draft, _ := rolledBack(t, twoReleases(t).request(shop, nil, ""))
		if draft.Target.Release != releaseP || draft.Target.Named || draft.Target.Version != versionOne || draft.Target.ManifestHash != manifestOne {
			t.Errorf("target: got %+v, want the previous release %s with its version and manifest hash", draft.Target, releaseP)
		}
	})
	// Case REL-038-5.
	t.Run("second_rollback_without_an_identifier", func(t *testing.T) {
		s := twoReleases(t)
		first := s.rollback(s.request(shop, nil, ""))
		if first.Target.Release != releaseP || !strings.Contains(first.Again(), "starshift rollback "+releaseP) {
			t.Fatalf("first rollback: got the target %s and the command %q, want %s", first.Target.Release, first.Again(), releaseP)
		}
		for name, history := range s.records {
			if newest := history[0]; newest.Kind != state.ReleaseRollback || newest.Release != releaseP || newest.Seq != 3 {
				t.Errorf("newest record of %s: got %s %s with the number %d, want a record of the kind rollback of %s with the number 3", name, newest.Kind, newest.Release, newest.Seq, releaseP)
			}
		}
		_, second := rolledBack(t, s.request(shop, nil, ""))
		if second.Target.Release != releaseQ || second.Target.Rule != targetPrevious {
			t.Errorf("second rollback: got the target %+v, want %s, the release before the rollback", second.Target, releaseQ)
		}
	})
	t.Run("resolved_once", func(t *testing.T) {
		s := twoReleases(t)
		r := s.request(shop, nil, "")
		r.Resolved = releaseP
		// Another deployment completed since the target was resolved.
		s.deploy(shopChanged, versionTri, manifestTri, digestTwo, nil, nil)
		again := s.request(shop, nil, "")
		again.Resolved = releaseP
		_, plan := rolledBack(t, again)
		if plan.Target.Release != releaseP || plan.Target.Rule != targetResolved || plan.Target.Named {
			t.Errorf("target: got %+v, want %s as it was resolved before", plan.Target, releaseP)
		}
	})
	tests := []struct {
		name  string
		build func(t *testing.T) RollbackRequest
		code  exit.Code
		class exit.Class
		parts []string
	}{
		{
			// Case REL-038-2.
			name: "previous_releases_differ",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				return partial(t).request(shop, nil, "")
			},
			code: exit.RollbackPreviousReleasesDiffer, class: exit.Refused, parts: []string{"web1: " + releaseP, "web2: none", "web3: none"},
		},
		{
			name: "no_previous_release",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				s := newStory(t)
				s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
				return s.request(shop, nil, "")
			},
			code: exit.RollbackNoPreviousRelease, class: exit.Refused, parts: []string{"web1: none, current release " + releaseP},
		},
		{
			// Case REL-006-4.
			name: "current_release_unknown",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				r := twoReleases(t).request(shop, nil, "")
				past := r.Observed["web2"]
				file := "projects/shop/default/releases/00000000000000000003-" + releaseR + ".json"
				past.Uncounted = []Uncounted{{File: file, Seq: 3, Release: releaseR}}
				past.Records.CurrentUnknown, past.Records.Unreadable = true, []string{file}
				r.Observed["web2"] = past
				return r
			},
			code: exit.RollbackCurrentReleaseUnknown, class: exit.Refused, parts: []string{"00000000000000000003-" + releaseR + ".json", "web2: unknown"},
		},
		{
			name: "server_not_observed",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				r := twoReleases(t).request(shop, nil, "")
				r.Observed["web3"] = Past{Unobserved: true, Cause: "the connection to 203.0.113.13 timed out"}
				return r
			},
			code: exit.PlanNotObserved, class: exit.Refused, parts: []string{"web3", "timed out"},
		},
		{
			// Case REL-038-7: a name that neither the configuration nor
			// the record knows.
			name: "service_that_nothing_knows",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				return twoReleases(t).request(shop, nil, releaseP, "reports")
			},
			code: exit.UsageUnknownTarget, class: exit.Usage, parts: []string{"reports", releaseP},
		},
		{
			name: "selection_that_the_release_does_not_hold",
			build: func(t *testing.T) RollbackRequest {
				t.Helper()
				return twoReleases(t).request(shopReports, nil, releaseP, "reports")
			},
			code: exit.UsageEmptySelection, class: exit.Usage, parts: []string{"reports"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PrepareRollback(tt.build(t))
			var refused *exit.StructuredError
			if !errors.As(err, &refused) || refused.Code != tt.code || refused.Class != tt.class {
				t.Fatalf("PrepareRollback: got error %v, want one with the code %s and the class %d", err, tt.code, tt.class)
			}
			for _, part := range tt.parts {
				if !strings.Contains(refused.Message+" "+refused.Cause, part) {
					t.Errorf("error: got the message %q and the cause %q, want %q in one of them", refused.Message, refused.Cause, part)
				}
			}
			if refused.Observed == "" || len(refused.Next) == 0 {
				t.Errorf("error: got %+v, want an observed state and a next action", refused)
			}
		})
	}
}

// A rollback restores what the record holds, and never the present
// configuration: the image by digest and the rendered definition of each
// application service. The container that it creates carries the
// identifier and the version of the restored release.
//
// Spec: REL-040, REL-038, REL-007, REL-001
func TestRollback_RestoresTheStoredDefinition(t *testing.T) {
	s := twoReleases(t)
	// The present configuration gives worker another environment.
	s.deploy(shopChanged, versionTri, manifestTri, digestTwo, nil, nil)
	draft, plan := rolledBack(t, s.request(shopChanged, nil, releaseP))
	if len(draft.Runs) != 3 {
		t.Fatalf("runs: got %d, want one for each of the 3 servers", len(draft.Runs))
	}
	for _, run := range draft.Runs {
		source := s.records[run.Server][len(s.records[run.Server])-1]
		if run.Release != releaseP || run.Version != versionOne || run.ManifestHash != manifestOne || !run.Rollback || run.Limited {
			t.Errorf("run of %s: got %+v, want the run of a rollback to %s with the version and the manifest hash of its record", run.Server, run, releaseP)
		}
		for _, member := range run.Members {
			entry := source.Services[member.Name]
			if string(member.Rendered) != string(entry.Definition) || member.Container.Hash != entry.DefinitionHash || member.Container.Image != entry.Image {
				t.Errorf("%s on %s: got the definition %s with the hash %s and the image %s, want those of the record", member.Name, run.Server, member.Rendered, member.Container.Hash, member.Container.Image)
			}
			if member.Container.Release != releaseP || member.Container.Version != versionOne || member.Container.Server != run.Server || member.NotSelected || member.Recreate {
				t.Errorf("%s on %s: got the container %+v, want one of release %s that is selected and not recreated", member.Name, run.Server, member.Container, releaseP)
			}
			if member.Name == "worker" {
				if strings.Contains(string(member.Rendered), "QUEUES") {
					t.Errorf("worker on %s: got the definition %s, want the stored one without the variable of the present configuration", run.Server, member.Rendered)
				}
				// The fallback of a stop-first replacement is the
				// container that runs now.
				if member.Former == nil || member.Former.Release != releaseR || !strings.Contains(member.Former.Image, digestTwo) {
					t.Errorf("worker on %s: got the former definition %+v, want that of the current release", run.Server, member.Former)
				}
			}
		}
		if got, want := run.Order, []string{"web", "worker"}; !slices.Equal(got, want) {
			t.Errorf("order of %s: got %v, want %v", run.Server, got, want)
		}
	}
	step := stepOf(t, plan.Plan, "web1", "worker")
	if step.Action != ActionReplace || !slices.Contains(step.Changes, "environment") || !slices.Contains(step.Changes, "image_digest") {
		t.Errorf("worker on web1: got %+v, want a replacement that names the environment and the image as what differs", step)
	}
	if len(plan.Sources) != 3 || len(plan.Sources[0].Records) != 1 || plan.Sources[0].Records[0].Seq != 1 || !plan.Sources[0].Records[0].All {
		t.Errorf("sources: got %+v, want record 1 with the scope all on every server", plan.Sources)
	}
}

// What the image declares decides the readiness check of a restored
// service, and no record holds it: a command that knows it states it,
// and otherwise the check is that of an image without a health check.
//
// Spec: REL-040
func TestRollback_ReadinessOfARestoredService(t *testing.T) {
	r := twoReleases(t).request(shop, []string{"web1"}, releaseP)
	draft, _ := rolledBack(t, r)
	if got := draft.Runs[0].Members[0].Container.Readiness.Check; got != definition.CheckRunning {
		t.Errorf("readiness check without a statement about the image: got %s, want %s", got, definition.CheckRunning)
	}
	r.Images = map[string]definition.Image{repository + "@" + digestOne: {HealthCheck: true, StartPeriod: true}}
	draft, _ = rolledBack(t, r)
	member := draft.Runs[0].Members[0]
	if member.Container.Readiness.Check != definition.CheckImage || member.Container.Image != repository+"@"+digestOne {
		t.Errorf("readiness check with an image that declares a health check: got %s for %s, want %s", member.Container.Readiness.Check, member.Container.Image, definition.CheckImage)
	}
}

// The source of a rollback: the newest succeeded record of the release
// with the scope all, and with a selection of services the newest
// succeeded record whose scope holds each service.
//
// Spec: REL-038, REL-008, REL-004
func TestRollback_SourceRecord(t *testing.T) {
	// Case REL-038-8: P in full, then Q, then a rollback to P for web
	// only. A later rollback to P restores worker as well, from the
	// record of P with the scope all.
	t.Run("scope_all_below_a_limited_record", func(t *testing.T) {
		s := twoReleases(t)
		limited := s.rollback(s.request(shop, nil, releaseP, "web"))
		for _, server := range limited.Plan.Servers {
			run, runs := limited.Plan.Run(server.Name)
			if !runs || !run.Limited || !run.Rollback {
				t.Fatalf("run of %s: got %+v, want the run of a rollback that is limited to services", server.Name, run)
			}
			if got := stepOf(t, limited.Plan, server.Name, "worker"); got.Action != ActionNotSelected {
				t.Errorf("worker on %s: got the action %s, want %s", server.Name, got.Action, ActionNotSelected)
			}
		}
		newest := s.records["web1"][0]
		if newest.Scope.All || !slices.Equal(newest.Scope.Services, []string{"web"}) || newest.Release != releaseP {
			t.Fatalf("newest record of web1: got the scope %+v of %s, want a record of %s that is limited to web", newest.Scope, newest.Release, releaseP)
		}
		// Its entry for worker describes the container that keeps
		// running: that of Q.
		if entry := newest.Services["worker"]; !strings.Contains(entry.Image, digestTwo) {
			t.Errorf("entry of worker in the limited record: got the image %s, want that of the container that keeps running", entry.Image)
		}
		_, full := rolledBack(t, s.request(shop, nil, releaseP))
		for _, source := range full.Sources {
			if len(source.Records) != 1 || source.Records[0].Seq != 1 || !slices.Equal(source.Records[0].Restores, []string{"web", "worker"}) {
				t.Errorf("source of %s: got %+v, want record 1 with web and worker", source.Server, source.Records)
			}
		}
		if got := stepOf(t, full.Plan, "web1", "worker"); got.Action != ActionReplace || !strings.Contains(got.Image, digestOne) {
			t.Errorf("worker on web1: got %+v, want the replacement by the container of %s", got, releaseP)
		}
		if got := stepOf(t, full.Plan, "web1", "web"); got.Action != ActionUnchanged {
			t.Errorf("web on web1: got the action %s, want %s", got.Action, ActionUnchanged)
		}
	})
	// Cases REL-038-9 and REL-003-6: Q only ever ran for web.
	t.Run("release_that_only_ran_for_selected_services", func(t *testing.T) {
		s := newStory(t)
		s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
		s.deploy(shop, versionTwo, manifestTwo, digestTwo, []string{"web"}, nil)
		s.deploy(shop, versionOne, manifestOne, digestOne, nil, nil)
		_, refused := rolledBack(t, s.request(shop, nil, releaseQ))
		if len(refused.Refusals) != 3 || refused.Refusals[0].Code != exit.RollbackLimitedToServices || !strings.Contains(refused.Refusals[0].Message, "web") {
			t.Fatalf("rollback without --services: got the refusals %+v, want one for each server that names web", refused.Refusals)
		}
		_, selected := rolledBack(t, s.request(shop, nil, releaseQ, "web"))
		if selected.Refused() {
			t.Fatalf("rollback with --services web: got the refusals %+v, want none", selected.Refusals)
		}
		if got := stepOf(t, selected.Plan, "web2", "web"); got.Action != ActionReplace || !strings.Contains(got.Image, digestTwo) {
			t.Errorf("web on web2: got %+v, want the replacement by the container of %s", got, releaseQ)
		}
		_, other := rolledBack(t, s.request(shop, nil, releaseQ, "worker"))
		if len(other.Refusals) != 3 || other.Refusals[0].Code != exit.RollbackLimitedToServices || other.Refusals[0].Scope.Service != "worker" {
			t.Errorf("rollback with --services worker: got the refusals %+v, want one for each server, because the release never ran for worker", other.Refusals)
		}
	})
	// Case REL-038-7: worker was removed from the configuration, and the
	// record of P holds it.
	t.Run("service_that_the_configuration_no_longer_declares", func(t *testing.T) {
		const onlyWeb = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
  web3: {host: 203.0.113.13, user: deploy}
services:
  web:
    servers: [web1, web2, web3]
    command: [bin/web]
`
		_, plan := rolledBack(t, twoReleases(t).request(onlyWeb, nil, releaseP, "worker"))
		if plan.Refused() {
			t.Fatalf("rollback: got the refusals %+v, want none", plan.Refusals)
		}
		step := stepOf(t, plan.Plan, "web1", "worker")
		if step.Action != ActionReplace || !strings.Contains(step.Image, digestOne) || step.Replacement != "stop-first" {
			t.Errorf("worker on web1: got %+v, want the stop-first replacement by the container of the record", step)
		}
	})
}

// What a rollback does with a service follows from its comparison, as in
// a deployment: a current container that runs and matches the record is
// unchanged, and one that matches and does not run is replaced. A server
// on which everything matches is unchanged when its current release is
// the restored one, and gets a record of the kind rollback otherwise.
//
// Spec: REL-038, REL-019, REL-013
func TestRollback_NothingToChange(t *testing.T) {
	s := twoReleases(t)
	s.rollback(s.request(shop, nil, releaseP))
	draft, err := PrepareRollback(s.request(shop, nil, releaseP))
	if err != nil {
		t.Fatalf("PrepareRollback: got error %v, want a draft", err)
	}
	// Case REL-038-4.
	plan, err := draft.Plan(seen(draft.inner))
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	if !plan.Plan.Unchanged() || len(plan.Plan.Batches.List) != 0 {
		t.Errorf("plan: got %+v with the batches %v, want every server unchanged and no batch", plan.Plan.Servers, plan.Plan.Batches.List)
	}
	// Case REL-038-11: the container of web on web2 matches the record
	// and has exited.
	compared := seen(draft.inner)
	compared["web2"]["web"] = Compared{Action: comparedReplace}
	plan, err = draft.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	if got := stepOf(t, plan.Plan, "web2", "web"); got.Action != ActionReplace {
		t.Errorf("web on web2: got the action %s, want %s for a container that matches and does not run", got.Action, ActionReplace)
	}
	if got := serverOf(t, plan.Plan, "web2"); got.Status != StatusRollout || got.RecordOnly {
		t.Errorf("web2: got %+v, want a server that is rolled out", got)
	}
	if got := serverOf(t, plan.Plan, "web1"); got.Status != StatusUnchanged {
		t.Errorf("web1: got the status %s, want %s", got.Status, StatusUnchanged)
	}
}

// The plan that is computed under the lock is checked against the one
// that was shown: another target, another current release of a server,
// a change that was not shown, and another image refuse the rollback.
//
// Spec: REL-038, CLI-014
func TestRollbackConfirmed(t *testing.T) {
	shownOf := func(t *testing.T) (*story, *Rollback) {
		t.Helper()
		s := twoReleases(t)
		_, plan := rolledBack(t, s.request(shop, nil, ""))
		return s, plan
	}
	t.Run("same_plan", func(t *testing.T) {
		s, shown := shownOf(t)
		r := s.request(shop, nil, "")
		r.Resolved = shown.Target.Release
		_, computed := rolledBack(t, r)
		if err := RollbackConfirmed(shown, computed); err != nil {
			t.Errorf("RollbackConfirmed: got %v, want no error for the plan that was shown", err)
		}
	})
	t.Run("fewer_changes", func(t *testing.T) {
		s, shown := shownOf(t)
		r := s.request(shop, nil, "")
		r.Resolved = shown.Target.Release
		draft, err := PrepareRollback(r)
		if err != nil {
			t.Fatalf("PrepareRollback: got error %v, want a draft", err)
		}
		// The container of web on web1 was replaced by hand since.
		compared := seen(draft.inner)
		compared["web1"]["web"] = Compared{Action: comparedUnchanged}
		computed, err := draft.Plan(compared)
		if err != nil {
			t.Fatalf("Plan: got error %v, want a plan", err)
		}
		if err := RollbackConfirmed(shown, computed); err != nil {
			t.Errorf("RollbackConfirmed: got %v, want no error for a plan that holds less than the one that was shown", err)
		}
	})
	tests := []struct {
		name     string
		computed func(t *testing.T, s *story, shown *Rollback) *Rollback
		parts    []string
	}{
		{
			// Case REL-038-6: a deployment by another operator completed
			// before the locks were taken.
			name: "another_deployment_completed",
			computed: func(t *testing.T, s *story, shown *Rollback) *Rollback {
				t.Helper()
				// The deployment brought a further service to web1, which
				// the record of the target does not hold.
				s.deploy(shopReports, versionTri, manifestTri, digestTwo, nil, nil)
				r := s.request(shopReports, nil, "")
				r.Resolved = shown.Target.Release
				_, computed := rolledBack(t, r)
				return computed
			},
			parts: []string{"another current release on web1", "the action remove for reports on web1"},
		},
		{
			name: "another_target",
			computed: func(t *testing.T, s *story, _ *Rollback) *Rollback {
				t.Helper()
				_, computed := rolledBack(t, s.request(shop, nil, releaseQ))
				return computed
			},
			parts: []string{"the target " + releaseQ + " in place of " + releaseP},
		},
		{
			name: "another_image",
			computed: func(t *testing.T, s *story, shown *Rollback) *Rollback {
				t.Helper()
				r := s.request(shop, nil, "")
				r.Resolved = shown.Target.Release
				draft, err := PrepareRollback(r)
				if err != nil {
					t.Fatalf("PrepareRollback: got error %v, want a draft", err)
				}
				computed, err := draft.Plan(seen(draft.inner))
				if err != nil {
					t.Fatalf("Plan: got error %v, want a plan", err)
				}
				at := slices.IndexFunc(computed.Plan.Servers, func(server Server) bool { return server.Name == "web2" })
				computed.Plan.Servers[at].Steps[0].Image = repository + "@sha256:" + strings.Repeat("9", 64)
				return computed
			},
			parts: []string{"another image for web on web2"},
		},
	}
	t.Run("a_record_that_was_not_shown", func(t *testing.T) {
		// The plan that was shown held no change: the servers were at the
		// target then. The plan that is computed holds the rollback of
		// every server.
		_, computed := shownOf(t)
		done := twoReleases(t)
		done.rollback(done.request(shop, nil, releaseP))
		_, unchanged := rolledBack(t, done.request(shop, nil, releaseP))
		err := RollbackConfirmed(unchanged, computed)
		var refused *exit.StructuredError
		if !errors.As(err, &refused) || refused.Code != exit.PlanNotConfirmed || !strings.Contains(refused.Message, "a record of the rollback on web1") {
			t.Fatalf("RollbackConfirmed: got %v, want a refusal that names the record of web1", err)
		}
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, shown := shownOf(t)
			err := RollbackConfirmed(shown, tt.computed(t, s, shown))
			var refused *exit.StructuredError
			if !errors.As(err, &refused) || refused.Code != exit.PlanNotConfirmed || refused.Class != exit.Refused {
				t.Fatalf("RollbackConfirmed: got %v, want a refusal with the code %s", err, exit.PlanNotConfirmed)
			}
			for _, part := range tt.parts {
				if !strings.Contains(refused.Message, part) {
					t.Errorf("refusal: got the message %q, want %q in it", refused.Message, part)
				}
			}
			if !strings.Contains(refused.Observed, "nothing was changed") || len(refused.Next) == 0 || !strings.Contains(refused.Next[0].Command, "starshift rollback ") {
				t.Errorf("refusal: got %+v, want nothing changed and the rollback with its identifier as the next action", refused)
			}
		})
	}
}

// A rollback takes the names of the secrets from the record and nothing
// else: a record supplies no source of a value. A secret that the local
// configuration does not declare refuses the rollback and is named, and
// so does one that the configuration declares and does not give to the
// same service on the same server: a record is data of a server. A
// secret that the configuration gives to the service there is planned,
// and its value is resolved in the preflight phase.
//
// Spec: SCT-026, SCT-015, REL-039
func TestRollback_SecretsOfARecord(t *testing.T) {
	sealed := func(t *testing.T) *story {
		t.Helper()
		s := twoReleases(t)
		at := len(s.records["web1"]) - 1
		s.records["web1"][at] = withSecret(t, s.records["web1"][at], "worker", "DATABASE_PASSWORD", "db_password")
		return s
	}
	const declared = shop + `secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
`
	refusals := []struct {
		name string
		text string
		code exit.Code
	}{
		{name: "not_declared", text: shop, code: exit.RollbackSecretNotDeclared},
		{name: "declared_and_not_given_to_the_service", text: declared, code: exit.SecretNotGiven},
		{
			name: "given_to_another_service",
			text: strings.Replace(declared, "    command: [bin/web]\n", "    command: [bin/web]\n    environment:\n      DATABASE_PASSWORD: {secret: db_password}\n", 1),
			code: exit.SecretNotGiven,
		},
		{
			name: "given_to_the_service_on_another_server",
			text: strings.Replace(declared, "    replacement: stop-first\n", "    replacement: stop-first\n    server_environment:\n      web2:\n        DATABASE_PASSWORD: {secret: db_password}\n", 1),
			code: exit.SecretNotGiven,
		},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			_, plan := rolledBack(t, sealed(t).request(tt.text, []string{"web1"}, releaseP))
			if len(plan.Refusals) != 1 {
				t.Fatalf("refusals: got %+v, want one", plan.Refusals)
			}
			refusal := plan.Refusals[0]
			if refusal.Code != tt.code || refusal.Class != exit.Refused || !strings.Contains(refusal.Message, "db_password") || refusal.Scope.Service != "worker" || refusal.Scope.Server != "web1" {
				t.Errorf("refusal: got %+v, want the code %s with the secret, the service and the server", refusal, tt.code)
			}
			if refusal.Observed != "nothing was changed on any server" || strings.Contains(refusal.Message+refusal.Cause, "SHOP_DB_PASSWORD") {
				t.Errorf("refusal: got %+v, want it to state that nothing was changed and to name no source of a value", refusal)
			}
			if got := serverOf(t, plan.Plan, "web1"); got.Status != StatusRefused {
				t.Errorf("web1: got the status %s, want %s", got.Status, StatusRefused)
			}
			if got := resultOf(t, plan, checkSecrets, "web1"); got.Result != CheckFailed {
				t.Errorf("check of the secrets on web1: got %+v, want %s", got, CheckFailed)
			}
		})
	}
	for _, key := range []string{"environment", "server_environment"} {
		t.Run("given_in_"+key, func(t *testing.T) {
			given := "    replacement: stop-first\n    environment:\n      DATABASE_PASSWORD: {secret: db_password}\n"
			if key == "server_environment" {
				given = "    replacement: stop-first\n    server_environment:\n      web1:\n        DATABASE_PASSWORD: {secret: db_password}\n"
			}
			draft, plan := rolledBack(t, sealed(t).request(strings.Replace(declared, "    replacement: stop-first\n", given, 1), []string{"web1"}, releaseP))
			if plan.Refused() {
				t.Fatalf("refusals: got %+v, want none for a secret that the configuration gives to the service on the server", plan.Refusals)
			}
			if got := stepOf(t, plan.Plan, "web1", "worker"); got.Action != ActionReplace {
				t.Errorf("worker on web1: got the action %s, want %s", got.Action, ActionReplace)
			}
			// The run holds the member with the name of the secret, and the
			// check waits for the resolution in the preflight phase.
			var names []string
			for _, run := range draft.Runs {
				for _, member := range run.Members {
					names = append(names, member.Container.Definition.Secrets()...)
				}
			}
			if !slices.Equal(names, []string{"db_password"}) {
				t.Errorf("secrets of the members of the run: got %v, want db_password", names)
			}
			if got := resultOf(t, plan, checkSecrets, "web1"); got.Result != CheckPending || !strings.Contains(got.Detail, "db_password") {
				t.Errorf("check of the secrets on web1: got %+v, want %s with the name of the secret", got, CheckPending)
			}
			// The plan names the secret and holds neither its source nor a
			// value.
			text := plan.Text()
			encoded := string(indented(t, plan.Document()))
			if !strings.Contains(text, "db_password") || strings.Contains(text+encoded, "SHOP_DB_PASSWORD") {
				t.Errorf("plan: got %q, want the name of the secret and nothing of its source", text)
			}
		})
	}
}

// A plan states what the command found on each server: that the server
// passed the server checks, and for the images whether the server holds
// each. An image that a server does not hold and that nothing has pulled
// yet leaves the check pending: the command pulls it in the preflight
// phase, before any service is touched.
//
// Spec: REL-039
func TestRollback_ChecksThatTheCommandMakes(t *testing.T) {
	r := twoReleases(t).request(shop, []string{"web1", "web2"}, releaseP)
	image := repository + "@" + digestOne
	held := r.Observed["web1"]
	held.Checked, held.Images = true, map[string]Stored{image: {}}
	r.Observed["web1"] = held
	absent := r.Observed["web2"]
	absent.Images = map[string]Stored{image: {Absent: true}}
	r.Observed["web2"] = absent
	_, plan := rolledBack(t, r)
	if plan.Refused() {
		t.Fatalf("refusals: got %+v, want none", plan.Refusals)
	}
	tests := []struct {
		check  string
		server string
		result string
		detail string
	}{
		{check: checkImages, server: "web1", result: CheckPassed, detail: "holds every image"},
		{check: checkImages, server: "web2", result: CheckPending, detail: image},
		{check: checkServer, server: "web1", result: CheckPassed, detail: "passed their checks"},
		{check: checkServer, server: "web2", result: CheckNotMade, detail: "did not make"},
	}
	for _, tt := range tests {
		if got := resultOf(t, plan, tt.check, tt.server); got.Result != tt.result || !strings.Contains(got.Detail, tt.detail) {
			t.Errorf("check %s on %s: got %+v, want %s with %q", tt.check, tt.server, got, tt.result, tt.detail)
		}
	}
	if text := plan.Text(); !strings.Contains(text, "web2: pending: the server does not hold "+image) {
		t.Errorf("text of the plan: got %q, want the pending check of the images on web2", text)
	}
}

// resultOf returns the result of a check of a plan on a server.
func resultOf(t *testing.T, plan *Rollback, name, server string) CheckResult {
	t.Helper()
	for _, check := range plan.Checks {
		if check.Name != name {
			continue
		}
		for _, result := range check.Results {
			if result.Server == server {
				return result
			}
		}
	}
	t.Fatalf("checks of the plan: got no result of %s on %s", name, server)
	return CheckResult{}
}

// A request of a rollback that is not valid is an error of the calling
// code.
func TestPrepareRollback_RequestThatIsNotValid(t *testing.T) {
	tests := []struct {
		name   string
		change func(r *RollbackRequest)
		field  string
	}{
		{name: "no_configuration", change: func(r *RollbackRequest) { r.Effective = nil }, field: "configuration"},
		{name: "no_server", change: func(r *RollbackRequest) { r.Servers = nil }, field: "servers"},
		{name: "release_without_its_form", change: func(r *RollbackRequest) { r.Release = "latest" }, field: "release"},
		{name: "resolved_target_that_is_not_the_named_release", change: func(r *RollbackRequest) { r.Release, r.Resolved = releaseP, releaseQ }, field: "resolved"},
		{name: "observation_missing", change: func(r *RollbackRequest) { delete(r.Observed, "web2") }, field: "observed"},
		{name: "service_named_twice", change: func(r *RollbackRequest) { r.Services = []string{"web", "web"} }, field: "services"},
		{name: "service_without_a_valid_name", change: func(r *RollbackRequest) { r.Services = []string{"We b"} }, field: "services"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := twoReleases(t).request(shop, nil, "")
			tt.change(&r)
			_, err := PrepareRollback(r)
			var invalid *InputError
			if !errors.As(err, &invalid) || invalid.Field != tt.field {
				t.Errorf("PrepareRollback: got error %v, want an *InputError for %s", err, tt.field)
			}
		})
	}
}

// A rollback that would create the container of a stateful service, which
// the plan that was shown did not state, is refused.
//
// Spec: REL-038, DAT-007
func TestRollbackConfirmed_StatefulService(t *testing.T) {
	s := newStory(t)
	s.deploy(shopDatabase, versionOne, manifestOne, digestOne, nil, nil)
	s.deploy(shopDatabase, versionTwo, manifestTwo, digestTwo, nil, nil)
	_, shown := rolledBack(t, s.request(shopDatabase, nil, ""))
	r := s.request(shopDatabase, nil, "")
	r.Resolved = shown.Target.Release
	computed := withoutDatabase(t, r)
	err := RollbackConfirmed(shown, computed)
	var refused *exit.StructuredError
	if !errors.As(err, &refused) || refused.Code != exit.PlanNotConfirmed || !strings.Contains(refused.Message, "the stateful service db on web1: create again from its record") {
		t.Errorf("RollbackConfirmed: got %v, want a refusal that names the creation of db", err)
	}
	if err := RollbackConfirmed(computed, computed); err != nil {
		t.Errorf("RollbackConfirmed: got %v, want no error for the plan that was shown", err)
	}
}

// withoutDatabase returns the plan of a rollback on servers on which the
// stateful service db has its record and no container.
func withoutDatabase(t *testing.T, r RollbackRequest) *Rollback {
	t.Helper()
	draft, err := PrepareRollback(r)
	if err != nil {
		t.Fatalf("PrepareRollback: got error %v, want a draft", err)
	}
	compared := seen(draft.inner)
	compared["web1"]["db"] = Compared{Action: statefulFromRecord, Stateful: &Found{
		State: "no_container", Image: databaseImage, Volumes: []Volume{{Name: "shop-default-pgdata", Exists: true}},
	}}
	plan, err := draft.Plan(compared)
	if err != nil {
		t.Fatalf("Plan: got error %v, want a plan", err)
	}
	return plan
}
