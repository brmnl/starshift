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
			// Case CFG-023-1, and the cases CFG-043-1 and CFG-015-2: the
			// values of the file are followed by the built-in defaults.
			name:  "minimal_configuration",
			files: map[string]string{"starshift.yaml": minimalConfiguration},
			args:  []string{"config", "show"},
			wantStdout: []string{
				"# Project: myapp\n# Environment: default\n# Configuration file: starshift.yaml\nversion: 1\nproject: myapp\n",
				"servers:\n  web-1:\n    host: \"192.0.2.10\"\n    groups: []\n    platform: linux/amd64\n",
				"services:\n  web:\n    enabled: true\n",
				"    stop_timeout: 30s\n",
				"    restart: unless-stopped\n",
				"deploy:\n  readiness_timeout: 30s\n  drain_timeout: 30s\n  stop_timeout: 30s\n  keep_releases: 5\n",
			},
			notWanted: []string{"routes", "publish", "ingress", "environments:"},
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
			wantCode:   "usage.unexpected_argument",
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
			wantCode:   "config.not_found",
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
		// with the kind of its source, and the keys that it does not set
		// with their defaults.
		{path: "secrets", want: "db_password:\n  command: \"printf '%s' \\\"${TOKEN}\\\"\"\n  format: text\n  timeout: 30s\n  pass_environment: []\n" +
			"api_key:\n  environment: API_KEY_SOURCE\n  format: text\n"},
		{path: "services.web.enabled", want: "true\n"},
		{path: "services.web.command", want: "bin/server --port 8080\n"},
		{path: "services.web.environment.MOTTO", want: "\"say \\\"hi\\\": now\"\n"},
		{path: "services.web.environment.CACHE", want: "\"on\"\n"},
		// A server in its short form stays as it is written.
		{path: "servers.web-1", want: "\"192.0.2.10\"\n"},
		{path: "servers.web-2", want: "host: web2.example.com\nport: 2222\ngroups:\n  - web\nplatform: linux/amd64\nallow_unmanaged_firewall: false\n"},
		{path: "servers.web-2.groups", want: "- web\n"},
		// An entry in its short form stays as it is written, the entry
		// that is a map has the defaults of its keys, and every hook
		// point has its list.
		{path: "hooks.pre-deploy", want: "- \"echo ${HOME} $$\"\n- name: notify\n  run: scripts/notify.sh started\n  timeout: 1m\n" +
			"  in: local\n  secrets: []\n  pass_environment: []\n  required: false\n"},
		{path: "hooks.finally", want: "[]\n"},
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
		{path: "servers", environment: "staging", want: "web-1:\n  host: \"192.0.2.10\"\n  groups: []\n  platform: linux/amd64\n  allow_unmanaged_firewall: false\n" +
			"  # port: 22, or with the operator profile the port that the SSH configuration of the operator sets\n"},
	})
	showParts(t, map[string]string{"PROD_DOMAIN": "shop.example.com"}, []part{
		{path: "services.web.environment.LOG_LEVEL", environment: "production", want: "info\n"},
		// Case CFG-027-1.
		{path: "services.web.environment", environment: "production", want: "LOG_LEVEL: info\nCACHE: \"on\"\nPUBLIC_URL: https://shop.example.com/\n"},
		// Case CFG-028-1.
		{path: "services.demo.enabled", environment: "production", want: "false\n"},
		{path: "services.demo.servers", environment: "production", want: "- web-1\n"},
		// Case CFG-026-3.
		{path: "servers.web-1.host", environment: "production", want: "\"192.0.2.10\"\n"},
		{path: "servers.web-2.host", environment: "production", want: "\"192.0.2.11\"\n"},
		{path: "services.web.command", environment: "production", want: "- bin/server\n"},
	})
}

// timedConfiguration is a valid configuration with a service that has a
// route, a service without one that sets a timeout of its own, and a
// readiness timeout of the project.
const timedConfiguration = `version: 1
project: myapp
servers:
  web-1:
    host: 192.0.2.10
deploy:
  readiness_timeout: 2m
services:
  web:
    port: 8080
    routes:
      - hosts: [shop.example.com]
  worker:
    stop_timeout: 45s
    health:
      command: [bin/healthy]
`

// Spec: CFG-015
// Spec: CFG-037
// Spec: CFG-043
func TestConfigShow_Defaults(t *testing.T) {
	// Case CFG-043-1: for the minimal configuration, the environment is
	// default, and the service is shown with its default timeouts and the
	// restart policy unless-stopped.
	t.Run("minimal_configuration", func(t *testing.T) {
		enter(t, map[string]string{"starshift.yaml": minimalConfiguration})
		got := run(t, nil, "config", "show")
		if got.class != exit.Success || got.stderr != "" {
			t.Fatalf("result: got the exit class %d and the standard error %q, want 0 and none", got.class, got.stderr)
		}
		if !strings.Contains(got.stdout, "# Environment: default\n") {
			t.Errorf("standard output:\n got %q\nwant it to name the environment default", got.stdout)
		}
		// Case CFG-015-2: no route and no published port is inferred, and
		// the readiness, drain and stop timeouts are 30s.
		for _, inferred := range []string{"routes", "publish", "path:", "port: 80\n"} {
			if strings.Contains(got.stdout, inferred) {
				t.Errorf("standard output:\n got %q\nwant it without %q: nothing of it is inferred", got.stdout, inferred)
			}
		}
		showParts(t, nil, []part{
			{path: "services.web.health.readiness_timeout", want: "30s\n"},
			{path: "services.web.stop_timeout", want: "30s\n"},
			{path: "services.web.restart", want: "unless-stopped\n"},
			{path: "deploy.readiness_timeout", want: "30s\n"},
			{path: "deploy.drain_timeout", want: "30s\n"},
			{path: "deploy.stop_timeout", want: "30s\n"},
			// The service has no route, so nothing is drained: the drain
			// timeout is a key of a service with a route only.
			{path: "services.web.health", want: "disable: false\nstable_period: 10s\nreadiness_timeout: 30s\n" +
				"# interval: that of the health check of the image, where the image declares one\n# timeout: that of the health check of the image, where the image declares one\n# retries: that of the health check of the image, where the image declares one\n# start_period: that of the health check of the image, where the image declares one\n"},
		})
	})
	// Case CFG-037-3: the readiness, drain and stop timeout of each service
	// are shown with their effective values, whether the service, the
	// project or a built-in default gives them.
	t.Run("timeouts_of_each_service", func(t *testing.T) {
		enter(t, map[string]string{"starshift.yaml": timedConfiguration})
		showParts(t, nil, []part{
			{path: "services.web.health.readiness_timeout", want: "2m\n"},
			{path: "services.web.drain_timeout", want: "30s\n"},
			{path: "services.web.stop_timeout", want: "30s\n"},
			{path: "services.web.health.timeout", want: "5s\n"},
			{path: "services.web.routes[0].timeouts", want: "connect: 3s\nresponse_header: 0s\n"},
			{path: "services.worker.health.readiness_timeout", want: "2m\n"},
			{path: "services.worker.health.start_period", want: "2m\n"},
			{path: "services.worker.stop_timeout", want: "45s\n"},
			{path: "deploy", want: "readiness_timeout: 2m\ndrain_timeout: 30s\nstop_timeout: 30s\nkeep_releases: 5\nbatch_size: \"100%\"\nbatch_pause: 0s\nparallel_services: false\n"},
		})
		// A service without a route takes no drain timeout; that of the
		// project is shown under deploy.
		if got := run(t, nil, "config", "show", "services.worker.drain_timeout"); got.class != exit.Usage || got.stdout != "" {
			t.Errorf("drain timeout of a service without a route: got the exit class %d and the standard output %q, want 2 and none", got.class, got.stdout)
		}
	})
	// A default is typed like a value of the file in the JSON document.
	t.Run("json", func(t *testing.T) {
		enter(t, map[string]string{"starshift.yaml": minimalConfiguration})
		got := run(t, nil, "config", "show", "deploy", "--output", "json")
		if got.class != exit.Success {
			t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		want := map[string]any{
			"readiness_timeout": "30s", "drain_timeout": "30s", "stop_timeout": "30s", "keep_releases": 5,
			"batch_size": "100%", "batch_pause": "0s", "parallel_services": false,
		}
		if gotJSON, wantJSON := mustJSON(t, decode(t, got.stdout)["config"]), mustJSON(t, want); gotJSON != wantJSON {
			t.Errorf("member config: got %s, want %s", gotJSON, wantJSON)
		}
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
		{member: "server", want: nil},
		{member: "provenance", want: nil},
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
	if len(doc) != len(tests)+1 {
		t.Errorf("number of members: got %d, want %d", len(doc), len(tests)+1)
	}
	// The member config holds the values of the file and, beside them, the
	// built-in defaults, each with the type of its key.
	t.Run("config", func(t *testing.T) {
		config, isObject := doc["config"].(map[string]any)
		if !isObject {
			t.Fatalf("member config: got %v, want an object", doc["config"])
		}
		parts := []struct {
			path string
			want any
		}{
			{path: "version", want: 1},
			{path: "project", want: "myapp"},
			{path: "image", want: "registry.example.com/myapp/web"},
			{path: "servers.web-1.host", want: "192.0.2.10"},
			{path: "services.web.servers", want: []any{"web-1"}},
			{path: "services.web.command", want: []any{"bin/server", "--verbose"}},
			{path: "services.web.environment", want: map[string]any{"LOG_LEVEL": "debug", "CACHE": "on", "FEATURE_BETA": "1"}},
			{path: "services.demo.servers", want: []any{"web-1"}},
			{path: "services.demo.enabled", want: true},
			// Defaults.
			{path: "servers.web-1.groups", want: []any{}},
			{path: "servers.web-1.allow_unmanaged_firewall", want: false},
			{path: "services.web.enabled", want: true},
			{path: "services.web.restart", want: "unless-stopped"},
			{path: "services.web.stop_timeout", want: "30s"},
			{path: "services.web.pids_limit", want: 4096},
			{path: "services.web.cap_drop", want: []any{"ALL"}},
			{path: "services.web.labels", want: map[string]any{}},
			{path: "deploy.keep_releases", want: 5},
			{path: "deploy.batch_size", want: "100%"},
			{path: "registry.transfer.port", want: 15050},
		}
		for _, p := range parts {
			var at any = config
			for key := range strings.SplitSeq(p.path, ".") {
				object, isObject := at.(map[string]any)
				if at = object[key]; !isObject || at == nil {
					break
				}
			}
			if gotJSON, wantJSON := mustJSON(t, at), mustJSON(t, p.want); gotJSON != wantJSON {
				t.Errorf("member config.%s: got %s, want %s", p.path, gotJSON, wantJSON)
			}
		}
		for _, absent := range []string{"environments", "ingress"} {
			if value, present := config[absent]; present {
				t.Errorf("member config.%s: got %v, want none", absent, value)
			}
		}
	})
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

// perServerConfiguration holds two servers of one group and a service
// with variables for the group and for one server.
const perServerConfiguration = `version: 1
project: myapp
servers:
  worker-2: {host: 192.0.2.12, groups: [workers-eu]}
  worker-3: {host: 192.0.2.13, groups: [workers-eu]}
services:
  worker:
    servers: [workers-eu]
    environment: {QUEUES: default}
    server_environment:
      workers-eu: {REGION: eu}
      worker-3: {QUEUES: "default,slow"}
`

// With --servers the environment of a service holds the variables of the
// server_environment entries that match the one selected server, and the
// key server_environment stays as it is written. Without the option the
// environment is that of the file.
//
// Spec: CFG-043
// Spec: CLI-008
func TestConfigShow_OneServer(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": perServerConfiguration})

	// Case CFG-043-3.
	got := run(t, nil, "config", "show", "services.worker.environment", "--servers", "worker-3")
	want := "# Project: myapp\n# Environment: default\n# Configuration file: starshift.yaml\n# Server: worker-3\n" +
		"# Key path: services.worker.environment\nQUEUES: default,slow\nREGION: eu\n"
	if got.class != exit.Success || got.stdout != want {
		t.Errorf("config show --servers worker-3: got the exit class %d, standard error %q and standard output\n%s\nwant 0 and\n%s", got.class, got.stderr, got.stdout, want)
	}
	if got := run(t, nil, "config", "show", "services.worker.environment", "--servers", "worker-2"); !strings.HasSuffix(got.stdout, "QUEUES: default\nREGION: eu\n") {
		t.Errorf("config show --servers worker-2: got\n%s\nwant the variables of the group alone", got.stdout)
	}
	if got := run(t, nil, "config", "show", "services.worker.environment"); !strings.HasSuffix(got.stdout, "\nQUEUES: default\n") || strings.Contains(got.stdout, "# Server:") {
		t.Errorf("config show without --servers: got\n%s\nwant the environment as the file writes it and no line of a server", got.stdout)
	}
	shown := run(t, nil, "config", "show", "services.worker.server_environment", "--servers", "worker-3")
	if !strings.Contains(shown.stdout, "workers-eu:\n  REGION: eu\n") {
		t.Errorf("server_environment with --servers: got\n%s\nwant the key as it is written", shown.stdout)
	}

	asJSON := run(t, nil, "config", "show", "--servers", "worker-3", "--output", "json")
	if asJSON.class != exit.Success || !strings.Contains(asJSON.stdout, `"server": "worker-3"`) {
		t.Errorf("JSON document with --servers: got the exit class %d and\n%s\nwant the member server with worker-3", asJSON.class, asJSON.stdout)
	}
	if plain := run(t, nil, "config", "show", "--output", "json"); !strings.Contains(plain.stdout, `"server": null`) {
		t.Errorf("JSON document without --servers: got\n%s\nwant the member server with null", plain.stdout)
	}

	// Case CFG-043-8: the selection gives exactly one server.
	refused := []struct {
		name     string
		selected string
		wantCode exit.Code
		want     string
	}{
		{name: "several_servers", selected: "all", wantCode: exit.UsageInvalidValue, want: "worker-2 and worker-3"},
		{name: "group_of_two", selected: "workers-eu", wantCode: exit.UsageInvalidValue, want: "worker-2 and worker-3"},
		{name: "unknown_server", selected: "worker-9", wantCode: exit.UsageUnknownTarget, want: "worker-9"},
		{name: "empty_term", selected: "worker-2,,worker-3", wantCode: exit.UsageInvalidValue, want: "term 2"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, nil, "config", "show", "--servers", tt.selected)
			if got.class != exit.Usage || codeOf(got.err) != string(tt.wantCode) || !strings.Contains(got.stderr, tt.want) || got.stdout != "" {
				t.Errorf("config show --servers %s: got the exit class %d, the code %q, standard output %q and standard error %q, want 2, %s, no output and the text %q",
					tt.selected, got.class, codeOf(got.err), got.stdout, got.stderr, tt.wantCode, tt.want)
			}
		})
	}
}

// A default that is no value of its key is stated in words, as a comment
// below the keys of the map that would hold the key. A key that the file
// sets has no comment, a short form is not expanded, and the JSON
// document holds values only.
//
// Spec: CFG-043
// Spec: CFG-015
func TestConfigShow_DefaultsInWords(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": `version: 1
project: myapp
servers:
  web-1: {host: 192.0.2.10}
  web-2: 192.0.2.11
services:
  web: {servers: [web-2]}
  api: {mem_limit: 512m, stop_signal: SIGQUIT, servers: [web-1]}
`})
	// Case CFG-043-7.
	web := run(t, nil, "config", "show", "services.web").stdout
	for _, want := range []string{"\n# stop_signal: the stop signal of the image, otherwise SIGTERM\n", "\n# mem_limit: unlimited\n", "\n# cpus: unlimited\n"} {
		if !strings.Contains(web, want) {
			t.Errorf("config show services.web: got\n%s\nwant the comment %q", web, want)
		}
	}
	if !strings.Contains(web, "\n  # interval: that of the health check of the image, where the image declares one\n") {
		t.Errorf("config show services.web: got\n%s\nwant the comment on the interval of the health check below the keys of health", web)
	}
	api := run(t, nil, "config", "show", "services.api").stdout
	if !strings.Contains(api, "\nmem_limit: 512MiB\n") || strings.Contains(api, "# mem_limit") || strings.Contains(api, "# stop_signal") || !strings.Contains(api, "\n# cpus: unlimited\n") {
		t.Errorf("config show services.api: got\n%s\nwant the values that the file sets without a comment, and the comment on cpus", api)
	}
	servers := run(t, nil, "config", "show", "servers").stdout
	if !strings.Contains(servers, "\n  # port: 22, or with the operator profile the port that the SSH configuration of the operator sets\n") {
		t.Errorf("config show servers: got\n%s\nwant the comment on the port of web-1", servers)
	}
	// Case CFG-043-7, second half: a server in its short form stays a
	// string, so no key and no comment is shown for it.
	if !strings.Contains(servers, "web-2: \"192.0.2.11\"\n") || strings.Count(servers, "# port:") != 1 {
		t.Errorf("config show servers: got\n%s\nwant web-2 as the string of its short form and one comment on a port", servers)
	}
	if asJSON := run(t, nil, "config", "show", "services.web", "--output", "json").stdout; strings.Contains(asJSON, "unlimited") || strings.Contains(asJSON, "#") {
		t.Errorf("JSON document: got\n%s\nwant values only", asJSON)
	}
}

// originsConfiguration holds a value of every origin that a file can give:
// the base, the entry of an environment, server_environment in both, an
// alias, a merge key and references to variables.
const originsConfiguration = `version: 1
project: myapp
x-common: &common
  LANGUAGE: en
x-stop: &stop 45s
servers:
  web-1: 192.0.2.10
services:
  web:
    image: registry.example.com/web:${TAG:-1}
    stop_timeout: 20s
    command: [bin/server, "${REGION}"]
    environment:
      <<: *common
      LOG_LEVEL: info
    server_environment:
      web-1: {REGION: base}
  worker:
    image: registry.example.com/web:1
    stop_timeout: *stop
environments:
  staging:
    services:
      web:
        stop_timeout: 60s
        environment: {LOG_LEVEL: "${REGION}-${TAG:-1}", UPSTREAM: "${API_TOKEN}"}
        server_environment:
          web-1: {ZONE: a}
`

// With --provenance every line of a value states its origin.
//
// Cases CFG-044-1 to CFG-044-4, CFG-044-7, CFG-044-8 and CFG-029-1.
//
// Spec: CFG-044, CFG-029
func TestConfigShow_Provenance(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": originsConfiguration})
	env := map[string]string{"REGION": "a-value-of-the-variable", "API_TOKEN": "hidden"}
	shown := func(t *testing.T, args ...string) string {
		t.Helper()
		got := run(t, env, append([]string{"config", "show", "--environment", "staging", "--provenance"}, args...)...)
		if got.class != exit.Success {
			t.Fatalf("config show %s: got the exit class %d and %q, want 0", strings.Join(args, " "), got.class, got.stderr)
		}
		return got.stdout
	}
	whole := shown(t, "--servers", "web-1")
	for _, want := range []string{
		"\nversion: 1 # starshift.yaml:1\n",
		"\n  web-1: \"192.0.2.10\" # starshift.yaml:7\n",
		"\n    image: registry.example.com/web:1 # starshift.yaml:10, variable TAG\n",
		"\n    stop_timeout: 60s # environment staging, starshift.yaml:25\n",
		"\n    command: # starshift.yaml:12\n      - bin/server # starshift.yaml:12\n      - a-value-of-the-variable # starshift.yaml:12, variable REGION\n",
		"\n      LOG_LEVEL: a-value-of-the-variable-1 # environment staging, starshift.yaml:26, variables REGION TAG\n",
		"\n      LANGUAGE: en # starshift.yaml:14, anchor on line 3\n",
		"\n      REGION: base # server_environment web-1, starshift.yaml:17\n",
		"\n      ZONE: a # server_environment web-1 of the environment staging, starshift.yaml:28\n",
		"\n        REGION: base # starshift.yaml:17\n",
		"\n    stop_timeout: 45s # starshift.yaml:20, anchor on line 5\n",
		"\n      UPSTREAM: \"[redacted]\" # environment staging, starshift.yaml:26, variable API_TOKEN\n",
		"\n    restart: unless-stopped # default\n",
		"\n    labels: {} # default\n",
		"\n    cap_drop: # default\n      - ALL # default\n",
		"\n    # mem_limit: unlimited\n",
	} {
		if !strings.Contains(whole, want) {
			t.Errorf("output: got\n%s\nwant it to contain %q", whole, want)
		}
	}
	for line := range strings.Lines(whole) {
		if _, origin, commented := strings.Cut(line, " # "); commented && strings.Contains(origin, "a-value-of-the-variable") || strings.Contains(line, "hidden") {
			t.Errorf("line %q: got the value of a variable in its origin or a sensitive one in the output, want its name alone", line)
		}
	}
	// Without its comments the output is that without the option.
	plain := run(t, env, "config", "show", "--environment", "staging", "--servers", "web-1")
	var lines []string
	for line := range strings.Lines(whole) {
		if text, _, commented := strings.Cut(line, " # "); commented && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			line = text + "\n"
		}
		lines = append(lines, line)
	}
	if got := strings.Join(lines, ""); got != plain.stdout {
		t.Errorf("output without its comments: got\n%s\nwant\n%s", got, plain.stdout)
	}

	t.Run("part", func(t *testing.T) {
		if got := shown(t, "services.web.command"); !strings.HasSuffix(got, "# Key path: services.web.command\n# Origin: starshift.yaml:12\n- bin/server # starshift.yaml:12\n- a-value-of-the-variable # starshift.yaml:12, variable REGION\n") {
			t.Errorf("list: got\n%s\nwant its origin in a comment before it", got)
		}
		if got := shown(t, "services.web.stop_timeout"); !strings.HasSuffix(got, "\n60s # environment staging, starshift.yaml:25\n") {
			t.Errorf("scalar: got\n%s\nwant its origin at the end of the line", got)
		}
	})
}

// The JSON document maps the key path of each value to its origin, also
// where the command line names a part, and names variables without their
// values. Without the option the member is null.
//
// Cases CFG-044-4, CFG-044-7 and CFG-044-9.
//
// Spec: CFG-044, CFG-043
func TestConfigShow_ProvenanceDocument(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": originsConfiguration})
	env := map[string]string{"REGION": "a-value-of-the-variable", "API_TOKEN": "hidden"}
	origins := func(t *testing.T, args ...string) map[string]any {
		t.Helper()
		got := run(t, env, append([]string{"config", "show", "--environment", "staging", "--output", "json"}, args...)...)
		if got.class != exit.Success {
			t.Fatalf("config show: got the exit class %d and %q, want 0", got.class, got.stderr)
		}
		value, present := decode(t, got.stdout)["provenance"]
		if !present {
			t.Fatalf("document: got no member provenance, want one")
		}
		object, _ := value.(map[string]any)
		if strings.Contains(mustJSON(t, object), "a-value-of-the-variable") {
			t.Errorf("provenance: got the value of a variable in it, want its name alone")
		}
		return object
	}
	if got := origins(t); got != nil {
		t.Errorf("provenance without the option: got %v, want null", got)
	}
	whole := origins(t, "--provenance", "--servers", "web-1")
	for path, want := range map[string]string{
		"services.web.stop_timeout":         `{"anchor_line":null,"environment":"staging","file":"starshift.yaml","kind":"environment","line":25,"option":null,"selector":null,"variables":[]}`,
		"services.web.restart":              `{"anchor_line":null,"environment":null,"file":null,"kind":"default","line":null,"option":null,"selector":null,"variables":[]}`,
		"services.web.command":              `{"anchor_line":null,"environment":null,"file":"starshift.yaml","kind":"base","line":12,"option":null,"selector":null,"variables":[]}`,
		"services.web.command[1]":           `{"anchor_line":null,"environment":null,"file":"starshift.yaml","kind":"base","line":12,"option":null,"selector":null,"variables":["REGION"]}`,
		"services.web.environment.LANGUAGE": `{"anchor_line":3,"environment":null,"file":"starshift.yaml","kind":"base","line":14,"option":null,"selector":null,"variables":[]}`,
		"services.web.environment.ZONE":     `{"anchor_line":null,"environment":"staging","file":"starshift.yaml","kind":"server_environment","line":28,"option":null,"selector":"web-1","variables":[]}`,
	} {
		if got := mustJSON(t, whole[path]); got != want {
			t.Errorf("origin of %s: got %s, want %s", path, got, want)
		}
	}
	if origin, present := whole["services.web"]; present {
		t.Errorf("origin of a map with entries: got %v, want none", origin)
	}
	part := origins(t, "services.web.command", "--provenance")
	if len(part) != 3 || mustJSON(t, part["services.web.command[1]"]) != mustJSON(t, whole["services.web.command[1]"]) {
		t.Errorf("provenance of a part: got %v, want the list and its two items by their whole key paths", part)
	}
}

// For a template file the lines are those of the rendered output, and the
// name of the file says so.
//
// Case CFG-044-6.
//
// Spec: CFG-044
func TestConfigShow_ProvenanceOfATemplate(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml.tmpl": "{{ range list 1 2 3 }}# {{ . }}\n{{ end }}version: 1\nproject: myapp\nservers: {web-1: 192.0.2.10}\nservices:\n  web: {image: \"registry.example.com/web:1\"}\n"})
	got := run(t, nil, "config", "show", "project", "--provenance")
	if want := "\nmyapp # starshift.yaml.tmpl (rendered):5\n"; got.class != exit.Success || !strings.HasSuffix(got.stdout, want) {
		t.Errorf("config show: got the exit class %d, %q and\n%s\nwant the line of the rendered output as %q", got.class, got.stderr, got.stdout, want)
	}
}
