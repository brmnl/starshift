package operation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/handoff"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// storage checks, in the preflight phase, the storage of every
// application service whose container the run of a server creates
// (docs/spec/09-stateful-services-and-storage.md, DAT-027 and DAT-028),
// and notes the services with a managed volume that the server lacks. A
// stateful service is checked by its comparison. The servers are asked at
// the same time, and every service that fails a check is reported.
func (d *deployment) storage(ctx context.Context) bool {
	if d.stopped(ctx) {
		return false
	}
	errs := each(d.sites, func(s *site) error {
		s.volumesMissing = nil
		run, runs := d.plan.Run(s.server.Name)
		if !runs {
			return nil
		}
		created := d.created(s)
		services, err := handoff.Services(run)
		if err != nil {
			return err
		}
		stateful := d.createdStateful(s)
		for _, name := range slices.Sorted(maps.Keys(stateful)) {
			d.unseen(output.Place{Phase: output.PhasePreflight, Server: s.server.Name, Service: name}, stateful[name].Unseen, stateful[name].Uncompared)
		}
		var failed []error
		for _, service := range services {
			if !slices.ContainsFunc(created, func(m planner.Member) bool { return m.Name == service.Name }) {
				continue
			}
			found, err := s.reached.CheckStorage(ctx, service)
			var lost *deploy.UnknownError
			switch {
			case errors.As(err, &lost):
				return err
			case err != nil:
				failed = append(failed, err)
			default:
				d.unseen(output.Place{Phase: output.PhasePreflight, Server: s.server.Name, Service: service.Name}, found.Unseen, found.Uncompared)
				if len(found.Missing) > 0 {
					s.volumesMissing = append(s.volumesMissing, service)
				}
			}
		}
		return errors.Join(failed...)
	})
	return d.answered(ctx, errs, output.PhasePreflight)
}

// warningSourceNotChecked is the code of the warning that the source of a
// bind mount could not be checked completely.
const warningSourceNotChecked output.WarningCode = "mount.source_not_checked"

// unseen warns of each source of a bind mount of which the account on the
// server cannot see whether it exists or where it leads, and, once for the
// service or the task, of the sources of other containers that the check
// of exclusive use compared as they are written (DAT-028).
func (d *deployment) unseen(place output.Place, sources []deploy.Unseen, others []deploy.Uncompared) {
	warn := func(message string) {
		d.emit(output.Warned{Place: place, Code: warningSourceNotChecked, Message: message})
	}
	for _, source := range sources {
		if !source.Compared {
			warn(fmt.Sprintf("it was not checked whether the path %q exists: the account on %s cannot see it", source.Source, place.Server))
			continue
		}
		warn(fmt.Sprintf("the account on %s cannot see whether the path %q exists or where it leads; the check that no other container writes to it compared the path as it is written",
			place.Server, source.Source))
	}
	if len(others) == 0 {
		return
	}
	named := make([]string, 0, len(others))
	for _, other := range others {
		named = append(named, fmt.Sprintf("%q of the container %q", other.Source, other.Container))
	}
	warn(fmt.Sprintf("the check that no other container writes to the bind mounts of %s compared paths as they are written, because where they lead could not be resolved on %s: %s",
		place.Service, place.Server, strings.Join(named, ", ")))
}

// provideVolumes creates the managed volumes of the application services
// on every given server on which the preflight phase found one missing,
// in the prepare phase and after the pending release record was written
// there (DAT-022). It returns whether every volume exists.
func (d *deployment) provideVolumes(ctx context.Context, sites []*site) bool {
	var missing []*site
	for _, s := range sites {
		if len(s.volumesMissing) > 0 {
			missing = append(missing, s)
		}
	}
	place := func(s *site) output.Place { return output.Place{Phase: output.PhasePrepare, Server: s.server.Name} }
	for _, s := range missing {
		d.emit(output.StepStarted{Place: place(s), Step: output.StepCreateVolume})
	}
	errs := each(missing, func(s *site) error {
		for _, service := range s.volumesMissing {
			if err := s.reached.ProvideVolumes(ctx, service); err != nil {
				return err
			}
		}
		return nil
	})
	provided := true
	for index, s := range missing {
		d.emit(output.StepFinished{Place: place(s), Step: output.StepCreateVolume, State: stateOf(errs[index])})
		if errs[index] != nil {
			provided = false
			d.notProvided(s, errs[index], "whether a volume of the project was created on the server is not known; no service was touched")
		}
	}
	return provided
}

// volumePathsCovered checks, on every targeted server and before anything
// is created, that the image of every stateful service whose container the
// run creates declares no volume path that its definition leaves uncovered
// (docs/spec/09-stateful-services-and-storage.md, DAT-030): the engine
// would attach an anonymous volume there, which is removed with the
// container. The definition is the one that the container is created from,
// also where that is the record. Every service that fails is reported.
func (d *deployment) volumePathsCovered() bool {
	covered := true
	for _, s := range d.sites {
		created := d.createdStateful(s)
		for _, name := range slices.Sorted(maps.Keys(created)) {
			comparison := created[name]
			paths, err := d.uncoveredPaths(s, comparison)
			if err != nil {
				covered = false
				d.fail(d.internal(err))
				continue
			}
			if len(paths) > 0 {
				covered = false
				d.fail(d.uncovered(s.server.Name, name, comparison, paths))
			}
		}
	}
	return covered
}

// uncoveredPaths returns the volume paths of the image of a comparison that
// its definition leaves uncovered. An image that was not read on the server
// is an error, because nothing is known of its paths, and the service must
// not pass for that. It cannot happen today: images holds and reads the
// image of every service that createdStateful returns, and the preflight
// phase ends there when one of them cannot be read.
func (d *deployment) uncoveredPaths(s *site, comparison deploy.StatefulComparison) ([]string, error) {
	d.mu.Lock()
	image, read := s.images[comparison.Image]
	d.mu.Unlock()
	if !read {
		return nil, &inputError{field: "images", problem: "the image " + comparison.Image + " was not read on " + s.server.Name + ", so its volume paths are not known"}
	}
	return planner.UncoveredPaths(comparison.Targets, image.Volumes), nil
}

// uncovered returns the refusal of a stateful service whose image declares
// the given volume paths without a mount.
func (d *deployment) uncovered(server, service string, comparison deploy.StatefulComparison, paths []string) *exit.StructuredError {
	quoted := make([]string, 0, len(paths))
	for _, uncovered := range paths {
		quoted = append(quoted, strconv.Quote(uncovered))
	}
	next := []exit.Action{{Action: fmt.Sprintf("add an entry to volumes of %s for each path, with exactly this path as its target, for example \"- <volume>:%s\", then run the command again", service, paths[0])}}
	source := "the configuration of the service"
	if comparison.Action == deploy.ActionCreateFromRecord {
		// The configuration takes effect only for a service without a
		// record.
		source = "the record of the service, from which its container is created again,"
		next = []exit.Action{
			{Action: "remove the record of the service, which has no container; its volumes stay", Command: "starshift remove --servers " + server + " --services " + service},
			{Action: fmt.Sprintf("add an entry to volumes of %s for each path, with exactly this path as its target, for example \"- <volume>:%s\", then deploy", service, paths[0]), Command: "starshift deploy"},
		}
	}
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.VolumePathNotCovered,
		Message: "the image of the stateful service " + service + " declares volume paths on " + server + " that no entry under volumes covers: " + strings.Join(quoted, ", "),
		Scope:   exit.Scope{Server: server, Service: service, Operation: d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause: "the image " + comparison.Image + " declares " + strings.Join(quoted, ", ") + ", and " + source +
			" mounts no volume and no path of the server exactly there; an entry for a directory above or below does not cover a path. Data written there would be deleted with the container",
		Observed: "no container, no volume and no network was created",
		Next:     next,
	}
}

// volumePaths adds to the plan the warnings about the volume paths that
// the images of the application services declare and that no volume covers
// (DAT-029), and reports them. What an image declares is read from the
// server, so the preflight phase knows it once every server holds its
// images.
func (d *deployment) volumePaths() {
	var warnings []planner.Warning
	for _, s := range d.sites {
		for _, member := range d.created(s) {
			warnings = append(warnings, planner.VolumePaths(s.server.Name, member, s.images[member.Container.Image].Volumes)...)
		}
	}
	d.plan.Warnings = append(d.plan.Warnings, warnings...)
	d.warn(warnings)
}
