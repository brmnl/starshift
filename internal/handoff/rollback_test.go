package handoff

import (
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// The second release of the tests of a rollback.
const (
	laterRelease = "20261230-091500-7c4d2e9a"
	laterImage   = "registry.example.com/shop@sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

// The planner takes of every release record of a server what a rollback
// needs: the records that can be read, and of the files that are not
// counted those whose names state a sequence number and a release.
//
// Spec: REL-038, REL-006
func TestPast(t *testing.T) {
	current := state.Release{Release: laterRelease, Seq: 3, Status: state.StatusSucceeded}
	older := state.Release{Release: release, Seq: 1, Status: state.StatusSucceeded}
	history := deploy.History{
		Records: []state.Release{current, older},
		Uncounted: []deploy.Uncounted{
			{File: "projects/shop/default/releases/2-" + laterRelease + ".json", Seq: 2, Release: laterRelease, Reason: deploy.UncountedFormat, Format: 2},
			{File: "projects/shop/default/releases/4-" + release + ".json", Seq: 4, Release: release, Reason: deploy.UncountedUnparsable},
			{File: "projects/shop/default/releases/notes.txt", Reason: deploy.UncountedName},
		},
	}
	records := deploy.Records{Highest: 4, Current: &current, CurrentUnknown: true, Unreadable: []string{history.Uncounted[1].File}}
	past := Past(history, records)
	if len(past.History) != 2 || past.History[1].Release != release || past.Unobserved {
		t.Errorf("history: got %+v, want both records of an observed server", past.History)
	}
	if past.Records.Highest != 4 || past.Records.Current == nil || past.Records.Current.Release != laterRelease || !past.Records.CurrentUnknown {
		t.Errorf("records: got %+v, want what the records state for a run", past.Records)
	}
	want := []planner.Uncounted{
		{File: history.Uncounted[0].File, Seq: 2, Release: laterRelease, Later: true},
		{File: history.Uncounted[1].File, Seq: 4, Release: release},
	}
	if len(past.Uncounted) != 2 || past.Uncounted[0] != want[0] || past.Uncounted[1] != want[1] {
		t.Errorf("files that are not counted: got %+v, want %+v", past.Uncounted, want)
	}
}

// The run of a server takes the run of a rollback as it takes that of a
// deployment: the stored definition of every restored service, under the
// identifier of the restored release, and with the mark that gives its
// record the kind rollback.
//
// Spec: REL-038, REL-040, REL-004
func TestPlan_OfARollback(t *testing.T) {
	// The first release, then a second one with another image, on web1.
	first, err := planner.Prepare(request(t, nil, nothing("web1", "web2")))
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	stored, err := Plan(first.Runs[0], nil)
	if err != nil {
		t.Fatalf("Plan: got error %v, want the plan of the run", err)
	}
	source := recordOf(stored, 1)
	upgrade := request(t, nil, map[string]planner.Observation{
		"web1": Observation(deploy.Records{Highest: 1, Newest: &source, Current: &source}),
		"web2": Observation(deploy.Records{Missing: true}),
	})
	upgrade.Release.Version, upgrade.Release.ManifestHash = "9d0e3b7", strings.Replace(manifest, "3f9a1c2b", "7c4d2e9a", 1)
	upgrade.Now = time.Date(2026, time.December, 30, 9, 15, 0, 0, time.UTC)
	for name := range upgrade.Release.Images {
		upgrade.Release.Images[name] = definition.Image{Reference: laterImage}
	}
	second, err := planner.Prepare(upgrade)
	if err != nil {
		t.Fatalf("Prepare: got error %v, want a draft", err)
	}
	replaced, err := Plan(second.Runs[0], nil)
	if err != nil || replaced.Release.ID != laterRelease {
		t.Fatalf("Plan: got the release %q and error %v, want the plan of the run of %s", replaced.Release.ID, err, laterRelease)
	}
	later := recordOf(replaced, 2)

	r := request(t, nil, nil)
	servers, err := r.Inventory.SelectServers([]string{"web1"})
	if err != nil {
		t.Fatalf("SelectServers: got error %v, want web1", err)
	}
	history := deploy.History{Records: []state.Release{later, source}}
	records := deploy.Records{Highest: 2, Newest: &later, Current: &later}
	draft, err := planner.PrepareRollback(planner.RollbackRequest{
		Effective:        r.Effective,
		Inventory:        r.Inventory,
		Servers:          servers,
		LimitedToServers: true,
		Operator:         "ana@laptop",
		ToolVersion:      "1.0.0",
		Observed:         map[string]planner.Past{"web1": Past(history, records)},
	})
	if err != nil {
		t.Fatalf("PrepareRollback: got error %v, want a draft", err)
	}
	if draft.Target.Release != release || len(draft.Runs) != 1 {
		t.Fatalf("draft: got the target %q and %d runs, want the previous release %q and the run of web1", draft.Target.Release, len(draft.Runs), release)
	}
	plan, err := Plan(draft.Runs[0], nil)
	if err != nil {
		t.Fatalf("Plan: got error %v, want the plan of the run of the rollback", err)
	}
	if want := (deploy.Release{ID: release, ManifestHash: manifest, Version: version, Rollback: true, Operator: "ana@laptop", ToolVersion: "1.0.0"}); plan.Release != want {
		t.Errorf("release: got %+v, want %+v", plan.Release, want)
	}
	if len(plan.Members) != 3 || plan.Limited {
		t.Fatalf("members: got %d and limited %t, want the 3 services of the record and no limit", len(plan.Members), plan.Limited)
	}
	for _, member := range plan.Members {
		entry := source.Services[member.Service.Name]
		d := member.Service.Definition
		if d.Release != release || d.Image != image || d.Hash != entry.DefinitionHash || string(member.Rendered) != string(entry.Definition) || member.NotSelected {
			t.Errorf("member %s: got the definition %+v, want the stored one of the release %s", member.Service.Name, d, release)
		}
		// The fallback of a stop-first replacement is the container
		// that runs now.
		if member.Service.Mode == deploy.StopFirst && (member.Service.Former == nil || member.Service.Former.Release != laterRelease || member.Service.Former.Image != laterImage) {
			t.Errorf("member %s: got the former definition %+v, want that of the current release", member.Service.Name, member.Service.Former)
		}
	}
	wanted, err := Services(draft.Runs[0])
	if err != nil || len(wanted) != 3 || wanted[0].Name != "web" {
		t.Errorf("Services: got %+v and error %v, want the wanted state of each member in the order of the run", wanted, err)
	}
}
