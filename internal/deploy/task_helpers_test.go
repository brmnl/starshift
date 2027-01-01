package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/fault"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	ending "github.com/brmnl/starshift/internal/stop"
)

// The task of the tests, its definition hash, and the commands whose
// processes the image of its base service scripts.
const (
	taskName = "migrate"
	taskHash = "1:5555555555555555555555555555555555555555555555555555555555555555"
	// succeeds ends with the exit status 0 after five seconds, and fails
	// with the exit status 3.
	succeeds = "bin/succeed"
	fails    = "bin/fail"
	// hangs runs until its stop signal ends it, one second later, and
	// ignores runs until it is killed.
	hangs   = "bin/hang"
	ignores = "bin/ignore"
	// lasts ends with the exit status 0 after two hours.
	lasts = "bin/long"
	// taskLimit is the time limit of the runs of the tests.
	taskLimit = 10 * time.Minute
)

// newTaskWorld returns a server as newWorld does, on which the image of
// the old release scripts the commands of the tasks of the tests. A
// container of that image without such a command is one of a service.
func newTaskWorld(tb testing.TB) *world {
	tb.Helper()
	w := newBareWorld(tb)
	w.server.Files().MakeDirs(tb, w.namespace)
	w.server.AddImage(taskImage(), oldImage)
	return w
}

// taskImage returns the image of the base service of the tests with the
// processes of the commands of the tasks.
func taskImage() model.Image {
	return model.Image{
		Volumes: []string{"/cache"},
		Process: model.Process{
			Health:      engine.HealthHealthy,
			HealthAfter: healthyAfter,
			Signals:     map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter}},
			Output:      []string{"worker starts", "worker waits for jobs"},
		},
		Commands: map[string]model.Process{
			succeeds: {Exit: &model.Exit{After: 5 * time.Second}, Output: []string{"migrating", "migrated"}},
			fails:    {Exit: &model.Exit{After: 5 * time.Second, Code: 3}, Output: []string{"migrating", "the migration failed"}},
			hangs:    {Signals: map[string]model.Reaction{engine.SignalTerminate: {After: stopsAfter, Code: 143}}, Output: []string{"waiting"}},
			ignores:  {Signals: map[string]model.Reaction{engine.SignalTerminate: {Ignore: true}}, Output: []string{"waiting"}},
			lasts:    {Exit: &model.Exit{After: 2 * time.Hour}, Output: []string{"working"}},
		},
	}
}

// runOf returns the run identifier of the invocation with a number, as
// the operator machine would choose one at random.
func runOf(invocation int) string {
	return fmt.Sprintf("%012x", 0xa0000+invocation)
}

// taskOf returns the task of the tests for one run: the given command in
// a container of the image and the release that the server states for
// the base service.
func (w *world) taskOf(base TaskBase, command string, invocation int) Task {
	return Task{
		Target:  w.target(),
		Name:    taskName,
		Run:     runOf(invocation),
		Release: base.Release,
		Hash:    taskHash,
		Spec: engine.ContainerSpec{
			Image:         base.Image,
			Command:       []string{command},
			HealthCheck:   engine.HealthCheck{Disable: true},
			RestartPolicy: engine.RestartNo,
			StopTimeout:   stopTimeout,
		},
	}
}

// free returns the server as a run reaches it without a lock: for what
// it reads before it takes the lock, and for what it does to its own
// container afterwards.
func (w *world) free(eng engine.Engine, runner script.Runner, invocation int) *Server {
	return &Server{
		Name:      serverName,
		Engine:    eng,
		Reader:    script.Reader{Runner: runner, Root: w.server.Files().Root()},
		Clock:     w.clock,
		Operation: operationOf(invocation),
	}
}

// tailStore stores the kept log tail of a task container in the state
// directory of the model, as a run does: through the fixed script that
// writes a kept log tail without the check of a lock. The write is no
// step boundary of a scenario: it follows the request that read the log.
type tailStore struct {
	w *world
}

// WriteFile writes the file, unless the context of the run has ended.
func (t tailStore) WriteFile(ctx context.Context, path string, content []byte) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	return script.Tails{Runner: t.w.server.Runner(), Root: t.w.server.Files().Root()}.WriteFile(ctx, path, content)
}

// taskContainers returns the task containers of the project and
// environment on the server.
func (w *world) taskContainers() []engine.ContainerSummary {
	w.tb.Helper()
	listed, err := w.server.ContainerList(w.tb.Context(), tasksOf(w.namespace))
	if err != nil {
		w.tb.Fatalf("ContainerList: got %v, want no error", err)
	}
	var tasks []engine.ContainerSummary
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; task {
			tasks = append(tasks, c)
		}
	}
	return tasks
}

// invocation is how one invocation of the command "run" goes in a test.
type invocation struct {
	// command is the command of the task, and limit its time limit.
	command string
	limit   time.Duration
	// through returns the engine through which the invocation reaches the
	// server while it waits, for an invocation that a signal ends or that
	// loses its connection. cancel ends the context of the invocation.
	// Nil means the engine as it is.
	through func(w *world, eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine
	// restores states that the invocation restores its connection after
	// it lost it, and reads what became of its run.
	restores bool
	// allowConcurrent starts the task although an earlier run runs.
	allowConcurrent bool
	// follows makes the invocation take the output of the task while it
	// runs, as the command does.
	follows bool
}

// ended is how an invocation of the command "run" ended: the run as the
// procedures returned it, and their error.
type ended struct {
	run TaskRun
	err error
	// output is what an invocation that follows the output of its task
	// received of it.
	output string
}

// invoke makes the steps of one invocation of the command "run" for the
// task of the tests, in the order of the command: it reads the image of
// the base service, takes the lock, starts the container, releases the
// lock, and waits for the end. hold receives the lock of the invocation
// while it is held, so that a test can end it.
func (w *world) invoke(ctx context.Context, eng engine.Engine, runner script.Runner, number int, how invocation, hold func(*model.Hold)) ended {
	free := w.free(eng, runner, number)
	base, err := free.TaskBase(ctx, TaskBaseRequest{Target: w.target()})
	if err != nil {
		return ended{err: err}
	}
	task := w.taskOf(base, how.command, number)
	task.AllowConcurrent = how.allowConcurrent

	mine := w.server.Files().Hold(w.tb, w.namespace.Lock(), operationOf(number))
	if hold != nil {
		hold(mine)
	}
	started, err := w.reach(eng, runner, mine, number).StartTask(ctx, task)
	lost := !mine.Held()
	if releaseErr := mine.Release(); err == nil {
		err = releaseErr
	}
	switch {
	case err != nil:
		return ended{run: started, err: err}
	case lost:
		// A run that finds its lock lost makes no further change and
		// reports the outcome as not known (STA-012).
		return ended{run: started, err: errLockGone}
	}

	waitCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(context.Canceled)
	waiting := free
	if how.through != nil {
		waiting = w.free(how.through(w, eng, cancel), runner, number)
	}
	wait := TaskWait{Limit: how.limit, Tails: tailStore{w: w}}
	var output strings.Builder
	if how.follows {
		wait.Output = engine.Streams{Stdout: &output, Stderr: &output}
	}
	run, err := waiting.AwaitTask(waitCtx, started, wait)
	if how.follows {
		return ended{run: run, err: err, output: output.String()}
	}
	if how.restores && isUnknown(err) {
		// The connection is restored (HST-041): the run is observed by
		// its run identifier and awaited. Its time limit counts on from
		// its start.
		found, err := free.FindTask(ctx, w.namespace, started.Run)
		if err != nil {
			return ended{run: run, err: err}
		}
		found.Started = started.Started
		run, err = free.AwaitTask(ctx, found, wait)
		return ended{run: run, err: err}
	}
	return ended{run: run, err: err}
}

// isUnknown reports whether an error is that of a run whose outcome is
// not known.
func isUnknown(err error) bool {
	var reported *exit.StructuredError
	return errors.As(err, &reported) && reported.Code == exit.TaskOutcomeUnknown && reported.Class == exit.Partial
}

// settle does what a later invocation does for an earlier run before the
// task is started anew (TSK-018): it observes the run by its run
// identifier and never starts it. A container in the state created is
// removed without a start, a task that runs is awaited, and the
// container of a task that has exited is removed once its exit status
// was read.
func (w *world) settle(ctx context.Context, free *Server, id string) error {
	found, err := free.FindTask(ctx, w.namespace, id)
	if err != nil {
		return err
	}
	// A container that is gone when it is looked at again is not found:
	// a removal that the earlier run had sent may be carried out late.
	gone := func(run TaskRun, err error) bool {
		return isUnknown(err) && run.State == TaskNotFound
	}
	switch found.State {
	case TaskNotFound:
		return nil
	case TaskCreated:
		run, err := free.CancelTask(ctx, found, tailStore{w: w})
		if gone(run, err) {
			return nil
		}
		return err
	}
	run, err := free.AwaitTask(ctx, found, TaskWait{Limit: taskLimit, Tails: tailStore{w: w}})
	var reported *exit.StructuredError
	switch {
	case gone(run, err):
		return nil
	case err != nil && (!errors.As(err, &reported) || reported.Code != exit.TaskTimedOut):
		return err
	case run.Removed:
		return nil
	}
	run, err = free.RemoveTask(ctx, run)
	if gone(run, err) {
		return nil
	}
	return err
}

// signalled is an engine through which an invocation waits for its task
// when an interrupt signal arrives after some seconds of the first wait:
// the context of the invocation ends with the signal as its reason, and
// the wait ends without an answer.
type signalled struct {
	engine.Engine
	clock  *model.Clock
	cancel context.CancelCauseFunc
	fired  bool
}

// signalAfter is the time of the wait after which the signal arrives.
const signalAfter = 5 * time.Second

// ContainerWait waits until the signal arrives.
func (s *signalled) ContainerWait(ctx context.Context, id string) (int, error) {
	if s.fired {
		return s.Engine.ContainerWait(ctx, id)
	}
	s.fired = true
	waitCtx, release := s.clock.WithTimeout(ctx, signalAfter)
	code, err := s.Engine.ContainerWait(waitCtx, id)
	release()
	if err == nil {
		return code, nil
	}
	reason := &ending.EndError{Signal: ending.Interrupt}
	s.cancel(reason)
	var unanswered *engine.NoAnswerError
	if errors.As(err, &unanswered) && errors.Is(err, context.DeadlineExceeded) {
		return 0, &engine.NoAnswerError{Request: "ContainerWait", Err: reason}
	}
	return 0, err
}

// ContainerFollow follows the log until the signal arrives.
func (s *signalled) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	if s.fired {
		return s.Engine.ContainerFollow(ctx, id, streams)
	}
	s.fired = true
	followCtx, release := s.clock.WithTimeout(ctx, signalAfter)
	err := s.Engine.ContainerFollow(followCtx, id, streams)
	release()
	if err == nil {
		return nil
	}
	reason := &ending.EndError{Signal: ending.Interrupt}
	s.cancel(reason)
	var unanswered *engine.NoAnswerError
	if errors.As(err, &unanswered) && errors.Is(err, context.DeadlineExceeded) {
		return &engine.NoAnswerError{Request: "ContainerFollow", Err: reason}
	}
	return err
}

// signalWhileWaiting returns the engine of an invocation that an interrupt signal
// ends while it waits.
func signalWhileWaiting(w *world, eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine {
	return &signalled{Engine: eng, clock: w.clock, cancel: cancel}
}

// errConnection is the cause of a request that ended because the
// connection of the test was lost.
var errConnection = errors.New("the connection of the test is lost")

// dropped is an engine whose connection is lost one second into the
// first wait for a container. The wait ends without an answer, and the
// container is not affected (F-512).
type dropped struct {
	engine.Engine
	clock *model.Clock
	fired bool
}

// ContainerWait loses the connection during the first wait.
func (d *dropped) ContainerWait(ctx context.Context, id string) (int, error) {
	if d.fired {
		return d.Engine.ContainerWait(ctx, id)
	}
	d.fired = true
	waitCtx, release := d.clock.WithTimeout(ctx, time.Second)
	code, err := d.Engine.ContainerWait(waitCtx, id)
	release()
	var unanswered *engine.NoAnswerError
	if errors.As(err, &unanswered) && errors.Is(err, context.DeadlineExceeded) {
		return 0, &engine.NoAnswerError{Request: "ContainerWait", Err: errConnection}
	}
	return code, err
}

// cut is an engine whose connection is lost one second into the followed
// log of a container: the followed log ends without an answer, and so
// does the wait that is sent after it. The container is not affected
// (F-986, F-512).
type cut struct {
	engine.Engine
	clock *model.Clock
	lost  bool
}

// ContainerFollow loses the connection while the log is followed.
func (c *cut) ContainerFollow(ctx context.Context, id string, streams engine.Streams) error {
	followCtx, release := c.clock.WithTimeout(ctx, time.Second)
	err := c.Engine.ContainerFollow(followCtx, id, streams)
	release()
	var unanswered *engine.NoAnswerError
	if errors.As(err, &unanswered) && errors.Is(err, context.DeadlineExceeded) {
		c.lost = true
		return &engine.NoAnswerError{Request: "ContainerFollow", Err: errConnection}
	}
	return err
}

// ContainerWait is not answered once the connection is lost.
func (c *cut) ContainerWait(ctx context.Context, id string) (int, error) {
	if c.lost {
		return 0, &engine.NoAnswerError{Request: "ContainerWait", Err: errConnection}
	}
	return c.Engine.ContainerWait(ctx, id)
}

// drop returns the engine of an invocation that loses its connection
// while it waits.
func drop(w *world, eng engine.Engine, _ context.CancelCauseFunc) engine.Engine {
	return &dropped{Engine: eng, clock: w.clock}
}

// refusedStart is an engine that answers the first start of every
// container with an error and leaves the container in the state created,
// as the Engine does for a container that cannot be started (F-558). No
// fact states the answer for a command that the image does not hold, so
// the model does not give one.
type refusedStart struct {
	engine.Engine
	mu      sync.Mutex
	refused map[string]bool
}

// errStartRefused is the message of the answer of refusedStart.
const errStartRefused = "the start is refused in this test"

// ContainerStart answers the first start of a container with an error.
func (r *refusedStart) ContainerStart(ctx context.Context, id string) error {
	r.mu.Lock()
	first := !r.refused[id]
	r.refused[id] = true
	r.mu.Unlock()
	if first {
		return &engine.ResponseError{Message: errStartRefused}
	}
	return r.Engine.ContainerStart(ctx, id)
}

// taskError is the error of a scenario of a task whose invocation did
// not end as its scenario states.
type taskError struct {
	got  ended
	want string
}

// Error states how the invocation ended.
func (e *taskError) Error() string {
	return fmt.Sprintf("the invocation ended with the outcome %q, the exit status %s, the container removed: %t, the cleanup error %v and the error %v; want %s",
		e.got.run.Outcome, status(e.got.run.ExitStatus), e.got.run.Removed, e.got.run.Cleanup, e.got.err, e.want)
}

// status writes an exit status that may be missing.
func status(code *int) string {
	if code == nil {
		return "none"
	}
	return fmt.Sprint(*code)
}

// The ends of an invocation, as a scenario states them. Each returns nil
// for an invocation that ended that way.
func exitedWith(code int, removed bool) func(ended) error {
	return func(got ended) error {
		run := got.run
		if got.err == nil && run.Outcome == audit.Exited && run.ExitStatus != nil && *run.ExitStatus == code && run.Removed == removed && run.Cleanup == nil {
			return nil
		}
		return &taskError{got: got, want: fmt.Sprintf("the outcome exited with the status %d, the container removed: %t, and no error", code, removed)}
	}
}

// with returns the end of an invocation that follows the output of its
// task: it ended as wanted states, and it received the output.
func with(output string, wanted func(ended) error) func(ended) error {
	return func(got ended) error {
		if err := wanted(got); err != nil {
			return err
		}
		if got.output != output {
			return &taskError{got: got, want: fmt.Sprintf("the output %q of the task, and got %q", output, got.output)}
		}
		return nil
	}
}

func timedOut(got ended) error {
	var reported *exit.StructuredError
	run := got.run
	if errors.As(got.err, &reported) && reported.Code == exit.TaskTimedOut && reported.Class == exit.Failed &&
		run.Outcome == audit.TimedOut && run.ExitStatus == nil && run.Removed && run.KeptLog != "" {
		return nil
	}
	return &taskError{got: got, want: "the outcome timed_out with the error task.timed_out, the container removed and its log tail kept"}
}

func cancelled(got ended) error {
	run := got.run
	if got.err == nil && run.Outcome == audit.Cancelled && run.ExitStatus == nil && run.Removed && run.KeptLog != "" {
		return nil
	}
	return &taskError{got: got, want: "the outcome cancelled without an error, the container removed and its log tail kept"}
}

func failedToStart(got ended) error {
	var reported *exit.StructuredError
	run := got.run
	if errors.As(got.err, &reported) && reported.Code == exit.TaskFailedToStart && reported.Class == exit.Failed &&
		run.Outcome == audit.FailedToStart && run.ExitStatus == nil && run.Removed {
		return nil
	}
	return &taskError{got: got, want: "the outcome failed_to_start with the error task.failed_to_start and the container removed"}
}

// taskScenario returns the scenario of the command "run" for the task of
// the tests from a starting state. The first invocation is the one that
// is interrupted. Each later invocation first settles every earlier run
// by its run identifier, as an operator does before a task is started
// anew, and then runs the task as a new run (TSK-018): so the final state
// of every case is that of one run.
//
// build returns the world, setup builds the starting state in it, how is
// the invocation, and want states how it ends without an interruption.
// earlier replaces the settling of an earlier run where it is not nil:
// the wrong variants of the proof use it.
func taskScenario(build func(tb testing.TB) *world, setup func(w *world), how invocation, want func(ended) error,
	earlier func(ctx context.Context, w *world, free *Server, id string) error,
) fault.Scenario {
	return fault.Scenario{
		Options: fault.Options{Task: true},
		Setup: func(tb testing.TB) fault.Stage {
			tb.Helper()
			w := build(tb)
			setup(w)
			var mu sync.Mutex
			var held *model.Hold
			return fault.Stage{
				Targets: []fault.Target{w.taskTarget(how)},
				Run: func(ctx context.Context, servers []fault.Server, attempt int) error {
					eng, runner := servers[0].Engine, servers[0].Runner
					for number := 1; number < attempt; number++ {
						settle := w.settle
						if earlier != nil {
							settle = func(ctx context.Context, free *Server, id string) error { return earlier(ctx, w, free, id) }
						}
						if err := settle(ctx, w.free(eng, runner, attempt), runOf(number)); err != nil {
							return fmt.Errorf("the earlier run %s: %w", runOf(number), err)
						}
					}
					got := w.invoke(ctx, eng, runner, attempt, how, func(hold *model.Hold) {
						mu.Lock()
						held = hold
						mu.Unlock()
					})
					return want(got)
				},
				LoseLock: func(string) {
					mu.Lock()
					defer mu.Unlock()
					if held == nil {
						return
					}
					if err := held.Release(); err != nil {
						tb.Errorf("end the lock: got %v, want no error", err)
					}
				},
			}
		},
	}
}

// unstartable is the command of a task whose container cannot be
// started.
const unstartable = "bin/missing"

// taskTarget returns the server of a scenario. For an invocation whose
// container cannot be started, the engine of the server answers the
// start with an error.
func (w *world) taskTarget(how invocation) fault.Target {
	target := fault.Target{Name: serverName, Engine: w.server, Runner: w.server.Runner(), Files: w.server.Files()}
	if how.command == unstartable {
		target.Engine = &refusedStart{Engine: w.server, refused: map[string]bool{}}
	}
	return target
}

// survivedTask checks the result of an invocation whose process survived
// its interruption. The invocation reports nothing that it did not
// observe: it ended as its scenario states, it stopped before a container
// of its run existed, it reports the outcome as not known, or it read the
// outcome and could not complete the removal of the container
// afterwards.
//
// A signal loses no connection: the invocation ends as its scenario
// states, or it cancels its task. Before the start that is a run that was
// not started, with the error of the signal and no container left; after
// it, the container was stopped and removed.
func survivedTask(interruption fault.Interruption, err error) error {
	var stopped *UnknownError
	var other *taskError
	if interruption.Kind == fault.Signal {
		if err == nil {
			return nil
		}
		if !errors.As(err, &other) {
			return fmt.Errorf("got the error %q after a signal, want the end of the scenario or a task that was cancelled", fmt.Sprint(err))
		}
		run := other.got.run
		var reported *exit.StructuredError
		notStarted := errors.As(other.got.err, &reported) && reported.Code == exit.InterruptedSignal && reported.Class == exit.Interrupted
		switch {
		case notStarted && run.ID == "" && run.ExitStatus == nil && (run.Outcome == audit.Cancelled || run.Outcome == ""):
			// The signal arrived before a container was created.
			return nil
		case run.Outcome == audit.Cancelled && run.ExitStatus == nil && run.Removed && (other.got.err == nil || notStarted):
			return nil
		}
		return err
	}
	switch {
	case err == nil, errors.As(err, &stopped):
		return nil
	case interruption.Kind == fault.LockLost && errors.Is(err, errLockGone):
		return nil
	case !errors.As(err, &other):
		return fmt.Errorf("got the error %q, want the end of the scenario, an *UnknownError or an outcome that is not known", fmt.Sprint(err))
	}
	run := other.got.run
	var reported *exit.StructuredError
	structured := errors.As(other.got.err, &reported)
	switch {
	case errors.Is(other.got.err, errLockGone) && interruption.Kind == fault.LockLost:
		return nil
	case errors.As(other.got.err, &stopped):
		return nil
	case isUnknown(other.got.err) && run.Outcome == audit.Unknown && run.ExitStatus == nil:
		return nil
	case run.Cleanup != nil && !run.Removed && (run.Outcome == audit.Exited || run.Outcome == audit.TimedOut || run.Outcome == audit.Cancelled):
		// The outcome was read, and the removal that follows it was not
		// completed.
		return nil
	case structured && reported.Code == exit.TaskFailedToStart && run.Outcome == audit.FailedToStart && !run.Removed:
		// The start was answered with an error, and the removal of the
		// container was not completed.
		return nil
	}
	return err
}
