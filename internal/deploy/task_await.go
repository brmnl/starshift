package deploy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"

	// The package is named ending here, because the tests of this package
	// have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// TailStore stores the kept log tail of a task container. A run writes
// the tail of its own container without the lock (design, sections 3.2
// and 3.3), so the store makes no check of a lock: a script.Tails is the
// store of a run, and the tail is kept also while another operation holds
// the lock. A Directory is one as well, for a caller that holds the lock.
type TailStore interface {
	// WriteFile creates the file or replaces it as a whole. The path is
	// relative to the state directory.
	WriteFile(ctx context.Context, path string, content []byte) error
}

// TaskWait states how AwaitTask waits for a run.
type TaskWait struct {
	// Limit is the time limit of the run, counted from TaskRun.Started,
	// or from the begin of the wait for a run that this invocation did
	// not start. Zero means no limit (TSK-011).
	Limit time.Duration
	// Keep keeps the container after the exit status 0 (TSK-017).
	Keep bool
	// Written is called once when the command has ended by itself, before
	// its container is removed. It returns the error by which a part of the
	// output could not be written on the operator machine, or nil. A
	// container with a lost part of its output is kept, so that the output
	// can still be read on the server (TSK-017). Nil means that nothing is
	// lost there.
	Written func() error
	// Tails stores the log tail of a container that is stopped. Nil keeps
	// no tail, as for a run whose output is not to be stored (TSK-011).
	Tails TailStore
	// Output takes the output of the task while it runs: what its command
	// writes to its standard output and to its standard error, from the
	// beginning of the log and as the Engine writes it (TSK-010; F-985).
	// Without a stream nothing is followed.
	Output engine.Streams
}

// unlocked is the lock of what a run does to its own container: the
// stop, the removal and the kept log tail need none (TSK-009). They act
// only on the container whose label names the run, also while another
// operation holds the lock or a freeze is set.
type unlocked struct{}

// Check allows every request.
func (unlocked) Check(context.Context) error { return nil }

// own returns the run of the rules for the container of a task run,
// without the lock.
func (s *Server) own(task TaskRun) (*run, error) {
	switch {
	case s.Engine == nil || s.Clock == nil:
		return nil, &InputError{Field: "server", Problem: "the engine or the clock is missing"}
	case !validRun(task.Run):
		return nil, &InputError{Field: "run", Problem: "the run identifier has not its form"}
	}
	if err := task.validate(); err != nil {
		return nil, err
	}
	free := *s
	free.Lock = unlocked{}
	return &run{server: &free, target: task.Target, release: task.Release}, nil
}

// taskState returns the state of a run for the state of its container.
// A container that restarts or is paused has a command that has not
// ended.
func taskState(s engine.State) TaskState {
	switch s {
	case engine.StateCreated:
		return TaskCreated
	case engine.StateRunning, engine.StateRestarting, engine.StatePaused:
		return TaskRunning
	case engine.StateRemoving:
		return TaskNotFound
	default:
		return TaskExited
	}
}

// observeOwn inspects the container of a run and checks that its labels
// name the run, before anything is done to it (design, section 9.1, step
// 2). It notes the state in the run.
func (r *run) observeOwn(ctx context.Context, out *TaskRun) (engine.Container, error) {
	notFound := "the run is not found on the server: it has neither failed nor succeeded"
	if out.ID == "" {
		out.State, out.Outcome = TaskNotFound, audit.Unknown
		return engine.Container{}, r.outcomeUnknown(*out, "no container of the run is known", notFound)
	}
	inspected, err := r.inspect(ctx, out.ID)
	var missing *engine.NotFoundError
	switch {
	case err == nil:
	case errors.As(err, &missing):
		out.State, out.Outcome = TaskNotFound, audit.Unknown
		return engine.Container{}, r.outcomeUnknown(*out, fmt.Sprintf("the container %q does not exist any more", out.Name), notFound)
	default:
		out.Outcome = audit.Unknown
		return engine.Container{}, r.outcomeUnknown(*out, fmt.Sprintf("the container %q could not be observed: %v", out.Name, err),
			"nothing was done to the container; the task may run")
	}
	labels := tasksOf(out.Namespace)
	labels[LabelRun] = out.Run
	if !matches(inspected.Labels, labels) {
		return inspected, &InputError{Field: "run", Problem: "the labels of the container " + inspected.Name + " do not name the run " + out.Run + " of the project and environment"}
	}
	out.Name, out.Image, out.State = inspected.Name, inspected.Image, taskState(inspected.State)
	return inspected, nil
}

// AwaitTask waits for the end of the container of a run, without the lock
// (design, section 9.1, steps 2 and 3), and hands its output to the
// streams of the wait while the task runs. The run is one that StartTask
// started, or one that FindTask found: after a lost connection, and in a
// later invocation, a run is awaited by its run identifier and never
// started again (TSK-018).
//
//   - A container that has exited gives its exit status, also where it
//     had exited before the wait began. After the status 0 it is removed,
//     unless Keep is set or a part of its output was lost; otherwise it
//     is kept (TSK-012, TSK-017).
//   - At the time limit the container receives its stop signal, is killed
//     by its forced removal where it has not exited after its stop
//     timeout, and is removed; the last lines of its log are kept before
//     (TSK-011). The same is done when a signal has ended the context of
//     the invocation (TSK-013): the requests are then completed in spite
//     of the ended context.
//   - A container in the state created is neither started nor waited
//     for. A container that is not found has neither failed nor
//     succeeded.
//
// The returned run states the outcome. The error is nil for the outcomes
// audit.Exited and audit.Cancelled: the command ends with the exit status
// of the task, or with that of its signal. It is an *exit.StructuredError
// with the code task.timed_out for audit.TimedOut, and with the code
// task.outcome_unknown, of the class 5, for audit.Unknown: the connection
// was lost, the stop was not confirmed, or the container was not found or
// never started. Nothing reports a success or a failure that was not
// observed.
func (s *Server) AwaitTask(ctx context.Context, task TaskRun, wait TaskWait) (TaskRun, error) {
	r, err := s.own(task)
	if err != nil {
		return task, err
	}
	out := task
	out.Server = s.Name
	// The observation is completed also when a signal has ended the work:
	// the wait that follows it decides what the signal means for the run.
	inspected, err := r.observeOwn(context.WithoutCancel(ctx), &out)
	if err != nil {
		return out, err
	}
	if out.State == TaskCreated {
		out.Outcome = audit.Unknown
		return out, r.outcomeUnknown(out, fmt.Sprintf("the container %q was created and never started", out.Name),
			"the container is kept in the state created; nothing starts it, and a start request that was pending may still take effect")
	}
	begin := out.Started
	if begin.IsZero() {
		begin = s.Clock.Now()
	}
	waitCtx, cancel := ctx, context.CancelFunc(func() {})
	if wait.Limit > 0 {
		waitCtx, cancel = s.Clock.WithTimeout(ctx, wait.Limit-s.Clock.Now().Sub(begin))
	}
	// The log is followed first, and the wait is sent when the followed
	// log has ended: the Engine ends it when the container has stopped
	// (F-985), so the wait then returns the exit status at once (F-530).
	// The two requests are sent one after another, within the same limit.
	// A log that cannot be followed, because its driver cannot be read or
	// because a stream of the caller takes nothing, shows no output and
	// changes nothing of the wait.
	if wait.Output.Stdout != nil || wait.Output.Stderr != nil {
		out.Cut = s.Engine.ContainerFollow(waitCtx, out.ID, wait.Output)
		out.Followed = out.Cut == nil
	}
	code, err := s.Engine.ContainerWait(waitCtx, out.ID)
	cancel()

	var missing *engine.NotFoundError
	var unanswered *engine.NoAnswerError
	reason, ended := ending.Reason(ctx)
	switch {
	case err == nil:
		r.taskExited(ctx, &out, code, wait)
		return out, nil
	case errors.As(err, &missing):
		out.State, out.Outcome = TaskNotFound, audit.Unknown
		return out, r.outcomeUnknown(out, fmt.Sprintf("the container %q does not exist any more", out.Name),
			"the run is not found on the server: it has neither failed nor succeeded")
	case errors.As(err, &unanswered) && ended && reason.Signal != 0:
		return out, r.taskStop(ctx, &out, inspected, wait, audit.Cancelled, "")
	case errors.As(err, &unanswered) && ended:
		return out, r.taskStop(ctx, &out, inspected, wait, audit.TimedOut, reason.Error())
	case errors.As(err, &unanswered) && wait.Limit > 0 && ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded):
		return out, r.taskStop(ctx, &out, inspected, wait, audit.TimedOut, fmt.Sprintf("the time limit of %s passed", wait.Limit))
	default:
		// The connection was lost, or the wait ended for another reason.
		// The container keeps running (F-512).
		out.Outcome = audit.Unknown
		return out, r.outcomeUnknown(out, fmt.Sprintf("the wait for the container %q ended without its exit status: %v", out.Name, err),
			"the task keeps running on the server; nothing was done to its container")
	}
}

// tail returns the last lines of the log of a container.
func (r *run) tail(ctx context.Context, id string) ([]byte, error) {
	ctx, cancel := r.deadline(ctx)
	defer cancel()
	return r.server.Engine.ContainerLogs(ctx, id, logTail)
}

// errRuns is the answer of the Engine to the removal without force of a
// container that runs (F-656).
var errRuns = errors.New("the container runs")

// removeKept removes a container that does not run, without force and
// with its anonymous volumes. A container that does not exist counts as
// removed (F-656). It returns errRuns for a container that runs, an
// *UnknownError when the server cannot be reached, and a *failure for a
// removal that is not confirmed after three attempts.
func (r *run) removeKept(ctx context.Context, c subject) error {
	var last error
	for attempt := range removeAttempts {
		if attempt > 0 {
			if err := r.server.Clock.Sleep(ctx, removePause); err != nil {
				return r.unknown(stepRemove, err)
			}
		}
		if err := r.allowed(ctx, stepRemove); err != nil {
			return err
		}
		requestCtx, cancel := r.deadline(ctx)
		err := r.server.Engine.ContainerRemove(requestCtx, c.id, engine.RemoveOptions{Volumes: true})
		cancel()
		var missing *engine.NotFoundError
		var conflict *engine.ConflictError
		switch {
		case err == nil, errors.As(err, &missing):
			return nil
		case lostServer(err):
			return r.unknown(stepRemove, err)
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictRunning:
			return errRuns
		}
		last = err
	}
	return &failure{
		kind: failedRemoval,
		text: fmt.Sprintf("the container %q was not removed in %d attempts: %v", c.name, removeAttempts, last),
	}
}

// taskExited notes the exit status of a task that ended by itself, reads
// the last lines of its log, and removes the container after the exit
// status 0 (design, section 9.1, step 3). A container that could not be
// removed is kept: the outcome was read, and the retention removes it.
// The two requests do not end with the context of the invocation: a
// signal that arrives when the task has ended cuts nothing off.
func (r *run) taskExited(ctx context.Context, out *TaskRun, code int, wait TaskWait) {
	ctx = context.WithoutCancel(ctx)
	out.State, out.Outcome, out.ExitStatus = TaskExited, audit.Exited, &code
	out.Finished = r.server.Clock.Now()
	tail, err := r.tail(ctx, out.ID)
	switch {
	case err == nil:
		out.Output = tail
	case lostServer(err):
		// The exit status was read. No further request is sent to a
		// server that cannot be reached, and the container is kept.
		out.Cleanup = err
		return
	}
	lost := out.Cut != nil
	if wait.Written != nil && wait.Written() != nil {
		lost = true
	}
	if code != 0 || wait.Keep || lost {
		return
	}
	out.Cleanup = r.removeKept(ctx, subject{id: out.ID, name: out.Name})
	out.Removed = out.Cleanup == nil
}

// taskStop ends a task at its time limit or after a signal (design,
// section 9.1, step 2): steps 3 and 4 of rule R4, then the log tail is
// stored and the container removed with force, which kills a process that
// has not exited after its stop timeout (F-658). cause states why the
// time limit applies; it is empty for a cancellation.
//
// A task that had ended by itself before the signal arrived is reported
// with its exit status. When the stop cannot be confirmed, the outcome is
// not known, and nothing says that the task was stopped (TSK-013).
//
// A stop that has begun is completed: its requests do not end with the
// context of the invocation, so that a signal which arrives meanwhile
// does not leave the container half stopped. Each request has its own
// deadline.
func (r *run) taskStop(ctx context.Context, out *TaskRun, c engine.Container, wait TaskWait, outcome audit.Outcome, cause string) error {
	ctx = context.WithoutCancel(ctx)
	unknown := func(text string) error {
		out.Outcome = audit.Unknown
		return r.outcomeUnknown(*out, text, "the stop of the task was not confirmed; it may still run")
	}
	// The stop signal of a container is that of its configuration, or
	// SIGTERM when it names none (F-521).
	signal := c.StopSignal
	if signal == "" {
		signal = engine.SignalTerminate
	}
	err := r.kill(ctx, c.ID, signal)
	var missing *engine.NotFoundError
	var conflict *engine.ConflictError
	exited := false
	switch {
	case err == nil:
		timeout := c.StopTimeout
		if timeout <= 0 {
			timeout = requestTimeout
		}
		if exited, err = r.wait(ctx, c.ID, timeout); err != nil {
			return unknown(fmt.Sprintf("the stop signal was sent to the container %q, and its exit was not observed: %v", c.Name, err))
		}
	case errors.As(err, &missing):
		// The container is gone already, which counts as removed (F-656).
		out.State, out.Removed = TaskNotFound, true
		return r.stopped(out, outcome, cause)
	case errors.As(err, &conflict):
		// The container does not run (F-672): the task had ended by
		// itself. The wait returns at once (F-530).
		requestCtx, cancel := r.deadline(ctx)
		code, err := r.server.Engine.ContainerWait(requestCtx, c.ID)
		cancel()
		if err != nil {
			return unknown(fmt.Sprintf("the container %q had ended before its stop signal, and its exit status was not read: %v", c.Name, err))
		}
		r.taskExited(ctx, out, code, wait)
		return nil
	default:
		return unknown(fmt.Sprintf("the stop signal was not sent to the container %q: %v", c.Name, err))
	}

	// The log tail is kept before the removal. A log that cannot be read
	// does not delay the removal (F-674, F-675).
	tail, err := r.tail(ctx, c.ID)
	switch {
	case lostServer(err):
		return unknown(fmt.Sprintf("the stop signal was sent to the container %q, and the container was not removed: %v", c.Name, err))
	case err == nil:
		out.Output = tail
		out.KeptLog = r.keepTail(ctx, wait.Tails, c.ID, tail)
	}
	err = r.remove(ctx, subject{id: c.ID, name: c.Name})
	switch {
	case err == nil:
		out.State, out.Removed = TaskNotFound, true
	case exited:
		// The exit was observed, so the stop is confirmed. The container
		// is kept until the retention removes it.
		out.State, out.Cleanup = TaskExited, err
	default:
		return unknown(fmt.Sprintf("the removal of the container %q was not confirmed: %v", c.Name, err))
	}
	return r.stopped(out, outcome, cause)
}

// keepTail stores the last lines of the log of a task container that is
// about to be removed, and returns the file, or the empty string when
// nothing was kept: no store was given, the log is empty, or the file was
// not written. None of these delays the removal.
func (r *run) keepTail(ctx context.Context, store TailStore, id string, tail []byte) string {
	if store == nil || len(tail) == 0 {
		return ""
	}
	file, err := r.target.Namespace.LogFile(r.server.now(), r.target.Name, id)
	if err != nil {
		return ""
	}
	if err := store.WriteFile(ctx, file, tail); err != nil {
		return ""
	}
	return file
}

// stopped notes the outcome of a task that was stopped, and returns the
// error of that outcome: none for a cancellation, whose exit status is
// that of the signal, and the error of the time limit otherwise.
func (r *run) stopped(out *TaskRun, outcome audit.Outcome, cause string) error {
	out.Outcome, out.Finished = outcome, r.server.Clock.Now()
	if outcome != audit.TimedOut {
		return nil
	}
	observed := "the container received its stop signal and was removed"
	next := []exit.Action{{Action: "run the task again with a longer time limit, with the option --timeout, where it needs more time"}}
	if out.KeptLog != "" {
		observed += fmt.Sprintf("; the last lines of its log are kept in %q", out.KeptLog)
		next = append([]exit.Action{{Action: "read the kept log tail of the removed container", Command: "starshift logs " + r.target.Name + " --kept"}}, next...)
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TaskTimedOut,
		Message:  "the run " + out.Run + " of " + taskWords(out.Task, out.Target.Name) + " on " + r.server.Name + " timed out",
		Scope:    r.scope(),
		Cause:    cause,
		Observed: observed + "; the work of the task may be half done",
		Next:     next,
	}
}

// FindTask observes the run with the given run identifier on the server:
// it finds the container by its labels and reads its state (TSK-016,
// TSK-018). It changes nothing, needs no lock, and starts nothing.
//
// A run of which the server holds no container has the state
// TaskNotFound. A container that has exited gives its exit status and the
// outcome audit.Exited. The error is an *UnknownError when the server
// could not be observed: the state of the run is then not known.
func (s *Server) FindTask(ctx context.Context, namespace state.Namespace, id string) (TaskRun, error) {
	out := TaskRun{Target: Target{Namespace: namespace}, Run: id, Server: s.Name, State: TaskNotFound}
	switch {
	case s.Engine == nil || s.Clock == nil:
		return out, &InputError{Field: "server", Problem: "the engine or the clock is missing"}
	case !validRun(id):
		return out, &InputError{Field: "run", Problem: "the run identifier has not its form"}
	case !state.ValidName(namespace.Project()) || !state.ValidName(namespace.Environment()):
		return out, &InputError{Field: "namespace", Problem: "the project or the environment has no valid name"}
	}
	r := &run{server: s, target: out.Target}
	// The two reads are completed also when a signal has ended the work:
	// what follows them decides what the signal means for the run. Each
	// has its own deadline.
	ctx = context.WithoutCancel(ctx)
	labels := tasksOf(namespace)
	labels[LabelRun] = id
	listed, err := r.list(ctx, labels)
	if err != nil {
		return out, r.unknown(stepObserve, err)
	}
	switch len(listed) {
	case 0:
		return out, nil
	case 1:
	default:
		return out, &InputError{Field: "run", Problem: fmt.Sprintf("%d containers on %s carry the run identifier %s", len(listed), s.Name, id)}
	}
	inspected, err := r.inspect(ctx, listed[0].ID)
	var missing *engine.NotFoundError
	switch {
	case err == nil:
	case errors.As(err, &missing):
		return out, nil
	default:
		return out, r.unknown(stepObserve, err)
	}
	out.Target.Name = inspected.Labels[LabelService]
	out.Task = inspected.Labels[LabelTask]
	out.ID, out.Name, out.Image = inspected.ID, inspected.Name, inspected.Image
	out.Release = inspected.Labels[LabelRelease]
	out.State = taskState(inspected.State)
	out.StartedAt = inspected.StartedAt
	if out.State == TaskExited {
		code := inspected.ExitCode
		out.Outcome, out.ExitStatus = audit.Exited, &code
	}
	return out, nil
}

// CancelTask ends a run and removes its container, without the lock, as
// a signal does for a run that is waited for (TSK-013, TSK-016): a task
// that runs is stopped, its log tail is kept and its container removed,
// with the outcome audit.Cancelled. A task that has exited is reported
// with its exit status, and its container is kept. A container in the
// state created is removed with force and without a start; its outcome
// stays empty, because a start request that was pending may have taken
// effect before the removal.
//
// The error is an *exit.StructuredError with the code
// task.outcome_unknown when the container is not confirmed as removed.
func (s *Server) CancelTask(ctx context.Context, task TaskRun, tails TailStore) (TaskRun, error) {
	r, err := s.own(task)
	if err != nil {
		return task, err
	}
	out := task
	out.Server = s.Name
	// A cancellation that has begun is completed, whatever becomes of the
	// invocation. Each request has its own deadline.
	ctx = context.WithoutCancel(ctx)
	inspected, err := r.observeOwn(ctx, &out)
	if err != nil {
		return out, err
	}
	switch out.State {
	case TaskRunning:
		return out, r.taskStop(ctx, &out, inspected, TaskWait{Keep: true, Tails: tails}, audit.Cancelled, "")
	case TaskExited:
		code := inspected.ExitCode
		out.Outcome, out.ExitStatus = audit.Exited, &code
		return out, nil
	}
	if err := r.remove(ctx, subject{id: out.ID, name: out.Name}); err != nil {
		out.Outcome = audit.Unknown
		return out, r.outcomeUnknown(out, fmt.Sprintf("the removal of the container %q was not confirmed: %v", out.Name, err),
			"the container was in the state created; it was not started by this command")
	}
	out.State, out.Removed = TaskNotFound, true
	return out, nil
}

// RemoveTask removes the container of a run that does not run, without
// the lock and without a start: one that has exited, or one in the state
// created (TSK-016, TSK-017). Its anonymous volumes go with it, and no
// other volume. A task that runs is refused with the class 4, also one
// that a pending start request has started in the meantime: the removal
// is made without force, which the Engine refuses for such a container
// (F-656).
func (s *Server) RemoveTask(ctx context.Context, task TaskRun) (TaskRun, error) {
	r, err := s.own(task)
	if err != nil {
		return task, err
	}
	out := task
	out.Server = s.Name
	// A removal that has begun is completed. Each request has its own
	// deadline.
	ctx = context.WithoutCancel(ctx)
	if _, err := r.observeOwn(ctx, &out); err != nil {
		return out, err
	}
	running := "the container of the run was not removed"
	if out.State == TaskRunning {
		return out, r.alreadyRunning(out.Task, out.Run, running)
	}
	err = r.removeKept(ctx, subject{id: out.ID, name: out.Name})
	var notRemoved *failure
	switch {
	case err == nil:
		out.State, out.Removed = TaskNotFound, true
		return out, nil
	case errors.Is(err, errRuns):
		out.State = TaskRunning
		return out, r.alreadyRunning(out.Task, out.Run, running)
	case errors.As(err, &notRemoved):
		return out, r.failed(notRemoved, exit.Failed, fmt.Sprintf("the container %q of the run %s is kept", out.Name, out.Run), []exit.Action{
			{Action: "see what the server holds", Command: "starshift run --status " + out.Run},
			{Action: "run the command again"},
		})
	default:
		return out, err
	}
}
