package config

// keyEnvironments is the top-level key that holds the entries of the
// environments. What is outside it is the base configuration.
const keyEnvironments = "environments"

// Effective is an effective configuration: what the file states once the
// variable references of its values are replaced.
type Effective struct {
	// Document is the top-level map of the base configuration. Every
	// scalar value that held a variable reference holds the result of the
	// substitution and names the variables it referred to. The map has no
	// key environments and no extension key.
	Document *Node
	// Warnings holds the warnings in the order of the file. A command
	// prints them once, on standard error.
	Warnings Diagnostics
}

// Resolve returns the effective configuration of the base configuration:
// the variable references in its scalar values are replaced (step 6 of the
// order of evaluation). lookup returns the value of an environment variable
// and whether it is set, as os.LookupEnv does; it is called for the
// variables that the substituted values refer to and for no others, and a
// nil lookup sets no variable. The package never reads the environment of
// the process itself.
//
// A substituted value is always the one scalar that held the reference: it
// adds no key and no entry, whatever the variable holds. Keys are never
// substituted, nor are the values that the specification excludes; the
// entries under environments are no part of the result.
//
// An error is an *InvalidError with every diagnostic, for which a command
// ends with the exit class 3. No diagnostic holds the value of a variable.
// Resolve changes neither c nor its document, and it has no side effects.
func (c *Config) Resolve(lookup func(name string) (value string, set bool)) (*Effective, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	r := &report{file: c.Source.Name}
	base := without(c.Document, func(key string) bool { return key == keyEnvironments })

	s := &substitution{report: r, lookup: lookup}
	document := s.apply(top(base))

	r.diags.sortByPosition()
	if r.diags.HasErrors() {
		return nil, &InvalidError{Source: c.Source, Diagnostics: r.diags}
	}
	return &Effective{Document: document, Warnings: r.diags}, nil
}
