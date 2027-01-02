// Package cli is the command line of starshift: its grammar, its help, the
// form of its results and errors, and the commands themselves.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

// Invocation is everything that one run of starshift receives from outside.
type Invocation struct {
	// Args is the command line without the program name.
	Args []string
	// Getenv returns the value of an environment variable, or the empty
	// string when it is not set.
	Getenv func(name string) string
	// LookupEnv returns the value of an environment variable and whether
	// it is set, as os.LookupEnv does. It is called for the variables that
	// a configuration refers to and for no others. With a nil LookupEnv
	// these variables are read through Getenv, and a variable with an
	// empty value then counts as not set.
	LookupEnv func(name string) (value string, set bool)
	// Environ returns the environment of the process as entries of the
	// form "name=value", as os.Environ does. Only the names are taken
	// from it, by the check that looks for variables with the prefix of
	// starshift that it does not recognise. With a nil Environ no such
	// variable is found.
	Environ func() []string
	// Stdin holds the answers to the questions that a command asks. It is
	// read only when standard input and standard error are terminals, and
	// only for a question; a nil Stdin holds no answer.
	Stdin io.Reader
	// Stdout receives the result of the command.
	Stdout io.Writer
	// Stderr receives everything else.
	Stderr io.Writer
	// Terminals states which of the standard streams are terminals. The
	// zero value states that none is one.
	Terminals output.Terminals
	// Now returns the current time.
	Now func() time.Time
	// Sleep waits for a duration, or until ctx ends, which is an error. A
	// command that contacts servers waits through it before it tries a
	// connection again and while another invocation holds the lock of the
	// project file. With a nil Sleep these waits pass on the clock.
	Sleep func(ctx context.Context, wait time.Duration) error
	// Signals delivers the interrupt and termination signals that the
	// process receives: SIGINT, SIGTERM and SIGHUP. The main function
	// registers the channel, and nothing below it receives a signal by
	// another way. The channel has room for two signals or more, so that
	// none is lost while the first is taken. A nil channel delivers none.
	Signals <-chan os.Signal
	// AccountHome is the home directory of the account that runs
	// starshift, as the account database states it. The OpenSSH client
	// takes its own files from that directory, whatever the variable HOME
	// holds. It is empty when the directory is not known.
	AccountHome string
	// SystemKnownHosts names the system-wide known hosts files, the ones
	// that the OpenSSH client reads when no configuration names others,
	// each by an absolute path. With the operator profile they are trust
	// sources of a command that contacts servers, which gives them to the
	// client and reads them itself. The main function names the files of
	// the machine. Without a file, no system-wide file is a trust source.
	SystemKnownHosts []string
	// Build describes the running program.
	Build version.Build

	// hooks lets a test follow the frame of the invocation.
	hooks frameHooks
	// queryLimit is the time that a query of the docker program of the
	// operator machine has for its answer. Zero stands for the default of
	// the package that starts the program; a test sets a shorter time.
	queryLimit time.Duration
	// setupLimit is the time that the setup script of server setup --apply
	// has on one server. Zero stands for the deadline of the requirement;
	// a test sets a shorter time.
	setupLimit time.Duration
	// shell is the path of the program that runs hook entries and secret
	// commands on the operator machine, which doctor looks at and never
	// starts. The empty string stands for the path that the requirements
	// name; a test names a file of its own.
	shell string
}

// app holds the state of one run.
type app struct {
	inv     Invocation
	started time.Time
	// stdout and stderr are the standard streams of the invocation, which
	// inv holds as well: the frame shuts them when the invocation ends at
	// once. ending is the state of the end of the invocation.
	stdout *gate
	stderr *gate
	ending *ending
	// form is the selected form of the result.
	form string
	// formFromEnvironment states that the environment variable selected it.
	formFromEnvironment bool
	// configFile is the path that names the configuration file: the value
	// of --config, otherwise that of the environment variable. It is empty
	// when neither names a file, and for a command that reads no
	// configuration.
	configFile string
	// profile is the name of the SSH profile of a command that contacts
	// servers: the value of --ssh-profile, otherwise that of the
	// environment variable, otherwise operator.
	profile string
	// supplied holds the settings that environment variables supplied.
	supplied []supplied
	line     line
	// args is the command line that runs: that of the invocation or,
	// after an alias was expanded, the expanded one. alias is the name of
	// that alias, or the empty string.
	args  []string
	alias string
	// shownArgs is the expanded command line of an alias as output shows
	// it, without a value that is kept out of output. It is nil without an
	// alias.
	shownArgs []string
	// settings is how the invocation presents what it writes.
	settings output.Settings
	// messages writes notices and further detail to standard error.
	messages *output.Messages
	// standing is what the command has done when it writes its result,
	// and reportedUnwritten states that a result that could not be written
	// was reported.
	standing          standing
	reportedUnwritten bool
}

// Run reads the command line and the environment, runs the command that the
// command line names and reports the result. It returns nil on success. A
// failure has been reported when Run returns, and the returned error
// carries the exit class.
//
// Run ends the invocation as the signals of inv.Signals demand. After the
// first signal a command that contacts servers stops in an orderly way,
// and Run returns when the command has reported what it did: the exit
// class is that of the signal when the signal ended work, and that of the
// result of the command when its work was complete before. After a second
// signal, at the limit of the orderly stop, and for a command that has
// nothing to stop, Run returns at once with the exit class of the first
// signal and does not wait for the command: the caller ends the process.
func Run(ctx context.Context, inv Invocation) error {
	a := &app{inv: inv, started: inv.Now(), form: outputText}
	a.guard()
	return a.supervise(ctx, a.run)
}

// run is the work of the invocation: it reads the command line and the
// environment, runs the command and reports the result.
func (a *app) run(ctx context.Context) error {
	// A request for completion candidates is no command: it produces
	// candidates and does nothing else (CLI-004, CLI-040).
	if words, descriptions, requested := completionRequest(a.inv.Args); requested {
		return a.complete(ctx, words, descriptions)
	}
	return a.written(a.work(ctx))
}

// work does the work of the invocation and reports every error but that of
// a result that could not be written.
func (a *app) work(ctx context.Context) error {
	inv := a.inv
	all := commands()

	ln, usageErr := scan(inv.Args, all)
	a.line, a.args = ln, inv.Args
	if ln.help {
		// Help is text, whatever form of the result was asked for.
		a.present()
		return a.help(ctx, all)
	}
	var lineErr error
	if usageErr != nil {
		lineErr = usageErr
	}
	if usageErr != nil && ln.unknownFirstWord() && usageErr.Code == exit.UsageUnknownCommand {
		// The first word can be an alias (CFG-030). It is the first
		// problem of the command line, so nothing typed before it is
		// wrong.
		lineErr = a.expandAlias(ctx, all)
		if a.line.help {
			a.present()
			return a.help(ctx, all)
		}
	}
	values, errs := readEnvironment(inv.Getenv)
	a.selectOutput(values[environmentOutput])
	a.present()
	if lineErr != nil {
		errs = append(errs, structured(lineErr))
	}
	if len(errs) > 0 {
		return a.report(errs)
	}
	a.selectConfig()
	a.selectProfile(values[environmentSSHProfile])
	a.noteEnvironment()

	root := a.newRoot(all)
	root.SetArgs(a.args)
	if err := root.ExecuteContext(ctx); err != nil {
		// A command that writes its own document for a failure has
		// reported the failure.
		var reported *reportedError
		if errors.As(err, &reported) {
			return reported.carried()
		}
		// The exit status of a command that "run" ran to its end is no
		// error: the command has stated the outcome (CLI-028).
		var status *exit.StatusError
		if errors.As(err, &status) {
			return status
		}
		if a.onlyUnwritten(err) {
			return nil
		}
		// An error of work that a signal or the limit of --timeout ended
		// is reported as that end, wherever the command met it.
		return a.fail(cutShort(ctx, err))
	}
	return nil
}

// help prints the help of the command that the command line names. When it
// names a command with subcommands and none of them, the help lists the
// subcommands, and when it names no command, the help is the overview.
func (a *app) help(ctx context.Context, all []command) error {
	var err error
	switch {
	case a.line.command != nil:
		err = writeHelp(a.inv.Stdout, *a.line.command)
	case a.line.group != "":
		err = writeGroupHelp(a.inv.Stdout, a.line.group, parentPurposes()[a.line.group], all)
	default:
		err = writeOverview(a.inv.Stdout, all, a.aliasesForHelp(ctx))
	}
	if err != nil && !a.onlyUnwritten(err) {
		return a.fail(fmt.Errorf("write the help: %w", err))
	}
	return nil
}

// onlyUnwritten reports whether an error of a command is that of a result
// that could not be written, which the end of the invocation reports.
func (a *app) onlyUnwritten(err error) bool {
	var reported *exit.StructuredError
	cause, _ := a.stdout.failure()
	return cause != nil && !errors.As(err, &reported) && errors.Is(err, cause)
}

// selectOutput determines the form of the result: the option on the command
// line, otherwise the valid value of the environment variable, otherwise
// text. It is settled before the invocation is rejected, so that an error
// is reported in the requested form wherever one is stated.
func (a *app) selectOutput(fromEnvironment string) {
	if typed, isTyped := a.typedOutput(); isTyped {
		a.form = typed
		return
	}
	payload := a.line.command != nil && a.line.command.payload
	if fromEnvironment != "" && !payload {
		a.form = fromEnvironment
		a.formFromEnvironment = true
		a.supplied = append(a.supplied, supplied{setting: "The form of the result", value: fromEnvironment, variable: environmentOutput})
	}
}

// typedOutput returns the value of --output when the command line gives
// exactly one valid value for it.
func (a *app) typedOutput() (string, bool) {
	values := a.line.given[optionOutput]
	if len(values) == 0 {
		return "", false
	}
	for _, value := range values {
		if value != values[0] || checkOutput(value) != "" {
			return "", false
		}
	}
	return values[0], true
}

// selectConfig determines the path that names the configuration file, for
// a command that accepts --config: the value of the option, otherwise the
// value of the environment variable when it is not empty. Without either
// the file is looked for in the current working directory. The command
// line was checked before, so the option has one value.
func (a *app) selectConfig() {
	cmd := a.line.command
	if cmd == nil || !cmd.accepts(globalOption(optionConfig)) {
		return
	}
	if values := a.line.given[optionConfig]; len(values) > 0 {
		a.configFile = values[0]
		return
	}
	if value := a.inv.Getenv(environmentConfig); value != "" {
		a.configFile = value
		a.supplied = append(a.supplied, supplied{setting: "The configuration file", value: value, variable: environmentConfig})
	}
}

// selectProfile determines the SSH profile, for a command that accepts
// --ssh-profile: the value of the option, otherwise the valid value of
// the environment variable, otherwise operator. Neither the variable CI
// nor the project configuration selects the profile. The command line was
// checked before, so the option has one valid value.
func (a *app) selectProfile(fromEnvironment string) {
	cmd := a.line.command
	if cmd == nil || !cmd.accepts(globalOption(optionSSHProfile)) {
		return
	}
	a.profile = profileOperator
	if values := a.line.given[optionSSHProfile]; len(values) > 0 {
		a.profile = values[0]
		return
	}
	if fromEnvironment != "" {
		a.profile = fromEnvironment
		a.supplied = append(a.supplied, supplied{setting: "The SSH profile", value: fromEnvironment, variable: environmentSSHProfile})
	}
}

// present decides how the invocation presents what it writes: the verbosity
// level, colour on each stream, the form of progress and whether a question
// can be asked. It reads the options wherever the command line holds them,
// also on a command line that is then rejected, so that the error of that
// command line is presented as asked. The form of the result is selected
// before.
func (a *app) present() {
	a.settings = output.NewSettings(a.inv.Terminals, output.Options{
		Quiet:   len(a.line.given[optionQuiet]) > 0,
		Verbose: len(a.line.given[optionVerbose]),
		NoColor: len(a.line.given[optionNoColor]) > 0,
		JSON:    a.form == outputJSON,
	}, output.ReadEnvironment(a.inv.Getenv))
	a.messages = output.NewMessages(a.inv.Stderr, a.settings)
}

// fail reports an error and returns it in its structured form.
func (a *app) fail(err error) error {
	return a.report([]*exit.StructuredError{structured(err)})
}

// report reports the errors of the invocation, one or more, and returns
// the first, whose class is the exit class. Each error is written to
// standard error and, with JSON output, all are written in one document of
// the kind error to standard output.
func (a *app) report(errs []*exit.StructuredError) error {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeErrors(a.inv.Stderr, errs, a.line.synopsis(), a.settings.Color(output.Stderr))
	if a.form == outputJSON {
		doc := a.newDocument(output.SchemaError, a.line.command, errs)
		// The exit class of the error stands, whether or not the document
		// could be written; the end of the invocation reports a document
		// that could not.
		_ = output.WriteDocument(a.inv.Stdout, doc)
	}
	return errs[0]
}
