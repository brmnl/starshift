package subprocess

import (
	"slices"
	"strings"
)

// ReservedPrefix starts the names of the variables that starshift sets
// itself. No such variable of the starshift process is passed on to a
// declared command.
const ReservedPrefix = "STARSHIFT_"

// Inherited returns the names of the variables that a declared command
// takes over from the starshift process where they are set: the first row
// of the tables of HKS-006 and SCT-005, in the order of the tables.
func Inherited() []string {
	return []string{
		"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR", "CI",
	}
}

// Parent is the environment of the starshift process as a declared
// command may see it. The package reads the environment through these
// functions only.
type Parent struct {
	// Lookup returns the value of a variable of the starshift process and
	// whether it is set, as os.LookupEnv does. A nil Lookup sets no
	// variable.
	Lookup func(name string) (value string, set bool)
	// Environ returns the environment of the starshift process as
	// entries of the form "name=value", as os.Environ does. Only the
	// names are taken from it, for a selection that ends with "*"; every
	// value is read through Lookup.
	Environ func() []string
	// Withheld reports whether a variable is never passed on: one that a
	// defined secret names as its source (HKS-006, SCT-005). A nil
	// Withheld withholds none.
	Withheld func(name string) bool
}

// Environment is the complete environment of a declared command while it
// is put together. It holds each name once, in the order in which the
// names were added, and nothing that the caller did not add: no variable
// of the starshift process reaches the command in another way.
type Environment struct {
	parent Parent
	// entries holds the variables in the form "name=value".
	entries []string
	// places maps a name to its place in entries.
	places map[string]int
}

// NewEnvironment returns an environment without a variable.
func NewEnvironment(parent Parent) *Environment {
	return &Environment{parent: parent, entries: []string{}, places: map[string]int{}}
}

// Inherit adds the variables of Inherited that are set for the starshift
// process.
func (e *Environment) Inherit() {
	for _, name := range Inherited() {
		e.pass(name)
	}
}

// Pass adds the variables that the selections of a key pass_environment
// select, each if it is set for the starshift process: a selection is a
// name, or the start of a name followed by "*", which selects every
// variable whose name begins with it. A bare "*" and a text that is no
// name select nothing.
func (e *Environment) Pass(selections []string) {
	var names []string
	for _, selection := range selections {
		start, isStart := strings.CutSuffix(selection, "*")
		if !IsName(start) {
			continue
		}
		if !isStart {
			e.pass(start)
			continue
		}
		if names == nil {
			names = e.names()
		}
		for _, name := range names {
			if strings.HasPrefix(name, start) {
				e.pass(name)
			}
		}
	}
}

// Set gives a variable its value. A variable that the environment holds
// already keeps its place and takes the new value: what is set later
// wins.
func (e *Environment) Set(name, value string) {
	if place, held := e.places[name]; held {
		e.entries[place] = name + "=" + value
		return
	}
	e.places[name] = len(e.entries)
	e.entries = append(e.entries, name+"="+value)
}

// Entries returns the variables in the form "name=value". The result is
// never nil: a nil environment would make a process inherit the
// environment of starshift.
func (e *Environment) Entries() []string {
	return slices.Clone(e.entries)
}

// pass adds a variable of the starshift process where it is set. A
// variable that is withheld, one whose name begins with ReservedPrefix
// and one that the environment holds already are left as they are.
func (e *Environment) pass(name string) {
	if _, held := e.places[name]; held || strings.HasPrefix(name, ReservedPrefix) {
		return
	}
	if e.parent.Withheld != nil && e.parent.Withheld(name) {
		return
	}
	if e.parent.Lookup == nil {
		return
	}
	if value, set := e.parent.Lookup(name); set {
		e.Set(name, value)
	}
}

// names returns the names of the variables that are set for the
// starshift process, in ascending order and each once.
func (e *Environment) names() []string {
	names := []string{}
	if e.parent.Environ == nil {
		return names
	}
	for _, entry := range e.parent.Environ() {
		if name, _, found := strings.Cut(entry, "="); found && name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// IsName reports whether a text is the name of an environment variable
// as the requirements write it: it matches ^[A-Za-z_][A-Za-z0-9_]*$.
func IsName(text string) bool {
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
