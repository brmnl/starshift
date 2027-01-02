package operation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// ServiceRequest is what the command "service stop" is run from
// (docs/spec/08-services.md, SVC-050).
type ServiceRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Service is the service to act on, an application service that the
	// configuration declares, and Servers holds the targeted servers on
	// which it is placed, in the order of the inventory.
	Service string
	Servers []inventory.Server
	// Given holds the options that select what the command acts on.
	Given Given
	// Confirm states that the environment demands a confirmation of every
	// command that changes servers (CFG-025), and Yes answers it.
	Confirm bool
	Yes     bool
	// Answers is the standard input, from which the answer to the
	// question is read.
	Answers io.Reader
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift.
	Operator    string
	ToolVersion string
	// LockWait is the value of --lock-wait (STA-010).
	LockWait time.Duration
	// Reach reaches the servers.
	Reach Reach
	// Events takes the events of the command and asks its question.
	Events Reporter
	// Clock is the time of the command. Nil means the clock of the system.
	Clock deploy.Clock
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// Given holds the values of --servers, --environment and --config as the
// command line gave them, each empty where it did not. A command line that
// an error suggests repeats them, so that it acts on nothing that the
// operator did not name.
type Given struct {
	Servers, Environment, Config []string
}

// scoped returns a command line that an error suggests, with the given
// options that it lacks. --servers belongs to the commands for one service
// only; the environment and the configuration file to every command.
func (g Given) scoped(command string) string {
	if !strings.HasPrefix(command, "starshift ") {
		return command
	}
	add := func(option string, values []string) {
		if strings.Contains(command, " "+option) {
			return
		}
		for _, value := range values {
			command += " " + option
			if strings.HasPrefix(value, "-") {
				command += "=" + exit.ShellWord(value)
				continue
			}
			command += " " + exit.ShellWord(value)
		}
	}
	if strings.HasPrefix(command, "starshift service ") {
		add("--servers", g.Servers)
	}
	add("--environment", g.Environment)
	add("--config", g.Config)
	return command
}

// ServiceResult is the result of a command for one service.
type ServiceResult struct {
	Result
	// Service is the service that the command acted on.
	Service string
}

// Lines returns one line for each targeted server, with the server, the
// service, the release that is recorded for it there and the result
// (SVC-050).
func (r ServiceResult) Lines() []string {
	lines := make([]string, 0, len(r.Servers))
	for _, server := range r.Servers {
		release, result := "unknown", ""
		for _, service := range server.Services {
			if service.Release != "" {
				release = service.Release
			}
			result = string(service.Outcome)
		}
		switch server.Outcome {
		case output.ServerUnchanged, output.ServerPartial, output.ServerUnknown, output.ServerNotStarted:
			result = strings.ReplaceAll(string(server.Outcome), "_", " ")
		default:
		}
		if result == "" {
			result = string(server.Outcome)
		}
		lines = append(lines, fmt.Sprintf("%s: service %s, release %s: %s", server.Name, r.Service, release, result))
	}
	return lines
}

// warningNeedNotReady is the code of the warning that a service which the
// named service needs is not ready (SVC-050).
const warningNeedNotReady output.WarningCode = "service.need_not_ready"

// serving is one run of a command for one service.
type serving struct {
	d       *deployment
	request ServiceRequest
	// kind is the command, as the audit log names it.
	kind audit.Kind
	// drain is the drain timeout of the service.
	drain time.Duration
	// touched names the servers on which a change was made or may have
	// been made.
	touched map[string]bool
}

// StopService stops a service on purpose on the targeted servers and
// returns its result (docs/spec/08-services.md, SVC-050 to SVC-052;
// docs/design/design.md, section 5.6).
//
//   - It reaches and checks every targeted server, as a deployment does,
//     and observes the service on each without a lock. A server on which
//     the service was never deployed, or whose record cannot be read,
//     refuses the command on every server with nothing changed.
//   - Where the environment demands a confirmation, it shows what stops
//     and asks before a lock is taken (CLI-014).
//   - It takes the lock of the project and environment on every targeted
//     server, or on none, appends the start entry to the audit log of
//     each, and observes the service again.
//   - It names every needed service that is not ready in a warning.
//   - It processes the servers one after another by the procedure of the
//     stop, and starts no further server after one on which it failed.
//   - It appends the end entry to the audit log of every server whose log
//     has the start entry, and releases the locks.
//
// Nothing records how far the command came: the same command again
// observes what is left and completes the stop. ctx is the context of the
// work of the invocation: a signal and the limit of --timeout end it. The
// command then completes the server that it handles and begins no other.
func StopService(ctx context.Context, request ServiceRequest) ServiceResult {
	return serve(ctx, request, audit.KindServiceStop)
}

// serve runs a command for one service.
func serve(ctx context.Context, request ServiceRequest, kind audit.Kind) ServiceResult {
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: request.Effective,
			Inventory: request.Inventory,
			Scope:     inventory.Scope{Servers: request.Servers},
			Release:   planner.Release{Operator: request.Operator, ToolVersion: request.ToolVersion},
		},
		LockWait: request.LockWait,
		Yes:      request.Yes,
		Answers:  request.Answers,
		Servers:  request.Reach,
		Events:   request.Events,
		Clock:    request.Clock,
		Engines:  request.Engines,
		take:     request.take,
	})
	r := &serving{d: d, request: request, kind: kind, touched: map[string]bool{}}
	d.serving, d.services = r, []string{request.Service}
	if err != nil {
		d.fail(d.internal(err))
		return r.end(ctx)
	}
	r.drain = drainOf(request.Effective, request.Service)
	d.emit(output.OperationStarted{Servers: d.names()})
	r.run(ctx)
	return r.end(ctx)
}

// run makes the steps of the command up to its last change.
func (r *serving) run(ctx context.Context) {
	d := r.d
	if !d.connect(ctx) {
		return
	}
	shown, observed := r.observe(ctx)
	if !observed {
		return
	}
	asked := r.request.Confirm && len(r.stops(shown)) > 0
	if asked {
		answer, err := d.request.Events.Confirm(ctx, output.Confirmation{Impact: r.impact(shown), Question: r.question(), Preset: r.request.Yes}, d.request.Answers)
		if err != nil {
			if d.stopped(ctx) {
				// The question was ended before it was answered: nothing was
				// confirmed, and nothing is changed.
				return
			}
			d.declined = answer == output.AnswerNo
			d.fail(d.refusal(err))
			return
		}
	}
	if !d.lock(ctx) {
		return
	}
	d.begins(output.PhasePreflight)
	under, observed := r.observe(ctx)
	if !observed {
		d.ends(false)
		return
	}
	if r.request.Confirm {
		grown := slices.DeleteFunc(r.stops(under), func(server string) bool { return slices.Contains(r.stops(shown), server) })
		switch {
		case len(grown) == 0:
		case !r.request.Yes:
			d.fail(r.notConfirmed(grown))
			d.ends(false)
			return
		default:
			// With --yes the impact that is computed under the lock is
			// printed and carried out (CLI-014).
			d.emit(output.Notice{Place: output.Place{Phase: output.PhasePreflight}, Text: "The servers changed since the impact was shown. The impact that is carried out:\n" + strings.Join(r.impact(under), "\n")})
		}
	}
	r.needs(under)
	if d.stopped(ctx) || !d.held(ctx) {
		d.ends(false)
		return
	}
	d.ends(true)
	r.rollout(ctx)
}

// placed is what one targeted server was observed to hold of the service.
type placed struct {
	deploy.Inspection
	// needs holds the state of each needed service that is not ready on
	// the server, by its name.
	needs map[string]string
}

// observe observes the service on every targeted server and returns what
// each holds, in the order of the servers. It changes nothing. It reports
// one error for each server that refuses the command.
func (r *serving) observe(ctx context.Context) ([]placed, bool) {
	d := r.d
	if d.stopped(ctx) {
		return nil, false
	}
	found := make([]placed, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		held, err := r.inspect(ctx, s)
		found[slices.Index(d.sites, s)] = held
		return err
	})
	observed := true
	for index, s := range d.sites {
		err := errs[index]
		if err == nil {
			continue
		}
		if d.stopped(ctx) {
			return nil, false
		}
		observed = false
		if unobserved(err) {
			d.fail(d.lostBefore(s.server.Name, err, r.phase()))
			continue
		}
		d.fail(d.notObserved(s.server.Name, err))
	}
	return found, observed
}

// unobserved reports whether the observation of a server ended without
// an answer, so that nothing is known about it.
func unobserved(err error) bool {
	var (
		reported    *exit.StructuredError
		invalid     *deploy.InputError
		unsupported *state.UnsupportedFormatError
		missing     *deploy.MissingRecordError
		unreadable  *state.UnreadableError
	)
	return !errors.As(err, &reported) && !errors.As(err, &invalid) && !errors.As(err, &unsupported) && !errors.As(err, &missing) && !errors.As(err, &unreadable)
}

// phase returns the phase that the errors of an observation name.
func (r *serving) phase() output.Phase {
	if r.d.phase == "" {
		return output.PhasePreflight
	}
	return r.d.phase
}

// inspect reads what one server holds of the service and of the services
// that it needs, and the current release of the server, which the command
// does not change.
func (r *serving) inspect(ctx context.Context, s *site) (placed, error) {
	d := r.d
	ctx = context.WithoutCancel(ctx)
	survey, err := s.reached.Survey(ctx, d.namespace, "")
	if err != nil {
		return placed{}, d.asked(s.server.Name, err)
	}
	if held, found := survey.Service(r.request.Service); found && held.Stateful {
		return placed{}, r.stateful(s.server.Name)
	}
	inspected, err := s.reached.Inspect(ctx, deploy.Target{Namespace: d.namespace, Name: r.request.Service})
	if err != nil {
		return placed{}, err
	}
	history, err := s.reached.History(ctx, d.namespace)
	if err != nil {
		return placed{}, err
	}
	derived := state.DeriveServer(history.Records, history.UncountedSeqs())
	s.result.Before, s.result.BeforeUnknown = derived.Current, derived.CurrentUnknown
	s.result.Current, s.result.CurrentUnknown = derived.Current, derived.CurrentUnknown
	s.result.Services = []Service{{Name: r.request.Service, Outcome: output.ServiceNotStarted, Release: inspected.Release}}
	found := placed{Inspection: inspected, needs: map[string]string{}}
	for _, name := range r.needed(s.server.Name) {
		held, _ := survey.Service(name)
		condition, err := r.condition(ctx, s, held)
		if err != nil {
			return placed{}, d.asked(s.server.Name, err)
		}
		if condition != "" {
			found.needs[name] = condition
		}
	}
	return found, nil
}

// needed returns the services that the service needs and that are placed
// on the server.
func (r *serving) needed(server string) []string {
	var names []string
	for _, name := range settingsAt(r.request.Effective, "services", r.request.Service, "needs") {
		if service, declared := r.request.Inventory.Service(name); declared && service.Enabled && slices.Contains(service.Servers, server) {
			names = append(names, name)
		}
	}
	return names
}

// condition returns why a needed service is not ready on a server, or the
// empty string for one that is: its container runs and is healthy, or has
// no health check (SVC-033).
func (r *serving) condition(ctx context.Context, s *site, held deploy.Surveyed) (string, error) {
	if held.Wanted() == state.WantedStopped {
		return "is stopped on purpose", nil
	}
	current, found := held.Current()
	if !found {
		return "has no container", nil
	}
	requestCtx, cancel := s.reached.Clock.WithTimeout(ctx, requestLimit)
	defer cancel()
	inspected, err := s.reached.Engine.ContainerInspect(requestCtx, current.ID)
	var gone *engine.NotFoundError
	switch {
	case errors.As(err, &gone):
		return "has no container", nil
	case err != nil:
		return "", err
	case inspected.State != engine.StateRunning:
		return "has a container in the state " + string(inspected.State), nil
	case inspected.Health == engine.HealthStarting || inspected.Health == engine.HealthUnhealthy:
		return "has a container whose health is " + string(inspected.Health), nil
	}
	return "", nil
}

// needs reports one warning for each needed service that is not ready on
// a targeted server. The command proceeds: it never starts, stops or
// restarts another service.
func (r *serving) needs(found []placed) {
	for index, s := range r.d.sites {
		for _, name := range r.needed(s.server.Name) {
			condition, notReady := found[index].needs[name]
			if !notReady {
				continue
			}
			r.d.emit(output.Warned{
				Place:   output.Place{Phase: output.PhasePreflight, Server: s.server.Name, Service: r.request.Service},
				Code:    warningNeedNotReady,
				Message: "the service " + r.request.Service + " needs " + name + ", which " + condition + " on " + s.server.Name + "; the command proceeds and does not change " + name,
			})
		}
	}
}

// stops returns the names of the servers on which the command takes down
// a container that runs, or stops a service that is not stopped on
// purpose.
func (r *serving) stops(found []placed) []string {
	var names []string
	for index, s := range r.d.sites {
		if found[index].Runs || !found[index].Stopped {
			names = append(names, s.server.Name)
		}
	}
	return names
}

// impact returns the lines that state what the command stops and what is
// kept (CLI-014).
func (r *serving) impact(found []placed) []string {
	lines := []string{"Project " + r.d.namespace.Project() + ", environment " + r.d.namespace.Environment() + ":"}
	stops := r.stops(found)
	for index, s := range r.d.sites {
		line := "  " + s.server.Name + ": "
		switch {
		case !slices.Contains(stops, s.server.Name):
			line += "the service " + r.request.Service + " is stopped already"
		case found[index].Routed:
			line += "the service " + r.request.Service + " of the release " + found[index].Release + " stops, and its routes answer 503"
		default:
			line += "the service " + r.request.Service + " of the release " + found[index].Release + " stops"
		}
		lines = append(lines, line)
	}
	return append(lines, "  Kept: the container of the service with its log, and every image, volume and release record")
}

// question returns the question of the confirmation.
func (r *serving) question() string {
	servers := "1 server"
	if len(r.d.sites) != 1 {
		servers = fmt.Sprintf("%d servers", len(r.d.sites))
	}
	return fmt.Sprintf("Stop the service %s of the project %s, environment %s, on %s?", r.request.Service, r.d.namespace.Project(), r.d.namespace.Environment(), servers)
}

// again returns the command that continues this one, on the servers and in
// the environment that its command line named.
func (r *serving) again() string {
	return r.request.Given.scoped("starshift " + string(r.kind) + " " + r.request.Service)
}

// notConfirmed returns the refusal of a command that would stop under the
// lock what the confirmed impact did not contain (CLI-014).
func (r *serving) notConfirmed(grown []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotConfirmed,
		Message:  "the service " + r.request.Service + " would stop on servers that were not confirmed: " + strings.Join(grown, ", "),
		Scope:    exit.Scope{Service: r.request.Service, Operation: r.d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "the servers changed between the impact that was shown and the one that was computed under the lock",
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "read the impact and run the command again", Command: r.again()}},
	}
}

// stateful returns the refusal of a service whose record on the server is
// that of a stateful service, which this version does not handle yet.
func (r *serving) stateful(server string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceNotBuilt,
		Message:  "the command needs what this version of starshift does not hold yet",
		Scope:    exit.Scope{Server: server, Service: r.request.Service, Operation: r.d.request.Operation, Phase: string(r.phase())},
		Cause:    "the record of " + r.request.Service + " on " + server + " is that of a stateful service",
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "use a later version of starshift"}},
	}
}

// rollout handles the servers one after another, and starts no further
// server after one on which the command failed.
func (r *serving) rollout(ctx context.Context) {
	d := r.d
	d.begins(output.PhaseRollout)
	stop := false
	for _, s := range d.sites {
		if stop || d.stopped(ctx) {
			stop = true
			d.finish(s, output.ServerNotStarted, "")
			continue
		}
		d.emit(output.ServerStarted{Place: output.Place{Phase: output.PhaseRollout, Server: s.server.Name}})
		stop = !r.handle(ctx, s)
	}
	d.ends(!stop)
}

// handle runs the procedure of the command on one server and reports
// whether the server reached the intended state.
func (r *serving) handle(ctx context.Context, s *site) bool {
	d := r.d
	name := s.server.Name
	at := output.Place{Phase: output.PhaseRollout, Server: name, Service: r.request.Service}
	d.emit(output.ServiceStarted{Place: at})
	outcome, err := s.reached.Stop(ctx, deploy.Target{Namespace: d.namespace, Name: r.request.Service}, r.drain)
	if outcome.Changed {
		r.touched[name], d.changed = true, true
	}
	var stopped *deploy.UnknownError
	lost := errors.As(err, &stopped)
	result := serviceOutcome(outcome.Result)
	if err != nil && !lost {
		result = output.ServiceFailed
	}
	s.result.Services[0].Outcome = result
	d.emit(output.ServiceFinished{Place: at, Outcome: result})
	if err == nil {
		end := output.ServerUnchanged
		if outcome.Changed {
			end = output.ServerSucceeded
		}
		d.finish(s, end, "")
		return true
	}
	failure, end := r.failed(s, err)
	d.fail(failure)
	d.finish(s, end, failure.Message)
	return false
}

// failed returns the error of the procedure on a server as the command
// reports it, and the outcome of the server.
func (r *serving) failed(s *site, err error) (*exit.StructuredError, output.ServerOutcome) {
	d := r.d
	name := s.server.Name
	var stopped *deploy.UnknownError
	if errors.As(err, &stopped) {
		if !r.touched[name] && !stopped.Changed {
			return d.lost(name, stopped, exit.Refused, "nothing was changed on the server"), output.ServerFailed
		}
		r.touched[name], d.changed = true, true
		return d.lost(name, stopped, exit.Partial, "what the server holds is not known: a request that it had received is not held back"), output.ServerUnknown
	}
	failure := d.notObserved(name, err)
	if failure.Class == exit.Partial {
		// What is served changed in part, or the record and what is served
		// do not agree (SVC-052).
		return failure, output.ServerPartial
	}
	return failure, output.ServerFailed
}

// end appends the end entries of the audit log, releases the locks and
// returns the result. What it has begun is completed whatever becomes of
// ctx.
func (r *serving) end(ctx context.Context) ServiceResult {
	d := r.d
	// A server without an outcome was not started.
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	// The end of the work of the invocation is reported once.
	if d.halt != nil {
		d.fail(r.halted())
	}
	d.closing(context.WithoutCancel(ctx))
	return ServiceResult{Result: d.result(d.class()), Service: r.request.Service}
}

// halted returns the error of a command that the work of the invocation
// ended before it was complete: a signal, with the class of the signal,
// or the limit of --timeout (docs/spec/15-cli-and-output.md, CLI-009 and
// CLI-032).
func (r *serving) halted() *exit.StructuredError {
	d := r.d
	var done, open []string
	for _, s := range d.sites {
		switch s.result.Outcome {
		case output.ServerSucceeded, output.ServerUnchanged:
			done = append(done, s.server.Name)
		default:
			open = append(open, s.server.Name)
		}
	}
	none := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	failure := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  "the " + d.noun() + " was stopped in the phase " + string(d.haltPhase) + ", because the limit of --timeout was reached",
		Scope:    exit.Scope{Service: r.request.Service, Operation: d.request.Operation, Phase: string(d.haltPhase)},
		Cause:    d.halt.Error(),
		Observed: "servers on which the command is complete: " + none(done) + "; servers on which it is not: " + none(open),
		Next:     []exit.Action{{Action: "run the command again: it observes what is left and completes it", Command: r.again()}},
	}
	if d.halt.Signal != 0 {
		failure.Class, failure.Code = d.halt.Signal.Class(), exit.InterruptedSignal
		failure.Message = "the " + d.noun() + " was stopped in the phase " + string(d.haltPhase) + ", because a signal arrived"
		return failure
	}
	if d.class() == exit.Partial {
		failure.Class = exit.Partial
	}
	failure.Next = append([]exit.Action{{Action: "give the command more time with --timeout"}}, failure.Next...)
	return failure
}
