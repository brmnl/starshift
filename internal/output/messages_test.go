package output

import (
	"bytes"
	"errors"
	"testing"
)

// messageCases returns the four kinds of message with the lowest level
// that shows each.
func messageCases() []struct {
	name  string
	write func(m *Messages, text string) error
	// prefix is what the line starts with on a stream without colour.
	prefix string
	lowest Level
} {
	return []struct {
		name   string
		write  func(m *Messages, text string) error
		prefix string
		lowest Level
	}{
		{name: "warning", write: (*Messages).Warning, prefix: "Warning: ", lowest: Quiet},
		{name: "notice", write: (*Messages).Notice, lowest: Normal},
		{name: "detail", write: (*Messages).Detail, lowest: Verbose},
		{name: "debug", write: (*Messages).Debug, lowest: Debug},
	}
}

// Spec: CLI-021
// Spec: CLI-016
func TestMessages(t *testing.T) {
	const text = "the image is 3 days old"
	for _, tt := range messageCases() {
		for _, level := range []Level{Quiet, Normal, Verbose, Debug} {
			t.Run(tt.name+"/"+level.String(), func(t *testing.T) {
				var stderr bytes.Buffer
				m := NewMessages(&stderr, Settings{Level: level})
				if err := tt.write(m, text); err != nil {
					t.Fatalf("write: got error %v, want none", err)
				}
				want := ""
				if level >= tt.lowest {
					want = tt.prefix + text + "\n"
				}
				if got := stderr.String(); got != want {
					t.Errorf("standard error: got %q, want %q", got, want)
				}
			})
		}
	}
}

// Spec: CLI-022
func TestMessages_Color(t *testing.T) {
	tests := []struct {
		name  string
		color bool
		write func(m *Messages, text string) error
		want  string
	}{
		{name: "warning_with_colour", color: true, write: (*Messages).Warning, want: "\x1b[33mWarning\x1b[0m: disk space is low\n"},
		{name: "warning_without_colour", color: false, write: (*Messages).Warning, want: "Warning: disk space is low\n"},
		{name: "notice_with_colour", color: true, write: (*Messages).Notice, want: "disk space is low\n"},
		{name: "notice_without_colour", color: false, write: (*Messages).Notice, want: "disk space is low\n"},
		{name: "detail_with_colour", color: true, write: (*Messages).Detail, want: "disk space is low\n"},
		{name: "debug_with_colour", color: true, write: (*Messages).Debug, want: "disk space is low\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			m := NewMessages(&stderr, Settings{Level: Debug, StderrColor: tt.color, StdoutColor: !tt.color})
			if err := tt.write(m, "disk space is low"); err != nil {
				t.Fatalf("write: got error %v, want none", err)
			}
			if got := stderr.String(); got != tt.want {
				t.Errorf("standard error: got %q, want %q", got, tt.want)
			}
		})
	}
}

// failingWriter is a stream that cannot be written to.
type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

// A message that the level leaves out is not written, so a stream that
// fails is not noticed; a message that is written returns the failure.
//
// Spec: CLI-021
func TestMessages_WriteError(t *testing.T) {
	errClosed := errors.New("stream closed")
	for _, tt := range messageCases() {
		for _, level := range []Level{Quiet, Normal, Verbose, Debug} {
			t.Run(tt.name+"/"+level.String(), func(t *testing.T) {
				m := NewMessages(failingWriter{err: errClosed}, Settings{Level: level})
				err := tt.write(m, "text")
				if level >= tt.lowest {
					if !errors.Is(err, errClosed) {
						t.Errorf("write: got error %v, want an error that wraps %v", err, errClosed)
					}
					return
				}
				if err != nil {
					t.Errorf("write: got error %v, want none", err)
				}
			})
		}
	}
}
