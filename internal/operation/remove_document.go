package operation

import (
	"slices"

	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/removal"
)

// SchemaRemove identifies the JSON document of the command "remove"
// (docs/spec/14-operations.md, OPR-032).
const SchemaRemove output.Schema = "remove/v1"

// RemovalScope is the scope of a removal in its document. The scopes
// form a closed enumeration.
type RemovalScope string

// The scopes of a removal.
const (
	ScopeService RemovalScope = "service"
	ScopeProject RemovalScope = "project"
)

// RemovalScopes returns every scope of a removal.
func RemovalScopes() []RemovalScope {
	return []RemovalScope{ScopeService, ScopeProject}
}

// RemoveDocument is the JSON document of the command "remove": the
// common members of every document, the lifecycle phases, one entry for
// each targeted server with its outcome and with what was deleted and
// what remains of the plan, and the impact plan. It follows the
// conventions of output.Document.
type RemoveDocument struct {
	output.Document
	// DryRun states that the command printed its plan and changed
	// nothing.
	DryRun bool `json:"dry_run"`
	// Phases holds the lifecycle phases in the order they ran.
	Phases []PhaseEntry `json:"phases"`
	// Hooks holds the result of every hook entry that the command
	// reached (docs/spec/13-hooks.md, HKS-016).
	Hooks []HookEntry `json:"hooks"`
	// Servers holds one entry per targeted server, in inventory order.
	Servers []RemoveServerEntry `json:"servers"`
	// Plan is the impact plan: the one that was computed under the locks
	// where the command took them, and otherwise the one that was
	// computed before. It is null when the command ended before it had
	// one.
	Plan *RemovePlanEntry `json:"plan"`
}

// RemoveServerEntry is a targeted server in the document of a removal.
type RemoveServerEntry struct {
	Name       string               `json:"name"`
	Outcome    output.ServerOutcome `json:"outcome"`
	Detail     *string              `json:"detail"`
	DurationMS int64                `json:"duration_ms"`
	// Removed holds the objects that the command deleted on the server,
	// and Remaining the objects of the plan that it did not delete.
	Removed   []RemoveObjectEntry `json:"removed"`
	Remaining []RemoveObjectEntry `json:"remaining"`
}

// RemoveObjectEntry is one object of a server in the document of a
// removal. A member whose value does not apply is null.
type RemoveObjectEntry struct {
	Kind removal.Kind `json:"kind"`
	// Name names the object: the name of a container, a network or a
	// volume, the reference of an image, the path of a file of the state
	// directory, the source of a bind mount, or the name of a service.
	Name string `json:"name"`
	// ID is the identifier of a container or of a network.
	ID      *string `json:"id"`
	Service *string `json:"service"`
	// Detail states what the object is.
	Detail *string `json:"detail"`
}

// RemoveKeptEntry is one object that a removal keeps.
type RemoveKeptEntry struct {
	Kind    removal.Kind `json:"kind"`
	Name    string       `json:"name"`
	ID      *string      `json:"id"`
	Service *string      `json:"service"`
	Detail  *string      `json:"detail"`
	// Reason states why the object is kept, and RemovedBy the command
	// that removes it, or null where no command does.
	Reason    string  `json:"reason"`
	RemovedBy *string `json:"removed_by"`
}

// RemoveSelectedEntry is a service that the command line names.
type RemoveSelectedEntry struct {
	Name string `json:"name"`
	// Note states what the configuration says of a service that it does
	// not declare as enabled, or is null.
	Note *string `json:"note"`
}

// RemovePlanServerEntry is the impact plan of one targeted server.
type RemovePlanServerEntry struct {
	Name string `json:"name"`
	// Removed holds every object that will be deleted, Kept every object
	// of the project and environment that will remain, and Effect the
	// services that will stop.
	Removed []RemoveObjectEntry `json:"removed"`
	Kept    []RemoveKeptEntry   `json:"kept"`
	Effect  []string            `json:"effect"`
	// Present states that the project and environment are still present
	// on the server afterwards, because a stateful service remains.
	Present bool `json:"present"`
}

// RemovePlanEntry is the impact plan of a removal in its document.
type RemovePlanEntry struct {
	Scope RemovalScope `json:"scope"`
	// Services holds the services that the command line names: in the
	// project scope the stateful services that it removes as well.
	Services []RemoveSelectedEntry   `json:"services"`
	Servers  []RemovePlanServerEntry `json:"servers"`
}

// objectEntries returns objects as a document writes them.
func objectEntries(objects []removal.Object) []RemoveObjectEntry {
	entries := make([]RemoveObjectEntry, 0, len(objects))
	for _, object := range objects {
		entries = append(entries, RemoveObjectEntry{
			Kind: object.Kind, Name: object.Name, ID: output.Optional(object.ID), Service: output.Optional(object.Service), Detail: output.Optional(object.Detail),
		})
	}
	return entries
}

// NewRemoveDocument returns the JSON document of a removal. summary is
// what the presentation of the command returned when it ended with the
// final values of the result, and toolVersion the version of starshift.
func NewRemoveDocument(toolVersion string, summary output.Summary, result RemoveResult) RemoveDocument {
	doc := RemoveDocument{
		Document: output.NewDocument(output.Common{
			Schema:      SchemaRemove,
			ToolVersion: toolVersion,
			Command:     summary.Command,
			Project:     summary.Project,
			Environment: summary.Environment,
			Operation:   result.Operation,
			Started:     summary.Started,
			Finished:    summary.Finished,
			Class:       result.Class,
			Outcome:     result.Outcome,
			Warnings:    summary.Warnings,
			Errors:      summary.Errors,
			LogFile:     summary.LogFile,
		}),
		DryRun:  result.DryRun,
		Phases:  []PhaseEntry{},
		Hooks:   hookEntries(result.Hooks),
		Servers: []RemoveServerEntry{},
	}
	for _, phase := range summary.Phases {
		doc.Phases = append(doc.Phases, PhaseEntry{Name: phase.Name, Outcome: phase.State.String(), DurationMS: phase.Duration.Milliseconds()})
	}
	spent := map[string]output.ServerResult{}
	for _, server := range summary.Servers {
		spent[server.Name] = server
	}
	for _, server := range result.Servers {
		doc.Servers = append(doc.Servers, RemoveServerEntry{
			Name:       server.Name,
			Outcome:    server.Outcome,
			Detail:     output.Optional(server.Detail),
			DurationMS: spent[server.Name].Duration.Milliseconds(),
			Removed:    objectEntries(result.Done[server.Name]),
			Remaining:  objectEntries(result.Remaining[server.Name]),
		})
	}
	if result.Removal == nil {
		return doc
	}
	plan := &RemovePlanEntry{Scope: ScopeProject, Services: []RemoveSelectedEntry{}, Servers: []RemovePlanServerEntry{}}
	if result.Removal.ServiceScope {
		plan.Scope = ScopeService
	}
	for _, service := range result.Removal.Services {
		plan.Services = append(plan.Services, RemoveSelectedEntry{Name: service.Name, Note: output.Optional(string(service.Mark))})
	}
	for _, server := range result.Removal.Servers {
		entry := RemovePlanServerEntry{Name: server.Name, Removed: objectEntries(server.Removed), Kept: []RemoveKeptEntry{}, Effect: []string{}, Present: server.Present}
		for _, kept := range server.Kept {
			entry.Kept = append(entry.Kept, RemoveKeptEntry{
				Kind: kept.Kind, Name: kept.Name, ID: output.Optional(kept.ID), Service: output.Optional(kept.Service), Detail: output.Optional(kept.Detail),
				Reason: kept.Reason, RemovedBy: output.Optional(kept.RemovedBy),
			})
		}
		entry.Effect = append(entry.Effect, server.Effect...)
		plan.Servers = append(plan.Servers, entry)
	}
	doc.Plan = plan
	return doc
}

// ActsOn returns the names of the services of the objects that the plan
// of the removal deletes, each once, as the hook entries of the command
// receive them (docs/spec/13-hooks.md, HKS-007).
func (r RemoveResult) ActsOn() []string {
	if r.Removal == nil {
		return nil
	}
	var names []string
	for _, server := range r.Removal.Servers {
		for _, object := range server.Removed {
			if object.Service != "" && !slices.Contains(names, object.Service) {
				names = append(names, object.Service)
			}
		}
	}
	slices.Sort(names)
	return names
}

// Lines returns the result of a removal as the lines that the command
// prints last: for a dry run the plan, and otherwise for each targeted
// server its outcome, what was removed, what remains of the plan, and
// what is kept with the command that removes it (OPR-034, OPR-035).
func (r RemoveResult) Lines() []string {
	if r.Removal == nil {
		return nil
	}
	if r.DryRun {
		return append(r.Removal.Lines(), "", "Dry run: nothing was changed.")
	}
	var lines []string
	// A command that ended before its first change states the outcome of
	// each server and nothing else: the plan was shown before.
	began := false
	for _, server := range r.Servers {
		began = began || server.Outcome != output.ServerNotStarted
	}
	if !began {
		for _, server := range r.Servers {
			lines = append(lines, server.Name+": "+string(server.Outcome))
		}
		return append(lines, "Nothing was removed.")
	}
	for _, server := range r.Servers {
		planned, _ := r.Removal.Server(server.Name)
		lines = append(lines, server.Name+": "+string(server.Outcome))
		if planned.Empty() && len(r.Done[server.Name]) == 0 {
			lines = append(lines, "  nothing to remove")
		}
		if done := r.Done[server.Name]; len(done) > 0 {
			lines = append(lines, "  Removed:")
			for _, object := range done {
				lines = append(lines, "    "+object.Line())
			}
		}
		if remaining := r.Remaining[server.Name]; len(remaining) > 0 {
			lines = append(lines, "  Remaining:")
			for _, object := range remaining {
				lines = append(lines, "    "+object.Line())
			}
		}
		if len(planned.Kept) > 0 {
			lines = append(lines, "  Kept:")
			for _, kept := range planned.Kept {
				lines = append(lines, "    "+kept.Line())
			}
		}
		if planned.Present {
			lines = append(lines, "  The project and environment are still present on this server.")
		}
	}
	return lines
}
