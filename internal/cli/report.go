package cli

import (
	"errors"
	"io"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// newDocument fills the common members for a command that ends now with
// the given errors. The exit class is the class of the first error.
func (a *app) newDocument(schema output.Schema, cmd *command, errs []*exit.StructuredError) output.Document {
	common := output.Common{
		Schema:      schema,
		ToolVersion: a.inv.Build.Version,
		Started:     a.started,
		Finished:    a.inv.Now(),
		Class:       exit.Success,
		Errors:      errs,
	}
	if len(errs) > 0 {
		common.Class = errs[0].Class
	}
	if cmd != nil {
		common.Command = cmd.name
	}
	return output.NewDocument(common)
}

// writeErrors writes the errors in their text layout. When one of them is a
// usage error, the synopsis of the command concerned follows. With color,
// the word that starts each error is styled.
func writeErrors(w io.Writer, errs []*exit.StructuredError, cmd *command, color bool) error {
	p := &printer{w: w}
	usage := false
	for _, e := range errs {
		writeError(p, e, color)
		usage = usage || e.Class == exit.Usage
	}
	if usage {
		p.printf("Usage: %s\n", usageLine(cmd))
	}
	return p.err
}

// writeError writes one error in its text layout. The colour of its first
// word only repeats what the word states.
func writeError(p *printer, e *exit.StructuredError, color bool) {
	p.printf("%s: %s (%s)\n", output.WordError.Styled(color), e.Message, e.Code)
	if scope := scopeText(e.Scope); scope != "" {
		p.printf("  Scope:     %s\n", scope)
	}
	p.printf("  Cause:     %s\n", e.Cause)
	p.printf("  Observed:  %s\n", e.Observed)
	label := "Next:"
	for _, next := range e.Next {
		p.printf("  %-9s  %s\n", label, next.Action)
		if next.Command != "" {
			p.printf("               %s\n", next.Command)
		}
		label = ""
	}
}

func scopeText(s exit.Scope) string {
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

// structured returns err as a structured error. An error of another type
// is an internal error.
func structured(err error) *exit.StructuredError {
	var e *exit.StructuredError
	if errors.As(err, &e) {
		return e
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.InternalUnexpected,
		Message:  "an internal error occurred",
		Cause:    err.Error(),
		Observed: "the command ended before it contacted a server; nothing was changed",
		Next:     []exit.Action{{Action: "run the command again; if the error persists, report it with the output of starshift version"}},
	}
}
