package operation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/output"
)

// The time limits of the hook points on-failure and finally, which count
// from the moment at which the first of them is about to run
// (docs/spec/13-hooks.md, HKS-013 and HKS-014). The termination of an
// entry lies within a limit: the entry is sent SIGTERM one kill delay
// before its end.
const (
	// closingLimit is the limit of all entries of both hook points.
	closingLimit = 5 * time.Minute
	// stoppedLimit is the limit of all entries of both hook points after
	// the work of the invocation was stopped, and stoppedEntryLimit that
	// of one entry then.
	stoppedLimit      = 30 * time.Second
	stoppedEntryLimit = 10 * time.Second
)

// Hooks holds the hook entries of one invocation and their results. A
// command creates one for a deployment or a rollback and gives it to the
// operation, which runs the hook points up to post-deploy. When the
// operation has ended, the command calls Close, which runs on-failure and
// finally. A nil *Hooks has no entries.
//
// The entries of an invocation run one at a time, so the methods are not
// called at the same time.
type Hooks struct {
	setup HookSetup
	// variables holds what the command knows at the next hook point.
	variables hook.Variables
	results   []hook.Result

	// The limits of the hook points on-failure and finally.
	closing, stopped, stoppedEntry time.Duration
}

// HookSetup is what the hook entries of an invocation are run from.
type HookSetup struct {
	// Entries holds the declared entries of every hook point, as
	// hook.Entries returns them.
	Entries map[hook.Point][]hook.Entry
	// Runner runs the entries on the operator machine.
	Runner *hook.Runner
	// Secrets resolves the secrets of the entries of on-failure and
	// finally. It resolves each secret at most once in the invocation.
	Secrets Secrets
	// Variables holds what the command knows before its operation
	// begins: the command, the operation identifier, the project, the
	// environment, the configuration file and the start of the
	// invocation, and the version, the servers and the services where the
	// command line fixes them.
	Variables hook.Variables
	// Events takes the warnings about entries.
	Events Reporter
}

// NewHooks returns the hook entries of an invocation. Nothing runs.
func NewHooks(setup HookSetup) *Hooks {
	if setup.Events == nil {
		setup.Events = silent{}
	}
	return &Hooks{setup: setup, variables: setup.Variables, closing: closingLimit, stopped: stoppedLimit, stoppedEntry: stoppedEntryLimit}
}

// Results returns the result of every entry of every hook point that the
// command reached, in their order (HKS-016).
func (h *Hooks) Results() []hook.Result {
	if h == nil {
		return nil
	}
	return slices.Clone(h.results)
}

// entries returns the entries of a hook point.
func (h *Hooks) entries(point hook.Point) []hook.Entry {
	if h == nil {
		return nil
	}
	return h.setup.Entries[point]
}

// run runs the entries of a hook point and keeps their results.
func (h *Hooks) run(ctx context.Context, point hook.Point, place output.Place) hook.PointResult {
	result := h.setup.Runner.RunPoint(ctx, point, h.entries(point), h.variables, place)
	h.results = append(h.results, result.Entries...)
	return result
}

// Building gives the hook entries what is known once the source of a build
// is prepared: the version and the directory that is built (HKS-007).
func (h *Hooks) Building(version, sourceDir string) {
	if h != nil {
		h.variables.Version, h.variables.SourceDir = version, sourceDir
	}
}

// Built gives the hook entries the project image of a build: the image ID
// of an image that was built and is not published yet, without a digest,
// or the reference of a published image with its release digest.
func (h *Hooks) Built(reference, digest string, platforms []string) {
	if h != nil {
		h.variables.Image, h.variables.Images = reference, []string{reference}
		h.variables.ImageDigest, h.variables.ImagePlatforms = digest, slices.Clone(platforms)
	}
}

// ActsOn gives the hook entries the names of the services on which the
// operation of the command acts, where its plan states them.
func (h *Hooks) ActsOn(services []string) {
	if h != nil {
		h.variables.Services = slices.Clone(services)
	}
}

// Declared reports whether a hook point has entries.
func (h *Hooks) Declared(point hook.Point) bool { return len(h.entries(point)) > 0 }

// ResolveBuild resolves the secrets of the entries of pre-build and
// post-build together with the build secrets of the build, before the
// first entry runs, and returns every failure
// (docs/spec/12-secrets.md, SCT-013): a secret without a value, and one
// that cannot be the environment variable of an entry. Whether a build
// secret can be delivered to the build is for the build to check.
func (h *Hooks) ResolveBuild(ctx context.Context, build []string) []*exit.StructuredError {
	entries := slices.Concat(h.entries(hook.PreBuild), h.entries(hook.PostBuild))
	names := slices.Clone(build)
	for _, entry := range entries {
		for _, name := range entry.Secrets {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	if failures := h.setup.Secrets.Resolve(ctx, names); len(failures) > 0 {
		return failures
	}
	return h.setup.Runner.CheckSecrets(entries)
}

// RunBuild runs the entries of pre-build or post-build in a phase of a
// build. An error means that the command does not continue past the hook
// point: the failure of an entry, with the exit class 1 (HKS-012), or the
// end of ctx.
func (h *Hooks) RunBuild(ctx context.Context, point hook.Point, phase output.Phase) error {
	if !h.Declared(point) {
		return nil
	}
	result := h.run(ctx, point, output.Place{Phase: phase})
	if result.Succeeded() {
		return nil
	}
	if stopped, found := result.Stopped(); found {
		if failure := stopped.Failure(exit.Failed); failure != nil {
			return failure
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("the hook point " + string(point) + " did not run to its end")
}

// Ending is how a command ended, as the entries of on-failure and finally
// receive it.
type Ending struct {
	// Outcome is the outcome of the command, and Class the exit class
	// with which it ends.
	Outcome output.Outcome
	Class   exit.Class
	// FailedAt is the phase or the hook point at which the command
	// failed, and Err its error. Both are empty for a command that
	// succeeded.
	FailedAt string
	Err      *exit.StructuredError
}

// Close runs the hook points on-failure and finally of a command whose
// outcome is decided (HKS-013): on-failure unless the outcome is
// succeeded or unchanged, and finally in every case. Neither runs when a
// confirmation was declined. Nothing that an entry does changes the
// outcome: a failure is reported as a warning that names the entry.
//
// ctx is the context of the work of the invocation. When it has ended,
// by a signal or at the limit of --timeout, the entries run within the
// limits of HKS-014 after an interruption. When it ends while an entry
// of on-failure runs, that entry is cancelled, the entries after it do
// not run, and finally runs within those limits.
func (h *Hooks) Close(ctx context.Context, ending Ending) {
	if h == nil || ending.Outcome == output.OutcomeDeclined {
		return
	}
	h.variables.Outcome, h.variables.ExitCode = string(ending.Outcome), ending.Class
	h.variables.FailedPhase = ending.FailedAt
	if ending.Err != nil {
		h.variables.ErrorMessage = ending.Err.Message
	}
	points := []hook.Point{hook.Finally}
	if ending.Outcome != output.OutcomeSucceeded && ending.Outcome != output.OutcomeUnchanged {
		points = []hook.Point{hook.OnFailure, hook.Finally}
	}
	// The limits count from the moment the first hook point with entries
	// is about to run. They are measured with the clock of the system, as
	// every deadline of a context is.
	var end time.Time
	interrupted := false
	for _, point := range points {
		if len(h.entries(point)) == 0 {
			continue
		}
		limit, entry := h.closing, time.Duration(0)
		if end.IsZero() {
			end = time.Now().Add(limit)
		}
		parent := ctx
		if ctx.Err() != nil {
			parent = context.WithoutCancel(ctx)
			if !interrupted {
				interrupted = true
				if after := time.Now().Add(h.stopped); after.Before(end) {
					end = after
				}
			}
			limit, entry = h.stopped, h.stoppedEntry
		}
		h.closePoint(parent, point, end, limit, entry)
	}
}

// closePoint runs one of the hook points on-failure and finally. end is
// the end of the limit of both, limit its value, and entry the limit of
// one entry, or zero for none beside its timeout.
func (h *Hooks) closePoint(ctx context.Context, point hook.Point, end time.Time, limit, entry time.Duration) {
	// The kill delay lies within the limit.
	ctx, cancel := context.WithDeadlineCause(ctx, end.Add(-hook.KillDelay()),
		errors.New("the limit of "+duration.Format(limit)+" of the hook points on-failure and finally"))
	defer cancel()
	entries := h.entries(point)

	// The secrets of the entries are resolved when the hook point is about
	// to run, within the limit. A secret that has no value fails the
	// entries that receive it, and no other (SCT-013).
	causes := map[string]string{}
	for _, one := range entries {
		if len(one.Secrets) == 0 || ctx.Err() != nil {
			continue
		}
		if h.setup.Secrets == nil {
			causes[one.ID] = "nothing resolves the secrets of the entry"
			continue
		}
		if failures := h.setup.Secrets.Resolve(ctx, one.Secrets); len(failures) > 0 && ctx.Err() == nil {
			var messages []string
			for _, failure := range failures {
				messages = append(messages, failure.Message)
			}
			causes[one.ID] = strings.Join(messages, "; ")
		}
	}

	place := output.Place{Phase: output.PhaseFinalise}
	result := h.setup.Runner.Each(ctx, point, entries, place, func(one hook.Entry) hook.Result {
		if cause, refused := causes[one.ID]; refused {
			return h.setup.Runner.Refuse(point, one, cause, place)
		}
		run := ctx
		if entry > 0 {
			limited, release := context.WithTimeoutCause(ctx, entry, errors.New("the limit of "+duration.Format(entry)+" of an entry after the command was stopped"))
			defer release()
			run = limited
		}
		return h.setup.Runner.RunEntry(run, point, one, h.variables, place)
	})
	h.results = append(h.results, result.Entries...)
	if stopped, found := result.Stopped(); found {
		if failure := stopped.Failure(exit.Failed); failure != nil {
			h.warn(failure, place)
		}
		return
	}
	if !result.Succeeded() && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		h.setup.Events.Emit(output.Warned{
			Place: place, Code: output.WarningCode(exit.HookTimedOut),
			Message: "entries of the hook point " + string(point) + " did not run: " + context.Cause(ctx).Error() + " was reached",
		})
	}
}

// warn reports the failure of an entry that changes no outcome.
func (h *Hooks) warn(failure *exit.StructuredError, place output.Place) {
	message := failure.Message
	if strings.HasSuffix(message, "it did not run") {
		message += ": " + failure.Cause
	}
	h.setup.Events.Emit(output.Warned{Place: place, Code: output.WarningCode(failure.Code), Message: message})
}

// describe gives the hook entries what the operation knows once its plan
// is computed (HKS-007): the release and its images, the current release
// of the servers before the operation, the servers and the services.
func (d *deployment) describe() {
	h := d.request.Hooks
	if h == nil {
		return
	}
	v := &h.variables
	v.Release, v.Version = d.plan.Decision.Release, d.plan.Version
	v.Servers, v.Services = d.names(), slices.Clone(d.plan.Services)
	v.PreviousRelease, v.PreviousVersion = "", ""
	for index, s := range d.sites {
		release, version := "", ""
		if current, known := s.records.CurrentRelease(); known {
			release, version = current, s.records.Current.Version
		}
		if index > 0 && release != v.PreviousRelease {
			v.PreviousRelease, v.PreviousVersion = "", ""
			break
		}
		v.PreviousRelease, v.PreviousVersion = release, version
	}

	// The images of the release, in the order of the services and with the
	// project image first, and the platforms of the project image: those
	// that the registry named, and otherwise those of the containers.
	var references, platforms []string
	project := ""
	for _, service := range d.request.Plan.Inventory.Services {
		for _, s := range d.sites {
			reference, platform := d.imageOf(s, service.Name)
			if reference == "" {
				continue
			}
			if !slices.Contains(references, reference) {
				references = append(references, reference)
			}
			if ownImage(d.request.Plan.Effective, service.Name) {
				continue
			}
			if project == "" {
				project = reference
			}
			if reference == project && platform != "" && !slices.Contains(platforms, platform) {
				platforms = append(platforms, platform)
			}
		}
	}
	if project != "" {
		references = append([]string{project}, slices.DeleteFunc(references, func(reference string) bool { return reference == project })...)
	}
	if named := d.platforms[project]; len(named) > 0 {
		platforms = slices.Clone(named)
	}
	v.Image, v.Images, v.ImagePlatforms = project, references, platforms
	v.ImageDigest, _ = definition.Digest(project)
}

// imageOf returns the image of an application service in the release of
// the operation, and its platform on a server, or empty texts where the
// release has none there. A deployment names the image of every service.
// The image of a rollback is that of the run of the server, or that of
// the current record of a server that is on the release already.
func (d *deployment) imageOf(s *site, service string) (reference, platform string) {
	if run, runs := d.plan.Run(s.server.Name); runs {
		for _, member := range run.Members {
			if member.Name == service && !member.NotSelected {
				reference, platform = member.Container.Image, member.Platform
			}
		}
	} else if current, known := s.records.CurrentRelease(); known && current == d.plan.Decision.Release {
		recorded := s.records.Current.Services[service]
		reference, platform = recorded.Image, recorded.Platform
	}
	if image, named := d.request.Plan.Release.Images[service]; named {
		reference = image.Reference
	}
	return reference, platform
}

// ownImage reports whether the configuration gives a service an image of
// its own, so that it does not run the project image
// (docs/spec/03-build-and-images.md, IMG-001).
func ownImage(effective *config.Effective, service string) bool {
	node := effective.Document
	for _, key := range []string{"services", service} {
		if node == nil || node.Kind != config.KindMap {
			return false
		}
		entry, found := node.Entry(key)
		if !found {
			return false
		}
		node = entry.Value
	}
	if node == nil || node.Kind != config.KindMap {
		return false
	}
	for _, key := range []string{"image", "build"} {
		if entry, found := node.Entry(key); found && entry.Value != nil && (entry.Value.Text != "" || len(entry.Value.Entries) > 0) {
			return true
		}
	}
	return false
}

// hookSecrets adds to the names of the secrets that the preflight phase
// resolves those of the entries that are going to run (SCT-013): the
// entries of the hook points up to post-deploy, or those of post-deploy
// alone when the plan holds no change.
func (d *deployment) hookSecrets(names []string) []string {
	for _, entry := range d.hookEntries() {
		for _, name := range entry.Secrets {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// hookEntries returns the entries of the hook points that the operation
// runs for its plan.
func (d *deployment) hookEntries() []hook.Entry {
	points := []hook.Point{hook.PreDeploy, hook.PreSwitch, hook.PreBatch, hook.PostBatch, hook.PostDeploy}
	if d.plan.Unchanged() {
		points = points[len(points)-1:]
	}
	var entries []hook.Entry
	for _, point := range points {
		if point == hook.PreSwitch && d.rollback != nil {
			continue
		}
		entries = append(entries, d.request.Hooks.entries(point)...)
	}
	return entries
}

// hookSecretsUsable reports whether every secret of the entries that are
// going to run can be the environment variable of an entry (HKS-008).
func (d *deployment) hookSecretsUsable() bool {
	entries := d.hookEntries()
	if len(entries) == 0 {
		return true
	}
	failures := d.request.Hooks.setup.Runner.CheckSecrets(entries)
	for _, failure := range failures {
		failure.Scope.Phase = string(output.PhasePreflight)
		d.fail(failure)
	}
	return len(failures) == 0
}

// hooked runs the entries of a hook point of the operation and reports
// whether the operation continues past it (HKS-012). class is the exit
// class of a failure of an entry on its own. An entry that was cancelled
// is no failure of its own: the work of the invocation ended, which the
// operation reports once. A hook point without entries does nothing.
func (d *deployment) hooked(ctx context.Context, point hook.Point, class exit.Class) bool {
	h := d.request.Hooks
	if len(h.entries(point)) == 0 {
		return true
	}
	if d.stopped(ctx) {
		return false
	}
	return d.passed(ctx, point, class, h.run(ctx, point, output.Place{Phase: d.phase}))
}

// passed reports whether the operation continues past a hook point with
// a result, and reports the failure of the entry that stopped it.
func (d *deployment) passed(ctx context.Context, point hook.Point, class exit.Class, result hook.PointResult) bool {
	if result.Succeeded() {
		return true
	}
	if d.failedAt == "" {
		d.failedAt = string(point)
	}
	if stopped, found := result.Stopped(); found {
		if failure := stopped.Failure(class); failure != nil {
			failure.Scope = exit.Scope{Release: d.plan.Decision.Release, Operation: d.request.Operation, Phase: string(d.phase)}
			d.fail(failure)
			return false
		}
	}
	// The work of the invocation ended during the hook point.
	d.stopped(ctx)
	return false
}

// behind returns the exit class of a failure that keeps the operation
// from starting a batch: 5 when a service was made current or a stateful
// service was created before, and otherwise 1 (HKS-012).
func (d *deployment) behind() exit.Class {
	if d.createdAny() {
		return exit.Partial
	}
	for _, s := range d.sites {
		if s.result.Outcome == output.ServerSucceeded || s.result.Outcome == output.ServerPartial || s.result.Outcome == output.ServerUnknown {
			return exit.Partial
		}
	}
	return exit.Failed
}

// batchOf gives the hook entries the batch with the given number, counted
// from 1, before it begins (HKS-017).
func (d *deployment) batchOf(number, count int, batch []*site) {
	h := d.request.Hooks
	if h == nil {
		return
	}
	h.variables.Batch = hook.Batch{Index: number, Count: count}
	for _, s := range batch {
		h.variables.Batch.Servers = append(h.variables.Batch.Servers, s.server.Name)
		h.variables.Batch.Addresses = append(h.variables.Batch.Addresses, s.server.Host)
	}
}

// batchEnded runs the entries of post-batch after a batch and reports
// whether the operation continues. failed states that a server of the
// batch did not succeed: a failure of an entry is then only a warning.
// last states that no batch follows: a failure is then one of a later
// step, because every targeted server runs the release (HKS-012).
func (d *deployment) batchEnded(ctx context.Context, batch []*site, failed, last bool) bool {
	h := d.request.Hooks
	if h == nil {
		return true
	}
	ended := &h.variables.Batch
	ended.Outcome = string(output.OutcomeSucceeded)
	for _, s := range batch {
		switch s.result.Outcome {
		case output.ServerSucceeded:
			ended.Succeeded = append(ended.Succeeded, s.server.Name)
		case output.ServerPartial, output.ServerUnknown:
			ended.Outcome = string(output.OutcomeFailed)
			ended.Unknown = append(ended.Unknown, s.server.Name)
		default:
			ended.Outcome = string(output.OutcomeFailed)
			ended.Failed = append(ended.Failed, s.server.Name)
		}
	}
	continues := true
	switch {
	case failed:
		if len(h.entries(hook.PostBatch)) == 0 || ctx.Err() != nil {
			break
		}
		result := h.run(ctx, hook.PostBatch, output.Place{Phase: d.phase})
		if stopped, found := result.Stopped(); found {
			if failure := stopped.Failure(exit.Partial); failure != nil {
				h.warn(failure, output.Place{Phase: d.phase})
			}
		}
	case last:
		if !d.hooked(ctx, hook.PostBatch, exit.LiveWithFailures) {
			d.later, continues = true, false
		}
	default:
		continues = d.hooked(ctx, hook.PostBatch, exit.Partial)
	}
	if continues && !failed {
		// What follows is no failure within the batch.
		h.variables.Batch = hook.Batch{}
	}
	return continues
}

// deployed runs the entries of post-deploy, after the finalise phase and
// without a lock, when the outcome of the operation is succeeded or
// unchanged. The release stays live and recorded as succeeded when an
// entry fails (HKS-012).
func (d *deployment) deployed(ctx context.Context) {
	h := d.request.Hooks
	if len(h.entries(hook.PostDeploy)) == 0 || d.class() != exit.Success {
		return
	}
	h.variables.Outcome = string(outcomeOf(exit.Success, d.outcomes(), false))
	d.phase = output.PhaseFinalise
	if !d.hooked(ctx, hook.PostDeploy, exit.LiveWithFailures) {
		d.later = true
		if d.halt != nil {
			d.fail(d.halted())
		}
	}
	d.phase = ""
}
