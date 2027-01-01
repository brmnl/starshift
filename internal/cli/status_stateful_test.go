package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// stateful adds the stateful service db with its record to a sight. The
// record names the container, where one is given.
func (b *sightBuilder) stateful(record state.Stateful, containers ...heldContainer) {
	record.Format, record.Service = state.Format, "db"
	record.Current = state.Definition{Image: statusImage}
	held := deploy.Surveyed{Name: "db", Stateful: true, File: "projects/myapp/default/stateful/db.json", Definition: &record}
	for _, c := range containers {
		c.service = "db"
		added := b.container(c)
		if c.role == deploy.RoleCurrent {
			record.Container = &state.Container{ID: added.ID, Name: added.Name}
		}
		held.Containers = append(held.Containers, added)
	}
	b.s.survey.Services = append(b.s.survey.Services, held)
}

// A stateful service has no release: its image is the digest of its
// authorised definition. An update that did not complete is reported with
// the command that continues it and, only where the record holds a
// previous definition, with the command that returns to it. Whether the
// configuration differs from the authorised definition is not
// established by this version, which reports the value as unknown.
//
// Spec: OPR-003, OPR-004, OPR-005
func TestStatus_StatefulService(t *testing.T) {
	t.Parallel()
	previous := &state.Definition{Image: statusImage}
	tests := []struct {
		name     string
		record   state.Stateful
		current  bool
		held     bool
		state    serviceState
		problems string
		next     []string
		without  string
	}{
		{name: "running", record: state.Stateful{Wanted: state.WantedRunning}, current: true, state: serviceRunning},
		// Case OPR-004-5.
		{
			name: "update_interrupted", record: state.Stateful{Wanted: state.WantedRunning, Updating: true, Replacing: true, Previous: previous},
			state: serviceInterrupted, problems: "update interrupted@web1/db", next: []string{"starshift service update db", "starshift service update db --previous"},
		},
		// Cases OPR-003-10 and OPR-004-9.
		{
			name: "update_interrupted_without_a_previous_definition", record: state.Stateful{Wanted: state.WantedRunning, Updating: true, Replacing: true},
			state: serviceInterrupted, problems: "update interrupted@web1/db", next: []string{"starshift service update db"}, without: "--previous",
		},
		// A first creation that failed is no update.
		{name: "first_creation_that_failed", record: state.Stateful{Wanted: state.WantedRunning, Replacing: true}, state: serviceReplaced, problems: "being replaced@web1/db"},
		// The operation that holds the lock is updating the service.
		{name: "update_in_progress", record: state.Stateful{Wanted: state.WantedRunning, Updating: true, Replacing: true}, held: true, state: serviceReplaced},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			b := newSight("web1").records(statusP + ":succeeded")
			if test.current {
				b.stateful(test.record, heldContainer{role: deploy.RoleCurrent, state: engine.StateRunning, health: engine.HealthHealthy})
			} else {
				b.stateful(test.record)
			}
			b.s.project.Held = test.held
			view, servers, problems := viewed(b.s)
			db := serviceOf(t, servers[0], "db")
			if db.State != test.state || db.Kind != kindStateful || db.Release != nil || db.Image == nil || *db.Image != statusDigest {
				t.Errorf("service db: got %+v, want the state %q, no release and the digest of its authorised definition", db, test.state)
			}
			if db.Change == nil || *db.Change != output.Unknown || len(view.unobserved) != 1 || view.unobserved[0].Code != exit.StatusUnobserved {
				t.Errorf("change of db: got %v with %d unobserved values, want unknown and the value reported", db.Change, len(view.unobserved))
			}
			if got := kindsOf(problems); got != test.problems {
				t.Errorf("problems: got %q, want %q", got, test.problems)
			}
			for _, word := range test.next {
				if len(problems) == 0 || !strings.Contains(problems[0].Next, word) {
					t.Errorf("next action: got %+v, want %q in it", problems, word)
				}
			}
			if test.without != "" && len(problems) > 0 && strings.Contains(problems[0].Next, test.without) {
				t.Errorf("next action: got %q, want no %q in it", problems[0].Next, test.without)
			}
			row := view.serviceRow("web1", db)
			if row[4] != "sha256:5d0c41a79e2b" {
				t.Errorf("row of db: got %q, want the digest of its image, shortened, in the place of a release", row)
			}
		})
	}
	t.Run("not_deployed", func(t *testing.T) {
		t.Parallel()
		// Case OPR-003-12.
		view, servers, problems := viewed(newSight("web1").s)
		db := serviceOf(t, servers[0], "db")
		if db.State != serviceNotDeployed || db.Change == nil || *db.Change != "none" || len(view.unobserved) != 0 || len(problems) != 0 {
			t.Errorf("service db that was never deployed: got %+v, want it not deployed with no change, and nothing else reported", db)
		}
	})
}
