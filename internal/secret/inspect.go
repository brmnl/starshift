package secret

import "strings"

// SourceProblem is the source of a secret that cannot supply a value, as
// a look at the source without its content finds it.
type SourceProblem struct {
	// Name is the name of the secret.
	Name string
	// Reason states what was found. It names the kind of the source and
	// the source as the configuration writes it.
	Reason string
	// Cause states the rule that the source does not meet, or the message
	// of the operating system.
	Cause string
	// Next states what to do, with a command line where one exists.
	Next string
}

// InspectSources looks at the source of every defined secret without
// reading a value, in the order of the configuration, and returns the
// sources that cannot supply one. A variable is looked up only for
// whether it is set. A file is checked as it is before it is read: its
// path, its kind, its permission bits and its size, and that it can be
// opened; nothing is read from it. A command is not run and not looked
// at.
//
// Nothing is resolved: no value is kept, and a later call of Resolve
// reads every source as if this call had not been made.
func (r *Resolver) InspectSources() []SourceProblem {
	var problems []SourceProblem
	for _, secret := range r.secrets {
		definition := secret.definition
		var found *fault
		switch definition.Kind {
		case SourceEnvironment:
			// The value is not kept: only whether the variable is set
			// counts.
			if _, set := r.lookup(definition.Source); !set {
				found = notSet(definition)
			}
		case SourceFile:
			file, failed := r.openFile(definition)
			if failed == nil {
				// Nothing was read or written, so the error of Close
				// reports no lost data.
				_ = file.Close()
			}
			found = failed
		case SourceCommand:
		}
		if found == nil {
			continue
		}
		var next []string
		for _, action := range found.next {
			text := action.Action
			if action.Command != "" {
				text += ": " + action.Command
			}
			next = append(next, text)
		}
		problems = append(problems, SourceProblem{Name: definition.Name, Reason: found.reason, Cause: found.cause, Next: strings.Join(next, "; ")})
	}
	return problems
}
