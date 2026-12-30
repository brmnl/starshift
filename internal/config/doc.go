// Package config reads the configuration file of a project.
//
// Reading has no side effects: the package starts no program, opens no
// network connection, resolves no secret and writes no file. A problem of
// the file is a diagnostic with its severity, its code and its position.
//
// The YAML library is used by this package only, and within it only to
// read the text into nodes. The accepted subset of YAML, the limits on
// size and structure and the expansion of aliases and merge keys are
// enforced here.
package config
