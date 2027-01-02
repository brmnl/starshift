package operation

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// gateFile returns the file of the gate of a release.
func (w *world) gateFile(release string) string {
	w.tb.Helper()
	file, err := w.namespace.ReleaseGateFile(release)
	if err != nil {
		w.tb.Fatalf("ReleaseGateFile: got %v, want no error", err)
	}
	return file
}

// gate describes the entries of the gate of a release on a server, or is
// empty where the server holds none.
func (w *world) gate(server, release string) string {
	w.tb.Helper()
	return w.gateIn(w.tb.Context(), server, release)
}

// gateIn is gate with a context of its own.
func (w *world) gateIn(ctx context.Context, server, release string) string {
	w.tb.Helper()
	file := w.gateFile(release)
	data, err := w.servers[server].Files().ReadFile(ctx, file)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			w.tb.Fatalf("read the gate of %s: got %v, want no error", server, err)
		}
		return ""
	}
	gate, err := state.DecodeGate(file, data)
	if err != nil {
		w.tb.Fatalf("decode the gate of %s: got %v, want no error", server, err)
	}
	if gate.Completed {
		return "every entry completed"
	}
	var entries []string
	for _, entry := range gate.Entries {
		entries = append(entries, entry.Name+":"+entry.State)
	}
	return strings.Join(entries, " ")
}

// putGate writes the gate of the first release on a server. Each entry is given
// as "<name>:<state>:<number of the run that recorded it>".
func (w *world) putGate(server string, entries ...string) {
	w.tb.Helper()
	w.putGateOf(server, releaseOne, entries...)
}

// putGateOf is putGate for a release.
func (w *world) putGateOf(server, release string, entries ...string) {
	w.tb.Helper()
	gate := state.Gate{Format: state.Format, Subject: release, Servers: w.names}
	for _, entry := range entries {
		parts := strings.Split(entry, ":")
		gate.Entries = append(gate.Entries, state.GateEntry{
			Name: parts[0], Where: state.WhereOperator, State: parts[1],
			Operation: operationOf(int(parts[2][0] - '0')), Time: time.Date(2026, time.December, 29, 14, 0, 0, 0, time.UTC),
		})
	}
	content, err := gate.Encode()
	if err != nil {
		w.tb.Fatalf("encode the gate: got %v, want no error", err)
	}
	w.servers[server].Files().WriteFile(w.tb, w.gateFile(release), content)
}

// gatesAre fails the test unless every server holds the gate.
func (w *world) gatesAre(release, want string) {
	w.tb.Helper()
	for _, name := range w.names {
		if got := w.gate(name, release); got != want {
			w.tb.Errorf("gate of %s on %s: got %q, want %q", release, name, got, want)
		}
	}
}

// migrating is the configuration with one entry at pre-switch.
func migrating() string {
	return hooked(`pre-switch: [{name: migrate, run: "` + notes("RELEASE") + `"}]`)
}

// Each entry is recorded as started on every targeted server while it
// runs, before a container of the release exists. A failing entry stops
// the deployment; the next one of the release runs it and the entries
// after it, and not the one that completed.
//
// Cases HKS-015-6 and HKS-015-15.
//
// Spec: HKS-004, HKS-011, HKS-012, HKS-015, HKS-016
func TestDeploy_PreSwitchStopsAndContinues(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(`pre-switch: [{name: a, run: "`+notes()+`"}, {run: "test -e fixed"}, {name: c, run: "`+notes()+`"}]`))
	var during []string
	watch := func(h *hookRun) {
		h.during = func(event output.Event) {
			started, is := event.(output.HookStarted)
			if !is {
				return
			}
			for _, name := range w.names {
				if got := w.gate(name, releaseOne); !strings.HasSuffix(got, started.Entry+":started") {
					t.Errorf("gate of %s while %s runs: got %q, want the entry as started", name, started.Entry, got)
				}
				if got := w.serving(name); got != "" {
					t.Errorf("containers of %s while %s runs: got %q, want none", name, started.Entry, got)
				}
			}
			during = append(during, started.Entry)
		}
	}
	result, h, _ := w.deployHooked(t.Context(), 1, w.one(), func(_ *Request, h *hookRun) { watch(h) })
	if result.Class != exit.Failed || codes(result) != "hook.failed/1" || outcomes(result) != "web1:not_started web2:not_started web3:not_started" {
		t.Fatalf("result: got the class %d, %q and %q, want 1, hook.failed and no server started", result.Class, codes(result), outcomes(result))
	}
	if got, want := h.results(), "a:succeeded pre-switch[2]:failed c:not_run"; got != want {
		t.Errorf("results: got %q, want %q", got, want)
	}
	w.gatesAre(releaseOne, "a:completed pre-switch[2]:failed")
	for _, name := range w.names {
		if got := w.serving(name); got != "" {
			t.Errorf("containers of %s: got %q, want none", name, got)
		}
	}

	second, h, _ := w.deployHooked(t.Context(), 2, w.one(), func(_ *Request, h *hookRun) {
		watch(h)
		w.fixed(h)
	})
	if second.Class != exit.Success || second.Release != result.Release {
		t.Fatalf("second deployment: got the class %d with %q and the release %s, want 0 and %s", second.Class, codes(second), second.Release, result.Release)
	}
	if got, want := h.results(), "a:already_completed pre-switch[2]:succeeded c:succeeded"; got != want {
		t.Errorf("results of the second deployment: got %q, want %q", got, want)
	}
	if got, want := h.notes(t), []string{"c"}; !slices.Equal(got, want) {
		t.Errorf("entries that ran in the second deployment: got %q, want %q", got, want)
	}
	if got, want := strings.Join(during, " "), "a pre-switch[2] pre-switch[2] c"; got != want {
		t.Errorf("entries that started: got %q, want %q", got, want)
	}
	w.gatesAre(releaseOne, "a:completed pre-switch[2]:completed c:completed")
}

// An entry that completed for a release does not run again in any later
// deployment of the release: after the rollout failed, and after another
// release was deployed in between.
//
// Cases HKS-015-1, HKS-015-8 and HKS-015-14.
//
// Spec: HKS-015
func TestDeploy_PreSwitchRunsOncePerRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t, migrating())
	w.broken(web2, imageOne)
	result, h, _ := w.deployHooked(t.Context(), 1, w.one(), nil)
	if result.Class != exit.Partial && result.Class != exit.Failed || h.results() != "migrate:succeeded" {
		t.Fatalf("first deployment: got the class %d and %q, want a failed rollout after the entry", result.Class, h.results())
	}
	w.repaired(web2, imageOne)
	for run, step := range []struct {
		release string
		results string
	}{{releaseOne, "migrate:already_completed"}, {releaseTwo, "migrate:succeeded"}, {releaseOne, "migrate:already_completed"}} {
		release := w.one()
		if step.release == releaseTwo {
			release = w.two()
		}
		result, h, _ := w.deployHooked(t.Context(), run+2, release, nil)
		if result.Class != exit.Success || result.Release != step.release || h.results() != step.results {
			t.Errorf("deployment %d: got the class %d with %q, the release %s and %q, want 0, %s and %q", run+2, result.Class, codes(result), result.Release, h.results(), step.release, step.results)
		}
	}
	w.gatesAre(releaseOne, "migrate:completed")
	w.gatesAre(releaseTwo, "migrate:completed")
}

// A completion on one targeted server counts on all of them and is copied
// to the others. The end of a run that reached one server settles what
// another server holds as started by the same run.
//
// Spec: HKS-015
func TestDeploy_PreSwitchRecordedOnSomeServers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		gates   map[string]string
		results string
	}{
		{name: "completed_on_one", gates: map[string]string{web2: "migrate:completed:1"}, results: "migrate:already_completed"},
		{name: "started_on_another", gates: map[string]string{web1: "migrate:started:1", web3: "migrate:completed:1"}, results: "migrate:already_completed"},
		{name: "failed_in_the_same_run", gates: map[string]string{web1: "migrate:started:1", web2: "migrate:failed:1"}, results: "migrate:succeeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, migrating())
			for server, entry := range tt.gates {
				w.putGate(server, entry)
			}
			result, h, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
			if result.Class != exit.Success || h.results() != tt.results {
				t.Fatalf("result: got the class %d with %q and %q, want 0 and %q", result.Class, codes(result), h.results(), tt.results)
			}
			w.gatesAre(releaseOne, "migrate:completed")
		})
	}
}

// While the outcome of an entry is not known on a targeted server,
// whatever its release, a deployment and a rollback are refused before
// they change anything. The refusal names the entry, where it ran and
// both answers.
//
// Cases HKS-015-9 and HKS-015-10.
//
// Spec: HKS-015, REL-039, STA-005
func TestUnknownOutcomeRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		put   func(w *world)
		cause string
	}{
		{
			name: "started", put: func(w *world) { w.putGate(web2, "migrate:started:1") },
			cause: "the pre-switch entry migrate of the release " + releaseOne + ", which ran on the operator machine",
		},
		{
			name: "failed_in_another_run", put: func(w *world) {
				w.putGate(web1, "migrate:failed:1")
				w.putGate(web2, "migrate:started:2")
			},
			cause: "the pre-switch entry migrate of the release " + releaseOne,
		},
		{
			name: "unreadable", put: func(w *world) {
				w.servers[web2].Files().WriteFile(w.tb, w.gateFile(releaseOne), []byte("{"))
			},
			cause: "every entry of the gate projects/shop/default/hooks/" + releaseOne + ".json, which cannot be read",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, migrating())
			w.seed(0, w.one())
			w.seed(1, w.two())
			tt.put(w)
			refused := func(command string, result Result) {
				t.Helper()
				if result.Class != exit.Refused || codes(result) != "hook.outcome_unknown/4@web2" || result.StateAfter != output.AfterUnchanged {
					t.Fatalf("%s: got the class %d, %q and the state %s, want 4, hook.outcome_unknown on web2 and unchanged", command, result.Class, codes(result), result.StateAfter)
				}
				failure := result.Errors[0]
				if !strings.Contains(failure.Cause, tt.cause) || failure.Next[0].Command != "starshift recover --hooks completed" || failure.Next[1].Command != "starshift recover --hooks rerun" {
					t.Errorf("%s: got the cause %q and the next actions %+v, want %q and both answers", command, failure.Cause, failure.Next, tt.cause)
				}
				for _, name := range w.names {
					if got := w.records(name); got != completed {
						t.Errorf("records of %s after the %s: got %q, want %q", name, command, got, completed)
					}
				}
			}
			result, h, _ := w.deployHooked(t.Context(), 3, w.release("3.0.0", manifestTwo, imageTwo), nil)
			refused("deployment", result)
			if got := h.results(); got != "" {
				t.Errorf("entries of the refused deployment: got %q, want none", got)
			}
			back, _ := w.rollbackOnce(4, "", nil)
			refused("rollback", back)
		})
	}
}

// A state that cannot be recorded: an entry whose start is not recorded
// on every targeted server does not run, and after an entry whose end is
// not recorded no container of the release is started.
//
// Spec: HKS-015, STA-002, REL-032
func TestDeploy_PreSwitchNotRecorded(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// write is the number of the write of the gate that is lost.
		write   int
		ran     bool
		results string
		others  string
		again   string
	}{
		{name: "start", write: 0, results: "migrate:not_run", others: "migrate:failed", again: "migrate:succeeded"},
		{name: "end", write: 1, ran: true, results: "migrate:succeeded", others: "migrate:completed", again: "migrate:already_completed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, migrating())
			first := w.hookRun(w.effective, "deploy", 1, &recorder{}, nil)
			run := w.attempt(t.Context(), 1, w.one(), at(fault.LostBefore, web2, atGateStart+tt.write), func(request *Request, _ fleet) { request.Hooks = first.hooks })
			result := run.result
			if result.Class != exit.Partial || !strings.Contains(codes(result), "hook.not_recorded/") || first.results() != tt.results || (first.notes(t) != nil) != tt.ran {
				t.Errorf("result: got the class %d, %q and %q with the notes %q, want 5, hook.not_recorded and %q", result.Class, codes(result), first.results(), first.notes(t), tt.results)
			}
			for _, name := range w.names {
				if got := w.serving(name); got != "" {
					t.Errorf("containers of %s: got %q, want none", name, got)
				}
			}
			for _, name := range []string{web1, web3} {
				if got := w.gate(name, releaseOne); got != tt.others {
					t.Errorf("gate of %s: got %q, want %q", name, got, tt.others)
				}
			}
			second, h, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
			if second.Class != exit.Success || h.results() != tt.again {
				t.Errorf("second deployment: got the class %d with %q and %q, want 0 and %q", second.Class, codes(second), h.results(), tt.again)
			}
			w.gatesAre(releaseOne, "migrate:completed")
		})
	}
}

// A signal while an entry of pre-switch runs: the entry is cancelled and
// recorded as failed, no container is started, and the next deployment
// runs the entry.
//
// Spec: HKS-014, HKS-015, CLI-032
func TestDeploy_StoppedDuringPreSwitch(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(`pre-switch: [{name: migrate, run: "echo ready; test -e fixed || sleep 600"}]`))
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	result, h, _ := w.deployHooked(ctx, 1, w.one(), func(_ *Request, h *hookRun) {
		h.during = func(event output.Event) {
			if line, is := event.(output.HookOutput); is && line.Line == "ready" {
				cancel(&stop.EndError{Signal: stop.Interrupt})
			}
		}
	})
	if result.Class != exit.Interrupted || codes(result) != "interrupted.signal/130" || h.results() != "migrate:cancelled" {
		t.Fatalf("result: got the class %d, %q and %q, want 130 with the error of the signal alone and the entry cancelled", result.Class, codes(result), h.results())
	}
	w.gatesAre(releaseOne, "migrate:failed")
	second, h, _ := w.deployHooked(t.Context(), 2, w.one(), func(_ *Request, h *hookRun) { w.fixed(h) })
	if second.Class != exit.Success || h.results() != "migrate:succeeded" {
		t.Errorf("second deployment: got the class %d with %q and %q, want 0 and the entry run", second.Class, codes(second), h.results())
	}
}

// The boundaries of one server in a first deployment with one entry at
// pre-switch, by their number on that server.
const atGateStart = 20 // the write of the entry as started

// A first deployment with an entry at pre-switch, interrupted on web2
// while the gate is written. After a death the operator answers for an
// entry whose outcome is not known with recover --hooks rerun. An entry that a server records as completed never
// runs again (invariant 6 of the design).
//
// Spec: HKS-015, STA-002, STA-011, STA-020, STA-021, REL-037
func TestScenario_PreSwitch(t *testing.T) {
	t.Parallel()
	s := scenarioOf(migrating(), func(*world) {}, func(ctx context.Context, w *world, attempt int, reach fleet, events *recorder, held *locks) Result {
		known := w.answered(context.WithoutCancel(ctx))
		request := w.request(attempt, w.one(), reach, events)
		request.take = held.take
		h := w.hookRun(w.effective, "deploy", attempt, events, nil)
		request.Hooks = h.hooks
		result := Deploy(ctx, request)
		if ran := h.notes(w.tb); known && len(ran) > 0 || len(ran) > 1 {
			w.tb.Errorf("run %d: got the entry run %d times, recorded as completed before: %t, want it never run again", attempt, len(ran), known)
		}
		return result
	})
	result := run(t, s, part{kinds: []fault.Kind{fault.DeathBefore, fault.DeathAfter, fault.LostAfter, fault.Signal}, only: on(web2, atGateStart, atGateStart+1)})
	fields := strings.Fields(boundariesOf(result.Calls, web2))
	if len(fields) < atGateStart+1 || fields[atGateStart-2] != "state-mkdir" || fields[atGateStart-1] != "state-write" || fields[atGateStart] != "state-write" {
		t.Errorf("boundaries of %s in the run without an interruption: got %q, want the two writes of the gate from the boundary %d on", web2, fields, atGateStart)
	}
}

// answered gives the answer rerun of the operator where the outcome of an
// entry is not known, and reports whether a server records the entry as
// completed.
func (w *world) answered(ctx context.Context) bool {
	w.tb.Helper()
	completed := false
	for _, name := range w.names {
		completed = completed || w.gateIn(ctx, name, releaseOne) == "migrate:completed"
	}
	if result := w.recover(ctx, 9, audit.HooksRerun, nil); result.Class != exit.Success {
		w.tb.Errorf("recover --hooks rerun: got the class %d with %q, want 0", result.Class, codes(result.Result))
	}
	return completed
}

// The plan of a deployment states for each pre-switch entry what the
// targeted servers record of it for the release, over all of them, and
// whether it runs: what completed on one server does not run again.
//
// Case REL-013-12.
//
// Spec: REL-013, HKS-015
func TestDeploy_PlanStatesTheRecordedStateOfTheEntries(t *testing.T) {
	t.Parallel()
	w := newWorld(t, hooked(`pre-switch: [{name: a, run: "true"}, {name: b, run: "true"}, {name: c, run: "true"}, {name: d, run: "true"}]`))
	w.putGate(web1, "a:completed:1", "b:failed:1", "d:skipped:1")
	w.putGate(web2, "a:started:1", "b:started:1")
	result, h, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
	if result.Class != exit.Success || result.Plan == nil {
		t.Fatalf("deployment: got the class %d with %q, want 0 and a plan", result.Class, codes(result))
	}
	var recorded []string
	for _, entry := range result.Plan.Hooks[0].Entries {
		recorded = append(recorded, entry.Entry+":"+string(entry.Recorded))
	}
	if got, want := strings.Join(recorded, " "), "a:completed b:failed c:not_run d:not_run"; got != want {
		t.Errorf("recorded states of the plan: got %q, want %q", got, want)
	}
	if got, want := h.results(), "a:already_completed b:succeeded c:succeeded d:succeeded"; got != want {
		t.Errorf("entries that ran: got %q, want %q, as the plan states", got, want)
	}
}

// The plan of a deployment and of a rollback that change nothing on any
// targeted server lists the entries of the hook points that run then, and
// no others.
//
// Spec: REL-013, HKS-004
func TestPlan_HookPointsWithoutAChange(t *testing.T) {
	t.Parallel()
	var lines []string
	for _, point := range []string{"pre-deploy", "pre-switch", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally"} {
		lines = append(lines, point+`: ["true"]`)
	}
	w := newWorld(t, hooked(lines...))
	points := func(result Result) string {
		if result.Class != exit.Success || result.Plan == nil {
			t.Fatalf("got the class %d with %q, want 0 and a plan", result.Class, codes(result))
		}
		var names []string
		for _, hook := range result.Plan.Hooks {
			names = append(names, hook.Point)
		}
		return strings.Join(names, " ")
	}
	first, _, _ := w.deployHooked(t.Context(), 1, w.one(), nil)
	if got, want := points(first), "pre-deploy pre-switch pre-batch post-batch post-deploy on-failure finally"; got != want {
		t.Errorf("first deployment: got %q, want %q", got, want)
	}
	again, _, _ := w.deployHooked(t.Context(), 2, w.one(), nil)
	back, _ := w.rollbackOnce(3, releaseOne, func(request *RollbackRequest) {
		request.Hooks = w.hookRun(w.effective, "rollback", 3, &recorder{}, nil).hooks
	})
	for name, result := range map[string]Result{"deployment": again, "rollback": back} {
		if got, want := points(result), "post-deploy on-failure finally"; result.Outcome != output.OutcomeUnchanged || got != want {
			t.Errorf("%s without a change: got the outcome %s and %q, want unchanged and %q", name, result.Outcome, got, want)
		}
	}
}

// The recorded state of an entry whose outcome no targeted server holds is
// unknown, and so is that of every entry of a gate that cannot be read. A
// deployment is refused then, so only the function shows it.
//
// Spec: REL-013, HKS-015
func TestRecorded_Unknown(t *testing.T) {
	t.Parallel()
	const file = "hooks/one.json"
	started := state.Gate{Entries: []state.GateEntry{{Name: "migrate", State: state.EntryStarted, Operation: "1"}}}
	for name, gates := range map[string]deploy.Gates{
		"started":    {Files: []string{file}, Read: map[string]state.Gate{file: started}},
		"unreadable": {Files: []string{file}, Unreadable: []string{file}},
	} {
		d := &deployment{sites: []*site{{}, {gates: gates}}}
		if got := d.recorded(file, "migrate"); got != planner.RecordedUnknown || got.Runs() {
			t.Errorf("%s: got %q, want unknown, which does not run", name, got)
		}
	}
}
