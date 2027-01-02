package deploy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/state"
)

// This file holds the procedures of a service with a route beside the
// start-first replacement of routed.go: the withdrawal of the routes of a
// service whose release no longer names one (design, section 5.2), the
// stop-first replacement with a route (section 5.3), and a service with a
// route that is stopped on purpose (section 5.6).

// The wait for the certificates of the host names of the mode auto that
// an activation added (docs/spec/07-tls-and-request-handling.md,
// TLS-005).
const (
	stepCertificate  = "wait_certificate"
	certificateWait  = 60 * time.Second
	certificatePause = 2 * time.Second
	// certificateErrors is the number of issuance errors that a warning
	// quotes.
	certificateErrors = 3
	// codeCertificatePending is the identifier of the warning.
	codeCertificatePending = "tls.certificate_pending"
)

// autoHosts returns the host names of the routes with the mode auto.
func autoHosts(routes []ingress.Route) []string {
	var hosts []string
	for _, route := range routes {
		if route.TLS == rendered.TLSAuto {
			hosts = append(hosts, route.Hosts...)
		}
	}
	return hosts
}

// awaitCertificates waits up to 60s until the ingress holds, for every
// host name of the mode auto that the routes of the definition add to
// those that the entry of before had, a certificate that is valid now
// (TLS-005). The presence of a certificate is never a condition: a host
// name that is still pending gives the warning tls.certificate_pending
// with the most recent issuance errors of the log of the ingress, and
// the procedure ends as it otherwise would.
func (r *run) awaitCertificates(ctx context.Context, before *view, definition Definition) {
	var had []string
	if before != nil && before.has {
		had = autoHosts(before.entry.Routes)
	}
	var added []string
	for _, host := range autoHosts(definition.Routes) {
		if !slices.Contains(had, host) && !slices.Contains(added, host) {
			added = append(added, host)
		}
	}
	if len(added) == 0 || r.server.Ingress == nil {
		return
	}
	observed, err := r.server.Ingress.Observe(ctx)
	if err != nil || observed.Container == nil {
		return
	}
	container := observed.Container.ID
	done := r.step(stepCertificate, certificateWait)
	deadline := r.server.now().Add(certificateWait)
	pending := added
	for len(pending) > 0 {
		var still []string
		for _, host := range pending {
			held, _, err := r.server.Ingress.Certificate(ctx, container, host)
			if err != nil || !held {
				still = append(still, host)
			}
		}
		pending = still
		if len(pending) == 0 || !r.server.now().Before(deadline) {
			break
		}
		if err := r.server.Clock.Sleep(ctx, certificatePause); err != nil {
			break
		}
	}
	done(nil)
	for _, host := range pending {
		text := fmt.Sprintf("the ingress holds no certificate for %s after %s; issuance continues in the background, and a TLS handshake for the host name fails until it has one", host, certificateWait)
		if issued, err := r.server.Ingress.IssuanceErrors(ctx, container, host, certificateErrors); err == nil && len(issued) > 0 {
			text += "; the most recent issuance errors: " + strings.Join(issued, "; ")
		}
		r.out.Warnings = append(r.out.Warnings, Warning{Code: codeCertificatePending, Message: text, Host: host})
	}
}

// routedBefore reports whether the live generation of the ingress holds
// an entry for the service: the service had a route on the server, and
// the entry defines its current container until an activation drops it
// (design, section 4.2). It changes nothing and needs no lock. A server
// without an ingress holds none.
func (r *run) routedBefore(ctx context.Context) (bool, error) {
	if r.server.Ingress == nil {
		return false, nil
	}
	live, found, err := r.server.Ingress.Live(ctx)
	if err == nil && found {
		var site ingress.Site
		site, found, err = r.server.Ingress.Site(ctx, live, r.target.Namespace)
		if err == nil && found {
			_, found = site.Services[r.target.Name]
		}
	}
	switch {
	case errors.Is(err, ingress.ErrUnreadable):
		return false, r.unreadableIngress(err)
	case err != nil:
		return false, r.unknown(stepObserve, err)
	}
	return found, nil
}

// activate makes one activation for the entry of the service under the
// server-wide lock, after the ingress was settled: entry becomes the entry
// of the service, and nil drops it. A pointer that is not empty is the
// upstream alias that the pointer file of the service receives before
// the generation is loaded. It returns the ingress container as it runs
// afterwards, from which the readiness of a new container is probed.
func (r *run) activate(ctx context.Context, entry *ingress.Entry, pointer string) (*engine.ContainerSummary, error) {
	var running *engine.ContainerSummary
	err := r.serverWide(ctx, func() error {
		settled, err := r.server.Ingress.Settle(ctx)
		if err != nil {
			return r.ofIngress(err, "")
		}
		if settled.State != ingress.Running {
			return r.ofIngress(r.server.Ingress.NotRunning(settled.Problem), "")
		}
		running = settled.Container
		activation := ingress.Activation{
			Namespace: r.target.Namespace,
			Change: func(site *ingress.Site) {
				if entry == nil {
					delete(site.Services, r.target.Name)
					return
				}
				if site.Services == nil {
					site.Services = map[string]ingress.Entry{}
				}
				site.Services[r.target.Name] = *entry
				// A changed setting of a host name holds for the routes of
				// every service at once (TLS-002).
				site.Align(r.target.Name)
			},
		}
		if pointer != "" {
			activation.Pointers = map[string]string{r.target.Name: pointer}
		}
		if err := r.allowed(ctx, stepRoute); err != nil {
			return err
		}
		if _, err := r.server.Ingress.Activate(ctx, settled, activation); err != nil {
			return r.ofIngress(err, "")
		}
		// The ingress container may have been replaced to settle the
		// activation.
		if again, err := r.server.Ingress.Observe(ctx); err == nil && again.Container != nil {
			running = again.Container
		}
		return nil
	})
	return running, err
}

// dropPointer deletes the pointer file of the service, which no entry
// uses any more (design, section 5.6, removal, step 5).
func (r *run) dropPointer(ctx context.Context) error {
	return r.serverWide(ctx, func() error {
		if err := r.change(r.server.Directory.RemoveFile(ctx, ingress.PointerFile(r.target.Namespace, r.target.Name))); err != nil {
			return r.unknown(stepRoute, err)
		}
		return nil
	})
}

// drainContainer waits until no request that the ingress admitted to a
// container that served the routes of the service is left, as drainFormer
// does. The target is the current target of the answer of the switch
// module to the load of the observation, or one that it still holds.
func (r *run) drainContainer(ctx context.Context, obs *observation, ingressID string, c engine.ContainerSummary, timeout time.Duration) error {
	if !obs.view.asked || ingressID == "" {
		return nil
	}
	loaded := obs.view.loaded
	if current := loaded.Current; current.Upstream == aliasOf(r.target, c.Name) {
		// The container was the current target: the drain treats it as a
		// former one, which it now is.
		loaded.Replaced = &current
	}
	return r.drainFormer(ctx, loaded, ingressID, c, timeout)
}

// ingressOf returns the identifier of the ingress container of the
// observation, or an empty text.
func ingressOf(obs *observation) string {
	if obs.view == nil || obs.view.ingress.Container == nil {
		return ""
	}
	return obs.view.ingress.Container.ID
}

// withdrawRoutes brings a service whose release names no route to its
// wanted state on a server whose ingress still holds an entry for it
// (design, section 5.2; docs/spec/06-ingress.md, ING-023;
// docs/spec/04-deployment-and-releases.md, REL-021). A start-first
// replacement creates the new container and writes the record that names
// it, which does not count while the entry exists; the activation that
// drops the entry is the point at which the current container changes.
// The former container is then drained and retired, and the pointer file
// is deleted. A stop-first replacement writes the mark into the record
// and drops the entry, after which the replacement continues as one
// without a route.
func (r *run) withdrawRoutes(ctx context.Context, service Service) (Outcome, error) {
	definition := service.Definition
	work := context.WithoutCancel(ctx)
	// Steps 1 and 2: observe and clear, as a service with a route.
	obs, err := r.observeRouted(work, true)
	if err != nil {
		return r.out, err
	}
	if err := r.clearRouted(work, obs, definition.Drain); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	if obs.record != nil && obs.record.Wanted == state.WantedStopped {
		return r.keepStoppedRouted(work, obs, definition)
	}
	former := obs.current
	r.out.Action = ActionReplace
	if former == nil {
		r.out.Action = ActionCreate
	}
	if reason := halted(ctx); reason != nil {
		r.out.Result = state.ResultFailed
		f := &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
		return r.out, r.failed(f, exit.Failed, f.note+"; "+obs.serving(), r.again())
	}
	ingressID := ingressOf(obs)
	if service.Mode == StopFirst {
		// The mark is written into the record, which counts once the
		// entry is gone; the activation that drops the entry is the point
		// of no return (design, section 5.3, step 3).
		err := r.write(work, obs, func(record *state.Service) {
			record.Wanted, record.Release = state.WantedRunning, definition.Release
			record.Container, record.Replacing = nil, true
		})
		if err != nil {
			return r.out, err
		}
		if err := r.withdrawEntry(work, obs); err != nil {
			return r.out, err
		}
		if former != nil {
			if err := r.drainContainer(work, obs, ingressID, *former, definition.Drain); err != nil {
				return r.out, err
			}
		}
		if err := r.dropPointer(work); err != nil {
			return r.out, err
		}
		// The replacement continues as one without a route: the old
		// container is retired and the new one created (section 5.3,
		// steps 4 to 6).
		plain, err := r.observe(work)
		if err != nil {
			return r.out, err
		}
		if former != nil && plain.current == nil {
			plain.current = former
			plain.leftovers = slices.DeleteFunc(plain.leftovers, func(c engine.ContainerSummary) bool { return c.ID == former.ID })
		}
		return r.stopFirst(ctx, plain, service)
	}

	// Step 4: create. On a failure the current container is untouched.
	if obs.record == nil || obs.record.Wanted != state.WantedRunning {
		err := r.write(work, obs, func(record *state.Service) {
			record.Wanted, record.Release = state.WantedRunning, definition.Release
			record.Container, record.Replacing = nil, false
		})
		if err != nil {
			return r.out, err
		}
	}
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
	// Step 5: the record names the new container, and the activation that
	// drops the entry makes it current.
	if err := r.promote(work, obs, definition.Release, container); err != nil {
		return r.out, err
	}
	if err := r.withdrawEntry(work, obs); err != nil {
		var failedStep *failure
		if errors.As(err, &failedStep) {
			// The entry stays, and with it the current container: the new
			// container is removed (ING-033).
			if discarded := r.discard(work, container, failedStep); !errors.As(discarded, &failedStep) {
				return r.out, discarded
			}
			r.out.Result = state.ResultFailed
			return r.out, r.failed(failedStep, exit.Failed, failedStep.note+"; "+obs.serving(), r.again())
		}
		return r.out, err
	}
	r.out.Current = &state.Container{ID: container.id, Name: container.name}
	r.out.Result = state.ResultDone
	// Step 6: drain and retire the former current container, and delete
	// the pointer file.
	if former != nil {
		if err := r.drainContainer(work, obs, ingressID, *former, definition.Drain); err != nil {
			return r.out, err
		}
	}
	if err := r.dropPointer(work); err != nil {
		return r.out, err
	}
	if former != nil {
		if err := r.retireFormer(work, *former); err != nil {
			return r.out, err
		}
	}
	return r.out, nil
}

// withdrawEntry drops the entry of the service from the ingress
// configuration, as one activation.
func (r *run) withdrawEntry(ctx context.Context, obs *observation) error {
	applied := r.step(stepRemoveRoute, 0)
	_, err := r.activate(ctx, nil, "")
	applied(err)
	if err == nil {
		obs.view.has = false
	}
	return err
}

// stopFirstRouted replaces the container of a service with a route
// stop-first (design, section 5.3; docs/spec/06-ingress.md, ING-024).
// The point of no return is the activation whose entry has no upstream
// and is marked as being replaced: the routes answer 503. The old
// container is drained and retired, the new one is created and probed
// from the ingress container, and the pointer file that names it is
// written before the activation that gives the entry its upstream again.
func (r *run) stopFirstRouted(ctx context.Context, obs *observation, service Service) (Outcome, error) {
	definition := service.Definition
	old := obs.current
	served := old != nil && runs(old.State)
	keep := ""
	if old != nil {
		keep = old.ID
	}
	halt := ctx
	work := context.WithoutCancel(ctx)
	// Step 2: no other container writes to the storage of the service.
	if _, err := r.exclusive(work, obs, definition, keep); err != nil {
		return r.out, err
	}
	if reason := halted(halt); reason != nil {
		r.out.Result = state.ResultFailed
		f := &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
		return r.out, r.failed(f, exit.Failed, f.note+"; "+obs.serving(), r.again())
	}
	ingressID := ingressOf(obs)
	// Step 3: the point of no return. A run that finds the mark with the
	// routes of the definition continues from it.
	mark := ingress.Entry{Routes: slices.Clone(definition.Routes), Replacing: true}
	marked := obs.view.has && obs.view.entry.Upstream == nil && ingress.SameEntry(obs.view.entry, mark)
	probing := obs.view.ingress.Container
	if !marked {
		applied := r.step(stepRoute, 0)
		running, err := r.activate(work, &mark, "")
		applied(err)
		var failedStep *failure
		switch {
		case errors.As(err, &failedStep):
			r.out.Result = state.ResultFailed
			failedStep.note = "nothing was changed for the service"
			return r.out, r.failed(failedStep, exit.Failed, failedStep.note+"; "+obs.serving(), r.again())
		case err != nil:
			return r.out, err
		}
		probing = running
	}
	class := exit.Failed
	if served {
		class = exit.Partial
	}
	// Step 4: drain and retire the old container.
	if old != nil {
		if err := r.drainContainer(work, obs, ingressID, *old, definition.Drain); err != nil {
			return r.out, err
		}
		if err := r.retire(work, subjectOf(*old)); err != nil {
			var notRemoved *failure
			if !errors.As(err, &notRemoved) {
				return r.out, err
			}
			r.out.Result = state.ResultFailed
			return r.out, r.failed(notRemoved, class, noContainer+fmt.Sprintf("; the old container %q may still run; the routes answer 503", old.Name), r.withoutContainer())
		}
	}
	// Step 5: create the new container, probed from the ingress
	// container.
	r.probing = probing
	container, err := r.create(work, definition, "")
	if err != nil {
		var failedStep *failure
		if !errors.As(err, &failedStep) {
			return r.out, err
		}
		r.out.Result = state.ResultFailed
		return r.out, r.restoreRouted(work, obs, service, failedStep, class)
	}
	// Step 6: make current.
	if err := r.makeCurrent(work, obs, definition, container); err != nil {
		var failedStep *failure
		if !errors.As(err, &failedStep) {
			return r.out, err
		}
		r.out.Result = state.ResultFailed
		if discarded := r.discard(work, container, failedStep); !errors.As(discarded, &failedStep) {
			return r.out, discarded
		}
		return r.out, r.failed(failedStep, class, failedStep.note+"; "+noContainer+"; the routes answer 503", r.withoutContainer())
	}
	r.out.Result = state.ResultDone
	r.awaitCertificates(work, obs.view, definition)
	return r.out, nil
}

// makeCurrent makes a container of a service with a route that became
// ready after a point of no return current: the pointer file that names
// it, then the activation that gives the entry its upstream and clears
// the mark (design, section 5.3, step 6), then the record.
func (r *run) makeCurrent(ctx context.Context, obs *observation, definition Definition, c created) error {
	entry := definition.entry()
	applied := r.step(stepRoute, 0)
	_, err := r.activate(ctx, &entry, aliasOf(r.target, c.name))
	applied(err)
	if err != nil {
		return err
	}
	r.out.Current = &state.Container{ID: c.id, Name: c.name}
	return r.promote(ctx, obs, definition.Release, c)
}

// restoreRouted handles a new container of a service with a route that
// failed after the point of no return, as restore does: where the old
// container was of another release, a container of the definition that
// the records hold for it is created, probed and made current, and the
// service has failed (exit class 1). Otherwise the mark stays: the
// routes answer 503 and the service has no container.
func (r *run) restoreRouted(ctx context.Context, obs *observation, service Service, failed *failure, class exit.Class) error {
	old, previous := obs.current, service.Former
	if old == nil || previous == nil || !previous.routed() || previous.Release == service.Definition.Release || old.Labels[LabelRelease] == service.Definition.Release ||
		(previous.Release != old.Labels[LabelRelease] && !previous.matches(*old)) {
		return r.failed(failed, class, failed.note+"; "+noContainer+"; the routes answer 503", r.withoutContainer())
	}
	container, err := r.create(ctx, *previous, "")
	if err != nil {
		var second *failure
		if !errors.As(err, &second) {
			return err
		}
		observed := fmt.Sprintf("%s; a container of the release %s did not become ready either: %s; %s; the routes answer 503", failed.note, previous.Release, second.text, noContainer)
		return r.failed(failed, class, observed, r.withoutContainer())
	}
	if err := r.makeCurrent(ctx, obs, *previous, container); err != nil {
		var second *failure
		if !errors.As(err, &second) {
			return err
		}
		if discarded := r.discard(ctx, container, second); !errors.As(discarded, &second) {
			return discarded
		}
		return r.failed(failed, class, failed.note+"; "+noContainer+"; the routes answer 503", r.withoutContainer())
	}
	observed := fmt.Sprintf("%s; a new container of the release %s serves, %q", failed.note, previous.Release, container.name)
	return r.failed(failed, exit.Failed, observed, r.again())
}

// keepStoppedRouted handles a service with a route that is stopped on
// purpose in a run that would otherwise replace it (design, section 5.6):
// nothing is created. A kept container that runs was left by an
// interrupted stop: its entry is marked as stopped, so that the routes
// answer 503, and it is drained and stopped. A kept container of the
// definition keeps its upstream, and the entry gets the routes of the
// definition. A kept container of another definition is taken out by the
// activation whose entry has no upstream, or that drops the entry where
// the release names no route, and is then removed; the record gets the
// new release.
func (r *run) keepStoppedRouted(ctx context.Context, obs *observation, definition Definition) (Outcome, error) {
	r.out.Action, r.out.Result = ActionUnchanged, state.ResultStopped
	kept := obs.current
	ingressID := ingressOf(obs)
	apply := func(entry *ingress.Entry) error {
		if entry == nil && !obs.view.has {
			return nil
		}
		if entry != nil && obs.view.has && ingress.SameEntry(obs.view.entry, *entry) {
			return nil
		}
		if r.out.Action == ActionUnchanged {
			r.out.Action = ActionRecord
		}
		applied := r.step(stepRoute, 0)
		_, err := r.activate(ctx, entry, "")
		applied(err)
		if err != nil {
			var failedStep *failure
			if errors.As(err, &failedStep) {
				r.out.Result = state.ResultFailed
				return r.failed(failedStep, exit.Failed, "the service is stopped on purpose; "+obs.serving(), r.again())
			}
			return err
		}
		obs.view.has = entry != nil
		if entry != nil {
			obs.view.entry = *entry
		}
		return nil
	}
	if kept != nil && runs(kept.State) {
		// The steps of the stop are repeated: the routes answer 503, the
		// requests in flight drain, and the container is stopped.
		r.out.Action = ActionStop
		if obs.view.has && !obs.view.entry.Stopped {
			entry := obs.view.entry
			entry.Stopped = true
			if err := apply(&entry); err != nil {
				return r.out, err
			}
		}
		if err := r.drainContainer(ctx, obs, ingressID, *kept, definition.Drain); err != nil {
			return r.out, err
		}
		if _, err := r.halt(ctx, subjectOf(*kept)); err != nil {
			return r.out, err
		}
	}
	if kept != nil && definition.routed() && definition.matches(*kept) {
		entry := definition.entry()
		entry.Stopped = true
		return r.out, apply(&entry)
	}
	// The kept container, where one exists, is taken out.
	var entry *ingress.Entry
	if definition.routed() {
		entry = &ingress.Entry{Routes: slices.Clone(definition.Routes), Stopped: true}
	}
	if err := apply(entry); err != nil {
		return r.out, err
	}
	if entry == nil {
		if err := r.dropPointer(ctx); err != nil {
			return r.out, err
		}
	}
	if obs.record.Release != definition.Release || obs.record.Container != nil {
		if r.out.Action == ActionUnchanged {
			r.out.Action = ActionRecord
		}
		if err := r.takeOut(ctx, obs, definition.Release); err != nil {
			return r.out, err
		}
	}
	if kept == nil {
		return r.out, nil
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

// stopRouted stops a service with a route on purpose (design, section
// 5.6, steps 2 to 4; docs/spec/06-ingress.md, ING-024): the record is
// written with wanted stopped, an activation marks the entry as stopped
// so that its routes answer 503 while the entry keeps its upstream, the
// requests in flight drain for at most drain, and the container is
// stopped and kept. Where the routes cannot be changed, the container
// keeps serving although the service is recorded as stopped, which is the
// exit class 5 (docs/spec/08-services.md, SVC-052).
func (r *run) stopRouted(ctx context.Context, drain time.Duration) (Outcome, error) {
	obs, err := r.observeRouted(ctx, true)
	if err != nil {
		return r.out, err
	}
	if obs.record == nil || obs.record.Wanted == state.WantedRemoved {
		return r.out, r.notDeployed()
	}
	r.release = obs.record.Release
	if err := r.clearRouted(ctx, obs, drain); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	r.out.Action = ActionUnchanged
	if obs.record.Wanted != state.WantedStopped {
		r.out.Action = ActionStop
		if err := r.write(ctx, obs, func(record *state.Service) { record.Wanted = state.WantedStopped }); err != nil {
			return r.out, err
		}
	}
	if obs.view.has && !obs.view.entry.Stopped {
		r.out.Action = ActionStop
		entry := obs.view.entry
		entry.Stopped = true
		applied := r.step(stepRoute, 0)
		_, err := r.activate(ctx, &entry, "")
		applied(err)
		if err != nil {
			var failedStep *failure
			if errors.As(err, &failedStep) {
				return r.out, r.failed(failedStep, exit.Partial, "the service is recorded as stopped on purpose, its routes were not changed, and "+obs.serving(), r.stopAgain())
			}
			return r.out, err
		}
	}
	if obs.current != nil {
		if runs(obs.current.State) {
			if err := r.drainContainer(ctx, obs, ingressOf(obs), *obs.current, drain); err != nil {
				return r.out, err
			}
		}
		changed, err := r.halt(ctx, subjectOf(*obs.current))
		if changed {
			r.out.Action = ActionStop
		}
		var left *exit.StructuredError
		if errors.As(err, &left) && obs.view.has {
			// The routes answer 503 by now: what is served has changed, and
			// the stop is not complete.
			left.Class = exit.Partial
			left.Observed += "; its routes answer 503"
		}
		if err != nil {
			return r.out, err
		}
	}
	r.out.Result = state.ResultStopped
	return r.out, nil
}
