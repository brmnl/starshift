package operation

import (
	"slices"
	"time"

	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/volumes"
)

// SchemaVolumeRemove identifies the JSON document of the command "volume
// remove" (docs/spec/09-stateful-services-and-storage.md, DAT-040).
const SchemaVolumeRemove output.Schema = "volume-remove/v1"

// VolumeRemoveDocument is the JSON document of the command "volume
// remove": the common members of every document, the lifecycle phases, and
// one entry for each targeted server with its volumes and what became of
// them. It follows the conventions of output.Document.
type VolumeRemoveDocument struct {
	output.Document
	// DryRun states that the command printed its plan and deleted
	// nothing.
	DryRun bool `json:"dry_run"`
	// Phases holds the lifecycle phases in the order they ran.
	Phases []PhaseEntry `json:"phases"`
	// Hooks holds the result of every hook entry that the command
	// reached (docs/spec/13-hooks.md, HKS-016).
	Hooks []HookEntry `json:"hooks"`
	// Servers holds one entry per targeted server, in inventory order.
	Servers []VolumeServerEntry `json:"servers"`
}

// VolumeServerEntry is a targeted server in the document.
type VolumeServerEntry struct {
	Name       string               `json:"name"`
	Outcome    output.ServerOutcome `json:"outcome"`
	Detail     *string              `json:"detail"`
	DurationMS int64                `json:"duration_ms"`
	// Volumes holds the named volumes of the server, in the order of the
	// command line. It is null when the command ended before it had a
	// plan.
	Volumes *[]VolumeEntry `json:"volumes"`
}

// VolumeEntry is one volume of a server in the document.
type VolumeEntry struct {
	// Name is the name of the volume on the server, and Volume the name
	// of the command line.
	Name   string `json:"name"`
	Volume string `json:"volume"`
	// State states what became of the volume.
	State volumes.State `json:"state"`
	// Created is the time at which the volume was created, and null where
	// the volume does not record one.
	Created *string `json:"created"`
	// SizeBytes is the number of bytes that the volume holds, and null
	// where the engine reported none.
	SizeBytes *int64 `json:"size_bytes"`
	// Services and Tasks name what declares the volume in the
	// configuration.
	Services []string `json:"services"`
	Tasks    []string `json:"tasks"`
	// RecordedBy names the stateful services whose record on the server
	// names the volume: their data is lost with it.
	RecordedBy []string `json:"recorded_by"`
	// UnreadableRecords names the stateful services whose record cannot
	// be read.
	UnreadableRecords []string `json:"unreadable_records"`
}

// NewVolumeRemoveDocument returns the JSON document of the command.
// summary is what the presentation of the command returned when it ended
// with the final values of the result, and toolVersion the version of
// starshift.
func NewVolumeRemoveDocument(toolVersion string, summary output.Summary, result VolumeRemoveResult) VolumeRemoveDocument {
	doc := VolumeRemoveDocument{
		Document: output.NewDocument(output.Common{
			Schema:      SchemaVolumeRemove,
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
		Servers: []VolumeServerEntry{},
	}
	for _, phase := range summary.Phases {
		doc.Phases = append(doc.Phases, PhaseEntry{Name: phase.Name, Outcome: phase.State.String(), DurationMS: phase.Duration.Milliseconds()})
	}
	for _, server := range result.Servers {
		entry := VolumeServerEntry{Name: server.Name, Outcome: server.Outcome, Detail: output.Optional(server.Detail)}
		if at := slices.IndexFunc(summary.Servers, func(s output.ServerResult) bool { return s.Name == server.Name }); at >= 0 {
			entry.DurationMS = summary.Servers[at].Duration.Milliseconds()
		}
		if result.Plan != nil {
			held := []VolumeEntry{}
			for _, volume := range result.Plan.Server(server.Name).Volumes {
				held = append(held, volumeEntry(volume, result.States[server.Name][volume.Docker]))
			}
			entry.Volumes = &held
		}
		doc.Servers = append(doc.Servers, entry)
	}
	return doc
}

// volumeEntry returns a volume as the document writes it.
func volumeEntry(volume volumes.Volume, state volumes.State) VolumeEntry {
	entry := VolumeEntry{
		Name: volume.Docker, Volume: volume.Name, State: state,
		Services: append([]string{}, volume.Services...), Tasks: append([]string{}, volume.Tasks...),
		RecordedBy: append([]string{}, volume.Recorded...), UnreadableRecords: append([]string{}, volume.Unread...),
	}
	if !volume.Created.IsZero() {
		entry.Created = output.Optional(volume.Created.UTC().Format(time.RFC3339))
	}
	if volume.Sized {
		entry.SizeBytes = &volume.Size
	}
	return entry
}

// Lines returns the result as the lines that the command prints last: for
// a dry run the plan, and otherwise for each targeted server its outcome
// and what became of each named volume.
func (r VolumeRemoveResult) Lines() []string {
	if r.Plan == nil {
		return nil
	}
	if r.DryRun {
		return append(r.Plan.Lines(), "", "Dry run: nothing was deleted.")
	}
	var lines []string
	deleted := false
	for _, server := range r.Servers {
		lines = append(lines, server.Name+": "+string(server.Outcome))
		for _, volume := range r.Plan.Server(server.Name).Volumes {
			state := r.States[server.Name][volume.Docker]
			deleted = deleted || state == volumes.StateDeleted || state == volumes.StateUnknown
			lines = append(lines, "  "+volume.Docker+": "+state.Words())
		}
	}
	if !deleted {
		lines = append(lines, "Nothing was deleted.")
	}
	return lines
}
