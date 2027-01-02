package operation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/volumes"
)

// shopJobs is the configuration shop whose service worker declares the
// volume jobs and an external volume.
const shopJobs = shop + `    volumes:
      - jobs:/jobs
      - {type: volume, source: legacy_reports, target: /reports, external: true}
      - /srv/exports:/exports
`

// The volumes of the tests, as Docker names them.
const (
	jobsVolume   = "shop-default-jobs"
	pgdataVolume = "shop-default-pgdata"
	cacheVolume  = "shop-default-cache"
)

// createdBy returns the labels of a volume that an operation created.
func createdBy(run int) map[string]string {
	return shopLabels(deploy.LabelOperation, operationOf(run), deploy.LabelCreated, "2026-12-01T08:30:00Z")
}

// volumeRequest returns the request of a deletion on every server of the
// world, with the option --yes, for the run with a number.
func (w *world) volumeRequest(run int, reach Reach, events Reporter, names ...string) VolumeRemoveRequest {
	w.tb.Helper()
	return VolumeRemoveRequest{
		Operation:   operationOf(run),
		Names:       names,
		Effective:   w.effective,
		Inventory:   w.inventory,
		Servers:     w.inventory.Servers,
		Yes:         true,
		Operator:    operator,
		ToolVersion: toolVersion,
		Reach:       reach,
		Events:      events,
		Clock:       w.clock,
	}
}

// volumeRemove runs one deletion with an interruption and with the monitor
// of the invariants on every server. confirmed holds the only volumes that
// may be deleted. change changes the request before the run, or is nil.
func (w *world) volumeRemove(run int, interruption fault.Interruption, confirmed, names []string, change func(*VolumeRemoveRequest, fleet, *recorder)) (VolumeRemoveResult, attempt) {
	w.tb.Helper()
	var result VolumeRemoveResult
	a := w.injected(w.tb.Context(), interruption, fault.Options{VolumeRemove: true, Confirmed: confirmed}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := w.volumeRequest(run, reach, events, names...)
		request.take = held.take
		if change != nil {
			change(&request, reach, events)
		}
		result = VolumeRemove(ctx, request)
	})
	a.result = result.Result
	w.agrees(result.Result)
	if err := w.statesHold(result); err != nil {
		w.tb.Error(err)
	}
	w.locksFree(w.tb.Context())
	return result, a
}

// statesHold is an error unless every server holds what the result
// states: a volume that is deleted or gone does not exist, and one that is
// kept does.
func (w *world) statesHold(result VolumeRemoveResult) error {
	for server, states := range result.States {
		held := "," + w.volumes(server) + ","
		for name, state := range states {
			exists := strings.Contains(held, ","+name+",")
			switch state {
			case volumes.StateDeleted, volumes.StateGone:
				if exists {
					return fmt.Errorf("%s is %s on %s, and the server holds it", name, state, server)
				}
			case volumes.StateKept, volumes.StatePlanned:
				if !exists {
					return fmt.Errorf("%s is %s on %s, and the server does not hold it", name, state, server)
				}
			case volumes.StateUnknown:
			default:
				return fmt.Errorf("%s has the state %q on %s, want one of the enumeration", name, state, server)
			}
		}
	}
	return nil
}

// volumeEntries returns the audit entries of the first run on a server, each with
// its event, its exit class and the volumes that it names.
func (w *world) volumeEntries(name string) string {
	w.tb.Helper()
	log, err := audit.Read(w.tb.Context(), w.servers[name].Runner(), w.servers[name].Files().Root())
	if err != nil {
		w.tb.Fatalf("read the audit log of %s: got %v, want no error", name, err)
	}
	var parts []string
	for _, entry := range log.Entries {
		if entry.Operation != operationOf(1) {
			continue
		}
		part := entry.Event + ":" + strings.Join(entry.Volumes, "+")
		if entry.ExitClass != nil {
			part += fmt.Sprintf(":%d", *entry.ExitClass)
		}
		if entry.Kind != string(audit.KindVolumeRemove) {
			part += " of the kind " + entry.Kind
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " ")
}

// messageOf returns the message, the cause, the observed state and the
// commands of the first error of a result.
func messageOf(result Result) string {
	if len(result.Errors) == 0 {
		return ""
	}
	e := result.Errors[0]
	parts := []string{e.Message, e.Cause, e.Observed}
	for _, next := range e.Next {
		parts = append(parts, next.Action+" ["+next.Command+"]")
	}
	return strings.Join(parts, "\n")
}

// The named volumes are deleted on every server that holds them, and
// nothing else is: another volume of the project and the volumes of others
// stay. Only the servers that held one are locked and get audit entries,
// which name what was to be deleted and what was.
//
// Cases DAT-040-1 and DAT-040-11.
//
// Spec: DAT-039, DAT-040, STA-025
func TestVolumeRemove(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shopJobs)
	for _, name := range []string{web1, web2} {
		w.volume(name, jobsVolume, createdBy(7))
		w.volume(name, cacheVolume, createdBy(7))
		w.volume(name, "shop-staging-jobs", labelled("shop", "staging"))
	}
	w.volume(web2, pgdataVolume, createdBy(8))
	result, a := w.volumeRemove(1, plain(), []string{jobsVolume, pgdataVolume}, []string{"jobs", "pgdata", "jobs"}, nil)
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:unchanged"; got != want || result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("result: got %q, the class %d, the outcome %s and %s, want %q, 0 and succeeded", got, result.Class, result.Outcome, codes(result.Result), want)
	}
	if got, want := a.events.phases(), "lock:done preflight:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	for _, name := range []string{web1, web2} {
		if got, want := w.volumes(name), cacheVolume+",shop-staging-jobs"; got != want {
			t.Errorf("volumes of %s: got %q, want %q", name, got, want)
		}
	}
	if got, want := w.volumeEntries(web1), "start:"+jobsVolume+" end:"+jobsVolume+":0"; got != want {
		t.Errorf("audit entries of web1: got %q, want %q", got, want)
	}
	if got, want := w.volumeEntries(web2), "start:"+jobsVolume+"+"+pgdataVolume+" end:"+jobsVolume+"+"+pgdataVolume+":0"; got != want {
		t.Errorf("audit entries of web2: got %q, want %q", got, want)
	}
	if got := w.volumeEntries(web3); got != "" {
		t.Errorf("audit entries of web3, which held no named volume: got %q, want none", got)
	}
	if got, want := a.boundaries(web2), "audit-append VolumeInspect VolumeRemove VolumeInspect VolumeRemove audit-append"; !strings.HasSuffix(got, want) {
		t.Errorf("boundaries of web2: got %q, want them to end with %q", got, want)
	}
}

// What DAT-041 lists, and a name that matches no volume, refuses the whole
// command: nothing is deleted, no lock is taken and no audit entry is
// written, also where another name could be deleted.
//
// Cases DAT-040-2 and DAT-041-1 to DAT-041-4.
//
// Spec: DAT-040, DAT-041
func TestVolumeRemove_Refusals(t *testing.T) {
	t.Parallel()
	mounted := []engine.Mount{{Type: engine.MountVolume, Source: pgdataVolume, Target: "/data"}}
	for _, tt := range []struct {
		name    string
		names   []string
		prepare func(w *world)
		code    exit.Code
		wanted  []string
		without []string
	}{
		{"name_that_matches_nothing", []string{"jobs", "pgdatta"}, nil, exit.VolumeNotFound, []string{"no such volume: pgdatta", "web1: jobs, pgdata", "web2: pgdata", "web3: none"}, []string{"jobs, pgdatta"}},
		{"full_docker_name", []string{pgdataVolume}, nil, exit.VolumeNotFound, []string{"no such volume: " + pgdataVolume}, nil},
		{"pattern", []string{"*"}, nil, exit.VolumeNotFound, []string{"no such volume: *"}, nil},
		{"external_volume", []string{"jobs", "legacy_reports"}, func(w *world) { w.volume(web1, "legacy_reports", nil) }, exit.VolumeExternal, []string{"external volumes are never deleted by starshift", "no server was contacted"}, nil},
		{"bind_mount", []string{"/srv/exports"}, nil, exit.VolumeBindMount, []string{"bind mount sources are never deleted by starshift", "no server was contacted"}, nil},
		{"volume_without_labels", []string{"scratch", "jobs"}, func(w *world) { w.volume(web2, "shop-default-scratch", nil) }, exit.VolumeForeign, []string{"shop-default-scratch on web2 was not created by starshift for this project and environment"}, nil},
		{"volume_with_one_label", []string{"scratch"}, func(w *world) {
			w.volume(web2, "shop-default-scratch", map[string]string{deploy.LabelProject: "shop"})
		}, exit.VolumeForeign, []string{"shop-default-scratch on web2"}, nil},
		{"stopped_container_of_a_service", []string{"jobs", "pgdata"}, func(w *world) {
			w.container(web2, engine.ContainerSpec{Name: "shop-default-worker-1", Labels: shopLabels(deploy.LabelService, worker), Mounts: mounted}, false)
		}, exit.VolumeInUse, []string{"shop-default-worker-1 (of the service worker, created)", "[starshift remove --services worker --servers web2]", "[starshift volume remove jobs pgdata]"}, nil},
		{"task_container_that_exited", []string{"pgdata"}, func(w *world) {
			id := w.container(web2, engine.ContainerSpec{Name: "shop-default-worker-task-1", Labels: shopLabels(deploy.LabelService, worker, deploy.LabelRun, "ba9876543210"), Mounts: mounted, RestartPolicy: engine.RestartNo}, true)
			if err := w.servers[web2].ContainerKill(w.tb.Context(), id, engine.SignalKill); err != nil {
				w.tb.Fatalf("ContainerKill: got %v, want no error", err)
			}
		}, exit.VolumeInUse, []string{"shop-default-worker-task-1 (a task container, exited)", "[starshift prune --servers web2]"}, nil},
		{"container_of_another_project", []string{"pgdata"}, func(w *world) {
			w.container(web2, engine.ContainerSpec{Name: "blog-production-web-1", Labels: labelled("blog", "production"), Mounts: mounted}, true)
		}, exit.VolumeInUse, []string{"blog-production-web-1 (of the project blog, environment production, running)", "with the configuration of the project blog"}, []string{"starshift remove"}},
		{"container_of_nobody", []string{"pgdata"}, func(w *world) { w.neighbour(mounted[0]) }, exit.VolumeInUse, []string{"neighbour (not created by starshift, running)", "with your own tools"}, []string{"starshift remove"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, dry := range []bool{false, true} {
				w := newWorld(t, shopJobs)
				w.volume(web1, jobsVolume, createdBy(7))
				w.volume(web1, pgdataVolume, createdBy(7))
				w.volume(web2, pgdataVolume, createdBy(7))
				if tt.prepare != nil {
					tt.prepare(w)
				}
				before := []string{w.volumes(web1), w.volumes(web2)}
				result, a := w.volumeRemove(1, plain(), nil, tt.names, func(request *VolumeRemoveRequest, _ fleet, _ *recorder) {
					request.DryRun, request.Yes = dry, !dry
				})
				if result.Class != exit.Refused || len(result.Errors) != 1 || result.Errors[0].Code != tt.code {
					t.Fatalf("dry run %v: got the class %d with %s, want 4 and %s alone", dry, result.Class, codes(result.Result), tt.code)
				}
				message := messageOf(result.Result)
				for _, want := range tt.wanted {
					if !strings.Contains(message, want) {
						t.Errorf("error: got no %q in\n%s", want, message)
					}
				}
				for _, unwanted := range tt.without {
					if strings.Contains(message, unwanted) {
						t.Errorf("error: got %q in\n%s\nwant it absent", unwanted, message)
					}
				}
				if after := []string{w.volumes(web1), w.volumes(web2)}; !slices.Equal(after, before) {
					t.Errorf("volumes: got %q, want %q", after, before)
				}
				if got := a.events.phases() + w.entries(web1, 1) + w.entries(web2, 1); got != "" || len(a.events.questions) != 0 {
					t.Errorf("got the phases and the audit entries %q and %d questions, want none", got, len(a.events.questions))
				}
			}
		})
	}
}

// counted counts the servers that an operation asks for.
type counted struct {
	Reach
	asked atomic.Int64
}

func (c *counted) Server(ctx context.Context, server inventory.Server) (Link, error) {
	c.asked.Add(1)
	return c.Reach.Server(ctx, server)
}

// An entry that was managed and is now declared as external by its Docker
// name protects the volume, which still carries the labels of the project
// and environment. The short name that stands for it is refused before a
// server is contacted, for an entry of a service and for one of a task,
// and the list of the volumes that exist does not offer it.
//
// Case DAT-041-5.
//
// Spec: DAT-023, DAT-041
func TestVolumeRemove_ExternalByItsDockerName(t *testing.T) {
	t.Parallel()
	const entry = "{source: " + pgdataVolume + ", target: /data, external: true}"
	for name, text := range map[string]string{
		"service": shopJobs + "      - " + entry + "\n",
		"task":    shopJobs + "tasks:\n  export:\n    service: web\n    command: [bin/export]\n    volumes:\n      - " + entry + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, text)
			w.volume(web1, jobsVolume, createdBy(7))
			w.volume(web1, pgdataVolume, createdBy(7))
			before := w.volumes(web1)
			for run, tt := range []struct {
				names    []string
				code     exit.Code
				wanted   string
				contacts bool
			}{
				{[]string{"jobs", "pgdata"}, exit.VolumeExternal, "the configuration declares " + pgdataVolume + " with external: true", false},
				{[]string{pgdataVolume}, exit.VolumeExternal, "the configuration declares " + pgdataVolume + " with external: true", false},
				{[]string{"pgdatta"}, exit.VolumeNotFound, "that exist: web1: jobs; web2: none", true},
			} {
				reach := &counted{}
				result, _ := w.volumeRemove(run+1, plain(), nil, tt.names, func(request *VolumeRemoveRequest, _ fleet, _ *recorder) {
					reach.Reach = request.Reach
					request.Reach = reach
				})
				if result.Class != exit.Refused || len(result.Errors) != 1 || result.Errors[0].Code != tt.code {
					t.Fatalf("%q: got the class %d with %s, want 4 and %s alone", tt.names, result.Class, codes(result.Result), tt.code)
				}
				if message := messageOf(result.Result); !strings.Contains(message, tt.wanted) {
					t.Errorf("%q: got no %q in\n%s", tt.names, tt.wanted, message)
				}
				if asked := reach.asked.Load(); (asked > 0) != tt.contacts {
					t.Errorf("%q: got %d servers contacted, want servers contacted: %t", tt.names, asked, tt.contacts)
				}
			}
			if after := w.volumes(web1); after != before {
				t.Errorf("volumes: got %q, want %q", after, before)
			}
		})
	}
}

// The command reads every targeted server before it refuses or deletes:
// one that cannot be reached refuses it. With a selection only the
// selected servers are read and changed, and the command that an error
// names selects them as well.
//
// Spec: DAT-040, HST-006
func TestVolumeRemove_Servers(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shopJobs)
	w.volume(web1, jobsVolume, createdBy(7))
	w.volume(web2, jobsVolume, createdBy(7))
	down := &exit.StructuredError{Class: exit.Refused, Code: exit.SSHRefused, Message: "no connection", Cause: "the connection was refused", Observed: "nothing was changed", Next: []exit.Action{{Action: "start the server"}}}
	result, _ := w.volumeRemove(1, plain(), nil, []string{"jobs"}, func(_ *VolumeRemoveRequest, reach fleet, _ *recorder) { reach.down[web3] = down })
	if result.Class != exit.Refused || codes(result.Result) != "ssh.refused/4@web3" || w.volumes(web1) != jobsVolume {
		t.Errorf("server that is down: got the class %d with %s and the volumes %q, want 4, ssh.refused and nothing deleted", result.Class, codes(result.Result), w.volumes(web1))
	}
	selected := func(request *VolumeRemoveRequest, reach fleet, _ *recorder) {
		request.Servers, request.Selected = request.Servers[:1], true
		reach.down[web2], reach.down[web3] = down, down
	}
	result, _ = w.volumeRemove(2, plain(), []string{jobsVolume}, []string{"jobs"}, selected)
	if result.Class != exit.Success || outcomes(result.Result) != "web1:succeeded" || w.volumes(web1) != "" || w.volumes(web2) != jobsVolume {
		t.Errorf("selection: got the class %d with %s and the volumes %q and %q, want 0 and only that of web1 deleted", result.Class, codes(result.Result), w.volumes(web1), w.volumes(web2))
	}
	w.volume(web1, jobsVolume, createdBy(9))
	w.neighbourOn(web1, engine.Mount{Type: engine.MountVolume, Source: jobsVolume, Target: "/jobs"})
	result, _ = w.volumeRemove(3, plain(), nil, []string{"jobs"}, selected)
	if want := "[starshift volume remove jobs --servers web1]"; !strings.Contains(messageOf(result.Result), want) {
		t.Errorf("error of a selection: got no %q in\n%s", want, messageOf(result.Result))
	}
}

// The plan names each volume and its server in one line, with the time of
// its creation where the volume records it, what declares it and its size,
// and what the deletion means for a stateful service whose record names
// the volume. A dry run prints it and asks nothing.
//
// Cases DAT-042-4, DAT-042-5 and DAT-042-6.
//
// Spec: DAT-042
func TestVolumeRemove_Plan(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shopJobs)
	w.volume(web1, jobsVolume, createdBy(7))
	w.volume(web2, jobsVolume, shopLabels(deploy.LabelOperation, operationOf(7)))
	w.volume(web2, pgdataVolume, shopLabels())
	w.servers[web1].SetVolumeSize(jobsVolume, 1610612736)
	w.servers[web2].SetVolumeSize(jobsVolume, -1)
	w.servers[web2].SetVolumeSize(pgdataVolume, 512)
	result, a := w.volumeRemove(1, plain(), nil, []string{"pgdata", "jobs"}, func(request *VolumeRemoveRequest, _ fleet, _ *recorder) {
		request.DryRun, request.Yes = true, false
	})
	if result.Class != exit.Success || result.Outcome != output.OutcomeUnchanged || len(a.events.questions) != 0 || a.events.phases() != "" {
		t.Errorf("dry run: got the class %d, the outcome %s, %d questions and the phases %q, want 0, unchanged, none and no lock", result.Class, result.Outcome, len(a.events.questions), a.events.phases())
	}
	want := `Volumes to delete of the project shop, environment default, on 2 servers: web1, web2
The deletion cannot be undone, and starshift keeps no copy.

  shop-default-jobs on web1: created 2026-12-01T08:30:00Z; still declared in the configuration by the service worker; size 1.5 GiB
  shop-default-pgdata on web2: creation time not recorded; no longer declared in the configuration; size 512 B
  shop-default-jobs on web2: creation time not recorded; still declared in the configuration by the service worker; size not reported

Dry run: nothing was deleted.`
	if got := strings.Join(result.Lines(), "\n"); got != want {
		t.Errorf("plan: got\n%s\nwant\n%s", got, want)
	}
}

// silentEngine gives no answer to the request for the sizes.
type silentEngine struct{ engine.Engine }

func (e *silentEngine) VolumeSizes(context.Context) (map[string]int64, error) {
	return nil, &engine.NoAnswerError{Request: "VolumeSizes", Err: context.DeadlineExceeded}
}

// An engine that does not answer the request for the sizes keeps the
// command from nothing: the plan says that the size was not reported.
//
// Spec: DAT-042
func TestVolumeRemove_SizeWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shopJobs)
	w.volume(web1, jobsVolume, createdBy(7))
	result, a := w.volumeRemove(1, plain(), []string{jobsVolume}, []string{"jobs"}, func(_ *VolumeRemoveRequest, reach fleet, _ *recorder) {
		link := reach.links[web1]
		link.Engine = &silentEngine{Engine: link.Engine}
		reach.links[web1] = link
	})
	if result.Class != exit.Success || w.volumes(web1) != "" {
		t.Fatalf("got the class %d with %s, want 0 and the volume deleted", result.Class, codes(result.Result))
	}
	if impact := strings.Join(a.events.questions[0].Impact, "\n"); !strings.Contains(impact, "size not reported") {
		t.Errorf("plan: got no %q in\n%s", "size not reported", impact)
	}
}

// The record of a stateful service names the volume although its
// container is gone: the plan names the service and states that its data
// is lost.
//
// Cases DAT-042-5 and DAT-042-6.
//
// Spec: DAT-042
func TestVolumeRemove_VolumeOfAStatefulRecord(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, shopStateful)
	w.storedDatabase()
	if err := w.servers[web1].ContainerRemove(t.Context(), w.databaseContainer().ID, engine.RemoveOptions{Force: true}); err != nil {
		t.Fatalf("ContainerRemove: got %v, want no error", err)
	}
	result, _ := w.volumeRemove(3, plain(), nil, []string{"pgdata"}, func(request *VolumeRemoveRequest, _ fleet, _ *recorder) { request.DryRun = true })
	lines := strings.Join(result.Lines(), "\n")
	for _, want := range []string{"created 20", "still declared in the configuration by the service db", "the record of the stateful service db names this volume: the data of db is lost"} {
		if !strings.Contains(lines, want) {
			t.Errorf("plan: got no %q in\n%s", want, lines)
		}
	}
}

// The text <project>-<environment> confirms, and nothing else does. The
// question is asked before a lock is taken, and without a terminal the
// command needs --yes.
//
// Cases DAT-042-1, DAT-042-2 and DAT-042-3.
//
// Spec: DAT-042, CLI-014
func TestVolumeRemove_Confirmation(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, answer string
		interactive  bool
		code         string
	}{
		{"typed_text", "shop-default\n", true, ""},
		{"yes", "yes\n", true, "confirmation.declined/4"},
		{"other_letter_case", "Shop-Default\n", true, "confirmation.declined/4"},
		{"no_terminal", "shop-default\n", false, "confirmation.required/4"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopJobs)
			w.volume(web1, jobsVolume, createdBy(7))
			result, a := w.volumeRemove(1, plain(), []string{jobsVolume}, []string{"jobs"}, func(request *VolumeRemoveRequest, _ fleet, events *recorder) {
				request.Yes, request.Answers, events.interactive = false, strings.NewReader(tt.answer), tt.interactive
			})
			if len(a.events.questions) != 1 || a.events.questions[0].Typed != "shop-default" {
				t.Errorf("questions: got %+v, want one that demands shop-default", a.events.questions)
			}
			if tt.code == "" {
				if result.Class != exit.Success || w.volumes(web1) != "" {
					t.Errorf("got the class %d with %s, want 0 and the volume deleted", result.Class, codes(result.Result))
				}
				return
			}
			if result.Class != exit.Refused || codes(result.Result) != tt.code || w.volumes(web1) != jobsVolume || a.events.phases() != "" {
				t.Errorf("got the class %d with %s and the phases %q, want 4, %s, the volume and no lock", result.Class, codes(result.Result), a.events.phases(), tt.code)
			}
		})
	}
}

// afterTheQuestion returns a change of the request that runs f between the
// confirmation and the locks.
func afterTheQuestion(f func()) func(*VolumeRemoveRequest, fleet, *recorder) {
	return func(request *VolumeRemoveRequest, _ fleet, events *recorder) {
		request.Events = &meanwhile{recorder: events, during: f}
	}
}

// What changes between the plan and the locks is found under the locks. A
// volume that was deleted and created again under the same name is another
// volume, also with the same project and environment: the command deletes
// nothing at all. So it does when a container has appeared. The refusal is
// one before any change: no audit entry is written. A volume that is gone
// is reported, and the others are deleted.
//
// Case DAT-040-10.
//
// Spec: DAT-040, DAT-041, DAT-042, STA-025
func TestVolumeRemove_ChangedSinceThePlan(t *testing.T) {
	t.Parallel()
	replace := func(labels map[string]string) func(w *world) {
		return func(w *world) {
			if err := w.servers[web2].VolumeRemove(w.tb.Context(), jobsVolume); err != nil {
				w.tb.Fatalf("VolumeRemove: got %v, want no error", err)
			}
			if labels != nil {
				w.volume(web2, jobsVolume, labels)
			}
		}
	}
	for _, tt := range []struct {
		name     string
		change   func(w *world)
		class    exit.Class
		code     string
		left     string
		warning  output.WarningCode
		entries1 string
		entries2 string
	}{
		{"created_again", replace(createdBy(8)), exit.Refused, "volume.changed/4@web2", jobsVolume, "", "", ""},
		{"created_again_without_labels", replace(map[string]string{}), exit.Refused, "volume.changed/4@web2", jobsVolume, "", "", ""},
		{"container_appeared", func(w *world) {
			w.neighbour(engine.Mount{Type: engine.MountVolume, Source: jobsVolume, Target: "/jobs"})
		}, exit.Refused, "volume.in_use/4@web2", jobsVolume, "", "", ""},
		{"deleted_by_something_else", replace(nil), exit.Success, "", "", warningVolumeGone, "start:" + jobsVolume + " end:" + jobsVolume + ":0", ""},
		{"another_named_volume_appeared", func(w *world) { w.volume(web2, pgdataVolume, createdBy(8)) }, exit.Success, "", pgdataVolume, warningVolumeAppeared, "start:" + jobsVolume + "+" + pgdataVolume + " end:" + jobsVolume + "+" + pgdataVolume + ":0", "start:" + jobsVolume + " end:" + jobsVolume + ":0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopJobs)
			w.volume(web1, jobsVolume, createdBy(7))
			w.volume(web2, jobsVolume, createdBy(7))
			names := []string{"jobs"}
			if tt.warning == warningVolumeAppeared {
				w.volume(web1, pgdataVolume, createdBy(7))
				names = append(names, "pgdata")
			}
			result, a := w.volumeRemove(1, plain(), []string{jobsVolume, pgdataVolume}, names, afterTheQuestion(func() { tt.change(w) }))
			if result.Class != tt.class || codes(result.Result) != tt.code {
				t.Fatalf("got the class %d with %q, want %d and %q", result.Class, codes(result.Result), tt.class, tt.code)
			}
			if got := w.volumes(web2); got != tt.left {
				t.Errorf("volumes of web2: got %q, want %q", got, tt.left)
			}
			if tt.class == exit.Refused && w.volumes(web1) != jobsVolume {
				t.Errorf("volumes of web1: got %q, want nothing deleted there either", w.volumes(web1))
			}
			if got := w.volumeEntries(web1); got != tt.entries1 {
				t.Errorf("audit entries of web1: got %q, want %q", got, tt.entries1)
			}
			if got := w.volumeEntries(web2); got != tt.entries2 {
				t.Errorf("audit entries of web2: got %q, want %q", got, tt.entries2)
			}
			warned := output.WarningCode("")
			for _, event := range a.events.events {
				if warning, is := event.(output.Warned); is {
					warned = warning.Code
				}
			}
			if warned != tt.warning {
				t.Errorf("warning: got %q, want %q", warned, tt.warning)
			}
		})
	}
}

// The first error ends the work: the connection is lost at the deletion of
// the first of two volumes on web1, and nothing further is deleted, on
// web1 or on web2. The class is 5, the message warns against a new volume
// of the name, and the commands that it names complete the deletion,
// whether the lost deletion was carried out or not.
//
// Case DAT-040-4.
//
// Spec: DAT-040, STA-025, REL-032
func TestVolumeRemove_LostAtTheFirstDeletion(t *testing.T) {
	t.Parallel()
	for _, kind := range []fault.Kind{fault.LostBefore, fault.LostAfter} {
		t.Run(kind.String(), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopJobs)
			for _, name := range []string{web1, web2} {
				w.volume(name, jobsVolume, createdBy(7))
				w.volume(name, pgdataVolume, createdBy(7))
			}
			confirmed := []string{jobsVolume, pgdataVolume}
			// The boundaries of the same deletion without an interruption
			// name that of the first volume.
			undisturbed := newWorld(t, shopJobs)
			undisturbed.volume(web1, jobsVolume, createdBy(7))
			undisturbed.volume(web1, pgdataVolume, createdBy(7))
			_, whole := undisturbed.volumeRemove(1, plain(), confirmed, []string{"jobs", "pgdata"}, nil)
			first := 1 + slices.Index(whole.calls[web1], "VolumeRemove")
			result, a := w.volumeRemove(1, at(kind, web1, first), confirmed, []string{"jobs", "pgdata"}, nil)
			if result.Class != exit.Partial || codes(result.Result) != "volume.deletion_unknown/5@web1" || outcomes(result.Result) != "web1:unknown web2:not_started web3:unchanged" {
				t.Fatalf("got the class %d with %s and %s, want 5, volume.deletion_unknown and nothing begun on web2", result.Class, codes(result.Result), outcomes(result.Result))
			}
			if got := strings.Count(a.boundaries(web1), "VolumeRemove"); got != 1 || strings.Contains(a.boundaries(web2), "VolumeRemove") {
				t.Errorf("requests: got %d deletions on web1 and the boundaries %q of web2, want one and none", got, a.boundaries(web2))
			}
			if got := w.volumes(web2); got != jobsVolume+","+pgdataVolume || !strings.Contains(w.volumes(web1), pgdataVolume) {
				t.Errorf("volumes: got %q on web1 and %q on web2, want the second of web1 and both of web2", w.volumes(web1), got)
			}
			message := messageOf(result.Result)
			for _, want := range []string{
				"on web1 not known: " + jobsVolume + ", kept: " + pgdataVolume + "; on web2 kept: " + jobsVolume + ", " + pgdataVolume,
				"create no volume of this name before the command was run again and answered",
				"[starshift volume remove jobs]", "[starshift volume remove pgdata]",
			} {
				if !strings.Contains(message, want) {
					t.Errorf("error: got no %q in\n%s", want, message)
				}
			}
			for run, name := range []string{"jobs", "pgdata"} {
				if again, _ := w.volumeRemove(run+2, plain(), confirmed, []string{name}, nil); again.Class != exit.Success {
					t.Errorf("command of the error for %s: got the class %d with %s, want 0", name, again.Class, codes(again.Result))
				}
			}
			if left := w.volumes(web1) + w.volumes(web2); left != "" {
				t.Errorf("volumes after the commands of the error: got %q, want none", left)
			}
		})
	}
}

// The exit class of a lost server follows the audit log and the requests:
// 4 before the first start entry, 1 when a start entry was written or may
// have been and no deletion was requested on any server, and 5 once one
// was requested. None of these losses leaves an outcome unknown, so the
// command with the same names completes the work.
//
// Cases DAT-040-6, DAT-040-7 and DAT-040-8.
//
// Spec: DAT-040, STA-025
func TestVolumeRemove_LostBeforeADeletion(t *testing.T) {
	t.Parallel()
	confirmed, names := []string{jobsVolume, pgdataVolume}, []string{"jobs", "pgdata"}
	world := func() *world {
		w := newWorld(t, shopJobs)
		for _, server := range []string{web1, web2} {
			w.volume(server, jobsVolume, createdBy(7))
			w.volume(server, pgdataVolume, createdBy(7))
		}
		return w
	}
	_, whole := world().volumeRemove(1, plain(), confirmed, names, nil)
	// The boundary of the start entry on web1.
	start := 1 + slices.Index(whole.calls[web1], "audit-append")
	for _, tt := range []struct {
		name, code, outcomes string
		boundary             int
		op                   string
		class                exit.Class
		observed             string
	}{
		{"before_the_start_entry", "server.lost/4@web1", "web1:not_started web2:not_started web3:unchanged", start - 1, "ContainerList", exit.Refused, "nothing was changed"},
		{"at_the_start_entry", "audit.start_failed/1@web1", "web1:not_started web2:not_started web3:unchanged", start, "audit-append", exit.Failed, "nothing was changed"},
		{"before_the_first_deletion", "server.lost/1@web1", "web1:failed web2:not_started web3:unchanged", start + 1, "VolumeInspect", exit.Failed, "nothing was deleted"},
		{"before_the_second_deletion", "server.lost/5@web1", "web1:partial web2:not_started web3:unchanged", start + 3, "VolumeInspect", exit.Partial, "on web1 deleted: " + jobsVolume + ", kept: " + pgdataVolume},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := whole.calls[web1][tt.boundary-1]; got != tt.op {
				t.Fatalf("boundary %d of web1: got %s, want %s", tt.boundary, got, tt.op)
			}
			w := world()
			result, _ := w.volumeRemove(1, at(fault.LostBefore, web1, tt.boundary), confirmed, names, nil)
			if result.Class != tt.class || codes(result.Result) != tt.code || outcomes(result.Result) != tt.outcomes {
				t.Fatalf("got the class %d with %s and %s, want %d, %s and %s", result.Class, codes(result.Result), outcomes(result.Result), tt.class, tt.code, tt.outcomes)
			}
			if message := messageOf(result.Result); !strings.Contains(message, tt.observed) || strings.Contains(message, "create no volume") {
				t.Errorf("error: got\n%s\nwant %q and no warning, since every outcome is known", message, tt.observed)
			}
			if again, _ := w.volumeRemove(2, plain(), confirmed, names, nil); again.Class != exit.Success || w.volumes(web1)+w.volumes(web2) != "" {
				t.Errorf("the command again: got the class %d with %s, want 0 and no volume left", again.Class, codes(again.Result))
			}
		})
	}
}

// refusingEngine is an engine that answers the deletion of one volume with a
// refusal: a container that uses it appeared after the checks.
type refusingEngine struct {
	engine.Engine
	volume string
	err    error
}

func (e *refusingEngine) VolumeRemove(ctx context.Context, name string) error {
	if name == e.volume {
		return e.err
	}
	return e.Engine.VolumeRemove(ctx, name)
}

// An engine that refuses a deletion ends the work. With nothing deleted
// the class is 1, and after another deletion 5. The error names the
// command with the names that are left, and that command completes the
// work once the cause is gone. An engine that fails on its way leaves the
// outcome unknown.
//
// Case DAT-040-9.
//
// Spec: DAT-040
func TestVolumeRemove_RefusedByTheEngine(t *testing.T) {
	t.Parallel()
	inUse := &engine.ConflictError{Reason: engine.ConflictInUse, Message: "volume is in use"}
	for _, tt := range []struct {
		name, volume string
		err          error
		class        exit.Class
		code         string
		outcomes     string
		next         string
		entry        string
	}{
		{"first_volume", jobsVolume, inUse, exit.Failed, "volume.deletion_failed/1@web1", "web1:failed web2:not_started web3:unchanged", "[starshift volume remove jobs pgdata]", "end::1"},
		{"second_volume", pgdataVolume, inUse, exit.Partial, "volume.deletion_failed/5@web1", "web1:partial web2:not_started web3:unchanged", "[starshift volume remove jobs pgdata]", "end:" + jobsVolume + ":5"},
		{"engine_that_fails", jobsVolume, &engine.ResponseError{Status: 500, Message: "unlinkat: input/output error"}, exit.Partial, "volume.deletion_unknown/5@web1", "web1:unknown web2:not_started web3:unchanged", "[starshift volume remove jobs]", "end::5"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopJobs)
			for _, name := range []string{web1, web2} {
				w.volume(name, jobsVolume, createdBy(7))
				w.volume(name, pgdataVolume, createdBy(7))
			}
			confirmed := []string{jobsVolume, pgdataVolume}
			result, _ := w.volumeRemove(1, plain(), confirmed, []string{"jobs", "pgdata"}, func(_ *VolumeRemoveRequest, reach fleet, _ *recorder) {
				link := reach.links[web1]
				link.Engine = &refusingEngine{Engine: link.Engine, volume: tt.volume, err: tt.err}
				reach.links[web1] = link
			})
			if result.Class != tt.class || codes(result.Result) != tt.code || outcomes(result.Result) != tt.outcomes {
				t.Fatalf("got the class %d with %s and %s, want %d, %s and %s", result.Class, codes(result.Result), outcomes(result.Result), tt.class, tt.code, tt.outcomes)
			}
			if message := messageOf(result.Result); !strings.Contains(message, tt.next) {
				t.Errorf("error: got no %q in\n%s", tt.next, message)
			}
			if got := w.volumeEntries(web1); !strings.HasSuffix(got, tt.entry) {
				t.Errorf("audit entries of web1: got %q, want them to end with %q", got, tt.entry)
			}
			if got := w.volumeEntries(web2); !strings.HasPrefix(got, "start:"+jobsVolume+"+"+pgdataVolume+" end::") {
				t.Errorf("audit entries of web2: got %q, want the end entry without a volume", got)
			}
			if again, _ := w.volumeRemove(2, plain(), confirmed, []string{"jobs", "pgdata"}, nil); again.Class != exit.Success || w.volumes(web1)+w.volumes(web2) != "" {
				t.Errorf("the command again: got the class %d with %s and the volumes %q, want 0 and none", again.Class, codes(again.Result), w.volumes(web1)+w.volumes(web2))
			}
		})
	}
}

// A lock that another operation holds on one server that holds a named
// volume refuses the command, and no server is changed.
//
// Spec: DAT-040, STA-009
func TestVolumeRemove_LockHeld(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shopJobs)
	w.volume(web1, jobsVolume, createdBy(7))
	w.volume(web2, jobsVolume, createdBy(7))
	w.busy = map[string]bool{web2: true}
	hold := w.servers[web2].Files().Hold(t, w.namespace.Lock(), operationOf(9))
	result, _ := w.volumeRemove(1, plain(), nil, []string{"jobs"}, nil)
	if result.Class != exit.Refused || !strings.Contains(codes(result.Result), "lock.held/4@web2") || w.volumes(web1) != jobsVolume || w.entries(web1, 1) != "" {
		t.Errorf("got the class %d with %s, the volumes %q and the entries %q, want 4, lock.held and nothing done", result.Class, codes(result.Result), w.volumes(web1), w.entries(web1, 1))
	}
	if err := hold.Release(); err != nil {
		t.Fatalf("release the lock of the other operation: got %v, want no error", err)
	}
}
