package output

import (
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// ErrorText returns a structured error in its text layout, with a line
// feed after every line. The layout holds the same content as the error
// in a JSON document. With color, the word that starts the error is
// styled; its colour only repeats what the word states.
func ErrorText(e *exit.StructuredError, color bool) string {
	var text strings.Builder
	fmt.Fprintf(&text, "%s: %s (%s)\n", WordError.Styled(color), e.Message, e.Code)
	if scope := ScopeText(e.Scope); scope != "" {
		fmt.Fprintf(&text, "  Scope:     %s\n", scope)
	}
	fmt.Fprintf(&text, "  Cause:     %s\n", e.Cause)
	fmt.Fprintf(&text, "  Observed:  %s\n", e.Observed)
	label := "Next:"
	for _, next := range e.Next {
		fmt.Fprintf(&text, "  %-9s  %s\n", label, next.Action)
		if next.Command != "" {
			fmt.Fprintf(&text, "               %s\n", next.Command)
		}
		label = ""
	}
	return text.String()
}

// ScopeText returns a scope as the text layout of an error writes it:
// the members that are set, each with its name, separated by commas. A
// scope without a member is the empty string.
func ScopeText(s exit.Scope) string {
	var parts []string
	for _, part := range []struct{ label, value string }{
		{"server", s.Server},
		{"service", s.Service},
		{"release", s.Release},
		{"operation", s.Operation},
		{"phase", s.Phase},
	} {
		if part.value != "" {
			parts = append(parts, part.label+" "+part.value)
		}
	}
	return strings.Join(parts, ", ")
}
