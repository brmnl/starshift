package output

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

// MaxLine is the largest line that is handed on as one line: 64 KiB. A
// longer line is handed on in parts of at most this length, so that a
// program that writes no line break does not fill the memory.
const MaxLine = 64 << 10

// Lines is a writer that divides the output of a program, such as a hook
// entry or a build, into lines and hands each line to a function, without
// its line break. A line ends with a line feed; a carriage return directly
// before it belongs to the line break. Bytes that are no valid UTF-8 are
// replaced by the replacement character
// (docs/spec/13-hooks.md, HKS-022). A Write never fails. One writer uses
// a Lines at a time.
type Lines struct {
	emit func(line string)
	// pending holds the start of a line whose end has not arrived.
	pending []byte
}

// NewLines returns a Lines that hands each line to emit.
func NewLines(emit func(line string)) *Lines {
	return &Lines{emit: emit}
}

// Write takes the next part of the output.
func (l *Lines) Write(p []byte) (int, error) {
	rest := p
	for len(rest) > 0 {
		end := bytes.IndexByte(rest, '\n')
		if end < 0 {
			l.pending = append(l.pending, rest...)
			l.parts()
			break
		}
		l.pending = append(l.pending, rest[:end]...)
		l.pending = bytes.TrimSuffix(l.pending, []byte("\r"))
		l.whole()
		rest = rest[end+1:]
	}
	return len(p), nil
}

// parts hands on the start of the pending bytes while they are longer
// than a line may be. A part ends before a character that the limit
// would divide.
func (l *Lines) parts() {
	for len(l.pending) > MaxLine {
		end := MaxLine
		for start := MaxLine - 1; start > MaxLine-utf8.UTFMax; start-- {
			if utf8.RuneStart(l.pending[start]) {
				if !utf8.FullRune(l.pending[start:MaxLine]) {
					end = start
				}
				break
			}
		}
		l.emit(strings.ToValidUTF8(string(l.pending[:end]), "�"))
		l.pending = l.pending[:copy(l.pending, l.pending[end:])]
	}
}

// whole hands on the pending bytes as a complete line.
func (l *Lines) whole() {
	l.parts()
	l.emit(strings.ToValidUTF8(string(l.pending), "�"))
	l.pending = l.pending[:0]
}

// Flush hands on what follows the last line break: output that does not
// end with a line break is a line all the same.
func (l *Lines) Flush() {
	if len(l.pending) > 0 {
		l.whole()
	}
}
