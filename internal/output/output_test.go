package output

import "testing"

// Spec: CLI-010
func TestReadEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		variables map[string]string
		want      Environment
	}{
		{name: "nothing_set", variables: nil, want: Environment{}},
		{name: "no_color", variables: map[string]string{"NO_COLOR": "1"}, want: Environment{NoColor: "1"}},
		{name: "ci", variables: map[string]string{"CI": "true"}, want: Environment{CI: "true"}},
		{name: "term", variables: map[string]string{"TERM": "dumb"}, want: Environment{Term: "dumb"}},
		{
			name:      "all_three",
			variables: map[string]string{"NO_COLOR": "yes", "CI": "1", "TERM": "xterm-256color"},
			want:      Environment{NoColor: "yes", CI: "1", Term: "xterm-256color"},
		},
		{
			name:      "variables_in_another_spelling_are_not_read",
			variables: map[string]string{"NO_COLOUR": "1", "no_color": "1", "STARSHIFT_NO_COLOR": "1", "STARSHIFT_CI": "1"},
			want:      Environment{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReadEnvironment(func(name string) string { return tt.variables[name] })
			if got != tt.want {
				t.Errorf("ReadEnvironment: got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Spec: CLI-013
// Spec: CLI-018
// Spec: CLI-021
// Spec: CLI-022
func TestNewSettings(t *testing.T) {
	all := Terminals{Stdin: true, Stdout: true, Stderr: true}
	xterm := Environment{Term: "xterm-256color"}
	tests := []struct {
		name string
		t    Terminals
		o    Options
		env  Environment
		want Settings
	}{
		{
			name: "all_terminals",
			t:    all, env: xterm,
			want: Settings{Level: Normal, Interactive: true, Progress: LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "no_terminal",
			env:  xterm,
			want: Settings{Level: Normal, Progress: PlainLines},
		},
		{
			name: "standard_output_redirected",
			t:    Terminals{Stdin: true, Stderr: true}, env: xterm,
			want: Settings{Level: Normal, Interactive: true, Progress: LiveProgress, StderrColor: true},
		},
		{
			name: "standard_error_redirected",
			t:    Terminals{Stdin: true, Stdout: true}, env: xterm,
			want: Settings{Level: Normal, Progress: PlainLines, StdoutColor: true},
		},
		{
			name: "standard_input_redirected",
			t:    Terminals{Stdout: true, Stderr: true}, env: xterm,
			want: Settings{Level: Normal, Progress: LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "all_terminals/quiet",
			t:    all, o: Options{Quiet: true}, env: xterm,
			want: Settings{Level: Quiet, Interactive: true, Progress: LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "all_terminals/verbose",
			t:    all, o: Options{Verbose: 1}, env: xterm,
			want: Settings{Level: Verbose, Interactive: true, Progress: LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "all_terminals/verbose_twice",
			t:    all, o: Options{Verbose: 2}, env: xterm,
			want: Settings{Level: Debug, Interactive: true, Progress: LiveProgress, StdoutColor: true, StderrColor: true},
		},
		{
			name: "all_terminals/no_color_option",
			t:    all, o: Options{NoColor: true}, env: xterm,
			want: Settings{Level: Normal, Interactive: true, Progress: LiveProgress},
		},
		{
			name: "all_terminals/no_color_variable",
			t:    all, env: Environment{NoColor: "1", Term: "xterm-256color"},
			want: Settings{Level: Normal, Interactive: true, Progress: LiveProgress},
		},
		{
			name: "all_terminals/term_dumb",
			t:    all, env: Environment{Term: "dumb"},
			want: Settings{Level: Normal, Interactive: true, Progress: PlainLines},
		},
		{
			name: "all_terminals/ci",
			t:    all, env: Environment{CI: "true", Term: "xterm-256color"},
			want: Settings{Level: Normal, Interactive: true, Progress: PlainLines, StdoutColor: true, StderrColor: true},
		},
		{
			name: "all_terminals/json",
			t:    all, o: Options{JSON: true}, env: xterm,
			want: Settings{Level: Normal, Interactive: true, Progress: PlainLines, StdoutColor: true, StderrColor: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NewSettings(tt.t, tt.o, tt.env); got != tt.want {
				t.Errorf("NewSettings(%+v, %+v, %+v):\n got %+v\nwant %+v", tt.t, tt.o, tt.env, got, tt.want)
			}
		})
	}
}

// settingsInputs returns the options, without those of the verbosity, and
// the environments that the tests below combine with every combination of
// terminals.
func settingsInputs() ([]Options, []Environment) {
	options := []Options{
		{},
		{NoColor: true},
		{JSON: true},
		{NoColor: true, JSON: true},
	}
	environments := []Environment{
		{},
		{Term: "xterm-256color"},
		{Term: "dumb"},
		{CI: "true", Term: "xterm-256color"},
		{CI: "0", Term: "xterm-256color"},
		{CI: "false", Term: "xterm-256color"},
		{NoColor: "1", Term: "xterm-256color"},
		{NoColor: "1", CI: "true", Term: "dumb"},
	}
	return options, environments
}

// Whether the invocation is interactive follows from standard input and
// standard error alone: no option and no variable changes it.
//
// Spec: CLI-013
func TestNewSettings_Interactive(t *testing.T) {
	options, environments := settingsInputs()
	verbosities := []Options{{}, {Quiet: true}, {Verbose: 1}, {Verbose: 2}}
	for _, tt := range terminalCases() {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.t.Stdin && tt.t.Stderr
			for _, o := range options {
				for _, v := range verbosities {
					changed := o
					changed.Quiet, changed.Verbose = v.Quiet, v.Verbose
					for _, env := range environments {
						if got := NewSettings(tt.t, changed, env).Interactive; got != want {
							t.Errorf("NewSettings(%+v, %+v, %+v).Interactive: got %t, want %t", tt.t, changed, env, got, want)
						}
					}
				}
			}
		})
	}
}

// The verbosity selects the level and nothing else: the form of progress,
// the colour of both streams and the answer to "interactive" are the same
// at every level.
//
// Spec: CLI-021
func TestNewSettings_VerbosityChangesOnlyTheLevel(t *testing.T) {
	options, environments := settingsInputs()
	verbosities := []struct {
		name    string
		quiet   bool
		verbose int
		want    Level
	}{
		{name: "quiet", quiet: true, want: Quiet},
		{name: "verbose", verbose: 1, want: Verbose},
		{name: "verbose_twice", verbose: 2, want: Debug},
	}
	for _, tt := range terminalCases() {
		for _, v := range verbosities {
			t.Run(tt.name+"/"+v.name, func(t *testing.T) {
				for _, o := range options {
					for _, env := range environments {
						want := NewSettings(tt.t, o, env)
						if want.Level != Normal {
							t.Fatalf("NewSettings(%+v, %+v, %+v).Level: got %s, want normal", tt.t, o, env, want.Level)
						}
						want.Level = v.want

						changed := o
						changed.Quiet, changed.Verbose = v.quiet, v.verbose
						if got := NewSettings(tt.t, changed, env); got != want {
							t.Errorf("NewSettings(%+v, %+v, %+v):\n got %+v\nwant %+v", tt.t, changed, env, got, want)
						}
					}
				}
			})
		}
	}
}

// Colour is decided for each stream on its own.
//
// Spec: CLI-022
func TestSettings_Color(t *testing.T) {
	env := Environment{Term: "xterm-256color"}
	tests := []struct {
		name       string
		t          Terminals
		wantStdout bool
		wantStderr bool
	}{
		{name: "no_terminal", t: Terminals{Stdin: true}},
		{name: "stdout", t: Terminals{Stdin: true, Stdout: true}, wantStdout: true},
		{name: "stderr", t: Terminals{Stdin: true, Stderr: true}, wantStderr: true},
		{name: "stdout_and_stderr", t: Terminals{Stdin: true, Stdout: true, Stderr: true}, wantStdout: true, wantStderr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewSettings(tt.t, Options{}, env)
			if got := s.Color(Stdout); got != tt.wantStdout {
				t.Errorf("Color(%s): got %t, want %t", Stdout, got, tt.wantStdout)
			}
			if got := s.Color(Stderr); got != tt.wantStderr {
				t.Errorf("Color(%s): got %t, want %t", Stderr, got, tt.wantStderr)
			}
			if got := s.Color(Stdin); got {
				t.Errorf("Color(%s): got %t, want false", Stdin, got)
			}
		})
	}
}
