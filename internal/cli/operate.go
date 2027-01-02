package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/secret"
	"github.com/brmnl/starshift/internal/transport"
)

// operating is what a command that changes servers through an operation
// gives to operate: the commands deploy and rollback.
type operating struct {
	// command is the name of the command, as the log files and the
	// presentation name it.
	command string
	// skipped names the lifecycle phases before the lock phase that the
	// command does not run and reports as skipped.
	skipped []output.Phase
	// publish, when set, runs the phases build, check and publish after
	// the operation identifier exists and before a server is contacted,
	// and reports them (docs/spec/04-deployment-and-releases.md,
	// REL-012).
	// It resolves the registry credentials of the build and the push
	// through the resolver of the invocation (SCT-013), runs the hook
	// points pre-build and post-build, and keeps in the session where it
	// is.
	publish func(ctx context.Context, s *session) error
	// output states that standard output belongs to the command, as that
	// of "run" belongs to the output of its task: the final summary is
	// then not written there.
	output bool
	// hooks states that the command runs the hook points of a deployment
	// or a rollback (docs/spec/13-hooks.md, HKS-004). variables then holds
	// what the command line fixes of the variables of an entry: the
	// version and the services.
	hooks     bool
	variables hook.Variables
	// offline states that the operation ends before it contacts a server:
	// its refusal is already certain, and no connection is opened.
	offline bool
	// run runs the operation with what the invocation holds and returns
	// how it ended.
	run func(ctx context.Context, s *session) finished
}

// finished is how the operation of a command ended.
type finished struct {
	// final is what the command states when it ends its presentation.
	final output.Final
	// ending is how the operation ended, as the hook entries of
	// on-failure and finally receive it.
	ending operations.Ending
	// notices holds the lines that the command states last, after the
	// connections were closed.
	notices []string
	// document returns the JSON document of the command for the summary
	// of its presentation.
	document func(summary output.Summary) any
	// text returns the result of a command whose standard output belongs
	// to it, as the text that it writes there without JSON output. Nil
	// means that the command writes no result of its own.
	text func(summary output.Summary) string
	// standing is what the command has done, for the error of a result
	// that cannot be written. Nil means that such a failure changes
	// nothing.
	standing *standing
	// err is the error with which the command ends, or nil.
	err error
}

// operated returns how a deployment or a rollback ended.
func (a *app) operated(s *session, result operations.Result) finished {
	change := "the release is live"
	if result.Release != "" {
		change = "the release " + result.Release + " is live"
	}
	done := standingOf(result, change, false)
	return finished{
		standing: &done,
		final:    result.Final(),
		ending:   result.Ending(),
		document: func(summary output.Summary) any {
			// The entries of on-failure and finally ran after the
			// operation.
			result.Hooks = s.hooks.Results()
			return operations.NewDocument(a.inv.Build.Version, summary, result)
		},
		err: ended(result),
	}
}

// session is what the invocation of a command holds for its operation.
type session struct {
	// operation is the operation identifier of the invocation.
	operation string
	// resolver resolves the secrets of the invocation, and known holds
	// every form of a value that it resolved.
	resolver *secret.Resolver
	known    *secret.Set
	// presentation takes the events of the operation and asks its
	// questions.
	presentation *output.Run
	// reached reaches the servers that the command connected to.
	reached *reach
	// engines is the record of the engine identities of the project.
	engines operations.Engines
	// hooks holds the hook entries of the invocation, or nil for a
	// command that runs none.
	hooks *operations.Hooks
	// at is the phase or the hook point of a build that is in progress.
	at string
}

// hooksOf returns the hook entries of an invocation that runs the hook
// points of a deployment, a rollback or a build.
func (a *app) hooksOf(r *remote, work operating, s *session, definitions []secret.Definition) (*operations.Hooks, error) {
	declared, err := hook.Entries(r.effective)
	if err != nil {
		return nil, fmt.Errorf("read the hook entries: %w", err)
	}
	variables := work.variables
	variables.Command, variables.Operation = work.command, s.operation
	variables.Project, variables.Environment = r.config.Project, r.environment
	variables.ConfigFile, variables.StartedAt = r.config.Source.Path, a.started
	for _, server := range r.servers {
		variables.Servers = append(variables.Servers, server.Name)
	}
	return operations.NewHooks(operations.HookSetup{
		Entries: declared,
		Runner: hook.New(hook.Options{
			Directory:   r.root,
			Lookup:      a.lookupEnv,
			Environ:     a.inv.Environ,
			Definitions: definitions,
			Secret:      s.resolver.Value,
			Emit:        s.presentation.Emit,
			Filter:      func(out io.Writer) io.WriteCloser { return secret.NewFilter(out, s.known) },
		}),
		Secrets:   resolved{resolver: s.resolver, messages: a.messages},
		Variables: variables,
		Events:    s.presentation,
	}), nil
}

// endingOf returns how a command ended that failed before its operation
// began. at is the phase or the hook point in progress, where the error
// names none.
func endingOf(err error, at string) operations.Ending {
	class := exit.ClassOf(err)
	ending := operations.Ending{Outcome: output.OutcomeOf(class), Class: class, FailedAt: at, Err: structured(err)}
	if ending.Err.Scope.Phase != "" {
		ending.FailedAt = ending.Err.Scope.Phase
	}
	return ending
}

// cutShort returns the error of work that a signal or the limit of
// --timeout ended, as the frame reports it, and every other error as it
// is. The hook entries then receive the outcome with which the command
// ends.
func cutShort(ctx context.Context, err error) error {
	return stopped(ctx, err, "", stepAtWork, observedCutShort)
}

// operate runs an operation on the servers of the remote, which the
// command has fixed before, and reports its result: it creates the
// operation identifier and the resolver of the secrets, opens the
// presentation and the log files, reports the phases before the lock
// phase, connects, runs the operation, closes the connections and writes
// the summary or the JSON document
// (docs/spec/15-cli-and-output.md, CLI-017 to CLI-020, CLI-023).
func (a *app) operate(ctx context.Context, r *remote, work operating) error {
	operation, err := lock.NewOperation()
	if err != nil {
		return fmt.Errorf("create the operation identifier: %w", err)
	}
	known := &secret.Set{}
	definitions, err := secret.Definitions(r.effective)
	if err != nil {
		return fmt.Errorf("read the secrets of the configuration: %w", err)
	}
	resolver := secret.NewResolver(secret.Options{
		Definitions: definitions,
		Root:        r.root,
		Home:        a.inv.AccountHome,
		Lookup:      a.lookupEnv,
		Environ:     a.inv.Environ,
		Project:     r.config.Project,
		Environment: r.environment,
		Operation:   operation,
		Known:       known,
	})

	presentation, closeLogs, err := a.presentRun(r, work.command, operation, !work.output)
	if err != nil {
		return err
	}
	// From here on the events of the stop reach the presentation.
	defer a.ending.present(presentation)()

	presentation.Emit(output.PhaseStarted{Phase: output.PhaseValidate})
	presentation.Emit(output.PhaseFinished{Phase: output.PhaseValidate, State: output.StateDone})
	for _, phase := range work.skipped {
		presentation.Emit(output.PhaseFinished{Phase: phase, State: output.StateSkipped})
	}
	s := &session{operation: operation, resolver: resolver, known: known, presentation: presentation}
	// fails ends a command that failed in the given phase or at the given
	// hook point, before its operation began: on-failure and finally run
	// for it as well.
	fails := func(err error, at string) error {
		err = cutShort(ctx, err)
		a.ending.after()
		s.hooks.Close(ctx, endingOf(err, at))
		_, _ = presentation.Finish(output.Final{Class: exit.ClassOf(err)})
		closeLogs()
		return err
	}
	if work.hooks {
		if s.hooks, err = a.hooksOf(r, work, s, definitions); err != nil {
			return fails(err, string(output.PhaseValidate))
		}
	}
	if work.publish != nil {
		if err := work.publish(ctx, s); err != nil {
			return fails(err, s.at)
		}
	}

	var contacts []*contact
	if !work.offline {
		if contacts, err = r.connect(ctx); err != nil {
			return fails(err, string(output.PhaseLock))
		}
	}
	reached := newReach(contacts)
	if work.command == commandDeploy {
		reached.further = func(ctx context.Context, server inventory.Server) (*contact, error) {
			opened, err := r.connectTo(ctx, []inventory.Server{server})
			if err != nil {
				return nil, err
			}
			return opened[0], nil
		}
	}

	engines, err := transport.NewProjectEngines(r.root)
	if err != nil {
		return fails(fmt.Errorf("prepare the record of the engine identities: %w", err), string(output.PhaseLock))
	}

	// The presentation is told of the time about once a second while the
	// operation works.
	ticking, stopTicking := context.WithCancel(context.WithoutCancel(ctx))
	var ticker sync.WaitGroup
	ticker.Go(func() {
		tick := time.NewTicker(tickInterval)
		defer tick.Stop()
		for {
			select {
			case <-ticking.Done():
				return
			case <-tick.C:
				presentation.Tick()
			}
		}
	})
	s.reached, s.engines = reached, engines.WithSleep(a.inv.Sleep)
	result := work.run(ctx, s)

	// The connections are closed and the runtime directory is removed
	// before the result is reported, also after a signal.
	if err := reached.close(); err != nil {
		presentation.Emit(output.Warned{Code: "ssh.close_failed", Message: fmt.Sprintf("the engine streams of the invocation could not be closed in an orderly way: %v", err)})
	}
	if err := r.close(ctx); err != nil {
		presentation.Emit(output.Warned{Code: "ssh.close_failed", Message: fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", err)})
	}
	// The hook points on-failure and finally follow everything that the
	// command does on a server. Their own limits bound them, and the bound
	// of the orderly stop does not count them (HKS-013, CLI-032).
	a.ending.after()
	s.hooks.Close(ctx, result.ending)
	stopTicking()
	ticker.Wait()
	for _, notice := range result.notices {
		presentation.Emit(output.Notice{Text: notice})
	}
	return a.finish(presentation, closeLogs, result)
}

// finish writes the result of a command that ran an operation, ends its
// presentation and returns the error with which the command ends.
func (a *app) finish(presentation *output.Run, closeLogs func(), result finished) error {
	final := result.final
	switch {
	case a.form == outputJSON:
		final.Write = func(summary output.Summary) error {
			return output.WriteDocument(a.inv.Stdout, result.document(summary))
		}
	case result.text != nil:
		final.Write = func(summary output.Summary) error {
			_, err := io.WriteString(a.inv.Stdout, result.text(summary))
			return err
		}
	}
	return a.conclude(presentation, closeLogs, final, result.standing, result.err)
}

// conclude ends the presentation of a command with its result and returns
// the error with which the command ends: err, or, for a command that had
// succeeded, that of a result that could not be written. Without a standing
// such a failure changes nothing.
func (a *app) conclude(presentation *output.Run, closeLogs func(), final output.Final, done *standing, err error) error {
	var unwritten *exit.StructuredError
	if done != nil {
		a.stands(*done)
		final.Unwritten = func(cause error) *exit.StructuredError {
			unwritten = a.unwritten(cause)
			return unwritten
		}
	}
	_, _ = presentation.Finish(final)
	closeLogs()
	if err == nil && unwritten != nil {
		return &reportedError{err: unwritten}
	}
	return err
}

// ended returns the error with which a command that ran an operation
// ends: nil for the exit class 0, and otherwise the error that carries
// the exit class of the command. The presentation has reported every
// error of the operation.
func ended(result operations.Result) error {
	err := result.Err()
	if err == nil {
		return nil
	}
	var primary *exit.StructuredError
	if !errors.As(err, &primary) {
		return err
	}
	return &reportedError{err: primary, class: result.Class}
}

// lockWait returns the value of --lock-wait, or zero without the option.
// The command line was checked before, so the option has one valid
// value.
func (a *app) lockWait() time.Duration {
	values := a.line.given[optionLockWait]
	if len(values) == 0 {
		return 0
	}
	wait, _ := parseDuration(values[0])
	return wait
}

// confirms reports whether the selected environment demands a
// confirmation of every change (docs/spec/01-configuration.md, CFG-025).
func confirms(effective *config.Effective) bool {
	return textAt(effective.Document, "environments", effective.Environment, "confirm") == "true" || textAt(effective.Document, "confirm") == "true"
}

// presentRun opens the log files of the invocation of a command and
// returns its presentation with the function that closes the files.
// summary states that the final summary is written to standard output,
// unless the result is a JSON document
// (docs/spec/15-cli-and-output.md, CLI-017 to CLI-020, CLI-025,
// CLI-034).
func (a *app) presentRun(r *remote, command, operation string, summary bool) (*output.Run, func(), error) {
	var sinks []output.LogSink
	var files []*output.LogFile
	var raised []output.WarningEntry
	logFile := ""
	local, warnings, err := output.OpenLogFile(output.ReadLogEnvironment(a.inv.Getenv), output.LogName{Started: a.started, Command: command, Operation: operation}, a.inv.Now())
	if err != nil {
		return nil, nil, err
	}
	raised = append(raised, warnings...)
	if local != nil {
		files = append(files, local)
		sinks = append(sinks, output.LogSink{Name: local.Path(), Writer: local})
		logFile = local.Path()
	}
	if values := a.line.given[optionLogFile]; len(values) > 0 {
		named, warnings := output.OpenNamedLogFile(values[0])
		raised = append(raised, warnings...)
		if named != nil {
			files = append(files, named)
			sinks = append(sinks, output.LogSink{Name: named.Path(), Writer: named})
		}
	}
	arguments := a.args
	if a.alias != "" {
		arguments = a.shownArgs
	}
	setup := output.RunSetup{
		Header: output.Header{
			ToolVersion: a.inv.Build.Version,
			Command:     command,
			Arguments:   slices.Clone(arguments),
			Alias:       a.alias,
			Project:     r.config.Project,
			Environment: r.environment,
			Platform:    runtime.GOOS + "/" + runtime.GOARCH,
			Operation:   operation,
		},
		Settings: a.settings,
		Stderr:   a.inv.Stderr,
		Logs:     sinks,
		LogFile:  logFile,
		Now:      a.inv.Now,
		Started:  a.started,
	}
	if summary && a.form != outputJSON {
		setup.Stdout = a.inv.Stdout
	}
	presentation := output.NewRun(setup)
	for _, warning := range raised {
		presentation.Emit(output.Warned{Code: warning.Code, Message: warning.Message})
	}
	closeLogs := func() {
		for _, file := range files {
			// A log file that cannot be closed fails no command.
			_ = file.Close()
		}
	}
	return presentation, closeLogs, nil
}

// resolved gives an operation the secrets of the invocation.
type resolved struct {
	resolver *secret.Resolver
	messages *output.Messages
}

// Resolve resolves the named secrets and returns the error of every
// failure.
func (s resolved) Resolve(ctx context.Context, names []string) []*exit.StructuredError {
	report, err := s.resolver.Resolve(ctx, names...)
	var failures []*exit.StructuredError
	for _, failure := range report.Failures {
		failures = append(failures, failure.Err)
	}
	for _, name := range report.Unfiltered {
		// The warning names the secret, never its value (SCT-028).
		_ = s.messages.Warning(fmt.Sprintf("the secret %s, or a line of it, is shorter than 6 bytes and is not replaced in relayed output", name))
	}
	if err != nil && len(failures) == 0 {
		failures = append(failures, structured(err))
	}
	return failures
}

// Value returns the value of a secret that was resolved.
func (s resolved) Value(name string) (engine.Secret, bool) {
	value, found := s.resolver.Value(name)
	if !found {
		return nil, false
	}
	return value, true
}

// credentialsOf returns the credentials that the configuration declares
// for the registry of the project image, resolved from their secrets
// when a server first has to contact that registry
// (docs/spec/03-build-and-images.md, IMG-002, IMG-031). Credentials that
// are declared for one registry are never sent for another.
func credentialsOf(effective *config.Effective, resolver *secret.Resolver) operations.Credentials {
	registry := valueAt(effective.Document, "registry")
	address := textAt(registry, "server")
	if address == "" {
		address = config.RegistryOf(textAt(effective.Document, "image"))
	}
	password := textAt(registry, "password", "secret")
	username := valueAt(registry, "username")
	return func(ctx context.Context, asked string) (engine.RegistryAuth, []*exit.StructuredError) {
		if address == "" || password == "" || !strings.EqualFold(asked, address) {
			return engine.RegistryAuth{}, nil
		}
		names := []string{password}
		user := textAt(username, "secret")
		if user != "" {
			names = append(names, user)
		}
		report, err := resolver.Resolve(ctx, names...)
		var failures []*exit.StructuredError
		for _, failure := range report.Failures {
			failures = append(failures, failure.Err)
		}
		if err != nil && len(failures) == 0 {
			failures = append(failures, structured(err))
		}
		if len(failures) > 0 {
			return engine.RegistryAuth{}, failures
		}
		auth := engine.RegistryAuth{Registry: address}
		if value, found := resolver.Value(password); found {
			auth.Password = value
		}
		switch {
		case user != "":
			if value, found := resolver.Value(user); found {
				auth.Username = value
			}
		case username != nil && username.Kind == config.KindScalar:
			// A user name that the configuration writes as a string is
			// no secret; it travels in the type of one.
			auth.Username = secret.New([]byte(username.Text))
		}
		return auth, nil
	}
}

// redactor returns the function that replaces every known form of a
// resolved secret in a text that came from a container
// (docs/spec/12-secrets.md, SCT-028).
func redactor(known *secret.Set) func(text string) string {
	return func(text string) string {
		var out bytes.Buffer
		filter := secret.NewFilter(&out, known)
		if _, err := filter.Write([]byte(text)); err != nil {
			return "[output withheld: it could not be filtered]"
		}
		if err := filter.Close(); err != nil {
			return "[output withheld: it could not be filtered]"
		}
		return out.String()
	}
}
