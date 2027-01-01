package config

import (
	"fmt"
	"os"
)

// rootError returns the error for a project root that cannot be opened to
// look at the files that the configuration names.
func rootError(source Source, cause error) *SourceError {
	return sourceError(
		fmt.Sprintf("the project root of the configuration file %s cannot be read", source.Name),
		cause.Error(),
		"check the permissions of the directory",
	)
}

// Effective is the effective configuration of one environment: the base
// configuration with the entry of the environment merged over it, the
// variable references replaced, the built-in default of every key that
// has no value, and the settings that the invocation gives.
type Effective struct {
	// Environment is the name of the environment.
	Environment string
	// Server names the server that the configuration applies to. It is
	// set by OnServer and empty otherwise: the environment of a service
	// is then the one that all its containers share.
	Server string
	// Document is the top-level map of the effective configuration. It has
	// no key environments and no extension key. Every value that the file
	// holds has the place where it is written, in the base configuration
	// or in the entry of the environment, and an entry that the entry of
	// the environment supplied names the environment. A scalar that held
	// a variable reference holds the result of the substitution and names
	// the variables it referred to. An entry that a built-in default
	// supplied is marked as a default, and one that a recognised
	// environment variable or a command-line option supplied names it;
	// such an entry has no place in the file. A value that is written in a
	// short form, such as a server that is a string, stays as it is
	// written: the keys that it does not hold are not added, and Default
	// gives their defaults.
	Document *Node
	// Removed lists the keys that the entry of the environment removed
	// from the base configuration, in the order of the base.
	Removed []Removal
	// Placement holds the servers and the groups of the inventory and, for
	// each service, the servers on which it runs, as the validation
	// resolved them.
	Placement Placement
	// Warnings holds the warnings in the order of the file. A command
	// prints them once, on standard error.
	Warnings Diagnostics

	// defaults gives the built-in defaults of the configuration.
	defaults *defaulter
}

// Default returns the built-in default of the key at a key path of the
// effective configuration, given as its keys, such as "servers", "web1",
// "platform": what the key has where the configuration gives it no value.
// It is the default at that place, by the rule of the owning requirement,
// also for a key that has a value and for a key of an entry that is
// written in its short form. It reports false for a key that has no
// default there, and for a configuration that Resolve did not return.
func (e *Effective) Default(keys ...string) (*Node, bool) {
	if e.defaults == nil || len(keys) == 0 {
		return nil, false
	}
	last := len(keys) - 1
	holder := e.defaults.hold(keys[:last]...)
	supplied := e.defaults.defaultOf(holder, e.defaults.formAt(holder.effectivePath()), keys[last])
	return supplied, supplied != nil
}

// Resolve returns the effective configuration of one environment. It runs
// the steps of the order of evaluation that follow the checks of Load:
//
//   - Step 5: the entry of the environment is merged over the base
//     configuration. A key that both hold as maps is merged by key, at
//     every level; any other value of the entry replaces that of the base
//     as a whole or is added; a null value removes the key. The entries of
//     the other environments have no effect.
//   - Step 6: the variable references in the scalar values of the result
//     are replaced. A value that the entry replaced or removed, and a value
//     of another environment, is not substituted, so a variable that is
//     referred to only there need not be set. Each scalar that the
//     substitution changed is then checked against the index of keys: the
//     type of its key, and the allowed values, the range or the pattern.
//     The structure of everything else was checked when the file was
//     loaded.
//   - Step 8: every key that has no value gets its built-in default, where
//     the owning requirement says that a default applies. The table of
//     builtins states the default of each key; a default that follows
//     another key, the kind of a service or the place of the key is
//     computed from the values of the file. The entries that this step
//     adds are marked as defaults and have no place in the file.
//   - Step 9: the settings that the invocation gives are applied: first
//     those of recognised environment variables, then those of
//     command-line options, each to the one key that it names. A default
//     that follows such a key was filled in before and keeps its value.
//   - Step 10: the relationships of the effective configuration are
//     validated: every required key has a value, every reference to a
//     server, group, service or secret resolves, names are unique and not
//     reserved, an enabled service runs on a server, and no settings are
//     combined that a requirement declares invalid. The paths of project
//     files stay inside the project root; of such a file only the
//     existence, the kind and the links are looked at, through the project
//     root, and a file that does not exist is a warning.
//
// The order gives the precedence, lowest first: a built-in default, the
// base configuration, the entry of the environment, a recognised
// environment variable, a command-line option. A substituted value has the
// rank of the place where its reference is written. Step 7, the
// server_environment entries of a service, concerns one server: OnServer
// applies it to the effective configuration where the environment of a
// container on one server is needed.
//
// The rules of step 10 read what the file holds where they ask whether a
// key is written, and the effective value where they need what a key has:
// no rule holds a default of its own, and no diagnostic is located at a
// value that the file does not hold. They belong to the static stage: they
// need nothing but the file, the variables and the project files. Nothing
// of a server or a registry is looked at, no secret is resolved and no
// command of the configuration runs.
//
// environment is a declared environment, or DefaultEnvironment for a
// configuration that declares none; Select gives the one that a command
// acts on. lookup returns the value of an environment variable and whether
// it is set, as os.LookupEnv does. It is called for the variables that the
// substituted values refer to and for no others, and a nil lookup sets no
// variable. The package never reads the environment of the process itself.
//
// A substituted value is always the one scalar that held the reference: it
// adds no key and no entry, whatever the variable holds. Keys are never
// substituted, nor are the values that the specification excludes.
//
// given holds the settings of step 9: the values that the invocation gives
// single keys through a recognised environment variable or a command-line
// option. Only a setting that its owning document states has one, and no
// environment variable sets a configuration key today.
//
// An error is a *SelectionError when the environment is not declared, a
// *SourceError when the project root cannot be opened, a *SettingError
// when a setting of the invocation cannot be applied, and otherwise an
// *InvalidError with every diagnostic, for which a command ends with the
// exit class 3. A warning alone gives no error. No diagnostic holds the
// value of a variable or of a secret. Resolve changes neither c nor its
// document, and it changes no file.
//
// For the configuration that an *InvalidError of Load carries, Resolve
// always returns an *InvalidError: its diagnostics are those of this
// environment, for the parts of the file whose structure is valid, and
// they may hold no error.
func (c *Config) Resolve(environment string, lookup func(name string) (value string, set bool), given ...Setting) (*Effective, error) {
	if !c.declares(environment) {
		return nil, c.undeclared(environment)
	}
	r := &report{file: c.Source.shown()}
	document, removed := c.substituted(environment, lookup, r)
	index := c.index
	if index == nil {
		index = newSchema()
	}

	// Step 8. Every key that has no value gets its built-in default.
	defaults := newDefaulter(index, c.Project, top(document))
	document = defaults.filled()

	// Step 9. The settings of the invocation are applied: those of
	// recognised environment variables, then those of command-line
	// options.
	document, err := defaults.apply(document, given)
	if err != nil {
		return nil, err
	}
	defaults.survey(top(document))

	// Step 10. The relationships of the effective configuration are
	// validated: the required keys, the references between keys and the
	// combinations of settings.
	rules := &semantics{
		report: r, project: c.Project, environment: environment, top: top(document), removed: map[string]Position{}, defaults: defaults,
	}
	for _, removal := range removed {
		rules.removed[removal.Path] = removal.Pos
	}
	if c.Source.Root != "" {
		files, err := os.OpenRoot(c.Source.Root)
		if err != nil {
			return nil, rootError(c.Source, err)
		}
		rules.files = files
	}
	rules.check()
	if rules.files != nil {
		if err := rules.files.Close(); err != nil {
			return nil, rootError(c.Source, err)
		}
	}

	r.diags.sortByPosition()
	// The configuration of a file that is not valid has no effective
	// configuration, also when this environment adds no error.
	if r.diags.HasErrors() || c.partial {
		return nil, &InvalidError{Source: c.Source, Diagnostics: r.diags}
	}
	return &Effective{
		Environment: environment, Document: document, Removed: removed, Placement: rules.resolved(), Warnings: r.diags, defaults: defaults,
	}, nil
}

// substituted runs the steps 5 and 6 for one environment: it merges the
// entry of the environment over the base configuration, replaces the
// variable references and checks each scalar that the substitution
// changed. It returns the document and the keys that the entry removed,
// and reports what it finds.
func (c *Config) substituted(environment string, lookup func(name string) (value string, set bool), r *report) (*Node, []Removal) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}

	// Step 5. The base configuration is the file without the entries of
	// the environments. The key confirm of an entry is no override.
	document := without(c.Document, func(key string) bool { return key == keyEnvironments })
	var removed []Removal
	if entry, found := c.entry(environment); found {
		entry.node = without(entry.node, func(key string) bool { return key == keyConfirm })
		m := &merger{report: r, environment: environment}
		document = m.maps(top(document), entry)
		removed = m.removed
	}

	// Step 6. The variable references are replaced, and each scalar that
	// the substitution changed is checked against the type, the allowed
	// values, the range and the pattern of its key.
	s := &substitution{report: r, lookup: lookup}
	document = s.apply(top(document))
	index := c.index
	if index == nil {
		index = newSchema()
	}
	(&structure{report: r, schema: index}).document(top(document), c.partial)
	return document, removed
}
