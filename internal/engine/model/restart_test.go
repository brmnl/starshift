package model

import (
	"context"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// What the restart manager does after the process of a container ended,
// by its policy and by the requests before the end: the policies (F-084,
// F-535), the cancellation by a kill request (F-522, F-523), the mark of a
// manual stop (F-524, F-525), and the update of the policy (F-086, F-087,
// F-536).
func TestRestartManager(t *testing.T) {
	ctx := context.Background()
	const quit = "SIGQUIT"
	// The process ends one second after SIGTERM and after SIGQUIT, with
	// the exit status 1.
	signals := map[string]Reaction{"SIGTERM": {After: time.Second, Code: 1}, quit: {After: time.Second, Code: 1}}
	tests := []struct {
		name       string
		policy     engine.RestartPolicy
		stopSignal string
		process    Process
		// update is a policy that a request sets while the container
		// runs; signal is a signal that a request sends then.
		update engine.RestartPolicy
		signal string
		// want is the state one minute after the end of the process.
		want engine.State
	}{
		{name: "no_and_exit", policy: engine.RestartNo, process: Process{Exit: &Exit{After: time.Second, Code: 1}}, want: engine.StateExited},
		{name: "empty_policy_and_exit", process: Process{Exit: &Exit{After: time.Second, Code: 1}}, want: engine.StateExited},
		{name: "always_and_exit_with_zero", policy: engine.RestartAlways, process: Process{Exit: &Exit{After: time.Second}}, want: engine.StateRunning},
		{name: "unless_stopped_and_exit", policy: engine.RestartUnlessStopped, process: Process{Exit: &Exit{After: time.Second, Code: 1}}, want: engine.StateRunning},
		{name: "on_failure_and_exit_with_zero", policy: engine.RestartOnFailure, process: Process{Exit: &Exit{After: time.Second}}, want: engine.StateExited},
		{name: "on_failure_and_exit_with_one", policy: engine.RestartOnFailure, process: Process{Exit: &Exit{After: time.Second, Code: 1}}, want: engine.StateRunning},

		{name: "always_and_default_stop_signal", policy: engine.RestartAlways, process: Process{Signals: signals}, signal: "SIGTERM", want: engine.StateExited},
		{name: "always_and_own_stop_signal", policy: engine.RestartAlways, stopSignal: quit, process: Process{Signals: signals}, signal: quit, want: engine.StateExited},
		{name: "always_and_kill", policy: engine.RestartAlways, stopSignal: quit, process: Process{Signals: signals}, signal: "SIGKILL", want: engine.StateExited},
		{name: "always_and_any_signal_without_a_stop_signal", policy: engine.RestartAlways, process: Process{Signals: signals}, signal: quit, want: engine.StateExited},
		{name: "always_and_a_signal_other_than_the_stop_signal", policy: engine.RestartAlways, stopSignal: quit, process: Process{Signals: signals}, signal: "SIGTERM", want: engine.StateRunning},
		{name: "on_failure_and_a_signal_other_than_the_stop_signal", policy: engine.RestartOnFailure, stopSignal: quit, process: Process{Signals: signals}, signal: "SIGTERM", want: engine.StateRunning},
		{name: "unless_stopped_and_a_signal_other_than_the_stop_signal", policy: engine.RestartUnlessStopped, stopSignal: quit, process: Process{Signals: signals}, signal: "SIGTERM", want: engine.StateExited},

		{name: "updated_to_no_and_exit", policy: engine.RestartAlways, process: Process{Exit: &Exit{After: time.Second, Code: 1}}, update: engine.RestartNo, want: engine.StateExited},
		{name: "updated_to_always_and_exit", policy: engine.RestartNo, process: Process{Exit: &Exit{After: time.Second, Code: 1}}, update: engine.RestartAlways, want: engine.StateRunning},
		{name: "updated_to_no_and_a_signal_other_than_the_stop_signal", policy: engine.RestartAlways, stopSignal: quit, process: Process{Signals: signals}, update: engine.RestartNo, signal: "SIGTERM", want: engine.StateExited},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			// A second process of the same script would end again, so
			// the state is read at a time at which it runs.
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: test.policy, StopSignal: test.stopSignal}, test.process)
			if test.update != "" {
				expect(t, "ContainerUpdate", s.ContainerUpdate(ctx, id, test.update), wantOK)
			}
			if test.signal != "" {
				expect(t, "ContainerKill", s.ContainerKill(ctx, id, test.signal), wantOK)
			}
			// The process has ended after a second; the first restart
			// follows 100 ms later (F-089).
			s.Clock().Advance(time.Second + 500*time.Millisecond)
			if got := stateOf(ctx, t, s, id); got != test.want {
				t.Errorf("state after the end of the process: got %q, want %q", got, test.want)
			}
		})
	}
}

// The delay of a restart starts at 100 ms, doubles up to 1 min and starts
// anew after 10 s of running (F-089). Each restart is a new start with a
// new start time.
func TestRestartManager_Delay(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	clock := s.Clock()
	started := clock.Now()
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartAlways}, Process{Exit: &Exit{After: time.Second, Code: 1}})

	delay := 100 * time.Millisecond
	for round := range 12 {
		// The process ends one second after its start.
		clock.advanceTo(started.Add(time.Second))
		if got := stateOf(ctx, t, s, id); got != engine.StateRestarting {
			t.Fatalf("round %d, state after the exit: got %q, want %q", round, got, engine.StateRestarting)
		}
		clock.advanceTo(started.Add(time.Second + delay - time.Millisecond))
		if got := stateOf(ctx, t, s, id); got != engine.StateRestarting {
			t.Fatalf("round %d, state before the delay of %v has passed: got %q, want %q", round, delay, got, engine.StateRestarting)
		}
		clock.advanceTo(started.Add(time.Second + delay))
		c := inspect(ctx, t, s, id)
		if c.State != engine.StateRunning || !c.StartedAt.Equal(started.Add(time.Second+delay)) {
			t.Fatalf("round %d, state and start time after the delay of %v: got %q and %v, want running and %v",
				round, delay, c.State, c.StartedAt, started.Add(time.Second+delay))
		}
		started = c.StartedAt
		delay = min(2*delay, time.Minute)
	}
}

// The delay starts anew after a process ran for ten seconds (F-089).
func TestRestartManager_DelayStartsAnew(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	clock := s.Clock()
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartAlways}, Process{Exit: &Exit{After: 10 * time.Second, Code: 1}})
	for round := range 3 {
		started := inspect(ctx, t, s, id).StartedAt
		clock.advanceTo(started.Add(10*time.Second + 100*time.Millisecond))
		c := inspect(ctx, t, s, id)
		if c.State != engine.StateRunning || !c.StartedAt.Equal(started.Add(10*time.Second+100*time.Millisecond)) {
			t.Fatalf("round %d: got %q, started at %v, want running, started 100ms after the exit", round, c.State, c.StartedAt)
		}
	}
}

// A kill request for a container in the state restarting answers 204 and
// sends no signal. It cancels the pending restart when the signal is
// SIGKILL or the stop signal, or the container has no stop signal;
// another signal leaves the restart pending (F-671). An update of the
// policy does not cancel a restart that is already scheduled: the
// container is started once more (F-537).
func TestRestartManager_Restarting(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name       string
		stopSignal string
		signal     string
		update     engine.RestartPolicy
		// want is the state after the delay; later the state after the
		// process that was started then has ended.
		want  engine.State
		later engine.State
	}{
		{name: "stop_signal", stopSignal: "SIGQUIT", signal: "SIGQUIT", want: engine.StateExited, later: engine.StateExited},
		{name: "kill", stopSignal: "SIGQUIT", signal: "SIGKILL", want: engine.StateExited, later: engine.StateExited},
		{name: "any_signal_without_a_stop_signal", signal: "SIGHUP", want: engine.StateExited, later: engine.StateExited},
		{name: "another_signal", stopSignal: "SIGQUIT", signal: "SIGTERM", want: engine.StateRunning, later: engine.StateRestarting},
		{name: "policy_set_to_no", update: engine.RestartNo, want: engine.StateRunning, later: engine.StateExited},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := newServer(t)
			id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartAlways, StopSignal: test.stopSignal},
				Process{Exit: &Exit{After: time.Second, Code: 1}})
			s.Clock().Advance(time.Second + 50*time.Millisecond)
			if got := stateOf(ctx, t, s, id); got != engine.StateRestarting {
				t.Fatalf("state after the exit: got %q, want %q", got, engine.StateRestarting)
			}
			if test.signal != "" {
				expect(t, "ContainerKill", s.ContainerKill(ctx, id, test.signal), wantOK)
			}
			if test.update != "" {
				expect(t, "ContainerUpdate", s.ContainerUpdate(ctx, id, test.update), wantOK)
			}
			s.Clock().Advance(100 * time.Millisecond)
			if got := stateOf(ctx, t, s, id); got != test.want {
				t.Errorf("state after the delay: got %q, want %q", got, test.want)
			}
			s.Clock().Advance(time.Second)
			if got := stateOf(ctx, t, s, id); got != test.later {
				t.Errorf("state a second later: got %q, want %q", got, test.later)
			}
		})
	}
}

// An update with an empty policy changes nothing (F-087). An update of a
// container that has stopped is accepted (F-086).
func TestContainerUpdate(t *testing.T) {
	ctx := context.Background()
	s := newServer(t)
	id := run(ctx, t, s, engine.ContainerSpec{Name: "web-a", RestartPolicy: engine.RestartUnlessStopped}, Process{})
	expect(t, "ContainerUpdate with an empty policy", s.ContainerUpdate(ctx, id, ""), wantOK)
	if got := inspect(ctx, t, s, id).RestartPolicy; got != engine.RestartUnlessStopped {
		t.Errorf("policy after an empty update: got %q, want %q", got, engine.RestartUnlessStopped)
	}
	expect(t, "ContainerKill", s.ContainerKill(ctx, id, "SIGKILL"), wantOK)
	expect(t, "ContainerUpdate of a stopped container", s.ContainerUpdate(ctx, id, engine.RestartNo), wantOK)
	if got := inspect(ctx, t, s, id).RestartPolicy; got != engine.RestartNo {
		t.Errorf("policy after the update: got %q, want %q", got, engine.RestartNo)
	}
}
