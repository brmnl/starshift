package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The fault-injection scenarios of a removal across three servers, which
// are processed one after another. A scenario runs the removal without
// an interruption, then with an interruption at a boundary of one
// server, followed by the checks of the invariants on every server, by
// the same removal again, and by the comparison of the final states: a
// second run after an interruption completes the removal (OPR-035).

// removed is the error of a removal of a scenario that did not end with
// the exit class 0: it carries the result, which the scenario checks.
type removed struct {
	result RemoveResult
}

func (e *removed) Error() string {
	return fmt.Sprintf("the removal ended with the exit class %d: %s; %s", e.result.Class, outcomes(e.result.Result), codes(e.result.Result))
}

// unaudited is the error of a removal or a clean-up of a scenario that is
// complete and ended with the exit class 6, because its end entry could
// not be appended to the audit log of servers: the connection to such a
// server was lost when nothing but the end entry was left (STA-025).
type unaudited struct {
	servers []string
}

func (e *unaudited) Error() string {
	return "the operation ended with the exit class 6 without its end entry in the audit log of " + strings.Join(e.servers, ", ")
}

// unappended returns the servers to whose audit log a complete operation
// with the exit class 6 could not append its end entry. It reports false
// for a result that did not end so, or for which another step failed.
func unappended(result Result) ([]string, bool) {
	var servers []string
	for _, reported := range result.Errors {
		if reported.Code != exit.AuditEndFailed {
			return nil, false
		}
		servers = append(servers, reported.Scope.Server)
	}
	return servers, result.Class == exit.LiveWithFailures && len(servers) > 0
}

// removalScenario returns the scenario of a removal from a starting
// state. setup builds the state on new servers, and change changes the
// request of every run, or is nil.
func removalScenario(setup func(w *world), change func(*RemoveRequest)) fault.Scenario {
	return removalScenarioOf(shop, setup, change)
}

// removalScenarioOf returns the scenario as removalScenario does, for a
// configuration.
func removalScenarioOf(text string, setup func(w *world), change func(*RemoveRequest)) fault.Scenario {
	return fault.Scenario{
		PerServer: true,
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := newWorld(tb, text)
			setup(w)
			held := &locks{}
			return fault.Stage{
				Targets: w.targets(),
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					events := &recorder{}
					request := w.removeRequest(attempt, w.through(servers), events)
					request.take = held.take
					if change != nil {
						change(&request)
					}
					result := Remove(ctx, request)
					// Whatever interrupted the run, no lock stays held.
					for _, name := range w.names {
						if !w.free(name) {
							return fmt.Errorf("the lock of %s is held after the command", name)
						}
					}
					missing, complete := unappended(result.Result)
					if result.Class != exit.Success && !complete {
						return &removed{result: result}
					}
					// A removal that changed a server has its two entries
					// in the audit log of every server, and one that found
					// nothing to remove took no lock and has none. Where
					// the append of the end entry was not answered, the
					// removal ends with the exit class 6: the log then
					// holds the start entry alone, or both entries where
					// only the answer was lost.
					for index, name := range w.names {
						want := "start end:" + string(result.Servers[index].Outcome) + ":0"
						if result.Outcome == output.OutcomeUnchanged {
							want = ""
						}
						got := w.entriesIn(context.WithoutCancel(ctx), name, attempt)
						if got == "start" && slices.Contains(missing, name) {
							continue
						}
						if got != want {
							return fmt.Errorf("the audit log of %s holds %q for the command, want %q", name, got, want)
						}
					}
					if len(missing) > 0 {
						return &unaudited{servers: missing}
					}
					return nil
				},
				LoseLock: held.lose,
			}
		},
		Outcome: survivedRemoval,
	}
}

// survivedRemoval checks the result of a removal whose process survived
// its interruption, as far as the kind of the interruption decides it
// (OPR-030, OPR-035, STA-012, CLI-029, CLI-032).
func survivedRemoval(interruption fault.Interruption, err error) error {
	var end *removed
	var missing *unaudited
	if errors.As(err, &missing) {
		// Everything was removed, and the connection was lost at the end
		// entry of the audit log: a later step failed.
		lost := interruption.Kind == fault.LostBefore || interruption.Kind == fault.LostAfter
		if lost && len(missing.servers) == 1 && missing.servers[0] == interruption.Server {
			return nil
		}
		return err
	}
	if err != nil && !errors.As(err, &end) {
		return err
	}
	if end == nil {
		switch interruption.Kind {
		case fault.LockLost, fault.Signal:
			// The lock was lost, or the signal arrived, when nothing was
			// left that needed it.
			return nil
		default:
			return errors.New("the removal reports success although a request to " + interruption.Server + " was not answered")
		}
	}
	result := end.result
	hit := output.ServerOutcome("")
	started := false
	for _, server := range result.Servers {
		switch {
		case server.Name == interruption.Server:
			hit = server.Outcome
			started = true
		case server.Outcome == output.ServerUnknown:
			// What is lost on one server leaves the others known.
			return fmt.Errorf("%s is unknown although the interruption was on %s: %w", server.Name, interruption.Server, end)
		case started && server.Outcome != output.ServerNotStarted:
			// After a server on which the removal did not complete, no
			// further server is started (OPR-035).
			return fmt.Errorf("%s is %s although the removal did not complete on %s before it: %w", server.Name, server.Outcome, interruption.Server, end)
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
		if hit == output.ServerUnknown {
			return fmt.Errorf("%s is unknown after a signal: %w", interruption.Server, end)
		}
		if !strings.Contains(codes(result.Result), string(exit.InterruptedSignal)) {
			return fmt.Errorf("no error states the signal: %w", end)
		}
		return allowed(exit.Interrupted)
	case fault.LockLost, fault.LostBefore, fault.LostAfter, fault.Late:
		// The server makes no further change: it is unknown, or nothing
		// was changed on it.
		switch hit {
		case output.ServerUnknown:
			return allowed(exit.Partial)
		case output.ServerNotStarted, output.ServerFailed, output.ServerSucceeded, output.ServerUnchanged:
			return allowed(exit.Failed, exit.Refused, exit.Partial)
		default:
			return fmt.Errorf("%s is %s after it was lost: %w", interruption.Server, hit, end)
		}
	default:
		return nil
	}
}

// runRemoval runs the test of a scenario of a removal. Without the flag
// -full it applies each part of the sample. With it, it applies every
// kind, a request that is carried out late among them, at every boundary
// of every server.
func runRemoval(t *testing.T, s fault.Scenario, sample ...part) fault.Result {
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
	s.Kinds = []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostBefore, fault.LostAfter, fault.LockLost, fault.Signal, fault.SignalTwice, fault.Late}
	result := fault.Test(t, s)
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d, third runs after a late request: %d", result.Boundaries, result.Cases, result.Runs, result.ThirdRuns)
	return result
}

// held is the starting state of the scenarios of a removal: the first
// release on every server, with what an interrupted deployment and the
// command "run" left on web2: a leftover of web that runs, a task
// container that runs and one that has exited.
func (w *world) heldForRemoval() {
	w.seed(0, w.one())
	w.container(web2, engine.ContainerSpec{
		Name:   "shop-default-web-" + releaseTwo + "-left",
		Image:  imageTwo,
		Labels: shopLabels(deploy.LabelService, web, deploy.LabelRelease, releaseTwo, deploy.LabelOperation, operationOf(0)),
	}, true)
	w.container(web2, engine.ContainerSpec{
		Name:          "shop-default-web-task-0123456789ab",
		Labels:        shopLabels(deploy.LabelService, web, deploy.LabelTask, "report", deploy.LabelRun, "0123456789ab"),
		RestartPolicy: engine.RestartNo,
	}, true)
	w.container(web2, engine.ContainerSpec{
		Name:   "shop-default-worker-task-ba9876543210",
		Labels: shopLabels(deploy.LabelService, worker, deploy.LabelTask, "-", deploy.LabelRun, "ba9876543210"),
	}, false)
}

// The steps of a removal on one server, as the boundaries of a run name
// them.
const (
	// removalObserve is the observation for a plan in the project scope:
	// the survey with the records of the two services, the release
	// records, the gates, the volumes, the directory of the state, the
	// generations of the ingress configuration, the networks and every
	// container of the server.
	// removalBefore precedes the lock: the checks of the server and the
	// observation for the plan that is shown.
	removalObserve = "ContainerList state-list state-read state-read state-list state-list state-list state-read state-list VolumeList state-list state-list NetworkList ContainerList"
	removalBefore  = "Info server-facts state-read " + removalObserve
	// removalEntry is the start entry of the audit log, in the lock
	// phase, and the end entry, in the finalise phase.
	removalEntry = "audit-append"
	// serviceRemoval removes one service whose current container runs:
	// the observation, the record with the wanted state removed, the
	// retirement of the container, and the deletion of the record.
	serviceRemoval = "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait ContainerRemove state-remove"
	// restRemoval removes the network, the image after the look-up of its
	// stable tags, the release record and, last, the directory of the state
	// with the holder file of the lock.
	restRemoval = "NetworkRemove ImageInspect ImageRemove state-remove state-rmdir"
)

// The removal of the project and environment from servers that hold one
// release, interrupted on web1, the first server: after the write that
// records a service as removed, after the removal of its container, after
// the removal of the network, before and after the deletion of the
// directory of the state. At each the process dies, and a signal arrives;
// the lock is lost before the deletion of the directory. With the flag
// -full every kind of interruption is applied at every boundary of every
// server.
//
// Spec: OPR-030, OPR-035, STA-006, STA-011, STA-012, STA-020, STA-021, STA-025, CLI-032
func TestScenario_RemoveProject(t *testing.T) {
	t.Parallel()
	s := removalScenario(func(w *world) { w.seed(0, w.one()) }, nil)
	before := len(strings.Fields(removalBefore + " " + removalEntry + " " + removalObserve))
	record, gone, network := before+3, before+8, before+2*len(strings.Fields(serviceRemoval))+1
	directory := network + 3
	result := runRemoval(t, s,
		part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal}, only: on(web1, record, gone, network, directory)},
		part{kinds: []fault.Kind{fault.DeathBefore, fault.LockLost, fault.LostAfter}, only: on(web1, directory)},
	)
	steps := removalBefore + " " + removalEntry + " " + removalObserve + " " + serviceRemoval + " " + serviceRemoval + " " + restRemoval + " " + removalEntry
	for _, name := range []string{web1, web2, web3} {
		if got := boundariesOf(result.Calls, name); got != steps {
			t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant %q", name, got, steps)
		}
	}
}

// The removal of the project and environment from servers of which one
// holds a leftover and task containers, interrupted on that server while
// its task containers are cleared and while its state is deleted.
//
// Spec: OPR-030, OPR-035, OPR-028, STA-006, STA-020, STA-021
func TestScenario_RemoveWithLeftoverAndTasks(t *testing.T) {
	t.Parallel()
	s := removalScenario((*world).heldForRemoval, nil)
	// The sample takes the boundaries of web2 that only this scenario
	// has: each request that clears a task container, and each deletion
	// of a file of the state.
	result := runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathAfter}, only: func(call fault.Call) bool {
		return call.Server == web2 && (call.Op == "state-remove" || call.Op == "tail-write" || call.Op == "ContainerLogs")
	}})
	if got := boundariesOf(result.Calls, web2); !strings.Contains(got, "ContainerLogs state-write ContainerRemove") || strings.Count(got, "state-remove") < 4 {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the kept log tail of a cleared container and the deletion of the tails with the state", web2, got)
	}
}

// The removal of one service from every server, interrupted on web2.
//
// Spec: OPR-030, OPR-035, STA-020, STA-021
func TestScenario_RemoveService(t *testing.T) {
	t.Parallel()
	s := removalScenario(func(w *world) { w.seed(0, w.one()) }, func(request *RemoveRequest) { request.Services = []string{worker} })
	result := runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.LostAfter}, only: func(call fault.Call) bool {
		return call.Server == web2 && (call.Op == "state-write" || call.Op == "ContainerRemove")
	}})
	if got := boundariesOf(result.Calls, web2); !strings.HasSuffix(got, serviceRemoval+" "+removalEntry) || strings.Contains(got, "NetworkRemove") || strings.Contains(got, "ImageRemove") {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the removal of one service and no step of the project scope", web2, got)
	}
}
