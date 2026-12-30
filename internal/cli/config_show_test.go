package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// shownConfiguration is a valid configuration that uses values of every
// type, anchors, variable references, secrets and names that are
// sensitive.
//
//nolint:gosec // The values are examples of the test; none is a credential that is in use.
const shownConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
x-worker: &worker
  command: ["bin/worker"]
  environment: {QUEUE: default}
build:
  args:
    RUBY_VERSION: 1.10
    NPM_TOKEN: abc123
servers:
  web-1: 192.0.2.10
  web-2:
    host: web2.example.com
    port: 2222
    groups: [web]
secrets:
  db_password:
    command: printf '%s' "${TOKEN}"
  api_key:
    environment: API_KEY_SOURCE
services:
  web:
    servers: [web-1]
    port: ${PORT}
    stop_timeout: 30s
    mem_limit: 512m
    enabled: true
    command: bin/server --port 8080
    environment:
      LOG_LEVEL: ${LOG_LEVEL:-info}
      REGION: ${REGION-eu}
      SHELL_TEXT: echo $HOME
      DOLLARS: a$$b
      PRICE: 5$ per unit
      API_TOKEN: abc123
      DATABASE_URL: postgres://app:s3cret@db.internal/app
      UPSTREAM_AUTH: ${API_TOKEN}
      DB_PASSWORD: { secret: db_password }
      MOTTO: "say \"hi\": now"
      LINES: ${LINES}
      CACHE: "on"
  mailer:
    <<: *worker
    servers: [web-2]
    environment: {QUEUE: mail}
    enabled: false
hooks:
  pre-deploy:
    - echo ${HOME} $$
    - name: notify
      run: scripts/notify.sh started
      timeout: 1m
aliases:
  tail: "logs --services ${SVC}"
`

// shownVariables returns the environment variables that the tests of
// config show set for shownConfiguration.
func shownVariables() map[string]string {
	return map[string]string{ //nolint:gosec // The map is the environment of a test; its values are examples, and none is a credential.
		"PORT":      "8080",
		"REGION":    "",
		"API_TOKEN": "tok-9f3a71c2",
		"LINES":     "a: b\nc: d",
		"SVC":       "web",
		"HOME":      "/home/operator",
	}
}

// environmentsConfiguration is a valid configuration with the environments
// staging and production, whose entries override, add and remove values.
const environmentsConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    servers: [web-1]
    command: ["bin/server"]
    environment:
      LOG_LEVEL: info
      CACHE: "on"
      FEATURE_BETA: "1"
  demo:
    servers: [web-1]
    enabled: false
environments:
  staging:
    services:
      web:
        command: ["bin/server", "--verbose"]
        environment:
          LOG_LEVEL: debug
      demo:
        enabled: true
  production:
    servers:
      web-2:
        host: 192.0.2.11
    services:
      web:
        environment:
          FEATURE_BETA: null
          PUBLIC_URL: "https://${PROD_DOMAIN}/"
`

// Spec: CFG-043
// Spec: CFG-045
// Spec: CFG-024
func TestConfigShow(t *testing.T) {
	golden := goldenFolder(t, "config-show")
	tests := []configCase{
		{
			// Case CFG-023-1 and the part of case CFG-043-1 that needs no
			// built-in default.
			name:  "minimal_configuration",
			files: map[string]string{"starshift.yaml": minimalConfiguration},
			args:  []string{"config", "show"},
			wantStdout: []string{
				"# Project: myapp\n# Environment: default\n# Configuration file: starshift.yaml\nversion: 1\nproject: myapp\n",
				"servers:\n  web-1:\n    host: \"192.0.2.10\"\n",
				"services:\n  web: {}\n",
			},
		},
		{
			name:  "every_type_and_every_rule_of_redaction",
			files: map[string]string{"starshift.yaml": shownConfiguration},
			args:  []string{"config", "show"},
			env:   shownVariables(),
			wantStdout: []string{
				"    RUBY_VERSION: \"1.10\"\n",
				"    port: 8080\n",
				"    mem_limit: 512MiB\n",
				"      API_TOKEN: \"[redacted]\"\n",
				"      DATABASE_URL: \"postgres://app:[redacted]@db.internal/app\"\n",
				"      UPSTREAM_AUTH: \"[redacted]\"\n",
				"      DB_PASSWORD:\n        secret: db_password\n",
			},
			wantStderr: []string{"warning: services.web.environment.UPSTREAM_AUTH: the variable API_TOKEN has a sensitive name", "0 errors, 2 warnings\n"},
			notWanted:  []string{"abc123", "s3cret", "tok-9f3a71c2", "x-worker", "environments:"},
		},
		{
			name:       "json",
			files:      map[string]string{"starshift.yaml": shownConfiguration},
			args:       []string{"config", "show", "--output", "json"},
			env:        shownVariables(),
			wantStdout: []string{`"schema": "config-show/v1"`, `"project": "myapp"`, `"environment": "default"`, `"file": "starshift.yaml"`, `"template": false`, `"code": "variable.sensitive"`},
			notWanted:  []string{"abc123", "s3cret", "tok-9f3a71c2", "x-worker"},
		},
		{
			name:       "json_and_a_key_path",
			files:      map[string]string{"starshift.yaml": shownConfiguration},
			args:       []string{"config", "show", "services.web.port", "--output", "json"},
			env:        shownVariables(),
			wantStdout: []string{`"config": 8080`},
		},
		{
			// Case CFG-043-2.
			name:       "two_environments_and_no_selection",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show"},
			wantClass:  exit.Usage,
			wantCode:   "usage.environment_required",
			wantStderr: []string{"no environment is selected: the configuration declares staging and production", "Usage: starshift config show"},
		},
		{
			name:       "json_and_no_selection",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show", "--output", "json"},
			wantClass:  exit.Usage,
			wantCode:   "usage.environment_required",
			wantStdout: []string{`"schema": "error/v1"`, `"outcome": "usage_error"`},
		},
		{
			name:       "environment_that_is_not_declared",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show", "--environment", "qa"},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStderr: []string{`the environment "qa" is not declared: the configuration declares staging and production`},
		},
		{
			name:       "only_production_and_no_selection",
			files:      map[string]string{"starshift.yaml": minimalConfiguration + "environments:\n  production: {}\n"},
			args:       []string{"config", "show"},
			wantClass:  exit.Usage,
			wantCode:   "usage.environment_required",
			wantStderr: []string{"production, which is never used without a selection"},
		},
		{
			name:       "only_production_selected",
			files:      map[string]string{"starshift.yaml": minimalConfiguration + "environments:\n  production: {}\n"},
			args:       []string{"config", "show", "--environment", "production"},
			wantStdout: []string{"# Environment: production\n"},
		},
		{
			name:       "one_environment_and_no_selection",
			files:      map[string]string{"starshift.yaml": validConfiguration},
			args:       []string{"config", "show", "services.web.environment"},
			wantStdout: []string{"# Environment: staging\n", "# Key path: services.web.environment\nLOG_LEVEL: debug\n"},
		},
		{
			name:       "environment_of_a_file_without_environments",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "show", "--environment", "staging"},
			wantClass:  exit.Usage,
			wantCode:   "usage.unknown_environment",
			wantStderr: []string{"only default is accepted"},
		},
		{
			// The variable STARSHIFT_ENVIRONMENT selects nothing.
			name:       "variable_that_is_named_after_the_option",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show"},
			env:        map[string]string{"STARSHIFT_ENVIRONMENT": "staging"},
			wantClass:  exit.Usage,
			wantCode:   "usage.environment_required",
			wantStderr: []string{"staging and production"},
		},
		{
			name:       "key_path_that_does_not_exist",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "show", "services.wbe"},
			wantClass:  exit.Usage,
			wantCode:   "usage.invalid_value",
			wantStderr: []string{`"services.wbe" is not a key path of the effective configuration`, "Usage: starshift config show"},
		},
		{
			name:       "empty_key_path",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "show", ""},
			wantClass:  exit.Usage,
			wantCode:   "usage.invalid_value",
			wantStderr: []string{`"" is not a key path of the effective configuration`},
		},
		{
			name:       "key_of_the_file_that_is_no_part_of_the_effective_configuration",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show", "environments", "--environment", "staging"},
			wantClass:  exit.Usage,
			wantCode:   "usage.invalid_value",
			wantStderr: []string{`"environments" is not a key path`},
		},
		{
			name:       "two_key_paths",
			files:      map[string]string{"starshift.yaml": minimalConfiguration},
			args:       []string{"config", "show", "servers", "services"},
			wantClass:  exit.Usage,
			wantCode:   "usage.invalid_value",
			wantStderr: []string{"config show takes at most 1 argument"},
		},
		{
			// A static error of the selected environment: the diagnostics
			// are printed, and standard output stays empty.
			name:       "invalid_file",
			files:      map[string]string{"starshift.yaml": brokenConfiguration},
			args:       []string{"config", "show"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"starshift.yaml:8:5: error: services.web.helth: unknown key", "2 errors, 0 warnings\n", "(config.invalid)"},
		},
		{
			// The problems of the structure and those between keys are
			// reported in one run.
			name:      "invalid_file_with_problems_of_every_kind",
			files:     map[string]string{"starshift.yaml": threeProblems()},
			args:      []string{"config", "show"},
			wantClass: exit.InvalidConfiguration,
			wantCode:  "config.invalid",
			wantStderr: []string{
				"starshift.yaml:14:5: error: services.web.helth: unknown key",
				"starshift.yaml:40:26: error: services.worker.environment.API_KEY.secret: the secret api_key is not declared",
				"3 errors, 0 warnings\n",
			},
		},
		{
			// The second half of case CLI-023-3, for a command other than
			// config validate.
			name:       "json_and_an_invalid_file",
			files:      map[string]string{"starshift.yaml": brokenConfiguration},
			args:       []string{"config", "show", "--output", "json"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStdout: []string{`"schema": "error/v1"`, `"outcome": "invalid_configuration"`},
			wantStderr: []string{"2 errors, 0 warnings\n"},
		},
		{
			name:       "variable_of_the_selected_environment_is_not_set",
			files:      map[string]string{"starshift.yaml": environmentsConfiguration},
			args:       []string{"config", "show", "--environment", "production"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"error: environments.production.services.web.environment.PUBLIC_URL: the variable PROD_DOMAIN is not set", "1 error, 0 warnings\n"},
		},
		{
			name:       "format_version_that_is_not_supported",
			files:      map[string]string{"starshift.yaml": "version: 2\nproject: myapp\n"},
			args:       []string{"config", "show"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.unsupported_version",
			wantStderr: []string{"starshift.yaml:1:10: error: version:", "(config.unsupported_version)"},
		},
		{
			name:       "no_configuration_file",
			files:      map[string]string{"starshift.yaml": minimalConfiguration, "app/README": "no configuration here\n"},
			in:         "app",
			args:       []string{"config", "show"},
			wantClass:  exit.InvalidConfiguration,
			wantCode:   "config.invalid",
			wantStderr: []string{"no configuration file was found in "},
		},
		{
			name:       "explicit_path",
			files:      map[string]string{"deploy/app.yaml": minimalConfiguration},
			args:       []string{"config", "show", "project", "--config", "deploy/app.yaml"},
			wantStdout: []string{"# Configuration file: deploy/app.yaml\n# Key path: project\nmyapp\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, dir := tt.run(t)
			golden.check(t, tt.name+".golden", transcript(dir, tt.args, got))
			if tt.wantClass != exit.Success && !strings.Contains(strings.Join(tt.args, " "), "json") && got.stdout != "" {
				t.Errorf("standard output of a run that failed: got %q, want it empty", got.stdout)
			}
		})
	}
}

// part is one part of an effective configuration that a test expects.
type part struct {
	// path is the key path that the command line names.
	path string
	// environment is the value of --environment, or empty for a run
	// without the option.
	environment string
	// want is the YAML text of the part.
	want string
}

// showParts runs config show for each part and compares the YAML text
// after the comment lines.
func showParts(t *testing.T, env map[string]string, parts []part) {
	t.Helper()
	for _, p := range parts {
		name := p.path
		if p.environment != "" {
			name += "_in_" + p.environment
		}
		t.Run(label(name), func(t *testing.T) {
			args := []string{"config", "show", p.path}
			if p.environment != "" {
				args = append(args, "--environment", p.environment)
			}
			got := run(t, env, args...)
			if got.class != exit.Success {
				t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
			}
			// Four comment lines stand before the part: the project, the
			// environment, the configuration file and the key path.
			lines := strings.SplitN(got.stdout, "\n", 5)
			if len(lines) != 5 || !strings.HasPrefix(lines[3], "# Key path: ") || !strings.Contains(lines[3], p.path) {
				t.Fatalf("standard output: got %q, want four comment lines, the last with the key path %s", got.stdout, p.path)
			}
			if lines[4] != p.want {
				t.Errorf("part %s:\n got %q\nwant %q", p.path, lines[4], p.want)
			}
		})
	}
}

// Spec: CFG-043
// Spec: CFG-045
// Spec: CFG-007
// Spec: CFG-008
// Spec: CFG-009
// Spec: CFG-016
// Spec: CFG-017
func TestConfigShow_Values(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": shownConfiguration})
	showParts(t, shownVariables(), []part{
		// Case CFG-007-4: a plain scalar that looks like a number stays a
		// string.
		{path: "build.args.RUBY_VERSION", want: "\"1.10\"\n"},
		// Case CFG-008-3.
		{path: "services.web.mem_limit", want: "512MiB\n"},
		// Case CFG-009-1: the keys of the merge key, and the map that
		// replaces the merged one as a whole.
		{path: "services.mailer.command", want: "- bin/worker\n"},
		{path: "services.mailer.environment", want: "QUEUE: mail\n"},
		// Case CFG-016-1.
		{path: "services.web.environment.LOG_LEVEL", want: "info\n"},
		// Case CFG-016-3.
		{path: "services.web.environment.REGION", want: "\"\"\n"},
		// Case CFG-016-4.
		{path: "services.web.environment.SHELL_TEXT", want: "\"echo $HOME\"\n"},
		// Case CFG-016-5.
		{path: "services.web.environment.DOLLARS", want: "\"a$b\"\n"},
		// Case CFG-016-6.
		{path: "services.web.environment.PRICE", want: "\"5$ per unit\"\n"},
		// Case CFG-017-1.
		{path: "services.web.port", want: "8080\n"},
		// Case CFG-017-3: the value is one string, and no key is added.
		{path: "services.web.environment.LINES", want: "\"a: b\\nc: d\"\n"},
		// Case CFG-017-5.
		{path: "hooks.pre-deploy[0]", want: "\"echo ${HOME} $$\"\n"},
		{path: "secrets.db_password.command", want: "\"printf '%s' \\\"${TOKEN}\\\"\"\n"},
		// Case CFG-017-6.
		{path: "aliases", want: "tail: \"logs --services ${SVC}\"\n"},
		// Case CFG-045-1.
		{path: "services.web.environment.API_TOKEN", want: "\"[redacted]\"\n"},
		{path: "build.args.NPM_TOKEN", want: "\"[redacted]\"\n"},
		// Case CFG-045-2.
		{path: "services.web.environment.DATABASE_URL", want: "\"postgres://app:[redacted]@db.internal/app\"\n"},
		// Case CFG-045-3.
		{path: "services.web.environment.DB_PASSWORD", want: "secret: db_password\n"},
		// Case CFG-045-5, for a plain file.
		{path: "services.web.environment.UPSTREAM_AUTH", want: "\"[redacted]\"\n"},
		// Case CFG-043-4 and case CFG-036-3: a secret is shown by its name
		// with the kind of its source.
		{path: "secrets", want: "db_password:\n  command: \"printf '%s' \\\"${TOKEN}\\\"\"\napi_key:\n  environment: API_KEY_SOURCE\n"},
		{path: "services.web.enabled", want: "true\n"},
		{path: "services.web.command", want: "bin/server --port 8080\n"},
		{path: "services.web.environment.MOTTO", want: "\"say \\\"hi\\\": now\"\n"},
		{path: "services.web.environment.CACHE", want: "\"on\"\n"},
		{path: "servers.web-1", want: "\"192.0.2.10\"\n"},
		{path: "servers.web-2", want: "host: web2.example.com\nport: 2222\ngroups:\n  - web\n"},
		{path: "servers.web-2.groups", want: "- web\n"},
		{path: "hooks", want: "pre-deploy:\n  - \"echo ${HOME} $$\"\n  - name: notify\n    run: scripts/notify.sh started\n    timeout: 1m\n"},
	})
}

// Spec: CFG-043
// Spec: CFG-017
// Spec: CFG-023
// Spec: CFG-026
// Spec: CFG-027
// Spec: CFG-028
func TestConfigShow_Environments(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": environmentsConfiguration})
	// Case CFG-017-4: the variable that only the entry of production
	// refers to is not set, and staging is shown.
	showParts(t, nil, []part{
		// Case CFG-023-2.
		{path: "services.web.environment.LOG_LEVEL", environment: "staging", want: "debug\n"},
		// Case CFG-026-1: a list is replaced, and a map is merged by key.
		{path: "services.web.command", environment: "staging", want: "- bin/server\n- \"--verbose\"\n"},
		{path: "services.web.environment", environment: "staging", want: "LOG_LEVEL: debug\nCACHE: \"on\"\nFEATURE_BETA: \"1\"\n"},
		// Case CFG-028-1.
		{path: "services.demo.enabled", environment: "staging", want: "true\n"},
		{path: "servers", environment: "staging", want: "web-1:\n  host: \"192.0.2.10\"\n"},
	})
	showParts(t, map[string]string{"PROD_DOMAIN": "shop.example.com"}, []part{
		{path: "services.web.environment.LOG_LEVEL", environment: "production", want: "info\n"},
		// Case CFG-027-1.
		{path: "services.web.environment", environment: "production", want: "LOG_LEVEL: info\nCACHE: \"on\"\nPUBLIC_URL: https://shop.example.com/\n"},
		// Case CFG-028-1.
		{path: "services.demo.enabled", environment: "production", want: "false\n"},
		{path: "services.demo", environment: "production", want: "servers:\n  - web-1\nenabled: false\n"},
		// Case CFG-026-3.
		{path: "servers", environment: "production", want: "web-1:\n  host: \"192.0.2.10\"\nweb-2:\n  host: \"192.0.2.11\"\n"},
		{path: "services.web.command", environment: "production", want: "- bin/server\n"},
	})
}

// Spec: CFG-043
func TestConfigShow_Document(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": environmentsConfiguration})
	got := run(t, nil, "config", "show", "--environment", "staging", "--output", "json")
	if got.class != exit.Success || got.stderr != "" {
		t.Fatalf("result: got the exit class %d and the standard error %q, want 0 and none", got.class, got.stderr)
	}
	doc := decode(t, got.stdout)
	tests := []struct {
		member string
		want   any
	}{
		{member: "schema", want: "config-show/v1"},
		{member: "tool_version", want: "1.4.2"},
		{member: "command", want: "config show"},
		{member: "project", want: "myapp"},
		{member: "environment", want: "staging"},
		{member: "operation", want: nil},
		{member: "started_at", want: "2026-12-29T10:15:02Z"},
		{member: "finished_at", want: "2026-12-29T10:15:03Z"},
		{member: "duration_ms", want: float64(1500)},
		{member: "outcome", want: "succeeded"},
		{member: "exit_class", want: float64(0)},
		{member: "warnings", want: []any{}},
		{member: "errors", want: []any{}},
		{member: "log_file", want: nil},
		{member: "file", want: "starshift.yaml"},
		{member: "template", want: false},
		{member: "config", want: map[string]any{
			"version": 1,
			"project": "myapp",
			"image":   "registry.example.com/myapp/web",
			"servers": map[string]any{"web-1": map[string]any{"host": "192.0.2.10"}},
			"services": map[string]any{
				"web": map[string]any{
					"servers":     []any{"web-1"},
					"command":     []any{"bin/server", "--verbose"},
					"environment": map[string]any{"LOG_LEVEL": "debug", "CACHE": "on", "FEATURE_BETA": "1"},
				},
				"demo": map[string]any{"servers": []any{"web-1"}, "enabled": true},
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
	if len(doc) != len(tests) {
		t.Errorf("number of members: got %d, want %d", len(doc), len(tests))
	}
	// The members of an object stand in the order of the configuration.
	t.Run("order_of_the_configuration", func(t *testing.T) {
		_, written, _ := strings.Cut(got.stdout, `"config": {`)
		previous := -1
		for _, member := range []string{`"version": 1`, `"project": "myapp"`, `"image": "`, `"servers": {`, `"services": {`, `"web": {`, `"demo": {`} {
			at := strings.Index(written, member)
			if at <= previous {
				t.Errorf("member %s of config: got it at %d, after the member before it at %d, want the order of the configuration", member, at, previous)
			}
			previous = at
		}
	})
}

// Spec: CFG-043
func TestConfigShow_DoesNotReadAProvisionedFile(t *testing.T) {
	// Case CFG-043-5: the content of the one file is written in the
	// configuration, and the other file is named by its path.
	text := strings.Replace(minimalConfiguration, "  web: {}\n", "  web:\n    files:\n"+
		"      - content: hello\n        target: /etc/app/greeting\n"+
		"      - source: conf/app.conf\n        target: /etc/app/app.conf\n", 1)
	enter(t, map[string]string{"starshift.yaml": text, "conf/app.conf": "content-of-the-provisioned-file\n"})
	for _, form := range []string{"text", "json"} {
		t.Run(form, func(t *testing.T) {
			got := run(t, nil, "config", "show", "services.web.files", "--output", form)
			if got.class != exit.Success {
				t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
			}
			for _, want := range []string{"hello", "conf/app.conf"} {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
				}
			}
			if strings.Contains(got.stdout, "content-of-the-provisioned-file") {
				t.Errorf("standard output:\n got %q\nwant the path of the file and not its content", got.stdout)
			}
		})
	}
}

// Spec: CFG-043
func TestWriteYAML(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": shownConfiguration})
	got := run(t, shownVariables(), "config", "show")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d, want 0", got.class)
	}
	// Every line is a comment, an entry of a map or an item of a list,
	// indented by a multiple of two spaces.
	for _, line := range strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if (len(line)-len(trimmed))%2 != 0 {
			t.Errorf("line %q: got an indentation of %d spaces, want a multiple of 2", line, len(line)-len(trimmed))
		}
		if !strings.HasPrefix(trimmed, "# ") && !strings.HasPrefix(trimmed, "- ") && !strings.Contains(trimmed, ":") {
			t.Errorf("line %q: got neither a comment, nor an entry, nor an item", line)
		}
		if strings.ContainsAny(line, "\t\r") || strings.HasSuffix(line, " ") {
			t.Errorf("line %q: got a tab, a carriage return or a space at the end, want none", line)
		}
	}
}

// Spec: CFG-043
func TestYAMLString(t *testing.T) {
	tests := []struct {
		text string
		want string
	}{
		{text: "web", want: "web"},
		{text: "web-1", want: "web-1"},
		{text: "bin/server --port 8080", want: "bin/server --port 8080"},
		{text: "registry.example.com/myapp/web", want: "registry.example.com/myapp/web"},
		{text: "registry.example.com:5000/web", want: "registry.example.com:5000/web"},
		{text: "30s", want: "30s"},
		{text: "1m30s", want: "1m30s"},
		{text: "512MiB", want: "512MiB"},
		{text: "/var/lib/app", want: "/var/lib/app"},
		{text: ".env", want: ".env"},
		{text: "a,b", want: "a,b"},
		{text: "user@example.com", want: "user@example.com"},
		{text: "KEY=value", want: "KEY=value"},
		// A text that reads as another type without quotes.
		{text: "", want: `""`},
		{text: "true", want: `"true"`},
		{text: "False", want: `"False"`},
		{text: "yes", want: `"yes"`},
		{text: "NO", want: `"NO"`},
		{text: "on", want: `"on"`},
		{text: "off", want: `"off"`},
		{text: "y", want: `"y"`},
		{text: "n", want: `"n"`},
		{text: "null", want: `"null"`},
		{text: "Null", want: `"Null"`},
		{text: "~", want: `"~"`},
		{text: ".inf", want: `".inf"`},
		{text: ".NaN", want: `".NaN"`},
		{text: "1", want: `"1"`},
		{text: "8080", want: `"8080"`},
		{text: "1.10", want: `"1.10"`},
		{text: ".5", want: `".5"`},
		{text: "1e3", want: `"1e3"`},
		{text: "0x1F", want: `"0x1F"`},
		{text: "0o17", want: `"0o17"`},
		{text: "0777", want: `"0777"`},
		{text: "1_000", want: `"1_000"`},
		{text: "12:30:00", want: `"12:30:00"`},
		{text: "2026-12-29", want: `"2026-12-29"`},
		{text: "2026-12-29T10:15:02Z", want: `"2026-12-29T10:15:02Z"`},
		{text: "192.0.2.10", want: `"192.0.2.10"`},
		{text: "-1", want: `"-1"`},
		{text: "+1", want: `"+1"`},
		// A text with a character that has a meaning in YAML.
		{text: "a: b", want: `"a: b"`},
		{text: "a:", want: `"a:"`},
		{text: ":a", want: `":a"`},
		{text: "a #b", want: `"a #b"`},
		{text: "#a", want: `"#a"`},
		{text: "- a", want: `"- a"`},
		{text: "--verbose", want: `"--verbose"`},
		{text: "[redacted]", want: `"[redacted]"`},
		{text: "{a}", want: `"{a}"`},
		{text: "*alias", want: `"*alias"`},
		{text: "&anchor", want: `"&anchor"`},
		{text: "!tag", want: `"!tag"`},
		{text: "|", want: `"|"`},
		{text: ">", want: `">"`},
		{text: "%TAG", want: `"%TAG"`},
		{text: "@a", want: `"@a"`},
		{text: "`a`", want: "\"`a`\""},
		{text: "'a'", want: `"'a'"`},
		{text: `"a"`, want: `"\"a\""`},
		{text: `a\b`, want: `"a\\b"`},
		{text: "$HOME", want: `"$HOME"`},
		{text: "a?", want: `"a?"`},
		{text: " a", want: `" a"`},
		{text: "a ", want: `"a "`},
		{text: "a  b", want: `"a  b"`},
		{text: "a\nb", want: `"a\nb"`},
		{text: "a\tb", want: `"a\tb"`},
		{text: "a\x00b", want: `"a\x00b"`},
		{text: "a\x1bb", want: `"a\x1bb"`},
		{text: "caf\u00e9", want: "\"caf\u00e9\""},
		{text: "a\u2028b", want: `"a\u2028b"`},
		{text: "<<", want: `"<<"`},
		{text: "=", want: `"="`},
	}
	for _, tt := range tests {
		t.Run(label(tt.text), func(t *testing.T) {
			if got := yamlString(tt.text); got != tt.want {
				t.Errorf("yamlString(%q): got %s, want %s", tt.text, got, tt.want)
			}
		})
	}
}
