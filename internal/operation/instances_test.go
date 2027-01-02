package operation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// databaseOn is the configuration of the tests of the one instance of a
// stateful service: the application services on web2, and db on the given
// server. No service is placed on web3.
func databaseOn(server string) string {
	text := strings.ReplaceAll(shopStateful, "servers: [web1, web2, web3]", "servers: [web2]")
	return strings.Replace(text, "    servers: [web1]\n", "    servers: ["+server+"]\n", 1)
}

// atEvent is a reporter that calls a function once, at the first event
// that it accepts.
type atEvent struct {
	*recorder
	accepts func(output.Event) bool
	then    func()
}

func (a *atEvent) Emit(e output.Event) {
	a.recorder.Emit(e)
	if a.then != nil && a.accepts(e) {
		then := a.then
		a.then = nil
		then()
	}
}

// beginsPhase accepts the start of a phase.
func beginsPhase(phase output.Phase) func(output.Event) bool {
	return func(e output.Event) bool {
		started, is := e.(output.PhaseStarted)
		return is && started.Phase == phase
	}
}

// placed runs one deployment of the first version with the configuration
// databaseOn. change changes the request, or is nil. A world that is
// unwatched runs it without change and without the monitor of the
// invariants.
func (w *world) placed(run int, server string, change func(*Request, fleet, *locks)) attempt {
	w.tb.Helper()
	return w.placedAs(run, databaseOn(server), change)
}

// placedAs runs the deployment of placed with the given configuration.
func (w *world) placedAs(run int, configuration string, change func(*Request, fleet, *locks)) attempt {
	w.tb.Helper()
	w.effective, w.inventory = w.configured(configuration)
	if w.unwatched {
		events, held := &recorder{}, &locks{}
		request := w.request(run, versioned(versionOne), w.direct(), events)
		request.take = held.take
		withDatabase(taggedOne)(&request, fleet{})
		a := attempt{result: Deploy(w.tb.Context(), request), events: events}
		w.agrees(a.result)
		w.locksFree(w.tb.Context())
		return a
	}
	var result Result
	a := w.injected(w.tb.Context(), plain(), fault.Options{Release: true}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := w.request(run, versioned(versionOne), reach, events)
		request.take = held.take
		withDatabase(taggedOne)(&request, reach)
		if change != nil {
			change(&request, reach, held)
		}
		result = Deploy(ctx, request)
	})
	a.result = result
	w.agrees(result)
	return a
}

// instances returns the servers that hold a container or a record of db,
// and those that hold its volume.
func (w *world) instances() (holding, volumes []string) {
	w.tb.Helper()
	file, err := w.namespace.StatefulFile(database)
	if err != nil {
		w.tb.Fatalf("StatefulFile: got %v, want no error", err)
	}
	for _, name := range w.names {
		listed, err := w.servers[name].ContainerList(w.tb.Context(), map[string]string{deploy.LabelService: database})
		if err != nil {
			w.tb.Fatalf("ContainerList: got %v, want no error", err)
		}
		_, err = os.Stat(filepath.Join(w.servers[name].Files().Root(), file))
		if len(listed) > 0 || err == nil {
			holding = append(holding, name)
		}
		if _, err := w.servers[name].VolumeInspect(w.tb.Context(), databaseVolume); err == nil {
			volumes = append(volumes, name)
		}
	}
	return holding, volumes
}

// stays fails the test unless db has its one instance on web1, and its
// volume there and nowhere else.
func (w *world) stays() {
	w.tb.Helper()
	holding, volumes := w.instances()
	if !slices.Equal(holding, []string{web1}) || !slices.Equal(volumes, []string{web1}) {
		w.tb.Errorf("instances of db: got %q with volumes on %q, want web1 alone", holding, volumes)
	}
}

// loseInstance removes the container of db on a server, as
// "docker container rm" does.
func (w *world) loseInstance(server string) {
	w.tb.Helper()
	listed, err := w.servers[server].ContainerList(w.tb.Context(), map[string]string{deploy.LabelService: database})
	if err != nil || len(listed) != 1 {
		w.tb.Fatalf("containers of db on %s: got %d and %v, want one", server, len(listed), err)
	}
	if err := w.servers[server].ContainerRemove(w.tb.Context(), listed[0].ID, engine.RemoveOptions{Force: true}); err != nil {
		w.tb.Fatalf("ContainerRemove: got %v, want no error", err)
	}
}

// The first creation of a stateful service takes the lock of every server
// of the inventory, also of those that the deployment does not target,
// and gives those up when the service was created. Nothing is changed on
// them and their audit logs get no entry. Without a first creation no
// further server is contacted.
//
// Spec: DAT-044, STA-008, STA-025, REL-025
func TestDeploy_FirstCreationLocksTheInventory(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, databaseOn(web1))
	a := w.placed(1, web1, nil)
	if a.result.Class != exit.Success || databaseResult(a.result) != "create:done" {
		t.Fatalf("result: got the class %d with %s and db %q, want 0 and db created", a.result.Class, codes(a.result), databaseResult(a.result))
	}
	w.stays()
	var taken []string
	released := false
	for _, e := range a.events.events {
		switch e := e.(type) {
		case output.StepFinished:
			if e.Step == output.StepTakeLock && e.State == output.StateDone {
				taken = append(taken, e.Server)
			}
			if e.Step == output.StepReleaseLock && e.Server == web3 && e.Phase == output.PhasePrepare {
				released = true
			}
		case output.ServerStarted:
			if !released {
				t.Errorf("lock of web3: got it held when %s was rolled out, want it given up", e.Server)
			}
		default:
		}
	}
	if !slices.Equal(taken, []string{web1, web2, web3}) {
		t.Errorf("locks: got %q, want every server of the inventory in its order", taken)
	}
	if len(a.result.Servers) != 2 {
		t.Errorf("servers of the result: got %d, want the two that the deployment targets", len(a.result.Servers))
	}
	if got := w.entries(web3, 1); got != "" {
		t.Errorf("audit log of web3: got %q, want no entry on a server that is not targeted", got)
	}
	if got := w.holds(web3); strings.Contains(got, "db") || strings.Contains(got, "file:") || strings.Contains(got, "network:") {
		t.Errorf("web3: got %q, want nothing of the project", got)
	}
	a = w.placed(2, web1, nil)
	if a.result.Class != exit.Success || len(a.calls[web3]) != 0 {
		t.Errorf("deployment without a first creation: got the class %d and %q on web3, want 0 and no request", a.result.Class, a.boundaries(web3))
	}
}

// A stateful service whose place changes in the configuration is not
// created a second time: the container or the record on another server of
// the inventory refuses the deployment in the preflight phase, also where
// the deployment does not target that server.
//
// Cases DAT-044-1 and DAT-044-4.
//
// Spec: DAT-044, REL-029
func TestDeploy_StatefulServiceOnAnotherServer(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, cause string
		prepare     func(w *world)
	}{
		{"container_and_record", "web1 holds the container shop-default-db and a record of the service", func(*world) {}},
		{"record_alone", "web1 holds a record of the service", func(w *world) { w.loseInstance(web1) }},
		{"container_alone", "web1 holds the container shop-default-db,", func(w *world) {
			file, err := w.namespace.StatefulFile(database)
			if err != nil {
				w.tb.Fatalf("StatefulFile: got %v, want no error", err)
			}
			if err := os.Remove(filepath.Join(w.servers[web1].Files().Root(), file)); err != nil {
				w.tb.Fatalf("remove the record of db: got %v, want no error", err)
			}
		}},
		{"record_that_cannot_be_read", "web1 holds the container shop-default-db and a record of the service", func(w *world) {
			file, err := w.namespace.StatefulFile(database)
			if err != nil {
				w.tb.Fatalf("StatefulFile: got %v, want no error", err)
			}
			w.unwatched = true
			if err := os.WriteFile(filepath.Join(w.servers[web1].Files().Root(), file), []byte("{"), 0o600); err != nil {
				w.tb.Fatalf("write the record of db: got %v, want no error", err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := statefulWorld(t, databaseOn(web1))
			if a := w.placed(1, web1, nil); a.result.Class != exit.Success {
				t.Fatalf("first deployment: got the class %d with %s, want 0", a.result.Class, codes(a.result))
			}
			test.prepare(w)
			records := w.records(web2)
			a := w.placed(2, web2, nil)
			if a.result.Class != exit.Refused || codes(a.result) != "service.on_another_server/4@web2" {
				t.Fatalf("result: got the class %d with %s, want 4 and service.on_another_server", a.result.Class, codes(a.result))
			}
			failure := a.result.Errors[0]
			if !strings.Contains(failure.Message, "exists on web1 and is not created on web2") || !strings.Contains(failure.Cause, test.cause) || failure.Scope.Phase != string(output.PhasePreflight) {
				t.Errorf("error: got %q with the cause %q in the phase %s, want both servers, %q and preflight", failure.Message, failure.Cause, failure.Scope.Phase, test.cause)
			}
			w.stays()
			if got := w.records(web2); got != records {
				t.Errorf("records of web2: got %q, want %q", got, records)
			}
		})
	}
}

// Without the option --yes the other instance refuses the deployment
// before a question is asked and before a lock is taken.
//
// Spec: DAT-044, REL-013
func TestDeploy_StatefulServiceOnAnotherServerBeforeTheQuestion(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, databaseOn(web1))
	if a := w.placed(1, web1, nil); a.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", a.result.Class, codes(a.result))
	}
	a := w.placed(2, web2, func(request *Request, _ fleet, _ *locks) { request.Yes, request.Confirm = false, true })
	if a.result.Class != exit.Refused || codes(a.result) != "service.on_another_server/4@web2" {
		t.Errorf("result: got the class %d with %s, want 4 and service.on_another_server", a.result.Class, codes(a.result))
	}
	if len(a.events.questions) != 0 || a.events.phases() != "" {
		t.Errorf("run: got %d questions and the phases %q, want none", len(a.events.questions), a.events.phases())
	}
	w.stays()
}

// The command that the refusal names removes the service from its former
// server, which keeps its volume, and the service is then created on the
// new one. The plan states that its volume is
// new and empty.
//
// Case DAT-044-2.
//
// Spec: DAT-044, DAT-007, DAT-039
func TestDeploy_StatefulServiceMovedAfterItsRemoval(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, databaseOn(web1))
	if a := w.placed(1, web1, nil); a.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", a.result.Class, codes(a.result))
	}
	refused := w.placed(2, web2, nil)
	if codes(refused.result) != "service.on_another_server/4@web2" {
		t.Fatalf("deployment to web2: got %s, want service.on_another_server", codes(refused.result))
	}
	next := refused.result.Errors[0].Next
	if got, want := next[len(next)-1].Command, "starshift remove --servers web1 --services db"; got != want {
		t.Errorf("command of the last step: got %q, want %q", got, want)
	}
	events := &recorder{}
	request := w.removeRequest(3, w.direct(), events)
	request.Servers, request.Services = w.inventory.Servers[:1], []string{database}
	if result := Remove(t.Context(), request); result.Class != exit.Success {
		t.Fatalf("removal: got the class %d with %s, want 0", result.Class, codes(result.Result))
	}
	a := w.placed(4, web2, nil)
	if a.result.Class != exit.Success {
		t.Fatalf("result: got the class %d with %s, want 0", a.result.Class, codes(a.result))
	}
	text := a.result.Plan.Text()
	for _, want := range []string{"stateful service db: create from the configuration", "volume " + databaseVolume + ": new and empty", "db is created on web2 with new, empty storage"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan: got\n%s\nwant %q in it", text, want)
		}
	}
	holding, volumes := w.instances()
	if !slices.Equal(holding, []string{web2}) || !slices.Equal(volumes, []string{web1, web2}) {
		t.Errorf("instances of db: got %q with volumes on %q, want web2 alone and the former volume kept", holding, volumes)
	}
}

// A service is never created on a check that could not be made: a server
// of the inventory that cannot be reached, whose lock is held or whose
// state cannot be interpreted refuses the first creation, also where
// --servers leaves that server out.
//
// Case DAT-044-3.
//
// Spec: DAT-044, REL-025, STA-009
func TestDeploy_FirstCreationWithAServerThatCannotBeSearched(t *testing.T) {
	t.Parallel()
	limited := func(w *world, request *Request) {
		scope, err := w.inventory.Scope([]string{web2}, nil)
		if err != nil {
			w.tb.Fatalf("Scope: got %v, want no error", err)
		}
		request.Plan.Scope, request.Plan.Options.LimitedToServers = scope, true
	}
	const why = "the first creation of db on web2 needs the lock of every server of the inventory"
	tests := []struct {
		name, codes, cause string
		change             func(w *world, request *Request, reach fleet, held *locks)
	}{
		{"not_reached", "server.unreachable/4@web1", why, func(_ *world, _ *Request, reach fleet, _ *locks) {
			reach.down[web1] = errors.New("the connection timed out")
		}},
		{"lock_lost_before_the_creation", "lock.lost/4@web1", why, func(_ *world, request *Request, _ fleet, held *locks) {
			request.Events = &atEvent{recorder: request.Events.(*recorder), accepts: beginsPhase(output.PhasePrepare), then: func() { held.lose(web1) }}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			w := statefulWorld(t, databaseOn(web2))
			a := w.placed(1, web2, func(request *Request, reach fleet, held *locks) {
				limited(w, request)
				test.change(w, request, reach, held)
			})
			if a.result.Class != exit.Refused || codes(a.result) != test.codes {
				t.Fatalf("result: got the class %d with %s, want 4 and %s", a.result.Class, codes(a.result), test.codes)
			}
			if got := a.result.Errors[0].Cause; !strings.Contains(got, test.cause) {
				t.Errorf("cause: got %q, want %q in it", got, test.cause)
			}
			if got := w.holds(web2); strings.Contains(got, "db") || strings.Contains(got, "file:") {
				t.Errorf("web2: got %q, want nothing of the project", got)
			}
		})
	}
}

// A record of a later format on another server is not interpreted, and the
// service is not created.
//
// Spec: DAT-044, STA-005
func TestDeploy_FirstCreationWithARecordOfALaterFormat(t *testing.T) {
	t.Parallel()
	w := statefulWorld(t, databaseOn(web2))
	w.unwatched = true
	file, err := w.namespace.StatefulFile(database)
	if err != nil {
		t.Fatalf("StatefulFile: got %v, want no error", err)
	}
	path := filepath.Join(w.servers[web1].Files().Root(), file)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create the directory of the record: got %v, want no error", err)
	}
	if err := os.WriteFile(path, []byte(`{"format": 999}`), 0o600); err != nil {
		t.Fatalf("write the record: got %v, want no error", err)
	}
	a := w.placed(1, web2, nil)
	if a.result.Class != exit.Refused || codes(a.result) != "state.unsupported_format/4@web1" {
		t.Errorf("result: got the class %d with %s, want 4 and state.unsupported_format", a.result.Class, codes(a.result))
	}
	if _, volumes := w.instances(); len(volumes) != 0 {
		t.Errorf("volumes of db: got them on %q, want none", volumes)
	}
}

// Two operators place a new stateful service on two servers and deploy at
// the same moment: the second one meets the lock of the first, and after
// the first has ended it finds the service. The service exists once.
//
// Case DAT-044-5.
//
// Spec: DAT-044, STA-009
func TestDeploy_TwoOperatorsCreateOneStatefulService(t *testing.T) {
	t.Parallel()
	for _, phase := range []output.Phase{output.PhasePreflight, output.PhasePrepare} {
		t.Run(string(phase), func(t *testing.T) {
			t.Parallel()
			w := statefulWorld(t, databaseOn(web1))
			// limited targets the server of db alone, so that the two
			// operators target no common server.
			limited := func(request *Request, server string) {
				scope, err := request.Plan.Inventory.Scope([]string{server}, nil)
				if err != nil {
					t.Fatalf("Scope: got %v, want no error", err)
				}
				request.Plan.Scope, request.Plan.Options.LimitedToServers = scope, true
			}
			var second Result
			a := w.placed(1, web1, func(request *Request, _ fleet, _ *locks) {
				limited(request, web1)
				request.Events = &atEvent{recorder: request.Events.(*recorder), accepts: beginsPhase(phase), then: func() {
					first := *request
					effective, inventory := w.configured(databaseOn(web2))
					other := first
					other.Operation, other.Events, other.take, other.Servers = operationOf(2), &recorder{}, nil, w.direct()
					other.Plan.Effective, other.Plan.Inventory, other.Plan.Release = effective, inventory, versioned(versionOne)
					withDatabase(taggedOne)(&other, fleet{})
					limited(&other, web2)
					second = Deploy(t.Context(), other)
				}}
			})
			if a.result.Class != exit.Success || second.Class != exit.Refused || !strings.HasPrefix(codes(second), "lock.held/4@web1") {
				t.Errorf("results: got the class %d with %s and the class %d with %s, want 0, and 4 with lock.held", a.result.Class, codes(a.result), second.Class, codes(second))
			}
			w.stays()
			a = w.placed(3, web2, nil)
			if a.result.Class != exit.Refused || codes(a.result) != "service.on_another_server/4@web2" {
				t.Errorf("second operator after the first: got the class %d with %s, want 4 and service.on_another_server", a.result.Class, codes(a.result))
			}
			w.stays()
		})
	}
}
