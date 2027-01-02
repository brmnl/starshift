package operation

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// serviceRequest returns the request of a command for one service on
// every server of the world, for the run with a number.
func (w *world) serviceRequest(run int, service string, reach Reach, events Reporter) ServiceRequest {
	w.tb.Helper()
	return ServiceRequest{
		Operation:   operationOf(run),
		Effective:   w.effective,
		Inventory:   w.inventory,
		Service:     service,
		Servers:     w.inventory.Servers,
		Operator:    operator,
		ToolVersion: toolVersion,
		Reach:       reach,
		Events:      events,
		Clock:       w.clock,
	}
}

// stopOnce stops a service against the servers themselves and returns
// the result with what the command reported. change changes the request
// before the run, or is nil.
func (w *world) stopOnce(run int, service string, change func(*ServiceRequest)) (ServiceResult, *recorder) {
	w.tb.Helper()
	events := &recorder{}
	request := w.serviceRequest(run, service, w.direct(), events)
	if change != nil {
		change(&request)
	}
	result := StopService(w.tb.Context(), request)
	if len(request.Servers) == len(w.names) {
		w.consistent(result.Result)
	}
	w.locksFree(w.tb.Context())
	return result, events
}

// wanted returns the wanted state that the record of a service states on
// a server.
func (w *world) wanted(server, service string) string {
	w.tb.Helper()
	file, err := w.namespace.ServiceFile(service)
	if err != nil {
		w.tb.Fatalf("ServiceFile: got %v, want no error", err)
	}
	data, err := w.servers[server].Files().ReadFile(w.tb.Context(), file)
	if err != nil {
		w.tb.Fatalf("read the record of %s on %s: got %v, want no error", service, server, err)
	}
	record, err := state.DecodeService(file, data)
	if err != nil {
		w.tb.Fatalf("decode the record of %s on %s: got %v, want no error", service, server, err)
	}
	return record.Wanted
}

// A stop records the service as stopped on purpose and stops its
// container on every targeted server, one after another. The container
// stays, no other service changes, and the result has one line for each
// server with the service, its release and the result. The same command
// again finds everything done and says so. A container that somebody
// started meanwhile is stopped, and that server is not unchanged.
//
// Cases SVC-052-3, SVC-052-5 and SVC-052-6 for a service without a route.
//
// Spec: SVC-050, SVC-051, SVC-052, STA-025
func TestStopService(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	result, events := w.stopOnce(1, worker, nil)
	if got, want := outcomes(result.Result), "web1:succeeded web2:succeeded web3:succeeded"; got != want || result.Class != exit.Success || result.Outcome != output.OutcomeSucceeded {
		t.Fatalf("stop: got %q with the exit class %d, the outcome %s and %s, want %q, 0 and succeeded", got, result.Class, result.Outcome, codes(result.Result), want)
	}
	for _, name := range w.names {
		if got, want := w.serving(name), "web:one:running worker:one:exited"; got != want {
			t.Errorf("containers of %s: got %q, want %q", name, got, want)
		}
		if got := w.wanted(name, worker); got != state.WantedStopped {
			t.Errorf("record on %s: got wanted %q, want stopped", name, got)
		}
		if got, want := w.entries(name, 1), "start end:succeeded:0"; got != want {
			t.Errorf("audit entries of %s: got %q, want %q", name, got, want)
		}
	}
	lines := result.Lines()
	if len(lines) != 3 {
		t.Fatalf("lines: got %q, want one for each server", lines)
	}
	for index, name := range w.names {
		if line := lines[index]; !strings.HasPrefix(line, name+": service worker, release ") || word(result.Servers[index].Services[0].Release) != "one" || !strings.HasSuffix(line, ": stopped") {
			t.Errorf("line of %s: got %q, want the service, its release and stopped", name, line)
		}
	}
	// The current release of a server is that of before: a stop changes no
	// release.
	if server := result.Servers[0]; word(server.Current) != "one" || server.Current != server.Before {
		t.Errorf("release of web1: got %q after %q, want the first release in both", server.Current, server.Before)
	}
	if got, want := events.phases(), "lock:done preflight:done rollout:done finalise:done"; got != want {
		t.Errorf("phases: got %q, want %q", got, want)
	}
	if len(events.questions) != 0 {
		t.Errorf("confirmation: got %+v, want no question without confirm: true", events.questions)
	}

	again, _ := w.stopOnce(2, worker, nil)
	if got, want := outcomes(again.Result), "web1:unchanged web2:unchanged web3:unchanged"; got != want || again.Class != exit.Success || again.Outcome != output.OutcomeUnchanged {
		t.Errorf("second stop: got %q with the exit class %d and the outcome %s, want %q, 0 and unchanged", got, again.Class, again.Outcome, want)
	}
	if line := again.Lines()[0]; !strings.HasSuffix(line, ": unchanged") {
		t.Errorf("line of the second stop: got %q, want unchanged", line)
	}

	listed, err := w.servers[web2].ContainerList(t.Context(), shopLabels(deploy.LabelService, worker))
	if err != nil {
		t.Fatalf("ContainerList: got %v, want no error", err)
	}
	for _, c := range listed {
		if err := w.servers[web2].ContainerStart(t.Context(), c.ID); err != nil {
			t.Fatalf("ContainerStart: got %v, want no error", err)
		}
	}
	third, _ := w.stopOnce(3, worker, nil)
	if got, want := outcomes(third.Result), "web1:unchanged web2:succeeded web3:unchanged"; got != want || third.Class != exit.Success {
		t.Errorf("stop of a container that was started: got %q with the exit class %d, want %q and 0", got, third.Class, want)
	}
	if got, want := w.serving(web2), "web:one:running worker:one:exited"; got != want {
		t.Errorf("containers of web2: got %q, want %q", got, want)
	}
}

// A stop that is limited to one server leaves the service on the others
// as it is.
//
// Case SVC-050-3.
//
// Spec: SVC-050
func TestStopService_OnOneServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	result, _ := w.stopOnce(1, web, func(r *ServiceRequest) {
		r.Servers = slices.DeleteFunc(slices.Clone(r.Servers), func(s inventory.Server) bool { return s.Name != web2 })
	})
	if got, want := outcomes(result.Result), "web2:succeeded"; got != want || result.Class != exit.Success {
		t.Fatalf("stop: got %q with the exit class %d, want %q and 0", got, result.Class, want)
	}
	if got, want := w.serving(web1), "web:one:running worker:one:running"; got != want || w.wanted(web1, web) != state.WantedRunning {
		t.Errorf("web1: got %q and wanted %q, want %q and running", got, w.wanted(web1, web), want)
	}
}

// A needed service that is not ready on a targeted server is a warning
// that names it, and the command proceeds without changing it.
//
// Case SVC-050-10.
//
// Spec: SVC-050, SVC-033
func TestStopService_NeededServiceThatIsNotReady(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	if result, events := w.stopOnce(1, web, nil); result.Class != exit.Success || events.warned(warningNeedNotReady, web1) {
		t.Fatalf("stop of web: got the exit class %d, want 0 and no warning, because web needs no service", result.Class)
	}
	result, events := w.stopOnce(2, worker, nil)
	if result.Class != exit.Success {
		t.Fatalf("stop of worker: got the exit class %d with %s, want 0", result.Class, codes(result.Result))
	}
	_, warnings := texts(events)
	if len(warnings) != 3 || !strings.Contains(warnings[0], "needs web, which is stopped on purpose on web1") {
		t.Errorf("warnings: got %q, want one for each server that names web", warnings)
	}
	if got := w.wanted(web1, web); got != state.WantedStopped {
		t.Errorf("web: got wanted %q, want it stopped as before", got)
	}
}

// A server on which the service cannot be handled refuses the command on
// every server with exit class 4, before a lock is taken and with nothing
// changed: a service that was never deployed there, which names deploy, a
// record that cannot be read, and a service that the server holds as a
// stateful one.
//
// Cases SVC-050-4, for "service stop", and SVC-050-8.
//
// Spec: SVC-050, STA-005
func TestStopService_Refusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(w *world)
		code  exit.Code
		next  string
	}{
		{"never_deployed", func(w *world) {
			request := w.removeRequest(7, w.direct(), &recorder{})
			request.Services, request.Servers = []string{web}, w.inventory.Servers[2:]
			if result := Remove(w.tb.Context(), request); result.Class != exit.Success {
				w.tb.Fatalf("removal of web: got the exit class %d, want 0", result.Class)
			}
		}, exit.ServiceNotDeployed, "starshift deploy"},
		{"unreadable_record", func(w *world) {
			file, _ := w.namespace.ServiceFile(web)
			path := filepath.Join(w.servers[web3].Files().Root(), filepath.FromSlash(file))
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				w.tb.Fatalf("write the record: got %v, want no error", err)
			}
		}, exit.StateRecordUnreadable, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			events := &recorder{}
			tt.setup(w)
			result := StopService(t.Context(), w.serviceRequest(1, web, w.direct(), events))
			w.consistent(result.Result)
			if got, want := codes(result.Result), string(tt.code)+"/4@web3"; got != want || result.Class != exit.Refused {
				t.Fatalf("stop: got %q with the exit class %d, want %q and 4", got, result.Class, want)
			}
			if tt.next != "" && result.Errors[0].Next[0].Command != tt.next {
				t.Errorf("next action: got %+v, want %s", result.Errors[0].Next, tt.next)
			}
			if got := outcomes(result.Result); got != "web1:not_started web2:not_started web3:not_started" || events.phases() != "" {
				t.Errorf("stop: got %q and the phases %q, want nothing begun", got, events.phases())
			}
			if got := w.serving(web1); got != "web:one:running worker:one:running" {
				t.Errorf("containers of web1: got %q, want them untouched", got)
			}
		})
	}
}

// A service that a server records as a stateful one, while the
// configuration declares an application service, is refused with nothing
// changed: this version stops no stateful service.
//
// Spec: SVC-050
func TestStopService_RecordOfAStatefulService(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	w.statefulRecord()
	result, events := w.stopOnce(1, database, func(r *ServiceRequest) { r.Servers = w.inventory.Servers[:1] })
	if got, want := codes(result.Result), "service.not_built/4@web1"; got != want || result.Class != exit.Refused || events.phases() != "" {
		t.Errorf("stop: got %q with the exit class %d and the phases %q, want %q, 4 and no lock", got, result.Class, events.phases(), want)
	}
	if got := w.serving(web1); !strings.HasPrefix(got, "db:") || !strings.Contains(got, ":running web:") {
		t.Errorf("containers of web1: got %q, want the container of db running", got)
	}
}

// A lock that another operation holds refuses the command on every server
// and names the holder.
//
// Case SVC-050-2 for "service stop".
//
// Spec: SVC-050, STA-008, STA-009
func TestStopService_HeldLock(t *testing.T) {
	t.Parallel()
	w := newWorld(t, shop)
	w.seed(0, w.one())
	w.busy = map[string]bool{web2: true}
	hold := w.servers[web2].Files().Hold(t, w.namespace.Lock(), operationOf(9))
	result, _ := w.stopOnce(1, web, nil)
	if got, want := codes(result.Result), "lock.held/4@web2"; got != want || result.Class != exit.Refused {
		t.Fatalf("stop: got %q with the exit class %d, want %q and 4", got, result.Class, want)
	}
	if !strings.Contains(result.Errors[0].Error()+result.Errors[0].Cause, operationOf(9)) {
		t.Errorf("error: got %+v, want the holder of the lock", result.Errors[0])
	}
	if err := hold.Release(); err != nil {
		t.Fatalf("release the lock of the other operation: got %v, want no error", err)
	}
	w.busy = nil
	if got := w.wanted(web1, web); got != state.WantedRunning {
		t.Errorf("record on web1: got wanted %q, want running", got)
	}
}

// Where the environment demands a confirmation, the command shows what
// stops and asks before a lock is taken. Without an answer nothing is
// changed.
//
// Case SVC-050-9.
//
// Spec: SVC-050, CLI-014, CFG-025
func TestStopService_Confirmation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		interactive bool
		yes         bool
		answer      string
		class       exit.Class
		code        exit.Code
	}{
		{name: "no_terminal", class: exit.Refused, code: exit.ConfirmationRequired},
		{name: "declined", interactive: true, answer: "n\n", class: exit.Refused, code: exit.ConfirmationDeclined},
		{name: "confirmed", interactive: true, answer: "y\n", class: exit.Success},
		{name: "in_advance", yes: true, class: exit.Success},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			events := &recorder{interactive: tt.interactive}
			request := w.serviceRequest(1, web, w.direct(), events)
			request.Confirm, request.Yes, request.Answers = true, tt.yes, strings.NewReader(tt.answer)
			result := StopService(t.Context(), request)
			w.consistent(result.Result)
			code := exit.Code("")
			if len(result.Errors) > 0 {
				code = result.Errors[0].Code
			}
			if result.Class != tt.class || code != tt.code {
				t.Fatalf("stop: got the exit class %d and the code %q, want %d and %q", result.Class, code, tt.class, tt.code)
			}
			if len(events.questions) != 1 || events.questions[0].Preset != tt.yes || events.questions[0].Question != "Stop the service web of the project shop, environment default, on 3 servers?" {
				t.Fatalf("confirmation: got %+v, want one question", events.questions)
			}
			if impact := strings.Join(events.questions[0].Impact, "\n"); !strings.Contains(impact, "web3: the service web of the release ") || !strings.Contains(impact, "Kept: the container") {
				t.Errorf("impact: got %q, want what stops on each server and what is kept", impact)
			}
			wanted, phases := state.WantedRunning, ""
			if tt.class == exit.Success {
				wanted, phases = state.WantedStopped, "lock:done preflight:done rollout:done finalise:done"
			}
			if got := w.wanted(web1, web); got != wanted || events.phases() != phases {
				t.Errorf("after the answer: got wanted %q and the phases %q, want %q and %q", got, events.phases(), wanted, phases)
			}
		})
	}
}

// A service that runs again under the lock, although the confirmed impact
// did not show it, refuses the command. With --yes it is stopped.
//
// Spec: SVC-050, CLI-014
func TestStopService_ImpactThatGrewAfterTheConfirmation(t *testing.T) {
	t.Parallel()
	for _, yes := range []bool{false, true} {
		t.Run(map[bool]string{false: "by_an_answer", true: "in_advance"}[yes], func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			w.stopOnce(1, web, func(r *ServiceRequest) { r.Servers = r.Servers[:1] })
			events := &meanwhile{recorder: &recorder{interactive: true}, during: func() {
				listed, err := w.servers[web1].ContainerList(t.Context(), shopLabels(deploy.LabelService, web))
				if err != nil || len(listed) != 1 {
					t.Fatalf("ContainerList: got %d containers and %v, want one", len(listed), err)
				}
				if err := w.servers[web1].ContainerStart(t.Context(), listed[0].ID); err != nil {
					t.Fatalf("ContainerStart: got %v, want no error", err)
				}
			}}
			request := w.serviceRequest(2, web, w.direct(), events)
			request.Confirm, request.Yes, request.Answers = true, yes, strings.NewReader("y\n")
			result := StopService(t.Context(), request)
			w.consistent(result.Result)
			w.locksFree(t.Context())
			if yes {
				if result.Class != exit.Success || w.serving(web1) != "web:one:exited worker:one:running" {
					t.Errorf("stop with --yes: got the exit class %d and %q, want 0 and web stopped", result.Class, w.serving(web1))
				}
				return
			}
			if got, want := codes(result.Result), "plan.not_confirmed/4"; got != want || !strings.Contains(result.Errors[0].Message, web1) {
				t.Errorf("stop: got %q, want %q that names web1", got, want)
			}
			if got := w.wanted(web2, web); got != state.WantedRunning {
				t.Errorf("record on web2: got wanted %q, want running", got)
			}
		})
	}
}

// routedAndDeployed returns the servers of routedShop after one
// deployment: web has a route on both servers.
func routedAndDeployed(t *testing.T) *routedWorld {
	t.Helper()
	w := newRoutedWorld(t, edgeRepository)
	if first := w.attempt(t.Context(), 1, w.one(), plain(), shared); first.result.Class != exit.Success {
		t.Fatalf("first deployment: got the class %d with %s, want 0", first.result.Class, codes(first.result))
	}
	return w
}

// stopped reports whether the entry of web in the live generation of a
// server answers 503.
func (w *routedWorld) stopped(name string) bool {
	w.tb.Helper()
	site, found, err := w.edgeOf(name).Site(w.tb.Context(), w.seen(name).Live, w.namespace)
	if err != nil || !found {
		w.tb.Fatalf("site record of %s: got %t and %v, want it found", name, found, err)
	}
	return site.Services[web].Stopped
}

// A server whose ingress refuses the change of the routes keeps serving
// although the service is recorded as stopped: the command ends with exit
// class 5 and starts no further server. Run again with a working ingress
// it completes the stop, and a third run finds nothing to do.
//
// Cases SVC-052-3 and SVC-052-4.
//
// Spec: SVC-050, SVC-052, CLI-029, ING-024
func TestStopService_RoutesThatCannotBeChanged(t *testing.T) {
	t.Parallel()
	w := routedAndDeployed(t)
	w.caddies[web1].Reject = func(string) string { return "the configuration is refused by the test" }
	result, _ := w.stopOnce(2, web, nil)
	if got, want := outcomes(result.Result), "web1:partial web2:not_started"; got != want || result.Class != exit.Partial {
		t.Fatalf("stop: got %q with the exit class %d and %s, want %q and 5", got, result.Class, codes(result.Result), want)
	}
	if got := w.serving(web1); !strings.HasPrefix(got, "web:one:running") || w.stopped(web1) || w.wanted(web1, web) != state.WantedStopped {
		t.Errorf("web1: got %q, want web serving and recorded as stopped", got)
	}
	if got, want := w.entries(web1, 2), "start end:partial:5:ingress.change_rejected"; got != want {
		t.Errorf("audit entries of web1: got %q, want %q", got, want)
	}
	w.caddies[web1].Reject = nil
	for run, want := range map[int]string{3: "web1:succeeded web2:succeeded"} {
		if again, _ := w.stopOnce(run, web, nil); outcomes(again.Result) != want || again.Class != exit.Success {
			t.Fatalf("stop run again: got %q with the exit class %d and %s, want %q and 0", outcomes(again.Result), again.Class, codes(again.Result), want)
		}
	}
	for _, name := range w.names {
		if !w.stopped(name) || !strings.HasPrefix(w.serving(name), "web:one:exited") {
			t.Errorf("%s: got the routes stopped %t and %q, want 503 and the container stopped", name, w.stopped(name), w.serving(name))
		}
	}
	third, _ := w.stopOnce(4, web, nil)
	if got, want := outcomes(third.Result), "web1:unchanged web2:unchanged"; got != want || third.Outcome != output.OutcomeUnchanged {
		t.Errorf("third stop: got %q with the outcome %s, want %q and unchanged", got, third.Outcome, want)
	}
}

// An ingress that is installed and does not run on one targeted server
// refuses the command on every server with exit class 4.
//
// Spec: SVC-050, ING-001
func TestStopService_IngressThatDoesNotRun(t *testing.T) {
	t.Parallel()
	w := routedAndDeployed(t)
	id := w.seen(web2).Container.ID
	if err := w.servers[web2].ContainerUpdate(t.Context(), id, engine.RestartNo); err != nil {
		t.Fatalf("ContainerUpdate: got %v, want no error", err)
	}
	if err := w.servers[web2].ContainerKill(t.Context(), id, engine.SignalKill); err != nil {
		t.Fatalf("ContainerKill: got %v, want no error", err)
	}
	if w.seen(web2).State != ingress.NotRunning {
		t.Fatalf("ingress of web2: got %q, want one that does not run", w.seen(web2).State)
	}
	result, events := w.stopOnce(2, web, nil)
	if got, want := codes(result.Result), string(exit.IngNotRunning)+"/4@web2"; got != want || result.Class != exit.Refused {
		t.Fatalf("stop: got %q with the exit class %d, want %q and 4", got, result.Class, want)
	}
	if events.phases() != "" || w.wanted(web1, web) != state.WantedRunning || w.stopped(web1) {
		t.Errorf("web1: got the phases %q and wanted %q, want nothing changed", events.phases(), w.wanted(web1, web))
	}
}

// A stop that is interrupted on the first server starts no other server,
// ends with the class of its reason, and the same command again completes
// the work on every server. After a signal the server in progress is
// completed.
//
// Spec: SVC-050, SVC-052, STA-011, STA-012, STA-021, CLI-029, CLI-032
func TestStopService_Interrupted(t *testing.T) {
	t.Parallel()
	// The write of the record is the first change of the service.
	plainRun := newWorld(t, shop)
	plainRun.seed(0, plainRun.one())
	_, calls := plainRun.stopThrough(t.Context(), 1, fault.Interruption{})
	boundary := slices.Index(calls.calls[web1], "state-write") + 1
	if boundary == 0 {
		t.Fatalf("boundaries of web1: got %q, want the write of the record", calls.calls[web1])
	}
	tests := []struct {
		name     string
		kind     fault.Kind
		outcomes string
		class    exit.Class
		code     exit.Code
	}{
		{"signal", fault.Signal, "web1:succeeded web2:not_started web3:not_started", exit.Interrupted, exit.InterruptedSignal},
		{"lock_lost", fault.LockLost, "web1:unknown web2:not_started web3:not_started", exit.Partial, exit.LockLost},
		{"connection_lost", fault.LostAfter, "web1:unknown web2:not_started web3:not_started", exit.Partial, exit.ServerLost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shop)
			w.seed(0, w.one())
			result, _ := w.stopThrough(t.Context(), 1, at(tt.kind, web1, boundary))
			if got := outcomes(result.Result); got != tt.outcomes || result.Class != tt.class || !strings.HasPrefix(codes(result.Result), string(tt.code)) {
				t.Fatalf("stop: got %q with the exit class %d and %s, want %q, %d and %s", got, result.Class, codes(result.Result), tt.outcomes, tt.class, tt.code)
			}
			if got := w.wanted(web2, worker); got != state.WantedRunning {
				t.Errorf("record on web2: got wanted %q, want running", got)
			}
			again, _ := w.stopOnce(2, worker, nil)
			if again.Class != exit.Success {
				t.Fatalf("stop run again: got the exit class %d with %s, want 0", again.Class, codes(again.Result))
			}
			for _, name := range w.names {
				if got, want := w.serving(name), "web:one:running worker:one:exited"; got != want || w.wanted(name, worker) != state.WantedStopped {
					t.Errorf("%s after the second stop: got %q, want %q and the record stopped", name, got, want)
				}
			}
		})
	}
}

// suggestsItself checks the commands that the errors of a command for one
// service suggest, after a failure, a signal and the limit of --timeout:
// the command itself is among them, and each repeats the options that
// select what it acts on where the command line gave them, and holds none
// of them otherwise. The interruptions are at the first write of the state
// of web1.
func suggestsItself(t *testing.T, command string, options fault.Options, build func(tb testing.TB) *world, run func(ctx context.Context, w *world, request ServiceRequest) ServiceResult) {
	t.Helper()
	through := func(ctx context.Context, interruption fault.Interruption, given Given) (ServiceResult, attempt) {
		w := build(t)
		var result ServiceResult
		a := w.injected(ctx, interruption, options, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
			request := w.serviceRequest(1, command[strings.LastIndex(command, " ")+1:], reach, events)
			request.take, request.Given = held.take, given
			result = run(ctx, w, request)
		})
		return result, a
	}
	_, calls := through(t.Context(), fault.Interruption{}, Given{})
	boundary := slices.Index(calls.calls[web1], "state-write") + 1
	if boundary == 0 {
		t.Fatalf("boundaries of web1: got %q, want a write of the state", calls.calls[web1])
	}
	given := Given{Servers: []string{"web1,web2", "web3"}, Environment: []string{"staging"}, Config: []string{"my shop.yaml"}}
	const others = " --environment staging --config 'my shop.yaml'"
	late, end := context.WithCancelCause(t.Context())
	end(&stop.EndError{LimitText: "1s"})
	for _, tt := range []struct {
		name         string
		late         bool
		interruption fault.Interruption
		code         exit.Code
	}{
		{"failure", false, at(fault.LostAfter, web1, boundary), exit.ServerLost},
		{"signal", false, at(fault.Signal, web1, boundary), exit.InterruptedSignal},
		{"timeout", true, fault.Interruption{}, exit.TimeoutInvocation},
	} {
		for _, scoped := range []bool{false, true} {
			options, again, rest := Given{}, command, ""
			if scoped {
				options, again, rest = given, command+" --servers web1,web2 --servers web3"+others, others
			}
			ctx := t.Context()
			if tt.late {
				ctx = late
			}
			result, _ := through(ctx, tt.interruption, options)
			var suggested []string
			for _, reported := range result.Errors {
				for _, next := range reported.Next {
					if next.Command != "" {
						suggested = append(suggested, next.Command)
					}
				}
			}
			if !strings.Contains(codes(result.Result), string(tt.code)) || !slices.Contains(suggested, again) {
				t.Errorf("%s: got %s and the suggestions %q, want %s and %q among them", tt.name, codes(result.Result), suggested, tt.code, again)
			}
			for _, command := range suggested {
				if !strings.HasSuffix(command, rest) || !scoped && strings.Contains(command, " --") {
					t.Errorf("%s: got the suggestion %q, want the options of the command line and no other", tt.name, command)
				}
			}
		}
	}
}

// A command line that an error suggests acts on nothing that the operator
// did not name.
//
// Case SVC-050-11.
//
// Spec: SVC-050, CLI-032
func TestStopService_SuggestedCommand(t *testing.T) {
	t.Parallel()
	suggestsItself(t, "starshift service stop worker", fault.Options{}, func(tb testing.TB) *world {
		tb.Helper()
		w := newWorld(tb, shop)
		w.seed(0, w.one())
		return w
	}, func(ctx context.Context, _ *world, request ServiceRequest) ServiceResult {
		return StopService(ctx, request)
	})
}

// stopThrough stops worker with an interruption, through an injector and
// with the monitor of the invariants on every server.
func (w *world) stopThrough(ctx context.Context, run int, interruption fault.Interruption) (ServiceResult, attempt) {
	w.tb.Helper()
	var result ServiceResult
	a := w.injected(ctx, interruption, fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		request := w.serviceRequest(run, worker, reach, events)
		request.take = held.take
		result = StopService(ctx, request)
	})
	w.consistent(result.Result)
	return result, a
}
