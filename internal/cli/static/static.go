// Package static holds the static commands of starshift: the commands
// that only read or check and that contact no server, resolve no secret,
// run no hook and write no file, except that init creates the starter
// configuration. They are init, version, config validate, config show,
// config render, config schema and completion, with the requests for completion
// candidates that a completion script sends. The package also loads the effective configuration that
// every other command starts from, which is static work as well.
//
// The package is the place of this code so that the rule can be checked
// on the imports: neither the package nor a package of the module that it
// reaches imports a package that starts a program or opens a connection,
// and it does not reach the package of the command line, which holds the
// commands that contact servers. The command line defines each static
// command, with its options and its help, and calls the function of this
// package that does its work.
package static

import (
	"fmt"
	"io"
	"strconv"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

// Call is what the command line gives a static command for one run.
type Call struct {
	// Arguments holds the arguments of the command line that are no
	// options.
	Arguments []string
	// Stdout receives the result of the command.
	Stdout io.Writer
	// Stderr receives everything else.
	Stderr io.Writer
	// LookupEnv returns the value of an environment variable that a
	// configuration refers to, and whether the variable is set.
	LookupEnv func(name string) (value string, set bool)
	// Build describes the running program.
	Build version.Build
	// JSON states that the result is a JSON document.
	JSON bool
	// ConfigFile is the path that names the configuration file: the value
	// of --config, otherwise that of the environment variable. It is empty
	// when neither names a file.
	ConfigFile string
	// EmptyConfigOption states that --config was given with an empty
	// value, which names no file.
	EmptyConfigOption bool
	// Environment is the value of --environment, and EnvironmentGiven
	// states that the option was given.
	Environment      string
	EnvironmentGiven bool
	// Servers holds the values of --servers, one for each use of the
	// option, for a command that takes a selection of servers.
	Servers []string
	// CheckAlias checks an alias of the configuration against the
	// commands and the options of starshift, which the command line knows.
	CheckAlias config.AliasCheck
	// Help holds the next action of a usage error: the command line that
	// prints the help of the command.
	Help []exit.Action
	// Document fills the common members of the document of the command,
	// for a command that ends now with the given errors.
	Document func(schema output.Schema, errs []*exit.StructuredError) output.Document
	// WriteErrors writes errors in their text layout to standard error.
	WriteErrors func(errs []*exit.StructuredError)

	// reader reads the environment variables of the configuration in this
	// run; see variables.
	reader *variableReader
}

// variables returns the reader of the environment variables that the
// template file and the references of the configuration name. One run has
// one, so that no diagnostic shows a value that the run read anywhere.
func (c *Call) variables() *variableReader {
	if c.reader == nil {
		c.reader = &variableReader{lookup: c.LookupEnv}
	}
	return c.reader
}

// options returns what the run knows before it loads the configuration.
func (c *Call) options() config.Options {
	return config.Options{Path: c.ConfigFile, ToolVersion: c.Build.Version, LookupEnv: c.variables().get}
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

// counted returns a number with its unit, in the plural for a number other
// than one.
func counted(number int, unit string) string {
	if number == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(number) + " " + unit + "s"
}
