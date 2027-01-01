package deploy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
	ending "github.com/brmnl/starshift/internal/stop"
)

// liveWorld returns a server for the tests of a task on which the old
// release is live.
func liveWorld(t *testing.T) *world {
	t.Helper()
	scripttest.Require(t)
	w := newTaskWorld(t)
	live(w)
	return w
}

// run makes one invocation of the command "run" on the server itself.
func (w *world) run(number int, how invocation) ended {
	return w.invoke(w.tb.Context(), w.server, w.server.Runner(), number, how, nil)
}

// start makes the first part of the first invocation and stops there, as
// an invocation does that is killed after the start: the container of
// the run is started, and nothing waits for it.
func (w *world) start(command string) TaskRun {
	w.tb.Helper()
	const number = 1
	ctx := w.tb.Context()
	base, err := w.free(w.server, w.server.Runner(), number).TaskBase(ctx, TaskBaseRequest{Target: w.target()})
	if err != nil {
		w.tb.Fatalf("TaskBase: got %v, want no error", err)
	}
	started, err := w.direct(number).StartTask(ctx, w.taskOf(base, command, number))
	if err != nil {
		w.tb.Fatalf("StartTask: got %v, want no error", err)
	}
	if err := w.hold.Release(); err != nil {
		w.tb.Fatalf("release the lock: got %v, want no error", err)
	}
	return started
}

// unlockedServer returns the server as a later invocation reaches it
// without a lock.
func (w *world) unlockedServer(number int) *Server {
	return w.free(w.server, w.server.Runner(), number)
}

// counted is an engine that counts the creations and the starts of
// containers.
type counted struct {
	engine.Engine
	mu      sync.Mutex
	creates int
	starts  int
}

func (c *counted) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	c.mu.Lock()
	c.creates++
	c.mu.Unlock()
	return c.Engine.ContainerCreate(ctx, spec)
}

func (c *counted) ContainerStart(ctx context.Context, id string) error {
	c.mu.Lock()
	c.starts++
	c.mu.Unlock()
	return c.Engine.ContainerStart(ctx, id)
}

// reportedTask returns the structured error of a procedure of a task
// with the given code and class, or fails the test.
func reportedTask(t *testing.T, err error, code exit.Code, class exit.Class) *exit.StructuredError {
	t.Helper()
	reported := structured(t, err)
	if reported.Code != code || reported.Class != class {
		t.Fatalf("error: got the code %q with the class %d, want %q with the class %d: %v", reported.Code, reported.Class, code, class, err)
	}
	if reported.Scope.Server != serverName || reported.Scope.Service != serviceName {
		t.Errorf("scope of the error: got %+v, want the server and the base service", reported.Scope)
	}
	return reported
}

// wantTaskError fails the test unless err is the structured error of a
// procedure of a task with the given code and class.
func wantTaskError(t *testing.T, err error, code exit.Code, class exit.Class) {
	t.Helper()
	if reported := reportedTask(t, err, code, class); reported == nil {
		t.Errorf("error: got none, want the code %q", code)
	}
}

// commands returns the command lines of the next actions of an error.
func commands(reported *exit.StructuredError) string {
	var lines []string
	for _, action := range reported.Next {
		lines = append(lines, action.Action+" "+action.Command)
	}
	return strings.Join(lines, "\n")
}

// Every run is one container with the name, the run identifier and the
// labels of a task container. It is created with the restart policy "no"
// and started once.
//
// Spec: TSK-004, TSK-002, SEC-022
func TestStartTask_Container(t *testing.T) {
	w := liveWorld(t)
	started := w.start(hangs)
	if !regexp.MustCompile(`^shop-production-worker-task-[0-9a-f]{12}$`).MatchString(started.Name) || !strings.HasSuffix(started.Name, "-"+started.Run) {
		t.Errorf("name of the container: got %q, want shop-production-worker-task- and the run identifier %q", started.Name, started.Run)
	}
	if started.Outcome != audit.Started || started.State != TaskRunning || started.Task != taskName || started.Server != serverName || started.Started.IsZero() {
		t.Errorf("run after its start: got %+v, want the outcome started for the task on the server", started)
	}
	c := w.inspect(started.ID)
	wantLabels := map[string]string{
		LabelProject: project, LabelEnvironment: environment, LabelService: serviceName,
		LabelRelease: oldRelease, LabelHash: taskHash, LabelOperation: operationOf(1),
		LabelTask: taskName, LabelRun: started.Run,
	}
	if fmt.Sprint(c.Labels) != fmt.Sprint(wantLabels) {
		t.Errorf("labels: got %v, want %v", c.Labels, wantLabels)
	}
	if c.Image != oldImage || c.RestartPolicy != engine.RestartNo || c.State != engine.StateRunning || !slices.Equal(c.Command, []string{hangs}) {
		t.Errorf("container: got the image %q, the restart policy %q, the state %q and the command %q, want the image of the base service, no, running and the command of the task",
			c.Image, c.RestartPolicy, c.State, c.Command)
	}
	// The container does not depend on the invocation: nothing waits for
	// it, and it keeps running.
	w.clock.Advance(time.Hour)
	if state := w.inspect(started.ID).State; state != engine.StateRunning {
		t.Errorf("state an hour later: got %q, want running", state)
	}

	// A run identifier is 12 lower-case hexadecimal characters, new for
	// every run.
	first, err := NewRunID()
	if err != nil {
		t.Fatalf("NewRunID: got %v, want no error", err)
	}
	second, err := NewRunID()
	if err != nil || !validRun(first) || !validRun(second) || first == second {
		t.Errorf("NewRunID: got %q and %q with the error %v, want two different run identifiers", first, second, err)
	}
}

// The exit status of the command is the result of the run, unchanged.
// After the status 0 the container is removed; after another status it is
// kept, and its exit status and its log stay readable.
//
// Spec: TSK-012, TSK-017, TSK-004, TSK-010
func TestTask_ExitStatus(t *testing.T) {
	tests := []struct {
		name    string
		command string
		status  int
		removed bool
		output  string
	}{
		{name: "status_0", command: succeeds, status: 0, removed: true, output: "migrated"},
		{name: "status_3", command: fails, status: 3, removed: false, output: "the migration failed"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := liveWorld(t)
			got := w.run(1, invocation{command: test.command, limit: taskLimit})
			if err := exitedWith(test.status, test.removed)(got); err != nil {
				t.Fatalf("invocation: got %v", err)
			}
			run := got.run
			if !strings.Contains(string(run.Output), test.output) || run.KeptLog != "" || run.Finished.Before(run.Started) {
				t.Errorf("run: got the output %q and the kept log %q, want the last lines of the log and no kept log tail", run.Output, run.KeptLog)
			}
			containers := w.taskContainers()
			if test.removed {
				if len(containers) != 0 {
					t.Errorf("task containers after the status 0: got %d, want none", len(containers))
				}
				return
			}
			// The kept container is evidence: an hour later its exit status
			// is readable by the run identifier.
			w.clock.Advance(time.Hour)
			found, err := w.unlockedServer(2).FindTask(t.Context(), w.namespace, run.Run)
			if err != nil {
				t.Fatalf("FindTask: got %v, want no error", err)
			}
			if found.State != TaskExited || found.Outcome != audit.Exited || found.ExitStatus == nil || *found.ExitStatus != test.status ||
				found.Task != taskName || found.Target.Name != serviceName || found.Release != oldRelease || found.Image != oldImage {
				t.Errorf("run an hour later: got %+v, want the state exited with the status %d", found, test.status)
			}
			if len(containers) != 1 || w.inspect(containers[0].ID).RestartPolicy != engine.RestartNo {
				t.Errorf("task containers after the status %d: got %d, want the one of the run, which Docker does not start again", test.status, len(containers))
			}
		})
	}
}

// An invocation that takes the output of its task receives it while the
// task runs, from the beginning of its log and without the timestamps of
// the Engine, whatever the end of the task is. A log that cannot be
// followed shows nothing and changes nothing of the wait, and a lost
// connection leaves the outcome unknown: nothing reports an end that was
// not observed.
//
// Spec: TSK-010, TSK-011, TSK-012, TSK-013, TSK-018
func TestTask_FollowedOutput(t *testing.T) {
	tests := []struct {
		name string
		how  invocation
		want func(ended) error
		// followed states that the followed log ran to its end.
		followed bool
	}{
		{name: "status_0", how: invocation{command: succeeds, limit: taskLimit}, want: with("migrating\nmigrated\n", exitedWith(0, true)), followed: true},
		{name: "status_3", how: invocation{command: fails, limit: taskLimit}, want: with("migrating\nthe migration failed\n", exitedWith(3, false)), followed: true},
		{name: "time_limit", how: invocation{command: hangs, limit: 5 * time.Second}, want: with("waiting\n", timedOut)},
		{name: "no_limit", how: invocation{command: lasts}, want: with("working\n", exitedWith(0, true)), followed: true},
		{name: "signal", how: invocation{command: hangs, limit: taskLimit, through: signalWhileWaiting}, want: with("waiting\n", cancelled)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := liveWorld(t)
			test.how.follows = true
			got := w.run(1, test.how)
			if err := test.want(got); err != nil {
				t.Fatalf("invocation: got %v", err)
			}
			if got.run.Followed != test.followed {
				t.Errorf("followed log: got it at its end: %t, want %t", got.run.Followed, test.followed)
			}
		})
	}
	t.Run("log_that_cannot_be_read", func(t *testing.T) {
		scripttest.Require(t)
		w := newTaskWorld(t)
		w.server = model.New(t, w.clock, model.Options{UnreadableLogs: true})
		w.server.Files().MakeDirs(t, w.namespace)
		w.server.AddImage(taskImage(), oldImage)
		live(w)
		got := w.run(1, invocation{command: fails, limit: taskLimit, follows: true})
		if err := with("", exitedWith(3, false))(got); err != nil {
			t.Fatalf("invocation: got %v", err)
		}
		if got.run.Followed || len(got.run.Output) != 0 {
			t.Errorf("run: got the followed log at its end: %t, and the output %q, want neither", got.run.Followed, got.run.Output)
		}
	})
	t.Run("connection_lost", func(t *testing.T) {
		w := liveWorld(t)
		got := w.run(1, invocation{command: succeeds, limit: taskLimit, follows: true, through: func(w *world, eng engine.Engine, _ context.CancelCauseFunc) engine.Engine {
			return &cut{Engine: eng, clock: w.clock}
		}})
		reported := reportedTask(t, got.err, exit.TaskOutcomeUnknown, exit.Partial)
		if got.run.Outcome != audit.Unknown || got.run.ExitStatus != nil || got.run.Removed || got.run.Followed {
			t.Errorf("run: got %+v, want the outcome unknown without an exit status and with its container kept", got.run)
		}
		if got.output != "migrating\nmigrated\n" || !strings.Contains(commands(reported), "starshift run --status "+got.run.Run) {
			t.Errorf("invocation: got the output %q and the next actions %q, want what was written before the loss and the command that reads the state of the run", got.output, commands(reported))
		}
		if left := w.taskContainers(); len(left) != 1 {
			t.Errorf("task containers after the loss: got %d, want the one of the run, which keeps running", len(left))
		}
	})
}

// A task is stopped when its time limit expires: its container receives
// its stop signal, is killed where it has not exited after its stop
// timeout, and is removed, and the last lines of its log are kept. A task
// without a limit is not stopped. Nothing of this needs the lock.
//
// Spec: TSK-011, TSK-009, TSK-010, OPR-028
func TestTask_TimeLimit(t *testing.T) {
	t.Run("stopped_at_the_limit", func(t *testing.T) {
		for _, command := range []string{hangs, ignores} {
			t.Run(strings.TrimPrefix(command, "bin/"), func(t *testing.T) {
				w := liveWorld(t)
				begin := w.clock.Now()
				got := w.run(1, invocation{command: command, limit: 5 * time.Second})
				if err := timedOut(got); err != nil {
					t.Fatalf("invocation: got %v", err)
				}
				reported := reportedTask(t, got.err, exit.TaskTimedOut, exit.Failed)
				if !strings.Contains(reported.Observed, got.run.KeptLog) || !strings.Contains(reported.Cause, "5s") {
					t.Errorf("error: got the cause %q and the observed state %q, want the limit and the file of the kept log tail", reported.Cause, reported.Observed)
				}
				if passed := w.clock.Now().Sub(begin); passed < 5*time.Second {
					t.Errorf("time until the stop: got %s, want the limit of 5s or more", passed)
				}
				if left := w.taskContainers(); len(left) != 0 {
					t.Errorf("task containers after the limit: got %d, want none", len(left))
				}
				content, err := w.server.Files().ReadFile(t.Context(), got.run.KeptLog)
				if err != nil || !strings.Contains(string(content), "waiting") || !slices.Contains(w.tails(), strings.TrimPrefix(got.run.KeptLog, w.namespace.LogsDir()+"/")) {
					t.Errorf("kept log tail %q: got %q with the error %v, want the last lines of the log", got.run.KeptLog, content, err)
				}
			})
		}
	})
	t.Run("no_limit", func(t *testing.T) {
		w := liveWorld(t)
		if err := exitedWith(0, true)(w.run(1, invocation{command: lasts})); err != nil {
			t.Errorf("invocation without a limit: got %v", err)
		}
	})
	t.Run("limit_before_the_end", func(t *testing.T) {
		w := liveWorld(t)
		if err := timedOut(w.run(1, invocation{command: lasts, limit: taskLimit})); err != nil {
			t.Errorf("invocation with the limit of %s: got %v", taskLimit, err)
		}
	})
	t.Run("while_another_operation_holds_the_lock", func(t *testing.T) {
		w := liveWorld(t)
		started := w.start(hangs)
		before := w.record()
		worker := w.inspect(before.Container.ID)
		// A deployment takes the lock and holds it beyond the limit.
		w.server.Files().Hold(t, w.namespace.Lock(), operationOf(2))
		run, err := w.unlockedServer(1).AwaitTask(t.Context(), started, TaskWait{Limit: 5 * time.Minute, Tails: tailStore{w: w}})
		if err := timedOut(ended{run: run, err: err}); err != nil {
			t.Fatalf("wait under the lock of another operation: got %v", err)
		}
		after := w.inspect(before.Container.ID)
		if after.State != engine.StateRunning || !after.StartedAt.Equal(worker.StartedAt) || len(w.containersOf(webName)) != 1 || len(w.containersOf(cacheName)) != 1 {
			t.Errorf("containers of the services: got the state %q of the base service, want every container as it was", after.State)
		}
	})
	t.Run("output_not_to_be_stored", func(t *testing.T) {
		w := liveWorld(t)
		started := w.start(hangs)
		run, err := w.unlockedServer(1).AwaitTask(t.Context(), started, TaskWait{Limit: time.Minute})
		wantTaskError(t, err, exit.TaskTimedOut, exit.Failed)
		if run.KeptLog != "" || len(w.tails()) != 0 || !run.Removed {
			t.Errorf("run without a store of log tails: got the kept log %q and %d tails, want none and the container removed", run.KeptLog, len(w.tails()))
		}
	})
}

// lostAndSignalled is an engine whose connection is lost while an
// invocation waits, and whose invocation then receives an interrupt
// signal: no request reaches the server any more.
type lostAndSignalled struct {
	engine.Engine
	cancel context.CancelCauseFunc
}

func (l *lostAndSignalled) ContainerWait(context.Context, string) (int, error) {
	l.cancel(&ending.EndError{Signal: ending.Interrupt})
	return 0, &engine.NoAnswerError{Request: "ContainerWait", Err: errConnection}
}

func (l *lostAndSignalled) ContainerKill(context.Context, string, string) error {
	return &engine.NoAnswerError{Request: "ContainerKill", Err: errConnection}
}

// On an interrupt signal the task is cancelled: its container is stopped
// and removed and its log tail kept, and the invocation reports no error
// of its own, because it ends with the status of the signal. When the
// stop cannot be confirmed, the outcome is not known, and nothing says
// that the task was stopped.
//
// Spec: TSK-013
func TestTask_Cancelled(t *testing.T) {
	t.Run("stopped_and_removed", func(t *testing.T) {
		w := liveWorld(t)
		got := w.run(1, invocation{command: hangs, limit: taskLimit, through: signalWhileWaiting})
		if err := cancelled(got); err != nil {
			t.Fatalf("invocation: got %v", err)
		}
		if left := w.taskContainers(); len(left) != 0 || len(w.tails()) != 1 {
			t.Errorf("after the signal: got %d task containers and %d kept log tails, want none and one", len(left), len(w.tails()))
		}
	})
	t.Run("task_ended_before_the_signal", func(t *testing.T) {
		// The signal arrives when the command has just ended by itself:
		// the run is reported with its exit status, which was observed.
		w := liveWorld(t)
		got := w.run(1, invocation{command: fails, limit: taskLimit, through: func(w *world, eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine {
			return &signalledLate{Engine: eng, clock: w.clock, cancel: cancel}
		}})
		if err := exitedWith(3, false)(got); err != nil {
			t.Errorf("invocation: got %v", err)
		}
	})
	t.Run("stop_not_confirmed", func(t *testing.T) {
		w := liveWorld(t)
		got := w.run(1, invocation{command: hangs, limit: taskLimit, through: func(_ *world, eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine {
			return &lostAndSignalled{Engine: eng, cancel: cancel}
		}})
		reported := reportedTask(t, got.err, exit.TaskOutcomeUnknown, exit.Partial)
		if got.run.Outcome != audit.Unknown || got.run.ExitStatus != nil || got.run.Removed {
			t.Errorf("run: got %+v, want the outcome unknown without an exit status", got.run)
		}
		if !strings.Contains(commands(reported), "starshift run --status "+got.run.Run) || strings.Contains(reported.Observed, "was stopped") {
			t.Errorf("error: got the next actions %q and the observed state %q, want run --status with the run identifier and no statement that the task was stopped", commands(reported), reported.Observed)
		}
		if left := w.taskContainers(); len(left) != 1 || left[0].State != engine.StateRunning {
			t.Errorf("task containers: got %+v, want the one of the run, which runs", left)
		}
	})
}

// signalledLate is an engine through which a signal reaches the
// invocation after the task has ended by itself and before the wait
// returned its exit status.
type signalledLate struct {
	engine.Engine
	clock  *model.Clock
	cancel context.CancelCauseFunc
	fired  bool
}

func (s *signalledLate) ContainerWait(ctx context.Context, id string) (int, error) {
	if s.fired {
		return s.Engine.ContainerWait(ctx, id)
	}
	s.fired = true
	s.clock.Advance(time.Minute)
	reason := &ending.EndError{Signal: ending.Interrupt}
	s.cancel(reason)
	return 0, &engine.NoAnswerError{Request: "ContainerWait", Err: reason}
}

// When the connection is lost while an invocation waits, the outcome is
// not known until it was read from the container: nothing reports a
// success or a failure, the container keeps running, and nothing starts
// the command again. A restored connection, and every later invocation,
// reads the outcome by the run identifier.
//
// Spec: TSK-018, TSK-012, STA-021
func TestTask_LostConnection(t *testing.T) {
	t.Run("not_restored", func(t *testing.T) {
		w := liveWorld(t)
		got := w.run(1, invocation{command: succeeds, limit: taskLimit, through: drop})
		reported := reportedTask(t, got.err, exit.TaskOutcomeUnknown, exit.Partial)
		if got.run.Outcome != audit.Unknown || got.run.ExitStatus != nil {
			t.Errorf("run: got the outcome %q with the exit status %s, want unknown and none", got.run.Outcome, status(got.run.ExitStatus))
		}
		for _, form := range []string{"--status", "--wait", "--cancel"} {
			if !strings.Contains(commands(reported), "starshift run "+form+" "+got.run.Run) {
				t.Errorf("next actions: got %q, want starshift run %s with the run identifier", commands(reported), form)
			}
		}
		// Case 1: the task container still runs on the server.
		if left := w.taskContainers(); len(left) != 1 || left[0].State != engine.StateRunning {
			t.Fatalf("task containers: got %+v, want the one of the run, which runs", left)
		}
		// Case 2: the task then exits with 0, and a later invocation
		// reads that.
		w.clock.Advance(time.Minute)
		later := w.unlockedServer(2)
		found, err := later.FindTask(t.Context(), w.namespace, got.run.Run)
		if err != nil || found.State != TaskExited || found.ExitStatus == nil || *found.ExitStatus != 0 {
			t.Fatalf("FindTask: got %+v with the error %v, want the state exited with the status 0", found, err)
		}
		// It takes the exit status of the run, and the container is
		// removed as after a run that was waited for.
		awaited, err := later.AwaitTask(t.Context(), found, TaskWait{Limit: taskLimit})
		if err := exitedWith(0, true)(ended{run: awaited, err: err}); err != nil {
			t.Errorf("AwaitTask of the earlier run: got %v", err)
		}
	})
	t.Run("restored_within_the_limit", func(t *testing.T) {
		// Case 3: the invocation ends with the exit status 0, and the
		// task ran once.
		w := liveWorld(t)
		counter := &counted{Engine: w.server}
		got := w.invoke(t.Context(), counter, w.server.Runner(), 1, invocation{command: succeeds, limit: taskLimit, through: drop, restores: true}, nil)
		if err := exitedWith(0, true)(got); err != nil {
			t.Errorf("invocation: got %v", err)
		}
		if counter.creates != 1 || counter.starts != 1 {
			t.Errorf("containers of the run: got %d creations and %d starts, want one of each", counter.creates, counter.starts)
		}
	})
	t.Run("killed_before_the_start", func(t *testing.T) {
		// Case 4: the container of the run was created and never started.
		w := liveWorld(t)
		base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
		if err != nil {
			t.Fatalf("TaskBase: got %v, want no error", err)
		}
		left, err := w.server.ContainerCreate(t.Context(), w.taskOf(base, succeeds, 1).spec(operationOf(1)))
		if err != nil {
			t.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		later := w.unlockedServer(2)
		found, err := later.FindTask(t.Context(), w.namespace, runOf(1))
		if err != nil || found.State != TaskCreated || found.Outcome != "" || found.ExitStatus != nil || found.ID != left {
			t.Fatalf("FindTask: got %+v with the error %v, want the state created without an outcome", found, err)
		}
		// It is neither started nor waited for.
		awaited, err := later.AwaitTask(t.Context(), found, TaskWait{Limit: taskLimit})
		wantTaskError(t, err, exit.TaskOutcomeUnknown, exit.Partial)
		if awaited.Outcome != audit.Unknown || awaited.State != TaskCreated {
			t.Errorf("AwaitTask of a container in the state created: got %+v, want the outcome unknown and the state created", awaited)
		}
		// No later invocation starts it: a new run of the task is another
		// container.
		if err := exitedWith(0, true)(w.run(2, invocation{command: succeeds, limit: taskLimit})); err != nil {
			t.Errorf("new run of the task: got %v", err)
		}
		// The new run removed the one of the interrupted run without a start.
		if removed := w.taskContainers(); len(removed) != 0 {
			t.Errorf("task containers after the new run: got %v, want none", removed)
		}
		// A cancellation removes such a container without a start as well.
		left, err = w.server.ContainerCreate(t.Context(), w.taskOf(base, succeeds, 1).spec(operationOf(1)))
		if err != nil {
			t.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		if found, err = later.FindTask(t.Context(), w.namespace, runOf(1)); err != nil || found.ID != left {
			t.Fatalf("FindTask: got %+v with the error %v, want the container in the state created", found, err)
		}
		cancelled, err := later.CancelTask(t.Context(), found, tailStore{w: w})
		if err != nil || !cancelled.Removed || cancelled.Outcome != "" || len(w.taskContainers()) != 0 {
			t.Errorf("CancelTask of a container in the state created: got %+v with the error %v, want it removed without an outcome", cancelled, err)
		}
	})
	t.Run("start_unanswered", func(t *testing.T) {
		// Case 5: the outcome is unknown, never failed to start, and the
		// container is neither started again nor removed.
		w := liveWorld(t)
		counter := &counted{Engine: w.server}
		got := w.invoke(t.Context(), &unansweredStart{Engine: counter}, w.server.Runner(), 1, invocation{command: succeeds, limit: taskLimit}, nil)
		wantTaskError(t, got.err, exit.TaskOutcomeUnknown, exit.Partial)
		if got.run.Outcome != audit.Unknown || got.run.ID == "" {
			t.Errorf("run: got %+v, want the outcome unknown and the container of the create answer", got.run)
		}
		left := w.taskContainers()
		if len(left) != 1 || left[0].State != engine.StateCreated || counter.starts != 0 {
			t.Errorf("task containers: got %+v and %d starts that reached the server, want the container of the run in the state created", left, counter.starts)
		}
	})
	t.Run("killed_after_the_end", func(t *testing.T) {
		// Case 6: the task ran to its end, and nothing read its exit
		// status. A further invocation is a second run.
		w := liveWorld(t)
		first := w.start(succeeds)
		w.clock.Advance(time.Minute)
		second := w.run(2, invocation{command: succeeds, limit: taskLimit})
		if err := exitedWith(0, true)(second); err != nil {
			t.Fatalf("second invocation: got %v", err)
		}
		found, err := w.unlockedServer(3).FindTask(t.Context(), w.namespace, first.Run)
		if err != nil || found.State != TaskExited || found.ExitStatus == nil || *found.ExitStatus != 0 || second.run.Run == first.Run {
			t.Errorf("first run: got %+v with the error %v, want the state exited with the status 0 and another run identifier than %q", found, err, second.run.Run)
		}
	})
	t.Run("not_found", func(t *testing.T) {
		w := liveWorld(t)
		later := w.unlockedServer(1)
		found, err := later.FindTask(t.Context(), w.namespace, runOf(7))
		if err != nil || found.State != TaskNotFound || found.Outcome != "" {
			t.Fatalf("FindTask: got %+v with the error %v, want the state not found", found, err)
		}
		found.Target = w.target()
		awaited, err := later.AwaitTask(t.Context(), found, TaskWait{})
		wantTaskError(t, err, exit.TaskOutcomeUnknown, exit.Partial)
		if awaited.Outcome != audit.Unknown || awaited.ExitStatus != nil {
			t.Errorf("AwaitTask of a run that is not found: got %+v, want the outcome unknown: neither failed nor succeeded", awaited)
		}
	})
}

// unansweredStart is an engine whose connection is lost when the start
// request is sent: the request does not reach the server, and no answer
// is read.
type unansweredStart struct {
	engine.Engine
}

func (u *unansweredStart) ContainerStart(context.Context, string) error {
	return &engine.NoAnswerError{Request: "ContainerStart", Err: errConnection}
}

// A task is never started a second time. A named task is refused while
// an earlier run of it runs on the server, unless the run is allowed
// beside it; the check does not apply to an ad hoc command.
//
// Spec: TSK-019
func TestTask_NoRepeatedStart(t *testing.T) {
	t.Run("refused_while_an_earlier_run_runs", func(t *testing.T) {
		w := liveWorld(t)
		earlier := w.start(hangs)
		got := w.run(2, invocation{command: succeeds, limit: taskLimit})
		reported := reportedTask(t, got.err, exit.TaskAlreadyRunning, exit.Refused)
		if !strings.Contains(reported.Message, earlier.Run) {
			t.Errorf("message: got %q, want the run identifier %q of the earlier run", reported.Message, earlier.Run)
		}
		for _, word := range []string{"--wait " + earlier.Run, "--cancel " + earlier.Run, "--allow-concurrent"} {
			if !strings.Contains(commands(reported), word) {
				t.Errorf("next actions: got %q, want %q", commands(reported), word)
			}
		}
		if got.run.Outcome != audit.FailedToStart || len(w.taskContainers()) != 1 {
			t.Errorf("after the refusal: got the outcome %q and %d task containers, want failed_to_start and the container of the earlier run only", got.run.Outcome, len(w.taskContainers()))
		}
	})
	t.Run("allowed_beside_it", func(t *testing.T) {
		w := liveWorld(t)
		w.start(hangs)
		if err := exitedWith(0, true)(w.run(2, invocation{command: succeeds, limit: taskLimit, allowConcurrent: true})); err != nil {
			t.Errorf("invocation with the option: got %v", err)
		}
	})
	t.Run("ad_hoc_command", func(t *testing.T) {
		w := liveWorld(t)
		for number := 1; number <= 2; number++ {
			base, err := w.unlockedServer(number).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
			if err != nil {
				t.Fatalf("TaskBase: got %v, want no error", err)
			}
			task := w.taskOf(base, hangs, number)
			task.Name = rendered.AdHoc
			if _, err := w.direct(number).StartTask(t.Context(), task); err != nil {
				t.Errorf("ad hoc command %d: got %v, want it started beside the other", number, err)
			}
		}
	})
	t.Run("earlier_run_that_has_exited_or_was_never_started", func(t *testing.T) {
		w := liveWorld(t)
		w.start(fails)
		w.clock.Advance(time.Minute)
		if err := exitedWith(0, true)(w.run(2, invocation{command: succeeds, limit: taskLimit})); err != nil {
			t.Errorf("invocation after a run that has exited: got %v", err)
		}
	})
	t.Run("one_container_for_a_run_that_fails", func(t *testing.T) {
		// Case 3: nothing repeats a task that failed.
		w := liveWorld(t)
		counter := &counted{Engine: w.server}
		got := w.invoke(t.Context(), counter, w.server.Runner(), 1, invocation{command: fails, limit: taskLimit}, nil)
		if err := exitedWith(3, false)(got); err != nil {
			t.Fatalf("invocation: got %v", err)
		}
		if counter.creates != 1 || counter.starts != 1 || len(w.taskContainers()) != 1 {
			t.Errorf("containers of the run: got %d creations, %d starts and %d task containers, want one of each", counter.creates, counter.starts, len(w.taskContainers()))
		}
	})
}

// pullRefused is an engine that answers every pull with an error.
type pullRefused struct {
	engine.Engine
}

func (p *pullRefused) ImagePull(context.Context, string, engine.RegistryAuth) error {
	return &engine.ResponseError{Status: 404, Message: "the pull is refused in this test"}
}

// When the creation or the start of the container fails, the container is
// removed, the error holds what the Engine answered, and the class is 1.
// An image that cannot be pulled refuses the run before a container
// exists.
//
// Spec: TSK-009, TSK-008, TSK-010
func TestStartTask_FailsToStart(t *testing.T) {
	t.Run("start_answered_with_an_error", func(t *testing.T) {
		w := liveWorld(t)
		eng := &refusedStart{Engine: w.server, refused: map[string]bool{}}
		got := w.invoke(t.Context(), eng, w.server.Runner(), 1, invocation{command: unstartable, limit: taskLimit}, nil)
		if err := failedToStart(got); err != nil {
			t.Fatalf("invocation: got %v", err)
		}
		reported := reportedTask(t, got.err, exit.TaskFailedToStart, exit.Failed)
		if !strings.Contains(reported.Cause, errStartRefused) {
			t.Errorf("cause: got %q, want the answer of the Engine, %q", reported.Cause, errStartRefused)
		}
		if left := w.taskContainers(); len(left) != 0 {
			t.Errorf("task containers: got %d, want none", len(left))
		}
	})
	t.Run("image_that_cannot_be_pulled", func(t *testing.T) {
		w := newTaskWorld(t)
		scripttest.Require(t)
		withoutContainer(w)
		got := w.invoke(t.Context(), &pullRefused{Engine: w.server}, w.server.Runner(), 1, invocation{command: succeeds, limit: taskLimit}, nil)
		reported := reportedTask(t, got.err, exit.TaskImageUnavailable, exit.Refused)
		if !strings.Contains(reported.Cause, pulledImage) || got.run.Outcome != audit.FailedToStart || len(w.taskContainers()) != 0 {
			t.Errorf("refusal: got the cause %q and the outcome %q, want the image, failed_to_start and no container", reported.Cause, got.run.Outcome)
		}
	})
	t.Run("image_pulled_by_its_digest", func(t *testing.T) {
		w := newTaskWorld(t)
		scripttest.Require(t)
		withoutContainer(w)
		got := w.run(1, invocation{command: succeeds, limit: taskLimit})
		if err := exitedWith(0, true)(got); err != nil {
			t.Fatalf("invocation: got %v", err)
		}
		if got.run.Image != pulledImage || got.run.Release != newRelease {
			t.Errorf("run: got the image %q of the release %q, want the image of the release that is recorded for the service", got.run.Image, got.run.Release)
		}
	})
	t.Run("run_identifier_in_use", func(t *testing.T) {
		// A second container cannot take the name of a run. Nothing of
		// the earlier run is cleared for it.
		w := liveWorld(t)
		w.start(fails)
		w.clock.Advance(time.Minute)
		got := w.run(1, invocation{command: succeeds, limit: taskLimit})
		wantTaskError(t, got.err, exit.TaskFailedToStart, exit.Failed)
		if left := w.taskContainers(); len(left) != 1 || left[0].State != engine.StateExited {
			t.Errorf("task containers: got %+v, want the container of the earlier run as it was", left)
		}
	})
}

// haltedAtCreate is an engine through which a signal reaches the
// invocation when the creation of a container was answered.
type haltedAtCreate struct {
	engine.Engine
	cancel context.CancelCauseFunc
}

func (h *haltedAtCreate) ContainerCreate(ctx context.Context, spec engine.ContainerSpec) (string, error) {
	id, err := h.Engine.ContainerCreate(ctx, spec)
	h.cancel(&ending.EndError{Signal: ending.Interrupt})
	return id, err
}

// When a signal ends the work of the invocation before the container is
// started, nothing further is begun: no container is created, and one
// that was created is removed without a start. The error has the class of
// the signal, and no request is cut off.
//
// Spec: TSK-013, TSK-019
func TestStartTask_Halted(t *testing.T) {
	tests := []struct {
		name string
		// through returns the engine of the invocation, and before ends
		// the work before the invocation begins.
		through func(eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine
		before  *ending.EndError
		class   exit.Class
		creates int
	}{
		{
			name:    "before_the_creation",
			through: func(eng engine.Engine, _ context.CancelCauseFunc) engine.Engine { return eng },
			before:  &ending.EndError{Signal: ending.Terminate}, class: exit.Terminated,
		},
		{
			name: "between_the_creation_and_the_start",
			through: func(eng engine.Engine, cancel context.CancelCauseFunc) engine.Engine {
				return &haltedAtCreate{Engine: eng, cancel: cancel}
			},
			class: exit.Interrupted, creates: 1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := liveWorld(t)
			base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
			if err != nil {
				t.Fatalf("TaskBase: got %v, want no error", err)
			}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(context.Canceled)
			if test.before != nil {
				cancel(test.before)
			}
			counter := &counted{Engine: w.server}
			s := w.direct(1)
			s.Engine = test.through(counter, cancel)
			run, err := s.StartTask(ctx, w.taskOf(base, succeeds, 1))
			reported := reportedTask(t, err, exit.InterruptedSignal, test.class)
			if !strings.Contains(reported.Observed, "did not run") {
				t.Errorf("observed state: got %q, want that the command of the task did not run", reported.Observed)
			}
			if run.Outcome != audit.Cancelled || run.ExitStatus != nil {
				t.Errorf("run: got the outcome %q with the exit status %s, want cancelled and none", run.Outcome, status(run.ExitStatus))
			}
			if counter.creates != test.creates || counter.starts != 0 || len(w.taskContainers()) != 0 {
				t.Errorf("containers of the run: got %d creations, %d starts and %d task containers left, want %d creations, no start and none left",
					counter.creates, counter.starts, len(w.taskContainers()), test.creates)
			}
			// Nothing is read for a further run either.
			_, err = w.unlockedServer(2).TaskBase(ctx, TaskBaseRequest{Target: w.target()})
			wantTaskError(t, err, exit.InterruptedSignal, test.class)
		})
	}
}

// volume creates a volume of the project and environment on the server,
// and writer a running container of the service "web" that has it
// mounted for writing.
func (w *world) volume(name string) {
	w.tb.Helper()
	if _, err := w.server.VolumeCreate(w.tb.Context(), engine.VolumeSpec{Name: name, Labels: tasksOf(w.namespace)}); err != nil {
		w.tb.Fatalf("VolumeCreate: got %v, want no error", err)
	}
}

func (w *world) writer(volume string) {
	w.tb.Helper()
	d := oldDefinition()
	d.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountVolume, Source: volume, Target: "/data"}}}
	w.containerOf(webName, d, true)
}

// The storage of a task is checked before its container is created: a
// volume that the task mounts exists, because a run creates none, and no
// other container has storage mounted for writing that the task would
// write to as well. A task that mounts the storage read-only, or not at
// all, is not refused.
//
// Spec: TSK-009, TSK-003, DAT-027, DAT-028
func TestStartTask_Storage(t *testing.T) {
	const uploads = "shop-production-uploads"
	mounted := func(readOnly, shared bool, source string) func(*Task) {
		return func(task *Task) {
			mount := engine.Mount{Type: engine.MountVolume, Source: source, Target: "/data", ReadOnly: readOnly}
			task.Spec.Mounts = []engine.Mount{mount}
			task.Mounts = []Mount{{Mount: mount, Shared: shared}}
		}
	}
	tests := []struct {
		name  string
		mount func(*Task)
		// code is the code of the refusal, or empty for a run that
		// starts.
		code exit.Code
		want string
	}{
		{name: "written_by_another_container", mount: mounted(false, false, uploads), code: exit.TaskMountInUse, want: "read-only"},
		{name: "mounted_read_only", mount: mounted(true, false, uploads)},
		{name: "shared", mount: mounted(false, true, uploads)},
		{name: "not_mounted", mount: func(*Task) {}},
		{name: "volume_that_does_not_exist", mount: mounted(true, false, "shop-production-reports"), code: exit.TaskStorageMissing, want: "shop-production-reports"},
		{name: "bind_mount_written_by_another_container", mount: func(task *Task) {
			mount := engine.Mount{Type: engine.MountBind, Source: "/srv/shop/uploads/thumbnails", Target: "/thumbnails"}
			task.Spec.Mounts, task.Mounts = []engine.Mount{mount}, []Mount{{Mount: mount}}
		}, code: exit.TaskMountInUse, want: "/srv/shop/uploads"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := liveWorld(t)
			w.volume(uploads)
			w.writer(uploads)
			d := oldDefinition()
			d.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountBind, Source: "/srv/shop/uploads", Target: "/uploads"}}}
			w.containerOf(cacheName, d, true)
			before := len(w.containers()) + len(w.containersOf(webName)) + len(w.containersOf(cacheName))

			base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
			if err != nil {
				t.Fatalf("TaskBase: got %v, want no error", err)
			}
			task := w.taskOf(base, hangs, 1)
			test.mount(&task)
			started, err := w.direct(1).StartTask(t.Context(), task)
			if test.code == "" {
				if err != nil || started.Outcome != audit.Started {
					t.Errorf("StartTask: got the outcome %q with the error %v, want the task started", started.Outcome, err)
				}
				return
			}
			reported := reportedTask(t, err, test.code, exit.Refused)
			if !strings.Contains(reported.Cause+commands(reported), test.want) {
				t.Errorf("refusal: got the cause %q and the next actions %q, want %q in them", reported.Cause, commands(reported), test.want)
			}
			after := len(w.containers()) + len(w.containersOf(webName)) + len(w.containersOf(cacheName))
			if started.Outcome != audit.FailedToStart || after != before {
				t.Errorf("after the refusal: got the outcome %q and %d containers, want failed_to_start and the %d containers of before", started.Outcome, after, before)
			}
		})
	}
}

// The source of a bind mount of a task exists before its container is
// created; a path that the server does not show is left to the engine.
//
// Spec: TSK-009, DAT-024, DAT-027, DAT-028
func TestStartTask_Paths(t *testing.T) {
	const source, resolved = "/srv/current", "/srv/data"
	tests := []struct {
		name string
		path script.Path
		// writer makes another container write to the resolved path.
		writer bool
		// unseen is true when the run states that the path was not
		// checked completely.
		unseen bool
		code   exit.Code
	}{
		{name: "found", path: script.Path{State: script.PathFound, Resolved: resolved}},
		{name: "missing", path: script.Path{State: script.PathMissing}, code: exit.MountSourceMissing},
		{name: "not_visible", path: script.Path{State: script.PathHidden}, unseen: true},
		{name: "link_to_a_file", path: script.Path{State: script.PathLink}, unseen: true},
		{name: "link_to_a_path_in_use", path: script.Path{State: script.PathFound, Resolved: resolved}, writer: true, code: exit.TaskMountInUse},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			w := liveWorld(t)
			if test.writer {
				d := oldDefinition()
				d.Mounts = []Mount{{Mount: engine.Mount{Type: engine.MountBind, Source: resolved, Target: "/data"}}}
				w.containerOf(cacheName, d, true)
			}
			base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
			if err != nil {
				t.Fatalf("TaskBase: got %v, want no error", err)
			}
			task := w.taskOf(base, hangs, 1)
			mount := engine.Mount{Type: engine.MountBind, Source: source, Target: "/data"}
			task.Spec.Mounts, task.Mounts = []engine.Mount{mount}, []Mount{{Mount: mount}}
			server := w.direct(1)
			server.Paths = func(_ context.Context, paths []string) (map[string]script.Path, error) {
				read := map[string]script.Path{}
				for _, path := range paths {
					read[path] = script.Path{State: script.PathFound, Resolved: path}
				}
				read[source] = test.path
				return read, nil
			}
			started, err := server.StartTask(t.Context(), task)
			if test.code == "" {
				if err != nil || started.Outcome != audit.Started {
					t.Errorf("StartTask: got the outcome %q with the error %v, want the task started", started.Outcome, err)
				}
				if got := slices.Contains(started.Unseen, Unseen{Source: source, Compared: true}); got != test.unseen {
					t.Errorf("sources that were not checked completely: got %+v, want %s among them: %t", started.Unseen, source, test.unseen)
				}
				return
			}
			reported := reportedTask(t, err, test.code, exit.Refused)
			if !strings.Contains(reported.Cause, source) || started.Outcome != audit.FailedToStart {
				t.Errorf("refusal: got the cause %q and the outcome %q, want the path %s named and failed_to_start", reported.Cause, started.Outcome, source)
			}
		})
	}
}

// finishedTasks leaves task containers on the server as earlier runs
// left them: count of them have exited, each ten seconds after the one
// before it, and the first mounts the volume. It returns their names, the
// oldest first.
func (w *world) finishedTasks(count int, volume string) []string {
	w.tb.Helper()
	ctx := w.tb.Context()
	var names []string
	for i := range count {
		task := w.taskOf(TaskBase{Image: oldImage, Release: oldRelease}, succeeds, 100+i)
		if i == 0 && volume != "" {
			task.Spec.Mounts = []engine.Mount{{Type: engine.MountVolume, Source: volume, Target: "/data", ReadOnly: true}}
		}
		spec := task.spec(operationOf(0))
		id, err := w.server.ContainerCreate(ctx, spec)
		if err != nil {
			w.tb.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		if err := w.server.ContainerStart(ctx, id); err != nil {
			w.tb.Fatalf("ContainerStart: got %v, want no error", err)
		}
		w.clock.Advance(10 * time.Second)
		names = append(names, spec.Name)
	}
	return names
}

// Task containers are removed in a bounded way: the 20 that finished
// most recently are kept, older ones are removed at the start of a run, a
// container that runs is not removed, one that an interrupted run created
// and never started is, and a removal takes the anonymous volumes of the
// container and no other volume.
//
// Spec: TSK-017, DAT-029
func TestStartTask_Retention(t *testing.T) {
	const uploads = "shop-production-uploads"
	setup := func(t *testing.T) (*world, []string, string, string) {
		t.Helper()
		w := liveWorld(t)
		w.volume(uploads)
		// An ad hoc command that runs and a container that was never
		// started are older than every finished run.
		base := TaskBase{Image: oldImage, Release: oldRelease}
		running, created := w.taskOf(base, hangs, 98), w.taskOf(base, succeeds, 99)
		running.Name, created.Name = rendered.AdHoc, rendered.AdHoc
		runningID, err := w.server.ContainerCreate(t.Context(), running.spec(operationOf(0)))
		if err != nil {
			t.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		if err := w.server.ContainerStart(t.Context(), runningID); err != nil {
			t.Fatalf("ContainerStart: got %v, want no error", err)
		}
		left := created.spec(operationOf(0))
		if _, err := w.server.ContainerCreate(t.Context(), left); err != nil {
			t.Fatalf("ContainerCreate: got %v, want no error", err)
		}
		return w, w.finishedTasks(25, uploads), runningID, left.Name
	}
	check := func(t *testing.T, w *world, names []string, retention TaskRetention, runningID, createdName string, anonymousBefore int) {
		t.Helper()
		// Case 3: the 5 oldest are removed, and 20 remain.
		// Case 7: the container that was never started is removed first.
		if removed := append([]string{createdName}, names[:5]...); !slices.Equal(retention.Removed, removed) || len(retention.Failed) != 0 {
			t.Errorf("removed containers: got %q and the failed %q, want the one that was never started and the 5 oldest, %q", retention.Removed, retention.Failed, removed)
		}
		var left []string
		for _, c := range w.taskContainers() {
			if c.State == engine.StateExited {
				left = append(left, c.Name)
			}
		}
		slices.Sort(left)
		want := slices.Clone(names[5:])
		slices.Sort(want)
		if !slices.Equal(left, want) {
			t.Errorf("finished task containers that remain: got %d, %q, want the 20 newest, %q", len(left), left, want)
		}
		if got := w.inspect(runningID).State; got != engine.StateRunning {
			t.Errorf("container that runs: got the state %q, want running", got)
		}
		// Case 4: the managed volume that a removed container mounted is
		// unchanged, and the anonymous volumes of the removed containers
		// are gone.
		if _, err := w.server.VolumeInspect(t.Context(), uploads); err != nil {
			t.Errorf("volume %s after the removal of a container that mounted it: got %v, want the volume", uploads, err)
		}
		if got := anonymousBefore - w.anonymousVolumes(); got != 6 {
			t.Errorf("anonymous volumes removed: got %d, want the 6 of the removed containers", got)
		}
	}
	t.Run("at_the_start_of_a_run", func(t *testing.T) {
		w, names, runningID, createdName := setup(t)
		anonymous := w.anonymousVolumes()
		base, err := w.unlockedServer(1).TaskBase(t.Context(), TaskBaseRequest{Target: w.target()})
		if err != nil {
			t.Fatalf("TaskBase: got %v, want no error", err)
		}
		started, err := w.direct(1).StartTask(t.Context(), w.taskOf(base, hangs, 1))
		if err != nil {
			t.Fatalf("StartTask: got %v, want no error", err)
		}
		// The container of the new run has an anonymous volume of its own.
		check(t, w, names, started.Retention, runningID, createdName, anonymous+1)
	})
	t.Run("in_the_finalise_phase_of_a_deployment", func(t *testing.T) {
		w, names, runningID, createdName := setup(t)
		anonymous := w.anonymousVolumes()
		retention, err := w.direct(1).RetainTasks(t.Context(), w.namespace)
		if err != nil {
			t.Fatalf("RetainTasks: got %v, want no error", err)
		}
		check(t, w, names, retention, runningID, createdName, anonymous)
		// A second retention finds nothing to remove.
		again, err := w.direct(2).RetainTasks(t.Context(), w.namespace)
		if err != nil || len(again.Removed) != 0 {
			t.Errorf("second retention: got %q with the error %v, want nothing removed", again.Removed, err)
		}
	})
	t.Run("within_the_limit", func(t *testing.T) {
		w := liveWorld(t)
		w.finishedTasks(20, "")
		retention, err := w.direct(1).RetainTasks(t.Context(), w.namespace)
		if err != nil || len(retention.Removed) != 0 || len(w.taskContainers()) != 20 {
			t.Errorf("retention of 20 finished containers: got %q with the error %v, want nothing removed", retention.Removed, err)
		}
	})
}

// The image of a task is that of its base service on the server: the
// digest of the current container, which need not be that of the current
// release; while the service has none, that of the release recorded for
// it; and with a named release that of the record of that release.
//
// Spec: TSK-008
func TestTaskBase(t *testing.T) {
	request := func(w *world, release string) TaskBaseRequest {
		return TaskBaseRequest{Target: w.target(), Release: release}
	}
	t.Run("current_container", func(t *testing.T) {
		// Case 1.
		w := liveWorld(t)
		base, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		current := w.record().Container
		if err != nil || base.Image != oldImage || base.Release != oldRelease || base.Version != version || base.Hash != oldHash ||
			base.Container == nil || base.Container.ID != current.ID || base.Container.Name != current.Name {
			t.Errorf("TaskBase: got %+v with the error %v, want the image, the release, its version and the hash of the current container %q", base, err, current.Name)
		}
	})
	t.Run("container_of_a_release_that_failed_later", func(t *testing.T) {
		// Case 6: the newest succeeded record is that of the old release,
		// and the service runs the image of the new one.
		w := liveWorld(t)
		scripttest.Require(t)
		if err := w.server.ContainerRemove(t.Context(), w.record().Container.ID, engine.RemoveOptions{Force: true, Volumes: true}); err != nil {
			t.Fatalf("ContainerRemove: got %v, want no error", err)
		}
		w.put(state.WantedRunning, newRelease, w.container(newDefinition(), true), false)
		w.putRelease(w.past(2, newRelease, state.StatusFailed))
		base, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		if err != nil || base.Image != newImage || base.Release != newRelease || base.Hash != newHash {
			t.Errorf("TaskBase: got %+v with the error %v, want the image and the release of the current container", base, err)
		}
	})
	t.Run("no_current_container", func(t *testing.T) {
		w := newTaskWorld(t)
		scripttest.Require(t)
		withoutContainer(w)
		base, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		if err != nil || base.Image != pulledImage || base.Release != newRelease || base.Container != nil {
			t.Errorf("TaskBase: got %+v with the error %v, want the image of the release that is recorded for the service", base, err)
		}
	})
	t.Run("named_release", func(t *testing.T) {
		// Cases 2 and 3.
		w := liveWorld(t)
		w.putRelease(w.past(2, otherRelease, state.StatusSucceeded))
		base, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, otherRelease))
		if err != nil || base.Image != newImage || base.Release != otherRelease || base.Hash != otherHash {
			t.Errorf("TaskBase with a kept release: got %+v with the error %v, want the image of the service in that release", base, err)
		}
		_, err = w.unlockedServer(1).TaskBase(t.Context(), request(w, newRelease))
		reported := reportedTask(t, err, exit.TaskImageUnknown, exit.Refused)
		if !strings.Contains(commands(reported), otherRelease+", "+oldRelease) {
			t.Errorf("next actions: got %q, want the kept releases, the newest first", commands(reported))
		}
	})
	t.Run("never_deployed", func(t *testing.T) {
		// Case 4.
		w := newTaskWorld(t)
		scripttest.Require(t)
		_, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		wantTaskError(t, err, exit.ServiceNotDeployed, exit.Refused)
	})
	t.Run("record_missing", func(t *testing.T) {
		// Case 5: no older release is used, and the file is named.
		w := newTaskWorld(t)
		scripttest.Require(t)
		w.container(oldDefinition(), true)
		w.putRelease(w.past(1, oldRelease, state.StatusSucceeded))
		_, err := w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		var missing *MissingRecordError
		if !errors.As(err, &missing) || missing.File != w.file() {
			t.Errorf("TaskBase: got %v, want a *MissingRecordError that names %q", err, w.file())
		}
	})
	t.Run("record_of_the_release_unreadable", func(t *testing.T) {
		w := liveWorld(t)
		file, err := w.namespace.ReleaseFile(1, oldRelease)
		if err != nil {
			t.Fatalf("ReleaseFile: got %v, want no error", err)
		}
		w.server.Files().WriteFile(t, file, []byte(`{"format": 1, "rel`))
		_, err = w.unlockedServer(1).TaskBase(t.Context(), request(w, ""))
		wantTaskError(t, err, exit.TaskImageUnknown, exit.Refused)
	})
	t.Run("stateful_service", func(t *testing.T) {
		w := newTaskWorld(t)
		scripttest.Require(t)
		stateful := TaskBaseRequest{Target: w.target(), Stateful: true}
		_, err := w.unlockedServer(1).TaskBase(t.Context(), stateful)
		wantTaskError(t, err, exit.ServiceNotDeployed, exit.Refused)

		c := w.container(oldDefinition(), true)
		file, err := w.namespace.StatefulFile(serviceName)
		if err != nil {
			t.Fatalf("StatefulFile: got %v, want no error", err)
		}
		record := state.Stateful{
			Format: state.Format, Service: serviceName, Wanted: state.WantedRunning,
			Current: state.Definition{
				Image: oldImage, Platform: platform, DefinitionHash: oldHash, Definition: []byte(`{}`), Files: []byte(`[]`), Routes: []byte(`[]`),
				Operation: operationOf(0), Operator: operator, Time: time.Date(2026, time.December, 20, 10, 15, 0, 0, time.UTC),
			},
			Container: c,
		}
		write := func() {
			t.Helper()
			content, err := record.Encode()
			if err != nil {
				t.Fatalf("encode the record: got %v, want no error", err)
			}
			w.server.Files().WriteFile(t, file, content)
		}
		write()
		base, err := w.unlockedServer(1).TaskBase(t.Context(), stateful)
		if err != nil || base.Image != oldImage || base.Release != "" || base.Version != "" || base.Hash != oldHash {
			t.Errorf("TaskBase of a stateful service: got %+v with the error %v, want the image of its record and no release", base, err)
		}
		// A stateful service without a container has no task.
		record.Container, record.Replacing = nil, true
		write()
		_, err = w.unlockedServer(1).TaskBase(t.Context(), stateful)
		wantTaskError(t, err, exit.TaskImageUnknown, exit.Refused)
		// A release cannot be named for it.
		stateful.Release = oldRelease
		var input *InputError
		if _, err := w.unlockedServer(1).TaskBase(t.Context(), stateful); !errors.As(err, &input) {
			t.Errorf("TaskBase of a stateful service with a release: got %v, want an *InputError", err)
		}
	})
}

// An earlier run is ended or removed by its run identifier, without the
// lock and without a start: a task that runs is stopped and removed, the
// container of one that has exited is kept by a cancellation and removed
// by a removal, and a removal refuses a task that runs. Nothing is done
// to a container whose labels do not name the run.
//
// Spec: TSK-009, TSK-013, TSK-017
func TestTask_EarlierRuns(t *testing.T) {
	t.Run("cancel_a_running_task", func(t *testing.T) {
		w := liveWorld(t)
		started := w.start(hangs)
		// Another operation holds the lock meanwhile.
		w.server.Files().Hold(t, w.namespace.Lock(), operationOf(2))
		later := w.unlockedServer(3)
		found, err := later.FindTask(t.Context(), w.namespace, started.Run)
		if err != nil || found.State != TaskRunning {
			t.Fatalf("FindTask: got %+v with the error %v, want the state running", found, err)
		}
		got, err := later.CancelTask(t.Context(), found, tailStore{w: w})
		if err := cancelled(ended{run: got, err: err}); err != nil {
			t.Errorf("CancelTask: got %v", err)
		}
		again, err := later.FindTask(t.Context(), w.namespace, started.Run)
		if err != nil || again.State != TaskNotFound {
			t.Errorf("FindTask after the cancellation: got %+v with the error %v, want the state not found", again, err)
		}
	})
	t.Run("cancel_and_remove_a_task_that_has_exited", func(t *testing.T) {
		w := liveWorld(t)
		started := w.start(fails)
		w.clock.Advance(time.Minute)
		later := w.unlockedServer(2)
		found, err := later.FindTask(t.Context(), w.namespace, started.Run)
		if err != nil {
			t.Fatalf("FindTask: got %v, want no error", err)
		}
		got, err := later.CancelTask(t.Context(), found, tailStore{w: w})
		if err != nil || got.Outcome != audit.Exited || got.ExitStatus == nil || *got.ExitStatus != 3 || got.Removed || len(w.taskContainers()) != 1 {
			t.Errorf("CancelTask: got %+v with the error %v, want the exit status 3 and the container kept", got, err)
		}
		got, err = later.RemoveTask(t.Context(), found)
		if err != nil || !got.Removed || len(w.taskContainers()) != 0 {
			t.Errorf("RemoveTask: got %+v with the error %v, want the container removed", got, err)
		}
	})
	t.Run("remove_a_running_task", func(t *testing.T) {
		w := liveWorld(t)
		started := w.start(hangs)
		got, err := w.unlockedServer(2).RemoveTask(t.Context(), started)
		wantTaskError(t, err, exit.TaskAlreadyRunning, exit.Refused)
		if got.Removed || w.inspect(started.ID).State != engine.StateRunning {
			t.Errorf("RemoveTask of a running task: got %+v, want the container as it was", got)
		}
	})
	t.Run("container_of_a_service", func(t *testing.T) {
		w := liveWorld(t)
		current := w.record().Container
		wrong := TaskRun{Target: w.target(), Task: taskName, Run: runOf(1), ID: current.ID, Name: current.Name}
		later := w.unlockedServer(2)
		var input *InputError
		if _, err := later.CancelTask(t.Context(), wrong, tailStore{w: w}); !errors.As(err, &input) {
			t.Errorf("CancelTask of a container of a service: got %v, want an *InputError", err)
		}
		if _, err := later.RemoveTask(t.Context(), wrong); !errors.As(err, &input) {
			t.Errorf("RemoveTask of a container of a service: got %v, want an *InputError", err)
		}
		if _, err := later.AwaitTask(t.Context(), wrong, TaskWait{Limit: time.Second}); !errors.As(err, &input) {
			t.Errorf("AwaitTask of a container of a service: got %v, want an *InputError", err)
		}
		if w.inspect(current.ID).State != engine.StateRunning {
			t.Errorf("container of the service: got the state %q, want running", w.inspect(current.ID).State)
		}
	})
}
