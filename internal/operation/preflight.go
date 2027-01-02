package operation

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/script"
)

// Image is the image of one or more services as a command
// names it before a server was asked: by a tag, by a digest or by both
// (docs/spec/03-build-and-images.md, IMG-005 and IMG-028).
type Image struct {
	// Services names the services that run the image.
	Services []string
	// Reference is the reference of the image: <repository>:<tag>,
	// <repository>@sha256:<digest>, or both, in which case the digest
	// counts and the tag is ignored.
	Reference string
	// Registry is the registry address of the reference.
	Registry string
}

// Secrets resolves the secrets of an invocation and holds their values.
// A command gives the resolver of its invocation.
type Secrets interface {
	// Resolve resolves the named secrets, each at most once in the
	// invocation, and returns one error for every secret, or group of
	// secrets with one source, that has no value
	// (docs/spec/12-secrets.md, SCT-011, SCT-014).
	Resolve(ctx context.Context, names []string) []*exit.StructuredError
	// Value returns the value of a secret that was resolved, and false
	// for a secret without a value.
	Value(name string) (engine.Secret, bool)
}

// Credentials returns the credentials that the configuration declares
// for a registry, by its address, resolved from their secrets when they
// are first asked for (SCT-013). The zero value with no error means that
// the configuration declares none for the registry. An error is returned
// for each secret of the credentials that has no value.
type Credentials func(ctx context.Context, registry string) (engine.RegistryAuth, []*exit.StructuredError)

// Engines is the record of the engine identities of a project
// (docs/spec/02-servers-and-ssh.md, HST-034).
type Engines interface {
	// Identities returns the identity that is recorded for each server of
	// an environment, by the name of the server.
	Identities(environment string) (map[string]string, error)
	// Record records the identity of each given server of the environment
	// that has no record yet, and returns the servers that it recorded.
	Record(ctx context.Context, environment string, identities map[string]string) ([]string, error)
}

// The limits of a secret that reaches a container through its
// environment (SCT-016).
const maxVariable = 64 * 1024

// refuse reports the refusal of a blocking finding in the given phase.
func (d *deployment) refuse(finding check.Finding, phase output.Phase) {
	refusal := finding.Refusal()
	refusal.Scope.Operation, refusal.Scope.Phase = d.request.Operation, string(phase)
	d.fail(refusal)
}

// findings reports the findings of checks: a warning for each finding of
// the severity warning, a notice for a fact, and the refusal of each
// blocking finding. It returns whether none blocks.
func (d *deployment) findings(found []check.Finding, phase output.Phase) bool {
	passed := true
	for _, finding := range found {
		place := output.Place{Phase: phase, Server: finding.Server, Service: finding.Service}
		switch {
		case finding.Blocking():
			passed = false
			d.refuse(finding, phase)
		case finding.Result == check.Warn:
			d.emit(output.Warned{Place: place, Code: output.WarningCode(finding.ID), Message: finding.Observed})
		case finding.ID == check.NetIPv6KernelDisabled:
			d.emit(output.Notice{Place: place, Text: finding.Observed})
		}
	}
	return passed
}

// source returns a server as the checks ask it.
func (d *deployment) source(s *site) check.Source {
	return check.Source{Name: s.server.Name, Engine: s.link.Engine, Runner: s.link.Runner, Root: s.link.Root, Socket: s.link.Socket}
}

// lostBefore returns the error of a server that did not answer before
// anything on it was changed: in the lock phase or in the preflight
// phase (docs/spec/04-deployment-and-releases.md, REL-032).
func (d *deployment) lostBefore(server string, err error, phase output.Phase) *exit.StructuredError {
	var lost *deploy.UnknownError
	if !errors.As(err, &lost) {
		lost = &deploy.UnknownError{Server: server, Step: string(output.StepCheckServer), Cause: err}
	}
	failure := d.lost(server, lost, exit.Refused, "nothing was changed on the server")
	failure.Scope.Phase = string(phase)
	return failure
}

// registries returns the registry addresses that the engines of the
// targeted servers are asked to contact, in ascending order.
func (d *deployment) registries() []string {
	var addresses []string
	for _, image := range d.request.Images {
		if image.Registry != "" && !slices.Contains(addresses, image.Registry) {
			addresses = append(addresses, image.Registry)
		}
	}
	slices.Sort(addresses)
	return addresses
}

// identify asks the engine of every given server for what it reports
// about itself, as the first request to each engine, and makes the checks
// that precede every other request: the account reaches the engine
// (HST-033), the identity of the engine is the one that the project
// records and no two servers report one identity (HST-034, HST-035), and
// the engine lists no registry of the configuration as insecure
// (IMG-004). It changes nothing. A blocking finding refuses the
// operation before a lock is taken.
func (d *deployment) identify(ctx context.Context, sites []*site, registries []string) bool {
	phase := d.phase
	if phase == "" {
		phase = output.PhaseLock
	}
	place := func(s *site) output.Place { return output.Place{Phase: d.phase, Server: s.server.Name} }
	for _, s := range sites {
		d.emit(output.StepStarted{Place: place(s), Step: output.StepCheckServer})
	}
	errs := each(sites, func(s *site) error {
		requestCtx, cancel := s.reached.Clock.WithTimeout(ctx, requestLimit)
		defer cancel()
		return check.AskEngine(requestCtx, d.source(s), &s.observed)
	})
	asked := true
	for index, s := range sites {
		d.emit(output.StepFinished{Place: place(s), Step: output.StepCheckServer, State: stateOf(errs[index])})
		asked = asked && errs[index] == nil
	}
	if !asked {
		if d.stopped(ctx) {
			return false
		}
		for index, s := range sites {
			if errs[index] != nil {
				d.fail(d.lostBefore(s.server.Name, errs[index], phase))
			}
		}
		return false
	}

	var found []check.Finding
	var engines []check.Engines
	for _, s := range d.sites {
		// A server that was asked before is compared with the further ones.
		if !slices.Contains(sites, s) {
			engines = append(engines, check.Engines{Server: s.server.Name, Address: s.server.Host, Route: s.server.Route(), ID: s.observed.Info.ID})
		}
	}
	for _, s := range sites {
		if reached := check.Reached(s.observed); reached.Blocking() {
			found = append(found, reached)
			continue
		}
		found = append(found, check.Registries(s.server.Name, s.observed.Info, registries))
		engines = append(engines, check.Engines{Server: s.server.Name, Address: s.server.Host, Route: s.server.Route(), ID: s.observed.Info.ID})
	}
	if d.request.Engines != nil {
		recorded, err := d.request.Engines.Identities(d.namespace.Environment())
		if err != nil {
			d.fail(d.refusal(err))
			return false
		}
		identities, record := check.Identities(engines, recorded)
		found, d.record = append(found, identities...), record
	}
	return d.findings(found, phase)
}

// requestLimit is the deadline of one request of the operation to an
// engine that does not stream (docs/spec/02-servers-and-ssh.md, HST-038).
const requestLimit = 30 * time.Second

// repository returns the repository of a reference: the reference
// without its digest and without its tag.
func repository(reference string) string {
	name, _, _ := strings.Cut(reference, "@")
	if colon := strings.LastIndexByte(name, ':'); colon > strings.LastIndexByte(name, '/') {
		name = name[:colon]
	}
	return name
}

// resolve fixes the image set of the operation before the lock phase
// (docs/spec/03-build-and-images.md, IMG-005, IMG-028, IMG-029): the
// engine of the first targeted server resolves every reference with a
// tag to its release digest, once, with the credentials of its registry,
// and a reference with a digest is used with that digest. It then
// computes the manifest hash of the release. A reference that cannot be
// resolved, and an image that does not offer the declared platform of a
// server that needs it, refuse the operation with exit class 4. A
// stateful service that its server holds already is the exception: it
// keeps the image of its record, so the refusal of its configured image
// is withheld, and a reference without a digest gives a warning.
func (d *deployment) resolve(ctx context.Context) bool {
	if d.resolved || len(d.request.Images) == 0 {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	asked := d.sites[0]
	images := map[string]definition.Image{}
	ok := true
	for _, image := range d.request.Images {
		auth, usable := d.credentials(ctx, image.Registry)
		if !usable {
			return false
		}
		reference, platforms := "", []string(nil)
		if digest, named := definition.Digest(image.Reference); named {
			reference = repository(image.Reference) + "@" + digest
		} else {
			place := output.Place{Phase: d.phase, Server: asked.server.Name}
			d.emit(output.StepStarted{Place: place, Step: stepResolveImage, Waits: image.Reference})
			descriptor, err := asked.link.Engine.ImageResolve(ctx, image.Reference, auth)
			d.emit(output.StepFinished{Place: place, Step: stepResolveImage, State: stateOf(err), Detail: image.Reference})
			var unanswered *engine.NoAnswerError
			switch {
			case err == nil && descriptor.Digest != "":
				reference, platforms = repository(image.Reference)+"@"+descriptor.Digest, descriptor.Platforms
			case d.stopped(ctx):
				return false
			case errors.As(err, &unanswered):
				d.fail(d.lostBefore(asked.server.Name, err, output.PhaseLock))
				return false
			default:
				if !d.keeps(ctx, image, images, d.notResolved(asked.server.Name, image, err)) {
					ok = false
				}
				continue
			}
		}
		if _, named := definition.Digest(reference); !named {
			if !d.keeps(ctx, image, images, d.notResolved(asked.server.Name, image, errors.New("the registry named no digest of the form sha256: and 64 hexadecimal characters"))) {
				ok = false
			}
			continue
		}
		d.sources[reference], d.platforms[reference] = image.Registry, platforms
		for _, service := range image.Services {
			images[service] = definition.Image{Reference: reference}
			// The image offers the declared platform of every targeted
			// server that needs it (IMG-029).
			placed, _ := d.request.Plan.Inventory.Service(service)
			for _, s := range d.sites {
				if len(platforms) == 0 || !slices.Contains(placed.Servers, s.server.Name) || slices.Contains(platforms, s.server.Platform) {
					continue
				}
				refusal := d.platformMissing(s.server.Name, service, reference, platforms)
				if placed.Stateful {
					_, holds, err := s.reached.HoldsStateful(ctx, deploy.Target{Namespace: d.namespace, Name: service})
					switch {
					case err != nil:
						ok = false
						if !d.stopped(ctx) {
							d.fail(d.notRead(s.server.Name, err))
						}
						continue
					case holds:
						d.withheld[service] = refusal
						continue
					}
				}
				ok = false
				d.fail(refusal)
			}
		}
	}
	if !ok {
		return false
	}
	release := d.request.Plan.Release
	release.Images = images
	manifest, err := definition.NewManifest(definition.ManifestRequest{
		Effective: d.request.Plan.Effective,
		Inventory: d.request.Plan.Inventory,
		Version:   release.Version,
		Images:    images,
	})
	if err != nil {
		d.fail(d.internal(err))
		return false
	}
	release.ManifestHash = manifest.Hash
	d.request.Plan.Release = release
	d.resolved = true
	return true
}

// keeps reports whether every service of an image that could not be
// resolved is a stateful service that its server holds already. Each of
// them keeps the image of its record, which images then names for it, and
// a warning states that the configured reference was not checked. Any
// other service needs the image, and the refusal is reported (IMG-029).
func (d *deployment) keeps(ctx context.Context, image Image, images map[string]definition.Image, refusal *exit.StructuredError) bool {
	type held struct{ server, service, image string }
	var kept []held
	for _, service := range image.Services {
		placed, _ := d.request.Plan.Inventory.Service(service)
		if !placed.Stateful {
			d.fail(refusal)
			return false
		}
		for _, s := range d.sites {
			if !slices.Contains(placed.Servers, s.server.Name) {
				continue
			}
			recorded, holds, err := s.reached.HoldsStateful(ctx, deploy.Target{Namespace: d.namespace, Name: service})
			switch {
			case err != nil:
				if !d.stopped(ctx) {
					d.fail(d.notRead(s.server.Name, err))
				}
				return false
			case !holds:
				d.fail(refusal)
				return false
			}
			kept = append(kept, held{server: s.server.Name, service: service, image: recorded})
		}
	}
	for _, entry := range kept {
		d.withheld[entry.service], d.unchecked[entry.service] = refusal, true
		keeps := "the service is left as it is"
		if entry.image != "" {
			// Without a readable record the run only lists the service.
			images[entry.service] = definition.Image{Reference: entry.image}
			keeps = "the service keeps the image of its record, " + entry.image
		}
		d.emit(output.Warned{
			Place:   output.Place{Phase: d.phase, Server: entry.server, Service: entry.service},
			Code:    warningImageNotChecked,
			Message: entry.service + ": image not checked: the reference " + image.Reference + " could not be resolved to a digest; " + keeps,
		})
	}
	return true
}

// warningImageNotChecked is the code of the warning for a stateful
// service whose configured image could not be compared with the recorded
// one (docs/spec/09-stateful-services-and-storage.md, DAT-009).
const warningImageNotChecked output.WarningCode = "service.image_not_checked"

// notRead returns the error of a server on which a stateful service could
// not be read before the lock phase.
func (d *deployment) notRead(server string, err error) *exit.StructuredError {
	var lost *deploy.UnknownError
	if errors.As(err, &lost) {
		return d.lostBefore(server, err, output.PhaseLock)
	}
	return d.notObserved(server, err)
}

// stepResolveImage is the step that asks a registry for the digest of a
// reference, through the engine of a server.
const stepResolveImage output.Step = "resolve_image"

// credentials returns the credentials of a registry for the requests of
// servers, resolved when they are first needed (SCT-013). It reports
// false, with every failure reported, when a secret of them has no value.
func (d *deployment) credentials(ctx context.Context, registry string) (engine.RegistryAuth, bool) {
	if auth, known := d.auths[registry]; known {
		return auth, true
	}
	if d.request.Delivery != nil && registry == d.request.Delivery.Registry() {
		d.auths[registry] = d.request.Delivery.Auth()
		return d.auths[registry], true
	}
	if d.request.Credentials == nil || registry == "" {
		return engine.RegistryAuth{}, true
	}
	auth, failures := d.request.Credentials(ctx, registry)
	if len(failures) > 0 {
		if d.stopped(ctx) {
			return engine.RegistryAuth{}, false
		}
		for _, failure := range failures {
			reported := *failure
			if reported.Scope.Phase == "" {
				reported.Scope.Phase = string(d.phase)
			}
			d.fail(&reported)
		}
		return engine.RegistryAuth{}, false
	}
	d.auths[registry] = auth
	return auth, true
}

// auth returns the credentials that a pull of an image carries during
// the rollout: those that the preflight phase resolved for the registry
// of the image. Nothing is resolved here.
func (d *deployment) auth(reference string) engine.RegistryAuth {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.auths[d.sources[reference]]
}

// notResolved returns the refusal of a reference that could not be
// resolved to its digest (IMG-028).
func (d *deployment) notResolved(server string, image Image, err error) *exit.StructuredError {
	name := repository(image.Reference)
	_, tag, _ := strings.Cut(strings.TrimPrefix(image.Reference, name), ":")
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageNotResolved,
		Message:  "the reference " + image.Reference + " could not be resolved to a digest: the repository " + name + " and the tag " + tag + " were asked for through the Docker Engine of " + server,
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: string(output.PhaseLock)},
		Cause:    err.Error(),
		Observed: "no lock was taken, and nothing was changed",
		Next: []exit.Action{
			{Action: "check that the repository holds the tag, that the server reaches the registry and that the registry accepts the declared credentials"},
			{Action: "then run the command again", Command: d.command()},
		},
	}
}

// platformMissing returns the refusal of an image that does not offer
// the declared platform of a server that needs it (IMG-029).
func (d *deployment) platformMissing(server, service, reference string, platforms []string) *exit.StructuredError {
	s := d.site(server)
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImagePlatformMismatch,
		Message:  "the image " + reference + " of " + service + " does not offer the platform " + s.server.Platform + " of the server " + server,
		Scope:    exit.Scope{Server: server, Service: service, Operation: d.request.Operation, Phase: string(output.PhaseLock)},
		Cause:    "the image offers " + strings.Join(platforms, ", ") + ", and the server is declared with the platform " + s.server.Platform,
		Observed: "no lock was taken, and nothing was changed",
		Next:     []exit.Action{{Action: "publish the image for the platform of the server (build.platforms), or correct the key platform of the server"}},
	}
}

// inspect makes the checks of every given server that need what the
// server states about itself, when the server is reached: before it is
// observed, before its lock is taken and before anything on any server
// changes (HST-033, HST-037, STA-002). A server that was not set up holds
// no lock file, so its checks cannot follow its lock. It runs the fixed
// script of the facts and reads the file VERSION, at the same time on all
// servers. Where every check passed, it records the engine identity of
// each server that had none (HST-034).
func (d *deployment) inspect(ctx context.Context, sites []*site) bool {
	if d.stopped(ctx) {
		return false
	}
	phase := d.phase
	if phase == "" {
		phase = output.PhaseLock
	}
	place := func(s *site) output.Place { return output.Place{Phase: d.phase, Server: s.server.Name} }
	for _, s := range sites {
		d.emit(output.StepStarted{Place: place(s), Step: stepCheckState})
	}
	errs := each(sites, func(s *site) error { return check.AskServer(ctx, d.source(s), &s.observed) })
	asked := true
	var found []check.Finding
	for index, s := range sites {
		d.emit(output.StepFinished{Place: place(s), Step: stepCheckState, State: stateOf(errs[index])})
		if errs[index] != nil {
			asked = false
			continue
		}
		// The engine was reached when it was asked for its identity.
		for _, finding := range check.Server(s.observed) {
			if finding.ID != check.DockerEngine {
				found = append(found, finding)
			}
		}
	}
	if !asked {
		if d.stopped(ctx) {
			return false
		}
		for index, s := range sites {
			if errs[index] != nil {
				d.fail(d.lostBefore(s.server.Name, errs[index], phase))
			}
		}
		return false
	}
	if !d.findings(found, phase) {
		return false
	}
	return d.recordEngines(ctx, phase)
}

// stepCheckState is the step that reads what a server states about
// itself and its state directory.
const stepCheckState output.Step = "check_state"

// recordEngines records the engine identity of every targeted server
// that the project had no record of. The engine of each is the engine of
// its server, and no other contacted server reports its identity
// (HST-034).
func (d *deployment) recordEngines(ctx context.Context, phase output.Phase) bool {
	if d.request.Engines == nil || len(d.record) == 0 {
		return true
	}
	recorded, err := d.request.Engines.Record(ctx, d.namespace.Environment(), d.record)
	if err != nil {
		if d.stopped(ctx) {
			return false
		}
		d.fail(d.refusal(err))
		return false
	}
	for _, name := range recorded {
		info := d.site(name).observed.Info
		d.emit(output.Notice{
			Place: output.Place{Phase: phase, Server: name},
			Text:  "recorded the engine identity " + info.ID + " of " + name + " in .starshift/engines (Docker Engine " + info.Version + ", host name " + info.Name + ")",
		})
	}
	d.record = nil
	return true
}

// networks compares the networks of the project and environment on every
// targeted server with their options, in the preflight phase (NET-003),
// and notes where the default network is missing: the prepare phase
// creates it there (NET-002). An object that holds the name of the
// network without the labels of the project and environment is the
// finding name.collision, which refuses the operation.
func (d *deployment) networks(ctx context.Context) bool {
	if d.stopped(ctx) {
		return false
	}
	found := make([]deploy.Networks, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		observed, err := s.reached.Networks(ctx, d.namespace, s.observed.Facts.IPv6)
		found[slices.Index(d.sites, s)] = observed
		return err
	})
	if !d.answered(ctx, errs) {
		return false
	}
	var all []check.Finding
	for index, s := range d.sites {
		s.networkMissing = found[index].Default == nil
		s.held = found[index].Listed
		all = append(all, found[index].Findings...)
	}
	return d.findings(all, output.PhasePreflight)
}

// holds reports whether the server held a network of the name when the
// preflight phase listed its networks.
func (s *site) holds(network string) bool {
	return slices.ContainsFunc(s.held, func(n engine.Network) bool { return n.Name == network })
}

// routeHazard checks on every targeted server whether IPv6
// forwarding, which Docker Engine switches on for a network with IPv6,
// would take its IPv6 default route away (NET-036). The plan decides
// whether the operation creates a network on a server, so the check
// follows it, and it comes before the confirmation and before anything is
// pulled. A server without IPv6 states no such route.
func (d *deployment) routeHazard(ctx context.Context) bool {
	if d.stopped(ctx) {
		return false
	}
	routes := make([]script.Routes, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		read, err := script.ReadRoutes(ctx, s.link.Runner)
		routes[slices.Index(d.sites, s)] = read
		return err
	})
	failed := false
	for index, s := range d.sites {
		if errs[index] != nil && !d.stopped(ctx) {
			failed = true
			d.fail(d.lostBefore(s.server.Name, errs[index], output.PhasePreflight))
		}
	}
	if failed || d.stopped(ctx) {
		return false
	}
	changing := d.rolling()
	using := d.routed(changing)
	var found []check.Finding
	for index, s := range d.sites {
		creates := slices.Contains(changing, s) && s.networkMissing ||
			slices.Contains(using, s) && (!s.holds(ingress.NetworkName(d.namespace)) || !s.holds(ingress.EdgeNetwork))
		if finding := check.RouteHazard(s.server.Name, routes[index], creates, d.request.AllowRouteHazard); finding != nil {
			found = append(found, *finding)
		}
	}
	return d.findings(found, output.PhasePreflight)
}

// answered reports whether every server answered a step that changes
// nothing that is being served, for the errors of the servers in the
// order of the sites. It reports one error for each server that did not:
// a server that was lost, with exit class 4 while nothing was changed
// (REL-032), and every other error as its server states it.
func (d *deployment) answered(ctx context.Context, errs []error) bool {
	failed := false
	for _, err := range errs {
		failed = failed || err != nil
	}
	if !failed {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	for index, s := range d.sites {
		var lost *deploy.UnknownError
		var reported *exit.StructuredError
		var joined interface{ Unwrap() []error }
		switch err := errs[index]; {
		case err == nil:
		case errors.As(err, &joined) && !errors.As(err, &lost):
			// Every condition that a server showed is reported
			// (IMG-036).
			for _, part := range joined.Unwrap() {
				if errors.As(part, &reported) {
					failure := *reported
					if failure.Scope.Phase == "" {
						failure.Scope.Phase = string(output.PhasePreflight)
					}
					d.fail(&failure)
				} else if part != nil {
					d.fail(d.internal(part))
				}
			}
		case errors.As(err, &lost):
			d.fail(d.lostBefore(s.server.Name, err, output.PhasePreflight))
		case errors.As(err, &reported):
			failure := *reported
			if failure.Scope.Phase == "" {
				failure.Scope.Phase = string(output.PhasePreflight)
			}
			d.fail(&failure)
		default:
			d.fail(d.internal(err))
		}
	}
	return false
}

// created returns the selected members of the run of a server for which
// the plan creates a container: those with the action create or replace.
func (d *deployment) created(s *site) []planner.Member {
	run, runs := d.plan.Run(s.server.Name)
	if !runs {
		return nil
	}
	creates := map[string]bool{}
	for _, server := range d.plan.Servers {
		if server.Name != s.server.Name {
			continue
		}
		for _, step := range server.Steps {
			creates[step.Service] = step.Action == planner.ActionCreate || step.Action == planner.ActionReplace
		}
	}
	var members []planner.Member
	for _, member := range run.Members {
		if !member.NotSelected && creates[member.Name] {
			members = append(members, member)
		}
	}
	return members
}

// createdStateful returns the comparisons of the stateful services that
// the run of a server creates, by the name of the service.
func (d *deployment) createdStateful(s *site) map[string]deploy.StatefulComparison {
	created := map[string]deploy.StatefulComparison{}
	run, runs := d.plan.Run(s.server.Name)
	if !runs {
		return created
	}
	for _, stateful := range run.Stateful {
		comparison, compared := s.stateful[stateful.Name]
		if compared && stateful.Container != nil && creates(comparison.Action) {
			created[stateful.Name] = comparison
		}
	}
	return created
}

// creates reports whether the action of a stateful service creates its
// container.
func creates(action deploy.Action) bool {
	return action == deploy.ActionCreate || action == deploy.ActionCreateFromRecord
}

// images makes sure, in the preflight phase, that every targeted server
// holds every image from which the operation will create a container
// there (IMG-042): it looks the image up by its digest, pulls it where
// it is absent, with the credentials of its registry, and confirms that
// the image which the server then holds has the declared platform of the
// server. The servers are processed at the same time; a failure on one
// does not end the work on the others, and each failing server is
// reported. No service on any server was touched.
func (d *deployment) images(ctx context.Context) bool {
	if d.stopped(ctx) {
		return false
	}
	// The credentials of every registry that a server contacts are
	// resolved before the first pull that needs them (SCT-013).
	needed := map[*site][]string{}
	for _, s := range d.sites {
		for _, member := range d.created(s) {
			if reference := member.Container.Image; !slices.Contains(needed[s], reference) {
				needed[s] = append(needed[s], reference)
			}
		}
		created := d.createdStateful(s)
		for _, name := range slices.Sorted(maps.Keys(created)) {
			reference := created[name].Image
			if !slices.Contains(needed[s], reference) {
				needed[s] = append(needed[s], reference)
			}
			// The registry of an image that a record names is the one of
			// its reference (IMG-031).
			if _, named := d.sources[reference]; !named {
				d.sources[reference] = config.RegistryOf(reference)
			}
		}
	}
	errs := each(d.sites, func(s *site) error {
		for _, reference := range needed[s] {
			if err := d.hold(ctx, s, reference); err != nil {
				return err
			}
		}
		return nil
	})
	// Every image that the local registry held is on its servers now, or
	// the preflight phase ends here: the registry is no longer needed
	// (IMG-037).
	if d.request.Delivery != nil {
		d.request.Delivery.Delivered(ctx)
	}
	if !d.answered(ctx, errs) {
		return false
	}
	// Both checks run, so that one run names everything that they refuse.
	labelled, covered := d.labels(), d.volumePathsCovered()
	return labelled && covered
}

// labels checks the labels of every image from which the operation will
// create a container, on every targeted server and before a container is
// created on any (docs/spec/16-security.md, SEC-022). An image with a
// reserved label that the container would inherit is refused; one whose
// reserved labels are all replaced is a warning, once for the image.
func (d *deployment) labels() bool {
	usable := true
	warned := map[string]bool{}
	check := func(s *site, service, reference string, kind deploy.ContainerKind) {
		d.mu.Lock()
		image := s.images[reference]
		d.mu.Unlock()
		replaced, inherited := deploy.ReservedLabels(image, kind)
		if len(inherited) > 0 {
			usable = false
			d.fail(deploy.RefusedLabels(exit.Scope{Server: s.server.Name, Service: service, Operation: d.request.Operation, Phase: string(output.PhasePreflight)}, reference, inherited))
			return
		}
		if len(replaced) > 0 && !warned[reference] {
			warned[reference] = true
			d.emit(replacedLabels(output.Place{Phase: output.PhasePreflight}, reference, replaced))
		}
	}
	for _, s := range d.sites {
		created := d.createdStateful(s)
		for _, name := range slices.Sorted(maps.Keys(created)) {
			check(s, name, created[name].Image, deploy.StatefulContainer)
		}
		for _, member := range d.created(s) {
			check(s, member.Name, member.Container.Image, deploy.ApplicationContainer)
		}
	}
	return usable
}

// warningImageLabels is the code of the warning that an image carries
// labels of the reserved namespace, which its container replaces
// (SEC-022).
const warningImageLabels output.WarningCode = "image.labels_replaced"

// replacedLabels returns that warning.
func replacedLabels(place output.Place, reference string, replaced []string) output.Warned {
	return output.Warned{
		Place:   place,
		Code:    warningImageLabels,
		Message: "the image " + reference + " carries the reserved labels " + strings.Join(replaced, ", ") + "; starshift replaces their values on the container",
	}
}

// hold makes sure that one server holds one image.
func (d *deployment) hold(ctx context.Context, s *site, reference string) error {
	// A rollback looked the image up when it computed its plan, under the
	// lock: an image that the server held then is not looked up again.
	d.mu.Lock()
	image, held := s.images[reference]
	d.mu.Unlock()
	if !held {
		var err error
		if image, held, err = s.reached.ImageHeld(ctx, reference); err != nil {
			return err
		}
	}
	if !held && d.delivers(reference) {
		err := d.deliver(ctx, s, reference)
		if err != nil {
			return err
		}
		if image, held, err = s.reached.ImageHeld(ctx, reference); err != nil {
			return err
		}
		if !held {
			return d.notHeld(s, reference)
		}
	}
	if held && d.delivers(reference) {
		// A delivered image gets its stable tag once, also when an
		// earlier run pulled it and ended before the tag (IMG-035).
		if err := d.stableTag(ctx, s, image, reference); err != nil {
			return err
		}
	}
	if !held {
		// The credentials of the registry are resolved when the first
		// server has to contact it (IMG-031).
		if registry := d.sourceOf(reference); registry != "" {
			if failures := d.pullCredentials(ctx, registry); len(failures) > 0 {
				return failures[0]
			}
		}
		place := output.Place{Phase: output.PhasePreflight, Server: s.server.Name}
		d.emit(output.StepStarted{Place: place, Step: output.StepPullImage, Waits: reference})
		err := s.reached.PullImage(ctx, reference)
		state := stateOf(err)
		if err != nil && ctx.Err() != nil {
			state = output.StateFailed
		}
		d.emit(output.StepFinished{Place: place, Step: output.StepPullImage, State: state, Detail: reference})
		if err != nil {
			return err
		}
		if image, held, err = s.reached.ImageHeld(ctx, reference); err != nil {
			return err
		}
		if !held {
			return d.notHeld(s, reference)
		}
	}
	if platform := deploy.PlatformOf(image); platform != "" && s.server.Platform != "" && platform != s.server.Platform {
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.ImagePlatformMismatch,
			Message:  "the image " + reference + " that " + s.server.Name + " holds has the platform " + platform + ", and the server is declared with " + s.server.Platform,
			Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation},
			Cause:    "the operating system and the architecture of the image that the server selected differ from the declared platform of the server",
			Observed: "no service was touched on any server",
			Next:     []exit.Action{{Action: "publish the image for the platform of the server (build.platforms), or correct the key platform of the server"}},
		}
	}
	d.mu.Lock()
	s.images[reference] = image
	d.mu.Unlock()
	return nil
}

// notHeld is the failure of a pull after which the server does not hold
// the image.
func (d *deployment) notHeld(s *site, reference string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImagePullFailed,
		Message:  s.server.Name + " does not hold the image " + reference + " after its pull",
		Scope:    exit.Scope{Server: s.server.Name, Operation: d.request.Operation},
		Cause:    "the pull ended without an error, and the reference does not resolve on the server",
		Observed: "no service was touched on any server",
		Next:     []exit.Action{{Action: "check the image store of the Docker Engine of the server, then run the command again"}},
	}
}

// sourceOf returns the registry of an image of the operation, or the
// empty text for an image whose registry the request did not name.
func (d *deployment) sourceOf(reference string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sources[reference]
}

// pullCredentials resolves the credentials of a registry for a pull. The
// servers of an operation pull at the same time, and the credentials are
// resolved once.
func (d *deployment) pullCredentials(ctx context.Context, registry string) []*exit.StructuredError {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, known := d.auths[registry]; known || d.request.Credentials == nil {
		return nil
	}
	auth, failures := d.request.Credentials(ctx, registry)
	if len(failures) > 0 {
		return failures
	}
	d.auths[registry] = auth
	return nil
}

// deliverable reports whether the value of a secret can reach a
// container through its environment: valid UTF-8, no NUL byte and at
// most 64 KiB (SCT-016).
func deliverable(value engine.Secret) bool {
	content := value.Reveal()
	return len(content) <= maxVariable && utf8.Valid(content) && !slices.Contains(content, 0)
}

// secrets resolves, in the preflight phase, the secrets of every
// container that the operation will create, once, so that a secret that
// cannot be resolved is found before a service is touched
// (docs/spec/12-secrets.md, SCT-013). A server receives a secret only
// where the configuration gives it to a service on that server
// (SCT-010): the names come from the definitions that the configuration
// renders for the server. A definition that a release record holds may
// name only secrets that the configuration gives to the same service on
// the same server (SCT-026): every definition that a rollback restores,
// the one that a failed stop-first replacement of a rollback returns to,
// and that of a stateful service that is created from its record; any
// other name refuses the operation before a secret is resolved. The
// definition that a failed stop-first replacement of a deployment returns
// to is never such a case: the planner withholds one that names a secret
// beyond them, the plan states it, and the deployment goes ahead without
// it (REL-016).
func (d *deployment) secrets(ctx context.Context) bool {
	if d.stopped(ctx) {
		return false
	}
	var names []string
	// variables holds the secrets that reach a container through its
	// environment, whose values must fit an environment variable
	// (SCT-016). A secret that only a file receives may hold any bytes.
	variables := map[string]bool{}
	granted := true
	for _, s := range d.sites {
		for _, member := range d.created(s) {
			for _, name := range member.Container.Definition.Variables() {
				variables[name] = true
			}
			if member.Former != nil {
				for _, name := range member.Former.Definition.Variables() {
					variables[name] = true
				}
			}
			named := member.Container.Definition.Secrets()
			// The definitions of a deployment are rendered from the
			// configuration, so what they name is what the configuration
			// gives. Those of a rollback come from a record, which is data
			// of a server: the configuration is asked what it gives to the
			// service on that server.
			given := named
			if d.rollback != nil {
				given = definition.Given(d.request.Plan.Effective, d.request.Plan.Inventory, member.Name, s.server.Name)
			}
			if member.Former != nil {
				named = append(slices.Clone(named), member.Former.Definition.Secrets()...)
			}
			for _, name := range named {
				if !slices.Contains(given, name) {
					granted = false
					d.fail(d.notGiven(s.server.Name, member.Name, name))
					continue
				}
				s.secrets[name] = true
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
		created := d.createdStateful(s)
		for _, service := range slices.Sorted(maps.Keys(created)) {
			given := definition.Given(d.request.Plan.Effective, d.request.Plan.Inventory, service, s.server.Name)
			for _, name := range created[service].Secrets {
				if !slices.Contains(given, name) {
					granted = false
					d.fail(d.notGiven(s.server.Name, service, name))
					continue
				}
				s.secrets[name] = true
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
	}
	if !granted {
		return false
	}
	delivered := slices.Clone(names)
	names = d.hookSecrets(names)
	if len(names) == 0 {
		return true
	}
	if d.request.Secrets == nil {
		d.fail(d.internal(&inputError{field: "secrets", problem: "the plan names secrets, and nothing resolves them"}))
		return false
	}
	slices.Sort(names)
	if failures := d.request.Secrets.Resolve(ctx, names); len(failures) > 0 {
		if d.stopped(ctx) {
			return false
		}
		for _, failure := range failures {
			reported := *failure
			reported.Scope.Phase = string(output.PhasePreflight)
			d.fail(&reported)
		}
		return false
	}
	usable := d.hookSecretsUsable()
	for _, name := range delivered {
		value, resolved := d.request.Secrets.Value(name)
		if resolved && value != nil && (!variables[name] || deliverable(value)) {
			continue
		}
		usable = false
		d.fail(&exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.SecretNotDeliverable,
			Message:  "the secret " + name + " cannot be delivered as an environment variable",
			Scope:    exit.Scope{Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
			Cause:    "a value that reaches a container through its environment is valid UTF-8, holds no NUL byte and has at most 64 KiB",
			Observed: "no container was created, replaced or stopped",
			Next:     []exit.Action{{Action: "deliver the secret as a file, or give it a value that an environment variable can hold"}},
		})
	}
	return usable
}

// notGiven returns the refusal of a secret that a record names
// for a service and that the configuration does not give to that service
// on that server (SCT-026).
func (d *deployment) notGiven(server, service, name string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SecretNotGiven,
		Message:  "a record of " + server + " names the secret " + name + " for the service " + service + ", and the configuration does not give that secret to the service on that server",
		Scope:    exit.Scope{Server: server, Service: service, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "a secret that a record names is delivered only where the configuration on the operator machine gives it to the same service on the same server: a record is data of a server",
		Observed: "no secret was resolved for the server, and no running service was touched",
		Next:     []exit.Action{{Action: "give the secret to the service in its environment or its server_environment for that server, then run the command again", Command: d.command()}},
	}
}

// secretsOf returns the values of the secrets that the containers of one
// server receive: those that the configuration gives to a service on
// that server, and no others.
func (d *deployment) secretsOf(s *site) definition.Secrets {
	return func(name string) (engine.Secret, bool) {
		if !s.secrets[name] || d.request.Secrets == nil {
			return nil, false
		}
		return d.request.Secrets.Value(name)
	}
}

// declared returns the run of a server with what the image of each
// selected member declares on that server: the readiness check of a
// service without a route follows from whether its image declares a
// health check (docs/spec/08-services.md, SVC-015), which the definition
// leaves open and the preflight phase read from the image that the
// server holds.
func (d *deployment) declared(s *site, run planner.Run) planner.Run {
	run.Members = slices.Clone(run.Members)
	for index, member := range run.Members {
		image, read := s.images[member.Container.Image]
		if member.NotSelected || !read {
			continue
		}
		member.Container.Readiness, member.Container.HealthCheck = member.Container.Definition.Check(definition.Image{
			Reference:   member.Container.Image,
			HealthCheck: image.HealthCheck,
			StartPeriod: image.StartPeriod,
		})
		run.Members[index] = member
	}
	return run
}

// provide creates the networks of the project and environment on every
// given server on which the preflight phase found none, in the prepare
// phase and after the pending release record was written there
// (NET-002). It returns whether every network exists.
func (d *deployment) provide(ctx context.Context, sites []*site) bool {
	var missing []*site
	for _, s := range sites {
		if s.networkMissing {
			missing = append(missing, s)
		}
	}
	if len(missing) == 0 {
		return true
	}
	place := func(s *site) output.Place { return output.Place{Phase: output.PhasePrepare, Server: s.server.Name} }
	for _, s := range missing {
		d.emit(output.StepStarted{Place: place(s), Step: output.StepCreateNetwork})
	}
	errs := each(missing, func(s *site) error {
		_, err := s.reached.CreateNetworks(ctx, d.namespace, s.observed.Facts.IPv6)
		return err
	})
	provided := true
	for index, s := range missing {
		d.emit(output.StepFinished{Place: place(s), Step: output.StepCreateNetwork, State: stateOf(errs[index])})
		if errs[index] == nil {
			continue
		}
		provided = false
		d.notProvided(s, errs[index], "whether the network of the project was created on the server is not known; no service was touched")
	}
	return provided
}

// notProvided reports the error of a server on which the prepare phase
// could not create something that the services need. unknown states what
// is not known where the server was lost.
func (d *deployment) notProvided(s *site, err error, unknown string) {
	var stopped *deploy.UnknownError
	var reported *exit.StructuredError
	switch {
	case errors.As(err, &stopped):
		failure := d.lost(s.server.Name, stopped, exit.Partial, unknown)
		d.fail(failure)
		d.finish(s, output.ServerUnknown, failure.Message)
	case errors.As(err, &reported):
		failure := *reported
		failure.Scope.Phase = string(output.PhasePrepare)
		d.fail(&failure)
	default:
		d.fail(d.internal(err))
	}
}
