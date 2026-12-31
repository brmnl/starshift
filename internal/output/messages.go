package output

import (
	"fmt"
	"io"
)

// Messages writes notices, warnings and further detail to standard error,
// one line per message, and leaves out what the verbosity level does not
// show. It never writes to standard output, and it has no part in the
// writing of results and errors, which no level suppresses.
type Messages struct {
	w     io.Writer
	level Level
	color bool
}

// NewMessages returns the writer of messages for standard error with the
// level and the colour of the settings.
func NewMessages(stderr io.Writer, s Settings) *Messages {
	return &Messages{w: stderr, level: s.Level, color: s.StderrColor}
}

// Warning writes a warning. It is written at every level, and it starts
// with the word "Warning", so that it is recognised without colour.
func (m *Messages) Warning(text string) error {
	return m.write(Warnings, WordWarning.Styled(m.color)+": "+text)
}

// Notice writes a notice. It is left out at the level Quiet.
func (m *Messages) Notice(text string) error {
	return m.write(Notices, text)
}

// Detail writes a line that only the levels Verbose and Debug show, such
// as a step with its duration or a command that was run.
func (m *Messages) Detail(text string) error {
	return m.write(Steps, text)
}

// Debug writes a line that only the level Debug shows.
func (m *Messages) Debug(text string) error {
	return m.write(Diagnostics, text)
}

// Stopping writes the line of an event of the orderly stop, for an
// invocation without a Run: a SignalReceived, or a StopLimitReached. The
// line is written at every level. operation is the operation identifier
// of the invocation, or the empty string when it has none: a command that
// changes servers has one, and only its line says that the state on
// servers can be incomplete. With terminal,
// standard error is a terminal, whose current line may hold a question or
// the keys of an interrupt: the line then starts on a line of its own.
// Every other event writes nothing.
func (m *Messages) Stopping(e Event, operation string, terminal bool) error {
	var text string
	switch e := e.(type) {
	case SignalReceived:
		text = signalText(e, operation, operation != "")
	case StopLimitReached:
		text = stopLimitText(e, operation, operation != "")
	default:
		return nil
	}
	if terminal {
		text = "\n" + text
	}
	if _, err := io.WriteString(m.w, text+"\n"); err != nil {
		return fmt.Errorf("write to standard error: %w", err)
	}
	return nil
}

// write writes one line when the level shows the category.
func (m *Messages) write(c Category, line string) error {
	if !m.level.Shows(c) {
		return nil
	}
	if _, err := io.WriteString(m.w, line+"\n"); err != nil {
		return fmt.Errorf("write to standard error: %w", err)
	}
	return nil
}
