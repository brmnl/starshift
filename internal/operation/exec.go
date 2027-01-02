package operation

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/stop"
)

// ExecRequest is what the command "exec" is run from: a command in the
// current container of a service on one server
// (docs/spec/10-tasks-and-commands.md, TSK-021, TSK-022).
type ExecRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Service is the name of the service, and Server the server whose
	// container the command runs in.
	Service string
	Server  inventory.Server
	// Arguments are the command and its arguments, as the command line
	// gives them after "--".
	Arguments []string
	// User and WorkingDir are the values of --user and --workdir, or
	// empty for those of the container (TSK-024).
	User       string
	WorkingDir string
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift.
	Operator    string
	ToolVersion string
	// Reach reaches the server.
	Reach Reach
	// Events takes the events of the command.
	Events Reporter
	// Clock is the time of the command. Nil means the clock of the system.
	Clock deploy.Clock
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines
	// Streams takes the output of the command, and gives its standard
	// input where the command has one.
	Streams engine.Streams
	// Written is called once when the command has ended. It writes what
	// the streams still hold back, and returns the first error by which a
	// part of the output could not be written on the operator machine, or
	// nil. A nil Written means that the streams lose nothing.
	Written func() error
}

// ExecResult is the result of the command "exec".
type ExecResult struct {
	// Operation is the operation identifier.
	Operation string
	// Service and Server name the service and the server, and Container
	// the container, or are empty where none was found running.
	Service   string
	Server    string
	Container string
	// Run states how the command ended.
	Run deploy.ExecRun
	// Class is the exit status of the command "exec": that of the command
	// in the container where it ran to its end, and otherwise an exit
	// class (TSK-021). A command that ended with the status 0 has the
	// class 1 where a part of its input or its output was lost, or the end
	// entry of the audit log is missing. Outcome is its outcome.
	Class   exit.Class
	Outcome output.Outcome
	// Errors holds every error that was reported, in the order of their
	// report.
	Errors []*exit.StructuredError
}

// Exec runs a command in the current container of a service on one server
// and returns its result (docs/spec/10-tasks-and-commands.md, section 4).
//
//   - It reaches and checks the server, as a deployment does, and reads the
//     state of the service. A service that is not running there is refused
//     with its state, and nothing was changed.
//   - It appends the start entry to the audit log of the server, runs the
//     command, hands its output to the streams of the request while it
//     runs, and appends the end entry. No entry holds the command
//     (TSK-030).
//
// It takes no lock: it works while another operation holds it and while a
// freeze is set, and it delays no deployment (TSK-025). It runs no hook
// point (TSK-029), and nothing runs the command a second time (TSK-026).
func Exec(ctx context.Context, request ExecRequest) ExecResult {
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: request.Effective,
			Inventory: request.Inventory,
			Scope:     inventory.Scope{Servers: []inventory.Server{request.Server}},
			Release:   planner.Release{Operator: request.Operator, ToolVersion: request.ToolVersion},
		},
		Servers: request.Reach,
		Events:  request.Events,
		Clock:   request.Clock,
		Engines: request.Engines,
	})
	d.exec = &request
	d.services = []string{request.Service}
	e := &executing{d: d, request: request, run: deploy.ExecRun{Outcome: audit.NotStarted}}
	if err != nil {
		d.fail(d.internal(err))
		return e.result(ctx)
	}
	d.emit(output.OperationStarted{Servers: d.names(), Services: d.services})
	e.execute(ctx)
	return e.result(ctx)
}

// executing is one run of Exec.
type executing struct {
	d       *deployment
	request ExecRequest
	// container is the container of the command, once it was found.
	container deploy.Held
	run       deploy.ExecRun
}

// stepExec is the step that runs a command in a container.
const stepExec output.Step = "exec"

// execute makes the steps of the command.
func (e *executing) execute(ctx context.Context) {
	d := e.d
	d.begins(output.PhasePreflight)
	if !d.ends(d.connect(ctx) && e.find(ctx) && !d.stopped(ctx)) {
		return
	}
	s := d.sites[0]
	d.begins(output.PhaseRollout)
	// The entries do not end with the context of the invocation: an append
	// that has begun is finished (STA-025).
	work := context.WithoutCancel(ctx)
	s.began = d.clock.Now()
	if err := audit.Start(work, d.auditLog(s), d.entry("")); err != nil {
		failure := d.startNotAppended(s.server.Name, err)
		failure.Scope.Phase = string(d.phase)
		failure.Observed = "the command was not started, and nothing was changed"
		d.fail(failure)
		d.ends(false)
		return
	}
	place := output.Place{Phase: d.phase, Server: s.server.Name, Service: e.request.Service}
	d.emit(output.StepStarted{Place: place, Step: stepExec})
	streams := e.request.Streams
	input := &notedInput{from: streams.Stdin}
	if streams.Stdin != nil {
		streams.Stdin = input
	}
	run, err := s.reached.Exec(ctx, deploy.ExecRequest{
		Target:     deploy.Target{Namespace: d.namespace, Name: e.request.Service},
		Container:  e.container,
		Command:    e.request.Arguments,
		User:       e.request.User,
		WorkingDir: e.request.WorkingDir,
		Streams:    streams,
	})
	e.run = run
	lost := lostOutput(e.request.Written, run.Outcome, run.Cut)
	d.emit(output.StepFinished{Place: place, Step: stepExec, State: stateOf(err)})
	cut := input.failure()
	if cut != nil {
		d.emit(output.Warned{
			Place:   place,
			Code:    warningInput,
			Message: "the standard input could not be read to its end, so the command received only a part of it: " + cut.Error(),
		})
	}
	d.warnOfOutput(place, lost)
	entry := audit.Result{Outcome: run.Outcome, Duration: max(d.clock.Now().Sub(s.began), 0), ExitStatus: run.ExitStatus}
	// A failure of starshift beside a command that ended with the status 0
	// gives the exit class: the status says nothing of it.
	succeeded := err == nil && *run.ExitStatus == 0
	if err != nil {
		d.fail(e.failure(s, err))
	}
	if succeeded && cut != nil {
		d.fail(e.inputCut(cut))
	}
	if succeeded && len(lost) > 0 {
		d.fail(outputCut(e.scope(), e.named(), lost))
	}
	if d.first != nil {
		entry.ExitClass, entry.Error = d.first.Class, d.first.Code
	} else {
		entry.ExitClass = exit.Class(*run.ExitStatus)
	}
	if err := audit.End(work, d.auditLog(s), d.entry(""), entry); err != nil {
		d.emit(output.Warned{
			Place:   output.Place{Server: s.server.Name},
			Code:    warningEndEntry,
			Message: "the end entry could not be appended to the audit log of " + s.server.Name + ": " + err.Error(),
		})
		class := entry.ExitClass
		if succeeded {
			class = exit.Success
		}
		if failsWithoutEnd(err, class) {
			d.fail(endMissing(e.scope(), e.named(), err))
		}
	}
	d.ends(d.first == nil)
}

// warningOutput is the code of the warning that a part of the output of a
// command is missing.
const warningOutput output.WarningCode = "exec.output_incomplete"

// lostPart is a reason why a part of the output of a command is missing.
type lostPart struct {
	text string
	err  error
}

// lostOutput writes what is left of the output, and returns why a part of
// it is missing. The output of a command whose outcome is not known is
// not judged by the end of its stream: the error of the outcome states
// that.
func lostOutput(written func() error, outcome audit.Outcome, cut error) []lostPart {
	var lost []lostPart
	if written != nil {
		if err := written(); err != nil {
			lost = append(lost, lostPart{text: "it could not be written on the operator machine", err: err})
		}
	}
	if cut != nil && outcome == audit.Exited {
		lost = append(lost, lostPart{text: "it was not received from the server to its end", err: cut})
	}
	return lost
}

// warnOfOutput warns of every reason why a part of an output is missing.
func (d *deployment) warnOfOutput(place output.Place, lost []lostPart) {
	for _, part := range lost {
		d.emit(output.Warned{Place: place, Code: warningOutput, Message: "a part of the output of the command is missing: " + part.text + ": " + part.err.Error()})
	}
}

// warningInput is the code of the warning that the command in the
// container did not receive the whole standard input.
const warningInput output.WarningCode = "exec.input_incomplete"

// notedInput is the standard input of a command. It notes an error of a
// read: for the command in the container the input ends there as it does at
// its end.
type notedInput struct {
	from io.Reader
	mu   sync.Mutex
	err  error
}

func (i *notedInput) Read(p []byte) (int, error) {
	n, err := i.from.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		i.mu.Lock()
		defer i.mu.Unlock()
		i.err = err
	}
	return n, err
}

// Close closes the input where it can be closed, which ends a read that
// waits.
func (i *notedInput) Close() error {
	if closer, can := i.from.(io.Closer); can {
		return closer.Close()
	}
	return nil
}

// failure returns the error that ended the input, or nil.
func (i *notedInput) failure() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.err
}

// inputCut returns the error of a command that ended with the status 0
// although it received only a part of the standard input (TSK-023). Its
// status says nothing of the part that is missing, so the failure of
// starshift gives the exit class.
func (e *executing) inputCut(cause error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.ExecInputIncomplete,
		Message:  "the command in " + e.request.Service + " received only a part of the standard input",
		Scope:    e.scope(),
		Cause:    "the standard input of starshift could not be read to its end: " + cause.Error(),
		Observed: commandCompleted + "; it took the part that was read for the whole input",
		Next:     []exit.Action{{Action: "find out what the command did with the part that it received, and correct the source of the input before the command is run again"}},
	}
}

// outputCut returns the error of a command that ended with the status 0
// and of whose output a part is missing (TSK-012, TSK-021). named names the
// command.
func outputCut(scope exit.Scope, named string, lost []lostPart) *exit.StructuredError {
	var causes []string
	for _, part := range lost {
		causes = append(causes, part.text+": "+part.err.Error())
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.ExecOutputIncomplete,
		Message:  "a part of the output of " + named + " is missing",
		Scope:    scope,
		Cause:    strings.Join(causes, "; "),
		Observed: commandCompleted + "; the output above, or the file that took it, does not hold all that it wrote",
		Next:     []exit.Action{{Action: "do not use the output as if it were whole; before the command is run again, find out whether its work may be done twice"}},
	}
}

// failsWithoutEnd reports whether a command of the user that ended with the
// exit class fails because its end entry could not be appended, as err
// states (STA-025).
func failsWithoutEnd(err error, class exit.Class) bool {
	var missing *audit.AppendError
	return errors.As(err, &missing) && missing.ExitClass(class) != class
}

// commandCompleted states of a command with the status 0 that a failure
// of starshift beside it is not one of the command.
const commandCompleted = "the command itself completed and exited with status 0"

// endMissing returns the error of a command that ended with the status 0
// and whose end entry could not be appended to the audit log (STA-025).
func endMissing(scope exit.Scope, named string, cause error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.AuditCommandEndFailed,
		Message:  "the end of " + named + " could not be recorded in the audit log of the server",
		Scope:    scope,
		Cause:    cause.Error(),
		Observed: commandCompleted + "; the audit log of the server holds its start entry without its end entry",
		Next:     []exit.Action{{Action: "check the state directory of the server; the work of the command is done and is not to be repeated", Command: "starshift server check --servers " + scope.Server}},
	}
}

// named names the command in a message.
func (e *executing) named() string {
	return "the command in " + e.request.Service + " on " + e.request.Server.Name
}

// scope returns the scope of an error of the command.
func (e *executing) scope() exit.Scope {
	return exit.Scope{Server: e.request.Server.Name, Service: e.request.Service, Operation: e.d.request.Operation, Phase: string(e.d.phase)}
}

// failure returns the error of a command that did not run to an end that
// was observed.
func (e *executing) failure(s *site, err error) *exit.StructuredError {
	d := e.d
	var reported *exit.StructuredError
	var lost *deploy.UnknownError
	switch {
	case errors.As(err, &reported):
		failure := *reported
		failure.Scope.Operation, failure.Scope.Phase = d.request.Operation, string(d.phase)
		return &failure
	case errors.As(err, &lost):
		return d.lostBefore(s.server.Name, err, d.phase)
	}
	return d.internal(err)
}

// find reads the state of the service on the server and its current
// container. A service that is not in the state "running" is refused, and
// the error names the state (OPR-003).
func (e *executing) find(ctx context.Context) bool {
	d, s := e.d, e.d.sites[0]
	found, err := s.reached.SurveyService(ctx, deploy.Target{Namespace: d.namespace, Name: e.request.Service})
	var invalid *deploy.InputError
	switch {
	case err == nil:
	case d.stopped(ctx):
		return false
	case errors.As(err, &invalid):
		d.fail(d.internal(err))
		return false
	default:
		d.fail(d.lostBefore(s.server.Name, err, d.phase))
		return false
	}
	// Whether an operation holds the lock decides only between the two
	// states of an update that is open. A lock that cannot be read counts
	// as held.
	free := false
	if found.Definition != nil && found.Definition.Updating {
		project, _, err := lock.ReadStatus(ctx, lock.Server{Name: s.server.Name, Account: s.link.Account, Runner: s.link.Runner, Root: s.link.Root}, d.namespace)
		free = err == nil && !project.Held
	}
	state := found.State(free)
	current, _ := found.Current()
	if state == deploy.ServiceRunning {
		e.container = current
		return true
	}
	d.fail(e.notRunning(state))
	return false
}

// notRunning returns the refusal of a command for a service that is in
// another state than running (TSK-021).
func (e *executing) notRunning(state deploy.ServiceState) *exit.StructuredError {
	server := e.request.Server.Name
	refusal := &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceNotRunning,
		Message:  "the service " + e.request.Service + " is not running on " + server + ": its state is " + string(state),
		Scope:    exit.Scope{Server: server, Service: e.request.Service, Operation: e.d.request.Operation, Phase: string(e.d.phase)},
		Cause:    "a command runs in the current container of a service, which has to run",
		Observed: "no container was created or started, and nothing was changed",
	}
	next := exit.Action{Action: "bring the service to the state running, then run the command again"}
	switch state {
	case deploy.ServiceNotDeployed:
		refusal.Code = exit.ServiceNotDeployed
		next = exit.Action{Action: "deploy the service, then run the command again", Command: "starshift deploy"}
	case deploy.ServiceStopped:
		next = exit.Action{Action: "start the service, then run the command again", Command: "starshift service start " + e.request.Service}
	}
	refusal.Next = []exit.Action{{Action: "see what the server holds", Command: "starshift status"}, next}
	return refusal
}

// result returns the result of the command, with the exit status by the
// table of TSK-021.
func (e *executing) result(ctx context.Context) ExecResult {
	d := e.d
	if d.stopped(ctx) && d.first == nil && e.run.Outcome == audit.NotStarted {
		// The work ended before the command was started.
		d.fail(e.notBegun())
	}
	result := ExecResult{Operation: d.request.Operation, Service: e.request.Service, Server: e.request.Server.Name, Container: e.container.Name, Run: e.run}
	switch {
	case e.run.Outcome == audit.Exited && e.run.ExitStatus != nil && d.first == nil:
		// A signal that arrived when the command had ended changes nothing
		// of its outcome.
		result.Class, result.Outcome = exit.Class(*e.run.ExitStatus), output.OutcomeExited
	case d.first == nil:
		result.Class, result.Outcome = exit.Failed, output.OutcomeFailed
	case e.run.Outcome == audit.Unknown && d.first.Class == exit.Partial:
		result.Class, result.Outcome = exit.Partial, output.OutcomeUnknown
	default:
		result.Class = d.first.Class
		result.Outcome = outcomeOf(result.Class, nil, false)
	}
	result.Errors = d.errors
	return result
}

// notBegun returns the error of a command that was not started, because a
// signal or the limit of the invocation ended the work before.
func (e *executing) notBegun() *exit.StructuredError {
	d := e.d
	scope := exit.Scope{Server: e.request.Server.Name, Service: e.request.Service, Operation: d.request.Operation, Phase: string(d.haltPhase)}
	const observed = "the command was not started, and nothing was changed"
	if signal := d.halt.Signal; signal != stop.Signal(0) {
		return &exit.StructuredError{
			Class:    signal.Class(),
			Code:     exit.InterruptedSignal,
			Message:  "the command was not started, because a signal arrived",
			Scope:    scope,
			Cause:    d.halt.Error(),
			Observed: observed,
			Next:     []exit.Action{{Action: "run the command again"}},
		}
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  "the command was not started, because the limit of --timeout was reached",
		Scope:    scope,
		Cause:    d.halt.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: "give the command more time with --timeout"}},
	}
}

// Line returns the final line of the command: the service, the server, the
// outcome and the duration. Its outcome is "exited" or "unknown"
// (TSK-021). It is empty for a command that was not started, whose error
// says so.
func (r ExecResult) Line() string {
	var b strings.Builder
	b.WriteString("exec in " + r.Service + " on " + r.Server + ": ")
	switch {
	case r.Run.Outcome == audit.Exited && r.Run.ExitStatus != nil:
		b.WriteString("exited with status " + strconv.Itoa(*r.Run.ExitStatus))
	case r.Run.Outcome == audit.Unknown:
		b.WriteString("outcome unknown")
	default:
		return ""
	}
	if !r.Run.Started.IsZero() && !r.Run.Finished.IsZero() {
		b.WriteString(" after " + duration.Format(r.Run.Finished.Sub(r.Run.Started).Round(time.Second)))
	}
	return b.String()
}
