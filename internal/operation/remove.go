package operation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
	"github.com/brmnl/starshift/internal/removal"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// RemoveRequest is what the command "remove" is run from
// (docs/spec/14-operations.md, OPR-030).
type RemoveRequest struct {
	// Operation is the operation identifier of the invocation.
	Operation string
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Servers holds the targeted servers in the order of the inventory.
	Servers []inventory.Server
	// Services holds the values of --services. With one or more the
	// command acts in the service scope, and otherwise on the project and
	// environment as a whole.
	Services []string
	// Stateful holds the names that --stateful gives: stateful services
	// to remove as well, in the project scope.
	Stateful []string
	// DryRun prints the impact plan and changes nothing (OPR-032), and
	// Yes answers the confirmation (OPR-033).
	DryRun bool
	Yes    bool
	// Answers is the standard input, from which the answer to the
	// question is read.
	Answers io.Reader
	// Operator is the identity that the operator machine declares, and
	// ToolVersion the version of starshift.
	Operator    string
	ToolVersion string
	// LockWait is the value of --lock-wait (STA-010).
	LockWait time.Duration
	// Reach reaches the servers.
	Reach Reach
	// Events takes the events of the removal and asks its question.
	Events Reporter
	// Clock is the time of the removal. Nil means the clock of the system.
	Clock deploy.Clock
	// Engines is the record of the engine identities of the project. Nil
	// means that no identity is compared or recorded.
	Engines Engines

	// take takes the locks. Nil means lock.Take. Only the tests of this
	// package set it, to reach the locks of a run.
	take func(ctx context.Context, request lock.Request, servers []lock.Server) (*lock.Set, error)
}

// RemoveResult is the result of the command "remove".
type RemoveResult struct {
	Result
	// Removal is the impact plan that the command computed last: under
	// its locks where it took them, and before them otherwise. It is nil
	// when the command ended before it had one.
	Removal *removal.Plan
	// DryRun states that the command only printed its plan.
	DryRun bool
	// Done holds, by the name of their server, the objects that the
	// command deleted, and Remaining the objects of the plan that it did
	// not delete (OPR-035).
	Done      map[string][]removal.Object
	Remaining map[string][]removal.Object
}

// The steps of a removal that belong to no service.
const (
	stepRemoveNetwork output.Step = "remove_network"
	stepRemoveState   output.Step = "remove_state"
)

// removing is one run of Remove.
type removing struct {
	d       *deployment
	request RemoveRequest
	// scoped states the service scope.
	scoped bool
	// plan is the plan that was computed last, or nil.
	plan *removal.Plan
	// done holds the objects that were deleted on each server, and
	// touched the servers on which a change was made or may have been
	// made.
	done    map[string][]removal.Object
	touched map[string]bool
}

// Remove removes what was deployed of the project and environment on the
// targeted servers, in the service scope or in the project scope, and
// returns its result (docs/spec/14-operations.md, OPR-030 to OPR-035;
// docs/design/design.md, section 9.2).
//
//   - It reaches and checks every targeted server, as a deployment does,
//     observes what each holds without a lock, evaluates the names of
//     the command line against the configuration and the records, and
//     computes the impact plan. What this version does not remove is
//     refused here, with nothing changed.
//   - With DryRun it ends with the plan. A plan that deletes nothing ends
//     the command as well.
//   - It shows the plan and asks for the confirmation, which Yes gives,
//     before a lock is taken (OPR-033).
//   - It takes the lock of the project and environment on every targeted
//     server, or on none, and appends the start entry to the audit log of
//     each. It computes the plan again under the locks: a plan that
//     deletes an object which the confirmed plan did not contain refuses
//     the command with nothing changed (OPR-032).
//   - It processes the servers one after another: each service by the
//     procedure of its removal, the task containers, and in the project
//     scope the networks, the images and the state, the state last and
//     its directory, with the holder file of the lock, at the very end. A
//     step that fails stops the command, and the next server is not
//     started (OPR-035).
//   - It appends the end entry to the audit log of every server whose log
//     has the start entry, and releases the locks.
//
// Nothing records how far a removal came: the same command again observes
// what is left and completes the removal. ctx is the context of the work
// of the invocation: a signal and the limit of --timeout end it, and the
// removal then begins no further service and no further server.
func Remove(ctx context.Context, request RemoveRequest) RemoveResult {
	d, err := begin(Request{
		Operation: request.Operation,
		Plan: planner.Request{
			Effective: request.Effective,
			Inventory: request.Inventory,
			Scope:     inventory.Scope{Servers: request.Servers},
			Release:   planner.Release{Operator: request.Operator, ToolVersion: request.ToolVersion},
		},
		LockWait: request.LockWait,
		Yes:      request.Yes,
		Answers:  request.Answers,
		Servers:  request.Reach,
		Events:   request.Events,
		Clock:    request.Clock,
		Engines:  request.Engines,
		take:     request.take,
	})
	d.remove = &request
	r := &removing{d: d, request: request, scoped: len(request.Services) > 0, done: map[string][]removal.Object{}, touched: map[string]bool{}}
	if err != nil {
		d.fail(d.internal(err))
		return r.end(ctx)
	}
	d.emit(output.OperationStarted{Servers: d.names()})
	r.run(ctx)
	return r.end(ctx)
}

// run makes the steps of the removal up to its last change.
func (r *removing) run(ctx context.Context) {
	d := r.d
	if !d.connect(ctx) {
		return
	}
	shown, planned := r.compute(ctx)
	if !planned {
		return
	}
	r.plan = &shown
	if r.request.DryRun || shown.Empty() {
		if shown.Empty() && !r.request.DryRun {
			d.emit(output.Notice{Text: "Nothing of the project " + shown.Project + ", environment " + shown.Environment + ", is to be removed on the targeted servers."})
		}
		for _, s := range d.sites {
			d.finish(s, output.ServerUnchanged, "")
		}
		return
	}
	// The plan is shown and confirmed before a lock is taken (OPR-033,
	// docs/spec/15-cli-and-output.md, CLI-014).
	answer, err := d.request.Events.Confirm(ctx, output.Confirmation{Impact: shown.Lines(), Question: shown.Question(), Preset: r.request.Yes}, d.request.Answers)
	if err != nil {
		if d.stopped(ctx) {
			// The question was ended before it was answered: nothing was
			// confirmed, and nothing is changed.
			return
		}
		d.declined = answer == output.AnswerNo
		d.fail(d.refusal(err))
		return
	}
	if !d.lock(ctx) {
		return
	}
	d.begins(output.PhasePreflight)
	under, planned := r.compute(ctx)
	if !planned {
		d.ends(false)
		return
	}
	r.plan = &under
	if grown := removal.Grown(shown, under); len(grown) > 0 {
		if !r.request.Yes {
			d.fail(r.notConfirmed(grown))
			d.ends(false)
			return
		}
		// With --yes the impact that is computed under the lock is
		// printed and carried out (CLI-014).
		d.emit(output.Notice{Place: output.Place{Phase: output.PhasePreflight}, Text: "The servers changed since the plan was shown. The plan that is carried out:\n" + under.Text()})
	}
	if d.stopped(ctx) || !d.held(ctx) {
		d.ends(false)
		return
	}
	d.ends(true)
	r.rollout(ctx, under)
}

// held is what one targeted server was observed to hold, with what the
// refusals of the removal are decided from.
type held struct {
	observed removal.Observed
	// recorded holds the names of the services that a record of the
	// server names.
	recorded []string
	// routed names the services whose newest release record holds
	// routes, and site states that the ingress configuration of the
	// server holds a site of the project and environment.
	routed []string
	site   bool
	// unknown names the hook entries whose outcome is not known, each
	// with where it ran.
	unknown []string
}

// compute observes every targeted server, evaluates the names of the
// command line and returns the impact plan. It changes nothing. It
// reports one error for each server that could not be observed, and the
// refusals of the removal.
func (r *removing) compute(ctx context.Context) (removal.Plan, bool) {
	d := r.d
	if d.stopped(ctx) {
		return removal.Plan{}, false
	}
	found := make([]held, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		observed, err := r.observe(ctx, s)
		found[slices.Index(d.sites, s)] = observed
		return err
	})
	observed := true
	for index, s := range d.sites {
		var answered *exit.StructuredError
		var invalid *deploy.InputError
		switch err := errs[index]; {
		case err == nil:
			continue
		case d.stopped(ctx):
			return removal.Plan{}, false
		case errors.As(err, &invalid):
			d.fail(d.internal(err))
		case errors.As(err, &answered):
			d.fail(answered)
		default:
			// The server did not answer, or its state directory could
			// not be read: nothing is known about it, and nothing was
			// changed (OPR-035).
			d.fail(d.lostBefore(s.server.Name, err, r.phase()))
		}
		observed = false
	}
	if !observed {
		return removal.Plan{}, false
	}
	request, parts, err := r.selected(found)
	if err != nil {
		d.fail(d.refusal(err))
		return removal.Plan{}, false
	}
	refused := false
	for index, s := range d.sites {
		if len(found[index].unknown) > 0 {
			refused = true
			d.fail(r.outcomeUnknown(s.server.Name, found[index].unknown))
		}
	}
	if refused {
		return removal.Plan{}, false
	}
	parts = append(parts, r.routes(request, found)...)
	if len(parts) > 0 {
		d.fail(r.notBuilt(parts))
		return removal.Plan{}, false
	}
	views := make([]removal.Observed, 0, len(found))
	for _, server := range found {
		views = append(views, server.observed)
	}
	var names []string
	for _, service := range request.Services {
		names = append(names, service.Name)
	}
	d.services = names
	return removal.Compute(request, views), true
}

// phase returns the phase that the errors of an observation name.
func (r *removing) phase() output.Phase {
	if r.d.phase == "" {
		return output.PhasePreflight
	}
	return r.d.phase
}

// observe reads what one server holds of the project and environment:
// the survey, the release records, the gates of releases, the volumes
// and, in the project scope, every container of the server, the
// containers that stay with their networks, and the networks of the
// project and environment. It changes nothing.
func (r *removing) observe(ctx context.Context, s *site) (held, error) {
	d := r.d
	server := s.reached
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	found := held{observed: removal.Observed{Server: s.server.Name, ImageStore: s.observed.Info.ContainerdImageStore}}
	var err error
	if found.observed.Survey, err = server.Survey(ctx, d.namespace, ""); err != nil {
		return found, err
	}
	if found.observed.History, err = server.History(ctx, d.namespace); err != nil {
		return found, err
	}
	for _, service := range found.observed.Survey.Services {
		if service.File != "" {
			found.recorded = append(found.recorded, service.Name)
		}
	}
	// The records are the newest first, so the first record that holds a
	// service is the newest one of it.
	seen := map[string]bool{}
	for _, record := range found.observed.History.Records {
		for name, service := range record.Services {
			if !slices.Contains(found.recorded, name) {
				found.recorded = append(found.recorded, name)
			}
			if !seen[name] {
				seen[name] = true
				if routes := bytes.TrimSpace(service.Routes); len(routes) > 0 && string(routes) != "null" && string(routes) != "[]" {
					found.routed = append(found.routed, name)
				}
			}
		}
		for name := range record.Stateful {
			if !slices.Contains(found.recorded, name) {
				found.recorded = append(found.recorded, name)
			}
		}
	}
	slices.Sort(found.recorded)
	slices.Sort(found.routed)
	if err := r.gates(ctx, s, &found); err != nil {
		return found, err
	}
	requestCtx, cancel := server.Clock.WithTimeout(ctx, requestLimit)
	found.observed.Volumes, err = server.Engine.VolumeList(requestCtx, nil)
	cancel()
	if err != nil {
		return found, d.asked(s.server.Name, err)
	}
	if r.scoped {
		return found, nil
	}
	// The directory of the state of the project and environment is
	// deleted last, where it exists (STA-006).
	switch _, err := server.Reader.ReadDir(ctx, d.namespace.Dir()); {
	case err == nil:
		found.observed.Directory = true
	case !errors.Is(err, fs.ErrNotExist):
		return found, err
	}
	if found.site, err = server.Sited(ctx, d.namespace); err != nil {
		return found, err
	}
	labels := map[string]string{deploy.LabelProject: d.namespace.Project(), deploy.LabelEnvironment: d.namespace.Environment()}
	requestCtx, cancel = server.Clock.WithTimeout(ctx, requestLimit)
	found.observed.Networks, err = server.Engine.NetworkList(requestCtx, labels)
	cancel()
	if err != nil {
		return found, d.asked(s.server.Name, err)
	}
	requestCtx, cancel = server.Clock.WithTimeout(ctx, requestLimit)
	found.observed.Containers, err = server.Engine.ContainerList(requestCtx, nil)
	cancel()
	if err != nil {
		return found, d.asked(s.server.Name, err)
	}
	// The containers that the command never removes are inspected for
	// their networks: those without the labels of the project and
	// environment, and those that are not accounted for (OPR-031).
	stays := map[string]bool{}
	for _, c := range found.observed.Survey.Unaccounted {
		stays[c.ID] = true
	}
	for _, service := range found.observed.Survey.Services {
		for _, c := range service.Containers {
			if c.Role == deploy.RoleUnaccounted || service.Stateful {
				stays[c.ID] = true
			}
		}
	}
	for _, c := range found.observed.Containers {
		if c.Labels[deploy.LabelProject] == labels[deploy.LabelProject] && c.Labels[deploy.LabelEnvironment] == labels[deploy.LabelEnvironment] && !stays[c.ID] {
			continue
		}
		requestCtx, cancel := server.Clock.WithTimeout(ctx, requestLimit)
		inspected, err := server.Engine.ContainerInspect(requestCtx, c.ID)
		cancel()
		var gone *engine.NotFoundError
		switch {
		case errors.As(err, &gone):
			// The container was removed since the listing.
			continue
		case err != nil:
			return found, d.asked(s.server.Name, err)
		}
		found.observed.Outside = append(found.observed.Outside, inspected)
	}
	return found, nil
}

// gates reads the gates of the releases of a server: the files, and the
// entries whose outcome is not known. An entry is one in the state
// started, and every entry of a gate that cannot be read counts as one
// (design, sections 3.4 and 7.3).
func (r *removing) gates(ctx context.Context, s *site, found *held) error {
	d := r.d
	names, err := s.reached.Reader.ReadDir(ctx, d.namespace.HooksDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		file := d.namespace.HooksDir() + "/" + name
		found.observed.Gates = append(found.observed.Gates, file)
		data, err := s.reached.Reader.ReadFile(ctx, file)
		var large *script.TooLargeError
		var refused *script.RefusedError
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.As(err, &large), errors.As(err, &refused) && refused.Reason == script.RefusedFile:
			found.unknown = append(found.unknown, "every entry of the gate "+file+", which cannot be read")
			continue
		case err != nil:
			return err
		}
		gate, err := state.DecodeGate(file, data)
		if err != nil {
			found.unknown = append(found.unknown, "every entry of the gate "+file+", which cannot be read")
			continue
		}
		for _, entry := range gate.Entries {
			if entry.State == state.EntryStarted {
				found.unknown = append(found.unknown, "the pre-switch entry "+entry.Name+" of the release "+gate.Subject+", which ran on "+entry.Where)
			}
		}
	}
	return nil
}

// selected evaluates the names of the command line against the
// configuration and the records of the targeted servers
// (docs/spec/15-cli-and-output.md, CLI-007), and returns what the plan is
// computed for, with the parts that this version does not remove. The
// error is the usage error of a name that neither the configuration nor
// a record knows.
func (r *removing) selected(found []held) (removal.Request, []string, error) {
	d := r.d
	inv := r.request.Inventory
	request := removal.Request{Namespace: d.namespace, ServiceScope: r.scoped, Marks: map[string]removal.Mark{}}
	var recorded []string
	// stateful names the servers that hold the record of a stateful
	// service, by the name of the service.
	stateful := map[string][]string{}
	for _, server := range found {
		for _, name := range server.recorded {
			if !slices.Contains(recorded, name) {
				recorded = append(recorded, name)
			}
		}
		for _, service := range server.observed.Survey.Services {
			if service.Stateful {
				stateful[service.Name] = append(stateful[service.Name], server.observed.Server)
			}
		}
	}
	slices.Sort(recorded)
	var parts []string
	named := func(name string) {
		if servers := stateful[name]; len(servers) > 0 {
			parts = append(parts, "the stateful service "+name+" on "+strings.Join(servers, ", ")+": the removal of a stateful service")
		}
	}
	for _, service := range slices.Backward(inv.Services) {
		request.Order = append(request.Order, service.Name)
		if !service.Enabled {
			request.Marks[service.Name] = removal.MarkDisabled
		}
	}
	for _, name := range recorded {
		if _, declared := inv.Service(name); !declared {
			request.Marks[name] = removal.MarkNotDeclared
		}
	}
	if !r.scoped {
		if len(r.request.Stateful) == 0 {
			return request, nil, nil
		}
		selection, err := inv.SelectServices(r.request.Stateful, recorded)
		if err != nil {
			return request, nil, err
		}
		for _, service := range selection.Services {
			if !service.Stateful {
				return request, nil, r.notStateful(service.Name)
			}
			named(service.Name)
		}
		for _, name := range slices.Concat(selection.Disabled, selection.Undeclared) {
			named(name)
		}
		return request, parts, nil
	}
	selection, err := inv.SelectServices(r.request.Services, recorded)
	if err != nil {
		return request, nil, err
	}
	for _, service := range slices.Backward(selection.Services) {
		switch {
		case !service.Stateful:
			request.Services = append(request.Services, removal.Selected{Name: service.Name})
		case slices.Contains(selection.Named, service.Name):
			// A stateful service is selected only by its name: the word
			// all and a pattern do not select one (OPR-030).
			named(service.Name)
		}
	}
	for _, name := range selection.Disabled {
		named(name)
		request.Services = append(request.Services, removal.Selected{Name: name, Mark: removal.MarkDisabled})
	}
	for _, name := range selection.Undeclared {
		named(name)
		request.Services = append(request.Services, removal.Selected{Name: name, Mark: removal.MarkNotDeclared})
	}
	return request, parts, nil
}

// routes names the services in scope whose routes this version does not
// withdraw, with their servers.
func (r *removing) routes(request removal.Request, found []held) []string {
	var parts []string
	for _, server := range found {
		for _, name := range server.routed {
			service, held := server.observed.Survey.Service(name)
			inScope := !r.scoped || slices.ContainsFunc(request.Services, func(selected removal.Selected) bool { return selected.Name == name })
			if held && !service.Stateful && service.Recorded() && inScope {
				parts = append(parts, "the service "+name+" on "+server.observed.Server+" has routes in its release record: the withdrawal of routes from the ingress")
			}
		}
		if server.site {
			parts = append(parts, "the ingress configuration of "+server.observed.Server+" holds a site of the project and environment: the withdrawal of routes from the ingress")
		}
	}
	return parts
}

// notBuilt returns the refusal of a removal that needs a part which this
// version does not hold yet. Nothing was changed.
func (r *removing) notBuilt(parts []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.RemoveNotBuilt,
		Message:  "the removal needs what this version of starshift does not hold yet",
		Scope:    exit.Scope{Operation: r.d.request.Operation, Phase: string(r.phase())},
		Cause:    strings.Join(parts, "; "),
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "limit the removal with --services to services that this version removes, or use a later version of starshift, then run the command again", Command: "starshift remove"}},
	}
}

// notStateful returns the usage error of a name of --stateful that the
// configuration declares as an application service.
func (r *removing) notStateful(name string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageInvalidValue,
		Message:  "--stateful names the application service " + name,
		Scope:    exit.Scope{Operation: r.d.request.Operation},
		Cause:    "the option names stateful services that a removal of the project and environment removes as well; an application service is removed without it",
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "leave the name out, or remove the service alone", Command: "starshift remove --services " + name}},
	}
}

// outcomeUnknown returns the refusal of a removal while a hook entry of
// the project and environment has an unknown outcome on a server
// (docs/spec/13-hooks.md, HKS-015).
func (r *removing) outcomeUnknown(server string, entries []string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.HookOutcomeUnknown,
		Message:  "a hook entry of the project and environment has an unknown outcome on " + server,
		Scope:    exit.Scope{Server: server, Operation: r.d.request.Operation, Phase: string(r.phase())},
		Cause:    "the outcome is not known of " + strings.Join(entries, "; "),
		Observed: nothingChanged + " on any server",
		Next: []exit.Action{
			{Action: "state that the entry completed", Command: "starshift recover --hooks completed"},
			{Action: "or let the entry run again", Command: "starshift recover --hooks rerun"},
		},
	}
}

// notConfirmed returns the refusal of a plan that was computed under the
// lock and deletes what the confirmed plan did not contain (OPR-032).
func (r *removing) notConfirmed(grown map[string][]removal.Object) *exit.StructuredError {
	var beyond []string
	for _, s := range r.d.sites {
		for _, object := range grown[s.server.Name] {
			beyond = append(beyond, object.Line()+" on "+s.server.Name)
		}
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.PlanNotConfirmed,
		Message:  "the plan deletes what was not confirmed: " + strings.Join(beyond, "; "),
		Scope:    exit.Scope{Operation: r.d.request.Operation, Phase: string(output.PhasePreflight)},
		Cause:    "the servers changed between the plan that was shown and the plan that was computed under the lock",
		Observed: nothingChanged,
		Next:     []exit.Action{{Action: "read the plan and run the command again", Command: "starshift remove"}},
	}
}

// rollout removes what the plan holds, one server after another. After a
// server on which a step failed, no further server is started (OPR-035).
func (r *removing) rollout(ctx context.Context, plan removal.Plan) {
	d := r.d
	d.begins(output.PhaseRollout)
	stop := false
	for _, s := range d.sites {
		planned, _ := plan.Server(s.server.Name)
		switch {
		case stop || d.stopped(ctx):
			stop = true
			d.finish(s, output.ServerNotStarted, "")
		case planned.Empty():
			d.finish(s, output.ServerUnchanged, "nothing to remove")
		default:
			d.emit(output.ServerStarted{Place: output.Place{Phase: output.PhaseRollout, Server: s.server.Name}})
			stop = !r.removeOn(ctx, s, planned)
		}
	}
	d.ends(!stop)
}

// removeOn removes what the plan holds of one server, in the order of
// OPR-035: the services, the task containers, and in the project scope
// the networks, the images and the state. It reports whether everything
// was removed.
func (r *removing) removeOn(ctx context.Context, s *site, planned removal.Server) bool {
	d := r.d
	name := s.server.Name
	place := output.Place{Phase: output.PhaseRollout, Server: name}
	// deleted notes the objects of the plan that a step deleted.
	deleted := func(match func(removal.Object) bool) {
		for _, object := range planned.Removed {
			if match(object) {
				r.done[name] = append(r.done[name], object)
			}
		}
	}
	// ended settles the server after a step that did not complete.
	ended := func(failure *exit.StructuredError, lost bool) bool {
		outcome := output.ServerFailed
		switch {
		case lost && r.touched[name]:
			outcome = output.ServerUnknown
		case r.touched[name]:
			outcome = output.ServerPartial
		}
		detail := ""
		if failure != nil {
			d.fail(failure)
			detail = failure.Message
		}
		d.finish(s, outcome, detail)
		return false
	}
	// halted settles the server when the work of the invocation ended
	// between two steps: nothing further begins.
	halted := func() bool {
		if !d.stopped(ctx) {
			return false
		}
		outcome := output.ServerNotStarted
		if r.touched[name] {
			outcome = output.ServerPartial
		}
		d.finish(s, outcome, "the work of the invocation ended before the removal was complete")
		return true
	}
	touch := func(changed bool) {
		if changed {
			r.touched[name], d.changed = true, true
		}
	}
	// tails holds the log tails that the procedures of this server kept.
	var tails []string

	for _, service := range planned.Services() {
		if halted() {
			return false
		}
		at := output.Place{Phase: output.PhaseRollout, Server: name, Service: service}
		d.emit(output.ServiceStarted{Place: at})
		outcome, err := s.reached.Remove(ctx, deploy.Target{Namespace: d.namespace, Name: service})
		touch(outcome.Changed)
		tails = append(tails, outcome.KeptLogs...)
		d.emit(output.ServiceFinished{Place: at, Outcome: serviceOutcome(outcome.Result)})
		s.result.Services = append(s.result.Services, Service{Name: service, Outcome: serviceOutcome(outcome.Result)})
		if err != nil {
			return ended(r.failed(name, service, err))
		}
		deleted(func(o removal.Object) bool { return o.Service == service && o.Detail != "task container" })
	}
	for _, task := range planned.Tasks() {
		if halted() {
			return false
		}
		outcome, err := s.reached.ClearTask(ctx, d.namespace, task)
		touch(outcome.Changed)
		tails = append(tails, outcome.KeptLogs...)
		if err != nil {
			return ended(r.failed(name, task.Labels[deploy.LabelService], err))
		}
		deleted(func(o removal.Object) bool { return o.Kind == removal.KindContainer && o.ID == task.ID })
	}
	for _, network := range planned.Networks() {
		if halted() {
			return false
		}
		d.emit(output.StepStarted{Place: place, Step: stepRemoveNetwork})
		err := s.reached.RemoveNetwork(ctx, network)
		d.emit(output.StepFinished{Place: place, Step: stepRemoveNetwork, State: stateOf(err)})
		touch(changedBy(err))
		if err != nil {
			return ended(r.failed(name, "", err))
		}
		deleted(func(o removal.Object) bool { return o.Kind == removal.KindNetwork && o.ID == network.ID })
	}
	for _, reference := range planned.Images() {
		if halted() {
			return false
		}
		d.emit(output.StepStarted{Place: place, Step: output.StepRemoveImage})
		gone, err := s.reached.RemoveImage(ctx, reference)
		d.emit(output.StepFinished{Place: place, Step: output.StepRemoveImage, State: stateOf(err)})
		touch(changedBy(err))
		switch {
		case err != nil:
			return ended(r.failed(name, "", err))
		case !gone:
			// A container uses the image at this moment: it stays, and
			// nothing deletes it later (OPR-031, F-542).
			d.emit(output.Warned{Place: place, Code: warningImageKept, Message: "the image " + reference + " on " + name + " is in use by a container and was not deleted"})
		default:
			deleted(func(o removal.Object) bool { return o.Kind == removal.KindImage && o.Name == reference })
		}
	}
	files := planned.Files()
	if len(files) > 0 {
		// The state of the project and environment is deleted: the log
		// tails that this removal kept of the containers that it cleared
		// go with it, before the files of the plan.
		files = append(slices.DeleteFunc(tails, func(tail string) bool { return slices.Contains(files, tail) }), files...)
	}
	for _, file := range files {
		if halted() {
			return false
		}
		d.emit(output.StepStarted{Place: place, Step: stepRemoveState})
		err := s.reached.RemoveState(ctx, file)
		d.emit(output.StepFinished{Place: place, Step: stepRemoveState, State: stateOf(err)})
		touch(changedBy(err))
		if err != nil {
			return ended(r.failed(name, "", err))
		}
		deleted(func(o removal.Object) bool { return o.Kind == removal.KindState && o.Name == file })
	}
	// The directory of the state goes last, with the holder file of the
	// lock: no file of the project and environment is changed after it,
	// and the release of the lock writes no holder file (STA-006).
	if directory := planned.Directory(); directory != "" {
		if halted() {
			return false
		}
		d.emit(output.StepStarted{Place: place, Step: stepRemoveState})
		err := s.reached.RemoveStateDirectory(ctx, d.namespace)
		d.emit(output.StepFinished{Place: place, Step: stepRemoveState, State: stateOf(err)})
		touch(changedBy(err))
		if err != nil {
			return ended(r.failed(name, "", err))
		}
		deleted(func(o removal.Object) bool { return o.Kind == removal.KindDirectory && o.Name == directory })
	}
	detail := ""
	if planned.Present {
		detail = "the project and environment are still present on this server"
	}
	d.finish(s, output.ServerSucceeded, detail)
	return true
}

// warningImageKept is the code of the warning that an image of the plan
// was in use when it was to be deleted, and stays.
const warningImageKept output.WarningCode = "remove.image_in_use"

// changedBy reports whether a step that ended with the error may have
// changed the server: it did, unless the step stopped before its request
// was sent.
func changedBy(err error) bool {
	var stopped *deploy.UnknownError
	if errors.As(err, &stopped) {
		return stopped.Changed
	}
	return true
}

// failed returns the error of a step of the removal on a server as the
// command reports it, and whether the server was lost: what it holds is
// then not known.
func (r *removing) failed(server, service string, err error) (*exit.StructuredError, bool) {
	d := r.d
	var stopped *deploy.UnknownError
	var reported *exit.StructuredError
	touched := r.touched[server]
	switch {
	case errors.As(err, &stopped):
		if !touched {
			return d.lost(server, stopped, exit.Refused, "nothing was changed on the server"), true
		}
		return d.lost(server, stopped, exit.Partial, "what the server holds is not known: a request that it had received is not held back"), true
	case errors.As(err, &reported):
		failure := *reported
		if failure.Code == exit.EngineRequestFailed && failure.Class == exit.Refused {
			// A step failed under the lock, after the confirmation: it
			// is a failure and no refusal (OPR-030).
			failure.Class = exit.Failed
		}
		if failure.Scope.Phase == "" {
			failure.Scope.Phase = string(output.PhaseRollout)
		}
		if failure.Scope.Operation == "" {
			failure.Scope.Operation = d.request.Operation
		}
		return &failure, false
	}
	class, observed := exit.Failed, "nothing was removed on the server before"
	if touched {
		class, observed = exit.Partial, "the removal on the server was completed in part; the summary lists what was removed and what remains"
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.RemoveStepFailed,
		Message:  "a step of the removal failed on " + server,
		Scope:    exit.Scope{Server: server, Service: service, Operation: d.request.Operation, Phase: string(output.PhaseRollout)},
		Cause:    err.Error(),
		Observed: observed,
		Next: []exit.Action{
			{Action: "see what the server holds", Command: "starshift status"},
			{Action: "correct the cause, then run the command again: it observes what is left and completes the removal", Command: "starshift remove"},
		},
	}, false
}

// end appends the end entries of the audit log, releases the locks and
// returns the result. What it has begun is completed whatever becomes of
// ctx.
func (r *removing) end(ctx context.Context) RemoveResult {
	d := r.d
	work := context.WithoutCancel(ctx)
	// A server without an outcome was not started.
	for _, s := range d.sites {
		d.finish(s, output.ServerNotStarted, "")
	}
	// The end of the work of the invocation is reported once.
	if d.halt != nil {
		d.fail(r.halted())
	}
	d.closing(work)
	result := RemoveResult{Result: d.result(d.class()), Removal: r.plan, DryRun: r.request.DryRun, Done: r.done, Remaining: map[string][]removal.Object{}}
	if r.plan != nil && !r.request.DryRun {
		for _, server := range r.plan.Servers {
			for _, object := range server.Removed {
				if !slices.Contains(r.done[server.Name], object) {
					result.Remaining[server.Name] = append(result.Remaining[server.Name], object)
				}
			}
		}
	}
	return result
}

// closing makes the finalise phase of a command that releases its locks
// after its last change and has nothing else to close: it appends the end
// entry to the audit log of every server whose log has the start entry,
// and releases the locks. A step of it that fails is a warning, and where
// the change is complete on every targeted server, it is a later step that
// failed (CLI-029).
func (d *deployment) closing(work context.Context) {
	if d.set == nil {
		return
	}
	d.begins(output.PhaseFinalise)
	class := d.class()
	now := d.clock.Now()
	done := true
	var audited []*site
	for _, s := range d.sites {
		if s.audited {
			audited = append(audited, s)
		}
	}
	for at, err := range each(audited, func(s *site) error {
		entry := audit.Result{Outcome: audit.Outcome(s.result.Outcome), ExitClass: class, Duration: max(now.Sub(s.began), 0), Error: d.code(s)}
		return audit.End(work, d.auditLog(s), d.entry(""), entry)
	}) {
		if err != nil {
			done = false
			d.endNotAppended(audited[at].server.Name, err, class)
		}
	}
	for _, s := range d.sites {
		d.emit(output.StepStarted{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock})
	}
	failures := d.release(work)
	for _, s := range d.sites {
		finished := output.StepFinished{Place: output.Place{Phase: output.PhaseFinalise, Server: s.server.Name}, Step: output.StepReleaseLock, State: output.StateDone}
		if failure := failures[s.server.Name]; failure != nil {
			done = false
			finished.State = output.StateFailed
			d.emit(finished)
			d.notReleased(s.server.Name, failure, class)
			continue
		}
		d.emit(finished)
	}
	d.endHold(nil)
	d.set = nil
	d.ends(done)
}

// asked returns the error of a request of the observation to the engine
// of a server as the command reports it: an answer that is an error
// refuses the command, and a request without an answer is returned as it
// is, for a server that cannot be observed.
func (d *deployment) asked(server string, err error) error {
	var unanswered *engine.NoAnswerError
	if err == nil || errors.As(err, &unanswered) {
		return err
	}
	phase := d.phase
	if phase == "" {
		phase = output.PhasePreflight
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.EngineRequestFailed,
		Message:  "what " + server + " holds could not be observed",
		Scope:    exit.Scope{Server: server, Operation: d.request.Operation, Phase: string(phase)},
		Cause:    err.Error(),
		Observed: nothingChanged,
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check --servers " + server},
			{Action: "then run the command again", Command: d.command()},
		},
	}
}

// halted returns the error of a removal that the work of the invocation
// ended before it was complete: a signal, with the class of the signal,
// or the limit of --timeout (docs/spec/15-cli-and-output.md, CLI-009 and
// CLI-032). It is one error for the command.
func (r *removing) halted() *exit.StructuredError {
	d := r.d
	var partial, unstarted []string
	for _, s := range d.sites {
		switch s.result.Outcome {
		case output.ServerPartial, output.ServerUnknown:
			partial = append(partial, s.server.Name)
		case output.ServerNotStarted, output.ServerFailed:
			unstarted = append(unstarted, s.server.Name)
		default:
		}
	}
	none := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	observed := "servers on which the removal was completed in part: " + none(partial) + "; servers on which nothing was removed: " + none(unstarted)
	scope := exit.Scope{Operation: d.request.Operation, Phase: string(d.haltPhase)}
	next := []exit.Action{{Action: "run the command again: it observes what is left and completes the removal", Command: "starshift remove"}}
	if d.halt.Signal != 0 {
		return &exit.StructuredError{
			Class:    d.halt.Signal.Class(),
			Code:     exit.InterruptedSignal,
			Message:  "the removal was stopped in the phase " + string(d.haltPhase) + ", because a signal arrived",
			Scope:    scope,
			Cause:    d.halt.Error(),
			Observed: observed,
			Next:     next,
		}
	}
	class := d.class()
	if class != exit.Partial {
		class = exit.Failed
	}
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.TimeoutInvocation,
		Message:  "the removal was stopped in the phase " + string(d.haltPhase) + ", because the limit of --timeout was reached",
		Scope:    scope,
		Cause:    d.halt.Error(),
		Observed: observed,
		Next:     append([]exit.Action{{Action: "give the removal more time with --timeout"}}, next...),
	}
}
