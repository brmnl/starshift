// Package output decides how one invocation of starshift presents what it
// writes: which standard streams are terminals, whether the invocation is
// interactive, the verbosity level, colour, and the form of progress. It
// also writes notices and warnings, and it holds what every JSON document
// shares: the common members, the conventions for all members, the schema
// identifier and the one way to write a document.
//
// The result of a command goes to standard output and everything else to
// standard error. No decision on the presentation changes a result or an
// exit class: each concerns standard error or the styling of text.
//
// # A command that works
//
// A command that contacts servers or builds reports what it does as
// events, which are plain values (Event), to a Run. The Run shows them on
// standard error, as live progress on a terminal or as plain lines,
// records them in the operation log as they occur, and writes the final
// summary to standard output when the command ends. The command opens the
// files of the operation log itself (OpenLogFile, OpenNamedLogFile) and
// asks for a confirmation through the Run (Run.Confirm) or with Ask.
//
// Nothing here names a stream or a file of the process: every form of
// output is written to an io.Writer that the caller passes in and can
// wrap, the clock and the width of the terminal are functions of the
// caller, and the directories of the log files come from values of the
// environment that the caller reads.
package output

// Names of the environment variables that change the presentation.
const (
	variableNoColor = "NO_COLOR"
	variableCI      = "CI"
	variableTerm    = "TERM"
)

// termDumb is the value of TERM that names a terminal without control
// sequences.
const termDumb = "dumb"

// Options are the options of the command line that change the presentation.
type Options struct {
	// Quiet states that --quiet was given.
	Quiet bool
	// Verbose is the number of times that --verbose was given.
	Verbose int
	// NoColor states that --no-color was given.
	NoColor bool
	// JSON states that the result is a JSON document.
	JSON bool
}

// Environment holds the values of the environment variables that change
// the presentation. An empty value means that the variable is not set.
type Environment struct {
	// NoColor is the value of NO_COLOR.
	NoColor string
	// CI is the value of CI.
	CI string
	// Term is the value of TERM.
	Term string
}

// ReadEnvironment reads the variables of Environment through getenv, which
// returns the empty string for a variable that is not set.
func ReadEnvironment(getenv func(name string) string) Environment {
	return Environment{
		NoColor: getenv(variableNoColor),
		CI:      getenv(variableCI),
		Term:    getenv(variableTerm),
	}
}

// Settings is how one invocation presents what it writes. It is decided
// once, before the command runs.
type Settings struct {
	// Level is the verbosity of standard error.
	Level Level
	// Interactive states that a question can be asked and answered.
	Interactive bool
	// Progress is the form of progress on standard error.
	Progress Progress
	// StdoutColor states that text on standard output is styled.
	StdoutColor bool
	// StderrColor states that text on standard error is styled.
	StderrColor bool
}

// NewSettings decides the presentation from the streams, the command line
// and the environment. The verbosity level has no effect on any other
// field.
func NewSettings(t Terminals, o Options, env Environment) Settings {
	return Settings{
		Level:       LevelOf(o.Quiet, o.Verbose),
		Interactive: t.Interactive(),
		Progress:    ProgressFor(t.Stderr, o.JSON, env),
		StdoutColor: UseColor(t.Stdout, o.NoColor, env),
		StderrColor: UseColor(t.Stderr, o.NoColor, env),
	}
}

// Color reports whether text on the stream is styled. Standard input is
// never styled.
func (s Settings) Color(stream Stream) bool {
	switch stream {
	case Stdout:
		return s.StdoutColor
	case Stderr:
		return s.StderrColor
	default:
		return false
	}
}
