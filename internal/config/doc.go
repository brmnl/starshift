// Package config reads the configuration file of a project and computes
// the effective configuration of an environment.
//
// The work follows the order of evaluation of the specification (CFG-029).
// Load runs the steps that concern the file as a whole, and Resolve those
// that concern one environment:
//
//	Step  Action                                               Where
//	1     Find and read the file                               Load: Locate
//	2     Parse the YAML within the accepted subset and the    Load: Parse
//	      limits, expand aliases and merge keys, leave out
//	      the extension keys
//	3     Check minimum_tool_version and version               Load
//	4     Validate the structure of the whole file, every      Load: structure
//	      environment entry included, against the index of
//	      keys
//	5     Merge the entry of the selected environment over     Resolve
//	      the base configuration
//	6     Substitute variables; check each substituted value   Resolve: structure
//	      against the type and the allowed values of its key
//	7     Apply the server_environment entries of a service    Effective.OnServer
//	      where the environment of a container on one server
//	      is needed
//	8     Fill in the built-in default of every key that has   Resolve: defaulter
//	      no value
//	9     Apply recognised environment variables, then         Resolve: Setting
//	      command-line options, for the settings that have
//	      them
//	10    Check the required keys and the relationships of     Resolve: semantics
//	      the effective configuration
//
// The table of built-in defaults in the file defaults.go has one row for
// every key of the index: its default, or the reason why it has none. A
// default is written there and nowhere else. Step 8 fills the table into
// the effective configuration: every key that the file gives no value gets
// its default where the owning requirement says that one applies. Most
// defaults are the same everywhere; others follow another key, such as the
// timeouts of a service those of the project, or depend on the kind of a
// service or on the place of the key. A map that the index implies exists
// where a key below it has a default; the settings of the shared ingress,
// a signature policy and the settings of DNS validation are filled only
// where the file holds their key. A value that is written in a short form,
// such as a server that is a string, stays as it is written, and
// Effective.Default gives the defaults of the keys that it does not hold.
//
// An entry that step 8 added is marked as a default and has no place in
// the file, and so has an entry that a setting of step 9 supplied. The
// rules of step 10 tell the two kinds apart: where a requirement concerns
// a value that is written, such as a key that is not permitted on a
// service without a route, a rule reads what the file holds, and where it
// needs what a key has, it reads the effective value. No rule holds a
// default of its own, and no diagnostic is located at a value that the
// file does not hold.
//
// Step 7 concerns one server, and step 9 one invocation. Effective.OnServer
// returns the configuration as it applies to a server, with the matching
// server_environment entries merged into the environment of each service
// that runs there. Resolve takes the settings of the invocation; only a
// setting for which its owning document states a recognised environment
// variable or a command-line option has one.
//
// The index of keys in the file index.go is the closed set of keys of the
// configuration: one row for each key with its path, its owning
// requirement, its tier and its form, which is the type of its value
// with the allowed values, the range or the pattern that the owning
// requirement states for the value alone. The structural validation walks
// a document along the index. It reports a key that is not in the index,
// with the closest key of that place as a suggestion, a key that is not
// permitted where it stands, a value of the wrong type and a value outside
// the allowed values, the range or the pattern. An extension key, whose
// name starts with "x-", is accepted at the top level and nowhere else.
//
// The structure of the whole file is checked in step 4, so that an error
// in the entry of an environment that is not selected also ends the
// loading. A scalar that the substitution changes, because it holds a
// variable reference or a "$$", is the exception: its text in the file is
// not the text that its key receives. It is checked in step 6, in the
// effective configuration of the selected environment only.
//
// The relationships of the effective configuration are validated in step
// 10, by the rules in the files semantic*.go: every required key has a
// value, every reference to a server, group, service or secret resolves,
// names are unique and not reserved, and no settings are combined that a
// requirement declares invalid. These rules concern one environment: an
// error in the effective configuration of another environment does not
// stop a command. A rule looks only at parts whose structure is valid: a
// rule about a value that is not valid is left out, because the value was
// reported. Where a rule about one key needs the value of another key that
// is not valid, it reads the default of that key.
//
// All of this is the static stage of validation. It uses the file, the
// variables that the file refers to, and of the project files that the
// configuration names by path their existence, their kind and their
// links, looked at through the project root and never opened. Nothing of
// a server or a registry is part of it: those checks belong to the
// preflight stage of the commands.
//
// A command that validates reports every problem of a file in one run.
// For a file whose structure is not valid, the *InvalidError of Load
// carries the configuration as far as it is valid, and Resolve of that
// configuration returns the further diagnostics of an environment. The
// diagnostics of both, in the order of their positions, are the report.
//
// A diagnostic is an error, which makes the configuration invalid, or a
// warning, which does not: a configuration with warnings only is loaded
// and resolved, and its warnings are returned with it.
//
// The order gives the precedence, lowest first: a built-in default, the
// base configuration, the entry of the selected environment, a
// server_environment entry of a service, a recognised environment
// variable, a command-line option. A substituted value has the rank of
// the place where its reference is written. A template file is rendered in
// step 1 from Release 1 on.
//
// Load returns a Config, or an error for which a command ends with the
// exit class 3: a *SourceError when the file cannot be found or read, and
// an *InvalidError with every diagnostic when the file is not valid. Select
// applies the rules by which a command chooses its environment and returns
// a *SelectionError, a usage error, when they give none. Resolve returns
// the Effective configuration of one environment, or an *InvalidError.
//
// Each diagnostic has a severity, a code, the file, the line and column,
// and the key path under which the value is written: in the base
// configuration, or in the entry of an environment, which the diagnostic
// then names. A diagnostic about a value that an alias stands for has the
// position of the alias and names the alias, its anchor and the line of the
// value.
//
// The type of a value follows from the definition of its key, never from
// the typing of YAML: the readers of the file typing.go give a value its
// type and report a text that the type does not take.
//
// Variables are substituted into scalar values after parsing, so a
// substituted value never changes the structure of the document, and
// nothing is ever executed. The environment is passed in as a function; the
// package never reads the environment of the process, and no diagnostic
// holds the value of a variable.
//
// Reading has no side effects: the package starts no program, opens no
// network connection, resolves no secret and writes no file.
//
// The YAML library is used by this package only, and within it only to
// read the text into nodes.
package config
