package output

import "testing"

// Spec: CLI-017
// Spec: CLI-018
// Spec: CLI-010
func TestProgressFor(t *testing.T) {
	tests := []struct {
		name     string
		terminal bool
		json     bool
		env      Environment
		want     Progress
	}{
		// Every combination of the four conditions.
		{name: "terminal", terminal: true, env: Environment{Term: "xterm-256color"}, want: LiveProgress},
		{name: "terminal/term_dumb", terminal: true, env: Environment{Term: "dumb"}, want: PlainLines},
		{name: "terminal/ci", terminal: true, env: Environment{CI: "true", Term: "xterm-256color"}, want: PlainLines},
		{name: "terminal/ci/term_dumb", terminal: true, env: Environment{CI: "true", Term: "dumb"}, want: PlainLines},
		{name: "terminal/json", terminal: true, json: true, env: Environment{Term: "xterm-256color"}, want: PlainLines},
		{name: "terminal/json/term_dumb", terminal: true, json: true, env: Environment{Term: "dumb"}, want: PlainLines},
		{name: "terminal/json/ci", terminal: true, json: true, env: Environment{CI: "true", Term: "xterm-256color"}, want: PlainLines},
		{name: "terminal/json/ci/term_dumb", terminal: true, json: true, env: Environment{CI: "true", Term: "dumb"}, want: PlainLines},
		{name: "no_terminal", env: Environment{Term: "xterm-256color"}, want: PlainLines},
		{name: "no_terminal/term_dumb", env: Environment{Term: "dumb"}, want: PlainLines},
		{name: "no_terminal/ci", env: Environment{CI: "true", Term: "xterm-256color"}, want: PlainLines},
		{name: "no_terminal/ci/term_dumb", env: Environment{CI: "true", Term: "dumb"}, want: PlainLines},
		{name: "no_terminal/json", json: true, env: Environment{Term: "xterm-256color"}, want: PlainLines},
		{name: "no_terminal/json/term_dumb", json: true, env: Environment{Term: "dumb"}, want: PlainLines},
		{name: "no_terminal/json/ci", json: true, env: Environment{CI: "true", Term: "xterm-256color"}, want: PlainLines},
		{name: "no_terminal/json/ci/term_dumb", json: true, env: Environment{CI: "true", Term: "dumb"}, want: PlainLines},

		// The values of CI.
		{name: "terminal/ci_empty", terminal: true, env: Environment{CI: "", Term: "xterm"}, want: LiveProgress},
		{name: "terminal/ci_zero", terminal: true, env: Environment{CI: "0", Term: "xterm"}, want: LiveProgress},
		{name: "terminal/ci_false", terminal: true, env: Environment{CI: "false", Term: "xterm"}, want: LiveProgress},
		{name: "terminal/ci_one", terminal: true, env: Environment{CI: "1", Term: "xterm"}, want: PlainLines},
		{name: "terminal/ci_yes", terminal: true, env: Environment{CI: "yes", Term: "xterm"}, want: PlainLines},
		{name: "terminal/ci_false_in_upper_case", terminal: true, env: Environment{CI: "FALSE", Term: "xterm"}, want: PlainLines},
		{name: "terminal/ci_any_other_word", terminal: true, env: Environment{CI: "runner", Term: "xterm"}, want: PlainLines},

		// The values of TERM and of NO_COLOR.
		{name: "terminal/term_not_set", terminal: true, env: Environment{}, want: LiveProgress},
		{name: "terminal/term_dumb_in_upper_case", terminal: true, env: Environment{Term: "DUMB"}, want: LiveProgress},
		{name: "terminal/no_color_variable", terminal: true, env: Environment{NoColor: "1", Term: "xterm"}, want: LiveProgress},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ProgressFor(tt.terminal, tt.json, tt.env); got != tt.want {
				t.Errorf("ProgressFor(%t, %t, %+v): got %s, want %s", tt.terminal, tt.json, tt.env, got, tt.want)
			}
		})
	}
}

func TestProgress_String(t *testing.T) {
	tests := []struct {
		name     string
		progress Progress
		want     string
	}{
		{name: "plain", progress: PlainLines, want: "plain"},
		{name: "zero_value", progress: Progress(0), want: "plain"},
		{name: "live", progress: LiveProgress, want: "live"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.progress.String(); got != tt.want {
				t.Errorf("Progress(%d).String(): got %q, want %q", int(tt.progress), got, tt.want)
			}
		})
	}
}
