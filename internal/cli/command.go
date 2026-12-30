package cli

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// The groups of the command overview, in the order in which it shows them.
const (
	groupEveryday = iota
	groupReleases
	groupServices
	groupServers
	groupConfiguration
	groupDiagnosis
	groupTool
)

// groupTitles returns the title of each group of the command overview.
func groupTitles() []string {
	return []string{
		groupEveryday:      "Everyday commands",
		groupReleases:      "Releases and recovery",
		groupServices:      "Services",
		groupServers:       "Servers and ingress",
		groupConfiguration: "Configuration and secrets",
		groupDiagnosis:     "Diagnosis and clean-up",
		groupTool:          "The tool itself",
	}
}

// classNote states one exit class that a command can end with.
type classNote struct {
	class exit.Class
	when  string
}

// command defines one command: what the command line accepts for it, what
// its help says and what it does.
type command struct {
	name        string
	group       int
	purpose     string
	synopsis    string
	description string
	// options are the options of the command itself.
	options []option
	// globals names the global options that the command accepts besides
	// the ones that every command accepts. The table of globalsByCommand
	// holds them.
	globals []string
	// arguments states whether the command takes arguments.
	arguments bool
	examples  []string
	classes   []classNote
	// documents declares the JSON documents that the command writes when
	// it ran far enough to construct one.
	documents []output.Declaration
	run       func(a *app, cmd *cobra.Command) error
}

// accepts reports whether the command accepts the global option.
func (c command) accepts(global option) bool {
	return global.everywhere || slices.Contains(c.globals, global.name)
}

// acceptedGlobals returns the global options that the command accepts, in
// the order of the table of global options.
func (c command) acceptedGlobals() []option {
	var accepted []option
	for _, opt := range globalOptions() {
		if c.accepts(opt) {
			accepted = append(accepted, opt)
		}
	}
	return accepted
}

// allOptions returns every option that the command accepts: its own, then
// the global ones.
func (c command) allOptions() []option {
	return append(slices.Clone(c.options), c.acceptedGlobals()...)
}

// commands returns every command of starshift, each with the global
// options that the table of globalsByCommand names for it.
func commands() []command {
	all := []command{versionCommand()}
	accepted := globalsByCommand()
	for i := range all {
		all[i].globals = accepted[all[i].name]
	}
	return all
}

func findCommand(commands []command, name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

// flagSet is the part of a flag set of cobra that the options are
// registered through.
type flagSet interface {
	BoolP(name, shorthand string, value bool, usage string) *bool
	CountP(name, shorthand string, usage string) *int
	StringArrayP(name, shorthand string, value []string, usage string) *[]string
}

func register(flags flagSet, options []option) {
	for _, opt := range options {
		switch opt.kind {
		case kindSwitch:
			flags.BoolP(opt.name, opt.short, false, opt.meaning)
		case kindCounter:
			flags.CountP(opt.name, opt.short, opt.meaning)
		case kindValue, kindList:
			flags.StringArrayP(opt.name, opt.short, nil, opt.meaning)
		}
	}
}

// newRoot builds the command tree. The command line was checked against
// the grammar before the tree runs, so the tree parses the options and
// starts the command.
func (a *app) newRoot(commands []command) *cobra.Command {
	root := &cobra.Command{
		Use:               "starshift",
		Args:              cobra.ArbitraryArgs,
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		RunE: func(*cobra.Command, []string) error {
			return noCommand()
		},
	}
	root.SetOut(a.inv.Stdout)
	root.SetErr(a.inv.Stderr)
	register(root.PersistentFlags(), globalOptions())
	for _, cmd := range commands {
		sub := &cobra.Command{
			Use:   cmd.name,
			Short: cmd.purpose,
			Args:  cobra.ArbitraryArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.run(a, c)
			},
		}
		register(sub.Flags(), cmd.options)
		root.AddCommand(sub)
	}
	return root
}
