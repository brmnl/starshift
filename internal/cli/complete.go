package cli

import (
	"context"

	"github.com/brmnl/starshift/internal/audit"
	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/hook"
)

// completionRequest reports whether a command line is a request for
// completion candidates, which a completion script sends: its first word
// is one of the two words of such a request. It returns the words after
// that one and whether the candidates have descriptions.
func completionRequest(args []string) (words []string, descriptions, requested bool) {
	if len(args) == 0 {
		return nil, false, false
	}
	switch args[0] {
	case static.RequestCandidates:
		return args[1:], true, true
	case static.RequestCandidatesNoDescriptions:
		return args[1:], false, true
	}
	return nil, false, false
}

// complete answers a request for completion candidates. It reads no
// variable of starshift but the one that names the configuration file,
// checks none, and writes nothing to standard error: the shell shows what
// a completion script writes there. A result that cannot be written to
// standard output ends the invocation with exit class 1 and no message
// (docs/spec/15-cli-and-output.md, CLI-040).
func (a *app) complete(ctx context.Context, words []string, descriptions bool) error {
	err := static.Complete(ctx, static.CompletionRequest{
		Grammar:               completionGrammar(commands()),
		Words:                 words,
		Descriptions:          descriptions,
		ConfigFromEnvironment: a.inv.Getenv(environmentConfig),
		LookupEnv:             a.lookupEnv,
		ToolVersion:           a.inv.Build.Version,
		Stdout:                a.inv.Stdout,
	})
	if err != nil {
		return &exit.StructuredError{Class: exit.Failed, Code: exit.OutputNotWritten, Message: "the completion candidates could not be written to standard output", Cause: err.Error()}
	}
	return nil
}

// completionGrammar returns the grammar of the command line as completion
// sees it.
func completionGrammar(commands []command) static.Grammar {
	g := static.Grammar{Parents: parentPurposes()}
	for _, opt := range globalOptions() {
		g.Globals = append(g.Globals, completionOption(opt, false))
	}
	arguments := argumentSources()
	for _, cmd := range commands {
		form := static.CommandForm{
			Words:        cmd.words(),
			Purpose:      cmd.purpose,
			MaxArguments: cmd.maxArguments,
			Arguments:    arguments[cmd.name],
		}
		for _, opt := range cmd.allOptions() {
			form.Options = append(form.Options, completionOption(opt, cmd.payload))
		}
		g.Commands = append(g.Commands, form)
	}
	return g
}

// completionOption returns an option as completion sees it. For a command
// whose standard output is a payload, --output takes text alone.
func completionOption(opt option, payload bool) static.OptionForm {
	values := valueSources()[opt.name]
	if opt.name == optionOutput && payload {
		values.Fixed = []string{outputText}
	}
	return static.OptionForm{
		Name:       opt.name,
		Short:      opt.short,
		Meaning:    opt.meaning,
		TakesValue: opt.kind.takesValue(),
		Repeats:    opt.kind == kindCounter || opt.kind == kindList,
		Values:     values,
	}
}

// valueSources returns what completes the value of each option that takes
// one, by the name of the option. An option whose value is a duration, a
// number, an identifier or free text completes nothing; it stands in the
// table all the same, so that a test finds an option that was forgotten.
func valueSources() map[string]static.Source {
	var hookPoints []string
	for _, point := range hook.Points() {
		hookPoints = append(hookPoints, string(point))
	}
	none := static.Source{}
	return map[string]static.Source{
		optionConfig:          {Files: true},
		optionLogFile:         {Files: true},
		optionEnvironment:     {Names: []static.NameKind{static.NamesEnvironments}},
		optionServers:         {Names: []static.NameKind{static.NamesServers}, Selection: true},
		optionServices:        {Names: []static.NameKind{static.NamesServices}, Selection: true},
		optionOutput:          {Fixed: []string{outputText, outputJSON}},
		optionSSHProfile:      {Fixed: []string{profileOperator, profileIsolated}},
		optionTimeout:         none,
		optionConnectTimeout:  none,
		optionConnectParallel: none,
		optionLockWait:        none,
		optionSkipHook:        {Fixed: hookPoints, List: true},
		optionUpdateStateful:  {Names: []static.NameKind{static.NamesStatefulServices}, List: true},
		optionStateful:        {Names: []static.NameKind{static.NamesStatefulServices}, List: true},
		optionHooks:           {Fixed: []string{string(audit.HooksCompleted), string(audit.HooksRerun)}},
		optionTail:            {Fixed: []string{"all"}},
		optionVersion:         none,
		optionFormatVersion:   {Fixed: static.FormatVersions()},
		optionRelease:         none,
		optionSince:           none,
		optionUntil:           none,
		optionLimit:           none,
		optionProject:         none,
		optionAddress:         none,
		optionImage:           none,
		optionEnv:             none,
		optionEnvFromSecret:   none,
		optionRunStatus:       none,
		optionRunLogs:         none,
		optionRunWait:         none,
		optionRunCancel:       none,
		optionRunRemove:       none,
		optionFingerprint:     none,
		optionUser:            none,
		optionWorkdir:         none,
	}
}

// argumentSources returns what completes the argument of each command that
// takes one whose value the configuration names, by the name of the
// command: run takes a task, or a service for an ad hoc command, and logs,
// exec and the commands for one service take a service.
func argumentSources() map[string]static.Source {
	return map[string]static.Source{
		commandRun:         {Names: []static.NameKind{static.NamesTasks, static.NamesServices}},
		commandLogs:        {Names: []static.NameKind{static.NamesServices}},
		commandServiceStop: {Names: []static.NameKind{static.NamesServices}},
		commandExec:        {Names: []static.NameKind{static.NamesServices}},
	}
}
