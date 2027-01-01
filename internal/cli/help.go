package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/brmnl/starshift/internal/config"
)

const rootSynopsis = "starshift [global options] <command> [options] [arguments]"

// groupSynopsis returns the synopsis of a command that has subcommands.
func groupSynopsis(group string) string {
	return "starshift [global options] " + group + " <subcommand> [options] [arguments]"
}

// printer writes formatted text and keeps the first error of its writer.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) printf(format string, args ...any) {
	if p.err != nil {
		return
	}
	_, p.err = fmt.Fprintf(p.w, format, args...)
}

// writeOverview writes the overview of all commands, and the aliases of
// the configuration file, as output shows them, after them.
func writeOverview(w io.Writer, commands []command, aliases []config.Alias) error {
	p := &printer{w: w}
	p.printf("starshift builds container images and deploys them to Linux servers over SSH.\n\n")
	p.printf("Usage:\n  %s\n", rootSynopsis)
	width := 0
	for _, cmd := range commands {
		width = max(width, len(cmd.name))
	}
	for group, title := range groupTitles() {
		first := true
		for _, cmd := range commands {
			if cmd.group != group {
				continue
			}
			if first {
				p.printf("\n%s:\n", title)
				first = false
			}
			p.printf("  %-*s  %s\n", width, cmd.name, cmd.purpose)
		}
	}
	if len(aliases) > 0 {
		p.printf("\nAliases of the configuration file:\n")
		width = 0
		for _, alias := range aliases {
			width = max(width, len(alias.Name))
		}
		for _, alias := range aliases {
			p.printf("  %-*s  %s\n", width, alias.Name, alias.Value)
		}
	}
	p.printf("\nGlobal options:\n")
	writeOptions(p, []option{globalOption(optionHelp)})
	p.printf("\nRun \"starshift <command> --help\" for the help of a command.\n")
	return p.err
}

// writeGroupHelp writes the help of a command that has subcommands: its
// purpose, its synopsis and one line for each subcommand.
func writeGroupHelp(w io.Writer, group, purpose string, commands []command) error {
	p := &printer{w: w}
	p.printf("%s\n\n", purpose)
	p.printf("Usage:\n  %s\n", groupSynopsis(group))
	members := subcommands(commands, group)
	width := 0
	for _, cmd := range members {
		width = max(width, len(cmd.name)-len(group)-1)
	}
	p.printf("\nSubcommands:\n")
	for _, cmd := range members {
		p.printf("  %-*s  %s\n", width, strings.TrimPrefix(cmd.name, group+" "), cmd.purpose)
	}
	p.printf("\nGlobal options:\n")
	writeOptions(p, []option{globalOption(optionHelp)})
	p.printf("\nRun \"starshift %s <subcommand> --help\" for the help of a subcommand.\n", group)
	return p.err
}

// writeHelp writes the help of one command.
func writeHelp(w io.Writer, cmd command) error {
	p := &printer{w: w}
	p.printf("%s\n\n", cmd.purpose)
	p.printf("Usage:\n  %s\n\n", cmd.synopsis)
	p.printf("%s\n", cmd.description)
	if len(cmd.options) > 0 {
		p.printf("\nOptions:\n")
		writeOptions(p, cmd.options)
	}
	p.printf("\nGlobal options:\n")
	writeOptions(p, cmd.acceptedGlobals())
	p.printf("\nExamples:\n")
	for _, example := range cmd.examples {
		p.printf("  %s\n", example)
	}
	p.printf("\nExit classes:\n")
	for _, note := range cmd.classes {
		p.printf("  %-3d  %s\n", note.class, note.when)
	}
	return p.err
}

func writeOptions(p *printer, options []option) {
	width := 0
	for _, opt := range options {
		width = max(width, len(opt.form()))
	}
	for _, opt := range options {
		p.printf("  %-*s  %s. Default: %s.\n", width, opt.form(), opt.meaning, opt.def)
	}
}

func globalOption(name string) option {
	for _, opt := range globalOptions() {
		if opt.name == name {
			return opt
		}
	}
	return option{}
}

// usageLine returns the synopsis that a usage error shows: that of the
// command, otherwise that of the command with subcommands that the command
// line names, otherwise that of starshift.
func usageLine(cmd *command, group string) string {
	switch {
	case cmd != nil:
		return cmd.synopsis
	case group != "":
		return groupSynopsis(group)
	default:
		return rootSynopsis
	}
}

// synopsis returns the synopsis that a usage error of the command line
// shows.
func (ln line) synopsis() string {
	return usageLine(ln.command, ln.group)
}
