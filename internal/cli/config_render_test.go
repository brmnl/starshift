package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// template is a template file that reads two variables and gives a valid
// configuration.
const template = `version: 1
project: myapp
image: registry.example.com/myapp
servers:
  web-1: 192.0.2.10
services:
  web:
    port: 8080
    environment:
      REGION: {{ quote (env "REGION") }}
{{- range $name := split "," (envOr "FEATURES" "") }}
      FEATURE_{{ upper $name }}: "1"
{{- end }}
`

// Spec: CFG-042
// Spec: CFG-019
// Spec: CFG-020
// Spec: CFG-021
// Spec: CFG-022
// Spec: CLI-008
func TestConfigRender(t *testing.T) {
	plain := "version: 1\r\n# ä \x01\na: ${NOT_SET}\n\"unterminated"
	rendered := "version: 1\nproject: myapp\nimage: registry.example.com/myapp\nservers:\n  web-1: 192.0.2.10\nservices:\n  web:\n    port: 8080\n    environment:\n" +
		"      REGION: \"eu\"\n      FEATURE_SEARCH: \"1\"\n      FEATURE_EXPORT: \"1\"\n"
	set := map[string]string{"REGION": "eu", "FEATURES": "search,export"}
	tests := []struct {
		name       string
		files      map[string]string
		env        map[string]string
		args       []string
		wantClass  exit.Class
		wantCode   string
		wantStdout string
		wantStderr []string
	}{
		{name: "template", files: map[string]string{"starshift.yaml.tmpl": template}, env: set, wantStdout: rendered},
		{name: "plain_file", files: map[string]string{"starshift.yaml": plain}, wantStdout: plain},
		{name: "empty_file", files: map[string]string{"starshift.yaml": ""}, args: []string{"--line-numbers"}},
		{
			name: "line_numbers", files: map[string]string{"starshift.yaml.tmpl": "{{ range list 1 2 3 4 5 6 7 8 9 }}a: {{ . }}\n{{ end }}b\r\n\u2028c"}, args: []string{"--line-numbers"},
			wantStdout: " 1  a: 1\n 2  a: 2\n 3  a: 3\n 4  a: 4\n 5  a: 5\n 6  a: 6\n 7  a: 7\n 8  a: 8\n 9  a: 9\n10  b\r\n11  \u202812  c",
		},
		{name: "output_that_is_not_valid", files: map[string]string{"starshift.yaml.tmpl": "unknown: {{ \"1\" }}\n"}, wantStdout: "unknown: 1\n"},
		{name: "text_output", files: map[string]string{"starshift.yaml": plain}, args: []string{"--output", "text"}, wantStdout: plain},
		{name: "variable_for_the_form_of_the_result", files: map[string]string{"starshift.yaml": plain}, env: map[string]string{"STARSHIFT_OUTPUT": "json"}, wantStdout: plain},
		{
			name: "json_output", files: map[string]string{"starshift.yaml": plain}, args: []string{"--output", "json"},
			wantClass: exit.Usage, wantCode: "usage.option_not_applicable", wantStderr: []string{"--output json does not apply to config render"},
		},
		{
			name: "environment", files: map[string]string{"starshift.yaml": plain}, args: []string{"--environment", "staging"},
			wantClass: exit.Usage, wantCode: "usage.option_not_applicable",
		},
		{
			name: "variable_that_is_not_set", files: map[string]string{"starshift.yaml.tmpl": template}, env: map[string]string{"STARSHIFT_OUTPUT": "json"},
			wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", wantStderr: []string{"starshift.yaml.tmpl:10:25: error: the variable REGION is not set", "the template cannot be rendered"},
		},
		{
			name: "function_that_is_not_permitted", files: map[string]string{"starshift.yaml.tmpl": "a: 1\n{{ exec \"id\" }}\n"},
			wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", wantStderr: []string{`starshift.yaml.tmpl:2: error: function "exec" not defined`},
		},
		{
			name: "output_above_the_limit", files: map[string]string{"starshift.yaml.tmpl": `{{ printf "%01048577d" 0 }}`},
			wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", wantStderr: []string{"limit of 1 MiB"},
		},
		{
			name: "plain_file_above_the_limit", files: map[string]string{"starshift.yaml": strings.Repeat("a", 1<<20+1)},
			wantClass: exit.InvalidConfiguration, wantCode: "config.invalid", wantStderr: []string{"limit on the size of a configuration file is 1 MiB", "the file exceeds the limit"},
		},
		{name: "no_file", wantClass: exit.InvalidConfiguration, wantCode: "config.not_found"},
		{name: "empty_path", files: map[string]string{"starshift.yaml": plain}, args: []string{"--config="}, wantClass: exit.InvalidConfiguration, wantCode: "config.not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, tt.files)
			args := append([]string{"config", "render"}, tt.args...)
			got := run(t, tt.env, args...)
			if got.class != tt.wantClass || codeOf(got.err) != tt.wantCode {
				t.Errorf("exit class and code: got %d and %q, want %d and %q\n%s", got.class, codeOf(got.err), tt.wantClass, tt.wantCode, got.stderr)
			}
			// A JSON document on standard output reports the error of a
			// typed --output json, which is no payload.
			if tt.name != "json_output" && got.stdout != tt.wantStdout {
				t.Errorf("standard output:\n got %q\nwant %q", got.stdout, tt.wantStdout)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if again := run(t, tt.env, args...); !same(again, got) {
				t.Errorf("second run: got %+v, want the same as the first, %+v", again, got)
			}
		})
	}
}

// The rendered output is treated as the content of a plain file, and its
// diagnostics name the place in the output and no value.
//
// Spec: CFG-019
// Spec: CFG-022
// Spec: CFG-035
func TestTemplate_RenderedOutputThatIsNotValid(t *testing.T) {
	// The health check stands on line 30 of the output.
	text := template + strings.Repeat("\n", 30-13) + "    health:\n      interval: {{ printf \"%d\" 300 }}\n"
	enter(t, map[string]string{"starshift.yaml.tmpl": strings.Replace(text, "{{ quote (env \"REGION\") }}", "eu", 1)})
	for _, args := range [][]string{{"config", "validate"}, {"config", "show"}, {"status"}, {"deploy", "--version", "v1", "--dry-run", "--offline"}} {
		got := run(t, map[string]string{"FEATURES": "a,b"}, args...)
		if got.class != exit.InvalidConfiguration || got.stdout != "" {
			t.Errorf("starshift %s: got the class %d and the output %q, want 3 and none", strings.Join(args, " "), got.class, got.stdout)
		}
		first, _, _ := strings.Cut(got.stderr, "\n")
		if !strings.HasPrefix(first, "starshift.yaml.tmpl (rendered):31:17: error: services.web.health.interval: ") || strings.Contains(first, "300") {
			t.Errorf("first diagnostic of starshift %s: got %q, want its place in the rendered output, the key path and no value", strings.Join(args, " "), first)
		}
	}
	lines := strings.Split(run(t, map[string]string{"FEATURES": "a,b"}, "config", "render", "--line-numbers").stdout, "\n")
	if len(lines) < 31 || lines[30] != "31        interval: 300" {
		t.Errorf("line 31 of config render --line-numbers: got %q, want the line that the diagnostic names", lines)
	}
}

// Spec: CFG-022
// Spec: CFG-045
// Spec: SCT-027
func TestTemplate_ValuesOfVariablesAreNotShown(t *testing.T) {
	const token = "tok-9f3a71c2" //nolint:gosec // This is a made-up value that the test looks for.
	// A value with white space around it is removed also where the message
	// holds it without.
	set := map[string]string{"API_TOKEN": token, "PADDED": "  padded-value \n", "DSN": "postgres-main"}
	templates := map[string]string{
		"message_of_required":            strings.Repeat("\n", 6) + `{{ required (env "API_TOKEN") "" }}`,
		"trimmed_value":                  `{{ required (trim (env "PADDED")) "" }}`,
		"error_of_the_template_language": `{{ range (index (list (env "API_TOKEN")) 0) }}{{ end }}{{ env "API_TOKEN" | index (list 1) }}`,
		"value_of_a_key":                 template + "    platform: {{ envOr \"DSN\" \"\" }}\nservers_of: {{ env \"API_TOKEN\" }}\n",
		"syntax_error_of_the_output":     `a: "{{ env "API_TOKEN" }}` + "\nb: *{{ env \"API_TOKEN\" }}\n",
		"value_of_an_alias":              template + "aliases:\n  ship: deploy --yes --version {{ env \"API_TOKEN\" }}\n  web: {{ env \"DSN\" }}\n",
	}
	set["REGION"] = "eu"
	for name, text := range templates {
		t.Run(name, func(t *testing.T) {
			enter(t, map[string]string{"starshift.yaml.tmpl": text})
			for _, args := range [][]string{{"config", "validate", "-vv"}, {"config", "validate", "--output", "json"}, {"config", "show"}, {"doctor", "--output", "json"}, {"status", "--output", "json"}, {"ship"}, {"--help"}} {
				got := run(t, set, args...)
				if args[0] != "--help" && args[0] != "ship" && got.class != exit.InvalidConfiguration && got.class != exit.ProblemsFound {
					t.Errorf("starshift %s: got the class %d, want 3, or 7 for doctor", strings.Join(args, " "), got.class)
				}
				for _, value := range []string{token, "padded-value", "postgres-main"} {
					// The value of an alias that is not sensitive is listed in
					// the help.
					if strings.Contains(got.stdout+got.stderr, value) && (args[0] != "--help" || value == token) {
						t.Errorf("output of starshift %s:\n got %q and %q\nwant neither to contain %q", strings.Join(args, " "), got.stdout, got.stderr, value)
					}
				}
			}
		})
	}
}

// Spec: CFG-045
// Spec: CFG-042
func TestTemplate_ConfigShowRedactsSensitiveValues(t *testing.T) {
	text := template + "      UPSTREAM_AUTH: {{ quote (env \"API_TOKEN\") }}\n      HEADER: 'Bearer {{ env \"API_TOKEN\" }}'\n      SHORT: {{ quote (env \"SHORT_TOKEN\") }}\n"
	enter(t, map[string]string{"starshift.yaml.tmpl": text})
	set := map[string]string{"REGION": "eu-west", "API_TOKEN": "tok-9f3a71c2", "SHORT_TOKEN": "abc"} //nolint:gosec // These are made-up values that the test looks for.
	for _, args := range [][]string{{"config", "show"}, {"config", "show", "--output", "json"}, {"config", "show", "services.web.environment"}} {
		got := run(t, set, args...)
		if got.class != exit.Success || strings.Contains(got.stdout+got.stderr, "tok-9f3a71c2") || strings.Count(got.stdout, "[redacted]") != 2 || !strings.Contains(got.stdout, "eu-west") || !strings.Contains(got.stdout, "abc") {
			t.Errorf("starshift %s: got the class %d and %q, want the two values that hold the token redacted and the others shown", strings.Join(args, " "), got.class, got.stdout)
		}
	}
	if got := run(t, set, "config", "render"); !strings.Contains(got.stdout, `UPSTREAM_AUTH: "tok-9f3a71c2"`) {
		t.Errorf("starshift config render: got %q, want the value unchanged", got.stdout)
	}
}

// Spec: CFG-030
// Spec: CFG-045
// Spec: CLI-002
// Spec: HKS-026
func TestTemplate_Aliases(t *testing.T) {
	text := template + "aliases:\n  v: version {{ envOr \"FORM\" \"--short\" }}\n  show: config show {{ env \"API_TOKEN\" }}\n"
	enter(t, map[string]string{"starshift.yaml.tmpl": text, "broken.yaml.tmpl": "a: 1\n{{ if }}\n"})
	set := map[string]string{"REGION": "eu", "API_TOKEN": "tok-9f3a71c2"} //nolint:gosec // These are made-up values that the test looks for.
	if got := run(t, set, "v"); got.class != exit.Success || got.stderr != "starshift version --short\n" {
		t.Errorf("starshift v: got the class %d and the error output %q, want 0 and the expanded command line", got.class, got.stderr)
	}
	if got := run(t, set, "show"); !strings.HasPrefix(got.stderr, "starshift config show [redacted]\n") {
		t.Errorf("starshift show: got the error output %q, want the expanded command line without the token", got.stderr)
	}
	got := run(t, set, "--help")
	if !strings.Contains(got.stdout, "\n  v     version --short\n  show  [redacted]\n") || strings.Contains(got.stdout, "tok-9f3a71c2") || got.stderr != "" {
		t.Errorf("starshift --help: got %q and %q, want the rendered aliases without the token", got.stdout, got.stderr)
	}
	// A template that cannot be rendered ends the lookup of an alias and
	// leaves the help without the aliases.
	if got := run(t, set, "v", "--config", "broken.yaml.tmpl"); got.class != exit.InvalidConfiguration || !strings.Contains(got.stderr, "broken.yaml.tmpl:2: error: ") {
		t.Errorf("starshift v with a template that is not valid: got the class %d and %q, want 3 and the line of the template", got.class, got.stderr)
	}
	if got := run(t, set, "--help", "--config", "broken.yaml.tmpl"); got.class != exit.Success || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stderr, "broken.yaml.tmpl:2") {
		t.Errorf("starshift --help with a template that is not valid: got the class %d and %q, want 0 and one line with the reason", got.class, got.stderr)
	}
}

// Two candidates are an error for every command that needs the
// configuration, also where one of them is a template file, and a file
// that is not a regular file of its directory is never read.
//
// Spec: CFG-002
// Spec: CFG-003
func TestConfigurationFile_IsNotReadByDeploy(t *testing.T) {
	dir := enter(t, map[string]string{
		"both/starshift.yaml": validConfiguration, "both/starshift.yaml.tmpl": validConfiguration,
		"shared/app.yaml": validConfiguration, "project/real.yaml": validConfiguration,
	})
	if err := os.Symlink("../shared/app.yaml", filepath.Join(dir, "project", "outside.yaml")); err != nil {
		t.Fatalf("create a symbolic link: got error %v, want none", err)
	}
	if err := os.Symlink("real.yaml", filepath.Join(dir, "project", "inside.yaml")); err != nil {
		t.Fatalf("create a symbolic link: got error %v, want none", err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "project", "pipe.yaml"), 0o600); err != nil {
		t.Fatalf("create a named pipe: got error %v, want none", err)
	}
	deploy := []string{"deploy", "--version", "v1", "--dry-run", "--offline"}
	tests := []struct {
		name      string
		directory string
		options   []string
		wantClass exit.Class
		wantCode  string
		want      string
	}{
		{name: "plain_file_and_template_file", directory: "both", wantClass: exit.InvalidConfiguration, wantCode: "config.ambiguous", want: "starshift.yaml and starshift.yaml.tmpl"},
		{name: "link_out_of_the_directory", directory: "project", options: []string{"--config", "outside.yaml"}, wantClass: exit.InvalidConfiguration, wantCode: "config.unreadable", want: "outside.yaml"},
		{name: "named_pipe", directory: "project", options: []string{"--config", "pipe.yaml"}, wantClass: exit.InvalidConfiguration, wantCode: "config.unreadable", want: "pipe.yaml"},
		{name: "link_in_the_directory", directory: "project", options: []string{"--config", "inside.yaml"}, wantClass: exit.Success},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(filepath.Join(dir, tt.directory))
			got := run(t, nil, slices.Concat(deploy, tt.options)...)
			if got.class != tt.wantClass || codeOf(got.err) != tt.wantCode || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("starshift deploy: got the class %d, the code %q and %q, want %d, %q and %q", got.class, codeOf(got.err), got.stderr, tt.wantClass, tt.wantCode, tt.want)
			}
		})
	}
}

// Spec: CFG-045
func TestDiagnostics_LiteralTextThatEqualsAValue(t *testing.T) {
	text := "version: 1\nproject: myapp\nimage: registry.example.com/myapp\nservers:\n  web-1: 192.0.2.10\nservices:\n  web:\n    needs: [eu-west]\n" +
		"    environment:\n      REGION: ${REGION}\n      API_TOKEN: ${TOKEN:?set TOKEN in the environment}\n"
	enter(t, map[string]string{"starshift.yaml": text})
	got := run(t, map[string]string{"REGION": "eu-west"}, "config", "validate")
	for _, want := range []string{"services.web.needs[0]: the entry [redacted] names no service", "services.web.environment.API_TOKEN: the variable TOKEN is not set: set TOKEN in the environment"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
		}
	}
	if strings.Contains(got.stderr, "eu-west") {
		t.Errorf("standard error: got %q, want it without the value of REGION", got.stderr)
	}
}

// Help is printed without a configuration, whatever else the command line
// and the environment hold.
//
// Spec: CLI-002
func TestHelp_TakesPrecedence(t *testing.T) {
	overview := run(t, nil, "--help").stdout
	enter(t, map[string]string{"template/starshift.yaml.tmpl": template, "empty/README": "no configuration\n"})
	t.Run("template_with_a_variable_that_is_not_set", func(t *testing.T) {
		t.Chdir("template")
		got := run(t, nil, "--help")
		if got.class != exit.Success || got.stdout != overview || strings.Count(got.stderr, "\n") != 1 || !strings.Contains(got.stderr, "the variable REGION is not set") {
			t.Errorf("starshift --help: got the class %d, the output %q and %q, want 0, the overview and one line with the reason", got.class, got.stdout, got.stderr)
		}
	})
	t.Chdir("empty")
	invalid := map[string]string{"STARSHIFT_OUTPUT": "xml"}
	tests := []struct {
		name string
		env  map[string]string
		args []string
		want []string
	}{
		{name: "help_of_deploy", args: []string{"deploy", "--help"}, want: []string{"Usage:\n  starshift deploy ", "Examples:\n  starshift deploy"}},
		{name: "help_of_remove", args: []string{"remove", "--yes", "--help"}, want: []string{"Usage:\n  starshift remove "}},
		{name: "unknown_word", args: []string{"frobnicate", "--help"}, want: []string{overview}},
		{name: "subcommands", args: []string{"config", "--help"}, want: []string{"\n  validate", "\n  show", "\n  render"}},
		{name: "invalid_variable", env: invalid, args: []string{"--help"}, want: []string{overview}},
		{name: "invalid_variable_and_a_command", env: invalid, args: []string{"version", "--help"}, want: []string{"Usage:\n  starshift version "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, tt.env, tt.args...)
			if got.class != exit.Success || got.stderr != "" {
				t.Errorf("starshift %s: got the class %d and the error output %q, want 0 and none", strings.Join(tt.args, " "), got.class, got.stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("starshift %s: got %q, want it to contain %q", strings.Join(tt.args, " "), got.stdout, want)
				}
			}
		})
	}
	for _, line := range []string{"  config validate  ", "  config show      ", "  config render    "} {
		if !strings.Contains(overview, line) {
			t.Errorf("overview: got %q, want the line %q", overview, line)
		}
	}
}
