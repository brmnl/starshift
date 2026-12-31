package planner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/duration"
)

// Text returns the plan as the text that a command shows before it asks
// (REL-013). The text has several lines and ends with a line feed. It
// holds what the JSON form holds.
func (p *Plan) Text() string {
	var b strings.Builder
	line := func(format string, values ...any) {
		fmt.Fprintf(&b, format+"\n", values...)
	}
	kind := "Plan of the deployment"
	switch p.Mode {
	case ModeDryRun:
		kind = "Plan of the deployment (dry run, nothing is changed)"
	case ModeOffline:
		kind = "Offline plan of the deployment (nothing is changed)"
	}
	line("%s: project %s, environment %s", kind, p.Project, p.Environment)
	if p.Mode == ModeOffline {
		line("No server was read, so this plan cannot show what will change.")
	}
	line("Version: %s", p.Version)
	switch {
	case p.Decision.Release == "":
		line("Release: decided when the servers are read")
	case p.Decision.Continued:
		line("Release: %s, the continuation of a release (%s)", p.Decision.Release, p.Decision.Reason)
	default:
		line("Release: %s, a new release (%s)", p.Decision.Release, p.Decision.Reason)
	}
	if p.ManifestHash != "" {
		line("Manifest hash: %s", p.ManifestHash)
	}
	if p.Options.Recreate || p.Decision.Recreate {
		line("Recreate: every selected service is replaced unless the release created its container")
	}
	services := orNone(p.Services)
	if p.Options.LimitedToServices {
		services += " (limited with --services; every other service keeps its container)"
	}
	line("Services: %s", services)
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
		line("%s: %s", server.Name, server.summary(p.Decision.Release))
		p.stepsText(line, server)
	}

	line("")
	if p.Unchanged() {
		line("Nothing needs to change.")
		line("")
	}
	impact := p.Impact()
	line("Impact:")
	for _, text := range impact.Lines[2:] {
		line("  %s", text)
	}
	if impact.Needed {
		line("  The removal needs a confirmation.")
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
	var warnings, notes, safety, hooks, later []string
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
	for _, hook := range p.Hooks {
		hooks = append(hooks, hook.Point+": "+counted(hook.Entries, "entry", "entries"))
	}
	for _, entry := range p.NotPlanned {
		later = append(later, entry.Feature+" ("+entry.Milestone+"): "+entry.Detail)
	}
	section("Warnings", warnings)
	section("Notices", notes)
	section("Safety exceptions", safety)
	section("Hook points with entries, which would run", hooks)
	section("Not planned yet", later)
	return b.String()
}

// counted returns a number with its noun in the singular or the plural.
func counted(number int, one, several string) string {
	if number == 1 {
		return "1 " + one
	}
	return strconv.Itoa(number) + " " + several
}

// batchText writes the batches of a plan.
func (p *Plan) batchText(line func(format string, values ...any)) {
	pause := "no pause between batches"
	if p.Batches.Pause > 0 {
		pause = "a pause of " + duration.Format(p.Batches.Pause) + " between batches"
	}
	services := "the services of a server one after another"
	if p.Batches.Parallel {
		services = "the services of a server at the same time, each after the services that it needs"
	}
	if len(p.Batches.List) == 0 {
		line("Batches: none, because the plan rolls out no server (deploy.batch_size: %s)", p.Batches.Configured)
		return
	}
	line("Batches: %s of up to %s each (deploy.batch_size: %s), %s, %s",
		counted(len(p.Batches.List), "batch", "batches"), counted(p.Batches.Size, "server", "servers"), p.Batches.Configured, pause, services)
	for number, batch := range p.Batches.List {
		line("  batch %d: %s", number+1, strings.Join(batch, ", "))
	}
}

// summary returns what a plan states for a server in one line.
func (s Server) summary(release string) string {
	current := "no current release"
	switch {
	case s.CurrentUnknown:
		current = "current release unknown"
	case s.Current != "" && s.Current == release:
		current = "current release " + s.Current + ", the release of the run"
	case s.Current != "":
		current = "current release " + s.Current
	}
	switch s.Status {
	case StatusUnobserved:
		return "not observed (" + orUnknown(s.Cause) + "); the plan states nothing about it"
	case StatusOffline:
		return "batch " + strconv.Itoa(s.Batch) + ", not read"
	case StatusUnchanged:
		return "unchanged, " + current + "; no record is written"
	}
	parts := []string{"batch " + strconv.Itoa(s.Batch)}
	if s.Status == StatusNotPlanned {
		parts = []string{"not planned"}
	}
	if s.First {
		parts = append(parts, "first deployment")
	}
	parts = append(parts, current)
	if s.Status == StatusNotPlanned {
		return strings.Join(parts, ", ") + "; a service of the server uses a feature that is not planned yet, so no run exists for it"
	}
	if s.Interrupted {
		parts = append(parts, "a run is open or was interrupted")
	}
	if s.RecordOnly {
		parts = append(parts, "only the record of the release is written")
	}
	return strings.Join(parts, ", ")
}

// stepsText writes the services of a server.
func (p *Plan) stepsText(line func(format string, values ...any), server Server) {
	width := 0
	for _, step := range server.Steps {
		width = max(width, len(step.Service))
	}
	for _, step := range server.Steps {
		place := "   -"
		if step.Place > 0 {
			place = fmt.Sprintf("%3d.", step.Place)
		}
		action := string(step.Action)
		if step.Replacement != "" && (step.Action == ActionReplace || step.Action == ActionCreate || step.Action == ActionUnknown) {
			action += " (" + step.Replacement + ")"
		}
		detail := step.Reason
		if step.Stage > 0 {
			detail += "; stage " + strconv.Itoa(step.Stage)
		}
		if len(step.Needs) > 0 {
			detail += "; needs " + strings.Join(step.Needs, ", ")
		}
		if step.Action != ActionUnchanged && step.Leftovers > 0 {
			detail += "; leftover containers that are removed first: " + strconv.Itoa(step.Leftovers)
		}
		line("%s %-*s  %s: %s", place, width, step.Service, action, detail)
		if step.Image != "" && (step.Action == ActionCreate || step.Action == ActionReplace || step.Action == ActionUnknown) {
			line("     %-*s  image %s", width, "", step.Image)
		}
		if len(step.Definition) > 0 {
			var indented bytes.Buffer
			if err := json.Indent(&indented, step.Definition, "       ", "  "); err == nil {
				line("     definition:")
				line("       %s", indented.String())
			}
		}
	}
	if len(server.Stages) > 1 || (len(server.Stages) == 1 && len(server.Stages[0]) > 1) {
		var stages []string
		for _, stage := range server.Stages {
			stages = append(stages, strings.Join(stage, " and "))
		}
		line("     stages of the parallel replacement: %s", strings.Join(stages, ", then "))
	}
	for _, stateful := range server.Stateful {
		state := "left as it is; stateful services are not planned yet"
		if stateful.Left {
			state = "left as it is after an update that was interrupted or has failed; the services that need it are held back"
		}
		line("     stateful service %s: %s", stateful.Name, state)
	}
}
