package operation

import (
	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/hook"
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
	// Runs holds, for the command "run", one entry for each selected
	// server (docs/spec/10-tasks-and-commands.md, TSK-010). It is empty
	// for every other command.
	Runs []RunEntry `json:"runs"`
	// Images holds, for the command "build", one entry for each versioned
	// image of the invocation (docs/spec/03-build-and-images.md, IMG-022).
	// It is empty for every other command.
	Images []ImageEntry `json:"images"`
	// Hooks holds one entry for each entry of each hook point that the
	// command reached, in their order (docs/spec/13-hooks.md, HKS-016).
	Hooks []HookEntry `json:"hooks"`
	// Exec is, for the command "exec", the run of its command in a
	// container (TSK-021). It is null for every other command.
	Exec *ExecEntry `json:"exec"`
}

// ImageEntry is a versioned image in the document of the command
// "build". A member whose value does not apply is null.
type ImageEntry struct {
	// Repository is the repository of the image.
	Repository string `json:"repository"`
	// ImageID is the image ID in the local image store, or null for an
	// image that was not built in this invocation.
	ImageID *string `json:"image_id"`
	// Reference is <repository>@sha256:<release digest>, or null for an
	// image that is not published.
	Reference *string `json:"reference"`
	// MediaType is the media type of the published top-level descriptor,
	// or null for an image that is not published.
	MediaType *string `json:"media_type"`
	// Platforms are the platforms of the image.
	Platforms []string `json:"platforms"`
	// Built states that the image was built in this invocation, and
	// Published that its registry holds it under the version tag.
	Built     bool `json:"built"`
	Published bool `json:"published"`
}

// HookEntry is the result of a hook entry in the document of an
// operation. A member whose value does not apply is null.
type HookEntry struct {
	// HookPoint is the hook point, and Entry the identifier of the entry.
	HookPoint string `json:"hook_point"`
	Entry     string `json:"entry"`
	// In states where the entry runs: local or release.
	In string `json:"in"`
	// Status is the status of the entry, and ExitStatus the exit status
	// with which its command ended.
	Status     hook.Status `json:"status"`
	ExitStatus *int        `json:"exit_status"`
	// Limit names the time limit that ended an entry with the status
	// timed_out.
	Limit *string `json:"limit"`
	// Started is the time at which the entry started, or null for an
	// entry that did not run, and DurationMS the time until it had ended.
	Started    *output.Timestamp `json:"started"`
	DurationMS int64             `json:"duration_ms"`
}

// hookEntries returns the results of hook entries as a document holds
// them.
func hookEntries(results []hook.Result) []HookEntry {
	entries := []HookEntry{}
	for _, result := range results {
		entry := HookEntry{HookPoint: string(result.Point), Entry: result.Entry, In: result.In, Status: result.Status}
		if result.Exited {
			entry.ExitStatus = &result.ExitStatus
		}
		if result.Status == hook.StatusTimedOut {
			limit := result.Limit
			if limit == "" {
				limit = "the timeout of " + duration.Format(result.Timeout) + " of the entry"
			}
			entry.Limit = &limit
		}
		if !result.Started.IsZero() {
			entry.Started, entry.DurationMS = output.OptionalTimestamp(result.Started), result.Duration.Milliseconds()
		}
		entries = append(entries, entry)
	}
	return entries
}

// ExecEntry is the run of a command in the current container of a service
// in the document of the command "exec". A member whose value does not
// apply is null.
type ExecEntry struct {
	// Service and Server are the names of the service and of the server,
	// and Container that of the container, or null where the command was
	// refused before the container was known.
	Service   string  `json:"service"`
	Server    string  `json:"server"`
	Container *string `json:"container"`
	// Outcome is exited or unknown. It is null for a command that was not
	// started.
	Outcome *string `json:"outcome"`
	// ExitStatus is the exit status of the command, or null unless the
	// outcome is exited.
	ExitStatus *int `json:"exit_status"`
	// Started and Finished are the times at which the command was started
	// and at which its end was observed, or null.
	Started  *output.Timestamp `json:"started"`
	Finished *output.Timestamp `json:"finished"`
}

// RunEntry is the run of a task on one server in the document of the
// command "run". A member whose value does not apply is null.
type RunEntry struct {
	// Run is the run identifier, and Server the name of the server.
	Run    string `json:"run"`
	Server string `json:"server"`
	// Task is the name of the task, or null for an ad hoc command, and
	// Service the base service.
	Task    *string `json:"task"`
	Service string  `json:"service"`
	// Image is the reference of the image with its digest, or null where
	// it was not determined.
	Image *string `json:"image"`
	// Outcome is the outcome of the task: exited, timed_out, cancelled,
	// failed_to_start or unknown. It is null for a run that was refused
	// before a container was created.
	Outcome *string `json:"outcome"`
	// ExitStatus is the exit status of the command, or null unless the
	// outcome is exited. OOMKilled states that the command was killed for
	// exceeding its memory limit, or is null where that was not read.
	ExitStatus *int  `json:"exit_status"`
	OOMKilled  *bool `json:"oom_killed"`
	// Started and Finished are the times at which the container was
	// started and at which its end was observed, or null.
	Started  *output.Timestamp `json:"started"`
	Finished *output.Timestamp `json:"finished"`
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
	// Stateful holds the stateful services of the server.
	Stateful []StatefulEntry `json:"stateful"`
}

// StatefulEntry is a stateful service of a server in the document of an
// operation.
type StatefulEntry struct {
	Name string `json:"name"`
	// Action is create, create_from_record, stop, none or unknown.
	Action string `json:"action"`
	// Outcome is done, stopped, failed, not_started or unknown. It is
	// null for a service that the operation did not handle or left as it
	// is.
	Outcome *string `json:"outcome"`
	// Left is true for a service that is left as it is after an update
	// that was interrupted or has failed.
	Left bool `json:"left"`
	// NotApplied names what differs between the configuration and the
	// record of the service and was not applied: definition and image.
	NotApplied []string `json:"not_applied"`
}

// ServiceEntry is a service of a server in the document of an operation.
type ServiceEntry struct {
	Name       string                `json:"name"`
	Outcome    output.ServiceOutcome `json:"outcome"`
	DurationMS int64                 `json:"duration_ms"`
	// Release is the release recorded for the service on the server, for
	// a command that acts on one service (docs/spec/08-services.md,
	// SVC-050). It is null for every other command, and where the command
	// did not read it.
	Release *string `json:"release"`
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
		Runs:       []RunEntry{},
		Images:     []ImageEntry{},
		Hooks:      hookEntries(result.Hooks),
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
			Stateful:   []StatefulEntry{},
		}
		for _, stateful := range server.Stateful {
			entry.Stateful = append(entry.Stateful, StatefulEntry{
				Name:       stateful.Name,
				Action:     stateful.Action,
				Outcome:    output.Optional(string(stateful.Outcome)),
				Left:       stateful.Left,
				NotApplied: append([]string{}, stateful.NotApplied...),
			})
		}
		if server.Batch > 0 {
			entry.Batch = &server.Batch
		}
		for _, service := range server.Services {
			service := ServiceEntry{Name: service.Name, Outcome: service.Outcome, Release: output.Optional(service.Release)}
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

// NewTaskDocument returns the JSON document of the command "run": a
// document of the kind operation, whose member runs holds the run of
// each selected server (TSK-010, CLI-023). A run changes no release and
// no service, so the document names no release and no version, states
// that what is being served is unchanged, and holds no plan. Its member
// servers has one entry for each selected server: succeeded where the
// command of the task exited with the status 0, not_started where the
// run was refused before a container was created, unknown where the
// outcome is not known, and failed otherwise.
func NewTaskDocument(toolVersion string, summary output.Summary, result TaskResult) Document {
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
		StateAfter: output.AfterUnchanged,
		Phases:     []PhaseEntry{},
		Servers:    []ServerEntry{},
		Next:       []output.NextAction{},
		Runs:       []RunEntry{},
		Images:     []ImageEntry{},
		Hooks:      []HookEntry{},
	}
	for _, phase := range summary.Phases {
		doc.Phases = append(doc.Phases, PhaseEntry{Name: phase.Name, Outcome: phase.State.String(), DurationMS: phase.Duration.Milliseconds()})
	}
	for _, run := range result.Runs {
		server := ServerEntry{Name: run.Server, Outcome: output.ServerFailed, Services: []ServiceEntry{}, Stateful: []StatefulEntry{}}
		switch {
		case run.Outcome == audit.Exited && run.ExitStatus != nil && *run.ExitStatus == 0:
			server.Outcome = output.ServerSucceeded
		case run.Outcome == audit.Unknown:
			server.Outcome = output.ServerUnknown
		case run.Outcome == "" || run.Container == "":
			server.Outcome = output.ServerNotStarted
		}
		if run.Err != nil {
			server.Detail = output.Optional(run.Err.Message)
		}
		if !run.Started.IsZero() && !run.Finished.IsZero() {
			server.DurationMS = run.Finished.Sub(run.Started).Milliseconds()
		}
		doc.Servers = append(doc.Servers, server)
		entry := RunEntry{
			Run:        run.Run,
			Server:     run.Server,
			Task:       output.Optional(run.Task),
			Service:    run.Service,
			Image:      output.Optional(run.Image),
			Outcome:    output.Optional(string(run.Outcome)),
			ExitStatus: run.ExitStatus,
			Started:    output.OptionalTimestamp(run.Started),
			Finished:   output.OptionalTimestamp(run.Finished),
		}
		doc.Runs = append(doc.Runs, entry)
	}
	return doc
}

// NewExecDocument returns the JSON document of the command "exec": a
// document of the kind operation, whose member exec holds the run of the
// command (TSK-021, CLI-023). A command in a container changes no release
// and no service, so the other members are those of the document of a run
// of a task.
func NewExecDocument(toolVersion string, summary output.Summary, result ExecResult) Document {
	doc := NewTaskDocument(toolVersion, summary, TaskResult{Operation: result.Operation, Class: result.Class, Outcome: result.Outcome})
	entry := &ExecEntry{
		Service:    result.Service,
		Server:     result.Server,
		Container:  output.Optional(result.Container),
		ExitStatus: result.Run.ExitStatus,
	}
	server := ServerEntry{Name: result.Server, Outcome: output.ServerFailed, Services: []ServiceEntry{}, Stateful: []StatefulEntry{}}
	switch result.Run.Outcome {
	case audit.Exited, audit.Unknown:
		entry.Outcome = output.Optional(string(result.Run.Outcome))
		entry.Started, entry.Finished = output.OptionalTimestamp(result.Run.Started), output.OptionalTimestamp(result.Run.Finished)
		if result.Run.Outcome == audit.Unknown {
			server.Outcome = output.ServerUnknown
		}
		if status := result.Run.ExitStatus; status != nil && *status == 0 && len(result.Errors) == 0 {
			server.Outcome = output.ServerSucceeded
		}
	case audit.NotStarted:
		server.Outcome = output.ServerNotStarted
	}
	if len(result.Errors) > 0 {
		server.Detail = output.Optional(result.Errors[0].Message)
	}
	if !result.Run.Started.IsZero() && !result.Run.Finished.IsZero() {
		server.DurationMS = result.Run.Finished.Sub(result.Run.Started).Milliseconds()
	}
	doc.Servers, doc.Exec = []ServerEntry{server}, entry
	return doc
}
