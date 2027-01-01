package cli

import (
	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// commandConfig is the command whose subcommands check and display the
// configuration.
const commandConfig = "config"

// selectedEnvironment returns the value of --environment and whether the
// option was given. No environment variable selects an environment.
func (a *app) selectedEnvironment() (name string, given bool) {
	values := a.line.given[optionEnvironment]
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// lookupEnv returns the value of an environment variable that a
// configuration refers to, and whether the variable is set.
func (a *app) lookupEnv(name string) (string, bool) {
	if a.inv.LookupEnv != nil {
		return a.inv.LookupEnv(name)
	}
	value := a.inv.Getenv(name)
	return value, value != ""
}

// call returns what the command line gives the code of the static
// commands for this run: the streams, the options that every command of
// the configuration shares, and the ways to fill a document and to write
// an error. The package static does the work of a static command and
// loads the configuration of every other command; it cannot reach the
// code of a command that contacts servers.
func (a *app) call() *static.Call {
	environment, given := a.selectedEnvironment()
	values := a.line.given[optionConfig]
	return &static.Call{
		Arguments:         a.line.arguments,
		Stdout:            a.inv.Stdout,
		Stderr:            a.inv.Stderr,
		LookupEnv:         a.lookupEnv,
		Build:             a.inv.Build,
		JSON:              a.form == outputJSON,
		ConfigFile:        a.configFile,
		EmptyConfigOption: len(values) > 0 && values[0] == "",
		Environment:       environment,
		EnvironmentGiven:  given,
		Servers:           a.line.given[optionServers],
		CheckAlias:        checkAlias(commands()),
		Help:              helpOf(a.line.command),
		Document: func(schema output.Schema, errs []*exit.StructuredError) output.Document {
			return a.newDocument(schema, a.line.command, errs)
		},
		WriteErrors: func(errs []*exit.StructuredError) {
			// Standard error is the last place to report to: a failure to
			// write there cannot be reported anywhere.
			_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
		},
	}
}

// reportedError is the error of a command that has reported it itself: on
// standard error, and with JSON output in the document of the command. It
// carries the exit class and is not reported again.
type reportedError struct {
	err *exit.StructuredError
	// class is the exit class of the command where it is not the class
	// that the error leads to on its own: the class of a command that
	// reports several servers follows from the results of all of them.
	// The zero value states that the class of the error is the class of
	// the command.
	class exit.Class
}

// carried returns the error that carries the exit class of the command.
func (e *reportedError) carried() error {
	if e.class == exit.Success || e.class == e.err.Class {
		return e.err
	}
	return &exit.ClassError{Class: e.class, Err: e.err}
}

// Error returns the message of the error.
func (e *reportedError) Error() string {
	return e.err.Error()
}

// Unwrap returns the structured error.
func (e *reportedError) Unwrap() error {
	return e.err
}
