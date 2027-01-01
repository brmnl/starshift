package planner

import (
	"encoding/json"
	"slices"
)

// unknown is the value of a member whose state could not be observed.
const unknown = "unknown"

// Document is the plan as a JSON document writes it: the member plan of
// the document of a command that changes servers
// (docs/spec/15-cli-and-output.md, CLI-023). It follows the conventions
// of all documents: every member is present, a value that does not exist
// is null, a state that could not be observed is the string unknown, a
// list without an entry is an empty list, and a duration is an integer in
// milliseconds.
type Document struct {
	// Mode is deploy, dry_run or offline. Observed is false for an
	// offline plan, which cannot show what will change.
	Mode     string `json:"mode"`
	Observed bool   `json:"observed"`
	// Version is the version that is deployed, and Release the release of
	// the run.
	Version string          `json:"version"`
	Release ReleaseDocument `json:"release"`
	// LimitedToServers and LimitedToServices state the limits of the
	// operation, and NotTargeted the servers outside it.
	LimitedToServers  bool     `json:"limited_to_servers"`
	LimitedToServices bool     `json:"limited_to_services"`
	NotTargeted       []string `json:"not_targeted"`
	// Services names the selected services, and Servers holds the
	// targeted servers in the order of the inventory.
	Services []string         `json:"services"`
	Servers  []ServerDocument `json:"servers"`
	// Order names the targeted servers in the order of the rollout, and
	// Batches the batches of the servers on which the plan holds a change.
	Order   []string        `json:"order"`
	Batches BatchesDocument `json:"batches"`
	// Unchanged states that the plan holds no change on any targeted
	// server.
	Unchanged bool `json:"unchanged"`
	// Confirmation holds the impact of the plan.
	Confirmation ConfirmationDocument `json:"confirmation"`
	Warnings     []WarningDocument    `json:"warnings"`
	Notices      []NoteDocument       `json:"notices"`
	Safety       []SafetyDocument     `json:"safety"`
	Hooks        []HookDocument       `json:"hooks"`
	NotPlanned   []UnbuiltDocument    `json:"not_planned"`
}

// ReleaseDocument is the release of a plan in its JSON form.
type ReleaseDocument struct {
	// ID is the release identifier, or null in an offline plan.
	ID *string `json:"id"`
	// ManifestHash is the manifest hash, or null where an offline plan
	// does not know it.
	ManifestHash *string `json:"manifest_hash"`
	// Kind is new, continued, or unknown in an offline plan.
	Kind string `json:"kind"`
	// Recreate states that the release recreates every selected service.
	Recreate bool `json:"recreate"`
	// ReasonCode and Reason state the rule that decided, or are null.
	ReasonCode *string `json:"reason_code"`
	Reason     *string `json:"reason"`
	// DecidedWithout names the servers that could not be observed when
	// the release was decided.
	DecidedWithout []string `json:"decided_without"`
}

// ServerDocument is a targeted server of a plan in its JSON form.
type ServerDocument struct {
	Name string `json:"name"`
	Host string `json:"host"`
	// Account is the account on the server, or null when the SSH
	// configuration determines it.
	Account *string `json:"account"`
	Status  Status  `json:"status"`
	// Batch is the number of the batch, or null.
	Batch *int `json:"batch"`
	// FirstDeployment, RecordOnly and Interrupted are null for a server
	// that was not read.
	FirstDeployment *bool `json:"first_deployment"`
	RecordOnly      *bool `json:"record_only"`
	Interrupted     *bool `json:"interrupted"`
	// CurrentRelease is the current release before the run, null when no
	// release is current, and unknown when it is not known.
	CurrentRelease    *string           `json:"current_release"`
	UnreadableRecords []string          `json:"unreadable_records"`
	Cause             *string           `json:"cause"`
	Order             []string          `json:"order"`
	Stages            [][]string        `json:"stages"`
	Services          []ServiceDocument `json:"services"`
	Stateful          []StatefulEntry   `json:"stateful"`
}

// ServiceDocument is one application service on a server in the JSON
// form of a plan.
type ServiceDocument struct {
	Name        string  `json:"name"`
	Action      Action  `json:"action"`
	ReasonCode  string  `json:"reason_code"`
	Reason      string  `json:"reason"`
	Replacement *string `json:"replacement"`
	// Place is the place in the order of the server, and Stage the stage
	// of a parallel replacement; each is null where it does not apply.
	Place *int `json:"place"`
	Stage *int `json:"stage"`
	// Image is the reference of the image by its digest, the word
	// unresolved, or null.
	Image          *string  `json:"image"`
	DefinitionHash *string  `json:"definition_hash"`
	Needs          []string `json:"needs"`
	Changes        []string `json:"changes"`
	Leftovers      int      `json:"leftovers"`
	HeldBy         *string  `json:"held_by"`
	// Definition is the rendered definition in an offline plan, and null
	// otherwise.
	Definition json.RawMessage `json:"definition"`
}

// StatefulEntry is a stateful service of a server in the JSON form of a
// plan.
type StatefulEntry struct {
	Name string `json:"name"`
	// Action is create, create_from_record, stop, none or unknown.
	Action     string `json:"action"`
	ReasonCode string `json:"reason_code"`
	Reason     string `json:"reason"`
	// Planned is true for a service that was compared with what its
	// server holds: the plan states what the run does for it. A service
	// that was not compared is left as it is.
	Planned bool `json:"planned"`
	// Left is true for a service that is left as it is after an update
	// that was interrupted or has failed: the services that need it are
	// held back.
	Left bool `json:"left"`
	// Image is the reference of the image, with its digest, that the
	// container of the service runs or is created from: that of the
	// record of the service, and for a first creation that of the
	// configuration. DefinitionHash is the hash of the configured
	// definition. Each is null for a service that the run does not
	// handle.
	Image          *string `json:"image"`
	DefinitionHash *string `json:"definition_hash"`
	// NotApplied names what differs between the configuration and the
	// record of the service and is not applied: definition and image.
	NotApplied []string `json:"not_applied"`
	// Volumes holds the volumes of a service that is created.
	Volumes   []VolumeEntry `json:"volumes"`
	Needs     []string      `json:"needs"`
	Leftovers int           `json:"leftovers"`
}

// VolumeEntry is a volume of a stateful service that a plan creates, in
// the JSON form of a plan.
type VolumeEntry struct {
	Name     string `json:"name"`
	External bool   `json:"external"`
	// Exists is true for a volume that is reused, and false for a managed
	// volume that is created new and empty.
	Exists bool `json:"exists"`
}

// BatchesDocument is the rollout of a plan in its JSON form.
type BatchesDocument struct {
	Configured       string          `json:"configured"`
	Size             int             `json:"size"`
	PauseMS          int64           `json:"pause_ms"`
	ParallelServices bool            `json:"parallel_services"`
	List             []BatchDocument `json:"list"`
}

// BatchDocument is one batch.
type BatchDocument struct {
	Number  int      `json:"number"`
	Servers []string `json:"servers"`
}

// ConfirmationDocument is the impact of a plan in its JSON form.
type ConfirmationDocument struct {
	Needed bool     `json:"needed"`
	Impact []string `json:"impact"`
}

// WarningDocument is a warning of a plan in its JSON form.
type WarningDocument struct {
	Code    string  `json:"code"`
	Message string  `json:"message"`
	Server  *string `json:"server"`
	Service *string `json:"service"`
}

// NoteDocument is a notice of a plan in its JSON form.
type NoteDocument struct {
	Code    string `json:"code"`
	Service string `json:"service"`
	Text    string `json:"text"`
}

// SafetyDocument holds the safety exceptions of a service in the JSON
// form of a plan.
type SafetyDocument struct {
	Service    string   `json:"service"`
	Exceptions []string `json:"exceptions"`
}

// HookDocument is a hook point with entries in the JSON form of a plan.
type HookDocument struct {
	Point string `json:"point"`
	// Entries is the number of the entries, and Declared holds them.
	Entries  int                 `json:"entries"`
	Declared []HookEntryDocument `json:"declared"`
}

// HookEntryDocument is a hook entry in the JSON form of a plan. It names
// the secrets that the entry receives and never holds a value.
type HookEntryDocument struct {
	Entry          string   `json:"entry"`
	In             string   `json:"in"`
	Service        *string  `json:"service"`
	Server         *string  `json:"server"`
	Secrets        []string `json:"secrets"`
	ServiceSecrets []string `json:"service_secrets"`
	// Recorded is what the targeted servers record of a pre-switch entry
	// for the release: not_run, completed, failed or unknown. WouldRun
	// states whether the deployment runs it. Both are null for an entry of
	// another hook point and in an offline plan.
	Recorded *string `json:"recorded"`
	WouldRun *bool   `json:"would_run"`
}

// UnbuiltDocument names something that is not planned yet in the JSON
// form of a plan.
type UnbuiltDocument struct {
	Feature   string `json:"feature"`
	Milestone string `json:"milestone"`
	Detail    string `json:"detail"`
}

// optional returns a text that may not exist: nil for the empty text.
func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// number returns a number that may not apply: nil for zero.
func number(value int) *int {
	if value == 0 {
		return nil
	}
	return &value
}

// list returns a list that is never nil.
func list[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return slices.Clone(items)
}

// Document returns the plan in its JSON form.
func (p *Plan) Document() Document {
	impact := p.Impact()
	doc := Document{
		Mode:              p.Mode.word(),
		Observed:          p.Mode != ModeOffline,
		Version:           p.Version,
		LimitedToServers:  p.Options.LimitedToServers,
		LimitedToServices: p.Options.LimitedToServices,
		NotTargeted:       list(p.Outside),
		Services:          list(p.Services),
		Servers:           []ServerDocument{},
		Order:             list(p.Rollout),
		Unchanged:         p.Unchanged(),
		Confirmation:      ConfirmationDocument{Needed: impact.Needed, Impact: list(impact.Lines)},
		Warnings:          []WarningDocument{},
		Notices:           []NoteDocument{},
		Safety:            []SafetyDocument{},
		Hooks:             []HookDocument{},
		NotPlanned:        []UnbuiltDocument{},
	}
	doc.Release = ReleaseDocument{
		ID:             optional(p.Decision.Release),
		ManifestHash:   optional(p.ManifestHash),
		Kind:           unknown,
		Recreate:       p.Decision.Recreate || p.Options.Recreate,
		ReasonCode:     optional(p.Decision.Rule),
		Reason:         optional(p.Decision.Reason),
		DecidedWithout: list(p.Decision.Unread),
	}
	switch {
	case p.Decision.Release == "":
	case p.Decision.Continued:
		doc.Release.Kind = "continued"
	default:
		doc.Release.Kind = "new"
	}
	doc.Batches = BatchesDocument{
		Configured:       p.Batches.Configured,
		Size:             p.Batches.Size,
		PauseMS:          p.Batches.Pause.Milliseconds(),
		ParallelServices: p.Batches.Parallel,
		List:             []BatchDocument{},
	}
	for at, batch := range p.Batches.List {
		doc.Batches.List = append(doc.Batches.List, BatchDocument{Number: at + 1, Servers: list(batch)})
	}
	for _, server := range p.Servers {
		doc.Servers = append(doc.Servers, server.document())
	}
	for _, warning := range p.Warnings {
		doc.Warnings = append(doc.Warnings, WarningDocument{Code: warning.Condition, Message: warning.Message, Server: optional(warning.Server), Service: optional(warning.Service)})
	}
	for _, note := range p.Notes {
		doc.Notices = append(doc.Notices, NoteDocument{Code: note.Kind, Service: note.Service, Text: note.Text})
	}
	for _, entry := range p.Safety {
		doc.Safety = append(doc.Safety, SafetyDocument{Service: entry.Service, Exceptions: list(entry.Exceptions)})
	}
	for _, hook := range p.Hooks {
		point := HookDocument{Point: hook.Point, Entries: len(hook.Entries), Declared: []HookEntryDocument{}}
		for _, entry := range hook.Entries {
			declared := HookEntryDocument{
				Entry: entry.Entry, In: entry.In, Service: optional(entry.Service), Server: optional(entry.Server),
				Secrets: list(entry.Secrets), ServiceSecrets: list(entry.FromService), Recorded: optional(string(entry.Recorded)),
			}
			if entry.Recorded != "" {
				runs := entry.Recorded.Runs()
				declared.WouldRun = &runs
			}
			point.Declared = append(point.Declared, declared)
		}
		doc.Hooks = append(doc.Hooks, point)
	}
	for _, entry := range p.NotPlanned {
		doc.NotPlanned = append(doc.NotPlanned, UnbuiltDocument(entry))
	}
	return doc
}

// document returns a server of a plan in its JSON form.
func (s Server) document() ServerDocument {
	doc := ServerDocument{
		Name:              s.Name,
		Host:              s.Shown.Host,
		Account:           optional(s.Shown.Account),
		Status:            s.Status,
		Batch:             number(s.Batch),
		CurrentRelease:    optional(s.Current),
		UnreadableRecords: list(s.Unreadable),
		Cause:             optional(s.Cause),
		Order:             list(s.Order),
		Stages:            [][]string{},
		Services:          []ServiceDocument{},
		Stateful:          []StatefulEntry{},
	}
	for _, stage := range s.Stages {
		doc.Stages = append(doc.Stages, list(stage))
	}
	if s.CurrentUnknown {
		value := unknown
		doc.CurrentRelease = &value
	}
	if s.Status != StatusUnobserved && s.Status != StatusOffline {
		first, only, interrupted := s.First, s.RecordOnly, s.Interrupted
		doc.FirstDeployment, doc.RecordOnly, doc.Interrupted = &first, &only, &interrupted
	}
	for _, step := range s.Steps {
		doc.Services = append(doc.Services, ServiceDocument{
			Name:           step.Service,
			Action:         step.Action,
			ReasonCode:     step.Why,
			Reason:         step.Reason,
			Replacement:    optional(step.Replacement),
			Place:          number(step.Place),
			Stage:          number(step.Stage),
			Image:          optional(step.Image),
			DefinitionHash: optional(step.Hash),
			Needs:          list(step.Needs),
			Changes:        list(step.Changes),
			Leftovers:      step.Leftovers,
			HeldBy:         optional(step.HeldBy),
			Definition:     step.Definition,
		})
	}
	for _, stateful := range s.Stateful {
		entry := StatefulEntry{
			Name:       stateful.Name,
			Action:     stateful.Action,
			ReasonCode: stateful.Why,
			Reason:     stateful.Reason,
			Planned:    stateful.Compared,
			Left:       stateful.Left,
			NotApplied: list(stateful.Differs),
			Volumes:    []VolumeEntry{},
			Needs:      list(stateful.Needs),
			Leftovers:  stateful.Leftovers,
		}
		if stateful.Container != nil {
			entry.Image, entry.DefinitionHash = optional(stateful.Image), optional(stateful.Container.Hash)
		}
		if stateful.RecordOnly {
			entry.Image = optional(stateful.Image)
		}
		for _, volume := range stateful.Volumes {
			entry.Volumes = append(entry.Volumes, VolumeEntry(volume))
		}
		doc.Stateful = append(doc.Stateful, entry)
	}
	return doc
}
