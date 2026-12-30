package definition

import "strings"

// splitCommand splits a command that the configuration writes as a string
// into its arguments (docs/spec/08-services.md, SVC-004). No shell runs,
// and no variable, wildcard or operator is interpreted.
//
//   - Arguments are separated by white space: spaces, tabs, line feeds and
//     carriage returns.
//   - Between single quotes every character stands for itself.
//   - Between double quotes every character stands for itself, except the
//     backslash, which makes the character after it stand for itself.
//   - Outside quotes a backslash makes the character after it stand for
//     itself, also a white space or a quote.
//   - The quotes and such a backslash are no part of an argument. A pair
//     of quotes with nothing between them is an empty argument.
//
// A quote that is never closed ends with the text, and a backslash at the
// end of the text stands for itself: the validation of the configuration
// accepts both.
func splitCommand(text string) []string {
	var (
		arguments []string
		current   strings.Builder
		// open is true while an argument is being read, also an empty
		// one that quotes began.
		open  bool
		quote byte
	)
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case quote == '\'':
			if c == quote {
				quote = 0
			} else {
				current.WriteByte(c)
			}
		case quote == '"':
			switch {
			case c == quote:
				quote = 0
			case c == '\\' && i+1 < len(text):
				i++
				current.WriteByte(text[i])
			default:
				current.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, open = c, true
		case c == '\\':
			open = true
			if i+1 < len(text) {
				i++
				current.WriteByte(text[i])
			} else {
				current.WriteByte(c)
			}
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if open {
				arguments = append(arguments, current.String())
				current.Reset()
				open = false
			}
		default:
			open = true
			current.WriteByte(c)
		}
	}
	if open {
		arguments = append(arguments, current.String())
	}
	return arguments
}
