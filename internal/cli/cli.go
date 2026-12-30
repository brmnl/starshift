// Package cli is the command line of starshift: its grammar, its help, the
// form of its results and errors, and the commands themselves.
package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/version"
)

// Invocation is everything that one run of starshift receives from outside.
type Invocation struct {
	// Args is the command line without the program name.
	Args []string
	// Getenv returns the value of an environment variable, or the empty
	// string when it is not set.
	Getenv func(name string) string
	// Stdout receives the result of the command.
	Stdout io.Writer
	// Stderr receives everything else.
	Stderr io.Writer
	// Now returns the current time.
	Now func() time.Time
	// Build describes the running program.
	Build version.Build
}

// app holds the state of one run.
type app struct {
	inv     Invocation
	started time.Time
	// output is the selected form of the result.
	output string
	// outputFromEnvironment states that the environment variable selected it.
	outputFromEnvironment bool
	// supplied holds the settings that environment variables supplied.
	supplied []supplied
	line     line
}

// Run reads the command line and the environment, runs the command that the
// command line names and reports the result. It returns nil on success. A
// failure has been reported when Run returns, and the returned error
// carries the exit class.
func Run(ctx context.Context, inv Invocation) error {
	a := &app{inv: inv, started: inv.Now(), output: outputText}
	all := commands()

	ln, usageErr := scan(inv.Args, all)
	a.line = ln
	if ln.help {
		return a.help(all)
	}
	values, errs := readEnvironment(inv.Getenv)
	a.selectOutput(values[environmentOutput])
	if usageErr != nil {
		errs = append(errs, usageErr)
	}
	if len(errs) > 0 {
		return a.report(errs)
	}
	if len(ln.given[optionVerbose]) > 0 {
		a.noteEnvironment()
	}

	root := a.newRoot(all)
	root.SetArgs(inv.Args)
	if err := root.ExecuteContext(ctx); err != nil {
		return a.fail(err)
	}
	return nil
}

// help prints the help of the command that the command line names, or the
// overview when it names none.
func (a *app) help(all []command) error {
	var err error
	if a.line.command != nil {
		err = writeHelp(a.inv.Stdout, *a.line.command)
	} else {
		err = writeOverview(a.inv.Stdout, all)
	}
	if err != nil {
		return a.fail(fmt.Errorf("write the help: %w", err))
	}
	return nil
}

// selectOutput determines the form of the result: the option on the command
// line, otherwise the valid value of the environment variable, otherwise
// text. It is settled before the invocation is rejected, so that an error
// is reported in the requested form wherever one is stated.
func (a *app) selectOutput(fromEnvironment string) {
	if typed, isTyped := a.typedOutput(); isTyped {
		a.output = typed
		return
	}
	if fromEnvironment != "" {
		a.output = fromEnvironment
		a.outputFromEnvironment = true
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
	_ = writeErrors(a.inv.Stderr, errs, a.line.command)
	if a.output == outputJSON {
		doc := a.newDocument(schemaError, a.line.command, errs)
		// The exit class of the error stands, whether or not the document
		// could be written.
		_ = writeDocument(a.inv.Stdout, doc)
	}
	return errs[0]
}
