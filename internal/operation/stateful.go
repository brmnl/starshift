package operation

import (
	"context"
	"errors"
	"slices"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// Stateful is the result of one stateful service of a targeted server
// (docs/spec/04-deployment-and-releases.md, REL-023 and REL-035).
type Stateful struct {
	// Name is the name of the service.
	Name string
	// Action is what the operation did with the service, or what the plan
	// states for it where the operation did not reach it: create,
	// create_from_record, stop, none or unknown.
	Action string
	// Outcome is the outcome of the action: done, stopped, failed,
	// not_started or unknown. It is empty for a service that the
	// operation did not handle.
	Outcome output.ServiceOutcome
	// Left states that the service is left as it is after an update that
	// was interrupted or has failed.
	Left bool
	// NotApplied names what differs between the configuration and the
	// record of the service and was not applied.
	NotApplied []string
}

// created reports whether the operation created the container of the
// service.
func (s Stateful) created() bool {
	return creates(deploy.Action(s.Action)) && s.Outcome == output.ServiceDone
}

// words returns the outcome of the service for the summary, or the empty
// text for a service that the operation was not to create.
func (s Stateful) words() string {
	switch {
	case !creates(deploy.Action(s.Action)):
		return ""
	case s.Outcome == output.ServiceDone && s.Action == string(deploy.ActionCreateFromRecord):
		return "created again from its record"
	case s.Outcome == output.ServiceDone:
		return "created"
	case s.Outcome == output.ServiceFailed:
		return "creation failed"
	case s.Outcome == output.ServiceUnknown:
		return "the outcome of its creation is not known"
	}
	return ""
}

// declaredStateful gives the stateful services of the plan of a server
// what their images declare on that server, as the preflight phase read
// it: the readiness check of a service without a command check follows
// from it (docs/spec/08-services.md, SVC-015).
func (d *deployment) declaredStateful(s *site, plan deploy.Plan) {
	for _, stateful := range plan.Stateful {
		if stateful.Service == nil {
			continue
		}
		stateful.Service.Declared = func(reference string) definition.Image {
			d.mu.Lock()
			defer d.mu.Unlock()
			image := s.images[reference]
			return definition.Image{Reference: reference, HealthCheck: image.HealthCheck, StartPeriod: image.StartPeriod}
		}
	}
}

// provideStateful handles the stateful services of every given server, in
// the prepare phase: those that a server lacks are created, and every
// other one is left as it is (REL-023, DAT-007, DAT-008). The servers are
// processed at the same time. It returns whether every server can go on:
// after a failure on one, no application service on any server is
// touched.
func (d *deployment) provideStateful(ctx context.Context, sites []*site) bool {
	reports := make([]deploy.Report, len(sites))
	errs := each(sites, func(s *site) error {
		report, err := s.rollout.Prepare(ctx)
		reports[slices.Index(sites, s)] = report
		return err
	})
	provided := true
	for index, s := range sites {
		if errs[index] != nil {
			provided = false
			d.close(ctx, s, reports[index], errs[index])
		} else {
			d.keepStateful(s, reports[index].Stateful)
		}
		for _, stateful := range s.result.Stateful {
			if words := stateful.words(); words != "" {
				d.emit(output.StatefulFinished{
					Place:   output.Place{Phase: output.PhasePrepare, Server: s.server.Name, Service: stateful.Name},
					Outcome: words,
				})
			}
		}
	}
	if !provided {
		// A server may have ended because the work of the invocation did.
		d.stopped(ctx)
	}
	return provided
}

// keepStateful takes what the run of a server did with its stateful
// services into the result of the server.
func (d *deployment) keepStateful(s *site, reports []deploy.StatefulReport) {
	for _, report := range reports {
		for index := range s.result.Stateful {
			result := &s.result.Stateful[index]
			if result.Name != report.Name {
				continue
			}
			result.Action, result.Left = report.Action, result.Left || report.Left
			var lost *deploy.UnknownError
			switch {
			case errors.As(report.Err, &lost):
				result.Outcome = output.ServiceUnknown
			case report.Result == state.ResultDone && !creates(deploy.Action(report.Action)):
				// Nothing was done with a service that is left as it is.
				result.Outcome = ""
			case report.Result != "":
				result.Outcome = serviceOutcome(report.Result)
			}
		}
	}
}

// createdAny reports whether the operation created a stateful service on
// a server.
func (d *deployment) createdAny() bool {
	return slices.ContainsFunc(d.sites, func(s *site) bool {
		return slices.ContainsFunc(s.result.Stateful, Stateful.created)
	})
}
