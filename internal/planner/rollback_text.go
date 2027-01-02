package planner

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// Again returns the command that runs the rollback again, with the
// identifier of its target and the limits of the command line. Wherever
// starshift proposes to run a rollback again, it prints this form: only
// it has the same effect however often it runs, because without an
// identifier the target is relative to the current release (REL-038).
func (r *Rollback) Again() string {
	return r.request.Command(r.Target.Release)
}

// Refused reports whether a check of the rollback failed on a server
// (REL-039). Such a rollback changes nothing on any server.
func (r *Rollback) Refused() bool {
	return len(r.Refusals) > 0
}

// source returns the records that the rollback restores from on a
// server, in one line, or the empty text for a server without one.
func (r *Rollback) source(server string) string {
	for _, source := range r.Sources {
		if source.Server != server {
			continue
		}
		var parts []string
		for _, record := range source.Records {
			scope := "scope all"
			if !record.All {
				scope = "limited to " + orNone(record.Scope)
			}
			parts = append(parts, fmt.Sprintf("%s from record %d (%s, %s, created %s)",
				strings.Join(record.Restores, ", "), record.Seq, record.Kind, scope, record.Created.UTC().Format(time.RFC3339)))
		}
		return strings.Join(parts, "; ")
	}
	return ""
}

// Text returns the plan of the rollback as the text that a command shows
// before it asks (REL-038). The text has several lines and ends with a
// line feed. It states the target with its identifier, the checks that
// precede every change, what is restored on every server and from which
// record, and that data and stateful services are not rolled back
// (REL-040). It holds what the JSON form holds.
func (r *Rollback) Text() string {
	p := r.Plan
	var b strings.Builder
	line := func(format string, values ...any) {
		fmt.Fprintf(&b, format+"\n", values...)
	}
	kind := "Plan of the rollback"
	if p.Mode == ModeRollbackDryRun {
		kind = "Plan of the rollback (dry run, nothing is changed)"
	}
	line("%s: project %s, environment %s", kind, p.Project, p.Environment)
	line("Target: release %s (%s)", r.Target.Release, r.Target.Reason)
	if r.Target.Version != "" {
		line("Version: %s", r.Target.Version)
		line("Manifest hash: %s", r.Target.ManifestHash)
	} else {
		line("Version: not known, because no targeted server holds a succeeded record of the release")
	}
	line("To run this rollback again: %s", r.Again())
	if p.Options.LimitedToServices {
		line("Services: %s (limited with --services; every other service keeps its container)", strings.Join(r.request.Services, ", "))
	} else {
		line("Services: every application service that the record of the release holds on a server")
	}
	var shown []string
	for _, server := range p.Servers {
		shown = append(shown, server.Shown.String())
	}
	line("Servers: %s", strings.Join(shown, ", "))
	if p.Options.LimitedToServers {
		line("Not targeted: %s (limited with --servers; neither contacted nor changed)", orNone(p.Outside))
	}
	line("Order of the servers: %s", strings.Join(p.Rollout, ", "))
	p.batchText(line)

	for _, server := range p.Servers {
		line("")
		switch {
		case server.Status == StatusRefused:
			line("%s: refused; nothing is changed on any server", server.Name)
			line("     %s", server.Cause)
		case server.Status == StatusUnchanged && server.Cause != "":
			line("%s: %s; %s", server.Name, server.summary(p.Decision.Release), server.Cause)
		default:
			line("%s: %s", server.Name, server.summary(p.Decision.Release))
		}
		if source := r.source(server.Name); source != "" {
			line("     source: %s", source)
		}
		p.stepsText(line, server)
	}

	line("")
	line("Checks before anything changes:")
	for _, check := range r.Checks {
		line("  - %s", check.Condition)
		// The servers with the same result stand in one line.
		var texts []string
		servers := map[string][]string{}
		for _, result := range check.Results {
			text := strings.ReplaceAll(result.Result, "_", " ")
			if result.Detail != "" {
				text += ": " + result.Detail
			}
			if _, seen := servers[text]; !seen {
				texts = append(texts, text)
			}
			servers[text] = append(servers[text], result.Server)
		}
		for _, text := range texts {
			line("      %s: %s", strings.Join(servers[text], ", "), text)
		}
	}
	line("")
	switch {
	case r.Refused():
		line("The rollback is refused: a check failed. Nothing is changed on any server.")
		line("")
	case p.Unchanged():
		line("Nothing needs to change.")
		line("")
	}
	impact := r.Impact()
	line("Impact:")
	for _, text := range impact.Lines[2:] {
		line("  %s", text)
	}
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		line("")
		line("%s:", title)
		for _, text := range lines {
			line("  - %s", text)
		}
	}
	var warnings, notes, safety, later []string
	for _, warning := range p.Warnings {
		warnings = append(warnings, warning.Message)
	}
	for _, note := range p.Notes {
		notes = append(notes, note.Text)
	}
	for _, entry := range p.Safety {
		exceptions := "default safety settings"
		if len(entry.Exceptions) > 0 {
			exceptions = strings.Join(entry.Exceptions, "; ")
		}
		safety = append(safety, entry.Service+": "+exceptions)
	}
	for _, entry := range p.NotPlanned {
		later = append(later, entry.Feature+" ("+entry.Milestone+"): "+entry.Detail)
	}
	section("Never restored or changed by a rollback", r.NotRestored)
	section("Warnings", warnings)
	section("Notices", notes)
	section("Safety exceptions", safety)
	section("Hook entries at the hook points that would run", hookLines(p.Hooks))
	section("Not planned yet", later)
	return b.String()
}

// Impact returns the impact of the rollback for its confirmation
// (docs/spec/15-cli-and-output.md, CLI-014): the target with its
// identifier, what will be removed, interrupted and restored, what is
// kept, and that data and stateful services are not rolled back. A
// rollback always needs its confirmation (REL-038).
func (r *Rollback) Impact() Impact {
	p := r.Plan
	impact := Impact{Needed: true}
	var servers, restored []string
	for _, server := range p.Servers {
		servers = append(servers, server.Name)
		for _, step := range server.Steps {
			switch {
			case step.Action == ActionRemove:
				impact.removed = append(impact.removed, step.Service+" on "+server.Name)
			case step.Action == ActionReplace && step.Replacement == state.ModeStopFirst:
				impact.interrupted = append(impact.interrupted, step.Service+" on "+server.Name)
			}
			if step.Action == ActionCreate || step.Action == ActionReplace {
				restored = append(restored, step.Service+" on "+server.Name)
			}
		}
	}
	version := ""
	if r.Target.Version != "" {
		version = ", version " + r.Target.Version
	}
	impact.Lines = []string{
		"Project " + p.Project + ", environment " + p.Environment + ", rollback to release " + r.Target.Release + version,
		"Servers: " + strings.Join(servers, ", "),
		"Created or replaced from the record of release " + r.Target.Release + ": " + orNone(restored),
		"Removed: " + orNone(impact.removed),
		"Interrupted by a stop-first replacement: " + orNone(impact.interrupted),
		"Kept: every volume, every stateful service, and the container of every service that is unchanged or not selected",
		"Not rolled back: data in volumes, databases and external systems, database schemas, and stateful services",
	}
	impact.Question = "Roll back to release " + r.Target.Release + "?"
	if len(impact.removed) > 0 {
		impact.Question = "Roll back to release " + r.Target.Release + " and remove these services?"
	}
	return impact
}

// changing reports whether an action changes something on a server.
func changing(action Action) bool {
	switch action {
	case ActionCreate, ActionReplace, ActionRoutes, ActionRecord, ActionRemove:
		return true
	default:
		return false
	}
}

// RollbackConfirmed checks the plan of a rollback that was computed under
// the lock against the plan that was shown before the confirmation
// (REL-038). It returns an *exit.StructuredError with the class refused
// when the computed plan has another target, finds another current
// release on a server, holds a change that the shown plan did not hold,
// or restores another image or definition; the error prints the
// difference. Nothing was changed then.
func RollbackConfirmed(shown, computed *Rollback) error {
	var beyond []string
	if shown.Target.Release != computed.Target.Release {
		beyond = append(beyond, "the target "+computed.Target.Release+" in place of "+shown.Target.Release)
	}
	before := map[string]Server{}
	for _, server := range shown.Plan.Servers {
		before[server.Name] = server
	}
	for _, server := range computed.Plan.Servers {
		earlier, known := before[server.Name]
		if known && (earlier.Current != server.Current || earlier.CurrentUnknown != server.CurrentUnknown) {
			// Another operation completed on the server since the plan was
			// shown.
			beyond = append(beyond, "another current release on "+server.Name)
		}
		if server.Status == StatusRollout && (!known || earlier.Status != StatusRollout) {
			beyond = append(beyond, "a record of the rollback on "+server.Name)
		}
		for _, step := range server.Steps {
			if !changing(step.Action) {
				continue
			}
			at := slices.IndexFunc(earlier.Steps, func(other Step) bool { return other.Service == step.Service })
			switch {
			case at < 0 || !changing(earlier.Steps[at].Action):
				beyond = append(beyond, "the action "+string(step.Action)+" for "+step.Service+" on "+server.Name)
			case earlier.Steps[at].Action != step.Action:
				beyond = append(beyond, "the action "+string(step.Action)+" in place of "+string(earlier.Steps[at].Action)+" for "+step.Service+" on "+server.Name)
			case earlier.Steps[at].Image != step.Image:
				beyond = append(beyond, "another image for "+step.Service+" on "+server.Name)
			case earlier.Steps[at].Hash != step.Hash:
				beyond = append(beyond, "another definition for "+step.Service+" on "+server.Name)
			}
		}
		for _, entry := range server.Stateful {
			at := slices.IndexFunc(earlier.Stateful, func(other Stateful) bool { return other.Name == entry.Name })
			if entry.changes() && (at < 0 || !earlier.Stateful[at].changes() || earlier.Stateful[at].Action != entry.Action) {
				beyond = append(beyond, "a change of the stateful service "+entry.Name+" on "+server.Name+": "+entry.words())
			}
		}
	}
	if len(beyond) == 0 {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotConfirmed,
		Message:  "the plan of the rollback holds what was not shown: " + strings.Join(beyond, "; "),
		Scope:    exit.Scope{Release: computed.Target.Release, Phase: "preflight"},
		Cause:    "the servers changed between the plan that was shown and the plan that was computed under the lock",
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "read the plan and run the rollback again", Command: computed.Again()}},
	}
}

// RollbackDocument is the plan of a rollback as a JSON document writes
// it: the members of the plan of a deployment, and the member rollback
// with what only a rollback states. It follows the conventions of
// Document.
type RollbackDocument struct {
	Document
	// Rollback holds the target, the sources, the checks and what is not
	// restored.
	Rollback RollbackSection `json:"rollback"`
}

// RollbackSection is what the plan of a rollback states beside the
// members of the plan of a deployment.
type RollbackSection struct {
	// Target is the release that the rollback returns to.
	Target TargetDocument `json:"target"`
	// Again is the command that runs the rollback again.
	Again string `json:"again"`
	// Refused states that a check failed: the rollback changes nothing.
	Refused bool `json:"refused"`
	// Sources names the records that the rollback restores from, per
	// server, and Checks the checks that precede every change.
	Sources []SourceDocument `json:"sources"`
	Checks  []CheckDocument  `json:"checks"`
	// NotRestored states what a rollback never restores or changes.
	NotRestored []string `json:"not_restored"`
}

// TargetDocument is the target of a rollback in its JSON form.
type TargetDocument struct {
	Release string `json:"release"`
	// Version and ManifestHash are null while no targeted server holds a
	// record of the release.
	Version      *string `json:"version"`
	ManifestHash *string `json:"manifest_hash"`
	// Named states that the command line names the release.
	Named      bool   `json:"named"`
	ReasonCode string `json:"reason_code"`
	Reason     string `json:"reason"`
}

// SourceDocument names the records that a rollback restores from on one
// server, in the JSON form of a plan.
type SourceDocument struct {
	Server  string                 `json:"server"`
	Records []SourceRecordDocument `json:"records"`
}

// SourceRecordDocument is one record that a rollback restores from, in
// the JSON form of a plan.
type SourceRecordDocument struct {
	Seq  uint64 `json:"seq"`
	Kind string `json:"kind"`
	// All states that the record has the scope all, and Scope holds the
	// services of a record that is limited to services.
	All   bool     `json:"all"`
	Scope []string `json:"scope"`
	// CreatedAt is the time of the creation of the record, in UTC.
	CreatedAt string `json:"created_at"`
	// Services names the services that are restored from the record.
	Services []string `json:"services"`
}

// CheckDocument is one check of a rollback in the JSON form of a plan.
type CheckDocument struct {
	Name      string                `json:"name"`
	Condition string                `json:"condition"`
	Results   []CheckResultDocument `json:"results"`
}

// CheckResultDocument is the result of a check on one server: passed,
// failed, pending or not_made.
type CheckResultDocument struct {
	Server string  `json:"server"`
	Result string  `json:"result"`
	Detail *string `json:"detail"`
}

// Section returns what the plan of a rollback states beside the members
// of the plan of a deployment, in its JSON form.
func (r *Rollback) Section() RollbackSection {
	section := RollbackSection{
		Target: TargetDocument{
			Release:      r.Target.Release,
			Version:      optional(r.Target.Version),
			ManifestHash: optional(r.Target.ManifestHash),
			Named:        r.Target.Named,
			ReasonCode:   r.Target.Rule,
			Reason:       r.Target.Reason,
		},
		Again:       r.Again(),
		Refused:     r.Refused(),
		Sources:     []SourceDocument{},
		Checks:      []CheckDocument{},
		NotRestored: list(r.NotRestored),
	}
	for _, source := range r.Sources {
		doc := SourceDocument{Server: source.Server, Records: []SourceRecordDocument{}}
		for _, record := range source.Records {
			doc.Records = append(doc.Records, SourceRecordDocument{
				Seq:       record.Seq,
				Kind:      record.Kind,
				All:       record.All,
				Scope:     list(record.Scope),
				CreatedAt: record.Created.UTC().Format(time.RFC3339),
				Services:  list(record.Restores),
			})
		}
		section.Sources = append(section.Sources, doc)
	}
	for _, check := range r.Checks {
		doc := CheckDocument{Name: check.Name, Condition: check.Condition, Results: []CheckResultDocument{}}
		for _, result := range check.Results {
			doc.Results = append(doc.Results, CheckResultDocument{Server: result.Server, Result: result.Result, Detail: optional(result.Detail)})
		}
		section.Checks = append(section.Checks, doc)
	}
	return section
}

// Document returns the plan of the rollback in its JSON form. The kind of
// its release is restored, and its confirmation holds the impact of the
// rollback.
func (r *Rollback) Document() RollbackDocument {
	doc := r.Plan.Document()
	impact := r.Impact()
	doc.Release.Kind = "restored"
	doc.Confirmation = ConfirmationDocument{Needed: impact.Needed, Impact: list(impact.Lines)}
	return RollbackDocument{Document: doc, Rollback: r.Section()}
}
