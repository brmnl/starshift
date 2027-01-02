package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
)

// commandLogs is the command that prints the output of containers
// (docs/spec/14-operations.md, OPR-016).
const commandLogs = "logs"

// The options of the command logs.
const (
	optionSince        = "since"
	optionUntil        = "until"
	optionTail         = "tail"
	optionFollow       = "follow"
	optionNoTimestamps = "no-timestamps"
	optionKept         = "kept"
)

// The limits of the command logs.
const (
	// defaultTail is the number of last lines of each container that are
	// printed without --tail and without --since.
	defaultTail = 100
	// followPerServer and followInAll are the numbers of containers that
	// are followed at the same time, on one server and in total
	// (OPR-019).
	followPerServer = 4
	followInAll     = 32
	// logIdleLimit ends the read of a log that is not followed when the
	// engine sends nothing for this time
	// (docs/spec/02-servers-and-ssh.md, HST-038).
	logIdleLimit = 30 * time.Second
)

// stepReadLogs is the step of the command on a server that is connected,
// a sentence with a place for the name of the server.
const stepReadLogs = "the logs of the server %s were being read"

// logsNotRead is the observed state of the error of an end of the command
// for one server. The command changes nothing.
const logsNotRead = "the logs of the server were not read to their end, and no server was changed"

func logsCommand() command {
	return command{
		name:     commandLogs,
		group:    groupEveryday,
		purpose:  "Print the output of containers",
		synopsis: "starshift logs [--services <selection>] [--servers <selection>] [--release <id>] [--since <time>] [--until <time>] [--tail <n>|all] [--follow] [--no-timestamps] [--environment <name>] [--config <file>] [--timeout <duration>]\n       starshift logs <service> --kept [--servers <selection>]",
		description: "Prints the output of containers of the project and environment, read\n" +
			"through the log interface of the Docker Engine of each selected server.\n" +
			"Without --release the command reads the running containers of each\n" +
			"selected service and, where none runs, the container of the service\n" +
			"that was created last, such as the kept container of a service that is\n" +
			"stopped on purpose. Task containers are not read. Every line begins with\n" +
			"its server, its service and its release, and with the timestamp of the\n" +
			"Docker Engine. Without --follow the output is grouped by server and then\n" +
			"by service; the command does not sort lines by their timestamps. Lines\n" +
			"go to standard output, notices and errors to standard error. On a\n" +
			"terminal, control characters are shown in an escaped form, except the\n" +
			"tab character and sequences that only set colour or style; a line of\n" +
			"more than 64 KiB is split. With --kept and the name of one service the\n" +
			"command prints the newest kept log tail of that service on each\n" +
			"selected server that has one, as it was stored.\n" +
			"The command changes no server and asks for no confirmation: it takes no\n" +
			"lock and resolves no secret. It cannot recognise a secret value and\n" +
			"removes no sensitive data from the output of an application. It returns\n" +
			"only what the Docker Engine still holds: the log of a container exists\n" +
			"as long as the container, the amount of history depends on the log\n" +
			"driver and its rotation, and the drivers local, json-file and journald\n" +
			"can be read. A container whose log driver cannot be read is named in a\n" +
			"notice, and the others are read. The lines are never written to the\n" +
			"local log files of starshift.",
		options: []option{
			{name: optionRelease, kind: kindValue, value: "release", def: "none", meaning: "Read the containers of that release, whatever their state"},
			{name: optionSince, kind: kindValue, value: "time", def: "none", meaning: "Print lines from this time on: an RFC 3339 timestamp, or a duration before the start of the command"},
			{name: optionUntil, kind: kindValue, value: "time", def: "none", meaning: "Print lines before this time: an RFC 3339 timestamp, or a duration before the start of the command"},
			{name: optionTail, kind: kindValue, value: "n|all", def: "100; all with --since", meaning: "Print the last n lines of each container within the range", check: checkTail},
			{name: optionFollow, short: "f", kind: kindSwitch, def: "off", meaning: "Print new lines as they arrive, until interrupted"},
			{name: optionNoTimestamps, kind: kindSwitch, def: "off", meaning: "Omit the timestamp of each line"},
			{name: optionKept, kind: kindSwitch, def: "off", meaning: "Print the newest kept log tail of the one service that the argument names"},
		},
		globalDefaults: map[string]string{optionServers: "all servers of the environment", optionServices: "all services"},
		globalMeanings: map[string]string{optionTimeout: "End the command after this time; with --follow this is no failure"},
		maxArguments:   1,
		examples: []string{
			"starshift logs --services web",
			"starshift logs --services web --servers web1 --since 15m --tail 500",
			"starshift logs --services web --follow",
			"starshift logs web --kept",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every selected server was read, also when the range holds no line; following ended because every followed container stopped or the limit of --timeout was reached"},
			{class: exit.Failed, when: "A selected server could not be reached, the Docker Engine refused a read, no container matches the selection, no selected server has a kept log tail of the service, or the connections of all followed containers were lost; the lines that could be read are printed"},
			{class: exit.Usage, when: "The command line or a selection is not valid, or more containers are selected than are followed at the same time"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, or the connections could not be prepared"},
		}, signalClasses("the command")...),
		run: runLogs,
	}
}

// logsOptions is what the command line asks of the command logs.
type logsOptions struct {
	release string
	// since and until are the bounds of the range, or the zero time.
	since, until time.Time
	// tail is the number of last lines of each container, or
	// engine.AllLines.
	tail         int
	follow       bool
	noTimestamps bool
	// kept is the service whose kept log tail is printed, or empty.
	kept string
}

// checkTail is the check of the value of --tail: a whole number from 0,
// or the word all.
func checkTail(value string) string {
	if _, ok := wholeNumber(value); !ok && value != "all" {
		return "the value is neither a whole number from 0 nor the word all"
	}
	return ""
}

// momentOption returns the time that the value of --since or --until
// names: a timestamp in RFC 3339 form, or a duration, which means that
// long before the start of the command (OPR-017).
func (a *app) momentOption(name string) (time.Time, error) {
	values := a.line.given[name]
	if len(values) == 0 {
		return time.Time{}, nil
	}
	value := values[len(values)-1]
	if at, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return at, nil
	}
	if before, reason := parseDuration(value); reason == "" {
		return a.started.Add(-before), nil
	}
	return time.Time{}, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(value), name),
		"the value is neither a timestamp in RFC 3339 form, such as 2026-12-29T10:00:00Z, nor a duration, such as 15m")
}

// readLogsOptions reads the argument and the options of the command and
// reports the usage errors that need no configuration (OPR-016, OPR-017):
// no server is contacted for them.
func readLogsOptions(a *app, cmd *cobra.Command) (logsOptions, error) {
	o := logsOptions{tail: defaultTail}
	flag := func(name string) bool {
		set, err := cmd.Flags().GetBool(name)
		return err == nil && set
	}
	kept := flag(optionKept)
	o.follow, o.noTimestamps = flag(optionFollow), flag(optionNoTimestamps)
	if kept {
		for _, name := range []string{optionServices, optionRelease, optionSince, optionUntil, optionTail} {
			if len(a.line.given[name]) > 0 {
				return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", name, optionKept), "--kept combines only with --servers")
			}
		}
		for name, given := range map[string]bool{optionFollow: o.follow, optionNoTimestamps: o.noTimestamps} {
			if given {
				return o, conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", name, optionKept), "--kept combines only with --servers")
			}
		}
		if len(a.line.arguments) != 1 || !state.ValidName(a.line.arguments[0]) {
			return o, &exit.StructuredError{
				Class:    exit.Usage,
				Code:     exit.UsageMissingArgument,
				Message:  "--" + optionKept + " needs the name of exactly one service as the argument",
				Cause:    "the kept log tail of one service is printed: starshift logs <service> --kept",
				Observed: nothingDone,
				Next:     helpOf(a.line.command),
			}
		}
		o.kept = a.line.arguments[0]
		return o, nil
	}
	if len(a.line.arguments) > 0 {
		return o, unexpectedArgument(a.line.command, fmt.Sprintf("the argument %s is given without --%s", quote(a.line.arguments[0]), optionKept),
			"services are selected with --"+optionServices+"; an argument names the one service of --"+optionKept)
	}
	if values := a.line.given[optionRelease]; len(values) > 0 {
		o.release = values[len(values)-1]
		if !state.ValidRelease(o.release) {
			return o, invalidValue(a.line.command, quote(o.release)+" is not a release identifier",
				"a release identifier has the form YYYYMMDD-HHMMSS-<8 hexadecimal characters>, such as 20261229-143015-3f9a1c2b; identifiers are not abbreviated")
		}
	}
	err := a.readRange(&o)
	return o, err
}

// readRange reads the options that limit the lines of a log by time and
// by number (OPR-017), for a command whose --follow was read before.
func (a *app) readRange(o *logsOptions) error {
	var err error
	if o.since, err = a.momentOption(optionSince); err != nil {
		return err
	}
	if o.until, err = a.momentOption(optionUntil); err != nil {
		return err
	}
	if !o.since.IsZero() {
		// Every line of a range that --since begins is printed unless
		// --tail limits it.
		o.tail = engine.AllLines
	}
	if values := a.line.given[optionTail]; len(values) > 0 {
		o.tail = engine.AllLines
		if number, ok := wholeNumber(values[len(values)-1]); ok {
			o.tail = number
		}
	}
	switch {
	case !o.since.IsZero() && !o.until.IsZero() && o.since.After(o.until):
		return conflictingOptions(a.line.command, fmt.Sprintf("--%s names a later time than --%s", optionSince, optionUntil), "the range holds no time")
	case !o.until.IsZero() && o.follow:
		return conflictingOptions(a.line.command, fmt.Sprintf("--%s is given together with --%s", optionUntil, optionFollow), "a followed log has no end")
	}
	return nil
}

// logsRun is one run of the command logs.
type logsRun struct {
	a         *app
	r         *remote
	namespace state.Namespace
	options   logsOptions
	sink      *logSink
	// mu guards what the goroutines of the servers and of the followed
	// containers note.
	mu sync.Mutex
	// errs holds the errors of the reads.
	errs []*exit.StructuredError
	// notes guards the notices, which the goroutines of the followed
	// containers write.
	notes sync.Mutex
}

// source is one container whose log is read.
type source struct {
	server    *watched
	service   string
	container engine.ContainerSummary
	// prefix is the attribution of each line.
	prefix string
}

func runLogs(a *app, cmd *cobra.Command) error {
	options, err := readLogsOptions(a, cmd)
	if err != nil {
		return err
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		namespace, err := state.NewNamespace(r.config.Project, r.environment)
		if err != nil {
			return fmt.Errorf("name the state of the project and environment: %w", err)
		}
		l := &logsRun{
			a: a, r: r, namespace: namespace, options: options,
			sink: &logSink{out: a.inv.Stdout, terminal: a.inv.Terminals.Stdout, timestamps: !options.noTimestamps},
		}
		values := a.line.given[optionServices]
		recorded, err := r.inventory.RecordedServices(values)
		if err != nil {
			return err
		}
		needsRecords := len(recorded) > 0
		var shown shownServices
		if !needsRecords {
			// A selection that names declared services only is evaluated
			// before a server is contacted (CLI-007).
			if shown, err = selectShown(r.inventory, values, false, nil); err != nil {
				return err
			}
		}
		return l.onServers(ctx, func(servers []*watched) error {
			if options.kept != "" {
				return l.keptTails(ctx, servers)
			}
			return l.read(ctx, servers, values, needsRecords, shown)
		})
	})
}

// onServers connects to the selected servers, reads their logs with the
// function and reports how the command ends.
func (l *logsRun) onServers(ctx context.Context, read func(servers []*watched) error) error {
	contacts, err := l.r.connect(ctx)
	if err != nil {
		return err
	}
	reached := newReach(contacts)
	servers := watch(ctx, reached, contacts)
	failure := read(servers)
	// The connections are closed and the runtime directory is removed
	// before the result is reported, also after a signal.
	if err := reached.close(); err != nil {
		_ = l.a.messages.Debug(fmt.Sprintf("The engine streams of the invocation could not be closed in an orderly way: %v.", err))
	}
	if err := l.r.close(ctx); err != nil {
		_ = l.a.messages.Warning(fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", err))
	}
	if failure != nil {
		return failure
	}
	return l.end(ctx, servers)
}

// notice writes one notice on standard error. The goroutines of the
// followed containers write notices, so they are written one at a time.
func (l *logsRun) notice(text string) {
	l.notes.Lock()
	defer l.notes.Unlock()
	// A notice that cannot be written changes nothing of the read.
	_ = l.a.messages.Notice(text)
}

// fail notes the error of a read.
func (l *logsRun) fail(err *exit.StructuredError) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.errs = append(l.errs, err)
}

// end reports the errors of the run on standard error and returns the
// error that carries its exit class: that of a signal that ended the
// work; 0 when the limit of --timeout ended a followed log; 1 when a
// selected server could not be reached or a read failed; and 0 otherwise
// (OPR-016, OPR-019).
func (l *logsRun) end(ctx context.Context, servers []*watched) error {
	a := l.a
	contacts := make([]*contact, 0, len(servers))
	for _, server := range servers {
		contacts = append(contacts, server.contact)
	}
	var errs []*exit.StructuredError
	reason, stopped := stop.Reason(ctx)
	if stopped && (!l.options.follow || reason.Signal != 0) {
		for _, c := range contacts {
			if c.err == nil && !c.stopped {
				c.fail(ctx, ctx.Err(), stepReadLogs)
			}
		}
		if ended := stopErrorOf(ctx, contacts, logsNotRead, "the logs of these servers were not read to their end, and no server was changed"); ended != nil {
			errs = append(errs, ended)
		}
	}
	for _, server := range servers {
		if server.err != nil {
			errs = append(errs, server.err)
		}
	}
	errs = append(errs, l.errs...)
	if err := l.sink.failed(); err != nil {
		return fmt.Errorf("write the log lines to standard output: %w", err)
	}
	if len(errs) == 0 {
		return nil
	}
	class := exit.Failed
	switch {
	case errs[0].Code == exit.InterruptedSignal:
		class = errs[0].Class
	case !slices.ContainsFunc(errs, func(e *exit.StructuredError) bool { return e.Code != exit.IngressNotInstalled }):
		// Every server was read, and one has no ingress container
		// (docs/spec/06-ingress.md, ING-045).
		class = exit.Refused
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if a.form == outputJSON {
		// The form of log lines as JSON belongs to a later tier; an error
		// is stated in the requested form, as every command states it.
		doc := a.newDocument(output.SchemaError, a.line.command, errs)
		doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
		// The end of the invocation reports a document that could not be
		// written.
		_ = output.WriteDocument(a.inv.Stdout, doc)
	}
	return &reportedError{err: errs[0], class: class}
}

// keptTails prints, for each selected server that has one, the newest
// kept log tail of the service as it was stored: a notice with the
// server, the time and the file, then the lines (OPR-016, OPR-028). A
// name that neither the configuration nor a selected server knows is a
// usage error.
func (l *logsRun) keptTails(ctx context.Context, servers []*watched) error {
	a, service := l.a, l.options.kept
	declared := slices.ContainsFunc(l.r.inventory.Services, func(s inventory.Service) bool { return s.Name == service })
	printed, known, read := 0, declared, 0
	var recorded []string
	for _, server := range servers {
		if server.held == nil {
			continue
		}
		if ctx.Err() != nil {
			server.stopOpen(ctx)
			continue
		}
		name := server.server.Name
		survey, err := server.tails(ctx, l.namespace)
		if err != nil {
			server.fail(ctx, releasesFailure(name, err), stepReadLogs)
			continue
		}
		read++
		known = known || slices.Contains(survey.names, service)
		recorded = append(recorded, survey.names...)
		at := slices.IndexFunc(survey.tails, func(tail deploy.KeptTail) bool { return tail.Service == service })
		if at < 0 {
			continue
		}
		tail := survey.tails[at]
		content, err := server.held.Reader.ReadFile(ctx, tail.File)
		if err != nil {
			server.fail(ctx, releasesFailure(name, err), stepReadLogs)
			continue
		}
		printed++
		_ = a.messages.Notice(fmt.Sprintf("Kept log tail of %s on %s, kept at %s: %s.", service, name, tail.Time.UTC().Format(time.RFC3339), state.Dir+"/"+tail.File))
		stream := &logStream{take: func(line logLine) {
			l.sink.write(name+"/"+service+" | ", line.stamp, line.text, line.continued)
		}}
		_, _ = stream.Write(content)
		stream.end()
	}
	switch {
	case read > 0 && !known:
		// The selection of the one name states the usage error of a name
		// that neither the configuration nor a record knows (CLI-007).
		if recorded == nil {
			recorded = []string{}
		}
		_, err := l.r.inventory.SelectServices([]string{service}, recorded)
		return err
	case read > 0 && printed == 0:
		l.fail(&exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.LogsNoKeptTail,
			Message:  fmt.Sprintf("no selected server has a kept log tail of %s", service),
			Scope:    exit.Scope{Service: service},
			Cause:    fmt.Sprintf("the state directory of %s holds no kept log tail of the service: a tail is kept of a container that failed or was removed as a leftover, and at most 20 are kept", counted(read, "server that was read")),
			Observed: "nothing was printed, and no server was changed",
			Next:     []exit.Action{{Action: "see the kept log tails of the servers", Command: "starshift status"}},
		})
	}
	return nil
}

// tailsOf is what a server holds for logs --kept.
type tailsOf struct {
	// tails holds the kept log tails, the newest first, and names the
	// names of the services that the records of the server name.
	tails []deploy.KeptTail
	names []string
}

// tails reads the kept log tails of a server and the names of the
// services that its records name, through the reader of the state
// directory alone.
func (w *watched) tails(ctx context.Context, namespace state.Namespace) (tailsOf, error) {
	var found tailsOf
	history, err := w.held.History(ctx, namespace)
	if err != nil {
		return found, err
	}
	found.names = recordedNames(deploy.Survey{}, history)
	for _, directory := range []string{namespace.ServicesDir(), namespace.StatefulDir()} {
		names, err := w.held.Reader.ReadDir(ctx, directory)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return found, err
		}
		for _, file := range names {
			if name, isRecord := strings.CutSuffix(file, ".json"); isRecord && state.ValidName(name) {
				found.names = append(found.names, name)
			}
		}
	}
	names, err := w.held.Reader.ReadDir(ctx, namespace.LogsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return found, err
	}
	for _, file := range names {
		if at, service, container, ok := state.ParseLogFile(file); ok {
			found.tails = append(found.tails, deploy.KeptTail{File: namespace.LogsDir() + "/" + file, Service: service, Container: container, Time: at})
			found.names = append(found.names, service)
		}
	}
	slices.SortFunc(found.tails, func(a, b deploy.KeptTail) int {
		return cmp.Or(b.Time.Compare(a.Time), cmp.Compare(b.File, a.File))
	})
	return found, nil
}

// read reads the logs of the containers that the selection selects on
// the servers that have a connection (OPR-016 to OPR-020).
func (l *logsRun) read(ctx context.Context, servers []*watched, values []string, needsRecords bool, shown shownServices) error {
	a := l.a
	surveys := make([]*deploy.Survey, len(servers))
	var recorded []string
	var group sync.WaitGroup
	var mu sync.Mutex
	for i, server := range servers {
		if server.held == nil {
			continue
		}
		group.Go(func() {
			if ctx.Err() != nil {
				server.stopOpen(ctx)
				return
			}
			name := server.server.Name
			survey, err := server.held.Survey(ctx, l.namespace, "")
			var names []string
			if err == nil && needsRecords {
				var history deploy.History
				if history, err = server.held.History(ctx, l.namespace); err == nil {
					names = recordedNames(survey, history)
				}
			}
			if err != nil {
				server.fail(ctx, logsFailure(name, "", "the containers of the server could not be listed", err), stepReadLogs)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			surveys[i], recorded = &survey, append(recorded, names...)
		})
	}
	group.Wait()
	if _, ended := stop.Reason(ctx); ended {
		return nil
	}
	if needsRecords {
		selected, err := selectShown(l.r.inventory, values, true, recorded)
		if err != nil {
			if slices.Contains(surveys, nil) {
				// A server that was not read may know the name.
				var known *exit.StructuredError
				if errors.As(err, &known) && known.Code == exit.UsageUnknownTarget {
					_ = a.messages.Notice("A selected server could not be read, so its records were not asked for the names of --" + optionServices + ".")
				}
			}
			return err
		}
		shown = selected
		for _, name := range shown.undeclared {
			_ = a.messages.Notice(fmt.Sprintf("The service %s is not in the configuration; a record of a selected server names it.", name))
		}
		for _, name := range shown.disabled {
			_ = a.messages.Notice(fmt.Sprintf("The service %s is disabled in the configuration; a record of a selected server names it.", name))
		}
	}

	var sources []source
	read := 0
	for i, server := range servers {
		if surveys[i] == nil {
			continue
		}
		read++
		found := l.sources(server, *surveys[i], shown)
		if l.options.follow && len(found) > followPerServer {
			return followLimit(a.line.command, fmt.Sprintf("%d containers are selected on the server %s, and at most %d containers of one server are followed", len(found), server.server.Name, followPerServer))
		}
		sources = append(sources, found...)
	}
	if read > 0 && len(sources) == 0 {
		l.fail(l.noContainer(read))
		return nil
	}
	return l.print(ctx, sources)
}

// print prints the logs of the containers, one after the other or, with
// --follow, all at the same time.
func (l *logsRun) print(ctx context.Context, sources []source) error {
	if l.options.follow {
		if len(sources) > followInAll {
			return followLimit(l.a.line.command, fmt.Sprintf("%d containers are selected, and at most %d containers are followed in total", len(sources), followInAll))
		}
		l.followAll(ctx, sources)
		return nil
	}
	for _, src := range sources {
		// After the work of the invocation has ended, no further log is
		// read: end reports that end.
		select {
		case <-ctx.Done():
			return nil
		default:
			l.readOne(ctx, src)
		}
	}
	return nil
}

// followLimit returns the refusal of a selection that holds more
// containers than are followed at the same time (OPR-019).
func followLimit(cmd *command, cause string) *exit.StructuredError {
	narrow := fmt.Sprintf("narrow the selection with --%s, --%s or --%s", optionServices, optionServers, optionRelease)
	if !cmd.accepts(option{name: optionServices}) {
		narrow = "narrow the selection with --" + optionServers
	}
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageFollowLimit,
		Message:  "the selection holds more containers than are followed at the same time",
		Cause:    cause,
		Observed: "nothing was followed, and no server was changed",
		Next: append([]exit.Action{{Action: narrow}},
			helpOf(cmd)...),
	}
}

// noContainer returns the error of a selection that no container matches
// on any selected server that was read.
func (l *logsRun) noContainer(read int) *exit.StructuredError {
	cause := fmt.Sprintf("no container of a selected service exists on %s", counted(read, "server that was read"))
	if l.options.release != "" {
		cause = fmt.Sprintf("no container of a selected service carries the label of the release %s on %s", l.options.release, counted(read, "server that was read"))
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.LogsNoContainer,
		Message:  "no container matches the selection",
		Scope:    exit.Scope{Release: l.options.release},
		Cause:    cause + "; the log of a container exists as long as the container, so the logs of removed containers are not available",
		Observed: "nothing was printed, and no server was changed",
		Next: []exit.Action{
			{Action: "see which containers exist", Command: "starshift status --containers --all"},
			{Action: "print the kept log tail of a container that failed or was removed as a leftover", Command: "starshift logs <service> --kept"},
		},
	}
}

// sources returns the containers of a server whose logs are read, in the
// order of the services in the configuration and then of the other
// services by their names. Without --release they are the running
// containers of each selected service and, where none runs, the container
// of the service that was created last; with --release the containers of
// the selected services that carry that release label, whatever their
// state. A task container is none of a service.
func (l *logsRun) sources(server *watched, survey deploy.Survey, shown shownServices) []source {
	var ordered []deploy.Surveyed
	for _, declared := range l.r.inventory.Services {
		if held, found := survey.Service(declared.Name); found {
			ordered = append(ordered, held)
		}
	}
	for _, held := range survey.Services {
		if !slices.ContainsFunc(ordered, func(s deploy.Surveyed) bool { return s.Name == held.Name }) {
			ordered = append(ordered, held)
		}
	}
	var sources []source
	for _, held := range ordered {
		if !shown.holds(held.Name) || len(held.Containers) == 0 {
			continue
		}
		var chosen []deploy.Held
		for _, c := range held.Containers {
			running := c.State == engine.StateRunning || c.State == engine.StateRestarting
			if (l.options.release == "" && running) || (l.options.release != "" && c.Labels[deploy.LabelRelease] == l.options.release) {
				chosen = append(chosen, c)
			}
		}
		if len(chosen) == 0 && l.options.release == "" {
			// The containers are in the order of their creation.
			chosen = held.Containers[len(held.Containers)-1:]
		}
		perRelease := map[string]int{}
		for _, c := range chosen {
			perRelease[c.Labels[deploy.LabelRelease]]++
		}
		for _, c := range chosen {
			release := c.Labels[deploy.LabelRelease]
			// Where several selected containers of one service and release
			// exist on one server, the name of the container replaces the
			// name of the service (OPR-018).
			subject := held.Name
			if perRelease[release] > 1 {
				subject = lock.Shown(c.Name)
			}
			if release == "" {
				release = notApplicable
			}
			sources = append(sources, source{
				server: server, service: held.Name, container: c.ContainerSummary,
				prefix: server.server.Name + "/" + subject + "/" + lock.Shown(release) + " | ",
			})
		}
	}
	return sources
}

// selection returns what the engine is asked for, and the number of last
// lines that are kept of its answer on the operator machine, or a
// negative number for all. The engine counts the last lines before it
// applies the upper bound (F-1034), so a line limit within a range that
// --until ends is applied here.
func (l *logsRun) selection() (engine.LogSelection, int) {
	selection := engine.LogSelection{Since: l.options.since, Tail: l.options.tail, Follow: l.options.follow}
	if l.options.until.IsZero() {
		return selection, engine.AllLines
	}
	// The engine includes the line that was stamped at the upper bound
	// (F-1033); the range of the command ends before it.
	selection.Until = l.options.until.Add(-time.Nanosecond)
	selection.Tail = engine.AllLines
	return selection, l.options.tail
}

// readOne reads the selected part of the log of one container and prints
// its lines. The read ends with an error when the engine sends nothing
// for logIdleLimit.
func (l *logsRun) readOne(ctx context.Context, src source) {
	selection, keep := l.selection()
	readCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(logIdleLimit, func() { cancel(errIdle) })
	defer idle.Stop()
	touched := func() { idle.Reset(logIdleLimit) }
	lines := 0
	var last *lastLines
	take := func(line logLine) {
		lines++
		l.sink.write(src.prefix, line.stamp, line.text, line.continued)
	}
	if keep >= 0 {
		last = &lastLines{limit: keep}
		take = last.add
	}
	stdout, stderr := &logStream{take: take, touched: touched}, &logStream{take: take, touched: touched}
	// The two output streams of the container are merged: the engine
	// sends their frames in the order in which it took the lines.
	err := src.server.link.Engine.ContainerTail(readCtx, src.container.ID, selection, engine.Streams{Stdout: stdout, Stderr: stderr})
	stdout.end()
	stderr.end()
	if last != nil {
		for _, line := range last.lines {
			lines++
			l.sink.write(src.prefix, line.stamp, line.text, line.continued)
		}
	}
	name := lock.Shown(src.container.Name)
	var answered *engine.ResponseError
	switch {
	case err == nil && lines == 0:
		l.notice(fmt.Sprintf("The container %s on %s has no line in the selected range.", name, src.server.server.Name))
	case err == nil:
	case ctx.Err() != nil:
		// The end of the work of the invocation ended the read.
	case errors.As(err, &answered) && answered.Status == 501:
		l.notice(fmt.Sprintf("The log of the container %s on %s cannot be read: the Docker Engine does not read its log driver%s. The other containers are read.",
			name, src.server.server.Name, l.driverOf(ctx, src)))
	case errors.Is(context.Cause(readCtx), errIdle):
		l.fail(logsFailure(src.server.server.Name, src.service, fmt.Sprintf("the Docker Engine sent nothing of the log of the container %s for %s", name, logIdleLimit), err))
	default:
		l.fail(logsFailure(src.server.server.Name, src.service, fmt.Sprintf("the log of the container %s could not be read", name), err))
	}
}

// errIdle is the cause of the end of a read for which the engine sent
// nothing for logIdleLimit.
var errIdle = errors.New("the engine sent nothing within the limit of one request")

// driverOf names the log driver of a container whose log cannot be read,
// or nothing where the container does not state it.
func (l *logsRun) driverOf(ctx context.Context, src source) string {
	ctx, cancel := context.WithTimeout(ctx, logIdleLimit)
	defer cancel()
	inspected, err := src.server.link.Engine.ContainerInspect(ctx, src.container.ID)
	if err != nil || inspected.Logging.Driver == "" {
		return ""
	}
	return ", " + lock.Shown(inspected.Logging.Driver)
}

// logsFailure returns the error of a read that the engine of a server
// did not answer with a log.
func logsFailure(server, service, message string, err error) *exit.StructuredError {
	var known *exit.StructuredError
	if errors.As(err, &known) {
		return known
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.LogsReadFailed,
		Message:  message,
		Scope:    exit.Scope{Server: server, Service: service},
		Cause:    lock.Shown(err.Error()),
		Observed: "the lines that were received were printed; the command reads only, so no server was changed",
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check --servers " + server},
			{Action: "then run the command again"},
		},
	}
}

// followAll follows every selected container at the same time, each in a
// goroutine of its own, and waits for all of them (OPR-019). It returns
// when every followed container has stopped, when every stream has ended,
// or when the work of the invocation ends. A container that stops and a
// connection that is lost are each stated in a notice, and the other
// streams continue.
func (l *logsRun) followAll(ctx context.Context, sources []source) {
	selection, _ := l.selection()
	var group sync.WaitGroup
	// lastLost states that the stream that ended last ended because its
	// connection was lost.
	lastLost := false
	ended := func(lost bool) {
		l.mu.Lock()
		defer l.mu.Unlock()
		lastLost = lost
	}
	for _, src := range sources {
		group.Go(func() {
			var mu sync.Mutex
			last := ""
			take := func(line logLine) {
				mu.Lock()
				if line.stamp != "" {
					last = line.stamp
				}
				mu.Unlock()
				l.sink.write(src.prefix, line.stamp, line.text, line.continued)
			}
			stdout, stderr := &logStream{take: take}, &logStream{take: take}
			err := src.server.link.Engine.ContainerTail(ctx, src.container.ID, selection, engine.Streams{Stdout: stdout, Stderr: stderr})
			stdout.end()
			stderr.end()
			name, server := lock.Shown(src.container.Name), src.server.server.Name
			var answered *engine.ResponseError
			var missing *engine.NotFoundError
			switch {
			case ctx.Err() != nil:
			case err == nil, errors.As(err, &missing):
				ended(false)
				l.notice(fmt.Sprintf("The container %s on %s has stopped; its log is not followed any more.", name, server))
			case errors.As(err, &answered) && answered.Status == 501:
				ended(false)
				l.notice(fmt.Sprintf("The log of the container %s on %s cannot be read: the Docker Engine does not read its log driver%s.", name, server, l.driverOf(ctx, src)))
			default:
				mu.Lock()
				received := last
				mu.Unlock()
				if received == "" {
					received = "no line was received"
				} else {
					received = "the last line received was stamped " + received
				}
				l.notice(fmt.Sprintf("The connection to %s was lost while the container %s was followed; %s. The other streams continue.", server, name, received))
				ended(true)
				l.mu.Lock()
				l.errs = append(l.errs, &exit.StructuredError{
					Class:    exit.Failed,
					Code:     exit.LogsConnectionLost,
					Message:  fmt.Sprintf("the connection to %s was lost while the container %s was followed", server, name),
					Scope:    exit.Scope{Server: server, Service: src.service},
					Cause:    lock.Shown(err.Error()),
					Observed: received + "; the command reads only, so no server was changed",
					Next:     []exit.Action{{Action: "run the command again; --since with the time of the last line continues from there"}},
				})
				l.mu.Unlock()
			}
		})
	}
	group.Wait()
	// A lost connection fails the command only where every stream that
	// remained ended this way: a stream that ended because its container
	// stopped, after another one was lost, ends the command with 0.
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() != nil || !lastLost {
		l.errs = slices.DeleteFunc(l.errs, func(e *exit.StructuredError) bool { return e.Code == exit.LogsConnectionLost })
	}
}
