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
	"github.com/brmnl/starshift/internal/volumes"
)

// unremoved is the error of a deletion of a scenario that did not end
// with the exit class 0: it carries the result, which the scenario checks.
type unremoved struct {
	result VolumeRemoveResult
}

func (e *unremoved) Error() string {
	return fmt.Sprintf("the deletion ended with the exit class %d: %s; %s; %v", e.result.Class, outcomes(e.result.Result), codes(e.result.Result), e.result.States)
}

// namesLeft returns those of the named volumes that a server still holds:
// what an operator names when a deletion did not complete, since a name
// that matches no volume is refused.
func (w *world) namesLeft(names []string) []string {
	var left []string
	for _, name := range names {
		for _, server := range w.names {
			if strings.Contains(","+w.volumes(server)+",", ",shop-default-"+name+",") {
				left = append(left, name)
				break
			}
		}
	}
	return left
}

// volumeScenario returns the scenario of a deletion of two volumes: web1
// and web2 hold both, and a third that nobody named. An interruption is
// followed by the command with the names that are left. The monitor of
// every server holds that no volume is deleted that was not named and
// confirmed.
func volumeScenario() fault.Scenario {
	names := []string{"jobs", "pgdata"}
	return fault.Scenario{
		PerServer: true,
		Options:   fault.Options{VolumeRemove: true, Confirmed: []string{jobsVolume, pgdataVolume}},
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := newWorld(tb, shopJobs)
			for _, server := range []string{web1, web2} {
				for _, name := range []string{jobsVolume, pgdataVolume, cacheVolume} {
					w.volume(server, name, createdBy(7))
				}
				w.volume(server, "shop-staging-jobs", labelled("shop", "staging"))
			}
			held := &locks{}
			// What the test reads does not end with the work of the run.
			namesLeft, heldBy, statesHold := w.namesLeft, w.volumes, w.statesHold
			return fault.Stage{
				Targets: w.targets(),
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					left := namesLeft(names)
					if len(left) == 0 {
						return nil
					}
					remove := func(names []string) VolumeRemoveResult {
						request := w.volumeRequest(attempt, w.through(servers), &recorder{}, names...)
						request.take = held.take
						return VolumeRemove(ctx, request)
					}
					result := remove(left)
					if result.Class == exit.Refused && result.Errors[0].Code == exit.VolumeNotFound {
						// A deletion that was carried out late came between, and
						// the error lists the volumes that are left.
						if left = namesLeft(left); len(left) == 0 {
							return nil
						}
						result = remove(left)
					}
					for _, name := range w.names {
						if !w.free(name) {
							return fmt.Errorf("the lock of %s is held after the command", name)
						}
						if kept := heldBy(name); name != web3 && (!strings.Contains(kept, cacheVolume) || !strings.Contains(kept, "shop-staging-jobs")) {
							return fmt.Errorf("%s holds the volumes %q, want those that were not named among them", name, kept)
						}
					}
					if err := statesHold(result); err != nil {
						return err
					}
					missing, complete := unappended(result.Result)
					switch {
					case result.Class != exit.Success && !complete:
						return &unremoved{result: result}
					case len(missing) > 0:
						return &unaudited{servers: missing}
					}
					return nil
				},
				LoseLock: held.lose,
			}
		},
		Outcome: survivedVolumeRemove,
	}
}

// survivedVolumeRemove checks the result of a deletion whose process
// survived its interruption. The exit class states what was deleted: 4
// and 1 that nothing was, 5 that something was or may have been. The
// first error ends the work, so at most one outcome is not known.
func survivedVolumeRemove(interruption fault.Interruption, err error) error {
	var end *unremoved
	var missing *unaudited
	lost := interruption.Kind == fault.LostBefore || interruption.Kind == fault.LostAfter || interruption.Kind == fault.Late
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
		// The request for the sizes, and a probe that needs no answer, do not
		// fail the command; nor does what arrives after the last deletion.
		return nil
	}
	deleted, unknown := 0, 0
	for server, states := range end.result.States {
		for _, state := range states {
			switch state {
			case volumes.StateDeleted:
				deleted++
			case volumes.StateUnknown:
				unknown++
				if server != interruption.Server {
					return fmt.Errorf("a volume of %s is not known although the interruption was on %s: %w", server, interruption.Server, end)
				}
			default:
			}
		}
	}
	if unknown > 1 {
		return fmt.Errorf("got %d volumes whose deletion is not known, want at most the one of the interrupted request: %w", unknown, end)
	}
	if interruption.Kind == fault.Signal {
		if end.result.Class != exit.Interrupted || unknown > 0 {
			return fmt.Errorf("the signal: want the exit class 130 and every outcome known: %w", end)
		}
		return nil
	}
	switch end.result.Class {
	case exit.Refused, exit.Failed:
		if deleted+unknown > 0 {
			return fmt.Errorf("want the exit class 5 when a volume was or may have been deleted: %w", end)
		}
	case exit.Partial:
		if deleted+unknown == 0 {
			return fmt.Errorf("want no exit class 5 when nothing was deleted: %w", end)
		}
	default:
		return fmt.Errorf("want the exit class 1, 4 or 5: %w", end)
	}
	for _, server := range end.result.Servers {
		if server.Outcome == output.ServerUnknown && server.Name != interruption.Server {
			return fmt.Errorf("%s is unknown although the interruption was on %s: %w", server.Name, interruption.Server, end)
		}
	}
	return nil
}

// The deletion of two volumes on two servers, interrupted on the first at
// each deletion and at the audit entries. With the flag -full every kind
// of interruption is applied at every boundary of every server. None
// deletes a volume that was not named and confirmed, and the command with
// the names that are left completes the work.
//
// Cases DAT-040-4 and DAT-040-5.
//
// Spec: DAT-039, DAT-040, STA-011, STA-012, STA-020, STA-025, REL-032, CLI-032
func TestScenario_VolumeRemove(t *testing.T) {
	t.Parallel()
	changing := func(call fault.Call) bool {
		return call.Server == web1 && (call.Op == "VolumeRemove" || call.Op == "audit-append")
	}
	result := runRemoval(t, volumeScenario(), part{kinds: []fault.Kind{fault.DeathAfter, fault.Signal, fault.LostBefore, fault.LostAfter, fault.LockLost, fault.Late}, only: changing})
	got := boundariesOf(result.Calls, web1)
	if want := "audit-append VolumeInspect VolumeRemove VolumeInspect VolumeRemove audit-append"; !strings.HasSuffix(got, want) {
		t.Errorf("boundaries of %s in the run without an interruption:\n got %q\nwant it to end with %q", web1, got, want)
	}
}
