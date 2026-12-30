package output

import (
	"os"

	"golang.org/x/term"
)

// Stream names one of the three standard streams of a process.
type Stream int

// The standard streams.
const (
	Stdin Stream = iota
	Stdout
	Stderr
)

// String returns the name of the stream as prose writes it.
func (s Stream) String() string {
	switch s {
	case Stdin:
		return "standard input"
	case Stdout:
		return "standard output"
	case Stderr:
		return "standard error"
	default:
		return "no standard stream"
	}
}

// Detector reports whether a standard stream is a terminal.
type Detector interface {
	IsTerminal(s Stream) bool
}

// Files is the Detector of a process: it examines the files that the
// process uses as its standard streams. A stream without a file is no
// terminal.
type Files struct {
	Stdin  *os.File
	Stdout *os.File
	Stderr *os.File
}

// IsTerminal reports whether the file of the stream is a terminal.
func (f Files) IsTerminal(s Stream) bool {
	var file *os.File
	switch s {
	case Stdin:
		file = f.Stdin
	case Stdout:
		file = f.Stdout
	case Stderr:
		file = f.Stderr
	}
	if file == nil {
		return false
	}
	return term.IsTerminal(int(file.Fd()))
}

// Terminals states which of the standard streams are terminals.
type Terminals struct {
	Stdin  bool
	Stdout bool
	Stderr bool
}

// Detect asks the detector about each standard stream.
func Detect(d Detector) Terminals {
	return Terminals{
		Stdin:  d.IsTerminal(Stdin),
		Stdout: d.IsTerminal(Stdout),
		Stderr: d.IsTerminal(Stderr),
	}
}

// Interactive reports whether a question can be asked and answered: only
// when standard input and standard error are both terminals. Standard
// output, the variable CI and the form of the result have no part in it.
func (t Terminals) Interactive() bool {
	return t.Stdin && t.Stderr
}
