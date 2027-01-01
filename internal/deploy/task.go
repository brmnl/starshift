package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"

	// The package is named ending here, because the tests of this package
	// have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// The run of a task container on one server, as docs/design/design.md,
// section 9.1, and docs/spec/10-tasks-and-commands.md state it. A run has
// two parts, and the command "run" calls them in this order:
//
//   - TaskBase reads which image and which release the base service runs
//     on the server (TSK-008). It needs no lock.
//   - StartTask runs under the lock: it refuses a named task of which an
//     earlier run still runs (TSK-019), removes the task containers beyond
//     the retention limit (TSK-017), checks the storage of the task
//     (TSK-009), creates the container with its run identifier and starts
//     it once. The caller then releases the lock.
//   - AwaitTask runs without the lock: it waits for the end of the
//     container within the time limit (TSK-011), stops and removes the
//     container at the limit and after a signal (TSK-013), and removes it
//     after the exit status 0 (TSK-017).
//
// Nothing starts a task container a second time (TSK-019). An invocation
// that lost its connection or its lock, and every later one, learns what
// became of a run by its run identifier: FindTask observes the container,
// AwaitTask waits for one that runs or takes the exit status of one that
// has exited, CancelTask ends and removes one, and RemoveTask removes one
// that does not run. A container in the state created is never started
// (TSK-018).
//
// A run writes no record: the state directory holds nothing of a run but
// the kept log tail of a container that was stopped (design, section
// 3.1). The audit entries of a run are written by the command, from the
// values of TaskRun (TSK-030).

// LabelTask is the label of a task container that holds the name of its
// task, or rendered.AdHoc for an ad hoc command (docs/spec/00-overview.md,
// section 4.4).
const LabelTask = "dev.starshift.task"

// keptTasks is the number of finished task containers of a project and
// environment that are kept on a server (TSK-017).
const keptTasks = 20

// The steps of the run of a task, as an error names them.
const (
	stepRetain = "remove_old_tasks"
	stepWait   = "wait_task"
)

// TaskState is the state of the container of a run, as
// docs/spec/10-tasks-and-commands.md, TSK-016, names it. A server that
// cannot be reached has no state: the request returns an error.
type TaskState string

// The states of the container of a run.
const (
	// TaskCreated is the state of a container that exists and was never
	// started, as an interrupted run can leave it. Nothing starts it.
	TaskCreated TaskState = "created"
	// TaskRunning is the state of a container whose command runs.
	TaskRunning TaskState = "running"
	// TaskExited is the state of a container whose command has ended.
	TaskExited TaskState = "exited"
	// TaskNotFound is the state of a run of which the server holds no
	// container.
	TaskNotFound TaskState = "not found"
)

// Task is what the container of one run of a task is created from, on
// one server. TaskOf returns it for a definition of the package
// definition.
type Task struct {
	// Target names the project and environment and the base service.
	Target
	// Name is the name of the task, or rendered.AdHoc for an ad hoc
	// command.
	Name string
	// Run is the run identifier: 12 lower-case hexadecimal characters,
	// chosen at random on the operator machine (TSK-004). A run on
	// several servers uses the same one on each.
	Run string
	// Release is the release that the image belongs to on the server, or
	// empty for a stateful base service, and Hash the definition hash of
	// the container.
	Release string
	Hash    string
	// Spec is what the container is created from, without its name and
	// without the labels of the namespace dev.starshift., which the
	// procedure sets. Its restart policy is "no", and it publishes no
	// port (TSK-002).
	Spec engine.ContainerSpec
	// Mounts are the volumes and bind mounts of Spec, each with whether
	// it is shared. They are what the checks of existence and of
	// exclusive use read.
	Mounts []Mount
	// AllowConcurrent starts a named task although an earlier run of it
	// runs on the server (TSK-019).
	AllowConcurrent bool
	// CachedLog states that the logging driver of the container can be read
	// only through the cache of the engine. Whether the engine keeps one is
	// stated by nothing but a container (F-2006, F-2007), so StartTask reads
	// it from the new container before its start (TSK-010).
	CachedLog bool
	// Agree is called once between the creation of the container and its
	// start, with what the container states of its log. It returns when the
	// container of every server of the run was read, or will not exist. No
	// container is started where that of any server has no log that can be
	// read. Nil means that the log can be read on every server.
	Agree func(LogCache) LogRefusal
}

// TaskOf returns what the procedures create the container of a run from,
// for the complete definition of a task container and a run identifier.
//
// An error is the error of the definition for a task whose environment
// refers to a secret: TaskWith takes such a task.
func TaskOf(t rendered.Task, run string) (Task, error) {
	spec, err := t.Spec()
	if err != nil {
		return Task{}, err
	}
	return taskOf(t, run, spec)
}

// TaskWith returns what TaskOf returns, for a task whose environment may
// refer to secrets: a variable that refers to one receives the value
// that secrets returns, which the command resolved on the operator
// machine before it changed the server (docs/spec/12-secrets.md, SCT-013
// and SCT-016; docs/spec/10-tasks-and-commands.md, TSK-003).
//
// An error is an *InputError that names the secrets without a value: no
// container is created from a definition that lacks one.
func TaskWith(t rendered.Task, run string, secrets rendered.Secrets) (Task, error) {
	spec, missing := t.SpecWith(secrets)
	if len(missing) > 0 {
		return Task{}, &InputError{Field: "secrets", Problem: "no value was resolved for " + strings.Join(missing, ", ")}
	}
	return taskOf(t, run, spec)
}

// taskOf returns the task of a definition with its specification.
func taskOf(t rendered.Task, run string, spec engine.ContainerSpec) (Task, error) {
	namespace, err := state.NewNamespace(t.Project, t.Environment)
	if err != nil {
		return Task{}, &InputError{Field: "namespace", Problem: err.Error()}
	}
	task := Task{
		Target:  Target{Namespace: namespace, Name: t.Service},
		Name:    t.Name,
		Run:     run,
		Release: t.Release,
		Hash:    t.Hash,
		Spec:    spec,
	}
	for _, mount := range spec.Mounts {
		if mount.Type == engine.MountTmpfs {
			continue
		}
		shared := slices.ContainsFunc(t.Definition.Mounts, func(m rendered.Mount) bool {
			return m.Shared && m.Type == string(mount.Type) && m.Source == mount.Source && m.Target == mount.Target
		})
		task.Mounts = append(task.Mounts, Mount{Mount: mount, Shared: shared})
	}
	return task, task.validate()
}

// runLength is the number of characters of a run identifier.
const runLength = 12

// NewRunID returns a new run identifier from the random source of the
// system.
func NewRunID() (string, error) {
	return runID(rand.Reader)
}

// runID returns a run identifier from a random source.
func runID(random io.Reader) (string, error) {
	raw := make([]byte, runLength/2)
	if _, err := io.ReadFull(random, raw); err != nil {
		return "", fmt.Errorf("deploy: no run identifier could be formed: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// ValidRun reports whether s has the form of a run identifier.
func ValidRun(s string) bool { return validRun(s) }

// validRun reports whether s has the form of a run identifier.
func validRun(s string) bool {
	if len(s) != runLength {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// validate checks what a task container is created from.
func (t Task) validate() error {
	if err := t.Target.validate(); err != nil {
		return err
	}
	problem := ""
	switch {
	case t.Name != rendered.AdHoc && !state.ValidName(t.Name):
		problem = "the name of the task is neither a valid name nor that of an ad hoc command"
	case !validRun(t.Run):
		problem = "the run identifier has not its form"
	case t.Release != "" && !state.ValidRelease(t.Release):
		problem = "the release identifier has not its form"
	case t.Hash == "":
		problem = "the definition hash is empty"
	case t.Spec.Image == "":
		problem = "the image reference is empty"
	case len(t.Spec.Command) == 0:
		problem = "the command is empty"
	case t.Spec.RestartPolicy != engine.RestartNo:
		problem = "the restart policy is not no"
	case len(t.Spec.Ports) != 0:
		problem = "a task container publishes no port"
	case t.Spec.Security.Privileged || t.Spec.Security.PIDMode != "":
		problem = "a task container has none of the exceptions of a service"
	}
	for name := range t.Spec.Labels {
		if strings.HasPrefix(name, reservedLabels) {
			problem = "a label of the user lies in the reserved namespace " + reservedLabels
		}
	}
	if problem != "" {
		return &InputError{Field: "task", Problem: problem}
	}
	return nil
}

// containerName returns the name of the container of the run: project,
// environment, base service, the word task and the run identifier
// (design, section 9.1).
func (t Task) containerName() string {
	return strings.Join([]string{t.Namespace.Project(), t.Namespace.Environment(), t.Target.Name, "task", t.Run}, "-")
}

// spec returns the create request of the container of the run for an
// operation. The labels of starshift are each set explicitly and win
// over a label of the user (SEC-022).
func (t Task) spec(operation string) engine.ContainerSpec {
	spec := t.Spec
	spec.Name = t.containerName()
	spec.Labels = make(map[string]string, len(t.Spec.Labels)+8)
	for key, value := range t.Spec.Labels {
		spec.Labels[key] = value
	}
	for key, value := range t.selection() {
		spec.Labels[key] = value
	}
	if t.Release != "" {
		spec.Labels[LabelRelease] = t.Release
	}
	spec.Labels[LabelHash] = t.Hash
	spec.Labels[LabelOperation] = operation
	spec.Labels[LabelTask] = t.Name
	spec.Labels[LabelRun] = t.Run
	return spec
}

// tasksOf returns the labels by which every container of a project and
// environment is found.
func tasksOf(namespace state.Namespace) map[string]string {
	return map[string]string{LabelProject: namespace.Project(), LabelEnvironment: namespace.Environment()}
}

// TaskRun is one run of a task on one server: what StartTask started,
// what FindTask found, and how AwaitTask saw it end. It holds the values
// that the audit entries and the result of the command "run" need
// (TSK-010, TSK-030).
type TaskRun struct {
	// Target names the project and environment and the base service.
	Target
	// Task is the name of the task, or rendered.AdHoc, and Run the run
	// identifier.
	Task string
	Run  string
	// Server is the name of the server.
	Server string
	// ID and Name are the identifier and the name of the container. ID is
	// empty while no creation was answered.
	ID   string
	Name string
	// Image is the reference of the image, and Release the release of the
	// container, or empty.
	Image   string
	Release string
	// ImageLabels are the labels of the reserved namespace that the image
	// carries and that the container replaces (SEC-022).
	ImageLabels []string
	// Unseen holds the sources of bind mounts of which the account on the
	// server cannot see whether they exist or where they lead (DAT-028).
	Unseen []Unseen
	// Uncompared holds the sources of other containers that the check of
	// exclusive use compared as they are written (DAT-028).
	Uncompared []Uncompared
	// State is the state of the container as it was observed last.
	State TaskState
	// Outcome is the outcome of the task: audit.Started after StartTask,
	// then audit.Exited, audit.TimedOut, audit.Cancelled,
	// audit.FailedToStart or audit.Unknown. It is empty for a run that
	// FindTask found and that has not exited.
	Outcome audit.Outcome
	// ExitStatus is the exit status of the command, or nil unless the
	// outcome is audit.Exited.
	ExitStatus *int
	// Started is the time at which the start of the container was
	// answered, on the clock of the procedure. The time limit counts
	// from it. It is the zero time for a run that this invocation did not
	// start: its time limit counts from the begin of the wait.
	Started time.Time
	// StartedAt is the start time of the container as the Engine states
	// it, where FindTask read it.
	StartedAt time.Time
	// Finished is the time at which the end was observed, on the clock of
	// the procedure, or the zero time.
	Finished time.Time
	// Output holds the last lines of the log of the container, read after
	// its end and before its removal, as the Engine wrote them, with its
	// timestamps. A caller that follows the log has the whole output
	// already; Followed states that the followed log ran to its end.
	Output   []byte
	Followed bool
	// Cut is the error that ended the followed log before its end, or nil.
	Cut error
	// KeptLog is the file of the kept log tail of a container that was
	// stopped, as a path relative to the state directory, or empty.
	KeptLog string
	// Removed states that the container was removed, and Cleanup holds
	// the error of a removal that was not confirmed after the outcome was
	// read. Such a container is kept until the retention removes it.
	Removed bool
	Cleanup error
	// Retention is what the start of the run removed of earlier runs.
	Retention TaskRetention
}

// TaskRetention is what the retention of task containers did on a
// server.
type TaskRetention struct {
	// Removed are the names of the task containers that were removed, the
	// oldest first, and Failed the names of those whose removal the
	// Engine answered with an error. A container that runs is in neither
	// list.
	Removed []string
	Failed  []string
}

// StartTask creates the container of a run of a task and starts it once,
// under the lock that the caller holds (design, section 9.1, step 1). The
// caller releases the lock when StartTask has returned, and waits with
// AwaitTask. A caller that finds its lock lost then makes no further
// change and reports the outcome as not known
// (docs/spec/05-state-locking-and-recovery.md, STA-012).
//
// The returned run states how far the start came. Its outcome is
// audit.Started when the start was answered, audit.FailedToStart when no
// container of the run can run, and audit.Unknown otherwise. The error is
//
//   - an *exit.StructuredError of the class 4 for a refusal before a
//     container was created: an earlier run of the task runs, storage is
//     missing or in use, or the image cannot be pulled or carries a
//     reserved label that the container would inherit;
//   - an *exit.StructuredError with the code task.failed_to_start for a
//     creation or a start that the Engine answered with an error. The
//     container is removed (TSK-009);
//   - an *UnknownError when the connection or the lock was lost before
//     the creation was sent: no container of the run exists;
//   - an *exit.StructuredError with the code task.outcome_unknown when
//     the creation or the start stayed unanswered, or the lock was lost
//     between them. The container may exist and may run. It is kept, and
//     nothing starts it or removes it in this invocation (TSK-018).
//
// When a signal or the limit of the invocation ends the work with ctx
// before the container is started, nothing further is begun: no
// container is created, a pull is cancelled, and a container that was
// created is removed without a start. The outcome is audit.Cancelled, and
// the error has the code of the signal or of the limit. No request that
// was sent is cut off.
func (s *Server) StartTask(ctx context.Context, task Task) (TaskRun, error) {
	if err := task.validate(); err != nil {
		return TaskRun{}, err
	}
	halt := ctx
	ctx = context.WithoutCancel(ctx)
	r, err := s.begin(task.Target, task.Release)
	if err != nil {
		return TaskRun{}, err
	}
	out := TaskRun{
		Target:  task.Target,
		Task:    task.Name,
		Run:     task.Run,
		Server:  s.Name,
		Name:    task.containerName(),
		Image:   task.Spec.Image,
		Release: task.Release,
		State:   TaskNotFound,
		Outcome: audit.FailedToStart,
	}

	// The containers of the server are listed once. The check of
	// exclusive use needs those of every project (DAT-028).
	guarded := task.guarded()
	selection := tasksOf(task.Namespace)
	if len(guarded) > 0 {
		selection = nil
	}
	listed, err := r.list(ctx, selection)
	switch {
	case err == nil:
	case lostServer(err):
		return out, r.unknown(stepObserve, err)
	default:
		return out, r.notObserved(exit.Refused, err)
	}
	var tasks []engine.ContainerSummary
	for _, c := range listed {
		if _, isTask := c.Labels[LabelRun]; isTask && matches(c.Labels, tasksOf(task.Namespace)) {
			tasks = append(tasks, c)
		}
	}
	// An earlier run of a named task that still runs refuses the run
	// before anything is changed (TSK-019).
	if earlier, runs := runningTask(tasks, task); runs {
		return out, r.alreadyRunning(task.Name, earlier, "a further run of the task was refused")
	}
	if out.Unseen, out.Uncompared, err = r.storage(ctx, task, guarded, listed); err != nil {
		return out, err
	}
	// The finished task containers beyond the limit are removed at the
	// start of each run (TSK-017).
	out.Retention, err = r.retainTasks(ctx, tasks)
	if err != nil {
		return out, err
	}

	// The labels of the image are checked before a container is created
	// from it. An image that the server does not hold is pulled for this
	// (TSK-008).
	if err := r.taskImage(ctx, halt, task, &out); err != nil {
		return out, err
	}

	// The creation. From here on a container of the run may exist.
	spec := task.spec(s.Operation)
	for pulled := false; ; {
		if reason := halted(halt); reason != nil {
			out.Outcome = audit.Cancelled
			return out, r.taskHalted(taskWords(task.Name, task.Target.Name), reason, "no container was created")
		}
		if err := r.allowed(ctx, stepCreate); err != nil {
			return out, err
		}
		requestCtx, cancel := r.deadline(ctx)
		out.ID, err = s.Engine.ContainerCreate(requestCtx, spec)
		cancel()
		var noImage *engine.NoSuchImageError
		var unanswered *engine.NoAnswerError
		switch {
		case err == nil:
			out.State = TaskCreated
		case errors.As(err, &unanswered):
			// The connection was lost, or the deadline of the request
			// passed: the container may exist (F-514). It was not
			// started.
			out.Outcome = audit.Unknown
			return out, r.outcomeUnknown(out, fmt.Sprintf("the creation of the container %q stayed unanswered: %v", out.Name, err),
				"the container may exist in the state created; it was not started, and nothing starts it")
		case errors.As(err, &noImage) && !pulled:
			// The server does not hold the image: the digest is pulled,
			// and the creation is repeated once (TSK-008; rule R3, step
			// 2).
			pulled = true
			if err := r.pullTask(halt, task, &out); err != nil {
				return out, err
			}
			continue
		default:
			return out, r.failedToStart(task, fmt.Sprintf("the creation of the container %q failed: %v", out.Name, err), "no container was created")
		}
		break
	}

	if task.Agree != nil {
		if err := r.agreed(ctx, task, &out); err != nil {
			return out, err
		}
	}

	// The start, once, by the identifier of the create answer. A
	// container that is not started any more, because the work has ended,
	// is removed: the forced removal is the barrier of rule R2.
	if reason := halted(halt); reason != nil {
		out.Outcome = audit.Cancelled
		note := "the container was created and removed without a start"
		if _, err := r.clear(ctx, subject{id: out.ID, name: out.Name}); err != nil {
			note = fmt.Sprintf("the container %q was created and not started, and its removal was not confirmed: %v", out.Name, err)
		} else {
			out.State, out.Removed = TaskNotFound, true
		}
		return out, r.taskHalted(taskWords(task.Name, task.Target.Name), reason, note)
	}
	if err := r.allowed(ctx, stepStart); err != nil {
		out.Outcome = audit.Unknown
		return out, r.outcomeUnknown(out, err.Error(), fmt.Sprintf("the container %q exists in the state created; it was not started, and nothing starts it", out.Name))
	}
	requestCtx, cancel := r.deadline(ctx)
	err = s.Engine.ContainerStart(requestCtx, out.ID)
	cancel()
	var unanswered *engine.NoAnswerError
	switch {
	case err == nil:
		out.State, out.Outcome, out.Started = TaskRunning, audit.Started, s.Clock.Now()
		return out, nil
	case errors.As(err, &unanswered):
		// The start may still take effect (F-513). The outcome is not
		// known, never failed to start, and the container is neither
		// started again nor removed (TSK-018).
		out.Outcome = audit.Unknown
		return out, r.outcomeUnknown(out, fmt.Sprintf("the start of the container %q stayed unanswered: %v", out.Name, err),
			"the task may run, or its container may be left in the state created; nothing starts it again")
	}
	// The Engine answered the start with an error: the container is
	// removed (TSK-009). The forced removal is the barrier of rule R2.
	note := "the container was removed"
	if _, clearErr := r.clear(ctx, subject{id: out.ID, name: out.Name}); clearErr != nil {
		note = fmt.Sprintf("the removal of the container %q was not confirmed: %v; it was not started", out.Name, clearErr)
	} else {
		out.State, out.Removed = TaskNotFound, true
	}
	return out, r.failedToStart(task, fmt.Sprintf("the start of the container %q failed: %v", out.Name, err), note)
}

// LogCache is what a container states of the cache of its log.
type LogCache int

// The three answers.
const (
	// LogKept is a log that can be read.
	LogKept LogCache = iota
	// LogNotKept is a log that cannot be read: the settings of the engine
	// switch its cache off.
	LogNotKept
	// LogCacheUnknown is a container that could not be read.
	LogCacheUnknown
)

// LogRefusal holds the servers because of which a run starts no container.
type LogRefusal struct {
	// NotKept holds the servers whose engine keeps no cache.
	NotKept []string
	// Unknown holds the servers whose container could not be read.
	Unknown []string
}

// agreed reads whether the log of the new container can be read, and
// refuses the run where that of any server of the run cannot, or is not
// known to: its container is then removed without a start.
func (r *run) agreed(ctx context.Context, task Task, out *TaskRun) error {
	cache := LogKept
	var unread error
	if task.CachedLog {
		c, err := r.inspect(ctx, out.ID)
		// A value that is no boolean is refused by the engine at its start.
		off, _ := strconv.ParseBool(c.Logging.Options["cache-disabled"])
		switch {
		case err != nil:
			cache, unread = LogCacheUnknown, err
		case off:
			cache = LogNotKept
		}
	}
	refusal := task.Agree(cache)
	if len(refusal.NotKept) == 0 && len(refusal.Unknown) == 0 {
		return nil
	}
	note := "the container on " + r.server.Name + " was created and removed without a start"
	if _, err := r.clear(ctx, subject{id: out.ID, name: out.Name}); err != nil {
		note = fmt.Sprintf("the container %q on %s was created and not started, and its removal was not confirmed: %v", out.Name, r.server.Name, err)
	} else {
		out.State, out.Removed = TaskNotFound, true
	}
	if unread != nil {
		note += fmt.Sprintf("; its logging settings could not be read: %v", unread)
	}
	return unreadableCache(r.scope(), refusal, note)
}

// LogReading is how the log of a container with a logging driver is read.
type LogReading int

// The three ways (F-132, F-674).
const (
	// LogDirect is a driver that reads its own log.
	LogDirect LogReading = iota
	// LogCached is a driver whose log is read through the cache of the
	// engine, where the engine keeps one.
	LogCached
	// LogNever is the driver "none", which keeps no log.
	LogNever
)

// ReadingOf returns how the log of a container is read: with the driver of
// its service, or with the default driver of the engine where the service
// names none.
func ReadingOf(service, standard string) LogReading {
	driver := service
	if driver == "" {
		driver = standard
	}
	switch driver {
	case "local", "json-file", "journald":
		return LogDirect
	case "none":
		return LogNever
	}
	return LogCached
}

// UnreadableLog returns the refusal of a run on servers whose engine has
// the default driver "none", which keeps no log that could be shown
// (TSK-010).
func UnreadableLog(scope exit.Scope, servers []string) *exit.StructuredError {
	names := strings.Join(servers, ", ")
	return logRefused(scope, servers,
		"the service uses the default logging driver of the Docker Engine, which is none there and keeps no log",
		"no container was created",
		"or set the default logging driver of the Docker Engine (log-driver in /etc/docker/daemon.json) on "+names+" to one of them, and restart the engine")
}

// unreadableCache returns the refusal of a run on servers whose default
// driver could be read only through the cache of the engine.
func unreadableCache(scope exit.Scope, refusal LogRefusal, observed string) *exit.StructuredError {
	const driver = "the service uses the default logging driver of the Docker Engine, whose log can be read only through the cache of the engine"
	var causes []string
	if len(refusal.NotKept) > 0 {
		causes = append(causes, "the settings of the engine switch that cache off (cache-disabled=true) on "+strings.Join(refusal.NotKept, ", "))
	}
	if len(refusal.Unknown) > 0 {
		causes = append(causes, "whether the cache is on could not be read on "+strings.Join(refusal.Unknown, ", "))
	}
	change := "or repeat the command when the Docker Engine answers"
	if len(refusal.NotKept) > 0 {
		change = "or remove cache-disabled from log-opts in /etc/docker/daemon.json on " + strings.Join(refusal.NotKept, ", ") + ", and restart the engine"
	}
	return logRefused(scope, slices.Concat(refusal.NotKept, refusal.Unknown), driver+"; "+strings.Join(causes, "; "), observed, change)
}

func logRefused(scope exit.Scope, servers []string, cause, observed, change string) *exit.StructuredError {
	if scope.Server == "" && len(servers) == 1 {
		scope.Server = servers[0]
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TaskOutputUnreadable,
		Message:  "the output of a task of " + scope.Service + " cannot be read on " + strings.Join(servers, ", "),
		Scope:    scope,
		Cause:    cause,
		Observed: observed + "; no task was started",
		Next: []exit.Action{
			{Action: "set logging.driver of the service " + scope.Service + " to local, json-file or journald"},
			{Action: change},
		},
	}
}

// taskImage makes sure that the server holds the image of a task and that
// the container of the run inherits no reserved label from it (SEC-022).
// The reserved labels that the container replaces are noted in out.
func (r *run) taskImage(ctx, halt context.Context, task Task, out *TaskRun) error {
	if reason := halted(halt); reason != nil {
		out.Outcome = audit.Cancelled
		return r.taskHalted(taskWords(task.Name, task.Target.Name), reason, "no container was created")
	}
	image, held, err := r.server.ImageHeld(ctx, task.Spec.Image)
	if err == nil && !held {
		if err := r.pullTask(halt, task, out); err != nil {
			return err
		}
		image, held, err = r.server.ImageHeld(ctx, task.Spec.Image)
	}
	switch {
	case err != nil:
		return err
	case !held:
		return r.taskImageMissing(task, "the pull ended without an error, and the reference does not resolve on the server")
	}
	kind := TaskContainer
	if task.Release == "" {
		kind = StatefulTaskContainer
	}
	replaced, inherited := ReservedLabels(image, kind)
	if len(inherited) > 0 {
		return RefusedLabels(r.scope(), task.Spec.Image, inherited)
	}
	out.ImageLabels = replaced
	return nil
}

// pullTask pulls the image of a task by its digest.
func (r *run) pullTask(halt context.Context, task Task, out *TaskRun) error {
	err := r.pull(halt, task.Spec.Image)
	var failed *failure
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &failed):
		return err
	case failed.kind == failedHalted:
		out.Outcome = audit.Cancelled
		return r.taskHalted(taskWords(task.Name, task.Target.Name), failed.reason, failed.note)
	}
	return r.taskImageMissing(task, failed.text)
}

// taskImageMissing returns the refusal of a run whose image the server
// does not hold and cannot obtain.
func (r *run) taskImageMissing(task Task, cause string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TaskImageUnavailable,
		Message:  "the image of " + taskWords(task.Name, task.Target.Name) + " is not available on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    cause,
		Observed: "no container was created",
		Next:     []exit.Action{{Action: "make the image available to the server, then run the task again"}},
	}
}

// matches reports whether labels hold every wanted label with its value.
func matches(labels, wanted map[string]string) bool {
	for key, value := range wanted {
		if labels[key] != value {
			return false
		}
	}
	return true
}

// taskWords names a task and its base service in a message.
func taskWords(task, service string) string {
	if task == rendered.AdHoc {
		return "the ad hoc command based on " + service
	}
	return "the task " + task
}

// runningTask returns the run identifier of an earlier run of the named
// task whose container runs. The check does not apply to an ad hoc
// command, and AllowConcurrent skips it (TSK-019).
func runningTask(tasks []engine.ContainerSummary, task Task) (string, bool) {
	if task.Name == rendered.AdHoc || task.AllowConcurrent {
		return "", false
	}
	for _, c := range tasks {
		if c.Labels[LabelTask] == task.Name && (runs(c.State) || c.State == engine.StatePaused) {
			return c.Labels[LabelRun], true
		}
	}
	return "", false
}

// alreadyRunning returns the refusal for a task whose container runs.
func (r *run) alreadyRunning(task, earlier, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TaskAlreadyRunning,
		Message:  "the run " + earlier + " of " + taskWords(task, r.target.Name) + " is running on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    "the container of the run " + earlier + " runs",
		Observed: observed + "; nothing was changed",
		Next: []exit.Action{
			{Action: "wait for the earlier run", Command: "starshift run --wait " + earlier},
			{Action: "or end it", Command: "starshift run --cancel " + earlier},
			{Action: "or start a named task beside it with the option --allow-concurrent"},
		},
	}
}

// failedToStart returns the error of a container that could not be
// created or started. The message of the Engine is part of the cause.
func (r *run) failedToStart(task Task, cause, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TaskFailedToStart,
		Message:  "the container of " + taskWords(task.Name, task.Target.Name) + " could not be created or started on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    cause,
		Observed: observed + "; the command of the task did not run",
		Next:     []exit.Action{{Action: "correct the cause, then run the task again: every run is a new run"}},
	}
}

// taskHalted returns the error of a run that was not started, because a
// signal or the limit of the invocation ended the work. A signal gives
// the class of the signal.
func (r *run) taskHalted(task string, reason *ending.EndError, observed string) *exit.StructuredError {
	halted := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  "the run of " + task + " on " + r.server.Name + " was not started, because the limit of --timeout was reached",
		Scope:    r.scope(),
		Cause:    reason.Error(),
		Observed: observed + "; the command of the task did not run",
		Next:     []exit.Action{{Action: "run the task again: every run is a new run"}},
	}
	if reason.Signal != 0 {
		halted.Class, halted.Code = reason.Signal.Class(), exit.InterruptedSignal
		halted.Message = "the run of " + task + " on " + r.server.Name + " was not started, because a signal arrived"
	}
	return halted
}

// outcomeUnknown returns the error of a run whose outcome could not be
// read. It names the run identifier and the three forms that observe,
// await and end the run (TSK-018).
func (r *run) outcomeUnknown(run TaskRun, cause, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.TaskOutcomeUnknown,
		Message:  "the outcome of the run " + run.Run + " of " + taskWords(run.Task, run.Target.Name) + " on " + r.server.Name + " is not known",
		Scope:    r.scope(),
		Cause:    cause,
		Observed: observed,
		Next: []exit.Action{
			{Action: "read the state of the run", Command: "starshift run --status " + run.Run},
			{Action: "wait for the run", Command: "starshift run --wait " + run.Run},
			{Action: "or end the run", Command: "starshift run --cancel " + run.Run},
		},
	}
}

// guarded returns the mounts of the task that only one container may
// have mounted for writing: each volume and bind mount that is writable
// and not shared (DAT-028).
func (t Task) guarded() []engine.Mount {
	var guarded []engine.Mount
	for _, mount := range t.Mounts {
		storage := mount.Type == engine.MountVolume || mount.Type == engine.MountBind
		if storage && !mount.ReadOnly && !mount.Shared && mount.Source != "" {
			guarded = append(guarded, mount.Mount)
		}
	}
	return guarded
}

// storage makes the checks of the storage of a task before its container
// is created (TSK-009): every volume that the task mounts exists, because
// a run creates none, and so does the source of every bind mount
// (DAT-024, DAT-027), and no container that runs, is paused or
// restarts has storage mounted for writing that the task would write to
// as well (DAT-028). listed holds the containers of the whole server when
// guarded is not empty. It returns the sources of bind mounts that could
// not be checked completely, and those of other containers that were
// compared as they are written.
func (r *run) storage(ctx context.Context, task Task, guarded []engine.Mount, listed []engine.ContainerSummary) (unseen []Unseen, uncompared []Uncompared, err error) {
	var volumes []string
	for _, mount := range task.Mounts {
		if mount.Type == engine.MountVolume && mount.Source != "" {
			volumes = append(volumes, mount.Source)
		}
	}
	if len(volumes) > 0 {
		requestCtx, cancel := r.deadline(ctx)
		held, err := r.server.Engine.VolumeList(requestCtx, nil)
		cancel()
		switch {
		case err == nil:
		case lostServer(err):
			return nil, nil, r.unknown(stepObserve, err)
		default:
			return nil, nil, r.notObserved(exit.Refused, err)
		}
		for _, name := range volumes {
			if !slices.ContainsFunc(held, func(v engine.Volume) bool { return v.Name == name }) {
				return nil, nil, &exit.StructuredError{
					Class:    exit.Refused,
					Code:     exit.TaskStorageMissing,
					Message:  "a volume of " + taskWords(task.Name, task.Target.Name) + " does not exist on " + r.server.Name,
					Scope:    r.scope(),
					Cause:    fmt.Sprintf("the server holds no volume %q, and a run of a task creates none", name),
					Observed: "no container was created",
					Next: []exit.Action{
						{Action: "deploy the service that declares the volume, or create an external volume on the server"},
						{Action: "or run the task without its volumes, with the option --no-volumes"},
					},
				}
			}
		}
	}
	if unseen, err = r.sourcesOf(ctx, task.Mounts); err != nil {
		var missing *failure
		if errors.As(err, &missing) {
			return nil, nil, r.sourceMissing(missing, exit.Refused, "no container was created")
		}
		return nil, nil, err
	}
	used, uncompared, err := r.conflictOf(ctx, guarded, listed, nil)
	if err != nil || used == nil {
		return unseen, uncompared, err
	}
	return nil, nil, &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TaskMountInUse,
		Message:  "another container writes to storage of " + taskWords(task.Name, task.Target.Name),
		Scope:    r.scope(),
		Cause:    used.words("task"),
		Observed: "no container was created",
		Next: []exit.Action{
			{Action: "let the task mount the storage read-only, or leave it out with the option --no-volumes"},
			{Action: "or stop the other container"},
		},
	}
}

// retainTasks removes the task containers that were created and never
// started, which an interrupted run leaves, and those that have exited
// beyond the newest ones, the latter without force, which the Engine refuses for a container
// that runs (design, section 9.1, step 1; F-656). A removal takes the
// anonymous volumes of the container with it and no other volume
// (F-654). tasks holds the task containers of the project and
// environment, from a listing of this run (rule R1).
//
// The containers are ordered by their start time, which is what an
// inspection states of a container that has exited: the engine interface
// holds no time of the end. An error of the Engine does not stop the run
// of a task: the container is named in the result. The error is an
// *UnknownError when the connection or the lock was lost.
func (r *run) retainTasks(ctx context.Context, tasks []engine.ContainerSummary) (TaskRetention, error) {
	var done TaskRetention
	type finished struct {
		name    string
		id      string
		started time.Time
	}
	var exited []finished
	for _, c := range tasks {
		switch c.State {
		case engine.StateExited:
			exited = append(exited, finished{name: c.Name, id: c.ID})
		case engine.StateCreated:
			// An earlier run ended between the creation and the start, which
			// both happen under the lock that this run holds now. Nothing
			// starts such a container any more. The forced removal is the
			// barrier against a start that is still pending (rule R2).
			if err := r.allowed(ctx, stepRetain); err != nil {
				return done, err
			}
			var lost *UnknownError
			switch err := r.remove(ctx, subject{id: c.ID, name: c.Name}); {
			case err == nil:
				done.Removed = append(done.Removed, c.Name)
			case errors.As(err, &lost):
				return done, err
			default:
				done.Failed = append(done.Failed, c.Name)
			}
		}
	}
	if len(exited) <= keptTasks {
		return done, nil
	}
	ordered := make([]finished, 0, len(exited))
	for _, c := range exited {
		inspected, err := r.inspect(ctx, c.id)
		var missing *engine.NotFoundError
		switch {
		case err == nil && inspected.State == engine.StateExited:
			c.started = inspected.StartedAt
			ordered = append(ordered, c)
		case lostServer(err):
			return done, r.unknown(stepRetain, err)
		case err == nil, errors.As(err, &missing):
			// The container is gone, or it is no longer one that has
			// exited.
		default:
			done.Failed = append(done.Failed, c.name)
		}
	}
	// The newest first. Containers of one start time are ordered by
	// their names, so that the order is the same in every run.
	slices.SortFunc(ordered, func(a, b finished) int {
		if order := b.started.Compare(a.started); order != 0 {
			return order
		}
		return strings.Compare(b.name, a.name)
	})
	for i := len(ordered) - 1; i >= keptTasks; i-- {
		c := ordered[i]
		if err := r.allowed(ctx, stepRetain); err != nil {
			return done, err
		}
		requestCtx, cancel := r.deadline(ctx)
		err := r.server.Engine.ContainerRemove(requestCtx, c.id, engine.RemoveOptions{Volumes: true})
		cancel()
		var missing *engine.NotFoundError
		var conflict *engine.ConflictError
		switch {
		case err == nil, errors.As(err, &missing):
			done.Removed = append(done.Removed, c.name)
		case lostServer(err):
			return done, r.unknown(stepRetain, err)
		case errors.As(err, &conflict) && conflict.Reason == engine.ConflictRunning:
			// A container that runs is never removed.
		default:
			done.Failed = append(done.Failed, c.name)
		}
	}
	return done, nil
}

// RetainTasks removes the finished task containers of a project and
// environment beyond the retention limit, under the lock: what the start
// of each run does, for the finalise phase of a deployment (TSK-017;
// design, section 7.1). The error is an *UnknownError when the connection
// or the lock was lost, and an *exit.StructuredError when the containers
// could not be listed; the command that calls it decides what a failed
// retention means for its exit class.
func (s *Server) RetainTasks(ctx context.Context, namespace state.Namespace) (TaskRetention, error) {
	if err := s.complete(); err != nil {
		return TaskRetention{}, err
	}
	if !state.ValidName(namespace.Project()) || !state.ValidName(namespace.Environment()) {
		return TaskRetention{}, &InputError{Field: "namespace", Problem: "the project or the environment has no valid name"}
	}
	r := &run{server: s, target: Target{Namespace: namespace}}
	listed, err := r.list(ctx, tasksOf(namespace))
	switch {
	case err == nil:
	case lostServer(err):
		return TaskRetention{}, r.unknown(stepObserve, err)
	default:
		return TaskRetention{}, r.notObserved(exit.Failed, err)
	}
	var tasks []engine.ContainerSummary
	for _, c := range listed {
		if _, isTask := c.Labels[LabelRun]; isTask {
			tasks = append(tasks, c)
		}
	}
	return r.retainTasks(ctx, tasks)
}
