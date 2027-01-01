package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The fault-injection scenarios of a clean-up across three servers. A
// scenario runs the clean-up without an interruption, then with an
// interruption at a boundary of one server, followed by the checks of the
// invariants on every server, by the same clean-up again, and by the
// comparison of the final states: what an interrupted run left, a second
// run finds and deletes.

// pruned is the error of a clean-up of a scenario that did not end with
// the exit class 0: it carries the result, which the scenario checks.
type pruned struct {
	result PruneResult
}

func (e *pruned) Error() string {
	return fmt.Sprintf("the clean-up ended with the exit class %d: %s; %s", e.result.Class, outcomes(e.result.Result), codes(e.result.Result))
}

// pruneScenario returns the scenario of a clean-up from a starting state.
// seed gives new servers their releases, after which the containers that
// run are the current ones, and leave adds what is no longer needed.
func pruneScenario(seed, leave func(w *world)) fault.Scenario {
	return fault.Scenario{
		PerServer: true,
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := newWorld(tb, shop)
			seed(w)
			serving := map[string]string{}
			for _, name := range w.names {
				serving[name] = w.serving(name)
			}
			leave(w)
			// untouched is an error unless every container that served still
			// does.
			untouched := func() error {
				for _, name := range w.names {
					got := " " + w.serving(name) + " "
					for _, current := range strings.Fields(serving[name]) {
						if !strings.Contains(got, " "+current+" ") {
							return fmt.Errorf("the containers of %s are%safter the command, want the current one %s among them", name, got, current)
						}
					}
				}
				return nil
			}
			held := &locks{}
			return fault.Stage{
				Targets: w.targets(),
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					events := &recorder{}
					request := w.pruneRequest(attempt, w.through(servers), events)
					request.take = held.take
					result := Prune(ctx, request)
					for _, name := range w.names {
						if !w.free(name) {
							return fmt.Errorf("the lock of %s is held after the command", name)
						}
					}
					if err := untouched(); err != nil {
						return err
					}
					missing, complete := unappended(result.Result)
					if result.Class != exit.Success && !complete {
						return &pruned{result: result}
					}
					for index, name := range w.names {
						want := "start end:" + string(result.Servers[index].Outcome) + ":0"
						if result.List.Empty() {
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
		Outcome: survivedPrune,
	}
}

// survivedPrune checks the result of a clean-up whose process survived its
// interruption. A server that was lost is unknown and ends the command
// with the exit class 1, and the others are cleaned up all the same. A
// signal ends the work before the next object.
func survivedPrune(interruption fault.Interruption, err error) error {
	var end *pruned
	var missing *unaudited
	lost := interruption.Kind == fault.LostBefore || interruption.Kind == fault.LostAfter
	if errors.As(err, &missing) {
		if lost && len(missing.servers) == 1 && missing.servers[0] == interruption.Server {
			return nil
		}
		return err
	}
	if err != nil && !errors.As(err, &end) {
		return err
	}
	if end == nil {
		if interruption.Kind == fault.LockLost || interruption.Kind == fault.Signal {
			return nil
		}
		return errors.New("the clean-up reports success although a request to " + interruption.Server + " was not answered")
	}
	result := end.result
	began := false
	hit := output.ServerOutcome("")
	for _, server := range result.Servers {
		if server.Name == interruption.Server {
			hit = server.Outcome
		} else if server.Outcome == output.ServerUnknown {
			return fmt.Errorf("%s is unknown although the interruption was on %s: %w", server.Name, interruption.Server, end)
		}
		began = began || server.Outcome != output.ServerNotStarted
	}
	switch interruption.Kind {
	case fault.Signal:
		if hit == output.ServerUnknown || result.Class != exit.Interrupted || !strings.Contains(codes(result.Result), string(exit.InterruptedSignal)) {
			return fmt.Errorf("the signal: want %s known and the exit class 130: %w", interruption.Server, end)
		}
	case fault.LockLost, fault.LostBefore, fault.LostAfter, fault.Late:
		if !began && result.Class == exit.Refused {
			return nil
		}
		if result.Class != exit.Failed {
			return fmt.Errorf("got the exit class %d, want 1 after the first change and 4 before it: %w", result.Class, end)
		}
		for _, server := range result.Servers {
			if began && server.Name != interruption.Server && server.Outcome != output.ServerSucceeded && server.Outcome != output.ServerUnchanged {
				return fmt.Errorf("%s is %s although only %s was lost: %w", server.Name, server.Outcome, interruption.Server, end)
			}
		}
	default:
	}
	return nil
}

// The clean-up of servers with releases beyond the retention, of which one
// holds a leftover, an exited task container and the gate of the release
// that goes as well, interrupted on
// that server: after each request that deletes an object, and after the
// stop signal of the leftover. At each the process dies, a signal
// arrives, and the connection is lost. With the flag -full every kind of
// interruption is applied at every boundary of every server.
//
// Spec: OPR-036, OPR-037, OPR-028, STA-011, STA-012, STA-020, STA-021, STA-025, CLI-032
func TestScenario_Prune(t *testing.T) {
	t.Parallel()
	s := pruneScenario(func(w *world) { w.seedPast(6) }, func(w *world) {
		w.heldOver(web2)
		w.putGateOf(web2, pastRelease(1), "migrate:completed:0")
	})
	changing := func(call fault.Call) bool {
		switch call.Op {
		case "ContainerKill", "ContainerRemove", "ImageRemove", "state-remove":
			return call.Server == web2
		}
		return false
	}
	result := runRemoval(t, s, part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal, fault.LostAfter}, only: changing})
	got := boundariesOf(result.Calls, web2)
	if want := "ContainerInspect ContainerKill ContainerWait ContainerLogs state-write ContainerRemove ContainerRemove ImageInspect ImageRemove state-remove state-remove audit-append"; !strings.HasSuffix(got, want) {
		t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant it to end with %q", web2, got, want)
	}
}
