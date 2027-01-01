package deploy

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The fault-injection scenarios of the command "run" on one server (plan
// 0002, "Fault injection"): a run of the task "migrate", based on the
// service "worker", on a server on which the old release is live.
//
// An invocation of "run" is no command that converges: each one is a new
// run with a new run identifier (STA-021, TSK-018). What a scenario
// checks after an interruption is therefore what the requirements state
// for the next invocation: it observes every earlier run by its run
// identifier, never starts its container, awaits or clears it, and then
// runs the task anew. The final state is that of one run without an
// interruption, and no task container is started twice or by a run that
// did not create it.
//
// The boundaries of an invocation lie in three parts: what it reads
// before it takes the lock, what it does under the lock, and what it does
// to its own container without the lock. The lock can be lost only while
// it is held, so the interruption LockLost is applied to the boundaries
// under the lock, and every other kind to all of them.

// The boundaries of the parts of an invocation, as the run without an
// interruption shows them.
const (
	// baseSteps reads the image of the base service: its containers, its
	// record, and the record of the release of its current container.
	baseSteps = "ContainerList state-read state-list state-read"
	// startSteps lists the task containers, reads the labels of the image,
	// creates the container of the run and starts it.
	startSteps = "ContainerList ImageInspect ContainerCreate ContainerStart"
	// exitSteps awaits a task that ends by itself and reads its log.
	exitSteps = "ContainerInspect ContainerWait ContainerLogs"
	// stopSteps awaits a task until its time limit or a signal, stops it,
	// keeps its log tail and removes its container.
	stopSteps = "ContainerInspect ContainerWait ContainerKill ContainerWait ContainerLogs ContainerRemove"
	// The steps of an invocation that takes the output of its task while
	// it runs: the log is followed first, and the wait is sent when the
	// followed log has ended.
	followedExitSteps = "ContainerInspect ContainerFollow ContainerWait ContainerLogs"
	followedStopSteps = "ContainerInspect ContainerFollow ContainerWait ContainerKill ContainerWait ContainerLogs ContainerRemove"
)

// pulledImage is an image that the server does not hold and that the
// registry of the model holds.
const pulledImage = "registry.example.com/shop/worker@sha256:6666666666666666666666666666666666666666666666666666666666666666"

// withoutContainer is a server on which the service "worker" has no
// current container: a run of the new release failed after it had
// retired the old one. The record of that release names an image that
// the server does not hold any more.
func withoutContainer(w *world) {
	for _, name := range []string{cacheName, webName} {
		w.putService(name, state.WantedRunning, oldRelease, w.containerOf(name, oldDefinition(), true), false)
	}
	w.putService(serviceName, state.WantedRunning, newRelease, nil, false)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
	failed := w.past(2, newRelease, state.StatusFailed)
	entry := failed.Services[serviceName]
	entry.Image = pulledImage
	failed.Services[serviceName] = entry
	w.putRelease(failed)
	w.server.Publish(taskImage(), pulledImage)
}

// count returns the number of boundaries that a part names.
func count(steps string) int {
	return len(strings.Fields(steps))
}

// Spec: TSK-004, TSK-008, TSK-009, TSK-010, TSK-011, TSK-012, TSK-013, TSK-017, TSK-018, TSK-019, STA-008, STA-012, STA-021, SVC-025, DAT-029
func TestScenario_Task(t *testing.T) {
	tests := []struct {
		name  string
		setup func(w *world)
		how   invocation
		// want states how the invocation ends without an interruption.
		want func(ended) error
		// base, locked and rest are the boundaries of the three parts of
		// the run without an interruption.
		base, locked, rest string
		// from is the first boundary that is interrupted without the flag
		// -full: a scenario that begins as another one limits itself to
		// the boundaries that it adds. Zero means every boundary.
		from int
	}{
		{
			// The task ends with the exit status 0, and its container is
			// removed.
			name: "exits_with_0", setup: live, how: invocation{command: succeeds, limit: taskLimit}, want: exitedWith(0, true),
			base: baseSteps, locked: startSteps, rest: exitSteps + " ContainerRemove",
		},
		{
			// The task ends with another exit status, and its container
			// is kept.
			name: "exits_with_another_status", setup: live, how: invocation{command: fails, limit: taskLimit}, want: exitedWith(3, false),
			base: baseSteps, locked: startSteps, rest: exitSteps, from: count(baseSteps+" "+startSteps) + 1,
		},
		{
			name: "ended_by_its_time_limit", setup: live, how: invocation{command: hangs, limit: taskLimit}, want: timedOut,
			base: baseSteps, locked: startSteps, rest: stopSteps, from: count(baseSteps+" "+startSteps) + 1,
		},
		{
			// The Engine answers the start with an error: the container
			// is removed under the lock, and nothing is awaited.
			name: "fails_to_start", setup: live, how: invocation{command: unstartable, limit: taskLimit}, want: failedToStart,
			base: baseSteps, locked: startSteps + " ContainerLogs ContainerRemove", from: count(baseSteps+" ContainerList ImageInspect ContainerCreate") + 1,
		},
		{
			// The server does not hold the image: it is pulled by its
			// digest, and its labels are read before the creation.
			name: "image_pulled_first", setup: withoutContainer, how: invocation{command: succeeds, limit: taskLimit}, want: exitedWith(0, true),
			base: baseSteps, locked: "ContainerList ImageInspect ImagePull ImageInspect ContainerCreate ContainerStart", rest: exitSteps + " ContainerRemove",
			from: count(baseSteps+" ContainerList") + 1,
		},
		{
			// An interrupt signal arrives while the invocation waits.
			name: "cancelled_by_a_signal", setup: live, how: invocation{command: hangs, limit: taskLimit, through: signalWhileWaiting}, want: cancelled,
			base: baseSteps, locked: startSteps, rest: stopSteps, from: count(baseSteps+" "+startSteps) + 1,
		},
		{
			// The connection is lost while the invocation waits and is
			// restored: the run is found by its run identifier and
			// awaited.
			name: "connection_lost_while_it_runs", setup: live, how: invocation{command: succeeds, limit: taskLimit, through: drop, restores: true}, want: exitedWith(0, true),
			base: baseSteps, locked: startSteps,
			rest: "ContainerInspect ContainerWait ContainerList ContainerInspect " + exitSteps + " ContainerRemove",
			from: count(baseSteps+" "+startSteps) + 1,
		},
	}
	// The same ends for an invocation that takes the output of its task
	// while it runs, as the command does (TSK-010).
	followed := []struct {
		name string
		how  invocation
		want func(ended) error
		rest string
	}{
		{name: "followed_and_exits_with_0", how: invocation{command: succeeds, limit: taskLimit, follows: true}, want: with("migrating\nmigrated\n", exitedWith(0, true)), rest: followedExitSteps + " ContainerRemove"},
		{name: "followed_and_exits_with_another_status", how: invocation{command: fails, limit: taskLimit, follows: true}, want: with("migrating\nthe migration failed\n", exitedWith(3, false)), rest: followedExitSteps},
		{name: "followed_and_ended_by_its_time_limit", how: invocation{command: hangs, limit: taskLimit, follows: true}, want: with("waiting\n", timedOut), rest: followedStopSteps},
		{name: "followed_and_cancelled_by_a_signal", how: invocation{command: hangs, limit: taskLimit, follows: true, through: signalWhileWaiting}, want: with("waiting\n", cancelled), rest: followedStopSteps},
	}
	for _, tt := range followed {
		tests = append(tests, struct {
			name               string
			setup              func(w *world)
			how                invocation
			want               func(ended) error
			base, locked, rest string
			from               int
		}{name: tt.name, setup: live, how: tt.how, want: tt.want, base: baseSteps, locked: startSteps, rest: tt.rest, from: count(baseSteps+" "+startSteps) + 1})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := taskScenario(newTaskWorld, tt.setup, tt.how, tt.want, nil)
			want := strings.TrimSpace(tt.base + " " + tt.locked + " " + tt.rest)
			if got := exploreTask(t, s, count(tt.base), count(tt.locked), tt.from); got != want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// exploreTask runs the test of a scenario of the command "run" as
// explore does, in two parts: every kind of interruption but the loss of
// the lock at every boundary, a signal and a second signal among them,
// and the loss of the lock at the boundaries under the lock, which are
// the locked ones after the first base ones.
//
// Without the flag -full the interruptions begin at the boundary from,
// and a scenario with such a limit leaves out the second signal. With
// the flag they cover every boundary with every kind, and a late request
// takes effect after each boundary of the next invocation in turn.
func exploreTask(t *testing.T, s fault.Scenario, base, locked, from int) string {
	t.Helper()
	scripttest.Require(t)
	s.Outcome = survivedTask
	s.LateEverywhere = full()
	if full() {
		from = 0
	}
	var result fault.Result
	t.Run("every_kind_but_the_loss_of_the_lock", func(t *testing.T) {
		// The command "run" handles signals, so the two kinds of an
		// interruption by a signal apply to it. A second signal is the
		// death of the process before the next boundary: a scenario that
		// limits itself to the boundaries that it adds leaves it to the
		// scenario with every boundary and to the complete matrix.
		for _, kind := range append(fault.Kinds(), fault.SignalKinds()...) {
			if kind != fault.LockLost && (kind != fault.SignalTwice || from == 0) {
				s.Kinds = append(s.Kinds, kind)
			}
		}
		s.Only = func(call fault.Call) bool { return call.Number >= from }
		result = fault.Test(t, s)
		t.Logf("boundaries: %d, interrupted runs: %d, invocations: %d, third invocations after a late request: %d",
			result.Boundaries, result.Cases, result.Runs, result.ThirdRuns)
	})
	t.Run("loss_of_the_lock", func(t *testing.T) {
		s.Kinds = []fault.Kind{fault.LockLost}
		s.Only = func(call fault.Call) bool {
			return call.Number > base && call.Number <= base+locked && call.Number >= from
		}
		lost := fault.Test(t, s)
		t.Logf("boundaries under the lock: %d, interrupted runs: %d, invocations: %d", locked, lost.Cases, lost.Runs)
	})
	return ops(result.Calls)
}
