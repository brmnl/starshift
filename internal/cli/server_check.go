package cli

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// commandServerCheck is the command that examines servers.
const commandServerCheck = commandServer + " check"

// schemaServerCheck identifies the document of the command server check.
const schemaServerCheck output.Schema = "server-check/v1"

// examinedOnly is the observed state of every error of the command, which
// changes nothing on a server.
const examinedOnly = "the server was not examined to the end, and no server was changed"

func serverCheckCommand() command {
	return command{
		name:     commandServerCheck,
		group:    groupServers,
		purpose:  "Check whether servers are ready for deployments",
		synopsis: "starshift server check [--servers <selection>] [--strict] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]",
		description: "Examines the selected servers and reports whether starshift can deploy\n" +
			"to them. Each item is a finding with its identifier, its result, what\n" +
			"was observed, what the check needs and what to do, under the headings\n" +
			"Connection, Platform, Docker and State: the connection and the account,\n" +
			"the host key, the sessions that the SSH service permits, what a session\n" +
			"prints, the operating system and the architecture, the shell and the\n" +
			"utilities of the fixed scripts, the Docker Engine with its version, its\n" +
			"mode, its control groups, its security options and its identity, the\n" +
			"package and the settings of the engine, the free space on the file\n" +
			"system of the data directory of Docker, with a warning below 2 GiB, and\n" +
			"the state directory with its owner, its group and its mode. The\n" +
			"first line of a server shows the account, the address, the port and the\n" +
			"SSH profile, and the last line says ready or not ready and counts the\n" +
			"blocking findings and the warnings. A server that cannot be reached is\n" +
			"reported as a finding, and the other servers are examined.\n" +
			"The command changes nothing on a server, takes no lock and runs no hook.\n" +
			"On the operator machine it writes one thing: the engine identity of a\n" +
			"server that the project has no record of, in the file .starshift/engines.\n" +
			"To count the sessions it opens 10 at once on the connection of a\n" +
			"server. A state directory whose owner, group or mode differs from root,\n" +
			"the group of the Docker socket and 2770 fails its item, also where the\n" +
			"account can use it, and server setup provides the step that corrects it.",
		options: []option{
			{name: optionStrict, kind: kindSwitch, def: "off", meaning: "Count every warning as blocking for the exit class"},
		},
		globalDefaults: map[string]string{optionServers: "the whole inventory"},
		examples: []string{
			"starshift server check",
			"starshift server check --servers web --strict",
			"starshift server check --ssh-profile isolated --output json",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "No finding is blocking on any selected server"},
			{class: exit.Failed, when: "The limit of --timeout was reached"},
			{class: exit.Usage, when: "The command line or the selection of servers is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist"},
			{class: exit.Refused, when: "The OpenSSH client is missing or too old, or the connections could not be prepared"},
			{class: exit.ProblemsFound, when: "A finding is blocking on a server, which includes a server that could not be reached and an item whose result could not be established; with --strict, also a warning"},
		}, signalClasses("the command before every selected server was examined")...),
		documents: []output.Declaration{{
			Schema:      schemaServerCheck,
			Description: "The result of the command server check: for each selected server its account, address, port and SSH profile, whether it is ready, the numbers of its blocking findings and warnings, and one finding for each item. It is written also when a server was not reached.",
			Type:        reflect.TypeFor[serverCheckDocument](),
		}},
		run: runServerCheck,
	}
}

// checkedServerEntry is one selected server in the document of server
// check.
type checkedServerEntry struct {
	Name    string       `json:"name"`
	Outcome serverResult `json:"outcome"`
	// Account is the account that the configuration names, or null where
	// the SSH configuration of the operator determines it. Port is null
	// where the configuration names none.
	Account *string    `json:"account"`
	Address string     `json:"address"`
	Port    *int       `json:"port"`
	Profile sshProfile `json:"ssh_profile"`
	// Ready states that no finding of the server is blocking. Blocking
	// and Warnings count its findings of these severities.
	Ready    bool `json:"ready"`
	Blocking int  `json:"blocking"`
	Warnings int  `json:"warnings"`
	// Findings holds one finding for each item, in the order of the text
	// form. It is empty for a server whose examination was ended.
	Findings []findingEntry `json:"findings"`
}

// serverCheckDocument is the JSON document of the command server check.
type serverCheckDocument struct {
	output.Document
	// Strict states that warnings counted as blocking for the exit class.
	Strict  bool                 `json:"strict"`
	Servers []checkedServerEntry `json:"servers"`
}

func runServerCheck(a *app, cmd *cobra.Command) error {
	strict, err := cmd.Flags().GetBool(optionStrict)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionStrict, err)
	}
	return a.withServers(cmd.Context(), func(ctx context.Context, r *remote) error {
		names := make([]string, 0, len(r.servers))
		for _, server := range r.servers {
			names = append(names, server.Name)
		}
		_ = a.messages.Notice(fmt.Sprintf("Checking %s: %s.", counted(len(names), "server"), strings.Join(names, ", ")))
		contacts, err := r.connect(ctx)
		if err != nil {
			return err
		}
		examinations, notes, err := r.examine(ctx, contacts)
		// The connections are closed and the runtime directory is removed
		// before the result is reported, also after a signal.
		if closeErr := r.close(ctx); closeErr != nil {
			_ = a.messages.Warning(fmt.Sprintf("the connections of the invocation could not be closed in an orderly way: %v", closeErr))
		}
		if err != nil {
			return err
		}
		for _, note := range notes {
			_ = a.messages.Notice(note)
		}
		return a.endServerCheck(ctx, r, examinations, strict)
	})
}

// endServerCheck reports the result of the run: on standard output the
// items of every server or, with JSON output, the document of the
// command, and on standard error the one error of a run with a blocking
// finding or of a run that was ended. The exit class is that of the
// signal when a signal ended work on a server, 1 when the limit of
// --timeout did, 7 with a blocking finding, and 0 otherwise.
func (a *app) endServerCheck(ctx context.Context, r *remote, examinations []*examination, strict bool) error {
	contacts := make([]*contact, 0, len(examinations))
	for _, x := range examinations {
		contacts = append(contacts, x.contact)
	}
	running := ""
	if slices.ContainsFunc(examinations, func(x *examination) bool { return x.cut }) {
		running = "; a fixed script that was reading a server may still run there, where it changes nothing"
	}
	var errs []*exit.StructuredError
	ended := stopErrorOf(ctx, contacts, examinedOnly+running, "these servers were not examined to the end, and no server was changed"+running)
	if ended != nil {
		errs = append(errs, ended)
	}
	for _, x := range examinations {
		// A server that failed for a reason of this machine, and not for
		// one of its own, is an error of the command.
		if x.err != nil && len(x.groups) == 0 {
			errs = append(errs, x.err)
		}
	}
	if blocking := blockingItems(examinations, strict, "starshift "+commandServerCheck); blocking != nil {
		errs = append(errs, blocking)
	}
	class := exit.Success
	if len(errs) > 0 {
		class = errs[0].Class
	}

	var written error
	if a.form == outputJSON {
		written = output.WriteDocument(a.inv.Stdout, a.serverCheckDocument(r, examinations, errs, class, strict))
	} else {
		written = writeServerCheck(a.inv.Stdout, r, examinations, ended)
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

// serverCheckDocument returns the JSON document of the run.
func (a *app) serverCheckDocument(r *remote, examinations []*examination, errs []*exit.StructuredError, class exit.Class, strict bool) serverCheckDocument {
	doc := serverCheckDocument{
		Document: a.newDocument(schemaServerCheck, a.line.command, errs),
		Strict:   strict,
		Servers:  make([]checkedServerEntry, 0, len(examinations)),
	}
	doc.Project = output.Optional(r.config.Project)
	doc.Environment = output.Optional(r.environment)
	for _, d := range r.warnings {
		doc.Warnings = append(doc.Warnings, output.WarningEntry{
			Code:    output.WarningCode(d.Code),
			Message: d.String(),
			Scope:   output.ScopeOf(exit.Scope{}),
		})
	}
	doc.ExitClass, doc.Outcome = class, output.OutcomeOf(class)
	for _, x := range examinations {
		doc.Servers = append(doc.Servers, checkedEntryOf(r, x))
	}
	return doc
}

// checkedEntryOf returns one server as the document of server check
// writes it.
func checkedEntryOf(r *remote, x *examination) checkedServerEntry {
	findings := x.findings()
	blocking, warnings := counts(findings)
	entry := checkedServerEntry{
		Name:     x.server.Name,
		Outcome:  x.result(),
		Account:  output.Optional(x.server.User),
		Address:  x.server.Host,
		Profile:  sshProfile(r.profile.String()),
		Ready:    len(findings) > 0 && blocking == 0,
		Blocking: blocking,
		Warnings: warnings,
		Findings: toFindingEntries(findings),
	}
	if x.server.Port != 0 {
		port := x.server.Port
		entry.Port = &port
	}
	return entry
}

// writeServerCheck writes the result of the run as text: one block for
// each selected server in the order of the inventory. ended is the error
// of a run whose work was ended before every server was examined, or nil.
func writeServerCheck(w interface{ Write([]byte) (int, error) }, r *remote, examinations []*examination, ended *exit.StructuredError) error {
	p := &printer{w: w}
	ready := 0
	for _, x := range examinations {
		p.printf("%s\n", r.firstLineOf(x.server))
		findings := x.findings()
		if len(findings) == 0 {
			code := exit.InternalUnexpected
			switch {
			case ended != nil:
				code = ended.Code
			case x.err != nil:
				code = x.err.Code
			}
			p.printf("  not examined (%s)\n", code)
			continue
		}
		writeGroups(p, x.groups)
		blocking, warnings := counts(findings)
		verdict := "ready"
		if blocking > 0 {
			verdict = "not ready"
		} else {
			ready++
		}
		p.printf("  %s: %s, %s\n", verdict, counted(blocking, "blocking finding"), counted(warnings, "warning"))
	}
	p.printf("Ready: %d of %s.\n", ready, counted(len(examinations), "selected server"))
	return p.err
}
