package operation

import (
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/volumes"
)

// refuse reports every refusal. Nothing was deleted (DAT-041).
func (r *volumeRemover) refuse(refusals []volumes.Refusal) {
	var missing []volumes.Refusal
	for _, refusal := range refusals {
		if refusal.Reason == volumes.Missing {
			missing = append(missing, refusal)
			continue
		}
		r.d.fail(r.refused(refusal))
	}
	if len(missing) > 0 {
		r.d.fail(r.notFound(missing))
	}
}

// refused returns the error of one refusal.
func (r *volumeRemover) refused(refusal volumes.Refusal) *exit.StructuredError {
	where := refusal.Docker + " on " + refusal.Server
	own := exit.Action{Action: "delete it on the server with your own tools, if it is no longer needed, and leave its name out of the command"}
	failure := &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.VolumeInUse,
		Scope:    exit.Scope{Server: refusal.Server, Operation: r.d.request.Operation, Phase: string(output.PhasePreflight)},
		Observed: "nothing was deleted",
	}
	switch refusal.Reason {
	case volumes.External:
		failure.Code = exit.VolumeExternal
		failure.Message = "external volumes are never deleted by starshift"
		failure.Cause = "the configuration declares " + refusal.Declared + " with external: true"
		if refusal.Declared != refusal.Name {
			failure.Cause += ", which is the name in Docker of the volume " + refusal.Name
		}
		failure.Observed = "no server was contacted, and nothing was deleted"
		failure.Next = []exit.Action{own}
	case volumes.BindMount:
		failure.Code = exit.VolumeBindMount
		failure.Message = "bind mount sources are never deleted by starshift"
		failure.Cause = refusal.Name + " is a path, and the command takes the names of volumes"
		failure.Observed = "no server was contacted, and nothing was deleted"
		failure.Next = []exit.Action{own}
	case volumes.Foreign:
		failure.Code = exit.VolumeForeign
		failure.Message = "the volume " + where + " was not created by starshift for this project and environment"
		failure.Cause = "it does not carry the labels of the project " + r.d.namespace.Project() + " and the environment " + r.d.namespace.Environment() + ", and its name alone is not sufficient"
		failure.Next = []exit.Action{own}
	case volumes.Changed:
		failure.Code = exit.VolumeChanged
		failure.Message = "the volume " + where + " is not the one of the confirmed plan"
		failure.Cause = "its labels differ from those in the plan: the volume was deleted and created again after the plan was shown"
		failure.Next = []exit.Action{
			{Action: "find out what created the volume"},
			{Action: "run the command again and read the new plan", Command: r.command(r.request.Names)},
		}
	default:
		var described []string
		for _, container := range refusal.Containers {
			described = append(described, container.Describe())
		}
		failure.Message = "the volume " + where + " is in use by " + strings.Join(described, ", ")
		failure.Cause = "a container, running or stopped, references the volume"
		failure.Next = append(r.removals(refusal), exit.Action{Action: "then run the command again", Command: r.command(r.request.Names)})
	}
	return failure
}

// removals returns what removes the containers that reference a volume,
// each action once.
func (r *volumeRemover) removals(refusal volumes.Refusal) []exit.Action {
	var actions []exit.Action
	selection := append([]string{"--servers", refusal.Server}, r.environment()...)
	for _, container := range refusal.Containers {
		var action exit.Action
		switch {
		case container.Own && container.Task && container.State == engine.StateExited:
			action = exit.Action{
				Action:  "remove the task containers that have exited, with everything else that is no longer needed",
				Command: strings.Join(append([]string{"starshift prune"}, selection...), " "),
			}
		case container.Own && container.Task:
			action = exit.Action{Action: "wait until the task in " + container.Name + " has ended, or end it"}
		case container.Own && container.Removable:
			action = exit.Action{
				Action:  "remove the service " + container.Service + " from " + refusal.Server + ", which also ends it there",
				Command: strings.Join(append([]string{"starshift remove --services", container.Service}, selection...), " "),
			}
		case container.Project != "" && !container.Own:
			action = exit.Action{Action: "remove the container " + container.Name + " with the configuration of the project " + container.Project + ", environment " + container.Environment}
		default:
			action = exit.Action{Action: "remove the container " + container.Name + " on " + refusal.Server + " with your own tools, if it is no longer needed"}
		}
		if !slices.Contains(actions, action) {
			actions = append(actions, action)
		}
	}
	return actions
}

// notFound returns the error of the names that match no volume, with the
// volumes that exist (DAT-040).
func (r *volumeRemover) notFound(missing []volumes.Refusal) *exit.StructuredError {
	var names, existing []string
	for _, refusal := range missing {
		names = append(names, refusal.Name)
	}
	for _, server := range missing[0].Existing {
		held := "none"
		if len(server.Names) > 0 {
			held = strings.Join(server.Names, ", ")
		}
		existing = append(existing, server.Server+": "+held)
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.VolumeNotFound,
		Message:  "no such volume: " + strings.Join(names, ", ") + "; volumes of the project and environment that exist: " + strings.Join(existing, "; "),
		Scope:    exit.Scope{Operation: r.d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "no server that was read holds a volume of this name that starshift created for the project " + r.d.namespace.Project() + " and the environment " + r.d.namespace.Environment(),
		Observed: "nothing was deleted",
		Next:     []exit.Action{{Action: "run the command with the names of volumes that exist; leave out a name whose volume was deleted before"}},
	}
}
