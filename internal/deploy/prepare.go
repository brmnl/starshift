package deploy

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/state"
)

// StatefulReport is what a run did for one stateful service of its
// server. A command lists every stateful service that the run created or
// created again from its record, and names what it left as it is
// (docs/spec/04-deployment-and-releases.md, REL-023 and REL-035). Where a
// later step of the command fails after a service was created, the
// command ends with exit class 5 (docs/spec/15-cli-and-output.md, CLI-029,
// row 2): the report states the creation, and the outcome of the server
// does not.
type StatefulReport struct {
	// Name is the name of the service.
	Name string
	// Action is what the run did with the service, as the record holds
	// it: the action of its procedure for a service that the run handled,
	// and the action of the plan otherwise.
	Action string
	// Result is the result of the service as the record holds it:
	// state.ResultDone, state.ResultStopped, state.ResultFailed or
	// state.ResultNotStarted. It is empty for a service that the run only
	// lists, and for one whose procedure stopped without a result.
	Result string
	// Outcome is what the procedure of the service did. It is the zero
	// value for a service that was not handled.
	Outcome StatefulOutcome
	// Left states that the run leaves the service as it is although it is
	// not ready for the services that need it: its update was interrupted
	// or has failed.
	Left bool
	// HeldBy names the stateful service because of which the service was
	// held back, or is empty.
	HeldBy string
	// Err is the error of the procedure of the service, or nil.
	Err error
}

// statefulOrder returns the names of the stateful services of the plan in
// the order in which they are handled: each after the stateful services
// that it needs, otherwise in the order of the plan.
func (p Plan) statefulOrder() ([]string, error) {
	names := make([]string, 0, len(p.Stateful))
	needs := map[string][]string{}
	for _, stateful := range p.Stateful {
		names = append(names, stateful.Name)
		needs[stateful.Name] = stateful.Needs
	}
	return Order(names, needs)
}

// Prepare handles the stateful services of the server, in the prepare
// phase of a run: before any application service is touched, and before
// the pre-switch entries of the release (design, section 7.1). Each
// service is handled by DeployStateful, after the stateful services that
// it needs:
//
//   - A service that is missing is created, and one whose container was
//     lost is created again from its record.
//   - A service that is left as it is does not fail the run (design,
//     section 7.2, rule 6). Where it has an open update, the services
//     that need it, directly or through other services, are held back
//     when Run handles the application services, and the others proceed.
//   - When a service cannot be created or does not become ready, the run
//     ends before any application service is touched: the record is
//     closed as failed with the reason error, every selected application
//     service has the result not_started, and the run has ended.
//   - When the connection, the lock or a change of the state directory is
//     lost, no further change is made, and the record stays as it is.
//   - When the work of the invocation ends with ctx, by a signal or by the
//     limit of --timeout, no further service begins, and the service in
//     hand is brought to the end that DeployStateful states. The run then
//     ends as after a failure, or as NotStarted ends it when no service
//     was handled yet.
//
// A stateful service of the plan without a wanted state is listed and not
// handled.
//
// The error is nil when Run can follow. Otherwise it is the error of the
// service that failed or of the end of the work, with the outcome failed
// or not_started, or an *UnknownError, with the outcome unknown.
func (r *Rollout) Prepare(ctx context.Context) (Report, error) {
	switch {
	case r.closed:
		return r.report, &InputError{Field: "rollout", Problem: "the run has ended already"}
	case r.prepared:
		return r.report, &InputError{Field: "rollout", Problem: "the stateful services of the run were handled already"}
	}
	return r.prepare(ctx)
}

// prepare handles the stateful services of the server once.
func (r *Rollout) prepare(ctx context.Context) (Report, error) {
	r.prepared = true
	// The record is closed whatever becomes of ctx.
	work := context.WithoutCancel(ctx)
	planned := map[string]Stateful{}
	for _, stateful := range r.plan.Stateful {
		planned[stateful.Name] = stateful
	}
	// holders names, for each stateful service that is not ready for the
	// services that need it, the service with the open update because of
	// which that is so.
	holders := map[string]string{}
	var failure error
	failed, handled := "", 0
	for _, name := range r.stateful {
		stateful := planned[name]
		report := StatefulReport{Name: name, Action: stateful.Action, Left: stateful.Left}
		heldBy := ""
		for _, needed := range stateful.Needs {
			if by, held := holders[needed]; held {
				heldBy = by
				break
			}
		}
		if reason := halted(ctx); failure == nil && reason != nil && stateful.Service != nil {
			// No further service begins.
			stopped := r.haltedError(reason, handled)
			stopped.Scope.Phase = phasePrepare
			failure = stopped
		}
		switch {
		case stateful.Service == nil:
			// The run only lists the service.
		case failure != nil:
			report.Result = state.ResultNotStarted
		case heldBy != "":
			handled++
			report.Result, report.HeldBy = state.ResultNotStarted, heldBy
		default:
			handled++
			r.server.tell(Progress{Service: name})
			out, err := r.server.DeployStateful(ctx, *stateful.Service)
			report.Outcome, report.Err = out, err
			if out.Action != "" {
				report.Action = string(out.Action)
			}
			report.Left = report.Left || out.Left
			var stopped *UnknownError
			switch {
			case err == nil:
				report.Result = out.Result
			case errors.As(err, &stopped):
				// No further change is made on the server.
				r.server.tell(Progress{Service: name, Ended: true, Err: err})
				r.report.Stateful = append(r.report.Stateful, report)
				r.closed = true
				r.report.Outcome, r.report.Current, r.report.CurrentUnknown = ServerUnknown, "", true
				return r.report, err
			default:
				report.Result = state.ResultFailed
				failure, failed = err, name
			}
			r.server.tell(Progress{Service: name, Ended: true, Result: report.Result, Err: err})
		}
		switch {
		case report.Left:
			holders[name] = name
		case report.HeldBy != "":
			holders[name] = report.HeldBy
		}
		r.report.Stateful = append(r.report.Stateful, report)
	}
	r.hold(holders)
	if failure == nil {
		return r.report, nil
	}
	// A stateful service that cannot be created ends the run before any
	// application service is touched (REL-023).
	r.closed = true
	results := map[string]string{}
	for _, name := range r.order {
		results[name] = state.ResultNotStarted
		r.report.Services = append(r.report.Services, ServiceReport{Name: name, Result: state.ResultNotStarted})
	}
	if handled == 0 {
		// The work ended before a service of the server was handled.
		return r.finish(work, state.StatusFailed, state.ReasonNotStarted, ServerNotStarted, results, errorOf(phasePrepare, "", failure), failure)
	}
	return r.finish(work, state.StatusFailed, state.ReasonError, ServerFailed, results, errorOf(phasePrepare, failed, failure), failure)
}

// hold computes the selected members that are held back, from the
// stateful services that are not ready for the services that need them.
// A member is held by the service with the open update, also where it
// needs that service through another stateful service.
func (r *Rollout) hold(holders map[string]string) {
	found := r.plan
	found.Stateful = make([]Stateful, 0, len(r.plan.Stateful))
	for _, stateful := range r.plan.Stateful {
		_, stateful.Left = holders[stateful.Name]
		found.Stateful = append(found.Stateful, stateful)
	}
	_, needs := r.plan.selected()
	r.held = found.heldBack(r.order, needs)
	for name, by := range r.held {
		r.held[name] = holders[by]
	}
	for _, report := range r.report.Stateful {
		if report.HeldBy != "" {
			r.held[report.Name] = report.HeldBy
		}
	}
}

// heldStateful returns the stateful services that the run held back.
func (r *Rollout) heldStateful() []string {
	var names []string
	for _, report := range r.report.Stateful {
		if report.HeldBy != "" {
			names = append(names, report.Name)
		}
	}
	return names
}

// notPrepared reports the stateful services of a run that ends before its
// prepare phase handled them: each that the run was to handle has the
// result not_started.
func (r *Rollout) notPrepared() {
	if r.prepared {
		return
	}
	r.prepared = true
	planned := map[string]Stateful{}
	for _, stateful := range r.plan.Stateful {
		planned[stateful.Name] = stateful
	}
	for _, name := range r.stateful {
		stateful := planned[name]
		report := StatefulReport{Name: name, Action: stateful.Action, Left: stateful.Left}
		if stateful.Service != nil {
			report.Result = state.ResultNotStarted
		}
		r.report.Stateful = append(r.report.Stateful, report)
	}
}

// statefulEntries returns the entries of the stateful services of a
// record as the run closes it: each with what the run did with the
// service and with its result. Before the stateful services were handled,
// it returns the largest form that an entry can take, for the check of
// the size of the record.
func (r *Rollout) statefulEntries(base map[string]state.ReleaseStateful) map[string]state.ReleaseStateful {
	entries := make(map[string]state.ReleaseStateful, len(base))
	for name, entry := range base {
		entries[name] = entry
	}
	if !r.prepared {
		for _, stateful := range r.plan.Stateful {
			if stateful.Service == nil {
				continue
			}
			entry, result := entries[stateful.Name], state.ResultNotStarted
			entry.Action, entry.Result = string(ActionCreateFromRecord), &result
			entries[stateful.Name] = entry
		}
		return entries
	}
	for _, report := range r.report.Stateful {
		entry := entries[report.Name]
		entry.Action, entry.Result = continued(r.earlier[report.Name], report.Action), nil
		if report.Result != "" {
			result := report.Result
			entry.Result = &result
		}
		entries[report.Name] = entry
	}
	return entries
}

// continued returns the action of a stateful service in the record of a
// run that takes over the record of an interrupted run. earlier is the
// action that the record stated, and now what the run does. A record is
// that of one run of a release on a server, also where the run was
// interrupted and run again: where the interrupted run was to create the
// service and the run finds it created, or creates its container from the
// record that the interrupted run wrote, the record states the creation.
func continued(earlier, now string) string {
	creation := func(action string) int {
		switch Action(action) {
		case ActionCreate:
			return 2
		case ActionCreateFromRecord:
			return 1
		}
		return 0
	}
	if (Action(now) == ActionNone || Action(now) == ActionCreateFromRecord) && creation(earlier) > creation(now) {
		return earlier
	}
	return now
}
