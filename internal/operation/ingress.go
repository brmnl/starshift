package operation

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
)

// The steps of the ingress in the phases of an operation, and the code
// of the notice of a newer image.
const (
	stepCheckIngress  output.Step = "check_ingress"
	stepCreateIngress output.Step = "create_ingress"

	noticeImageUpdate output.WarningCode = check.IngImageUpdateAvailable
)

// Ingress is what a command states about the shared ingress
// (docs/spec/06-ingress.md, ING-002, ING-012).
type Ingress struct {
	// Config holds the settings of the shared ingress that the
	// configuration expresses, or the defaults where it expresses none:
	// an ingress that the operation creates gets them.
	Config ingress.Config
	// Repository is the repository of the image of the project. Empty
	// means the one that the build names.
	Repository string
	// Verify verifies the signature of an image of the project by its
	// reference, which names a digest, with cosign on the operator
	// machine. It returns nil for a signature that was confirmed. Nil
	// means that cosign was not found there: the image is then used and
	// stated as not verified (ING-002).
	Verify func(ctx context.Context, reference string) error
	// ACME names the certificate authority of a test for the mode auto.
	// No configuration key sets it. Nil means Let's Encrypt.
	ACME *ingress.ACME
	// Cosign is the path of the program cosign on the operator machine,
	// which the output names, or empty where it is not found there.
	Cosign string
	// Lookup resolves a host name on the operator machine (TLS-006), with
	// an error that wraps lookup.ErrNoRecord for a name without a record.
	// Nil means the resolver of the machine; a test gives its own.
	Lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// Connect opens a TCP connection from the operator machine and closes
	// it at once, for the warning about a certificate that is still
	// pending (TLS-005). Nil means dial.Open; a test gives its own.
	Connect func(ctx context.Context, to netip.AddrPort) error
}

// edge is what an operation holds about the ingress of one server.
type edge struct {
	// observed is the state of the ingress in the preflight phase.
	observed ingress.Observed
	// create states that the operation creates the ingress of the
	// server, with settings.
	create   bool
	settings ingress.Settings
	// config holds the settings of an ingress that the operation creates,
	// as the configuration states them.
	config ingress.Config
	// hosts holds the host names of the routes of the run, and auto those
	// of the TLS mode auto.
	hosts []string
	auto  []string
	// routes holds the routes of the run by the name of their service.
	routes map[string][]ingress.Route
}

// routed returns the sites on which the run of the plan holds a selected
// service with a route: those on which the operation uses the ingress
// (ING-001).
func (d *deployment) routed(sites []*site) []*site {
	var using []*site
	for _, s := range sites {
		run, runs := d.plan.Run(s.server.Name)
		if !runs {
			continue
		}
		var hosts, auto []string
		routes := map[string][]ingress.Route{}
		for _, member := range run.Members {
			if member.NotSelected {
				continue
			}
			routes[member.Name] = deploy.Routes(member.Container)
			for _, route := range member.Container.Routes {
				hosts = append(hosts, route.Hosts...)
				if route.TLS == definition.TLSAuto {
					auto = append(auto, route.Hosts...)
				}
			}
		}
		if len(hosts) == 0 {
			continue
		}
		if s.edge == nil {
			s.edge = &edge{}
		}
		slices.Sort(hosts)
		slices.Sort(auto)
		s.edge.hosts, s.edge.auto = slices.Compact(hosts), slices.Compact(auto)
		s.edge.routes = routes
		using = append(using, s)
	}
	return using
}

// repository returns the repository of the image of the project.
func (d *deployment) repository() string {
	if d.request.Ingress.Repository != "" {
		return d.request.Ingress.Repository
	}
	return ingress.Repository
}

// failIngress reports the error of a step of the ingress in the
// preflight phase, before anything was changed. It returns whether the
// error was one.
func (d *deployment) failIngress(ctx context.Context, s *site, err error) bool {
	var finding *ingress.FindingError
	var stopped *ingress.UnknownError
	switch {
	case err == nil:
		return false
	case d.stopped(ctx):
	case errors.As(err, &finding):
		d.refuse(finding.Finding, output.PhasePreflight)
	case errors.As(err, &stopped):
		d.fail(d.lostBefore(s.server.Name, stopped.Cause, output.PhasePreflight))
	default:
		d.fail(&exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.EngineRequestFailed,
			Message:  "the ingress of " + s.server.Name + " could not be checked",
			Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
			Cause:    err.Error(),
			Observed: "nothing that serves was changed on any server",
			Next:     []exit.Action{{Action: "check the server", Command: "starshift server check"}, {Action: "then run the command again"}},
		})
	}
	return true
}

// checkIngress makes the checks of the ingress in the preflight phase,
// on every server on which the operation uses the ingress (ING-048). On a
// server with an ingress it reads the Caddy version and the switch module
// of the running ingress (ING-002) and compares the host names of the run
// with those of every other project and environment (ING-025), and in a
// run that is limited to services the settings of the host names with
// those of the routes that the other services keep (TLS-002). For a
// server without one it establishes the image once, for all such servers
// (ING-002), verifies its signature where that is possible, and checks it
// on each server before anything is created (ING-003, ING-012). It then
// checks the host names of the mode auto (TLS-006).
func (d *deployment) checkIngress(ctx context.Context) bool {
	sites := d.routed(d.rolling())
	if len(sites) == 0 {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	place := func(s *site) output.Place { return output.Place{Phase: output.PhasePreflight, Server: s.server.Name} }
	for _, s := range sites {
		d.emit(output.StepStarted{Place: place(s), Step: stepCheckIngress})
	}
	found := make([][]check.Finding, len(sites))
	errs := each(sites, func(s *site) error {
		index := slices.Index(sites, s)
		observed, err := s.reached.Ingress.Observe(ctx)
		if err != nil {
			return err
		}
		s.edge.observed = observed
		switch observed.State {
		case ingress.NotInstalled:
			s.edge.create, s.edge.config = true, d.request.Ingress.Config
			found[index] = append(found[index], s.reached.Ingress.Kernel(s.observed.Info.Kernel)...)
			return nil
		case ingress.NotRunning:
			found[index] = append(found[index], s.reached.Ingress.NotRunning(observed.Problem).Finding)
			return nil
		case ingress.Running:
			_, findings, err := s.reached.Ingress.Inspect(ctx, observed.Container.ID)
			if err != nil {
				return err
			}
			found[index] = append(found[index], findings...)
		}
		conflicts, err := s.reached.Ingress.Conflicts(ctx, observed.Live, d.namespace, s.edge.hosts)
		found[index] = append(found[index], conflicts...)
		if err != nil {
			return err
		}
		conflicts, err = s.settingConflicts(ctx, d.namespace, d.plan.Options.LimitedToServices)
		found[index] = append(found[index], conflicts...)
		return err
	})
	passed := true
	var creating []*site
	var all []check.Finding
	for index, s := range sites {
		if d.failIngress(ctx, s, errs[index]) {
			passed = false
		}
		all = append(all, found[index]...)
		if s.edge.create {
			creating = append(creating, s)
		}
	}
	if passed && len(creating) > 0 && len(check.Blockers(all)) == 0 {
		findings, ok := d.newIngress(ctx, creating)
		all, passed = append(all, findings...), ok
	}
	for _, s := range sites {
		if errs[slices.Index(sites, s)] == nil && (s.edge.create || s.edge.observed.Settings != nil) {
			all = append(all, s.plainRoutes()...)
		}
	}
	// The host names of the mode auto are checked also where another
	// check blocks, so that one run reports both (TLS-006, TLS-032).
	if passed {
		findings, lost := d.checkNames(ctx, sites)
		all = append(all, findings...)
		for index, s := range sites {
			if d.failIngress(ctx, s, lost[index]) {
				passed = false
			}
		}
	}
	if !d.findings(all, output.PhasePreflight) {
		passed = false
	}
	for index, s := range sites {
		state := output.StateDone
		if errs[index] != nil || !passed {
			state = output.StateFailed
		}
		d.emit(output.StepFinished{Place: place(s), Step: stepCheckIngress, State: state})
	}
	return passed && !d.stopped(ctx)
}

// newIngress establishes the image of the ingress that the operation
// creates, once for all the given servers, and checks it on each of them
// (ING-002, ING-003). It returns the findings, and false when a step
// failed and was reported.
func (d *deployment) newIngress(ctx context.Context, creating []*site) ([]check.Finding, bool) {
	settings := d.request.Ingress.Config
	repository := d.repository()
	asked := repository
	if settings.Image != "" {
		asked = settings.Image
	}
	// The credentials of the registry of the image are resolved before
	// the first server contacts it (SCT-013).
	registry := registryOf(asked)
	if _, ok := d.credentials(ctx, registry); !ok {
		return nil, false
	}
	d.mu.Lock()
	d.sources[asked], d.sources[repository+":"+ingress.LineTag(ingress.Line)] = registry, registry
	d.mu.Unlock()

	first := creating[0]
	image, err := first.reached.Ingress.Resolve(ctx, repository, settings.Image)
	if d.failIngress(ctx, first, err) {
		return nil, false
	}
	d.mu.Lock()
	d.sources[image.Reference] = registry
	d.mu.Unlock()

	// The signature of an image of the project is verified on the
	// operator machine where cosign is found there (ING-002).
	verified := "its signature was not verified: the image is not an image of the project"
	switch {
	case image.Project && d.request.Ingress.Verify == nil:
		verified = "its signature was not verified: cosign was not found on this machine"
	case image.Project:
		if err := d.request.Ingress.Verify(ctx, image.Reference); err != nil {
			if d.stopped(ctx) {
				return nil, false
			}
			return []check.Finding{{
				ID: check.IngImageSignatureInvalid, Result: check.Fail, Server: first.server.Name,
				Observed:    "cosign did not confirm the signature of the image " + image.Reference + " of the ingress: " + err.Error(),
				Expected:    "a signature of the image workflow of the project for the digest of the image",
				Remediation: "check the image and its digest; an image whose signature is not confirmed is not used, and nothing was created",
			}}, true
		}
		verified = "its signature was verified"
		if d.request.Ingress.Cosign != "" {
			verified += " by " + d.request.Ingress.Cosign
		}
	}
	names := make([]string, 0, len(creating))
	for _, s := range creating {
		names = append(names, s.server.Name)
	}
	d.emit(output.Notice{
		Place: output.Place{Phase: output.PhasePreflight},
		Text:  "the ingress of " + strings.Join(names, ", ") + " is created from the image " + image.Reference + "; " + verified,
	})

	found := make([]ingress.Checked, len(creating))
	errs := each(creating, func(s *site) error {
		s.edge.settings = ingress.NewSettings(settings, image, s.observed.Facts.IPv6)
		checked, err := s.reached.Ingress.Check(ctx, image, s.edge.settings, s.server.Platform)
		found[slices.Index(creating, s)] = checked
		return err
	})
	passed, warned := true, false
	var all []check.Finding
	for index, s := range creating {
		if d.failIngress(ctx, s, errs[index]) {
			passed = false
		}
		if labels := found[index].Inherited; len(labels) > 0 {
			passed = false
			d.fail(deploy.RefusedLabels(exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePreflight)}, image.Reference, labels))
		}
		if labels := found[index].Replaced; len(labels) > 0 && !warned {
			warned = true
			d.emit(replacedLabels(output.Place{Phase: output.PhasePreflight}, image.Reference, labels))
		}
		all = append(all, found[index].Findings...)
	}
	return all, passed
}

// registryOf returns the registry address of a reference: what stands
// before its first slash, where that names a host.
func registryOf(reference string) string {
	first, _, found := strings.Cut(reference, "/")
	if !found || (!strings.ContainsAny(first, ".:") && first != "localhost") {
		return ""
	}
	return first
}

// provideIngress gives every server on which the operation uses the
// ingress what the run needs of it, in the prepare phase and under the
// server-wide lock (ING-012, NET-002, NET-005): the ingress is settled
// and created where the server has none, the ingress network of the
// project and environment is created where it is missing, and the
// ingress container is attached to it before the first readiness check.
// It returns whether every server is ready for its run.
func (d *deployment) provideIngress(ctx context.Context, sites []*site) bool {
	using := d.routed(sites)
	if len(using) == 0 {
		return true
	}
	place := func(s *site) output.Place { return output.Place{Phase: output.PhasePrepare, Server: s.server.Name} }
	for _, s := range using {
		d.emit(output.StepStarted{Place: place(s), Step: stepCreateIngress})
	}
	work := context.WithoutCancel(ctx)
	errs := each(using, func(s *site) error { return d.installIngress(work, s) })
	provided := true
	for index, s := range using {
		err := errs[index]
		d.emit(output.StepFinished{Place: place(s), Step: stepCreateIngress, State: stateOf(err)})
		if err == nil {
			continue
		}
		provided = false
		scope := exit.Scope{Server: s.server.Name, Operation: d.request.Operation, Phase: string(output.PhasePrepare), Release: d.plan.Decision.Release}
		var finding *ingress.FindingError
		var stopped *ingress.UnknownError
		var lostLock *lock.LostError
		var held *lock.TakeError
		var failed *ingress.CreationError
		again := []exit.Action{{Action: "correct the cause, then deploy again", Command: "starshift deploy"}}
		switch {
		case errors.As(err, &stopped), errors.As(err, &lostLock):
			failure := d.lost(s.server.Name, &deploy.UnknownError{Server: s.server.Name, Step: string(stepCreateIngress), Changed: true, Cause: err}, exit.Partial,
				"whether the ingress of the server was created or changed is not known; no service was touched")
			d.fail(failure)
			d.finish(s, output.ServerUnknown, failure.Message)
		case errors.As(err, &finding):
			// An ingress that does not run ends with exit class 5 once
			// the operation has changed something on the server, which
			// the pending release record is (ING-001).
			refusal := finding.Finding.Refusal()
			refusal.Class, refusal.Scope = exit.Failed, scope
			if finding.Finding.ID == check.IngNotRunning {
				refusal.Class = exit.Partial
			}
			refusal.Observed = "no service was touched on the server; what is being served did not change"
			d.fail(refusal)
		case errors.As(err, &held):
			d.fail(&exit.StructuredError{
				Class: exit.Failed, Code: exit.IngressChangeFailed, Scope: scope,
				Message:  "the server-wide lock of " + s.server.Name + " was not obtained, and the ingress was not touched",
				Cause:    err.Error(),
				Observed: "no service was touched on the server; what is being served did not change",
				Next:     []exit.Action{{Action: "see which operation holds the lock", Command: "starshift lock status"}, {Action: "then deploy again", Command: "starshift deploy"}},
			})
		case errors.As(err, &failed):
			d.fail(&exit.StructuredError{
				Class: exit.Failed, Code: exit.IngressCreateFailed, Scope: scope,
				Message:  "the ingress of " + s.server.Name + " could not be created",
				Cause:    err.Error(),
				Observed: "the new ingress container was removed, and the ingress is not installed; no service was touched on the server",
				Next:     again,
			})
		default:
			d.fail(&exit.StructuredError{
				Class: exit.Failed, Code: exit.IngressCreateFailed, Scope: scope,
				Message:  "the ingress of " + s.server.Name + " could not be prepared for the run",
				Cause:    err.Error(),
				Observed: "no service was touched on the server; what is being served did not change",
				Next:     again,
			})
		}
	}
	return provided
}

// installIngress makes the work of provideIngress on one server.
func (d *deployment) installIngress(ctx context.Context, s *site) error {
	if err := s.guard.TakeServerWide(ctx); err != nil {
		return err
	}
	err := func() error {
		shared := s.reached.Ingress
		observed, err := shared.Settle(ctx)
		if err != nil {
			return err
		}
		if observed.State == ingress.NotInstalled {
			if !s.edge.create {
				return fmt.Errorf("the ingress of %s was removed after the preflight phase had found it", s.server.Name)
			}
			if err := shared.Create(ctx, s.edge.settings); err != nil {
				return err
			}
			if observed, err = shared.Observe(ctx); err != nil {
				return err
			}
		}
		if observed.State != ingress.Running {
			return shared.NotRunning(observed.Problem)
		}
		network, err := shared.EnsureNetwork(ctx, d.namespace, s.observed.Facts.IPv6)
		if err != nil {
			return err
		}
		return shared.Attach(ctx, observed.Container.ID, network)
	}()
	if released := s.guard.ReleaseServerWide(ctx); released != nil && err == nil {
		return released
	}
	return err
}

// noticeIngress looks for a newer image of the ingress on every server on
// which the operation used an ingress that it did not create, and shows
// the finding ing.image_update_available in the final report (ING-002).
// The question waits at most 10s for each server, and neither the
// finding nor a question without an answer changes the result of the
// command.
func (d *deployment) noticeIngress(ctx context.Context) {
	if d.plan == nil {
		return
	}
	var asked []*site
	for _, s := range d.sites {
		if s.edge != nil && !s.edge.create && s.edge.observed.Settings != nil && s.finished && s.result.Outcome == output.ServerSucceeded {
			asked = append(asked, s)
		}
	}
	notices := make([]*check.Finding, len(asked))
	_ = each(asked, func(s *site) error {
		settings := *s.edge.observed.Settings
		repository, _ := ingress.SplitReference(settings.Image)
		d.mu.Lock()
		d.sources[repository+":"+ingress.LineTag(settings.ImageLine)] = registryOf(repository)
		d.mu.Unlock()
		notices[slices.Index(asked, s)] = s.reached.Ingress.Notice(ctx, settings)
		return nil
	})
	for index, s := range asked {
		if notice := notices[index]; notice != nil {
			d.emit(output.Warned{
				Place:   output.Place{Phase: output.PhaseFinalise, Server: s.server.Name},
				Code:    noticeImageUpdate,
				Message: notice.Observed + "; " + notice.Remediation,
			})
		}
	}
}
