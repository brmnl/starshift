package cli

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// escape is the character that starts every control sequence.
const escape = "\x1b"

// styledError is the word that starts an error, with its colour.
const styledError = escape + "[31mError" + escape + "[0m: "

// everyTerminal states that the three standard streams are terminals.
func everyTerminal() output.Terminals {
	return output.Terminals{Stdin: true, Stdout: true, Stderr: true}
}

// hasSequence reports whether a text holds a control sequence, as written
// or in the form that a JSON document gives the character.
func hasSequence(text string) bool {
	return strings.Contains(text, escape) || strings.Contains(strings.ToLower(text), `\u001b`)
}

// verbosityLevels returns the options that select each verbosity level.
func verbosityLevels() []struct {
	name    string
	options []string
	// detail states that standard error shows what only the levels
	// Verbose and Debug show.
	detail bool
} {
	return []struct {
		name    string
		options []string
		detail  bool
	}{
		{name: "quiet", options: []string{"--quiet"}},
		{name: "quiet_short_form", options: []string{"-q"}},
		{name: "normal", options: nil},
		{name: "verbose", options: []string{"-v"}, detail: true},
		{name: "verbose_long_form", options: []string{"--verbose"}, detail: true},
		{name: "debug", options: []string{"-vv"}, detail: true},
		{name: "debug_two_options", options: []string{"--verbose", "--verbose"}, detail: true},
	}
}

// Spec: CLI-021
func TestVerbosity_ChangesNeitherTheResultNorTheExitClass(t *testing.T) {
	const note = "The form of the result, json, is set by the environment variable STARSHIFT_OUTPUT.\n"
	tests := []struct {
		name      string
		env       map[string]string
		args      []string
		wantClass exit.Class
		wantCode  string
		// wantDetail is what standard error shows at the levels Verbose
		// and Debug, and at no other level.
		wantDetail string
	}{
		{name: "text", args: []string{"version"}, wantClass: exit.Success},
		{name: "short", args: []string{"version", "--short"}, wantClass: exit.Success},
		{name: "json", args: []string{"version", "--output", "json"}, wantClass: exit.Success},
		{name: "json_from_the_environment", env: map[string]string{"STARSHIFT_OUTPUT": "json"}, args: []string{"version"}, wantClass: exit.Success, wantDetail: note},
		{name: "usage_error", args: []string{"version", "--servers", "web-1"}, wantClass: exit.Usage, wantCode: "usage.option_not_applicable"},
		{name: "usage_error_with_json", args: []string{"version", "--output", "json", "--servers", "web-1"}, wantClass: exit.Usage, wantCode: "usage.option_not_applicable"},
		{name: "unknown_command", args: []string{"versoin"}, wantClass: exit.Usage, wantCode: "usage.unknown_command"},
		{name: "invalid_variable", env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, args: []string{"version"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable"},
	}
	streams := []struct {
		name      string
		terminals output.Terminals
	}{
		{name: "no_terminal", terminals: output.Terminals{}},
		{name: "every_terminal", terminals: everyTerminal()},
	}
	for _, tt := range tests {
		for _, stream := range streams {
			normal := runOn(t, stream.terminals, tt.env, tt.args...)
			if normal.class != tt.wantClass || codeOf(normal.err) != tt.wantCode {
				t.Fatalf("%s without an option of the level: got the exit class %d and the code %q, want %d and %q", tt.name, normal.class, codeOf(normal.err), tt.wantClass, tt.wantCode)
			}
			for _, level := range verbosityLevels() {
				t.Run(tt.name+"/"+stream.name+"/"+level.name, func(t *testing.T) {
					got := runOn(t, stream.terminals, tt.env, slices.Concat(tt.args, level.options)...)
					if got.stdout != normal.stdout {
						t.Errorf("standard output:\n got %q\nwant the result without an option of the level, %q", got.stdout, normal.stdout)
					}
					if got.class != normal.class || codeOf(got.err) != codeOf(normal.err) {
						t.Errorf("exit class and error code: got %d and %q, want %d and %q", got.class, codeOf(got.err), normal.class, codeOf(normal.err))
					}
					wantStderr := normal.stderr
					if level.detail {
						wantStderr = tt.wantDetail + wantStderr
					}
					if got.stderr != wantStderr {
						t.Errorf("standard error:\n got %q\nwant %q", got.stderr, wantStderr)
					}
					// An error is shown at every level.
					if tt.wantCode != "" && !strings.Contains(got.stderr, "("+tt.wantCode+")\n") {
						t.Errorf("standard error: got %q, want the error %s", got.stderr, tt.wantCode)
					}
				})
			}
		}
	}
}

// Spec: CLI-022
func TestColor_Error(t *testing.T) {
	onStderr := output.Terminals{Stderr: true}
	tests := []struct {
		name      string
		terminals output.Terminals
		env       map[string]string
		options   []string
		wantColor bool
	}{
		{name: "standard_error_is_a_terminal", terminals: onStderr, wantColor: true},
		{name: "every_stream_is_a_terminal", terminals: everyTerminal(), wantColor: true},
		{name: "terminal_type_set", terminals: onStderr, env: map[string]string{"TERM": "xterm-256color"}, wantColor: true},
		{name: "no_color_empty", terminals: onStderr, env: map[string]string{"NO_COLOR": ""}, wantColor: true},
		{name: "ci", terminals: onStderr, env: map[string]string{"CI": "true"}, wantColor: true},
		{name: "quiet", terminals: onStderr, options: []string{"--quiet"}, wantColor: true},
		{name: "option_no_color", terminals: onStderr, options: []string{"--no-color"}},
		{name: "option_no_color_on_every_terminal", terminals: everyTerminal(), options: []string{"--no-color"}},
		{name: "no_color_set", terminals: onStderr, env: map[string]string{"NO_COLOR": "1"}},
		{name: "no_color_set_to_zero", terminals: onStderr, env: map[string]string{"NO_COLOR": "0"}},
		{name: "dumb_terminal", terminals: onStderr, env: map[string]string{"TERM": "dumb"}},
		{name: "standard_error_is_no_terminal", terminals: output.Terminals{Stdin: true, Stdout: true}},
		{name: "no_terminal", terminals: output.Terminals{}},
	}
	failing := []struct {
		name string
		args []string
		// optionsFirst puts the options of the case before the arguments.
		optionsFirst bool
	}{
		{name: "option_that_does_not_apply", args: []string{"version", "--servers", "web-1"}},
		{name: "unknown_command", args: []string{"versoin"}},
		{name: "unknown_command_after_the_options", args: []string{"versoin"}, optionsFirst: true},
		{name: "no_command", args: nil},
		{name: "with_json_output", args: []string{"version", "--output", "json", "--short"}},
	}
	for _, tt := range tests {
		for _, f := range failing {
			t.Run(tt.name+"/"+f.name, func(t *testing.T) {
				args := slices.Concat(f.args, tt.options)
				if f.optionsFirst {
					args = slices.Concat(tt.options, f.args)
				}
				got := runOn(t, tt.terminals, tt.env, args...)
				plain := runOn(t, output.Terminals{}, tt.env, args...)
				if got.class != exit.Usage || plain.class != exit.Usage {
					t.Fatalf("exit class: got %d on the streams of the case and %d without a terminal, want 2", got.class, plain.class)
				}
				if !strings.HasPrefix(plain.stderr, "Error: ") || hasSequence(plain.stderr) {
					t.Fatalf("standard error without a terminal: got %q, want the error without a control sequence", plain.stderr)
				}
				want := plain.stderr
				if tt.wantColor {
					want = styledError + strings.TrimPrefix(plain.stderr, "Error: ")
				}
				if got.stderr != want {
					t.Errorf("standard error:\n got %q\nwant %q", got.stderr, want)
				}
				// The colour repeats the word and replaces nothing.
				if unstyled := strings.NewReplacer(escape+"[31m", "", escape+"[0m", "").Replace(got.stderr); unstyled != plain.stderr {
					t.Errorf("standard error without its control sequences:\n got %q\nwant %q", unstyled, plain.stderr)
				}
				if got.stdout != plain.stdout || hasSequence(got.stdout) {
					t.Errorf("standard output:\n got %q\nwant the output without a terminal, %q", got.stdout, plain.stdout)
				}
			})
		}
	}
}

// Spec: CLI-016
// Spec: CLI-022
func TestColor_NeverInAResult(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		args []string
		// wantStyledError states that standard error holds a styled error.
		wantStyledError bool
	}{
		{name: "text", args: []string{"version"}},
		{name: "short", args: []string{"version", "--short"}},
		{name: "json", args: []string{"version", "--output", "json"}},
		{name: "json_from_the_environment", env: map[string]string{"STARSHIFT_OUTPUT": "json"}, args: []string{"version", "-vv"}},
		{name: "error_document", args: []string{"version", "--output", "json", "--servers", "web-1"}, wantStyledError: true},
		{name: "error_document_without_a_command", args: []string{"--output", "json", "plan"}, wantStyledError: true},
		{name: "error_document_for_two_errors", env: map[string]string{"STARSHIFT_LOG_FILES": "maybe"}, args: []string{"--output", "json", "plan"}, wantStyledError: true},
		{name: "help", args: []string{"version", "--help"}},
		{name: "overview", args: []string{"--help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runOn(t, everyTerminal(), tt.env, tt.args...)
			plain := runOn(t, output.Terminals{}, tt.env, tt.args...)
			if got.stdout == "" {
				t.Fatalf("standard output: got nothing, want a result")
			}
			if hasSequence(got.stdout) {
				t.Errorf("standard output: got %q, want no control sequence", got.stdout)
			}
			if got.stdout != plain.stdout || got.class != plain.class {
				t.Errorf("result on terminals: got %q with the exit class %d, want the result without a terminal, %q with %d", got.stdout, got.class, plain.stdout, plain.class)
			}
			if styled := strings.Contains(got.stderr, styledError); styled != tt.wantStyledError {
				t.Errorf("standard error holds a styled error: got %t, want %t in %q", styled, tt.wantStyledError, got.stderr)
			}
		})
	}
}

// Spec: CLI-013
// Spec: CLI-021
// Spec: CLI-022
func TestPresent(t *testing.T) {
	tests := []struct {
		name      string
		terminals output.Terminals
		env       map[string]string
		args      []string
		want      output.Settings
	}{
		{name: "no_terminal", args: []string{"version"}, want: output.Settings{Level: output.Normal}},
		{
			name: "every_terminal", terminals: everyTerminal(), args: []string{"version"},
			want: output.Settings{Level: output.Normal, Interactive: true, Progress: output.LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "standard_input_is_no_terminal", terminals: output.Terminals{Stdout: true, Stderr: true}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, Progress: output.LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "standard_error_is_no_terminal", terminals: output.Terminals{Stdin: true, Stdout: true}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, StdoutColor: true},
		},
		{
			name: "quiet", terminals: everyTerminal(), args: []string{"version", "--quiet"},
			want: output.Settings{Level: output.Quiet, Interactive: true, Progress: output.LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "verbose_before_the_command", terminals: everyTerminal(), args: []string{"-v", "version"},
			want: output.Settings{Level: output.Verbose, Interactive: true, Progress: output.LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "verbose_twice", terminals: everyTerminal(), args: []string{"version", "-vv"},
			want: output.Settings{Level: output.Debug, Interactive: true, Progress: output.LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "no_color", terminals: everyTerminal(), args: []string{"version", "--no-color"},
			want: output.Settings{Level: output.Normal, Interactive: true, Progress: output.LiveProgress},
		},
		{
			name: "no_color_from_the_environment", terminals: everyTerminal(), env: map[string]string{"NO_COLOR": "1"}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, Interactive: true, Progress: output.LiveProgress},
		},
		{
			name: "dumb_terminal", terminals: everyTerminal(), env: map[string]string{"TERM": "dumb"}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, Interactive: true},
		},
		{
			name: "ci", terminals: everyTerminal(), env: map[string]string{"CI": "true"}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, Interactive: true, StdoutColor: true, StderrColor: true},
		},
		{
			name: "json_by_the_option", terminals: everyTerminal(), args: []string{"version", "--output", "json"},
			want: output.Settings{Level: output.Normal, Interactive: true, StdoutColor: true, StderrColor: true},
		},
		{
			name: "json_from_the_environment", terminals: everyTerminal(), env: map[string]string{"STARSHIFT_OUTPUT": "json"}, args: []string{"version"},
			want: output.Settings{Level: output.Normal, Interactive: true, StdoutColor: true, StderrColor: true},
		},
		{
			name: "command_line_that_is_rejected", terminals: everyTerminal(), args: []string{"versoin", "--no-color", "-v"},
			want: output.Settings{Level: output.Verbose, Interactive: true, Progress: output.LiveProgress},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(name string) string { return tt.env[name] }
			a := &app{inv: Invocation{Args: tt.args, Getenv: getenv, Stderr: io.Discard, Terminals: tt.terminals}, form: outputText}
			a.line, _ = scan(tt.args, commands())
			values, _ := readEnvironment(getenv)
			a.selectOutput(values[environmentOutput])
			a.present()
			if a.settings != tt.want {
				t.Errorf("settings: got %+v, want %+v", a.settings, tt.want)
			}
			if a.messages == nil {
				t.Errorf("messages: got none, want the writer of standard error")
			}
		})
	}
}
