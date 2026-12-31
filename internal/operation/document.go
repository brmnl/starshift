package operation

import (
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// SchemaOperation identifies the JSON document of a command that changes
// servers (docs/spec/15-cli-and-output.md, CLI-023).
const SchemaOperation output.Schema = "operation/v1"

// Document is the JSON document of the kind operation: the common
// members of every document, the members that CLI-023 states for a
// command that changes servers, and what the report of a deployment
// holds beside them (docs/spec/04-deployment-and-releases.md, REL-035
// and REL-036). It follows the conventions of output.Document.
//
// The kind is not declared yet: a command declares the kinds that it
// writes, and the command "deploy" declares this one with its schema
// file.
type Document struct {
	output.Document
	// Release and Version are those acted on. Release is null when the
	// operation ended before the release was decided.
	Release *string `json:"release"`
	Version *string `json:"version"`
	// StateAfter states what is being served after the command, compared
	// with before.
	StateAfter output.StateAfter `json:"state_after"`
	// Phases holds the lifecycle phases in the order they ran.
	Phases []PhaseEntry `json:"phases"`
	// Servers holds one entry per targeted server, in inventory order.
	Servers []ServerEntry `json:"servers"`
	// Mixed states that the targeted servers do not all have the same
	// current release after the command, and Next holds the commands
	// that settle it.
	Mixed bool                `json:"mixed"`
	Next  []output.NextAction `json:"next"`
	// Plan is the plan that the operation computed under its lock, or
	// null when it ended before.
	Plan *PlanEntry `json:"plan"`
}

// PlanEntry is the plan of an operation in its document: the members of
// the plan of a deployment, and for a rollback what only a rollback
// states.
type PlanEntry struct {
	planner.Document
	// Rollback holds the target, the sources, the checks and what is not
	// restored. It is null for a deployment.
	Rollback *planner.RollbackSection `json:"rollback"`
}

// PhaseEntry is a lifecycle phase in the document of an operation.
type PhaseEntry struct {
	Name output.Phase `json:"name"`
	// Outcome is done, failed, skipped or unknown.
	Outcome    string `json:"outcome"`
	DurationMS int64  `json:"duration_ms"`
}

// ServerEntry is a targeted server in the document of an operation.
type ServerEntry struct {
	Name string `json:"name"`
	// Batch is the number of the batch of the server, or null.
	Batch   *int                 `json:"batch"`
	Outcome output.ServerOutcome `json:"outcome"`
	// Release is the current release of the server after the command,
	// and Before the one before it: null when no release is current, and
	// the string unknown when it is not known.
	Release    *string        `json:"release"`
	Before     *string        `json:"before"`
	Detail     *string        `json:"detail"`
	DurationMS int64          `json:"duration_ms"`
	Services   []ServiceEntry `json:"services"`
}

// ServiceEntry is a service of a server in the document of an operation.
type ServiceEntry struct {
	Name       string                `json:"name"`
	Outcome    output.ServiceOutcome `json:"outcome"`
	DurationMS int64                 `json:"duration_ms"`
}

// released returns a release as a document writes it: null for none, and
// the string unknown for one that is not known.
func released(release string, unknown bool) *string {
	if unknown {
		return output.Optional(output.Unknown)
	}
	return output.Optional(release)
}

// NewDocument returns the JSON document of a deployment or a rollback. summary is what
// the presentation of the command returned when it ended with the final
// values of the result, and toolVersion the version of starshift.
func NewDocument(toolVersion string, summary output.Summary, result Result) Document {
	doc := Document{
		Document: output.NewDocument(output.Common{
			Schema:      SchemaOperation,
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
		Release:    output.Optional(result.Release),
		Version:    output.Optional(result.Version),
		StateAfter: result.StateAfter,
		Phases:     []PhaseEntry{},
		Servers:    []ServerEntry{},
		Mixed:      result.Mixed,
		Next:       []output.NextAction{},
	}
	for _, phase := range summary.Phases {
		doc.Phases = append(doc.Phases, PhaseEntry{Name: phase.Name, Outcome: phase.State.String(), DurationMS: phase.Duration.Milliseconds()})
	}
	// The presentation measured the time on each server and on each
	// service.
	spent := map[string]output.ServerResult{}
	for _, server := range summary.Servers {
		spent[server.Name] = server
	}
	for _, server := range result.Servers {
		entry := ServerEntry{
			Name:       server.Name,
			Outcome:    server.Outcome,
			Release:    released(server.Current, server.CurrentUnknown),
			Before:     released(server.Before, server.BeforeUnknown),
			Detail:     output.Optional(server.Detail),
			DurationMS: spent[server.Name].Duration.Milliseconds(),
			Services:   []ServiceEntry{},
		}
		if server.Batch > 0 {
			entry.Batch = &server.Batch
		}
		for _, service := range server.Services {
			service := ServiceEntry{Name: service.Name, Outcome: service.Outcome}
			for _, measured := range spent[server.Name].Services {
				if measured.Name == service.Name {
					service.DurationMS = measured.Duration.Milliseconds()
				}
			}
			entry.Services = append(entry.Services, service)
		}
		doc.Servers = append(doc.Servers, entry)
	}
	for _, next := range result.Next {
		doc.Next = append(doc.Next, output.NextAction{Action: next.Action, Command: output.Optional(next.Command)})
	}
	switch {
	case result.Rollback != nil:
		plan := result.Rollback.Document()
		doc.Plan = &PlanEntry{Document: plan.Document, Rollback: &plan.Rollback}
	case result.Plan != nil:
		doc.Plan = &PlanEntry{Document: result.Plan.Document()}
	}
	return doc
}
