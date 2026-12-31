package hook

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// maxLine is the largest line that is handed on as one line: 64 KiB. A
// longer line is handed on in parts of at most this length, so that an
// entry that writes no line break does not fill the memory.
const maxLine = 64 << 10

// readSize is the number of bytes that one read of the output takes.
const readSize = 32 << 10

// lines is a writer that divides what is written to it into lines and
// hands each line to emit, without its line break. A line ends with a
// line feed; a carriage return directly before it belongs to the line
// break. Bytes that are no valid UTF-8 are replaced by the replacement
// character (HKS-022). A Write never fails.
type lines struct {
	emit func(line string)
	// pending holds the start of a line whose end has not arrived.
	pending []byte
}

// Write takes the next part of the output.
func (l *lines) Write(p []byte) (int, error) {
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
func (l *lines) parts() {
	for len(l.pending) > maxLine {
		end := maxLine
		for start := maxLine - 1; start > maxLine-utf8.UTFMax; start-- {
			if utf8.RuneStart(l.pending[start]) {
				if !utf8.FullRune(l.pending[start:maxLine]) {
					end = start
				}
				break
			}
		}
		l.emit(strings.ToValidUTF8(string(l.pending[:end]), "\uFFFD"))
		l.pending = l.pending[:copy(l.pending, l.pending[end:])]
	}
}

// whole hands on the pending bytes as a complete line.
func (l *lines) whole() {
	l.parts()
	l.emit(strings.ToValidUTF8(string(l.pending), "\uFFFD"))
	l.pending = l.pending[:0]
}

// flush hands on what follows the last line break: output that does not
// end with a line break is a line all the same.
func (l *lines) flush() {
	if len(l.pending) > 0 {
		l.whole()
	}
}

// relay copies the output of an entry from its pipe to the writer until
// every process that holds the output has closed it, or until interrupt
// was called for the pipe. It then takes what the pipe holds at that
// moment and returns: nothing that the entry wrote before it was ended is
// lost, and a process that outlived the end of the entry and still holds
// the output is not waited for.
//
// A writer that fails receives nothing further; the output is read to
// its end all the same, so that the entry is never blocked by it.
func relay(reader *os.File, out io.Writer) {
	buffer := make([]byte, readSize)
	write := func(part []byte) {
		if len(part) == 0 || out == nil {
			return
		}
		if _, err := out.Write(part); err != nil {
			out = nil
		}
	}
	for {
		n, err := reader.Read(buffer)
		write(buffer[:n])
		if err == nil {
			continue
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			drain(reader, buffer, write)
		}
		return
	}
}

// interrupt makes relay stop waiting for further output of the pipe.
func interrupt(reader *os.File) {
	if err := reader.SetReadDeadline(time.Now()); err != nil {
		// The pipe takes no deadline. Closing it ends the read; what it
		// still holds is lost.
		_ = reader.Close()
	}
}

// drain reads what the pipe holds now, without waiting for more.
func drain(reader *os.File, buffer []byte, write func([]byte)) {
	if err := reader.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	raw, err := reader.SyscallConn()
	if err != nil {
		return
	}
	for {
		n := 0
		var failed error
		err := raw.Read(func(descriptor uintptr) bool {
			n, failed = syscall.Read(int(descriptor), buffer)
			// The read is never waited for: the pipe does not block.
			return true
		})
		switch {
		case err != nil:
			return
		case errors.Is(failed, syscall.EINTR):
			continue
		case failed != nil || n <= 0:
			// The pipe is empty, or every process has closed it.
			return
		}
		write(buffer[:n])
	}
}
