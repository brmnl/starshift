package planner

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// Action is what a plan states for one application service on one
// server. The first seven are the actions of REL-013. The others state
// why the plan names none of them.
type Action string

// The actions of a plan.
const (
	// ActionCreate: the service has no current container on the server.
	ActionCreate Action = "create"
	// ActionReplace: the current container does not match the release,
	// or does not run, or the service is recreated.
	ActionReplace Action = "replace"
	// ActionRoutes: the current container runs and matches the release,
	// and only the routes of the service differ: no container is
	// replaced (REL-021).
	ActionRoutes Action = "routes"
	// ActionRecord: the service is stopped on purpose. No container is
	// created; a stop that was interrupted is completed. A service that
	// has reached the stopped state has this action as well, with a
	// reason of its own.
	ActionRecord Action = "record"
	// ActionUnchanged: the current container runs and matches the
	// release.
	ActionUnchanged Action = "unchanged"
	// ActionRemove: the records of the server name the service, and the
	// configuration no longer places it there.
	ActionRemove Action = "remove"
	// ActionNotSelected: --services was given and does not name the
	// service.
	ActionNotSelected Action = "not_selected"
	// ActionHeld: the service is held back, because a service that it
	// needs is not ready. Its result is not_started (REL-017).
	ActionHeld Action = "held"
	// ActionNotPlanned: the service uses a feature that is not planned
	// yet.
	ActionNotPlanned Action = "not_planned"
	// ActionUnknown: the server was not read, so the plan cannot state
	// what will change.
	ActionUnknown Action = "unknown"
)

// Actions returns every action, in the order of their declaration.
func Actions() []Action {
	return []Action{
		ActionCreate, ActionReplace, ActionRoutes, ActionRecord, ActionUnchanged, ActionRemove,
		ActionNotSelected, ActionHeld, ActionNotPlanned, ActionUnknown,
	}
}

// The codes of the reasons of an action.
const (
	reasonFirst       = "first_deployment"
	reasonNoContainer = "no_container"
	reasonRecreate    = "recreate"
	reasonChanged     = "definition_changed"
	reasonNoMatch     = "not_matching_or_not_running"
	reasonStopped     = "stopped_on_purpose"
	reasonStop        = "stop_completed"
	reasonStoppedKept = "stopped_and_settled"
	reasonMatches     = "matches"
	reasonLeftovers   = "matches_with_leftovers"
	reasonRoutes      = "routes_differ"
	reasonUndeclared  = "not_declared"
	reasonUnplaced    = "not_placed"
	reasonNotNamed    = "not_named"
	reasonHeld        = "needed_service_not_ready"
	reasonFeature     = "feature_not_planned"
	reasonUnobserved  = "server_not_observed"
	reasonOffline     = "offline"
)

// Step is what a plan states for one application service on one server.
type Step struct {
	// Service is the name of the service.
	Service string
	// Action is the action, Why the code of its reason and Reason the
	// reason in one sentence.
	Action Action
	Why    string
	Reason string
	// Replacement is the replacement mode of the service as the
	// configuration names it: overlap or stop-first. It is empty for a
	// service that is removed or not planned.
	Replacement string
	// Place is the place of the service in the order in which the
	// services of the server are handled, from 1, and 0 for a service that
	// a run does not handle. Stage is its stage where the services of a
	// server are replaced at the same time, and 0 otherwise.
	Place int
	Stage int
	// Image is the reference of the image by its digest, or the word
	// unresolved, and Hash the definition hash. Both are empty where the
	// plan knows neither.
	Image string
	Hash  string
	// Needs names the services that the service needs.
	Needs []string
	// Changes names the settings of the definition that differ from the
	// definition that the records of the server hold for the service.
	Changes []string
	// Leftovers is the number of leftovers of the service, which a run
	// removes first.
	Leftovers int
	// HeldBy names the service because of which the service is held back.
	HeldBy string
	// Definition is the rendered definition of the service. Only an
	// offline plan holds it.
	Definition json.RawMessage
}

// Status states what a plan holds for one targeted server.
type Status string

// The states of a server in a plan.
const (
	// StatusRollout: the plan holds a change, and the server is rolled
	// out in a batch.
	StatusRollout Status = "rollout"
	// StatusUnchanged: the plan holds no change. The server takes no part
	// in the run and gets no record (REL-019).
	StatusUnchanged Status = "unchanged"
	// StatusUnobserved: the server could not be observed, so the plan
	// states nothing about it.
	StatusUnobserved Status = "unobserved"
	// StatusNotPlanned: a service of the server uses a feature that is
	// not planned yet, so no run exists for the server.
	StatusNotPlanned Status = "not_planned"
	// StatusOffline: no server was read. The server has its place in the
	// order and in a batch, and the plan cannot state what will change.
	StatusOffline Status = "offline"
	// StatusRefused: a check of a rollback failed on the server (REL-039),
	// so no run exists for it. Only the plan of a rollback holds it.
	StatusRefused Status = "refused"
)

// Statuses returns every state of a server in a plan.
func Statuses() []Status {
	return []Status{StatusRollout, StatusUnchanged, StatusUnobserved, StatusNotPlanned, StatusOffline, StatusRefused}
}

// Server is what a plan states for one targeted server.
type Server struct {
	// Name is the name of the server, and Shown the server with its
	// account as a command shows it.
	Name  string
	Shown inventory.Shown
	// Status states what the plan holds for the server.
	Status Status
	// Batch is the number of the batch of the server, from 1, or 0 for a
	// server that belongs to no batch.
	Batch int
	// First states that nothing was deployed for the project and
	// environment on the server yet (REL-024).
	First bool
	// Current is the current release of the server before the run. It is
	// empty when no release is current, and when the current release is
	// not known: CurrentUnknown tells the two apart.
	Current        string
	CurrentUnknown bool
	// RecordOnly states that no service is replaced on the server and
	// that the run only writes the record of the release there (REL-019).
	RecordOnly bool
	// Interrupted states that a record of the server is pending: a run
	// is open there or was interrupted.
	Interrupted bool
	// Unreadable are the files of the records that cannot be parsed.
	Unreadable []string
	// Cause states why the server could not be observed. In the plan of a
	// rollback it also states why the server is refused, and why the
	// selection restores nothing on a server that is unchanged.
	Cause string
	// Steps holds the application services that are placed on the server
	// in the order of the configuration, followed by the services that
	// are removed.
	Steps []Step
	// Order names the services that a run handles, in the order in which
	// it handles them (SVC-031). Stages holds the same services in the
	// stages of a parallel replacement (REL-018), or is empty.
	Order  []string
	Stages [][]string
	// Stateful holds the stateful services that are placed on the server,
	// each with what the run does for it.
	Stateful []Stateful
}

// Batches is how a plan rolls out its servers (REL-010, REL-027).
type Batches struct {
	// Configured is the batch size as the configuration states it, and
	// Size the number of servers of a batch in this rollout.
	Configured string
	Size       int
	// Pause is the pause between two batches.
	Pause time.Duration
	// Parallel states that the services of one server are replaced at the
	// same time.
	Parallel bool
	// List holds the servers of each batch, in the order of the rollout.
	List [][]string
}

// Warning is a warning of a plan.
type Warning struct {
	// Condition is the stable identifier of the condition, in the form
	// of a warning code.
	Condition string
	// Message states the condition.
	Message string
	// Server and Service name what the warning concerns, or are empty.
	Server  string
	Service string
}

// The codes of the warnings of a plan.
const (
	warnNotObserved  = "plan.server_not_observed"
	warnUnreadable   = "plan.record_unreadable"
	warnPreSwitch    = "plan.pre_switch_may_repeat"
	warnUndescribed  = "plan.service_not_described"
	warnNotDecided   = "plan.release_not_final"
	warnDisabledKept = "plan.disabled_service_kept"
	warnNoReturn     = "plan.former_definition_withheld"
)

// Note is a notice of a plan about a service: an interruption, a service
// that runs twice during its replacement, or its restart policy.
type Note struct {
	// Kind names the kind of the notice.
	Kind string
	// Service is the name of the service.
	Service string
	// Text is the notice.
	Text string
}

// Safety states the exceptions of one service to the default safety
// settings (docs/spec/08-services.md, SVC-043).
type Safety struct {
	// Service is the name of the service.
	Service string
	// Exceptions holds one line for each exception. A service without one
	// has the default safety settings.
	Exceptions []string
}

// HookPoint is one hook point that has entries and would run.
type HookPoint struct {
	// Point is the name of the hook point.
	Point string
	// Entries is the number of its entries.
	Entries int
}

// Unbuilt names something that a plan does not plan yet.
type Unbuilt struct {
	// Feature names it, and Milestone the milestone that builds it, or is
	// empty.
	Feature   string
	Milestone string
	// Detail states what the plan does in its place.
	Detail string
}

// Plan is the plan of a deployment: what the operation will do on every
// targeted server (REL-013).
type Plan struct {
	// Mode states what the plan was computed for.
	Mode Mode
	// Project and Environment name the namespace, and Version the
	// version that is deployed.
	Project     string
	Environment string
	Version     string
	// ManifestHash is the manifest hash of the release, or empty in an
	// offline plan that does not know it.
	ManifestHash string
	// Decision states the release of the run. An offline plan has none:
	// Decision.Release is empty.
	Decision Decision
	// Options holds the options that the plan was computed with.
	Options Options
	// Services names the selected services, in the order of the
	// configuration.
	Services []string
	// Servers holds the targeted servers in the order of the inventory.
	Servers []Server
	// Outside names the servers of the environment that the operation
	// does not target. They are neither contacted nor changed (REL-025).
	Outside []string
	// Rollout names the targeted servers in the order of the rollout
	// (REL-027), whether the plan holds a change on them or not.
	Rollout []string
	// Batches is how the servers on which the plan holds a change are
	// rolled out.
	Batches Batches
	// Warnings, Notes, Safety and Hooks hold what the plan states beside
	// the actions.
	Warnings []Warning
	Notes    []Note
	Safety   []Safety
	Hooks    []HookPoint
	// NotPlanned names what the plan does not plan yet.
	NotPlanned []Unbuilt

	runs map[string]Run
}

// Unchanged reports whether the plan holds no change on any targeted
// server: nothing needed to change (REL-019). It is false for a plan that
// does not know every server.
func (p *Plan) Unchanged() bool {
	for _, server := range p.Servers {
		if server.Status != StatusUnchanged {
			return false
		}
	}
	return len(p.Servers) > 0
}

// Run returns what the run of a server takes. It reports false for a
// server on which the plan holds no change, for one that was not
// observed, for one that is not planned, and in an offline plan.
func (p *Plan) Run(server string) (Run, bool) {
	run, held := p.runs[server]
	return run, held
}

// Run is what the run of a release on one server takes: the plain form
// of the plan of that run.
type Run struct {
	// Server is the name of the server.
	Server string
	// Project and Environment name the namespace.
	Project     string
	Environment string
	// Release, ManifestHash and Version identify the release. Rollback
	// states that the run is that of a rollback: its record has the kind
	// rollback. A deployment never sets it.
	Release      string
	ManifestHash string
	Version      string
	Rollback     bool
	// Operator and ToolVersion go into the release record.
	Operator    string
	ToolVersion string
	// Members holds the application services of the release that are
	// placed on the server and that a run can describe, in the order of
	// the configuration.
	Members []Member
	// Stateful holds the stateful services that are placed on the server.
	Stateful []Stateful
	// Limited states that the operation was limited to services.
	Limited bool
	// Order names the selected members in the order in which the run
	// handles them.
	Order []string
	// Parallel states that the configuration asks for the services of the
	// server to be replaced at the same time. The run of a server handles
	// them one after another until that is built.
	Parallel bool
	// Unplanned holds the services of the server that cannot be planned
	// yet, and Removals the services that the plan removes. The run of a
	// server has no place for either: a run with one of them is not
	// started.
	Unplanned []Unplanned
	Removals  []Removal
}

// Draft is a plan before the selected services were compared: the
// release of the run and what the run of every observed server takes. A
// command compares each selected member of each run with what the server
// holds and gives the results to Plan.
type Draft struct {
	// Decision states the release of the run.
	Decision Decision
	// Runs holds what the run of each observed targeted server takes, in
	// the order of the inventory.
	Runs []Run

	request Request
	project string
	sites   []*site
	pace    pace
	units   [][]string
	orders  map[string][]string
	held    map[string]map[string]string
}

// Prepare decides the release of a run from the release records of the
// targeted servers (REL-003) and returns what the run of every observed
// server takes, without the comparison of its services. It computes the
// order of the services on each server (SVC-031) and the order of the
// servers and the batches (REL-027), which need no observation.
//
// When the decision is Taken, the draft holds no run: the command waits
// one second and prepares again.
//
// An error is an *InputError for a request that is not valid, and an
// *exit.StructuredError that a command reports: with the class invalid
// configuration for a placement, dependencies and a batch size that no
// order satisfies, and with the class refused for a deployment of which a
// targeted server was not observed.
func Prepare(r Request) (*Draft, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	if r.Mode == ModeOffline {
		return nil, &InputError{Field: "mode", Problem: "an offline plan has no observation; Offline computes it"}
	}
	all, err := sites(r)
	if err != nil {
		return nil, err
	}
	d := &Draft{request: r, project: text(r.Effective.Document, "project"), sites: all}
	if r.Mode == ModeDeploy {
		if err := d.notObserved(); err != nil {
			return nil, err
		}
	}
	d.Decision = decide(r, all)
	stamp(all, d.Decision)
	if err := d.arrange(); err != nil {
		return nil, err
	}
	if d.Decision.Taken {
		return d, nil
	}
	for _, s := range all {
		if s.observed {
			d.Runs = append(d.Runs, d.run(s))
		}
	}
	return d, nil
}

// arrange computes the order of the services on each server and the
// order of the servers, and checks the batches of the validate phase.
func (d *Draft) arrange() error {
	p, err := paceOf(d.request.Effective.Document)
	if err != nil {
		return err
	}
	d.pace, d.orders, d.held = p, map[string][]string{}, map[string]map[string]string{}
	w := work{services: map[string][]string{}, needs: map[string][]string{}}
	for _, s := range d.sites {
		needs := map[string][]string{}
		for _, member := range s.members {
			if !member.NotSelected {
				needs[member.Name], w.needs[member.Name] = member.Needs, member.Needs
			}
		}
		order, cycle := ordered(s.selected(), needs)
		if cycle != nil {
			return &InputError{Field: "needs", Problem: "the services need each other: " + strings.Join(cycle, " -> ")}
		}
		d.orders[s.server.Name], d.held[s.server.Name] = order, heldBack(s.stateful, order, needs)
		w.servers = append(w.servers, s.server.Name)
		w.services[s.server.Name] = order
	}
	d.units = w.units()
	size, err := d.pace.size(len(w.servers))
	if err != nil {
		return err
	}
	for _, unit := range d.units {
		if len(unit) > size {
			return unordered(d, w.across(unit), unit, size, "the servers each run a service that a service of another one needs, so they belong to one batch, which holds "+strconv.Itoa(size))
		}
	}
	if services, servers := w.stuck(batches(d.units, size), d.pace.parallel); len(services) > 0 {
		return unordered(d, services, servers, size, "the services would wait for each other: each starts only after the service before it on its server and after one new container of every service that it needs is ready")
	}
	return nil
}

// across returns the services of a group of servers that need a service
// of another server of the group, and the services that they need there.
func (w work) across(group []string) []string {
	var names []string
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, server := range group {
		for _, service := range w.services[server] {
			for _, needed := range w.needs[service] {
				if slices.Contains(w.services[server], needed) {
					continue
				}
				for _, other := range group {
					if slices.Contains(w.services[other], needed) {
						add(service)
						add(needed)
					}
				}
			}
		}
	}
	return names
}

// heldBack returns, for each selected member that is held back, the
// stateful service that holds it back: one that the run leaves as it is
// and that the member needs, directly or through other selected members.
// order holds the selected members with each after those that it needs.
func heldBack(stateful []Stateful, order []string, needs map[string][]string) map[string]string {
	by := map[string]string{}
	for _, service := range stateful {
		if service.Left {
			by[service.Name] = service.Name
		}
	}
	for _, name := range order {
		for _, needed := range needs[name] {
			if holder, held := by[needed]; held {
				by[name] = holder
				break
			}
		}
	}
	for _, service := range stateful {
		delete(by, service.Name)
	}
	return by
}

// run returns what the run of a server takes.
func (d *Draft) run(s *site) Run {
	r := d.request
	return Run{
		Server:       s.server.Name,
		Project:      d.project,
		Environment:  r.Effective.Environment,
		Release:      d.Decision.Release,
		ManifestHash: r.Release.ManifestHash,
		Version:      r.Release.Version,
		Operator:     r.Release.Operator,
		ToolVersion:  r.Release.ToolVersion,
		Members:      slices.Clone(s.members),
		Stateful:     slices.Clone(s.stateful),
		Limited:      r.Options.LimitedToServices,
		Order:        slices.Clone(d.orders[s.server.Name]),
		Parallel:     d.pace.parallel,
		Unplanned:    slices.Clone(s.unplanned),
		Removals:     slices.Clone(s.removals),
	}
}

// Plan returns the plan of the draft. compared holds, by the name of
// each observed server and by the name of each selected member of its
// run, what the comparison of the service returned. The planner states no
// action for a service that was not compared: a missing comparison is an
// *InputError.
//
// A further error is an *exit.StructuredError with the class invalid
// configuration, when the services that the plan replaces would wait for
// each other in a batch.
func (d *Draft) Plan(compared map[string]map[string]Compared) (*Plan, error) {
	if d.Decision.Taken {
		return nil, &InputError{Field: "decision", Problem: "the identifier of the new release is taken; prepare again one second later"}
	}
	// What the run does for each stateful service follows from its
	// comparison, and with it the services that are held back.
	for _, s := range d.sites {
		if err := d.found(s, compared[s.server.Name]); err != nil {
			return nil, err
		}
		needs := map[string][]string{}
		for _, member := range s.members {
			if !member.NotSelected {
				needs[member.Name] = member.Needs
			}
		}
		d.held[s.server.Name] = heldBack(s.stateful, d.orders[s.server.Name], needs)
	}
	plan := d.frame()
	plan.Decision, plan.runs = d.Decision, map[string]Run{}
	changed := work{services: map[string][]string{}, needs: map[string][]string{}, ready: map[string]bool{}}
	for i, s := range d.sites {
		server := &plan.Servers[i]
		if !s.observed {
			server.Status, server.Cause = StatusUnobserved, s.obs.Cause
			server.Steps = d.steps(s, nil)
			continue
		}
		for _, name := range d.orders[s.server.Name] {
			if _, given := compared[s.server.Name][name]; !given {
				return nil, &InputError{Field: "compared", Problem: "the comparison of the service " + name + " on " + s.server.Name + " is missing"}
			}
		}
		records := s.obs.Records
		server.First, server.Interrupted, server.Unreadable = records.Missing, records.pending(), slices.Clone(records.Unreadable)
		server.Current, server.CurrentUnknown = "", records.CurrentUnknown
		if current, known := records.current(); known {
			server.Current = current
		}
		server.Steps = d.steps(s, compared[s.server.Name])
		// A service whose container runs the release on this server has a
		// container that is ready, for the services that need it.
		for _, step := range server.Steps {
			if step.Action == ActionUnchanged {
				changed.ready[step.Service] = true
			}
		}
		settled := true
		for _, name := range d.orders[s.server.Name] {
			settled = settled && compared[s.server.Name][name].settled()
		}
		// A run that creates a stateful service, or completes its stop, is
		// not unchanged (DAT-010).
		for _, stateful := range s.stateful {
			settled = settled && !stateful.changes()
		}
		switch {
		case s.fixed != "":
			// A rollback states what the plan holds for the server.
			server.Status, server.Cause = s.fixed, s.cause
		case len(s.unplanned) > 0:
			server.Status = StatusNotPlanned
		case settled && len(s.removals) == 0 && !server.Interrupted && !server.CurrentUnknown && server.Current == d.Decision.Release:
			server.Status = StatusUnchanged
		default:
			server.Status, server.RecordOnly = StatusRollout, settled && len(s.removals) == 0
			plan.runs[s.server.Name] = d.run(s)
			changed.servers = append(changed.servers, s.server.Name)
			for _, step := range server.Steps {
				if step.Action == ActionCreate || step.Action == ActionReplace {
					changed.services[s.server.Name] = append(changed.services[s.server.Name], step.Service)
					changed.needs[step.Service] = step.Needs
				}
			}
			// The services stand in the order in which they are handled.
			slices.SortFunc(changed.services[s.server.Name], func(a, b string) int {
				return slices.Index(d.orders[s.server.Name], a) - slices.Index(d.orders[s.server.Name], b)
			})
		}
		if server.Status != StatusRollout {
			// The services of a server without a run are not held back.
			for j := range server.Steps {
				if server.Steps[j].Action == ActionHeld {
					server.Steps[j] = d.step(s, server.Steps[j].Service, compared[s.server.Name], false)
				}
			}
		}
	}
	if err := d.roll(plan, changed); err != nil {
		return nil, err
	}
	d.remarks(plan)
	return plan, nil
}

// roll forms the batches of the servers on which the plan holds a
// change, in the order of the rollout. Unchanged servers belong to no
// batch. A batch is never smaller than the largest group in the rollout.
func (d *Draft) roll(plan *Plan, changed work) error {
	var units [][]string
	largest := 0
	for _, unit := range d.units {
		var within []string
		for _, server := range unit {
			if slices.Contains(changed.servers, server) {
				within = append(within, server)
			}
		}
		if len(within) > 0 {
			units = append(units, within)
			largest = max(largest, len(within))
		}
	}
	size, err := d.pace.size(len(changed.servers))
	if err != nil {
		return err
	}
	size = max(size, largest)
	list := batches(units, size)
	if services, servers := changed.stuck(list, d.pace.parallel); len(services) > 0 {
		return unordered(d, services, servers, size, "the services that the plan replaces would wait for each other: each starts only after the service before it on its server and after one new container of every service that it needs is ready")
	}
	plan.Batches.Size, plan.Batches.List = size, list
	for number, batch := range list {
		for _, name := range batch {
			for i := range plan.Servers {
				if plan.Servers[i].Name == name {
					plan.Servers[i].Batch = number + 1
				}
			}
		}
	}
	return nil
}

// frame returns the part of a plan that needs no observation.
func (d *Draft) frame() *Plan {
	r := d.request
	plan := &Plan{
		Mode:         r.Mode,
		Project:      d.project,
		Environment:  r.Effective.Environment,
		Version:      r.Release.Version,
		ManifestHash: r.Release.ManifestHash,
		Options:      r.Options,
		Batches:      Batches{Configured: d.pace.configured, Pause: d.pace.pause, Parallel: d.pace.parallel},
	}
	for _, service := range r.Scope.Services {
		if !service.Stateful {
			plan.Services = append(plan.Services, service.Name)
		}
	}
	targeted := map[string]bool{}
	for _, s := range d.sites {
		targeted[s.server.Name] = true
		shown := inventory.Show([]inventory.Server{s.server}, r.Accounts)[0]
		server := Server{Name: s.server.Name, Shown: shown, Stateful: slices.Clone(s.stateful), Order: slices.Clone(d.orders[s.server.Name])}
		if d.pace.parallel {
			needs := map[string][]string{}
			for _, member := range s.members {
				needs[member.Name] = member.Needs
			}
			server.Stages = staged(server.Order, needs)
		}
		plan.Servers = append(plan.Servers, server)
	}
	for _, server := range r.Inventory.Servers {
		if !targeted[server.Name] {
			plan.Outside = append(plan.Outside, server.Name)
		}
	}
	for _, unit := range d.units {
		plan.Rollout = append(plan.Rollout, unit...)
	}
	return plan
}

// steps returns the steps of a server: its application services in the
// order of the configuration, followed by the services that are removed.
// compared is nil for a server that was not read.
func (d *Draft) steps(s *site, compared map[string]Compared) []Step {
	var steps []Step
	for _, name := range s.placed {
		steps = append(steps, d.step(s, name, compared, true))
	}
	place := len(d.orders[s.server.Name])
	for _, removal := range s.removals {
		place++
		step := Step{Service: removal.Service, Action: ActionRemove, Place: place}
		step.Why, step.Reason = reasonUndeclared, "the configuration no longer declares the service, and the record of "+removal.Release+" on the server names it"
		if removal.Declared {
			step.Why, step.Reason = reasonUnplaced, "the configuration no longer places the service on the server, and the record of "+removal.Release+" there names it"
		}
		steps = append(steps, step)
	}
	return steps
}

// replacementOf returns the replacement mode as the configuration names
// it.
func replacementOf(mode string) string {
	if mode == state.ModeStartFirst {
		return "overlap"
	}
	return mode
}

// step returns the step of one application service that is placed on a
// server. hold states that a service which is held back is shown as
// such.
func (d *Draft) step(s *site, name string, compared map[string]Compared, hold bool) Step {
	step := Step{Service: name}
	for _, skipped := range s.unplanned {
		if skipped.Service == name {
			step.Action, step.Why = ActionNotPlanned, reasonFeature
			step.Reason = "the service uses the key " + skipped.Key + ": " + skipped.Feature + " are not planned yet" + milestone(skipped.Milestone)
			return step
		}
	}
	member, described := s.member(name)
	if !described {
		step.Action, step.Why = ActionNotSelected, reasonNotNamed
		step.Reason = "--services does not name the service; no record of the server describes its container"
		return step
	}
	step.Replacement = replacementOf(member.Container.Mode)
	step.Image, step.Hash, step.Needs = member.Container.Image, member.Container.Hash, slices.Clone(member.Needs)
	if member.NotSelected {
		step.Action, step.Why, step.Reason = ActionNotSelected, reasonNotNamed, "--services does not name the service; it keeps its container"
		return step
	}
	order := d.orders[s.server.Name]
	step.Place = slices.Index(order, name) + 1
	if d.pace.parallel {
		needs := map[string][]string{}
		for _, other := range s.members {
			needs[other.Name] = other.Needs
		}
		for at, stage := range staged(order, needs) {
			if slices.Contains(stage, name) {
				step.Stage = at + 1
			}
		}
	}
	switch {
	case d.request.Mode == ModeOffline:
		step.Action, step.Why, step.Reason = ActionUnknown, reasonOffline, "no server was read"
		step.Definition = member.Rendered
		return step
	case compared == nil:
		step.Action, step.Why, step.Reason = ActionUnknown, reasonUnobserved, "the server was not observed"
		return step
	}
	if entry, _, found := describing(s.obs.Records, name); found {
		step.Changes = settings(entry.Definition, member.Rendered)
	}
	observed := compared[name]
	step.Leftovers = observed.Leftovers
	if by := d.held[s.server.Name][name]; by != "" && hold {
		step.Action, step.Why, step.HeldBy = ActionHeld, reasonHeld, by
		step.Reason = "the service needs " + by + ", directly or through other services, and " + by + " is left as it is after an update that was interrupted or has failed"
		return step
	}
	step.Action, step.Why, step.Reason = reasoned(observed, member, s.obs.Records.Missing, step.Changes)
	return step
}

// milestone returns the words that name a milestone, or nothing.
func milestone(name string) string {
	if name == "" {
		return ""
	}
	return " (milestone " + name + ")"
}

// reasoned returns the action of a compared service with its reason.
func reasoned(observed Compared, member Member, first bool, changes []string) (Action, string, string) {
	switch observed.Action {
	case comparedCreate:
		if first {
			return ActionCreate, reasonFirst, "nothing of the project and environment is deployed on the server yet"
		}
		return ActionCreate, reasonNoContainer, "the service has no current container on the server"
	case comparedReplace:
		switch {
		case member.Recreate:
			return ActionReplace, reasonRecreate, "the release recreates every selected service whose container it did not create"
		case len(changes) > 0:
			return ActionReplace, reasonChanged, "these settings differ from the recorded definition: " + strings.Join(changes, ", ")
		}
		return ActionReplace, reasonNoMatch, "the current container does not match the release, or it does not run"
	case comparedRoutes:
		return ActionRoutes, reasonRoutes, "the current container runs and matches the release, and the routes of the service differ from those that the ingress holds: the ingress configuration is changed, and no container is replaced"
	case comparedRecord:
		return ActionRecord, reasonStopped, "the service is stopped on purpose: no container is created, and the kept container is removed when the definition changed"
	case comparedStop:
		return ActionRecord, reasonStop, "the service is stopped on purpose and its kept container runs: the stop is completed"
	case comparedUnchanged:
		if observed.Stopped {
			// A service that is stopped on purpose is never shown as
			// unchanged: the plan would not tell it from one that runs.
			return ActionRecord, reasonStoppedKept, "the service is stopped on purpose and has reached the stopped state: nothing is changed for it"
		}
		if observed.Leftovers > 0 {
			return ActionUnchanged, reasonLeftovers, "the current container runs and matches the release; leftover containers that are removed: " + strconv.Itoa(observed.Leftovers)
		}
		return ActionUnchanged, reasonMatches, "the current container runs and matches the release"
	}
	return ActionUnknown, reasonUnobserved, "the comparison of the service names no known action"
}

// Offline returns the plan of deploy --dry-run --offline (REL-042): the
// targeted servers with their order and their batches, and per server
// the services with their rendered definitions, their order and their
// replacement mode. No server was read, so every action is unknown.
//
// The errors are those of Prepare.
func Offline(r Request) (*Plan, error) {
	if r.Mode != ModeOffline {
		return nil, &InputError{Field: "mode", Problem: "is not that of an offline plan"}
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	all, err := sites(r)
	if err != nil {
		return nil, err
	}
	d := &Draft{request: r, project: text(r.Effective.Document, "project"), sites: all}
	// The release is decided from what the servers hold, so an offline
	// plan names none.
	stamp(all, Decision{})
	if err := d.arrange(); err != nil {
		return nil, err
	}
	for _, s := range all {
		if err := d.found(s, nil); err != nil {
			return nil, err
		}
	}
	plan := d.frame()
	size, err := d.pace.size(len(all))
	if err != nil {
		return nil, err
	}
	plan.Batches.Size, plan.Batches.List = size, batches(d.units, size)
	for i, s := range all {
		server := &plan.Servers[i]
		server.Status, server.CurrentUnknown = StatusOffline, true
		server.Steps = d.steps(s, nil)
		for number, batch := range plan.Batches.List {
			if slices.Contains(batch, s.server.Name) {
				server.Batch = number + 1
			}
		}
	}
	d.remarks(plan)
	return plan, nil
}

// notObserved returns the error of a deployment of which a targeted
// server was not observed: such a plan does not exist (REL-013).
func (d *Draft) notObserved() error {
	var names, causes []string
	for _, s := range d.sites {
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
		Message:  "the plan of the deployment cannot be computed: " + strings.Join(names, ", ") + " could not be observed",
		Scope:    exit.Scope{Server: names[0], Phase: "preflight"},
		Cause:    strings.Join(causes, "; "),
		Observed: "nothing was changed",
		Next: []exit.Action{
			{Action: "make the server reachable, or limit the deployment to the other servers with --servers, then deploy again", Command: "starshift deploy"},
		},
	}
}

// orUnknown returns a cause, or the statement that none was given.
func orUnknown(cause string) string {
	if cause == "" {
		return "no cause was stated"
	}
	return cause
}

// unordered returns the error of a placement, dependencies and a batch
// size that no order satisfies (REL-027, SVC-032). It names the services,
// the servers and the batch size.
func unordered(d *Draft, services, servers []string, size int, cause string) error {
	return &exit.StructuredError{
		Class: exit.InvalidConfiguration,
		Code:  exit.ConfigInvalid,
		Message: "no order of the servers satisfies the dependencies between the services " + strings.Join(services, ", ") +
			" on the servers " + strings.Join(servers, ", ") + " with a batch size of " + strconv.Itoa(size),
		Scope:    exit.Scope{Phase: "validate"},
		Cause:    cause + " (deploy.batch_size: " + d.pace.configured + ")",
		Observed: "nothing was changed",
		Next: []exit.Action{
			{Action: "raise deploy.batch_size so that these servers fit into one batch, place the services so that they do not need each other across servers, or remove a dependency, then check the configuration", Command: "starshift config validate"},
		},
	}
}
