package operation

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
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
