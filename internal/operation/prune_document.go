package operation

import (
	"slices"

	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/pruning"
)

// SchemaPrune identifies the JSON document of the command "prune"
// (docs/spec/14-operations.md, OPR-036).
const SchemaPrune output.Schema = "prune/v1"

// PruneDocument is the JSON document of the command "prune": the common
// members of every document, the lifecycle phases, and one entry for each
// targeted server with its list and what became of it. It follows the
// conventions of output.Document.
type PruneDocument struct {
	output.Document
	// DryRun states that the command printed its list and changed
	// nothing.
	DryRun bool `json:"dry_run"`
	// Phases holds the lifecycle phases in the order they ran.
	Phases []PhaseEntry `json:"phases"`
	// Hooks holds the result of every hook entry that the command
	// reached (docs/spec/13-hooks.md, HKS-016).
	Hooks []HookEntry `json:"hooks"`
	// Servers holds one entry per targeted server, in inventory order.
	Servers []PruneServerEntry `json:"servers"`
}

// PruneServerEntry is a targeted server in the document.
type PruneServerEntry struct {
	Name       string               `json:"name"`
	Outcome    output.ServerOutcome `json:"outcome"`
	Detail     *string              `json:"detail"`
	DurationMS int64                `json:"duration_ms"`
	// Candidates holds every object that the command deletes, in the
	// order of their deletion. It is null when the command ended before it
	// had a list.
	Candidates *[]PruneObjectEntry `json:"candidates"`
	// Deleted holds the candidates that the command deleted, and Remaining
	// those that it did not delete. Both are empty for a dry run.
	Deleted   []PruneObjectEntry `json:"deleted"`
	Remaining []PruneObjectEntry `json:"remaining"`
	// Kept holds what the command leaves for a reason of its own. What it
	// never deletes, such as a current container or a volume, is not
	// listed.
	Kept []PruneKeptEntry `json:"kept"`
}

// PruneObjectEntry is one object of a server in the document. A member
// whose value does not apply is null.
type PruneObjectEntry struct {
	Kind pruning.Kind `json:"kind"`
	// Name names the object: the name of a container or of a service, the
	// reference of an image, or the path of a file of the state directory.
	Name string `json:"name"`
	// ID is the identifier of a container.
	ID      *string `json:"id"`
	Service *string `json:"service"`
	Release *string `json:"release"`
	// Detail states what the object is.
	Detail *string `json:"detail"`
}

// PruneKeptEntry is one object that the command leaves.
type PruneKeptEntry struct {
	Kind    pruning.Kind `json:"kind"`
	Name    string       `json:"name"`
	ID      *string      `json:"id"`
	Service *string      `json:"service"`
	Release *string      `json:"release"`
	Detail  *string      `json:"detail"`
	// Reason states why the object is left, and Next holds the commands
	// that settle the reason: each alone does.
	Reason string   `json:"reason"`
	Next   []string `json:"next"`
}

// pruneEntries returns objects as the document writes them.
func pruneEntries(objects []pruning.Object) []PruneObjectEntry {
	entries := make([]PruneObjectEntry, 0, len(objects))
	for _, o := range objects {
		entries = append(entries, PruneObjectEntry{
			Kind: o.Kind, Name: o.Name, ID: output.Optional(o.ID), Service: output.Optional(o.Service),
			Release: output.Optional(o.Release), Detail: output.Optional(o.Detail),
		})
	}
	return entries
}

// NewPruneDocument returns the JSON document of the command. summary is
// what the presentation of the command returned when it ended with the
// final values of the result, and toolVersion the version of starshift.
func NewPruneDocument(toolVersion string, summary output.Summary, result PruneResult) PruneDocument {
	doc := PruneDocument{
		Document: output.NewDocument(output.Common{
			Schema:      SchemaPrune,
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
		Servers: []PruneServerEntry{},
	}
	for _, phase := range summary.Phases {
		doc.Phases = append(doc.Phases, PhaseEntry{Name: phase.Name, Outcome: phase.State.String(), DurationMS: phase.Duration.Milliseconds()})
	}
	for _, server := range result.Servers {
		entry := PruneServerEntry{
			Name: server.Name, Outcome: server.Outcome, Detail: output.Optional(server.Detail),
			Deleted: pruneEntries(result.Done[server.Name]), Remaining: pruneEntries(result.Remaining[server.Name]),
			Kept: []PruneKeptEntry{},
		}
		if at := slices.IndexFunc(summary.Servers, func(s output.ServerResult) bool { return s.Name == server.Name }); at >= 0 {
			entry.DurationMS = summary.Servers[at].Duration.Milliseconds()
		}
		if result.List != nil {
			list := result.List.Server(server.Name)
			candidates := pruneEntries(list.Candidates)
			entry.Candidates = &candidates
			for _, kept := range list.Kept {
				entry.Kept = append(entry.Kept, PruneKeptEntry{
					Kind: kept.Kind, Name: kept.Name, ID: output.Optional(kept.ID), Service: output.Optional(kept.Service),
					Release: output.Optional(kept.Release), Detail: output.Optional(kept.Detail),
					Reason: kept.Reason, Next: append([]string{}, kept.Next...),
				})
			}
		}
		doc.Servers = append(doc.Servers, entry)
	}
	return doc
}

// Lines returns the result as the lines that the command prints last: for
// a dry run and for a command that found nothing to delete the list, and
// otherwise for each targeted server its outcome, what was deleted, what
// remains of the list, and what is kept.
func (r PruneResult) Lines() []string {
	if r.List == nil {
		return nil
	}
	if r.DryRun {
		return append(r.List.Lines(), "", "Dry run: nothing was changed.")
	}
	if r.List.Empty() && len(r.Errors) == 0 {
		return append(r.List.Lines(), "", "Nothing can be deleted.")
	}
	var lines []string
	began := false
	for _, server := range r.Servers {
		began = began || server.Outcome != output.ServerNotStarted
		lines = append(lines, server.Name+": "+string(server.Outcome))
		if server.Outcome == output.ServerNotStarted {
			continue
		}
		for _, part := range []struct {
			title   string
			objects []pruning.Object
		}{{"  Deleted:", r.Done[server.Name]}, {"  Not deleted:", r.Remaining[server.Name]}} {
			if len(part.objects) > 0 {
				lines = append(lines, part.title)
			}
			for _, object := range part.objects {
				lines = append(lines, "    "+object.Line())
			}
		}
		lines = append(lines, r.List.Server(server.Name).KeptLines()...)
	}
	if !began {
		lines = append(lines, "Nothing was deleted.")
	}
	return lines
}
