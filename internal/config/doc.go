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
//	4     Validate the structure of the whole file, every      Load
//	      environment entry included
//	5     Merge the entry of the selected environment over     Resolve
//	      the base configuration
//	6     Substitute variables; interpret each substituted     Resolve
//	      value by the type of its key
//	7     Apply the server_environment entries of a service    later
//	8     Fill in the built-in defaults                        later
//	9     Apply recognised environment variables and           later
//	      command-line options
//	10    Check the required keys and the relationships of     Resolve
//	      the effective configuration
//
// Some steps are not complete yet, and each has its place:
//
//   - Step 4: Load checks the project name, the declaration of the
//     environments and the keys that an entry cannot set. Structural
//     validation of every key of the index is added to this step, in
//     decode.
//   - Step 6: Resolve substitutes. The check of each substituted value
//     against the type of its key is added after the substitution.
//   - Steps 7 to 9 follow the substitution in Resolve.
//   - Step 10: Resolve reports a removal of a key that the base does not
//     hold. Semantic validation is added at the end of Resolve.
//
// The order gives the precedence: a value of the entry of the selected
// environment replaces that of the base configuration, and a substituted
// value has the rank of the place where its reference is written. A
// template file is rendered in step 1 from Release 1 on.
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
