package operation

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// The warnings of an operation: a later step that failed where the
// operation had not succeeded, so that it changes no exit class
// (docs/spec/05-state-locking-and-recovery.md, STA-011 and STA-025).
const (
	warningEndEntry    output.WarningCode = "audit.end_not_appended"
	warningLockRelease output.WarningCode = "lock.not_released"
)

// nothingChanged is the observed state of an operation that was refused
// or failed before it changed a server.
const nothingChanged = "nothing was changed"

// internal returns the error of a failure that no user causes: a value
// that a caller or another package gave is not valid.
func (d *deployment) internal(err error) *exit.StructuredError {
	observed, class := nothingChanged, exit.Failed
	if d.changed {
		observed, class = "servers were changed before; starshift status shows what they hold", exit.Partial
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.InternalUnexpected,
		Message:  "an internal error occurred",
		Scope:    exit.Scope{Operation: d.request.Operation, Phase: string(d.phase)},
		Cause:    err.Error(),
		Observed: observed,
		Next:     []exit.Action{{Action: "run the command again; if the error persists, report it with the output of starshift version"}},
	}
}

// refusal returns the error of a refusal that another package states: a
// confirmation that was not given, or a plan that was not confirmed.
func (d *deployment) refusal(err error) *exit.StructuredError {
	var reported *exit.StructuredError
	if !errors.As(err, &reported) {
		return d.internal(err)
	}
	return reported
}

// planning returns the error of a plan that could not be computed.
func (d *deployment) planning(err error) *exit.StructuredError {
	var reported *exit.StructuredError
	if !errors.As(err, &reported) {
		return d.internal(err)
	}
	return reported
}

// unreachable returns the error of a targeted server that cannot be
// reached (docs/spec/04-deployment-and-releases.md, REL-025 and
// REL-029). It names the server and --servers.
func (d *deployment) unreachable(server string, err error) *exit.StructuredError {
	var reported *exit.StructuredError
	var invalid *inputError
	switch {
	case errors.As(err, &invalid):
		return d.internal(err)
	case errors.As(err, &reported):
		if reported.Scope.Server == "" {
			reported.Scope.Server = server
		}
		if reported.Scope.Phase == "" {
			reported.Scope.Phase = string(output.PhaseLock)
		}
		return reported
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServerUnreachable,
		Message:  "the server " + server + " cannot be reached",
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: string(output.PhaseLock)},
		Cause:    err.Error(),
		Observed: "nothing was changed, and the operation holds no lock",
		Next: []exit.Action{
			{Action: "make the server reachable and check it", Command: "starshift server check --servers " + server},
			{Action: "or limit the deployment to the other servers with --servers, then deploy again"},
		},
	}
}

// settles are the next actions where the state of a server is not known:
// the first names starshift status, and no waiting time follows
// (docs/spec/14-operations.md, OPR-027; REL-032). After a rollback the
// command to run again is the rollback with its identifier.
func (d *deployment) settles() []exit.Action {
	if d.exec != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "then run the command again"},
		}
	}
	if d.remove != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "run the command again: it observes what is left and completes the removal", Command: d.command()},
		}
	}
	if d.prune != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "run the command again: it lists what is left", Command: d.command()},
		}
	}
	if d.volumes != nil {
		return d.volumes.settles()
	}
	if d.serving != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "run the command again: it observes what is left and completes it", Command: d.command()},
		}
	}
	if d.recovery != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "run the command again: it settles what is left", Command: d.command()},
		}
	}
	if d.rollback != nil {
		return []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "run the command again: it observes the server and continues", Command: d.command()},
			{Action: "or see what an interrupted run left", Command: "starshift recover"},
		}
	}
	return []exit.Action{
		{Action: "see what the server holds", Command: "starshift status"},
		{Action: "run the command again: it observes the server and continues", Command: "starshift deploy"},
		{Action: "or return to the previous release", Command: "starshift rollback"},
		{Action: "or see what an interrupted run left", Command: "starshift recover"},
	}
}

// lost returns the error of a server on which the work stopped, because
// its lock or the connection to it was lost. class is the exit class
// that the loss leads to on its own, and observed states what is known
// about the server.
func (d *deployment) lost(server string, stopped *deploy.UnknownError, class exit.Class, observed string) *exit.StructuredError {
	scope := exit.Scope{Server: server, Service: stopped.Service, Operation: d.request.Operation, Phase: string(d.phase)}
	if d.plan != nil {
		scope.Release = d.plan.Decision.Release
	}
	var unconfirmed *ingress.UnconfirmedError
	if errors.As(stopped.Cause, &unconfirmed) {
		// The pointer file names the new container, which is current;
		// both containers keep running (ING-030, ING-033).
		return &exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.IngressSwitchUnconfirmed,
			Message:  "the ingress of " + server + " did not confirm the traffic switch of " + unconfirmed.Service,
			Scope:    scope,
			Cause:    unconfirmed.Error(),
			Observed: "the pointer file of the service names the new container, which is current; the former container was not stopped, and both run",
			Next:     d.settles(),
		}
	}
	var lockLost *lock.LostError
	var notLocked *lock.NotLockedError
	if errors.As(stopped.Cause, &lockLost) || errors.As(stopped.Cause, &notLocked) {
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.LockLost,
			Message:  "the lock on " + server + " is lost, and no further change is made there",
			Scope:    scope,
			Cause:    stopped.Error(),
			Observed: observed,
			Next:     d.settles(),
		}
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.ServerLost,
		Message:  "the connection to " + server + " is lost, and no further change is made there",
		Scope:    scope,
		Cause:    stopped.Error(),
		Observed: observed,
		Next:     d.settles(),
	}
}

// notObserved returns the error of a server whose observation refuses
// the operation before anything changed: a state directory of a later
// format, a record that is missing or cannot be read (REL-029), or an
// answer of the engine. A server whose connection was lost is none of
// these: the planner refuses a plan without its observation.
func (d *deployment) notObserved(server string, err error) *exit.StructuredError {
	var (
		reported    *exit.StructuredError
		unsupported *state.UnsupportedFormatError
		missing     *deploy.MissingRecordError
		unreadable  *state.UnreadableError
	)
	phase := string(d.phase)
	if phase == "" {
		phase = string(output.PhasePreflight)
	}
	scope := exit.Scope{Server: server, Operation: d.request.Operation, Phase: phase}
	switch {
	case errors.As(err, &unsupported):
		failure := unsupported.Refusal(server)
		failure.Scope.Operation, failure.Scope.Phase = d.request.Operation, phase
		return failure
	case errors.As(err, &missing):
		scope.Service = missing.Service
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateRecordMissing,
			Message:  "the record of " + missing.Service + " is missing on " + server,
			Scope:    scope,
			Cause:    missing.Error(),
			Observed: "nothing was changed; the containers of the service are not cleared",
			Next: []exit.Action{
				{Action: "see what the server holds", Command: "starshift status"},
				{Action: "the record is written new by a deployment that confirms the interruption of the service; that repair is not built yet"},
			},
		}
	case errors.As(err, &unreadable):
		next := unreadable.Repair()
		if len(next) == 0 {
			next = []exit.Action{{Action: "see what the server holds", Command: "starshift status"}}
		}
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateRecordUnreadable,
			Message:  "a record of the state directory of " + server + " cannot be read",
			Scope:    scope,
			Cause:    err.Error(),
			Observed: nothingChanged + "; the file is never repaired silently",
			Next:     next,
		}
	case errors.As(err, &reported):
		if reported.Scope.Phase == "" {
			reported.Scope.Phase = phase
		}
		return reported
	}
	return d.internal(err)
}

// notBuilt returns the refusal of a plan that holds what this version
// does not carry out yet.
func (d *deployment) notBuilt(plan *planner.Plan, parts []string) *exit.StructuredError {
	phase := string(d.phase)
	if phase == "" {
		phase = string(output.PhasePreflight)
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotBuilt,
		Message:  "the plan holds what this version of starshift does not carry out yet",
		Scope:    exit.Scope{Release: plan.Decision.Release, Operation: d.request.Operation, Phase: phase},
		Cause:    strings.Join(parts, "; "),
		Observed: nothingChanged,
		Next:     []exit.Action{d.afterNotBuilt()},
	}
}

// afterNotBuilt returns the next action after a plan that holds what is
// not carried out yet. The plan of a rollback comes from a record, which
// the configuration does not change.
func (d *deployment) afterNotBuilt() exit.Action {
	if d.rollback != nil {
		return exit.Action{
			Action:  "limit the rollback with --services to services that this version restores, or use a later version of starshift, then run the rollback again",
			Command: d.command(),
		}
	}
	return exit.Action{Action: "remove what the cause names from the configuration, or use a later version of starshift, then deploy again", Command: "starshift deploy"}
}

// asTakeError reports whether an error of a taking of the locks states
// which servers refused.
func asTakeError(err error, failed **lock.TakeError) bool {
	return errors.As(err, failed)
}

// refusals returns one error for each server whose lock was not taken,
// each with the code of its own cause (STA-009; OPR-029).
func refusals(failed *lock.TakeError) []*exit.StructuredError {
	refused := make([]*exit.StructuredError, 0, len(failed.Failures))
	for index, failure := range failed.Failures {
		single := &lock.TakeError{Request: failed.Request, ServerWide: failed.ServerWide, Failures: []lock.Failure{failure}, Waited: failed.Waited}
		if index == 0 {
			single.ReleaseErr = failed.ReleaseErr
		}
		refused = append(refused, single.Refusal())
	}
	return refused
}

// waitingText states what an operation that waits for a lock shows: the
// holder once, and the remaining time at every pause (STA-010).
func waitingText(waiting lock.Waiting) string {
	var names []string
	for _, failure := range waiting.Failures {
		names = append(names, failure.Server)
	}
	text := "the lock is held on " + strings.Join(names, ", ") + "; trying again for " + duration.Format(waiting.Remaining.Truncate(time.Second))
	if !waiting.First {
		return text
	}
	single := &lock.TakeError{Failures: waiting.Failures}
	return text + "\n" + single.Refusal().Cause
}

// startNotAppended returns the error of a start entry that could not be
// appended to the audit log of a server: the operation ends before it
// changes anything (STA-025).
func (d *deployment) startNotAppended(server string, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.AuditStartFailed,
		Message:  "the start entry could not be appended to the audit log of " + server,
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: string(d.phase)},
		Cause:    err.Error(),
		Observed: nothingChanged + "; the locks of the operation are released",
		Next: []exit.Action{
			{Action: "check the server and its state directory", Command: "starshift server check --servers " + server},
			{Action: "then deploy again", Command: "starshift deploy"},
		},
	}
}

// clockNotRead returns the error of a server whose clock could not be
// read in the lock phase. The times of its release record come from that
// clock (REL-004), so the operation ends before its first change.
func (d *deployment) clockNotRead(server string, err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServerClockUnreadable,
		Message:  "the clock of " + server + " could not be read",
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: string(output.PhaseLock)},
		Cause:    err.Error(),
		Observed: nothingChanged + "; the locks of the operation are released",
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check --servers " + server},
			{Action: "then run the command again", Command: d.command()},
		},
	}
}

// notOpened returns the error of a server whose pending release record
// could not be written, and whether the server may have been changed.
func (d *deployment) notOpened(server string, err error) (failure *exit.StructuredError, changed bool) {
	var stopped *deploy.UnknownError
	var reported *exit.StructuredError
	switch {
	case errors.As(err, &stopped) && stopped.Changed:
		return d.lost(server, stopped, exit.Partial, "whether the release record of the server was written is not known; no service was touched"), true
	case errors.As(err, &stopped):
		return d.lost(server, stopped, exit.Refused, "nothing was changed on the server"), false
	case errors.As(err, &reported):
		if reported.Scope.Phase == "" {
			reported.Scope.Phase = string(output.PhasePrepare)
		}
		return reported, false
	}
	return d.internal(err), false
}

// ran returns the error of the run of a server as the operation reports
// it, and whether the server was lost: its state is then not known.
func (d *deployment) ran(server string, err error) (failure *exit.StructuredError, lost bool) {
	var stopped *deploy.UnknownError
	var reported *exit.StructuredError
	switch {
	case err == nil:
		return nil, false
	case errors.As(err, &stopped):
		return d.lost(server, stopped, exit.Partial, "what the server holds is not known: a request that it had received is not held back, and its release record may still be pending"), true
	case errors.As(err, &reported):
		if reported.Scope.Phase == "" {
			reported.Scope.Phase = string(d.working())
		}
		return reported, false
	}
	return d.internal(err), false
}

// halted returns the error of an operation that the work of the
// invocation ended before it was complete: a signal, with the class of
// the signal, or the limit of --timeout, with the class that follows from
// what was changed (docs/spec/15-cli-and-output.md, CLI-009 and
// CLI-032). It is one error for the command: it names the phase in which
// nothing further began, the servers whose work was ended, and those
// that were not started.
func (d *deployment) halted() *exit.StructuredError {
	var ended, unstarted []string
	reached := false
	for _, s := range d.sites {
		switch {
		case s.ended:
			ended = append(ended, s.server.Name)
		case s.finished && s.result.Outcome == output.ServerNotStarted:
			unstarted = append(unstarted, s.server.Name)
		case s.finished && s.result.Outcome == output.ServerSucceeded:
			reached = true
		}
	}
	none := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	observed := "servers whose work was ended: " + none(ended) + "; servers that were not started: " + none(unstarted)
	switch {
	case d.recovery != nil:
		observed += "; what is being served did not change"
	case d.haltPhase == output.PhaseFinalise:
		observed += "; every server in the rollout serves the release, and a later step was not begun"
	case reached:
		observed += "; the servers that were rolled out before serve the release, and the others serve what they served before"
	case len(ended) == 0:
		observed += "; what is being served did not change"
	}
	scope := exit.Scope{Operation: d.request.Operation, Phase: string(d.haltPhase)}
	if d.plan != nil {
		scope.Release = d.plan.Decision.Release
	}
	next := []exit.Action{{Action: "deploy again: the run observes the servers and continues", Command: "starshift deploy"}}
	if d.rollback != nil {
		next = []exit.Action{{Action: "run the rollback again: the run observes the servers and continues", Command: d.command()}}
	}
	if d.halt.Signal != 0 {
		return &exit.StructuredError{
			Class:    d.halt.Signal.Class(),
			Code:     exit.InterruptedSignal,
			Message:  "the " + d.noun() + " was stopped in the phase " + string(d.haltPhase) + ", because a signal arrived",
			Scope:    scope,
			Cause:    d.halt.Error(),
			Observed: observed,
			Next:     next,
		}
	}
	// The class follows from the outcomes of the servers (CLI-029).
	class := d.class()
	if class != exit.Partial && class != exit.LiveWithFailures {
		class = exit.Failed
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.TimeoutInvocation,
		Message:  "the " + d.noun() + " was stopped in the phase " + string(d.haltPhase) + ", because the limit of --timeout was reached",
		Scope:    scope,
		Cause:    d.halt.Error(),
		Observed: observed,
		Next:     append([]exit.Action{{Action: "give the " + d.noun() + " more time with --timeout"}}, next...),
	}
}

// notRetained returns the error of a retention that failed on a server.
// It is a later step: the release is live there (REL-031).
func (d *deployment) notRetained(server string, err error) *exit.StructuredError {
	var reported *exit.StructuredError
	if errors.As(err, &reported) {
		return reported
	}
	failure := d.internal(err)
	failure.Class, failure.Scope.Server = exit.LiveWithFailures, server
	failure.Observed = "the release is live on the server; its retention was not completed"
	return failure
}

// decided returns the release of a deployment or rollback, or the empty
// string for an operation without one.
func (d *deployment) decided() string {
	if d.plan == nil {
		return ""
	}
	return d.plan.Decision.Release
}

// completed states that the change of the operation is complete on every
// targeted server.
func (d *deployment) completed() string {
	if d.recovery != nil {
		return "the outcome of every hook entry is recorded on every targeted server"
	}
	if d.remove != nil || d.prune != nil || d.volumes != nil || d.serving != nil {
		return "the " + d.noun() + " is complete on every targeted server"
	}
	return "the release is live"
}

// endNotAppended reports an end entry that could not be appended to the
// audit log of a server. It is a warning, and an operation that had
// succeeded ends with exit class 6 (STA-025, CLI-029).
func (d *deployment) endNotAppended(server string, err error, class exit.Class) {
	if class != exit.Success {
		d.emit(output.Warned{
			Place:   output.Place{Phase: output.PhaseFinalise, Server: server},
			Code:    warningEndEntry,
			Message: "the end entry could not be appended to the audit log of " + server + ": " + err.Error(),
		})
		return
	}
	d.later = true
	d.fail(&exit.StructuredError{
		Class:    exit.LiveWithFailures,
		Code:     exit.AuditEndFailed,
		Message:  "the end entry could not be appended to the audit log of " + server,
		Scope:    exit.Scope{Server: server, Release: d.decided(), Operation: d.request.Operation, Phase: string(output.PhaseFinalise)},
		Cause:    err.Error(),
		Observed: d.completed() + "; the audit log of the server holds the start entry of the operation without its end",
		Next:     []exit.Action{{Action: "check the state directory of the server; nothing is to be repeated", Command: "starshift server check --servers " + server}},
	})
}

// notReleased reports a lock that was not released in an orderly way. It
// never replaces the outcome of the operation: it is a warning, and an
// operation that had succeeded ends with exit class 6 (STA-011,
// CLI-029).
func (d *deployment) notReleased(server string, failure *lock.ReleaseError, class exit.Class) {
	if class != exit.Success {
		d.emit(output.Warned{
			Place:   output.Place{Phase: output.PhaseFinalise, Server: server},
			Code:    warningLockRelease,
			Message: failure.Error() + "; the lock becomes free by itself",
		})
		return
	}
	d.later = true
	d.fail(&exit.StructuredError{
		Class:    exit.LiveWithFailures,
		Code:     exit.LockReleaseFailed,
		Message:  "the lock on " + server + " was not released in an orderly way",
		Scope:    exit.Scope{Server: server, Release: d.decided(), Operation: d.request.Operation, Phase: string(output.PhaseFinalise)},
		Cause:    failure.Error(),
		Observed: d.completed() + "; the lock becomes free by itself",
		Next:     []exit.Action{{Action: "see the lock; nothing is to be repeated", Command: "starshift lock status"}},
	})
}

// stateOf returns how a step ended, for the error of its end: done
// without one, not known when its answer was not received, and failed
// otherwise. A step is never shown as done without its answer
// (docs/spec/15-cli-and-output.md, CLI-019).
func stateOf(err error) output.State {
	var stopped *deploy.UnknownError
	switch {
	case err == nil:
		return output.StateDone
	case errors.As(err, &stopped):
		return output.StateNotKnown
	default:
		return output.StateFailed
	}
}

// serviceOutcome returns the outcome of a service for its result in the
// release record. A service whose procedure stopped without a result was
// being handled when its server was lost: what became of its action is
// not known, and the outcome says so (CLI-023).
func serviceOutcome(result string) output.ServiceOutcome {
	switch result {
	case state.ResultDone:
		return output.ServiceDone
	case state.ResultStopped:
		return output.ServiceStopped
	case state.ResultNotStarted:
		return output.ServiceNotStarted
	case "":
		return output.ServiceUnknown
	default:
		return output.ServiceFailed
	}
}

// reached states which services of a partial server run the release and
// which do not (REL-035).
func reached(services []Service) string {
	var with, without []string
	for _, service := range services {
		if service.Outcome == output.ServiceDone || service.Outcome == output.ServiceStopped {
			with = append(with, service.Name)
		} else {
			without = append(without, service.Name)
		}
	}
	none := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("the release runs for %s and not for %s", none(with), none(without))
}
