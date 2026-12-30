package output

import (
	"testing"
	"time"
)

// Text of other programs is shown with its control characters in a
// visible form, so that it writes no control sequence.
//
// Spec: CLI-018
func TestVisible(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{name: "plain", text: "plain text, with a tab\tand a line\nfeed", want: "plain text, with a tab\tand a line\nfeed"},
		{name: "letters_beyond_ASCII", text: "Zürich, 東京", want: "Zürich, 東京"},
		{name: "escape_sequence", text: "\x1b[2J\x1b[31mred", want: "\\x1b[2J\\x1b[31mred"},
		{name: "carriage_return_and_bell", text: "50%\r100%\a", want: "50%\\x0d100%\\x07"},
		{name: "delete_and_null", text: "a\x7fb\x00c", want: "a\\x7fb\\x00c"},
		{name: "control_characters_of_the_second_set", text: "a\u009bb\u0085c", want: "a\\u009bb\\u0085c"},
		{name: "bytes_that_are_no_text", text: "a\xff\xfeb", want: "a\\xff\\xfeb"},
		{name: "empty", text: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := visible(tt.text); got != tt.want {
				t.Errorf("visible(%q): got %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// A command is shown as its arguments, each quoted where it could be
// read as more than one.
//
// Spec: CLI-021
func TestCommandText(t *testing.T) {
	tests := []struct {
		name      string
		arguments []string
		want      string
	}{
		{name: "plain", arguments: []string{"docker", "pull", "registry.example/shop@sha256:0d4e"}, want: "docker pull registry.example/shop@sha256:0d4e"},
		{name: "space_and_quote", arguments: []string{"sh", "-c", "echo 'a b'"}, want: `sh -c "echo 'a b'"`},
		{name: "empty_argument", arguments: []string{"printf", ""}, want: `printf ""`},
		{name: "control_character", arguments: []string{"printf", "a\nb"}, want: `printf "a\nb"`},
		{name: "none", arguments: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandText(tt.arguments); got != tt.want {
				t.Errorf("commandText(%q): got %q, want %q", tt.arguments, got, tt.want)
			}
		})
	}
}

// A measured duration is cut, not rounded: no line states more time than
// has passed.
//
// Spec: CLI-019
func TestSpanText(t *testing.T) {
	tests := []struct {
		duration time.Duration
		span     string
		elapsed  string
	}{
		{0, "0.0s", "0s"},
		{-time.Second, "0.0s", "0s"},
		{99 * time.Millisecond, "0.0s", "0s"},
		{1999 * time.Millisecond, "1.9s", "1s"},
		{59999 * time.Millisecond, "59.9s", "59s"},
		{time.Minute, "1m", "1m"},
		{90*time.Second + 999*time.Millisecond, "1m30s", "1m30s"},
		{2*time.Hour + 5*time.Second, "2h5s", "2h5s"},
	}
	for _, tt := range tests {
		if got := spanText(tt.duration); got != tt.span {
			t.Errorf("spanText(%s): got %q, want %q", tt.duration, got, tt.span)
		}
		if got := elapsedText(tt.duration); got != tt.elapsed {
			t.Errorf("elapsedText(%s): got %q, want %q", tt.duration, got, tt.elapsed)
		}
	}
}

// The identifier of a hook entry names its hook point already when the
// entry has no name of its own.
func TestHookLabel(t *testing.T) {
	tests := []struct {
		point, entry, want string
	}{
		{"post-build", "post-build[2]", "hook post-build[2]"},
		{"on-failure", "notify", "hook on-failure notify"},
	}
	for _, tt := range tests {
		if got := hookLabel(tt.point, tt.entry); got != tt.want {
			t.Errorf("hookLabel(%q, %q): got %q, want %q", tt.point, tt.entry, got, tt.want)
		}
	}
}
