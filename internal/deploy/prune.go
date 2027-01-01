package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// What the command "prune" needs of a server beside the survey and the
// release records (docs/design/design.md, section 9.3): which container
// of a service with a route is current, the images that other projects and
// environments name, and the requests that delete what it lists.

// stepPruneTask is the step of the removal of one task container, as an
// *UnknownError names it.
const stepPruneTask = "remove_task_container"

// Forwarding is what the ingress of a server holds for the services of a
// project and environment. Where the site record of the live generation
// has an entry for a service, the pointer file of the service and not its
// record names its current container (design, section 4.2).
type Forwarding struct {
	// Unknown states why it is not known which containers of the project
	// and environment the ingress forwards to, or is empty.
	Unknown string
	// Services holds the entry of each service that has one.
	Services map[string]Forwarded
}

// Forwarded is the entry of one service.
type Forwarded struct {
	// Replacing is the mark of the entry.
	Replacing bool
	// Upstream states that the service has a current container, and Alias
	// is its upstream alias, which the pointer file of the service holds.
	Upstream bool
	Alias    string
	// Forwards states that the running ingress forwards to the current
	// container.
	Forwards bool
	// Problem states why the pointer file names no container, or is empty.
	Problem string
}

// Forwarding reads what the ingress of the server holds for the services
// of a project and environment. It takes no lock, changes nothing and
// settles nothing: where the outcome of the last change of the ingress is
// unknown, so is what it forwards to.
func (s *Server) Forwarding(ctx context.Context, namespace state.Namespace) (Forwarding, error) {
	none := Forwarding{}
	if s.Ingress == nil || s.Reader == nil {
		return none, &InputError{Field: "server", Problem: "the ingress or the reader is missing"}
	}
	observed, err := s.Ingress.Observe(ctx)
	if err != nil {
		return none, fmt.Errorf("observe the ingress of %s: %w", s.Name, err)
	}
	unknown := ""
	switch container := observed.Container; {
	case observed.State == ingress.Interrupted:
		unknown = "the outcome of the last change of the ingress is unknown"
	case observed.Live == 0:
		unknown = "the live configuration of the ingress cannot be read"
	case observed.State == ingress.NotRunning && container != nil && !hasEnded(container.State):
		unknown = observed.Problem
	}
	if unknown != "" {
		// Only a project and environment with a site is concerned.
		sited, err := s.Sited(ctx, namespace)
		if err != nil || !sited {
			return none, err
		}
		return Forwarding{Unknown: unknown}, nil
	}
	site, found, err := s.Ingress.Site(ctx, observed.Live, namespace)
	switch {
	case errors.Is(err, ingress.ErrUnreadable):
		return Forwarding{Unknown: err.Error()}, nil
	case err != nil:
		return none, fmt.Errorf("read the routes of %s: %w", s.Name, err)
	case !found:
		return none, nil
	}
	forwarding := Forwarding{Services: map[string]Forwarded{}}
	for name, entry := range site.Services {
		forwarded := Forwarded{
			Replacing: entry.Replacing,
			Upstream:  entry.Upstream != nil,
			Forwards:  entry.Forwards() && observed.State == ingress.Running,
		}
		if forwarded.Upstream {
			alias, held, err := s.Ingress.Pointer(ctx, namespace, name)
			var finding *ingress.FindingError
			switch {
			case errors.As(err, &finding):
				forwarded.Problem = finding.Finding.Observed
			case err != nil:
				return none, fmt.Errorf("read the pointer file of %s on %s: %w", name, s.Name, err)
			case !held:
				forwarded.Problem = "the pointer file " + ingress.PointerFile(namespace, name) + " is missing"
			default:
				forwarded.Alias = alias
			}
		}
		forwarding.Services[name] = forwarded
	}
	return forwarding, nil
}

// hasEnded reports whether a container in the state has no process.
func hasEnded(s engine.State) bool {
	return s == engine.StateCreated || s == engine.StateExited || s == engine.StateDead
}

// Sited reports whether a generation of the ingress configuration of the
// server holds a site of the project and environment.
func (s *Server) Sited(ctx context.Context, namespace state.Namespace) (bool, error) {
	generations, err := s.Reader.ReadDir(ctx, state.GenerationsDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	}
	for _, name := range generations {
		number, err := strconv.ParseUint(name, 10, 64)
		if err != nil {
			continue
		}
		generation := state.Generation(number)
		sites, err := s.Reader.ReadDir(ctx, generation.SitesDir())
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return false, err
		}
		for _, file := range sites {
			path := generation.SitesDir() + "/" + file
			if path == generation.SiteFile(namespace) || path == generation.SiteRecordFile(namespace) {
				return true, nil
			}
		}
	}
	return false, nil
}

// Standing is what is known of the containers of a service with a record.
type Standing struct {
	// Replacing states that the service is being replaced, or that an
	// update of a stateful service is open. Nothing of it is a leftover
	// that a command other than the one that continues may clear.
	Replacing bool
	// Unknown states why it is not known which container is current, or
	// is empty.
	Unknown string
	// Leftovers holds the containers that are not current.
	Leftovers []engine.ContainerSummary
	// Forwards states that the running ingress forwards to the current
	// container of the service.
	Forwards bool
}

// Standing returns what is known of a service of a survey.
func (f Forwarding) Standing(namespace state.Namespace, service Surveyed) Standing {
	entry, routed := f.Services[service.Name]
	standing := Standing{Replacing: service.Replacing() || entry.Replacing, Forwards: entry.Forwards}
	if update := service.Definition; update != nil && (update.Updating || update.Earlier != nil || update.Returning != nil) {
		standing.Replacing = true
	}
	switch {
	case standing.Replacing:
		return standing
	case f.Unknown != "":
		standing.Unknown = f.Unknown
		return standing
	case entry.Problem != "":
		standing.Unknown = entry.Problem
		return standing
	}
	target := Target{Namespace: namespace, Name: service.Name}
	for _, c := range service.Containers {
		current := c.Role == RoleCurrent
		if routed {
			current = entry.Upstream && aliasOf(target, c.Name) == entry.Alias
		}
		if !current {
			standing.Leftovers = append(standing.Leftovers, c.ContainerSummary)
		}
	}
	return standing
}

// CurrentOf returns the service whose current container a container is, or
// the empty string: a record of the survey names it by its identifier, or
// the pointer file of a service holds its upstream alias. The labels of
// the container do not decide.
func (f Forwarding) CurrentOf(namespace state.Namespace, survey Survey, c engine.ContainerSummary) string {
	for _, service := range survey.Services {
		var named *state.Container
		switch {
		case service.Record != nil:
			named = service.Record.Container
		case service.Definition != nil:
			named = service.Definition.Container
		}
		if named != nil && named.ID == c.ID {
			return service.Name
		}
	}
	for name, entry := range f.Services {
		if entry.Upstream && entry.Alias != "" && aliasOf(Target{Namespace: namespace, Name: name}, c.Name) == entry.Alias {
			return name
		}
	}
	return ""
}

// Undecided states why it is not known of every service which container is
// its current one, or is empty: a record or a pointer file cannot be read,
// or the outcome of the last change of the ingress is unknown.
func (f Forwarding) Undecided(survey Survey) string {
	for _, service := range survey.Services {
		if service.Unreadable != nil {
			return "the record " + service.File + " cannot be read"
		}
	}
	if f.Unknown != "" {
		return f.Unknown
	}
	for _, name := range slices.Sorted(maps.Keys(f.Services)) {
		if problem := f.Services[name].Problem; problem != "" {
			return problem
		}
	}
	return ""
}

// Clearing names the leftovers of one service that a command clears. They
// come from an observation that was made under the lock.
type Clearing struct {
	Target
	Leftovers []engine.ContainerSummary
	// Forwards states that the running ingress forwards to the current
	// container of the service, and Drain is the time that the requests
	// to a former container have to end.
	Forwards bool
	Drain    time.Duration
}

// Cleared is what ClearLeftovers did.
type Cleared struct {
	// Removed holds the identifiers of the containers that were removed,
	// and Failed the error of each one whose removal was not confirmed.
	Removed []string
	Failed  map[string]*exit.StructuredError
	// Changed states that the server was changed or may have been.
	Changed bool
}

// ClearLeftovers removes leftovers of a service, each on its own (design,
// rule R2): a container whose removal fails does not keep the others.
// Where the ingress forwards to the service, the switch module first loads
// the pointer file under the server-wide lock, and a container is cleared
// only when the module confirms that it forwards to the current one; what
// is pending for a former container is drained. Nothing else of the
// ingress is changed, and nothing of it is settled.
//
// When the work of the invocation ends with ctx, no further container is
// begun. The error is an *UnknownError when no further change is made on
// the server.
func (s *Server) ClearLeftovers(ctx context.Context, clearing Clearing) (Cleared, error) {
	done := Cleared{Failed: map[string]*exit.StructuredError{}}
	r, err := s.begin(clearing.Target, "")
	if err != nil {
		return done, err
	}
	work := context.WithoutCancel(ctx)
	fail := func(c engine.ContainerSummary, f *failure) {
		done.Failed[c.ID] = r.failed(f, exit.Failed, fmt.Sprintf("the container %q may still exist; nothing that serves was changed", c.Name), removeFirst())
	}
	var loaded ingress.Loaded
	container := ""
	if clearing.Forwards && len(clearing.Leftovers) > 0 {
		loaded, container, err = r.confirmed(work, clearing.Leftovers)
		var failed *failure
		switch {
		case errors.As(err, &failed):
			for _, c := range clearing.Leftovers {
				fail(c, failed)
			}
			done.Changed = r.out.Changed
			return done, nil
		case err != nil:
			done.Changed = r.out.Changed
			return done, err
		}
	}
	for _, c := range clearing.Leftovers {
		if workEnded(ctx) {
			break
		}
		if container != "" {
			if err := r.drainFormer(work, loaded, container, c, clearing.Drain); err != nil {
				done.Changed = r.out.Changed
				return done, err
			}
		}
		_, err := r.clear(work, subjectOf(c))
		done.Changed = r.out.Changed
		var failed *failure
		switch {
		case err == nil:
			done.Removed = append(done.Removed, c.ID)
		case errors.As(err, &failed):
			fail(c, failed)
		default:
			return done, err
		}
	}
	return done, nil
}

// workEnded reports whether the work of the invocation ended.
func workEnded(ctx context.Context) bool { return halted(ctx) != nil }

// confirmed asks the switch module, under the server-wide lock, to load
// the pointer file of the service, and returns its answer with the
// identifier of the ingress container. The answer confirms that no given
// container is the one that the module forwards to. Every other answer is
// a *failure: what the ingress forwards to is not established, and the
// containers stay.
func (r *run) confirmed(ctx context.Context, leftovers []engine.ContainerSummary) (ingress.Loaded, string, error) {
	var loaded ingress.Loaded
	container := ""
	const note = "no container of the service was removed"
	refused := func(text string) error {
		return &failure{kind: failedRemoval, text: text, note: note}
	}
	err := r.serverWide(ctx, func() error {
		observed, err := r.server.Ingress.Observe(ctx)
		if err != nil {
			return r.ofIngress(err, note)
		}
		if observed.State != ingress.Running {
			return refused("what the ingress forwards to is not known: " + observed.Problem)
		}
		v, err := r.look(ctx, observed)
		var unreadable *exit.StructuredError
		switch {
		case errors.As(err, &unreadable):
			return refused(unreadable.Cause)
		case err != nil:
			return err
		case !v.has || !v.entry.Forwards():
			return refused("the routes of the service changed")
		}
		container = observed.Container.ID
		if loaded, err = r.server.Ingress.Load(ctx, container, appOf(r.target), r.target.Name); err != nil {
			var fault *ingress.FaultError
			if errors.As(err, &fault) {
				return refused(err.Error())
			}
			return r.ofIngress(err, note)
		}
		if loaded.Unknown || loaded.Current.Upstream != v.alias {
			return refused("the switch module does not forward to the container that the pointer file names")
		}
		if slices.ContainsFunc(leftovers, func(c engine.ContainerSummary) bool { return aliasOf(r.target, c.Name) == v.alias }) {
			return refused("a container of the list is the current one")
		}
		return nil
	})
	return loaded, container, err
}

// ClearExited removes one task container that has exited, by its
// identifier, without force and with its anonymous volumes. It reports
// whether the container is gone: one that runs stays, which is no error
// (F-656).
func (s *Server) ClearExited(ctx context.Context, c engine.ContainerSummary) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepPruneTask); err != nil {
		return false, err
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	err := s.Engine.ContainerRemove(requestCtx, c.ID, engine.RemoveOptions{Volumes: true})
	var missing *engine.NotFoundError
	var conflict *engine.ConflictError
	switch {
	case err == nil, errors.As(err, &missing):
		return true, nil
	case errors.As(err, &conflict) && conflict.Reason == engine.ConflictRunning:
		return false, nil
	case lostServer(err):
		return false, &UnknownError{Server: s.Name, Step: stepPruneTask, Changed: true, Cause: err}
	}
	return false, fmt.Errorf("the task container %q was not removed: %w", c.Name, err)
}

// Holds reports whether the server holds an image under a reference.
func (s *Server) Holds(ctx context.Context, reference string) (bool, error) {
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	_, err := s.Engine.ImageInspect(requestCtx, reference)
	var missing *engine.NoSuchImageError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &missing):
		return false, nil
	}
	return false, err
}

// Elsewhere is what the other projects and environments of a server name.
type Elsewhere struct {
	// Images holds the digest of each image that a release record or the
	// record of a stateful service names, with the project and
	// environment that names it.
	Images map[string]string
	// Unreadable holds the files that could not be read or parsed: each
	// can name any image.
	Unreadable []string
}

// Elsewhere reads the release records and the records of stateful
// services of every other project and environment of the server
// (docs/spec/03-build-and-images.md, IMG-043).
func (s *Server) Elsewhere(ctx context.Context, namespace state.Namespace) (Elsewhere, error) {
	found := Elsewhere{Images: map[string]string{}}
	// list returns the entries of a directory. One that cannot be listed
	// is noted, and a connection that is lost is the error.
	list := func(directory string) ([]string, error) {
		names, err := s.Reader.ReadDir(ctx, directory)
		switch {
		case err == nil, errors.Is(err, fs.ErrNotExist):
			return names, nil
		case fileAlone(err):
			found.Unreadable = append(found.Unreadable, directory)
			return nil, nil
		}
		return nil, err
	}
	projects, err := list(state.ProjectsDir)
	if err != nil {
		return found, err
	}
	for _, project := range projects {
		if !state.ValidName(project) {
			continue
		}
		environments, err := list(state.ProjectsDir + "/" + project)
		if err != nil {
			return found, err
		}
		for _, environment := range environments {
			other, err := state.NewNamespace(project, environment)
			if err != nil || other == namespace {
				continue
			}
			if err := s.imagesOf(ctx, other, list, &found); err != nil {
				return found, err
			}
		}
	}
	slices.Sort(found.Unreadable)
	return found, nil
}

// imagesOf adds the images that the records of a project and environment
// name.
func (s *Server) imagesOf(ctx context.Context, other state.Namespace, list func(string) ([]string, error), found *Elsewhere) error {
	owner := other.Project() + "/" + other.Environment()
	name := func(references ...string) {
		for _, reference := range references {
			if _, digest, named := strings.Cut(reference, "@"); named {
				found.Images[digest] = owner
			}
		}
	}
	files, err := list(other.ReleasesDir())
	if err != nil {
		return err
	}
	for _, f := range recordFiles(other, files) {
		record, uncounted, err := s.readCounted(ctx, f)
		switch {
		case errors.Is(err, errGone):
			continue
		case err != nil:
			return err
		case uncounted != nil:
			found.Unreadable = append(found.Unreadable, uncounted.File)
			continue
		}
		for _, service := range record.Services {
			name(service.Image)
		}
	}
	files, err = list(other.StatefulDir())
	if err != nil {
		return err
	}
	for _, file := range files {
		service, isRecord := strings.CutSuffix(file, ".json")
		if !isRecord || !state.ValidName(service) {
			continue
		}
		held := Surveyed{Name: service}
		if err := s.readSurveyed(ctx, &held, other.StatefulDir()+"/"+file, true); err != nil {
			return err
		}
		if held.Unreadable != nil {
			found.Unreadable = append(found.Unreadable, held.File)
			continue
		}
		name(held.Images()...)
	}
	return nil
}

// fileAlone reports whether the error of a read concerns the one path: it
// was refused or is too large, and the server answers.
func fileAlone(err error) bool {
	var large *script.TooLargeError
	var refused *script.RefusedError
	return errors.As(err, &large) || errors.As(err, &refused)
}

// Images returns the images that the record of a stateful service names:
// those of its current, its previous and its displaced definition.
func (s Surveyed) Images() []string {
	if s.Definition == nil {
		return nil
	}
	images := []string{s.Definition.Current.Image}
	for _, definition := range []*state.Definition{s.Definition.Previous, s.Definition.Earlier} {
		if definition != nil {
			images = append(images, definition.Image)
		}
	}
	return images
}

// BeyondRetention returns the release records that retention does not
// keep, the oldest first (docs/spec/04-deployment-and-releases.md,
// REL-008). named holds the releases that a container that stays or the
// record of a service names.
func BeyondRetention(records []state.Release, named map[string]bool, limits Retention) []state.Release {
	return expired(records, named, max(limits.Releases, 1))
}

// SurplusTails returns the kept log tails beyond the limit of a project
// and environment, the oldest first (design, section 3.3).
func SurplusTails(tails []KeptTail) []KeptTail {
	byName := map[string]KeptTail{}
	names := make([]string, 0, len(tails))
	for _, tail := range tails {
		name := tail.File[strings.LastIndexByte(tail.File, '/')+1:]
		byName[name] = tail
		names = append(names, name)
	}
	var surplus []KeptTail
	for _, name := range surplusTails(names, keptTails) {
		surplus = append(surplus, byName[name])
	}
	return surplus
}

// Supported returns a *state.UnsupportedFormatError when the history
// holds a record of a later format that is not older than the record of
// the current release. Such a record refuses every command that changes
// the server (docs/spec/17-distribution-and-compatibility.md, DST-027).
func (h History) Supported() error {
	var current uint64
	for _, record := range h.Records {
		if record.Status == state.StatusSucceeded {
			current = max(current, record.Seq)
		}
	}
	for _, file := range h.Uncounted {
		if file.Reason == UncountedFormat && file.Seq >= current {
			return &state.UnsupportedFormatError{File: file.File, Kind: state.KindRelease, Found: file.Format}
		}
	}
	return nil
}
