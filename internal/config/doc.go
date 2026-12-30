// Package config reads the configuration file of a project.
//
// Load finds the file, reads it and checks it, in this order:
//
//  1. Locate finds the file: an explicit path, or the one candidate name
//     that exists in the current working directory.
//  2. Parse reads the text as one YAML document within the accepted subset
//     and the limits on size and structure, and expands aliases and merge
//     keys. The extension keys are then left out.
//  3. The minimum tool version, the format version and the project name
//     are checked.
//
// The type of a value follows from the definition of its key, never from
// the typing of YAML: the readers of the file typing.go give a value its
// type and report a text that the type does not take. A diagnostic about a
// value that an alias stands for names the alias and its anchor.
//
// The result is a Config, or an error for which a command ends with the
// exit class 3: a *SourceError when the file cannot be found or read, and
// an *InvalidError with every diagnostic when the file is not valid. Each
// diagnostic has a severity, a code, the file, the line and column, and
// the key path.
//
// Resolve then gives the effective configuration of a Config: it replaces
// the variable references in the scalar values, after parsing, so that a
// substituted value never changes the structure of the document. The
// environment is passed in as a function; the package never reads the
// environment of the process, and no diagnostic holds the value of a
// variable.
//
// Reading has no side effects: the package starts no program, opens no
// network connection, resolves no secret and writes no file.
//
// The YAML library is used by this package only, and within it only to
// read the text into nodes.
package config
