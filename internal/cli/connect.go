package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/stop"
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
	// inventory is the inventory of that environment.
	inventory *inventory.Inventory
	// servers holds the servers that the command acts on, in the order of
	// the inventory.
	servers []inventory.Server
	// unsupported holds, by its name, each selected server that this
	// version cannot contact, with the error that says why. Such a server
	// has no section in the generated configuration.
	unsupported map[string]*exit.StructuredError
	// profile is the SSH profile in use.
	profile transport.Profile
	// root is the absolute path of the project root, the folder of the
	// configuration file.
	root string
	// project is the trust record of the project, and trust the trust
	// sources of the invocation.
	project *transport.ProjectTrust
	trust   *transport.Trust
	// dialer reaches the servers. It owns the runtime directory.
	dialer *transport.Dialer
	// operatorFiles holds the known hosts files of the operator that are
	// trust sources besides the project file and the variable: those of
	// the account and of the system with the operator profile, and none
	// with the isolated profile.
	operatorFiles []string
	// closed states that the command has closed the connections itself.
	closed bool
	// forget ends the note that removes the runtime directory when the
	// invocation ends at once.
	forget func()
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
//  5. It finds the OpenSSH client and reads its version, before any other
//     work.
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
	if !a.ending.enter() {
		return stop.ErrEnded
	}
	if limit.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = stop.WithTimeout(ctx, limit.duration, limit.text)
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
		inventory:   inv,
		servers:     servers,
		unsupported: map[string]*exit.StructuredError{},
		profile:     settings.Profile,
		forget:      func() {},
	}
	if settings.Profile == transport.ProfileOperator {
		r.operatorFiles = transport.OperatorKnownHosts(a.inv.AccountHome)
	}
	var reached []transport.Server
	for _, server := range servers {
		if len(server.Jump) > 0 {
			r.unsupported[server.Name] = jumpUnsupported(server)
			continue
		}
		reached = append(reached, transport.Server{
			Name:         server.Name,
			Host:         server.Host,
			User:         server.User,
			Port:         server.Port,
			IdentityFile: server.Identity.File,
		})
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
	client, err := transport.FindClient(ctx, environment)
	if err != nil {
		return nil, stopped(ctx, err, "", "the version of the OpenSSH client was being read", "no server was contacted, and nothing was changed")
	}
	_ = a.messages.Debug(fmt.Sprintf("OpenSSH client: %s, version %s.", client.Path, client.Version))

	if err := transport.RemoveStaleRuntimeDirs(environment); err != nil {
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
	// removed by a later invocation.
	r.forget = stop.AtOnce(ctx, func() { _ = runtime.Remove() })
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
	if r.trust, err = transport.NewTrust(r.project, knownHosts, runtime); err != nil {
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

// jumpUnsupported returns the error of a server that is reached through
// jump servers, which this version does not contact.
func jumpUnsupported(server inventory.Server) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.SSHJumpUnsupported,
		Message:  fmt.Sprintf("the server %s is reached through jump servers, which this version of starshift does not support", server.Name),
		Scope:    exit.Scope{Server: server.Name},
		Cause:    fmt.Sprintf("the key servers.%s.jump names %s, and this version connects to a server directly only", server.Name, counted(len(server.Jump), "jump server")),
		Observed: "no connection to the server was attempted, and no server was changed",
		Next:     []exit.Action{{Action: fmt.Sprintf("leave the server out with --servers all,-%s, or reach it directly", server.Name)}},
	}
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
