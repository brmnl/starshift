package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// Schema identifiers of the JSON documents that this version writes.
const (
	schemaError   = "error/v1"
	schemaVersion = "version/v1"
)

// schemas returns the schema identifiers of the JSON documents that this
// version writes, in alphabetical order.
func schemas() []string {
	return []string{schemaError, schemaVersion}
}

// warning is one warning of a JSON document.
type warning struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Scope   map[string]any `json:"scope"`
}

// document holds the members that every JSON document has. A document of
// the kind error has these members only.
type document struct {
	Schema      string                  `json:"schema"`
	ToolVersion string                  `json:"tool_version"`
	Command     *string                 `json:"command"`
	Project     *string                 `json:"project"`
	Environment *string                 `json:"environment"`
	Operation   *string                 `json:"operation"`
	StartedAt   string                  `json:"started_at"`
	FinishedAt  string                  `json:"finished_at"`
	DurationMS  int64                   `json:"duration_ms"`
	Outcome     string                  `json:"outcome"`
	ExitClass   exit.Class              `json:"exit_class"`
	Warnings    []warning               `json:"warnings"`
	Errors      []*exit.StructuredError `json:"errors"`
	LogFile     *string                 `json:"log_file"`
}

// newDocument fills the common members for a command that ends now with
// the given errors. The exit class is the class of the first error.
func (a *app) newDocument(schema string, cmd *command, errs []*exit.StructuredError) document {
	finished := a.inv.Now()
	class := exit.Success
	if len(errs) > 0 {
		class = errs[0].Class
	}
	if errs == nil {
		errs = []*exit.StructuredError{}
	}
	doc := document{
		Schema:      schema,
		ToolVersion: a.inv.Build.Version,
		StartedAt:   timestamp(a.started),
		FinishedAt:  timestamp(finished),
		DurationMS:  finished.Sub(a.started).Milliseconds(),
		Outcome:     outcome(class),
		ExitClass:   class,
		Warnings:    []warning{},
		Errors:      errs,
	}
	if cmd != nil {
		doc.Command = &cmd.name
	}
	return doc
}

// outcome returns the outcome name of a command that ends with the class
// and no further distinction.
func outcome(class exit.Class) string {
	switch class {
	case exit.Success:
		return "succeeded"
	case exit.Usage:
		return "usage_error"
	case exit.InvalidConfiguration:
		return "invalid_configuration"
	case exit.Refused:
		return "refused"
	case exit.Partial:
		return "partial"
	case exit.LiveWithFailures:
		return "live_with_failures"
	case exit.ProblemsFound:
		return "problems_found"
	case exit.Interrupted, exit.Terminated:
		return "interrupted"
	default:
		return "failed"
	}
}

// timestamp writes a time in RFC 3339 form in UTC.
func timestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// writeDocument writes one JSON document followed by a line feed.
func writeDocument(w io.Writer, doc any) error {
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the result document: %w", err)
	}
	if _, err := w.Write(append(encoded, '\n')); err != nil {
		return fmt.Errorf("write the result document: %w", err)
	}
	return nil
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
