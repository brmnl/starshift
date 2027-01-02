package deploy

import (
	"context"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/state"
)

// The fault-injection scenarios of the procedures (plan 0002, "Fault
// injection"): each procedure from each starting state of the table of
// docs/design/design.md, section 5.7, that applies to it. A scenario runs
// the procedure without an interruption, then with an interruption at
// every step boundary, each followed by the checks of the invariants, by
// a second run and by the comparison of the final states.

// The scenarios run with one of three parts of the matrix on every pull
// request, and with the complete matrix when the flag -full is given:
//
//   - every kind of interruption at every boundary (nil). The scenarios
//     that begin with a service as an uninterrupted run left it run this
//     way.
//   - sample: the death of the process after each boundary. A scenario
//     that begins with what an interrupted run left is the second half of
//     a pair of interruptions, which the plan leaves to the nightly run.
//   - reference: the run without an interruption only. It shows that the
//     procedure converges from the starting state.
func sample() []fault.Kind    { return []fault.Kind{fault.DeathAfter} }
func reference() []fault.Kind { return []fault.Kind{} }

// deploy returns the procedure Deploy for the new release in a mode.
func deploy(mode Mode) func(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		service := w.wanted(mode)
		former := oldDefinition()
		service.Former = &former
		return s.Deploy(ctx, service)
	}
}

// deployOld is the procedure Deploy for the old release: the definition
// that the containers of the starting states have.
func deployOld(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Deploy(ctx, Service{Target: w.target(), Mode: StartFirst, Definition: oldDefinition()})
}

// stop and remove are the procedures Stop and Remove.
func stop(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Stop(ctx, w.target(), drainTimeout)
}

func remove(ctx context.Context, w *world, s *Server) (Outcome, error) {
	return s.Remove(ctx, w.target())
}

// The starting states. Each is what a run of the table of section 5.7
// left, or the state before a first run.

// serving is the state before a replacement: the container of the old
// release runs and is current.
func serving(w *world) {
	w.put(state.WantedRunning, oldRelease, w.container(oldDefinition(), true), false)
}

// diedBeforeCurrent is row 1 of the table: the run died before the
// current container changed. The current container is untouched, and a
// new container runs as a leftover beside one that was never started.
func diedBeforeCurrent(w *world) {
	serving(w)
	w.container(newDefinition(), true)
	w.container(newDefinition(), false)
}

// diedAfterCurrent is row 2 of the table: the run died after the current
// container changed. The new container is current, and the former one
// still runs.
func diedAfterCurrent(w *world) {
	w.container(oldDefinition(), true)
	w.put(state.WantedRunning, newRelease, w.container(newDefinition(), true), false)
}

// diedAfterMark is row 3 of the table: the run died after the point of no
// return, before a container was made current. The record carries the
// mark, the old container still runs, and a new container has run.
func diedAfterMark(w *world) {
	w.container(oldDefinition(), true)
	w.container(newDefinition(), true)
	w.put(state.WantedRunning, newRelease, nil, true)
}

// stopInterrupted is a stop that died after its record was written: the
// service is recorded as stopped, and its container still runs.
func stopInterrupted(w *world) {
	w.put(state.WantedStopped, oldRelease, w.container(oldDefinition(), true), false)
}

// keptStopped is a service that is stopped on purpose, with its kept
// container of the old release.
func keptStopped(w *world) {
	kept := w.container(oldDefinition(), true)
	w.stopped(kept)
	w.put(state.WantedStopped, oldRelease, kept, false)
}

// removalInterrupted is a removal that died after its record was
// written: the service is recorded as removed, and its former container
// still runs.
func removalInterrupted(w *world) {
	w.container(oldDefinition(), true)
	w.put(state.WantedRemoved, oldRelease, nil, false)
}

// Spec: REL-015, REL-032, REL-037, STA-012, STA-020, STA-021, SVC-025, DAT-029
func TestScenario_StartFirst(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		kinds []fault.Kind
		// want are the boundaries of the run without an interruption.
		want string
	}{
		{
			name: "first_container", setup: func(*world) {}, kinds: reference(),
			want: "ContainerList state-read state-write ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
		{
			name: "replacement", setup: serving,
			want: "ContainerList state-read ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
				"ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove",
		},
		{
			name: "died_before_the_current_container_changed", setup: diedBeforeCurrent, kinds: sample(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove ContainerLogs ContainerRemove " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
				"ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove",
		},
		{
			name: "died_after_the_current_container_changed", setup: diedAfterCurrent, kinds: sample(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove",
		},
		{
			name: "died_after_the_point_of_no_return", setup: diedAfterMark, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove " +
				"ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenario(tt.setup, deploy(StartFirst)), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Spec: REL-016, REL-032, REL-037, STA-012, STA-020, STA-021, SVC-023, SVC-025
func TestScenario_StopFirst(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		kinds []fault.Kind
		want  string
	}{
		{
			name: "first_container", setup: func(*world) {}, kinds: reference(),
			want: "ContainerList state-read state-write ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
		{
			name: "replacement", setup: serving,
			want: "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
		{
			name: "died_before_the_point_of_no_return", setup: diedBeforeCurrent, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove ContainerLogs ContainerRemove " +
				"state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
		{
			name: "died_after_the_point_of_no_return", setup: diedAfterMark, kinds: sample(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove " +
				"ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write",
		},
		{
			name: "died_after_the_current_container_changed", setup: diedAfterCurrent, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenario(tt.setup, deploy(StopFirst)), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Spec: SVC-051, SVC-052, STA-021, SVC-025
func TestScenario_Stop(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(w *world)
		procedure func(ctx context.Context, w *world, s *Server) (Outcome, error)
		kinds     []fault.Kind
		want      string
	}{
		{
			name: "running_service", setup: serving, procedure: stop,
			want: "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait",
		},
		{
			name: "stop_interrupted", setup: stopInterrupted, procedure: stop, kinds: sample(),
			want: "ContainerList state-read ContainerInspect ContainerUpdate ContainerKill ContainerWait",
		},
		{
			name: "service_with_leftovers", setup: diedBeforeCurrent, procedure: stop, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove ContainerLogs ContainerRemove " +
				"state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait",
		},
		{
			// A deployment of the release of the kept container completes
			// the stop and creates nothing.
			name: "stop_interrupted_then_deployment", setup: stopInterrupted, procedure: deployOld, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerUpdate ContainerKill ContainerWait",
		},
		{
			// A deployment that changes the definition takes the kept
			// container out by one write and removes it.
			name: "stopped_service_with_a_changed_definition", setup: keptStopped, procedure: deploy(StartFirst), kinds: sample(),
			want: "ContainerList state-read state-write ContainerRemove",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenario(tt.setup, tt.procedure), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Spec: REL-022, STA-021, DAT-029
func TestScenario_Remove(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		kinds []fault.Kind
		want  string
	}{
		{
			name: "running_service", setup: serving,
			want: "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove state-remove",
		},
		{
			name: "removal_interrupted", setup: removalInterrupted, kinds: sample(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove state-remove",
		},
		{
			name: "stopped_service", setup: keptStopped, kinds: reference(),
			want: "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerRemove state-remove",
		},
		{
			name: "service_being_replaced", setup: diedAfterMark, kinds: reference(),
			want: "ContainerList state-read ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove " +
				"ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove state-write state-remove",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := explore(t, scenario(tt.setup, remove), tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}
