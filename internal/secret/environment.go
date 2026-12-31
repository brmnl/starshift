package secret

import (
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/subprocess"
)

// hookMark is the value of STARSHIFT_HOOK for a secret command: with the
// identifier of the invocation it marks a nested invocation (SCT-005).
const hookMark = "secret"

// readVariable reads the source environment (SCT-002): the value of the
// variable at this time, unchanged. A variable that is not set is the
// fault secret.source_missing. One that is set to the empty string gives
// an empty content, which is the fault secret.empty of every secret that
// takes it.
func (r *Resolver) readVariable(definition Definition) ([]byte, *fault) {
	value, set := r.lookup(definition.Source)
	if !set {
		return nil, notSet(definition)
	}
	return []byte(value), nil
}

// notSet returns the fault of a source environment whose variable is not
// set.
func notSet(definition Definition) *fault {
	return &fault{
		code:   exit.SecretSourceMissing,
		reason: definition.origin() + " is not set",
		cause:  "the source environment takes the value that the variable has for the starshift process when the secret is resolved",
		next:   []exit.Action{{Action: "set the variable " + definition.Source + " in the environment in which starshift runs"}},
	}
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
// start of a name followed by "*" covers it. The first row of the table
// and the selections are those of every declared command, which the
// package subprocess holds.
//
// The result is never nil: a nil environment would make the process
// inherit the environment of starshift.
func (r *Resolver) commandEnvironment(definition Definition) []string {
	environment := subprocess.NewEnvironment(subprocess.Parent{
		Lookup:   r.lookup,
		Environ:  r.options.Environ,
		Withheld: func(name string) bool { return r.sources[name] },
	})
	environment.Inherit()
	environment.Set("STARSHIFT_PROJECT", r.options.Project)
	environment.Set("STARSHIFT_ENVIRONMENT", r.options.Environment)
	environment.Set("STARSHIFT_HOOK", hookMark)
	environment.Set("STARSHIFT_OPERATION_ID", r.options.Operation)
	environment.Pass(definition.PassEnvironment)
	return environment.Entries()
}
