package planner

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// hookPoints returns the hook points of a deployment of an existing
// version, in the order in which they can occur. The hook points of a
// build do not run for such a deployment.
func hookPoints() []string {
	return []string{"pre-deploy", "pre-switch", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally"}
}

// unchangedHookPoints names those among them, and among the hook points of
// a rollback, that run when the plan changes nothing on any targeted
// server (docs/spec/13-hooks.md, HKS-004).
func unchangedHookPoints() []string {
	return []string{"post-deploy", "on-failure", "finally"}
}

// entriesOf returns the number of entries of a hook point.
func entriesOf(document *config.Node, point string) int {
	list := child(child(document, "hooks"), point)
	if list == nil {
		return 0
	}
	return len(list.Items)
}

// unbuilt returns what no plan plans yet, each with the milestone that
// builds it and with what a plan does in its place.
func unbuilt() []Unbuilt {
	return []Unbuilt{
		{
			Feature: "parts of routes and of the ingress", Milestone: "M6",
			Detail: "a service with routes is planned where its routes use host names, path prefixes, the TLS modes off, internal and auto, the access log and the timeouts towards the service, with either replacement mode, and a route that a release no longer names is withdrawn; a service whose routes need more and a stateful service with a route are not planned",
		},
		{
			Feature: "secret files of a stateful service", Milestone: "M8",
			Detail: "a secret in the environment of a service, or in the list secrets of an application service, is named in its definition, and the command resolves and delivers it; the secret files of a stateful service, and those of a service with a read-only root filesystem, are not planned",
		},
		{
			Feature: "stateful services", Milestone: "Release 1",
			Detail: "a stateful service that a server lacks is created where the command gave its image by its digest, and every other one is left as it is; no update is planned, and no other server of the inventory is checked for a second instance of a service that is created",
		},
		{
			Feature: "hooks", Milestone: "M9",
			Detail: "the entries are listed with the names of their secrets; pre-switch entries with in: release do not run yet",
		},
		{
			Feature: "builds", Milestone: "M10",
			Detail: "a deployment without --version builds, checks and publishes the project image before the plan is made, and the plan holds its release digest; an offline plan without --version is refused, and an image that a service builds with a key build of its own is not planned",
		},
		{
			Feature: "removal of services that are no longer declared", Milestone: "Release 1",
			Detail: "the plan shows the action remove from the records of a server and asks for its confirmation; whether the service still has a container is not observed, and the run of a server does not carry out a removal",
		},
		{
			Feature: "parallel replacement of the services of one server", Milestone: "Release 1",
			Detail: "with deploy.parallel_services the plan shows the stages; the run of a server handles the services one after another",
		},
		{
			Feature: "check of needed services that a run does not replace", Milestone: "Release 1",
			Detail: "a needed service that is not selected, is stopped on purpose or is stateful is not checked for readiness; only a stateful service that is stated as left holds services back",
		},
		{
			Feature: "further content of the observed dry run", Milestone: "Release 1",
			Detail: "the findings of the server checks, the holder of a lock and the records that retention would delete are not part of the plan",
		},
	}
}

// remarks adds to a plan what it states beside the actions: warnings,
// notices, the safety exceptions, the hook points and what is not planned
// yet.
func (d *Draft) remarks(plan *Plan) {
	r := d.request
	if len(plan.Decision.Unread) > 0 {
		plan.Warnings = append(plan.Warnings, Warning{
			Condition: warnNotDecided,
			Message:   "the release was decided without " + strings.Join(plan.Decision.Unread, ", ") + ", which could not be observed; it can differ once every server is read",
		})
	}
	for _, s := range d.sites {
		name := s.server.Name
		if r.Mode != ModeOffline && !s.observed {
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnNotObserved, Server: name,
				Message: name + " could not be observed (" + orUnknown(s.obs.Cause) + "); the plan states nothing about it",
			})
		}
		for _, file := range s.obs.Records.Unreadable {
			message := "the release record " + file + " of " + name + " cannot be read and is not counted"
			if s.obs.Records.CurrentUnknown {
				message += "; the current release of the server is not known"
			}
			plan.Warnings = append(plan.Warnings, Warning{Condition: warnUnreadable, Server: name, Message: message})
		}
		for _, service := range s.undescribed {
			if !s.observed {
				continue
			}
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnUndescribed, Server: name, Service: service,
				Message: service + " on " + name + " is not selected, and no record of the server describes its container; the record of this run does not describe it either",
			})
		}
		for _, service := range s.disabled {
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnDisabledKept, Server: name, Service: service,
				Message: service + " is disabled in the environment, and the records of " + name + " name it; a deployment leaves it as it is, and starshift remove --services " + service + " removes it",
			})
		}
		for _, member := range s.members {
			if len(member.Withheld) == 0 || !replaces(plan, name, member.Name) {
				continue
			}
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnNoReturn, Server: name, Service: member.Name,
				Message: member.Name + " on " + name + ": a failed stop-first replacement does not start the former definition again, because it names " + secretWords(member.Withheld) +
					", which the configuration no longer gives to the service there; the service then stays without a container",
			})
		}
	}
	if entries := entriesOf(r.Effective.Document, "pre-switch"); r.Options.LimitedToServers && entries > 0 {
		plan.Warnings = append(plan.Warnings, Warning{
			Condition: warnPreSwitch,
			Message:   "the run targets a subset of the servers; pre-switch entries that completed in a run on other servers only may run a second time, and the records of the entries on servers that this run does not target are not updated",
		})
	}
	points := hookPoints()
	if plan.Unchanged() {
		points = unchangedHookPoints()
	}
	plan.Hooks = hooksOf(r.Effective, r.Inventory, r.Scope, points)
	plan.NotPlanned = unbuilt()
	for _, server := range plan.Servers {
		plan.Notes = append(plan.Notes, emptyVolumes(server.Name, server.Stateful)...)
	}

	// The notices and the safety exceptions of each selected service, from
	// its definition on the first server that holds it.
	seen := map[string]bool{}
	for _, s := range d.sites {
		for _, member := range s.members {
			if member.NotSelected || seen[member.Name] {
				continue
			}
			seen[member.Name] = true
			plan.Notes = append(plan.Notes, d.notes(plan, member)...)
			plan.Safety = append(plan.Safety, Safety{Service: member.Name, Exceptions: d.exceptions(member)})
		}
	}
	order := func(name string) int {
		return slices.IndexFunc(r.Inventory.Services, func(service inventory.Service) bool { return service.Name == name })
	}
	slices.SortStableFunc(plan.Notes, func(a, b Note) int { return order(a.Service) - order(b.Service) })
	slices.SortStableFunc(plan.Safety, func(a, b Safety) int { return order(a.Service) - order(b.Service) })
}

// replaces reports whether a plan replaces a service stop-first on a
// server.
func replaces(plan *Plan, server, service string) bool {
	for _, held := range plan.Servers {
		for _, step := range held.Steps {
			if held.Name == server && step.Service == service && step.Action == ActionReplace && step.Replacement == state.ModeStopFirst {
				return true
			}
		}
	}
	return false
}

// secretWords names secrets in words: "the secret a" or "the secrets a,
// b".
func secretWords(names []string) string {
	if len(names) == 1 {
		return "the secret " + names[0]
	}
	return "the secrets " + strings.Join(names, ", ")
}

// VolumePaths returns a warning for each volume path that the image of a
// service declares and that no mount of its definition covers
// (docs/spec/09-stateful-services-and-storage.md, DAT-029): the engine
// attaches an anonymous volume there, which belongs to the container and is
// removed with it. declared holds the paths that the image declares, as
// the server states them. A mount covers a path only when its target equals
// it. A command adds the warnings to its plan once the server holds the
// image.
func VolumePaths(server string, member Member, declared []string) []Warning {
	targets := make([]string, 0, len(member.Container.Definition.Mounts))
	for _, mount := range member.Container.Definition.Mounts {
		targets = append(targets, mount.Target)
	}
	var warnings []Warning
	for _, target := range UncoveredPaths(targets, declared) {
		warnings = append(warnings, Warning{
			Condition: warnVolumePath, Server: server, Service: member.Name,
			Message: "the image of " + member.Name + " declares the volume path " + strconv.Quote(target) + ", which no entry under volumes covers: data that is written there is deleted with every replacement of the container",
		})
	}
	return warnings
}

// UncoveredPaths returns each volume path that an image declares and that
// none of the given targets of mounts equals after normalisation, in the
// order of declared and once (docs/spec/09-stateful-services-and-storage.md,
// DAT-030). A mount above or below a path does not cover it.
func UncoveredPaths(targets, declared []string) []string {
	var uncovered []string
	for _, declaredPath := range declared {
		target := path.Clean(declaredPath)
		if slices.Contains(uncovered, target) || slices.ContainsFunc(targets, func(t string) bool { return path.Clean(t) == target }) {
			continue
		}
		uncovered = append(uncovered, target)
	}
	return uncovered
}

// notes returns the notices of one selected service: what its
// replacement interrupts (REL-015, REL-016, SVC-024) and what its restart
// policy means (SVC-029). A notice about a replacement is given for a
// service that the plan replaces on a server, and in an offline plan for
// every service.
func (d *Draft) notes(plan *Plan, member Member) []Note {
	name := member.Name
	replaced := d.request.Mode == ModeOffline
	for _, server := range plan.Servers {
		for _, step := range server.Steps {
			if step.Service == name && step.Action == ActionReplace {
				replaced = true
			}
		}
	}
	var notes []Note
	definition := member.Container.Definition
	switch {
	case !replaced:
	case member.Container.Mode == state.ModeStopFirst:
		notes = append(notes, Note{Kind: "interrupted", Service: name, Text: name + " is replaced stop-first (replacement: stop-first): the service is interrupted on a server from the stop of its former container until the new container is ready"})
		if writes(definition) {
			notes = append(notes, Note{Kind: "writes_storage", Service: name, Text: name + " mounts storage for writing: after a failed stop-first replacement the container of the previous release runs on whatever the new container has written; declare a service whose data an older version may be unable to read as stateful: true"})
		}
	default:
		notes = append(notes, Note{Kind: "runs_twice", Service: name, Text: name + " has no route and is replaced with overlap: two containers of it run on a server from the start of the new one until the former one has stopped; set replacement: stop-first for a service that must never run twice"})
	}
	switch definition.Restart.Policy {
	case "on-failure":
		notes = append(notes, Note{Kind: "restart_on_failure", Service: name, Text: name + " has the restart policy on-failure: it may not return after a reboot if its process exits with code 0 when it is stopped"})
	case "no":
		notes = append(notes, Note{Kind: "restart_no", Service: name, Text: name + " has the restart policy no: it does not return after a crash or a reboot"})
	}
	return notes
}

// writes reports whether a definition mounts a volume or a path of the
// server for writing.
func writes(d definition.Definition) bool {
	return slices.ContainsFunc(d.Mounts, func(mount definition.Mount) bool {
		return (mount.Type == definition.MountVolume || mount.Type == definition.MountBind) && !mount.ReadOnly
	})
}

// defaultPids is the highest number of processes that the default safety
// settings allow.
const defaultPids = 4096

// weaker returns one line for each exception of a definition to the
// default safety settings (SVC-043): every declared exception and every
// setting that is weaker than its default.
func weaker(d definition.Definition) []string {
	var lines []string
	for _, exception := range d.Safety.Exceptions {
		lines = append(lines, "exception: "+exception)
	}
	if !d.Safety.NoNewPrivileges {
		lines = append(lines, "no_new_privileges: false")
	}
	switch limit := d.Resources.PidsLimit; {
	case limit == 0:
		lines = append(lines, "pids_limit: unlimited")
	case limit > defaultPids:
		lines = append(lines, "pids_limit: "+strconv.FormatInt(limit, 10))
	}
	if !slices.Equal(d.Safety.CapDrop, []string{"ALL"}) {
		lines = append(lines, "cap_drop: ["+strings.Join(d.Safety.CapDrop, ", ")+"]")
	}
	for _, capability := range d.Safety.CapAdd {
		lines = append(lines, "cap_add: "+capability)
	}
	return lines
}

// exceptions returns the safety exceptions of a selected service. A line
// that the definition which the records of an observed server hold for
// the service does not have is marked as a change.
func (d *Draft) exceptions(member Member) []string {
	lines := weaker(member.Container.Definition)
	for i, line := range lines {
		for _, s := range d.sites {
			entry, _, found := describing(s.obs.Records, member.Name)
			if !s.observed || !found {
				continue
			}
			before, err := definition.Decode(entry.Definition)
			if err == nil && !slices.Contains(weaker(before), line) {
				lines[i] = line + " (change)"
				break
			}
		}
	}
	return lines
}

// Impact is the impact of a plan for the confirmation of a command
// (docs/spec/15-cli-and-output.md, CLI-014): what will be removed and
// interrupted, and what is kept.
type Impact struct {
	// Needed states that the plan needs a confirmation: it holds a remove
	// action (REL-013). A command asks also where the environment demands
	// a confirmation of every change.
	Needed bool
	// Lines holds the lines that state the impact, and Question the
	// question.
	Lines    []string
	Question string

	removed     []string
	interrupted []string
	noReturn    []string
}

// Impact returns the impact of the plan.
func (p *Plan) Impact() Impact {
	var impact Impact
	var servers []string
	for _, server := range p.Servers {
		servers = append(servers, server.Name)
		for _, step := range server.Steps {
			switch {
			case step.Action == ActionRemove:
				impact.removed = append(impact.removed, step.Service+" on "+server.Name)
			case step.Action == ActionReplace && step.Replacement == state.ModeStopFirst:
				impact.interrupted = append(impact.interrupted, step.Service+" on "+server.Name)
			}
		}
	}
	for _, warning := range p.Warnings {
		if warning.Condition == warnNoReturn {
			impact.noReturn = append(impact.noReturn, warning.Service+" on "+warning.Server)
		}
	}
	impact.Needed = len(impact.removed) > 0
	release := "release " + p.Decision.Release
	if p.Decision.Release == "" {
		release = "no release decided"
	}
	impact.Lines = []string{
		"Project " + p.Project + ", environment " + p.Environment + ", version " + p.Version + ", " + release,
		"Servers: " + strings.Join(servers, ", "),
		"Removed: " + orNone(impact.removed),
		"Interrupted by a stop-first replacement: " + orNone(impact.interrupted),
		"Kept: every volume, every stateful service, and the container of every service that is unchanged or not selected",
	}
	if len(impact.noReturn) > 0 {
		// The former definition names a secret that the configuration no
		// longer gives (REL-016, SCT-026).
		impact.Lines = append(impact.Lines, "Not returned to the former definition after a failed stop-first replacement: "+strings.Join(impact.noReturn, ", "))
	}
	impact.Question = "Deploy?"
	if impact.Needed {
		impact.Question = "Deploy and remove these services?"
	}
	return impact
}

// orNone returns a list in one line, or the word none.
func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

// Confirmed checks the plan that was computed under the lock against the
// plan that was shown before the confirmation (REL-013, CLI-014). It
// returns an *exit.StructuredError with the class refused when the
// computed plan removes or interrupts a service that the shown plan did
// not; the error prints the difference. Nothing was changed then.
func Confirmed(shown, computed *Plan) error {
	before, after := shown.Impact(), computed.Impact()
	var beyond []string
	for _, item := range after.removed {
		if !slices.Contains(before.removed, item) {
			beyond = append(beyond, "the removal of "+item)
		}
	}
	for _, item := range after.interrupted {
		if !slices.Contains(before.interrupted, item) {
			beyond = append(beyond, "the interruption of "+item)
		}
	}
	for _, item := range after.noReturn {
		if !slices.Contains(before.noReturn, item) {
			beyond = append(beyond, "the replacement of "+item+" without a return to its former definition")
		}
	}
	if len(beyond) == 0 {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotConfirmed,
		Message:  "the plan holds changes that were not confirmed: " + strings.Join(beyond, "; "),
		Scope:    exit.Scope{Release: computed.Decision.Release, Phase: "preflight"},
		Cause:    "the servers changed between the plan that was shown and the plan that was computed under the lock",
		Observed: "nothing was changed",
		Next:     []exit.Action{{Action: "read the plan and run the command again", Command: "starshift deploy"}},
	}
}
