package fault

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The proof of the harness. The procedure below exists in this test only:
// it replaces the container of the service "web", which has no route,
// with a container of a new release, in the order of the design (section
// 5.2). Its faults are deliberate variants with one mistake each, which
// the invariants or the comparison of the final states must find.

// The faults of the procedure of the proof.
const (
	// faultNone is the procedure as the design states it.
	faultNone = ""
	// faultNoClear leaves leftovers in place.
	faultNoClear = "no_clear"
	// faultRetireFirst retires the former container before the record
	// names the new one.
	faultRetireFirst = "retire_first"
	// faultAdopt starts a container that an earlier run created, in the
	// place of a new one.
	faultAdopt = "adopt"
	// faultKeepVolumes removes a container without its anonymous
	// volumes.
	faultKeepVolumes = "keep_volumes"
	// faultTailService keeps the log tail of a leftover under the name
	// of a service that the server does not have.
	faultTailService = "tail_service"
	// faultTailName keeps the log tail of a leftover under a name
	// without the time and the container.
	faultTailName = "tail_name"
)

// The times of the procedure of the proof.
const (
	readyTimeout = 30 * time.Second
	readyPause   = time.Second
	removals     = 3
	tailLines    = 200
)

// errLockLost is the error of the procedure when it finds its lock lost
// before a changing request.
var errLockLost = errors.New("the lock is lost; no further change is made")

// replacement is one run of the procedure of the proof.
type replacement struct {
	world     *world
	engine    engine.Engine
	directory script.Directory
	// held reports whether the run still holds its lock, as the answers
	// to its heartbeats would tell it.
	held  func() bool
	run   int
	fault string
}

// do replaces the container of the service.
func (r *replacement) do(ctx context.Context) error {
	w := r.world
	// Observe.
	containers, err := r.engine.ContainerList(ctx, map[string]string{
		labelProject: project, labelEnvironment: environment, labelService: "web",
	})
	if err != nil {
		return fmt.Errorf("observe: %w", err)
	}
	file := w.serviceFile("web")
	data, err := w.server.Files().ReadFile(ctx, file)
	if err != nil {
		return fmt.Errorf("observe: %w", err)
	}
	record, err := state.DecodeService(file, data)
	if err != nil {
		return fmt.Errorf("observe: %w", err)
	}
	var current *engine.ContainerSummary
	var adopted *engine.ContainerSummary
	// Clear the leftovers (rule R2).
	for _, c := range containers {
		switch {
		case record.Container != nil && c.ID == record.Container.ID:
			current = &c
		case r.fault == faultNoClear:
		case r.fault == faultAdopt && c.State == engine.StateCreated && c.Labels[labelHash] == newHash:
			adopted = &c
		default:
			if err := r.clear(ctx, c.ID, c.State); err != nil {
				return fmt.Errorf("clear a leftover: %w", err)
			}
		}
	}
	// Compare.
	if current != nil && current.State == engine.StateRunning && current.Labels[labelHash] == newHash && current.Image == newImage {
		return nil
	}
	// Create the new container (rule R3).
	id, name, err := r.create(ctx, adopted)
	if err != nil {
		return err
	}
	if r.fault == faultRetireFirst && current != nil {
		if err := r.retire(ctx, current.ID); err != nil {
			return err
		}
	}
	// Make current: one durable write.
	made := webRecord(state.WantedRunning, newRelease, id, name, false, r.run)
	made.Time = w.clock.Now()
	if err := r.directory.WriteFile(ctx, file, encode(w.tb, made)); err != nil {
		return fmt.Errorf("make current: %w", err)
	}
	// Retire the former container (rule R4).
	if r.fault != faultRetireFirst && current != nil {
		if err := r.retire(ctx, current.ID); err != nil {
			return fmt.Errorf("the new container is current, and the former one is not retired: %w", err)
		}
	}
	return nil
}

// create creates and starts the new container and waits until it is
// ready. When a step fails, the container is cleared and the service has
// failed.
func (r *replacement) create(ctx context.Context, adopted *engine.ContainerSummary) (id, name string, err error) {
	if !r.held() {
		return "", "", errLockLost
	}
	if adopted != nil {
		id, name = adopted.ID, adopted.Name
	} else {
		spec := r.world.spec("web", newRelease, newImage, newHash, r.run)
		name = spec.Name
		if id, err = r.engine.ContainerCreate(ctx, spec); err != nil {
			return "", "", fmt.Errorf("create: %w", err)
		}
	}
	err = r.startAndWait(ctx, id)
	if err != nil {
		if clearErr := r.clear(ctx, id, engine.StateRunning); clearErr != nil {
			err = fmt.Errorf("%w; the container is not cleared: %w", err, clearErr)
		}
		return "", "", err
	}
	return id, name, nil
}

// startAndWait starts a container once and waits until its health check
// has passed.
func (r *replacement) startAndWait(ctx context.Context, id string) error {
	if !r.held() {
		return errLockLost
	}
	if err := r.engine.ContainerStart(ctx, id); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	ctx, cancel := r.world.clock.WithTimeout(ctx, readyTimeout)
	defer cancel()
	for {
		c, err := r.engine.ContainerInspect(ctx, id)
		switch {
		case err != nil:
			return fmt.Errorf("wait for readiness: %w", err)
		case c.State != engine.StateRunning:
			return fmt.Errorf("wait for readiness: the container is %s", c.State)
		case c.Health == engine.HealthHealthy:
			return nil
		}
		if err := r.world.clock.Sleep(ctx, readyPause); err != nil {
			return fmt.Errorf("wait for readiness: %w", err)
		}
	}
}

// clear removes a container with force. A container that runs gets its
// stop signal and its stop timeout first; nothing is relied on from that.
// The log tail is kept before the removal (rule R2, step 2).
func (r *replacement) clear(ctx context.Context, id string, observed engine.State) error {
	if observed == engine.StateRunning {
		gone, err := r.stop(ctx, id)
		if gone || errors.Is(err, errLockLost) {
			return err
		}
	}
	r.keep(ctx, id)
	return r.remove(ctx, id)
}

// keep stores the last lines of the log of a container in the state
// directory. A log that cannot be read, an empty log and a file that is
// not written do not delay the removal.
func (r *replacement) keep(ctx context.Context, id string) {
	w := r.world
	tail, err := r.engine.ContainerLogs(ctx, id, tailLines)
	if err != nil || len(tail) == 0 {
		return
	}
	service := "web"
	if r.fault == faultTailService {
		service = "api"
	}
	file, err := w.namespace.LogFile(w.clock.Now(), service, id)
	if err != nil {
		return
	}
	if r.fault == faultTailName {
		file = w.namespace.LogsDir() + "/web.log"
	}
	// The removal follows whatever the script answers: a lost lock is
	// found by the check before it.
	_ = r.directory.WriteFile(ctx, file, tail)
}

// retire retires a container that is no longer current: the restart
// policy "no", the stop signal, the stop timeout, and the removal
// whatever the steps before it answered.
func (r *replacement) retire(ctx context.Context, id string) error {
	if !r.held() {
		return errLockLost
	}
	var missing *engine.NotFoundError
	if err := r.engine.ContainerUpdate(ctx, id, engine.RestartNo); errors.As(err, &missing) {
		return nil
	}
	gone, err := r.stop(ctx, id)
	if gone || errors.Is(err, errLockLost) {
		return err
	}
	return r.remove(ctx, id)
}

// stop sends the stop signal and waits for the exit, at most for the stop
// timeout. It reports true when the container does not exist any more.
func (r *replacement) stop(ctx context.Context, id string) (gone bool, err error) {
	if !r.held() {
		return false, errLockLost
	}
	var missing *engine.NotFoundError
	if err := r.engine.ContainerKill(ctx, id, engine.SignalTerminate); err != nil {
		// A container that is gone counts as removed; any other answer,
		// such as that of a container that does not run, leads to the
		// removal.
		return errors.As(err, &missing), nil
	}
	ctx, cancel := r.world.clock.WithTimeout(ctx, stopTimeout)
	defer cancel()
	// Nothing is relied on from the wait: the removal follows whatever it
	// answers (rule R2, step 1, and rule R4, step 5).
	_, _ = r.engine.ContainerWait(ctx, id)
	return false, nil
}

// remove removes a container with force and with its anonymous volumes.
// The answer 404 counts as removed. A removal that is not confirmed after
// three attempts fails.
func (r *replacement) remove(ctx context.Context, id string) error {
	options := engine.RemoveOptions{Force: true, Volumes: r.fault != faultKeepVolumes}
	var err error
	for range removals {
		if !r.held() {
			return errLockLost
		}
		var missing *engine.NotFoundError
		if err = r.engine.ContainerRemove(ctx, id, options); err == nil || errors.As(err, &missing) {
			return nil
		}
	}
	return fmt.Errorf("remove: %w", err)
}

// proof returns the scenario of the proof: the service "web" runs the
// former release, and the command replaces its container with one of the
// new release.
func proof(fault string) Scenario {
	return Scenario{
		Setup: func(tb testing.TB) Stage {
			tb.Helper()
			w := newWorld(tb)
			id, name := w.container(tb.Context(), "web", oldRelease, oldImage, oldHash, true)
			w.put(w.serviceFile("web"), encode(tb, webRecord(state.WantedRunning, oldRelease, id, name, false, 0)))
			var mu sync.Mutex
			var hold *model.Hold
			return Stage{
				Targets: []Target{w.target()},
				Run: func(ctx context.Context, servers []Server, attempt int) error {
					mu.Lock()
					hold = w.hold(attempt)
					mine := hold
					mu.Unlock()
					r := &replacement{
						world:     w,
						engine:    servers[0].Engine,
						directory: w.directory(servers[0].Runner, attempt),
						held:      mine.Held,
						run:       attempt,
						fault:     fault,
					}
					err := r.do(ctx)
					if releaseErr := mine.Release(); err == nil {
						err = releaseErr
					}
					return err
				},
				LoseLock: func(string) {
					mu.Lock()
					defer mu.Unlock()
					if err := hold.Release(); err != nil {
						tb.Errorf("end the lock: got %v, want no error", err)
					}
				},
			}
		},
		Outcome: func(_ Interruption, err error) error {
			if err == nil {
				return errors.New("the run reports success although a request was not answered or the lock was lost")
			}
			return nil
		},
	}
}

// The procedure of the proof passes the test of one scenario with every
// interruption at every boundary. The procedure is no code of the
// product, so the test covers no requirement of the specification.
func TestScenario_Proof(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	result := Test(t, proof(faultNone))
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d, third runs after a late request: %d",
		result.Boundaries, result.Cases, result.Runs, result.ThirdRuns)

	var ops []string
	for _, call := range result.Calls {
		ops = append(ops, call.Op)
	}
	want := "ContainerList ContainerCreate ContainerStart ContainerInspect ContainerInspect ContainerInspect " +
		"state-write ContainerUpdate ContainerKill ContainerWait ContainerRemove"
	if got := strings.Join(ops, " "); got != want {
		t.Errorf("boundaries of the run without an interruption: got %q, want %q", got, want)
	}
	// Four kinds apply to each of the 11 boundaries, the late request to
	// the 5 requests that the daemon carries out without their client,
	// and the loss of the lock to each boundary but the last.
	if want := 4*11 + 5 + 10; result.Cases != want {
		t.Errorf("interrupted runs: got %d, want %d", result.Cases, want)
	}
	// The one request whose late effect the second run cannot see is the
	// creation: the container appears after the run listed the
	// containers, and the third run clears it.
	if result.ThirdRuns != 1 {
		t.Errorf("third runs: got %d, want 1, for the late creation", result.ThirdRuns)
	}
	if want := 1 + 2*result.Cases + result.ThirdRuns; result.Runs != want {
		t.Errorf("runs of the command: got %d, want %d", result.Runs, want)
	}
}

// A procedure with one mistake does not pass: the harness finds each
// fault, by the invariant that the fault breaks or by the comparison of
// the final states, and a fault that shows only after an interruption is
// found only there.
func TestScenario_FindsFaults(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	tests := []struct {
		fault string
		// kinds are the kinds of interruption of the test: two of them
		// show a fault that shows after an interruption.
		kinds []Kind
		// reference states that the run without an interruption already
		// shows the fault.
		reference bool
		// want are parts of findings that must be among the findings.
		want []string
	}{
		{faultNoClear, []Kind{DeathAfter, LostBefore}, false, []string{
			"the command did not converge: web1: leftover: the container",
			"the command did not converge: the final state differs: + web1: container of shop/production/web, leftover",
			"invariant 2 on web1",
		}},
		{faultAdopt, []Kind{DeathAfter, LockLost}, false, []string{
			"invariant 2 on web1 at boundary 2: the run starts the container",
			"invariant 5 on web1",
		}},
		{faultRetireFirst, nil, true, []string{
			"invariant 3 on web1 at boundary 7: ContainerUpdate names the container",
			"invariant 3 on web1 at boundary 8: ContainerKill names the container",
			"invariant 3 on web1 at boundary 10: ContainerRemove names the container",
		}},
		{faultKeepVolumes, nil, true, []string{
			"invariant 8 on web1 after the run: the anonymous volume",
		}},
		{faultTailService, []Kind{DeathAfter, LockLost}, false, []string{
			"invariant 9 on web1 after the run: the kept log tail projects/shop/production/logs/",
			"names the service shop/production/api, of which the run knows no record and no container",
		}},
		{faultTailName, []Kind{DeathAfter, LockLost}, false, []string{
			"invariant 9 on web1 after the run: projects/shop/production/logs/web.log: the name is not that of a kept log tail",
			"the command did not converge: web1: unreadable: projects/shop/production/logs/web.log: the name is not that of a kept log tail",
		}},
	}
	for _, test := range tests {
		t.Run(test.fault, func(t *testing.T) {
			t.Parallel()
			scenario := proof(test.fault)
			scenario.Kinds = test.kinds
			result := Explore(t.Context(), t, scenario)
			if len(result.Failures) == 0 {
				t.Fatalf("findings: got none, want the fault to be found")
			}
			var findings []string
			inReference := 0
			for _, failure := range result.Failures {
				findings = append(findings, failure.String())
				if failure.Interruption.Kind == None {
					inReference++
				}
			}
			all := strings.Join(findings, "\n")
			for _, want := range test.want {
				if !strings.Contains(all, want) {
					t.Errorf("findings: got\n%s\nwant one that contains %q", all, want)
				}
			}
			if got := inReference > 0; got != test.reference {
				t.Errorf("findings in the run without an interruption: got %d, want some: %t\n%s", inReference, test.reference, all)
			}
			t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d, findings: %d, first: %s",
				result.Boundaries, result.Cases, result.Runs, len(result.Failures), findings[0])
		})
	}
}

// A late request takes effect after each boundary of the second run in
// turn, and the procedure of the proof passes in every case: a request
// for a container that the late request has removed in the meantime is
// answered with 404 (F-740 to F-743).
func TestScenario_LateEverywhere(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	scenario := proof(faultNone)
	scenario.Kinds = []Kind{Late}
	scenario.LateEverywhere = true
	result := Explore(t.Context(), t, scenario)
	for _, failure := range result.Failures {
		t.Errorf("scenario: got %s, want no finding", failure)
	}
	if result.Cases <= 5 {
		t.Errorf("interrupted runs: got %d, want more than the 5 late requests, one for each boundary of the second run", result.Cases)
	}
	t.Logf("boundaries: %d, interrupted runs: %d, runs of the command: %d, third runs: %d",
		result.Boundaries, result.Cases, result.Runs, result.ThirdRuns)
}

// A scenario applies its interruptions to the boundaries that it accepts
// and to no other, and to every boundary when it sets no limit.
func TestScenario_Cases(t *testing.T) {
	calls := []Call{
		{Number: 1, Op: "ContainerList", Interface: EngineRequest},
		{Number: 2, Op: "ContainerCreate", Interface: EngineRequest, Changes: true, Late: true},
		{Number: 3, Op: "state-write", Interface: FixedScript, Changes: true},
		{Number: 4, Op: "ContainerRemove", Interface: EngineRequest, Changes: true, Late: true},
	}
	scripts := func(call Call) bool { return call.Interface == FixedScript }
	tests := []struct {
		name     string
		scenario Scenario
		want     string
	}{
		{
			name: "every_kind_at_every_boundary",
			want: "death_before/1 death_after/1 lost_before/1 lost_after/1 lock_lost/1 " +
				"death_before/2 death_after/2 lost_before/2 lost_after/2 late/2 lock_lost/2 " +
				"death_before/3 death_after/3 lost_before/3 lost_after/3 lock_lost/3 " +
				"death_before/4 death_after/4 lost_before/4 lost_after/4 late/4",
		},
		{name: "one_kind", scenario: Scenario{Kinds: []Kind{DeathAfter}}, want: "death_after/1 death_after/2 death_after/3 death_after/4"},
		{name: "no_kind", scenario: Scenario{Kinds: []Kind{}}, want: ""},
		{name: "one_kind_at_the_accepted_boundaries", scenario: Scenario{Kinds: []Kind{DeathAfter}, Only: scripts}, want: "death_after/3"},
		{
			name: "every_kind_at_the_accepted_boundaries", scenario: Scenario{Only: scripts},
			want: "death_before/3 death_after/3 lost_before/3 lost_after/3 lock_lost/3",
		},
		{name: "no_boundary_accepted", scenario: Scenario{Only: func(Call) bool { return false }}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, interruption := range tt.scenario.cases(calls) {
				got = append(got, interruption.String())
			}
			if joined := strings.Join(got, " "); joined != tt.want {
				t.Errorf("interruptions:\n got %q\nwant %q", joined, tt.want)
			}
		})
	}
}

// A run that ends before the boundary of its interruption is a finding
// that states the error of the run.
func TestScenario_RunEndsBeforeTheBoundary(t *testing.T) {
	scripttest.Require(t)
	s := proof(faultNone)
	setup := s.Setup
	s.Setup = func(tb testing.TB) Stage {
		tb.Helper()
		stage := setup(tb)
		stage.Run = func(context.Context, []Server, int) error { return errors.New("the first read was not answered") }
		return stage
	}
	got := s.interrupted(t.Context(), t, Interruption{Kind: DeathAfter, At: 3}, end{})
	want := "the interruption was not applied: the run had 0 boundaries and ended with the error: the first read was not answered"
	if len(got.Failures) != 1 || !strings.Contains(got.Failures[0].String(), want) {
		t.Errorf("findings: got %v, want one that holds %q", got.Failures, want)
	}
}

// The kept log tails are compared in one direction only: a state with
// fewer tails than the run without an interruption left is a finding, and
// one with more is none.
func TestFewerTails(t *testing.T) {
	const logs = "web1: projects/shop/production/logs"
	const other = "web1: projects/blog/staging/logs"
	tests := []struct {
		name      string
		reference map[string]int
		got       map[string]int
		want      []string
	}{
		{name: "none_on_either_side"},
		{name: "same_number", reference: map[string]int{logs: 2}, got: map[string]int{logs: 2}},
		{name: "more", reference: map[string]int{logs: 1}, got: map[string]int{logs: 3}},
		{name: "more_where_the_reference_has_none", got: map[string]int{logs: 1}},
		{name: "fewer", reference: map[string]int{logs: 2}, got: map[string]int{logs: 1}, want: []string{
			"the final state differs: " + logs + " holds 1 kept log tails, want 2 or more",
		}},
		{name: "none_left", reference: map[string]int{logs: 1}, want: []string{
			"the final state differs: " + logs + " holds 0 kept log tails, want 1 or more",
		}},
		{name: "fewer_in_one_of_two_directories", reference: map[string]int{logs: 1, other: 2}, got: map[string]int{logs: 4, other: 1}, want: []string{
			"the final state differs: " + other + " holds 1 kept log tails, want 2 or more",
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := fewerTails(test.reference, test.got); !slices.Equal(got, test.want) {
				t.Errorf("fewerTails: got %q, want %q", got, test.want)
			}
		})
	}
}

// The comparison of the final states finds a server that holds fewer kept
// log tails than the run without an interruption left, and accepts one
// that holds more.
func TestConverged_KeptLogTails(t *testing.T) {
	ctx := context.Background()
	stage := func(tails int) Stage {
		w := newWorld(t)
		for index := range tails {
			w.put(fmt.Sprintf("%s/20261229T14301%dZ-web-4f1c2b3a5d6e.log", w.namespace.LogsDir(), index), []byte("line\n"))
		}
		return Stage{Targets: []Target{w.target()}}
	}
	_, reference, err := final(ctx, stage(2), Options{}, false)
	if err != nil {
		t.Fatalf("final: got %v, want no error", err)
	}
	tests := []struct {
		name  string
		tails int
		want  []string
	}{
		{name: "same_number", tails: 2},
		{name: "more", tails: 3},
		{name: "fewer", tails: 1, want: []string{"the final state differs: web1: projects/shop/production/logs holds 1 kept log tails, want 2 or more"}},
		{name: "none", tails: 0, want: []string{"the final state differs: web1: projects/shop/production/logs holds 0 kept log tails, want 2 or more"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Scenario{}.converged(ctx, stage(test.tails), reference)
			if err != nil {
				t.Fatalf("converged: got %v, want no error", err)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("converged: got %q, want %q", got, test.want)
			}
		})
	}
}
