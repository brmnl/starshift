package operation

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/pruning"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// PruneRequest is what the command "prune" is run from
// (docs/spec/14-operations.md, OPR-036).
type PruneRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the targeted servers in the order of the inventory.
	Servers []inventory.Server
	// DryRun prints the list and changes nothing, and Yes answers the
	// confirmation.
	DryRun bool
	Yes    bool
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
	// Events receives what the command reports. Nil means that nothing is
	// reported and that no question can be asked.
	Events Reporter
	// Clock is the clock of the operation. Nil means the clock of the
	// operator machine.
	Clock deploy.Clock
	// Engines records the identity of the engine of each server. Nil
	// means that no identity is compared or recorded.
	Engines Engines

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// PruneResult is the result of the command "prune".
type PruneResult struct {
	Result
	// List is what the command deletes and what it keeps: after the
	// confirmation the part of the confirmed list that the observation
	// under the locks holds as well, and before it the list that was
	// shown. It is nil when the command ended before it had one.
	List *pruning.List
	// DryRun states that the command only printed its list.
	DryRun bool
	// Done holds, by the name of their server, the objects that the
	// command deleted, and Remaining the objects of the list that it did
	// not delete.
	Done      map[string][]pruning.Object
	Remaining map[string][]pruning.Object
}

// pruner is one run of Prune.
type pruner struct {
	d       *deployment
	request PruneRequest
	// limits are the limits of the retention.
	limits deploy.Retention
	// list is the list that was decided last, or nil.
	list *pruning.List
	// begun states that the command began to delete: what fails from then
	// on is a deletion that failed, and no refusal.
	begun bool
	done  map[string][]pruning.Object
}

// The codes of the warnings of the command.
const (
	// warningPruneImage: a container used an image of the list when it
	// was to be deleted. The image stays.
	warningPruneImage output.WarningCode = "prune.image_in_use"
	// warningPruneTask: a task container of the list runs again.
	warningPruneTask output.WarningCode = "prune.task_running"
	// warningPruneFurther: more can be deleted than was confirmed.
	warningPruneFurther output.WarningCode = "prune.further_objects"
)

// Prune deletes on the targeted servers what is no longer needed of the
// project and environment, and returns its result
// (docs/spec/14-operations.md, OPR-036, OPR-037 and OPR-039;
// docs/design/design.md, section 9.3).
//
//   - It reaches and checks every targeted server, as a deployment does,
//     observes what each holds without a lock, and computes the list.
//     With DryRun, and where nothing can be deleted, it ends there.
//   - It shows the list and asks for the confirmation, which Yes gives,
//     before a lock is taken.
//   - It takes the lock of the project and environment on every targeted
//     server, or on none, computes the list again, and deletes only what
//     both lists hold. An object that appeared since is reported and
//     stays.
//   - It processes the servers one after another. A deletion that fails
//     keeps neither the other objects nor the other servers from being
//     processed; an object that depends on it stays.
//
// It creates no container and changes no route. Nothing records how far
// it came: the same command again lists what is left. ctx is the context
// of the work of the invocation: a signal and the limit of --timeout end
// it, and no further object is then begun.
func Prune(ctx context.Context, request PruneRequest) PruneResult {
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
	p := &pruner{d: d, request: request, done: map[string][]pruning.Object{}}
	d.prune = p
	if err == nil {
		p.limits, err = d.retention()
	}
	if err != nil {
		d.fail(d.internal(err))
		return p.end(ctx)
	}
	d.emit(output.OperationStarted{Servers: d.names()})
	p.run(ctx)
	return p.end(ctx)
}

// run makes the steps of the command up to its last deletion.
func (p *pruner) run(ctx context.Context) {
	d := p.d
	if !d.connect(ctx) {
		return
	}
	shown, computed := p.compute(ctx)
	if !computed {
		return
	}
	p.list = &shown
	if p.request.DryRun || shown.Empty() {
		for _, s := range d.sites {
			d.finish(s, output.ServerUnchanged, "")
		}
		return
	}
	// The list is shown and confirmed before a lock is taken
	// (docs/spec/15-cli-and-output.md, CLI-014).
	answer, err := d.request.Events.Confirm(ctx, output.Confirmation{Impact: shown.Lines(), Question: shown.Question(), Preset: p.request.Yes}, d.request.Answers)
	if err != nil {
		if d.stopped(ctx) {
			// The question was ended before it was answered.
			return
		}
		d.declined = answer == output.AnswerNo
		d.fail(d.refusal(err))
		return
	}
	if !d.lock(ctx) {
		return
	}
	d.begins(output.PhasePreflight)
	under, computed := p.compute(ctx)
	if !computed {
		d.ends(false)
		return
	}
	confirmed, further := pruning.Confirmed(shown, under)
	p.list = &confirmed
	if further > 0 {
		d.emit(output.Warned{
			Place: output.Place{Phase: output.PhasePreflight}, Code: warningPruneFurther,
			Message: strconv.Itoa(further) + " more objects can be deleted since the list was shown; they were not confirmed and stay; run starshift prune again",
		})
	}
	if d.stopped(ctx) || !d.held(ctx) {
		d.ends(false)
		return
	}
	d.ends(true)
	p.rollout(ctx, confirmed)
}

// compute observes every targeted server and returns the list. It changes
// nothing. It reports one error for each server that could not be
// observed.
func (p *pruner) compute(ctx context.Context) (pruning.List, bool) {
	d := p.d
	list := pruning.List{Project: d.namespace.Project(), Environment: d.namespace.Environment()}
	if d.stopped(ctx) {
		return list, false
	}
	list.Servers = make([]pruning.Server, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		server, err := p.observe(ctx, s)
		list.Servers[slices.Index(d.sites, s)] = server
		return err
	})
	if d.stopped(ctx) {
		return list, false
	}
	observed := true
	for index, s := range d.sites {
		err := errs[index]
		if err == nil {
			continue
		}
		observed = false
		var answered *exit.StructuredError
		var invalid *deploy.InputError
		var unsupported *state.UnsupportedFormatError
		switch {
		case errors.As(err, &invalid), errors.As(err, &unsupported), errors.As(err, &answered):
			d.fail(d.notObserved(s.server.Name, err))
		default:
			// The server did not answer, or its state directory could not
			// be read: nothing is known about it.
			phase := d.phase
			if phase == "" {
				phase = output.PhasePreflight
			}
			d.fail(d.lostBefore(s.server.Name, err, phase))
		}
	}
	return list, observed
}

// observe reads what one server holds of the project and environment and
// computes its list. What the other projects and environments of the
// server name is read only where an image would be deleted.
func (p *pruner) observe(ctx context.Context, s *site) (pruning.Server, error) {
	d, server := p.d, s.reached
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	none := pruning.Server{Name: s.server.Name}
	observed := pruning.Observed{Server: s.server.Name, ImageStore: s.observed.Info.ContainerdImageStore}
	var err error
	if observed.Forwarding, err = server.Forwarding(ctx, d.namespace); err != nil {
		return none, err
	}
	if observed.Survey, err = server.Survey(ctx, d.namespace, ""); err != nil {
		return none, err
	}
	if observed.History, err = server.History(ctx, d.namespace); err != nil {
		return none, err
	}
	if observed.Gates, err = server.Gates(ctx, d.namespace); err != nil {
		return none, err
	}
	if err = observed.History.Supported(); err != nil {
		return none, err
	}
	requestCtx, cancel := server.Clock.WithTimeout(ctx, requestLimit)
	observed.Containers, err = server.Engine.ContainerList(requestCtx, nil)
	cancel()
	if err != nil {
		return none, d.asked(s.server.Name, err)
	}
	list := pruning.Compute(d.namespace, p.limits, observed)
	images := list.Of(pruning.KindImage)
	if len(images) == 0 {
		return list, nil
	}
	observed.Absent = map[string]bool{}
	for _, image := range images {
		held, err := server.Holds(ctx, image.Name)
		if err != nil {
			return none, d.asked(s.server.Name, err)
		}
		observed.Absent[image.Name] = !held
	}
	if observed.Elsewhere, err = server.Elsewhere(ctx, d.namespace); err != nil {
		return none, err
	}
	return pruning.Compute(d.namespace, p.limits, observed), nil
}

// rollout deletes what the list holds, one server after another.
func (p *pruner) rollout(ctx context.Context, list pruning.List) {
	d := p.d
	d.begins(output.PhaseRollout)
	p.begun = true
	complete := true
	for _, s := range d.sites {
		planned := list.Server(s.server.Name)
		switch {
		case d.stopped(ctx):
			complete = false
			d.finish(s, output.ServerNotStarted, "")
		case planned.Empty():
			d.finish(s, output.ServerUnchanged, "nothing to delete")
		default:
			d.emit(output.ServerStarted{Place: output.Place{Phase: output.PhaseRollout, Server: s.server.Name}})
			complete = p.pruneOn(ctx, s, planned) && complete
		}
	}
	d.ends(complete)
}

// serverRun is the work on one server.
type serverRun struct {
	p *pruner
	s *site
	// left is what the command still deletes: an object that failed, and
	// what depends on it, is taken out.
	left pruning.Server
	// touched states that the server was changed or may have been, and
	// failed that a deletion failed.
	touched bool
	failed  bool
}

// pruneOn deletes what the list holds of one server: the leftovers and the
// task containers first, then the images, and last the release records,
// the gates and the log tails. It reports whether everything was deleted.
func (p *pruner) pruneOn(ctx context.Context, s *site, planned pruning.Server) bool {
	d := p.d
	r := &serverRun{p: p, s: s, left: planned}
	for _, step := range []func(context.Context) *deploy.UnknownError{r.leftovers, r.tasks, r.images, r.files} {
		if d.stopped(ctx) {
			break
		}
		lost := step(ctx)
		if lost == nil {
			continue
		}
		r.touched = r.touched || lost.Changed
		outcome, observed := output.ServerFailed, "nothing was changed on the server"
		if r.touched {
			outcome, observed = output.ServerUnknown, "what the server holds is not known: a request that it had received is not held back; nothing that serves was changed"
		}
		failure := d.lost(s.server.Name, lost, exit.Failed, observed)
		d.fail(failure)
		d.finish(s, outcome, failure.Message)
		return false
	}
	deleted := len(p.done[s.server.Name]) > 0
	switch {
	case d.stopped(ctx) && !deleted && !r.failed:
		d.finish(s, output.ServerNotStarted, "the work of the invocation ended before anything was deleted")
	case d.stopped(ctx):
		d.finish(s, output.ServerPartial, "the work of the invocation ended before everything was deleted")
	case r.failed && deleted:
		d.finish(s, output.ServerPartial, "a deletion failed; the other objects were deleted")
	case r.failed:
		d.finish(s, output.ServerFailed, "a deletion failed")
	default:
		d.finish(s, output.ServerSucceeded, "")
		return true
	}
	return false
}

// deleted notes an object that is gone.
func (r *serverRun) deleted(object pruning.Object) {
	name := r.s.server.Name
	r.p.d.changed, r.touched = true, true
	r.p.done[name] = append(r.p.done[name], object)
}

// fails reports the failure of the deletion of an object.
func (r *serverRun) fails(object pruning.Object, err error) {
	d, name := r.p.d, r.s.server.Name
	r.failed = true
	var reported *exit.StructuredError
	if errors.As(err, &reported) {
		d.fail(reported)
		return
	}
	d.fail(&exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.PruneDeletionFailed,
		Message:  "the " + object.Line() + " was not deleted on " + name,
		Scope:    exit.Scope{Server: name, Service: object.Service, Operation: d.request.Operation, Phase: string(output.PhaseRollout)},
		Cause:    err.Error(),
		Observed: "nothing that serves was changed; the command continues with the other objects",
		Next:     []exit.Action{{Action: "correct the cause, then run the command again: it lists what is left", Command: d.command()}},
	})
}

// place returns the place of the steps of the server.
func (r *serverRun) place(service string) output.Place {
	return output.Place{Phase: output.PhaseRollout, Server: r.s.server.Name, Service: service}
}

// leftovers clears the leftovers, service by service.
func (r *serverRun) leftovers(ctx context.Context) *deploy.UnknownError {
	d := r.p.d
	for _, service := range r.left.Leftovers() {
		if d.stopped(ctx) {
			return nil
		}
		objects := map[string]pruning.Object{}
		for _, object := range r.left.Of(pruning.KindContainer) {
			objects[object.ID] = object
		}
		d.emit(output.ServiceStarted{Place: r.place(service.Service)})
		cleared, err := r.s.reached.ClearLeftovers(ctx, deploy.Clearing{
			Target:    deploy.Target{Namespace: d.namespace, Name: service.Service},
			Leftovers: service.Containers, Forwards: service.Forwards, Drain: drainOf(r.p.request.Effective, service.Service),
		})
		r.touched = r.touched || cleared.Changed
		for _, id := range cleared.Removed {
			r.deleted(objects[id])
		}
		outcome := output.ServiceDone
		for _, c := range service.Containers {
			if slices.Contains(cleared.Removed, c.ID) {
				continue
			}
			// The container stays, and the record and the images of its
			// release with it.
			outcome = output.ServiceFailed
			r.left = r.left.Without(objects[c.ID])
			if failure := cleared.Failed[c.ID]; failure != nil {
				r.fails(objects[c.ID], failure)
			}
		}
		var lost *deploy.UnknownError
		if errors.As(err, &lost) {
			outcome = output.ServiceUnknown
		}
		d.emit(output.ServiceFinished{Place: r.place(service.Service), Outcome: outcome})
		if err != nil && lost == nil {
			d.fail(d.internal(err))
			r.failed = true
		}
		if lost != nil {
			return lost
		}
	}
	return nil
}

// delete deletes one object by a request of the server and reports its
// step. gone is false for an object that the engine keeps because it is in
// use.
func (r *serverRun) delete(object pruning.Object, step output.Step, request func() (gone bool, err error)) (bool, error) {
	d := r.p.d
	place := r.place(object.Service)
	d.emit(output.StepStarted{Place: place, Step: step})
	gone, err := request()
	d.emit(output.StepFinished{Place: place, Step: step, State: stateOf(err)})
	if err == nil && gone {
		r.deleted(object)
	}
	return gone, err
}

// tasks removes the task containers that have exited.
func (r *serverRun) tasks(ctx context.Context) *deploy.UnknownError {
	d := r.p.d
	for _, task := range r.left.Tasks() {
		if d.stopped(ctx) {
			return nil
		}
		at := slices.IndexFunc(r.left.Candidates, func(o pruning.Object) bool { return o.ID == task.ID })
		object := r.left.Candidates[at]
		gone, err := r.delete(object, output.StepRemoveContainer, func() (bool, error) { return r.s.reached.ClearExited(ctx, task) })
		var lost *deploy.UnknownError
		switch {
		case errors.As(err, &lost):
			return lost
		case err != nil:
			r.left = r.left.Without(object)
			r.fails(object, err)
		case !gone:
			r.left = r.left.Without(object)
			d.emit(output.Warned{Place: r.place(object.Service), Code: warningPruneTask, Message: "the task container " + object.Name + " on " + r.s.server.Name + " runs and was not removed"})
		}
	}
	return nil
}

// images deletes the images by their digest references, without force.
func (r *serverRun) images(ctx context.Context) *deploy.UnknownError {
	d := r.p.d
	for _, object := range r.left.Of(pruning.KindImage) {
		if d.stopped(ctx) {
			return nil
		}
		gone, err := r.delete(object, output.StepRemoveImage, func() (bool, error) { return r.s.reached.RemoveImage(ctx, object.Name) })
		var lost *deploy.UnknownError
		switch {
		case errors.As(err, &lost):
			return lost
		case err != nil:
			// The records that name the image stay with it, so that the
			// next command finds it again.
			r.left = r.left.Without(r.left.Naming(object)...)
			r.fails(object, err)
		case !gone:
			// Nothing deletes it later (OPR-036, F-542).
			d.emit(output.Warned{Place: r.place(""), Code: warningPruneImage, Message: "the image " + object.Name + " on " + r.s.server.Name + " is in use by a container and was not deleted"})
		}
	}
	return nil
}

// files deletes the release records, the gates of releases without a
// record, and the kept log tails. A deletion
// that is not confirmed ends the work on the server.
func (r *serverRun) files(ctx context.Context) *deploy.UnknownError {
	for _, object := range r.left.Of(pruning.KindRecord, pruning.KindGate, pruning.KindTail) {
		if r.p.d.stopped(ctx) {
			return nil
		}
		_, err := r.delete(object, stepRemoveState, func() (bool, error) { return true, r.s.reached.RemoveState(ctx, object.Name) })
		var lost *deploy.UnknownError
		switch {
		case errors.As(err, &lost):
			return lost
		case err != nil:
			r.fails(object, err)
		}
	}
	return nil
}

// drainOf returns the time that the requests to a container of a service
// have to end before it is stopped: the value of the service, or that of
// the environment for a service that the configuration no longer declares
// (docs/spec/06-ingress.md, ING-032).
func drainOf(effective *config.Effective, service string) time.Duration {
	for _, path := range [][]string{{"services", service, "drain_timeout"}, {"deploy", "drain_timeout"}} {
		node := settingAt(effective, path...)
		if node == nil {
			continue
		}
		if limit, err := duration.Parse(node.Text); err == nil {
			return limit
		}
	}
	return 0
}

// settingAt returns the node of the effective configuration below the
// given keys, or nil.
func settingAt(effective *config.Effective, keys ...string) *config.Node {
	node := effective.Document
	for _, key := range keys {
		if node == nil {
			return nil
		}
		entry, found := node.Entry(key)
		if !found {
			return nil
		}
		node = entry.Value
	}
	return node
}

// settingsAt returns the texts of the list below the given keys.
func settingsAt(effective *config.Effective, keys ...string) []string {
	node := settingAt(effective, keys...)
	if node == nil {
		return nil
	}
	var texts []string
	for _, item := range node.Items {
		if item != nil {
			texts = append(texts, item.Text)
		}
	}
	return texts
}

// pruneClass returns the exit class of the command from the outcomes of
// its targeted servers (OPR-036, CLI-029): a deletion that failed, a
// server that was lost and a server that was not reached any more give the
// class 1, because nothing that serves changes. later states that a step
// failed after everything was deleted, which gives the class 6. begun
// states that the command had begun to delete; before, the class is that
// of the refusal.
func pruneClass(outcomes []output.ServerOutcome, begun bool, first exit.Class, later bool, signal stop.Signal) exit.Class {
	if signal != 0 {
		return signal.Class()
	}
	whole := !slices.ContainsFunc(outcomes, func(outcome output.ServerOutcome) bool {
		return outcome != output.ServerSucceeded && outcome != output.ServerUnchanged
	})
	switch {
	case whole && later:
		return exit.LiveWithFailures
	case whole:
		return exit.Success
	case !begun && (first == exit.Usage || first == exit.InvalidConfiguration || first == exit.Refused):
		return first
	}
	return exit.Failed
}

// end appends the end entries of the audit log, releases the locks and
// returns the result. What it has begun is completed whatever becomes of
// ctx.
func (p *pruner) end(ctx context.Context) PruneResult {
	d := p.d
	// A server without an outcome was not started.
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	if d.halt != nil {
		d.fail(p.halted())
	}
	d.closing(context.WithoutCancel(ctx))
	result := PruneResult{Result: d.result(d.class()), List: p.list, DryRun: p.request.DryRun, Done: p.done, Remaining: map[string][]pruning.Object{}}
	// The command changes nothing that serves.
	result.StateAfter = output.AfterUnchanged
	if p.list != nil && !p.request.DryRun {
		for _, server := range p.list.Servers {
			for _, object := range server.Candidates {
				if !slices.Contains(p.done[server.Name], object) {
					result.Remaining[server.Name] = append(result.Remaining[server.Name], object)
				}
			}
		}
	}
	return result
}

// halted returns the error of a command that the work of the invocation
// ended before it was complete: a signal, with the class of the signal, or
// the limit of --timeout (docs/spec/15-cli-and-output.md, CLI-009 and
// CLI-032).
func (p *pruner) halted() *exit.StructuredError {
	d := p.d
	var parts []string
	for _, s := range d.sites {
		parts = append(parts, strconv.Itoa(len(p.done[s.server.Name]))+" on "+s.server.Name)
	}
	failure := &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.TimeoutInvocation,
		Message:  "the clean-up was stopped in the phase " + string(d.haltPhase) + ", because the limit of --timeout was reached",
		Scope:    exit.Scope{Operation: d.request.Operation, Phase: string(d.haltPhase)},
		Cause:    d.halt.Error(),
		Observed: "nothing that serves was changed; objects deleted: " + strings.Join(parts, ", "),
		Next:     []exit.Action{{Action: "run the command again: it lists what is left", Command: d.command()}},
	}
	if d.halt.Signal != 0 {
		failure.Class, failure.Code = d.halt.Signal.Class(), exit.InterruptedSignal
		failure.Message = "the clean-up was stopped in the phase " + string(d.haltPhase) + ", because a signal arrived"
	}
	return failure
}
