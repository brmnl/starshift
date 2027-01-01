package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"

	// The package is named ending here, because the tests of this
	// package have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// The reasons for which the work of an invocation ends before it is
// complete.
func interrupt() *ending.EndError { return &ending.EndError{Signal: ending.Interrupt} }
func terminate() *ending.EndError { return &ending.EndError{Signal: ending.Terminate} }
func limit() *ending.EndError {
	return &ending.EndError{Limit: 10 * time.Minute, LimitText: "10m"}
}

// endingAt returns a context of the work of an invocation and an engine
// that ends that context, with the reason, before the request with the
// given number among the requests of the given name. The number counts
// from 1.
func endingAt(t *testing.T, inner engine.Engine, op string, number int, reason *ending.EndError) (context.Context, engine.Engine) {
	t.Helper()
	ctx, end := context.WithCancelCause(t.Context())
	t.Cleanup(func() { end(nil) })
	seen := 0
	return ctx, hooked{Engine: inner, before: func(got, _ string) {
		if got != op {
			return
		}
		if seen++; seen == number {
			end(reason)
		}
	}}
}

// The work of the invocation ends while the new container of a service
// that is replaced with overlap waits for its readiness: the wait ends,
// the new container is removed and its log tail kept, and the former
// container keeps serving. Cases REL-033-1 and CLI-032-2.
//
// Spec: REL-033, CLI-032, CLI-009, REL-015
func TestDeploy_WorkEndsBeforeTheNewContainerIsCurrent(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name   string
		reason *ending.EndError
		// op and number name the request before which the work ends.
		op     string
		number int
		class  exit.Class
		code   exit.Code
	}{
		{name: "interrupt_during_the_wait_for_readiness", reason: interrupt(), op: "ContainerInspect", number: 2, class: exit.Interrupted, code: exit.InterruptedSignal},
		{name: "termination_during_the_wait_for_readiness", reason: terminate(), op: "ContainerInspect", number: 2, class: exit.Terminated, code: exit.InterruptedSignal},
		{name: "limit_during_the_wait_for_readiness", reason: limit(), op: "ContainerInspect", number: 2, class: exit.Failed, code: exit.TimeoutInvocation},
		// The request that is in hand is sent, and its container is
		// cleared before it is started.
		{name: "interrupt_while_the_container_is_created", reason: interrupt(), op: "ContainerCreate", number: 1, class: exit.Interrupted, code: exit.InterruptedSignal},
		{name: "interrupt_while_the_container_is_started", reason: interrupt(), op: "ContainerStart", number: 1, class: exit.Interrupted, code: exit.InterruptedSignal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			started := w.inspect(former.ID).StartedAt

			server := w.direct(1)
			var ctx context.Context
			ctx, server.Engine = endingAt(t, w.server, tt.op, tt.number, tt.reason)
			out, err := server.Deploy(ctx, w.wanted(StartFirst))

			failure := structured(t, err)
			if failure.Code != tt.code || failure.Class != tt.class || failure.Scope.Service != serviceName || failure.Scope.Phase != phaseRollout {
				t.Errorf("error: got %+v, want the code %s with the exit class %d for the service in the rollout phase", failure, tt.code, tt.class)
			}
			if !strings.Contains(failure.Cause, tt.reason.Error()) {
				t.Errorf("cause: got %q, want the reason %q", failure.Cause, tt.reason.Error())
			}
			if out.Result != state.ResultFailed || out.Action != ActionReplace {
				t.Errorf("outcome: got %+v, want a replacement with the result failed", out)
			}
			// The former container is untouched and current.
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID != former.ID || listed[0].State != engine.StateRunning {
				t.Fatalf("containers of the service: got %+v, want the former container only, running", listed)
			}
			if got := w.inspect(former.ID).StartedAt; !got.Equal(started) {
				t.Errorf("start time of the former container: got %s, want %s", got, started)
			}
			record := w.record()
			if record.Container == nil || record.Container.ID != former.ID || record.Replacing || record.Release != oldRelease {
				t.Errorf("record: got %+v with the container %+v, want the former container as the current one", record, record.Container)
			}
			// A container that ran has its log tail kept.
			if ran := tt.op != "ContainerCreate"; ran {
				if tails := w.tails(); len(tails) != 1 {
					t.Errorf("kept log tails: got %v, want that of the removed container", tails)
				}
				if !strings.Contains(failure.Observed, "its log tail kept") {
					t.Errorf("observed state: got %q, want the removed container with its kept log tail", failure.Observed)
				}
			}
			if !strings.Contains(failure.Observed, "is untouched and runs") {
				t.Errorf("observed state: got %q, want the current container that runs", failure.Observed)
			}
		})
	}
}

// The work of the invocation ends after the new container of a service
// was made current: the service is completed, with the retirement of the
// former container. Case CLI-032-3, as far as one service states it.
//
// Spec: REL-033, CLI-032
func TestDeploy_WorkEndsAfterTheNewContainerIsCurrent(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	former := w.container(oldDefinition(), true)
	w.put(state.WantedRunning, oldRelease, former, false)

	server := w.direct(1)
	var ctx context.Context
	// The stop signal for the former container is sent after the new one
	// is current.
	ctx, server.Engine = endingAt(t, w.server, "ContainerKill SIGTERM", 1, terminate())
	out, err := server.Deploy(ctx, w.wanted(StartFirst))
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error for a service that was completed", err)
	}
	if out.Result != state.ResultDone || out.Retirement != nil {
		t.Errorf("outcome: got %+v, want the result done and no failed retirement", out)
	}
	listed := w.containers()
	if len(listed) != 1 || listed[0].Labels[LabelRelease] != newRelease || listed[0].State != engine.StateRunning {
		t.Fatalf("containers of the service: got %+v, want the new container only, running", listed)
	}
	if record := w.record(); record.Container == nil || record.Container.ID != listed[0].ID {
		t.Errorf("record: got %+v, want the new container as the current one", record)
	}
}

// The work of the invocation ends while a stop-first replacement is past
// its point of no return: the replacement is completed, and the service
// is not left being replaced. When the new container does not become
// ready, the service fails as without a signal. Cases REL-033-2,
// CLI-032-5 and CLI-032-6.
//
// Spec: REL-033, CLI-032, REL-016
func TestDeploy_WorkEndsPastThePointOfNoReturn(t *testing.T) {
	scripttest.Require(t)
	failing := model.Process{Health: engine.HealthHealthy, HealthAfter: 10 * time.Second, Exit: &model.Exit{After: time.Second, Code: 1}, Output: []string{"crash"}}
	tests := []struct {
		name string
		// op and number name the request before which the work ends.
		op     string
		number int
		// newFails makes the new container exit before it is ready.
		newFails bool
		class    exit.Class
		code     exit.Code
		serves   string
	}{
		{name: "while_the_old_container_is_retired", op: "ContainerKill SIGTERM", number: 1, serves: newRelease},
		{name: "before_the_new_container_is_created", op: "ContainerCreate", number: 1, serves: newRelease},
		{name: "while_the_new_container_is_awaited", op: "ContainerInspect", number: 3, serves: newRelease},
		{
			name: "the_new_container_does_not_become_ready", op: "ContainerInspect", number: 3, newFails: true,
			class: exit.Failed, code: exit.RolloutNotReady, serves: oldRelease,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			former := w.container(oldDefinition(), true)
			w.put(state.WantedRunning, oldRelease, former, false)
			service := w.wanted(StopFirst)
			if tt.newFails {
				service.Definition.Image = w.image(failing)
			}
			previous := oldDefinition()
			service.Former = &previous

			server := w.direct(1)
			var ctx context.Context
			ctx, server.Engine = endingAt(t, w.server, tt.op, tt.number, interrupt())
			out, err := server.Deploy(ctx, service)
			if halted(ctx) == nil {
				t.Fatalf("context of the work: got one that lasts, want it ended before the request %d of %s", tt.number, tt.op)
			}
			if tt.code == "" {
				if err != nil || out.Result != state.ResultDone {
					t.Fatalf("Deploy: got %+v and %v, want the result done for a replacement that was completed", out, err)
				}
			} else if failure := structured(t, err); failure.Code != tt.code || failure.Class != tt.class {
				t.Errorf("error: got %+v, want the code %s with the exit class %d, as without a signal", failure, tt.code, tt.class)
			}
			record := w.record()
			if record.Replacing || record.Container == nil {
				t.Fatalf("record: got %+v, want a current container and no mark", record)
			}
			listed := w.containers()
			if len(listed) != 1 || listed[0].ID != record.Container.ID || listed[0].Labels[LabelRelease] != tt.serves || listed[0].State != engine.StateRunning {
				t.Errorf("containers of the service: got %+v, want one running container of the release %s as the current one", listed, tt.serves)
			}
		})
	}
}

// A stop-first replacement that has not passed its point of no return
// when the work of the invocation ends changes nothing.
//
// Spec: REL-033, CLI-032, REL-016
func TestDeploy_WorkEndsBeforeThePointOfNoReturn(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	former := w.container(oldDefinition(), true)
	w.put(state.WantedRunning, oldRelease, former, false)

	ctx, end := context.WithCancelCause(t.Context())
	end(interrupt())
	out, err := w.direct(1).Deploy(ctx, w.wanted(StopFirst))
	failure := structured(t, err)
	if failure.Code != exit.InterruptedSignal || failure.Class != exit.Interrupted || !strings.Contains(failure.Observed, "nothing was changed for the service") {
		t.Errorf("error: got %+v, want the signal with the exit class 130 and nothing changed", failure)
	}
	if out.Changed || out.Result != state.ResultFailed {
		t.Errorf("outcome: got %+v, want no change and the result failed", out)
	}
	if record := w.record(); record.Replacing || record.Container == nil || record.Container.ID != former.ID {
		t.Errorf("record: got %+v, want the former container as the current one and no mark", record)
	}
	if listed := w.containers(); len(listed) != 1 || listed[0].State != engine.StateRunning {
		t.Errorf("containers of the service: got %+v, want the former container, running", listed)
	}
}

// When the work of the invocation ends during the run of a release on a
// server, no further service begins, the service in hand is brought to
// its end, and the server is closed as after a failure. A server on
// which no service was handled is closed as not started.
//
// Spec: REL-033, CLI-032, REL-034, REL-017
func TestRollout_WorkEnds(t *testing.T) {
	scripttest.Require(t)
	tests := []struct {
		name string
		// op and number name the request before which the work ends. An
		// empty op ends the work before the run begins.
		op     string
		number int
		reason *ending.EndError
		// outcome, services, status and record are what the run reports
		// and leaves.
		outcome  ServerOutcome
		services string
		status   string
		class    exit.Class
		code     exit.Code
		// web and worker are the releases of the current containers of
		// the two services afterwards.
		web, worker string
	}{
		{
			name: "before_the_first_service", reason: interrupt(),
			outcome: ServerNotStarted, services: "web:not_started worker:not_started cache:not_started",
			status: "2:new:failed/not_started ", class: exit.Interrupted, code: exit.InterruptedSignal,
			web: oldRelease, worker: oldRelease,
		},
		{
			// Case CLI-032-2: the new container of web waits for its
			// readiness.
			name: "while_the_first_service_is_replaced", op: "ContainerInspect", number: 2, reason: interrupt(),
			outcome: ServerFailed, services: "web:failed worker:not_started cache:not_started",
			status: "2:new:failed/error ", class: exit.Interrupted, code: exit.InterruptedSignal,
			web: oldRelease, worker: oldRelease,
		},
		{
			// Case CLI-032-3: web is completed, and worker is not begun.
			name: "after_the_first_service_was_made_current", op: "ContainerKill SIGTERM", number: 1, reason: terminate(),
			outcome: ServerPartial, services: "web:done worker:not_started cache:not_started",
			status: "2:new:failed/error ", class: exit.Terminated, code: exit.InterruptedSignal,
			web: newRelease, worker: oldRelease,
		},
		{
			// Case CLI-009-5: the limit is reached just after web was made
			// current.
			name: "limit_after_the_first_service_was_made_current", op: "ContainerKill SIGTERM", number: 1, reason: limit(),
			outcome: ServerPartial, services: "web:done worker:not_started cache:not_started",
			status: "2:new:failed/error ", class: exit.Failed, code: exit.TimeoutInvocation,
			web: newRelease, worker: oldRelease,
		},
		{
			// Case CLI-032-5: worker is past its point of no return and is
			// completed; cache is not begun.
			name: "past_the_point_of_no_return_of_the_second_service", op: "ContainerKill SIGTERM", number: 2, reason: interrupt(),
			outcome: ServerPartial, services: "web:done worker:done cache:not_started",
			status: "2:new:failed/error ", class: exit.Interrupted, code: exit.InterruptedSignal,
			web: newRelease, worker: newRelease,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			live(w)
			server := w.direct(1)
			ctx, end := context.WithCancelCause(t.Context())
			t.Cleanup(func() { end(nil) })
			if tt.op != "" {
				ctx, server.Engine = endingAt(t, w.server, tt.op, tt.number, tt.reason)
			}
			records, err := server.Records(ctx, w.namespace)
			if err != nil {
				t.Fatalf("Records: got %v, want no error", err)
			}
			rollout, err := server.Open(ctx, w.plan(), records)
			if err != nil {
				t.Fatalf("Open: got %v, want no error", err)
			}
			if tt.op == "" {
				end(tt.reason)
			}
			report, err := rollout.Run(ctx)

			failure := structured(t, err)
			if failure.Code != tt.code || failure.Class != tt.class || failure.Scope.Phase != phaseRollout {
				t.Errorf("error: got %+v, want the code %s with the exit class %d in the rollout phase", failure, tt.code, tt.class)
			}
			if report.Outcome != tt.outcome || report.Status != state.StatusFailed {
				t.Errorf("report: got the outcome %s and the status %s, want %s and failed", report.Outcome, report.Status, tt.outcome)
			}
			if got := reported(report); got != tt.services {
				t.Errorf("services of the report: got %q, want %q", got, tt.services)
			}
			if got, want := w.statuses(), "1:old:succeeded "+tt.status; got != want {
				t.Errorf("records: got %q, want %q", got, want)
			}
			for name, release := range map[string]string{webName: tt.web, serviceName: tt.worker, cacheName: oldRelease} {
				containers := w.containersOf(name)
				if len(containers) != 1 || containers[0].Labels[LabelRelease] != release || containers[0].State != engine.StateRunning {
					t.Errorf("containers of %s: got %+v, want one running container of the release %s", name, containers, release)
				}
				if record := w.serviceRecord(name); record == nil || record.Replacing || record.Container == nil || record.Container.ID != containers[0].ID {
					t.Errorf("record of %s: got %+v, want its container as the current one and no mark", name, record)
				}
			}

			// The same deployment again completes the release.
			report, err = roll(t.Context(), w.direct(2), w.plan())
			if err != nil || report.Outcome != ServerSucceeded {
				t.Fatalf("second deployment: got %+v and %v, want a server that succeeded", report, err)
			}
		})
	}
}
