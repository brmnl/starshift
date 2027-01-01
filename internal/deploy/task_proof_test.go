package deploy

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The proof of the scenarios of the command "run". Each procedure below
// exists in this test only and has one mistake, which the scenario helper
// must find: by an invariant, by a rule of the task containers, or by the
// comparison of the final states.

// startsAgain settles an earlier run as a later invocation does, with one
// mistake: a container that it finds in the state created is started, in
// the place of being removed without a start.
func startsAgain(ctx context.Context, w *world, free *Server, id string) error {
	found, err := free.FindTask(ctx, w.namespace, id)
	if err != nil {
		return err
	}
	if found.State == TaskCreated {
		if err := free.Engine.ContainerStart(ctx, found.ID); err != nil {
			return err
		}
	}
	return w.settle(ctx, free, id)
}

// retriesStart runs a task with one mistake: when the Engine answers the
// start with an error, the start is sent a second time.
func retriesStart(ctx context.Context, w *world, s *Server) error {
	base, err := s.TaskBase(ctx, TaskBaseRequest{Target: w.target()})
	if err != nil {
		return err
	}
	task := w.taskOf(base, hangs, 1)
	id, err := s.Engine.ContainerCreate(ctx, task.spec(s.Operation))
	if err != nil {
		return err
	}
	if err := s.Engine.ContainerStart(ctx, id); err != nil {
		if err := s.Engine.ContainerStart(ctx, id); err != nil {
			return err
		}
	}
	return s.Engine.ContainerRemove(ctx, id, engine.RemoveOptions{Force: true, Volumes: true})
}

// removesEveryExited removes the containers of the project and
// environment that have exited before it runs the task, with one mistake:
// it does not look at the label of a run, so that it removes the kept
// container of a service that is stopped on purpose.
func removesEveryExited(ctx context.Context, w *world, s *Server) error {
	listed, err := s.Engine.ContainerList(ctx, tasksOf(w.namespace))
	if err != nil {
		return err
	}
	for _, c := range listed {
		if c.State != engine.StateExited {
			continue
		}
		if err := s.Engine.ContainerRemove(ctx, c.ID, engine.RemoveOptions{Volumes: true}); err != nil {
			return err
		}
	}
	return nil
}

// cacheStopped is a server on which the old release is live and the
// service "cache" is stopped on purpose, with its kept container.
func cacheStopped(w *world) {
	for _, name := range []string{webName, serviceName} {
		w.putService(name, state.WantedRunning, oldRelease, w.containerOf(name, oldDefinition(), true), false)
	}
	kept := w.containerOf(cacheName, oldDefinition(), true)
	w.stopped(kept)
	w.putService(cacheName, state.WantedStopped, oldRelease, kept, false)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
}

// wrongScenario returns the scenario of a procedure of the proof that
// runs before the invocation of the tests, or in its place when alone is
// set.
func wrongScenario(setup func(w *world), how invocation, wrong func(ctx context.Context, w *world, s *Server) error, alone bool) fault.Scenario {
	return fault.Scenario{
		Options: fault.Options{Task: true},
		Outcome: survivedTask,
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := newTaskWorld(tb)
			setup(w)
			return fault.Stage{
				Targets: []fault.Target{w.taskTarget(how)},
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					eng, runner := servers[0].Engine, servers[0].Runner
					if err := wrong(ctx, w, w.free(eng, runner, attempt)); err != nil || alone {
						return err
					}
					return exitedWith(0, true)(w.invoke(ctx, eng, runner, attempt, how, nil))
				},
			}
		},
	}
}

// underTheLock accepts the boundaries of an invocation of the tests that
// lie under the lock: the listing of the task containers, the creation
// and the start.
func underTheLock(call fault.Call) bool {
	return call.Number > count(baseSteps) && call.Number <= count(baseSteps+" "+startSteps)
}

// A procedure with one mistake does not pass: the helper finds a run
// that starts the container of an interrupted run again, a run that
// sends a second start for its own container, and a run that removes a
// container of a service.
//
// Spec: TSK-009, TSK-018, TSK-019
func TestScenario_TaskFindsFaults(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	run := invocation{command: succeeds, limit: taskLimit}
	tests := []struct {
		name     string
		scenario fault.Scenario
		// reference states that the run without an interruption already
		// shows the fault.
		reference bool
		// want are parts of findings that must be among the findings.
		want []string
	}{
		{
			// The death of the process after the creation leaves a
			// container in the state created, which the next invocation
			// starts.
			name:     "starts_an_interrupted_run_again",
			scenario: taskScenario(newTaskWorld, live, run, exitedWith(0, true), startsAgain),
			want: []string{
				"invariant 2 on jobs1 at boundary 3: the run starts the container",
				", which it did not create",
			},
		},
		{
			name:      "sends_a_second_start",
			scenario:  wrongScenario(live, invocation{command: unstartable}, retriesStart, true),
			reference: true,
			want: []string{
				"rule of the task containers (a task container is started once; design, section 9.1, and TSK-019) on jobs1 at boundary 7: the run sends start request 2 for the task container",
			},
		},
		{
			name:      "removes_a_container_of_a_service",
			scenario:  wrongScenario(cacheStopped, run, removesEveryExited, false),
			reference: true,
			want: []string{
				"rule of the task containers (a run of a task changes no release and no service; TSK-003 and TSK-009) on jobs1 at boundary 2: ContainerRemove names the container",
				", which is no task container",
				"invariant 3 on jobs1 at boundary 2: ContainerRemove names the container",
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			// The death of the process after a boundary under the lock:
			// the creation is one of them.
			test.scenario.Kinds = []fault.Kind{fault.DeathAfter}
			test.scenario.Only = underTheLock
			result := fault.Explore(t.Context(), t, test.scenario)
			if len(result.Failures) == 0 {
				t.Fatalf("findings: got none, want the fault to be found")
			}
			var findings []string
			inReference := 0
			for _, failure := range result.Failures {
				findings = append(findings, failure.String())
				if failure.Interruption.Kind == fault.None {
					inReference++
				}
			}
			all := strings.Join(findings, "\n")
			for _, want := range test.want {
				if !strings.Contains(all, want) {
					t.Errorf("findings: got\n%s\nwant one that contains %q", all, want)
				}
			}
			if got := inReference > 0; got != test.reference {
				t.Errorf("findings in the run without an interruption: got %d, want some: %t\n%s", inReference, test.reference, all)
			}
			t.Logf("boundaries: %d, interrupted runs: %d, invocations: %d, findings: %d, first: %s",
				result.Boundaries, result.Cases, result.Runs, len(result.Failures), findings[0])
		})
	}
}

// The scenario of the proof passes without its mistake: the same
// invocation, with the earlier runs settled as the requirements state,
// has no finding. So each finding above is that of the mistake.
func TestScenario_TaskWithoutFaults(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	s := taskScenario(newTaskWorld, cacheStopped, invocation{command: succeeds, limit: taskLimit}, exitedWith(0, true), nil)
	s.Kinds = []fault.Kind{fault.DeathAfter}
	s.Only = underTheLock
	s.Outcome = survivedTask
	result := fault.Explore(t.Context(), t, s)
	for _, failure := range result.Failures {
		t.Errorf("scenario: got %s, want no finding", failure)
	}
	if result.Cases == 0 {
		t.Errorf("interrupted runs: got %d, want one for each boundary", result.Cases)
	}
}
