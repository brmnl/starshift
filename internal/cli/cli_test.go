package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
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
	var stdout, stderr bytes.Buffer
	start := time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC)
	ticks := 0
	err := Run(context.Background(), Invocation{
		Args:   args,
		Getenv: func(name string) string { return env[name] },
		Stdout: &stdout,
		Stderr: &stderr,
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
				"Schemas:               error/v1, version/v1\n" +
				"Docker Engine:         29.8.2 or later\n" +
				"Ingress:               not set\n",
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
		{member: "schemas", want: []any{"error/v1", "version/v1"}},
		{member: "minimum_engine_version", want: "29.8.2"},
		{member: "ingress", want: nil},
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
		{name: "argument_for_a_command_without_arguments", args: []string{"version", "extra"}, wantClass: exit.Usage, wantCode: "usage.invalid_value"},
		{name: "argument_after_the_end_of_options", args: []string{"version", "--", "--short"}, wantClass: exit.Usage, wantCode: "usage.invalid_value"},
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
		{name: "overview", args: []string{"--help"}, want: []string{"The tool itself:\n", "  version  Print version information\n"}},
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

// Spec: CLI-004
func TestHelpListsWhatIsAccepted(t *testing.T) {
	long := regexp.MustCompile(`--[a-z][a-z-]*`)
	for _, cmd := range commands() {
		t.Run(cmd.name, func(t *testing.T) {
			help := run(t, nil, cmd.name, "--help")
			var listed []string
			for _, line := range strings.Split(help.stdout, "\n") {
				if strings.HasPrefix(line, "  --") {
					listed = append(listed, long.FindString(line))
				}
			}
			var accepted, rejected []string
			options := append(globalOptions(), cmd.options...)
			for _, opt := range options {
				args := []string{cmd.name, "--" + opt.name}
				if opt.kind == kindValue {
					args = append(args, "text")
				}
				switch code := codeOf(run(t, nil, args...).err); code {
				case "usage.option_not_applicable", "usage.unknown_option":
					rejected = append(rejected, "--"+opt.name)
				default:
					accepted = append(accepted, "--"+opt.name)
				}
			}
			slices.Sort(listed)
			slices.Sort(accepted)
			if !slices.Equal(listed, accepted) {
				t.Errorf("options in the help: got %v, want the accepted options %v", listed, accepted)
			}
			if len(accepted)+len(rejected) != len(options) || len(rejected) == 0 {
				t.Errorf("accepted and rejected options: got %v and %v, want every option in one of them", accepted, rejected)
			}
		})
	}
}

// Spec: CLI-004
// Spec: CLI-042
func TestOverviewListsWhatIsAccepted(t *testing.T) {
	overview := run(t, nil, "--help").stdout
	tests := []struct {
		word       string
		wantListed bool
	}{
		{word: "version", wantListed: true},
		{word: "help", wantListed: false},
		{word: "plan", wantListed: false},
		{word: "completion", wantListed: false},
		{word: "__complete", wantListed: false},
		{word: "__completeNoDesc", wantListed: false},
	}
	for _, tt := range tests {
		t.Run(tt.word, func(t *testing.T) {
			listed := strings.Contains(overview, "\n  "+tt.word+" ")
			accepted := codeOf(run(t, nil, tt.word).err) != "usage.unknown_command"
			if listed != tt.wantListed || accepted != tt.wantListed {
				t.Errorf("command %q: got listed %t and accepted %t, want both %t", tt.word, listed, accepted, tt.wantListed)
			}
		})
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
		{name: "short_with_json", args: []string{"version", "--short", "--output", "json"}, wantCode: "usage.conflicting_options", want: "--short and JSON output contradict each other"},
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
			wantStderr: `Error: the environment variable STARSHIFT_OUTPUT has the invalid value "xml" (usage.invalid_environment_variable)`,
		},
		{name: "invalid_value_with_the_option", value: "JSON", args: []string{"version", "--output", "text"}, wantClass: exit.Usage, wantCode: "usage.invalid_environment_variable"},
		{name: "json_with_short", value: "json", args: []string{"version", "--short"}, wantClass: exit.Usage, wantCode: "usage.conflicting_options", wantJSON: true, wantStderr: "STARSHIFT_OUTPUT"},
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
		{name: "no_command", args: []string{"--output=json"}, wantCommand: nil, wantCode: "usage.unknown_command"},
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

// Spec: CLI-030
// Spec: CLI-031
func TestEveryErrorIsComplete(t *testing.T) {
	code := regexp.MustCompile(`^[a-z][a-z_]*\.[a-z][a-z_]*$`)
	lines := [][]string{
		nil,
		{"plan"},
		{"versoin"},
		{"version", "--all"},
		{"version", "-x"},
		{"version", "--output"},
		{"version", "--output", "xml"},
		{"version", "--output", "text", "--output", "json"},
		{"version", "--short=1"},
		{"version", "--servers", "web-1"},
		{"version", "--quiet", "--verbose"},
		{"version", "--short", "--output", "json"},
		{"version", "extra"},
	}
	for _, args := range lines {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			got := run(t, nil, args...)
			e := structured(got.err)
			if got.err == nil {
				t.Fatalf("Run: got no error, want one")
			}
			if !code.MatchString(e.Code) {
				t.Errorf("code: got %q, want the form <area>.<condition>", e.Code)
			}
			if e.Message == "" || e.Cause == "" || e.Observed == "" {
				t.Errorf("message, cause and observed state: got %q, %q and %q, want none empty", e.Message, e.Cause, e.Observed)
			}
			if len(e.Next) == 0 || e.Next[0].Action == "" {
				t.Errorf("next actions: got %v, want one or more", e.Next)
			}
			if !e.Class.Valid() || e.Class != got.class {
				t.Errorf("class: got %d with exit class %d, want a defined class equal to the exit class", e.Class, got.class)
			}
		})
	}
}

// Spec: CLI-030
func TestInternalError(t *testing.T) {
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
			if code := codeOf(err); code != "internal.unexpected" {
				t.Errorf("error code: got %q, want %q", code, "internal.unexpected")
			}
			if !strings.Contains(stderr.String(), "(internal.unexpected)") {
				t.Errorf("standard error: got %q, want the internal error", stderr.String())
			}
		})
	}
}

// Spec: CLI-028
func FuzzRun(f *testing.F) {
	for _, seed := range []string{
		"", "version", "version --short", "version --output json", "--help", "version -h", "versoin",
		"version --servers web-1", "version --output", "version --output=xml", "--output json plan",
		"version -- --short", "version -vvq", "-", "--", "---", "--=", "version --short=", "version -\x00",
	} {
		f.Add(seed, "")
	}
	f.Fuzz(func(t *testing.T, commandLine, output string) {
		args := strings.Fields(commandLine)
		got := run(t, map[string]string{"STARSHIFT_OUTPUT": output}, args...)
		if got.class != exit.Success && got.class != exit.Usage {
			t.Errorf("exit class of %q: got %d, want 0 or 2", args, got.class)
		}
		if (got.class == exit.Success) != (got.err == nil) {
			t.Errorf("error of %q: got %v with exit class %d, want an error exactly when the class is not 0", args, got.err, got.class)
		}
		if got.class == exit.Usage && !strings.HasPrefix(got.stderr, "Error: ") {
			t.Errorf("standard error of %q: got %q, want the error", args, got.stderr)
		}
		if strings.HasPrefix(got.stdout, "{") {
			doc := decode(t, got.stdout)
			if doc["exit_class"] != float64(got.class) {
				t.Errorf("exit_class of %q: got %v, want the exit class %d", args, doc["exit_class"], got.class)
			}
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
	return structured(err).Code
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal(%v): got error %v, want none", value, err)
	}
	return string(encoded)
}
