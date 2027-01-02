package cli

import (
	"slices"
	"strings"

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

// signalClasses returns the notes of the two exit classes with which a
// signal ends a command: 130 after SIGINT, and 143 after SIGTERM or
// SIGHUP. ended states what the signal ended.
func signalClasses(ended string) []classNote {
	return []classNote{
		{class: exit.Interrupted, when: "SIGINT ended " + ended},
		{class: exit.Terminated, when: "SIGTERM or SIGHUP ended " + ended},
	}
}

// parentPurposes returns the purpose of each command that has subcommands,
// by its name. Such a command does nothing on its own: the command line
// names one of its subcommands.
func parentPurposes() map[string]string {
	return map[string]string{
		commandConfig:  "Check and display the configuration",
		commandIngress: "Observe the shared ingress of servers",
		commandLock:    "Show the locks of servers",
		commandServer:  "Check, prepare and trust servers",
		commandService: "Act on one service",
		commandVolume:  "Delete volumes",
	}
}

// command defines one command: what the command line accepts for it, what
// its help says and what it does.
type command struct {
	// name is the command as the command line names it: one word, or the
	// word of a command that has subcommands followed by the word of the
	// subcommand, such as "config validate".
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
	// globalDefaults states the default of a global option where the
	// command has one of its own, by the name of the option. The help of
	// the command shows it.
	globalDefaults map[string]string
	// globalMeanings states the meaning of a global option where the
	// command gives it one of its own, and globalChecks the rule of its
	// value, each by the name of the option
	// (docs/spec/15-cli-and-output.md, CLI-009).
	globalMeanings map[string]string
	globalChecks   map[string]func(value string) string
	// maxArguments is the largest number of arguments that the command
	// takes. A command with zero takes none.
	maxArguments int
	// passes states that the command defines the arguments after "--":
	// they are passed on unchanged and are not counted among its own
	// (CLI-001).
	passes   bool
	examples []string
	classes  []classNote
	// payload states that the standard output of the command is a payload
	// with a form of its own: --output json does not apply to it, and the
	// environment variable for the form of the result has no effect.
	payload bool
	// documents declares the JSON documents that the command writes when
	// it ran far enough to construct one.
	documents []output.Declaration
	run       func(a *app, cmd *cobra.Command) error
}

// words returns the words of the name of the command: the command and,
// for a subcommand, the subcommand after it.
func (c command) words() []string {
	return strings.Fields(c.name)
}

// parent returns the command that the command is a subcommand of, or the
// empty string for a command that is none.
func (c command) parent() string {
	if words := c.words(); len(words) > 1 {
		return words[0]
	}
	return ""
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
		if !c.accepts(opt) {
			continue
		}
		if def, ok := c.globalDefaults[opt.name]; ok {
			opt.def = def
		}
		if meaning, ok := c.globalMeanings[opt.name]; ok {
			opt.meaning = meaning
		}
		if check, ok := c.globalChecks[opt.name]; ok {
			opt.check = check
		}
		accepted = append(accepted, opt)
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
	// One command per line, so that a new command changes one line.
	all := []command{
		initCommand(),
		deployCommand(),
		rollbackCommand(),
		buildCommand(),
		statusCommand(),
		logsCommand(),
		runCommand(),
		execCommand(),
		serviceStopCommand(),
		releasesCommand(),
		recoverCommand(),
		lockStatusCommand(),
		volumeRemoveCommand(),
		serverCheckCommand(),
		serverSetupCommand(),
		serverTrustCommand(),
		ingressLogsCommand(),
		configValidateCommand(),
		configShowCommand(),
		configRenderCommand(),
		configSchemaCommand(),
		doctorCommand(),
		removeCommand(),
		pruneCommand(),
		versionCommand(),
		completionCommand(),
	}
	accepted := globalsByCommand()
	for i := range all {
		all[i].globals = accepted[all[i].name]
	}
	return all
}

// findWords returns the command that the words of a command line name: one
// word for a command without subcommands, and the word of a command with
// the word of its subcommand otherwise. A word is never split, so a word
// that holds a space names no command.
func findWords(commands []command, words []string) (command, bool) {
	for _, cmd := range commands {
		if slices.Equal(cmd.words(), words) {
			return cmd, true
		}
	}
	return command{}, false
}

// subcommands returns the subcommands of the command with the name parent,
// in the order of the commands.
func subcommands(commands []command, parent string) []command {
	var found []command
	for _, cmd := range commands {
		if parent != "" && cmd.parent() == parent {
			found = append(found, cmd)
		}
	}
	return found
}

// firstWords returns the words that can start a command line: the name of
// each command without subcommands and of each command that has them, each
// once, in the order of the commands.
func firstWords(commands []command) []string {
	var words []string
	for _, cmd := range commands {
		if first := cmd.words()[0]; !slices.Contains(words, first) {
			words = append(words, first)
		}
	}
	return words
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
	parents := map[string]*cobra.Command{}
	for _, cmd := range commands {
		words := cmd.words()
		parent := root
		if name := cmd.parent(); name != "" {
			parent = parents[name]
			if parent == nil {
				parent = &cobra.Command{
					Use:  name,
					Args: cobra.ArbitraryArgs,
					RunE: func(*cobra.Command, []string) error {
						return noSubcommand(name, commands)
					},
				}
				parents[name] = parent
				root.AddCommand(parent)
			}
		}
		sub := &cobra.Command{
			Use:   words[len(words)-1],
			Short: cmd.purpose,
			Args:  cobra.ArbitraryArgs,
			RunE: func(c *cobra.Command, _ []string) error {
				return cmd.run(a, c)
			},
		}
		register(sub.Flags(), cmd.options)
		parent.AddCommand(sub)
	}
	return root
}
