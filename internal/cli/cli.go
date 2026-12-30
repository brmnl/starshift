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

// environmentOutput is the variable that holds the default of --output.
const environmentOutput = "STARSHIFT_OUTPUT"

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
	line                  line
}

// Run reads the command line, runs the command that it names and reports
// the result. It returns nil on success. A failure has been reported when
// Run returns, and the returned error carries the exit class.
func Run(ctx context.Context, inv Invocation) error {
	a := &app{inv: inv, started: inv.Now(), output: outputText}
	all := commands()

	ln, usageErr := scan(inv.Args, all)
	a.line = ln
	if ln.help {
		return a.help(all)
	}
	if err := a.selectOutput(); err != nil {
		return a.fail(err)
	}
	if usageErr != nil {
		return a.fail(usageErr)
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
// line, otherwise the environment variable, otherwise text. It is settled
// before the command line is rejected, so that a usage error is reported in
// the requested form wherever the command line states one.
func (a *app) selectOutput() *exit.StructuredError {
	typed, isTyped := a.typedOutput()
	if isTyped {
		a.output = typed
	}
	fromEnvironment := a.inv.Getenv(environmentOutput)
	if fromEnvironment == "" {
		return nil
	}
	if reason := checkOutput(fromEnvironment); reason != "" {
		return &exit.StructuredError{
			Class:    exit.Usage,
			Code:     "usage.invalid_environment_variable",
			Message:  fmt.Sprintf("the environment variable %s has the invalid value %s", environmentOutput, quote(fromEnvironment)),
			Cause:    reason,
			Observed: nothingDone,
			Next:     []exit.Action{{Action: fmt.Sprintf("set %s to text or json, or unset it", environmentOutput)}},
		}
	}
	if !isTyped {
		a.output = fromEnvironment
		a.outputFromEnvironment = true
	}
	return nil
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

// fail reports an error and returns it in its structured form. The error
// is written to standard error and, with JSON output, as a document of the
// kind error to standard output.
func (a *app) fail(err error) error {
	e := structured(err)
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeError(a.inv.Stderr, e, a.line.command)
	if a.output == outputJSON {
		doc := a.newDocument(schemaError, a.line.command, []*exit.StructuredError{e})
		// The exit class of the error stands, whether or not the document
		// could be written.
		_ = writeDocument(a.inv.Stdout, doc)
	}
	return e
}
