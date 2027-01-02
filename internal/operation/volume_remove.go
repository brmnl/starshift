package operation

import (
	"context"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/volumes"
)

// VolumeRemoveRequest is what the command "volume remove" is run from
// (docs/spec/09-stateful-services-and-storage.md, DAT-040).
type VolumeRemoveRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Names holds the names of the command line: each names one volume
	// by its name in the configuration, or as <service>-assets.
	Names []string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the targeted servers in the order of the inventory,
	// and Selected states that the command line selects them: the command
	// that an error names then selects them as well.
	Servers  []inventory.Server
	Selected bool
	// DryRun prints the plan and deletes nothing, and Yes answers the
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

// VolumeRemoveResult is the result of the command "volume remove".
type VolumeRemoveResult struct {
	Result
	// Plan is the plan that was shown, or nil when the command ended
	// before it had one.
	Plan *volumes.Plan
	// DryRun states that the command only printed its plan.
	DryRun bool
	// States holds what became of each volume of the plan, by the name of
	// its server and by its Docker name.
	States map[string]map[string]volumes.State
}

// volumeRemover is one run of VolumeRemove.
type volumeRemover struct {
	d          *deployment
	request    VolumeRemoveRequest
	configured volumes.Configured
	// plan is the plan that was shown, or nil.
	plan   *volumes.Plan
	states map[string]map[string]volumes.State
	// all holds every targeted server. The sites of the operation are
	// those whose lock it takes.
	all []*site
}

// The codes of the warnings of the command.
const (
	// warningVolumeGone: a volume of the confirmed plan no longer existed
	// when the lock was held.
	warningVolumeGone output.WarningCode = "volume.gone"
	// warningVolumeAppeared: a named volume exists now that the confirmed
	// plan does not hold.
	warningVolumeAppeared output.WarningCode = "volume.appeared"
)

// sizeLimit is the deadline of the request for the sizes of the volumes.
// The size of every volume of the server is part of the answer, which can
// take long. Without an answer in this time the plan shows no size.
const sizeLimit = 10 * time.Second

// VolumesForbidden reports whether the configuration and the names alone
// refuse the deletion, so that VolumeRemove contacts no server (DAT-041).
func VolumesForbidden(effective *config.Effective, names []string) bool {
	namespace, err := namespaceOf(effective)
	return err == nil && len(volumes.Read(effective.Document).Forbidden(namespace, names)) > 0
}

// VolumeRemove deletes the named volumes of the project and environment
// and returns the result (docs/spec/09-stateful-services-and-storage.md,
// DAT-040 to DAT-042; docs/design/design.md, section 9.4).
//
//   - A name that the configuration declares as external, and a path, are
//     refused before a server is contacted.
//   - It reaches and checks every targeted server, observes it without a
//     lock, and computes the plan. With DryRun it ends there.
//   - It shows the plan and asks for the typed confirmation, which Yes
//     gives, before a lock is taken.
//   - It takes the lock on every server that holds a named volume, or on
//     none, and makes every check again. A volume that carries other
//     labels than in the plan is another volume, and refuses the command.
//     Only then the start entry of the audit log is appended.
//   - It deletes one volume after another. A deletion cannot be undone:
//     the first error ends the work on every server.
//
// The same command again with the names that are left continues. ctx is
// the context of the work of the invocation: a signal and the limit of
// --timeout end it, and no further deletion is then begun.
func VolumeRemove(ctx context.Context, request VolumeRemoveRequest) VolumeRemoveResult {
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
	var names []string
	for _, name := range request.Names {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	request.Names = names
	r := &volumeRemover{d: d, request: request, states: map[string]map[string]volumes.State{}, all: d.sites}
	d.volumes = r
	if err == nil && (len(names) == 0 || slices.Contains(names, "")) {
		err = &inputError{field: "names", problem: "no volume is named, or a name is empty"}
	}
	if err != nil {
		d.fail(d.internal(err))
		return r.end(ctx)
	}
	r.configured = volumes.Read(request.Effective.Document)
	d.emit(output.OperationStarted{Servers: d.names()})
	r.run(ctx)
	return r.end(ctx)
}

// run makes the steps of the command up to its last deletion.
func (r *volumeRemover) run(ctx context.Context) {
	d := r.d
	if refusals := r.configured.Forbidden(d.namespace, r.request.Names); len(refusals) > 0 {
		r.refuse(refusals)
		return
	}
	if !d.connect(ctx) {
		return
	}
	observed, read := r.observe(ctx, true)
	if !read {
		return
	}
	plan, refusals := volumes.Compute(d.namespace, r.configured, r.request.Names, observed)
	r.keep(plan)
	if len(refusals) > 0 {
		r.refuse(refusals)
		return
	}
	if r.request.DryRun {
		for _, s := range d.sites {
			d.finish(s, output.ServerUnchanged, "")
		}
		return
	}
	// The plan is shown and confirmed before a lock is taken
	// (docs/spec/15-cli-and-output.md, CLI-014).
	answer, err := d.request.Events.Confirm(ctx, output.Confirmation{
		Impact: plan.Lines(), Question: plan.Question(), Typed: plan.Typed(), Preset: r.request.Yes,
	}, d.request.Answers)
	if err != nil {
		if d.stopped(ctx) {
			// The question was ended before it was answered.
			return
		}
		d.declined = answer == output.AnswerNo
		d.fail(d.refusal(err))
		return
	}
	// Only a server that holds a named volume is locked.
	holders := plan.Holders()
	d.sites = nil
	for _, s := range r.all {
		if slices.Contains(holders, s.server.Name) {
			d.sites = append(d.sites, s)
			continue
		}
		d.finish(s, output.ServerUnchanged, "the server holds none of the named volumes")
	}
	d.begins(output.PhaseLock)
	if !d.ends(d.taken(ctx)) {
		return
	}
	d.begins(output.PhasePreflight)
	confirmed, checked := r.check(ctx, plan)
	if !d.ends(checked) {
		return
	}
	if len(confirmed.Holders()) == 0 {
		d.emit(output.PhaseFinished{Phase: output.PhaseRollout, State: output.StateSkipped})
		for _, s := range d.sites {
			d.finish(s, output.ServerUnchanged, "the named volumes no longer existed")
		}
		return
	}
	r.rollout(ctx, confirmed)
}

// keep notes the plan, and that each volume of it is still there.
func (r *volumeRemover) keep(plan volumes.Plan) {
	if len(plan.Holders()) == 0 {
		return
	}
	initial := volumes.StateKept
	if r.request.DryRun {
		initial = volumes.StatePlanned
	}
	r.plan = &plan
	for _, server := range plan.Servers {
		r.states[server.Name] = map[string]volumes.State{}
		for _, volume := range server.Volumes {
			r.states[server.Name][volume.Docker] = initial
		}
	}
}

// check makes every check again under the locks and then appends the
// start entries, so that a refusal changes nothing, the audit log
// included. It returns what is left to delete.
func (r *volumeRemover) check(ctx context.Context, plan volumes.Plan) (volumes.Plan, bool) {
	d := r.d
	observed, read := r.observe(ctx, false)
	if !read {
		return plan, false
	}
	confirmed, gone, appeared, refusals := volumes.Confirmed(d.namespace, r.configured, plan, observed)
	for _, s := range d.sites {
		place := output.Place{Phase: output.PhasePreflight, Server: s.server.Name}
		for _, volume := range gone[s.server.Name] {
			r.states[s.server.Name][volume.Docker] = volumes.StateGone
			d.emit(output.Warned{Place: place, Code: warningVolumeGone, Message: "the volume " + volume.Docker + " on " + s.server.Name + " no longer exists: something else deleted it after the plan was shown"})
		}
		for _, volume := range appeared[s.server.Name] {
			d.emit(output.Warned{Place: place, Code: warningVolumeAppeared, Message: "the volume " + volume.Docker + " appeared on " + s.server.Name + " after the plan was shown; it was not confirmed and stays"})
		}
	}
	if len(refusals) > 0 {
		r.refuse(refusals)
		return confirmed, false
	}
	if d.stopped(ctx) || !d.held(ctx) {
		return confirmed, false
	}
	for _, s := range d.sites {
		for _, volume := range confirmed.Server(s.server.Name).Volumes {
			s.volumes = append(s.volumes, volume.Docker)
		}
	}
	if !d.started(ctx) {
		// Nothing was deleted, which the end entries then say.
		for _, s := range d.sites {
			s.volumes = nil
		}
		return confirmed, false
	}
	return confirmed, true
}

// observe reads what every site holds. sized asks for the sizes of the
// volumes as well. It changes nothing, and reports one error for each
// server that could not be observed.
func (r *volumeRemover) observe(ctx context.Context, sized bool) ([]volumes.Observed, bool) {
	d := r.d
	if d.stopped(ctx) {
		return nil, false
	}
	found := make([]volumes.Observed, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		observed, err := r.observeOn(ctx, s, sized)
		found[slices.Index(d.sites, s)] = observed
		return err
	})
	if d.stopped(ctx) {
		return nil, false
	}
	read := true
	for index, s := range d.sites {
		err := errs[index]
		if err == nil {
			continue
		}
		read = false
		var answered *exit.StructuredError
		var invalid *deploy.InputError
		var unsupported *state.UnsupportedFormatError
		if errors.As(err, &invalid) || errors.As(err, &unsupported) || errors.As(err, &answered) {
			d.fail(d.notObserved(s.server.Name, err))
			continue
		}
		d.fail(d.lostBefore(s.server.Name, err, output.PhasePreflight))
	}
	return found, read
}

// observeOn reads what one server holds: its volumes, its containers, and
// the records of the project and environment.
func (r *volumeRemover) observeOn(ctx context.Context, s *site, sized bool) (volumes.Observed, error) {
	d, server := r.d, s.reached
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	observed := volumes.Observed{Server: s.server.Name}
	var err error
	if observed.Survey, err = server.Survey(ctx, d.namespace, ""); err != nil {
		return observed, err
	}
	requestCtx, cancel := server.Clock.WithTimeout(ctx, requestLimit)
	observed.Volumes, err = server.Engine.VolumeList(requestCtx, nil)
	cancel()
	if err != nil {
		return observed, d.asked(s.server.Name, err)
	}
	requestCtx, cancel = server.Clock.WithTimeout(ctx, requestLimit)
	observed.Containers, err = server.Engine.ContainerList(requestCtx, nil)
	cancel()
	if err != nil {
		return observed, d.asked(s.server.Name, err)
	}
	if plan, _ := volumes.Compute(d.namespace, r.configured, r.request.Names, []volumes.Observed{observed}); !sized || len(plan.Holders()) == 0 {
		return observed, nil
	}
	requestCtx, cancel = server.Clock.WithTimeout(ctx, sizeLimit)
	defer cancel()
	// A size is for information only: without one the plan says that it
	// was not reported. A connection that was lost here is found by the
	// next request.
	observed.Sizes, _ = server.Engine.VolumeSizes(requestCtx)
	return observed, nil
}

// rollout deletes the volumes of the plan, one after another. The first
// error ends the work on every server.
func (r *volumeRemover) rollout(ctx context.Context, plan volumes.Plan) {
	d := r.d
	for _, s := range d.sites {
		// From here on the entries name what was deleted.
		s.volumes = nil
	}
	d.begins(output.PhaseRollout)
	for _, s := range d.sites {
		planned := plan.Server(s.server.Name).Volumes
		if len(planned) == 0 {
			d.finish(s, output.ServerUnchanged, "the named volumes no longer existed")
			continue
		}
		if d.stopped(ctx) {
			d.ends(false)
			return
		}
		d.emit(output.ServerStarted{Place: output.Place{Phase: output.PhaseRollout, Server: s.server.Name}})
		if !r.removeOn(ctx, s, planned) {
			d.ends(false)
			return
		}
		d.finish(s, output.ServerSucceeded, "")
	}
	d.ends(true)
}

// removeOn deletes the volumes of one server and reports whether all are
// gone.
func (r *volumeRemover) removeOn(ctx context.Context, s *site, planned []volumes.Volume) bool {
	d := r.d
	place := output.Place{Phase: output.PhaseRollout, Server: s.server.Name}
	states := r.states[s.server.Name]
	for _, volume := range planned {
		if d.stopped(ctx) {
			if len(s.volumes) == 0 {
				d.finish(s, output.ServerNotStarted, "the work of the invocation ended before a volume was deleted")
			} else {
				d.finish(s, output.ServerPartial, "the work of the invocation ended before every volume was deleted")
			}
			return false
		}
		d.emit(output.StepStarted{Place: place, Step: output.StepRemoveVolume})
		gone, err := s.reached.RemoveVolume(ctx, engine.Volume{Name: volume.Docker, Labels: volume.Labels})
		d.emit(output.StepFinished{Place: place, Step: output.StepRemoveVolume, State: stateOf(err), Detail: volume.Docker})
		if gone {
			states[volume.Docker] = volumes.StateDeleted
			s.volumes = append(s.volumes, volume.Docker)
			d.changed = true
			continue
		}
		failure := r.failed(s, volume, err)
		outcome := output.ServerFailed
		switch {
		case states[volume.Docker] == volumes.StateUnknown:
			outcome = output.ServerUnknown
		case len(s.volumes) > 0:
			outcome = output.ServerPartial
		}
		d.fail(failure)
		d.finish(s, outcome, failure.Message)
		return false
	}
	return true
}

// failed returns the error of a deletion, with what was deleted, what was
// kept and what is not known on every server, and the command that
// continues with the names that are left.
func (r *volumeRemover) failed(s *site, volume volumes.Volume, err error) *exit.StructuredError {
	d := r.d
	where := volume.Docker + " on " + s.server.Name
	scope := exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhaseRollout)}
	// An error with nothing deleted is a failure, and after the first
	// deletion the work is done in part.
	class := exit.Failed
	if d.changed {
		class = exit.Partial
	}
	var stopped *deploy.UnknownError
	if errors.As(err, &stopped) {
		if !stopped.Changed {
			return d.lost(s.server.Name, stopped, class, "the deletion of "+where+" was not requested; "+r.progress()+"; "+r.standing())
		}
		r.states[s.server.Name][volume.Docker] = volumes.StateUnknown
		return &exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.VolumeDeletionUnknown,
			Message:  "the outcome of the deletion of the volume " + where + " is not known",
			Scope:    scope,
			Cause:    stopped.Cause.Error(),
			Observed: "the deletion was requested and can still be carried out: it then also deletes a volume that was created meanwhile under this name and that no container uses; nothing further is deleted; " + r.standing(),
			Next:     r.settles(),
		}
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.VolumeDeletionFailed,
		Message:  "the volume " + where + " was not deleted",
		Scope:    scope,
		Cause:    err.Error(),
		Observed: r.progress() + "; " + r.standing(),
		Next:     append([]exit.Action{{Action: "correct the cause"}}, r.settles()...),
	}
}

// progress states whether the command has deleted a volume.
func (r *volumeRemover) progress() string {
	if r.d.changed {
		return "nothing further is deleted on any server"
	}
	return "nothing was deleted on any server"
}

// standing states for every server of the plan what was deleted, what was
// kept and what is not known.
func (r *volumeRemover) standing() string {
	if r.plan == nil {
		return "nothing was deleted"
	}
	var parts []string
	for _, server := range r.plan.Servers {
		var words []string
		for _, kind := range []struct {
			state volumes.State
			word  string
		}{{volumes.StateDeleted, "deleted"}, {volumes.StateGone, "gone before"}, {volumes.StateUnknown, "not known"}, {volumes.StateKept, "kept"}} {
			var names []string
			for _, volume := range server.Volumes {
				if r.states[server.Name][volume.Docker] == kind.state {
					names = append(names, volume.Docker)
				}
			}
			if len(names) > 0 {
				words = append(words, kind.word+": "+strings.Join(names, ", "))
			}
		}
		if len(words) > 0 {
			parts = append(parts, "on "+server.Name+" "+strings.Join(words, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// left returns the names of the command line whose volume is in the given
// state on a server.
func (r *volumeRemover) left(wanted volumes.State) []string {
	if r.plan == nil {
		return nil
	}
	var names []string
	for _, name := range r.plan.Names {
		if slices.ContainsFunc(r.plan.Servers, func(server volumes.Server) bool {
			return slices.ContainsFunc(server.Volumes, func(volume volumes.Volume) bool {
				return volume.Name == name && r.states[server.Name][volume.Docker] == wanted
			})
		}) {
			names = append(names, name)
		}
	}
	return names
}

// settles are the commands that continue an interrupted deletion. A name
// that matches no volume refuses the whole command, so a volume whose
// state is not known is asked for alone, and the others follow in a
// command of their own.
func (r *volumeRemover) settles() []exit.Action {
	unknown := r.left(volumes.StateUnknown)
	kept := slices.DeleteFunc(r.left(volumes.StateKept), func(name string) bool { return slices.Contains(unknown, name) })
	if len(unknown) == 0 && len(kept) == 0 {
		return []exit.Action{{Action: "run the command again", Command: r.command(r.request.Names)}}
	}
	var next []exit.Action
	if len(unknown) > 0 {
		next = append(next, exit.Action{
			Action:  "create no volume of this name before the command was run again and answered: it deletes the volume, or it states that no such volume exists any more",
			Command: r.command(unknown),
		})
	}
	if len(kept) > 0 {
		next = append(next, exit.Action{Action: "then run the command with the names that are left", Command: r.command(kept)})
	}
	return next
}

// plainName is the form of a name that stands in a command line as it is.
var plainName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// command returns the command that deletes the named volumes, with the
// environment and the servers of this invocation.
func (r *volumeRemover) command(names []string) string {
	words := []string{"starshift volume remove"}
	for _, name := range names {
		if !plainName.MatchString(name) {
			return words[0]
		}
		words = append(words, name)
	}
	words = append(words, r.environment()...)
	if r.request.Selected {
		selected := make([]string, 0, len(r.all))
		for _, s := range r.all {
			selected = append(selected, s.server.Name)
		}
		words = append(words, "--servers", strings.Join(selected, ","))
	}
	return strings.Join(words, " ")
}

// environment returns the option that selects the environment, where it
// is not the default one.
func (r *volumeRemover) environment() []string {
	if r.request.Effective == nil || r.request.Effective.Environment == "" || r.request.Effective.Environment == config.DefaultEnvironment {
		return nil
	}
	return []string{"--environment", r.request.Effective.Environment}
}

// end appends the end entries of the audit log, releases the locks and
// returns the result. What it has begun is completed whatever becomes of
// ctx.
func (r *volumeRemover) end(ctx context.Context) VolumeRemoveResult {
	d := r.d
	// A server without an outcome was not started.
	for _, s := range r.all {
		d.finish(s, output.ServerNotStarted, "")
	}
	if d.halt != nil {
		d.fail(r.halted())
	}
	d.closing(context.WithoutCancel(ctx))
	d.sites = r.all
	result := VolumeRemoveResult{Result: d.result(d.class()), Plan: r.plan, DryRun: r.request.DryRun, States: r.states}
	// No container uses a volume that the command deletes, so it changes
	// nothing that serves.
	result.StateAfter = output.AfterUnchanged
	return result
}

// halted returns the error of a command that the work of the invocation
// ended before it was complete: a signal, with the class of the signal, or
// the limit of --timeout (docs/spec/15-cli-and-output.md, CLI-009 and
// CLI-032).
func (r *volumeRemover) halted() *exit.StructuredError {
	d := r.d
	class := exit.Failed
	if d.changed {
		class = exit.Partial
	}
	failure := &exit.StructuredError{
		Class:    class,
		Code:     exit.TimeoutInvocation,
		Message:  "the deletion was stopped in the phase " + string(d.haltPhase) + ", because the limit of --timeout was reached",
		Scope:    exit.Scope{Operation: d.request.Operation, Phase: string(d.haltPhase)},
		Cause:    d.halt.Error(),
		Observed: r.standing(),
		Next:     r.settles(),
	}
	if d.halt.Signal != 0 {
		failure.Class, failure.Code = d.halt.Signal.Class(), exit.InterruptedSignal
		failure.Message = "the deletion was stopped in the phase " + string(d.haltPhase) + ", because a signal arrived"
	}
	return failure
}
