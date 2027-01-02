package operation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// stopScenario returns the scenario of a stop of worker across three
// servers, which are processed one after another: a run without an
// interruption, then a run with an interruption at a boundary of one
// server, the checks of the invariants on every server, the same stop
// again, and the comparison of the final states. setup builds the
// starting state.
func stopScenario(setup func(w *world)) fault.Scenario {
	return fault.Scenario{
		PerServer: true,
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := newWorld(tb, shop)
			setup(w)
			held := &locks{}
			return fault.Stage{
				Targets: w.targets(),
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					request := w.serviceRequest(attempt, worker, w.through(servers), &recorder{})
					request.take = held.take
					result := StopService(ctx, request)
					// Whatever interrupted the run, no lock stays held.
					for _, name := range w.names {
						if !w.free(name) {
							return fmt.Errorf("the lock of %s is held after the command", name)
						}
					}
					missing, complete := unappended(result.Result)
					if result.Class != exit.Success && !complete {
						return &removed{result: result.Result}
					}
					// A stop that is complete has its two entries in the
					// audit log of every server, also one that found nothing
					// to do.
					for index, name := range w.names {
						want := "start end:" + string(result.Servers[index].Outcome) + ":0"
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

// The steps of a stop on one server, as the boundaries of a run name
// them: the record, and the stop of the container, which is kept.
const serviceStop = "ContainerList state-read state-write ContainerInspect ContainerUpdate ContainerKill ContainerWait"

// The stop of one service on every server, interrupted on web2 at each
// of its changes: the process dies, a signal arrives, the lock or the
// connection is lost. The same stop again completes the work. With the
// flag -full every kind of interruption is applied at every boundary of
// every server.
//
// Spec: SVC-050, SVC-052, STA-011, STA-012, STA-020, STA-021, CLI-032
func TestScenario_StopService(t *testing.T) {
	t.Parallel()
	s := stopScenario(func(w *world) { w.seed(0, w.one()) })
	changes := func(call fault.Call) bool {
		return call.Server == web2 && (call.Op == "state-write" || call.Op == "ContainerUpdate" || call.Op == "ContainerKill")
	}
	result := runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostAfter, fault.LockLost, fault.Signal}, only: changes})
	for _, name := range []string{web1, web2, web3} {
		if got := boundariesOf(result.Calls, name); !strings.HasSuffix(got, serviceStop+" "+removalEntry) || strings.Contains(got, "ContainerRemove") {
			t.Errorf("boundaries of %s in the run without an interruption: got %q, want the record, the stop of the container and no removal", name, got)
		}
	}
}

// The stop of a service on servers of which one holds the service
// stopped already.
//
// Spec: SVC-052, STA-020, STA-021
func TestScenario_StopServiceStoppedInPart(t *testing.T) {
	t.Parallel()
	s := stopScenario(func(w *world) {
		w.seed(0, w.one())
		request := w.serviceRequest(8, worker, w.direct(), &recorder{})
		request.Servers = w.inventory.Servers[:1]
		if result := StopService(w.tb.Context(), request); outcomes(result.Result) != "web1:"+string(output.ServerSucceeded) {
			w.tb.Fatalf("stop on web1: got %q, want it stopped", outcomes(result.Result))
		}
	})
	runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal}, only: func(call fault.Call) bool {
		return call.Server != web3 && (call.Op == "state-write" || call.Op == "ContainerKill")
	}})
}
