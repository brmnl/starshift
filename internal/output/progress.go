package output

// Progress is the form in which progress is written to standard error.
type Progress int

// The forms of progress. PlainLines is the zero value: it is correct on
// every stream.
const (
	// PlainLines writes complete lines. Nothing is redrawn and no control
	// sequence is written.
	PlainLines Progress = iota
	// LiveProgress redraws the lines that change in place.
	LiveProgress
)

// String returns the name of the form in lower case.
func (p Progress) String() string {
	if p == LiveProgress {
		return "live"
	}
	return "plain"
}

// ProgressFor decides the form of progress. Plain line output is used when
// standard error is not a terminal, when CI is set to a value other than
// the empty string, "0" or "false", when TERM is "dumb", or when the
// result is a JSON document. Live progress is used in every other case.
//
// Whether progress is shown at all is a question of the level, not of the
// form: see Level.Shows.
func ProgressFor(stderrTerminal, json bool, env Environment) Progress {
	if !stderrTerminal || json || ciSet(env.CI) || env.Term == termDumb {
		return PlainLines
	}
	return LiveProgress
}

// ciSet reports whether a value of the variable CI selects plain line
// output. The values are compared as written.
func ciSet(value string) bool {
	return value != "" && value != "0" && value != "false"
}
