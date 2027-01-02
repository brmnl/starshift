// Package handoff converts between the planner and the packages that a
// command acts with. The planner performs no input or output, so it
// imports neither the run of a release on a server nor the output of a
// command: it takes and returns plain values of its own. A command hands
// what it observed to the planner, and what the planner returned to the
// run of each server and to the output, through the functions of this
// package. Each of them is a conversion and decides nothing.
//
// A deployment calls them in this order, for every targeted server:
//
//   - Observation, with what deploy.Server.Records returned under the
//     lock, for the request of planner.Prepare.
//   - Services, with a run of the draft, for the wanted state of each
//     selected service that deploy.Server.Compare takes, and Compared
//     with what it returned, for planner.Draft.Plan.
//   - Stateful, with the same run, for the wanted state of each stateful
//     service that deploy.Server.CompareStateful takes, and
//     ComparedStateful with what it returned, for planner.Draft.Plan.
//   - Notice and Confirmation, with the plan, for the text that the
//     command shows and the question that it asks.
//   - Plan, with the run of a server on which the plan holds a change, for
//     deploy.Server.Open.
package handoff

import (
	"errors"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/state"
)

// Observation returns what the planner takes of the release records of
// one server.
func Observation(records deploy.Records) planner.Observation {
	return planner.Observation{Records: planner.Records(records)}
}

// Compared returns what the planner takes of the comparison of one
// service on one server.
func Compared(comparison deploy.Comparison) planner.Compared {
	return planner.Compared{Action: string(comparison.Action), Leftovers: comparison.Leftovers, Stopped: comparison.Stopped}
}

// NotBuiltError reports a run that the planner returned and that the run
// of a server cannot carry out yet. Nothing was changed.
type NotBuiltError struct {
	// Server is the name of the server.
	Server string
	// Parts names what the run of a server has no place for.
	Parts []string
}

// Error names the server and what is not built.
func (e *NotBuiltError) Error() string {
	return "handoff: the run of " + e.Server + " cannot be carried out yet: " + strings.Join(e.Parts, "; ")
}

// service returns the wanted state of a member on its server. secrets
// returns the values of the secrets that the definitions of the member
// name. Without it the definitions name their secrets as unresolved,
// which serves a comparison and creates no container.
func service(namespace state.Namespace, member planner.Member, secrets definition.Secrets) deploy.Service {
	definition := deploy.DefinitionWith(member.Container, secrets)
	wanted := deploy.Service{
		Target:     deploy.Target{Namespace: namespace, Name: member.Name},
		Mode:       deploy.Mode(member.Container.Mode),
		Definition: definition,
		Recreate:   member.Recreate,
		// The ingress may hold an entry for a service whose records hold
		// routes (REL-021).
		RoutedBefore: member.RoutedBefore,
	}
	if member.Former != nil {
		former := deploy.DefinitionWith(*member.Former, secrets)
		wanted.Former = &former
	}
	wanted.Withheld = slices.Clone(member.Withheld)
	return wanted
}

// Services returns the wanted state of each selected member of a run, in
// the order in which the run handles them: what the comparison of a
// service takes. A definition whose environment refers to a secret names
// the secret as unresolved: a comparison needs no value.
func Services(run planner.Run) ([]deploy.Service, error) {
	plan, err := convert(run, nil)
	if err != nil {
		return nil, err
	}
	var services []deploy.Service
	for _, name := range run.Order {
		for _, member := range plan.Members {
			if member.Service.Name == name && !member.NotSelected {
				services = append(services, member.Service)
			}
		}
	}
	return services, nil
}

// Plan returns the plan of the run of a release on one server. It
// returns a *NotBuiltError for a run that holds a service which is not
// planned yet or a removal: the run of a server has no place for either.
//
// secrets returns the values of the secrets that the definitions of the
// run name, as the command resolved them for this server
// (docs/spec/12-secrets.md, SCT-013): those of the services for which the
// run creates a container. A definition that names a secret without a
// value names it as unresolved, and no container is created from it.
func Plan(run planner.Run, secrets definition.Secrets) (deploy.Plan, error) {
	var parts []string
	for _, skipped := range run.Unplanned {
		parts = append(parts, "the service "+skipped.Service+" uses the key "+skipped.Key+" ("+skipped.Feature+")")
	}
	for _, removal := range run.Removals {
		parts = append(parts, "the removal of the service "+removal.Service)
	}
	if len(parts) > 0 {
		return deploy.Plan{}, &NotBuiltError{Server: run.Server, Parts: parts}
	}
	return convert(run, secrets)
}

// convert returns the plan of a run without the check of what is not
// built.
func convert(run planner.Run, secrets definition.Secrets) (deploy.Plan, error) {
	namespace, err := state.NewNamespace(run.Project, run.Environment)
	if err != nil {
		return deploy.Plan{}, err
	}
	if !state.ValidRelease(run.Release) {
		return deploy.Plan{}, errors.New("handoff: the release identifier of the run has not its form")
	}
	plan := deploy.Plan{
		Namespace: namespace,
		Release: deploy.Release{
			ID:           run.Release,
			ManifestHash: run.ManifestHash,
			Version:      run.Version,
			Rollback:     run.Rollback,
			Operator:     run.Operator,
			ToolVersion:  run.ToolVersion,
		},
		Limited: run.Limited,
	}
	for _, member := range run.Members {
		plan.Members = append(plan.Members, deploy.Member{
			Service:     service(namespace, member, secrets),
			Needs:       member.Needs,
			NotSelected: member.NotSelected,
			Platform:    member.Platform,
			Rendered:    member.Rendered,
			Files:       member.Files,
			Assets:      member.Assets,
			Routes:      member.Routes,
		})
	}
	for _, stateful := range run.Stateful {
		entry := deploy.Stateful{Name: stateful.Name, Action: stateful.Action, Left: stateful.Left, Needs: stateful.Needs}
		if stateful.Container != nil {
			// The run handles the service in its prepare phase.
			entry.Service = &deploy.StatefulService{
				Target:    deploy.Target{Namespace: namespace, Name: stateful.Name},
				Container: *stateful.Container,
				Platform:  stateful.Platform,
				Operator:  run.Operator,
				Secrets:   secrets,
			}
		}
		if stateful.RecordOnly {
			entry.Service = &deploy.StatefulService{
				Target:     deploy.Target{Namespace: namespace, Name: stateful.Name},
				RecordOnly: true,
				Platform:   stateful.Platform,
				Operator:   run.Operator,
				Secrets:    secrets,
			}
		}
		plan.Stateful = append(plan.Stateful, entry)
	}
	return plan, nil
}

// Stateful returns the wanted state of each stateful service that a run
// handles, in the order of the run: what the comparison of a stateful
// service takes. A stateful service that the run does not handle is left
// out: the run lists it and leaves it as it is.
func Stateful(run planner.Run) ([]deploy.StatefulService, error) {
	plan, err := convert(run, nil)
	if err != nil {
		return nil, err
	}
	var services []deploy.StatefulService
	for _, stateful := range plan.Stateful {
		if stateful.Service != nil {
			services = append(services, *stateful.Service)
		}
	}
	return services, nil
}

// ComparedStateful returns what the planner takes of the comparison of
// one stateful service on its server.
func ComparedStateful(comparison deploy.StatefulComparison) planner.Compared {
	found := &planner.Found{
		State:   string(comparison.State),
		Left:    comparison.Left,
		Differs: comparison.Differs,
		Image:   comparison.Image,
	}
	for _, volume := range comparison.Volumes {
		found.Volumes = append(found.Volumes, planner.Volume(volume))
	}
	return planner.Compared{Action: string(comparison.Action), Leftovers: comparison.Leftovers, Stateful: found}
}

// Confirmation returns the confirmation of a plan (CLI-014). preset
// states that the option --yes was given.
func Confirmation(impact planner.Impact, preset bool) output.Confirmation {
	return output.Confirmation{Impact: impact.Lines, Question: impact.Question, Preset: preset}
}

// Notice returns the event that a command shows a plan with, in the
// preflight phase.
func Notice(plan *planner.Plan) output.Notice {
	return output.Notice{Place: output.Place{Phase: output.PhasePreflight}, Text: plan.Text()}
}
