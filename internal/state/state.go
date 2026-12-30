// Package state defines the state directory of a server: where each file
// lies and what each file holds. The state directory is the only memory of
// starshift outside Docker.
//
// The package builds paths and encodes and decodes files. It performs no
// input or output: a file is read and changed through the fixed scripts of
// package script. The layout and the formats are those of
// docs/design/design.md, section 3.
package state

import "io/fs"

// Dir is the state directory of a server.
const Dir = "/var/lib/starshift"

// Format is the format of the state directory and of each of its JSON
// files that this version reads and writes.
const Format = 1

// MinTool is the minimum version of starshift that the file VERSION of a
// state directory of this format names.
const MinTool = "1.0"

// The access rights of the state directory. No file has an execute
// permission bit. A directory carries the set-group-ID bit, so that what
// is created in it inherits its group.
const (
	// FileMode is the mode of a file outside the ingress configuration.
	FileMode fs.FileMode = 0o660
	// DirMode is the mode of the state directory and of a directory below
	// it, outside the ingress configuration.
	DirMode = fs.ModeDir | fs.ModeSetgid | 0o770
	// IngressFileMode is the mode of a file of the ingress configuration,
	// which the ingress container reads.
	IngressFileMode fs.FileMode = 0o664
	// IngressDirMode is the mode of a directory of the ingress
	// configuration.
	IngressDirMode = fs.ModeDir | fs.ModeSetgid | 0o775
)
