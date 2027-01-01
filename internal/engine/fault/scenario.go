package fault

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
)

// Target is one server of a scenario, as its test set it up: the engine
// and the runner of the server itself, without an injector.
type Target struct {
	// Name names the server in the calls of a run.
	Name   string
	Engine engine.Engine
	Runner script.Runner
	Files  Files
}

// Server is one server of a scenario as a run sees it: every request and
// every fixed script passes the injector of the run.
type Server struct {
	Name   string
	Engine engine.Engine
	Runner script.Runner
}

// Stage is one starting state of a scenario with its servers.
type Stage struct {
	// Targets are the servers.
	Targets []Target
	// Run runs the command of the scenario once, from its begin to its
	// end, as one invocation of the program does: it takes its locks,
	// reaches the servers only through the given servers, and releases
	// its locks when it returns. The attempt is 1 for the run that is
	// interrupted and counts up for each run after it.
	Run func(ctx context.Context, servers []Server, attempt int) error
	// LoseLock ends the locks that the running command holds on a
	// server, as a failed heartbeat of the lock session does, and lets
	// the command know. Nil means that the scenario is not interrupted
	// with LockLost.
	LoseLock func(server string)
	// Close releases what the stage holds. It may be nil.
	Close func()
}

// Scenario is a command and a starting state (plan 0002, "The test of
// one scenario").
type Scenario struct {
	// Setup builds the starting state anew. Test calls it from several
	// goroutines at the same time, each with the test of its own case.
	Setup func(tb testing.TB) Stage
	// Options state what the command is, for the invariants.
	Options Options
	// Kinds are the kinds of interruption to apply. Nil means every
	// kind.
	Kinds []Kind
	// Only limits the interruptions to the boundaries whose call it
	// accepts, in the run without an interruption. Nil means every
	// boundary. A scenario that begins after the boundaries of another
	// scenario limits itself to the boundaries that it adds, where the
	// time of a test asks for it; the complete matrix sets no limit.
	Only func(call Call) bool
	// PerServer names every interruption by the boundary of one server:
	// its number counts the boundaries of that server only. A command
	// that works on several servers at the same time makes its requests
	// to one server in a fixed order, while the order between the servers
	// is free; a number that counts every boundary of the run would name
	// another request in every run.
	PerServer bool
	// History compares the release records of the final states as a
	// command across several servers leaves them: such a command closes
	// the record of a run that did not complete as failed, and the run
	// after it writes a record with the next sequence number (REL-028,
	// REL-037). The failed records are then history: a final state may
	// hold more of them than the run without an interruption left, and
	// never fewer. Every other record is compared without its sequence
	// number and without the actions of its stateful services, which an
	// interrupted run may have created, and so is the release that is
	// current.
	History bool
	// LateEverywhere lets a request that is carried out late take effect
	// after each boundary of the next run in turn, with the starting
	// state set up again for each. Without it the request takes effect
	// once, after the first boundary of the next run.
	LateEverywhere bool
	// Outcome checks the result of a run whose process survived its
	// interruption: the exit class and the outcome of each server (step
	// 4). It returns an error that states what is wrong. It may be nil.
	Outcome func(interruption Interruption, err error) error
}

// Failure is one finding of the test of a scenario.
type Failure struct {
	// Interruption is the interruption of the case, with the kind None
	// for the run without one.
	Interruption Interruption
	// Run is the number of the run of the case in which it was found.
	Run int
	// Message states what was found.
	Message string
}

// String names the case, the run and what was found.
func (f Failure) String() string {
	return fmt.Sprintf("%s, run %d: %s", f.Interruption, f.Run, f.Message)
}

// Result is what the test of a scenario did and found.
type Result struct {
	// Boundaries is the number of step boundaries of the run without an
	// interruption.
	Boundaries int
	// Calls are the calls of that run.
	Calls []Call
	// Cases is the number of interrupted runs, and Runs the number of
	// runs of the command in all.
	Cases int
	Runs  int
	// ThirdRuns is the number of cases in which a request that was
	// carried out late left something that only a third run removed.
	ThirdRuns int
	// Failures are the findings. A scenario passes when there is none.
	Failures []Failure
}

// add adds the counts and the findings of a part of the test.
func (r *Result) add(part Result) {
	r.Cases += part.Cases
	r.Runs += part.Runs
	r.ThirdRuns += part.ThirdRuns
	r.Failures = append(r.Failures, part.Failures...)
}

// fail adds a finding.
func (r *Result) fail(interruption Interruption, run int, format string, arguments ...any) {
	r.Failures = append(r.Failures, Failure{
		Interruption: interruption,
		Run:          run,
		Message:      fmt.Sprintf(format, arguments...),
	})
}

// Explore runs the test of one scenario and returns what it found:
//
//  1. The command runs without an interruption. Its boundaries are
//     counted, the invariants are checked, nothing may be left open
//     (SettledAfter), and the final state is kept (Snapshot).
//  2. For every boundary and every kind of interruption that applies to
//     it, the starting state is set up again and the command runs with
//     that interruption.
//  3. The invariants are checked on what is left.
//  4. Where the process survived, Outcome checks its result.
//  5. The command runs again without an interruption. The invariants are
//     checked, nothing may be left open, and the final state must equal
//     that of step 1. The kept log tails are new by design and are not
//     part of that state; no fewer of them may be left than in step 1.
//
// A request that is carried out late takes effect while the second run
// is under way. The second run must keep the invariants. Where it could
// not see what the request left, for example a container that was created
// after the run had listed the containers, that is a leftover which the
// next run clears first (design, section 2, item 7): a third run is made
// and must reach the final state. Result.ThirdRuns counts these cases.
//
// A request to the engine that is answered with an error which is none
// of the error types of package engine is a finding: it is how a model
// server states that it does not model a case.
//
// Step 6 of the plan, a rollback or "recover --abort" in the place of
// the second run, is written as a scenario of its own when those commands
// exist: its Run runs the other command from the second attempt on.
func Explore(ctx context.Context, tb testing.TB, s Scenario) Result {
	tb.Helper()
	result, reference, ok := s.reference(ctx, tb)
	if !ok {
		return result
	}
	for _, interruption := range s.cases(result.Calls) {
		result.add(s.interrupted(ctx, tb, interruption, reference))
	}
	return result
}

// Test runs the test of one scenario as Explore does, each interruption
// as a subtest of its own that runs in parallel with the others, and
// reports every finding as an error of its subtest.
func Test(t *testing.T, s Scenario) Result {
	t.Helper()
	result, reference, ok := s.reference(t.Context(), t)
	for _, failure := range result.Failures {
		t.Errorf("scenario: got %s, want no finding", failure)
	}
	if !ok {
		return result
	}
	var mu sync.Mutex
	// The subtests of this group run in parallel; the group ends when
	// each of them has ended.
	t.Run("interruptions", func(t *testing.T) {
		for _, interruption := range s.cases(result.Calls) {
			t.Run(interruption.String(), func(t *testing.T) {
				t.Parallel()
				part := s.interrupted(t.Context(), t, interruption, reference)
				for _, failure := range part.Failures {
					t.Errorf("scenario: got %s, want no finding", failure)
				}
				mu.Lock()
				defer mu.Unlock()
				result.add(part)
			})
		}
	})
	return result
}

// cases returns the interruptions that apply to the calls of the run
// without an interruption.
func (s Scenario) cases(calls []Call) []Interruption {
	kinds := s.Kinds
	if kinds == nil {
		kinds = Kinds()
	}
	// The last boundary of the run and of each server.
	last := map[string]int{}
	for _, call := range calls {
		last[call.Server] = call.Number
	}
	var cases []Interruption
	for _, call := range calls {
		if s.Only != nil && !s.Only(call) {
			continue
		}
		final := call.Number == len(calls)
		interruption := Interruption{At: call.Number}
		if s.PerServer {
			final = call.Number == last[call.Server]
			interruption = Interruption{At: call.Local, Server: call.Server}
		}
		for _, kind := range kinds {
			switch {
			case kind == Late && !call.Late:
			case kind == LockLost && final:
				// A lock that is lost after the last boundary changes
				// nothing.
			default:
				interruption.Kind = kind
				cases = append(cases, interruption)
			}
		}
	}
	return cases
}

// attempt is one run of the command of a stage.
type attempt struct {
	injector *Injector
	err      error
}

// run runs the command of a stage once, with an injector that the caller
// prepared, and checks the invariants while it runs and on what it
// leaves. It returns false when the servers cannot be observed.
func (s Scenario) run(ctx context.Context, result *Result, stage Stage, injector *Injector, interruption Interruption, number int) (attempt, bool) {
	a := attempt{injector: injector}
	servers := make([]Server, 0, len(stage.Targets))
	monitors := make([]*Monitor, 0, len(stage.Targets))
	for _, target := range stage.Targets {
		monitor, err := NewMonitor(ctx, target.Name, target.Engine, target.Files, s.Options)
		if err != nil {
			result.fail(interruption, number, "observe %s before the run: %v", target.Name, err)
			return a, false
		}
		injector.Observe(monitor)
		monitors = append(monitors, monitor)
		servers = append(servers, Server{
			Name:   target.Name,
			Engine: injector.Engine(target.Name, target.Engine),
			Runner: injector.Runner(target.Name, target.Runner),
		})
	}
	if stage.LoseLock != nil {
		injector.OnLockLost(stage.LoseLock)
	}
	runCtx, cancel := injector.Context(ctx)
	a.err = stage.Run(runCtx, servers, number)
	cancel()
	result.Runs++

	observed := true
	for _, monitor := range monitors {
		if err := monitor.Check(ctx); err != nil {
			result.fail(interruption, number, "observe the server after the run: %v", err)
			observed = false
		}
		for _, violation := range monitor.Violations() {
			result.fail(interruption, number, "%s", violation)
		}
	}
	for _, violation := range injector.Violations() {
		result.fail(interruption, number, "%s", violation)
	}
	answers(result, interruption, number, injector.Calls())
	return a, observed
}

// answers adds a finding for every request to the engine that was
// answered with an error which is none of the error types of package
// engine. A real engine gives no such answer: it is how a model server
// states that it does not model a case, and a test that met one has not
// tested what the engine does.
func answers(result *Result, interruption Interruption, number int, calls []Call) {
	for _, call := range calls {
		if call.Done && call.Interface == EngineRequest && !engineAnswer(call.Err) {
			result.fail(interruption, number, "%s at boundary %d was answered with an error that is no answer of the engine: %v", call.Op, call.Number, call.Err)
		}
	}
}

// engineAnswer reports whether an error is an answer that the engine
// interface defines, or none.
func engineAnswer(err error) bool {
	var (
		notFound *engine.NotFoundError
		noImage  *engine.NoSuchImageError
		conflict *engine.ConflictError
		response *engine.ResponseError
		noAnswer *engine.NoAnswerError
	)
	return err == nil || errors.As(err, &notFound) || errors.As(err, &noImage) ||
		errors.As(err, &conflict) || errors.As(err, &response) || errors.As(err, &noAnswer)
}

// end is the final state of the servers of a stage: their snapshot, each
// line with the name of its server, and the number of kept log tails of
// every project and environment, by the server and the directory of the
// tails. With the history of the release records, failed holds the
// number of failed records in the same way.
type end struct {
	snapshot []string
	tails    map[string]int
	failed   map[string]int
}

// final returns what is left open on the servers of a stage after a run
// of the command that the options state, and their final state. history
// states how the release records are described (Scenario.History).
func final(ctx context.Context, stage Stage, options Options, history bool) (open []string, state end, err error) {
	state.tails, state.failed = map[string]int{}, map[string]int{}
	for _, target := range stage.Targets {
		left, err := SettledAfter(ctx, target.Engine, target.Files, options)
		if err != nil {
			return nil, end{}, fmt.Errorf("%s: %w", target.Name, err)
		}
		lines, failed, err := describe(ctx, target.Engine, target.Files, history)
		if err != nil {
			return nil, end{}, fmt.Errorf("%s: %w", target.Name, err)
		}
		for directory, count := range failed {
			state.failed[target.Name+": "+directory] = count
		}
		o, err := observe(ctx, target.Engine, target.Files)
		if err != nil {
			return nil, end{}, fmt.Errorf("%s: %w", target.Name, err)
		}
		for _, line := range left {
			open = append(open, target.Name+": "+line)
		}
		for _, line := range lines {
			state.snapshot = append(state.snapshot, target.Name+": "+line)
		}
		for directory, count := range o.tailCounts() {
			state.tails[target.Name+": "+directory] = count
		}
	}
	return open, state, nil
}

// reference makes step 1: the run without an interruption. It returns
// its calls and findings and the final state, and false when the scenario
// fails without any interruption.
func (s Scenario) reference(ctx context.Context, tb testing.TB) (Result, end, bool) {
	tb.Helper()
	var result Result
	none := Interruption{}
	stage := s.Setup(tb)
	defer closeStage(stage)
	a, observed := s.run(ctx, &result, stage, NewInjector(none), none, 1)
	result.Calls = a.injector.Calls()
	result.Boundaries = len(result.Calls)
	if a.err != nil {
		result.fail(none, 1, "the command fails without an interruption: %v", a.err)
	}
	if !observed {
		return result, end{}, false
	}
	open, state, err := final(ctx, stage, s.Options, s.History)
	if err != nil {
		result.fail(none, 1, "observe the final state: %v", err)
		return result, end{}, false
	}
	for _, line := range open {
		result.fail(none, 1, "the command leaves something open: %s", line)
	}
	return result, state, len(result.Failures) == 0
}

// interrupted makes steps 2 to 5 for one interruption. A request that is
// carried out late takes effect after the first boundary of the second
// run and, with LateEverywhere, after each further boundary in a case of
// its own.
func (s Scenario) interrupted(ctx context.Context, tb testing.TB, interruption Interruption, reference end) Result {
	tb.Helper()
	var result Result
	landing := 0
	if interruption.Kind == Late {
		landing = 1
	}
	for {
		boundaries := s.once(ctx, tb, &result, interruption, landing, reference)
		if interruption.Kind != Late || !s.LateEverywhere || landing >= boundaries {
			return result
		}
		landing++
	}
}

// once sets up the starting state and makes steps 2 to 5 once. For the
// kind Late the request takes effect after the boundary landing of the
// second run, or after that run when it has fewer boundaries. It returns
// the number of boundaries of the second run.
func (s Scenario) once(ctx context.Context, tb testing.TB, result *Result, interruption Interruption, landing int, reference end) int {
	tb.Helper()
	result.Cases++
	stage := s.Setup(tb)
	defer closeStage(stage)

	// Steps 2 to 4.
	first, observed := s.run(ctx, result, stage, NewInjector(interruption), interruption, 1)
	if !first.injector.Fired() {
		result.fail(interruption, 1, "the interruption was not applied: the run had %d boundaries and ended with the error: %v", first.injector.Boundaries(), first.err)
		return 0
	}
	if !observed {
		return 0
	}
	if interruption.Kind.survives() && s.Outcome != nil {
		if err := s.Outcome(interruption, first.err); err != nil {
			result.fail(interruption, 1, "the result of the run: %v", err)
		}
	}

	// Step 5.
	injector := NewInjector(Interruption{})
	delivered := false
	var late []Call
	if interruption.Kind == Late {
		injector.AfterBoundary(landing, func() {
			delivered = true
			late = first.injector.DeliverLate()
			// The run that is under way did not send these requests. Its
			// observers learn what they did to the server.
			injector.carriedOut(ctx, late)
		})
	}
	second, observed := s.run(ctx, result, stage, injector, interruption, 2)
	if interruption.Kind == Late {
		if !delivered {
			late = first.injector.DeliverLate()
		}
		answers(result, interruption, 2, late)
	}
	boundaries := second.injector.Boundaries()
	if second.err != nil {
		result.fail(interruption, 2, "the command fails when it is run again: %v", second.err)
	}
	if !observed {
		return boundaries
	}
	problems, err := s.converged(ctx, stage, reference)
	if err != nil {
		result.fail(interruption, 2, "observe the final state: %v", err)
		return boundaries
	}
	if len(problems) == 0 {
		return boundaries
	}
	if interruption.Kind != Late {
		for _, problem := range problems {
			result.fail(interruption, 2, "the command did not converge: %s", problem)
		}
		return boundaries
	}

	// What a late request left after the second run had observed the
	// server is a leftover, which the third run clears.
	result.ThirdRuns++
	third, observed := s.run(ctx, result, stage, NewInjector(Interruption{}), interruption, 3)
	if third.err != nil {
		result.fail(interruption, 3, "the command fails when it is run a third time: %v", third.err)
	}
	if !observed {
		return boundaries
	}
	problems, err = s.converged(ctx, stage, reference)
	if err != nil {
		result.fail(interruption, 3, "observe the final state: %v", err)
	}
	for _, problem := range problems {
		result.fail(interruption, 3, "the command did not converge after a late request: %s", problem)
	}
	return boundaries
}

// converged compares the state of a stage with the final state of the run
// without an interruption. It returns what is left open and what differs.
// The options of the scenario state what the command is, and its field
// History how the release records are compared.
func (s Scenario) converged(ctx context.Context, stage Stage, reference end) ([]string, error) {
	open, state, err := final(ctx, stage, s.Options, s.History)
	if err != nil {
		return nil, err
	}
	problems := slices.Clone(open)
	for _, line := range Diff(reference.snapshot, state.snapshot) {
		problems = append(problems, "the final state differs: "+line)
	}
	problems = append(problems, fewerTails(reference.tails, state.tails)...)
	return append(problems, fewerFailed(reference.failed, state.failed)...), nil
}

// fewerFailed returns one line for every directory of release records
// that holds fewer failed records than after the run without an
// interruption. A run after an interruption closes what the interrupted
// run left and so may leave more failed records; a failed record that the
// run without an interruption leaves is left by every other run as well.
func fewerFailed(reference, got map[string]int) []string {
	var problems []string
	for directory, want := range reference {
		if got[directory] < want {
			problems = append(problems, fmt.Sprintf("the final state differs: %s holds %d failed release records, want %d or more", directory, got[directory], want))
		}
	}
	slices.Sort(problems)
	return problems
}

// fewerTails returns one line for every directory of kept log tails that
// holds fewer tails than after the run without an interruption. A run
// after an interruption clears what the interruption left and keeps its
// log tail, so it may leave more tails; a tail that the run without an
// interruption keeps is kept by every other run as well.
func fewerTails(reference, got map[string]int) []string {
	var problems []string
	for directory, want := range reference {
		if got[directory] < want {
			problems = append(problems, fmt.Sprintf("the final state differs: %s holds %d kept log tails, want %d or more", directory, got[directory], want))
		}
	}
	slices.Sort(problems)
	return problems
}

// closeStage releases what a stage holds.
func closeStage(stage Stage) {
	if stage.Close != nil {
		stage.Close()
	}
}
