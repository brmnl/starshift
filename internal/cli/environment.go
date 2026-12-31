package cli

import (
	"fmt"
	"path/filepath"

	"github.com/brmnl/starshift/internal/exit"
)

// The variables that hold the default of a global option.
const (
	// environmentConfig holds the default of --config.
	environmentConfig = "STARSHIFT_CONFIG"
	// environmentOutput holds the default of --output.
	environmentOutput = "STARSHIFT_OUTPUT"
	// environmentSSHProfile holds the default of --ssh-profile.
	environmentSSHProfile = "STARSHIFT_SSH_PROFILE"
	// environmentKnownHosts holds the content of a known hosts file, a
	// trust source of a command that contacts servers.
	environmentKnownHosts = "STARSHIFT_KNOWN_HOSTS"
)

// maxVersionLength is the largest number of characters of a version.
const maxVersionLength = 128

// variable describes one environment variable that starshift reads as an
// input of its own.
type variable struct {
	name string
	// value states the values that the variable takes, in words that
	// complete the sentence "set the variable to".
	value string
	// option names the global option whose default the variable is. It is
	// empty for a variable that stands for no option.
	option string
	// conventional marks a variable that other programs read as well. Its
	// value is never an error.
	conventional bool
	// given marks a variable that starshift gives to hooks. Set in the
	// environment of starshift, it has the one effect that the
	// specification states for it, and its value is never an error.
	given bool
	// check returns why a value is not valid, or the empty string. It is
	// nil where every value that is not empty is accepted when the
	// invocation starts.
	check func(value string) string
}

// variables returns the environment variables that starshift recognises:
// its own, then the conventional ones, then the two that it gives to hooks
// and that mark an invocation as started from a hook. No other variable is
// read as an input, and a variable that is set to the empty string counts
// as not set.
func variables() []variable {
	return []variable{
		// Any text can name a file. Whether the file exists is found when
		// the configuration is loaded.
		{name: environmentConfig, value: "a file path", option: optionConfig},
		{name: environmentOutput, value: "text or json", option: optionOutput, check: checkOutput},
		{name: "STARSHIFT_LOG_FILES", value: "on or off", check: oneOf("on", "off")},
		{name: "STARSHIFT_LOG_DIR", value: "an absolute directory path", check: checkAbsolutePath},
		{name: "STARSHIFT_LOG_MAX_FILES", value: "a whole number from 1", check: checkNumberFromOne},
		{name: "STARSHIFT_LOG_MAX_AGE_DAYS", value: "a whole number from 1", check: checkNumberFromOne},
		{name: environmentSSHProfile, value: "operator or isolated", option: optionSSHProfile, check: checkSSHProfile},
		// The lines of the content are read with the other trust sources,
		// by a command that connects to servers.
		{name: environmentKnownHosts, value: "the content of a known hosts file"},
		{name: "STARSHIFT_SSH_LOG_LEVEL", value: "ERROR, VERBOSE, DEBUG1, DEBUG2 or DEBUG3", check: oneOf("ERROR", "VERBOSE", "DEBUG1", "DEBUG2", "DEBUG3")},
		{name: "STARSHIFT_VERSION", value: "a version", check: checkVersion},
		{name: "NO_COLOR", value: "any value"},

		{name: "CI", value: "any value other than 0 or false", conventional: true},
		{name: "TERM", value: "dumb", conventional: true},
		{name: "XDG_STATE_HOME", value: "an absolute directory path", conventional: true},
		{name: "XDG_RUNTIME_DIR", value: "an absolute directory path", conventional: true},
		{name: "XDG_CACHE_HOME", value: "an absolute directory path", conventional: true},
		{name: "SSH_AUTH_SOCK", value: "a socket path", conventional: true},
		{name: "PATH", value: "a list of directories", conventional: true},
		{name: "HOME", value: "a directory path", conventional: true},
		// The OpenSSH client receives the two, and the runtime folder lies
		// under the third where XDG_RUNTIME_DIR names no usable directory.
		{name: "USER", value: "an account name", conventional: true},
		{name: "LOGNAME", value: "an account name", conventional: true},
		{name: "TMPDIR", value: "an absolute directory path", conventional: true},

		{name: "STARSHIFT_HOOK", value: "a hook point", given: true},
		{name: "STARSHIFT_OPERATION_ID", value: "an operation identifier", given: true},
	}
}

// readEnvironment reads the variables of starshift that have a rule for
// their value. It returns the valid values by the name of the variable and
// one error for every invalid value, in the order of the table. A value is
// checked whether or not the command uses the setting, so that a variable
// has the same effect on every command.
func readEnvironment(getenv func(name string) string) (map[string]string, []*exit.StructuredError) {
	values := map[string]string{}
	var errs []*exit.StructuredError
	for _, v := range variables() {
		if v.conventional || v.given || v.check == nil {
			continue
		}
		value := getenv(v.name)
		if value == "" {
			continue
		}
		if reason := v.check(value); reason != "" {
			errs = append(errs, &exit.StructuredError{
				Class: exit.Usage,
				Code:  exit.UsageInvalidEnvironmentVariable,
				// The value is not repeated: a value that was put into the
				// wrong variable can be a credential, and an error reaches
				// the log of a CI system (CLI-010, CLI-035).
				Message:  fmt.Sprintf("the environment variable %s has an invalid value", v.name),
				Cause:    reason,
				Observed: "the invocation was rejected before a configuration was loaded or a server was contacted; nothing was changed",
				Next:     []exit.Action{{Action: fmt.Sprintf("set %s to %s, or unset it", v.name, v.value)}},
			})
			continue
		}
		values[v.name] = value
	}
	return values, errs
}

// supplied is one setting of the invocation that an environment variable
// supplied.
type supplied struct {
	// setting names the setting at the start of a sentence.
	setting  string
	value    string
	variable string
}

// noteEnvironment states, for each setting that an environment variable
// supplied, which variable it was. The note is a detail: the verbosity
// level decides whether standard error shows it.
func (a *app) noteEnvironment() {
	for _, s := range a.supplied {
		// A note on standard error; a failure to write it changes nothing.
		_ = a.messages.Detail(fmt.Sprintf("%s, %s, is set by the environment variable %s.", s.setting, s.value, s.variable))
	}
}

func checkAbsolutePath(value string) string {
	if !filepath.IsAbs(value) {
		return "the value is not an absolute path"
	}
	return ""
}

func checkNumberFromOne(value string) string {
	n, ok := wholeNumber(value)
	switch {
	case !ok && isDigits(value):
		return "the number is too large"
	case !ok || n < 1:
		return "the value is not a whole number from 1"
	}
	return ""
}

// checkVersion is the check of a version: a letter, a digit or an
// underscore, followed by at most 127 letters, digits, underscores, full
// stops and hyphens.
func checkVersion(value string) string {
	valid := len(value) <= maxVersionLength
	for i := 0; valid && i < len(value); i++ {
		c := value[i]
		word := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
		valid = word || i > 0 && (c == '.' || c == '-')
	}
	if !valid {
		return "the value does not match [A-Za-z0-9_][A-Za-z0-9_.-]{0,127}"
	}
	return ""
}
