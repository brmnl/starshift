package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The fault-injection scenarios of the run of a release on one server
// (plan 0002, "Fault injection"): the deployment of the new release with
// three services from each starting state. "web" is replaced with
// overlap, "worker", which needs "web", is replaced stop-first, and
// "cache" is unchanged.
//
// As for the procedures, a scenario runs with a part of the matrix on
// every pull request and with the complete matrix when the flag -full is
// given. The part is the death of the process after each boundary that
// the run adds to those of the procedures of its services, which their
// own scenarios interrupt one by one. A starting state that an
// interrupted run left is the second half of a pair of interruptions and
// runs without an interruption here.

// changes accepts every fixed script that changes the state directory:
// the durable points of a run, between which the requests of one
// procedure lie.
func changes(call fault.Call) bool {
	return call.Interface == fault.FixedScript && call.Changes
}

// ofTheRecords accepts every fixed script that reads or changes the
// release records, or creates a directory: the boundaries of the run
// itself, without those of the procedures of its services.
func ofTheRecords(call fault.Call) bool {
	releases := state.ProjectsDir + "/" + project + "/" + environment + "/releases"
	return call.Interface == fault.FixedScript && (call.Op == "state-mkdir" || call.Path == releases || strings.HasPrefix(call.Path, releases+"/"))
}

// either accepts what one of two limits accepts.
func either(a, b func(fault.Call) bool) func(fault.Call) bool {
	return func(call fault.Call) bool { return a(call) || b(call) }
}

// The boundaries of the procedures of the three services, as the run
// without an interruption shows them.
const (
	// createSteps creates the first container of a service.
	createSteps = "ContainerList state-read state-write ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write"
	// overlapSteps replaces the container of "web" with overlap.
	overlapSteps = "ContainerList state-read ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
		"ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove"
	// stopFirstSteps replaces the container of "worker" stop-first.
	stopFirstSteps = "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove " +
		"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write"
	// unchangedSteps observes a service that is as wanted.
	unchangedSteps = "ContainerList state-read"
	// clearSteps removes one leftover that runs, with its kept log tail.
	clearSteps = "ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove"
)

// Spec: REL-005, REL-017, REL-019, REL-024, REL-032, REL-037, STA-012, STA-020, STA-021, SVC-031
func TestScenario_Release(t *testing.T) {
	tests := []struct {
		name  string
		world func(tb testing.TB) *world
		setup func(w *world)
		kinds []fault.Kind
		// only limits the interruptions without the flag -full.
		only func(fault.Call) bool
		// want are the boundaries of the run without an interruption.
		want string
	}{
		{
			// The directories of the records are created, the record is
			// written, and "web" is created before "worker", which needs
			// it.
			name: "nothing_deployed", world: newBareWorld, setup: func(*world) {}, kinds: sample(), only: ofTheRecords,
			want: "state-list state-mkdir state-mkdir state-mkdir state-write " +
				createSteps + " " + createSteps + " " + createSteps + " state-write",
		},
		{
			name: "previous_release_live", world: newWorld, setup: live, kinds: sample(), only: either(changes, ofTheRecords),
			want: "state-list state-read state-write " +
				overlapSteps + " " + stopFirstSteps + " " + unchangedSteps + " state-write",
		},
		{
			// The pending record of the other release is closed before the
			// record of the run is written, and the container that its run
			// left is removed before "web" is replaced.
			name: "pending_record_of_another_release", world: newWorld, setup: otherPending, kinds: sample(), only: ofTheRecords,
			want: "state-list state-read state-read state-write state-write " +
				"ContainerList state-read ContainerLogs ContainerRemove " + strings.TrimPrefix(overlapSteps, unchangedSteps+" ") + " " +
				stopFirstSteps + " " + unchangedSteps + " state-write",
		},
		{
			name: "died_after_its_pending_record", world: newWorld, setup: diedAfterOpen, kinds: reference(),
			want: "state-list state-read state-read state-write " +
				overlapSteps + " " + stopFirstSteps + " " + unchangedSteps + " state-write",
		},
		{
			name: "died_before_the_current_container_of_web_changed", world: newWorld, setup: diedInWeb, kinds: reference(),
			want: "state-list state-read state-read state-write " +
				"ContainerList state-read " + clearSteps + " " + strings.TrimPrefix(overlapSteps, unchangedSteps+" ") + " " +
				stopFirstSteps + " " + unchangedSteps + " state-write",
		},
		{
			name: "died_after_the_current_container_of_web_changed", world: newWorld, setup: diedAfterWeb, kinds: reference(),
			want: "state-list state-read state-read state-write " +
				"ContainerList state-read " + clearSteps + " " +
				stopFirstSteps + " " + unchangedSteps + " state-write",
		},
		{
			name: "died_after_the_point_of_no_return_of_worker", world: newWorld, setup: diedInWorker, kinds: reference(),
			want: "state-list state-read state-read state-write " +
				unchangedSteps + " " +
				"ContainerList state-read " + clearSteps + " " + clearSteps + " " +
				"ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect state-write " +
				unchangedSteps + " state-write",
		},
		{
			// Every service matches already: the run only closes the
			// record as succeeded.
			name: "died_before_it_closed_its_record", world: newWorld, setup: diedBeforeClose, kinds: reference(),
			want: "state-list state-read state-read state-write " +
				unchangedSteps + " " + unchangedSteps + " " + unchangedSteps + " state-write",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := rollScenario(tt.world, tt.setup)
			s.Only = tt.only
			if got := exploreRelease(t, s, tt.kinds); got != tt.want {
				t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// exploreRelease runs the test of a scenario of a run as explore does.
//
// With the flag -full, a request that is carried out late is examined
// apart. Where the second run could not see what such a request left, the
// helper makes a third run, which finds a leftover on a server whose
// current release is that of the run. Such a server is not unchanged: the
// third run removes the leftover under a record of its own, which it
// closes as succeeded (docs/spec/04-deployment-and-releases.md, REL-019).
// The final state then holds one record more than after the run without
// an interruption, which the helper reports as a difference. The test
// accepts exactly this difference after a third run and no other finding.
func exploreRelease(t *testing.T, s fault.Scenario, kinds []fault.Kind) string {
	t.Helper()
	if !full() {
		return explore(t, s, kinds)
	}
	scripttest.Require(t)
	var strict []fault.Kind
	for _, kind := range fault.Kinds() {
		if kind != fault.Late {
			strict = append(strict, kind)
		}
	}
	s.Kinds, s.Only = strict, nil
	result := fault.Test(t, s)
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d", result.Boundaries, result.Cases, result.Runs)

	s.Kinds, s.LateEverywhere = []fault.Kind{fault.Late}, true
	late := fault.Explore(t.Context(), t, s)
	further := 0
	for _, failure := range late.Failures {
		if furtherRecord(failure) {
			further++
			continue
		}
		t.Errorf("scenario: got %s, want no finding", failure)
	}
	if further > late.ThirdRuns {
		t.Errorf("further records after a late request: got %d in %d third runs, want one at most for each", further, late.ThirdRuns)
	}
	t.Logf("late requests: interrupted runs: %d, runs of the command: %d, third runs after a late request: %d, of which with a further record: %d",
		late.Cases, late.Runs, late.ThirdRuns, further)
	return ops(result.Calls)
}

// furtherRecord reports whether a finding is the one difference that a
// third run after a late request may leave: one further record of the new
// release with the status succeeded.
func furtherRecord(failure fault.Failure) bool {
	added, isDifference := strings.CutPrefix(failure.Message, "the command did not converge after a late request: the final state differs: + ")
	return isDifference && failure.Interruption.Kind == fault.Late && failure.Run == 3 &&
		strings.Contains(added, "file "+state.ProjectsDir+"/"+project+"/"+environment+"/releases/") &&
		strings.Contains(added, `"release":"`+newRelease+`"`) && strings.Contains(added, `"status":"succeeded"`)
}

// retentionState is a server with more release records and kept log
// tails than a retention of one previous release keeps. The new release
// is current, after the old release and two releases between them. The
// containers are those of the new release, apart from "cache", which the
// old release created. A run of the new release failed, and 21 log tails
// were kept.
func retentionState(w *world) {
	w.putService(cacheName, state.WantedRunning, oldRelease, w.containerOf(cacheName, oldDefinition(), true), false)
	w.putService(webName, state.WantedRunning, newRelease, w.containerOf(webName, newDefinition(), true), false)
	w.putService(serviceName, state.WantedRunning, newRelease, w.containerOf(serviceName, newDefinition(), true), false)
	w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
	w.putRelease(w.past(2, earlier(2), state.StatusSucceeded))
	w.putRelease(w.past(3, earlier(3), state.StatusSucceeded))
	w.putRelease(w.past(4, newRelease, state.StatusFailed))
	w.putRelease(w.past(5, newRelease, state.StatusSucceeded))
	w.putTails(21)
}

// putTails writes kept log tails of the starting state, each one second
// newer than the one before it.
func (w *world) putTails(count int) {
	w.tb.Helper()
	for i := range count {
		at := time.Date(2026, time.December, 1, 12, 0, i, 0, time.UTC)
		tail, err := w.namespace.LogFile(at, webName, fmt.Sprintf("%012x", i))
		if err != nil {
			w.tb.Fatalf("LogFile: got %v, want no error", err)
		}
		w.server.Files().WriteFile(w.tb, tail, []byte("line\n"))
	}
}

// earlier returns the identifier of a release of the past, one for each
// sequence number.
func earlier(seq uint64) string {
	return fmt.Sprintf("202612%02d-090000-0000000%x", seq, seq)
}

// Spec: REL-008, REL-031, OPR-028, STA-021
func TestScenario_Retention(t *testing.T) {
	t.Parallel()
	s := scenario(retentionState, func(ctx context.Context, w *world, s *Server) (Outcome, error) {
		_, err := s.Retain(ctx, w.namespace, Retention{Releases: 1})
		return Outcome{}, err
	})
	s.Only = changes
	// A retention that could not be completed is a later step: it is
	// reported with the exit class 6, whatever interrupted it.
	s.Outcome = func(interruption fault.Interruption, err error) error {
		var reported *exit.StructuredError
		switch {
		case errors.As(err, &reported) && reported.Code == exit.RetentionFailed && reported.Class == exit.LiveWithFailures:
			return nil
		case interruption.Kind == fault.LockLost && errors.Is(err, errLockGone):
			return nil
		default:
			return fmt.Errorf("got the error %q, want a structured error with the code %s", fmt.Sprint(err), exit.RetentionFailed)
		}
	}
	// The five records are read, then what the containers and the records
	// of the three services name. Record 2 is deleted: record 5 is that of
	// the current release, record 3 that of the one release before it,
	// record 1 that of the release of the container of "cache", and record
	// 4 a failed one. Then the gates are
	// listed, of which there is none, and the oldest log tail is deleted.
	want := "state-list" + strings.Repeat(" state-read", 5) +
		" ContainerList state-list state-read state-read state-read" +
		" state-remove state-list state-list state-remove"
	if got := explore(t, s, sample()); got != want {
		t.Errorf("boundaries of the run without an interruption:\n got %q\nwant %q", got, want)
	}
}
