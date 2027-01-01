package operation

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// recover runs "recover --hooks" once against the servers themselves.
// change changes the request before the run, or is nil.
func (w *world) recover(ctx context.Context, run int, answer audit.Hooks, change func(*RecoverRequest)) RecoverResult {
	w.tb.Helper()
	request := RecoverRequest{
		Operation: operationOf(run), Effective: w.effective, Inventory: w.inventory, Servers: w.inventory.Servers,
		Hooks: answer, Operator: operator, ToolVersion: toolVersion, Reach: w.direct(), Events: &recorder{}, Clock: w.clock,
	}
	if change != nil {
		change(&request)
	}
	return Recover(ctx, request)
}

// The answer of the operator settles an entry whose outcome is not known
// on every targeted server and does nothing else: after completed the
// next deployment of the release does not run the entry, and after rerun
// it does. Both are in the audit log.
//
// Cases STA-024-1, STA-024-2 and HKS-015-5.
//
// Spec: STA-024, HKS-015, STA-025
func TestRecover_StatesTheOutcome(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		answer  audit.Hooks
		gate    string
		detail  string
		results string
	}{
		{audit.HooksCompleted, "migrate:completed", "recorded as completed: ", "migrate:already_completed"},
		{audit.HooksRerun, "migrate:failed", "the next deployment of the release runs them", "migrate:succeeded"},
	} {
		t.Run(string(tt.answer), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, migrating())
			// The death of the process between the two writes of the entry.
			first := w.hookRun(w.effective, "deploy", 1, &recorder{}, nil)
			w.attempt(t.Context(), 1, w.one(), at(fault.DeathAfter, web2, atGateStart), func(request *Request, _ fleet) { request.Hooks = first.hooks })
			refused, _, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
			if refused.Class != exit.Refused || !strings.Contains(codes(refused), "hook.outcome_unknown/4") {
				t.Fatalf("deployment after the death: got the class %d with %q, want 4 and hook.outcome_unknown", refused.Class, codes(refused))
			}

			result := w.recover(t.Context(), 3, tt.answer, nil)
			w.consistent(result.Result)
			w.locksFree(t.Context())
			if result.Class != exit.Success || result.StateAfter != output.AfterUnchanged || result.Servers[1].Outcome != output.ServerSucceeded || !strings.Contains(result.Servers[1].Detail, tt.detail) || !strings.Contains(result.Servers[1].Detail, "migrate") {
				t.Errorf("recover: got the class %d, the state %s and %+v, want 0, unchanged and %q for web2", result.Class, result.StateAfter, result.Servers[1], tt.detail)
			}
			if got := w.gate(web2, releaseOne); got != tt.gate {
				t.Errorf("gate of web2: got %q, want %q", got, tt.gate)
			}
			if got := w.serving(web2); got != "" {
				t.Errorf("containers of web2: got %q, want none", got)
			}
			if got, want := w.entries(web2, 3), "start end:succeeded:0"; got != want {
				t.Errorf("audit entries of web2: got %q, want %q", got, want)
			}

			// The same command again has nothing to settle and takes no lock.
			again := w.recover(t.Context(), 4, tt.answer, nil)
			if again.Outcome != output.OutcomeUnchanged || w.entries(web2, 4) != "" || !strings.Contains(strings.Join(again.Lines(), "\n"), "had no effect") {
				t.Errorf("recover again: got the outcome %s, the audit entries %q and %q, want no effect", again.Outcome, w.entries(web2, 4), again.Lines())
			}

			second, h, _ := w.deployHooked(t.Context(), 5, w.one(), nil)
			if second.Class != exit.Success || h.results() != tt.results {
				t.Errorf("deployment after the answer: got the class %d with %q and %q, want 0 and %q", second.Class, codes(second), h.results(), tt.results)
			}
			w.gatesAre(releaseOne, "migrate:completed")
		})
	}
}

// An entry whose outcome is known keeps it, and the answer on one server
// settles the same run of the entry on the others.
//
// Spec: STA-024, HKS-015
func TestRecover_KeepsWhatIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, migrating())
	w.putGate(web1, "a:completed:1", "b:failed:1", "migrate:started:1")
	w.putGate(web2, "migrate:started:1")
	result := w.recover(t.Context(), 2, audit.HooksRerun, func(request *RecoverRequest) { request.Servers = request.Servers[:1] })
	if result.Class != exit.Success || len(result.Servers) != 1 {
		t.Fatalf("recover: got the class %d with %q for %d servers, want 0 for web1", result.Class, codes(result.Result), len(result.Servers))
	}
	if got, want := w.gate(web1, releaseOne), "a:completed b:failed migrate:failed"; got != want {
		t.Errorf("gate of web1: got %q, want %q", got, want)
	}
	if got, want := w.gate(web2, releaseOne), "migrate:started"; got != want {
		t.Errorf("gate of web2, which is not targeted: got %q, want %q", got, want)
	}
	deployed, h, _ := w.deployHooked(t.Context(), 3, w.one(), nil)
	if deployed.Class != exit.Success || h.results() != "migrate:succeeded" {
		t.Errorf("deployment: got the class %d with %q and %q, want 0 and the entry run", deployed.Class, codes(deployed), h.results())
	}
}

// A gate that cannot be read is written new: as completed for the release
// as a whole, or without an entry.
//
// Cases STA-024-3 and HKS-015-10.
//
// Spec: STA-024, STA-005, HKS-015
func TestRecover_GateThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		answer  audit.Hooks
		gate    string
		results string
	}{
		{audit.HooksCompleted, "every entry completed", "migrate:already_completed"},
		{audit.HooksRerun, "", "migrate:succeeded"},
	} {
		t.Run(string(tt.answer), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, migrating())
			w.servers[web1].Files().WriteFile(t, w.gateFile(releaseOne), []byte("{"))
			w.servers[web1].Files().WriteFile(t, w.namespace.HooksDir()+"/notes.txt", []byte("no gate"))
			result := w.recover(t.Context(), 1, tt.answer, nil)
			if result.Class != exit.Success || outcomes(result.Result) != "web1:succeeded web2:unchanged web3:unchanged" {
				t.Fatalf("recover: got the class %d, %q and %q, want 0 and web1 settled", result.Class, codes(result.Result), outcomes(result.Result))
			}
			if got := w.gate(web1, releaseOne); got != tt.gate {
				t.Errorf("gate of web1: got %q, want %q", got, tt.gate)
			}
			deployed, h, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
			if deployed.Class != exit.Success || h.results() != tt.results {
				t.Errorf("deployment: got the class %d with %q and %q, want 0 and %q", deployed.Class, codes(deployed), h.results(), tt.results)
			}
		})
	}
}

// An answer that could not be recorded on a server leaves it unknown with
// the exit class 5, and the same command again settles it. A held lock
// refuses the command, with nothing changed.
//
// Spec: STA-024, STA-009, STA-012, CLI-029
func TestRecover_ServerThatCannotBeWritten(t *testing.T) {
	t.Parallel()
	w := newWorld(t, migrating())
	for _, name := range w.names {
		w.putGate(name, "migrate:started:1")
	}
	hold := w.servers[web3].Files().Hold(t, w.namespace.Lock(), operationOf(7))
	held := w.recover(t.Context(), 2, audit.HooksCompleted, nil)
	if held.Class != exit.Refused || codes(held.Result) != "lock.held/4@web3" {
		t.Errorf("recover while the lock is held: got the class %d with %q, want 4 and lock.held", held.Class, codes(held.Result))
	}
	w.gatesAre(releaseOne, "migrate:started")
	if err := hold.Release(); err != nil {
		t.Fatalf("release the lock: got %v, want no error", err)
	}

	var result RecoverResult
	a := w.injected(t.Context(), at(fault.LostBefore, web2, atAnswer), fault.Options{}, func(ctx context.Context, reach fleet, events *recorder, held *locks) {
		result = w.recover(ctx, 3, audit.HooksCompleted, func(request *RecoverRequest) { request.Reach, request.Events, request.take = reach, events, held.take })
	})
	if got := strings.Fields(a.boundaries(web2)); len(got) < atAnswer || got[atAnswer-1] != "state-write" {
		t.Fatalf("boundaries of web2: got %q, want the write of the gate at %d", got, atAnswer)
	}
	if result.Class != exit.Partial || outcomes(result.Result) != "web1:succeeded web2:unknown web3:succeeded" || !strings.Contains(codes(result.Result), "@web2") {
		t.Errorf("recover: got the class %d, %q and %q, want 5 and web2 unknown", result.Class, codes(result.Result), outcomes(result.Result))
	}
	if got := w.gate(web2, releaseOne); got != "migrate:"+state.EntryStarted {
		t.Errorf("gate of web2: got %q, want the entry as started", got)
	}
	// The other servers record the completion, which counts on web2.
	deployed, h, _ := w.deployHooked(t.Context(), 4, w.one(), nil)
	if deployed.Class != exit.Success || h.results() != "migrate:already_completed" {
		t.Errorf("deployment: got the class %d with %q and %q, want 0 and the entry as already completed", deployed.Class, codes(deployed), h.results())
	}
}

// atAnswer is the boundary of a server at which recover --hooks writes
// the gate of one release.
const atAnswer = 9

// The answer completed for a gate that cannot be read holds for every
// pre-switch entry of its release, whatever the configuration names at
// the time of the answer: when the earlier configuration is deployed
// again and continues the release, no entry runs, also not one that had
// not completed before. With the answer rerun every entry runs.
//
// Spec: STA-024, STA-005, HKS-015
func TestRecover_UnreadableGateAfterTheConfigurationChanged(t *testing.T) {
	t.Parallel()
	const entries = `pre-switch: [{name: %, run: "echo ran >>notes"}, {name: second, run: "test -e fixed && echo ran >>notes"}]`
	for _, tt := range []struct {
		answer  audit.Hooks
		results string
		ran     int
	}{
		{audit.HooksCompleted, "migrate:already_completed second:already_completed", 0},
		{audit.HooksRerun, "migrate:succeeded second:succeeded", 2},
	} {
		t.Run(string(tt.answer), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, hooked(strings.Replace(entries, "%", "migrate", 1)))
			failed, h, _ := w.deployHooked(t.Context(), 1, w.one(), nil)
			if failed.Class != exit.Failed || h.results() != "migrate:succeeded second:failed" {
				t.Fatalf("first deployment: got the class %d and %q, want 1 and the second entry failed", failed.Class, h.results())
			}
			for _, name := range w.names {
				w.servers[name].Files().WriteFile(t, w.gateFile(releaseOne), []byte("{"))
			}
			changed, _ := w.configured(hooked(strings.Replace(entries, "%", "migrate-v2", 1)))
			result := w.recover(t.Context(), 2, tt.answer, func(request *RecoverRequest) { request.Effective = changed })
			if result.Class != exit.Success {
				t.Fatalf("recover: got the class %d with %q, want 0", result.Class, codes(result.Result))
			}
			deployed, h, _ := w.deployHooked(t.Context(), 3, w.one(), func(_ *Request, h *hookRun) { w.fixed(h) })
			if deployed.Class != exit.Success || deployed.Release != releaseOne || h.results() != tt.results || len(h.notes(t)) != tt.ran {
				t.Errorf("deployment of the earlier configuration: got the class %d with %q, the release %s, %q and %d entries run, want 0, %s, %q and %d", deployed.Class, codes(deployed), deployed.Release, h.results(), len(h.notes(t)), releaseOne, tt.results, tt.ran)
			}
		})
	}
}

// The record that every entry of a release is completed counts on every
// targeted server: a deployment copies it to the others, so that a later
// one that targets another server alone runs no entry either. It refuses
// neither a rollback nor a removal, and the answer rerun on a server whose
// gate is damaged later does not override it.
//
// Spec: HKS-015, STA-024, REL-039
func TestRecover_CompletedAsAWholeCountsOnEveryServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, migrating())
	damage := func(server string) { w.servers[server].Files().WriteFile(t, w.gateFile(releaseOne), []byte("{")) }
	damage(web1)
	if result := w.recover(t.Context(), 1, audit.HooksCompleted, nil); result.Class != exit.Success {
		t.Fatalf("recover: got the class %d with %q, want 0", result.Class, codes(result.Result))
	}
	deployed, h, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
	if deployed.Class != exit.Success || h.results() != "migrate:already_completed" {
		t.Fatalf("deployment: got the class %d with %q and %q, want 0 and no entry run", deployed.Class, codes(deployed), h.results())
	}
	w.gatesAre(releaseOne, "every entry completed")

	damage(web2)
	if result := w.recover(t.Context(), 3, audit.HooksRerun, nil); result.Class != exit.Success || outcomes(result.Result) != "web1:unchanged web2:succeeded web3:unchanged" {
		t.Errorf("recover --hooks rerun: got the class %d and %q, want 0 and web2 settled", result.Class, outcomes(result.Result))
	}
	w.gatesAre(releaseOne, "every entry completed")

	if second, _, _ := w.deployHooked(t.Context(), 4, w.two(), nil); second.Class != exit.Success {
		t.Fatalf("deployment of another release: got the class %d with %q, want 0", second.Class, codes(second))
	}
	if back, _ := w.rollbackOnce(5, "", nil); back.Class != exit.Success {
		t.Errorf("rollback: got the class %d with %q, want 0", back.Class, codes(back))
	}
	if removed, _ := w.removeOnce(6, nil); removed.Class != exit.Success || w.gate(web1, releaseOne) != "" {
		t.Errorf("removal: got the class %d with %q and the gate %q, want 0 and no gate", removed.Class, codes(removed.Result), w.gate(web1, releaseOne))
	}
}
