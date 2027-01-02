package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/state"
)

// The steps of a service with a route, with the step names of the
// operation log (docs/spec/15-cli-and-output.md, CLI-025).
const (
	stepRoute       = "apply_route"
	stepRemoveRoute = "remove_route"
	stepDrain       = "drain"
)

// ServerWide is the server-wide lock of one server, which a procedure
// takes for a change of the shared ingress and releases before it waits
// for readiness or for a drain (docs/design/design.md, section 6). A
// *lock.Guard is one.
type ServerWide interface {
	// TakeServerWide takes the lock, after the lock of the project and
	// environment. It waits for another holder for 30 seconds.
	TakeServerWide(ctx context.Context) error
	// ReleaseServerWide gives the lock up and keeps the lock of the
	// project and environment.
	ReleaseServerWide(ctx context.Context) error
}

// view is what a run observed of the ingress for its service.
type view struct {
	// ingress is the state of the ingress of the server.
	ingress ingress.Observed
	// entry is the entry of the service in the site record of the live
	// generation, and has states that the record holds one.
	entry ingress.Entry
	has   bool
	// alias is the upstream alias that the pointer file of the service
	// holds, for an entry with an upstream.
	alias string
	// loaded is the answer of the switch module to the request "load",
	// and asked states that the run sent one.
	loaded ingress.Loaded
	asked  bool
}

// routed reports whether the definition is one of a service with a
// route.
func (d Definition) routed() bool { return len(d.Routes) > 0 }

// entry returns the entry of the site record that forwards the routes of
// the definition to the current container of the service.
func (d Definition) entry() ingress.Entry {
	return ingress.Entry{Upstream: &ingress.Upstream{Port: d.Routes[0].Port}, Routes: slices.Clone(d.Routes)}
}

// aliasOf returns the upstream alias of a container of a service with a
// route: its name without the project and the environment (NET-012;
// design, rule R3, step 1).
func aliasOf(target Target, name string) string {
	return strings.TrimPrefix(name, target.Namespace.Project()+"-"+target.Namespace.Environment()+"-")
}

// serverWide runs work under the server-wide lock and releases the lock
// afterwards. It returns a *failure when the lock was not obtained
// because another operation holds it (ING-017), and an *UnknownError
// when the lock or the server was lost.
func (r *run) serverWide(ctx context.Context, work func() error) error {
	if r.server.Wide == nil || r.server.Ingress == nil {
		return &InputError{Field: "server", Problem: "the ingress or the server-wide lock is missing for a service with a route"}
	}
	if err := r.server.Wide.TakeServerWide(ctx); err != nil {
		var held *lock.TakeError
		if errors.As(err, &held) {
			return &failure{kind: failedIngress, text: "the server-wide lock was not obtained: " + err.Error(), note: "the change of the ingress has not started"}
		}
		return r.unknown(stepRoute, err)
	}
	err := work()
	if released := r.server.Wide.ReleaseServerWide(ctx); released != nil && err == nil {
		return r.unknown(stepRoute, released)
	}
	return err
}

// ofIngress turns the error of a method of the ingress into the error of
// a rule: an *UnknownError stops the procedure, and every other error is
// a *failure of the step.
func (r *run) ofIngress(err error, note string) error {
	var stopped *ingress.UnknownError
	var finding *ingress.FindingError
	var rejected *ingress.RejectedError
	var own *UnknownError
	var failed *failure
	switch {
	case err == nil:
		return nil
	case errors.As(err, &own), errors.As(err, &failed):
		return err
	case errors.As(err, &stopped):
		if stopped.Changed {
			r.out.Changed = true
		}
		return r.unknown(stepRoute, err)
	case errors.As(err, &finding):
		return &failure{kind: failedFinding, text: finding.Finding.Observed, note: note, finding: &finding.Finding}
	case errors.As(err, &rejected):
		return &failure{kind: failedRejected, text: rejected.Message, note: note}
	case lostServer(err):
		return r.unknown(stepRoute, err)
	}
	return &failure{kind: failedIngress, text: err.Error(), note: note}
}

// unreadableIngress returns the refusal of a run for a service whose
// routes or pointer file cannot be read (ING-019): as a missing record of
// the service, a run that handles it is refused with nothing changed.
func (r *run) unreadableIngress(err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.StateRecordUnreadable,
		Message:  "the routes of " + r.target.Name + " on " + r.server.Name + " cannot be read",
		Scope:    r.scope(),
		Cause:    err.Error(),
		Observed: "nothing was changed for the service; a running ingress keeps forwarding as before",
		Next:     []exit.Action{{Action: "let the files be written new after a confirmation", Command: "starshift recover"}},
	}
}

// look reads what the ingress holds for the service: its entry in the
// site record of the live generation, and its pointer file where the
// entry has an upstream. It changes nothing.
func (r *run) look(ctx context.Context, observed ingress.Observed) (view, error) {
	v := view{ingress: observed}
	if observed.Live == 0 {
		return v, nil
	}
	site, found, err := r.server.Ingress.Site(ctx, observed.Live, r.target.Namespace)
	switch {
	case errors.Is(err, ingress.ErrUnreadable):
		return v, r.unreadableIngress(err)
	case err != nil:
		return v, r.unknown(stepObserve, err)
	case !found:
		return v, nil
	}
	v.entry, v.has = site.Services[r.target.Name]
	if !v.has || v.entry.Upstream == nil {
		return v, nil
	}
	alias, found, err := r.server.Ingress.Pointer(ctx, r.target.Namespace, r.target.Name)
	var finding *ingress.FindingError
	if err == nil && !found {
		err = r.server.Ingress.PointerUnreadable(ingress.PointerFile(r.target.Namespace, r.target.Name), r.target.Name, "is missing")
	}
	switch {
	case errors.As(err, &finding):
		// The finding ing.pointer_unreadable: a run that handles the
		// service is refused (ING-019).
		refusal := finding.Finding.Refusal()
		refusal.Scope = r.scope()
		refusal.Observed = "nothing was changed for the service; a running ingress keeps forwarding to the container that it read last"
		return v, refusal
	case err != nil:
		return v, r.unknown(stepObserve, err)
	}
	v.alias = alias
	return v, nil
}

// observeRouted observes a service with a route (design, section 5.1,
// step 1): it lists the containers and reads the record, and it reads
// what the ingress holds for the service. The current container is the
// one that carries the upstream alias of the pointer file, where the
// site record of the live generation has an entry with an upstream for
// the service, and the container of the record otherwise (section 4.2).
//
// With settle the run takes the server-wide lock, settles the ingress,
// and asks the switch module to load the pointer file where the entry
// forwards (docs/design/ingress.md, section 4.1). Without it the
// observation changes nothing.
func (r *run) observeRouted(ctx context.Context, settle bool) (*observation, error) {
	file, err := r.target.Namespace.ServiceFile(r.target.Name)
	if err != nil {
		return nil, &InputError{Field: "service", Problem: err.Error()}
	}
	obs := &observation{file: file}
	var v view
	if settle {
		err = r.serverWide(ctx, func() error {
			settled, err := r.server.Ingress.Settle(ctx)
			if err != nil {
				return r.ofIngress(err, "nothing was changed for the service")
			}
			if settled.State != ingress.Running {
				return r.ofIngress(r.server.Ingress.NotRunning(settled.Problem), "nothing was changed for the service")
			}
			if v, err = r.look(ctx, settled); err != nil {
				return err
			}
			if v.has && v.entry.Forwards() {
				v.loaded, err = r.server.Ingress.Load(ctx, settled.Container.ID, appOf(r.target), r.target.Name)
				var fault *ingress.FaultError
				switch {
				case errors.As(err, &fault):
					return r.unreadableIngress(err)
				case err != nil:
					return r.ofIngress(err, "nothing was changed for the service")
				}
				v.asked = true
			}
			return nil
		})
	} else {
		var observed ingress.Observed
		if observed, err = r.server.Ingress.Observe(ctx); err == nil {
			v, err = r.look(ctx, observed)
		} else if lostServer(err) {
			err = r.unknown(stepObserve, err)
		} else {
			err = r.notObserved(exit.Refused, err)
		}
	}
	if err != nil {
		var failed *failure
		if errors.As(err, &failed) {
			return nil, r.refusedBy(failed)
		}
		return nil, err
	}
	obs.view = &v

	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return nil, r.unknown(stepObserve, err)
	default:
		return nil, r.notObserved(exit.Refused, err)
	}
	data, err := r.server.Reader.ReadFile(ctx, file)
	switch {
	case err == nil:
		record, err := state.DecodeService(file, data)
		if err != nil {
			return nil, fmt.Errorf("the record of %s on %s: %w", r.target.Name, r.server.Name, err)
		}
		obs.record = &record
	case !errors.Is(err, fs.ErrNotExist):
		return nil, r.unknown(stepObserve, err)
	}
	byPointer := v.has && v.entry.Upstream != nil
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; task {
			continue
		}
		current := false
		switch {
		case byPointer:
			current = aliasOf(r.target, c.Name) == v.alias
		case !v.has:
			current = obs.record != nil && obs.record.Container != nil && obs.record.Container.ID == c.ID
		}
		if current {
			obs.current = &c
			continue
		}
		obs.leftovers = append(obs.leftovers, c)
	}
	if obs.record == nil && len(obs.leftovers) > 0 {
		return nil, &MissingRecordError{Server: r.server.Name, Service: r.target.Name, File: file, Containers: len(obs.leftovers)}
	}
	if obs.current != nil {
		r.out.Current = &state.Container{ID: obs.current.ID, Name: obs.current.Name}
	}
	return obs, nil
}

// refusedBy returns the refusal of a run that a failed step of the
// observation ends, before anything was changed for the service.
func (r *run) refusedBy(f *failure) error {
	class := exit.Refused
	if r.out.Changed {
		class = exit.Partial
	}
	return r.failed(f, class, "nothing was changed for the service", r.again())
}

// appOf returns the name under which the switch module knows the project
// and environment of a target.
func appOf(target Target) string {
	return target.Namespace.Project() + "-" + target.Namespace.Environment()
}

// settledRoutes reports whether the entry of the service in the live
// generation forwards the routes of the definition.
func (d Definition) settledRoutes(v *view) bool {
	return v != nil && v.has && v.entry.Forwards() && ingress.SameEntry(v.entry, d.entry())
}

// drainFormer waits until no request that the ingress admitted to a
// container is left, before the container is stopped (rule R4, step 1;
// docs/design/ingress.md, section 8). The target of the container is
// taken from the answer of the switch module; a container that the
// module holds no target for has no lease. A drain that ends by its
// timeout is no failure. Only the loss of the server stops the run.
func (r *run) drainFormer(ctx context.Context, loaded ingress.Loaded, container string, c engine.ContainerSummary, timeout time.Duration) error {
	target, held := loaded.Former(aliasOf(r.target, c.Name))
	if !held || timeout <= 0 || !runs(c.State) {
		return nil
	}
	done := r.step(stepDrain, timeout)
	running := func(ctx context.Context) bool {
		inspected, err := r.inspect(ctx, c.ID)
		return err != nil || runs(inspected.State)
	}
	_, err := r.server.Ingress.Drain(ctx, container, appOf(r.target), r.target.Name, target, timeout, running)
	if err != nil && (lostServer(err) || ingress.Stopped(err)) {
		stopped := r.unknown(stepDrain, err)
		done(stopped)
		return stopped
	}
	done(nil)
	return nil
}

// clearRouted removes every leftover of a service with a route (rule
// R2): a former current container is drained first.
func (r *run) clearRouted(ctx context.Context, obs *observation, drain time.Duration) error {
	for _, leftover := range obs.leftovers {
		if obs.view.asked && obs.view.ingress.Container != nil {
			if err := r.drainFormer(ctx, obs.view.loaded, obs.view.ingress.Container.ID, leftover, drain); err != nil {
				return err
			}
		}
		if _, err := r.clear(ctx, subjectOf(leftover)); err != nil {
			return err
		}
		r.out.Cleared++
	}
	obs.leftovers = nil
	return nil
}

// deployRouted brings an application service with a route to its wanted
// state on the server (design, section 5.1): a container of the
// definition runs, the pointer file of the service names it, and the
// ingress forwards the routes of the definition to it.
func (r *run) deployRouted(ctx context.Context, service Service) (Outcome, error) {
	definition := service.Definition
	work := context.WithoutCancel(ctx)
	// Steps 1 and 2: observe and clear.
	obs, err := r.observeRouted(work, true)
	if err != nil {
		return r.out, err
	}
	if err := r.clearRouted(work, obs, definition.Drain); err != nil {
		return r.out, r.leftoverStays(obs, err)
	}
	// Step 3: compare.
	if obs.record != nil && obs.record.Wanted == state.WantedStopped {
		return r.keepStoppedRouted(work, obs, definition)
	}
	former := obs.current
	same := service.unchanged(obs)
	if same && definition.settledRoutes(obs.view) {
		r.out.Action, r.out.Result = ActionUnchanged, state.ResultDone
		// The record follows a container that an interrupted run made
		// current by the pointer file alone.
		if obs.record.Container == nil || obs.record.Container.ID != former.ID || obs.record.Release != definition.Release {
			if err := r.promote(work, obs, definition.Release, created{id: former.ID, name: former.Name}); err != nil {
				return r.out, err
			}
		}
		return r.out, nil
	}
	r.out.Action = ActionReplace
	switch {
	case same:
		r.out.Action = ActionRoutes
	case former == nil:
		r.out.Action = ActionCreate
	}
	// Nothing is begun for the service once the work has ended.
	if reason := halted(ctx); reason != nil {
		r.out.Result = state.ResultFailed
		f := &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
		return r.out, r.failed(f, exit.Failed, f.note+"; "+obs.serving(), r.again())
	}
	// The record of a service is written before its first container is
	// created (design, section 3.3).
	if obs.record == nil {
		err := r.write(work, obs, func(record *state.Service) {
			record.Wanted, record.Release = state.WantedRunning, definition.Release
			record.Container, record.Replacing = nil, false
		})
		if err != nil {
			return r.out, err
		}
	}

	// A stop-first replacement has a point of no return (design, section
	// 5.3). A change of the routes alone replaces no container.
	if service.Mode == StopFirst && !same {
		return r.stopFirstRouted(ctx, obs, service)
	}

	// Step 4: create. On a failure the current container is untouched.
	fail := func(err error) (Outcome, error) {
		var failedStep *failure
		if !errors.As(err, &failedStep) {
			return r.out, err
		}
		r.out.Result = state.ResultFailed
		return r.out, r.failed(failedStep, exit.Failed, failedStep.note+"; "+obs.serving(), r.again())
	}
	container := created{}
	if former != nil {
		container = created{id: former.ID, name: former.Name}
	}
	if !same {
		keep := ""
		if former != nil {
			keep = former.ID
		}
		r.probing = obs.view.ingress.Container
		if container, err = r.create(ctx, definition, keep); err != nil {
			return fail(err)
		}
	}

	// Step 5: make current, under the server-wide lock: the activation
	// that gives the entry its routes and its upstream, and the traffic
	// switch where the entry forwarded to another container before.
	alias := aliasOf(r.target, container.name)
	var loaded ingress.Loaded
	var ingressID string
	unconfirmed := false
	applied := r.step(stepRoute, 0)
	err = r.serverWide(work, func() error {
		settled, err := r.server.Ingress.Settle(work)
		if err != nil {
			return r.ofIngress(err, "")
		}
		if settled.State != ingress.Running {
			return r.ofIngress(r.server.Ingress.NotRunning(settled.Problem), "")
		}
		ingressID = settled.Container.ID
		forwarded := obs.view.has && obs.view.entry.Forwards()
		if !definition.settledRoutes(obs.view) {
			activation := ingress.Activation{
				Namespace: r.target.Namespace,
				Change: func(site *ingress.Site) {
					if site.Services == nil {
						site.Services = map[string]ingress.Entry{}
					}
					site.Services[r.target.Name] = definition.entry()
					// A changed setting of a host name holds for the routes of every
					// service at once (TLS-002).
					site.Align(r.target.Name)
				},
			}
			if !forwarded {
				// The pointer file is written first, and the activation
				// then gives the entry its upstream: the current
				// container changes when live.caddy is replaced.
				activation.Pointers = map[string]string{r.target.Name: alias}
			}
			if err := r.allowed(work, stepRoute); err != nil {
				return err
			}
			if _, err := r.server.Ingress.Activate(work, settled, activation); err != nil {
				return r.ofIngress(err, "")
			}
			if !forwarded || same {
				return nil
			}
			// The ingress container may have been replaced to settle the
			// activation.
			if again, err := r.server.Ingress.Observe(work); err == nil && again.Container != nil {
				ingressID = again.Container.ID
			}
		}
		// The traffic switch (docs/design/ingress.md, section 4.4). The
		// pointer file is the one durable write at which the current
		// container changes.
		if err := r.change(r.server.Ingress.Point(work, r.target.Namespace, r.target.Name, alias)); err != nil {
			if nothingChanged(err) {
				return &failure{kind: failedIngress, text: "the pointer file of the service could not be replaced: " + err.Error()}
			}
			return r.unknown(stepRoute, err)
		}
		r.out.Current = &state.Container{ID: container.id, Name: container.name}
		answer, _, err := r.server.Ingress.Confirm(work, ingressID, appOf(r.target), r.target.Name, alias)
		var notConfirmed *ingress.UnconfirmedError
		switch {
		case errors.As(err, &notConfirmed):
			unconfirmed = true
			return r.unknown(stepRoute, err)
		case err != nil:
			unconfirmed = true
			return r.ofIngress(err, "")
		}
		loaded = answer
		return nil
	})
	var failedStep *failure
	switch {
	case err == nil:
		applied(nil)
	case errors.As(err, &failedStep) && !same:
		// A failure up to the switch: the new container is removed, and
		// the old one keeps serving untouched (ING-033).
		applied(err)
		if discarded := r.discard(work, container, failedStep); !errors.As(discarded, &failedStep) {
			return r.out, discarded
		}
		return fail(failedStep)
	case errors.As(err, &failedStep):
		applied(err)
		failedStep.note = "no container was created or removed"
		return fail(failedStep)
	default:
		applied(err)
		if unconfirmed {
			// The pointer file names the new container, which is current
			// and is kept, and the old container is not stopped.
			r.out.Result = state.ResultDone
		}
		return r.out, err
	}

	// The release is written into the service record, which does not
	// count while the entry exists (design, section 5.1, step 6).
	if err := r.promote(work, obs, definition.Release, container); err != nil {
		return r.out, err
	}
	// The wait for the certificates of added host names of the mode auto
	// delays the run and fails nothing (TLS-005).
	r.awaitCertificates(work, obs.view, definition)
	r.out.Result = state.ResultDone
	if same || former == nil {
		return r.out, nil
	}
	// Step 6: drain and retire the former current container.
	if err := r.drainFormer(work, loaded, ingressID, *former, definition.Drain); err != nil {
		return r.out, err
	}
	if err := r.retireFormer(work, *former); err != nil {
		return r.out, err
	}
	return r.out, nil
}

// probe waits until a new container of a service with a route has passed
// its HTTP probe and its connection checks (SVC-016, ING-031), which a
// process in the ingress container makes, addressed to the upstream
// alias of the new container. It makes one round: it returns whether the
// round passed, and a *failure or an *UnknownError that ends the wait.
func (r *run) probe(ctx context.Context, c created, readiness Readiness, passes *int) (ready bool, last string, err error) {
	if r.probing == nil || r.server.Ingress == nil {
		return false, "", &failure{kind: failedReady, text: "the ingress container is not known to the run"}
	}
	alias := aliasOf(r.target, c.name)
	probe := readiness.Probe
	// The Host header is the first host name of the first route unless
	// the headers of the probe set it (SVC-016).
	headers := map[string]string{"Host": readiness.Host}
	for name, value := range probe.Headers {
		if strings.EqualFold(name, "Host") {
			delete(headers, "Host")
		}
		headers[name] = value
	}
	answer, err := r.server.Ingress.Probe(ctx, r.probing.ID, ingress.Probe{
		Alias: alias, Port: probe.Port, Path: probe.Path, Head: probe.Method == rendered.MethodHead, Headers: headers, Timeout: readiness.Limit,
	})
	switch {
	case err != nil && (lostServer(err) || ingress.Stopped(err)):
		return false, "", r.unknown(stepReady, err)
	case err != nil:
		// A probe that could not be sent has not passed, and the wait
		// for readiness goes on.
		*passes = 0
		return false, "the probe could not be sent from the ingress container: " + err.Error(), nil //nolint:nilerr // The failed probe is the result.
	case answer.Status == 0:
		*passes = 0
		return false, "no response arrived: " + answer.Detail, nil
	case !probe.Accepts(answer.Status):
		*passes = 0
		return false, fmt.Sprintf("the probe was answered with the status %d", answer.Status), nil
	}
	*passes++
	if *passes < probe.Passes {
		return false, fmt.Sprintf("%d of %d consecutive probes passed", *passes, probe.Passes), nil
	}
	// The connection check for every port that a route uses; the port of
	// the probe has answered.
	for _, port := range readiness.Ports {
		if port == probe.Port {
			continue
		}
		opened, detail, err := r.server.Ingress.Connect(ctx, r.probing.ID, alias, port, readiness.Limit)
		switch {
		case err != nil && (lostServer(err) || ingress.Stopped(err)):
			return false, "", r.unknown(stepReady, err)
		case err != nil:
			return false, fmt.Sprintf("the connection check of the port %d could not be made from the ingress container: %v", port, err), nil
		case !opened:
			return false, fmt.Sprintf("no connection to the port %d of the new container could be opened from the ingress container: %s", port, detail), nil
		}
	}
	return true, "", nil
}
