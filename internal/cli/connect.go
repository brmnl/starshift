package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transfer"
	"github.com/brmnl/starshift/internal/transport"
)

// remote is what a command that contacts servers works with: the
// configuration of the selected environment, the selected servers, the
// trust sources and the dialer that opens connections. A command obtains
// it through withServers and never builds a part of it itself.
type remote struct {
	// config is the configuration as the file holds it, and environment
	// the name of the selected environment.
	config      *config.Config
	environment string
	// warnings holds the warnings of the configuration, which were
	// written to standard error when it was loaded.
	warnings config.Diagnostics
	// effective is the effective configuration of that environment, and
	// inventory its inventory.
	effective *config.Effective
	inventory *inventory.Inventory
	// servers holds the servers that the command acts on, in the order of
	// the inventory.
	servers []inventory.Server
	// invalid holds, by its name, each server that the command did not
	// select and whose values are not valid, with the error that says why.
	// Such a server has no section in the generated configuration.
	invalid map[string]*exit.StructuredError
	// profile is the SSH profile in use, and client the version of the
	// OpenSSH client.
	profile transport.Profile
	client  string
	// root is the absolute path of the project root, the folder of the
	// configuration file.
	root string
	// project is the trust record of the project, and trust the trust
	// sources of the invocation.
	project *transport.ProjectTrust
	trust   *transport.Trust
	// dialer reaches the servers. It owns the runtime directory, whose
	// path is runtimeDir.
	dialer     *transport.Dialer
	runtimeDir string
	// closed states that the command has closed the connections itself.
	closed bool
	// forget ends the note that removes the runtime directory when the
	// invocation ends at once.
	forget func()
	// sleep waits between the attempts to write a file of the project.
	sleep func(ctx context.Context, wait time.Duration) error
}

// timeLimit is the value of --timeout: the limit for the work of the
// invocation. The zero value is no limit.
type timeLimit struct {
	duration time.Duration
	// text is the value as it was typed.
	text string
}

// close closes the connections and removes the runtime directory, also
// when ctx has ended. A command calls it when its work on the servers has
// ended and before it reports its result; withServers calls it for every
// command that did not.
func (r *remote) close(ctx context.Context) error {
	r.closed = true
	err := r.dialer.Close(context.WithoutCancel(ctx))
	r.forget()
	return err
}

// knownHostsFile returns the path of the project file as output shows it:
// relative to the current working directory, like the configuration file.
func (r *remote) knownHostsFile() string {
	inProject, err := filepath.Rel(r.root, r.project.File())
	if err != nil {
		return r.project.File()
	}
	return filepath.Join(filepath.Dir(r.config.Source.Name), inProject)
}

// withServers runs the work of a command that contacts servers. It is the
// one way by which a command reaches a server:
//
//  1. It loads the configuration and resolves the selected environment,
//     which is static work: a file that is not valid ends the command with
//     exit class 3.
//  2. It builds the inventory and evaluates --servers. A selection that
//     cannot be resolved is a usage error, before a server is contacted.
//  3. It reads the settings of the connections: the SSH profile, the
//     limits of --connect-timeout and --connect-parallel, the limit of
//     --timeout and the value of the variable STARSHIFT_KNOWN_HOSTS.
//  4. It generates the SSH configuration, which validates every value of
//     the servers.
//  5. It checks the prerequisites of an operation that contacts servers
//     (checkPrerequisites): it finds the OpenSSH client and reads its
//     version, before any other work.
//  6. It creates the runtime directory, prepares the trust sources and
//     builds the dialer.
//
// The work receives a context that ends on the first interrupt or
// termination signal and at the limit of --timeout, with that reason
// (stop.Reason). From its first step on the command ends in an orderly
// way: when the context has ended, the work starts nothing new, gives
// every server that it did not start the result not_started, and returns
// what it has done. When the work returns, on every path, the connections
// are closed and the runtime directory is removed, also after the context
// has ended. The orderly stop is bounded: at its limit, and on a second
// signal, the invocation ends at once, which ends the child processes and
// removes the runtime directory without waiting for the work.
func (a *app) withServers(ctx context.Context, work func(ctx context.Context, r *remote) error) (err error) {
	limit, err := a.timeLimit()
	if err != nil {
		return err
	}
	return a.withServersWithin(ctx, limit, work)
}

// withServersWithin runs the work of a command that contacts servers as
// withServers does, within the given limit for the work of the
// invocation. A command that gives --timeout a meaning of its own, such
// as "run", whose option limits the task and not the invocation, passes
// no limit (docs/spec/15-cli-and-output.md, CLI-009).
func (a *app) withServersWithin(ctx context.Context, limit timeLimit, work func(ctx context.Context, r *remote) error) (err error) {
	if !a.ending.enter() {
		return stop.ErrEnded
	}
	if limit.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = a.withTimeLimit(ctx, limit)
		defer cancel()
		// The stop that the limit begins is bounded as the stop after a
		// signal is.
		defer context.AfterFunc(ctx, func() {
			if _, ended := stop.Reason(ctx); ended {
				a.ending.begin()
			}
		})()
	}
	r, err := a.open(ctx, limit)
	if err != nil {
		return stopped(ctx, err, "", "the command prepared its connections", "no server was contacted, and nothing was changed")
	}
	defer func() {
		if r.closed {
			return
		}
		if closeErr := r.close(ctx); closeErr != nil && err == nil {
			err = fmt.Errorf("close the connections and remove the runtime directory: %w", closeErr)
		}
	}()
	return work(ctx, r)
}

// open performs the steps of withServers up to the dialer.
func (a *app) open(ctx context.Context, limit timeLimit) (*remote, error) {
	call := a.call()
	loaded, err := static.Load(ctx, call)
	if err != nil {
		return nil, err
	}
	loaded.WriteWarnings(call)

	inv, err := inventory.New(loaded.Effective)
	if err != nil {
		return nil, fmt.Errorf("build the inventory: %w", err)
	}
	// The values are passed as the option received them, one for each
	// use: the inventory separates them at their commas.
	servers, err := inv.SelectServers(a.line.given[optionServers])
	if err != nil {
		return nil, err
	}

	settings, err := a.connectionSettings(limit)
	if err != nil {
		return nil, err
	}
	r := &remote{
		config:      loaded.Config,
		environment: loaded.Environment,
		warnings:    loaded.Warnings,
		effective:   loaded.Effective,
		inventory:   inv,
		servers:     servers,
		invalid:     map[string]*exit.StructuredError{},
		profile:     settings.Profile,
		forget:      func() {},
		sleep:       a.inv.Sleep,
	}
	reached := make([]transport.Server, 0, len(servers))
	for _, server := range servers {
		reached = append(reached, transportServer(server))
	}
	if a.line.command.name == commandDeploy {
		reached = append(reached, r.further(settings)...)
	}
	configuration, err := transport.NewConfiguration(settings, reached)
	if err != nil {
		return nil, err
	}
	// A value of the variable that cannot be read stops the command before
	// it looks for the client.
	knownHosts := a.inv.Getenv(environmentKnownHosts)
	if err := transport.ValidateKnownHosts(knownHosts); err != nil {
		return nil, err
	}
	_ = a.messages.Detail(fmt.Sprintf("SSH profile: %s.", settings.Profile))

	environment := transport.NewEnvironment(a.inv.Getenv)
	found, missing, err := checkPrerequisites(ctx, environment, operation{servers: true})
	if err != nil {
		return nil, stopped(ctx, err, "", "the version of the OpenSSH client was being read", "no server was contacted, and nothing was changed")
	}
	if len(missing) > 0 {
		return nil, missing[0]
	}
	client := found.client
	r.client = client.Version.String()
	_ = a.messages.Debug(fmt.Sprintf("OpenSSH client: %s, version %s.", client.Path, client.Version))

	// A directory that names a local registry stays for an invocation
	// that uses the local registry (IMG-037).
	if err := transport.RemoveStaleRuntimeDirs(environment, keepTransfers); err != nil {
		// A directory that an earlier invocation left and that cannot be
		// removed does not stop this one.
		_ = a.messages.Debug(fmt.Sprintf("Runtime directories of earlier invocations were not removed: %v.", err))
	}
	runtime, err := transport.NewRuntimeDir(environment)
	if err != nil {
		return nil, err
	}
	// An invocation that ends at once removes the directory without
	// waiting for the command. A directory that cannot be removed then is
	// removed by a later invocation. The marker of a local registry stays,
	// because the registry cannot be removed without a wait: the
	// directory then names it to the next invocation that uses the local
	// registry, as that of a killed invocation does (IMG-037).
	r.forget = stop.AtOnce(ctx, func() { _ = runtime.Abandon(transfer.IsMarker) })
	r.runtimeDir = runtime.Path()
	// From the dialer on, Close removes the runtime directory. Until then
	// every failure removes it here.
	abandon := func(err error) (*remote, error) {
		err = errors.Join(err, runtime.Remove())
		r.forget()
		return nil, err
	}
	// The project root is the folder of the configuration file, which the
	// configuration names relative to the current working directory.
	if r.root, err = filepath.Abs(loaded.Config.Source.Root); err != nil {
		return abandon(fmt.Errorf("find the project root: %w", err))
	}
	project, err := transport.NewProjectTrust(r.root)
	if err != nil {
		return abandon(fmt.Errorf("prepare the trust record of the project: %w", err))
	}
	r.project = project.WithSleep(a.inv.Sleep)
	if r.trust, err = transport.NewTrust(r.project, knownHosts, a.inv.SystemKnownHosts, runtime); err != nil {
		return abandon(err)
	}
	file, err := configuration.Write(runtime)
	if err != nil {
		return abandon(err)
	}
	notes := &retryNotes{a: a}
	r.dialer, err = transport.NewDialer(transport.DialerOptions{
		Client:        client,
		Environment:   environment,
		Configuration: configuration,
		File:          file,
		RuntimeDir:    runtime,
		Home:          a.inv.AccountHome,
		Trust:         r.trust,
		OnRetry:       notes.retry,
		Sleep:         a.inv.Sleep,
	})
	if err != nil {
		return abandon(fmt.Errorf("prepare the connections: %w", err))
	}
	return r, nil
}

// transportServer returns what the generated configuration states of a
// server, its jump servers included.
func transportServer(server inventory.Server) transport.Server {
	jumps := make([]transport.Hop, 0, len(server.Jump))
	for _, hop := range server.Jump {
		jumps = append(jumps, transport.Hop{Host: hop.Host, User: hop.User, Port: hop.Port})
	}
	return transport.Server{
		Jump:         jumps,
		Name:         server.Name,
		Host:         server.Host,
		User:         server.User,
		Port:         server.Port,
		IdentityFile: server.Identity.File,
	}
}

// further returns the servers of the inventory that the command did not
// select, for a command that creates stateful services: a first creation
// reaches them (DAT-044). They are contacted only then, so a server whose
// values are not valid does not end the command here: its error is kept
// and reported when the server is needed.
func (r *remote) further(settings transport.Settings) []transport.Server {
	var servers []transport.Server
	for _, server := range r.inventory.Servers {
		if slices.ContainsFunc(r.servers, func(selected inventory.Server) bool { return selected.Name == server.Name }) {
			continue
		}
		entry := transportServer(server)
		if _, err := transport.NewConfiguration(settings, []transport.Server{entry}); err != nil {
			r.invalid[server.Name] = structured(err)
			continue
		}
		servers = append(servers, entry)
	}
	return servers
}

// timeLimit returns the value of --timeout, or no limit without the
// option. The command line was checked before, so the option has one
// valid value.
func (a *app) timeLimit() (timeLimit, error) {
	values := a.line.given[optionTimeout]
	if len(values) == 0 {
		return timeLimit{}, nil
	}
	duration, reason := parseDuration(values[0])
	if reason != "" {
		return timeLimit{}, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(values[0]), optionTimeout), reason)
	}
	return timeLimit{duration: duration, text: values[0]}, nil
}

// connectionSettings returns what the invocation decides for all its
// connections, from the options of the command line and from the
// environment. The command line was checked before, so each option has
// one valid value.
func (a *app) connectionSettings(limit timeLimit) (transport.Settings, error) {
	profile, known := transport.ParseProfile(a.profile)
	if !known {
		return transport.Settings{}, fmt.Errorf("the SSH profile %s is none of %s", quote(a.profile), strings.Join(transport.ProfileNames(), " and "))
	}
	settings := transport.Settings{
		Profile:     profile,
		Interactive: a.settings.Interactive,
		Timeout:     limit.duration,
	}
	if values := a.line.given[optionConnectTimeout]; len(values) > 0 {
		limit, reason := parseDuration(values[0])
		if reason != "" {
			return transport.Settings{}, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(values[0]), optionConnectTimeout), reason)
		}
		settings.ConnectTimeout = limit
	}
	if values := a.line.given[optionConnectParallel]; len(values) > 0 {
		number, ok := wholeNumber(values[0])
		if !ok {
			return transport.Settings{}, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(values[0]), optionConnectParallel), "the value is not a whole number")
		}
		settings.ConnectParallel = number
	}
	if profile == transport.ProfileOperator && filepath.IsAbs(a.inv.AccountHome) {
		exists, err := transport.UserConfigurationExists(a.inv.AccountHome)
		if err != nil {
			return transport.Settings{}, err
		}
		settings.UserConfiguration = exists
	}
	return settings, nil
}

// retryNotes writes one notice for each retry of the establishment of a
// connection. The dialer reports retries from the goroutines that
// connect, so the notices are written one at a time.
type retryNotes struct {
	a  *app
	mu sync.Mutex
}

// retry writes the notice of one retry: the server, the hop, the number
// of the attempt that failed and the reason.
func (n *retryNotes) retry(r transport.Retry) {
	n.mu.Lock()
	defer n.mu.Unlock()
	// A notice on standard error; a failure to write it changes nothing.
	_ = n.a.messages.Notice(fmt.Sprintf("Server %s, hop %s: attempt %d failed (%s: %s); it is made again.", r.Server, r.Hop, r.Attempt, r.Code, r.Reason))
}

// contact is one selected server of a command that authenticates to its
// servers: the shared connection to the server, or the reason why the
// work on it did not complete.
type contact struct {
	server inventory.Server
	// started states that work was started for the server: an attempt to
	// open its connection was made.
	started bool
	// stopped states that a signal or the limit of --timeout ended the
	// work on the server before it was complete, or kept it from being
	// started. step then states what was in progress.
	stopped bool
	step    string
	// open states that the server was stopped while its connection was
	// open and nothing was in progress on it: step is then stepOpen.
	open bool
	// connection is the shared connection to the server. It is nil when
	// none was opened.
	connection *transport.Connection
	// err is the reason why the work on the server did not complete.
	err *exit.StructuredError
}

// The steps of the work on one server, each a sentence with a place for
// the name of the server.
const (
	stepIdentity = "the identity of the server %s was being checked"
	stepConnect  = "the connection to the server %s was being established"
	// stepOpen is the step of a server whose connection was open when the
	// work ended, before the command had begun to read the server.
	stepOpen = "the connection to the server %s was open and the read of the server had not begun"
)

// connect opens the authenticated shared connection to every selected
// server and returns one contact for each, in the order of the inventory.
// It is the one way by which a command authenticates to a server:
//
//  1. A server that this version cannot authenticate to is refused and is
//     not contacted: a server whose identity is a secret.
//  2. For every other server the checks of its identity that need no
//     connection are made (transport.Dialer.CheckIdentity). An identity
//     file that does not exist makes the configuration invalid for the
//     command: its error is returned, and no server is contacted. Every
//     other failure is the error of its server, which is not contacted.
//  3. The connections are opened at the same time, within the limit of
//     --connect-parallel, each with the retries of the dialer. A server
//     without the key identity may use the SSH agent of the operator. A
//     server with an identity file is offered that file alone, and its
//     client does not receive the agent. A failure for one server does
//     not stop the others.
//
// After the context of the work has ended, nothing new is started: a
// server that was not started, and a server whose work was ended, is
// marked as stopped. The connections belong to the dialer, which closes
// them when the command closes its remote.
func (r *remote) connect(ctx context.Context) ([]*contact, error) {
	return r.connectTo(ctx, r.servers)
}

// connectTo does for the given servers what connect does for the selected
// ones.
func (r *remote) connectTo(ctx context.Context, servers []inventory.Server) ([]*contact, error) {
	contacts := make([]*contact, len(servers))
	var checked []*contact
	for i, server := range servers {
		c := &contact{server: server}
		contacts[i] = c
		switch refusal, invalid := r.invalid[server.Name]; {
		case invalid:
			c.err = refusal
		case server.Identity.Secret != "":
			c.err = secretIdentityUnsupported(server)
		default:
			checked = append(checked, c)
		}
	}

	problems := make([]error, len(checked))
	var group sync.WaitGroup
	for i, c := range checked {
		group.Go(func() { problems[i] = r.dialer.CheckIdentity(ctx, c.server.Name) })
	}
	group.Wait()
	var connecting []*contact
	for i, c := range checked {
		var known *exit.StructuredError
		switch err := problems[i]; {
		case err == nil:
			connecting = append(connecting, c)
		case errors.As(err, &known) && known.Class == exit.InvalidConfiguration:
			return nil, known
		default:
			c.fail(ctx, err, stepIdentity)
		}
	}

	// The servers are started in the order of the inventory, as many at
	// the same time as connections are established at the same time.
	// A server behind jump servers waits in the dialer, which also limits
	// the connections through one jump server: it would otherwise keep a
	// place here while it waits, and servers on other routes would wait
	// with it.
	places := make(chan struct{}, r.dialer.Parallel())
	for _, c := range connecting {
		direct, taken := len(c.server.Jump) == 0, false
		if direct {
			select {
			case places <- struct{}{}:
				taken = true
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			if taken {
				<-places
			}
			c.stopped = true
			continue
		}
		group.Go(func() {
			if taken {
				defer func() { <-places }()
			}
			// With the key identity, no other identity is offered: the
			// client of such a server does not receive the agent.
			target := transport.Target{Server: c.server.Name, Agent: c.server.Identity.IsZero()}
			result := r.dialer.ConnectAll(ctx, []transport.Target{target})[0]
			c.started = result.Attempts > 0
			c.connection = result.Connection
			if result.Err != nil {
				c.fail(ctx, result.Err, stepConnect)
			}
		})
	}
	group.Wait()
	return contacts, nil
}

// fail settles a server whose work did not complete. When a signal or the
// limit of --timeout ended the context of the work, and err is not the
// structured error of another condition, the server is marked as stopped
// in the step, a sentence with a place for the server name: the one error
// of that end is reported for the command and not for each server. Every
// other error becomes the structured error of the server.
func (c *contact) fail(ctx context.Context, err error, step string) {
	var known *exit.StructuredError
	other := errors.As(err, &known) && known.Code != exit.TimeoutInvocation
	if _, ended := stop.Reason(ctx); ended && !other {
		c.stopped = true
		if step != "" {
			c.step = fmt.Sprintf(step, c.server.Name)
		}
		return
	}
	e := *structured(err)
	if e.Scope.Server == "" {
		e.Scope.Server = c.server.Name
	}
	if known == nil {
		// An internal error: it occurred while servers were contacted.
		e.Observed = "the work on the server was not completed, and no server was changed"
	}
	c.err = &e
}

// stopOpen settles a server whose connection was open when a signal or
// the limit of --timeout ended the work, before the command had begun to
// read the server. Its step says so. The error of that end names it only
// where nothing was in progress on any server.
func (c *contact) stopOpen(ctx context.Context) {
	c.fail(ctx, ctx.Err(), stepOpen)
	c.open = c.stopped
}

// result returns the result of the work on the server.
func (c *contact) result() serverResult {
	switch {
	case !c.started:
		return resultNotStarted
	case c.err != nil || c.stopped:
		return resultFailed
	default:
		return resultSucceeded
	}
}

// stopErrorOf returns the one error of a command whose work a signal or
// the limit of --timeout ended before every server was settled, or nil
// when no server was stopped. It names the step in progress, or the step
// of a server whose connection was open where none was, the servers
// whose work was ended and the servers that were not started. one states
// what holds afterwards where one server was stopped, and several where
// more were.
func stopErrorOf(ctx context.Context, contacts []*contact, one, several string) *exit.StructuredError {
	reason, ended := stop.Reason(ctx)
	if !ended {
		return nil
	}
	var cut, waiting []string
	step, open := "", ""
	for _, c := range contacts {
		switch {
		case !c.stopped:
		case c.started:
			cut = append(cut, c.server.Name)
			switch {
			case c.open && open == "":
				open = c.step
			case !c.open && step == "":
				step = c.step
			}
		default:
			waiting = append(waiting, c.server.Name)
		}
	}
	if step == "" {
		// Nothing was in progress on a server: the connections were open.
		step = open
	}
	var parts []string
	if len(cut) > 0 {
		parts = append(parts, fmt.Sprintf("the work on %s was ended", servers(cut)))
	} else {
		step = "the selected servers waited for their turn"
	}
	if len(waiting) > 0 {
		parts = append(parts, fmt.Sprintf("no work was started on %s", servers(waiting)))
	}
	if len(parts) == 0 {
		return nil
	}
	server, observed := "", several
	if len(cut)+len(waiting) == 1 {
		server, observed = append(cut, waiting...)[0], one
	}
	return stopError(reason, server, step, strings.Join(parts, ", and ")+"; "+observed)
}

// secretIdentityUnsupported returns the error of a server whose identity
// is a secret, which this version does not resolve.
func secretIdentityUnsupported(server inventory.Server) *exit.StructuredError {
	return &exit.StructuredError{
		Class:   exit.Refused,
		Code:    exit.SSHIdentitySecretUnsupported,
		Message: fmt.Sprintf("the identity of the server %s is a secret, which this version of starshift does not support", server.Name),
		Scope:   exit.Scope{Server: server.Name},
		Cause: fmt.Sprintf("the key servers.%s.identity.secret names the secret %s, and this version authenticates with an identity file or with the SSH agent of the operator only",
			server.Name, quote(server.Identity.Secret)),
		Observed: "no connection to the server was attempted, and no server was changed",
		Next:     []exit.Action{{Action: fmt.Sprintf("name a key file under servers.%s.identity.file, or leave the server out with --servers all,-%s", server.Name, server.Name)}},
	}
}
