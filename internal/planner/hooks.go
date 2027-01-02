package planner

import (
	"slices"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/inventory"
)

// inRelease is the value of the key in of a hook entry that runs in a
// container of the new release (docs/spec/13-hooks.md, HKS-002).
const inRelease = "release"

// HookPoint is one hook point that has entries and would run.
type HookPoint struct {
	// Point is the name of the hook point.
	Point string
	// Entries holds its entries in the order of the configuration.
	Entries []HookEntry
}

// HookEntry is one hook entry in a plan (docs/spec/13-hooks.md, HKS-008).
// It names secrets and never holds a value.
type HookEntry struct {
	// Entry identifies the entry: its name, or its hook point with its
	// place in the list counted from 1.
	Entry string
	// In is the place where the entry runs: local or release.
	In string
	// Service and Server name the base service of an entry that runs in
	// the new release and the targeted server on which it runs (HKS-010).
	// Both are empty for a local entry, and Server also where no targeted
	// server holds the service.
	Service string
	Server  string
	// Secrets holds the names of all secrets that the entry receives, and
	// FromService those among them that its base service receives, each in
	// ascending order.
	Secrets     []string
	FromService []string
	// Recorded is what the targeted servers record of a pre-switch entry
	// for the release. It is empty for an entry of another hook point and
	// in a plan that reads no gate.
	Recorded Recorded
}

// Recorded is the recorded state of a pre-switch entry for a release, over
// all targeted servers (docs/spec/13-hooks.md, HKS-015).
type Recorded string

// The recorded states. An entry that is recorded as completed does not run
// again for the release, and while the outcome of one is unknown, the
// deployment is refused.
const (
	RecordedNot       Recorded = "not_run"
	RecordedCompleted Recorded = "completed"
	RecordedFailed    Recorded = "failed"
	RecordedUnknown   Recorded = "unknown"
)

// Runs reports whether a deployment runs an entry with the state.
func (r Recorded) Runs() bool { return r == RecordedNot || r == RecordedFailed }

// Record states in the plan what the targeted servers record of every
// pre-switch entry for the release of the plan.
func (p *Plan) Record(recorded func(entry string) Recorded) {
	for _, hook := range p.Hooks {
		if hook.Point != "pre-switch" {
			continue
		}
		for i, entry := range hook.Entries {
			hook.Entries[i].Recorded = recorded(entry.Entry)
		}
	}
}

// hooksOf returns the hook points among points that have entries, each
// with its entries and the secrets that they receive on the servers of
// the scope.
func hooksOf(effective *config.Effective, inv *inventory.Inventory, scope inventory.Scope, points []string) []HookPoint {
	var hooks []HookPoint
	for _, point := range points {
		list := child(child(effective.Document, "hooks"), point)
		if list == nil || len(list.Items) == 0 {
			continue
		}
		hook := HookPoint{Point: point}
		for i, item := range list.Items {
			entry := HookEntry{Entry: text(item, "name"), In: text(item, "in")}
			if entry.Entry == "" {
				entry.Entry = point + "[" + strconv.Itoa(i+1) + "]"
			}
			if entry.In == "" {
				entry.In = "local"
			}
			if secrets := child(item, "secrets"); secrets != nil {
				for _, secret := range secrets.Items {
					entry.Secrets = append(entry.Secrets, secret.Text)
				}
			}
			if entry.In == inRelease {
				entry.Service, entry.Server = base(inv, scope, text(item, "service"))
				entry.FromService = definition.Given(effective, inv, entry.Service, entry.Server)
				entry.Secrets = append(entry.Secrets, entry.FromService...)
			}
			slices.Sort(entry.Secrets)
			entry.Secrets = slices.Compact(entry.Secrets)
			hook.Entries = append(hook.Entries, entry)
		}
		hooks = append(hooks, hook)
	}
	return hooks
}

// base returns the base service of an entry that runs in the new release,
// which without a name is the only application service, and the first
// targeted server that holds it (docs/spec/13-hooks.md, HKS-010). A
// service that the operation does not select is a base service too.
func base(inv *inventory.Inventory, scope inventory.Scope, service string) (name, server string) {
	for _, declared := range inv.Services {
		if declared.Stateful || (service != "" && declared.Name != service) {
			continue
		}
		for _, target := range scope.Servers {
			if slices.Contains(declared.Servers, target.Name) {
				return declared.Name, target.Name
			}
		}
		return declared.Name, ""
	}
	return service, ""
}

// line returns the line of an entry in the text of a plan.
func (e HookEntry) line(point string) string {
	where := "on the operator machine"
	if e.In == inRelease {
		where = "in a container of " + e.Service + " of the new release"
		if e.Server != "" {
			where += " on " + e.Server
		}
	}
	secrets := "no secrets"
	if len(e.Secrets) > 0 {
		secrets = "secrets " + strings.Join(e.Secrets, ", ")
	}
	if len(e.FromService) > 0 {
		secrets += " (from " + e.Service + ": " + strings.Join(e.FromService, ", ") + ")"
	}
	line := point + ": " + e.Entry + " " + where + "; " + secrets
	switch e.Recorded {
	case RecordedNot:
		line += "; no run is recorded for the release, so it runs"
	case RecordedCompleted:
		line += "; recorded as completed for the release, so it does not run again"
	case RecordedFailed:
		line += "; recorded as failed for the release, so it runs again"
	case RecordedUnknown:
		line += "; its outcome is unknown, so the deployment is refused"
	}
	return line
}

// hookLines returns the lines of the hook entries in the text of a plan.
func hookLines(hooks []HookPoint) []string {
	var lines []string
	for _, hook := range hooks {
		for _, entry := range hook.Entries {
			lines = append(lines, entry.line(hook.Point))
		}
	}
	return lines
}
