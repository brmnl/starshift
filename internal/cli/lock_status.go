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

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/stop"
	"github.com/brmnl/starshift/internal/transport"
)

const (
	// commandLock is the command whose subcommands show and change the
	// locks of servers.
	commandLock       = "lock"
	commandLockStatus = commandLock + " status"
)

// schemaLockStatus identifies the document of the command lock status.
const schemaLockStatus output.Schema = "lock-status/v1"

// stepReadLocks is the step of the command on a server that is
// connected, a sentence with a place for the name of the server.
const stepReadLocks = "the locks of the server %s were being read"

// nothingChanged is the observed state of every error of the command,
// which changes nothing.
const nothingChanged = "the locks of the server were not read, and no server was changed"

func lockStatusCommand() command {
	return command{
		name:     commandLockStatus,
		group:    groupReleases,
		purpose:  "Show the locks of servers",
		synopsis: "starshift lock status [--servers <selection>] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Shows, for each selected server, the lock of the project and\n" +
			"environment and the server-wide lock, under which the shared ingress of\n" +
			"the server is changed. Each lock is free or held. Whether a lock is held\n" +
			"is read from the lock itself, never from the record of its holder or\n" +
			"from a time. For a held lock the command shows the holder: operation\n" +
			"identifier, command, operator, account and start time. A deployment\n" +
			"settles its release only after it has taken the lock, so a holder names\n" +
			"a release only where its record states one. A record of a holder whose\n" +
			"lock is free is shown as stale: its operation was killed, or the server\n" +
			"was restarted. The command also shows an eviction that was requested\n" +
			"for the holder, and a freeze of the project and environment or of the\n" +
			"whole server with its operator, time and reason.\n" +
			"The command changes no server and asks for no confirmation: it takes no\n" +
			"lock, changes no file and works while a lock is held, whose holder keeps\n" +
			"it. A server that cannot be read is reported with its error, and the\n" +
			"other servers are shown.",
		globalDefaults: map[string]string{optionServers: "the whole inventory"},
		examples: []string{
			"starshift lock status",
			"starshift lock status --servers web --environment production",
			"starshift lock status --ssh-profile isolated --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "Every selected server was read, whatever the state of its locks"},
			{class: exit.Failed, when: "One or more selected servers could not be read, or the limit of --timeout was reached; the others are shown"},
			{class: exit.Usage, when: "The command line or the selection of servers is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, or the connections could not be prepared"},
		}, signalClasses("the command before every selected server was read")...),
		documents: []output.Declaration{{
			Schema:      schemaLockStatus,
			Description: "The result of the command lock status: for each selected server the lock of the project and environment and the server-wide lock, each with its state, its holder or a stale record of one, a requested eviction and a freeze. It is written also when a server was not read.",
			Type:        reflect.TypeFor[lockStatusDocument](),
		}},
		run: runLockStatus,
	}
}

// lockState is the state of a lock in a document. The states form a
// closed enumeration.
type lockState string

// The states of a lock.
const (
	lockFree lockState = "free"
	lockHeld lockState = "held"
)

// lockStates returns every state of a lock.
func lockStates() []lockState {
	return []lockState{lockFree, lockHeld}
}

// holderRecord states what the record of the holder of a lock holds. The
// values form a closed enumeration.
type holderRecord string

// What the record of the holder of a lock holds.
const (
	// recordNone: the record names no operation, as a free lock leaves it.
	recordNone holderRecord = "none"
	// recordReadable: the record names an operation.
	recordReadable holderRecord = "readable"
	// recordUnreadable: the record exists and cannot be read.
	recordUnreadable holderRecord = "unreadable"
)

// holderRecords returns every value of the record of a holder.
func holderRecords() []holderRecord {
	return []holderRecord{recordNone, recordReadable, recordUnreadable}
}

// lockHolderEntry is the record of the holder of a lock in a document. A
// value that the record does not state is null.
type lockHolderEntry struct {
	Operation   string            `json:"operation"`
	Command     *string           `json:"command"`
	Release     *string           `json:"release"`
	Operator    *string           `json:"operator"`
	Account     *string           `json:"account"`
	StartedAt   *output.Timestamp `json:"started_at"`
	ToolVersion *string           `json:"tool_version"`
	// Stale states that the lock is free: the operation was killed, or the
	// server was restarted, and the record was left.
	Stale bool `json:"stale"`
}

// lockEvictionEntry is a requested eviction of the holder of a lock in a
// document.
type lockEvictionEntry struct {
	Operator    *string           `json:"operator"`
	Account     *string           `json:"account"`
	RequestedAt *output.Timestamp `json:"requested_at"`
}

// lockFreezeEntry is a freeze in a document.
type lockFreezeEntry struct {
	// Readable is false for a freeze whose record cannot be read. Such a
	// freeze counts as set, and its other members are null.
	Readable bool              `json:"readable"`
	Operator *string           `json:"operator"`
	Account  *string           `json:"account"`
	SetAt    *output.Timestamp `json:"set_at"`
	Reason   *string           `json:"reason"`
}

// lockEntry is one lock of a server in a document.
type lockEntry struct {
	State lockState `json:"state"`
	// HolderRecord states what the record of the holder holds, and Holder
	// is the record when it can be read. The state does not follow from
	// either: it is read from the lock itself.
	HolderRecord holderRecord     `json:"holder_record"`
	Holder       *lockHolderEntry `json:"holder"`
	// Eviction is the eviction that was requested for the holder.
	Eviction *lockEvictionEntry `json:"eviction"`
	// Freeze is the freeze of the lock: for the lock of the project and
	// environment the freeze of these, and for the server-wide lock the
	// freeze of the whole server.
	Freeze *lockFreezeEntry `json:"freeze"`
}

// lockServerEntry is one selected server in a document.
type lockServerEntry struct {
	Name    string       `json:"name"`
	Outcome serverResult `json:"outcome"`
	// Lock is the lock of the project and environment, and ServerWideLock
	// the server-wide lock. Both are null for a server that was not read.
	Lock           *lockEntry `json:"lock"`
	ServerWideLock *lockEntry `json:"server_wide_lock"`
}

// lockStatusDocument is the JSON document of the command lock status.
type lockStatusDocument struct {
	output.Document
	Servers []lockServerEntry `json:"servers"`
}

// serverLocks is the work of lock status on one server.
type serverLocks struct {
	*contact
	// read states that the locks of the server were read, and project and
	// serverWide are then the two locks.
	read       bool
	project    lock.Status
	serverWide lock.Status
	// cut states that the end of the work ended the session of the script
	// that was reading the locks.
	cut bool
}

// lockReading is one run of lock status.
type lockReading struct {
	a         *app
	r         *remote
	namespace state.Namespace
}

func runLockStatus(a *app, cmd *cobra.Command) error {
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		namespace, err := state.NewNamespace(r.config.Project, r.environment)
		if err != nil {
			return fmt.Errorf("name the lock of the project and environment: %w", err)
		}
		l := &lockReading{a: a, r: r, namespace: namespace}
		names := make([]string, 0, len(r.servers))
		for _, server := range r.servers {
			names = append(names, server.Name)
		}
		_ = a.messages.Notice(fmt.Sprintf("Reading the locks of the project %s, environment %s, on %s: %s.",
			namespace.Project(), namespace.Environment(), counted(len(names), "server"), strings.Join(names, ", ")))

		reading := script.LockStatus()
		_ = a.messages.Debug(fmt.Sprintf("Fixed script %s, SHA-256 %s.", reading.Name(), reading.Digest()))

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

// read reads the locks of every server that has a connection, at the same
// time, and waits for all of them. A failure for one server does not stop
// the others. After the context of the work has ended, no further server
// is read: such a server is marked as stopped.
func (l *lockReading) read(ctx context.Context, contacts []*contact) []*serverLocks {
	servers := make([]*serverLocks, len(contacts))
	var group sync.WaitGroup
	for i, c := range contacts {
		server := &serverLocks{contact: c}
		servers[i] = server
		if c.connection == nil {
			continue
		}
		if ctx.Err() != nil {
			// The connection is open, and nothing was in progress on the
			// server when the work ended.
			c.fail(ctx, ctx.Err(), "")
			continue
		}
		group.Go(func() {
			project, serverWide, err := readLocks(ctx, c.connection, l.namespace)
			if _, ended := stop.Reason(ctx); err != nil && ended {
				// The end of the work ended the session of the script. It
				// is the end of the command and no error of the server.
				c.fail(ctx, err, stepReadLocks)
				server.cut = c.stopped
				return
			}
			if err != nil {
				c.fail(ctx, readFailure(c.server.Name, err), stepReadLocks)
				return
			}
			server.read, server.project, server.serverWide = true, project, serverWide
		})
	}
	group.Wait()
	return servers
}

// readLocks reads the two locks of one server over its shared connection,
// with the fixed script that reads the status of locks. It takes no lock
// and changes nothing on the server.
func readLocks(ctx context.Context, connection *transport.Connection, namespace state.Namespace) (project, serverWide lock.Status, err error) {
	scripts, err := runner.New(connection)
	if err != nil {
		return lock.Status{}, lock.Status{}, err
	}
	return lock.ReadStatus(ctx, lock.Server{Name: connection.Server(), Runner: scripts}, namespace)
}

// readFailure returns the error of a server whose locks could not be
// read, for the error of the fixed script or of its session.
func readFailure(server string, err error) *exit.StructuredError {
	var known *exit.StructuredError
	var lost *transport.ConnectionLostError
	var missing *script.NoStateDirError
	var refused *script.RefusedError
	var busy *script.StepLockBusyError
	var deadline *runner.DeadlineError
	scope := exit.Scope{Server: server}
	check := []exit.Action{{Action: "check the server, then run the command again", Command: "starshift server check --servers " + server}}
	switch {
	case errors.As(err, &known):
		return known
	case errors.As(err, &lost):
		// The script only reads, so nothing was changed on the server.
		return lost.Structured(false, "")
	case errors.As(err, &missing):
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateDirectoryMissing,
			Message:  fmt.Sprintf("the server %s has no state directory", server),
			Scope:    scope,
			Cause:    fmt.Sprintf("the directory %s does not exist on the server: the server was not set up, so no operation can hold a lock on it", lock.Shown(missing.Root)),
			Observed: nothingChanged,
			Next:     []exit.Action{{Action: "set the server up", Command: "starshift server setup --servers " + server}},
		}
	case errors.As(err, &refused):
		cause := fmt.Sprintf("the state directory %s is a symbolic link or no directory", lock.Shown(refused.Path))
		if refused.Reason != script.RefusedRoot {
			cause = fmt.Sprintf("the lock file %s of the state directory, its step lock or a directory on the way to them is a symbolic link, or is no regular file or no directory", lock.Shown(refused.Path))
		}
		return &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.StateDirectoryUnusable,
			Message:  fmt.Sprintf("the state directory of the server %s is not what it must be", server),
			Scope:    scope,
			Cause:    cause,
			Observed: nothingChanged,
			Next:     []exit.Action{{Action: "look at the named path on the server, then check the server", Command: "starshift server check --servers " + server}},
		}
	case errors.As(err, &busy):
		return &exit.StructuredError{
			Class:   exit.Refused,
			Code:    exit.LockStatusBusy,
			Message: fmt.Sprintf("the locks of the server %s could not be read, because a lock is being taken or given up there", server),
			Scope:   scope,
			Cause: fmt.Sprintf("the step lock %s was not obtained within 5s: an operation that takes the lock, or that gives it up, holds it for that long; the lock was not tried",
				lock.Shown(busy.Lock.StepFile)),
			Observed: nothingChanged,
			Next:     []exit.Action{{Action: "run the command again; if it is refused again, look on the server for the process that holds the step lock"}},
		}
	case errors.As(err, &deadline):
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.StateReadFailed,
			Message:  fmt.Sprintf("the locks of the server %s were not read within the deadline of the step", server),
			Scope:    scope,
			Cause:    fmt.Sprintf("the fixed script %s did not end within its deadline of %s", deadline.Script, deadline.Limit),
			Observed: "the locks of the server were not read; the script changes nothing, so no server was changed",
			Next:     check,
		}
	default:
		return &exit.StructuredError{
			Class:    exit.Failed,
			Code:     exit.StateReadFailed,
			Message:  fmt.Sprintf("the locks of the server %s could not be read", server),
			Scope:    scope,
			Cause:    "the fixed script that reads the locks failed: " + lock.Shown(err.Error()),
			Observed: nothingChanged,
			Next:     check,
		}
	}
}

// end reports the result of the run: on standard output the locks of
// every server or, with JSON output, the document of the command, and on
// standard error each error. When a signal ended work on a server, or
// kept a server from being started, the exit class is that of the signal.
// Otherwise it is 1 when a server could not be read, whatever the class
// of its error on its own, and otherwise 0. A signal that arrived when
// every server was settled changes nothing.
func (l *lockReading) end(ctx context.Context, servers []*serverLocks) error {
	a := l.a
	contacts := make([]*contact, 0, len(servers))
	for _, server := range servers {
		contacts = append(contacts, server.contact)
	}
	var errs []*exit.StructuredError
	running := ""
	if slices.ContainsFunc(servers, func(server *serverLocks) bool { return server.cut }) {
		// The server does not end a script whose session has ended.
		running = "; the fixed script that was reading the locks may still run on a server, where it changes nothing"
	}
	ended := stopErrorOf(ctx, contacts, nothingChanged+running, "the locks of these servers were not read, and no server was changed"+running)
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
	class := exit.Success
	switch {
	case ended != nil && ended.Code == exit.InterruptedSignal:
		class = ended.Class
	case len(errs) > 0:
		class = exit.Failed
	}

	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, l.document(servers, errs, class))
	} else {
		written = l.writeResult(servers, read, ended)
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

// document returns the JSON document of the run.
func (l *lockReading) document(servers []*serverLocks, errs []*exit.StructuredError, class exit.Class) lockStatusDocument {
	doc := lockStatusDocument{
		Document: l.a.newDocument(schemaLockStatus, l.a.line.command, errs),
		Servers:  make([]lockServerEntry, 0, len(servers)),
	}
	doc.Project = output.Optional(l.r.config.Project)
	doc.Environment = output.Optional(l.r.environment)
	for _, d := range l.r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	// The class of the command follows from the results of all servers,
	// and each error keeps the class that it leads to on its own.
	doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
	for _, server := range servers {
		entry := lockServerEntry{Name: server.server.Name, Outcome: server.result()}
		if server.read {
			entry.Lock, entry.ServerWideLock = lockEntryOf(server.project), lockEntryOf(server.serverWide)
		}
		doc.Servers = append(doc.Servers, entry)
	}
	return doc
}

// lockEntryOf returns a lock as a document writes it.
func lockEntryOf(status lock.Status) *lockEntry {
	entry := &lockEntry{State: lockFree, HolderRecord: recordNone}
	if status.Held {
		entry.State = lockHeld
	}
	switch status.Record {
	case lock.RecordReadable:
		entry.HolderRecord = recordReadable
	case lock.RecordUnreadable:
		entry.HolderRecord = recordUnreadable
	case lock.RecordNone:
	}
	if holder := status.Holder; holder != nil {
		entry.Holder = &lockHolderEntry{
			Operation:   holder.Operation,
			Command:     output.Optional(holder.Kind),
			Release:     output.Optional(holder.Release),
			Operator:    output.Optional(holder.Operator),
			Account:     output.Optional(holder.Account),
			StartedAt:   output.OptionalTimestamp(holder.Started),
			ToolVersion: output.Optional(holder.ToolVersion),
			Stale:       status.Stale(),
		}
	}
	if eviction := status.Eviction; eviction != nil {
		entry.Eviction = &lockEvictionEntry{
			Operator:    output.Optional(eviction.Operator),
			Account:     output.Optional(eviction.Account),
			RequestedAt: timestampOf(eviction.Time),
		}
	}
	if freeze := status.Freeze; freeze != nil {
		entry.Freeze = &lockFreezeEntry{
			Readable: freeze.Readable,
			Operator: output.Optional(freeze.Operator),
			Account:  output.Optional(freeze.Account),
			SetAt:    timestampOf(freeze.Time),
			Reason:   output.Optional(freeze.Reason),
		}
	}
	return entry
}

// timestampOf returns the time that a file of a server states as a
// document writes it, and nil for a text that is no time in RFC 3339
// form.
func timestampOf(text string) *output.Timestamp {
	stated, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return nil
	}
	return output.OptionalTimestamp(stated)
}

// stated returns a value of a file of a server for a line of the result:
// with its control characters replaced, and the word unknown for a value
// that the file does not state.
func stated(value string) string {
	if value == "" {
		return output.Unknown
	}
	return lock.Shown(value)
}

// writeResult writes the result of the run as text: one block for each
// selected server in the order of the inventory, and the number of
// servers that were read. ended is the error of a run whose work was
// ended before every server was settled, or nil.
func (l *lockReading) writeResult(servers []*serverLocks, read int, ended *exit.StructuredError) error {
	p := &printer{w: l.a.inv.Stdout}
	for _, server := range servers {
		name := server.server.Name
		switch {
		case server.read:
			p.printf("%s:\n", name)
			writeLock(p, fmt.Sprintf("lock of %s, environment %s", l.namespace.Project(), l.namespace.Environment()), server.project)
			writeLock(p, "server-wide lock", server.serverWide)
		case server.stopped && ended != nil && !server.started:
			p.printf("%s: not started (%s)\n", name, ended.Code)
		case server.stopped && ended != nil:
			p.printf("%s: not read (%s)\n", name, ended.Code)
		case server.err != nil && !server.started:
			p.printf("%s: not started (%s)\n", name, server.err.Code)
		case server.err != nil:
			p.printf("%s: not read (%s)\n", name, server.err.Code)
		default:
			p.printf("%s: not read\n", name)
		}
	}
	p.printf("Locks read on %d of %s.\n", read, counted(len(servers), "selected server"))
	return p.err
}

// writeLock writes one lock of a server: its state and, each on a line
// of its own, the holder or the stale record of one, a requested eviction
// and a freeze. What a file of the server states is written with its
// control characters replaced.
func writeLock(p *printer, title string, status lock.Status) {
	state := lockFree
	if status.Held {
		state = lockHeld
	}
	p.printf("  %s: %s\n", title, state)
	switch holder := status.Holder; {
	case holder != nil:
		label := "holder"
		if status.Stale() {
			label = "stale holder"
		}
		started := output.Unknown
		if !holder.Started.IsZero() {
			started = holder.Started.UTC().Format(time.RFC3339)
		}
		// A deployment, a rollback and "recover" decide their release
		// under the lock, so the record of such a holder states none: the
		// release is shown only where the record states one.
		release := ""
		if holder.Release != "" {
			release = ", release " + stated(holder.Release)
		}
		p.printf("    %s: operation %s, command %s%s, operator %s, account %s, since %s\n",
			label, holder.Operation, stated(holder.Kind), release, stated(holder.Operator), stated(holder.Account), started)
		if status.Stale() {
			p.printf("      the lock is free: the operation was killed, or the server was restarted\n")
		}
	case status.Record == lock.RecordUnreadable && status.Held:
		p.printf("    holder: %s; the record of the holder cannot be read\n", output.Unknown)
	case status.Record == lock.RecordUnreadable:
		p.printf("    record of the holder: cannot be read; the next operation that takes the lock writes it new\n")
	}
	if eviction := status.Eviction; eviction != nil {
		p.printf("    eviction: requested by %s, account %s, at %s\n", stated(eviction.Operator), stated(eviction.Account), stated(eviction.Time))
	}
	switch freeze := status.Freeze; {
	case freeze == nil:
	case !freeze.Readable:
		p.printf("    freeze: set; its record cannot be read, and it counts as set\n")
	default:
		p.printf("    freeze: set by %s, account %s, at %s: %s\n", stated(freeze.Operator), stated(freeze.Account), stated(freeze.Time), stated(freeze.Reason))
	}
}
