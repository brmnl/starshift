package static

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// The shells for which the command completion writes a script.
const (
	ShellBash = "bash"
	ShellZsh  = "zsh"
	ShellFish = "fish"
)

// Shells returns the shells for which the command completion writes a
// script, in the order in which the help names them.
func Shells() []string {
	return []string{ShellBash, ShellZsh, ShellFish}
}

// The first words of a request for completion candidates. A completion
// script calls starshift with one of them: the first asks for candidates
// with their descriptions, the second for the candidates alone. Neither is
// a command, and no help lists them (docs/spec/15-cli-and-output.md,
// CLI-004).
const (
	RequestCandidates               = cobra.ShellCompRequestCmd
	RequestCandidatesNoDescriptions = cobra.ShellCompNoDescRequestCmd
)

// Completion runs the command completion: it writes the completion script
// of the shell that the one argument names to standard output. The script
// is the one of the command-line library, which asks starshift for the
// candidates of the word being completed with a request for completion
// candidates. The command reads no configuration and changes no file: it
// installs nothing in the start-up files of a shell.
func Completion(c *Call) error {
	if len(c.Arguments) == 0 {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageMissingArgument,
			Message:  "completion needs the name of a shell",
			Cause:    "the command line names no shell; the command writes a script for " + shellList(),
			Observed: "the command line was rejected; nothing was written",
			Next:     c.Help,
		}
	}
	shell := c.Arguments[0]
	// The script names the program as starshift: the shell completes the
	// command of that name, which is found through the search path.
	root := &cobra.Command{Use: "starshift"}
	var err error
	switch shell {
	case ShellBash:
		err = root.GenBashCompletionV2(c.Stdout, true)
	case ShellZsh:
		err = root.GenZshCompletion(c.Stdout)
	case ShellFish:
		err = root.GenFishCompletion(c.Stdout, true)
	default:
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     exit.UsageInvalidValue,
			Message:  strconv.Quote(shell) + " is not a shell for which completion writes a script",
			Cause:    "the command writes a script for " + shellList() + "; the name is compared as it is typed",
			Observed: "the command line was rejected; nothing was written",
			Next:     c.Help,
		}
	}
	if err != nil {
		return fmt.Errorf("write the completion script for %s: %w", shell, err)
	}
	return nil
}

// shellList names the shells for a sentence.
func shellList() string {
	shells := Shells()
	return strings.Join(shells[:len(shells)-1], ", ") + " and " + shells[len(shells)-1]
}

// The global options whose values decide which configuration gives the
// names: the file and the environment.
const (
	OptionConfig      = "config"
	OptionEnvironment = "environment"
)

// Grammar is what completion knows of the command line: the commands with
// their options and arguments, and the global options that a command line
// may hold before the command. The command line gives it, so that this
// package knows no command.
type Grammar struct {
	// Commands holds every command, in the order of the overview.
	Commands []CommandForm
	// Parents holds the purpose of each command that has subcommands, by
	// its name.
	Parents map[string]string
	// Globals holds every global option.
	Globals []OptionForm
}

// CommandForm is one command as completion sees it.
type CommandForm struct {
	// Words is the name of the command: one word, or the word of a command
	// that has subcommands followed by the word of the subcommand.
	Words   []string
	Purpose string
	// Options holds every option that the command accepts: its own, then
	// the global ones that apply to it.
	Options []OptionForm
	// MaxArguments is the largest number of arguments that the command
	// takes, and Arguments states what completes them.
	MaxArguments int
	Arguments    Source
}

// OptionForm is one option as completion sees it.
type OptionForm struct {
	Name    string
	Short   string
	Meaning string
	// TakesValue states that a value follows the option, and Repeats that
	// the option can be given more than once with an effect: a counter or
	// an option that takes a list.
	TakesValue bool
	Repeats    bool
	// Values states what completes the value.
	Values Source
}

// Source states what completes a value or an argument. The zero value
// completes nothing.
type Source struct {
	// Fixed holds the fixed values, such as text and json.
	Fixed []string
	// Names holds the kinds of names that the configuration file gives.
	Names []NameKind
	// List states that the value is a list whose values are separated by
	// commas, and Selection that it is a selection of servers or services,
	// whose terms are separated by commas and can be exclusions or
	// combinations.
	List      bool
	Selection bool
	// Files states that the value is a file path, which the shell
	// completes.
	Files bool
}

// NameKind is a kind of name that the configuration file gives.
type NameKind int

// The kinds of names that the configuration file gives.
const (
	// NamesEnvironments are the declared environments, or default for a
	// file that declares none.
	NamesEnvironments NameKind = iota + 1
	// NamesServers are the servers and the groups of the inventory, and
	// the term all.
	NamesServers
	// NamesServices are the enabled services, and the term all.
	NamesServices
	// NamesStatefulServices are the enabled stateful services.
	NamesStatefulServices
	// NamesTasks are the tasks.
	NamesTasks
)

// CompletionRequest is one request for completion candidates.
type CompletionRequest struct {
	// Grammar is the grammar of the command line.
	Grammar Grammar
	// Words holds the words of the command line after the program name, up
	// to the word being completed, which is the last one and can be empty.
	Words []string
	// Descriptions states that each candidate is followed by its
	// description.
	Descriptions bool
	// ConfigFromEnvironment is the value of the environment variable that
	// names the configuration file, the default of --config.
	ConfigFromEnvironment string
	// LookupEnv returns the value of an environment variable that the
	// configuration refers to, and whether the variable is set.
	LookupEnv func(name string) (value string, set bool)
	// ToolVersion is the version of the running starshift.
	ToolVersion string
	// Stdout receives the candidates.
	Stdout io.Writer
}

// candidate is one completion candidate with its description.
type candidate struct {
	value       string
	description string
}

// Complete answers a request for completion candidates: it writes the
// candidates of the last word, one on each line, followed by the line of
// the directive to the shell, in the form that the completion scripts of
// the command-line library read (docs/design/assumptions.md, F-1122). The
// hidden request command of that library is not used: it reads variables
// that are no input of starshift and can write a file (F-1123).
//
// Producing candidates has no side effects: Complete contacts nothing,
// resolves no secret, runs no hook, alias or other command of the
// configuration, takes or inspects no lock and writes no file. It reads
// the configuration file, and renders it when it is a template, only for
// a word that names something of the configuration. A file that is
// missing, cannot be read or is not valid gives no names, and Complete
// writes nothing to standard error in any case
// (docs/spec/15-cli-and-output.md, CLI-040).
func Complete(ctx context.Context, r CompletionRequest) error {
	words := r.Words
	if len(words) == 0 {
		words = []string{""}
	}
	line := readLine(r.Grammar, words[:len(words)-1])
	names := &configurationNames{request: r, line: line}
	candidates, directive := line.complete(ctx, r.Grammar, words[len(words)-1], names)
	var text strings.Builder
	for _, c := range candidates {
		value := strings.TrimSpace(firstLine(c.value))
		if value == "" {
			continue
		}
		if description := strings.TrimSpace(firstLine(c.description)); r.Descriptions && description != "" {
			value += "\t" + description
		}
		text.WriteString(value + "\n")
	}
	text.WriteString(":" + strconv.Itoa(int(directive)) + "\n")
	if _, err := io.WriteString(r.Stdout, text.String()); err != nil {
		return fmt.Errorf("write the completion candidates: %w", err)
	}
	return nil
}

// firstLine returns the text up to its first line break: a candidate and
// its description are one line each.
func firstLine(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	return first
}

// completedLine is what the words before the word being completed state.
type completedLine struct {
	// command is the command that the words name, or nil. group is the
	// first word when it names a command that has subcommands, and unknown
	// states that a word names no command: it can be an alias, which
	// completion does not expand.
	command *CommandForm
	group   string
	unknown bool
	// given holds the values of each option that the words hold, with an
	// empty value for an option that takes none.
	given map[string][]string
	// arguments counts the arguments of the command before "--".
	arguments int
	// pending is the option whose value the word being completed is.
	pending *OptionForm
	// passedOn states that the words hold "--".
	passedOn bool
}

// readLine reads the words before the word being completed. It reads them
// as the grammar of the command line does, and reports nothing: a word
// that the grammar would refuse is passed over.
func readLine(g Grammar, words []string) completedLine {
	ln := completedLine{given: map[string][]string{}}
	for _, word := range words {
		switch {
		case ln.passedOn:
		case ln.pending != nil:
			ln.given[ln.pending.Name] = append(ln.given[ln.pending.Name], word)
			ln.pending = nil
		case word == "--":
			ln.passedOn = true
		case strings.HasPrefix(word, "--"):
			name, value, hasValue := strings.Cut(word[2:], "=")
			opt, found := ln.option(g, func(o OptionForm) bool { return o.Name == name })
			switch {
			case !found:
			case opt.TakesValue && !hasValue:
				ln.pending = &opt
			default:
				ln.given[name] = append(ln.given[name], value)
			}
		case len(word) > 1 && word[0] == '-':
			for _, letter := range word[1:] {
				opt, found := ln.option(g, func(o OptionForm) bool { return o.Short == string(letter) })
				switch {
				case !found:
				case opt.TakesValue:
					ln.pending = &opt
				default:
					ln.given[opt.Name] = append(ln.given[opt.Name], "")
				}
			}
		case ln.command != nil || ln.unknown:
			ln.arguments++
		case ln.group != "":
			if cmd, found := findCommand(g, []string{ln.group, word}); found {
				ln.command = cmd
			} else {
				ln.unknown = true
			}
		default:
			if cmd, found := findCommand(g, []string{word}); found {
				ln.command = cmd
			} else if _, parent := g.Parents[word]; parent {
				ln.group = word
			} else {
				ln.unknown = true
			}
		}
	}
	return ln
}

// findCommand returns the command with the given words.
func findCommand(g Grammar, words []string) (*CommandForm, bool) {
	for i := range g.Commands {
		if slices.Equal(g.Commands[i].Words, words) {
			return &g.Commands[i], true
		}
	}
	return nil, false
}

// option returns the first option that the command line may hold at this
// point: a global option or, after a command, one of the command.
func (ln completedLine) option(g Grammar, match func(OptionForm) bool) (OptionForm, bool) {
	options := g.Globals
	if ln.command != nil {
		options = append(slices.Clone(ln.command.Options), g.Globals...)
	}
	for _, opt := range options {
		if match(opt) {
			return opt, true
		}
	}
	return OptionForm{}, false
}

// complete returns the candidates of the word being completed and the
// directive to the shell.
func (ln completedLine) complete(ctx context.Context, g Grammar, word string, names *configurationNames) ([]candidate, cobra.ShellCompDirective) {
	switch {
	case ln.passedOn:
		// The arguments after "--" are passed on: they can be anything,
		// and the shell completes file paths.
		return nil, cobra.ShellCompDirectiveDefault
	case ln.pending != nil:
		return ln.pending.Values.complete(ctx, word, names)
	case strings.HasPrefix(word, "--") && strings.Contains(word, "="):
		// The scripts complete the value after the "=", and put back what
		// precedes it.
		name, value, _ := strings.Cut(word[2:], "=")
		opt, found := ln.option(g, func(o OptionForm) bool { return o.Name == name })
		if !found || !opt.TakesValue {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return opt.Values.complete(ctx, value, names)
	case strings.HasPrefix(word, "-"):
		return ln.optionNames(g, word), cobra.ShellCompDirectiveNoFileComp
	case ln.unknown:
		return nil, cobra.ShellCompDirectiveNoFileComp
	case ln.command != nil:
		if ln.arguments >= ln.command.MaxArguments {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		return ln.command.Arguments.complete(ctx, word, names)
	case ln.group != "":
		var found []candidate
		for _, cmd := range g.Commands {
			if len(cmd.Words) == 2 && cmd.Words[0] == ln.group && strings.HasPrefix(cmd.Words[1], word) {
				found = append(found, candidate{value: cmd.Words[1], description: cmd.Purpose})
			}
		}
		return found, cobra.ShellCompDirectiveNoFileComp
	}
	var found []candidate
	for _, cmd := range g.Commands {
		first := cmd.Words[0]
		if !strings.HasPrefix(first, word) || slices.ContainsFunc(found, func(c candidate) bool { return c.value == first }) {
			continue
		}
		description := cmd.Purpose
		if purpose, parent := g.Parents[first]; parent {
			description = purpose
		}
		found = append(found, candidate{value: first, description: description})
	}
	return found, cobra.ShellCompDirectiveNoFileComp
}

// optionNames returns the options that complete a word that begins with a
// hyphen: the options of the command, or the global options before the
// command. An option that was given and has no effect a second time is
// left out.
func (ln completedLine) optionNames(g Grammar, word string) []candidate {
	options := g.Globals
	if ln.command != nil {
		options = ln.command.Options
	}
	var found []candidate
	for _, opt := range options {
		if len(ln.given[opt.Name]) > 0 && !opt.Repeats {
			continue
		}
		if long := "--" + opt.Name; strings.HasPrefix(long, word) {
			found = append(found, candidate{value: long, description: opt.Meaning})
		}
		if short := "-" + opt.Short; opt.Short != "" && strings.HasPrefix(short, word) {
			found = append(found, candidate{value: short, description: opt.Meaning})
		}
	}
	return found
}

// complete returns the candidates of a value or an argument.
func (s Source) complete(ctx context.Context, word string, names *configurationNames) ([]candidate, cobra.ShellCompDirective) {
	if s.Files {
		return nil, cobra.ShellCompDirectiveDefault
	}
	// A value of a list follows the last comma. A term of a selection
	// follows the last comma or plus sign, and an exclusion begins with a
	// hyphen. What precedes the value stays as it is typed.
	prefix, term := "", word
	separators := ""
	switch {
	case s.Selection:
		separators = ",+"
	case s.List:
		separators = ","
	}
	if at := strings.LastIndexAny(word, separators); separators != "" && at >= 0 {
		prefix, term = word[:at+1], word[at+1:]
	}
	if rest, excluded := strings.CutPrefix(term, "-"); s.Selection && excluded {
		prefix, term = prefix+"-", rest
	}
	var found []candidate
	add := func(value, description string) {
		if strings.HasPrefix(value, term) && !slices.ContainsFunc(found, func(c candidate) bool { return c.value == prefix+value }) {
			found = append(found, candidate{value: prefix + value, description: description})
		}
	}
	for _, value := range s.Fixed {
		add(value, "")
	}
	for _, kind := range s.Names {
		named := names.of(ctx, kind)
		for _, name := range named {
			add(name.value, name.description)
		}
		// The term all of a selection selects every server, or every
		// enabled service, of a configuration that gives names.
		if every, selects := everyOne()[kind]; s.Selection && selects && len(named) > 0 {
			add("all", every)
		}
	}
	return found, cobra.ShellCompDirectiveNoFileComp
}

// everyOne returns the description of the term all of a selection, by the
// kind of names that the selection takes.
func everyOne() map[NameKind]string {
	return map[NameKind]string{NamesServers: "every server", NamesServices: "every enabled service"}
}

// configurationNames reads the names of the configuration file once, when
// a word first needs one.
type configurationNames struct {
	request CompletionRequest
	line    completedLine
	read    bool
	// environments holds the declared environments, and effective the
	// effective configurations whose names are offered.
	environments []string
	effective    []*config.Effective
}

// of returns the names of one kind, each with its description.
func (n *configurationNames) of(ctx context.Context, kind NameKind) []candidate {
	n.load(ctx)
	var found []candidate
	add := func(value, description string) {
		if !slices.ContainsFunc(found, func(c candidate) bool { return c.value == value }) {
			found = append(found, candidate{value: value, description: description})
		}
	}
	if kind == NamesEnvironments {
		for _, environment := range n.environments {
			add(environment, "environment")
		}
		return found
	}
	for _, effective := range n.effective {
		placement := effective.Placement
		switch kind {
		case NamesServers:
			for _, server := range placement.Servers {
				add(server, "server")
			}
			for _, group := range placement.Groups {
				add(group.Name, "group of servers")
			}
		case NamesServices, NamesStatefulServices:
			for _, service := range placement.Services {
				switch {
				case !service.Enabled:
				case service.Stateful:
					add(service.Name, "stateful service")
				case kind == NamesServices:
					add(service.Name, "service")
				}
			}
		case NamesTasks:
			if tasks, declared := effective.Document.Entry("tasks"); declared && tasks.Value != nil {
				for _, task := range tasks.Value.Entries {
					add(task.Key, "task")
				}
			}
		case NamesEnvironments:
		}
	}
	return found
}

// load reads the configuration file and resolves the effective
// configurations whose names are offered: that of the environment that
// the command line names, otherwise that of the environment that the file
// gives without a selection, otherwise those of every declared
// environment. A file that cannot be found, read or rendered, or that is
// not valid, gives no names; an environment whose effective configuration
// is not valid gives none either.
func (n *configurationNames) load(ctx context.Context) {
	if n.read {
		return
	}
	n.read = true
	c := &Call{
		Stderr:     io.Discard,
		LookupEnv:  n.request.LookupEnv,
		ConfigFile: n.request.ConfigFromEnvironment,
	}
	c.Build.Version = n.request.ToolVersion
	if values := n.line.given[OptionConfig]; len(values) > 0 {
		c.ConfigFile = values[len(values)-1]
		if c.ConfigFile == "" {
			return
		}
	}
	cfg, err := c.loadConfiguration(ctx)
	if err != nil {
		return
	}
	n.environments = cfg.Environments
	if len(n.environments) == 0 {
		n.environments = []string{config.DefaultEnvironment}
	}
	selected := n.environments
	var selection *config.SelectionError
	if values := n.line.given[OptionEnvironment]; len(values) > 0 {
		environment, err := cfg.Select(values[len(values)-1])
		if err != nil {
			return
		}
		selected = []string{environment}
	} else if environment, err := cfg.Select(""); err == nil {
		selected = []string{environment}
	} else if !errors.As(err, &selection) {
		return
	}
	for _, environment := range selected {
		effective, err := cfg.Resolve(environment, c.variables().get)
		if err == nil {
			n.effective = append(n.effective, effective)
		}
	}
}
