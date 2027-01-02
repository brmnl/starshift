package removal

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// The names and the references of the tests.
const (
	release  = "20261229-143015-3f9a1c2b"
	appImage = "registry.example.com/shop@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	dbImage  = "registry.example.com/postgres@sha256:2222222222222222222222222222222222222222222222222222222222222222"
)

func namespace(t *testing.T) state.Namespace {
	t.Helper()
	n, err := state.NewNamespace("myapp", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return n
}

// labelled returns the labels of a container of the project and
// environment, with further labels as pairs.
func labelled(pairs ...string) map[string]string {
	labels := map[string]string{deploy.LabelProject: "myapp", deploy.LabelEnvironment: "production"}
	for i := 0; i+1 < len(pairs); i += 2 {
		labels[pairs[i]] = pairs[i+1]
	}
	return labels
}

// held returns a container of a service with a role.
func held(name, service string, role deploy.Role, running engine.State, mounts ...engine.Mount) deploy.Held {
	return deploy.Held{Role: role, ContainerSummary: engine.ContainerSummary{
		ID: "id-" + name, Name: name, Image: appImage, State: running, Labels: labelled(deploy.LabelService, service), Mounts: mounts,
	}}
}

// recorded returns an application service with a record and containers.
func recorded(name string, containers ...deploy.Held) deploy.Surveyed {
	return deploy.Surveyed{
		Name: name, File: "projects/myapp/production/services/" + name + ".json",
		Record: &state.Service{Service: name, Wanted: state.WantedRunning}, Containers: containers,
	}
}

// history returns the release records of a server: one record whose
// services run the image of the application.
func history(services ...string) deploy.History {
	record := state.Release{Seq: 1, Release: release, Status: state.StatusSucceeded, Services: map[string]state.ReleaseService{}}
	for _, service := range services {
		record.Services[service] = state.ReleaseService{Image: appImage}
	}
	return deploy.History{Records: []state.Release{record}}
}

// lines returns the removed objects of a server, one for each.
func lines(s Server) []string {
	var all []string
	for _, object := range s.Removed {
		all = append(all, object.Line())
	}
	return all
}

// keptLines returns the kept objects of a server, one line for each.
func keptLines(s Server) []string {
	var all []string
	for _, kept := range s.Kept {
		all = append(all, kept.Line())
	}
	return all
}

// contains fails the test unless one of the lines holds every part.
func contains(t *testing.T, what string, all []string, parts ...string) {
	t.Helper()
	found := slices.ContainsFunc(all, func(line string) bool {
		for _, part := range parts {
			if !strings.Contains(line, part) {
				return false
			}
		}
		return true
	})
	if !found {
		t.Errorf("%s: got %q, want a line with %q", what, all, parts)
	}
}

// The plan of the project scope deletes the containers of every
// application service with its record, the task containers, the network,
// the images that the release records name and the files of the state,
// the release records last. It keeps every volume, names the command
// that removes a managed one, and lists a container without the labels
// and one that is not accounted for.
//
// Spec: OPR-030, OPR-031, OPR-032, OPR-034
func TestCompute_ProjectScope(t *testing.T) {
	t.Parallel()
	uploads := engine.Mount{Type: engine.MountVolume, Source: "myapp-production-uploads", Target: "/uploads"}
	media := engine.Mount{Type: engine.MountVolume, Source: "shared-media", Target: "/media"}
	cache := engine.Mount{Type: engine.MountVolume, Source: "5f0c", Target: "/cache"}
	source := engine.Mount{Type: engine.MountBind, Source: "/srv/legal", Target: "/legal"}
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning, uploads, media, cache, source)
	leftover := held("myapp-production-web-r1-x9k3", "web", deploy.RoleLeftover, engine.StateExited)
	task := engine.ContainerSummary{
		ID: "id-task", Name: "myapp-production-web-task-0123456789ab", State: engine.StateExited,
		Labels: labelled(deploy.LabelService, "web", deploy.LabelTask, "report", deploy.LabelRun, "0123456789ab"),
	}
	byHand := engine.ContainerSummary{ID: "id-hand", Name: "scratch", State: engine.StateRunning, Labels: labelled()}
	debug := engine.ContainerSummary{ID: "id-debug", Name: "myapp-production-web-debug", State: engine.StateRunning, Image: "debian"}
	observed := Observed{
		Server: "web-1",
		Survey: deploy.Survey{
			Services:    []deploy.Surveyed{recorded("web", web, leftover), recorded("worker")},
			Tasks:       []engine.ContainerSummary{task},
			Unaccounted: []engine.ContainerSummary{byHand},
			Tails:       []deploy.KeptTail{{File: "projects/myapp/production/logs/20261229T100000Z-web-aaaaaaaaaaaa.log", Service: "web", Time: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}},
		},
		History:    history("web", "worker"),
		Gates:      []string{"projects/myapp/production/hooks/" + release + ".json"},
		Containers: []engine.ContainerSummary{web.ContainerSummary, leftover.ContainerSummary, task, byHand, debug},
		Networks:   []engine.Network{{ID: "net-1", Name: "myapp-production-default"}},
		Volumes: []engine.Volume{
			{Name: "myapp-production-uploads", Labels: labelled()},
			{Name: "shared-media"},
			{Name: "5f0c", Labels: map[string]string{anonymousLabel: ""}},
		},
		ImageStore: true,
	}
	plan := Compute(Request{Namespace: namespace(t), Order: []string{"worker", "web"}}, []Observed{observed})
	server, found := plan.Server("web-1")
	if !found || plan.Empty() || plan.ServiceScope {
		t.Fatalf("plan: got %+v, want the plan of web-1 in the project scope", plan)
	}
	want := []string{
		"state projects/myapp/production/services/worker.json (worker, service record)",
		"container myapp-production-web-r1-k7q2 (web, current container)",
		"container myapp-production-web-r1-x9k3 (web, leftover)",
		"state projects/myapp/production/services/web.json (web, service record)",
		"container myapp-production-web-task-0123456789ab (web, task container)",
		"network myapp-production-default",
		"image " + appImage,
		"state projects/myapp/production/hooks/" + release + ".json (gate of hook entries)",
		"state projects/myapp/production/logs/20261229T100000Z-web-aaaaaaaaaaaa.log (web, kept log tail)",
		"state projects/myapp/production/releases/1-" + release + ".json (release record)",
		"directory projects/myapp/production (directory of the state of the project and environment, with everything in it, the holder, eviction and freeze files of the lock included)",
	}
	if got := lines(server); !slices.Equal(got, want) {
		t.Errorf("removed:\n got %q\nwant %q", got, want)
	}
	kept := keptLines(server)
	contains(t, "lock files", kept, "directory locks/myapp/production (directory of the lock files, with its two empty lock files): "+ReasonLock)
	for _, line := range kept {
		if strings.Contains(line, "projects/myapp/production") {
			t.Errorf("kept: got %q, want nothing of the directory of the state kept", line)
		}
	}
	if got := server.Directory(); got != "projects/myapp/production" {
		t.Errorf("directory: got %q, want the directory of the project and environment", got)
	}
	contains(t, "managed volume", kept, "volume myapp-production-uploads: volume", "removed by starshift volume remove")
	contains(t, "external volume", kept, "volume shared-media: external volume")
	contains(t, "bind mount", kept, "directory /srv/legal: bind-mounted directory")
	contains(t, "container without the labels", kept, "myapp-production-web-debug", ReasonNotManaged)
	contains(t, "container that is not accounted for", kept, "container scratch", ReasonNoService)
	contains(t, "audit log", kept, "audit.jsonl", ReasonAudit)
	for _, line := range kept {
		if strings.Contains(line, "5f0c") {
			t.Errorf("kept: got the anonymous volume in %q, want it to go with its container", line)
		}
	}
	if !slices.Equal(server.Effect, []string{"web"}) || server.Present {
		t.Errorf("effect: got %q and present %t, want the service web alone and a project that is gone", server.Effect, server.Present)
	}
	if got := server.Services(); !slices.Equal(got, []string{"worker", "web"}) {
		t.Errorf("services in their order: got %q, want worker before web", got)
	}
	if got := server.Files(); len(got) != 3 || !strings.Contains(got[2], "/releases/") {
		t.Errorf("files of the state: got %q, want the release record last", got)
	}
	text := plan.Text()
	for _, part := range []string{"project myapp, environment production, on 1 server: web-1", "Scope: the project and environment", "  Removed:", "  Kept:", "  Effect:", "the service web stops"} {
		if !strings.Contains(text, part) {
			t.Errorf("text of the plan: got %q, want %q in it", text, part)
		}
	}
	if got, want := plan.Question(), "Remove this from the project myapp, environment production, on 1 server?"; got != want {
		t.Errorf("question: got %q, want %q", got, want)
	}
}

// The directory of the state of the project and environment is deleted
// where it exists, also when nothing else of the project and environment
// is left on the server: a removal that ended part of the way leaves it.
// Where it does not exist and nothing else is left, the plan deletes
// nothing.
//
// Spec: OPR-030, OPR-035, STA-006
func TestCompute_DirectoryOfTheState(t *testing.T) {
	t.Parallel()
	for _, exists := range []bool{true, false} {
		plan := Compute(Request{Namespace: namespace(t)}, []Observed{{Server: "web-1", Directory: exists, ImageStore: true}})
		server := plan.Servers[0]
		if got := lines(server); exists != slices.Equal(got, []string{"directory projects/myapp/production (directory of the state of the project and environment, with everything in it, the holder, eviction and freeze files of the lock included)"}) {
			t.Errorf("removed with a directory that exists (%t): got %q", exists, got)
		}
		if plan.Empty() == exists {
			t.Errorf("empty with a directory that exists (%t): got %t, want %t", exists, plan.Empty(), !exists)
		}
	}
	// The stateful service keeps the directory, whether it exists or not.
	db := deploy.Surveyed{Name: "db", Stateful: true, File: "projects/myapp/production/stateful/db.json", Definition: &state.Stateful{Service: "db"}}
	plan := Compute(Request{Namespace: namespace(t)}, []Observed{{Server: "web-1", Directory: true, Survey: deploy.Survey{Services: []deploy.Surveyed{db}}}})
	if server := plan.Servers[0]; server.Directory() != "" || !plan.Empty() {
		t.Errorf("plan with a stateful service: got the directory %q and the removed objects %q, want nothing deleted", server.Directory(), lines(server))
	}
}

// While a stateful service remains on a server, the project scope keeps
// it with its container and its record, and with them the networks, the
// images and the state of the project and environment. The plan names
// the command that removes the service.
//
// Spec: OPR-030, OPR-034, STA-006, DAT-039
func TestCompute_StatefulServiceThatIsNotNamed(t *testing.T) {
	t.Parallel()
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning)
	db := deploy.Surveyed{
		Name: "db", Stateful: true, File: "projects/myapp/production/stateful/db.json", Definition: &state.Stateful{Service: "db"},
		Containers: []deploy.Held{held("myapp-production-db", "db", deploy.RoleCurrent, engine.StateRunning, engine.Mount{Type: engine.MountVolume, Source: "myapp-production-pgdata"})},
	}
	observed := Observed{
		Server:     "web-1",
		Survey:     deploy.Survey{Services: []deploy.Surveyed{db, recorded("web", web)}},
		History:    history("web"),
		Networks:   []engine.Network{{ID: "net-1", Name: "myapp-production-default"}},
		Volumes:    []engine.Volume{{Name: "myapp-production-pgdata", Labels: labelled()}},
		ImageStore: true,
	}
	plan := Compute(Request{Namespace: namespace(t)}, []Observed{observed})
	server := plan.Servers[0]
	want := []string{
		"container myapp-production-web-r1-k7q2 (web, current container)",
		"state projects/myapp/production/services/web.json (web, service record)",
	}
	if got := lines(server); !slices.Equal(got, want) {
		t.Errorf("removed:\n got %q\nwant %q", got, want)
	}
	kept := keptLines(server)
	contains(t, "stateful service", kept, "service db", ReasonStateful, "removed by starshift remove --stateful db")
	contains(t, "volume", kept, "volume myapp-production-pgdata: volume")
	contains(t, "state", kept, "state projects/myapp/production", ReasonPresent)
	if !server.Present || len(server.Networks()) != 0 || len(server.Images()) != 0 || len(server.Files()) != 0 {
		t.Errorf("rest of the project: got present %t, the networks %v, the images %v and the files %v, want a project that stays with all of them", server.Present, server.Networks(), server.Images(), server.Files())
	}
	if !strings.Contains(strings.Join(server.Lines(), "\n"), "still present on this server") {
		t.Errorf("lines of the server: got %q, want the statement that the project and environment are still present", server.Lines())
	}
}

// statefulService returns a stateful service with a record, whose image
// no release record names, and its container.
func statefulService() deploy.Surveyed {
	return deploy.Surveyed{
		Name: "db", Stateful: true, File: "projects/myapp/production/stateful/db.json",
		Definition: &state.Stateful{Service: "db", Current: state.Definition{Image: "registry.example.com/postgres@sha256:2222222222222222222222222222222222222222222222222222222222222222"}},
		Containers: []deploy.Held{held("myapp-production-db", "db", deploy.RoleCurrent, engine.StateRunning, engine.Mount{Type: engine.MountVolume, Source: "myapp-production-pgdata"})},
	}
}

// A stateful service that the command line names is removed with its
// container and its record, in both scopes, and its volume stays. In the
// project scope nothing of the project and environment remains then
// beside what no command may delete; the image that no release record
// names is listed as kept. A pattern does not select a stateful service,
// and one whose record cannot be read stays with the state around it.
//
// Spec: OPR-030, OPR-031, OPR-032, OPR-034, DAT-039
func TestCompute_StatefulServiceThatIsNamed(t *testing.T) {
	t.Parallel()
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning)
	db := statefulService()
	observed := Observed{
		Server:     "web-1",
		Survey:     deploy.Survey{Services: []deploy.Surveyed{db, recorded("web", web)}},
		History:    history("web"),
		Networks:   []engine.Network{{ID: "net-1", Name: "myapp-production-default"}},
		Volumes:    []engine.Volume{{Name: "myapp-production-pgdata", Labels: labelled()}},
		Outside:    []engine.Container{{ID: db.Containers[0].ID, Name: "myapp-production-db", Networks: []engine.Attachment{{NetworkID: "net-1"}}}},
		ImageStore: true,
	}
	named := []Selected{{Name: "db", Named: true}}
	own := []string{"container myapp-production-db (db, current container)", "state projects/myapp/production/stateful/db.json (db, service record)"}

	t.Run("project_scope", func(t *testing.T) {
		t.Parallel()
		plan := Compute(Request{Namespace: namespace(t), Services: named, Order: []string{"web", "db"}}, []Observed{observed})
		server := plan.Servers[0]
		got := lines(server)
		if len(got) < 4 || !slices.Equal(got[2:4], own) || !server.Stateful("db") || server.Stateful("web") || server.Present {
			t.Errorf("removed: got %q with present %t, want web and then %q, and nothing that remains", got, server.Present, own)
		}
		if len(server.Networks()) != 1 || len(server.Files()) == 0 || !slices.Equal(server.Effect, []string{"web", "db"}) {
			t.Errorf("rest of the project: got the networks %v, the files %q and the effect %q, want the network and the state removed and both services stopped", server.Networks(), server.Files(), server.Effect)
		}
		if got := server.Directory(); got != "projects/myapp/production" {
			t.Errorf("directory of the state: got %q, want it deleted with everything in it", got)
		}
		contains(t, "volume", keptLines(server), "volume myapp-production-pgdata: volume", commandVolume)
		contains(t, "image", keptLines(server), "image registry.example.com/postgres@sha256:", ReasonImageNotNamed)
		if !strings.Contains(plan.Text(), "Scope: the project and environment, with the stateful services db") {
			t.Errorf("text of the plan: got %q, want the stateful service in the scope", plan.Text())
		}
	})
	t.Run("service_scope", func(t *testing.T) {
		t.Parallel()
		server := Compute(Request{Namespace: namespace(t), ServiceScope: true, Services: named}, []Observed{observed}).Servers[0]
		if got := lines(server); !slices.Equal(got, own) || !server.Stateful("db") {
			t.Errorf("removed: got %q, want %q", got, own)
		}
		contains(t, "volume", keptLines(server), "volume myapp-production-pgdata: volume", commandVolume)
	})
	t.Run("selected_by_a_pattern", func(t *testing.T) {
		t.Parallel()
		server := Compute(Request{Namespace: namespace(t), ServiceScope: true, Services: []Selected{{Name: "db"}}}, []Observed{observed}).Servers[0]
		if !server.Empty() {
			t.Errorf("removed: got %q, want nothing", lines(server))
		}
		contains(t, "service", keptLines(server), "service db", ReasonStateful, commandStateful+"db")
	})
	t.Run("record_that_cannot_be_read", func(t *testing.T) {
		t.Parallel()
		broken := observed
		unreadable := db
		unreadable.Definition, unreadable.Unreadable = nil, &state.UnreadableError{File: db.File}
		broken.Survey.Services = []deploy.Surveyed{unreadable, recorded("web", web)}
		server := Compute(Request{Namespace: namespace(t), Services: named}, []Observed{broken}).Servers[0]
		contains(t, "container", keptLines(server), "container myapp-production-db", ReasonUnreadable)
		if !server.Present || len(server.Networks()) != 0 || len(server.Files()) != 0 || server.Directory() != "" || slices.Contains(server.Services(), "db") {
			t.Errorf("plan: got %q with present %t, want db and the state around it kept", lines(server), server.Present)
		}
	})
}

// The service scope deletes the containers, the task containers and the
// record of each named service, and nothing else: networks, images,
// release records and every other service stay. A service that is named
// and not in the configuration is marked.
//
// Spec: OPR-030, OPR-031, CLI-007
func TestCompute_ServiceScope(t *testing.T) {
	t.Parallel()
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning)
	legacy := held("myapp-production-legacy-r1-aaaa", "legacy", deploy.RoleCurrent, engine.StateExited)
	task := engine.ContainerSummary{ID: "id-task", Name: "task-of-web", Labels: labelled(deploy.LabelService, "web", deploy.LabelTask, "-", deploy.LabelRun, "0123456789ab")}
	other := engine.ContainerSummary{ID: "id-other", Name: "task-of-legacy", Labels: labelled(deploy.LabelService, "legacy", deploy.LabelTask, "-", deploy.LabelRun, "ba9876543210")}
	observed := Observed{
		Server:   "web-1",
		Survey:   deploy.Survey{Services: []deploy.Surveyed{recorded("legacy", legacy), recorded("web", web)}, Tasks: []engine.ContainerSummary{task, other}},
		History:  history("web", "legacy"),
		Networks: []engine.Network{{ID: "net-1", Name: "myapp-production-default"}},
	}
	plan := Compute(Request{Namespace: namespace(t), ServiceScope: true, Services: []Selected{{Name: "legacy", Mark: MarkNotDeclared}, {Name: "nowhere"}}}, []Observed{observed})
	want := []string{
		"container myapp-production-legacy-r1-aaaa (legacy, current container, not in the configuration)",
		"state projects/myapp/production/services/legacy.json (legacy, service record, not in the configuration)",
		"container task-of-legacy (legacy, task container)",
	}
	if got := lines(plan.Servers[0]); !slices.Equal(got, want) {
		t.Errorf("removed:\n got %q\nwant %q", got, want)
	}
	if effect := plan.Servers[0].Effect; len(effect) != 0 {
		t.Errorf("effect: got %q, want none for a service whose container does not run", effect)
	}
	if !strings.Contains(plan.Text(), "Scope: the services legacy (not in the configuration), nowhere") {
		t.Errorf("text of the plan: got %q, want the scope with the mark of the service", plan.Text())
	}
}

// An object is deleted only under the condition of its kind: a container
// of a service without a record that can be read stays, a network stays
// while a container that the command does not remove is attached to it,
// an image stays while such a container uses it, and on a server without
// the containerd image store no image is deleted.
//
// Spec: OPR-031
func TestCompute_ObjectsThatStay(t *testing.T) {
	t.Parallel()
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning)
	lost := deploy.Surveyed{Name: "lost", Containers: []deploy.Held{held("myapp-production-lost-r1-bbbb", "lost", deploy.RoleUnaccounted, engine.StateRunning)}}
	broken := deploy.Surveyed{
		Name: "broken", File: "projects/myapp/production/services/broken.json", Unreadable: &state.UnreadableError{File: "broken.json"},
		Containers: []deploy.Held{held("myapp-production-broken-r1-cccc", "broken", deploy.RoleUnaccounted, engine.StateRunning)},
	}
	foreign := engine.ContainerSummary{ID: "id-foreign", Name: "other-production-api", Image: "registry.example.com/mirror@sha256:1111111111111111111111111111111111111111111111111111111111111111"}
	base := Observed{
		Server:     "web-1",
		Survey:     deploy.Survey{Services: []deploy.Surveyed{broken, lost, recorded("web", web)}},
		History:    history("web"),
		Containers: []engine.ContainerSummary{web.ContainerSummary, foreign},
		Outside:    []engine.Container{{ID: "id-foreign", Name: "other-production-api", Networks: []engine.Attachment{{Network: "myapp-production-default", NetworkID: "net-1"}}}},
		Networks:   []engine.Network{{ID: "net-1", Name: "myapp-production-default"}},
		ImageStore: true,
	}
	classic := base
	classic.ImageStore = false
	classic.Server = "web-2"
	plan := Compute(Request{Namespace: namespace(t)}, []Observed{base, classic})
	first, second := plan.Servers[0], plan.Servers[1]
	kept := keptLines(first)
	contains(t, "container without a record", kept, "myapp-production-lost-r1-bbbb", ReasonNoRecord)
	contains(t, "container with a record that cannot be read", kept, "myapp-production-broken-r1-cccc", ReasonUnreadable)
	contains(t, "network", kept, "network myapp-production-default", "the container other-production-api is attached to it")
	contains(t, "image", kept, "image "+appImage, ReasonImageInUse+" by the container other-production-api")
	if len(first.Networks()) != 0 || len(first.Images()) != 0 {
		t.Errorf("steps: got the networks %v and the images %v, want none deleted", first.Networks(), first.Images())
	}
	contains(t, "record that cannot be read", lines(first), "services/broken.json", "service record that cannot be read")
	contains(t, "image without the containerd image store", keptLines(second), "image "+appImage, ReasonImageStore)
}

// A plan has grown when it deletes an object that the plan which was
// shown did not contain. A plan that deletes less has not.
//
// Spec: OPR-032
func TestGrown(t *testing.T) {
	t.Parallel()
	web := held("myapp-production-web-r1-k7q2", "web", deploy.RoleCurrent, engine.StateRunning)
	leftover := held("myapp-production-web-r2-x9k3", "web", deploy.RoleLeftover, engine.StateRunning)
	request := Request{Namespace: namespace(t), ServiceScope: true, Services: []Selected{{Name: "web"}}}
	shown := Compute(request, []Observed{{Server: "web-1", Survey: deploy.Survey{Services: []deploy.Surveyed{recorded("web", web)}}}})
	under := Compute(request, []Observed{{Server: "web-1", Survey: deploy.Survey{Services: []deploy.Surveyed{recorded("web", web, leftover)}}}})
	grown := Grown(shown, under)
	if len(grown) != 1 || len(grown["web-1"]) != 1 || grown["web-1"][0].Name != leftover.Name {
		t.Errorf("a plan with a further leftover: got %v, want that leftover alone", grown)
	}
	if shrunk := Grown(under, shown); len(shrunk) != 0 {
		t.Errorf("a plan that deletes less: got %v, want nothing", shrunk)
	}
	if same := Grown(shown, shown); len(same) != 0 {
		t.Errorf("the same plan: got %v, want nothing", same)
	}
	empty := Compute(request, []Observed{{Server: "web-1"}})
	if !empty.Empty() || !strings.Contains(empty.Text(), "Removed: nothing") {
		t.Errorf("a plan of a server that holds nothing: got %q, want a plan that removes nothing", empty.Text())
	}
}
