package operation

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// TaskRequest is what the command "run" is run from: one run of a named
// task, or of an ad hoc command, in a new container on each selected
// server (docs/spec/10-tasks-and-commands.md, TSK-005 to TSK-007).
type TaskRequest struct {
	// Operation is the operation identifier of the invocation, and Run the
	// run identifier, which is the same on every selected server (TSK-004).
	Operation string
	Run       string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory. Every setting of the task container comes
	// from them, and only the image from the server (TSK-009).
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the selected servers in the order of the inventory:
	// servers of the base service.
	Servers []inventory.Server
	// Task is the name of a task of the configuration. It is empty for an
	// ad hoc command, whose base service Service names.
	Task    string
	Service string
	// Arguments are the arguments of the command line after "--".
	Arguments []string
	// Release names the release whose image the task uses, as the option
	// --release gives it, or is empty (TSK-008).
	Release string
	// NoVolumes mounts no volume and no bind mount, and NoSecrets delivers
	// no secret (TSK-003).
	NoVolumes bool
	NoSecrets bool
	// Limit is the time limit that the option --timeout gives, or nil for
	// the limit of the task. Zero means no limit (TSK-011).
	Limit *time.Duration
	// Keep keeps the container after the exit status 0 (TSK-017), and
	// AllowConcurrent starts a named task although an earlier run of it
	// runs (TSK-019).
	Keep            bool
	AllowConcurrent bool
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift.
	Operator    string
	ToolVersion string
	// LockWait is the value of --lock-wait (STA-010).
	LockWait time.Duration
	// Reach reaches the servers.
	Reach Reach
	// Events takes the events of the run.
	Events Reporter
	// Clock is the time of the run. Nil means the clock of the system.
	Clock deploy.Clock
	// Credentials returns the credentials of a registry that a server is
	// asked to contact, for the pull of an image that the server does not
	// hold. Nil means that no request carries credentials.
	Credentials Credentials
	// Secrets resolves the secrets of the task containers. Nil is the
	// value of a command whose definitions name none.
	Secrets Secrets
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines
	// Output returns the streams that take the output of the task on a
	// server while it runs (TSK-010). Nil shows no output.
	Output func(server string) engine.Streams
	// Written is called once for each server whose run was waited for, when
	// the wait has ended. It writes what the streams of the server still
	// hold back, and returns the first error by which a part of the output
	// could not be written on the operator machine, or nil. A nil Written
	// means that the streams lose nothing.
	Written func(server string) error

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// TaskRun is the run of a task on one selected server, as the result of
// the command states it (TSK-010).
type TaskRun struct {
	// Server is the name of the server.
	Server string
	// Run is the run identifier, Task the name of the task, or empty for
	// an ad hoc command, and Service the base service.
	Run     string
	Task    string
	Service string
	// Image is the reference of the image, which names a digest, or empty
	// where it was not determined.
	Image string
	// Container is the name of the container, or empty where none was
	// created.
	Container string
	// Outcome is the outcome of the task: audit.Exited, audit.TimedOut,
	// audit.Cancelled, audit.FailedToStart or audit.Unknown. It is empty
	// for a run that was refused before a container was created.
	Outcome audit.Outcome
	// ExitStatus is the exit status of the command, or nil unless the
	// outcome is audit.Exited.
	ExitStatus *int
	// Started and Finished are the times at which the start of the
	// container was answered and at which its end was observed, on the
	// clock of the run, or the zero time.
	Started  time.Time
	Finished time.Time
	// Removed states that the container was removed, and KeptLog names the
	// file of the kept log tail of a container that was stopped.
	Removed bool
	KeptLog string
	// Followed states that the output of the task was handed over to its
	// end, and Tail holds the last lines of its log otherwise.
	Followed bool
	Tail     []byte
	// Err is the error of the run on the server, or nil.
	Err *exit.StructuredError
}

// TaskResult is the result of the command "run".
type TaskResult struct {
	// Operation is the operation identifier.
	Operation string
	// Runs holds one entry for each selected server, in the order of the
	// inventory.
	Runs []TaskRun
	// Class is the exit status of the command: the exit status of the
	// command of the task where one run was waited for and its command
	// ran to its end, and otherwise an exit class (TSK-012). Outcome is
	// the outcome of the command.
	Class   exit.Class
	Outcome output.Outcome
	// Errors holds every error that the run reported, in the order of
	// their report.
	Errors []*exit.StructuredError
}

// tasking is one run of Task.
type tasking struct {
	d       *deployment
	request TaskRequest
	// place states the base service and the time limit of the task.
	place definition.TaskPlace
	// runs holds the run of each site, in the order of the sites.
	runs []*TaskRun
	// tasks holds what the container of each site is created from, and
	// started the runs that StartTask returned.
	tasks   []deploy.Task
	started []deploy.TaskRun
	// refused states that the run ended before a lock was taken.
	refused bool
}

// Task runs a named task, or an ad hoc command, once on every selected
// server and returns its result (docs/spec/10-tasks-and-commands.md).
//
//   - It reaches and checks every selected server, as a deployment does,
//     reads which image the base service runs on each (TSK-008), renders
//     the definition of the task container from the configuration
//     (TSK-002, TSK-003), reports what each container will hold, and
//     resolves the secrets of the containers, all before a server is
//     changed (TSK-009, SCT-013).
//   - It takes the lock of the project and environment on every selected
//     server, or on none, appends the start entry to the audit log of
//     each (TSK-030), creates the container of the run on each server at
//     the same time and starts it once, and releases the locks: a task
//     that runs refuses no other operation.
//   - It hands the output of every task to the streams of the request
//     while the task runs, waits for its end within the time limit, stops
//     and removes a container at the limit and after a signal, and removes
//     one after the exit status 0 (TSK-010 to TSK-013, TSK-017).
//   - It appends the end entry to the audit log of every server whose log
//     has the start entry.
//
// A failure on one server does not end the run on the others (TSK-007).
// Nothing starts a container a second time, and nothing reports an end
// that was not observed (TSK-018, TSK-019). ctx is the context of the
// work of the invocation: a signal ends it, and the run then cancels its
// tasks.
func Task(ctx context.Context, request TaskRequest) TaskResult {
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: request.Effective,
			Inventory: request.Inventory,
			Scope:     inventory.Scope{Servers: request.Servers},
			Release:   planner.Release{Operator: request.Operator, ToolVersion: request.ToolVersion},
		},
		LockWait:    request.LockWait,
		Servers:     request.Reach,
		Events:      request.Events,
		Clock:       request.Clock,
		Credentials: request.Credentials,
		Secrets:     request.Secrets,
		Engines:     request.Engines,
		take:        request.take,
	})
	d.task = &request
	t := &tasking{d: d, request: request}
	for _, s := range d.sites {
		t.runs = append(t.runs, &TaskRun{Server: s.server.Name, Run: request.Run, Task: request.Task, Service: request.Service})
	}
	t.tasks, t.started = make([]deploy.Task, len(d.sites)), make([]deploy.TaskRun, len(d.sites))
	if err == nil && !deploy.ValidRun(request.Run) {
		err = &inputError{field: "run", problem: "the run identifier has not its form"}
	}
	if err == nil {
		t.place, err = definition.PlaceTask(request.Effective, request.Inventory, request.Task, request.Service)
	}
	if err != nil {
		d.fail(d.internal(err))
		return t.result(ctx)
	}
	d.services = []string{t.place.Service}
	for _, run := range t.runs {
		run.Service = t.place.Service
	}
	d.emit(output.OperationStarted{Servers: d.names(), Services: d.services})
	t.run(ctx)
	return t.end(ctx)
}

// run makes the steps of the run up to the end of every task.
func (t *tasking) run(ctx context.Context) {
	d := t.d
	if !t.prepare(ctx) {
		t.refused = true
		return
	}
	if !d.lock(ctx) {
		t.refused = true
		return
	}
	t.start(ctx)
	t.release(ctx)
	t.await(ctx)
}

// prepare makes everything that precedes the lock: it reaches and checks
// the servers, reads the image of the base service on each, renders the
// definitions, reports them and resolves their secrets. It changes
// nothing. A failure on any server refuses the run on every server.
func (t *tasking) prepare(ctx context.Context) bool {
	d := t.d
	d.begins(output.PhasePreflight)
	if !d.connect(ctx) {
		return d.ends(false)
	}
	bases := make([]deploy.TaskBase, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		base, err := s.reached.TaskBase(ctx, deploy.TaskBaseRequest{
			Target:   deploy.Target{Namespace: d.namespace, Name: t.place.Service},
			Stateful: t.place.Stateful,
			Release:  t.request.Release,
		})
		bases[slices.Index(d.sites, s)] = base
		return err
	})
	read := true
	for index, s := range d.sites {
		var lost *deploy.UnknownError
		switch err := errs[index]; {
		case err == nil:
			continue
		case d.stopped(ctx):
			return d.ends(false)
		case errors.As(err, &lost):
			d.fail(d.lostBefore(s.server.Name, err, output.PhasePreflight))
		default:
			d.fail(d.notObserved(s.server.Name, err))
		}
		read = false
	}
	if !read {
		return d.ends(false)
	}

	var names []string
	rendered := make([]definition.Task, len(d.sites))
	for index, s := range d.sites {
		base := bases[index]
		task, err := definition.BuildTask(definition.TaskRequest{
			Effective: t.request.Effective,
			Inventory: t.request.Inventory,
			Task:      t.request.Task,
			Service:   t.request.Service,
			Server:    s.server.Name,
			Arguments: t.request.Arguments,
			NoVolumes: t.request.NoVolumes,
			NoSecrets: t.request.NoSecrets,
			Image:     definition.Image{Reference: base.Image},
			Release:   definition.Release{ID: base.Release, Version: base.Version},
		})
		if err != nil {
			d.fail(t.notRendered(s.server.Name, err))
			return d.ends(false)
		}
		rendered[index] = task
		t.runs[index].Image = base.Image
		// The registry of the image is that of its reference: the
		// credentials that the configuration declares for it travel with a
		// pull, and those of no other registry do (IMG-031).
		d.sources[base.Image] = config.RegistryOf(base.Image)
		for _, held := range task.Secrets {
			s.secrets[held.Name] = true
			if !slices.Contains(names, held.Name) {
				names = append(names, held.Name)
			}
		}
		// The summary of what the container will hold precedes its
		// creation (TSK-003, TSK-006, TSK-008).
		d.emit(output.Notice{Place: output.Place{Phase: output.PhasePreflight, Server: s.server.Name}, Text: t.summary(s.server.Name, base, task)})
		if base.Hash != "" && base.Hash != task.BaseHash {
			d.emit(output.Warned{
				Place:   output.Place{Phase: output.PhasePreflight, Server: s.server.Name, Service: t.place.Service},
				Code:    warningLocalDefinition,
				Message: "the definition of " + t.place.Service + " in the configuration differs from the one that is deployed on " + s.server.Name + ": the task uses the local definition",
			})
		}
	}
	if !t.readable(rendered) {
		return d.ends(false)
	}
	// The credentials of a registry that a server may have to contact for
	// a pull, and the secrets of the containers, are resolved before the
	// first change (SCT-013).
	for index := range d.sites {
		if registry := d.sourceOf(bases[index].Image); registry != "" {
			if _, usable := d.credentials(ctx, registry); !usable {
				return d.ends(false)
			}
		}
	}
	if !t.resolve(ctx, names) {
		return d.ends(false)
	}
	for index, s := range d.sites {
		task, err := deploy.TaskWith(rendered[index], t.request.Run, d.secretsOf(s))
		if err != nil {
			d.fail(d.internal(err))
			return d.ends(false)
		}
		task.AllowConcurrent = t.request.AllowConcurrent
		task.CachedLog = deploy.ReadingOf(task.Spec.Logging.Driver, s.observed.Info.LoggingDriver) == deploy.LogCached
		t.tasks[index] = task
	}
	return d.ends(!d.stopped(ctx))
}

// warningLocalDefinition is the code of the warning that a task uses the
// definition of the configuration, which differs from the deployed one
// (TSK-009).
const warningLocalDefinition output.WarningCode = "task.local_definition"

// readable refuses a run whose output cannot be read on a selected server,
// before a container is created on any (TSK-010). The error names every
// such server. Only the driver "none" is known here: whether the engine
// caches the log of a driver that cannot be read itself is read from the
// new container (F-2006).
func (t *tasking) readable(tasks []definition.Task) bool {
	d := t.d
	var servers []string
	for index, s := range d.sites {
		driver := tasks[index].Definition.Logging.Driver
		if driver == definition.DriverEngineDefault {
			driver = ""
		}
		if deploy.ReadingOf(driver, s.observed.Info.LoggingDriver) == deploy.LogNever {
			servers = append(servers, s.server.Name)
		}
	}
	if len(servers) == 0 {
		return true
	}
	scope := exit.Scope{Service: t.place.Service, Operation: d.request.Operation, Phase: string(output.PhasePreflight)}
	d.fail(deploy.UnreadableLog(scope, servers))
	return false
}

// resolve resolves the secrets of the task containers, once, and checks
// that each value can reach a container through its environment.
func (t *tasking) resolve(ctx context.Context, names []string) bool {
	d := t.d
	if len(names) == 0 {
		return true
	}
	if d.request.Secrets == nil {
		d.fail(d.internal(&inputError{field: "secrets", problem: "the task names secrets, and nothing resolves them"}))
		return false
	}
	slices.Sort(names)
	if failures := d.request.Secrets.Resolve(ctx, names); len(failures) > 0 {
		if d.stopped(ctx) {
			return false
		}
		for _, failure := range failures {
			reported := *failure
			reported.Scope.Phase = string(output.PhasePreflight)
			d.fail(&reported)
		}
		return false
	}
	usable := true
	for _, name := range names {
		value, resolved := d.request.Secrets.Value(name)
		if resolved && value != nil && deliverable(value) {
			continue
		}
		usable = false
		d.fail(&exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SecretNotDeliverable,
			Message:  "the secret " + name + " cannot be delivered as an environment variable",
			Scope:    exit.Scope{Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
			Cause:    "a value that reaches a container through its environment is valid UTF-8, holds no NUL byte and has at most 64 KiB",
			Observed: "no container was created",
			Next:     []exit.Action{{Action: "give the secret a value that an environment variable can hold, or run the task without its secrets, with the option --no-secrets"}},
		})
	}
	return usable
}

// notRendered returns the refusal of a task whose definition cannot be
// rendered: a part of it that this version does not hold yet, or a value
// that the configuration does not hold.
func (t *tasking) notRendered(server string, err error) *exit.StructuredError {
	d := t.d
	var unsupported *definition.UnsupportedError
	if errors.As(err, &unsupported) {
		holder := "the service " + unsupported.Service
		if unsupported.Task != "" {
			holder = "the task " + unsupported.Task
		}
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.RunNotBuilt,
			Message:  "the run needs what this version of starshift does not hold yet",
			Scope:    exit.Scope{Server: server, Service: unsupported.Service, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
			Cause:    holder + " uses the key " + unsupported.Key + " (" + unsupported.Requirement + ")",
			Observed: "no container was created, and nothing was changed",
			Next:     []exit.Action{{Action: "run the task without what the cause names, for example with the option --no-secrets, or use a later version of starshift"}},
		}
	}
	return d.internal(err)
}

// summary states what the container of a run will hold on a server,
// before it is created (TSK-003): the server, the image by its digest,
// the mounts with their access and the names of the secrets, never a
// value. A mount and a secret that the base service does not have are
// marked as granted.
func (t *tasking) summary(server string, base deploy.TaskBase, task definition.Task) string {
	subject := "ad hoc command based on " + t.place.Service
	if t.request.Task != "" {
		subject = "task " + t.request.Task + " based on " + t.place.Service
	}
	var b strings.Builder
	b.WriteString("Run " + t.request.Run + " of the " + subject + " on " + server + "\n")
	b.WriteString("  image:   " + base.Image)
	switch {
	case base.Release != "" && t.request.Release != "":
		b.WriteString(" (release " + base.Release + ", named with --release)")
	case base.Release != "":
		b.WriteString(" (release " + base.Release + ")")
	}
	b.WriteString("\n")
	granted := func(is bool) string {
		if !is {
			return ""
		}
		if t.request.Task != "" {
			return ", granted by the task"
		}
		return ", granted by the command line"
	}
	if len(task.Mounts) == 0 {
		b.WriteString("  mounts:  none\n")
	}
	for _, mount := range task.Mounts {
		access := "read-write"
		if mount.ReadOnly {
			access = "read-only"
		}
		b.WriteString("  mount:   " + mount.Type + " " + mount.Source + " at " + mount.Target + " (" + access + granted(mount.Granted) + ")\n")
	}
	if len(task.Secrets) == 0 {
		b.WriteString("  secrets: none\n")
	}
	for _, held := range task.Secrets {
		b.WriteString("  secret:  " + held.Name + granted(held.Granted) + "\n")
	}
	limit := "none"
	if wait := t.limit(); wait > 0 {
		limit = duration.Format(wait)
	}
	b.WriteString("  time limit: " + limit)
	return b.String()
}

// limit returns the time limit of the run: that of the option --timeout,
// otherwise that of the task. Zero means no limit (TSK-011).
func (t *tasking) limit() time.Duration {
	if t.request.Limit != nil {
		return *t.request.Limit
	}
	return t.place.Timeout
}

// stepStartTask is the step that creates the container of a run and
// starts it.
const stepStartTask output.Step = "start_task"

// start creates the container of the run on every server at the same
// time and starts it once, under the lock (TSK-004, TSK-007). A server on
// which the lock was lost after the start was answered is left alone: the
// run neither waits for its task nor ends it (TSK-009).
func (t *tasking) start(ctx context.Context) {
	d := t.d
	d.begins(output.PhaseRollout)
	place := func(s *site) output.Place { return output.Place{Phase: output.PhaseRollout, Server: s.server.Name} }
	for _, s := range d.sites {
		d.emit(output.StepStarted{Place: place(s), Step: stepStartTask})
	}
	var readings *agreement
	if slices.ContainsFunc(t.tasks, func(task deploy.Task) bool { return task.CachedLog }) {
		readings = newAgreement(len(d.sites))
	}
	errs := each(d.sites, func(s *site) error {
		index := slices.Index(d.sites, s)
		task := t.tasks[index]
		if readings != nil {
			// A server whose run ends before its container was read keeps
			// no other one waiting.
			state := readings.server(s.server.Name)
			defer state(deploy.LogKept)
			task.Agree = func(cache deploy.LogCache) deploy.LogRefusal {
				state(cache)
				return readings.wait()
			}
		}
		started, err := s.reached.StartTask(ctx, task)
		t.started[index] = started
		if err == nil {
			// The lock is checked once more before it is released: a lock
			// that was lost meanwhile ends the work of the run on the
			// server (STA-012).
			if lost := s.guard.Check(context.WithoutCancel(ctx)); lost != nil {
				t.started[index].Outcome = audit.Unknown
				return t.unknown(s.server.Name, started, "the lock on "+s.server.Name+" was lost after the start of the container was answered: "+lost.Error(),
					"the task runs on the server; starshift neither waits for it nor ends it at its time limit")
			}
		}
		return err
	})
	done := true
	for index, s := range d.sites {
		d.emit(output.StepFinished{Place: place(s), Step: stepStartTask, State: stateOf(errs[index])})
		t.note(index, t.started[index])
		if labels := t.started[index].ImageLabels; len(labels) > 0 {
			d.emit(replacedLabels(place(s), t.started[index].Image, labels))
		}
		d.unseen(output.Place{Phase: output.PhaseRollout, Server: s.server.Name, Service: t.place.Service}, t.started[index].Unseen, t.started[index].Uncompared)
		if errs[index] == nil {
			continue
		}
		done = false
		t.failed(index, s, errs[index])
	}
	d.ends(done)
}

// agreement holds the start of every container of a run back until the log
// of each was read: none is started where one cannot be read (TSK-010).
type agreement struct {
	mu      sync.Mutex
	open    int
	refusal deploy.LogRefusal
	all     chan struct{}
}

func newAgreement(servers int) *agreement {
	return &agreement{open: servers, all: make(chan struct{})}
}

// server returns the function that notes the answer of a server. Only its
// first call counts.
func (a *agreement) server(name string) func(deploy.LogCache) {
	stated := false
	return func(cache deploy.LogCache) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if stated {
			return
		}
		stated = true
		switch cache {
		case deploy.LogKept:
		case deploy.LogNotKept:
			a.refusal.NotKept = append(a.refusal.NotKept, name)
		case deploy.LogCacheUnknown:
			a.refusal.Unknown = append(a.refusal.Unknown, name)
		}
		if a.open--; a.open == 0 {
			slices.Sort(a.refusal.NotKept)
			slices.Sort(a.refusal.Unknown)
			close(a.all)
		}
	}
}

// wait returns the servers that refuse the run, when every server has
// answered.
func (a *agreement) wait() deploy.LogRefusal {
	<-a.all
	return a.refusal
}

// note takes the values of a run of a server into its entry of the
// result.
func (t *tasking) note(index int, run deploy.TaskRun) {
	entry := t.runs[index]
	entry.Outcome, entry.ExitStatus = run.Outcome, run.ExitStatus
	entry.Started, entry.Finished = run.Started, run.Finished
	entry.Removed, entry.KeptLog = run.Removed, run.KeptLog
	entry.Followed, entry.Tail = run.Followed, run.Output
	if run.ID != "" {
		entry.Container = run.Name
	}
	if run.Image != "" {
		entry.Image = run.Image
	}
}

// failed reports the error of the run of a server and keeps it in the
// entry of the server.
func (t *tasking) failed(index int, s *site, err error) {
	d := t.d
	var reported *exit.StructuredError
	var lost *deploy.UnknownError
	switch {
	case errors.As(err, &reported):
		failure := *reported
		if failure.Scope.Operation == "" {
			failure.Scope.Operation = d.request.Operation
		}
		reported = &failure
	case errors.As(err, &lost):
		// The connection or the lock was lost before the creation was
		// sent: no container of the run exists on the server.
		reported = d.lost(s.server.Name, lost, exit.Refused, "no container of the run was created on the server")
	default:
		reported = d.internal(err)
	}
	t.runs[index].Err = reported
	if reported.Class == exit.Refused {
		// The run was refused before a container was created: it has no
		// outcome of a task (TSK-010).
		t.runs[index].Outcome = ""
	}
	d.fail(reported)
}

// unknown returns the error of a run whose outcome is not known, with the
// forms of the command that observe, await and end it (TSK-018).
func (t *tasking) unknown(server string, run deploy.TaskRun, cause, observed string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.TaskOutcomeUnknown,
		Message:  "the outcome of the run " + run.Run + " on " + server + " is not known",
		Scope:    exit.Scope{Server: server, Service: t.place.Service, Operation: t.d.request.Operation},
		Cause:    cause,
		Observed: observed,
		Next: []exit.Action{
			{Action: "read the state of the run", Command: "starshift run --status " + run.Run},
			{Action: "wait for the run", Command: "starshift run --wait " + run.Run},
			{Action: "or end the run", Command: "starshift run --cancel " + run.Run},
		},
	}
}

// release releases the locks when the containers were started: a task
// that runs refuses no other operation (TSK-009). A lock that is not
// released in an orderly way becomes free by itself and is a warning.
func (t *tasking) release(ctx context.Context) {
	d := t.d
	d.begins(output.PhaseFinalise)
	for _, s := range d.sites {
		d.emit(output.StepStarted{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock})
	}
	failures := d.release(context.WithoutCancel(ctx))
	for _, s := range d.sites {
		finished := output.StepFinished{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock, State: output.StateDone}
		if failure := failures[s.server.Name]; failure != nil {
			finished.State = output.StateFailed
			d.emit(finished)
			d.emit(output.Warned{
				Place:   output.Place{Phase: output.PhaseFinalise, Server: s.server.Name},
				Code:    warningLockRelease,
				Message: failure.Error() + "; the lock becomes free by itself",
			})
			continue
		}
		d.emit(finished)
	}
	d.endHold(nil)
	d.set = nil
	d.ends(len(failures) == 0)
}

// await waits for the end of every task that was started, the servers at
// the same time and without the lock, and hands the output of each to
// the streams of the request (TSK-010 to TSK-013).
func (t *tasking) await(ctx context.Context) {
	d := t.d
	var waited []*site
	for index, s := range d.sites {
		if t.runs[index].Err == nil && t.started[index].Outcome == audit.Started {
			waited = append(waited, s)
		}
	}
	runs, lost := make([]deploy.TaskRun, len(d.sites)), make([][]lostPart, len(d.sites))
	errs := each(waited, func(s *site) error {
		index := slices.Index(d.sites, s)
		root := s.link.Root
		if root == "" {
			root = state.Dir
		}
		wait := deploy.TaskWait{Limit: t.limit(), Keep: t.request.Keep, Tails: script.Tails{Runner: s.link.Runner, Root: root}}
		if t.request.Output != nil {
			wait.Output = t.request.Output(s.server.Name)
		}
		written := func() error { return nil }
		if t.request.Written != nil {
			written = sync.OnceValue(func() error { return t.request.Written(s.server.Name) })
		}
		wait.Written = written
		run, err := s.reached.AwaitTask(ctx, t.started[index], wait)
		runs[index] = run
		lost[index] = lostOutput(written, run.Outcome, run.Cut)
		return err
	})
	for at, s := range waited {
		index := slices.Index(d.sites, s)
		t.note(index, runs[index])
		if errs[at] != nil {
			t.failed(index, s, errs[at])
		}
		d.warnOfOutput(output.Place{Server: s.server.Name, Service: t.place.Service}, lost[index])
		if run := t.runs[index]; len(lost[index]) > 0 && run.succeeded() {
			t.failedBeside(run, t.keptOutput(run, outputCut(t.scope(run), run.named(), lost[index])))
		}
		if cleanup := runs[index].Cleanup; cleanup != nil {
			d.emit(output.Warned{
				Place:   output.Place{Server: s.server.Name, Service: t.place.Service},
				Code:    warningTaskKept,
				Message: "the container " + runs[index].Name + " of the run was not removed: " + cleanup.Error() + "; it is kept until a later run removes it",
			})
		}
	}
}

// keptOutput names the container that holds the output of a run of which a
// part is missing, and the command that reads it on the server.
func (t *tasking) keptOutput(run *TaskRun, failure *exit.StructuredError) *exit.StructuredError {
	failure.Observed += fmt.Sprintf("; the container %q is kept on %s, and its log holds what its logging driver kept of the output", run.Container, run.Server)
	failure.Next = append([]exit.Action{{Action: "read the output on the server " + run.Server, Command: "docker container logs " + run.Container}}, failure.Next...)
	return failure
}

// warningTaskKept is the code of the warning that the container of a run
// whose outcome was read could not be removed.
const warningTaskKept output.WarningCode = "task.container_kept"

// end appends the end entries of the audit log, releases a lock that is
// still held, and returns the result.
func (t *tasking) end(ctx context.Context) TaskResult {
	d := t.d
	work := context.WithoutCancel(ctx)
	if d.set != nil {
		// The run ended under its lock, before a container was started.
		t.release(ctx)
	}
	// The entries name the error of a run that was refused, which the result
	// states where a signal ended the work.
	t.result(ctx)
	now := d.clock.Now()
	var audited []*site
	for _, s := range d.sites {
		if s.audited {
			audited = append(audited, s)
		}
	}
	for at, err := range each(audited, func(s *site) error {
		run := t.runs[slices.Index(d.sites, s)]
		entry := audit.Result{Outcome: run.Outcome, ExitClass: t.classOf(run), Duration: max(now.Sub(s.began), 0), ExitStatus: run.ExitStatus}
		if entry.Outcome == "" {
			// The run was refused under the lock, before a container was
			// created: no container of it could run.
			entry.Outcome = audit.FailedToStart
		}
		switch {
		case run.Err != nil:
			entry.Error = run.Err.Code
		case run.Outcome == "" && d.first != nil:
			entry.Error = d.first.Code
		}
		return audit.End(work, d.auditLog(s), d.entry(""), entry)
	}) {
		if err != nil {
			d.emit(output.Warned{
				Place:   output.Place{Server: audited[at].server.Name},
				Code:    warningEndEntry,
				Message: "the end entry could not be appended to the audit log of " + audited[at].server.Name + ": " + err.Error(),
			})
			if run := t.runs[slices.Index(d.sites, audited[at])]; run.succeeded() && failsWithoutEnd(err, exit.Success) {
				t.failedBeside(run, endMissing(t.scope(run), run.named(), err))
			}
		}
	}
	return t.result(ctx)
}

// succeeded reports whether the command of the run ended with the status
// 0. A failure of starshift beside it then gives the exit class (TSK-012).
func (r *TaskRun) succeeded() bool {
	return r.Outcome == audit.Exited && r.ExitStatus != nil && *r.ExitStatus == 0
}

// named names the run in a message.
func (r *TaskRun) named() string { return "the run " + r.Run + " on " + r.Server }

// scope returns the scope of an error of the run of a server.
func (t *tasking) scope(run *TaskRun) exit.Scope {
	return exit.Scope{Server: run.Server, Service: t.place.Service, Operation: t.d.request.Operation}
}

// failedBeside reports a failure of starshift beside a command that ended
// with the status 0. The run keeps the first one.
func (t *tasking) failedBeside(run *TaskRun, failure *exit.StructuredError) {
	if run.Err == nil {
		run.Err = failure
	}
	t.d.fail(failure)
}

// classOf returns the exit class of the run of one server on its own: the
// exit status of its command where it ran to its end, and otherwise the
// class of its outcome (TSK-012).
func (t *tasking) classOf(run *TaskRun) exit.Class {
	switch {
	case run.Err != nil:
		return run.Err.Class
	case run.Outcome == audit.Exited && run.ExitStatus != nil:
		return exit.Class(*run.ExitStatus)
	case run.Outcome == audit.Cancelled:
		if t.d.halt != nil && t.d.halt.Signal != 0 {
			return t.d.halt.Signal.Class()
		}
		return exit.Failed
	case run.Outcome == audit.Unknown:
		return exit.Partial
	case t.d.first != nil:
		return t.d.first.Class
	}
	return exit.Failed
}

// result returns the result of the run, with the exit status of the
// command by the table of TSK-012.
func (t *tasking) result(ctx context.Context) TaskResult {
	d := t.d
	// A signal that ended the work of the invocation is the reason of
	// every task that was cancelled.
	d.stopped(ctx)
	result := TaskResult{Operation: d.request.Operation, Errors: d.errors}
	for _, run := range t.runs {
		result.Runs = append(result.Runs, *run)
	}
	cancelled, unknown, failed, exited, refusedRuns := false, false, false, 0, 0
	for _, run := range t.runs {
		switch {
		case run.Outcome == audit.Unknown:
			unknown = true
		case run.Outcome == audit.Cancelled:
			cancelled = true
		case run.succeeded() && run.Err == nil:
			exited++
		case run.Outcome == audit.Exited, run.Outcome == audit.TimedOut, run.Outcome == audit.FailedToStart:
			failed = true
		default:
			refusedRuns++
		}
	}
	signal := stop.Signal(0)
	if d.halt != nil {
		signal = d.halt.Signal
	}
	switch {
	case unknown:
		// An outcome that is not known outweighs every other one.
		result.Class, result.Outcome = exit.Partial, output.OutcomeUnknown
	case signal != 0 && (cancelled || t.refused || refusedRuns > 0):
		result.Class, result.Outcome = signal.Class(), output.OutcomeInterrupted
		if !t.reported(exit.InterruptedSignal) {
			d.fail(t.interrupted(signal))
			result.Errors = d.errors
		}
	case len(t.runs) == 1 && t.runs[0].Outcome == audit.Exited && t.runs[0].ExitStatus != nil && t.runs[0].Err == nil:
		// One run that was waited for: the exit status of its command,
		// unchanged.
		result.Class, result.Outcome = exit.Class(*t.runs[0].ExitStatus), output.OutcomeExited
	case exited == len(t.runs) && len(t.runs) > 0:
		result.Class, result.Outcome = exit.Success, output.OutcomeSucceeded
	case failed || exited > 0 || cancelled:
		result.Class, result.Outcome = exit.Failed, output.OutcomeFailed
	default:
		// No container was created on any server.
		result.Class = exit.Refused
		if d.first != nil {
			result.Class = d.first.Class
		}
		result.Outcome = outcomeOf(result.Class, nil, false)
	}
	return result
}

// reported reports whether an error with the code was reported.
func (t *tasking) reported(code exit.Code) bool {
	return slices.ContainsFunc(t.d.errors, func(e *exit.StructuredError) bool { return e.Code == code })
}

// interrupted returns the error of a run that a signal ended: its tasks
// were cancelled, or it ended before a container was started.
func (t *tasking) interrupted(signal stop.Signal) *exit.StructuredError {
	var cancelled []string
	for _, run := range t.runs {
		if run.Outcome == audit.Cancelled {
			cancelled = append(cancelled, run.Server)
		}
	}
	observed := "no container of the run was started"
	if len(cancelled) > 0 {
		observed = "the task was stopped and its container removed on " + strings.Join(cancelled, ", ") + "; the work of the task may be half done"
	}
	return &exit.StructuredError{
		Class:    signal.Class(),
		Code:     exit.InterruptedSignal,
		Message:  "the run " + t.request.Run + " was cancelled, because a signal arrived",
		Scope:    exit.Scope{Operation: t.d.request.Operation},
		Cause:    t.d.halt.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: "run the task again where its work is to be done: every run is a new run"}},
	}
}

// Line returns the final line of the run of a server: the run
// identifier, the server, the outcome and the duration (TSK-010).
func (r TaskRun) Line() string {
	text := "run " + r.Run + " on " + r.Server + ": "
	switch {
	case r.Outcome == audit.Exited && r.ExitStatus != nil:
		text += "exited with status " + strconv.Itoa(*r.ExitStatus)
	case r.Outcome == audit.TimedOut:
		text += "timed out"
	case r.Outcome == audit.Cancelled:
		text += "cancelled"
	case r.Outcome == audit.Unknown:
		text += "outcome unknown"
	case r.Err != nil && r.Outcome == audit.FailedToStart:
		text += "failed to start: " + r.Err.Message
	case r.Err != nil:
		text += "not started: " + r.Err.Message
	default:
		text += "not started"
	}
	if !r.Started.IsZero() && !r.Finished.IsZero() {
		text += " after " + duration.Format(r.Finished.Sub(r.Started).Round(time.Second))
	}
	return text
}
