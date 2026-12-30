package config

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// withEnvironments returns the minimal configuration followed by the given
// lines, which declare environments.
func withEnvironments(lines ...string) string {
	return minimal + strings.Join(lines, "\n") + "\n"
}

// Spec: CFG-023
func TestLoad_Environments(t *testing.T) {
	longest := strings.Repeat("e", 32)
	accepted := []struct {
		name string
		text string
		want []string
	}{
		{name: "no_key", text: minimal},
		{name: "empty_map", text: withEnvironments("environments: {}")},
		{name: "two_environments_in_the_order_of_the_file", text: withEnvironments("environments:", "  staging: {}", "  production: {}"), want: []string{"staging", "production"}},
		{name: "order_of_the_file_is_kept", text: withEnvironments("environments:", "  production: {}", "  staging: {}"), want: []string{"production", "staging"}},
		{name: "default_is_declared", text: withEnvironments("environments:", "  default: {}"), want: []string{"default"}},
		{name: "one_letter", text: withEnvironments("environments: {a: {}}"), want: []string{"a"}},
		{name: "letters_digits_and_hyphens", text: withEnvironments("environments: {eu-west-2: {}}"), want: []string{"eu-west-2"}},
		{name: "32_characters", text: withEnvironments("environments: {" + longest + ": {}}"), want: []string{longest}},
		{name: "quoted_name", text: withEnvironments("environments: {\"qa\": {}}"), want: []string{"qa"}},
		{name: "name_that_other_tools_read_as_a_boolean", text: withEnvironments("environments: {on: {}}"), want: []string{"on"}},
	}
	for _, tt := range accepted {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg == nil || len(diags) != 0 {
				t.Fatalf("decode: got configuration %t and diagnostics %v, want a configuration and no diagnostics", cfg != nil, diags)
			}
			if !slices.Equal(cfg.Environments, tt.want) {
				t.Errorf("environments: got %v, want %v", cfg.Environments, tt.want)
			}
		})
	}

	allowed := []string{"1 to 32 characters", "lower-case letters a to z", "digits", "hyphens", "starts with a letter", "ends with a letter or a digit"}
	rejected := []struct {
		name        string
		text        string
		code        string
		path        string
		environment string
		line        int
		contains    []string
		hint        string
	}{
		{
			name: "upper_case_and_underscore", text: withEnvironments("environments:", "  Prod_1: {}"),
			code: codeKeyInvalid, path: "environments.Prod_1", environment: "Prod_1", line: 9, contains: allowed,
		},
		{
			name: "33_characters", text: withEnvironments("environments:", "  "+longest+"e: {}"),
			code: codeKeyInvalid, path: "environments." + longest + "e", environment: longest + "e", line: 9, contains: allowed,
		},
		{
			name: "starts_with_a_digit", text: withEnvironments("environments:", "  1st: {}"),
			code: codeKeyInvalid, path: "environments.1st", environment: "1st", line: 9, contains: allowed,
		},
		{
			name: "ends_with_a_hyphen", text: withEnvironments("environments:", "  qa-: {}"),
			code: codeKeyInvalid, path: "environments.qa-", environment: "qa-", line: 9, contains: allowed,
		},
		{
			name: "empty_name", text: withEnvironments("environments:", "  \"\": {}"),
			code: codeKeyInvalid, path: "environments.", environment: "", line: 9, contains: allowed,
		},
		{
			name: "list_of_names", text: withEnvironments("environments: [staging, production]"),
			code: codeValueType, path: "environments", line: 8, contains: []string{"a list is not accepted", "a map from the name of an environment to its entry"},
		},
		{
			name: "scalar", text: withEnvironments("environments: staging"),
			code: codeValueType, path: "environments", line: 8, contains: []string{"a scalar is not accepted"},
		},
		{
			name: "no_value", text: withEnvironments("environments:"),
			code: codeValueType, path: "environments", line: 8, contains: []string{"the key has no value"},
			hint: `remove the key, or write "environments: {}"`,
		},
		{
			name: "entry_that_is_a_scalar", text: withEnvironments("environments:", "  staging: true"),
			code: codeValueType, path: "environments.staging", environment: "staging", line: 9,
			contains: []string{"a scalar is not accepted", "a map with the keys that the environment overrides"},
		},
		{
			name: "entry_that_is_a_list", text: withEnvironments("environments:", "  staging: [production]"),
			code: codeValueType, path: "environments.staging", environment: "staging", line: 9, contains: []string{"a list is not accepted"},
		},
		{
			name: "entry_without_a_value", text: withEnvironments("environments:", "  staging:", "  production: {}"),
			code: codeValueType, path: "environments.staging", environment: "staging", line: 9, contains: []string{"the key has no value"},
			hint: `remove the key, or write "staging: {}"`,
		},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg != nil {
				t.Fatalf("decode: got a configuration, want an error")
			}
			compare(t, diags, []expected{{severity: SeverityError, code: tt.code, path: tt.path, line: tt.line, contains: tt.contains}})
			if diags[0].Environment != tt.environment {
				t.Errorf("environment of the diagnostic: got %q, want %q", diags[0].Environment, tt.environment)
			}
			if tt.hint != "" && diags[0].Hint != tt.hint {
				t.Errorf("hint: got %q, want %q", diags[0].Hint, tt.hint)
			}
		})
	}
}

// Spec: CFG-026
func TestLoad_KeysThatAnEntryCannotSet(t *testing.T) {
	rejected := []struct {
		key      string
		written  string
		contains []string
	}{
		{key: "project", written: "project: other", contains: []string{"project cannot be set per environment"}},
		{key: "version", written: "version: 1", contains: []string{"version cannot be set per environment"}},
		{key: "minimum_tool_version", written: "minimum_tool_version: \"1.4\"", contains: []string{"minimum_tool_version cannot be set per environment"}},
		{key: "environments", written: "environments: {qa: {}}", contains: []string{"environments cannot be set per environment"}},
		{key: "aliases", written: "aliases: {ship: deploy}", contains: []string{"aliases cannot be set per environment"}},
		{key: "x-note", written: "x-note: text", contains: []string{"x-note cannot be set per environment", "an extension key is accepted at the top level"}},
		{key: "x-", written: "x-: {a: b}", contains: []string{"x- cannot be set per environment"}},
		{key: "project", written: "project:", contains: []string{"project cannot be set per environment"}},
	}
	for _, tt := range rejected {
		t.Run(tt.written, func(t *testing.T) {
			cfg, diags := decodeText(t, withEnvironments("environments:", "  staging:", "    image: example/web", "    "+tt.written), "1.4.0")
			if cfg != nil {
				t.Fatalf("decode: got a configuration, want an error")
			}
			compare(t, diags, []expected{{
				severity: SeverityError, code: codeKeyNotPermitted, path: "environments.staging." + tt.key, line: 11, contains: tt.contains,
			}})
			if diags[0].Environment != "staging" || diags[0].Column != 5 {
				t.Errorf("diagnostic: got environment %q and column %d, want staging and the column 5 of the key", diags[0].Environment, diags[0].Column)
			}
		})
	}

	t.Run("every_such_key_is_reported_in_one_run", func(t *testing.T) {
		text := withEnvironments(
			"environments:",
			"  staging:",
			"    project: other",
			"    aliases: {ship: deploy}",
			"  production:",
			"    version: 1",
		)
		_, diags := decodeText(t, text, "1.4.0")
		compare(t, diags, []expected{
			{severity: SeverityError, code: codeKeyNotPermitted, path: "environments.staging.project", line: 10},
			{severity: SeverityError, code: codeKeyNotPermitted, path: "environments.staging.aliases", line: 11},
			{severity: SeverityError, code: codeKeyNotPermitted, path: "environments.production.version", line: 13},
		})
	})

	t.Run("override_keys_and_confirm_are_accepted", func(t *testing.T) {
		text := withEnvironments(
			"environments:",
			"  production:",
			"    confirm: true",
			"    image: example/web",
			"    registry: {server: registry.example}",
			"    build: {context: .}",
			"    servers: {web-2: {host: 192.0.2.11}}",
			"    secrets: {token: {environment: TOKEN}}",
			"    services: {web: {port: 8080}}",
			"    tasks: {migrate: {service: web}}",
			"    hooks: {pre-deploy: [bin/check]}",
			"    ingress: {http_port: 8080}",
			"    deploy: {keep_releases: 3}",
		)
		cfg, diags := decodeText(t, text, "1.4.0")
		if cfg == nil || len(diags) != 0 {
			t.Fatalf("decode: got configuration %t and diagnostics %v, want a configuration and no diagnostics", cfg != nil, diags)
		}
	})
}

// wantSelectionError checks that an error is a *SelectionError with the
// declared names, whose message names each of the given parts.
func wantSelectionError(t *testing.T, err error, declared []string, parts ...string) {
	t.Helper()
	var selection *SelectionError
	if !errors.As(err, &selection) {
		t.Fatalf("error: got %v (%T), want a *SelectionError", err, err)
	}
	if !slices.Equal(selection.Declared, declared) {
		t.Errorf("declared environments of the error: got %v, want %v", selection.Declared, declared)
	}
	for _, part := range append(parts, declared...) {
		if !strings.Contains(selection.Message, part) {
			t.Errorf("message: got %q, want it to contain %q", selection.Message, part)
		}
	}
	if selection.Cause == "" || selection.Observed == "" || selection.Next == "" || selection.Error() != selection.Message {
		t.Errorf("error: got %+v, want a cause, what was observed and a next action", selection)
	}
}

// Spec: CFG-024
func TestSelect(t *testing.T) {
	none := minimal
	empty := withEnvironments("environments: {}")
	staging := withEnvironments("environments: {staging: {}}")
	production := withEnvironments("environments: {production: {}}")
	declaredDefault := withEnvironments("environments: {default: {}}")
	both := withEnvironments("environments: {staging: {}, production: {}}")
	two := withEnvironments("environments: {staging: {}, qa: {}}")
	tests := []struct {
		name string
		text string
		// option is the value of --environment; empty without the option.
		option string
		want   string
		// declared and parts state the error when want is empty.
		declared []string
		parts    []string
	}{
		{name: "none_declared_without_the_option", text: none, want: "default"},
		{name: "none_declared_with_default", text: none, option: "default", want: "default"},
		{name: "none_declared_with_another_name", text: none, option: "staging", parts: []string{`"staging"`, "only default is accepted"}},
		{name: "none_declared_with_production", text: none, option: "production", parts: []string{`"production"`, "only default is accepted"}},
		{name: "empty_map_without_the_option", text: empty, want: "default"},
		{name: "empty_map_with_another_name", text: empty, option: "staging", parts: []string{"only default is accepted"}},

		{name: "one_declared_without_the_option", text: staging, want: "staging"},
		{name: "one_declared_with_its_name", text: staging, option: "staging", want: "staging"},
		{name: "one_declared_with_another_name", text: staging, option: "production", declared: []string{"staging"}, parts: []string{`"production"`, "is not declared"}},
		{name: "one_declared_with_default", text: staging, option: "default", declared: []string{"staging"}, parts: []string{`"default"`, "is not declared"}},
		{name: "default_declared_without_the_option", text: declaredDefault, want: "default"},

		{name: "only_production_without_the_option", text: production, declared: []string{"production"}, parts: []string{"no environment is selected", "never used without a selection"}},
		{name: "only_production_with_the_option", text: production, option: "production", want: "production"},

		{name: "more_than_one_without_the_option", text: both, declared: []string{"staging", "production"}, parts: []string{"no environment is selected", "staging and production"}},
		{name: "more_than_one_with_a_declared_name", text: both, option: "staging", want: "staging"},
		{name: "more_than_one_with_production", text: both, option: "production", want: "production"},
		{name: "more_than_one_with_another_name", text: both, option: "qa", declared: []string{"staging", "production"}, parts: []string{`"qa"`, "is not declared"}},
		{name: "more_than_one_without_production", text: two, declared: []string{"staging", "qa"}, parts: []string{"no environment is selected"}},
		{name: "name_in_another_letter_case", text: both, option: "Staging", declared: []string{"staging", "production"}, parts: []string{`"Staging"`, "is not declared"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// No environment variable selects an environment.
			t.Setenv("STARSHIFT_ENVIRONMENT", "staging")
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg == nil {
				t.Fatalf("decode: got %v, want a configuration", diags)
			}
			got, err := cfg.Select(tt.option)
			if tt.want != "" {
				if err != nil || got != tt.want {
					t.Errorf("Select(%q): got %q and error %v, want %q", tt.option, got, err, tt.want)
				}
				return
			}
			if got != "" {
				t.Errorf("Select(%q): got %q with an error, want no name", tt.option, got)
			}
			wantSelectionError(t, err, tt.declared, tt.parts...)
		})
	}
}

// Spec: CFG-023
func TestResolve_Environments(t *testing.T) {
	logLevel := func(t *testing.T, effective *Effective) string {
		t.Helper()
		return lookup(t, effective.Document, "services", "web", "environment", "LOG_LEVEL").Text
	}
	base := service("environment:", "  LOG_LEVEL: info")

	t.Run("without_environments_the_one_environment_is_default", func(t *testing.T) {
		cfg, _ := decodeText(t, base, "1.4.0")
		if cfg == nil {
			t.Fatalf("decode: got no configuration, want one")
		}
		selected, err := cfg.Select("")
		if err != nil || selected != DefaultEnvironment {
			t.Fatalf("Select: got %q and error %v, want default", selected, err)
		}
		effective, err := cfg.Resolve(selected, nil)
		if err != nil {
			t.Fatalf("Resolve: got error %v, want none", err)
		}
		// The environment default equals the base configuration: what the
		// file holds of it is the document of the file.
		if got := dump(written(effective.Document)); effective.Environment != "default" || got != dump(cfg.Document) || len(effective.Removed) != 0 {
			t.Errorf("effective configuration of %q:\n got %s\nwant %s", effective.Environment, got, dump(cfg.Document))
		}
	})

	text := base + "environments:\n" +
		"  staging:\n" +
		"    services:\n" +
		"      web:\n" +
		"        environment:\n" +
		"          LOG_LEVEL: debug\n" +
		"          TRACE: \"1\"\n" +
		"  production: {}\n"
	tests := []struct {
		environment string
		want        string
	}{
		{environment: "staging", want: "debug"},
		{environment: "production", want: "info"},
	}
	for _, tt := range tests {
		t.Run(tt.environment, func(t *testing.T) {
			effective, diags := resolveIn(t, text, tt.environment, nil)
			if effective == nil {
				t.Fatalf("Resolve: got %v, want an effective configuration", diags)
			}
			if got := logLevel(t, effective); got != tt.want {
				t.Errorf("LOG_LEVEL: got %q, want %q", got, tt.want)
			}
			// An entry takes nothing from another entry.
			_, traced := lookup(t, effective.Document, "services", "web", "environment").Entry("TRACE")
			if traced != (tt.environment == "staging") {
				t.Errorf("TRACE is set: got %t, want it for staging only", traced)
			}
		})
	}

	t.Run("declared_default_has_its_entry_merged", func(t *testing.T) {
		declared := base + "environments:\n  default:\n    services: {web: {environment: {LOG_LEVEL: warn}}}\n"
		effective, diags := resolveIn(t, declared, "default", nil)
		if effective == nil {
			t.Fatalf("Resolve: got %v, want an effective configuration", diags)
		}
		if got := logLevel(t, effective); got != "warn" {
			t.Errorf("LOG_LEVEL: got %q, want warn", got)
		}
	})

	undeclared := []struct {
		name        string
		text        string
		environment string
		declared    []string
	}{
		{name: "undeclared_name", text: text, environment: "qa", declared: []string{"staging", "production"}},
		{name: "default_beside_declared_environments", text: text, environment: "default", declared: []string{"staging", "production"}},
		{name: "empty_name", text: text, environment: "", declared: []string{"staging", "production"}},
		{name: "name_without_declared_environments", text: base, environment: "staging"},
	}
	for _, tt := range undeclared {
		t.Run(tt.name, func(t *testing.T) {
			cfg, _ := decodeText(t, tt.text, "1.4.0")
			if cfg == nil {
				t.Fatalf("decode: got no configuration, want one")
			}
			effective, err := cfg.Resolve(tt.environment, nil)
			if effective != nil {
				t.Errorf("Resolve: got an effective configuration, want none")
			}
			wantSelectionError(t, err, tt.declared, "is not declared")
		})
	}
}

// Spec: CFG-026
func TestResolve_MergeRules(t *testing.T) {
	tests := []struct {
		name string
		// base holds top-level lines of the base configuration, and entry
		// the lines of the entry of the environment staging.
		base  []string
		entry []string
		// want is the effective configuration without the minimal
		// configuration that every test starts from.
		want string
	}{
		{
			name:  "map_and_map_are_merged_by_key",
			base:  []string{"build: {args: {a: \"1\", b: \"2\"}}"},
			entry: []string{"build: {args: {b: two, c: three}}"},
			want:  `build: {args: {a: "1", b: two, c: three}}`,
		},
		{
			name:  "order_is_that_of_the_base_followed_by_added_keys_in_the_order_of_the_entry",
			base:  []string{"build: {args: {m: 1, a: 2, z: 3}}"},
			entry: []string{"build: {args: {y: 4, z: 5, b: 6, m: 7}}"},
			want:  `build: {args: {m: 7, a: 2, z: 5, y: 4, b: 6}}`,
		},
		{
			name:  "maps_are_merged_at_every_level",
			base:  []string{"ingress: {acme: {dns: {options: {keep: 1, change: 2}, provider: example}}}"},
			entry: []string{"ingress: {acme: {dns: {options: {change: two, add: 4}}}}"},
			want:  `ingress: {acme: {dns: {options: {keep: 1, change: two, add: 4}, provider: example}}}`,
		},
		{
			name:  "list_is_replaced_as_a_whole",
			base:  []string{"build: {platforms: [linux/amd64, linux/arm64]}"},
			entry: []string{"build: {platforms: [linux/arm64]}"},
			want:  `build: {platforms: [linux/arm64]}`,
		},
		{
			name:  "list_is_never_appended_to_or_merged_by_position",
			base:  []string{"hooks: {pre-deploy: [{run: a, name: first}, {run: b, name: second}]}"},
			entry: []string{"hooks: {pre-deploy: [{run: c}]}"},
			want:  `hooks: {pre-deploy: [{run: c}]}`,
		},
		{
			name:  "empty_list_replaces_a_list",
			base:  []string{"build: {secrets: [npm_token]}"},
			entry: []string{"build: {secrets: []}"},
			want:  `build: {secrets: []}`,
		},
		{
			name:  "scalar_replaces_a_scalar",
			base:  []string{"image: example/web"},
			entry: []string{"image: example/web-staging"},
			want:  `image: example/web-staging`,
		},
		{
			name:  "map_replaces_a_scalar",
			base:  []string{"build: false"},
			entry: []string{"build: {context: app}"},
			want:  `build: {context: app}`,
		},
		{
			name:  "scalar_replaces_a_map",
			base:  []string{"build: {context: app, target: release}"},
			entry: []string{"build: false"},
			want:  `build: false`,
		},
		{
			// No key takes both a list and a map. The kinds that a key
			// permits together are a scalar with a list or with a map.
			name:  "list_replaces_a_scalar_and_a_scalar_a_list",
			base:  []string{"ingress: {bind: loopback, metrics: {bind: [\"127.0.0.1\", \"::1\"]}}"},
			entry: []string{"ingress: {bind: [\"192.0.2.1\"], metrics: {bind: loopback}}"},
			want:  `ingress: {bind: ["192.0.2.1"], metrics: {bind: loopback}}`,
		},
		{
			name:  "empty_map_changes_nothing",
			base:  []string{"build: {args: {a: \"1\"}}"},
			entry: []string{"build: {args: {}}"},
			want:  `build: {args: {a: "1"}}`,
		},
		{
			name:  "absent_key_is_added",
			base:  []string{"image: example/web"},
			entry: []string{"deploy: {keep_releases: 3}", "registry: {server: registry.example}"},
			want:  `image: example/web, deploy: {keep_releases: 3}, registry: {server: registry.example}`,
		},
		{
			name:  "secret_definition_replaces_that_of_the_base_as_a_whole",
			base:  []string{"secrets: {token: {command: get-token, timeout: 10s, format: json, field: /value}, other: {file: other.txt}}"},
			entry: []string{"secrets: {token: {environment: TOKEN}, added: {file: added.txt}}"},
			want:  `secrets: {token: {environment: TOKEN}, other: {file: other.txt}, added: {file: added.txt}}`,
		},
		{
			name:  "confirm_is_no_override",
			base:  []string{"image: example/web"},
			entry: []string{"confirm: true", "image: example/web-staging"},
			want:  `image: example/web-staging`,
		},
		{
			name:  "empty_entry_gives_the_base",
			base:  []string{"image: example/web"},
			entry: nil,
			want:  `image: example/web`,
		},
	}
	const start = `{version: 1, project: myapp, servers: {web-1: {host: 192.0.2.10}}, services: {web: {}}, `
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := minimal + strings.Join(tt.base, "\n") + "\nenvironments:\n  production: {image: never/used, build: {args: {never: used}}}\n  staging:"
			if len(tt.entry) == 0 {
				text += " {}"
			}
			for _, line := range tt.entry {
				text += "\n    " + line
			}
			effective, diags := resolveIn(t, text+"\n", "staging", nil)
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			if got, want := dump(effective.Document), start+tt.want+"}"; got != want {
				t.Errorf("effective configuration:\n got %s\nwant %s", got, want)
			}
			if len(effective.Removed) != 0 {
				t.Errorf("removed keys: got %v, want none", effective.Removed)
			}
		})
	}
}

// Spec: CFG-026
func TestResolve_OverridesOfAService(t *testing.T) {
	text := "version: 1\n" +
		"project: myapp\n" +
		"servers:\n" +
		"  web-1: {host: 192.0.2.10}\n" +
		"services:\n" +
		"  web:\n" +
		"    command: [\"bin/server\"]\n" +
		"    environment: {LOG_LEVEL: info, CACHE: \"on\"}\n" +
		"environments:\n" +
		"  staging:\n" +
		"    servers:\n" +
		"      web-2: {host: 192.0.2.11}\n" +
		"    services:\n" +
		"      web:\n" +
		"        command: [\"bin/server\", \"--verbose\"]\n" +
		"        environment: {LOG_LEVEL: debug}\n"
	effective, diags := resolveIn(t, text, "staging", nil)
	if effective == nil || len(diags) != 0 {
		t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
	}
	tests := []struct {
		name string
		path []string
		want string
	}{
		{name: "command_has_the_entries_of_the_override", path: []string{"services", "web", "command"}, want: `["bin/server", "--verbose"]`},
		{name: "environment_is_merged_by_key", path: []string{"services", "web", "environment"}, want: `{LOG_LEVEL: debug, CACHE: "on"}`},
		{name: "server_of_the_entry_is_added_to_that_of_the_base", path: []string{"servers"}, want: `{web-1: {host: 192.0.2.10}, web-2: {host: 192.0.2.11}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dump(lookup(t, effective.Document, tt.path...)); got != tt.want {
				t.Errorf("effective value:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// removalBase is a base configuration for the tests of removals. The key
// environments of a test follows on line 18.
const removalBase = "version: 1\n" + // line 1
	"project: myapp\n" + // line 2
	"image: example/web\n" + // line 3
	"servers:\n" + // line 4
	"  web-1: {host: 192.0.2.10}\n" + // line 5
	"  web-2: {host: 192.0.2.11}\n" + // line 6
	"services:\n" + // line 7
	"  web:\n" + // line 8
	"    environment: {FEATURE_BETA: \"1\", LOG_LEVEL: info}\n" + // line 9
	"    health: {path: /up, interval: 5s}\n" + // line 10
	"    command: [bin/server, --verbose]\n" + // line 11
	"  worker:\n" + // line 12
	"    {command: [bin/worker], assets: /public}\n" + // line 13
	"secrets:\n" + // line 14
	"  token: {command: get-token, timeout: 10s}\n" + // line 15
	"deploy:\n" + // line 16
	"  keep_releases: 3\n" // line 17

// inProduction returns removalBase with the given lines as the entry of
// the environment production. The first line of the entry is line 20.
func inProduction(lines ...string) string {
	return removalBase + "environments:\n  production:\n    " + strings.Join(lines, "\n    ") + "\n"
}

// Spec: CFG-027
func TestResolve_Removal(t *testing.T) {
	tests := []struct {
		name  string
		entry []string
		// path leads to the value that want describes.
		path    []string
		want    string
		removed []Removal
	}{
		{
			name:  "one_variable_of_a_service",
			entry: []string{"services:", "  web:", "    environment:", "      FEATURE_BETA: null"},
			path:  []string{"services", "web", "environment"}, want: `{LOG_LEVEL: info}`,
			removed: []Removal{{Path: "services.web.environment.FEATURE_BETA", Pos: Position{Line: 23, Column: 11}}},
		},
		{
			name:  "tilde",
			entry: []string{"services:", "  web:", "    environment:", "      FEATURE_BETA: ~"},
			path:  []string{"services", "web", "environment"}, want: `{LOG_LEVEL: info}`,
			removed: []Removal{{Path: "services.web.environment.FEATURE_BETA", Pos: Position{Line: 23, Column: 11}}},
		},
		{
			name:  "key_without_a_value",
			entry: []string{"services:", "  web:", "    environment:", "      FEATURE_BETA:"},
			path:  []string{"services", "web", "environment"}, want: `{LOG_LEVEL: info}`,
			removed: []Removal{{Path: "services.web.environment.FEATURE_BETA", Pos: Position{Line: 23, Column: 11}}},
		},
		{
			name:  "null_in_upper_case",
			entry: []string{"services: {web: {environment: {FEATURE_BETA: NULL}}}"},
			path:  []string{"services", "web", "environment"}, want: `{LOG_LEVEL: info}`,
			removed: []Removal{{Path: "services.web.environment.FEATURE_BETA", Pos: Position{Line: 20, Column: 36}}},
		},
		{
			name:  "key_that_holds_a_map_is_removed_with_everything_below_it",
			entry: []string{"services:", "  web:", "    health: null"},
			path:  []string{"services", "web"}, want: `{environment: {FEATURE_BETA: "1", LOG_LEVEL: info}, command: [bin/server, --verbose]}`,
			removed: []Removal{{Path: "services.web.health", Pos: Position{Line: 22, Column: 9}}},
		},
		{
			name:  "key_that_holds_a_list",
			entry: []string{"services:", "  web:", "    command: null"},
			path:  []string{"services", "web"}, want: `{environment: {FEATURE_BETA: "1", LOG_LEVEL: info}, health: {path: /up, interval: 5s}}`,
			removed: []Removal{{Path: "services.web.command", Pos: Position{Line: 22, Column: 9}}},
		},
		{
			name:  "one_service",
			entry: []string{"services:", "  worker: null"},
			path:  []string{"services"}, want: `{web: {environment: {FEATURE_BETA: "1", LOG_LEVEL: info}, health: {path: /up, interval: 5s}, command: [bin/server, --verbose]}}`,
			removed: []Removal{{Path: "services.worker", Pos: Position{Line: 21, Column: 7}}},
		},
		{
			name:  "one_server",
			entry: []string{"servers:", "  web-2: null"},
			path:  []string{"servers"}, want: `{web-1: {host: 192.0.2.10}}`,
			removed: []Removal{{Path: "servers.web-2", Pos: Position{Line: 21, Column: 7}}},
		},
		{
			name:  "one_secret",
			entry: []string{"secrets:", "  token: null"},
			path:  []string{"secrets"}, want: `{}`,
			removed: []Removal{{Path: "secrets.token", Pos: Position{Line: 21, Column: 7}}},
		},
		{
			name:  "top_level_scalar",
			entry: []string{"image: null"},
			path:  []string{"deploy"}, want: `{keep_releases: 3}`,
			removed: []Removal{{Path: "image", Pos: Position{Line: 20, Column: 5}}},
		},
		{
			name:  "several_keys_in_the_order_of_the_base",
			entry: []string{"deploy: {keep_releases: null}", "services: {worker: null, web: {health: {interval: null}}}", "image: null"},
			path:  []string{"services"}, want: `{web: {environment: {FEATURE_BETA: "1", LOG_LEVEL: info}, health: {path: /up}, command: [bin/server, --verbose]}}`,
			removed: []Removal{
				{Path: "image", Pos: Position{Line: 22, Column: 5}},
				{Path: "services.web.health.interval", Pos: Position{Line: 21, Column: 45}},
				{Path: "services.worker", Pos: Position{Line: 21, Column: 16}},
				{Path: "deploy.keep_releases", Pos: Position{Line: 20, Column: 14}},
			},
		},
		{
			name:  "quoted_null_is_a_value",
			entry: []string{"services:", "  web:", "    environment:", "      FEATURE_BETA: \"null\"", "      LOG_LEVEL: '~'"},
			path:  []string{"services", "web", "environment"}, want: `{FEATURE_BETA: "null", LOG_LEVEL: "~"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effective, diags := resolveIn(t, inProduction(tt.entry...), "production", nil)
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			if got := dump(lookup(t, effective.Document, tt.path...)); got != tt.want {
				t.Errorf("effective value at %v:\n got %s\nwant %s", tt.path, got, tt.want)
			}
			if !slices.Equal(effective.Removed, tt.removed) {
				t.Errorf("removed keys:\n got %+v\nwant %+v", effective.Removed, tt.removed)
			}
		})
	}

	// The removal of the only definition of a required key leaves the
	// effective configuration without the key, and the place of the
	// removal is known to the check of required keys.
	t.Run("required_key", func(t *testing.T) {
		effective, diags := resolveIn(t, inProduction("servers: null"), "production", nil)
		if effective == nil {
			t.Fatalf("Resolve: got %v, want an effective configuration", diags)
		}
		if _, found := effective.Document.Entry("servers"); found {
			t.Errorf("effective configuration: got the key servers, want it removed")
		}
		if want := []Removal{{Path: "servers", Pos: Position{Line: 20, Column: 5}}}; !slices.Equal(effective.Removed, want) {
			t.Errorf("removed keys: got %+v, want %+v", effective.Removed, want)
		}
	})

	t.Run("another_environment_keeps_the_key", func(t *testing.T) {
		text := inProduction("services: {web: {environment: {FEATURE_BETA: null}}}") + "  staging: {}\n"
		effective, diags := resolveIn(t, text, "staging", nil)
		if effective == nil {
			t.Fatalf("Resolve: got %v, want an effective configuration", diags)
		}
		if got, want := dump(lookup(t, effective.Document, "services", "web", "environment")), `{FEATURE_BETA: "1", LOG_LEVEL: info}`; got != want {
			t.Errorf("environment of web in staging: got %s, want %s", got, want)
		}
	})
}

// Spec: CFG-027
func TestResolve_NothingToRemove(t *testing.T) {
	tests := []struct {
		name  string
		entry []string
		want  []expected
	}{
		{
			name:  "service_that_the_base_does_not_define",
			entry: []string{"services:", "  wrker: null"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.wrker", line: 21,
				contains: []string{"there is nothing to remove", "the base configuration has no key services.wrker"},
			}},
		},
		{
			name:  "top_level_key_that_the_base_does_not_hold",
			entry: []string{"registry:"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.registry", line: 20,
				contains: []string{"the base configuration has no key registry"},
			}},
		},
		{
			name:  "key_below_a_map_of_the_base",
			entry: []string{"services: {web: {health: {timeout: ~}}}"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.web.health.timeout", line: 20,
				contains: []string{"the base configuration has no key services.web.health.timeout"},
			}},
		},
		{
			name:  "key_below_a_service_that_the_entry_adds",
			entry: []string{"services:", "  api:", "    image: example/api", "    health: null"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.api.health", line: 23,
				contains: []string{"there is nothing to remove", "sets services.api as a whole"},
			}},
		},
		{
			name:  "key_below_a_value_that_replaces_a_scalar",
			entry: []string{"services: {worker: {assets: {path: /public, keep_releases: null}}}"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.worker.assets.keep_releases", line: 20,
				contains: []string{"sets services.worker.assets as a whole"},
			}},
		},
		{
			name:  "key_of_a_secret_definition_which_replaces_that_of_the_base",
			entry: []string{"secrets:", "  token: {environment: TOKEN, timeout: null}"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.secrets.token.timeout", line: 21,
				contains: []string{"sets secrets.token as a whole"},
			}},
		},
		{
			name:  "entry_of_a_list",
			entry: []string{"services:", "  web:", "    command: [bin/server, null]"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.web.command[1]", line: 22,
				contains: []string{"an entry of a list cannot be removed", "replaced as a whole"},
			}},
		},
		{
			name:  "key_of_a_map_in_a_list",
			entry: []string{"hooks:", "  pre-deploy:", "    - run: bin/check", "      timeout: ~"},
			want: []expected{{
				severity: SeverityError, code: codeNothingToRemove, path: "environments.production.hooks.pre-deploy[0].timeout", line: 23,
				contains: []string{"sets hooks as a whole"},
			}},
		},
		{
			name:  "every_such_removal_is_reported_together_with_other_problems",
			entry: []string{"services:", "  wrker: null", "  web:", "    image: ${MISSING}", "    port: null", "tasks: null"},
			want: []expected{
				{severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.wrker", line: 21},
				{severity: SeverityError, code: codeVariableUnset, path: "environments.production.services.web.image", line: 23},
				{severity: SeverityError, code: codeNothingToRemove, path: "environments.production.services.web.port", line: 24},
				{severity: SeverityError, code: codeNothingToRemove, path: "environments.production.tasks", line: 25},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := inProduction(tt.entry...) + "  staging: {}\n"
			effective, diags := resolveIn(t, text, "production", nil)
			if effective != nil {
				t.Fatalf("Resolve: got an effective configuration, want an error")
			}
			compare(t, diags, tt.want)
			for _, d := range diags {
				if d.Environment != "production" {
					t.Errorf("environment of the diagnostic: got %q, want production", d.Environment)
				}
			}
			// The removal is checked in the environment that it belongs
			// to: another environment is not affected.
			if other, diags := resolveIn(t, text, "staging", nil); other == nil {
				t.Errorf("Resolve of staging: got %v, want an effective configuration", diags)
			}
		})
	}
}

// Spec: CFG-028
func TestResolve_ServiceDisabledInAnEnvironment(t *testing.T) {
	text := "version: 1\n" +
		"project: myapp\n" +
		"servers:\n" +
		"  web-1: {host: 192.0.2.10}\n" +
		"services:\n" +
		"  web: {}\n" +
		"  demo:\n" +
		"    enabled: false\n" +
		"  report:\n" +
		"    image: example/report\n" +
		"environments:\n" +
		"  staging:\n" +
		"    services:\n" +
		"      demo: {enabled: true}\n" +
		"      report: {enabled: false}\n" +
		"  production: {}\n"
	tests := []struct {
		environment string
		// want states for each service whether it is enabled.
		want map[string]bool
	}{
		{environment: "production", want: map[string]bool{"web": true, "demo": false, "report": true}},
		{environment: "staging", want: map[string]bool{"web": true, "demo": true, "report": false}},
	}
	for _, tt := range tests {
		t.Run(tt.environment, func(t *testing.T) {
			effective, diags := resolveIn(t, text, tt.environment, nil)
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			r := &report{file: testFile}
			services, _ := r.members(valueAt(t, effective.Document, "services"), "")
			got := map[string]bool{}
			for _, service := range services {
				// A service is enabled unless the key says otherwise, and a
				// disabled service keeps its definition.
				enabled := true
				if e, set := service.node.Entry("enabled"); set {
					enabled, _ = r.boolean(service.member(e), "")
				}
				got[service.name()] = enabled
			}
			if len(r.diags) != 0 {
				t.Fatalf("typed readers: got %v, want no diagnostics", r.diags)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("services: got %v, want %v", got, tt.want)
			}
			for name, want := range tt.want {
				if got[name] != want {
					t.Errorf("service %s is enabled: got %t, want %t", name, got[name], want)
				}
			}
			if got, want := dump(lookup(t, effective.Document, "services", "report", "image")), "example/report"; got != want {
				t.Errorf("image of the service report: got %s, want %s", got, want)
			}
		})
	}
}

// placesText is a configuration whose values come from the base, from the
// entry of staging and from anchors.
const placesText = "version: 1\n" + // line 1
	"project: myapp\n" + // line 2
	"x-health: &health\n" + // line 3
	"  interval: 5s\n" + // line 4
	"  path: /up\n" + // line 5
	"servers:\n" + // line 6
	"  web-1: {host: 192.0.2.10}\n" + // line 7
	"services:\n" + // line 8
	"  web:\n" + // line 9
	"    port: 8080\n" + // line 10
	"    stop_timeout: 30s\n" + // line 11
	"    health: *health\n" + // line 12
	"    environment:\n" + // line 13
	"      REGION: ${REGION}\n" + // line 14
	"environments:\n" + // line 15
	"  staging:\n" + // line 16
	"    services:\n" + // line 17
	"      web:\n" + // line 18
	"        stop_timeout: 45s\n" + // line 19
	"        health:\n" + // line 20
	"          path: /ready\n" + // line 21
	"        environment:\n" + // line 22
	"          ZONE: ${ZONE}\n" + // line 23
	"      api:\n" + // line 24
	"        drain_timeout: 10s\n" + // line 25
	"        health: *health\n" + // line 26
	"  production: {}\n" // line 27

// Spec: CFG-034
func TestResolve_DiagnosticNamesWhereAMergedValueIsWritten(t *testing.T) {
	effective, diags := resolveIn(t, placesText, "staging", map[string]string{"REGION": "eu", "ZONE": "a"})
	if effective == nil || len(diags) != 0 {
		t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
	}
	// The file is valid, so each value is read with the reader of a type
	// that it does not have, which gives a diagnostic about it.
	tests := []struct {
		name string
		// path leads to the value in the effective configuration.
		path []string
		read func(r *report, v value)
		want Diagnostic
		// origin ends the message of a value that came from an anchor.
		origin string
	}{
		{
			name: "value_of_the_base",
			path: []string{"services", "web", "port"},
			read: func(r *report, v value) { r.boolean(v, "") },
			want: Diagnostic{Line: 10, Column: 11, Path: "services.web.port"},
		},
		{
			name: "value_that_the_entry_replaced",
			path: []string{"services", "web", "stop_timeout"},
			read: func(r *report, v value) { r.integer(v, "") },
			want: Diagnostic{Line: 19, Column: 23, Path: "environments.staging.services.web.stop_timeout", Environment: "staging"},
		},
		{
			name: "value_below_a_service_that_the_entry_added",
			path: []string{"services", "api", "drain_timeout"},
			read: func(r *report, v value) { r.integer(v, "") },
			want: Diagnostic{Line: 25, Column: 24, Path: "environments.staging.services.api.drain_timeout", Environment: "staging"},
		},
		{
			name:   "value_of_the_base_that_came_from_an_anchor_and_was_merged_with_the_entry",
			path:   []string{"services", "web", "health", "interval"},
			read:   func(r *report, v value) { r.integer(v, "") },
			want:   Diagnostic{Line: 12, Column: 13, Path: "services.web.health.interval"},
			origin: "; the alias on line 12 refers to the anchor on line 3, and the value is written on line 4",
		},
		{
			name:   "value_of_the_entry_that_came_from_an_anchor",
			path:   []string{"services", "api", "health", "interval"},
			read:   func(r *report, v value) { r.integer(v, "") },
			want:   Diagnostic{Line: 26, Column: 17, Path: "environments.staging.services.api.health.interval", Environment: "staging"},
			origin: "; the alias on line 26 refers to the anchor on line 3, and the value is written on line 4",
		},
		{
			name: "substituted_value_of_the_base",
			path: []string{"services", "web", "environment", "REGION"},
			read: func(r *report, v value) { r.integer(v, "") },
			want: Diagnostic{Line: 14, Column: 15, Path: "services.web.environment.REGION"},
		},
		{
			name: "substituted_value_of_the_entry",
			path: []string{"services", "web", "environment", "ZONE"},
			read: func(r *report, v value) { r.integer(v, "") },
			want: Diagnostic{Line: 23, Column: 17, Path: "environments.staging.services.web.environment.ZONE", Environment: "staging"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &report{file: testFile}
			tt.read(r, valueAt(t, effective.Document, tt.path...))
			if len(r.diags) != 1 {
				t.Fatalf("diagnostics: got %v, want 1", r.diags)
			}
			d := r.diags[0]
			if d.File != testFile || d.Line != tt.want.Line || d.Column != tt.want.Column || d.Path != tt.want.Path || d.Environment != tt.want.Environment {
				t.Errorf("diagnostic: got %s:%d:%d for %q in the environment %q, want %s:%d:%d for %q in %q",
					d.File, d.Line, d.Column, d.Path, d.Environment, testFile, tt.want.Line, tt.want.Column, tt.want.Path, tt.want.Environment)
			}
			if tt.origin != "" && !strings.HasSuffix(d.Message, tt.origin) {
				t.Errorf("message: got %q, want it to end with %q", d.Message, tt.origin)
			}
			if tt.origin == "" && strings.Contains(d.Message, "alias") {
				t.Errorf("message: got %q, want no alias named", d.Message)
			}
		})
	}

	t.Run("merged_map_holds_the_keys_of_both", func(t *testing.T) {
		if got, want := dump(lookup(t, effective.Document, "services", "web", "health")), `{interval: 5s, path: /ready}`; got != want {
			t.Errorf("health of web: got %s, want %s", got, want)
		}
	})

	t.Run("unset_variables_are_reported_where_they_are_written", func(t *testing.T) {
		_, diags := resolveIn(t, placesText, "staging", nil)
		compare(t, diags, []expected{
			{severity: SeverityError, code: codeVariableUnset, path: "services.web.environment.REGION", line: 14, contains: []string{"REGION"}},
			{severity: SeverityError, code: codeVariableUnset, path: "environments.staging.services.web.environment.ZONE", line: 23, contains: []string{"ZONE"}},
		})
		if diags[0].Environment != "" || diags[1].Environment != "staging" {
			t.Errorf("environments of the diagnostics: got %q and %q, want none and staging", diags[0].Environment, diags[1].Environment)
		}
	})
}

// Spec: CFG-029
func TestResolve_OrderOfEvaluation(t *testing.T) {
	text := "version: 1\n" +
		"project: myapp\n" +
		"image: example/base\n" +
		"x-worker: &worker\n" +
		"  command: [\"bin/worker\"]\n" +
		"  environment: {QUEUE: default, LEVEL: \"${LEVEL:-info}\"}\n" +
		"servers:\n" +
		"  web-1: {host: 192.0.2.10}\n" +
		"services:\n" +
		"  web:\n" +
		"    image: example/web\n" +
		"    stop_timeout: 30s\n" +
		"  mailer:\n" +
		"    <<: *worker\n" +
		"    labels: {tier: \"${TIER}\"}\n" +
		"environments:\n" +
		"  staging:\n" +
		"    image: example/staging\n" +
		"    services:\n" +
		"      web:\n" +
		"        stop_timeout: 45s\n" +
		"        environment: {EMPTY: \"${EMPTY}\"}\n" +
		"        labels: {note: \"${NOTE}\"}\n" +
		"      mailer:\n" +
		"        environment: {QUEUE: \"${QUEUE}\"}\n" +
		"        labels: {tier: batch}\n" +
		"  production: {}\n"
	set := map[string]string{"QUEUE": "mail", "EMPTY": "", "NOTE": "null"}
	effective, diags := resolveIn(t, text, "staging", set)
	if effective == nil || len(diags) != 0 {
		t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
	}
	tests := []struct {
		name string
		path []string
		want string
	}{
		// Step 2 comes before step 5: the entry is merged over the
		// expanded document, and the extension key is no part of it.
		{name: "merge_key_is_expanded_before_the_entry_is_merged", path: []string{"services", "mailer", "command"}, want: `["bin/worker"]`},
		{name: "entry_is_merged_into_a_map_that_a_merge_key_brought", path: []string{"services", "mailer", "environment"}, want: `{QUEUE: "mail", LEVEL: "info"}`},
		// Step 5 comes before step 6: a replaced value is not substituted,
		// so the variable TIER need not be set.
		{name: "replaced_value_is_not_substituted", path: []string{"services", "mailer", "labels"}, want: `{tier: batch}`},
		// What a substitution gives is a value and never a removal.
		{name: "substituted_empty_text_is_a_value", path: []string{"services", "web", "environment", "EMPTY"}, want: `""`},
		{name: "substituted_null_is_a_value", path: []string{"services", "web", "labels", "note"}, want: `"null"`},
		// The entry of the selected environment takes precedence over the
		// base configuration.
		{name: "value_of_the_entry_takes_precedence", path: []string{"services", "web", "stop_timeout"}, want: "45s"},
		// A value on a service takes precedence over the project-wide
		// value, on the merged configuration: both are present, and the
		// one on the service is that of the base.
		{name: "project_level_value_of_the_entry", path: []string{"image"}, want: "example/staging"},
		{name: "service_level_value_of_the_base_stays", path: []string{"services", "web", "image"}, want: "example/web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := dump(lookup(t, effective.Document, tt.path...)); got != tt.want {
				t.Errorf("effective value: got %s, want %s", got, tt.want)
			}
		})
	}
	t.Run("extension_key_and_environments_are_left_out", func(t *testing.T) {
		var keys []string
		for _, e := range effective.Document.Entries {
			keys = append(keys, e.Key)
		}
		if want := []string{"version", "project", "image", "servers", "services"}; !slices.Equal(keys, want) {
			t.Errorf("top-level keys: got %v, want %v", keys, want)
		}
	})
	t.Run("origin_of_each_value_is_the_base_or_the_entry", func(t *testing.T) {
		web := lookup(t, effective.Document, "services", "web")
		timeout, _ := web.Entry("stop_timeout")
		image, _ := web.Entry("image")
		if timeout.Environment != "staging" || timeout.Value.Pos.Line != 21 {
			t.Errorf("origin of stop_timeout: got the environment %q and line %d, want staging and line 21", timeout.Environment, timeout.Value.Pos.Line)
		}
		if image.Environment != "" || image.Value.Pos.Line != 11 {
			t.Errorf("origin of image: got the environment %q and line %d, want the base and line 11", image.Environment, image.Value.Pos.Line)
		}
	})
	t.Run("selected_environment_only", func(t *testing.T) {
		// In production nothing replaces the label, so its variable is
		// needed there.
		_, diags := resolveIn(t, text, "production", set)
		compare(t, diags, []expected{{severity: SeverityError, code: codeVariableUnset, path: "services.mailer.labels.tier", line: 15, contains: []string{"TIER"}}})
	})
}

// Spec: CFG-017
func TestResolve_ValuesOfAnEntryThatAreNeverSubstituted(t *testing.T) {
	text := minimal +
		"environments:\n" +
		"  staging:\n" +
		"    secrets:\n" +
		"      token: {command: \"get ${STAGE} $$\", pass_environment: [\"${STAGE}_KEY\"]}\n" +
		"    hooks:\n" +
		"      pre-deploy:\n" +
		"        - echo ${HOME} $$\n" +
		"        - {run: \"notify ${HOME}\", name: \"notify-${STAGE}\"}\n" +
		"    services:\n" +
		"      web:\n" +
		"        pre_update: [\"backup ${TARGET}\"]\n" +
		"        labels: {stage: \"${STAGE}\"}\n"
	effective, diags := resolveIn(t, text, "staging", map[string]string{"STAGE": "staging"})
	if effective == nil || len(diags) != 0 {
		t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any: HOME and TARGET are never read", diags)
	}
	tests := []struct {
		name string
		path []string
		want string
	}{
		{name: "command_of_a_secret", path: []string{"secrets", "token", "command"}, want: "get ${STAGE} $$"},
		{name: "other_key_of_a_secret", path: []string{"secrets", "token", "pass_environment", "0"}, want: "staging_KEY"},
		{name: "hook_entry_written_as_a_string", path: []string{"hooks", "pre-deploy", "0"}, want: "echo ${HOME} $$"},
		{name: "run_of_a_hook_entry", path: []string{"hooks", "pre-deploy", "1", "run"}, want: "notify ${HOME}"},
		{name: "other_key_of_a_hook_entry", path: []string{"hooks", "pre-deploy", "1", "name"}, want: "notify-staging"},
		{name: "pre_update_entry", path: []string{"services", "web", "pre_update", "0"}, want: "backup ${TARGET}"},
		{name: "other_value_of_the_entry", path: []string{"services", "web", "labels", "stage"}, want: "staging"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valueAt(t, effective.Document, tt.path...).node.Text; got != tt.want {
				t.Errorf("effective value: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Spec: CFG-009
func TestResolve_EntryThatAnAliasStandsFor(t *testing.T) {
	text := "version: 1\n" + // line 1
		"project: myapp\n" + // line 2
		"x-shared: &shared\n" + // line 3
		"  services:\n" + // line 4
		"    web:\n" + // line 5
		"      stop_timeout: 45s\n" + // line 6
		"servers:\n" + // line 7
		"  web-1: {host: 192.0.2.10}\n" + // line 8
		"services:\n" + // line 9
		"  web:\n" + // line 10
		"    image: example/web\n" + // line 11
		"environments:\n" + // line 12
		"  staging: *shared\n" + // line 13
		"  qa:\n" + // line 14
		"    <<: *shared\n" // line 15
	tests := []struct {
		environment string
		line        int
	}{
		{environment: "staging", line: 13},
		{environment: "qa", line: 15},
	}
	for _, tt := range tests {
		t.Run(tt.environment, func(t *testing.T) {
			effective, diags := resolveIn(t, text, tt.environment, nil)
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			if got, want := dump(lookup(t, effective.Document, "services", "web")), `{image: example/web, stop_timeout: 45s}`; got != want {
				t.Errorf("service web: got %s, want %s", got, want)
			}
			// The value is valid, so it is read as an integer, which it
			// is not, to get a diagnostic about it.
			r := &report{file: testFile}
			if _, ok := r.integer(valueAt(t, effective.Document, "services", "web", "stop_timeout"), ""); ok {
				t.Fatalf("integer: got ok, want an error")
			}
			wantFault(t, r, codeValueType, "the value is no integer",
				"the alias on line "+strconv.Itoa(tt.line)+" refers to the anchor on line 3, and the value is written on line 6")
			d := r.diags[0]
			if d.Line != tt.line || d.Path != "environments."+tt.environment+".services.web.stop_timeout" || d.Environment != tt.environment {
				t.Errorf("diagnostic: got line %d, key path %q and environment %q, want line %d below environments.%s",
					d.Line, d.Path, d.Environment, tt.line, tt.environment)
			}
		})
	}
}
