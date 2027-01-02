package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/version"
)

// result is what one run of the command line produced.
type result struct {
	stdout string
	stderr string
	class  exit.Class
	err    error
}

// run runs the command line with a fixed clock and build and with the
// given environment variables.
func run(t *testing.T, env map[string]string, args ...string) result {
	t.Helper()
	return runTo(t, env, &bytes.Buffer{}, args...)
}

// standardOutput is a standard output that keeps what was written to it.
type standardOutput interface {
	io.Writer
	String() string
}

// runTo runs the command line as run does, with the given standard output.
// A variable of env is set, also with an empty value, for a configuration
// that refers to it.
func runTo(t *testing.T, env map[string]string, stdout standardOutput, args ...string) result {
	t.Helper()
	return invokeWith(t, output.Terminals{}, func(name string) string { return env[name] }, lookupIn(env), stdout, args...)
}

// lookupIn returns the lookup of the variables that a configuration refers
// to: a variable is set when the map holds its name.
func lookupIn(env map[string]string) func(name string) (string, bool) {
	return func(name string) (string, bool) {
		value, set := env[name]
		return value, set
	}
}

// invoke runs the command line with a fixed clock and build, with the given
// source of environment variables and the given standard output. No
// standard stream is a terminal.
func invoke(t *testing.T, getenv func(name string) string, stdout standardOutput, args ...string) result {
	t.Helper()
	return invokeOn(t, output.Terminals{}, getenv, stdout, args...)
}

// runOn runs the command line as run does, with the given standard streams
// as terminals.
func runOn(t *testing.T, terminals output.Terminals, env map[string]string, args ...string) result {
	t.Helper()
	return invokeWith(t, terminals, func(name string) string { return env[name] }, lookupIn(env), &bytes.Buffer{}, args...)
}

// invokeOn runs the command line as invoke does, with the given standard
// streams as terminals.
func invokeOn(t *testing.T, terminals output.Terminals, getenv func(name string) string, stdout standardOutput, args ...string) result {
	t.Helper()
	return invokeWith(t, terminals, getenv, nil, stdout, args...)
}

// invokeWith runs the command line as invokeOn does, with the given lookup
// of the variables that a configuration refers to. With a nil lookup these
// variables are read through getenv.
func invokeWith(t *testing.T, terminals output.Terminals, getenv func(name string) string, lookup func(name string) (string, bool), stdout standardOutput, args ...string) result {
	t.Helper()
	var stderr bytes.Buffer
	start := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	ticks := 0
	err := Run(context.Background(), Invocation{
		Args:      args,
		Getenv:    getenv,
		LookupEnv: lookup,
		Stdout:    stdout,
		Stderr:    &stderr,
		Terminals: terminals,
		Now: func() time.Time {
			ticks++
			return start.Add(time.Duration(ticks-1) * 1500 * time.Millisecond)
		},
		Build: version.Build{
			Version:  "1.4.2",
			Revision: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a",
			Time:     time.Date(2026, 12, 28, 17, 2, 33, 0, time.UTC),
			Platform: "linux/arm64",
		},
	})
	return result{stdout: stdout.String(), stderr: stderr.String(), class: exit.ClassOf(err), err: err}
}

// same reports whether two runs ended with the same output, the same exit
// class and the same error code.
func same(a, b result) bool {
	return a.stdout == b.stdout && a.stderr == b.stderr && a.class == b.class && codeOf(a.err) == codeOf(b.err)
}

// label returns a value as a part of the name of a subtest.
func label(value string) string {
	const maxLength = 32
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' {
			return r
		}
		return '_'
	}, value)
	if len(name) > maxLength {
		name = name[:maxLength]
	}
	if name == "" {
		return "empty"
	}
	return name
}

// decode reads standard output as exactly one JSON document followed by a
// line feed.
func decode(t *testing.T, stdout string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(stdout, "}\n") {
		t.Fatalf("standard output: got %q, want one JSON document followed by a line feed", stdout)
	}
	decoder := json.NewDecoder(strings.NewReader(stdout))
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		t.Fatalf("decode standard output: got error %v, want one JSON document", err)
	}
	if decoder.More() {
		t.Fatalf("standard output: got more than one JSON value, want exactly one document")
	}
	return doc
}

// Spec: CLI-041
func TestVersion_Text(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "all_lines",
			args: []string{"version"},
			want: "Version:               1.4.2\n" +
				"Revision:              8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a\n" +
				"Built:                 2026-12-28T17:02:33Z\n" +
				"Platform:              linux/arm64\n" +
				"Configuration format:  1\n" +
				"State format:          1\n" +
				"Schemas:               config-show/v1, config-validate/v1, containers/v1, doctor/v1, error/v1, ingress-status/v1, init/v1, lock-status/v1, operation/v1, prune/v1, releases/v1, remove/v1, server-check/v1, server-setup/v1, server-trust/v1, status/v1, version/v1, volume-remove/v1\n" +
				"Docker Engine:         29.8.2 or later\n" +
				"Ingress:               ghcr.io/brmnl/starshift-ingress, line 1, Caddy 2.11.9 or later\n",
		},
		{name: "short", args: []string{"version", "--short"}, want: "1.4.2\n"},
		{name: "explicit_text", args: []string{"version", "--output", "text", "--short"}, want: "1.4.2\n"},
		{name: "quiet_does_not_change_the_result", args: []string{"version", "--short", "--quiet"}, want: "1.4.2\n"},
		{name: "verbose_does_not_change_the_result", args: []string{"version", "--short", "-vv"}, want: "1.4.2\n"},
		{name: "no_color_is_accepted", args: []string{"version", "--short", "--no-color"}, want: "1.4.2\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != exit.Success {
				t.Errorf("exit class: got %d, want 0", got.class)
			}
			if got.stdout != tt.want {
				t.Errorf("standard output:\n got %q\nwant %q", got.stdout, tt.want)
			}
			if got.stderr != "" {
				t.Errorf("standard error: got %q, want it empty", got.stderr)
			}
		})
	}
}

// Spec: CLI-041
func TestVersion_BuildWithoutRevision(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantText []string
		wantJSON map[string]any
	}{
		{
			name:     "text",
			args:     []string{"version"},
			wantText: []string{"Version:               0.0.0-dev\n", "Revision:              not recorded\n", "Built:                 not recorded\n"},
		},
		{
			name:     "json",
			args:     []string{"version", "--output", "json"},
			wantJSON: map[string]any{"version": "0.0.0-dev", "revision": nil, "built_at": nil},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := Run(context.Background(), Invocation{
				Args:   tt.args,
				Getenv: func(string) string { return "" },
				Stdout: &stdout,
				Stderr: &stderr,
				Now:    time.Now,
				Build:  version.FromBuildInfo(nil, "linux/amd64"),
			})
			if err != nil {
				t.Fatalf("Run: got error %v, want none", err)
			}
			for _, want := range tt.wantText {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("standard output: got %q, want it to contain %q", stdout.String(), want)
				}
			}
			if tt.wantJSON != nil {
				doc := decode(t, stdout.String())
				for member, want := range tt.wantJSON {
					got, present := doc[member]
					if !present || got != want {
						t.Errorf("member %s: got %v (present: %t), want %v", member, got, present, want)
					}
				}
			}
		})
	}
}

// Spec: CLI-041
// Spec: CLI-023
// Spec: CLI-024
func TestVersion_JSON(t *testing.T) {
	got := run(t, nil, "version", "--output", "json")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d, want 0", got.class)
	}
	if got.stderr != "" {
		t.Errorf("standard error: got %q, want it empty", got.stderr)
	}
	doc := decode(t, got.stdout)
	tests := []struct {
		member string
		want   any
	}{
		{member: "schema", want: "version/v1"},
		{member: "tool_version", want: "1.4.2"},
		{member: "command", want: "version"},
		{member: "project", want: nil},
		{member: "environment", want: nil},
		{member: "operation", want: nil},
		{member: "started_at", want: "2026-12-29T10:15:02Z"},
		{member: "finished_at", want: "2026-12-29T10:15:03Z"},
		{member: "duration_ms", want: float64(1500)},
		{member: "outcome", want: "succeeded"},
		{member: "exit_class", want: float64(0)},
		{member: "warnings", want: []any{}},
		{member: "errors", want: []any{}},
		{member: "log_file", want: nil},
		{member: "version", want: "1.4.2"},
		{member: "revision", want: "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a"},
		{member: "built_at", want: "2026-12-28T17:02:33Z"},
		{member: "platform", want: "linux/arm64"},
		{member: "configuration_formats", want: []any{float64(1)}},
		{member: "state_formats", want: []any{float64(1)}},
		{member: "schemas", want: []any{"config-show/v1", "config-validate/v1", "containers/v1", "doctor/v1", "error/v1", "ingress-status/v1", "init/v1", "lock-status/v1", "operation/v1", "prune/v1", "releases/v1", "remove/v1", "server-check/v1", "server-setup/v1", "server-trust/v1", "status/v1", "version/v1", "volume-remove/v1"}},
		{member: "minimum_engine_version", want: "29.8.2"},
		{member: "ingress", want: map[string]any{"repository": "ghcr.io/brmnl/starshift-ingress", "lines": []any{float64(1)}, "minimum_caddy_version": "2.11.9"}},
	}
	for _, tt := range tests {
		t.Run(tt.member, func(t *testing.T) {
			value, present := doc[tt.member]
			if !present {
				t.Fatalf("member %s: got none, want it present", tt.member)
			}
			gotJSON, wantJSON := mustJSON(t, value), mustJSON(t, tt.want)
			if gotJSON != wantJSON {
				t.Errorf("member %s: got %s, want %s", tt.member, gotJSON, wantJSON)
			}
		})
	}
	if len(doc) != len(tests) {
		t.Errorf("number of members: got %d, want %d", len(doc), len(tests))
	}
}

// Spec: CLI-041
func TestVersion_ReadsNoConfiguration(t *testing.T) {
	tests := []struct {
		name    string
		content string
	}{
		{name: "no_configuration_file", content: ""},
		{name: "configuration_file_with_a_syntax_error", content: "project: [unclosed\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.content != "" {
				if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(tt.content), 0o600); err != nil {
					t.Fatalf("write the configuration file: got error %v, want none", err)
				}
			}
			t.Chdir(dir)
			got := run(t, nil, "version")
			if got.class != exit.Success {
				t.Errorf("exit class: got %d, want 0", got.class)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read the directory: got error %v, want none", err)
			}
			wantEntries := 0
			if tt.content != "" {
				wantEntries = 1
			}
			if len(entries) != wantEntries {
				t.Errorf("files in the directory after the command: got %d, want %d", len(entries), wantEntries)
			}
		})
	}
}

// Spec: CLI-001
func TestGrammar(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantClass exit.Class
		wantCode  string
	}{
		{name: "global_option_before_the_command", args: []string{"--output", "json", "version"}, wantClass: exit.Success},
		{name: "global_option_after_the_command", args: []string{"version", "--output", "json"}, wantClass: exit.Success},
		{name: "value_after_equals_sign", args: []string{"version", "--output=json"}, wantClass: exit.Success},
		{name: "short_forms_in_one_group", args: []string{"version", "-vv"}, wantClass: exit.Success},
		{name: "same_value_twice", args: []string{"version", "--output", "json", "--output", "json"}, wantClass: exit.Success},
		{name: "different_values", args: []string{"version", "--output", "text", "--output", "json"}, wantClass: exit.Usage, wantCode: "usage.conflicting_options"},
		{name: "abbreviated_command", args: []string{"vers"}, wantClass: exit.Usage, wantCode: "usage.unknown_command"},
		{name: "command_in_upper_case", args: []string{"Version"}, wantClass: exit.Usage, wantCode: "usage.unknown_command"},
		{name: "abbreviated_option", args: []string{"version", "--sho"}, wantClass: exit.Usage, wantCode: "usage.unknown_option"},
		{name: "option_in_upper_case", args: []string{"version", "--SHORT"}, wantClass: exit.Usage, wantCode: "usage.unknown_option"},
		{name: "unknown_short_form", args: []string{"version", "-s"}, wantClass: exit.Usage, wantCode: "usage.unknown_option"},
		{name: "option_of_a_command_before_the_command", args: []string{"--short", "version"}, wantClass: exit.Usage, wantCode: "usage.unknown_option"},
		{name: "value_for_a_switch", args: []string{"version", "--short=true"}, wantClass: exit.Usage, wantCode: "usage.invalid_value"},
		{name: "argument_for_a_command_without_arguments", args: []string{"version", "extra"}, wantClass: exit.Usage, wantCode: "usage.unexpected_argument"},
		{name: "argument_after_the_end_of_options", args: []string{"version", "--", "--short"}, wantClass: exit.Usage, wantCode: "usage.unexpected_argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != tt.wantClass {
				t.Errorf("exit class: got %d, want %d", got.class, tt.wantClass)
			}
			if code := codeOf(got.err); code != tt.wantCode {
				t.Errorf("error code: got %q, want %q", code, tt.wantCode)
			}
		})
	}
}

// Spec: CLI-001
func TestGrammar_GlobalOptionBeforeAndAfterTheCommand(t *testing.T) {
	tests := []struct {
		name   string
		before []string
		after  []string
	}{
		{name: "output", before: []string{"--output", "json", "version"}, after: []string{"version", "--output", "json"}},
		{name: "verbose", before: []string{"-v", "version"}, after: []string{"version", "-v"}},
		{name: "environment", before: []string{"--environment", "staging", "status"}, after: []string{"status", "--environment", "staging"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := run(t, nil, tt.before...), run(t, nil, tt.after...)
			if before.stdout != after.stdout || before.stderr != after.stderr || before.class != after.class {
				t.Errorf("result with the option before the command: got %+v, want the result with the option after it, %+v", before, after)
			}
		})
	}
}

// Spec: CLI-002
func TestHelp(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "overview", args: []string{"--help"}, want: []string{
			"Configuration and secrets:\n  config validate  Check the configuration file\n  config show      Print the effective configuration\n",
			"The tool itself:\n  version          Print version information\n",
		}},
		{
			name: "command_with_subcommands",
			args: []string{"config", "--help"},
			want: []string{
				"Check and display the configuration\n",
				"Usage:\n  starshift [global options] config <subcommand> [options] [arguments]\n",
				"Subcommands:\n  validate  Check the configuration file\n  show      Print the effective configuration\n",
				"Run \"starshift config <subcommand> --help\" for the help of a subcommand.\n",
			},
		},
		{name: "command_with_subcommands_and_a_word_that_is_none", args: []string{"config", "vlidate", "-h"}, want: []string{"Subcommands:\n"}},
		{
			name: "subcommand",
			args: []string{"config", "validate", "--help"},
			want: []string{
				"Check the configuration file\n",
				"Usage:\n  starshift config validate [--environment <name>] [--strict] [--allow-unset] [--config <file>] [--output text|json]\n",
				"changes no server and asks for no confirmation",
				"--strict       Treat warnings as errors. Default: off.\n",
				"--environment <name>  Select the environment. Default: every declared environment.\n",
				"--config <file>       Select the configuration file. Default: STARSHIFT_CONFIG, otherwise the file found in the current directory.\n",
				"Examples:\n  starshift config validate\n",
				"Exit classes:\n  0    The configuration is valid\n",
				"  3    The configuration file cannot be found or read, or it is not valid",
			},
		},
		{name: "subcommand_with_the_option_between_the_words", args: []string{"config", "-h", "validate"}, want: []string{"Check the configuration file\n"}},
		{
			name: "subcommand_with_an_argument",
			args: []string{"config", "show", "--help"},
			want: []string{
				"Print the effective configuration\n",
				"Usage:\n  starshift config show [<key-path>] [--environment <name>] [--servers <selection>] [--provenance] [--config <file>] [--output text|json]\n",
				"changes no server and asks for no\nconfirmation",
				"printed as [redacted]; no option\nturns this off",
				"--environment <name>   Select the environment. Default: the only environment of the configuration, unless it is named production.\n",
				"--servers <selection>  Limit the command to the selected servers. Default: the configuration as it applies to every server.\n",
				"Examples:\n  starshift config show\n  starshift config show services.web --environment staging\n",
				"Exit classes:\n  0    The configuration was printed\n",
			},
		},
		{name: "subcommand_precedence_over_its_argument", args: []string{"config", "show", "services.web", "--help"}, want: []string{"Print the effective configuration\n"}},
		{name: "subcommand_precedence_over_a_file_that_does_not_exist", args: []string{"config", "validate", "--config", "missing.yaml", "--help"}, want: []string{"Check the configuration file\n"}},
		{name: "overview_short_form", args: []string{"-h"}, want: []string{"The tool itself:\n"}},
		{
			name: "command",
			args: []string{"version", "--help"},
			want: []string{
				"Print version information\n",
				"Usage:\n  starshift version [--short] [--output text|json]\n",
				"changes no server and asks for no confirmation",
				"--short  Print only the version number. Default: off.\n",
				"--output <text|json>  Select the form of the result. Default: STARSHIFT_OUTPUT, otherwise text.\n",
				"Examples:\n  starshift version\n",
				"Exit classes:\n  0    The information was printed\n",
			},
		},
		{name: "command_short_form", args: []string{"version", "-h"}, want: []string{"Print version information\n"}},
		{name: "before_the_command", args: []string{"--help", "version"}, want: []string{"Print version information\n"}},
		{name: "precedence_over_another_option", args: []string{"version", "--short", "--help"}, want: []string{"Print version information\n"}},
		{name: "precedence_over_an_option_that_does_not_apply", args: []string{"version", "--servers", "web-1", "--help"}, want: []string{"Print version information\n"}},
		{name: "precedence_over_an_unknown_option", args: []string{"version", "--unknown", "--help"}, want: []string{"Print version information\n"}},
		{name: "precedence_over_json_output", args: []string{"version", "--output", "json", "--help"}, want: []string{"Print version information\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, map[string]string{"STARSHIFT_OUTPUT": "invalid"}, tt.args...)
			if got.class != exit.Success {
				t.Errorf("exit class: got %d, want 0", got.class)
			}
			if got.stderr != "" {
				t.Errorf("standard error: got %q, want it empty", got.stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
				}
			}
		})
	}
}

// Spec: CLI-002
func TestNoCommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "no_arguments", args: nil},
		{name: "only_a_global_option", args: []string{"--quiet"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want it empty", got.stdout)
			}
			for _, want := range []string{"Usage: starshift [global options] <command> [options] [arguments]\n", "starshift --help\n"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
		})
	}
}

// Spec: CLI-003
func TestUsageErrors(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode string
		want     []string
	}{
		{
			name:     "unknown_command_with_a_close_name",
			args:     []string{"versoin"},
			wantCode: "usage.unknown_command",
			want:     []string{`"versoin" is not a command; the closest command is "version"`, "Usage: starshift [global options] <command>", "starshift --help\n"},
		},
		{
			name:     "unknown_command_without_a_close_name",
			args:     []string{"ship"},
			wantCode: "usage.unknown_command",
			want:     []string{`Error: "ship" is not a command (usage.unknown_command)`},
		},
		{
			name:     "unknown_option_with_a_close_name",
			args:     []string{"version", "--shrot"},
			wantCode: "usage.unknown_option",
			want:     []string{"--shrot is not an option of version; the closest option is --short", "Usage: starshift version [--short] [--output text|json]\n", "starshift version --help\n"},
		},
		{
			name:     "two_letters_of_a_command_swapped",
			args:     []string{"deplyo"},
			wantCode: "usage.unknown_command",
			want:     []string{`"deplyo" is not a command; the closest command is "deploy"`},
		},
		{
			name:     "beginning_of_a_command",
			args:     []string{"stat"},
			wantCode: "usage.unknown_command",
			want:     []string{`"stat" is not a command`},
		},
		{
			name:     "two_letters_of_an_option_swapped",
			args:     []string{"logs", "--tial", "50"},
			wantCode: "usage.unknown_option",
			want:     []string{"--tial is not an option of logs; the closest option is --tail", "Usage: starshift logs "},
		},
		{
			name:     "missing_value_of_an_option_of_the_command",
			args:     []string{"logs", "--tail"},
			wantCode: "usage.invalid_value",
			want:     []string{"--tail needs a value"},
		},
		{
			name:     "missing_subcommand",
			args:     []string{"config"},
			wantCode: "usage.missing_command",
			want:     []string{"config needs a subcommand"},
		},
		{
			name:     "argument_that_the_command_does_not_take",
			args:     []string{"version", "extra"},
			wantCode: "usage.unexpected_argument",
			want:     []string{`"extra"`},
		},
		{
			name:     "missing_value",
			args:     []string{"version", "--output"},
			wantCode: "usage.invalid_value",
			want:     []string{"--output needs a value", "starshift version --help\n"},
		},
		{
			name:     "invalid_value",
			args:     []string{"version", "--output", "xml"},
			wantCode: "usage.invalid_value",
			want:     []string{`"xml" is not a value of --output`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			if code := codeOf(got.err); code != tt.wantCode {
				t.Errorf("error code: got %q, want %q", code, tt.wantCode)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want it empty", got.stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
		})
	}
}

// Spec: CLI-003
func TestClosestName(t *testing.T) {
	names := []string{"deploy", "status", "version"}
	tests := []struct {
		typed  string
		want   string
		wantOK bool
	}{
		{typed: "deplyo", want: "deploy", wantOK: true},
		{typed: "deply", want: "deploy", wantOK: true},
		{typed: "statsu", want: "status", wantOK: true},
		{typed: "versions", want: "version", wantOK: true},
		{typed: "stat", want: "status", wantOK: true},
		{typed: "sta", wantOK: false},
		{typed: "ship", wantOK: false},
		{typed: "", wantOK: false},
	}
	for _, tt := range tests {
		t.Run("typed_"+tt.typed, func(t *testing.T) {
			got, ok := closestName(tt.typed, names)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("closestName(%q): got %q, %t, want %q, %t", tt.typed, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// sampleValues returns a valid value for every global option that takes one.
func sampleValues() map[string]string {
	return map[string]string{
		optionConfig:          "starshift.yaml",
		optionEnvironment:     "staging",
		optionServers:         "web-1",
		optionServices:        "web",
		optionOutput:          "text",
		optionTimeout:         "10m",
		optionConnectTimeout:  "5s",
		optionSSHProfile:      "isolated",
		optionConnectParallel: "4",
		optionLockWait:        "30s",
		optionLogFile:         "run.jsonl",
	}
}

// use returns the arguments that give the option once, with a valid value
// where it takes one.
func use(opt option) []string {
	if !opt.kind.takesValue() {
		return []string{"--" + opt.name}
	}
	value, ok := sampleValues()[opt.name]
	if !ok {
		value = "value"
	}
	return []string{"--" + opt.name, value}
}

// contactsServers reports whether a command contacts servers: these are
// the commands that accept the option of the SSH profile.
func contactsServers(cmd command) bool {
	return cmd.accepts(globalOption(optionSSHProfile))
}

// accepted reports whether the command line was read without the error of
// an option that is unknown or does not apply.
func accepted(t *testing.T, args ...string) bool {
	t.Helper()
	code := codeOf(run(t, nil, args...).err)
	return code != "usage.unknown_option" && code != "usage.option_not_applicable"
}

// listedOption is one option as the help of a command shows it.
type listedOption struct {
	name       string
	short      string
	takesValue bool
	global     bool
}

// listedOptions reads the options from the help of a command.
func listedOptions(t *testing.T, help string) []listedOption {
	t.Helper()
	form := regexp.MustCompile(`^  --([a-z][a-z0-9-]*)(?:, -([A-Za-z0-9]))?( <[^>]+>)? {2,}\S`)
	var listed []listedOption
	section := ""
	for _, line := range strings.Split(help, "\n") {
		if !strings.HasPrefix(line, " ") {
			section = line
			continue
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "-") || strings.HasPrefix(section, "Examples") {
			continue
		}
		m := form.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("line of the help: got %q, want an option in the form \"--name, -n <value>  meaning\"", line)
		}
		if section != "Options:" && section != "Global options:" {
			t.Fatalf("section of the option --%s: got %q, want the options or the global options", m[1], section)
		}
		listed = append(listed, listedOption{name: m[1], short: m[2], takesValue: m[3] != "", global: section == "Global options:"})
	}
	return listed
}

// Spec: CLI-004
func TestHelpListsWhatIsAccepted(t *testing.T) {
	const shortForms = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	inProject(t)
	table := globalsByCommand()
	for _, cmd := range commands() {
		t.Run(label(cmd.name), func(t *testing.T) {
			listed := listedOptions(t, run(t, nil, append(cmd.words(), "--help")...).stdout)

			var listedNames, listedShorts, listedGlobals []string
			for _, opt := range listed {
				listedNames = append(listedNames, "--"+opt.name)
				if opt.short != "" {
					listedShorts = append(listedShorts, "-"+opt.short)
				}
				if opt.global {
					listedGlobals = append(listedGlobals, opt.name)
				}
			}

			var acceptedNames, rejectedNames []string
			known := append(globalOptions(), cmd.options...)
			for _, opt := range known {
				if accepted(t, append(cmd.words(), use(opt)...)...) {
					acceptedNames = append(acceptedNames, "--"+opt.name)
				} else {
					rejectedNames = append(rejectedNames, "--"+opt.name)
				}
			}
			slices.Sort(listedNames)
			slices.Sort(acceptedNames)
			if !slices.Equal(listedNames, acceptedNames) {
				t.Errorf("options in the help: got %v, want the accepted options %v", listedNames, acceptedNames)
			}
			// A command that the table gives every global option, as
			// deploy, rejects none.
			rejects := slices.ContainsFunc(globalOptions(), func(opt option) bool { return !cmd.accepts(opt) })
			if len(acceptedNames)+len(rejectedNames) != len(known) || (len(rejectedNames) == 0) == rejects {
				t.Errorf("accepted and rejected options: got %v and %v, want every option in one of them, and one rejected exactly where the table withholds one", acceptedNames, rejectedNames)
			}

			var acceptedShorts []string
			for _, letter := range shortForms {
				if accepted(t, append(cmd.words(), "-"+string(letter))...) {
					acceptedShorts = append(acceptedShorts, "-"+string(letter))
				}
			}
			slices.Sort(listedShorts)
			slices.Sort(acceptedShorts)
			if !slices.Equal(listedShorts, acceptedShorts) {
				t.Errorf("short forms in the help: got %v, want the accepted short forms %v", listedShorts, acceptedShorts)
			}

			var wantGlobals []string
			for _, opt := range globalOptions() {
				if opt.everywhere || slices.Contains(table[cmd.name], opt.name) {
					wantGlobals = append(wantGlobals, opt.name)
				}
			}
			if !slices.Equal(listedGlobals, wantGlobals) {
				t.Errorf("global options in the help: got %v, want those of the table, %v", listedGlobals, wantGlobals)
			}

			for _, opt := range listed {
				if opt.name == optionHelp {
					continue
				}
				withoutValue := codeOf(run(t, nil, append(cmd.words(), "--"+opt.name)...).err) == "usage.invalid_value"
				withValue := codeOf(run(t, nil, append(cmd.words(), "--"+opt.name+"=")...).err) == "usage.invalid_value"
				if opt.takesValue && !withoutValue {
					t.Errorf("--%s without a value: got it accepted, want a value demanded as the help shows", opt.name)
				}
				if !opt.takesValue && !withValue {
					t.Errorf("--%s with a value: got it accepted, want the switch that the help shows", opt.name)
				}
			}
		})
	}
}

// Spec: CLI-004
// Spec: CLI-042
func TestOverviewListsWhatIsAccepted(t *testing.T) {
	overview := run(t, nil, "--help").stdout
	tests := []struct {
		word         string
		wantListed   bool
		wantAccepted bool
	}{
		{word: "version", wantListed: true, wantAccepted: true},
		{word: "config validate", wantListed: true, wantAccepted: true},
		{word: "config show", wantListed: true, wantAccepted: true},
		{word: "show"},
		{word: "config"},
		{word: "validate"},
		{word: "config render", wantListed: true, wantAccepted: true},
		{word: "config schema", wantListed: true, wantAccepted: true},
		{word: "config help"},
		{word: "help"},
		{word: "plan"},
		{word: "completion bash", wantListed: true, wantAccepted: true},
		// The request for completion candidates is the one exception: it
		// is accepted and listed nowhere.
		{word: "__complete", wantAccepted: true},
		{word: "__completeNoDesc", wantAccepted: true},
		{word: "__completion"},
		{word: "__Complete"},
	}
	for _, tt := range tests {
		t.Run(tt.word, func(t *testing.T) {
			listed := strings.Contains(overview, "\n  "+strings.Fields(tt.word)[0]+"  ") ||
				strings.Contains(overview, "\n  "+tt.word+"  ")
			// A command that has subcommands is no command on its own.
			code := codeOf(run(t, nil, strings.Fields(tt.word)...).err)
			accepted := code != "usage.unknown_command" && code != "usage.missing_command"
			if listed != tt.wantListed || accepted != tt.wantAccepted {
				t.Errorf("command %q: got listed %t and accepted %t, want listed %t and accepted %t", tt.word, listed, accepted, tt.wantListed, tt.wantAccepted)
			}
		})
	}
}

// Spec: CLI-004
func TestOverviewListsEveryCommand(t *testing.T) {
	inProject(t)
	entry := regexp.MustCompile(`^  ([a-z][a-z-]*(?: [a-z][a-z-]*)?) {2,}\S`)
	var listed []string
	for _, line := range strings.Split(run(t, nil, "--help").stdout, "\n") {
		if m := entry.FindStringSubmatch(line); m != nil {
			listed = append(listed, m[1])
		}
	}
	var want []string
	for _, cmd := range commands() {
		want = append(want, cmd.name)
		t.Run(label(cmd.name), func(t *testing.T) {
			if code := codeOf(run(t, nil, append(cmd.words(), "--quiet")...).err); code == "usage.unknown_command" {
				t.Errorf("command %s: got it rejected as unknown, want it accepted", cmd.name)
			}
		})
	}
	slices.Sort(listed)
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("commands in the overview: got %v, want the commands of the program, %v", listed, want)
	}
}

// Spec: CLI-006
// Spec: CLI-008
func TestGlobalOptionTable(t *testing.T) {
	// The values of the options name what the project of the tests holds.
	inProject(t)
	table := globalsByCommand()
	all := commands()
	globals := globalOptions()

	t.Run("one_row_for_every_command", func(t *testing.T) {
		var names []string
		for _, cmd := range all {
			names = append(names, cmd.name)
			if _, ok := table[cmd.name]; !ok {
				t.Errorf("row of the command %s: got none, want one", cmd.name)
			}
		}
		for name, row := range table {
			if !slices.Contains(names, name) {
				t.Errorf("row %q: got a row for a name that is no command, want rows for commands only", name)
			}
			seen := map[string]bool{}
			for _, optionName := range row {
				index := slices.IndexFunc(globals, func(o option) bool { return o.name == optionName })
				switch {
				case index < 0:
					t.Errorf("row %q: got %q, want global options only", name, optionName)
				case globals[index].everywhere:
					t.Errorf("row %q: got --%s, which every command accepts, want it left out", name, optionName)
				case seen[optionName]:
					t.Errorf("row %q: got --%s twice, want it once", name, optionName)
				}
				seen[optionName] = true
			}
		}
	})

	t.Run("options_of_every_command", func(t *testing.T) {
		var got []string
		for _, opt := range globals {
			if opt.everywhere {
				got = append(got, opt.name)
			}
		}
		want := []string{optionVerbose, optionQuiet, optionNoColor, optionHelp}
		if !slices.Equal(got, want) {
			t.Errorf("options that every command accepts: got %v, want %v", got, want)
		}
	})

	for _, cmd := range all {
		for _, opt := range globals {
			t.Run(label(cmd.name)+"_"+opt.name, func(t *testing.T) {
				wantApplies := opt.everywhere || slices.Contains(table[cmd.name], opt.name)
				// A command that needs an argument, or a name that the
				// directory of the test does not give, is given one, so that its
				// command line is complete.
				needed := map[string][]string{commandRun: {"migrate"}, commandExec: {"web", "--", "true"}, commandInit: {"--project", "app"}, commandCompletion: {"bash"}, commandVolumeRemove: {"pgdata"}}[cmd.name]
				after := run(t, nil, slices.Concat(cmd.words(), use(opt), needed)...)
				before := run(t, nil, slices.Concat(use(opt), cmd.words(), needed)...)
				for _, got := range []result{after, before} {
					applies := codeOf(got.err) != "usage.option_not_applicable"
					if applies != wantApplies {
						t.Fatalf("--%s applies to %s: got %t, want %t as the table states", opt.name, cmd.name, applies, wantApplies)
					}
					if applies && contactsServers(cmd) && opt.name != optionHelp {
						// The command line is accepted, and the command ends
						// before it contacts a server: the environment of
						// the test holds no client, and the server of the
						// project has no account for the isolated profile.
						if got.class != exit.Refused && got.class != exit.InvalidConfiguration {
							t.Errorf("exit class: got %d, want 3 or 4, the end of a command that finds no client", got.class)
						}
						continue
					}
					if applies && cmd.name == commandBuild && opt.name != optionHelp {
						// The command line is accepted, and the build checks
						// its prerequisites: the environment of the test holds
						// no docker program.
						if got.class != exit.Refused {
							t.Errorf("exit class: got %d, want 4, the end of a build that finds no docker program", got.class)
						}
						continue
					}
					if applies && cmd.name == commandDoctor && opt.name != optionHelp {
						// The command line is accepted, and the checks run:
						// the environment of the test holds no client, which
						// is a blocking finding.
						if got.class != exit.ProblemsFound {
							t.Errorf("exit class: got %d, want 7, the end of the checks that find no client", got.class)
						}
						continue
					}
					if applies && cmd.name == commandInit && opt.name != optionHelp {
						// The command line is accepted, and the directory of
						// the test holds a configuration file, which init
						// does not replace.
						if got.class != exit.Refused {
							t.Errorf("exit class: got %d, want 4, the end of init beside a configuration file", got.class)
						}
						continue
					}
					if applies {
						if got.class != exit.Success {
							t.Errorf("exit class: got %d, want 0", got.class)
						}
						continue
					}
					if got.class != exit.Usage {
						t.Errorf("exit class: got %d, want 2", got.class)
					}
					if want := "--" + opt.name + " does not apply to " + cmd.name; !strings.Contains(got.stderr, want) {
						t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
					}
					if got.stdout != "" {
						t.Errorf("standard output: got %q, want it empty", got.stdout)
					}
				}
			})
		}
	}
}

// Spec: CLI-008
func TestOptionsThatDoNotApply(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode string
		want     string
	}{
		{name: "servers", args: []string{"version", "--servers", "web-1"}, wantCode: "usage.option_not_applicable", want: "--servers does not apply to version"},
		{name: "services", args: []string{"version", "--services", "web"}, wantCode: "usage.option_not_applicable", want: "--services does not apply to version"},
		{name: "yes", args: []string{"version", "--yes"}, wantCode: "usage.option_not_applicable", want: "--yes does not apply to version"},
		{name: "yes_short_form", args: []string{"version", "-y"}, wantCode: "usage.option_not_applicable", want: "--yes does not apply to version"},
		{name: "config", args: []string{"version", "--config", "app.yaml"}, wantCode: "usage.option_not_applicable", want: "--config does not apply to version"},
		{name: "timeout", args: []string{"version", "--timeout", "30s"}, wantCode: "usage.option_not_applicable", want: "--timeout does not apply to version"},
		{name: "log_file", args: []string{"version", "--log-file", "run.jsonl"}, wantCode: "usage.option_not_applicable", want: "--log-file does not apply to version"},
		{name: "connect_timeout", args: []string{"--connect-timeout", "5s", "version"}, wantCode: "usage.option_not_applicable", want: "--connect-timeout does not apply to version"},
		{name: "quiet_with_verbose", args: []string{"version", "--quiet", "--verbose"}, wantCode: "usage.conflicting_options", want: "--quiet and --verbose contradict each other"},
		{name: "short_with_json", args: []string{"version", "--short", "--output", "json"}, wantCode: "usage.conflicting_options", want: "--short and --output json contradict each other"},
		{name: "servers_for_config_validate", args: []string{"config", "validate", "--servers", "web-1"}, wantCode: "usage.option_not_applicable", want: "--servers does not apply to config validate"},
		{name: "services_for_config_validate", args: []string{"config", "--services", "web", "validate"}, wantCode: "usage.option_not_applicable", want: "--services does not apply to config validate"},
		{name: "yes_for_config_validate", args: []string{"-y", "config", "validate"}, wantCode: "usage.option_not_applicable", want: "--yes does not apply to config validate"},
		{name: "timeout_for_config_validate", args: []string{"config", "validate", "--timeout", "30s"}, wantCode: "usage.option_not_applicable", want: "--timeout does not apply to config validate"},
		{name: "trust_for_config_validate", args: []string{"config", "validate", "--trust"}, wantCode: "usage.unknown_option", want: "--trust is not an option of config validate"},
		{name: "environment_for_version", args: []string{"version", "--environment", "staging"}, wantCode: "usage.option_not_applicable", want: "--environment does not apply to version"},
		{name: "services_for_config_show", args: []string{"config", "show", "--services", "web"}, wantCode: "usage.option_not_applicable", want: "--services does not apply to config show"},
		{name: "yes_for_config_show", args: []string{"config", "show", "--yes"}, wantCode: "usage.option_not_applicable", want: "--yes does not apply to config show"},
		{name: "strict_for_config_show", args: []string{"config", "show", "--strict"}, wantCode: "usage.unknown_option", want: "--strict is not an option of config show"},
		{name: "provenance_for_config_validate", args: []string{"config", "validate", "--provenance"}, wantCode: "usage.unknown_option", want: "--provenance is not an option of config validate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The command line is rejected before the configuration is
			// loaded: the directory holds a file that is not valid.
			enter(t, map[string]string{"starshift.yaml": brokenConfiguration})
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			if code := codeOf(got.err); code != tt.wantCode {
				t.Errorf("error code: got %q, want %q", code, tt.wantCode)
			}
			if strings.Contains(got.stderr, "starshift.yaml") {
				t.Errorf("standard error: got %q, want nothing about the configuration file", got.stderr)
			}
			if !strings.Contains(got.stderr, tt.want) {
				t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, tt.want)
			}
		})
	}
}

// Spec: CLI-010
// Spec: CLI-011
func TestEnvironmentOutput(t *testing.T) {
	tests := []struct {
		name       string
		value      string
		args       []string
		wantClass  exit.Class
		wantCode   string
		wantJSON   bool
		wantStderr string
	}{
		{name: "not_set", value: "", args: []string{"version"}, wantClass: exit.Success},
		{name: "json", value: "json", args: []string{"version"}, wantClass: exit.Success, wantJSON: true},
		{name: "text", value: "text", args: []string{"version"}, wantClass: exit.Success},
		{name: "option_takes_precedence", value: "json", args: []string{"version", "--output", "text"}, wantClass: exit.Success},
		{name: "option_takes_precedence_over_text", value: "text", args: []string{"version", "--output", "json"}, wantClass: exit.Success, wantJSON: true},
		{
			name: "verbose_names_the_variable", value: "json", args: []string{"version", "--verbose"}, wantClass: exit.Success, wantJSON: true,
			wantStderr: "The form of the result, json, is set by the environment variable STARSHIFT_OUTPUT.\n",
		},
		{name: "verbose_with_the_option_names_no_variable", value: "json", args: []string{"version", "--verbose", "--output", "json"}, wantClass: exit.Success, wantJSON: true},
		{
			name: "invalid_value", value: "xml", args: []string{"version"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable",
			wantStderr: `Error: the environment variable STARSHIFT_OUTPUT has an invalid value (usage.invalid_environment_variable)`,
		},
		{name: "invalid_value_with_the_option", value: "JSON", args: []string{"version", "--output", "text"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable"},
		// Case CLI-008-5: the typed --short takes precedence over JSON
		// output that only the variable selects.
		{name: "json_with_short", value: "json", args: []string{"version", "--short"}, wantClass: exit.Success},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, map[string]string{"STARSHIFT_OUTPUT": tt.value}, tt.args...)
			if got.class != tt.wantClass {
				t.Errorf("exit class: got %d, want %d", got.class, tt.wantClass)
			}
			if code := codeOf(got.err); code != tt.wantCode {
				t.Errorf("error code: got %q, want %q", code, tt.wantCode)
			}
			if isJSON := strings.HasPrefix(got.stdout, "{"); isJSON != tt.wantJSON {
				t.Errorf("standard output is a JSON document: got %t, want %t", isJSON, tt.wantJSON)
			}
			if tt.wantStderr == "" && tt.wantClass == exit.Success && got.stderr != "" {
				t.Errorf("standard error: got %q, want it empty", got.stderr)
			}
			if !strings.Contains(got.stderr, tt.wantStderr) {
				t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, tt.wantStderr)
			}
		})
	}
}

// Spec: CLI-010
func TestEnvironment_UnlistedVariableHasNoEffect(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "unlisted_variable_with_the_prefix", env: map[string]string{"STARSHIFT_FORMAT": "json", "STARSHIFT_SHORT": "1"}},
		{name: "variable_of_another_setting", env: map[string]string{"STARSHIFT_CONFIG": "missing.yaml", "NO_COLOR": "1", "CI": "true"}},
	}
	want := run(t, nil, "version")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, tt.env, "version")
			if got.stdout != want.stdout || got.stderr != want.stderr || got.class != want.class {
				t.Errorf("result: got %+v, want the result without the variables, %+v", got, want)
			}
		})
	}
}

// Spec: CLI-016
// Spec: CLI-023
// Spec: CLI-030
func TestErrorDocument(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		wantCommand any
		wantCode    string
	}{
		{name: "option_that_does_not_apply", args: []string{"version", "--output", "json", "--servers", "web-9"}, wantCommand: "version", wantCode: "usage.option_not_applicable"},
		{name: "unknown_command", args: []string{"--output", "json", "plan"}, wantCommand: nil, wantCode: "usage.unknown_command"},
		{name: "no_command", args: []string{"--output=json"}, wantCommand: nil, wantCode: "usage.missing_command"},
		{name: "unknown_option", args: []string{"version", "--output", "json", "--all"}, wantCommand: "version", wantCode: "usage.unknown_option"},
		{name: "conflict_with_short", args: []string{"version", "--output", "json", "--short"}, wantCommand: "version", wantCode: "usage.conflicting_options"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			doc := decode(t, got.stdout)
			for member, want := range map[string]any{
				"schema":      "error/v1",
				"outcome":     "usage_error",
				"exit_class":  float64(2),
				"command":     tt.wantCommand,
				"project":     nil,
				"environment": nil,
			} {
				if value, present := doc[member]; !present || value != want {
					t.Errorf("member %s: got %v (present: %t), want %v", member, value, present, want)
				}
			}
			if len(doc) != 14 {
				t.Errorf("number of members: got %d, want the 14 common members", len(doc))
			}
			errs, _ := doc["errors"].([]any)
			if len(errs) != 1 {
				t.Fatalf("errors: got %d entries, want 1", len(errs))
			}
			reported, _ := errs[0].(map[string]any)
			if reported["code"] != tt.wantCode {
				t.Errorf("error code: got %v, want %q", reported["code"], tt.wantCode)
			}
			if reported["class"] != float64(2) {
				t.Errorf("error class: got %v, want 2", reported["class"])
			}

			// The text form on standard error holds the same content.
			message, _ := reported["message"].(string)
			cause, _ := reported["cause"].(string)
			observed, _ := reported["observed"].(map[string]any)
			summary, _ := observed["summary"].(string)
			for _, want := range []string{message, cause, summary, tt.wantCode} {
				if want == "" || !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
		})
	}
}

// Spec: CLI-023
func TestErrorAsTextWhenJSONIsNotKnown(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "invalid_value_of_output", args: []string{"version", "--output", "jsno"}},
		{name: "contradicting_values_of_output", args: []string{"version", "--output", "json", "--output", "text"}},
		{name: "missing_value_of_output", args: []string{"version", "--output"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, tt.args...)
			if got.class != exit.Usage {
				t.Errorf("exit class: got %d, want 2", got.class)
			}
			if got.stdout != "" {
				t.Errorf("standard output: got %q, want it empty", got.stdout)
			}
			if !strings.HasPrefix(got.stderr, "Error: ") {
				t.Errorf("standard error: got %q, want the error as text", got.stderr)
			}
		})
	}
}

// Spec: CLI-028, CLI-030
func TestResultThatCannotBeWritten(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "result_cannot_be_written", args: []string{"version"}},
		{name: "document_cannot_be_written", args: []string{"version", "--output", "json"}},
		{name: "help_cannot_be_written", args: []string{"version", "--help"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			err := Run(context.Background(), Invocation{
				Args:   tt.args,
				Getenv: func(string) string { return "" },
				Stdout: failingWriter{},
				Stderr: &stderr,
				Now:    time.Now,
				Build:  version.Build{Version: "1.4.2", Platform: "linux/amd64"},
			})
			if class := exit.ClassOf(err); class != exit.Failed {
				t.Errorf("exit class: got %d, want 1", class)
			}
			if code := codeOf(err); code != "output.not_written" {
				t.Errorf("error code: got %q, want %q", code, "output.not_written")
			}
			if !strings.Contains(stderr.String(), "(output.not_written)") {
				t.Errorf("standard error: got %q, want the error of the result", stderr.String())
			}
		})
	}
}

// Spec: CLI-016
// Spec: CLI-024
// Spec: CLI-028
func FuzzRun(f *testing.F) {
	for _, seed := range []string{
		"", "version", "version --short", "version --output json", "--help", "version -h", "versoin",
		"version --servers web-1", "version --output", "version --output=xml", "--output json plan",
		"version -- --short", "version -vvq", "-", "--", "---", "--=", "version --short=", "version -\x00",
		"config", "config validate", "config validate --strict --allow-unset", "config vlidate", "config validate --output json",
		"config validate --config testdata/fuzz-project/valid.yaml", "config validate --config testdata/fuzz-project/valid.yaml --environment staging --output=json",
		"--config testdata/fuzz-project/broken.yaml config validate", "config --config=testdata/fuzz-project/broken.yaml validate --output json",
		"config validate --config testdata/fuzz-project/valid.yaml --environment qa", "config validate --environment", "config validate extra",
		"config validate --config testdata", "config validate --config= --strict", "config -h", "config validate --servers web-1",
		"config show", "config show --config testdata/fuzz-project/valid.yaml", "config show --config testdata/fuzz-project/valid.yaml --environment staging",
		"config show services.web --config testdata/fuzz-project/valid.yaml --environment production --output json", "config show a b",
		"config show services.web.environment.LOG_LEVEL --environment=staging --config=testdata/fuzz-project/valid.yaml",
		"config show servers[0] --config testdata/fuzz-project/valid.yaml --environment staging", "config show --config testdata/fuzz-project/broken.yaml",
		"config show -- --environment", "config show --environment qa --config testdata/fuzz-project/valid.yaml", "config shwo",
		"server", "server trust", "server trust --config testdata/fuzz-project/valid.yaml --environment staging --accept-new",
		"server trust --accept-new --replace", "server trust --fingerprint MD5:16:27", "server trust --servers web-1,,web-2 --config testdata/fuzz-project/valid.yaml --environment staging",
		"server trust --ssh-profile isolated --output json --config testdata/fuzz-project/valid.yaml --environment staging", "server trsut", "server -h",
		"lock", "lock status", "lock status --config testdata/fuzz-project/valid.yaml --environment staging", "lock status --server-wide", "lock stauts", "lock -h",
		"lock status --servers web-1,,web-2 --config testdata/fuzz-project/valid.yaml --environment staging --output json", "lock status --lock-wait 5m", "lock status extra",
		"releases", "releases --config testdata/fuzz-project/valid.yaml --environment staging", "releases 20261229-143015-3f9a1c2b --definition", "releases 3f9a1c2b",
		"releases --limit 0", "releases --limit 5 --servers web-1,,web-2 --config testdata/fuzz-project/valid.yaml --environment staging --output json", "releases --services web",
		"releases 20261229-143015-3f9a1c2b 20261220-101500-9b8c7d6e", "releases -h", "relaeses",
		"doctor", "doctor --output json", "doctor --config testdata/fuzz-project/valid.yaml --environment staging", "doctor --config testdata/fuzz-project/broken.yaml --output=json",
		"doctor --servers web-1", "doctor --remote", "doctor extra", "doctor -h", "docter",
		"short --config testdata/fuzz-project/valid.yaml", "--config testdata/fuzz-project/valid.yaml shown --environment staging", "shrot --config testdata/fuzz-project/valid.yaml",
		"short --config testdata/fuzz-project/broken.yaml", "ship --config testdata", "--help --config testdata/fuzz-project/valid.yaml", "--config testdata -h",
	} {
		f.Add(seed, "")
	}
	validators := schemaValidators(f)
	f.Fuzz(func(t *testing.T, commandLine, form string) {
		args := strings.Fields(commandLine)
		got := run(t, map[string]string{"STARSHIFT_OUTPUT": form}, args...)
		// A command that reads the configuration also ends with the
		// class of a configuration that cannot be found or is not valid.
		// A command that contacts servers finds no client here, because
		// the environment of the run holds no search path: it ends with
		// class 4 before it starts a program or creates a file. The
		// command doctor reports the client that is not found, and a
		// configuration that cannot be found or is not valid, as blocking
		// findings: it ends with class 7 and starts no program either.
		refused := got.class == exit.Refused && (slices.Contains(args, "server") || slices.Contains(args, "lock") || slices.Contains(args, "releases"))
		found := got.class == exit.ProblemsFound && slices.Contains(args, commandDoctor)
		if got.class != exit.Success && got.class != exit.Usage && got.class != exit.InvalidConfiguration && !refused && !found {
			t.Errorf("exit class of %q: got %d, want 0, 2 or 3, 4 for a command that contacts servers, or 7 for doctor", args, got.class)
		}
		// A first word that is no command is looked up in the aliases of
		// the file that the command line names.
		readsAliases := slices.ContainsFunc(args, func(arg string) bool { return arg == "--config" || strings.HasPrefix(arg, "--config=") })
		if got.class == exit.InvalidConfiguration && !readsAliases && !slices.Contains(args, "config") && !slices.Contains(args, "server") && !slices.Contains(args, "lock") && !slices.Contains(args, "releases") {
			t.Errorf("exit class of %q: got 3, want it for a command that reads the configuration only", args)
		}
		if (got.class == exit.Success) != (got.err == nil) {
			t.Errorf("error of %q: got %v with exit class %d, want an error exactly when the class is not 0", args, got.err, got.class)
		}
		if got.class != exit.Success && !strings.Contains("\n"+got.stderr, "\nError: ") {
			t.Errorf("standard error of %q: got %q, want the error", args, got.stderr)
		}
		// Whatever starts as a JSON document is one, valid against its
		// schema file.
		if strings.HasPrefix(got.stdout, "{") {
			checkDocument(t, validators, got)
		}
	})
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, os.ErrClosed
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	return string(structured(err).Code)
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%v): got error %v, want none", value, err)
	}
	return string(encoded)
}
