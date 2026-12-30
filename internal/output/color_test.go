package output

import (
	"regexp"
	"strings"
	"testing"
)

// Spec: CLI-022
// Spec: CLI-010
func TestUseColor(t *testing.T) {
	tests := []struct {
		name     string
		terminal bool
		noColor  bool
		env      Environment
		want     bool
	}{
		// Every combination of the four conditions.
		{name: "terminal", terminal: true, env: Environment{Term: "xterm-256color"}, want: true},
		{name: "terminal/term_dumb", terminal: true, env: Environment{Term: "dumb"}, want: false},
		{name: "terminal/no_color_variable", terminal: true, env: Environment{NoColor: "1", Term: "xterm-256color"}, want: false},
		{name: "terminal/no_color_variable/term_dumb", terminal: true, env: Environment{NoColor: "1", Term: "dumb"}, want: false},
		{name: "terminal/no_color_option", terminal: true, noColor: true, env: Environment{Term: "xterm-256color"}, want: false},
		{name: "terminal/no_color_option/term_dumb", terminal: true, noColor: true, env: Environment{Term: "dumb"}, want: false},
		{name: "terminal/no_color_option/no_color_variable", terminal: true, noColor: true, env: Environment{NoColor: "1", Term: "xterm-256color"}, want: false},
		{name: "terminal/no_color_option/no_color_variable/term_dumb", terminal: true, noColor: true, env: Environment{NoColor: "1", Term: "dumb"}, want: false},
		{name: "no_terminal", env: Environment{Term: "xterm-256color"}, want: false},
		{name: "no_terminal/term_dumb", env: Environment{Term: "dumb"}, want: false},
		{name: "no_terminal/no_color_variable", env: Environment{NoColor: "1", Term: "xterm-256color"}, want: false},
		{name: "no_terminal/no_color_variable/term_dumb", env: Environment{NoColor: "1", Term: "dumb"}, want: false},
		{name: "no_terminal/no_color_option", noColor: true, env: Environment{Term: "xterm-256color"}, want: false},
		{name: "no_terminal/no_color_option/term_dumb", noColor: true, env: Environment{Term: "dumb"}, want: false},
		{name: "no_terminal/no_color_option/no_color_variable", noColor: true, env: Environment{NoColor: "1", Term: "xterm-256color"}, want: false},
		{name: "no_terminal/no_color_option/no_color_variable/term_dumb", noColor: true, env: Environment{NoColor: "1", Term: "dumb"}, want: false},

		// The values of the variables.
		{name: "terminal/no_color_empty", terminal: true, env: Environment{NoColor: "", Term: "xterm"}, want: true},
		{name: "terminal/no_color_zero", terminal: true, env: Environment{NoColor: "0", Term: "xterm"}, want: false},
		{name: "terminal/no_color_false", terminal: true, env: Environment{NoColor: "false", Term: "xterm"}, want: false},
		{name: "terminal/term_not_set", terminal: true, env: Environment{}, want: true},
		{name: "terminal/term_dumb_in_upper_case", terminal: true, env: Environment{Term: "DUMB"}, want: true},
		{name: "terminal/ci_true", terminal: true, env: Environment{CI: "true", Term: "xterm"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := UseColor(tt.terminal, tt.noColor, tt.env); got != tt.want {
				t.Errorf("UseColor(%t, %t, %+v): got %t, want %t", tt.terminal, tt.noColor, tt.env, got, tt.want)
			}
		})
	}
}

// Spec: CLI-016
// Spec: CLI-022
func TestWord(t *testing.T) {
	tests := []struct {
		name       string
		word       Word
		wantPlain  string
		wantStyled string
	}{
		{name: "running", word: WordRunning, wantPlain: "running", wantStyled: "\x1b[36mrunning\x1b[0m"},
		{name: "done", word: WordDone, wantPlain: "done", wantStyled: "\x1b[32mdone\x1b[0m"},
		{name: "failed", word: WordFailed, wantPlain: "failed", wantStyled: "\x1b[31mfailed\x1b[0m"},
		{name: "skipped", word: WordSkipped, wantPlain: "skipped", wantStyled: "skipped"},
		{name: "unknown", word: WordUnknown, wantPlain: "unknown", wantStyled: "\x1b[33munknown\x1b[0m"},
		{name: "warning", word: WordWarning, wantPlain: "Warning", wantStyled: "\x1b[33mWarning\x1b[0m"},
		{name: "error", word: WordError, wantPlain: "Error", wantStyled: "\x1b[31mError\x1b[0m"},
		{name: "undefined_word", word: Word(99), wantPlain: "unknown", wantStyled: "\x1b[33munknown\x1b[0m"},
	}
	sequence := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.word.String(); got != tt.wantPlain {
				t.Errorf("String(): got %q, want %q", got, tt.wantPlain)
			}
			plain := tt.word.Styled(false)
			if plain != tt.wantPlain {
				t.Errorf("Styled(false): got %q, want %q", plain, tt.wantPlain)
			}
			if i := strings.IndexFunc(plain, func(r rune) bool { return r < 0x20 || r > 0x7e }); i >= 0 {
				t.Errorf("Styled(false): got %q with a character outside printable ASCII at byte %d, want printable ASCII only", plain, i)
			}
			styled := tt.word.Styled(true)
			if styled != tt.wantStyled {
				t.Errorf("Styled(true): got %q, want %q", styled, tt.wantStyled)
			}
			// The colour adds nothing that the word does not state.
			if got := sequence.ReplaceAllString(styled, ""); got != tt.wantPlain {
				t.Errorf("Styled(true) without its control sequences: got %q, want %q", got, tt.wantPlain)
			}
		})
	}
}
