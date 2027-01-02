package operation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// The fault-injection scenarios of a deployment across three servers in
// two batches (plan 0002, "Fault injection"). A scenario runs the
// deployment without an interruption, then with an interruption at a
// boundary of one server, followed by the checks of the invariants on
// every server, by the same deployment again, and by the comparison of
// the final states.
//
// The servers of a batch are rolled out at the same time, so an
// interruption names its boundary by the server and by the number of the
// boundary on that server. The run after an interrupted one writes a new
// record where the interrupted one closed its record as failed, so the
// final states are compared with the history of the release records.
//
// Every pull request runs a sample: the death of the process and a
// signal at two durable points of the rollout on one server of the first
// batch. The tests of one interruption cover the loss of a connection
// and of a lock. With the flag -full, every kind is applied at every
// boundary of every server.

// ended is the error of a run of a scenario that did not end with the
// exit class 0: it carries the result, which the scenario checks.
type ended struct {
	result Result
}

func (e *ended) Error() string {
	return fmt.Sprintf("the command ended with the exit class %d: %s; %s", e.result.Class, outcomes(e.result), codes(e.result))
}

// matrix returns the scenario of a deployment of a release from a
// starting state. setup builds the state on new servers.
func matrix(text string, setup func(w *world), release func(w *world) planner.Release) fault.Scenario {
	return scenarioOf(text, setup, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		request := w.request(attempt, release(w), reach, events)
		request.take = held.take
		return Deploy(ctx, request)
	})
}

// scenarioOf returns the scenario of a command from a starting state.
// setup builds the state on new servers, and command runs the command
// once, as the attempt with a number.
func scenarioOf(text string, setup func(w *world), command func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result) fault.Scenario {
	return scenarioIn(func(tb testing.TB) *world {
		tb.Helper()
		w := newWorld(tb, text)
		setup(w)
		return w
	}, command)
}

// scenarioIn returns the scenario of a command in a world that build
// returns: new servers in their starting state for every run.
func scenarioIn(build func(tb testing.TB) *world, command func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result) fault.Scenario {
	return fault.Scenario{
		PerServer: true,
		History:   true,
		Options:   fault.Options{Release: true},
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := build(tb)
			held := &locks{}
			return fault.Stage{
				Targets: w.targets(),
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					result := command(ctx, w, attempt, w.through(servers), &recorder{}, held)
					// Whatever interrupted the run, no lock stays held.
					for _, name := range w.names {
						if !w.free(name) {
							return fmt.Errorf("the lock of %s is held after the command", name)
						}
					}
					if result.Class != exit.Success {
						return &ended{result: result}
					}
					// A command that succeeded has its two entries in the
					// audit log of every server.
					for index, name := range w.names {
						want := "start end:" + word(result.Release) + ":" + string(result.Servers[index].Outcome) + ":0"
						if got := w.entriesIn(context.WithoutCancel(ctx), name, attempt); got != want {
							return fmt.Errorf("the audit log of %s holds %q for the command, want %q", name, got, want)
						}
					}
					return nil
				},
				LoseLock: held.lose,
			}
		},
		Outcome: survived,
	}
}

// survived checks the result of a deployment or a rollback whose process
// survived its interruption, as far as the kind of the interruption
// decides it (REL-032, REL-033, REL-034, STA-012, CLI-029). The exact
// result at a boundary is that of the tests of one interruption.
func survived(interruption fault.Interruption, err error) error {
	var end *ended
	if err != nil && !errors.As(err, &end) {
		return err
	}
	if end == nil {
		// The command completed its work.
		switch interruption.Kind {
		case fault.LockLost, fault.Signal:
			// The lock was lost, or the signal arrived, when nothing was
			// left that needed it.
			return nil
		default:
			return errors.New("the command reports success although a request to " + interruption.Server + " was not answered")
		}
	}
	result := end.result
	hit := output.ServerOutcome("")
	for _, server := range result.Servers {
		if server.Name == interruption.Server {
			hit = server.Outcome
			continue
		}
		// What is lost on one server leaves the others known.
		if server.Outcome == output.ServerUnknown {
			return fmt.Errorf("%s is unknown although the interruption was on %s: %w", server.Name, interruption.Server, end)
		}
	}
	// A service that was being handled when its server was lost is
	// unknown, never failed: what became of its action is not known
	// (CLI-023).
	for _, server := range result.Servers {
		if server.Outcome != output.ServerUnknown {
			continue
		}
		for _, service := range server.Services {
			if service.Outcome == output.ServiceFailed {
				return fmt.Errorf("the service %s of %s, which is unknown, has the outcome failed: %w", service.Name, server.Name, end)
			}
		}
	}
	allowed := func(classes ...exit.Class) error {
		for _, class := range classes {
			if result.Class == class {
				return nil
			}
		}
		return fmt.Errorf("got the exit class %d, want one of %v: %w", result.Class, classes, end)
	}
	switch interruption.Kind {
	case fault.Signal:
		// No server is lost, and the command ends with the class of the
		// signal.
		if hit == output.ServerUnknown {
			return fmt.Errorf("%s is unknown after a signal: %w", interruption.Server, end)
		}
		if !strings.Contains(codes(result), string(exit.InterruptedSignal)) {
			return fmt.Errorf("no error states the signal: %w", end)
		}
		return allowed(exit.Interrupted)
	case fault.LockLost, fault.LostBefore, fault.LostAfter, fault.Late:
		// The server makes no further change: it is unknown, or was not
		// started, or had reached the release before.
		switch hit {
		case output.ServerUnknown:
			return allowed(exit.Partial)
		case output.ServerNotStarted, output.ServerSucceeded, output.ServerUnchanged:
		default:
			return fmt.Errorf("%s is %s after it was lost: %w", interruption.Server, hit, end)
		}
		if result.Plan == nil {
			// Nothing was changed: the start entry was not appended, or
			// the server was not observed.
			return allowed(exit.Failed, exit.Refused)
		}
		return allowed(exit.Failed, exit.Refused, exit.Partial, exit.LiveWithFailures)
	default:
		return nil
	}
}

// boundariesOf returns the boundaries of one server in one line.
func boundariesOf(calls []fault.Call, server string) string {
	var ops []string
	for _, call := range calls {
		if call.Server == server {
			ops = append(ops, call.Op)
		}
	}
	return strings.Join(ops, " ")
}

// part is one part of the sample of a scenario: kinds of interruption at
// the boundaries that only accepts.
type part struct {
	kinds []fault.Kind
	only  func(fault.Call) bool
}

// run runs the test of a scenario. Without the flag -full it applies
// each part of the sample. With it, it applies every kind, the signals
// among them, at every boundary of every server. It returns the result
// of the last part.
//
// A request that is carried out late is examined apart. Where the second
// run could not see what such a request left, the helper makes a third
// run, which finds a leftover on a server whose current release is that
// of the run. Such a server is not unchanged: the third run removes the
// leftover under a record of its own, which it closes as succeeded
// (REL-019). The final state then holds one succeeded record more than
// after the run without an interruption. The test accepts exactly this
// difference after a third run and no other finding.
func run(t *testing.T, s fault.Scenario, sample ...part) fault.Result {
	t.Helper()
	if !full() {
		var result fault.Result
		for _, p := range sample {
			s.Kinds, s.Only = p.kinds, p.only
			result = fault.Test(t, s)
			t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d", result.Boundaries, result.Cases, result.Runs)
		}
		return result
	}
	s.Kinds = []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostBefore, fault.LostAfter, fault.LockLost, fault.Signal, fault.SignalTwice}
	result := fault.Test(t, s)
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d", result.Boundaries, result.Cases, result.Runs)

	s.Kinds = []fault.Kind{fault.Late}
	late := fault.Explore(t.Context(), t, s)
	further := 0
	for _, failure := range late.Failures {
		added, isDifference := strings.CutPrefix(failure.Message, "the command did not converge after a late request: the final state differs: + ")
		if isDifference && failure.Run == 3 && strings.Contains(added, ": release record in ") && strings.Contains(added, `"status":"succeeded"`) {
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
	return result
}

// on accepts the boundaries of a server with the given numbers on that
// server.
func on(server string, numbers ...int) func(fault.Call) bool {
	return func(call fault.Call) bool {
		if call.Server != server {
			return false
		}
		for _, number := range numbers {
			if call.Local == number {
				return true
			}
		}
		return false
	}
}

// The deployment of a second release over a first one, interrupted on
// web2, a server of the first batch, while web1 is rolled out at the
// same time: after the write that makes the new container of web
// current, and after the point of no return of worker. At each of the
// two the process dies, and a signal arrives.
//
// Spec: REL-032, REL-033, REL-034, REL-037, REL-028, STA-011, STA-012, STA-020, STA-021, STA-025, CLI-032, CLI-029
func TestScenario_OverAPreviousRelease(t *testing.T) {
	t.Parallel()
	s := matrix(shop, (*world).deployed, (*world).two)
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal}, only: on(web2, atWebCurrent, atWorkerMark)})
	steps := startSteps + " state-list state-read state-list " + compareSteps + " " + compareSteps + " " + routeSteps + " " + imageSteps +
		" state-write " + overlapSteps + " " + stopFirstSteps +
		" state-write state-list state-read state-read state-list " + endSteps
	for _, name := range []string{web1, web2, web3} {
		if got := boundariesOf(result.Calls, name); got != steps {
			t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant %q", name, got, steps)
		}
	}
}

// A first deployment that dies while the directories of the project and
// environment are created on a server, after the second of the three: no
// release is current there, and running the deployment again is safe.
//
// Spec: REL-024, REL-037, STA-020, STA-021, STA-011
func TestScenario_NothingDeployed(t *testing.T) {
	t.Parallel()
	s := matrix(shop, func(*world) {}, (*world).one)
	// The directories follow the request to the engine, the start entry,
	// the checks of the server, the listing of the records, the
	// comparison of the two services, the reading of the routes and the
	// look-up of the image.
	const secondDirectory = 15
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathAfter}, only: on(web1, secondDirectory)})
	if call := result.Calls; !full() && (result.Cases != 1 || boundariesOf(call, web1) == "" || strings.Fields(boundariesOf(call, web1))[secondDirectory-1] != "state-mkdir") {
		t.Errorf("interrupted runs: got %d with the boundaries %q of %s, want one at the creation of a directory", result.Cases, boundariesOf(call, web1), web1)
	}
}

// The same version again, on servers that hold it: the deployment reads
// the servers, changes nothing, and writes its two audit entries. An
// interruption leaves nothing to complete.
//
// Spec: REL-019, REL-020, STA-021, STA-025, STA-011
func TestScenario_SameVersionAgain(t *testing.T) {
	t.Parallel()
	s := matrix(shop, (*world).deployed, (*world).one)
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathAfter}, only: on(web2, atStartEntry)})
	steps := startSteps + " state-list state-read state-list " + compareSteps + " " + compareSteps + " " + routeSteps + " " + endSteps
	if got := boundariesOf(result.Calls, web2); got != steps {
		t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant %q", web2, got, steps)
	}
}
