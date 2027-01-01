package cli

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	checks "github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/stream"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/transport"
)

// stepExamine is the step of the commands that examine a server, a
// sentence with a place for the name of the server.
const stepExamine = "the server %s was being examined"

// examination is the work of "server check" and of "server setup" on one
// server: what was established about it, and the items that follow.
type examination struct {
	*contact
	// done states that the server was examined to the end. examined is
	// then what was established.
	done     bool
	examined checks.Examined
	// groups holds the items of the server under their headings: those
	// of a server that was examined, or of one that was not reached. It
	// is empty for a server whose work a signal or the limit of --timeout
	// ended.
	groups []checks.Group
	// cut states that the end of the work ended a session of the server.
	cut bool
	// ingress holds the findings of the shared ingress of the server
	// (ING-048), which stand under a heading of their own.
	ingress []checks.Finding
}

// findings returns the items of the server in their order.
func (x *examination) findings() []checks.Finding {
	return checks.All(x.groups)
}

// linkOf returns what the command knows about its connection to the
// server of a contact.
func (r *remote) linkOf(c *contact) checks.Link {
	link := checks.Link{
		Host:         c.server.Host,
		Port:         c.server.Port,
		Account:      c.server.User,
		Client:       r.client,
		IdentityFile: c.server.Identity.File,
		Err:          c.err,
	}
	if c.connection == nil {
		return link
	}
	if address, known := c.connection.Address(); known {
		link.Address, link.IPv6 = address.String(), address.Is6() && !address.Is4In6()
	}
	if key, known := c.connection.HostKey(); known {
		link.KeyType, link.KeyFingerprint, link.KeySource, link.KeyLine = key.Type, key.Fingerprint, key.Source, key.Line
	}
	for _, jump := range c.connection.Jumps() {
		link.Jumps = append(link.Jumps, checks.Jump{
			Host: jump.Host, Port: jump.Port, Account: jump.Account,
			KeyType: jump.Key.Type, KeyFingerprint: jump.Key.Fingerprint, KeySource: jump.Key.Source, KeyLine: jump.Key.Line,
		})
	}
	return link
}

// registriesOf returns the registry addresses of the configuration that
// the engine of a server is asked to contact: the registry of the
// project image and that of the image of every enabled service
// (docs/spec/03-build-and-images.md, IMG-004).
func registriesOf(effective *config.Effective, inv *inventory.Inventory) []string {
	var registries []string
	add := func(registry string) {
		if registry != "" && !slices.Contains(registries, registry) {
			registries = append(registries, registry)
		}
	}
	document := effective.Document
	add(textAt(document, "registry", "server"))
	add(config.RegistryOf(textAt(document, "image")))
	for _, service := range inv.Services {
		if service.Enabled {
			add(config.RegistryOf(textAt(valueAt(document, "services", service.Name), "image")))
		}
	}
	return registries
}

// examine examines every server that has a connection, as many at the
// same time as connections are established at the same time, and waits
// for all of them. A failure on one server does not stop the others
// (HST-042). A server without a connection has the items of a server that
// was not reached. After the context of the work has ended, no further
// server is examined: such a server is marked as stopped.
//
// The engine identities are compared over all the servers and recorded
// where the project had none (HST-034, HST-035); the returned notes state
// each record.
func (r *remote) examine(ctx context.Context, contacts []*contact) ([]*examination, []string, error) {
	registries := registriesOf(r.effective, r.inventory)
	examinations := make([]*examination, len(contacts))
	places := make(chan struct{}, r.dialer.Parallel())
	var group sync.WaitGroup
	for i, c := range contacts {
		x := &examination{contact: c}
		examinations[i] = x
		if c.connection == nil {
			if c.err != nil {
				x.groups = checks.Unreached(c.server.Name, r.linkOf(c))
			}
			continue
		}
		group.Go(func() {
			select {
			case places <- struct{}{}:
				defer func() { <-places }()
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				c.stopOpen(ctx)
				return
			}
			r.examineOne(ctx, x, registries)
		})
	}
	group.Wait()
	notes, err := r.identify(ctx, examinations)
	if err != nil {
		return examinations, nil, err
	}
	for _, x := range examinations {
		if x.done {
			x.groups = checks.Items(x.examined)
			if len(x.ingress) > 0 {
				x.groups = append(x.groups, checks.Group{Heading: checks.HeadingIngress, Findings: x.ingress})
			}
		}
	}
	return examinations, notes, nil
}

// examineOne examines one server over its shared connection. The engine
// stream of the server is closed when the examination has ended.
func (r *remote) examineOne(ctx context.Context, x *examination, registries []string) {
	c := x.contact
	scripts, err := runner.New(c.connection)
	if err != nil {
		c.fail(ctx, err, stepExamine)
		return
	}
	var docker *stream.Engine
	defer func() {
		if docker != nil {
			// The engine only read; a stream that does not close in an
			// orderly way ends with the connection.
			_ = docker.Close()
		}
	}()
	examined, err := checks.Examine(ctx, checks.Subject{
		Name:     c.server.Name,
		Runner:   scripts,
		Sessions: scripts.Sessions,
		Engine: func() (engine.Engine, error) {
			opened, err := stream.New(stream.Over(c.connection))
			if err != nil {
				return nil, fmt.Errorf("prepare the client of the Docker Engine of the server %s: %w", c.server.Name, err)
			}
			docker = opened
			return opened, nil
		},
		Link:       r.linkOf(c),
		Registries: registries,
	})
	if err != nil {
		// The end of the work ended the examination.
		c.fail(ctx, err, stepExamine)
		x.cut = c.stopped
		return
	}
	x.examined, x.done = examined, true
	if docker != nil && examined.Asked && examined.Refused == nil {
		x.ingress = ingressFindings(ctx, c.server.Name, docker, scripts, examined.Info.Kernel)
	}
}

// ingressFindings returns the findings of the shared ingress of one
// server, as "server check" shows them under their own heading
// (docs/spec/06-ingress.md, ING-002, ING-008 and ING-048): a kernel
// without the setting that the ingress container needs, an ingress that
// is installed and does not run, a running ingress whose image holds no
// switch module of a supported line or a version of Caddy below the
// minimum, and the notice of a newer image of the line. It changes
// nothing and takes no lock. What cannot be read gives no finding here:
// the items of the server state an engine or a state directory that does
// not answer.
func ingressFindings(ctx context.Context, server string, docker engine.Engine, scripts script.Runner, kernel string) []checks.Finding {
	shared := &ingress.Server{
		Name: server, Engine: docker, Reader: script.Reader{Runner: scripts, Root: state.Dir},
		Clock: deploy.SystemClock{}, Root: state.Dir,
	}
	findings := shared.Kernel(kernel)
	observed, err := shared.Observe(ctx)
	if err != nil {
		return findings
	}
	switch observed.State {
	case ingress.NotRunning:
		findings = append(findings, shared.NotRunning(observed.Problem).Finding)
	case ingress.Running:
		if _, found, err := shared.Inspect(ctx, observed.Container.ID); err == nil {
			findings = append(findings, found...)
		}
	}
	if observed.Settings != nil && ctx.Err() == nil {
		if notice := shared.Notice(ctx, *observed.Settings); notice != nil {
			findings = append(findings, *notice)
		}
	}
	return findings
}

// identify compares the engine identities of the servers whose engines
// answered with the record of the project and with one another, gives
// each such server its finding docker.identity, and records the identity
// of every server that had no record. It returns one note for each
// record that it wrote.
func (r *remote) identify(ctx context.Context, examinations []*examination) ([]string, error) {
	var engines []checks.Engines
	for _, x := range examinations {
		if x.done && x.examined.Asked && x.examined.Refused == nil {
			engines = append(engines, checks.Engines{Server: x.server.Name, Address: x.server.Host, Route: routeOf(x.server), ID: x.examined.Info.ID})
		}
	}
	if len(engines) == 0 {
		return nil, nil
	}
	project, err := transport.NewProjectEngines(r.root)
	if err != nil {
		return nil, fmt.Errorf("prepare the record of the engine identities: %w", err)
	}
	recorded, err := project.Identities(r.environment)
	if err != nil {
		return nil, err
	}
	findings, record := checks.Identities(engines, recorded)
	byServer := map[string]checks.Finding{}
	for _, finding := range findings {
		byServer[finding.Server] = finding
	}
	// The finding of an identity that several servers report is stated
	// once and names them all: each of them carries it.
	for _, server := range engines {
		if _, found := byServer[server.Server]; found {
			continue
		}
		for _, other := range engines {
			if shared, found := byServer[other.Server]; found && other.ID == server.ID && shared.Blocking() {
				shared.Server = server.Server
				byServer[server.Server] = shared
				break
			}
		}
	}
	for _, x := range examinations {
		if finding, found := byServer[x.server.Name]; found && x.done {
			x.examined.Identity = finding
		}
	}
	if len(record) == 0 {
		return nil, nil
	}
	// After the end of the work nothing is recorded any more.
	select {
	case <-ctx.Done():
		return nil, nil
	default:
	}
	// An engine that is not the engine of its server is not recorded
	// (HST-034).
	for _, x := range examinations {
		if _, pending := record[x.server.Name]; pending && checks.Local(x.server.Name, x.examined.Info, x.examined.Facts).Blocking() {
			delete(record, x.server.Name)
			finding := x.examined.Identity
			finding.Observed = "the engine identity " + x.examined.Info.ID + " is not recorded: the engine that answers is not the engine of the server"
			x.examined.Identity = finding
		}
	}
	written, err := project.WithSleep(r.sleep).Record(ctx, r.environment, record)
	if err != nil {
		return nil, err
	}
	var notes []string
	for _, name := range written {
		for _, x := range examinations {
			if x.server.Name == name {
				info := x.examined.Info
				notes = append(notes, fmt.Sprintf("Recorded the engine identity %s of %s in .starshift/engines (Docker Engine %s, host name %s).", info.ID, name, info.Version, info.Name))
			}
		}
	}
	return notes, nil
}

// routeOf names the jump servers of a server in the order of its route.
// It is empty for a server that is reached directly.
func routeOf(server inventory.Server) string {
	names := make([]string, 0, len(server.Jump))
	for _, jump := range server.Jump {
		name := jump.Host
		if jump.Port != 0 {
			name = net.JoinHostPort(jump.Host, strconv.Itoa(jump.Port))
		}
		if jump.User != "" {
			name = jump.User + "@" + name
		}
		names = append(names, name)
	}
	return strings.Join(names, ", then ")
}

// firstLineOf returns the line of a server that states the account, the
// address, the port and the SSH profile (HST-043), in the form of
// HST-008.
func (r *remote) firstLineOf(server inventory.Server) string {
	account := server.Host + ", account from the SSH configuration"
	if server.User != "" {
		account = server.User + "@" + server.Host
	}
	port := "port from the SSH configuration"
	switch {
	case server.Port != 0:
		port = fmt.Sprintf("port %d", server.Port)
	case r.profile == transport.ProfileIsolated:
		port = "port 22"
	}
	if through := routeOf(server); through != "" {
		port += ", through " + through
	}
	return fmt.Sprintf("%s (%s, %s, SSH profile %s)", server.Name, account, port, r.profile)
}

// toFindingEntries returns findings as a document writes them.
func toFindingEntries(findings []checks.Finding) []findingEntry {
	entries := make([]findingEntry, 0, len(findings))
	for _, f := range findings {
		entry := findingEntry{
			ID:       findingID(f.ID),
			Result:   findingResult(f.Result),
			Severity: findingSeverity(f.Severity()),
			Observed: f.Observed,
			Expected: f.Expected,
		}
		if f.Server != "" {
			server := f.Server
			entry.Scope.Server = &server
		}
		if f.Remediation != "" {
			remediation := f.Remediation
			entry.Remediation = &remediation
		}
		entries = append(entries, entry)
	}
	return entries
}

// writeGroups writes the items of one server under their headings, in the
// form of the findings of doctor: the result, the identifier and what was
// observed, and for an item that did not pass also what it needs and what
// to do.
func writeGroups(p *printer, groups []checks.Group) {
	width := 0
	for _, result := range findingResults() {
		width = max(width, len(result))
	}
	for _, group := range groups {
		p.printf("  %s:\n", group.Heading)
		for _, f := range group.Findings {
			p.printf("    %-*s  %s\n", width, f.Result, f.ID)
			writeItemText(p, labelObserved, f.Observed)
			if f.Result != checks.Pass {
				writeItemText(p, labelExpected, f.Expected)
			}
			if f.Remediation != "" {
				writeItemText(p, labelRemediation, f.Remediation)
			}
		}
	}
}

// writeItemText writes one text of an item under its label, with every
// control character of the text replaced: the text holds what a server
// stated.
func writeItemText(p *printer, label, text string) {
	clean := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return '?'
		}
		return r
	}, text)
	p.printf("        %s%s\n", label, clean)
}

// counts returns the numbers of blocking findings and of warnings among
// the findings.
func counts(findings []checks.Finding) (blocking, warnings int) {
	for _, f := range findings {
		switch f.Severity() {
		case checks.Blocking:
			blocking++
		case checks.Warning:
			warnings++
		case checks.Info:
		}
	}
	return blocking, warnings
}

// blockingItems returns the error of a checking command with blocking
// findings on its servers, or nil (OPR-023). strict counts every warning
// as blocking for the exit class. command is the command to run again.
func blockingItems(examinations []*examination, strict bool, command string) *exit.StructuredError {
	var names []string
	total := 0
	for _, x := range examinations {
		var ids []string
		for _, f := range x.findings() {
			if f.Blocking() || (strict && f.Severity() == checks.Warning) {
				ids = append(ids, f.ID)
			}
		}
		if len(ids) > 0 {
			total += len(ids)
			names = append(names, x.server.Name+": "+strings.Join(ids, ", "))
		}
	}
	if total == 0 {
		return nil
	}
	cause := "these checks failed, or their result could not be established: "
	if strict {
		cause = "these checks failed, their result could not be established, or they warn and --" + optionStrict + " was given: "
	}
	e := &exit.StructuredError{
		Class:    exit.ProblemsFound,
		Code:     exit.FindingsBlocking,
		Message:  fmt.Sprintf("the checks found %s", counted(total, "blocking finding")),
		Cause:    cause + strings.Join(names, "; "),
		Observed: "the servers were examined, and no server was changed",
		Next:     []exit.Action{{Action: "follow the remediation of each blocking finding, then check the servers again", Command: command}},
	}
	if len(names) == 1 {
		e.Scope.Server, _, _ = strings.Cut(names[0], ":")
	}
	return e
}
