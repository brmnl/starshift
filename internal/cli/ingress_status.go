package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	checks "github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// commandIngressStatus shows the shared ingress of each selected server
// (docs/spec/06-ingress.md, ING-040).
const commandIngressStatus = commandIngress + " status"

// optionInternalCA is the option of the command that prints the root
// certificates of the internal certificate authorities.
const optionInternalCA = "internal-ca"

// schemaIngressStatus identifies the document of the command.
const schemaIngressStatus output.Schema = "ingress-status/v1"

func ingressStatusCommand() command {
	return command{
		name:     commandIngressStatus,
		group:    groupServers,
		purpose:  "Show the shared ingress of servers",
		synopsis: "starshift ingress status [--servers <selection>] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Shows the shared ingress of each selected server, as the command\n" +
			"observes it: its state, its image with the versions of Caddy and of the\n" +
			"switch module, its port bindings, the settings in effect and how they\n" +
			"differ from the configuration, the active generation, the host names of\n" +
			"every project on the server, and for the project and environment of the\n" +
			"configuration each route with its container, its state and the state of\n" +
			"its certificate. Findings of the ingress are shown with their remedy. A\n" +
			"value that could not be observed is shown as unknown, never as an\n" +
			"earlier value.\n" +
			"The command changes no server and asks for no confirmation: it takes no\n" +
			"lock and repairs nothing. The observation of one server is limited to\n" +
			"30s. It asks the registry of the image once which digest the tag of the\n" +
			"line names now, and pulls nothing. The text form is no stable\n" +
			"interface; programs use --output json.\n" +
			"This version does not print the root certificate of an internal\n" +
			"certificate authority (--internal-ca), and does not show the issuer and\n" +
			"the expiry of a certificate.",
		options: []option{
			{name: optionInternalCA, kind: kindSwitch, def: "off", meaning: "Print the root certificate of the internal certificate authority of each server; not available in this version"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment"},
		examples: []string{
			"starshift ingress status",
			"starshift ingress status --servers web1 --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every selected server was read, and no problem was found; findings of the severity info or warning are no problems"},
			{class: exit.Usage, when: "The command line or a selection is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, the connections could not be prepared, or --internal-ca was given"},
			{class: exit.Partial, when: "A selected server, or a value on a reachable server, could not be read; the others are shown"},
			{class: exit.ProblemsFound, when: "Every selected server was read, and on one the ingress is missing although the configuration places a route there, does not run, or was interrupted in its last change, or a blocking finding applies"},
		}, signalClasses("the command before every selected server was read")...),
		documents: []output.Declaration{{
			Schema:      schemaIngressStatus,
			Description: "The result of the command ingress status: one entry for each selected server with its reachability and the state, the image, the bindings, the settings, the active generation, the host names, the routes and the findings of its shared ingress. Every member is present in every document, and a value that could not be observed is the word unknown.",
			Type:        reflect.TypeFor[ingressStatusDocument](),
		}},
		run: runIngressStatus,
	}
}

// certificateState is the state of a certificate (TLS-010). The states
// form a closed enumeration. The state supplied comes with supplied
// certificates.
type certificateState string

func certificateStates() []certificateState {
	return []certificateState{
		certificateState(ingress.CertificateIssued), certificateState(ingress.CertificatePending), "supplied",
		certificateState(ingress.CertificateInternal), certificateState(ingress.CertificateNone), certificateState(ingress.CertificateUnknown),
	}
}

// ingressModule is the switch module of a running ingress, and
// ingressComponent a further module of it.
type ingressModule struct {
	Line           count  `json:"line"`
	Version        string `json:"version"`
	SupportedLines []int  `json:"supported_lines"`
}

type ingressComponent struct {
	Name    string  `json:"name"`
	Version *string `json:"version"`
}

// ingressImage is the image of an ingress.
type ingressImage struct {
	// Reference and Digest are those of the recorded image, and Tag the
	// precise tag of an image of the project.
	Reference *string `json:"reference"`
	Digest    *string `json:"digest"`
	Tag       *string `json:"tag"`
	// Follows is the tag of the line that the image follows, or null for a
	// fixed image, and Latest the digest that the tag names now.
	Follows  *string `json:"follows"`
	Latest   *string `json:"latest_digest"`
	Replaced *string `json:"replaced"`

	CaddyVersion   string             `json:"caddy_version"`
	MinimumCaddy   string             `json:"minimum_caddy_version"`
	SwitchModule   ingressModule      `json:"switch_module"`
	FurtherModules []ingressComponent `json:"further_modules"`
}

// ingressSetting is one setting in effect. Configured is the value of the
// configuration where it differs, and null otherwise.
type ingressSetting struct {
	Key        string  `json:"key"`
	Value      string  `json:"value"`
	Configured *string `json:"configured"`
}

// ingressHosts is one project and environment with its host names.
type ingressHosts struct {
	Project     string   `json:"project"`
	Environment string   `json:"environment"`
	Hosts       []string `json:"hosts"`
}

// ingressCertificate is the certificate of one host name.
type ingressCertificate struct {
	Host  string           `json:"host"`
	State certificateState `json:"state"`
	// Errors holds the most recent issuance errors of a pending one.
	Errors []string `json:"errors"`
}

// ingressRoute is one route of the project and environment.
type ingressRoute struct {
	Service string   `json:"service"`
	Hosts   []string `json:"hosts"`
	Paths   []string `json:"paths"`
	// Container and Alias name the container to which the route leads, and
	// are null for a route that answers 503.
	Container    *string              `json:"container"`
	Alias        *string              `json:"upstream_alias"`
	State        routeState           `json:"state"`
	TLS          string               `json:"tls"`
	Certificates []ingressCertificate `json:"certificates"`
}

// ingressServer is the ingress of one selected server.
type ingressServer struct {
	Name              string            `json:"name"`
	Reachability      reachability      `json:"reachability"`
	UnreachableReason *string           `json:"unreachable_reason"`
	ObservedAt        output.Timestamp  `json:"observed_at"`
	State             observedState     `json:"state"`
	Problem           *string           `json:"problem"`
	StartedAt         *output.Timestamp `json:"started_at"`
	RestartCount      *count            `json:"restart_count"`
	Image             *ingressImage     `json:"image"`
	Bindings          []string          `json:"bindings"`
	Settings          []ingressSetting  `json:"settings"`
	Generation        *count            `json:"generation"`
	Projects          []ingressHosts    `json:"projects"`
	Routes            []ingressRoute    `json:"routes"`
	Findings          []findingEntry    `json:"findings"`
	// Unobserved names the sources that could not be read: the values from
	// them are unknown, or missing from a list.
	Unobserved []string `json:"unobserved"`
}

// ingressStatusDocument is the JSON document of the command.
type ingressStatusDocument struct {
	output.Document
	Servers []ingressServer `json:"servers"`
}

// ingressSight is what the command observed of one selected server.
type ingressSight struct {
	*watched
	at        time.Time
	reachable bool
	reason    string
	// cut states that the end of the work ended the observation.
	cut bool
	// placed states that the configuration places a route on the server.
	placed bool
	// report is what the ingress showed, or err why it could not be read.
	report ingress.Report
	err    error
	// findings are those of the report and of the server.
	findings []checks.Finding
}

// ingressStatusRun is one run of the command.
type ingressStatusRun struct {
	a         *app
	r         *remote
	namespace state.Namespace
	settings  ingress.Config
}

func runIngressStatus(a *app, cmd *cobra.Command) error {
	if set, err := cmd.Flags().GetBool(optionInternalCA); err == nil && set {
		if len(a.line.given[optionOutput]) > 0 && a.form == outputJSON {
			return conflictingOptions(a.line.command, "--"+optionOutput+" json is given together with --"+optionInternalCA, "the certificates are printed in PEM form and with nothing else")
		}
		return ingressNotBuilt(a.line.command, "--"+optionInternalCA+": the root certificate of the internal certificate authority (TLS-012)")
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		namespace, err := state.NewNamespace(r.config.Project, r.environment)
		if err != nil {
			return fmt.Errorf("name the state of the project and environment: %w", err)
		}
		// A key that this version does not apply is none of an ingress that
		// exists: the command shows what is in effect.
		settings, _, err := ingress.ConfigOf(r.effective.Document)
		if err != nil {
			return fmt.Errorf("read the settings of the shared ingress: %w", err)
		}
		st := &ingressStatusRun{a: a, r: r, namespace: namespace, settings: settings}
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

// ingressNotBuilt returns the refusal of a command of the shared ingress
// that needs a part which this version does not hold.
func ingressNotBuilt(cmd *command, part string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.IngressNotBuilt,
		Message:  "this version of starshift does not hold a part that the command needs",
		Cause:    part,
		Observed: nothingDone,
		Next:     append([]exit.Action{{Action: "run the command without this part, or use a later version of starshift"}}, helpOf(cmd)...),
	}
}

// hostsOn returns the host names of the routes that the configuration
// places on a server, in ascending order and each once.
func hostsOn(r *remote, server string) []string {
	hosts := map[string]bool{}
	for _, service := range r.inventory.Services {
		if !service.Enabled || !slices.Contains(service.Servers, server) {
			continue
		}
		routes := valueAt(r.effective.Document, "services", service.Name, "routes")
		if routes == nil {
			continue
		}
		for _, route := range routes.Items {
			named := valueAt(route, "hosts")
			if named == nil {
				continue
			}
			for _, host := range named.Items {
				if host != nil && host.Kind == config.KindScalar {
					hosts[host.Text] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(hosts))
}

// observe observes every server that has a connection, as many at the
// same time as connections are established at the same time. A failure for
// one server does not stop the others.
func (st *ingressStatusRun) observe(ctx context.Context, servers []*watched) []*ingressSight {
	sights := make([]*ingressSight, len(servers))
	places := make(chan struct{}, st.r.dialer.Parallel())
	var group sync.WaitGroup
	for i, w := range servers {
		s := &ingressSight{watched: w, at: st.a.inv.Now()}
		sights[i] = s
		hosts := hostsOn(st.r, w.server.Name)
		s.placed = len(hosts) > 0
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
			st.observeServer(ctx, s, hosts)
			s.at = st.a.inv.Now()
			if _, ended := stop.Reason(ctx); ended {
				w.fail(ctx, ctx.Err(), stepObserve)
				s.cut = w.stopped
			}
		})
	}
	group.Wait()
	return sights
}

// observeServer observes the ingress of one server within the limit of one
// observation. It takes no lock and changes nothing.
func (st *ingressStatusRun) observeServer(ctx context.Context, s *ingressSight, hosts []string) {
	ctx, cancel := context.WithTimeout(ctx, observationLimit)
	defer cancel()
	info, err := s.link.Engine.Info(ctx)
	if err != nil {
		s.reason = "the Docker Engine of the server did not answer: " + lock.Shown(err.Error())
		return
	}
	s.reachable = true
	shared := &ingress.Server{
		Name: s.server.Name, Engine: s.link.Engine, Reader: script.Reader{Runner: s.link.Runner, Root: state.Dir},
		Clock: deploy.SystemClock{}, Root: state.Dir, ACME: st.a.inv.hooks.acme,
	}
	repository := ingress.Repository
	if st.a.inv.hooks.ingressRepository != "" {
		repository = st.a.inv.hooks.ingressRepository
	}
	s.report, s.err = shared.Report(ctx, ingress.Question{Config: st.settings, Namespace: st.namespace, Hosts: hosts, Repository: repository})
	if s.err == nil && (s.placed || s.report.State != ingress.NotInstalled) {
		s.findings = append(s.findings, shared.Kernel(info.Kernel)...)
	}
	s.findings = append(s.findings, s.report.Findings...)
}

// problem returns what is wrong with the ingress of a server that was
// read, in one sentence, or nothing. Blocking findings are named by their
// identifiers.
func (s *ingressSight) problem() string {
	switch s.report.State {
	case ingress.NotInstalled:
		if s.placed {
			return "no ingress is installed, although the configuration places a route on the server; a deployment creates it"
		}
	case ingress.Interrupted:
		return s.report.Problem + "; the next command that uses the ingress replaces its container first"
	case ingress.NotRunning:
		return s.report.Problem
	}
	var blocking []string
	for _, f := range s.findings {
		if f.Blocking() {
			blocking = append(blocking, f.ID)
		}
	}
	return strings.Join(blocking, ", ")
}

// judgeIngresses returns the errors of a run and its exit class. When a
// signal ended the work, the class is that of the signal. Otherwise it is
// 5 when a selected server, or a value on a reachable server, could not be
// read, 7 when one has a problem, and 0 otherwise (ING-040).
func judgeIngresses(ctx context.Context, sights []*ingressSight) ([]*exit.StructuredError, exit.Class) {
	contacts := make([]*contact, 0, len(sights))
	running := ""
	for _, s := range sights {
		contacts = append(contacts, s.contact)
		if !s.reachable && s.reason == "" {
			s.reason = reasonOf(s.contact)
		}
		if s.cut {
			running = "; a fixed script that was reading may still run on a server, where it changes nothing"
		}
	}
	ended := stopErrorOf(ctx, contacts, notObserved+running, "these servers were not observed to their end, and no server was changed"+running)
	var errs []*exit.StructuredError
	if ended != nil {
		errs = append(errs, ended)
	}
	unread := false
	var problems []string
	for _, s := range sights {
		name := s.server.Name
		switch {
		case s.contact.err != nil:
			errs, unread = append(errs, s.contact.err), true
		case !s.reachable && !s.stopped:
			errs, unread = append(errs, unobserved(name, "the Docker Engine", errors.New(s.reason))), true
		case s.stopped:
		case s.err != nil:
			errs, unread = append(errs, unobserved(name, "the state of the ingress", s.err)), true
		default:
			for _, missed := range s.report.Missed {
				errs, unread = append(errs, unobserved(name, missed.Source, missed.Err)), true
			}
			if problem := s.problem(); problem != "" {
				problems = append(problems, name+": "+problem)
			}
		}
	}
	class := exit.Success
	switch {
	case ended != nil && ended.Code == exit.InterruptedSignal:
		class = ended.Class
	case ended != nil || unread:
		class = exit.Partial
	case len(problems) > 0:
		class = exit.ProblemsFound
		errs = append(errs, &exit.StructuredError{
			Class:    exit.ProblemsFound,
			Code:     exit.IngressProblems,
			Message:  "the shared ingress of " + counted(len(problems), "server") + " has a problem",
			Cause:    lock.Shown(strings.Join(problems, "; ")),
			Observed: "every selected server was read; the command reads only, so no server was changed",
			Next:     []exit.Action{{Action: "follow the remediation of each finding, then look again", Command: "starshift " + commandIngressStatus}},
		})
	}
	return errs, class
}

// end reports the result of the run: on standard output the blocks of the
// servers or, with JSON output, the document of the command, and on
// standard error each error.
func (st *ingressStatusRun) end(ctx context.Context, sights []*ingressSight) error {
	a := st.a
	errs, class := judgeIngresses(ctx, sights)
	servers := make([]ingressServer, 0, len(sights))
	for _, s := range sights {
		servers = append(servers, s.entry())
	}
	var written error
	if a.form == outputJSON {
		doc := ingressStatusDocument{Document: a.newDocument(schemaIngressStatus, a.line.command, errs), Servers: servers}
		doc.Project, doc.Environment = output.Optional(st.r.config.Project), output.Optional(st.r.environment)
		for _, d := range st.r.warnings {
			doc.Warnings = append(doc.Warnings, output.WarningEntry{Code: output.WarningCode(d.Code), Message: d.String(), Scope: output.ScopeOf(exit.Scope{})})
		}
		doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
		written = output.WriteDocument(a.inv.Stdout, doc)
	} else {
		written = writeIngressStatus(&printer{w: a.inv.Stdout}, sights, servers)
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if len(errs) > 0 {
		return &reportedError{err: errs[0], class: class}
	}
	if written != nil {
		return fmt.Errorf("write the result of the command: %w", written)
	}
	return nil
}

// ingressStateOf returns the word for a state of the ingress.
func ingressStateOf(s ingress.State) observedState {
	switch s {
	case ingress.NotInstalled:
		return ingressAbsent
	case ingress.Running:
		return ingressRunning
	case ingress.NotRunning:
		return ingressStopped
	case ingress.Interrupted:
		return ingressInterrupted
	}
	return stateUnknown
}

// entry returns the server as the document writes it.
func (s *ingressSight) entry() ingressServer {
	unknown := count{}
	entry := ingressServer{
		Name: s.server.Name, Reachability: serverReachable, ObservedAt: output.TimestampOf(s.at), State: stateUnknown,
		Bindings: []string{}, Settings: []ingressSetting{}, Projects: []ingressHosts{}, Routes: []ingressRoute{},
		Findings: toFindingEntries(s.findings), Unobserved: []string{},
	}
	if !s.reachable {
		entry.Reachability, entry.UnreachableReason = serverUnreachable, text(s.reason)
	}
	if !s.reachable || s.err != nil {
		entry.RestartCount, entry.Generation = &unknown, &unknown
		entry.Image = s.image()
		entry.Unobserved = append(entry.Unobserved, "the state of the ingress")
		return entry
	}
	r := s.report
	entry.State = ingressStateOf(r.State)
	for _, missed := range r.Missed {
		entry.Unobserved = append(entry.Unobserved, missed.Source)
	}
	if r.State == ingress.NotInstalled {
		return entry
	}
	entry.Problem = output.Optional(lock.Shown(r.Problem))
	entry.Generation = &unknown
	if r.Live != 0 {
		generation := countOf(int(r.Live)) //nolint:gosec // A generation counts the changes of one server.
		entry.Generation = &generation
	}
	if r.Inspected != nil {
		restarts := countOf(r.Inspected.RestartCount)
		entry.StartedAt, entry.RestartCount = output.OptionalTimestamp(r.Started()), &restarts
		entry.Bindings = append(entry.Bindings, r.Bindings...)
	} else if r.Container != nil {
		entry.RestartCount = &unknown
	}
	entry.Image = s.image()
	if r.Settings != nil {
		for _, setting := range r.Settings.Values() {
			value := ingressSetting{Key: setting.Key, Value: setting.Value}
			for _, d := range r.Differences {
				if d.Key == setting.Key {
					value.Configured = &d.Configured
				}
			}
			entry.Settings = append(entry.Settings, value)
		}
	}
	for _, site := range r.Sites {
		entry.Projects = append(entry.Projects, ingressHosts{Project: site.Project, Environment: site.Environment, Hosts: append([]string{}, site.Hosts()...)})
	}
	entry.Routes = append(entry.Routes, s.routes()...)
	return entry
}

// image returns the image of the ingress of the server. What was not read
// is unknown.
func (s *ingressSight) image() *ingressImage {
	r := s.report
	image := &ingressImage{
		Reference: unknownText(), Digest: unknownText(), Tag: unknownText(), Follows: unknownText(), Latest: unknownText(), Replaced: unknownText(),
		CaddyVersion: output.Unknown, MinimumCaddy: ingress.MinimumCaddy,
		SwitchModule:   ingressModule{Version: output.Unknown, SupportedLines: ingress.Lines()},
		FurtherModules: []ingressComponent{},
	}
	if r.Program.Caddy != "" {
		image.CaddyVersion = r.Program.Caddy
	}
	if r.Program.Module.Line != 0 {
		image.SwitchModule.Line, image.SwitchModule.Version = countOf(r.Program.Module.Line), lock.Shown(r.Program.Module.Version)
	}
	for _, module := range r.Further {
		image.FurtherModules = append(image.FurtherModules, ingressComponent{Name: lock.Shown(module.Name), Version: output.Optional(lock.Shown(module.Version))})
	}
	if r.Settings == nil {
		return image
	}
	repository, digest := ingress.SplitReference(r.Settings.Image)
	image.Reference, image.Digest = text(repository+"@"+digest), text(digest)
	image.Tag, image.Replaced = output.Optional(lock.Shown(r.Tag)), r.Settings.ImageReplaced
	if r.Settings.ImageSetting != nil || r.Settings.ImageLine == 0 {
		image.Follows, image.Latest = nil, nil
		return image
	}
	image.Follows = text(ingress.LineTag(r.Settings.ImageLine))
	if r.Latest != "" {
		image.Latest = text(r.Latest)
	}
	return image
}

// routes returns the routes of the project and environment on the server,
// in the order of the service names.
func (s *ingressSight) routes() []ingressRoute {
	own := s.report.Own
	if own == nil {
		return nil
	}
	var routes []ingressRoute
	for _, name := range slices.Sorted(maps.Keys(own.Services)) {
		held := own.Services[name]
		shown := routeUnavailable
		var container, alias *string
		switch {
		case held.InMaintenance():
			shown = routeMaintenance
		case held.Forwards():
			shown, container, alias = routeUnknown, unknownText(), unknownText()
			if upstream, found := s.report.Upstreams[name]; found {
				shown, alias = routeActive, text(upstream.Alias)
				if upstream.Container != "" {
					container = text(upstream.Container)
				}
			}
			if s.report.State != ingress.Running {
				// An ingress that does not run forwards nothing, and after a
				// change with an unknown outcome what it does is not known.
				shown = routeUnknown
			}
		}
		for _, route := range held.Routes {
			entry := ingressRoute{
				Service: name, Hosts: append([]string{}, route.Hosts...), Paths: append([]string{}, route.Paths...),
				Container: container, Alias: alias, State: shown, TLS: route.TLS, Certificates: []ingressCertificate{},
			}
			for _, host := range route.Hosts {
				for _, held := range s.report.Certificates {
					if held.Host != host {
						continue
					}
					errs := make([]string, 0, len(held.Errors))
					for _, problem := range held.Errors {
						errs = append(errs, lock.Shown(problem))
					}
					entry.Certificates = append(entry.Certificates, ingressCertificate{Host: host, State: certificateState(held.State), Errors: errs})
				}
			}
			routes = append(routes, entry)
		}
	}
	return routes
}

// writeIngressStatus writes the text form of the result: one block for
// each selected server, in the order of the inventory.
func writeIngressStatus(p *printer, sights []*ingressSight, servers []ingressServer) error {
	for i, server := range servers {
		if i > 0 {
			p.printf("\n")
		}
		p.printf("%s: %s, observed at %s\n", server.Name, server.State, server.ObservedAt)
		line := func(label, value string) { p.printf("  %-16s %s\n", label+":", value) }
		if server.UnreachableReason != nil {
			line("Not reached", *server.UnreachableReason)
		}
		if server.Problem != nil {
			line("Problem", *server.Problem)
		}
		if server.State == ingressInterrupted {
			line("Next", "the next command that uses the ingress replaces its container first")
		}
		if server.RestartCount != nil {
			started := output.Unknown
			if server.StartedAt != nil {
				started = string(*server.StartedAt)
			}
			line("Started", started+", restarted "+server.RestartCount.String()+" times")
		}
		if server.Image != nil {
			writeIngressImage(line, server.Image)
		}
		if server.Generation != nil {
			line("Bindings", listed(server.Bindings))
			line("Generation", server.Generation.String())
		}
		for n, setting := range server.Settings {
			label := ""
			if n == 0 {
				label = "Settings"
			}
			value := setting.Key + " " + setting.Value
			if setting.Configured != nil {
				value += " (configured: " + *setting.Configured + ")"
			}
			if label == "" {
				p.printf("  %-16s %s\n", "", value)
				continue
			}
			line(label, value)
		}
		for _, project := range server.Projects {
			line("Host names", project.Project+" "+project.Environment+": "+listed(project.Hosts))
		}
		if len(server.Routes) > 0 {
			p.printf("\n")
			writeIngressRoutes(p, server.Routes)
		}
		if len(server.Unobserved) > 0 {
			line("Not read", strings.Join(server.Unobserved, ", "))
		}
		if findings := sights[i].findings; len(findings) > 0 {
			writeGroups(p, []checks.Group{{Heading: "Findings", Findings: findings}})
		}
	}
	return p.err
}

// writeIngressImage writes the lines of the image of an ingress.
func writeIngressImage(line func(label, value string), image *ingressImage) {
	value := cell(image.Reference)
	if image.Tag != nil {
		value += ", tag " + *image.Tag
	}
	line("Image", value)
	if image.Follows == nil {
		line("Follows", "nothing: the image is fixed")
	} else {
		line("Follows", *image.Follows+", which names "+cell(image.Latest)+" now")
	}
	if image.Replaced != nil && *image.Replaced != output.Unknown {
		line("Replaced image", *image.Replaced)
	}
	line("Caddy", image.CaddyVersion+", at least "+image.MinimumCaddy+" is supported")
	lines := make([]string, 0, len(image.SwitchModule.SupportedLines))
	for _, number := range image.SwitchModule.SupportedLines {
		lines = append(lines, strconv.Itoa(number))
	}
	line("Switch module", "line "+image.SwitchModule.Line.String()+", version "+image.SwitchModule.Version+", supported lines "+strings.Join(lines, ", "))
	for _, module := range image.FurtherModules {
		line("Further module", module.Name+" "+cell(module.Version))
	}
}

// listed returns the entries of a list, or "-" for an empty one.
func listed(entries []string) string {
	if len(entries) == 0 {
		return notApplicable
	}
	return strings.Join(entries, ", ")
}

// writeIngressRoutes writes the table of the routes, one row for each host
// name, and the issuance errors of the pending certificates.
func writeIngressRoutes(p *printer, routes []ingressRoute) {
	var rows [][]string
	var problems []string
	for _, route := range routes {
		for _, host := range route.Hosts {
			certificate := output.Unknown
			for _, held := range route.Certificates {
				if held.Host != host {
					continue
				}
				certificate = string(held.State)
				for _, problem := range held.Errors {
					problems = append(problems, host+": "+problem)
				}
			}
			rows = append(rows, []string{"  " + route.Service, host, listed(route.Paths), string(route.State), cell(route.Container), cell(route.Alias), route.TLS, certificate})
		}
	}
	table(p, []string{"  SERVICE", "HOST", "PATHS", "STATE", "CONTAINER", "UPSTREAM", "TLS", "CERTIFICATE"}, rows)
	for _, problem := range slices.Compact(problems) {
		p.printf("  Issuance error of %s\n", problem)
	}
	p.printf("\n")
}
