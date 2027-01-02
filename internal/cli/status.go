package cli

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// commandStatus is the command that shows what the servers hold of the
// project and environment (docs/spec/14-operations.md, OPR-001).
const commandStatus = "status"

// The options of the command status.
const (
	optionContainers = "containers"
	optionAll        = "all"
)

// The schema identifiers of the documents of the command status.
const (
	schemaStatus     output.Schema = "status/v1"
	schemaContainers output.Schema = "containers/v1"
)

// observationLimit limits the observation of one server, after its
// connection was established (OPR-001).
const observationLimit = 30 * time.Second

// labelComponent is the label of the shared ingress objects of a server,
// and componentIngress its value on the ingress container
// (docs/spec/00-overview.md, section 4).
const (
	labelComponent   = "dev.starshift.component"
	componentIngress = "ingress"
)

// stepObserve is the step of the command on a server that is connected, a
// sentence with a place for the name of the server.
const stepObserve = "the server %s was being observed"

// notObserved is the observed state of the error of an end of the command
// for one server. The command changes nothing.
const notObserved = "the server was not observed to its end, and no server was changed"

func statusCommand() command {
	return command{
		name:     commandStatus,
		group:    groupEveryday,
		purpose:  "Show what the servers run",
		synopsis: "starshift status [--servers <selection>] [--services <selection>] [--containers [--all] [--release <id>]] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Shows what exists of the project and environment on every targeted\n" +
			"server, as the command observes it: for each server its current\n" +
			"release, its lock, a freeze, a run that was interrupted, hook entries\n" +
			"without a recorded outcome and whether it holds an ingress, and for each\n" +
			"service its state, the release and the health of its current container,\n" +
			"its containers and its leftovers. The state of a service and the health\n" +
			"of its container are separate values: a container is never shown as\n" +
			"ready because it runs. The command compares what the records state with\n" +
			"what it observes and reports each difference as a problem with its next\n" +
			"action: a service that is down or has no container, a service that is\n" +
			"being replaced while no operation holds the lock, a record that is\n" +
			"missing, a leftover, an unhealthy container, a container that no record\n" +
			"names, and a run that was interrupted. A value that could not be\n" +
			"observed is shown as unknown, never as a healthy value, and a server\n" +
			"that cannot be reached is shown with the reason while the others are\n" +
			"shown in full. With --containers the command lists the containers in\n" +
			"place of the tables, each with its role: current, successor, leftover,\n" +
			"task or unaccounted.\n" +
			"The command changes no server and asks for no confirmation: it takes no\n" +
			"lock, writes no audit entry, resolves no secret and works while another\n" +
			"operation holds the lock. The observation of one server is limited to\n" +
			"30s. The text form is no stable interface; programs use --output json.\n" +
			"This version does not read the ingress: the routes of a service with\n" +
			"routes and the state of an ingress that exists are shown as unknown.",
		options: []option{
			{name: optionContainers, kind: kindSwitch, def: "off", meaning: "List the containers in place of the status tables"},
			{name: optionAll, kind: kindSwitch, def: "off", meaning: "With --containers: include every container, whatever its state"},
			{name: optionRelease, kind: kindValue, value: "release", def: "none", meaning: "With --containers: limit the list to one release"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment", optionServices: "all services"},
		examples: []string{
			"starshift status",
			"starshift status --servers web --services web,worker",
			"starshift status --environment production --output json",
			"starshift status --containers --all",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every targeted server was observed, and no problem was found"},
			{class: exit.Usage, when: "The command line or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, or the connections could not be prepared"},
			{class: exit.Partial, when: "A targeted server, or a value on a reachable server, could not be observed; the others are shown"},
			{class: exit.ProblemsFound, when: "Every targeted server was observed, and at least one problem was found"},
		}, signalClasses("the command before every targeted server was observed")...),
		documents: []output.Declaration{
			{
				Schema:      schemaStatus,
				Description: "The result of the command status: the summary of releases across the targeted servers, one entry for each targeted server with its reachability, its releases, its lock, a freeze, an interrupted run, hook entries with an unknown outcome, the ingress, drift, the kept log tails and its services, each with its state, its containers and its health, and the problems that were found. Every member is present in every document, and a value that could not be observed is the word unknown.",
				Type:        reflect.TypeFor[statusDocument](),
			},
			{
				Schema:      schemaContainers,
				Description: "The result of the command status --containers: the containers of the project and environment on the targeted servers, each with its role, and with --all the containers that have a name of the project and environment and lack its labels.",
				Type:        reflect.TypeFor[containersDocument](),
			},
		},
		run: runStatus,
	}
}

// statusOptions is what the command line asks of the command status.
type statusOptions struct {
	containers bool
	all        bool
	// release limits the list of containers to one release, or is empty.
	release string
}

// readStatusOptions reads the options of the command and reports the
// usage errors that need no configuration (OPR-001).
func readStatusOptions(a *app, cmd *cobra.Command) (statusOptions, error) {
	var o statusOptions
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	o.containers, o.all = flag(optionContainers), flag(optionAll)
	if values := a.line.given[optionRelease]; len(values) > 0 {
		o.release = values[len(values)-1]
		if !state.ValidRelease(o.release) {
			return o, invalidValue(a.line.command, quote(o.release)+" is not a release identifier",
				"a release identifier has the form YYYYMMDD-HHMMSS-<8 hexadecimal characters>, such as 20261229-143015-3f9a1c2b; identifiers are not abbreviated")
		}
	}
	for name, given := range map[string]bool{optionAll: o.all, optionRelease: o.release != ""} {
		if given && !o.containers {
			return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given without --%s", name, optionContainers),
				"the option limits or extends the list of containers")
		}
	}
	return o, nil
}

// statusRun is one run of the command status.
type statusRun struct {
	a         *app
	r         *remote
	namespace state.Namespace
	options   statusOptions
	// values are the values of --services, and needsRecords states that
	// they name a service that only a record makes selectable.
	values       []string
	needsRecords bool
	shown        shownServices
}

func runStatus(a *app, cmd *cobra.Command) error {
	options, err := readStatusOptions(a, cmd)
	if err != nil {
		return err
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		namespace, err := state.NewNamespace(r.config.Project, r.environment)
		if err != nil {
			return fmt.Errorf("name the state of the project and environment: %w", err)
		}
		st := &statusRun{a: a, r: r, namespace: namespace, options: options, values: a.line.given[optionServices]}
		recorded, err := r.inventory.RecordedServices(st.values)
		if err != nil {
			return err
		}
		st.needsRecords = len(recorded) > 0
		if !st.needsRecords {
			// A selection that names declared services only is evaluated
			// before a server is contacted (CLI-007).
			if st.shown, err = selectShown(r.inventory, st.values, false, nil); err != nil {
				return err
			}
		}
		names := make([]string, 0, len(r.servers))
		for _, server := range r.servers {
			names = append(names, server.Name)
		}
		_ = a.messages.Notice(fmt.Sprintf("Observing the project %s, environment %s, on %s: %s.",
			namespace.Project(), namespace.Environment(), counted(len(names), "server"), strings.Join(names, ", ")))

		contacts, err := r.connect(ctx)
		if err != nil {
			return err
		}
		reached := newReach(contacts)
		sights := st.observe(ctx, watch(ctx, reached, contacts))
		// The connections are closed and the runtime directory is removed
		// before the result is reported, also after a signal.
		if err := reached.close(); err != nil {
			_ = a.messages.Warning(fmt.Sprintf("the engine streams of the invocation could not be closed in an orderly way: %v", err))
		}
		if err := r.close(ctx); err != nil {
			_ = a.messages.Warning(fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", err))
		}
		return st.end(ctx, sights)
	})
}

// observe observes every server that has a connection, as many at the
// same time as connections are established at the same time, and waits
// for all of them. A failure for one server does not stop the others
// (OPR-005).
func (st *statusRun) observe(ctx context.Context, servers []*watched) []*serverSight {
	sights := make([]*serverSight, len(servers))
	places := make(chan struct{}, st.r.dialer.Parallel())
	var group sync.WaitGroup
	for i, w := range servers {
		s := &serverSight{watched: w, inspected: map[string]engine.Container{}, at: st.a.inv.Now()}
		sights[i] = s
		if w.held == nil {
			continue
		}
		group.Go(func() {
			select {
			case places <- struct{}{}:
				defer func() { <-places }()
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				w.stopOpen(ctx)
				return
			}
			st.observeServer(ctx, s)
			s.at = st.a.inv.Now()
			if _, ended := stop.Reason(ctx); ended {
				// The end of the work ended the observation. It is the end
				// of the command and no error of the server.
				w.fail(ctx, ctx.Err(), stepObserve)
				s.cut = w.stopped
			}
		})
	}
	group.Wait()
	return sights
}

// observeServer observes one server over its shared connection, within
// the limit of one observation. It takes no lock and changes nothing. The
// engine is asked first: a server whose engine does not answer is not
// reachable. Every other source that cannot be read leaves its values
// unknown and does not keep the others from being read.
func (st *statusRun) observeServer(ctx context.Context, s *serverSight) {
	ctx, cancel := context.WithTimeout(ctx, observationLimit)
	defer cancel()
	docker := s.link.Engine
	info, err := docker.Info(ctx)
	if err != nil {
		s.reason = "the Docker Engine of the server did not answer: " + lock.Shown(err.Error())
		return
	}
	s.reachable, s.info = true, info
	s.project, s.serverWide, s.lockErr = s.locks(ctx, st.namespace)
	holder := ""
	if s.lockErr == nil && s.project.Held && s.project.Holder != nil {
		holder = s.project.Holder.Operation
	}
	if s.history, s.historyErr = s.held.History(ctx, st.namespace); s.historyErr == nil {
		s.derived = state.DeriveServer(s.history.Records, s.history.UncountedSeqs())
	}
	if s.survey, s.surveyErr = s.held.Survey(ctx, st.namespace, holder); s.surveyErr == nil {
		inspect := func(c engine.ContainerSummary) {
			// A container that was removed meanwhile, and one whose
			// inspection is not answered, is shown with what the listing
			// states and with an unknown health.
			if inspected, err := docker.ContainerInspect(ctx, c.ID); err == nil {
				s.inspected[c.ID] = inspected
			}
		}
		for _, service := range s.survey.Services {
			for _, c := range service.Containers {
				inspect(c.ContainerSummary)
			}
		}
		if st.options.containers {
			for _, c := range slices.Concat(s.survey.Tasks, s.survey.Unaccounted) {
				inspect(c)
			}
		}
		if !st.options.containers {
			s.labelled, s.labelledErr = s.held.InheritedLabels(ctx, st.namespace, s.survey, holder)
			for _, c := range s.labelled {
				if _, found := s.inspected[c.ID]; !found {
					inspect(c.ContainerSummary)
				}
			}
		}
	}
	s.open, s.gatesErr = openEntries(ctx, s.held.Reader, st.namespace)
	ingress, err := docker.ContainerList(ctx, map[string]string{labelComponent: componentIngress})
	// The ingress belongs to no project. A container of a project with its
	// label inherited it from an image.
	s.ingress, s.ingressOK = slices.DeleteFunc(ingress, func(c engine.ContainerSummary) bool { return c.Labels[deploy.LabelProject] != "" }), err == nil
	if st.options.all {
		// The containers that have a name of the project and environment
		// and lack its labels are found in the list of all containers.
		if s.others, err = docker.ContainerList(ctx, nil); err != nil && s.surveyErr == nil {
			s.surveyErr = err
		}
	}
}

// reasonOf returns why a server without a connection could not be
// reached.
func reasonOf(c *contact) string {
	switch {
	case c.err != nil && c.err.Cause != "":
		return c.err.Message + ": " + c.err.Cause
	case c.err != nil:
		return c.err.Message
	default:
		return "the connection to the server was not established before the command ended"
	}
}

// end reports the result of the run: on standard output the status or,
// with JSON output, the document of the command, and on standard error
// each error. When a signal ended the work, the exit class is that of the
// signal. Otherwise it is 5 when a targeted server, or a value on a
// reachable server, could not be observed, 7 when a problem was found,
// and 0 otherwise (OPR-001). A name of --services that neither the
// configuration nor a record of a targeted server knows is a usage error,
// reported after the servers were read (CLI-007).
func (st *statusRun) end(ctx context.Context, sights []*serverSight) error {
	a := st.a
	contacts := make([]*contact, 0, len(sights))
	for _, s := range sights {
		contacts = append(contacts, s.contact)
		if !s.reachable && s.reason == "" {
			s.reason = reasonOf(s.contact)
		}
	}
	running := ""
	if slices.ContainsFunc(sights, func(s *serverSight) bool { return s.cut }) {
		running = "; a fixed script that was reading may still run on a server, where it changes nothing"
	}
	ended := stopErrorOf(ctx, contacts, notObserved+running, "these servers were not observed to their end, and no server was changed"+running)
	if st.needsRecords && ended == nil {
		var recorded []string
		unread := false
		for _, s := range sights {
			if s.reachable && s.surveyErr == nil && s.historyErr == nil {
				recorded = append(recorded, recordedNames(s.survey, s.history)...)
			} else {
				unread = true
			}
		}
		shown, err := selectShown(st.r.inventory, st.values, true, recorded)
		if err != nil {
			if unread {
				// A server that was not read may know the name.
				_ = a.messages.Notice("A targeted server could not be read, so its records were not asked for the names of --" + optionServices + ".")
			}
			return err
		}
		st.shown = shown
		for _, name := range shown.undeclared {
			_ = a.messages.Notice(fmt.Sprintf("The service %s is not in the configuration; a record of a targeted server names it.", name))
		}
		for _, name := range shown.disabled {
			_ = a.messages.Notice(fmt.Sprintf("The service %s is disabled in the configuration; a record of a targeted server names it.", name))
		}
	} else if st.needsRecords {
		st.shown = shownServices{all: true}
	}

	view := &statusView{project: st.r.config.Project, environment: st.r.environment, inventory: st.r.inventory, document: st.r.effective.Document, shown: st.shown}
	servers := make([]statusServer, 0, len(sights))
	for _, s := range sights {
		servers = append(servers, view.server(s))
	}
	problems := view.problems(servers)

	var errs []*exit.StructuredError
	if ended != nil {
		errs = append(errs, ended)
	}
	unread := false
	for _, s := range sights {
		switch {
		case s.err != nil:
			errs, unread = append(errs, s.err), true
		case !s.reachable && !s.stopped:
			errs, unread = append(errs, unobserved(s.server.Name, "the Docker Engine", errors.New(s.reason))), true
		}
	}
	missed := view.unobserved
	if st.options.containers {
		// The list of containers needs the containers and the records of
		// the services, and no other value of a server (OPR-014).
		missed = nil
		for _, s := range sights {
			if s.reachable && s.surveyErr != nil {
				missed = append(missed, unobserved(s.server.Name, "the containers and the records of the services", s.surveyErr))
			}
		}
	}
	errs = append(errs, missed...)
	class := exit.Success
	switch {
	case ended != nil && ended.Code == exit.InterruptedSignal:
		class = ended.Class
	case ended != nil || unread || len(missed) > 0:
		class = exit.Partial
	case !st.options.containers && len(problems) > 0:
		class = exit.ProblemsFound
		errs = append(errs, problemsFound(problems))
	}

	var written error
	switch {
	case st.options.containers && a.form == outputJSON:
		written = output.WriteDocument(a.inv.Stdout, st.containersDocument(sights, errs, class))
	case st.options.containers:
		written = st.writeContainers(sights)
	case a.form == outputJSON:
		doc := statusDocument{Document: st.common(schemaStatus, errs, class), Releases: releasesOf(sights), Servers: servers, Problems: problems}
		written = output.WriteDocument(a.inv.Stdout, doc)
	default:
		written = writeStatus(&printer{w: a.inv.Stdout}, view, a.inv.Now(), releasesOf(sights), servers, problems)
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if len(errs) > 0 {
		// The exit class of the command stands, whether or not the result
		// could be written.
		return &reportedError{err: errs[0], class: class}
	}
	if written != nil {
		return fmt.Errorf("write the result of the command: %w", written)
	}
	return nil
}

// common returns the common members of a document of the command.
func (st *statusRun) common(schema output.Schema, errs []*exit.StructuredError, class exit.Class) output.Document {
	doc := st.a.newDocument(schema, st.a.line.command, errs)
	doc.Project = output.Optional(st.r.config.Project)
	doc.Environment = output.Optional(st.r.environment)
	for _, d := range st.r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	// The class of the command follows from the results of all servers,
	// and each error keeps the class that it leads to on its own.
	doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
	return doc
}

// problemsFound returns the one error of a run that found problems. The
// problems themselves are part of the result.
func problemsFound(problems []statusProblem) *exit.StructuredError {
	var kinds []string
	for _, problem := range problems {
		kind := string(problem.Kind) + " on " + problem.Server
		if problem.Service != nil {
			kind = string(problem.Kind) + " of " + *problem.Service + " on " + problem.Server
		}
		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return &exit.StructuredError{
		Class:    exit.ProblemsFound,
		Code:     exit.StatusProblems,
		Message:  "the status shows " + counted(len(problems), "problem"),
		Cause:    strings.Join(kinds, "; "),
		Observed: "every targeted server was observed; the command reads only, so no server was changed",
		Next:     []exit.Action{{Action: "take the next action that the status names for each problem, then look again", Command: "starshift status"}},
	}
}

// containerEntry is one container in the list of containers (OPR-014).
type containerEntry struct {
	Server    string            `json:"server"`
	Name      string            `json:"name"`
	ID        string            `json:"id"`
	Service   *string           `json:"service"`
	Release   *string           `json:"release"`
	Role      deploy.Role       `json:"role"`
	State     string            `json:"state"`
	ExitCode  *count            `json:"exit_code"`
	Health    healthState       `json:"health"`
	CreatedAt *output.Timestamp `json:"created_at"`
	Image     string            `json:"image"`
}

// unmanagedEntry is one container that has a name of the project and
// environment and lacks its labels. It is never treated as belonging to
// the project.
type unmanagedEntry struct {
	Server    string            `json:"server"`
	Name      string            `json:"name"`
	ID        string            `json:"id"`
	State     string            `json:"state"`
	CreatedAt *output.Timestamp `json:"created_at"`
	Image     string            `json:"image"`
}

// containersDocument is the JSON document of status --containers.
type containersDocument struct {
	output.Document
	Containers []containerEntry `json:"containers"`
	Unmanaged  []unmanagedEntry `json:"unmanaged"`
}

// listed returns the containers of the list of one server, and with --all
// the containers that are not managed. Without --all the list holds every
// running container, the current container of every service whatever its
// state, every successor and every leftover.
func (st *statusRun) listed(s *serverSight) (containers []containerEntry, unmanaged []unmanagedEntry) {
	if !s.reachable || s.surveyErr != nil {
		return nil, nil
	}
	add := func(c engine.ContainerSummary, role deploy.Role, service string) {
		running := c.State == engine.StateRunning || c.State == engine.StateRestarting
		wanted := st.options.all || running || role == deploy.RoleCurrent || role == deploy.RoleSuccessor || role == deploy.RoleLeftover
		release := c.Labels[deploy.LabelRelease]
		if !wanted || (service != "" && !st.shown.holds(service)) || (service == "" && !st.shown.all) || (st.options.release != "" && release != st.options.release) {
			return
		}
		entry := containerEntry{
			Server: s.server.Name, Name: lock.Shown(c.Name), ID: c.ID, Service: output.Optional(service), Release: output.Optional(release),
			Role: role, State: string(c.State), Health: healthUnknown, CreatedAt: output.OptionalTimestamp(c.Created), Image: digestOf(c.Image),
		}
		if inspected, found := s.inspected[c.ID]; found {
			entry.State, entry.Health = string(inspected.State), healthOf(inspected)
			if inspected.State == engine.StateExited || inspected.State == engine.StateDead {
				code := countOf(inspected.ExitCode)
				entry.ExitCode = &code
			}
		}
		containers = append(containers, entry)
	}
	for _, service := range s.survey.Services {
		for _, c := range service.Containers {
			add(c.ContainerSummary, c.Role, service.Name)
		}
	}
	for _, c := range s.survey.Tasks {
		service := c.Labels[deploy.LabelService]
		if service == "" {
			service = c.Labels[deploy.LabelTask]
		}
		add(c, deploy.RoleTask, service)
	}
	for _, c := range s.survey.Unaccounted {
		add(c, deploy.RoleUnaccounted, "")
	}
	prefix := st.namespace.Project() + "-" + st.namespace.Environment() + "-"
	for _, c := range s.others {
		if !st.options.all {
			break
		}
		if !strings.HasPrefix(c.Name, prefix) || (c.Labels[deploy.LabelProject] == st.namespace.Project() && c.Labels[deploy.LabelEnvironment] == st.namespace.Environment()) {
			continue
		}
		unmanaged = append(unmanaged, unmanagedEntry{
			Server: s.server.Name, Name: lock.Shown(c.Name), ID: c.ID, State: string(c.State), CreatedAt: output.OptionalTimestamp(c.Created), Image: digestOf(c.Image),
		})
	}
	return containers, unmanaged
}

// containersDocument returns the document of status --containers.
func (st *statusRun) containersDocument(sights []*serverSight, errs []*exit.StructuredError, class exit.Class) containersDocument {
	doc := containersDocument{Document: st.common(schemaContainers, errs, class), Containers: []containerEntry{}, Unmanaged: []unmanagedEntry{}}
	for _, s := range sights {
		containers, unmanaged := st.listed(s)
		doc.Containers = append(doc.Containers, containers...)
		doc.Unmanaged = append(doc.Unmanaged, unmanaged...)
	}
	return doc
}
