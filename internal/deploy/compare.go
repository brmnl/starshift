package deploy

import (
	"context"

	"github.com/brmnl/starshift/internal/state"
)

// Comparison is what a service on a server is, compared with its wanted
// state: what the procedure Deploy would do for it.
type Comparison struct {
	// Action is the action that Deploy would take, apart from the removal
	// of leftovers: ActionUnchanged, ActionCreate, ActionReplace,
	// ActionRecord for a service that is stopped on purpose and whose
	// record or kept container does not fit the release, and ActionStop
	// for a stop that was interrupted and is completed.
	Action Action
	// Leftovers is the number of leftovers of the service, which Deploy
	// removes first.
	Leftovers int
	// Current is the current container of the service, or nil.
	Current *state.Container
	// Stopped states that the service is stopped on purpose: its record
	// wants it stopped. A plan shows such a service as stopped also where
	// Action is ActionUnchanged, because nothing is left to do for it
	// (REL-013).
	Stopped bool
}

// Settled reports whether a deployment would change nothing for the
// service: it is as wanted and has no leftover.
func (c Comparison) Settled() bool {
	return c.Action == ActionUnchanged && c.Leftovers == 0
}

// Compare observes a service and returns what Deploy would do for it. It
// changes nothing. A command computes its plan from it, under the lock
// (docs/spec/04-deployment-and-releases.md, REL-013), and learns from it
// whether a server is unchanged (REL-019).
//
// The errors are those of the observation of Deploy: a
// *MissingRecordError for a service that has containers and no record, an
// *UnknownError when the server could not be observed, and the error of a
// record that cannot be parsed.
func (s *Server) Compare(ctx context.Context, service Service) (Comparison, error) {
	if err := service.validate(); err != nil {
		return Comparison{}, err
	}
	r, err := s.begin(service.Target, service.Definition.Release)
	if err != nil {
		return Comparison{}, err
	}
	// A request that was sent is not cut off when the work of the
	// invocation ends: its own deadline bounds it.
	var obs *observation
	work := context.WithoutCancel(ctx)
	routed := service.Definition.routed()
	if routed && s.Ingress == nil {
		return Comparison{}, &InputError{Field: "server", Problem: "the ingress is missing for a service with a route"}
	}
	// A service whose routes are withdrawn is observed as one with a
	// route while the ingress holds its entry (design, section 4.2).
	if !routed && service.RoutedBefore {
		if routed, err = r.routedBefore(work); err != nil {
			return Comparison{}, err
		}
	}
	if routed {
		obs, err = r.observeRouted(work, false)
	} else {
		obs, err = r.observe(work)
	}
	if err != nil {
		return Comparison{}, err
	}
	c := Comparison{Leftovers: len(obs.leftovers), Current: r.out.Current}
	definition := service.Definition
	switch {
	case definition.routed() && service.unchanged(obs) && !definition.settledRoutes(obs.view):
		// Only the routes differ: no container is replaced (REL-021).
		c.Action = ActionRoutes
	case obs.record != nil && obs.record.Wanted == state.WantedStopped:
		// The cases of the procedure for a service that is stopped on
		// purpose (design, section 5.6).
		c.Stopped = true
		kept := obs.current
		switch {
		case kept == nil && obs.record.Release == definition.Release && obs.record.Container == nil:
			c.Action = ActionUnchanged
		case kept == nil:
			c.Action = ActionRecord
		case runs(kept.State):
			c.Action = ActionStop
		case definition.matches(*kept):
			c.Action = ActionUnchanged
		default:
			c.Action = ActionRecord
		}
	case service.unchanged(obs):
		c.Action = ActionUnchanged
	case obs.current == nil:
		c.Action = ActionCreate
	default:
		c.Action = ActionReplace
	}
	return c, nil
}

// Unchanged reports whether a run of the plan would change nothing on a
// server (docs/spec/04-deployment-and-releases.md, REL-019): the release
// of the plan is the current release of the server, and every selected
// service is settled, and no record is pending. comparisons holds the
// comparison of every selected service of the plan, by its name. Such a
// server takes no part in the run and gets no record (REL-012).
//
// The conditions on routes and on services to remove are those of the
// caller: this package has no procedure for them yet. The condition on a
// stateful service is that of the caller as well: its comparison is
// settled (StatefulComparison.Settled).
func (p Plan) Unchanged(records Records, comparisons map[string]Comparison) bool {
	current, known := records.CurrentRelease()
	if !known || current != p.Release.ID {
		return false
	}
	// A pending record shows an interrupted run, which a run closes.
	for _, newer := range records.Newer {
		if newer.Status == state.StatusPending {
			return false
		}
	}
	for _, member := range p.Members {
		if member.NotSelected {
			continue
		}
		comparison, compared := comparisons[member.Service.Name]
		if !compared || !comparison.Settled() {
			return false
		}
	}
	return true
}
