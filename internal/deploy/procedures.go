package deploy

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"

	// The package is named ending here, because the tests of this
	// package have a function stop.
	ending "github.com/brmnl/starshift/internal/stop"
)

// halted returns the reason for which the work of the invocation ended
// before it was complete: a signal, or the limit of the option --timeout.
// It returns nil while the context lasts, and for a context that ended
// for another reason.
func halted(ctx context.Context) *ending.EndError {
	reason, _ := ending.Reason(ctx)
	return reason
}

// Deploy brings an application service without a route to its wanted
// state on the server: a container of the definition runs and is current.
// It is the procedure of the design, section 5.2 for StartFirst and
// section 5.3 for StopFirst, and it starts at the observation in every
// run (section 5.7).
//
// A service that is stopped on purpose gets no container: its record
// follows the release, its stop is completed where its kept container
// runs, and the kept container is removed when the definition differs
// (section 5.6).
//
// When the work of the invocation ends while the procedure runs, by a
// signal or by the limit of --timeout, the procedure stops in an orderly
// way (design, section 7.2, rule 4; docs/spec/15-cli-and-output.md,
// CLI-032). No request that was sent and no write of the state directory
// is cut off. A service whose new container is not yet current, and that
// is not past its point of no return, has failed: the wait for readiness
// is cancelled, the new container is removed and its log tail kept, and
// the current container keeps serving. A service whose new container is
// current, or that is past its point of no return, is completed.
func (s *Server) Deploy(ctx context.Context, service Service) (Outcome, error) {
	if err := service.validate(); err != nil {
		return Outcome{}, err
	}
	r, err := s.begin(service.Target, service.Definition.Release)
	if err != nil {
		return Outcome{}, err
	}
	if service.Definition.routed() {
		return r.deployRouted(ctx, service)
	}
	// What the procedure has begun is completed whatever becomes of ctx.
	work := context.WithoutCancel(ctx)
	// A service whose release names no route, and for which the ingress
	// still holds an entry, has its routes withdrawn (design, section
	// 5.2).
	if service.RoutedBefore {
		if before, err := r.routedBefore(work); err != nil {
			return r.out, err
		} else if before {
			return r.withdrawRoutes(ctx, service)
		}
	}
	// Steps 1 and 2: observe and clear.
	obs, err := r.observe(work)
	if err != nil {
		return r.out, err
	}
	if err := r.clearAll(work, obs); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	// Step 3: compare.
	if obs.record != nil && obs.record.Wanted == state.WantedStopped {
		return r.keepStopped(work, obs, service.Definition)
	}
	if service.unchanged(obs) {
		r.out.Action, r.out.Result = ActionUnchanged, state.ResultDone
		return r.out, nil
	}
	r.out.Action = ActionReplace
	if obs.current == nil {
		r.out.Action = ActionCreate
	}
	// Nothing is begun for the service once the work has ended.
	if reason := halted(ctx); reason != nil {
		r.out.Result = state.ResultFailed
		f := &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
		return r.out, r.failed(f, exit.Failed, f.note+"; "+obs.serving(), r.again())
	}
	if service.Mode == StopFirst {
		return r.stopFirst(ctx, obs, service)
	}
	return r.startFirst(ctx, obs, service)
}

// unchanged reports whether nothing is to be done for the service: it is
// wanted running, carries no mark, and its current container runs with
// the wanted definition hash and image. With Recreate the container must
// also be one of the wanted release.
func (s Service) unchanged(obs *observation) bool {
	record := obs.record
	if record == nil || record.Wanted != state.WantedRunning || record.Replacing || obs.current == nil {
		return false
	}
	current := *obs.current
	if current.State != engine.StateRunning || !s.Definition.matches(current) {
		return false
	}
	return !s.Recreate || current.Labels[LabelRelease] == s.Definition.Release
}

// leftoverStays turns the error of a clearing into the error of the
// procedure: a removal that is not confirmed fails the service, and
// nothing is created for it (rule R2).
func (r *run) leftoverStays(obs *observation, err error) error {
	var notRemoved *failure
	if !errors.As(err, &notRemoved) {
		return err
	}
	r.out.Result = state.ResultFailed
	return r.failed(notRemoved, exit.Failed, "nothing else was done for the service; "+obs.serving(), removeFirst())
}

// noContainer is the observed state of a service that a stop-first
// replacement left with the mark: "If a removal is not confirmed or no
// container becomes ready, the mark stays and the service has no
// container" (design, section 5.3).
const noContainer = "the service is being replaced and has no container"

// startFirst replaces the container of the service start-first (design,
// section 5.2, steps 4 to 6).
func (r *run) startFirst(ctx context.Context, obs *observation, service Service) (Outcome, error) {
	definition := service.Definition
	former := obs.current
	// Every write, and the retirement of the former container, is
	// completed whatever becomes of ctx. Only the creation ends with it.
	work := context.WithoutCancel(ctx)
	// The record of a service is written before its first container is
	// created (design, section 3.3).
	if obs.record == nil || obs.record.Wanted != state.WantedRunning {
		err := r.write(work, obs, func(record *state.Service) {
			record.Wanted, record.Release = state.WantedRunning, definition.Release
			record.Container, record.Replacing = nil, false
		})
		if err != nil {
			return r.out, err
		}
	}
	// Step 4: create. On a failure the current container is untouched.
	keep := ""
	if former != nil {
		keep = former.ID
	}
	container, err := r.create(ctx, definition, keep)
	if err != nil {
		var failedStep *failure
		if !errors.As(err, &failedStep) {
			return r.out, err
		}
		r.out.Result = state.ResultFailed
		return r.out, r.failed(failedStep, exit.Failed, failedStep.note+"; "+obs.serving(), r.again())
	}
	// Step 5: make current. The current container changes by this write.
	if err := r.promote(work, obs, definition.Release, container); err != nil {
		return r.out, err
	}
	r.out.Result = state.ResultDone
	// Step 6: retire the former current container. A removal that is not
	// confirmed here does not fail the service.
	if former != nil {
		if err := r.retireFormer(work, *former); err != nil {
			return r.out, err
		}
	}
	return r.out, nil
}

// promote makes a container that became ready the current container of
// the service: one durable write of the record, which also clears the
// mark.
func (r *run) promote(ctx context.Context, obs *observation, release string, c created) error {
	return r.write(ctx, obs, func(record *state.Service) {
		record.Wanted, record.Release = state.WantedRunning, release
		record.Container = &state.Container{ID: c.id, Name: c.name}
		record.Replacing = false
	})
}

// retireFormer retires a container after the service reached its state
// without it. A removal that is not confirmed is kept in the outcome and
// is no error of the procedure.
func (r *run) retireFormer(ctx context.Context, former engine.ContainerSummary) error {
	err := r.retire(ctx, subjectOf(former))
	var notRemoved *failure
	if !errors.As(err, &notRemoved) {
		return err
	}
	r.out.Retirement = r.failed(notRemoved, exit.LiveWithFailures,
		fmt.Sprintf("the service is in its wanted state; the container %q is a leftover that the next run removes first", former.Name), removeFirst())
	return nil
}

// stopFirst replaces the container of the service stop-first (design,
// section 5.3, steps 2 to 6).
func (r *run) stopFirst(ctx context.Context, obs *observation, service Service) (Outcome, error) {
	definition := service.Definition
	old := obs.current
	served := old != nil && old.State == engine.StateRunning
	keep := ""
	if old != nil {
		keep = old.ID
	}
	// Past the point of no return the replacement is completed whatever
	// becomes of ctx: the old container is retired, and the new one is
	// created, awaited within its readiness timeout and made current.
	halt := ctx
	ctx = context.WithoutCancel(ctx)
	// Step 2: no other container writes to the storage of the service.
	if _, err := r.exclusive(ctx, obs, definition, keep); err != nil {
		return r.out, err
	}
	// The work may have ended while the storage was checked: the point of
	// no return is not passed then.
	if reason := halted(halt); reason != nil {
		r.out.Result = state.ResultFailed
		f := &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
		return r.out, r.failed(f, exit.Failed, f.note+"; "+obs.serving(), r.again())
	}
	// Step 3: the point of no return. The mark is one durable write; a
	// run that finds the mark of the wanted release continues from it.
	marked := obs.record != nil && obs.record.Replacing && obs.record.Wanted == state.WantedRunning && obs.record.Release == definition.Release
	if !marked {
		err := r.write(ctx, obs, func(record *state.Service) {
			record.Wanted, record.Release = state.WantedRunning, definition.Release
			record.Container, record.Replacing = nil, true
		})
		if err != nil {
			return r.out, err
		}
	}
	// From here on a failure leaves the service without a container: 5
	// when its container was serving, and 1 when nothing was serving.
	class := exit.Failed
	if served {
		class = exit.Partial
	}
	// Step 4: retire the old container.
	if old != nil {
		if err := r.retire(ctx, subjectOf(*old)); err != nil {
			var notRemoved *failure
			if !errors.As(err, &notRemoved) {
				return r.out, err
			}
			r.out.Result = state.ResultFailed
			return r.out, r.failed(notRemoved, class, noContainer+fmt.Sprintf("; the old container %q may still run", old.Name), r.withoutContainer())
		}
	}
	// Step 5: create the new container.
	container, err := r.create(ctx, definition, "")
	if err != nil {
		var failedStep *failure
		if !errors.As(err, &failedStep) {
			return r.out, err
		}
		r.out.Result = state.ResultFailed
		return r.out, r.restore(ctx, obs, service, failedStep, class)
	}
	// Step 6: make current.
	if err := r.promote(ctx, obs, definition.Release, container); err != nil {
		return r.out, err
	}
	r.out.Result = state.ResultDone
	return r.out, nil
}

// restore handles a new container that failed after the point of no
// return (design, section 5.3, step 5). Where the retired container was
// of another release than the wanted one, and the caller gave the
// definition that the records hold for it, a container of that definition
// is created in the same way and made current: the service has failed,
// and what served before serves again (exit class 1). Otherwise the mark
// stays and the service has no container; where the caller withheld that
// definition because it names a secret that the configuration no longer
// gives, the error names the secret.
//
// The definition is that of the retired container where the release of
// its record created the container, or where the container carries its
// definition hash and its image: later releases that left the service
// unchanged record the definition of a container that an earlier release
// created (REL-007, REL-016). The new container carries the release of
// the record.
func (r *run) restore(ctx context.Context, obs *observation, service Service, failed *failure, class exit.Class) error {
	old, previous := obs.current, service.Former
	if previous == nil && len(service.Withheld) > 0 && old != nil && old.Labels[LabelRelease] != service.Definition.Release {
		// The definition of the former release names a secret that the
		// configuration no longer gives to the service on the server: no
		// container of it is created (REL-016, SCT-026).
		observed := fmt.Sprintf("%s; the former definition was not started again, because it names %s, which the configuration no longer gives to the service on %s; %s",
			failed.note, secretWords(service.Withheld), r.server.Name, noContainer)
		return r.failed(failed, class, observed, r.withoutContainer())
	}
	if old == nil || previous == nil || previous.Release == service.Definition.Release || old.Labels[LabelRelease] == service.Definition.Release ||
		(previous.Release != old.Labels[LabelRelease] && !previous.matches(*old)) {
		return r.failed(failed, class, failed.note+"; "+noContainer, r.withoutContainer())
	}
	container, err := r.create(ctx, *previous, "")
	if err != nil {
		var second *failure
		if !errors.As(err, &second) {
			return err
		}
		observed := fmt.Sprintf("%s; a container of the release %s did not become ready either: %s; %s", failed.note, previous.Release, second.text, noContainer)
		return r.failed(failed, class, observed, r.withoutContainer())
	}
	if err := r.promote(ctx, obs, previous.Release, container); err != nil {
		return err
	}
	observed := fmt.Sprintf("%s; a new container of the release %s serves, %q", failed.note, previous.Release, container.name)
	return r.failed(failed, exit.Failed, observed, r.again())
}

// secretWords names secrets in words: "the secret a" or "the secrets a,
// b".
func secretWords(names []string) string {
	if len(names) == 1 {
		return "the secret " + names[0]
	}
	return "the secrets " + strings.Join(names, ", ")
}

// exclusive checks that no container other than the current container of
// the service has a volume or a bind mount of the definition mounted for
// writing, where the mount is writable and not shared (design, section
// 5.3, step 2; docs/spec/09-stateful-services-and-storage.md, DAT-028).
// The daemon excludes none (F-539). A container counts when it runs, is
// paused or restarts. keep holds the identifiers of the containers that do
// not count: the current container of the service, which the operation
// replaces, and the leftovers that it removes first. It returns the sources
// of other containers that were compared as they are written: the preflight
// phase warns of them, and the check before the creation does not again.
func (r *run) exclusive(ctx context.Context, obs *observation, definition Definition, keep ...string) ([]Uncompared, error) {
	var guarded []engine.Mount
	for _, mount := range definition.Mounts {
		storage := mount.Type == engine.MountVolume || mount.Type == engine.MountBind
		if storage && !mount.ReadOnly && !mount.Shared && mount.Source != "" {
			guarded = append(guarded, mount.Mount)
		}
	}
	if len(guarded) == 0 {
		return nil, nil
	}
	listed, err := r.list(ctx, nil)
	switch {
	case err == nil:
	case lostServer(err):
		return nil, r.unknown(stepObserve, err)
	default:
		r.out.Result = state.ResultFailed
		return nil, r.notObserved(exit.Failed, err)
	}
	used, uncompared, err := r.conflictOf(ctx, guarded, listed, keep)
	if err != nil || used == nil {
		return uncompared, err
	}
	r.out.Result = state.ResultFailed
	return nil, &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.MountInUse,
		Message:  "another container writes to storage of " + r.target.Name,
		Scope:    r.scope(),
		Cause:    used.words("service"),
		Observed: "nothing was changed for the service; " + obs.serving(),
		Next: []exit.Action{
			{Action: "stop the other container, or declare the mount as shared where the application allows it, then deploy again", Command: "starshift deploy"},
		},
	}
}

// sameStorage reports whether two mounts use the same storage: the same
// volume, or bind sources of which one contains the other.
func sameStorage(a, b engine.Mount) bool {
	switch {
	case a.Type != b.Type:
		return false
	case a.Type == engine.MountVolume:
		return a.Source == b.Source
	case a.Type == engine.MountBind:
		return overlap(a.Source, b.Source)
	default:
		return false
	}
}

// overlap reports whether one of two absolute paths contains the other.
// Their symbolic links were resolved before, where the server states them.
func overlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	contains := func(outer, inner string) bool {
		return outer == inner || outer == "/" || strings.HasPrefix(inner, outer+"/")
	}
	return contains(a, b) || contains(b, a)
}

// keepStopped handles a service that is stopped on purpose in a run that
// would otherwise replace it (design, section 5.6). Nothing is created.
// A kept container that runs is stopped. A kept container of another
// definition is taken out by one durable write and then removed; the
// record gets the new release.
func (r *run) keepStopped(ctx context.Context, obs *observation, definition Definition) (Outcome, error) {
	r.out.Action, r.out.Result = ActionUnchanged, state.ResultStopped
	kept := obs.current
	if kept == nil {
		// The release of the record applies while the service has no
		// current container.
		if obs.record.Release == definition.Release && obs.record.Container == nil {
			return r.out, nil
		}
		r.out.Action = ActionRecord
		return r.out, r.takeOut(ctx, obs, definition.Release)
	}
	// A kept container that runs was left by an interrupted stop, whose
	// steps are repeated.
	if runs(kept.State) {
		r.out.Action = ActionStop
		if _, err := r.halt(ctx, subjectOf(*kept)); err != nil {
			return r.out, err
		}
	}
	if definition.matches(*kept) {
		return r.out, nil
	}
	r.out.Action = ActionRecord
	if err := r.takeOut(ctx, obs, definition.Release); err != nil {
		return r.out, err
	}
	// Rule R4, step 5: the container does not run and is removed.
	err := r.remove(ctx, subjectOf(*kept))
	var notRemoved *failure
	if !errors.As(err, &notRemoved) {
		return r.out, err
	}
	r.out.Retirement = r.failed(notRemoved, exit.LiveWithFailures,
		fmt.Sprintf("the service is stopped on purpose; the container %q is a leftover that the next run removes first", kept.Name), removeFirst())
	return r.out, nil
}

// takeOut writes the record of a stopped service without a container and
// with a release.
func (r *run) takeOut(ctx context.Context, obs *observation, release string) error {
	return r.write(ctx, obs, func(record *state.Service) {
		record.Release = release
		record.Container = nil
	})
}

// Stop stops a service on purpose (design, section 5.6): the record is
// written with wanted stopped before anything else changes, and the
// container is then stopped and kept, so that its log stays readable. It
// stays the current container. A run that finds the service recorded as
// stopped performs what is missing.
//
// drain is the drain timeout of the service, for a service with a route:
// the time that the requests to its container have to end after its routes
// answer 503 (docs/spec/06-ingress.md, ING-032). No record holds it, so
// the caller takes it from the configuration.
func (s *Server) Stop(ctx context.Context, target Target, drain time.Duration) (Outcome, error) {
	r, err := s.begin(target, "")
	if err != nil {
		return Outcome{}, err
	}
	// What the procedure has begun is completed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	// A service with a route is stopped with its routes.
	if routed, err := r.routedBefore(ctx); err != nil {
		return r.out, err
	} else if routed {
		return r.stopRouted(ctx, drain)
	}
	// Step 1: observe and clear.
	obs, err := r.observe(ctx)
	if err != nil {
		return r.out, err
	}
	if obs.record == nil || obs.record.Wanted == state.WantedRemoved {
		return r.out, r.notDeployed()
	}
	r.release = obs.record.Release
	if err := r.clearAll(ctx, obs); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	r.out.Action = ActionUnchanged
	// Step 2: the record, with the container unchanged.
	if obs.record.Wanted != state.WantedStopped {
		r.out.Action = ActionStop
		err := r.write(ctx, obs, func(record *state.Service) { record.Wanted = state.WantedStopped })
		if err != nil {
			return r.out, err
		}
	}
	// Step 4: stop the container. It is not removed.
	if obs.current != nil {
		changed, err := r.halt(ctx, subjectOf(*obs.current))
		if changed {
			r.out.Action = ActionStop
		}
		if err != nil {
			return r.out, err
		}
	}
	r.out.Result = state.ResultStopped
	return r.out, nil
}

// notDeployed returns the refusal of a command for a service that has no
// record on the server.
func (r *run) notDeployed() *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ServiceNotDeployed,
		Message:  "the service " + r.target.Name + " is not deployed on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    "the server holds no record of the service, or a record of its removal",
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "deploy the service", Command: "starshift deploy"}},
	}
}

// Remove removes a service from the server (design, section 5.6): the
// record is written with wanted removed and without a container, the
// former current container is retired, and the record is deleted. A
// service that has no record and no container is removed already.
func (s *Server) Remove(ctx context.Context, target Target) (Outcome, error) {
	r, err := s.begin(target, "")
	if err != nil {
		return Outcome{}, err
	}
	// What the procedure has begun is completed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	// Step 1: observe and clear.
	obs, err := r.observe(ctx)
	if err != nil {
		return r.out, err
	}
	if obs.record == nil {
		r.out.Action, r.out.Result = ActionUnchanged, state.ResultDone
		return r.out, nil
	}
	r.release = obs.record.Release
	r.out.Action = ActionRemove
	if err := r.clearAll(ctx, obs); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	// Step 2: the record, without a container in the same write.
	former := obs.current
	if obs.record.Wanted != state.WantedRemoved || obs.record.Container != nil || obs.record.Replacing {
		err := r.write(ctx, obs, func(record *state.Service) {
			record.Wanted = state.WantedRemoved
			record.Container, record.Replacing = nil, false
		})
		if err != nil {
			return r.out, err
		}
	}
	// Step 4: retire the former current container.
	if former != nil {
		if err := r.retire(ctx, subjectOf(*former)); err != nil {
			var notRemoved *failure
			if !errors.As(err, &notRemoved) {
				return r.out, err
			}
			r.out.Result = state.ResultFailed
			observed := fmt.Sprintf("the service is recorded as removed; its container %q may still run", former.Name)
			return r.out, r.failed(notRemoved, exit.Partial, observed, removeFirst())
		}
	}
	// Step 5: delete the record.
	if err := r.change(r.server.Directory.RemoveFile(ctx, obs.file)); err != nil {
		return r.out, r.unknown(stepRecord, err)
	}
	r.out.Result = state.ResultDone
	return r.out, nil
}
