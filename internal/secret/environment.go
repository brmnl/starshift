package secret

import (
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// reservedPrefix starts the names of the variables that starshift sets
// itself. No such variable of the starshift process is passed on.
const reservedPrefix = "STARSHIFT_"

// hookMark is the value of STARSHIFT_HOOK for a secret command: with the
// identifier of the invocation it marks a nested invocation (SCT-005).
const hookMark = "secret"

// inherited returns the variables that a secret command receives from
// the starshift process where they are set: the first row of the table of
// SCT-005.
func inherited() []string {
	return []string{
		"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "CI",
	}
}

// readVariable reads the source environment (SCT-002): the value of the
// variable at this time, unchanged. A variable that is not set is the
// fault secret.source_missing. One that is set to the empty string gives
// an empty content, which is the fault secret.empty of every secret that
// takes it.
func (r *Resolver) readVariable(definition Definition) ([]byte, *fault) {
	value, set := r.lookup(definition.Source)
	if !set {
		return nil, &fault{
			code:   exit.SecretSourceMissing,
			reason: definition.origin() + " is not set",
			cause:  "the source environment takes the value that the variable has for the starshift process when the secret is resolved",
			next:   []exit.Action{{Action: "set the variable " + definition.Source + " in the environment in which starshift runs"}},
		}
	}
	return []byte(value), nil
}

// lookup returns the value of a variable of the starshift process and
// whether it is set, through the function of the caller.
func (r *Resolver) lookup(name string) (string, bool) {
	if r.options.Lookup == nil {
		return "", false
	}
	return r.options.Lookup(name)
}

// commandEnvironment returns the complete environment of a secret
// command: the variables of the table of SCT-005 and no others. Nothing
// else of the starshift process is inherited, and no value of a secret is
// among them: a variable that a defined secret names as its source is
// left out of every row, and the values come from the starshift process
// and the invocation only.
//
// A name occurs once. The variables that starshift sets win over a
// selection of pass_environment, and no variable of the starshift
// process whose name begins with STARSHIFT_ is passed on, also where the
// start of a name followed by "*" covers it.
//
// The result is never nil: a nil environment would make the process
// inherit the environment of starshift.
func (r *Resolver) commandEnvironment(definition Definition) []string {
	variables := make([]string, 0, len(inherited())+4+len(definition.PassEnvironment))
	taken := map[string]bool{}
	set := func(name, value string) {
		if !taken[name] {
			taken[name] = true
			variables = append(variables, name+"="+value)
		}
	}
	pass := func(name string) {
		if r.sources[name] || strings.HasPrefix(name, reservedPrefix) || taken[name] {
			return
		}
		if value, found := r.lookup(name); found {
			set(name, value)
		}
	}
	for _, name := range inherited() {
		pass(name)
	}
	set("STARSHIFT_PROJECT", r.options.Project)
	set("STARSHIFT_ENVIRONMENT", r.options.Environment)
	set("STARSHIFT_HOOK", hookMark)
	set("STARSHIFT_OPERATION_ID", r.options.Operation)

	var names []string
	for _, selection := range definition.PassEnvironment {
		start, isStart := strings.CutSuffix(selection, "*")
		if !isVariableName(start) {
			// A bare "*" and a text that is no name select nothing.
			continue
		}
		if !isStart {
			pass(start)
			continue
		}
		if names == nil {
			names = r.variableNames()
		}
		for _, name := range names {
			if strings.HasPrefix(name, start) {
				pass(name)
			}
		}
	}
	return variables
}

// variableNames returns the names of the variables that are set for the
// starshift process, in ascending order and each once. They come from the
// function of the caller, which returns entries of the form "name=value"
// as os.Environ does; the values are read through the lookup.
func (r *Resolver) variableNames() []string {
	names := []string{}
	if r.options.Environ == nil {
		return names
	}
	for _, entry := range r.options.Environ() {
		if name, _, found := strings.Cut(entry, "="); found && name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// isVariableName reports whether a text matches ^[A-Za-z_][A-Za-z0-9_]*$.
func isVariableName(text string) bool {
	if text == "" {
		return false
	}
	for i := range len(text) {
		c := text[i]
		letter := c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		if !letter && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}
