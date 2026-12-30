package output

// UseColor reports whether colour is used on a stream: only when the
// stream is a terminal, --no-color was not given, NO_COLOR is unset or
// empty, and TERM is not "dumb".
func UseColor(terminal, noColor bool, env Environment) bool {
	return terminal && !noColor && env.NoColor == "" && env.Term != termDumb
}

// Control sequences that select a foreground colour of the terminal's own
// palette, and the one that ends the styling.
const (
	sequenceRed    = "\x1b[31m"
	sequenceGreen  = "\x1b[32m"
	sequenceYellow = "\x1b[33m"
	sequenceCyan   = "\x1b[36m"
	sequenceReset  = "\x1b[0m"
)

// Word is a status word. Its colour only repeats what the word states, so
// the plain word carries the whole information. Every word is ASCII.
type Word int

// The status words.
const (
	// WordRunning is the state of a phase or step that has not ended.
	WordRunning Word = iota
	// WordDone is the state of a phase or step whose result was verified.
	WordDone
	// WordFailed is the state of a phase or step that failed.
	WordFailed
	// WordSkipped is the state of a phase that did not run.
	WordSkipped
	// WordUnknown is the state of a step whose result is not known.
	WordUnknown
	// WordWarning starts a warning.
	WordWarning
	// WordError starts an error.
	WordError
)

// String returns the plain word. A word that is not defined reads as
// "unknown".
func (w Word) String() string {
	switch w {
	case WordRunning:
		return "running"
	case WordDone:
		return "done"
	case WordFailed:
		return "failed"
	case WordSkipped:
		return "skipped"
	case WordWarning:
		return "Warning"
	case WordError:
		return "Error"
	default:
		return "unknown"
	}
}

// Styled returns the word for a stream: enclosed in the control sequences
// of its colour when color is true, and the plain word otherwise. A
// skipped phase has no colour.
func (w Word) Styled(color bool) string {
	sequence := w.sequence()
	if !color || sequence == "" {
		return w.String()
	}
	return sequence + w.String() + sequenceReset
}

// sequence returns the control sequence of the colour of the word, or the
// empty string for a word without a colour.
func (w Word) sequence() string {
	switch w {
	case WordRunning:
		return sequenceCyan
	case WordDone:
		return sequenceGreen
	case WordFailed, WordError:
		return sequenceRed
	case WordSkipped:
		return ""
	default:
		return sequenceYellow
	}
}
