package cli

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// maxLogLine is the length at which a log line is split
// (docs/spec/14-operations.md, OPR-021), and continuationMark what begins
// the continuation of a line that was split.
const (
	maxLogLine       = 64 * 1024
	continuationMark = "[continued] "
)

// logSink writes the log lines of every container of one invocation to
// standard output, one whole line at a time, so that the lines of
// containers that are read at the same time do not mix.
type logSink struct {
	mu  sync.Mutex
	out io.Writer
	// terminal states that standard output is a terminal: control
	// characters are then written in a visible escaped form.
	terminal bool
	// timestamps states that each line keeps the timestamp of the engine.
	timestamps bool
	// err is the first error of a write to standard output.
	err error
}

// write writes one line with its attribution.
func (s *logSink) write(prefix, stamp string, text []byte, continued bool) {
	var line strings.Builder
	line.WriteString(prefix)
	if s.timestamps && stamp != "" {
		line.WriteString(stamp)
		line.WriteByte(' ')
	}
	if continued {
		line.WriteString(continuationMark)
	}
	if s.terminal {
		line.WriteString(visibleLog(text))
	} else {
		line.Write(text)
	}
	line.WriteByte('\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := io.WriteString(s.out, line.String()); err != nil && s.err == nil {
		s.err = err
	}
}

// failed returns the first error of a write to standard output.
func (s *logSink) failed() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// logLine is one line of a log with the timestamp of the engine.
type logLine struct {
	stamp     string
	text      []byte
	continued bool
}

// logStream takes one output stream of one container as the engine sends
// it, every line with its timestamp and one space before it (F-1032),
// and hands each line on. One goroutine writes to a logStream.
type logStream struct {
	// take receives each line. The text is valid until take returns.
	take func(line logLine)
	// touched is called for every part that arrives, or is nil.
	touched func()
	held    []byte
	// stamp is the timestamp of the line whose beginning was handed on
	// because it is longer than a line may be, or empty.
	stamp string
	split bool
}

// Write takes the next part of the stream and hands on every line that
// it completes. A line that is longer than maxLogLine is handed on in
// pieces of that length, each after the first marked as a continuation.
func (l *logStream) Write(p []byte) (int, error) {
	if l.touched != nil {
		l.touched()
	}
	l.held = append(l.held, p...)
	for {
		at, limit := bytes.IndexByte(l.held, '\n'), l.piece()
		switch {
		case at >= 0 && at <= limit:
			l.line(l.held[:at])
			l.stamp, l.split = "", false
			l.held = l.held[at+1:]
		case len(l.held) > limit:
			// The line is longer than one piece of it may be, whether or
			// not its ending has arrived.
			l.line(l.held[:limit])
			l.split = true
			l.held = l.held[limit:]
		default:
			return len(p), nil
		}
	}
}

// piece returns the number of bytes of the held beginning of a line that
// is handed on as one piece: the timestamp, where the line begins with
// one, and maxLogLine bytes of its text.
func (l *logStream) piece() int {
	if l.split {
		return maxLogLine
	}
	if stamp, _, found := bytes.Cut(l.held[:min(len(l.held), 64)], []byte(" ")); found && isStamp(string(stamp)) {
		return len(stamp) + 1 + maxLogLine
	}
	return maxLogLine
}

// line hands one line, or one piece of a line, on.
func (l *logStream) line(text []byte) {
	text = bytes.TrimSuffix(text, []byte("\r"))
	if l.split {
		l.take(logLine{stamp: l.stamp, text: text, continued: true})
		return
	}
	if stamp, rest, found := bytes.Cut(text, []byte(" ")); found && isStamp(string(stamp)) {
		l.stamp = string(stamp)
		l.take(logLine{stamp: l.stamp, text: rest})
		return
	}
	// A line without a timestamp is none that the engine stamped: it is
	// handed on as it is.
	l.take(logLine{text: text})
}

// end hands on what is left of a last line that has no line ending.
func (l *logStream) end() {
	if len(l.held) > 0 {
		l.line(l.held)
		l.held = nil
	}
}

// isStamp reports whether a word is a timestamp of the engine.
func isStamp(word string) bool {
	_, err := time.Parse(time.RFC3339Nano, word)
	return err == nil
}

// visibleLog returns a log line for a terminal: every control character
// in a visible escaped form, except the tab character and the escape
// sequences that only set the colour or the style of text (OPR-021). A
// byte that is no valid text is escaped as well.
func visibleLog(text []byte) string {
	var shown strings.Builder
	for len(text) > 0 {
		if n := styleSequence(text); n > 0 {
			shown.Write(text[:n])
			text = text[n:]
			continue
		}
		r, size := utf8.DecodeRune(text)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&shown, `\x%02x`, text[0])
		case r == '\t':
			shown.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&shown, `\x%02x`, r)
		case r >= 0x80 && r < 0xa0:
			fmt.Fprintf(&shown, `\u%04x`, r)
		default:
			shown.Write(text[:size])
		}
		text = text[size:]
	}
	return shown.String()
}

// styleSequence returns the length of the escape sequence at the
// beginning of text that only sets the colour or the style of text: the
// escape character, "[", digits and semicolons, and "m". It returns zero
// for everything else.
func styleSequence(text []byte) int {
	if len(text) < 3 || text[0] != 0x1b || text[1] != '[' {
		return 0
	}
	for i := 2; i < len(text) && i < 32; i++ {
		switch c := text[i]; {
		case c == 'm':
			return i + 1
		case (c < '0' || c > '9') && c != ';':
			return 0
		}
	}
	return 0
}

// lastLines keeps the last lines of a log in the order in which they
// arrived, for a selection whose line limit the engine would count
// before its upper bound (F-1034).
type lastLines struct {
	limit int
	lines []logLine
}

// add takes one line and drops the oldest where the limit is exceeded.
func (k *lastLines) add(line logLine) {
	if k.limit == 0 {
		return
	}
	kept := logLine{stamp: line.stamp, text: bytes.Clone(line.text), continued: line.continued}
	if len(k.lines) == k.limit {
		copy(k.lines, k.lines[1:])
		k.lines[len(k.lines)-1] = kept
		return
	}
	k.lines = append(k.lines, kept)
}
