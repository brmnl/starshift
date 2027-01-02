package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// The tests of this file derive the status from observations that they
// state themselves, and run the command with the stand-in for the client,
// whose servers hold no Docker Engine. The command against servers with
// an engine is the subject of TestIntegrationStatusLogsAndRemove.

// The image of the containers of the tests, and the time of the
// observations.
const (
	statusImage  = "registry.example.com/myapp/web@sha256:5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c"
	statusDigest = "sha256:5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c41a79e2b5d0c"
)

// statusTime returns the time of the observations of the tests.
func statusTime() time.Time { return time.Date(2026, time.December, 29, 10, 15, 2, 0, time.UTC) }

// letters names the containers of a sight, each by one letter.
const letters = "abcdefghijklmnopqrstuvwxyz"

// statusInventory returns the services of the tests: web and worker on
// web1 and web2, and the stateful service db on web1.
func statusInventory() *inventory.Inventory {
	return &inventory.Inventory{Services: []inventory.Service{
		{Name: "web", Enabled: true, Servers: []string{"web1", "web2"}},
		{Name: "worker", Enabled: true, Servers: []string{"web1", "web2"}},
		{Name: "db", Enabled: true, Stateful: true, Servers: []string{"web1"}},
	}}
}

// held is a container of a sight: its summary with its role, and what an
// inspection of it states.
type heldContainer struct {
	service string
	release string
	role    deploy.Role
	state   engine.State
	health  engine.Health
	// operation is the operation that created the container.
	operation string
}

// sight builds what status observed of a reachable server whose sources
// were all read: the release records, the records of the services and
// the containers.
type sightBuilder struct {
	s    *serverSight
	next int
}

// newSight returns a reachable server with a free lock, no record and no
// container.
func newSight(name string) *sightBuilder {
	return &sightBuilder{s: &serverSight{
		watched:   &watched{contact: &contact{server: inventory.Server{Name: name}, started: true}},
		at:        statusTime(),
		reachable: true,
		info:      engine.Info{Version: "29.8.2"},
		inspected: map[string]engine.Container{},
		ingressOK: true,
	}}
}

// unreachableSight returns a server that could not be connected to.
func unreachableSight(name string) *serverSight {
	return &serverSight{
		watched: &watched{contact: &contact{server: inventory.Server{Name: name}, started: true}},
		at:      statusTime(), reason: "the connection to " + name + " timed out after 15s", inspected: map[string]engine.Container{},
	}
}

// records sets the release records of the server, the newest first, each
// as "release:status", and derives its releases.
func (b *sightBuilder) records(records ...string) *sightBuilder {
	seq := uint64(len(records))
	for i, text := range records {
		release, status, _ := strings.Cut(text, ":")
		b.s.history.Records = append(b.s.history.Records, state.Release{
			Seq: seq, Release: release, Status: status, Kind: state.ReleaseDeploy, Version: "v-" + release[len(release)-8:],
			Operation: holdingOperation, Created: statusTime().Add(-time.Duration(i) * time.Hour),
			Services: map[string]state.ReleaseService{"web": {}, "worker": {}},
		})
		seq--
	}
	b.s.derived = state.DeriveServer(b.s.history.Records, b.s.history.UncountedSeqs())
	return b
}

// service adds an application service with its record and its containers.
// The record names the container with the role current.
func (b *sightBuilder) service(name, wanted, release string, replacing bool, containers ...heldContainer) *sightBuilder {
	record := &state.Service{Format: state.Format, Service: name, Wanted: wanted, Release: release, Replacing: replacing, Operation: holdingOperation, Time: statusTime().Add(-time.Hour)}
	held := deploy.Surveyed{Name: name, File: "projects/myapp/default/services/" + name + ".json", Record: record}
	for _, c := range containers {
		c.service = name
		added := b.container(c)
		if c.role == deploy.RoleCurrent {
			record.Container = &state.Container{ID: added.ID, Name: added.Name}
		}
		held.Containers = append(held.Containers, added)
	}
	b.s.survey.Services = append(b.s.survey.Services, held)
	return b
}

// unrecorded adds containers that carry the label of a service without a
// record.
func (b *sightBuilder) unrecorded(name string, containers ...heldContainer) *sightBuilder {
	held := deploy.Surveyed{Name: name}
	for _, c := range containers {
		c.service = name
		held.Containers = append(held.Containers, b.container(c))
	}
	b.s.survey.Services = append(b.s.survey.Services, held)
	return b
}

// container returns a container of the server and notes its inspection.
func (b *sightBuilder) container(c heldContainer) deploy.Held {
	b.next++
	id := strings.Repeat(letters[b.next:b.next+1], 64)
	summary := engine.ContainerSummary{
		ID: id, Name: "myapp-default-" + c.service + "-" + letters[b.next:b.next+1], Image: statusImage, State: c.state,
		Created: statusTime().Add(-2 * time.Hour),
		Labels: map[string]string{
			deploy.LabelProject: "myapp", deploy.LabelEnvironment: "default", deploy.LabelService: c.service,
			deploy.LabelRelease: c.release, deploy.LabelOperation: c.operation,
		},
	}
	inspected := engine.Container{ID: id, Name: summary.Name, State: c.state, Health: c.health, StartedAt: statusTime().Add(-time.Hour), Created: summary.Created}
	if c.state != engine.StateRunning {
		inspected.ExitCode = 137
	}
	if inspected.Health == "" {
		inspected.Health = engine.HealthNone
	}
	b.s.inspected[id] = inspected
	return deploy.Held{ContainerSummary: summary, Role: c.role}
}

// The releases of the tests, and containers in their usual states.
const (
	statusP = "20261228-093012-8b1f4e7a"
	statusQ = "20261229-093012-0c4e5f6a"
)

func runningOf(release string) heldContainer {
	return heldContainer{release: release, role: deploy.RoleCurrent, state: engine.StateRunning, health: engine.HealthHealthy}
}

// viewed returns the document members that status derives from the
// sights, for a selection of every service.
func viewed(sights ...*serverSight) (view *statusView, servers []statusServer, problems []statusProblem) {
	view = &statusView{project: "myapp", environment: "default", inventory: statusInventory(), shown: shownServices{all: true}}
	for _, s := range sights {
		servers = append(servers, view.server(s))
	}
	return view, servers, view.problems(servers)
}

// serviceOf returns the entry of a service of a server entry.
func serviceOf(t *testing.T, server statusServer, name string) statusService {
	t.Helper()
	for _, service := range server.Services {
		if service.Name == name {
			return service
		}
	}
	t.Fatalf("service %s of %s: got none, want its entry", name, server.Name)
	return statusService{}
}

// kindsOf returns the problems as "kind@server/service", in their order.
func kindsOf(problems []statusProblem) string {
	var all []string
	for _, problem := range problems {
		subject := problem.Server
		if problem.Service != nil {
			subject += "/" + *problem.Service
		}
		all = append(all, string(problem.Kind)+"@"+subject)
	}
	return strings.Join(all, " ")
}

// The state of a service follows from its record and its containers, its
// health is a value of its own, and each difference between the records
// and what runs is a problem with its next action or is none, as the
// specification states it.
//
// Spec: OPR-001, OPR-002, OPR-003, OPR-004, OPR-010, OPR-012, OPR-013
func TestStatus_Services(t *testing.T) {
	t.Parallel()
	leftover := heldContainer{release: statusQ, role: deploy.RoleLeftover, state: engine.StateRunning, operation: otherOperation}
	tests := []struct {
		name  string
		sight func() *serverSight
		// The entry of web, and the problems of the server.
		state    serviceState
		health   healthState
		release  string
		drift    string
		problems string
		// next holds words that the next action of the first problem
		// names.
		next []string
	}{
		{
			// Cases OPR-001-1 and OPR-008-2.
			name: "running_and_ready",
			sight: func() *serverSight {
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP)).s
			},
			state: serviceRunning, health: healthReady, release: statusP,
		},
		{
			// Case OPR-003-1.
			name: "running_and_unhealthy",
			sight: func() *serverSight {
				unhealthy := runningOf(statusP)
				unhealthy.health = engine.HealthUnhealthy
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, unhealthy).s
			},
			state: serviceRunning, health: healthUnhealthy, release: statusP, problems: "unhealthy@web1/web", next: []string{"starshift logs"},
		},
		{
			// Case OPR-003-2.
			name: "running_without_a_health_check",
			sight: func() *serverSight {
				plain := runningOf(statusP)
				plain.health = engine.HealthNone
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, plain).s
			},
			state: serviceRunning, health: healthRunning, release: statusP,
		},
		{
			// Case OPR-003-4.
			name:  "not_deployed",
			sight: func() *serverSight { return newSight("web1").records(statusP + ":succeeded").s },
			state: serviceNotDeployed, health: healthNone,
		},
		{
			// Case OPR-003-5: the current release left web in the
			// container of an earlier release.
			name: "container_of_an_earlier_release",
			sight: func() *serverSight {
				return newSight("web1").records(statusQ+":succeeded", statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP)).s
			},
			state: serviceRunning, health: healthReady, release: statusP,
		},
		{
			// Case OPR-003-7.
			name: "record_missing",
			sight: func() *serverSight {
				return newSight("web1").unrecorded("web", heldContainer{release: statusP, role: deploy.RoleUnaccounted, state: engine.StateRunning}).s
			},
			state: serviceRecordMissing, health: healthNone, problems: "record missing@web1/web", next: []string{"starshift deploy"},
		},
		{
			// Case OPR-003-8.
			name: "stopped_on_purpose",
			sight: func() *serverSight {
				kept := heldContainer{release: statusP, role: deploy.RoleCurrent, state: engine.StateExited}
				return newSight("web1").records(statusP+":succeeded").service("web", "stopped", statusP, false, kept).s
			},
			state: serviceStopped, health: healthExited, release: statusP,
		},
		{
			name: "running_while_stopped",
			sight: func() *serverSight {
				return newSight("web1").records(statusP+":succeeded").service("web", "stopped", statusP, false, runningOf(statusP)).s
			},
			state: serviceStopped, health: healthReady, release: statusP, problems: "running while stopped@web1/web", next: []string{"starshift service stop web"},
		},
		{
			// Cases OPR-004-1, OPR-012-1 and OPR-013-1.
			name: "down",
			sight: func() *serverSight {
				exited := heldContainer{release: statusP, role: deploy.RoleCurrent, state: engine.StateExited}
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, exited).s
			},
			state: serviceDown, health: healthExited, release: statusP, drift: "container_not_running:running:exited",
			problems: "down@web1/web drift@web1/web", next: []string{"starshift logs", "starshift service start web"},
		},
		{
			// Case OPR-010-1.
			name: "no_container",
			sight: func() *serverSight {
				b := newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false)
				b.s.survey.Services[0].Record.Container = &state.Container{ID: strings.Repeat("9", 64), Name: "myapp-default-web-gone"}
				return b.s
			},
			state: serviceNoContainer, health: healthNone, release: statusP, drift: "container_missing:the container that the record of the service names:no such container",
			problems: "no container@web1/web drift@web1/web", next: []string{"starshift service start web"},
		},
		{
			// Cases OPR-004-3 and OPR-010-4.
			name: "leftover_of_a_run_that_died",
			sight: func() *serverSight {
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP), leftover).s
			},
			state: serviceRunning, health: healthReady, release: statusP, problems: "leftover@web1/web", next: []string{"starshift recover"},
		},
		{
			// Case OPR-004-4.
			name: "being_replaced_without_a_holder",
			sight: func() *serverSight {
				return newSight("web1").records(statusP+":succeeded").service("web", "running", statusQ, true).s
			},
			state: serviceReplaced, health: healthNone, release: statusQ, problems: "being replaced@web1/web", next: []string{"starshift rollback", "starshift recover"},
		},
		{
			// Cases OPR-004-8, OPR-010-3 and OPR-002-2: the operation that
			// holds the lock is replacing the service.
			name: "being_replaced_by_the_holder",
			sight: func() *serverSight {
				successor := heldContainer{release: statusQ, role: deploy.RoleSuccessor, state: engine.StateRunning, operation: holdingOperation}
				b := newSight("web1").records(statusQ+":pending", statusP+":succeeded").service("web", "running", statusQ, true, successor)
				b.s.project = lock.Status{Held: true, Holder: &lock.Holder{Operation: holdingOperation, Kind: "deploy", Operator: "ana@laptop", Started: statusTime()}}
				b.s.open = []openEntry{{name: "migrate", release: statusQ, where: "web1"}}
				return b.s
			},
			state: serviceReplaced, health: healthNone, release: statusQ,
		},
		{
			// A removal that did not end: the record states it, and the
			// former container is a leftover.
			name: "removal_that_did_not_end",
			sight: func() *serverSight {
				return newSight("web1").records(statusP+":succeeded").service("web", "removed", statusP, false, heldContainer{release: statusP, role: deploy.RoleLeftover, state: engine.StateRunning}).s
			},
			state: serviceNotDeployed, health: healthNone, release: statusP, problems: "leftover@web1/web",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			view, servers, problems := viewed(test.sight())
			web := serviceOf(t, servers[0], "web")
			release := ""
			if web.Release != nil {
				release = *web.Release
			}
			if web.State != test.state || web.Health != test.health || release != test.release || web.Kind != kindApplication || !web.Declared {
				t.Errorf("service web: got the state %q, the health %q and the release %q, want %q, %q and %q", web.State, web.Health, release, test.state, test.health, test.release)
			}
			var drift []string
			for _, entry := range web.Drift.Entries {
				drift = append(drift, string(entry.Kind)+":"+entry.Expected+":"+entry.Observed)
				if entry.Next == "" || entry.Object == "" {
					t.Errorf("drift entry %+v: got no object or no next action, want both", entry)
				}
			}
			if got := strings.Join(drift, " "); got != test.drift || (web.Drift.State == statePresent) != (test.drift != "") {
				t.Errorf("drift of web: got %q with the state %q, want %q", got, web.Drift.State, test.drift)
			}
			// The other services of the server are not deployed, which is
			// no problem.
			if got := kindsOf(problems); got != test.problems {
				t.Errorf("problems: got %q, want %q", got, test.problems)
			}
			for _, word := range test.next {
				if len(problems) == 0 || !strings.Contains(problems[0].Next, word) {
					t.Errorf("next action of the first problem: got %+v, want %q in it", problems, word)
				}
			}
			if web.Route.State != routeNone || web.Route.Hosts == nil || web.Change != nil {
				t.Errorf("route and change of web: got %+v and %v, want no route and no change", web.Route, web.Change)
			}
			if len(view.unobserved) != 0 {
				t.Errorf("values that were not observed: got %v, want none", view.unobserved)
			}
		})
	}
}

// What a server states besides its services: its releases, its lock, a
// freeze, an interrupted run, hook entries without a recorded outcome,
// containers that no record names, and the kept log tails.
//
// Spec: OPR-002, OPR-004, OPR-005, OPR-010
func TestStatus_Server(t *testing.T) {
	t.Parallel()
	t.Run("frozen", func(t *testing.T) {
		// Case OPR-002-1.
		b := newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP))
		b.s.project.Freeze = &lock.Freeze{Readable: true, Reason: "database migration", Time: "2026-12-29T09:00:00Z"}
		_, servers, problems := viewed(b.s)
		if freeze := servers[0].Freeze; freeze.State != stateFrozen || freeze.Reason == nil || *freeze.Reason != "database migration" || len(problems) != 0 {
			t.Errorf("freeze: got %+v and the problems %q, want the state frozen with its reason and no problem", freeze, kindsOf(problems))
		}
	})
	t.Run("held_lock", func(t *testing.T) {
		// Cases OPR-001-2 and OPR-002-2.
		b := newSight("web1").records(statusQ+":pending", statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP))
		b.s.project = lock.Status{Held: true, Holder: &lock.Holder{Operation: holdingOperation, Kind: "deploy", Operator: "ana@laptop", Started: statusTime()}}
		b.s.open = []openEntry{{name: "migrate", release: statusQ, where: "web1"}}
		_, servers, problems := viewed(b.s)
		server := servers[0]
		if server.Lock.State != lockIsHeld || server.Lock.Operation == nil || *server.Lock.Operation != holdingOperation || *server.Lock.Command != "deploy" {
			t.Errorf("lock: got %+v, want it held by the operation %s", server.Lock, holdingOperation)
		}
		if server.InterruptedRun.State != stateNone || server.Hooks.State != stateNone || len(problems) != 0 {
			t.Errorf("run of the holder: got the interrupted run %q, the hooks %q and the problems %q, want none of them", server.InterruptedRun.State, server.Hooks.State, kindsOf(problems))
		}
	})
	t.Run("interrupted_run", func(t *testing.T) {
		// Case OPR-004-2.
		b := newSight("web1").records(statusQ+":pending", statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP))
		_, servers, problems := viewed(b.s)
		run := servers[0].InterruptedRun
		if run.State != statePresent || *run.Release != statusQ || *run.Operation != holdingOperation || *run.Command != "deploy" {
			t.Errorf("interrupted run: got %+v, want the release %s with its operation and command", run, statusQ)
		}
		if kindsOf(problems) != "interrupted run@web1" || !strings.Contains(problems[0].Next, "starshift deploy") || !strings.Contains(problems[0].Next, "starshift recover") {
			t.Errorf("problems: got %+v, want the interrupted run with the command again and starshift recover", problems)
		}
		if release := servers[0].Release; *release.Current != statusP || *release.Newest != statusQ || *release.NewestStatus != state.StatusPending {
			t.Errorf("releases: got %+v, want the current release %s and the newest record %s, pending", release, statusP, statusQ)
		}
	})
	t.Run("hook_entry_with_unknown_outcome", func(t *testing.T) {
		// Case OPR-004-6.
		b := newSight("web2").records(statusP + ":succeeded")
		b.s.open = []openEntry{{name: "migrate", release: statusQ, where: "web1"}}
		_, servers, problems := viewed(b.s)
		hooks := servers[0].Hooks
		if hooks.State != hooksUnknown || len(hooks.Entries) != 1 || hooks.Entries[0].Name != "migrate" || *hooks.Entries[0].Release != statusQ || hooks.Entries[0].Where != "web1" {
			t.Errorf("hooks: got %+v, want the entry migrate of the release %s, which ran on web1", hooks, statusQ)
		}
		if kindsOf(problems) != "outcome unknown@web2" || !strings.Contains(problems[0].Next, "starshift recover --hooks completed") || !strings.Contains(problems[0].Next, "starshift recover --hooks rerun") {
			t.Errorf("problems: got %+v, want the entry with both values of --hooks", problems)
		}
	})
	t.Run("unexpected_container", func(t *testing.T) {
		// Case OPR-010-2.
		b := newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP)).
			unrecorded("scratch", heldContainer{role: deploy.RoleUnaccounted, state: engine.StateRunning})
		_, servers, problems := viewed(b.s)
		drift := servers[0].Drift
		if drift.State != statePresent || len(drift.Entries) != 1 || drift.Entries[0].Kind != driftUnexpectedContainer || !strings.Contains(drift.Entries[0].Object, "myapp-default-scratch") {
			t.Errorf("drift of the server: got %+v, want one unexpected container of scratch", drift)
		}
		if kindsOf(problems) != "drift@web1" || slices.ContainsFunc(servers[0].Services, func(s statusService) bool { return s.Name == "scratch" }) {
			t.Errorf("problems and services: got %q and %v, want the drift of the server and no service scratch", kindsOf(problems), servers[0].Services)
		}
	})
	t.Run("kept_log_tail", func(t *testing.T) {
		// Case OPR-002-3.
		b := newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP))
		b.s.survey.Tails = []deploy.KeptTail{{File: "projects/myapp/default/logs/20261228T101502Z-web-0123456789ab.log", Service: "web", Container: "0123456789ab", Time: statusTime().Add(-24 * time.Hour)}}
		_, servers, problems := viewed(b.s)
		tails := servers[0].KeptLogTails
		if len(tails) != 1 || tails[0].Service != "web" || tails[0].File != "/var/lib/starshift/projects/myapp/default/logs/20261228T101502Z-web-0123456789ab.log" || len(problems) != 0 {
			t.Errorf("kept log tails: got %+v and the problems %q, want the tail of web with its file and no problem", tails, kindsOf(problems))
		}
	})
	t.Run("service_that_is_not_declared", func(t *testing.T) {
		// Case OPR-001-4.
		b := newSight("web1").records(statusP+":succeeded").service("legacy", "running", statusP, false, runningOf(statusP))
		view, servers, _ := viewed(b.s)
		legacy := serviceOf(t, servers[0], "legacy")
		if legacy.Declared || legacy.State != serviceRunning || legacy.Change != nil {
			t.Errorf("service legacy: got %+v, want it running and marked as not declared", legacy)
		}
		if row := view.serviceRow("web1", legacy); row[1] != "legacy (not declared)" {
			t.Errorf("row of legacy: got %q, want the mark of a service that is not declared", row)
		}
	})
	t.Run("damaged_newest_record", func(t *testing.T) {
		// Case OPR-005-4.
		b := newSight("web1").records(statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP))
		b.s.history.Uncounted = []deploy.Uncounted{{File: "projects/myapp/default/releases/2-" + statusQ + ".json", Seq: 2, Release: statusQ, Reason: deploy.UncountedUnparsable}}
		b.s.derived = state.DeriveServer(b.s.history.Records, b.s.history.UncountedSeqs())
		view, servers, _ := viewed(b.s)
		release := servers[0].Release
		if *release.Current != output.Unknown || *release.Newest != output.Unknown || serviceOf(t, servers[0], "web").State != serviceRunning {
			t.Errorf("releases: got %+v, want the current release unknown and the services as they were observed", release)
		}
		if len(view.unobserved) != 1 || view.unobserved[0].Code != exit.StatusUnobserved || !strings.Contains(view.unobserved[0].Cause, "2-"+statusQ+".json") {
			t.Errorf("values that were not observed: got %v, want the damaged record named", view.unobserved)
		}
	})
	t.Run("source_that_cannot_be_read", func(t *testing.T) {
		// Cases OPR-005-3 and OPR-012-2, for the sources of this version.
		b := newSight("web1").records(statusP + ":succeeded")
		b.s.surveyErr = errors.New("the state directory could not be listed")
		b.s.lockErr = errors.New("the script that reads the locks failed")
		view, servers, _ := viewed(b.s)
		server := servers[0]
		web := serviceOf(t, server, "web")
		if server.Reachability != serverReachable || *server.Release.Current != statusP || server.Lock.State != stateUnknown || server.Drift.State != stateUnknown {
			t.Errorf("server: got %+v, want it reachable with its release, and the lock and the drift unknown", server)
		}
		if web.State != serviceUnknown || web.Drift.State != stateUnknown || web.Health != healthUnknown || len(view.unobserved) != 2 {
			t.Errorf("service web: got %+v with %d unobserved values, want every value unknown and two sources reported", web, len(view.unobserved))
		}
	})
	t.Run("ingress_that_exists", func(t *testing.T) {
		b := newSight("web1").records(statusP + ":succeeded")
		b.s.ingress = []engine.ContainerSummary{{ID: "f", Name: "starshift-ingress", Image: "registry.example.com/ingress@sha256:abc", State: engine.StateRunning}}
		view, servers, _ := viewed(b.s)
		if ingress := servers[0].Ingress; ingress.State != stateUnknown || *ingress.Image != "sha256:abc" || len(view.unobserved) != 1 {
			t.Errorf("ingress: got %+v with %d unobserved values, want its state unknown, its image and one value reported", ingress, len(view.unobserved))
		}
		_, bare, _ := viewed(newSight("web2").s)
		if ingress := bare[0].Ingress; ingress.State != ingressAbsent || ingress.Image != nil || ingress.Version != nil {
			t.Errorf("server without an ingress: got %+v, want it not installed", ingress)
		}
	})
}

// A server that cannot be reached is reported as such, with every other
// value unknown and one entry for each service that the configuration
// places there, and the other servers are reported in full. The summary
// of releases compares the current releases of the servers alone.
//
// Spec: OPR-005, OPR-006, OPR-007, OPR-008
func TestStatus_ServersAndReleases(t *testing.T) {
	t.Parallel()
	serving := func(name, current string, created string) *serverSight {
		return newSight(name).records(current+":succeeded").service("web", "running", created, false, runningOf(created)).s
	}
	tests := []struct {
		name   string
		sights []*serverSight
		state  state.EnvironmentState
		groups string
	}{
		// Case OPR-006-3: the containers of an earlier release are not
		// counted.
		{"uniform", []*serverSight{serving("web1", statusQ, statusP), serving("web2", statusQ, statusP)}, state.EnvironmentUniform, statusQ + "=web1,web2"},
		// Case OPR-006-1.
		{"mixed", []*serverSight{serving("web1", statusQ, statusQ), serving("web2", statusP, statusP)}, state.EnvironmentMixed, statusQ + "=web1 " + statusP + "=web2"},
		{"none", []*serverSight{newSight("web1").s, newSight("web2").s}, state.EnvironmentNone, ""},
		// Cases OPR-006-2, OPR-005-1 and OPR-005-2.
		{"unreachable_server", []*serverSight{serving("web1", statusQ, statusQ), unreachableSight("web2")}, state.EnvironmentUnknown, statusQ + "=web1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			summary := releasesOf(test.sights)
			var groups []string
			for _, group := range summary.Groups {
				groups = append(groups, group.Release+"="+strings.Join(group.Servers, ","))
			}
			if summary.State != test.state || strings.Join(groups, " ") != test.groups {
				t.Errorf("summary of releases: got %q with %q, want %q with %q", summary.State, groups, test.state, test.groups)
			}
		})
	}

	t.Run("text_and_document", func(t *testing.T) {
		t.Parallel()
		sights := []*serverSight{serving("web1", statusQ, statusQ), unreachableSight("web2")}
		view, servers, problems := viewed(sights...)
		// Cases OPR-005-1 and OPR-008-1: every value of the server that
		// was not reached is unknown, and none is empty or omitted.
		content, err := json.Marshal(servers[1])
		if err != nil {
			t.Fatalf("encode the server: got error %v, want none", err)
		}
		var members map[string]any
		if err := json.Unmarshal(content, &members); err != nil {
			t.Fatalf("decode the server: got error %v, want none", err)
		}
		if members["reachability"] != "unreachable" || members["unreachable_reason"] != "the connection to web2 timed out after 15s" {
			t.Errorf("server that was not reached: got %v, want its reachability and the reason", members)
		}
		for name, state := range map[string]string{"lock": "state", "freeze": "state", "interrupted_run": "state", "hooks": "state", "ingress": "state", "drift": "state"} {
			if got := members[name].(map[string]any)[state]; got != output.Unknown {
				t.Errorf("member %s.%s of the server that was not reached: got %v, want %q", name, state, got, output.Unknown)
			}
		}
		if len(servers[1].Services) != 2 || servers[1].Services[0].State != serviceUnknown || servers[1].Services[0].Leftovers.String() != output.Unknown {
			t.Errorf("services of the server that was not reached: got %+v, want web and worker with every value unknown", servers[1].Services)
		}
		if len(problems) != 0 {
			t.Errorf("problems: got %q, want none for what was not observed", kindsOf(problems))
		}
		// Cases OPR-007-1 and OPR-007-2: the rows are in the order of the
		// inventory and then of the configuration, and no cell is empty.
		var text bytes.Buffer
		if err := writeStatus(&printer{w: &text}, view, statusTime(), releasesOf(sights), servers, problems); err != nil {
			t.Fatalf("write the status: got error %v, want none", err)
		}
		lines := strings.Split(text.String(), "\n")
		want := []string{
			"Project myapp, environment default, observed at 2026-12-29T10:15:02Z",
			"",
			"SERVER  SERVICE  KIND         STATE         RELEASE                   HEALTH   ROUTE    LEFTOVER  DRIFT",
			"web1    web      application  running       " + statusQ + "  ready    -        0         none",
			"web1    worker   application  not deployed  -                         -        -        0         none",
			"web1    db       stateful     not deployed  -                         -        -        0         none",
			"web2    web      application  unknown       unknown                   unknown  unknown  unknown   unknown",
			"web2    worker   application  unknown       unknown                   unknown  unknown  unknown   unknown",
			"",
			"SERVER  REACHABLE  LOCK     INTERRUPTED  HOOKS    INGRESS",
			"web1    yes        free     none         none     not installed",
			"web2    no         unknown  unknown      unknown  unknown",
			"",
			"Releases: unknown",
			"  " + statusQ + ": web1",
			"Server web2 is unreachable: the connection to web2 timed out after 15s",
			"",
		}
		if !slices.Equal(lines, want) {
			t.Errorf("text form:\n got %q\nwant %q", lines, want)
		}
	})
}

// The list of containers holds, without --all, every running container,
// the current container of every service whatever its state, every
// successor and every leftover, and with --all every container with the
// labels; a container that has a name of the project and environment and
// lacks the labels is listed apart and never as one of the project.
//
// Spec: OPR-014
func TestStatus_Containers(t *testing.T) {
	t.Parallel()
	build := func() *serverSight {
		exited := heldContainer{release: statusP, role: deploy.RoleLeftover, state: engine.StateExited}
		b := newSight("web1").records(statusQ+":succeeded").service("web", "running", statusQ, false, runningOf(statusQ), exited)
		for _, run := range []string{"0123456789ab", "ba9876543210"} {
			task := b.container(heldContainer{service: "web", release: statusQ, state: engine.StateExited}).ContainerSummary
			task.Labels[deploy.LabelTask], task.Labels[deploy.LabelRun] = "report", run
			b.s.survey.Tasks = append(b.s.survey.Tasks, task)
		}
		b.s.others = []engine.ContainerSummary{
			{ID: strings.Repeat("e", 64), Name: "myapp-default-web-test", State: engine.StateRunning, Image: "busybox"},
			{ID: strings.Repeat("f", 64), Name: "other-production-web", State: engine.StateRunning, Image: "busybox"},
		}
		return b.s
	}
	namespace, err := state.NewNamespace("myapp", "default")
	if err != nil {
		t.Fatalf("NewNamespace: got error %v, want none", err)
	}
	tests := []struct {
		name    string
		options statusOptions
		shown   shownServices
		want    string
		other   string
	}{
		// Cases OPR-014-1 and OPR-014-5.
		{name: "default", options: statusOptions{containers: true}, shown: shownServices{all: true}, want: "current:running leftover:exited (137)"},
		// Cases OPR-014-2 and OPR-014-3.
		{name: "all", options: statusOptions{containers: true, all: true}, shown: shownServices{all: true}, want: "current:running leftover:exited (137) task:exited (137) task:exited (137)", other: "myapp-default-web-test"},
		// Case OPR-014-4.
		{name: "one_release", options: statusOptions{containers: true, all: true, release: statusP}, shown: shownServices{all: true}, want: "leftover:exited (137)", other: "myapp-default-web-test"},
		{name: "other_service", options: statusOptions{containers: true, all: true}, shown: shownServices{names: []string{"worker"}}, want: "", other: "myapp-default-web-test"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			st := &statusRun{namespace: namespace, options: test.options, shown: test.shown}
			containers, unmanaged := st.listed(build())
			var got, other []string
			for _, c := range containers {
				shown := string(c.Role) + ":" + c.State
				if c.ExitCode != nil {
					shown += " (" + c.ExitCode.String() + ")"
				}
				got = append(got, shown)
				if c.Image != statusDigest || c.CreatedAt == nil || c.Server != "web1" {
					t.Errorf("container %+v: got no digest, creation time or server, want them", c)
				}
			}
			for _, c := range unmanaged {
				other = append(other, c.Name)
			}
			if strings.Join(got, " ") != test.want || strings.Join(other, " ") != test.other {
				t.Errorf("list of containers: got %q and, not managed, %q, want %q and %q", got, other, test.want, test.other)
			}
		})
	}
}

// statusLines are command lines of status that the grammar or the
// command refuses before a configuration is loaded or a server is
// contacted.
//
// Spec: OPR-001, OPR-009, OPR-015, CLI-003, CLI-008
func TestStatus_UsageErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode exit.Code
	}{
		// Case OPR-001-3: the options of watch mode belong to Release 1,
		// and before it each is an unknown option.
		{"interval_without_watch", []string{"status", "--interval", "10s"}, exit.UsageUnknownOption},
		{"watch", []string{"status", "--watch"}, exit.UsageUnknownOption},
		{"images", []string{"status", "--images"}, exit.UsageUnknownOption},
		{"all_without_containers", []string{"status", "--all"}, exit.UsageConflictingOptions},
		{"release_without_containers", []string{"status", "--release", statusP}, exit.UsageConflictingOptions},
		{"release_that_is_none", []string{"status", "--containers", "--release", "latest"}, exit.UsageInvalidValue},
		{"argument", []string{"status", "web"}, exit.UsageUnexpectedArgument},
		{"yes", []string{"status", "--yes"}, exit.UsageOptionNotApplicable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, nil)
			got := s.run(invocation{args: test.args, env: isolated()})
			if got.class != exit.Usage || codeOf(got.err) != string(test.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), exit.Usage, test.wantCode, got.stderr)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers contacted: got %q, want none", contacted)
			}
		})
	}
}

// statusSite returns a site whose servers web1 and web2 hold a state
// directory and no Docker Engine.
func statusSite(t *testing.T) *site {
	t.Helper()
	return newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, map[string]standInHost{
		"192.0.2.11": recording(t), "192.0.2.12": recording(t),
	})
}

// A server whose Docker Engine does not answer is reported as
// unreachable with the reason, every value of it is unknown, the command
// ends with exit class 5, and a name of --services that no configuration
// declares is a usage error before a server is contacted where no record
// can make it selectable.
//
// Spec: OPR-001, OPR-005, OPR-007, OPR-008, OPR-014, CLI-007
func TestStatus_ServerWithoutAnEngine(t *testing.T) {
	validators := schemaValidators(t)
	for _, test := range []struct {
		name   string
		args   []string
		schema string
		want   []string
	}{
		{"text", []string{"status", "--servers", "web"}, "", []string{"web1    web      application  unknown  unknown  unknown  unknown  unknown   unknown", "web2    no         unknown  unknown      unknown  unknown", "Releases: unknown", "Server web1 is unreachable: the Docker Engine of the server did not answer"}},
		{"document", []string{"status", "--servers", "web", "--output", "json"}, "status/v1", []string{`"reachability": "unreachable"`, `"state": "unknown"`, `"exit_class": 5`}},
		{"containers", []string{"status", "--servers", "web", "--containers", "--all"}, "", []string{"Server web1: the containers were not read", "Not managed by starshift"}},
		{"containers_document", []string{"status", "--servers", "web", "--containers", "--output", "json"}, "containers/v1", []string{`"containers": []`, `"unmanaged": []`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := statusSite(t)
			got := s.run(invocation{args: test.args, env: isolated()})
			if got.class != exit.Partial || codeOf(got.err) != string(exit.StatusUnobserved) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), exit.Partial, exit.StatusUnobserved, got.stderr)
			}
			for _, want := range test.want {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("standard output: got %q, want %q in it", got.stdout, want)
				}
			}
			if test.schema != "" {
				if problems := validators[test.schema].Validate([]byte(got.stdout)); len(problems) != 0 {
					t.Errorf("document: got %q, want it valid against the schema %s", problems, test.schema)
				}
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
		})
	}
	t.Run("name_that_nothing_knows", func(t *testing.T) {
		// A name that is not declared needs the records of the servers,
		// which are read first; here no server states one.
		s := statusSite(t)
		got := s.run(invocation{args: []string{"status", "--servers", "web", "--services", "nosuch"}, env: isolated()})
		if got.class != exit.Usage || codeOf(got.err) != string(exit.UsageUnknownTarget) {
			t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), exit.Usage, exit.UsageUnknownTarget, got.stderr)
		}
	})
}

// A document that status derives from servers that were observed in full
// is valid against the published schema, with every member present.
//
// Spec: OPR-008, CLI-024
func TestStatus_DocumentIsValid(t *testing.T) {
	validators := schemaValidators(t)
	leftover := heldContainer{release: statusQ, role: deploy.RoleLeftover, state: engine.StateExited}
	b := newSight("web1").records(statusQ+":pending", statusP+":succeeded").service("web", "running", statusP, false, runningOf(statusP), leftover).
		unrecorded("scratch", heldContainer{role: deploy.RoleUnaccounted, state: engine.StateRunning})
	b.s.survey.Tails = []deploy.KeptTail{{File: "projects/myapp/default/logs/20261228T101502Z-web-0123456789ab.log", Service: "web", Container: "0123456789ab", Time: statusTime()}}
	b.s.open = []openEntry{{name: "migrate", release: statusQ, where: "web1"}}
	sights := []*serverSight{b.s, unreachableSight("web2")}
	_, servers, problems := viewed(sights...)
	doc := statusDocument{
		Document: output.NewDocument(output.Common{Schema: schemaStatus, ToolVersion: "1.4.2", Started: statusTime(), Finished: statusTime(), Class: exit.Partial}),
		Releases: releasesOf(sights), Servers: servers, Problems: problems,
	}
	var written bytes.Buffer
	if err := output.WriteDocument(&written, doc); err != nil {
		t.Fatalf("write the document: got error %v, want none", err)
	}
	if problems := validators[string(schemaStatus)].Validate(written.Bytes()); len(problems) != 0 {
		t.Errorf("document: got %q, want it valid against the schema\n%s", problems, written.String())
	}
	if kinds := kindsOf(problems); kinds != "leftover@web1/web drift@web1 interrupted run@web1 outcome unknown@web1" {
		t.Errorf("problems: got %q, want the leftover, the drift, the interrupted run and the hook entry", kinds)
	}
}

// A list of containers with an exited container and a running one, whose
// exit code is null, is valid against the published schema.
//
// Spec: OPR-014, CLI-024
func TestStatus_ContainersDocumentIsValid(t *testing.T) {
	code := countOf(137)
	entry := containerEntry{Server: "web1", Name: "myapp-default-web-a", ID: "0123456789ab", Role: deploy.RoleCurrent, State: "running", Health: healthRunning, Image: "sha256:" + strings.Repeat("a", 64)}
	exited := entry
	exited.Role, exited.State, exited.Health, exited.ExitCode = deploy.RoleLeftover, "exited", healthExited, &code
	doc := containersDocument{
		Document:   output.NewDocument(output.Common{Schema: schemaContainers, ToolVersion: "1.4.2", Started: statusTime(), Finished: statusTime(), Class: exit.Success}),
		Containers: []containerEntry{entry, exited}, Unmanaged: []unmanagedEntry{},
	}
	var written bytes.Buffer
	if err := output.WriteDocument(&written, doc); err != nil {
		t.Fatalf("write the document: got error %v, want none", err)
	}
	if problems := schemaValidators(t)[string(schemaContainers)].Validate(written.Bytes()); len(problems) != 0 {
		t.Errorf("document: got %q, want it valid against the schema\n%s", problems, written.String())
	}
}

// statusDocuments returns runs of status that write a document of each
// of its kinds.
func statusDocuments(t *testing.T) []written {
	t.Helper()
	var all []written
	for _, args := range [][]string{
		{"status", "--servers", "web", "--output", "json"},
		{"status", "--servers", "web", "--containers", "--output", "json"},
	} {
		s := statusSite(t)
		all = append(all, written{name: "starshift_" + strings.Join(args, "_"), got: s.run(invocation{args: args, env: isolated()})})
	}
	return all
}
