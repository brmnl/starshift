package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// watched is one selected server of a command that reads what a server
// holds of the project and environment: "status" and "logs". Such a
// command takes no lock and changes nothing.
type watched struct {
	*contact
	// link is the server as the command reaches it, and held the server
	// as the reading procedures of package deploy do. Both are unset for
	// a server that has no connection.
	link operations.Link
	held *deploy.Server
}

// watch returns every contact as a command that reads reaches it, over
// the shared connection that connect opened. A contact whose engine
// cannot be prepared gets the error of its server.
func watch(ctx context.Context, reached *reach, contacts []*contact) []*watched {
	servers := make([]*watched, len(contacts))
	for i, c := range contacts {
		servers[i] = &watched{contact: c}
		if c.connection == nil {
			continue
		}
		link, err := reached.Server(ctx, c.server)
		if err != nil {
			c.fail(ctx, err, stepOpen)
			continue
		}
		servers[i].link = link
		servers[i].held = servers[i].deployServer()
	}
	return servers
}

// deployServer returns the server as the reading procedures of package
// deploy reach it over its link.
func (w *watched) deployServer() *deploy.Server {
	reader := script.Reader{Runner: w.link.Runner, Root: state.Dir}
	return &deploy.Server{
		Name:   w.server.Name,
		Engine: w.link.Engine,
		Reader: reader,
		Clock:  deploy.SystemClock{},
		// Without a lock the ingress is only read.
		Ingress: &ingress.Server{Name: w.server.Name, Engine: w.link.Engine, Reader: reader, Clock: deploy.SystemClock{}, Root: state.Dir},
	}
}

// locks reads the lock of the project and environment and the server-wide
// lock of the server, with the fixed script that reads the status of
// locks.
func (w *watched) locks(ctx context.Context, namespace state.Namespace) (project, serverWide lock.Status, err error) {
	return lock.ReadStatus(ctx, lock.Server{Name: w.server.Name, Runner: w.link.Runner}, namespace)
}

// recordedNames returns the names of the services that the records of a
// server name: the record of each application service and of each
// stateful service, and every release record
// (docs/spec/15-cli-and-output.md, CLI-007).
func recordedNames(survey deploy.Survey, history deploy.History) []string {
	var names []string
	for _, service := range survey.Services {
		if service.Recorded() {
			names = append(names, service.Name)
		}
	}
	for _, record := range history.Records {
		for name := range record.Services {
			names = append(names, name)
		}
		for name := range record.Stateful {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// shownServices is the selection of services of a command that accepts a
// service which only a record names.
type shownServices struct {
	// all states that the command line gives no selection: every service
	// is shown.
	all bool
	// names holds the selected names: the enabled services of the
	// configuration that the selection selects, and the names written in
	// full that only a record makes selectable.
	names []string
	// undeclared and disabled hold the names among them that the
	// configuration does not declare, or declares as disabled.
	undeclared []string
	disabled   []string
}

// holds reports whether the selection selects the service.
func (s shownServices) holds(name string) bool {
	return s.all || slices.Contains(s.names, name)
}

// selectShown evaluates the values of --services for a command that
// accepts a service which only a record names. needsRecords reports
// whether the selection writes such a name in full: the command then reads
// the targeted servers first and passes the names of their records. A
// selection without such a name is evaluated before a server is
// contacted.
func selectShown(inv *inventory.Inventory, values []string, needsRecords bool, recorded []string) (shownServices, error) {
	if len(values) == 0 {
		return shownServices{all: true}, nil
	}
	if !needsRecords {
		recorded = nil
	} else if recorded == nil {
		recorded = []string{}
	}
	selection, err := inv.SelectServices(values, recorded)
	if err != nil {
		return shownServices{}, err
	}
	shown := shownServices{undeclared: selection.Undeclared, disabled: selection.Disabled}
	for _, service := range selection.Services {
		shown.names = append(shown.names, service.Name)
	}
	shown.names = append(shown.names, selection.Disabled...)
	shown.names = append(shown.names, selection.Undeclared...)
	return shown, nil
}

// openEntry is one hook entry of a gate that was started and whose
// outcome no record states (docs/design/design.md, section 7.3).
type openEntry struct {
	// name is the name of the entry, release the release of a pre-switch
	// entry, service the stateful service of a pre_update entry, and
	// where the place in which the entry ran.
	name    string
	release string
	service string
	where   string
}

// openEntries reads the gates of a project and environment on a server
// and returns every entry that was started and is recorded with no
// outcome. A gate that cannot be parsed counts with every entry as
// started (design, section 3.4): it is returned as one entry without a
// name. The error is that of a read that did not return a directory or a
// file.
func openEntries(ctx context.Context, reader deploy.Reader, namespace state.Namespace) ([]openEntry, error) {
	var open []openEntry
	for _, place := range []struct {
		directory string
		suffix    string
		stateful  bool
	}{{namespace.HooksDir(), ".json", false}, {namespace.StatefulDir(), ".hooks.json", true}} {
		names, err := reader.ReadDir(ctx, place.directory)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("list the gates of the hook entries: %w", err)
		}
		slices.Sort(names)
		for _, name := range names {
			subject, isGate := strings.CutSuffix(name, place.suffix)
			if !isGate || strings.HasPrefix(name, ".") || (place.stateful && !state.ValidName(subject)) || (!place.stateful && !state.ValidRelease(subject)) {
				continue
			}
			entry := openEntry{release: subject}
			if place.stateful {
				entry = openEntry{service: subject}
			}
			file := place.directory + "/" + name
			data, err := reader.ReadFile(ctx, file)
			var large *script.TooLargeError
			var refused *script.RefusedError
			switch {
			case errors.Is(err, fs.ErrNotExist):
				continue
			case errors.As(err, &large), errors.As(err, &refused) && refused.Reason == script.RefusedFile:
				open = append(open, entry)
				continue
			case err != nil:
				return nil, fmt.Errorf("read the gate %s: %w", file, err)
			}
			gate, err := state.DecodeGate(file, data)
			if err != nil || (!place.stateful && gate.Subject != subject) {
				open = append(open, entry)
				continue
			}
			if gate.Completed {
				// Every entry of the release or update is completed.
				continue
			}
			for _, recorded := range gate.Entries {
				if recorded.State == state.EntryStarted {
					started := entry
					started.name, started.where = recorded.Name, recorded.Where
					open = append(open, started)
				}
			}
		}
	}
	return open, nil
}

// unobserved returns the error of a source of a reachable server that a
// reading command could not read: the values from that source are
// unknown (docs/spec/14-operations.md, OPR-005).
func unobserved(server, source string, err error) *exit.StructuredError {
	var known *exit.StructuredError
	if errors.As(err, &known) {
		return known
	}
	return &exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.StatusUnobserved,
		Message:  fmt.Sprintf("%s of the server %s could not be read", source, server),
		Scope:    exit.Scope{Server: server},
		Cause:    lock.Shown(err.Error()),
		Observed: "the values from that source are shown as unknown; the command reads only, so no server was changed",
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check --servers " + server},
			{Action: "then run the command again"},
		},
	}
}
