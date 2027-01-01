package pruning

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

func namespace(t *testing.T) state.Namespace {
	t.Helper()
	n, err := state.NewNamespace("myapp", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return n
}

// release returns the identifier of the release with a number, and image
// the image that its records name.
func release(n int) string { return fmt.Sprintf("202612%02d-120000-0000000%d", n, n) }

func image(n int) string {
	return fmt.Sprintf("registry.example.com/shop@sha256:%064d", n)
}

// container returns a container of web, created for the release
// with a number.
func container(name string, n int, labels ...string) engine.ContainerSummary {
	c := engine.ContainerSummary{ID: "id-" + name, Name: "myapp-production-" + name, Image: image(n), State: engine.StateExited, Labels: map[string]string{
		deploy.LabelProject: "myapp", deploy.LabelEnvironment: "production", deploy.LabelService: "web", deploy.LabelRelease: release(n),
	}}
	for i := 0; i+1 < len(labels); i += 2 {
		c.Labels[labels[i]] = labels[i+1]
	}
	return c
}

// service returns the application service web with the release 9, whose record names the first
// container.
func service(containers ...engine.ContainerSummary) deploy.Surveyed {
	s := deploy.Surveyed{Name: "web", File: "services/web.json", Record: &state.Service{Service: "web", Wanted: state.WantedRunning, Release: release(9)}}
	for at, c := range containers {
		role := deploy.RoleLeftover
		if at == 0 {
			role = deploy.RoleCurrent
			s.Record.Container = &state.Container{ID: c.ID, Name: c.Name}
		}
		s.Containers = append(s.Containers, deploy.Held{ContainerSummary: c, Role: role})
	}
	return s
}

// records returns the succeeded release records with the numbers 1 to n,
// the newest first, each of which names the image of its number for web.
func records(n int) deploy.History {
	var h deploy.History
	for i := n; i > 0; i-- {
		h.Records = append(h.Records, state.Release{
			Seq: uint64(i), Release: release(i), Status: state.StatusSucceeded, Scope: state.Scope{All: true},
			Services: map[string]state.ReleaseService{"web": {Image: image(i)}},
		})
	}
	return h
}

// nine is a server with nine succeeded releases, of which the newest is
// current: with five releases kept, the records 1 to 3 are beyond the
// retention.
func nine() Observed {
	current := container("web-r9-aaaa", 9)
	return Observed{
		Server: "web1", ImageStore: true, History: records(9), Containers: []engine.ContainerSummary{current},
		Survey: deploy.Survey{Services: []deploy.Surveyed{service(current)}},
	}
}

func compute(t *testing.T, observed Observed) Server {
	t.Helper()
	return Compute(namespace(t), deploy.Retention{Releases: 5}, observed)
}

// short describes objects in one line: the kind of each, and the number
// of its release or its name.
func short(objects []Object) string {
	var parts []string
	for _, o := range objects {
		name := strings.TrimPrefix(o.ID, "id-")
		if o.Kind == KindRecord || o.Kind == KindImage || o.Kind == KindGate {
			name = "?" + o.Name
			for n := 1; n < 10; n++ {
				if strings.Contains(o.Name, release(n)) || o.Name == image(n) {
					name = fmt.Sprint(n)
				}
			}
		}
		if name == "" {
			name = o.Name
		}
		parts = append(parts, string(o.Kind)+":"+name)
	}
	return strings.Join(parts, " ")
}

// reason returns the reason for which the list keeps an object whose line
// holds the text.
func reason(s Server, text string) string {
	for _, kept := range s.Kept {
		if strings.Contains(kept.Object.Line(), text) {
			return kept.Reason
		}
	}
	return ""
}

const oldest = "image:1 image:2 image:3 release_record:1 release_record:2 release_record:3"

// Beyond the retention the records and the images that only they name are
// listed, each image before its record. What protects an image or a
// record keeps it: a container of any project, a record that stays, the
// record of a stateful service, a record of another project, a file that
// cannot be read and could name it, and an engine without the containerd
// image store.
//
// Cases OPR-036-1, OPR-036-6, OPR-036-7, OPR-037-1 and OPR-037-3.
//
// Spec: OPR-036, OPR-037, OPR-031, IMG-043, IMG-044, REL-008
func TestCompute_RecordsAndImages(t *testing.T) {
	t.Parallel()
	const noImage = "release_record:1 release_record:2 release_record:3"
	tests := []struct {
		name   string
		change func(o *Observed)
		want   string
		// kept is a part of the line of a kept object, and why a part of
		// its reason.
		kept, why string
	}{
		{name: "beyond_the_retention", change: func(*Observed) {}, want: oldest},
		{
			name: "container_of_another_project", kept: image(2), why: "in use by the container other",
			change: func(o *Observed) {
				o.Containers = append(o.Containers, engine.ContainerSummary{ID: "other", Name: "other", Image: "mirror.example.com/shop@" + strings.Split(image(2), "@")[1], State: engine.StateExited})
			},
			want: "image:1 image:3 " + noImage,
		},
		{
			name: "record_that_stays", want: "image:1 image:3 " + noImage,
			change: func(o *Observed) {
				o.History.Records[0].Services["web"] = state.ReleaseService{Image: image(2)}
			},
		},
		{
			name: "pending_record", want: "image:2 image:3 release_record:2 release_record:3",
			change: func(o *Observed) { o.History.Records[8].Status = state.StatusPending },
		},
		{
			name: "displaced_definition_of_a_stateful_service", want: "image:1 image:3 " + noImage,
			change: func(o *Observed) {
				o.Survey.Services = append(o.Survey.Services, deploy.Surveyed{Name: "db", Stateful: true, Definition: &state.Stateful{
					Wanted: state.WantedRunning, Current: state.Definition{Image: image(9)}, Previous: &state.Definition{Image: image(2)},
				}})
			},
		},
		{
			name: "record_of_another_environment", kept: image(3), why: "a record of myapp/staging names it", want: "image:1 image:2 " + noImage,
			change: func(o *Observed) {
				o.Elsewhere.Images = map[string]string{strings.Split(image(3), "@")[1]: "myapp/staging"}
			},
		},
		{
			name: "unreadable_record_of_another_environment", kept: image(1), why: "projects/x cannot be read", want: noImage,
			change: func(o *Observed) { o.Elsewhere.Unreadable = []string{"projects/x"} },
		},
		{
			name: "older_record_of_a_later_format", kept: "releases/0", why: "the format 2", want: noImage,
			change: func(o *Observed) {
				o.History.Uncounted = []deploy.Uncounted{{File: "releases/0", Reason: deploy.UncountedFormat, Detail: "the record has the format 2"}}
			},
		},
		{
			name: "engine_without_the_image_store", kept: image(1), why: "containerd image store", want: noImage,
			change: func(o *Observed) { o.ImageStore = false },
		},
		{
			name: "image_that_the_server_does_not_hold", want: "image:1 image:2 " + noImage,
			change: func(o *Observed) { o.Absent = map[string]bool{image(3): true} },
		},
		{
			name: "release_of_a_container_that_stays", want: "image:1 image:3 release_record:1 release_record:3",
			change: func(o *Observed) {
				running := container("web-task-1", 2, deploy.LabelRun, "1", deploy.LabelTask, "report")
				running.State = engine.StateRunning
				o.Survey.Tasks = append(o.Survey.Tasks, running)
			},
		},
		{
			name: "service_record_that_cannot_be_read", kept: release(1), why: "services/worker.json cannot be read", want: "",
			change: func(o *Observed) {
				o.Survey.Services = append(o.Survey.Services, deploy.Surveyed{Name: "worker", File: "services/worker.json", Unreadable: &state.UnreadableError{}})
			},
		},
		{
			name: "records_that_cannot_be_read", want: oldest + " release_record:?releases/10 release_record:?releases/11 release_record:?releases/12",
			kept: "releases/notes", why: "the name is not that of a release record",
			change: func(o *Observed) {
				o.History.Uncounted = []deploy.Uncounted{
					{File: "releases/10", Reason: deploy.UncountedUnparsable},
					{File: "releases/11", Reason: deploy.UncountedMismatch},
					{File: "releases/12", Reason: deploy.UncountedTooLarge},
					{File: "releases/notes", Reason: deploy.UncountedName, Detail: "the name is not that of a release record"},
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			observed := nine()
			tt.change(&observed)
			list := compute(t, observed)
			if got := short(list.Candidates); got != tt.want {
				t.Errorf("candidates: got %q, want %q", got, tt.want)
			}
			if got := reason(list, tt.kept); tt.kept != "" && !strings.Contains(got, tt.why) {
				t.Errorf("reason for %q: got %q among %+v, want %q", tt.kept, got, list.Kept, tt.why)
			}
		})
	}
}

// The gate of a release goes with its last release record, and one whose
// record is gone already goes too. It stays while a record of the release
// stays, also one that cannot be read, while the outcome of an entry is
// not known, while the gate itself cannot be read, and while a record of a
// service that could name the release cannot be read.
//
// Case OPR-036-11.
//
// Spec: OPR-036, HKS-015, STA-005
func TestCompute_Gates(t *testing.T) {
	t.Parallel()
	n := namespace(t)
	file := func(number int) string {
		name, err := n.ReleaseGateFile(release(number))
		if err != nil {
			t.Fatalf("ReleaseGateFile: got %v, want no error", err)
		}
		return name
	}
	tests := []struct {
		name   string
		number int
		entry  string
		change func(o *Observed)
		want   string
		// why is a part of the reason for which the gate is listed as kept.
		why string
	}{
		{name: "record_that_goes", number: 1, entry: state.EntryCompleted, want: "gate:1"},
		{name: "failed_entry", number: 1, entry: state.EntryFailed, want: "gate:1"},
		{name: "started_entry", number: 1, entry: state.EntryStarted, why: "the outcome of an entry is not known"},
		{name: "gate_that_cannot_be_read", number: 1, why: "it cannot be read"},
		{name: "record_that_stays", number: 5, entry: state.EntryCompleted},
		{name: "second_record_that_stays", number: 1, entry: state.EntryCompleted, change: func(o *Observed) {
			again := o.History.Records[8]
			again.Seq, again.Status = 10, state.StatusPending
			o.History.Records = append([]state.Release{again}, o.History.Records...)
		}},
		{name: "record_that_is_gone", number: 1, entry: state.EntryCompleted, want: "gate:1", change: func(o *Observed) {
			o.History.Records = o.History.Records[:8]
		}},
		{name: "record_of_a_later_format", number: 1, entry: state.EntryCompleted, change: func(o *Observed) {
			o.History.Records = o.History.Records[:8]
			o.History.Uncounted = []deploy.Uncounted{{File: "releases/1", Seq: 1, Release: release(1), Reason: deploy.UncountedFormat}}
		}},
		{name: "unreadable_record_that_goes", number: 1, entry: state.EntryCompleted, want: "gate:1", change: func(o *Observed) {
			o.History.Records = o.History.Records[:8]
			o.History.Uncounted = []deploy.Uncounted{{File: "releases/1", Seq: 1, Release: release(1), Reason: deploy.UncountedUnparsable}}
		}},
		{name: "unreadable_record_of_a_service", number: 1, entry: state.EntryCompleted, why: "services/worker.json cannot be read", change: func(o *Observed) {
			o.History.Records = o.History.Records[:8]
			o.Survey.Services = append(o.Survey.Services, deploy.Surveyed{Name: "worker", File: "services/worker.json", Unreadable: &state.UnreadableError{}})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			observed := nine()
			gate := file(tt.number)
			observed.Gates = deploy.Gates{Files: []string{gate}, Read: map[string]state.Gate{}}
			if tt.entry == "" {
				observed.Gates.Unreadable = []string{gate}
			} else {
				observed.Gates.Read[gate] = state.Gate{Subject: release(tt.number), Entries: []state.GateEntry{{Name: "migrate", State: tt.entry}}}
			}
			if tt.change != nil {
				tt.change(&observed)
			}
			list := compute(t, observed)
			if got := short(list.Of(KindGate)); got != tt.want {
				t.Errorf("gates that go: got %q, want %q", got, tt.want)
			}
			if got := reason(list, gate); (tt.why == "") != (got == "") || !strings.Contains(got, tt.why) {
				t.Errorf("reason for which the gate stays: got %q, want %q", got, tt.why)
			}
		})
	}

	// A file whose name is not that of a gate stays, and no answer of the
	// operator settles it.
	foreign := nine()
	foreign.Gates = deploy.Gates{Files: []string{"hooks/notes"}, Read: map[string]state.Gate{}}
	stays := compute(t, foreign)
	if got := reason(stays, "hooks/notes"); got != "the name is not that of a gate" || len(stays.Of(KindGate)) != 0 || stays.Kept[len(stays.Kept)-1].Next != nil {
		t.Errorf("file with another name: got the reason %q among %+v, want it kept without a next command", got, stays.Kept)
	}

	// A record that stays after all keeps the gate of its release.
	observed := nine()
	observed.Gates = deploy.Gates{Files: []string{file(1)}, Read: map[string]state.Gate{file(1): {Subject: release(1)}}}
	list := compute(t, observed)
	if got := short(list.Without(list.Of(KindRecord)[0]).Of(KindGate)); got != "" {
		t.Errorf("gate of a record that stays: got %q, want none deleted", got)
	}
}

// The leftovers of a service are its containers that are not current.
// Which one is current is decided by the pointer file where the ingress
// has an entry for the service, and by the record otherwise. Where it is
// not known, and while the service is being replaced, every container
// stays.
//
// Cases OPR-036-5, OPR-037-2, SEC-023-1 and SEC-023-10.
//
// Spec: OPR-036, OPR-037, OPR-031, SEC-023
func TestCompute_Leftovers(t *testing.T) {
	t.Parallel()
	first, second := container("web-r9-aaaa", 9), container("web-r8-bbbb", 8)
	forwarding := func(entry deploy.Forwarded) deploy.Forwarding {
		return deploy.Forwarding{Services: map[string]deploy.Forwarded{"web": entry}}
	}
	stateful := func(change func(*state.Stateful)) deploy.Surveyed {
		s := deploy.Surveyed{Name: "web", Stateful: true, Definition: &state.Stateful{Wanted: state.WantedStopped, Container: &state.Container{ID: first.ID}}, Containers: []deploy.Held{
			{ContainerSummary: first, Role: deploy.RoleCurrent}, {ContainerSummary: second, Role: deploy.RoleLeftover},
		}}
		change(s.Definition)
		return s
	}
	tests := []struct {
		name       string
		service    deploy.Surveyed
		forwarding deploy.Forwarding
		want       string
		why        string
		next       []string
	}{
		{name: "record", service: service(first, second), want: "container:web-r8-bbbb"},
		{name: "pointer_file_against_the_record", service: service(first, second), forwarding: forwarding(deploy.Forwarded{Upstream: true, Alias: "web-r8-bbbb", Forwards: true}), want: "container:web-r9-aaaa"},
		{name: "entry_of_another_service", service: service(first, second), forwarding: deploy.Forwarding{Services: map[string]deploy.Forwarded{"api": {Upstream: true, Alias: "x"}}}, want: "container:web-r8-bbbb"},
		{name: "pointer_file_that_is_missing", service: service(first, second), forwarding: forwarding(deploy.Forwarded{Upstream: true, Problem: "the pointer file is missing"}), why: "the pointer file is missing", next: []string{"starshift recover"}},
		{name: "ingress_of_unknown_outcome", service: service(first, second), forwarding: deploy.Forwarding{Unknown: "the outcome is unknown"}, why: "the outcome is unknown", next: []string{"starshift recover"}},
		{name: "ingress_of_unknown_outcome_and_one_container", service: service(first), forwarding: deploy.Forwarding{Unknown: "the outcome is unknown"}},
		{
			name: "mark_of_the_record", why: "being replaced", next: []string{"starshift deploy", "starshift rollback", "starshift recover"},
			service: func() deploy.Surveyed {
				s := service(first, second)
				s.Record.Replacing, s.Record.Container = true, nil
				s.Containers[0].Role = deploy.RoleLeftover
				return s
			}(),
		},
		{name: "mark_of_the_entry", service: service(first, second), forwarding: forwarding(deploy.Forwarded{Replacing: true}), why: "being replaced", next: []string{"starshift deploy", "starshift rollback", "starshift recover"}},
		{
			name: "removal_that_did_not_end", want: "container:web-r9-aaaa",
			service: func() deploy.Surveyed {
				s := service(first)
				s.Record.Wanted, s.Record.Container = state.WantedRemoved, nil
				s.Containers[0].Role = deploy.RoleLeftover
				return s
			}(),
		},
		{
			// A deployment that changes the definition of a service that is
			// stopped on purpose takes the kept container out of the entry
			// before it removes it (design, sections 4.2 and 5.6). When it
			// dies between the two, the entry has no upstream and no mark,
			// and the record still names the container. The entry decides:
			// the service has no current container, and the former one goes.
			name: "kept_container_that_was_taken_out", want: "container:web-r9-aaaa",
			service: func() deploy.Surveyed {
				s := service(first)
				s.Record.Wanted = state.WantedStopped
				return s
			}(),
			forwarding: forwarding(deploy.Forwarded{}),
		},
		{name: "stateful_service_stopped_on_purpose", service: stateful(func(*state.Stateful) {}), want: "container:web-r8-bbbb"},
		{name: "update_of_a_stateful_service", service: stateful(func(s *state.Stateful) { s.Updating = true }), why: "being replaced", next: []string{"starshift service update web"}},
		{name: "update_with_a_displaced_definition", service: stateful(func(s *state.Stateful) { s.Earlier = &state.Definition{} }), why: "being replaced", next: []string{"starshift service update web"}},
		{name: "no_record", service: deploy.Surveyed{Name: "web", Containers: []deploy.Held{{ContainerSummary: first, Role: deploy.RoleUnaccounted}}}, why: "no record"},
		{name: "record_that_cannot_be_read", service: deploy.Surveyed{Name: "web", Unreadable: &state.UnreadableError{}, Containers: []deploy.Held{{ContainerSummary: first, Role: deploy.RoleUnaccounted}}}, why: "cannot be read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			list := compute(t, Observed{ImageStore: true, Survey: deploy.Survey{Services: []deploy.Surveyed{tt.service}}, Forwarding: tt.forwarding})
			if got := short(list.Candidates); got != tt.want {
				t.Errorf("candidates: got %q, want %q", got, tt.want)
			}
			if tt.why == "" {
				if len(list.Kept) != 0 {
					t.Errorf("kept: got %+v, want nothing that needs a reason", list.Kept)
				}
				return
			}
			if len(list.Kept) != 1 || !strings.Contains(list.Kept[0].Reason, tt.why) || !slices.Equal(list.Kept[0].Next, tt.next) {
				t.Errorf("kept: got %+v, want one object with the reason %q and the commands %q", list.Kept, tt.why, tt.next)
			}
		})
	}
}

// The command that settles an interrupted rollback names its release.
//
// Spec: OPR-036, OPR-004
func TestCompute_InterruptedRollback(t *testing.T) {
	t.Parallel()
	observed := nine()
	observed.Survey.Services[0].Record.Replacing = true
	observed.History.Records[0].Status, observed.History.Records[0].Kind = state.StatusPending, state.ReleaseRollback
	list := compute(t, observed)
	if len(list.Kept) != 1 || list.Kept[0].Next[0] != "starshift rollback "+release(9) {
		t.Errorf("kept: got %+v, want the rollback to %s first", list.Kept, release(9))
	}
}

// Only a task container that has exited and carries every label of a task
// is listed, and the tails beyond 20 containers.
//
// Spec: OPR-036, OPR-037, OPR-031, OPR-028
func TestCompute_TasksAndTails(t *testing.T) {
	t.Parallel()
	task := func(name string, s engine.State) engine.ContainerSummary {
		c := container(name, 9, deploy.LabelRun, name, deploy.LabelTask, "report")
		c.State = s
		return c
	}
	unnamed := container("unnamed", 9, deploy.LabelRun, "1")
	observed := Observed{Survey: deploy.Survey{
		Tasks:       []engine.ContainerSummary{task("done", engine.StateExited), task("busy", engine.StateRunning), task("new", engine.StateCreated), unnamed},
		Unaccounted: []engine.ContainerSummary{{ID: "id-stray", Name: "stray"}},
	}}
	for n := range 22 {
		observed.Survey.Tails = append(observed.Survey.Tails, deploy.KeptTail{File: fmt.Sprintf("logs/202612%02dT120000Z-web-%012d.log", 28-n, n)})
	}
	list := compute(t, observed)
	want := "container:done log_tail:logs/20261207T120000Z-web-000000000021.log log_tail:logs/20261208T120000Z-web-000000000020.log"
	if got := short(list.Candidates); got != want {
		t.Errorf("candidates: got %q, want %q", got, want)
	}
	for name, why := range map[string]string{"busy": "not exited", "new": "not exited", "unnamed": "not the labels of a task", "stray": "no label of a service"} {
		if got := reason(list, name); !strings.Contains(got, why) {
			t.Errorf("reason for %s: got %q, want %q", name, got, why)
		}
	}
}

// A container that the record or the pointer file of any service names as
// its current one stays, whatever labels it carries, and so does one of a
// service that is being replaced. Nothing is taken for an exited task
// while it is not known which containers are current.
//
// Spec: OPR-037, OPR-036, OPR-031
func TestCompute_CurrentContainerWithOtherLabels(t *testing.T) {
	t.Parallel()
	task := container("web-r9-aaaa", 9, deploy.LabelRun, "1", deploy.LabelTask, "report")
	named := &state.Container{ID: task.ID, Name: task.Name}
	application := func(record state.Service) deploy.Surveyed {
		record.Release = release(9)
		return deploy.Surveyed{Name: "api", File: "services/api.json", Record: &record}
	}
	stateful := func(definition state.Stateful) deploy.Surveyed {
		return deploy.Surveyed{Name: "db", Stateful: true, Definition: &definition}
	}
	leftover := container("web-r8-bbbb", 8)
	mislabelled := service(container("web-r9-cccc", 9), leftover)
	tests := []struct {
		name     string
		observed Observed
		why      string
	}{
		{name: "application_service", observed: Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{application(state.Service{Wanted: state.WantedStopped, Container: named})}}}, why: "current container of the service api"},
		{name: "stateful_service", observed: Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{stateful(state.Stateful{Wanted: state.WantedStopped, Container: named})}}}, why: "current container of the service db"},
		{name: "stateful_service_with_an_open_update", observed: Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{stateful(state.Stateful{Updating: true, Container: named})}}}, why: "current container of the service db"},
		{name: "pointer_file", observed: Observed{Forwarding: deploy.Forwarding{Services: map[string]deploy.Forwarded{"api": {Upstream: true, Alias: "web-r9-aaaa"}}}}, why: "current container of the service api"},
		{name: "service_that_is_being_replaced", observed: Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{{Name: "web", Record: &state.Service{Replacing: true, Release: release(9)}}}}}, why: "the service web is being replaced"},
		{name: "record_that_cannot_be_read", observed: Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{{Name: "api", File: "services/api.json", Unreadable: &state.UnreadableError{}}}}}, why: "services/api.json cannot be read"},
		{name: "pointer_file_that_is_missing", observed: Observed{Forwarding: deploy.Forwarding{Services: map[string]deploy.Forwarded{"api": {Upstream: true, Problem: "the pointer file is missing"}}}}, why: "the pointer file is missing"},
		{name: "ingress_of_unknown_outcome", observed: Observed{Forwarding: deploy.Forwarding{Unknown: "the outcome is unknown"}}, why: "the outcome is unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.observed.Survey.Tasks = []engine.ContainerSummary{task}
			list := compute(t, tt.observed)
			if got := short(list.Candidates); got != "" || len(list.Tasks()) != 0 {
				t.Errorf("candidates: got %q, want none", got)
			}
			if got := reason(list, task.Name); !strings.Contains(got, tt.why) {
				t.Errorf("reason: got %q, want %q", got, tt.why)
			}
		})
	}
	t.Run("leftover_that_another_service_names", func(t *testing.T) {
		t.Parallel()
		list := compute(t, Observed{Survey: deploy.Survey{Services: []deploy.Surveyed{
			application(state.Service{Wanted: state.WantedStopped, Container: &state.Container{ID: leftover.ID}}), mislabelled,
		}}})
		if got := short(list.Candidates); got != "" || len(list.Leftovers()) != 0 || !strings.Contains(reason(list, leftover.Name), "current container of the service api") {
			t.Errorf("list: got the candidates %q and %+v kept, want the container kept as the current one of api", got, list.Kept)
		}
	})
}

// An object that is not deleted keeps what it names: a container the
// record and the images of its release, and a record its images.
//
// Spec: OPR-036, IMG-043
func TestServer_Without(t *testing.T) {
	t.Parallel()
	observed := nine()
	leftover := container("web-r2-cccc", 2)
	observed.Survey.Services[0].Containers = append(observed.Survey.Services[0].Containers, deploy.Held{ContainerSummary: leftover, Role: deploy.RoleLeftover})
	observed.Containers = append(observed.Containers, leftover)
	list := compute(t, observed)
	if got, want := short(list.Candidates), "container:web-r2-cccc "+oldest; got != want {
		t.Fatalf("candidates: got %q, want %q", got, want)
	}
	if got, want := short(list.Without(list.Candidates[0]).Candidates), "image:1 image:3 release_record:1 release_record:3"; got != want {
		t.Errorf("without the container: got %q, want %q", got, want)
	}
	if got := list.Without(list.Candidates[0]).Leftovers(); len(got) != 0 {
		t.Errorf("leftovers without the container: got %+v, want none", got)
	}
	if got, want := short(list.Without(list.Of(KindRecord)[0]).Of(KindImage)), "image:2 image:3"; got != want {
		t.Errorf("images without the first record: got %q, want %q", got, want)
	}
	if got, want := short(list.Naming(list.Of(KindImage)[2])), "release_record:3"; got != want {
		t.Errorf("records that name the third image: got %q, want %q", got, want)
	}
}

// After the confirmation only what both lists hold is deleted: an object
// that appeared since stays with what it names.
//
// Spec: OPR-036
func TestConfirmed(t *testing.T) {
	t.Parallel()
	before, after := nine(), nine()
	before.History.Records = before.History.Records[:8] // without the record 1
	shown := List{Servers: []Server{compute(t, before)}}
	under := List{Servers: []Server{compute(t, after)}}
	confirmed, further := Confirmed(shown, under)
	if got, want := short(confirmed.Servers[0].Candidates), "image:2 image:3 release_record:2 release_record:3"; got != want || further != 2 {
		t.Errorf("confirmed: got %q with %d further objects, want %q and 2", got, further, want)
	}
	// What is gone since is not deleted either.
	if confirmed, further = Confirmed(under, shown); short(confirmed.Servers[0].Candidates) != "image:2 image:3 release_record:2 release_record:3" || further != 0 {
		t.Errorf("confirmed: got %q with %d further objects, want what is left and none", short(confirmed.Servers[0].Candidates), further)
	}
}
