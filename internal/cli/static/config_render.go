package static

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// ConfigRender runs the command config render: it prints the text that
// starshift parses, which is the content of a plain file or the rendered
// output of a template file, as it is. With lineNumbers each line starts
// with its number, as diagnostics count the lines. Nothing of the text is
// validated.
func ConfigRender(ctx context.Context, c *Call, lineNumbers bool) error {
	if c.EmptyConfigOption {
		return emptyConfigOption()
	}
	text, err := config.Render(ctx, c.options())
	var source *config.SourceError
	var invalid *config.InvalidError
	switch {
	case errors.As(err, &source):
		return sourceFailure(source)
	case errors.As(err, &invalid):
		// Standard error is the last place to report to: a failure to
		// write there cannot be reported anywhere.
		_ = writeDiagnostics(c.Stderr, c.variables().redact(invalid.Diagnostics))
		return notRendered(invalid.Source)
	case err != nil:
		return err
	}
	data := text.Data
	if lineNumbers {
		data = numbered(data)
	}
	if _, err := c.Stdout.Write(data); err != nil {
		return fmt.Errorf("write the text of the configuration: %w", err)
	}
	return nil
}

// notRendered returns the error of a file whose text cannot be given: a
// template with an error, or a limit that is exceeded.
func notRendered(source config.Source) *exit.StructuredError {
	e := &exit.StructuredError{
		Class:    exit.InvalidConfiguration,
		Code:     exit.ConfigInvalid,
		Message:  fmt.Sprintf("the configuration file %s is not valid", source.Name),
		Cause:    "the file exceeds the limit on its size",
		Observed: staticStage,
		Next:     []exit.Action{{Action: "correct what the diagnostic names, then print the text again", Command: "starshift config render"}},
	}
	if source.Template {
		e.Cause = "the template cannot be rendered"
	}
	return e
}

// numbered returns a text in which each line starts with its number. The
// numbers are right-aligned. A line ends where YAML ends one, so that the
// numbers are those of the diagnostics.
func numbered(text []byte) []byte {
	var lines [][]byte
	for len(text) > 0 {
		end := endOfLine(text)
		lines = append(lines, text[:end])
		text = text[end:]
	}
	width := len(strconv.Itoa(len(lines)))
	var out bytes.Buffer
	for i, line := range lines {
		fmt.Fprintf(&out, "%*d  ", width, i+1)
		out.Write(line)
	}
	return out.Bytes()
}

// endOfLine returns the length of the first line of a text with its line
// break.
func endOfLine(text []byte) int {
	for at := 0; at < len(text); {
		c, size := utf8.DecodeRune(text[at:])
		at += size
		switch c {
		case '\r':
			if at < len(text) && text[at] == '\n' {
				at++
			}
			return at
		case '\n', 0x85, 0x2028, 0x2029:
			return at
		}
	}
	return len(text)
}
