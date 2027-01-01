package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// wordHelp is the word that is neither a command nor the name of an
// alias.
const wordHelp = "help"

// checkAlias returns the check of an alias against the given commands
// (HKS-025, HKS-027): the name is not that of a command, and the value
// starts with a command and holds only subcommands and options that
// exist and that the command accepts, each with its value. The arguments
// are not checked, because the user can append further ones, and neither
// are the values of the options, which the expanded command checks.
func checkAlias(commands []command) config.AliasCheck {
	return func(name string, words []string) []config.AliasProblem {
		var problems []config.AliasProblem
		switch {
		case slices.Contains(firstWords(commands), name):
			problems = append(problems, config.AliasProblem{Name: true, Message: name + " is a command of starshift and cannot be the name of an alias", Hint: "choose another name"})
		case name == wordHelp:
			problems = append(problems, config.AliasProblem{Name: true, Message: name + " is reserved and cannot be the name of an alias", Hint: "choose another name"})
		}
		if words == nil {
			return problems
		}
		if problem, found := checkAliasValue(name, words, commands); found {
			problems = append(problems, problem)
		}
		return problems
	}
}

// checkAliasValue returns the first problem of the value of an alias.
func checkAliasValue(name string, words []string, commands []command) (config.AliasProblem, bool) {
	if len(words) == 0 || !slices.Contains(firstWords(commands), words[0]) {
		found := "the value is blank"
		if len(words) > 0 {
			found = "got " + quote(words[0])
		}
		return config.AliasProblem{
			Message: "the first word of the value of the alias " + name + " is not a command of starshift: " + found,
			Hint:    "an alias expands to one command line of starshift, without the program name",
		}, true
	}
	ln, err := read(words, commands)
	switch {
	case err != nil && err.Code == exit.UsageMissingCommand:
		// The user appends the subcommand.
		return config.AliasProblem{}, false
	case err == nil:
		err = applicable(ln)
	}
	if err == nil {
		return config.AliasProblem{}, false
	}
	return config.AliasProblem{
		Message: "the value of the alias " + name + " is not a command line of starshift: " + err.Message,
		Hint:    err.Cause,
	}, true
}

// unknownFirstWord reports whether the first word of the command line is
// not a command, so that it can be an alias.
func (ln line) unknownFirstWord() bool {
	return ln.command == nil && ln.group == "" && ln.word != ""
}

// expandAlias looks the first word of the command line up in the aliases
// of the configuration file (CFG-030) and, when it is one, replaces the
// command line of the invocation by the expanded one (HKS-026). The
// expanded command line is written to standard error before anything else
// is done with it. An error is the usage error of a word that is no
// alias, the error of an alias that cannot be read, or the usage error of
// the expanded command line.
func (a *app) expandAlias(ctx context.Context, all []command) error {
	word, at := a.line.word, a.line.wordAt
	before, after := a.typedConfig(at)
	// An option that is typed after the name of an alias belongs to the
	// command that the alias passes arguments on to when the value of the
	// alias holds "--". Whether it does is known only after the aliases
	// were read: the file that is selected without the options after the
	// name decides first.
	selected, call := before, a.staticCall(before)
	aliases, words, found, err := lookUp(ctx, call, all, word)
	if len(before) == 0 && len(after) > 0 && (err != nil || !slices.Contains(words, "--")) {
		selected, call = after, a.staticCall(after)
		aliases, words, found, err = lookUp(ctx, call, all, word)
		if err == nil && slices.Contains(words, "--") {
			return conflictingOptions(nil, "--config is typed after the alias "+word+", which passes on what follows it",
				"the value of the alias holds \"--\", so the option would reach the command after it and not starshift; type --config before the alias")
		}
	}
	for _, path := range selected {
		if path != selected[0] {
			return conflictingOptions(nil, "--config was given more than once with different values",
				fmt.Sprintf("the values are %s and %s", quote(selected[0]), quote(path)))
		}
	}
	switch {
	case err != nil:
		return call.AliasFailure(word, err)
	case !found:
		return unknownWord(word, all, aliases)
	}
	a.alias = word
	a.args = expand(a.args, at, words, all)
	a.shownArgs = make([]string, 0, len(a.args))
	for _, arg := range a.args {
		a.shownArgs = append(a.shownArgs, aliases.Shown(arg))
	}
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_, _ = fmt.Fprintf(a.inv.Stderr, "starshift %s\n", output.CommandLine(a.shownArgs))
	ln, usageErr := scan(a.args, all)
	a.line = ln
	if usageErr != nil {
		return usageErr
	}
	return nil
}

// typedConfig returns the values of --config that are typed before and
// after the argument with the given index.
func (a *app) typedConfig(at int) (before, after []string) {
	for _, opt := range a.line.placed {
		switch {
		case opt.name != optionConfig:
		case opt.from < at:
			before = append(before, opt.value)
		default:
			after = append(after, opt.value)
		}
	}
	return before, after
}

// staticCall returns the call that reads the aliases of the configuration
// file which the values of --config or the environment variable name.
func (a *app) staticCall(paths []string) *static.Call {
	call := &static.Call{Stderr: a.inv.Stderr, LookupEnv: a.lookupEnv, Build: a.inv.Build, ConfigFile: a.inv.Getenv(environmentConfig)}
	if len(paths) > 0 {
		call.ConfigFile, call.EmptyConfigOption = paths[0], paths[0] == ""
	}
	return call
}

// lookUp reads the aliases of the configuration file and returns them
// with the words of the alias of the given name. Without a configuration
// file it returns nothing and no error.
func lookUp(ctx context.Context, call *static.Call, all []command, name string) (aliases *config.Aliases, words []string, found bool, err error) {
	aliases, err = call.Aliases(ctx)
	if err != nil || aliases == nil {
		return nil, nil, false, err
	}
	words, found, err = aliases.Words(name, checkAlias(all))
	return aliases, words, found, err
}

// aliasesForHelp returns the aliases that the overview lists. Without a
// configuration file there is none. When the file cannot be read, one
// line on standard error names the reason, and the help is printed
// without aliases (CLI-002).
func (a *app) aliasesForHelp(ctx context.Context) []config.Alias {
	call := a.staticCall(a.line.given[optionConfig])
	aliases, err := call.Aliases(ctx)
	if err != nil {
		// A note on standard error; a failure to write it changes nothing.
		_ = a.messages.Warning("the aliases of the configuration file are not listed: " + call.Reason(err))
		return nil
	}
	if aliases == nil {
		return nil
	}
	shown := aliases.List()
	for i := range shown {
		shown[i].Value = output.Line(aliases.Shown(shown[i].Value))
	}
	return shown
}

// unknownWord returns the usage error of a first word that is neither a
// command nor an alias. aliases is nil when no configuration file was
// found.
func unknownWord(word string, commands []command, aliases *config.Aliases) *exit.StructuredError {
	failure := unknownCommand(word, commands)
	if aliases == nil {
		failure.Cause += "; no configuration file was found, so there is no alias"
		return failure
	}
	failure.Observed = "the command line was rejected after the aliases of the configuration file were read; no server was contacted and nothing was changed"
	var names []string
	for _, alias := range aliases.List() {
		names = append(names, alias.Name)
	}
	if len(names) == 0 {
		failure.Cause += "; the configuration file " + aliases.Source.Name + " declares no alias"
		return failure
	}
	failure.Message += ", and it is none of the aliases of " + aliases.Source.Name + ": " + strings.Join(names, ", ")
	if closest, ok := closestName(word, names); ok {
		failure.Message += "; the closest alias is " + quote(closest)
	}
	return failure
}

// expand returns the command line with the argument at the given index,
// which is the name of an alias, replaced by the words of its value. An
// option of the value that is typed as well is left out, with its value:
// the options of an alias are defaults. Everything else is kept in its
// order.
func expand(args []string, at int, words []string, commands []command) []string {
	end := at + len(words)
	all := slices.Concat(args[:at], words, args[at+1:])
	ln, _ := read(all, commands)
	typed := map[string]bool{}
	for _, opt := range ln.placed {
		if opt.from < at || opt.from >= end {
			typed[opt.name] = true
		}
	}
	expanded := slices.Clone(all[:at])
	for i := at; i < end; {
		next := i + 1
		// The argument holds one option or a group of short ones.
		var options []string
		kept := "-"
		left := 0
		for _, opt := range ln.placed {
			if opt.from != i {
				continue
			}
			options = append(options, opt.name)
			next = opt.to
			if !typed[opt.name] {
				left++
				kept += string(all[i][min(len(options), len(all[i])-1)])
			}
		}
		switch {
		case left == len(options):
			expanded = append(expanded, all[i:next]...)
		case left > 0:
			expanded = append(expanded, kept)
		}
		i = next
	}
	return append(expanded, all[end:]...)
}
