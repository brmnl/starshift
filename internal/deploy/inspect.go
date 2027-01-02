package deploy

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/state"
)

// Inspection is what a command for one service reads of an application
// service on a server before it changes anything
// (docs/spec/08-services.md, SVC-050).
type Inspection struct {
	// Release is the release recorded for the service.
	Release string
	// Stopped states that the service is recorded as stopped on purpose.
	Stopped bool
	// Runs states that the current container of the service runs. It may
	// be one that the engine starts again at this moment.
	Runs bool
	// Routed states that the live generation of the ingress holds an
	// entry for the service.
	Routed bool
}

// Inspect observes an application service for a command that acts on it
// alone. It changes nothing and needs no lock.
//
// The error is an *exit.StructuredError of the class 4 for a service
// that is not deployed on the server, and for a service with a route
// whose ingress does not run. It is a *MissingRecordError for a service
// that has containers and no record, an *UnknownError when the server
// could not be observed, and the error of a record that cannot be read.
func (s *Server) Inspect(ctx context.Context, target Target) (Inspection, error) {
	r, err := s.begin(target, "")
	if err != nil {
		return Inspection{}, err
	}
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	routed, err := r.routedBefore(ctx)
	if err != nil {
		return Inspection{}, err
	}
	var obs *observation
	if routed {
		obs, err = r.observeRouted(ctx, false)
	} else {
		obs, err = r.observe(ctx)
	}
	if err != nil {
		return Inspection{}, err
	}
	if obs.record == nil || obs.record.Wanted == state.WantedRemoved {
		return Inspection{}, r.notDeployed()
	}
	r.release = obs.record.Release
	if routed && obs.view.ingress.State != ingress.Running {
		var failed *failure
		err := r.ofIngress(s.Ingress.NotRunning(obs.view.ingress.Problem), "nothing was changed for the service")
		if errors.As(err, &failed) {
			return Inspection{}, r.failed(failed, exit.Refused, "nothing was changed for the service", r.again())
		}
		return Inspection{}, err
	}
	return Inspection{
		Release: obs.record.Release,
		Stopped: obs.record.Wanted == state.WantedStopped,
		Runs:    obs.current != nil && runs(obs.current.State),
		Routed:  routed,
	}, nil
}
