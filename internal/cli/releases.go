package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

// commandReleases is the command that lists the releases that servers
// record.
const commandReleases = "releases"

// The options of the command releases, and the number of releases that it
// lists without --limit.
const (
	optionDefinition    = "definition"
	optionLimit         = "limit"
	defaultReleaseLimit = 20
)

// schemaReleases identifies the document of the command releases.
const schemaReleases output.Schema = "releases/v1"

// warningUnsupportedFormat is the code of the warning for a record of a
// later format than this version supports. The condition is the one that
// refuses a command that changes state with the error code of the same
// name; a command that only reads shows what it can interpret
// (docs/spec/17-distribution-and-compatibility.md, DST-027).
const warningUnsupportedFormat = output.WarningCode(exit.StateUnsupportedFormat)

// stepReadReleases is the step of the command on a server that is
// connected, a sentence with a place for the name of the server.
const stepReadReleases = "the release records of the server %s were being read"

// recordsNotRead is the observed state of every error of the command for
// one server. The command changes nothing.
const recordsNotRead = "the release records of the server were not read, and no server was changed"

func releasesCommand() command {
	return command{
		name:     commandReleases,
		group:    groupReleases,
		purpose:  "List releases",
		synopsis: "starshift releases [<release>] [--definition] [--limit <number>] [--servers <selection>] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Lists the releases that the selected servers record for the project and\n" +
			"environment. The output begins with the state of the environment:\n" +
			"uniform when every server has the same current release, mixed when the\n" +
			"current releases differ or only some servers have one, none when no\n" +
			"server has one, and unknown when a server could not be read or its\n" +
			"current release is not known. One line per release follows, newest\n" +
			"first by the time of its newest record: the identifier, the version,\n" +
			"the kind and the time of its newest record, the operator, and on how\n" +
			"many servers the release is current, pending, failed or succeeded\n" +
			"earlier. One line per server states its current release and marks a\n" +
			"pending record as a run that is open or was interrupted. A record that\n" +
			"cannot be read is not counted and is listed with its file; when it is\n" +
			"newer than the newest succeeded record, the current release of its\n" +
			"server is unknown. With <release> the command shows that release in\n" +
			"detail: for each server its records with sequence number, kind, status,\n" +
			"reason and times, for each service the image, the definition hash, the\n" +
			"replacement mode and the result, and the recorded state of each\n" +
			"pre-switch entry. The current release is the release of the newest\n" +
			"succeeded record: which containers run, and whether they match, is\n" +
			"shown by status. The command reads all selected servers at the same\n" +
			"time, takes no lock and changes nothing. A server that cannot be read\n" +
			"is reported with its error, and the other servers are listed.",
		options: []option{
			{
				name: optionDefinition, kind: kindSwitch, def: "off",
				meaning: "With <release>: also print the stored definitions of the services",
			},
			{
				name: optionLimit, kind: kindValue, value: "number", def: "20",
				meaning: "Set the number of releases to list, newest first", check: checkReleaseLimit,
			},
		},
		globalDefaults: map[string]string{optionServers: "the whole inventory"},
		maxArguments:   1,
		examples: []string{
			"starshift releases",
			"starshift releases --servers web --environment production --limit 5",
			"starshift releases 20261229-143015-3f9a1c2b",
			"starshift releases 20261229-143015-3f9a1c2b --definition --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every selected server was read, whatever its records state"},
			{class: exit.Failed, when: "One or more selected servers could not be read, <release> is recorded on no selected server, or the limit of --timeout was reached; the others are listed"},
			{class: exit.Usage, when: "The command line or the selection of servers is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, or the connections could not be prepared"},
		}, signalClasses("the command before every selected server was read")...),
		documents: []output.Declaration{{
			Schema:      schemaReleases,
			Description: "The result of the command releases: the state of the environment, the releases that the selected servers record with the servers on which each is current, pending, failed or succeeded earlier, for each selected server its current release, its pending records and its records that cannot be read, and for a release that the command line names its records on each server. It is written also when a server was not read.",
			Type:        reflect.TypeFor[releasesDocument](),
		}},
		run: runReleases,
	}
}

// checkReleaseLimit is the check of the value of --limit: a whole number
// of one or more.
func checkReleaseLimit(value string) string {
	if number, ok := wholeNumber(value); !ok || number < 1 {
		return "the value is not a whole number of 1 or more"
	}
	return ""
}

// gateReading is what a server records of the pre-switch entries of a
// release.
type gateReading struct {
	record  gateRecord
	entries []state.GateEntry
}

// serverRecords is the work of releases on one server.
type serverRecords struct {
	*contact
	// read states that the records of the server were read. history,
	// derived and gate are then what the server records.
	read    bool
	history deploy.History
	derived state.ServerReleases
	gate    gateReading
	// needs is the minimum version of starshift that the state directory
	// names, where a record of a later format was found and the file
	// VERSION states one.
	needs string
	// cut states that the end of the work ended the session of the script
	// that was reading.
	cut bool
}

// releasesOptions is what the command line asks of the command releases.
type releasesOptions struct {
	// release is the release that the command line names, or empty.
	release    string
	definition bool
	limit      int
}

// releasesReading is one run of releases.
type releasesReading struct {
	a         *app
	r         *remote
	namespace state.Namespace
	options   releasesOptions
}

// readReleasesOptions reads the argument and the options of the command.
// The command line was checked against the grammar before, so --limit
// has one valid value. A release identifier that has not its form is a
// usage error, before the configuration is loaded.
func readReleasesOptions(a *app, cmd *cobra.Command) (releasesOptions, error) {
	o := releasesOptions{limit: defaultReleaseLimit}
	var err error
	if o.definition, err = cmd.Flags().GetBool(optionDefinition); err != nil {
		return o, fmt.Errorf("read the option --%s: %w", optionDefinition, err)
	}
	limited := len(a.line.given[optionLimit]) > 0
	if limited {
		number, ok := wholeNumber(a.line.given[optionLimit][0])
		if !ok {
			return o, invalidValue(a.line.command, fmt.Sprintf("%s is not a value of --%s", quote(a.line.given[optionLimit][0]), optionLimit), "the value is not a whole number")
		}
		o.limit = number
	}
	if len(a.line.arguments) > 0 {
		o.release = a.line.arguments[0]
		if !state.ValidRelease(o.release) {
			return o, invalidValue(a.line.command, quote(o.release)+" is not a release identifier",
				"a release identifier has the form YYYYMMDD-HHMMSS-<8 hexadecimal characters>, such as 20261229-143015-3f9a1c2b; identifiers are not abbreviated")
		}
	}
	// An option that has no effect for the form of the command is stated
	// and is no error: the option table of the command names it.
	switch {
	case o.definition && o.release == "":
		_ = a.messages.Notice(fmt.Sprintf("The option --%s has no effect without a release identifier.", optionDefinition))
	case limited && o.release != "":
		_ = a.messages.Notice(fmt.Sprintf("The option --%s has no effect with a release identifier.", optionLimit))
	}
	return o, nil
}

func runReleases(a *app, cmd *cobra.Command) error {
	options, err := readReleasesOptions(a, cmd)
	if err != nil {
		return err
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		namespace, err := state.NewNamespace(r.config.Project, r.environment)
		if err != nil {
			return fmt.Errorf("name the release records of the project and environment: %w", err)
		}
		l := &releasesReading{a: a, r: r, namespace: namespace, options: options}
		names := make([]string, 0, len(r.servers))
		for _, server := range r.servers {
			names = append(names, server.Name)
		}
		_ = a.messages.Notice(fmt.Sprintf("Reading the release records of the project %s, environment %s, on %s: %s.",
			namespace.Project(), namespace.Environment(), counted(len(names), "server"), strings.Join(names, ", ")))
		for _, reading := range []script.Script{script.StateList(), script.StateRead()} {
			_ = a.messages.Debug(fmt.Sprintf("Fixed script %s, SHA-256 %s.", reading.Name(), reading.Digest()))
		}

		contacts, err := r.connect(ctx)
		if err != nil {
			return err
		}
		servers := l.read(ctx, contacts)
		// The connections are closed and the runtime directory is removed
		// before the result is reported, also after a signal.
		if err := r.close(ctx); err != nil {
			_ = a.messages.Warning(fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", err))
		}
		return l.end(ctx, servers)
	})
}

// read reads the release records of every server that has a connection,
// at the same time, as many servers at once as connections are
// established at the same time, and waits for all of them. A failure for
// one server does not stop the others. After the context of the work has
// ended, no further server is read: such a server is marked as stopped.
func (l *releasesReading) read(ctx context.Context, contacts []*contact) []*serverRecords {
	servers := make([]*serverRecords, len(contacts))
	places := make(chan struct{}, l.r.dialer.Parallel())
	var group sync.WaitGroup
	for i, c := range contacts {
		server := &serverRecords{contact: c}
		servers[i] = server
		if c.connection == nil {
			continue
		}
		group.Go(func() {
			select {
			case places <- struct{}{}:
				defer func() { <-places }()
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				// The connection is open, and nothing was in progress on
				// the server when the work ended.
				c.fail(ctx, ctx.Err(), "")
				return
			}
			err := l.readServer(ctx, server)
			if _, ended := stop.Reason(ctx); err != nil && ended {
				// The end of the work ended the session of the script. It
				// is the end of the command and no error of the server.
				c.fail(ctx, err, stepReadReleases)
				server.cut = c.stopped
				return
			}
			if err != nil {
				c.fail(ctx, releasesFailure(c.server.Name, err), stepReadReleases)
				return
			}
			server.read = true
		})
	}
	group.Wait()
	return servers
}

// readServer reads what one server records, over its shared connection
// and through the fixed scripts that read the state directory: every
// release record of the project and environment and, for a release that
// the command line names, the record of its pre-switch entries. It takes
// no lock and changes nothing on the server.
func (l *releasesReading) readServer(ctx context.Context, server *serverRecords) error {
	scripts, err := runner.New(server.connection)
	if err != nil {
		return err
	}
	reader := script.Reader{Runner: scripts, Root: state.Dir}
	name := server.server.Name
	history, err := (&deploy.Server{Name: name, Reader: reader}).History(ctx, l.namespace)
	var refused *script.RefusedError
	if errors.As(err, &refused) && refused.Reason == script.RefusedRoot {
		// The scripts that read a file refuse a state directory that does
		// not exist as they refuse one that is a symbolic link. The script
		// that reads the status of locks tells the two apart.
		_, _, statusErr := lock.ReadStatus(ctx, lock.Server{Name: name, Runner: scripts}, l.namespace)
		var missing *script.NoStateDirError
		if errors.As(statusErr, &missing) {
			return statusErr
		}
	}
	if err != nil {
		return err
	}
	server.history = history
	server.derived = state.DeriveServer(history.Records, history.UncountedSeqs())
	if slices.ContainsFunc(history.Uncounted, func(file deploy.Uncounted) bool { return file.Reason == deploy.UncountedFormat }) {
		server.needs = minimumTool(ctx, reader)
	}
	if l.options.release == "" {
		return nil
	}
	server.gate, err = readGate(ctx, reader, l.namespace, l.options.release)
	return err
}

// minimumTool returns the minimum version of starshift that the file
// VERSION of a state directory names for a format that this version does
// not support, or the empty string when the file states none. The version
// only completes a warning: a file that cannot be read leaves the warning
// without it.
func minimumTool(ctx context.Context, reader script.Reader) string {
	data, err := reader.ReadFile(ctx, state.VersionFile)
	if err != nil {
		return ""
	}
	var unsupported *state.UnsupportedFormatError
	if _, err := state.DecodeVersion(state.VersionFile, data); errors.As(err, &unsupported) {
		return unsupported.MinTool
	}
	return ""
}

// readGate reads the record of the pre-switch entries of a release on
// one server. A record that does not exist holds no entry. A record that
// cannot be parsed, or that is larger than what is read of a file, is
// reported as unreadable: every entry then counts as started with an
// outcome that is not known (docs/design/design.md, section 3.4).
func readGate(ctx context.Context, reader script.Reader, namespace state.Namespace, release string) (gateReading, error) {
	file, err := namespace.ReleaseGateFile(release)
	if err != nil {
		return gateReading{}, fmt.Errorf("name the record of the pre-switch entries: %w", err)
	}
	data, err := reader.ReadFile(ctx, file)
	var large *script.TooLargeError
	var refused *script.RefusedError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return gateReading{record: gateNone}, nil
	case errors.As(err, &large), errors.As(err, &refused) && refused.Reason == script.RefusedFile:
		return gateReading{record: gateUnreadable}, nil
	case err != nil:
		return gateReading{}, err
	}
	// A record that cannot be parsed, and one of another release, is no
	// error of the read: it is what the server records.
	if gate, decodeErr := state.DecodeGate(file, data); decodeErr == nil && gate.Subject == release {
		return gateReading{record: gateReadable, entries: gate.Entries}, nil
	}
	return gateReading{record: gateUnreadable}, nil
}

// releasesFailure returns the error of a server whose release records
// could not be read, for the error of a fixed script or of its session.
func releasesFailure(server string, err error) *exit.StructuredError {
	var known *exit.StructuredError
	var lost *transport.ConnectionLostError
	var missing *script.NoStateDirError
	var refused *script.RefusedError
	var deadline *runner.DeadlineError
	scope := exit.Scope{Server: server}
	check := []exit.Action{{Action: "check the server, then run the command again", Command: "starshift server check --servers " + server}}
	switch {
	case errors.As(err, &known):
		return known
	case errors.As(err, &lost):
		// The scripts only read, so nothing was changed on the server.
		return lost.Structured(false, "")
	case errors.As(err, &missing):
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateDirectoryMissing,
			Message:  fmt.Sprintf("the server %s has no state directory", server),
			Scope:    scope,
			Cause:    fmt.Sprintf("the directory %s does not exist on the server: the server was not set up, so it records no release", lock.Shown(missing.Root)),
			Observed: recordsNotRead,
			Next:     []exit.Action{{Action: "set the server up", Command: "starshift server setup --servers " + server}},
		}
	case errors.As(err, &refused):
		cause := fmt.Sprintf("the state directory %s is a symbolic link or no directory", lock.Shown(refused.Path))
		if refused.Reason != script.RefusedRoot {
			cause = fmt.Sprintf("the path %s of the state directory, or a directory on the way to it, is a symbolic link, or is no regular file or no directory", lock.Shown(refused.Path))
		}
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateDirectoryUnusable,
			Message:  fmt.Sprintf("the state directory of the server %s is not what it must be", server),
			Scope:    scope,
			Cause:    cause,
			Observed: recordsNotRead,
			Next:     []exit.Action{{Action: "look at the named path on the server, then check the server", Command: "starshift server check --servers " + server}},
		}
	case errors.As(err, &deadline):
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.StateReadFailed,
			Message:  fmt.Sprintf("the release records of the server %s were not read within the deadline of the step", server),
			Scope:    scope,
			Cause:    fmt.Sprintf("the fixed script %s did not end within its deadline of %s", deadline.Script, deadline.Limit),
			Observed: "the release records of the server were not read; the script changes nothing, so no server was changed",
			Next:     check,
		}
	default:
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.StateReadFailed,
			Message:  fmt.Sprintf("the release records of the server %s could not be read", server),
			Scope:    scope,
			Cause:    "a fixed script that reads the state directory failed: " + lock.Shown(err.Error()),
			Observed: recordsNotRead,
			Next:     check,
		}
	}
}

// releaseSummary is one release as the servers that were read record it.
type releaseSummary struct {
	release string
	// newest is the newest record of the release: on each server the
	// record with the highest sequence number, and among the servers the
	// record that was created last.
	newest state.Release
	// The servers on which the release has each status, in the order of
	// the inventory.
	current, pending, failed, earlier []string
	// limited states that no record of the release has the scope all.
	limited bool
}

// summarise returns the releases that the servers that were read record,
// the newest first. The order of the records of one server is that of
// their sequence numbers. Sequence numbers of different servers do not
// compare, so the releases are ordered by the time at which the newest
// record of each was created, and releases of one time by their
// identifiers.
func summarise(servers []*serverRecords) []*releaseSummary {
	byRelease := map[string]*releaseSummary{}
	var summaries []*releaseSummary
	for _, server := range servers {
		if !server.read {
			continue
		}
		name := server.server.Name
		seen := map[string]bool{}
		// The records are the newest first, so the first record of a
		// release is its newest on the server.
		for _, record := range server.history.Records {
			summary := byRelease[record.Release]
			if summary == nil {
				summary = &releaseSummary{release: record.Release, newest: record, limited: true}
				byRelease[record.Release] = summary
				summaries = append(summaries, summary)
			}
			if record.Scope.All {
				summary.limited = false
			}
			if seen[record.Release] {
				continue
			}
			seen[record.Release] = true
			if record.Created.After(summary.newest.Created) {
				summary.newest = record
			}
			switch {
			case server.derived.Current == record.Release:
				summary.current = append(summary.current, name)
			case record.Status == state.StatusPending:
				summary.pending = append(summary.pending, name)
			case record.Status == state.StatusFailed:
				summary.failed = append(summary.failed, name)
			default:
				summary.earlier = append(summary.earlier, name)
			}
		}
	}
	slices.SortStableFunc(summaries, func(a, b *releaseSummary) int {
		if order := b.newest.Created.Compare(a.newest.Created); order != 0 {
			return order
		}
		return cmp.Compare(b.release, a.release)
	})
	return summaries
}

// statuses states on how many servers a release has each status, for the
// line of the release: "current on 1 of 3, failed on 2".
func (s *releaseSummary) statuses(selected int) string {
	var parts []string
	for _, status := range []struct {
		word    string
		servers []string
	}{{"current", s.current}, {"pending", s.pending}, {"failed", s.failed}, {"succeeded earlier", s.earlier}} {
		switch {
		case len(status.servers) == 0:
		case len(parts) == 0:
			parts = append(parts, fmt.Sprintf("%s on %d of %d", status.word, len(status.servers), selected))
		default:
			parts = append(parts, fmt.Sprintf("%s on %d", status.word, len(status.servers)))
		}
	}
	if len(parts) == 1 {
		parts[0] += " server"
		if selected != 1 {
			parts[0] += "s"
		}
	}
	if s.limited {
		parts = append(parts, "limited to services")
	}
	return strings.Join(parts, ", ")
}

// end reports the result of the run: on standard output the releases or,
// with JSON output, the document of the command, and on standard error
// each error. When a signal ended work on a server, or kept a server from
// being started, the exit class is that of the signal. Otherwise it is 1
// when a server could not be read, whatever the class of its error on its
// own, and when no server that was read records the release that the
// command line names; otherwise it is 0. A signal that arrived when every
// server was settled changes nothing.
func (l *releasesReading) end(ctx context.Context, servers []*serverRecords) error {
	a := l.a
	contacts := make([]*contact, 0, len(servers))
	for _, server := range servers {
		contacts = append(contacts, server.contact)
	}
	var errs []*exit.StructuredError
	running := ""
	if slices.ContainsFunc(servers, func(server *serverRecords) bool { return server.cut }) {
		// The server does not end a script whose session has ended.
		running = "; a fixed script that was reading may still run on a server, where it changes nothing"
	}
	ended := stopErrorOf(ctx, contacts, recordsNotRead+running, "the release records of these servers were not read, and no server was changed"+running)
	if ended != nil {
		errs = append(errs, ended)
	}
	read := 0
	for _, server := range servers {
		if server.err != nil {
			errs = append(errs, server.err)
		}
		if server.read {
			read++
		}
	}
	summaries := summarise(servers)
	recorded := len(summaries)
	if l.options.release != "" {
		summaries = slices.DeleteFunc(summaries, func(s *releaseSummary) bool { return s.release != l.options.release })
		if len(summaries) == 0 && ended == nil {
			errs = append(errs, l.notRecorded(read, len(servers)))
		}
	} else if len(summaries) > l.options.limit {
		summaries = summaries[:l.options.limit]
	}
	warnings := l.warnings(servers)
	for _, warning := range warnings {
		// A warning is written at every verbosity.
		_ = a.messages.Warning(warning.Message)
	}

	class := exit.Success
	switch {
	case ended != nil && ended.Code == exit.InterruptedSignal:
		class = ended.Class
	case len(errs) > 0:
		class = exit.Failed
	}
	view := &releasesView{
		reading: l, servers: servers, summaries: summaries, recorded: recorded, read: read, ended: ended,
		state: environmentOf(servers),
	}

	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, view.document(errs, warnings, class))
	} else {
		written = view.write()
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

// environmentOf returns the state of the environment from the servers of
// the run (docs/spec/04-deployment-and-releases.md, REL-006).
func environmentOf(servers []*serverRecords) state.EnvironmentState {
	var derived []state.ServerReleases
	unread := 0
	for _, server := range servers {
		if server.read {
			derived = append(derived, server.derived)
		} else {
			unread++
		}
	}
	return state.DeriveEnvironment(derived, unread)
}

// notRecorded returns the error of a release that the command line names
// and that no server that was read records.
func (l *releasesReading) notRecorded(read, selected int) *exit.StructuredError {
	return &exit.StructuredError{
		Class:   exit.Failed,
		Code:    exit.ReleaseNotRecorded,
		Message: fmt.Sprintf("the release %s is recorded on no selected server", l.options.release),
		Scope:   exit.Scope{Release: l.options.release},
		Cause: fmt.Sprintf("no release record of the project %s, environment %s, that was read on %d of %s names the release; a record is deleted by retention, by prune and by remove",
			l.namespace.Project(), l.namespace.Environment(), read, counted(selected, "selected server")),
		Observed: "nothing was shown for the release, and no server was changed",
		Next:     []exit.Action{{Action: "list the releases that the servers record", Command: "starshift releases"}},
	}
}

// warnings returns the warnings of the run besides those of the
// configuration: one for each server that holds a record of a later
// format than this version supports. Such a record is shown as a record
// that cannot be read.
func (l *releasesReading) warnings(servers []*serverRecords) []output.WarningEntry {
	var warnings []output.WarningEntry
	for _, server := range servers {
		later := 0
		for _, file := range server.history.Uncounted {
			if file.Reason == deploy.UncountedFormat {
				later++
			}
		}
		if !server.read || later == 0 {
			continue
		}
		needed := "a later version of starshift reads it"
		if server.needs != "" {
			needed = "the state directory names starshift " + lock.Shown(server.needs) + " as the minimum version that reads it"
		}
		warnings = append(warnings, output.WarningEntry{
			Code: warningUnsupportedFormat,
			Message: fmt.Sprintf("the server %s holds %s of a later format than this version of starshift supports, which is shown as a record that cannot be read; %s",
				server.server.Name, counted(later, "release record"), needed),
			Scope: output.ScopeOf(exit.Scope{Server: server.server.Name}),
		})
	}
	return warnings
}
