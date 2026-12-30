package output

// Level is the verbosity of standard error. It changes neither the result
// on standard output nor the exit class.
type Level int

// The verbosity levels. Normal is the zero value.
const (
	// Quiet shows warnings and errors only.
	Quiet Level = iota - 1
	// Normal shows progress, notices, warnings and errors, and the output
	// of builds and hooks.
	Normal
	// Verbose shows in addition every step with its duration and each
	// command that is run.
	Verbose
	// Debug shows in addition the diagnostics of the connections and of
	// the requests to the Docker Engine.
	Debug
)

// LevelOf returns the level that the options select: quiet is --quiet and
// verbose the number of times that --verbose was given. The command line
// rejects both together before a level is needed; given both, quiet wins,
// so that nothing is shown that was asked to be left out. More than two
// uses of --verbose select Debug.
func LevelOf(quiet bool, verbose int) Level {
	switch {
	case quiet:
		return Quiet
	case verbose >= 2:
		return Debug
	case verbose == 1:
		return Verbose
	default:
		return Normal
	}
}

// String returns the name of the level in lower case.
func (l Level) String() string {
	switch {
	case l <= Quiet:
		return "quiet"
	case l == Normal:
		return "normal"
	case l == Verbose:
		return "verbose"
	default:
		return "debug"
	}
}

// Category is a kind of content that standard error can show.
type Category int

// The categories of content on standard error.
const (
	// Errors are shown at every level.
	Errors Category = iota
	// Warnings are shown at every level.
	Warnings
	// Questions are the confirmation questions. Verbosity changes no
	// confirmation, so they are shown at every level.
	Questions
	// Notices are remarks that are neither warnings nor errors.
	Notices
	// ProgressLines are the lines of progress, live or plain.
	ProgressLines
	// ProcessOutput is the output of builds and hooks.
	ProcessOutput
	// Steps are the steps on each server with their durations.
	Steps
	// Commands are the commands that starshift runs on the operator
	// machine or on a server.
	Commands
	// Diagnostics are the requests to the Docker Engine, the diagnostics
	// of the SSH connections, timing details and the stack trace after
	// an internal error.
	Diagnostics
)

// Shows reports whether standard error shows the category at the level.
// A category that is not defined is shown at Debug only.
func (l Level) Shows(c Category) bool {
	switch c {
	case Errors, Warnings, Questions:
		return true
	case Notices, ProgressLines, ProcessOutput:
		return l >= Normal
	case Steps, Commands:
		return l >= Verbose
	default:
		return l >= Debug
	}
}
