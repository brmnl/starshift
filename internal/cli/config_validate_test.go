package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// twoEnvironments is a valid configuration with the environments staging
// and production.
const twoEnvironments = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    port: 8080
environments:
  staging:
    services:
      web:
        environment:
          LOG_LEVEL: debug
  production:
    services:
      web:
        environment:
          LOG_LEVEL: warn
`

// productionVariable is a valid configuration in which only the entry of
// production refers to a variable, on line 16.
const productionVariable = `version: 1
project: myapp
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    port: 8080
environments:
  staging: {}
  production:
    services:
      web:
        environment:
          PUBLIC_URL: "https://${PROD_DOMAIN}/"
`

// syntaxError is a text with a YAML syntax error on line 8 and an unknown
// key on line 20.
const syntaxError = `version: 1
project: myapp
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    command: bin/server: --port
    port: 8080












unknown_key: 1
`

// minimalConfiguration is the smallest valid configuration: the format
// version, the project, one server and one service that sets no key.
const minimalConfiguration = `version: 1
project: myapp
servers:
  web-1:
    host: 192.0.2.10
services:
  web: {}
`

// configCase is one run of a command of the configuration in a directory
// with files.
type configCase struct {
	name  string
	files map[string]string
	// in is the directory below that of the files in which the command
	// runs. It is empty for the directory of the files itself.
	in   string
	args []string
	env  map[string]string
	// wantClass is the exit class.
	wantClass exit.Class
	// wantCode is the code of the error, or empty for a run without one.
	wantCode string
	// wantStdout and wantStderr hold parts of the standard streams.
	wantStdout []string
	wantStderr []string
	// notWanted holds texts that neither stream holds.
	notWanted []string
}

// run runs the case and checks what it states. It returns the result and
// the directory of the run.
func (c configCase) run(t *testing.T) (result, string) {
	t.Helper()
	dir := enter(t, c.files)
	if c.in != "" {
		// An absolute path keeps PWD in the form of the directory of the
		// test: after a relative one it would hold the path with every
		// link resolved, which on macOS begins with /private (F-1251).
		t.Chdir(filepath.Join(dir, c.in))
	}
	got := run(t, c.env, c.args...)
	if got.class != c.wantClass {
		t.Errorf("exit class: got %d, want %d", got.class, c.wantClass)
	}
	if code := codeOf(got.err); code != c.wantCode {
		t.Errorf("error code: got %q, want %q", code, c.wantCode)
	}
	for _, want := range c.wantStdout {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
		}
	}
	for _, want := range c.wantStderr {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
		}
	}
	for _, text := range c.notWanted {
		if strings.Contains(got.stdout, text) || strings.Contains(got.stderr, text) {
			t.Errorf("output:\n got %q and %q\nwant neither to contain %q", got.stdout, got.stderr, text)
		}
	}
	return got, dir
}

// Spec: CFG-041
// Spec: CFG-033
// Spec: CLI-023
func TestConfigValidate(t *testing.T) {
	golden := goldenFolder(t, "config-validate")
	sensitive := strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    environment:\n      DATABASE: \"${DB_PASSWORD}\"\n", 1)
	tests := []configCase{
		{
			// Case CFG-041-1.
			name:       "valid_file_with_two_environments",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: staging, production)\n"},
		},
		{
			name:       "valid_file_without_environments",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: default)\n"},
		},
		{
			// Case CFG-041-2, without an option.
			name:      "variable_of_production_is_not_set",
			files:     map[string]string{"starshift.yaml": productionVariable},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:15:23: error: environments.production.services.web.environment.PUBLIC_URL: the variable PROD_DOMAIN is not set",
				"1 error, 0 warnings\n",
			},
		},
		{
			// Case CFG-041-2, with the other environment selected.
			name:       "variable_of_production_with_staging_selected",
			files:      map[string]string{"starshift.yaml": productionVariable},
			args:       []string{"config", "validate", "--environment", "staging"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: staging)\n"},
		},
		{
			// Case CFG-041-2, with references to unset variables allowed.
			name:       "variable_of_production_is_allowed_to_be_unset",
			files:      map[string]string{"starshift.yaml": productionVariable},
			args:       []string{"config", "validate", "--allow-unset"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: staging, production)\n"},
			wantStderr: []string{
				"starshift.yaml:15:23: warning: environments.production.services.web.environment.PUBLIC_URL: the variable PROD_DOMAIN is not set",
				"0 errors, 1 warning\n",
			},
		},
		{
			name:       "variable_of_production_is_set",
			files:      map[string]string{"starshift.yaml": productionVariable},
			args:       []string{"config", "validate"},
			env:        map[string]string{"PROD_DOMAIN": "shop.example.com"},
			wantStdout: []string{"environments: staging, production)\n"},
			notWanted:  []string{"shop.example.com"},
		},
		{
			// Case CFG-041-3 and the first half of case CLI-023-3.
			name:       "json_and_two_errors",
			files:      map[string]string{"starshift.yaml": brokenConfiguration},
			args:       []string{"config", "validate", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStdout: []string{`"schema": "config-validate/v1"`, `"valid": false`, `"outcome": "invalid_configuration"`, `"exit_class": 3`},
		},
		{
			// Case CFG-041-4.
			name:       "json_and_a_syntax_error",
			files:      map[string]string{"starshift.yaml": syntaxError},
			args:       []string{"config", "validate", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStdout: []string{`"schema": "config-validate/v1"`, `"valid": false`, `"project": null`, `"environments": []`, `"line": 8`},
			notWanted:  []string{"unknown_key"},
		},
		{
			name:       "json_and_a_valid_file",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate", "--output", "json"},
			wantStdout: []string{`"schema": "config-validate/v1"`, `"valid": true`, `"project": "myapp"`, `"environment": null`, `"diagnostics": []`},
		},
		{
			name:       "json_and_one_environment",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate", "--environment", "production", "--output", "json"},
			wantStdout: []string{`"valid": true`, `"environment": "production"`},
		},
		{
			// A warning does not change the exit class.
			name:       "warning",
			files:      map[string]string{"starshift.yaml": sensitive},
			args:       []string{"config", "validate"},
			env:        map[string]string{"DB_PASSWORD": "correct-horse"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: default)\n"},
			wantStderr: []string{"starshift.yaml:9:17: warning: services.web.environment.DATABASE: the variable DB_PASSWORD has a sensitive name", "0 errors, 1 warning\n"},
			notWanted:  []string{"correct-horse"},
		},
		{
			// The mechanism of case CFG-033-2: a warning with --strict.
			name:       "warning_with_strict",
			files:      map[string]string{"starshift.yaml": sensitive},
			args:       []string{"config", "validate", "--strict"},
			env:        map[string]string{"DB_PASSWORD": "correct-horse"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"0 errors, 1 warning\n", "--strict treats a warning as an error"},
			notWanted:  []string{"correct-horse", "Configuration valid"},
		},
		{
			name:       "warning_with_strict_and_json",
			files:      map[string]string{"starshift.yaml": sensitive},
			args:       []string{"config", "validate", "--strict", "--output", "json"},
			env:        map[string]string{"DB_PASSWORD": "correct-horse"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStdout: []string{`"valid": false`, `"severity": "warning"`, `"exit_class": 3`},
			notWanted:  []string{"correct-horse"},
		},
		{
			name:       "strict_without_a_warning",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--strict"},
			wantStdout: []string{"Configuration valid: starshift.yaml"},
		},
		{
			name:       "environment_that_is_not_declared",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate", "--environment", "qa"},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStderr: []string{`the environment "qa" is not declared: the configuration declares staging and production`, "Usage: starshift config validate"},
		},
		{
			name:       "environment_with_an_empty_name",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate", "--environment", ""},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStderr: []string{`the environment "" is not declared`},
		},
		{
			name:       "environment_of_a_file_without_environments",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--environment", "staging"},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStderr: []string{"only default is accepted"},
		},
		{
			name:       "default_of_a_file_without_environments",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--environment", "default"},
			wantStdout: []string{"environments: default)\n"},
		},
		{
			name:       "json_and_an_environment_that_is_not_declared",
			files:      map[string]string{"starshift.yaml": twoEnvironments},
			args:       []string{"config", "validate", "--environment", "qa", "--output", "json"},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStdout: []string{`"schema": "error/v1"`, `"outcome": "usage_error"`},
		},
		{
			// An invalid file ends the command before the name of the
			// environment is checked.
			name:       "invalid_file_and_an_environment_that_is_not_declared",
			files:      map[string]string{"starshift.yaml": brokenConfiguration},
			args:       []string{"config", "validate", "--environment", "qa"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"2 errors, 0 warnings\n"},
		},
		{
			name:       "format_version_that_is_not_supported",
			files:      map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.unsupported_version",
			wantStderr: []string{"starshift.yaml:1:10: error: version:", "1 error, 0 warnings\n", "(config.unsupported_version)"},
		},
		{
			name:       "json_and_a_format_version_that_is_not_supported",
			files:      map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"},
			args:       []string{"config", "validate", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.unsupported_version",
			wantStdout: []string{`"schema": "config-validate/v1"`, `"code": "config.unsupported_version"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, dir := tt.run(t)
			golden.check(t, tt.name+".golden", transcript(dir, tt.args, got))
			if tt.wantClass == exit.Success && got.err != nil {
				t.Errorf("error: got %v, want none", got.err)
			}
		})
	}
}

// Spec: CFG-041
// Spec: CLI-023
func TestConfigValidate_Document(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": brokenConfiguration})
	got := run(t, nil, "config", "validate", "--output", "json")
	doc := decode(t, got.stdout)
	tests := []struct {
		member string
		want   any
	}{
		{member: "schema", want: "config-validate/v1"},
		{member: "tool_version", want: "1.4.2"},
		{member: "command", want: "config validate"},
		// The file is validated as far as its structure is valid, so the
		// project and the one environment are known.
		{member: "project", want: "myapp"},
		{member: "environment", want: "default"},
		{member: "operation", want: nil},
		{member: "started_at", want: "2026-12-29T10:15:02Z"},
		{member: "finished_at", want: "2026-12-29T10:15:03Z"},
		{member: "duration_ms", want: float64(1500)},
		{member: "outcome", want: "invalid_configuration"},
		{member: "exit_class", want: float64(3)},
		{member: "warnings", want: []any{}},
		{member: "log_file", want: nil},
		{member: "valid", want: false},
		{member: "file", want: "starshift.yaml"},
		{member: "template", want: false},
		{member: "environments", want: []any{"default"}},
		{member: "diagnostics", want: []any{
			map[string]any{
				"severity": "error", "code": "key.unknown", "file": "starshift.yaml", "line": 8, "column": 5,
				"path": "services.web.helth", "environment": nil, "message": "unknown key", "hint": `did you mean "health"?`,
			},
			map[string]any{
				"severity": "error", "code": "value.type", "file": "starshift.yaml", "line": 9, "column": 19,
				"path": "services.web.stop_timeout", "environment": nil,
				"message": "the value is no duration: the number 30 has no unit; write 30s, for example; required is a duration from 1s to 1h, in whole seconds",
				"hint":    nil,
			},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.member, func(t *testing.T) {
			value, present := doc[tt.member]
			if !present {
				t.Fatalf("member %s: got none, want it present", tt.member)
			}
			if gotJSON, wantJSON := mustJSON(t, value), mustJSON(t, tt.want); gotJSON != wantJSON {
				t.Errorf("member %s: got %s, want %s", tt.member, gotJSON, wantJSON)
			}
		})
	}
	t.Run("errors", func(t *testing.T) {
		errs, _ := doc["errors"].([]any)
		if len(errs) != 1 {
			t.Fatalf("errors: got %d entries, want the one error of the configuration", len(errs))
		}
		reported, _ := errs[0].(map[string]any)
		if reported["code"] != "config.invalid" || reported["class"] != float64(3) {
			t.Errorf("error: got the code %v and the class %v, want config.invalid and 3", reported["code"], reported["class"])
		}
	})
	if want := len(tests) + 1; len(doc) != want {
		t.Errorf("number of members: got %d, want %d", len(doc), want)
	}
	// The diagnostics on standard error hold the same content.
	for _, want := range []string{
		"starshift.yaml:8:5: error: services.web.helth: unknown key (did you mean \"health\"?)\n",
		"starshift.yaml:9:19: error: services.web.stop_timeout: the value is no duration",
		"2 errors, 0 warnings\n",
		"Error: the configuration file starshift.yaml is not valid (config.invalid)\n",
	} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
		}
	}
}

// Spec: CFG-001
// Spec: CFG-002
// Spec: CFG-003
// Spec: CFG-004
// Spec: CFG-041
// Spec: CLI-006
// Spec: CLI-010
// Spec: CLI-011
// Spec: CLI-023
func TestConfigValidate_ConfigurationFile(t *testing.T) {
	golden := goldenFolder(t, "config-validate-file")
	other := strings.Replace(minimalConfiguration, "project: myapp", "project: other", 1)
	tests := []configCase{
		{
			// Case CFG-001-1.
			name:       "candidate_in_the_working_directory",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp;"},
		},
		{
			name:       "candidate_with_the_short_extension",
			files:      map[string]string{"starshift.yml": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yml (project myapp;"},
		},
		{
			// Case CFG-041-5. The candidate of the parent directory is a
			// hint only.
			name:       "no_candidate",
			files:      map[string]string{"starshift.yaml": minimalConfiguration, "app/README": "no configuration here\n"},
			in:         "app",
			args:       []string{"config", "validate", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.not_found",
			wantStdout: []string{`"schema": "error/v1"`},
		},
		{
			// Case CFG-002-1 and case CLI-006-2.
			name:       "explicit_path",
			files:      map[string]string{"deploy/staging.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", "deploy/staging.yaml"},
			wantStdout: []string{"Configuration valid: deploy/staging.yaml (project myapp;"},
		},
		{
			name:       "explicit_path_before_the_command",
			files:      map[string]string{"deploy/app.yaml": minimalConfiguration, "starshift.yaml": other},
			args:       []string{"--config=deploy/app.yaml", "config", "validate"},
			wantStdout: []string{"Configuration valid: deploy/app.yaml (project myapp;"},
		},
		{
			// Case CFG-002-2.
			name:       "option_takes_precedence_over_the_variable",
			files:      map[string]string{"a.yaml": other, "b.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", "b.yaml"},
			env:        map[string]string{"STARSHIFT_CONFIG": "a.yaml"},
			wantStdout: []string{"Configuration valid: b.yaml (project myapp;"},
		},
		{
			name:       "variable",
			files:      map[string]string{"a.yaml": other, "starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			env:        map[string]string{"STARSHIFT_CONFIG": "a.yaml"},
			wantStdout: []string{"Configuration valid: a.yaml (project other;"},
		},
		{
			name:       "variable_named_with_verbose",
			files:      map[string]string{"a.yaml": other},
			args:       []string{"config", "validate", "--verbose"},
			env:        map[string]string{"STARSHIFT_CONFIG": "a.yaml"},
			wantStdout: []string{"Configuration valid: a.yaml (project other;"},
			wantStderr: []string{"The configuration file, a.yaml, is set by the environment variable STARSHIFT_CONFIG.\n"},
		},
		{
			name:       "option_with_verbose_names_no_variable",
			files:      map[string]string{"a.yaml": other, "b.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--verbose", "--config", "b.yaml"},
			env:        map[string]string{"STARSHIFT_CONFIG": "a.yaml"},
			wantStdout: []string{"Configuration valid: b.yaml (project myapp;"},
			notWanted:  []string{"STARSHIFT_CONFIG"},
		},
		{
			// Case CFG-002-3.
			name:       "explicit_path_that_does_not_exist",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", "missing.yaml"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.not_found",
			wantStderr: []string{"Error: the configuration file missing.yaml does not exist (config.not_found)\n"},
		},
		{
			name:       "explicit_path_that_is_a_directory",
			files:      map[string]string{"deploy/app.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", "deploy"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.unreadable",
			wantStderr: []string{"the path deploy of the configuration file is a directory"},
		},
		{
			name:       "variable_that_names_no_file",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			env:        map[string]string{"STARSHIFT_CONFIG": "missing.yaml"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.not_found",
			wantStderr: []string{"the configuration file missing.yaml does not exist"},
		},
		{
			// Case CFG-002-4 and the second half of case CLI-010-5.
			name:       "empty_variable",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			env:        map[string]string{"STARSHIFT_CONFIG": ""},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp;"},
		},
		{
			name:       "empty_path",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", ""},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.not_found",
			wantStderr: []string{"the path of the configuration file, given with --config, is empty"},
		},
		{
			// Case CFG-003-2.
			name:       "two_candidates",
			files:      map[string]string{"starshift.yaml": minimalConfiguration, "starshift.yml": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.ambiguous",
			wantStderr: []string{"the configuration file is ambiguous", "starshift.yaml and starshift.yml"},
		},
		{
			// Case CFG-041-6 and case CLI-023-7.
			name:       "json_and_two_candidates",
			files:      map[string]string{"starshift.yaml": minimalConfiguration, "starshift.yml": minimalConfiguration},
			args:       []string{"config", "validate", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.ambiguous",
			wantStdout: []string{`"schema": "error/v1"`, `"outcome": "invalid_configuration"`, `"exit_class": 3`, "starshift.yaml and starshift.yml"},
		},
		{
			// Case CFG-003-3.
			name:       "two_candidates_and_an_explicit_path",
			files:      map[string]string{"starshift.yaml": other, "starshift.yml": minimalConfiguration},
			args:       []string{"config", "validate", "--config", "starshift.yml"},
			wantStdout: []string{"Configuration valid: starshift.yml (project myapp;"},
		},
		{
			name:       "template_file",
			files:      map[string]string{"starshift.yaml.tmpl": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.unreadable",
			wantStderr: []string{"starshift.yaml.tmpl is a template file"},
		},
		{
			// Case CFG-004-1: nothing is said about the folder of
			// starshift.
			name:       "project_without_the_folder_of_starshift",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate", "-vv"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp;"},
			notWanted:  []string{".starshift"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, dir := tt.run(t)
			golden.check(t, tt.name+".golden", transcript(dir, tt.args, got))
		})
	}
}

// Spec: CFG-001
// Spec: CFG-004
// Spec: CFG-041
func TestConfigValidate_NoCandidate(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		// in is the directory below that of the files in which the command
		// runs.
		in       string
		wantHint string
	}{
		{name: "empty_directory", files: map[string]string{"app/README": "no configuration here\n"}, in: "app"},
		{
			// Case CFG-004-2.
			name:  "configuration_in_the_folder_of_starshift",
			files: map[string]string{"app/.starshift/starshift.yaml": minimalConfiguration}, in: "app",
		},
		{
			name:     "candidate_in_the_parent_directory",
			files:    map[string]string{"starshift.yml": minimalConfiguration, "app/README": "no configuration here\n"},
			in:       "app",
			wantHint: "starshift.yml, which was not used",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := enter(t, tt.files)
			// An absolute path keeps PWD in the form of dir (F-1251).
			t.Chdir(filepath.Join(dir, tt.in))
			for _, form := range []string{"text", "json"} {
				got := run(t, nil, "config", "validate", "--output", form)
				if got.class != exit.InvalidConfiguration || codeOf(got.err) != "config.not_found" {
					t.Errorf("result with %s output: got the exit class %d and the code %q, want 3 and config.not_found", form, got.class, codeOf(got.err))
				}
				wants := []string{
					"no configuration file was found in " + dir,
					"starshift.yaml, starshift.yml, starshift.yaml.tmpl and starshift.yml.tmpl",
				}
				if tt.wantHint != "" {
					wants = append(wants, "a parent directory holds "+dir, tt.wantHint)
				}
				for _, want := range wants {
					if !strings.Contains(got.stderr, want) {
						t.Errorf("standard error with %s output:\n got %q\nwant it to contain %q", form, got.stderr, want)
					}
				}
				if form == "json" {
					if doc := decode(t, got.stdout); doc["schema"] != "error/v1" || doc["exit_class"] != float64(3) {
						t.Errorf("document: got the schema %v and the exit class %v, want error/v1 and 3", doc["schema"], doc["exit_class"])
					}
				} else if got.stdout != "" {
					t.Errorf("standard output: got %q, want it empty", got.stdout)
				}
			}
		})
	}
}

// threeProblems returns a configuration with an unknown key on line 14, a
// duration without a unit on line 22 and a reference to a secret that is
// not declared on line 40.
func threeProblems() string {
	var b strings.Builder
	b.WriteString("version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\n" +
		"servers:\n  web-1:\n    host: 192.0.2.10\n" +
		"secrets:\n  db_password:\n    environment: DB_PASSWORD_SOURCE\n" +
		"services:\n  web:\n    port: 8080\n    command: [bin/server]\n" +
		"    helth: {}\n" +
		"    environment:\n      LOG_LEVEL: info\n      A: \"1\"\n      B: \"2\"\n      C: \"3\"\n      D: \"4\"\n" +
		"      DATABASE: { secret: db_password }\n" +
		"    stop_timeout: 30\n" +
		"  worker:\n    command: [bin/worker]\n    environment:\n")
	for i := range 14 {
		fmt.Fprintf(&b, "      VALUE_%02d: \"%d\"\n", i+1, i+1)
	}
	b.WriteString("      API_KEY: { secret: api_key }\n")
	return b.String()
}

// manyUnknownKeys returns a configuration with the given number of unknown
// keys of the service web.
func manyUnknownKeys(number int) string {
	var b strings.Builder
	b.WriteString(minimalConfiguration[:strings.LastIndex(minimalConfiguration, "  web: {}")])
	b.WriteString("  web:\n")
	for i := range number {
		fmt.Fprintf(&b, "    unknown_%03d: 1\n", i+1)
	}
	return b.String()
}

// Spec: CFG-005
// Spec: CFG-011
// Spec: CFG-015
// Spec: CFG-016
// Spec: CFG-017
// Spec: CFG-018
// Spec: CFG-031
// Spec: CFG-034
// Spec: CFG-047
func TestConfigValidate_Diagnostics(t *testing.T) {
	golden := goldenFolder(t, "config-validate-diagnostics")
	environment := func(lines ...string) string {
		text := strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    environment:\n", 1)
		for _, line := range lines {
			text += "      " + line + "\n"
		}
		return text
	}
	withoutServers := "version: 1\nproject: myapp\nservices:\n  web: {}\n"
	serversByEnvironment := withoutServers + "environments:\n" +
		"  staging:\n    servers:\n      web-1:\n        host: 192.0.2.10\n" +
		"  production:\n    servers:\n      web-2:\n        host: 192.0.2.11\n"
	compose := "name: shop\nservices:\n  web:\n    image: example/web\n    ports: [\"80:80\"]\nnetworks:\n  front: {}\nvolumes:\n  data: {}\n"
	tests := []configCase{
		{
			// Case CFG-015-1.
			name:       "minimal_configuration",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: default)\n"},
		},
		{
			// Case CFG-005-1.
			name: "duplicate_key",
			files: map[string]string{"starshift.yaml": "version: 1\nproject: myapp\nservers:\n  web-1:\n    host: 192.0.2.10\n" +
				"services:\n  web: {}\nimage: example/web\nproject: other\n"},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"starshift.yaml:9:1: error: project:", "line 2"},
		},
		{
			// Case CFG-011-2.
			name: "no_format_version_and_an_unknown_key",
			files: map[string]string{"starshift.yaml": "project: myapp\nservers:\n  web-1:\n    host: 192.0.2.10\n" +
				"servces:\n  web: {}\nservices:\n  web: {}\n"},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{": error: version: ", `starshift.yaml:5:1: error: servces: unknown key (did you mean "services"?)`, "2 errors, 0 warnings\n"},
		},
		{
			// Case CFG-031-1.
			name:      "two_unknown_keys_with_suggestions",
			files:     map[string]string{"starshift.yaml": strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    helth: {}\n    comand: [bin/server]\n", 1)},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				`starshift.yaml:8:5: error: services.web.helth: unknown key (did you mean "health"?)`,
				`starshift.yaml:9:5: error: services.web.comand: unknown key (did you mean "command"?)`,
			},
		},
		{
			// Case CFG-031-3.
			name:       "file_of_another_format",
			files:      map[string]string{"compose.yaml": compose},
			args:       []string{"config", "validate", "--config", "compose.yaml"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"compose.yaml:1:1: error: name: unknown key", ": error: version: ", ": error: project: ", "the documentation has a guide for the migration"},
		},
		{
			// Case CFG-015-3.
			name:       "no_server",
			files:      map[string]string{"starshift.yaml": withoutServers},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{": error: servers: ", "1 error, 0 warnings\n"},
		},
		{
			// Case CFG-031-4.
			name:       "servers_in_every_environment",
			files:      map[string]string{"starshift.yaml": serversByEnvironment},
			args:       []string{"config", "validate"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: staging, production)\n"},
		},
		{
			// Case CFG-031-5: the third environment has no server.
			name:      "servers_in_all_environments_but_one",
			files:     map[string]string{"starshift.yaml": serversByEnvironment + "  qa: {}\n"},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:1:1: error: servers: the required key is missing: the inventory holds no server; this concerns the effective configuration of the environment qa\n",
				"1 error, 0 warnings\n",
			},
		},
		{
			// Case CFG-031-5: the static validation of another environment
			// passes.
			name:       "servers_in_the_selected_environment",
			files:      map[string]string{"starshift.yaml": serversByEnvironment + "  qa: {}\n"},
			args:       []string{"config", "validate", "--environment", "staging"},
			wantStdout: []string{"Configuration valid: starshift.yaml (project myapp; environments: staging)\n"},
		},
		{
			// Case CFG-034-1: a problem of the structure, a problem of a
			// value and a problem between keys are reported in one run, in
			// the order of the file.
			name:      "problems_of_every_kind_in_one_run",
			files:     map[string]string{"starshift.yaml": threeProblems()},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:14:5: error: services.web.helth: unknown key",
				"starshift.yaml:22:19: error: services.web.stop_timeout: the value is no duration",
				"starshift.yaml:40:", "api_key",
				"3 errors, 0 warnings\n",
			},
		},
		{
			// Case CFG-047-1.
			name: "keys_that_are_not_in_the_index",
			files: map[string]string{"starshift.yaml": strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    replicas: 2\n", 1) +
				"networks:\n  front: {}\n"},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"starshift.yaml:8:5: error: services.web.replicas: unknown key", "starshift.yaml:9:1: error: networks: unknown key"},
		},
		{
			// Case CFG-034-2.
			name:       "syntax_error_is_reported_alone",
			files:      map[string]string{"starshift.yaml": syntaxError},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"starshift.yaml:8:", "1 error, 0 warnings\n"},
			notWanted:  []string{"unknown_key", "starshift.yaml:20"},
		},
		{
			// Case CFG-034-3.
			name:      "more_diagnostics_than_are_printed",
			files:     map[string]string{"starshift.yaml": manyUnknownKeys(250)},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"error: services.web.unknown_100: unknown key\n150 further diagnostics are not shown; the JSON output of \"starshift config validate\" holds all\n250 errors, 0 warnings\n",
			},
			notWanted: []string{"unknown_101"},
		},
		{
			name:       "one_diagnostic_more_than_is_printed",
			files:      map[string]string{"starshift.yaml": manyUnknownKeys(101)},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"1 further diagnostic is not shown;", "101 errors, 0 warnings\n"},
			notWanted:  []string{"unknown_101"},
		},
		{
			name:       "as_many_diagnostics_as_are_printed",
			files:      map[string]string{"starshift.yaml": manyUnknownKeys(100)},
			args:       []string{"config", "validate"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"error: services.web.unknown_100: unknown key\n100 errors, 0 warnings\n"},
			notWanted:  []string{"not shown"},
		},
		{
			// Case CFG-016-2.
			name:      "required_variable_with_a_message",
			files:     map[string]string{"starshift.yaml": environment(`PUBLIC_URL: "https://${APP_DOMAIN:?set APP_DOMAIN to the public host name}/"`)},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:9:19: error: services.web.environment.PUBLIC_URL: the variable APP_DOMAIN is not set: set APP_DOMAIN to the public host name\n",
			},
		},
		{
			// Case CFG-017-2.
			name:       "variable_whose_value_does_not_fit_the_type_of_its_key",
			files:      map[string]string{"starshift.yaml": strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    port: ${PORT}\n", 1)},
			args:       []string{"config", "validate"},
			env:        map[string]string{"PORT": "eighty"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"starshift.yaml:8:11: error: services.web.port: the value that the reference to the variable PORT gives is no integer"},
			notWanted:  []string{"eighty"},
		},
		{
			// Case CFG-018-1.
			name:      "two_variables_that_are_not_set",
			files:     map[string]string{"starshift.yaml": environment("FIRST: ${A}", "SECOND: ${B}")},
			args:      []string{"config", "validate"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:9:14: error: services.web.environment.FIRST: the variable A is not set",
				"starshift.yaml:10:15: error: services.web.environment.SECOND: the variable B is not set",
				"2 errors, 0 warnings\n",
			},
		},
		{
			// Case CFG-018-2.
			name:  "variable_with_a_sensitive_name",
			files: map[string]string{"starshift.yaml": environment("DATABASE: ${DB_PASSWORD}")},
			args:  []string{"config", "validate"},
			env:   map[string]string{"DB_PASSWORD": "correct-horse"},
			wantStderr: []string{
				"warning: services.web.environment.DATABASE: the variable DB_PASSWORD has a sensitive name",
				"declare a secret under secrets and refer to it",
			},
			wantStdout: []string{"Configuration valid: starshift.yaml"},
			notWanted:  []string{"correct-horse"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, dir := tt.run(t)
			golden.check(t, tt.name+".golden", transcript(dir, tt.args, got))
		})
	}
}

// Spec: CFG-045
func TestConfigValidate_RedactsTheValuesOfVariables(t *testing.T) {
	// The message of the second reference is written in the file and
	// holds, by chance, the value that the first reference reads.
	text := strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    environment:\n"+
		"      DATABASE: ${DATABASE_HOST}\n"+
		"      REPLICA: \"${REPLICA_HOST:?point REPLICA_HOST at db-staging-1, or at db1}\"\n"+
		"      SHORT: ${ZONE}\n", 1)
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		want    string
		notWant string
	}{
		{
			name:    "text",
			args:    []string{"config", "validate"},
			env:     map[string]string{"DATABASE_HOST": "db-staging-1", "ZONE": "db1"},
			want:    "the variable REPLICA_HOST is not set: point REPLICA_HOST at [redacted], or at db1\n",
			notWant: "db-staging-1",
		},
		{
			name:    "json",
			args:    []string{"config", "validate", "--output", "json"},
			env:     map[string]string{"DATABASE_HOST": "db-staging-1", "ZONE": "db1"},
			want:    "the variable REPLICA_HOST is not set: point REPLICA_HOST at [redacted], or at db1",
			notWant: "db-staging-1",
		},
		{
			// A value of fewer than 4 characters is not removed.
			name: "value_of_three_characters",
			args: []string{"config", "validate"},
			env:  map[string]string{"DATABASE_HOST": "db1", "ZONE": "db1"},
			want: "point REPLICA_HOST at db-staging-1, or at db1\n",
		},
		{
			name:    "longer_value_first",
			args:    []string{"config", "validate"},
			env:     map[string]string{"DATABASE_HOST": "db-staging", "ZONE": "db-staging-1"},
			want:    "point REPLICA_HOST at [redacted], or at db1\n",
			notWant: "db-staging",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, map[string]string{"starshift.yaml": text})
			got := run(t, tt.env, tt.args...)
			if got.class != exit.InvalidConfiguration {
				t.Errorf("exit class: got %d, want 3", got.class)
			}
			for _, stream := range []string{got.stdout, got.stderr} {
				if stream == "" {
					continue
				}
				if !strings.Contains(stream, tt.want) {
					t.Errorf("output:\n got %q\nwant it to contain %q", stream, tt.want)
				}
				if tt.notWant != "" && strings.Contains(stream, tt.notWant) {
					t.Errorf("output:\n got %q\nwant it not to contain %q", stream, tt.notWant)
				}
			}
		})
	}
}
