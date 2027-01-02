package planner

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// Uncounted is one file of the directory of the release records of a
// server whose name is that of a record and that is not counted as one:
// it cannot be parsed, or it has a later format than this version
// supports.
type Uncounted struct {
	// File is the path of the file, relative to the state directory.
	File string
	// Seq and Release are the sequence number and the release that the
	// name of the file states.
	Seq     uint64
	Release string
	// Later states that the file has a later format than this version of
	// starshift supports.
	Later bool
}

// Stored states what a command found when it looked for an image on a
// server.
type Stored struct {
	// Missing states that the server does not hold the image and that it
	// could not be pulled by its digest, and Cause why.
	Missing bool
	Cause   string
	// Absent states that the server does not hold the image and that
	// nothing has pulled it yet: the command pulls it by its digest in the
	// preflight phase, before any service is touched.
	Absent bool
}

// Past is what a rollback observed on one targeted server: every release
// record of the project and environment, and not only those down to the
// current release, because a rollback restores from an older record.
type Past struct {
	// Unobserved states that the server could not be observed, and Cause
	// why, in one sentence.
	Unobserved bool
	Cause      string
	// Records is what the release records state for a run: the newest
	// record and the current release.
	Records Records
	// History holds every release record that can be read.
	History []state.Release
	// Uncounted holds the files that are not counted as records.
	Uncounted []Uncounted
	// Images states, by the reference of an image, what the command found
	// when it looked for the image on the server. An image without an
	// entry was not looked for.
	Images map[string]Stored
	// Left names the stateful services of the server that a run leaves as
	// they are although they are not ready (REL-023).
	Left []string
	// Checked states that the command made the server checks and that the
	// server passed them (docs/spec/02-servers-and-ssh.md, HST-033 to
	// HST-037). A command that reaches a server refuses its work before
	// this plan where a check blocks.
	Checked bool
	// HooksRead states that the command read what the server records of
	// hook entries, and OpenHooks then describes the entries whose outcome
	// is not known (docs/spec/13-hooks.md, HKS-015). A rollback is refused
	// while there is one, whatever its release.
	HooksRead bool
	OpenHooks []string
}

// RollbackRequest is everything that the plan of a rollback is computed
// from (docs/spec/04-deployment-and-releases.md, REL-038). Every field is
// a plain value. The configuration gives the names of the project and the
// environment, the keys under deploy, the hooks, the declared secrets and
// the order of the services; the definitions of the services come from
// the release records and never from it (REL-040).
type RollbackRequest struct {
	// DryRun states that the plan is that of rollback --dry-run (REL-043).
	// A server that could not be observed is then shown as such, and the
	// other servers are planned.
	DryRun bool
	// Effective is the effective configuration of the environment, and
	// Inventory the inventory of that configuration.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the targeted servers in the order of the inventory.
	Servers []inventory.Server
	// Release is the release identifier that the command line names, or
	// empty: the target is then the previous release of the targeted
	// servers.
	Release string
	// Resolved is the target that an earlier plan of the same invocation
	// resolved, or empty. The target is resolved once: a plan that is
	// computed again under the lock names the same release.
	Resolved string
	// Services names the services that --services selects, each written in
	// full. Empty means every application service that the record of the
	// release holds. A name that the configuration does not declare is
	// accepted when a record of the release holds it.
	Services []string
	// LimitedToServers states that --servers was given.
	LimitedToServers bool
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift. Both go into the release
	// record of a run.
	Operator    string
	ToolVersion string
	// Accounts holds the effective account of each server by its name,
	// where it was resolved.
	Accounts map[string]string
	// Images holds what is known of the images that the records name, by
	// the reference of each. Whether an image declares a health check
	// decides the readiness check of a service without a route and
	// without health.command (docs/spec/08-services.md, SVC-015), and no
	// record holds it. For an image without an entry the check is that of
	// an image without a health check.
	Images map[string]definition.Image
	// Observed holds the observation of every targeted server by its
	// name.
	Observed map[string]Past
}

// limited reports whether the rollback is limited to services.
func (r RollbackRequest) limited() bool {
	return len(r.Services) > 0
}

// check checks a request, apart from what its observations hold.
func (r RollbackRequest) check() error {
	switch {
	case r.Effective == nil || r.Effective.Document == nil || r.Inventory == nil:
		return &InputError{Field: "configuration", Problem: "the effective configuration or the inventory is missing"}
	case r.Effective.Server != "":
		return &InputError{Field: "configuration", Problem: "the effective configuration is that of one server, not that of the environment"}
	case r.Inventory.Environment != r.Effective.Environment:
		return &InputError{Field: "configuration", Problem: "the inventory is not that of the effective configuration"}
	case len(r.Servers) == 0:
		return &InputError{Field: "servers", Problem: "no server is targeted"}
	case r.Release != "" && !state.ValidRelease(r.Release):
		return &InputError{Field: "release", Problem: "the release identifier has not its form"}
	case r.Resolved != "" && !state.ValidRelease(r.Resolved):
		return &InputError{Field: "resolved", Problem: "the release identifier has not its form"}
	case r.Release != "" && r.Resolved != "" && r.Release != r.Resolved:
		return &InputError{Field: "resolved", Problem: "the resolved target is not the release that the command line names"}
	}
	if project := text(r.Effective.Document, "project"); !state.ValidName(project) || !state.ValidName(r.Effective.Environment) {
		return &InputError{Field: "configuration", Problem: "the project or the environment has no valid name"}
	}
	for _, server := range r.Servers {
		if _, found := r.Inventory.Server(server.Name); !found {
			return &InputError{Field: "servers", Problem: "the inventory holds no server " + server.Name}
		}
		if _, given := r.Observed[server.Name]; !given {
			return &InputError{Field: "observed", Problem: "the observation of the targeted server " + server.Name + " is missing"}
		}
	}
	seen := map[string]bool{}
	for _, name := range r.Services {
		service, declared := r.Inventory.Service(name)
		switch {
		case !state.ValidName(name):
			return &InputError{Field: "services", Problem: "a selected service has no valid name"}
		case seen[name]:
			return &InputError{Field: "services", Problem: "the service " + name + " is selected twice"}
		case declared && service.Stateful:
			return &InputError{Field: "services", Problem: "the service " + name + " is stateful, and a rollback restores application services only"}
		}
		seen[name] = true
	}
	return nil
}

// Target is the release that a rollback returns to. It is resolved once
// and stated with its identifier in the plan and in the confirmation
// (REL-038).
type Target struct {
	// Release is the release identifier.
	Release string
	// Version and ManifestHash are those of the release, as its records
	// state them. Both are empty while no targeted server holds a record
	// of the release.
	Version      string
	ManifestHash string
	// Named states that the command line names the release.
	Named bool
	// Rule names the rule that gave the target, and Reason states it in
	// one sentence.
	Rule   string
	Reason string
}

// whyNotRolledBack is the code of the reason for which a rollback leaves
// a stateful service as it is.
const whyNotRolledBack = "not_rolled_back"

// The rules that give the target of a rollback.
const (
	targetNamed    = "named"
	targetPrevious = "previous_release"
	targetResolved = "resolved_before_the_lock"
)

// standing is the current and the previous release of one targeted
// server, for the choice of the target.
type standing struct {
	server string
	// releases holds the derived states of the server (REL-006).
	releases state.ServerReleases
	// unreadable names the records of the server that cannot be read.
	unreadable []string
}

// stands returns the current and the previous release of a server from
// what was observed on it.
func stands(server string, past Past) standing {
	var seqs []uint64
	var files []string
	for _, file := range past.Uncounted {
		seqs = append(seqs, file.Seq)
		files = append(files, file.File)
	}
	return standing{server: server, releases: state.DeriveServer(past.History, seqs), unreadable: files}
}

// choose returns the target of a rollback (REL-038): the release that the
// command line names, the target that an earlier plan of the invocation
// resolved, or the previous release of the targeted servers, which must
// be one release. The error is an *exit.StructuredError with the class
// refused: it lists the previous release of every server and asks for a
// release identifier.
func choose(named, resolved string, servers []standing) (Target, *exit.StructuredError) {
	switch {
	case named != "":
		return Target{Release: named, Named: true, Rule: targetNamed, Reason: "the command line names the release"}, nil
	case resolved != "":
		return Target{Release: resolved, Rule: targetResolved, Reason: "the previous release of the targeted servers, as it was resolved before the lock was taken"}, nil
	}
	var listed, unknown, files []string
	previous := map[string]bool{}
	without := 0
	for _, s := range servers {
		current := "no current release"
		if s.releases.Current != "" {
			current = "current release " + s.releases.Current
		}
		switch {
		case s.releases.PreviousUnknown:
			unknown = append(unknown, s.server)
			files = append(files, s.unreadable...)
			listed = append(listed, s.server+": unknown, because a record that is newer than its newest succeeded record cannot be read ("+strings.Join(s.unreadable, ", ")+")")
		case s.releases.Previous == "":
			without++
			listed = append(listed, s.server+": none, "+current)
		default:
			previous[s.releases.Previous] = true
			listed = append(listed, s.server+": "+s.releases.Previous+", "+current)
		}
	}
	// refused completes a refusal: it lists the previous release of every
	// server and asks for a release identifier.
	refused := func(refusal *exit.StructuredError) (Target, *exit.StructuredError) {
		refusal.Class = exit.Refused
		refusal.Scope = exit.Scope{Phase: "preflight"}
		refusal.Cause = "the previous release of each targeted server: " + strings.Join(listed, "; ")
		refusal.Observed = "nothing was changed"
		refusal.Next = append(refusal.Next,
			exit.Action{Action: "list the releases that the servers record", Command: "starshift releases"},
			exit.Action{Action: "name the release to return to", Command: "starshift rollback <release>"},
		)
		return Target{}, refusal
	}
	switch {
	case len(unknown) > 0:
		// The current release is unknown, so an older release is never
		// taken in its place (REL-006).
		return refused(&exit.StructuredError{
			Code:    exit.RollbackCurrentReleaseUnknown,
			Message: "the current release of " + strings.Join(unknown, ", ") + " is not known, because the release record " + strings.Join(files, ", ") + " cannot be read",
			Next:    []exit.Action{{Action: "a deployment that succeeds makes the current release known again; starshift prune deletes the record that cannot be read", Command: "starshift prune"}},
		})
	case len(previous) == 0:
		return refused(&exit.StructuredError{Code: exit.RollbackNoPreviousRelease, Message: "no targeted server has a previous release to return to"})
	case len(previous) > 1 || without > 0:
		return refused(&exit.StructuredError{Code: exit.RollbackPreviousReleasesDiffer, Message: "the previous releases of the targeted servers are not one release"})
	}
	for release := range previous {
		return Target{Release: release, Rule: targetPrevious, Reason: "the previous release of every targeted server"}, nil
	}
	return Target{}, nil
}

// Source names the records that a rollback restores from on one server
// (REL-038).
type Source struct {
	// Server is the name of the server.
	Server string
	// Records holds the records, the newest first. A rollback without
	// --services has one: the newest succeeded record of the release with
	// the scope all.
	Records []SourceRecord
}

// SourceRecord is one record that a rollback restores from.
type SourceRecord struct {
	// Seq is the sequence number of the record, and Kind its kind.
	Seq  uint64
	Kind string
	// All states that the record has the scope all, and Scope holds the
	// selected services of a record that is limited to services.
	All   bool
	Scope []string
	// Created is the time of the creation of the record.
	Created time.Time
	// Restores names the services that the rollback restores from the
	// record, in the order of the plan.
	Restores []string
}

// The results of a check of a rollback on one server.
const (
	// CheckPassed: the condition holds.
	CheckPassed = "passed"
	// CheckFailed: the condition does not hold, and the rollback is
	// refused.
	CheckFailed = "failed"
	// CheckNotMade: nothing verifies the condition yet, or the command did
	// not look. The detail states which.
	CheckNotMade = "not_made"
	// CheckPending: the command verifies the condition in the preflight
	// phase, after the plan was shown and before any service on any server
	// is touched: it pulls an image that a server does not hold, and it
	// resolves the secrets. A failure there refuses the rollback.
	CheckPending = "pending"
)

// The names of the checks of a rollback, in the order of the table of
// REL-039.
const (
	checkSource  = "source_record"
	checkImages  = "images"
	checkSecrets = "secrets"
	checkServer  = "server_checks"
	checkHooks   = "hook_outcomes"
	checkRoutes  = "route_host_names"
)

// Check is one condition that a rollback verifies on every targeted
// server before it changes anything (REL-039).
type Check struct {
	// Name is the stable name of the check, and Condition the condition
	// in one sentence.
	Name      string
	Condition string
	// Results holds the result on each targeted server that was observed,
	// in the order of the inventory.
	Results []CheckResult
}

// CheckResult is the result of one check on one server.
type CheckResult struct {
	// Server is the name of the server.
	Server string
	// Result is CheckPassed, CheckFailed or CheckNotMade, and Detail
	// states what was found, or is empty.
	Result string
	Detail string
}

// Rollback is the plan of a rollback (REL-038 to REL-040): the release to
// return to, the checks that precede every change, and what the
// operation restores on every targeted server.
type Rollback struct {
	// Plan states, in the form of the plan of a deployment, one action
	// for every application service that the rollback restores, the order
	// of the services, the batches of the servers, and what the run of
	// each server takes. Its warnings, notices, safety exceptions, hook
	// points and the list of what is not planned yet are those of the
	// rollback.
	Plan *Plan
	// Target is the release that the rollback returns to.
	Target Target
	// Sources names, for each targeted server that holds one, the records
	// that the rollback restores from, in the order of the inventory.
	Sources []Source
	// Checks holds the checks of REL-039 with their results.
	Checks []Check
	// Refusals holds one error for every check that failed on a server,
	// each with the class refused. A rollback with a refusal changes
	// nothing on any server.
	Refusals []*exit.StructuredError
	// NotRestored states what a rollback never restores or changes
	// (REL-040).
	NotRestored []string

	request RollbackRequest
}

// RollbackDraft is the plan of a rollback before the services were
// compared: the target, and what the run of every server that the
// rollback can restore takes. A command compares each selected member of
// each run with what the server holds and gives the results to Plan.
type RollbackDraft struct {
	// Target is the release that the rollback returns to.
	Target Target
	// Runs holds what the run of each server takes, in the order of the
	// inventory. A server on which a check failed, or on which the
	// selection restores nothing, has none.
	Runs []Run

	request RollbackRequest
	inner   *Draft
	parts   map[string]*restoring
}

// restoring is what a rollback restores on one server, with the results
// of the checks that the records decide.
type restoring struct {
	// version and manifest are those of the release, as the records of
	// the server state them.
	version  string
	manifest string
	// sources holds the records that the rollback restores from.
	sources []SourceRecord
	// refusals holds one error for every check that failed, and results
	// the result of each check that was decided, by its name.
	refusals []*exit.StructuredError
	results  map[string]CheckResult
	// warnings holds the warnings about the server.
	warnings []Warning
}

// result states the result of a check on the server. The first failure
// of a check stays.
func (p *restoring) result(check, result, detail string) {
	if p.results == nil {
		p.results = map[string]CheckResult{}
	}
	if p.results[check].Result != CheckFailed {
		p.results[check] = CheckResult{Result: result, Detail: detail}
	}
}

// failed reports whether a check failed on the server.
func (p *restoring) failed(check string) bool {
	return p.results[check].Result == CheckFailed
}

// refuse adds the refusal of a check on a server, for a service or for
// the server as a whole. The refusal states its code, its message, its
// cause and its next actions.
func (p *restoring) refuse(check, server, service, release string, refusal *exit.StructuredError) {
	p.result(check, CheckFailed, refusal.Message)
	refusal.Class = exit.Refused
	refusal.Scope = exit.Scope{Server: server, Service: service, Release: release, Phase: "preflight"}
	refusal.Observed = "nothing was changed on any server"
	p.refusals = append(p.refusals, refusal)
}

// succeededOf returns the succeeded records of a release, the newest
// first.
func succeededOf(history []state.Release, release string) []state.Release {
	var records []state.Release
	for _, record := range history {
		if record.Release == release && record.Status == state.StatusSucceeded {
			records = append(records, record)
		}
	}
	slices.SortFunc(records, func(a, b state.Release) int {
		switch {
		case a.Seq > b.Seq:
			return -1
		case a.Seq < b.Seq:
			return 1
		}
		return 0
	})
	return records
}

// covers reports whether the scope of a record holds a service.
func covers(record state.Release, service string) bool {
	_, held := record.Services[service]
	return held && (record.Scope.All || slices.Contains(record.Scope.Services, service))
}

// covered returns the services that the scopes of the records hold, in
// ascending order.
func covered(records []state.Release) []string {
	var names []string
	for _, record := range records {
		for name := range record.Services {
			if covers(record, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// releasesOf names the releases of the succeeded records of a server.
func releasesOf(history []state.Release) string {
	var names []string
	for _, record := range history {
		if record.Status == state.StatusSucceeded && !slices.Contains(names, record.Release) {
			names = append(names, record.Release)
		}
	}
	if len(names) == 0 {
		return "the server holds no succeeded record"
	}
	return "the server holds succeeded records of " + strings.Join(names, ", ")
}

// inOrder returns the names in the order in which a plan lists them: the
// services that the configuration declares in its order, then the others
// in the order of their names.
func inOrder(inv *inventory.Inventory, names []string) []string {
	place := func(name string) int {
		at := slices.IndexFunc(inv.Services, func(service inventory.Service) bool { return service.Name == name })
		if at < 0 {
			return len(inv.Services)
		}
		return at
	}
	ordered := slices.Clone(names)
	slices.SortFunc(ordered, func(a, b string) int {
		if place(a) != place(b) {
			return place(a) - place(b)
		}
		return strings.Compare(a, b)
	})
	return ordered
}

// declaredSecret reports whether the configuration declares a secret.
func declaredSecret(document *config.Node, name string) bool {
	return child(child(document, "secrets"), name) != nil
}

// without reports whether a value of a record holds nothing: it is
// missing, null or an empty list.
func without(raw []byte) bool {
	return len(raw) == 0 || sameJSON(raw, []byte("null")) || sameJSON(raw, []byte("[]"))
}

// Command returns the command that runs the rollback of the request
// with the identifier of a target and the limits of the command line:
// only this form has the same effect however often it runs (REL-038).
func (r RollbackRequest) Command(release string) string {
	command := "starshift rollback " + release
	if r.Effective != nil && r.Effective.Environment != "" && r.Effective.Environment != config.DefaultEnvironment {
		command += " --environment " + r.Effective.Environment
	}
	if r.LimitedToServers {
		var names []string
		for _, server := range r.Servers {
			names = append(names, server.Name)
		}
		command += " --servers " + strings.Join(names, ",")
	}
	if r.limited() {
		command += " --services " + strings.Join(r.Services, ",")
	}
	return command
}

// restore states what the rollback restores on one server, from the
// records of the release there, and fills the site of the server.
func (d *RollbackDraft) restore(s *site, past Past) *restoring {
	r, target := d.request, d.Target.Release
	name := s.server.Name
	part := &restoring{}
	if len(past.OpenHooks) > 0 {
		part.refuse(checkHooks, name, "", target, &exit.StructuredError{
			Code:    exit.HookOutcomeUnknown,
			Message: "a hook entry of the project and environment has an unknown outcome on " + name,
			Cause:   "the outcome is not known of " + strings.Join(past.OpenHooks, "; "),
			Next: []exit.Action{
				{Action: "state that the entry completed", Command: "starshift recover --hooks completed"},
				{Action: "or let the entry run again", Command: "starshift recover --hooks rerun"},
			},
		})
	}
	again := exit.Action{Action: "limit the rollback to the servers that hold the record with --servers, or name a release that every targeted server records", Command: "starshift releases"}

	succeeded := succeededOf(past.History, target)
	if len(succeeded) == 0 {
		for _, file := range past.Uncounted {
			if file.Release != target {
				continue
			}
			cause := "the file cannot be parsed"
			if file.Later {
				cause = "the file has a later format than this version of starshift supports"
			}
			part.refuse(checkSource, name, "", target, &exit.StructuredError{
				Code:    exit.RollbackRecordUnreadable,
				Message: "the record " + file.File + " of release " + target + " on " + name + " cannot be read",
				Cause:   cause,
				Next:    []exit.Action{{Action: "use the version of starshift that wrote the record, or name another release", Command: "starshift releases"}},
			})
		}
		if len(part.refusals) == 0 {
			part.refuse(checkSource, name, "", target, &exit.StructuredError{
				Code:    exit.RollbackRecordMissing,
				Message: name + " holds no succeeded record of release " + target,
				Cause:   "a rollback restores what the newest succeeded record of the release holds on each server; " + releasesOf(past.History),
				Next:    []exit.Action{again},
			})
		}
		return part
	}
	part.version, part.manifest = succeeded[0].Version, succeeded[0].ManifestHash

	// The record that each restored service comes from (REL-038).
	from := map[string]state.Release{}
	if !r.limited() {
		at := slices.IndexFunc(succeeded, func(record state.Release) bool { return record.Scope.All })
		if at < 0 {
			part.refuse(checkSource, name, "", target, &exit.StructuredError{
				Code:    exit.RollbackLimitedToServices,
				Message: "release " + target + " only ever ran for selected services on " + name + ": " + strings.Join(covered(succeeded), ", "),
				Cause:   "no succeeded record of the release on the server has the scope all, so the release does not state every service there",
				Next:    []exit.Action{{Action: "limit the rollback to services that the records cover", Command: "starshift rollback " + target + " --services " + strings.Join(covered(succeeded), ",")}},
			})
			return part
		}
		for service := range succeeded[at].Services {
			from[service] = succeeded[at]
		}
	}
	for _, service := range r.Services {
		at := slices.IndexFunc(succeeded, func(record state.Release) bool { return covers(record, service) })
		switch {
		case at >= 0:
			from[service] = succeeded[at]
		case slices.ContainsFunc(succeeded, func(record state.Release) bool { _, held := record.Services[service]; return held }):
			part.refuse(checkSource, name, service, target, &exit.StructuredError{
				Code:    exit.RollbackLimitedToServices,
				Message: "release " + target + " never ran for " + service + " on " + name + "; its records there cover: " + strings.Join(covered(succeeded), ", "),
				Cause:   "the records of the release on the server describe the service only as one outside their scope",
				Next:    []exit.Action{{Action: "limit the rollback to services that the records cover", Command: "starshift rollback " + target + " --services " + strings.Join(covered(succeeded), ",")}},
			})
		}
	}
	if len(part.refusals) > 0 {
		return part
	}

	var names []string
	for service := range from {
		names = append(names, service)
	}
	project, environment := d.inner.project, r.Effective.Environment
	restored := map[uint64][]string{}
	var secrets []string
	routes := false
	for _, service := range inOrder(r.Inventory, names) {
		record := from[service]
		entry := record.Services[service]
		held, declared := r.Inventory.Service(service)
		switch {
		case declared && held.Stateful:
			s.placed = append(s.placed, service)
			s.unplanned = append(s.unplanned, Unplanned{Service: service, Key: "stateful", Feature: "services that a record holds as an application service and that the configuration declares as stateful"})
			continue
		case declared && !held.Enabled:
			part.warnings = append(part.warnings, Warning{
				Condition: warnDisabledKept, Server: name, Service: service,
				Message: service + " is disabled in the environment, and the record of release " + target + " on " + name + " holds it; the rollback does not restore it and leaves it as it is, and starshift remove --services " + service + " removes it",
			})
			continue
		}
		member, skipped, problem := d.member(s, service, record, entry)
		switch {
		case problem != "":
			part.refuse(checkSource, name, service, target, &exit.StructuredError{
				Code:    exit.RollbackRecordUnreadable,
				Message: "the record " + strconv.FormatUint(record.Seq, 10) + " of release " + target + " on " + name + " does not state " + service + " in a form that this version of starshift reads",
				Cause:   problem,
				Next:    []exit.Action{{Action: "use the version of starshift that wrote the record, or name another release", Command: "starshift releases"}},
			})
			continue
		case skipped != nil:
			s.unplanned = append(s.unplanned, *skipped)
		default:
			s.members = append(s.members, member)
		}
		s.placed = append(s.placed, service)
		restored[record.Seq] = append(restored[record.Seq], service)
		routes = routes || !without(entry.Routes)
		// A record supplies the name of a secret and nothing else: the
		// source of its value is that of the local configuration
		// (docs/spec/12-secrets.md, SCT-015 and SCT-026).
		decoded, err := definition.Decode(entry.Definition)
		if err != nil {
			continue
		}
		given := definition.Given(r.Effective, r.Inventory, service, name)
		for _, secret := range decoded.Secrets() {
			if !slices.Contains(secrets, secret) {
				secrets = append(secrets, secret)
			}
			switch {
			case !declaredSecret(r.Effective.Document, secret):
				part.refuse(checkSecrets, name, service, target, &exit.StructuredError{
					Code:    exit.RollbackSecretNotDeclared,
					Message: "the recorded definition of " + service + " on " + name + " names the secret " + secret + ", which the configuration does not declare",
					Cause:   "a container that is created from a stored record takes the names of its secrets from the record and their values from the sources of the local configuration",
					Next:    []exit.Action{{Action: "declare the secret " + secret + " under secrets in the configuration, then run the rollback again", Command: r.Command(target)}},
				})
			case !slices.Contains(given, secret):
				// A record is data of a server: it names a secret, and only
				// the configuration on the operator machine gives one to a
				// service on a server (SCT-026).
				part.refuse(checkSecrets, name, service, target, &exit.StructuredError{
					Code:    exit.SecretNotGiven,
					Message: "the release record of " + name + " names the secret " + secret + " for the service " + service + ", and the configuration does not give that secret to the service on that server",
					Cause:   "a secret that a record names is delivered only where the configuration on the operator machine gives it to the same service on the same server: a record is data of a server",
					Next:    []exit.Action{{Action: "give the secret to the service in its environment or its server_environment for that server, then run the rollback again", Command: r.Command(target)}},
				})
			}
		}
	}
	if part.failed(checkSource) {
		return part
	}
	var seqs []string
	for _, record := range succeeded {
		if services := restored[record.Seq]; len(services) > 0 {
			scope := slices.Clone(record.Scope.Services)
			slices.Sort(scope)
			part.sources = append(part.sources, SourceRecord{Seq: record.Seq, Kind: record.Kind, All: record.Scope.All, Scope: scope, Created: record.Created, Restores: services})
			seqs = append(seqs, strconv.FormatUint(record.Seq, 10))
		}
	}
	if len(seqs) > 0 {
		part.result(checkSource, CheckPassed, "record "+strings.Join(seqs, ", "))
	} else {
		part.result(checkSource, CheckPassed, "the release holds none of the selected services on the server")
	}

	// The images that the rollback creates a container from, where the
	// command looked for them.
	looked := len(s.members) > 0
	var absent []string
	for _, member := range s.members {
		stored, found := past.Images[member.Container.Image]
		looked = looked && found
		switch {
		case found && stored.Missing:
			part.refuse(checkImages, name, member.Name, target, &exit.StructuredError{
				Code:    exit.RollbackImageUnavailable,
				Message: "the image " + member.Container.Image + " of " + member.Name + " is not on " + name + " and cannot be pulled by its digest",
				Cause:   orUnknown(stored.Cause),
				Next:    []exit.Action{{Action: "make the image available in its registry or on the server, or name a release whose images exist", Command: "starshift releases"}},
			})
		case found && stored.Absent && !slices.Contains(absent, member.Container.Image):
			absent = append(absent, member.Container.Image)
		}
	}
	switch {
	case len(s.members) == 0:
		part.result(checkImages, CheckPassed, "the rollback creates no container on the server")
	case !looked:
		part.result(checkImages, CheckNotMade, "the command did not look for the images on the server")
	case len(absent) > 0:
		part.result(checkImages, CheckPending, "the server does not hold "+strings.Join(absent, ", ")+"; what it does not hold is pulled by its digest in the preflight phase, before any service is touched")
	default:
		part.result(checkImages, CheckPassed, "the server holds every image")
	}
	if len(secrets) == 0 {
		part.result(checkSecrets, CheckPassed, "the recorded definitions name no secret")
	} else {
		part.result(checkSecrets, CheckPending, "the configuration declares "+strings.Join(secrets, ", ")+" and gives each to its service on the server; the values are resolved in the preflight phase, before any service is touched")
	}
	if routes {
		part.result(checkRoutes, CheckNotMade, "routes are not planned yet (milestone M6)")
	} else {
		part.result(checkRoutes, CheckPassed, "the record holds no route")
	}
	if len(part.refusals) > 0 {
		return part
	}

	if r.limited() {
		// Every other service keeps its container, and the record of the
		// run describes it (REL-004).
		var others []string
		for _, record := range past.Records.read() {
			for service := range record.Services {
				if _, restores := from[service]; !restores && !slices.Contains(others, service) {
					others = append(others, service)
				}
			}
		}
		for _, service := range inOrder(r.Inventory, others) {
			member, described := notSelected(project, environment, service, name, past.Records)
			if !described {
				if _, _, runs := describing(past.Records, service); runs {
					s.undescribed = append(s.undescribed, service)
				}
				continue
			}
			member.Needs = needsOf(r.Effective.Document, service)
			s.members = append(s.members, member)
			s.placed = append(s.placed, service)
		}
		if len(s.selected()) == 0 && len(s.unplanned) == 0 {
			s.fixed, s.cause = StatusUnchanged, "release "+target+" holds none of the selected services on the server"
		}
		return part
	}
	s.removals, s.disabled = removals(d.inner.request, s)
	return part
}

// member returns the member of a service as an entry of a record of the
// release holds it: the stored definition, and never the present
// configuration (REL-040). It returns the reason for which the service
// cannot be planned yet, or the problem of an entry that cannot be read.
func (d *RollbackDraft) member(s *site, service string, record state.Release, entry state.ReleaseService) (Member, *Unplanned, string) {
	r := d.request
	container, usable := recorded(d.inner.project, r.Effective.Environment, service, s.server.Name, record, entry)
	if !usable {
		return Member{}, nil, "its definition, its image or its replacement mode cannot be read or is not complete"
	}
	// Hashes of different schemes are not compared as they are (REL-002).
	hash, ok := definition.ParseHash(entry.DefinitionHash)
	switch {
	case !ok:
		return Member{}, nil, "its definition hash has not its form"
	case hash.Scheme > definition.Scheme:
		return Member{}, nil, "its definition was rendered by a later version of starshift: the hashing scheme " + strconv.Itoa(hash.Scheme) + " is not known"
	case hash.Scheme < definition.Scheme:
		container.Hash = container.Definition.Hash()
	}
	// What the image declares decides the readiness check, and no record
	// holds it.
	image := definition.Image{Reference: entry.Image}
	if known, given := r.Images[entry.Image]; given {
		image = known
		image.Reference = entry.Image
	}
	container.Readiness, container.HealthCheck = container.Definition.Check(image)

	for _, part := range []struct {
		key  string
		none bool
	}{{"routes", without(entry.Routes)}, {"files", without(entry.Files)}, {"assets", without(entry.Assets)}} {
		if !part.none {
			feature, milestone := featureOf(part.key, "")
			return Member{}, &Unplanned{Service: service, Key: part.key, Feature: feature, Milestone: milestone}, ""
		}
	}
	// A definition names the secrets that its environment refers to and
	// holds no value: the command takes the names from the record and the
	// values from the sources of the local configuration, at the time of
	// the rollback (docs/spec/12-secrets.md, SCT-026).
	member := Member{
		Name:      service,
		Container: container,
		Platform:  entry.Platform,
		Rendered:  entry.Definition,
		Files:     entry.Files,
		Assets:    entry.Assets,
		Routes:    entry.Routes,
	}
	// The order of the services follows the present configuration: a
	// record does not hold what a service needs.
	if held, declared := r.Inventory.Service(service); declared && held.Enabled {
		member.Needs = needsOf(r.Effective.Document, service)
	}
	member.RoutedBefore = routedBefore(s.obs.Records, service)
	if container.Mode == state.ModeStopFirst {
		if running, holder, found := describing(s.obs.Records, service); found {
			if former, complete := recorded(container.Project, container.Environment, service, s.server.Name, holder, running); complete {
				member.Former = &former
			}
		}
	}
	return member, nil, ""
}

// PrepareRollback resolves the release that a rollback returns to and
// returns what the run of every targeted server takes, from the release
// records of the servers (REL-038): on each server the newest succeeded
// record of the release with the scope all, or, with a selection of
// services, for each service the newest succeeded record whose scope
// holds it. The definition of every restored service is the stored one
// (REL-040). The order of the services on each server and the order of
// the servers and the batches are those of a deployment.
//
// A check of REL-039 that the records decide and that fails on a server
// is no error here: the draft has no run for that server, and the plan
// states the refusal, so that a command shows every failed check with
// its server.
//
// An error is an *InputError for a request that is not valid, and an
// *exit.StructuredError that a command reports: with the class refused
// when a targeted server was not observed or when the previous releases
// of the targeted servers are not one release, with the class usage error
// for a selected service that neither the configuration nor a record of
// the release knows, and with the class invalid configuration for a
// placement, dependencies and a batch size that no order satisfies.
func PrepareRollback(r RollbackRequest) (*RollbackDraft, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	mode := ModeRollback
	if r.DryRun {
		mode = ModeRollbackDryRun
	}
	inner := Request{
		Mode:      mode,
		Effective: r.Effective,
		Inventory: r.Inventory,
		Scope:     inventory.Scope{Servers: slices.Clone(r.Servers)},
		Options:   Options{LimitedToServers: r.LimitedToServers, LimitedToServices: r.limited()},
		Release:   Release{Operator: r.Operator, ToolVersion: r.ToolVersion},
		Accounts:  r.Accounts,
		Observed:  map[string]Observation{},
	}
	d := &RollbackDraft{request: r, parts: map[string]*restoring{}}
	d.inner = &Draft{project: text(r.Effective.Document, "project")}

	var standings []standing
	for _, target := range r.Servers {
		server, _ := r.Inventory.Server(target.Name)
		past := r.Observed[server.Name]
		obs := Observation{Unobserved: past.Unobserved, Cause: past.Cause, Records: past.Records, Left: past.Left}
		inner.Observed[server.Name] = obs
		s := &site{server: server, observed: !past.Unobserved, obs: obs}
		for _, service := range r.Inventory.Services {
			if service.Enabled && service.Stateful && slices.Contains(service.Servers, server.Name) {
				// A rollback restores the definition of no stateful service
				// and leaves an existing one as it is (REL-040). One that has
				// a record and no container is created again from its record
				// (DAT-007), unless --services limits the rollback.
				s.stateful = append(s.stateful, Stateful{
					Name:       service.Name,
					Action:     statefulNone,
					Left:       slices.Contains(past.Left, service.Name),
					Needs:      needsOf(r.Effective.Document, service.Name),
					RecordOnly: !r.limited(),
					Platform:   server.Platform,
				})
			}
		}
		d.inner.sites = append(d.inner.sites, s)
		if s.observed {
			standings = append(standings, stands(server.Name, past))
		}
	}
	d.inner.request = inner
	if !r.DryRun {
		if err := d.notObserved(); err != nil {
			return nil, err
		}
	}
	target, refused := choose(r.Release, r.Resolved, standings)
	if refused != nil {
		return nil, refused
	}
	d.Target = target

	recordedSomewhere := false
	for _, s := range d.inner.sites {
		if !s.observed {
			continue
		}
		past := r.Observed[s.server.Name]
		part := d.restore(s, past)
		d.parts[s.server.Name] = part
		if len(part.refusals) > 0 {
			var causes []string
			for _, refusal := range part.refusals {
				causes = append(causes, refusal.Message)
			}
			s.members, s.placed, s.unplanned, s.removals, s.disabled, s.undescribed = nil, nil, nil, nil, nil, nil
			s.fixed, s.cause = StatusRefused, strings.Join(causes, "; ")
		}
		if part.version != "" {
			recordedSomewhere = true
			if d.Target.Version == "" {
				d.Target.Version, d.Target.ManifestHash = part.version, part.manifest
			}
		}
	}
	if err := d.selection(recordedSomewhere); err != nil {
		return nil, err
	}

	// The version of a plan is that of the release. It stays empty where
	// no targeted server holds a record of the release: every such server
	// is refused then.
	d.inner.request.Release.Version, d.inner.request.Release.ManifestHash = d.Target.Version, d.Target.ManifestHash
	var selected []string
	for _, s := range d.inner.sites {
		for _, name := range s.selected() {
			if !slices.Contains(selected, name) {
				selected = append(selected, name)
			}
		}
		for _, skipped := range s.unplanned {
			if !slices.Contains(selected, skipped.Service) {
				selected = append(selected, skipped.Service)
			}
		}
	}
	for _, name := range inOrder(r.Inventory, selected) {
		d.inner.request.Scope.Services = append(d.inner.request.Scope.Services, inventory.Service{Name: name})
	}
	d.inner.Decision = Decision{Release: d.Target.Release, Rule: d.Target.Rule, Reason: d.Target.Reason}
	for _, s := range d.inner.sites {
		if !s.observed {
			d.inner.Decision.Unread = append(d.inner.Decision.Unread, s.server.Name)
		}
	}
	if err := d.inner.arrange(); err != nil {
		return nil, err
	}
	for _, s := range d.inner.sites {
		if s.observed && s.fixed == "" {
			d.inner.Runs = append(d.inner.Runs, d.run(s, d.inner.run(s)))
		}
	}
	d.Runs = slices.Clone(d.inner.Runs)
	// A server without a run, such as one on which a check failed, is not
	// compared, and its stateful services are left as they are.
	for _, s := range d.inner.sites {
		if slices.ContainsFunc(d.Runs, func(run Run) bool { return run.Server == s.server.Name }) {
			continue
		}
		for i := range s.stateful {
			s.stateful[i].RecordOnly = false
		}
	}
	return d, nil
}

// run completes the run of a server for a rollback: the record of the
// run has the kind rollback and carries the version and the manifest hash
// of the release as the records of the server state them.
func (d *RollbackDraft) run(s *site, run Run) Run {
	part := d.parts[s.server.Name]
	run.Rollback = true
	if part != nil && part.version != "" {
		run.Version, run.ManifestHash = part.version, part.manifest
	}
	return run
}

// notObserved returns the error of a rollback of which a targeted server
// was not observed: such a plan does not exist.
func (d *RollbackDraft) notObserved() error {
	var names, causes []string
	for _, s := range d.inner.sites {
		if !s.observed {
			names = append(names, s.server.Name)
			causes = append(causes, s.server.Name+": "+orUnknown(s.obs.Cause))
		}
	}
	if len(names) == 0 {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotObserved,
		Message:  "the plan of the rollback cannot be computed: " + strings.Join(names, ", ") + " could not be observed",
		Scope:    exit.Scope{Server: names[0], Phase: "preflight"},
		Cause:    strings.Join(causes, "; "),
		Observed: "nothing was changed",
		Next: []exit.Action{
			{Action: "make the server reachable, or limit the rollback to the other servers with --servers, then run the rollback again", Command: "starshift rollback"},
		},
	}
}

// selection checks the selection of services against what the records of
// the release hold. A name that neither the configuration nor a record of
// the release knows is a usage error (REL-038), and so is a selection
// that names nothing that the release holds on a targeted server. It
// decides nothing where no targeted server holds a record of the release,
// or where a check failed: the refusals of the plan say so.
func (d *RollbackDraft) selection(recorded bool) error {
	r := d.request
	if !r.limited() || !recorded {
		return nil
	}
	holds := func(service string) bool {
		for _, s := range d.inner.sites {
			if !s.observed {
				continue
			}
			for _, record := range succeededOf(r.Observed[s.server.Name].History, d.Target.Release) {
				if _, held := record.Services[service]; held {
					return true
				}
			}
		}
		return false
	}
	// usage completes a usage error of the selection.
	usage := func(fault *exit.StructuredError) error {
		fault.Class = exit.Usage
		fault.Scope = exit.Scope{Release: d.Target.Release}
		fault.Observed = "nothing was changed"
		fault.Next = []exit.Action{{Action: "see which services the release holds", Command: "starshift releases " + d.Target.Release}}
		return fault
	}
	for _, service := range r.Services {
		if _, declared := r.Inventory.Service(service); !declared && !holds(service) {
			return usage(&exit.StructuredError{
				Code:    exit.UsageUnknownTarget,
				Message: "--services names " + service + ", which neither the configuration nor a record of release " + d.Target.Release + " on a targeted server knows",
				Cause:   "a rollback accepts a service that the configuration no longer declares only when the record to be restored holds it",
			})
		}
	}
	for _, s := range d.inner.sites {
		if s.fixed == StatusRefused || len(s.selected()) > 0 || len(s.unplanned) > 0 {
			return nil
		}
	}
	return usage(&exit.StructuredError{
		Code:    exit.UsageEmptySelection,
		Message: "release " + d.Target.Release + " holds none of the selected services on a targeted server: " + strings.Join(r.Services, ", "),
		Cause:   "the selection leaves nothing to restore",
	})
}

// Plan returns the plan of the rollback. compared holds, by the name of
// each server that has a run and by the name of each selected member of
// its run, what the comparison of the service returned.
//
// A service whose current container runs and matches the record is
// unchanged, and one whose container matches and does not run is
// replaced, as in a deployment. A server on which everything matches and
// whose current release is the restored one is unchanged. A server on
// which everything matches and whose current release is another gets a
// record of the kind rollback without a change to a container (REL-038).
//
// The errors are those of Draft.Plan.
func (d *RollbackDraft) Plan(compared map[string]map[string]Compared) (*Rollback, error) {
	plan, err := d.inner.Plan(compared)
	if err != nil {
		return nil, err
	}
	for _, s := range d.inner.sites {
		if run, runs := plan.runs[s.server.Name]; runs {
			plan.runs[s.server.Name] = d.run(s, run)
		}
	}
	for i := range plan.Servers {
		for j := range plan.Servers[i].Steps {
			step := &plan.Servers[i].Steps[j]
			if step.Why == reasonChanged {
				step.Reason = "these settings of the record that is restored differ from the definition of the current container: " + strings.Join(step.Changes, ", ")
			}
		}
		// A stateful service that runs, and one that a limited rollback does
		// not compare, is left as it is because of what a rollback is. Every
		// other one keeps the reason of its comparison.
		for j := range plan.Servers[i].Stateful {
			entry := &plan.Servers[i].Stateful[j]
			if entry.Action == statefulNone && !entry.Left && (!entry.Compared || entry.Why == whyRuns) {
				entry.Why = whyNotRolledBack
				entry.Reason = "a rollback never restores or changes a stateful service; starshift service update " + entry.Name + " --previous returns it to its previous definition"
			}
		}
	}
	rollback := &Rollback{Plan: plan, Target: d.Target, NotRestored: notRestored(), request: d.request}
	for _, s := range d.inner.sites {
		part := d.parts[s.server.Name]
		if part == nil {
			continue
		}
		rollback.Refusals = append(rollback.Refusals, part.refusals...)
		if len(part.sources) > 0 {
			rollback.Sources = append(rollback.Sources, Source{Server: s.server.Name, Records: part.sources})
		}
	}
	rollback.Checks = d.checks()
	d.remarks(plan)
	return rollback, nil
}

// notRestored returns what a rollback never restores or changes
// (REL-040).
func notRestored() []string {
	return []string{
		"data in volumes, databases and external systems, and database schemas; changes that pre-switch entries of later releases made",
		"stateful services: an existing one is left as it is, and starshift service update <service> --previous returns one to its previous definition",
		"the values of secrets: a container that is created takes the values that the sources of the configuration return at the time of the rollback, and no earlier value is restored",
		"the inventory and the placement of services on other servers",
		"the ingress container, its image and its server-level settings",
		"asset files, other than as a deployment handles them",
		"hooks: they are taken from the current configuration",
	}
}

// checks returns the checks of REL-039 with their results on every
// targeted server that was observed.
func (d *RollbackDraft) checks() []Check {
	checks := []Check{
		{Name: checkSource, Condition: "the source record of the release exists and has a format that this version of starshift reads"},
		{Name: checkImages, Condition: "every image of the record is present with the recorded digest and platform, or can be pulled by digest"},
		{Name: checkSecrets, Condition: "every secret that the recorded definitions name is declared in the current configuration and can be resolved"},
		{Name: checkServer, Condition: "the server passes the server checks"},
		{Name: checkHooks, Condition: "no hook entry has an unknown outcome"},
		{Name: checkRoutes, Condition: "the host names of the recorded routes are not in use by another project or environment on the server"},
	}
	add := func(name, server, result, detail string) {
		for i := range checks {
			if checks[i].Name == name {
				checks[i].Results = append(checks[i].Results, CheckResult{Server: server, Result: result, Detail: detail})
			}
		}
	}
	for _, s := range d.inner.sites {
		part := d.parts[s.server.Name]
		if part == nil {
			continue
		}
		name := s.server.Name
		for _, check := range []string{checkSource, checkImages, checkSecrets, checkRoutes} {
			result, decided := part.results[check]
			if !decided {
				// Nothing further is known without the record.
				result = CheckResult{Result: CheckNotMade, Detail: "the source record is not available"}
			}
			add(check, name, result.Result, result.Detail)
		}
		if d.request.Observed[name].Checked {
			add(checkServer, name, CheckPassed, "the engine, the account, the fixed scripts and the state directory of the server passed their checks")
		} else {
			add(checkServer, name, CheckNotMade, "the command did not make the server checks")
		}
		switch {
		case len(d.request.Observed[name].OpenHooks) > 0:
			add(checkHooks, name, CheckFailed, "the outcome is not known of "+strings.Join(d.request.Observed[name].OpenHooks, "; "))
		case d.request.Observed[name].HooksRead:
			add(checkHooks, name, CheckPassed, "the outcome of every hook entry that the server records is known")
		default:
			add(checkHooks, name, CheckNotMade, "the command did not read the records of the hook entries")
		}
	}
	return checks
}

// rollbackHookPoints returns the hook points of a rollback, in the order
// in which they can occur (docs/spec/13-hooks.md, HKS-004): those of a
// deployment of an existing version without pre-switch.
func rollbackHookPoints() []string {
	return []string{"pre-deploy", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally"}
}

// rollbackUnbuilt returns what the plan of a rollback does not plan yet,
// each with the milestone that builds it and with what a plan does in
// its place.
func rollbackUnbuilt() []Unbuilt {
	return []Unbuilt{
		{
			Feature: "routes and the ingress", Milestone: "M6",
			Detail: "no route is restored and the ingress is not touched; a service whose record holds a route is not planned, and the host names of recorded routes are not checked",
		},
		{
			Feature: "stateful services", Milestone: "Release 1",
			Detail: "a stateful service that has a record and no container is created again from its record; every other one is left as it is, as a rollback leaves it in every case, and no update is planned",
		},
		{
			Feature: "removal of services that the record does not hold", Milestone: "Release 1",
			Detail: "the plan shows the action remove for a service that runs on a server and that the record to be restored does not hold; the run of a server does not carry out a removal",
		},
		{
			Feature: "parallel replacement of the services of one server", Milestone: "Release 1",
			Detail: "with deploy.parallel_services the plan shows the stages; the run of a server handles the services one after another",
		},
		{
			Feature: "recover --abort", Milestone: "M5",
			Detail: "the return to the current release from the complete snapshot of its newest succeeded record, also where that record is limited to services, is not planned",
		},
	}
}

// remarks replaces what the plan of a rollback states beside the
// actions: its warnings, notices, safety exceptions, hook points and the
// list of what is not planned yet.
func (d *RollbackDraft) remarks(plan *Plan) {
	r := d.request
	plan.Warnings, plan.Notes, plan.Safety, plan.Hooks, plan.NotPlanned = nil, nil, nil, nil, rollbackUnbuilt()
	for _, s := range d.inner.sites {
		name := s.server.Name
		if !s.observed {
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnNotObserved, Server: name,
				Message: name + " could not be observed (" + orUnknown(s.obs.Cause) + "); the plan states nothing about it",
			})
			continue
		}
		for _, file := range r.Observed[name].Uncounted {
			message := "the release record " + file.File + " of " + name + " cannot be read and is not counted"
			if s.obs.Records.CurrentUnknown {
				message += "; the current release of the server is not known"
			}
			plan.Warnings = append(plan.Warnings, Warning{Condition: warnUnreadable, Server: name, Message: message})
		}
		if part := d.parts[name]; part != nil {
			plan.Warnings = append(plan.Warnings, part.warnings...)
		}
		for _, service := range s.undescribed {
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnUndescribed, Server: name, Service: service,
				Message: service + " on " + name + " is not selected, and no record of the server describes its container; the record of this run does not describe it either",
			})
		}
		for _, service := range s.disabled {
			plan.Warnings = append(plan.Warnings, Warning{
				Condition: warnDisabledKept, Server: name, Service: service,
				Message: service + " is disabled in the environment, and the records of " + name + " name it; the rollback leaves it as it is, and starshift remove --services " + service + " removes it",
			})
		}
	}
	// No entry of these hook points runs on a server (HKS-002), so the
	// entries need no scope.
	points := rollbackHookPoints()
	if plan.Unchanged() {
		points = unchangedHookPoints()
	}
	plan.Hooks = hooksOf(r.Effective, r.Inventory, inventory.Scope{}, points)
	seen := map[string]bool{}
	var names []string
	members := map[string]Member{}
	for _, s := range d.inner.sites {
		for _, member := range s.members {
			if member.NotSelected || seen[member.Name] {
				continue
			}
			seen[member.Name] = true
			names = append(names, member.Name)
			members[member.Name] = member
		}
	}
	for _, name := range inOrder(r.Inventory, names) {
		plan.Notes = append(plan.Notes, d.inner.notes(plan, members[name])...)
		plan.Safety = append(plan.Safety, Safety{Service: name, Exceptions: d.inner.exceptions(members[name])})
	}
}
