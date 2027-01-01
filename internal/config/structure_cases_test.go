package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// keys returns the minimal configuration followed by the given lines at
// the top level. The first of them is line 8.
func keys(lines ...string) string {
	return minimal + strings.Join(lines, "\n") + "\n"
}

// server returns a configuration whose server web-1 has the given lines,
// each indented as a key of the entry. The first of them is line 7.
func server(lines ...string) string {
	text := "version: 1\nproject: myapp\nservices:\n  web: {}\nservers:\n  web-1:\n"
	for _, line := range lines {
		text += "    " + line + "\n"
	}
	return text
}

// structureCase is a configuration with the diagnostics that the structural
// validation of the file reports for it.
type structureCase struct {
	name string
	text string
	want []expected
}

// runStructureCases loads each configuration and compares its diagnostics.
func runStructureCases(t *testing.T, tests []structureCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			compare(t, diags, tt.want)
			checkRendered(t, tt.text, "", nil, diags)
			if got := cfg != nil; got != (len(tt.want) == 0) {
				t.Errorf("configuration is loaded: got %t, want %t", got, len(tt.want) == 0)
			}
		})
	}
}

// fault returns what is expected of one error.
func fault(code, path string, line int, contains ...string) expected {
	return expected{severity: SeverityError, code: code, path: path, line: line, contains: contains}
}

// hinted returns what is expected of the error about an unknown key with
// a hint.
func hinted(path string, line int, hint string) expected {
	return expected{severity: SeverityError, code: codeKeyUnknown, path: path, line: line, hint: hint}
}

// Spec: CFG-007, CFG-031
func TestStructure_TypesOfForms(t *testing.T) {
	closed := form{kind: formMap}
	port := integer(1, maxPort)
	closed.members = []member{{name: "port", form: &port}}
	type misfit struct {
		written string
		code    string
	}
	tests := []struct {
		name    string
		form    form
		valid   []string
		invalid []misfit
	}{
		{
			name: "string", form: str(),
			valid:   []string{"text", `"no"`, "1.10", "0777", `""`, "|\n  two\n  lines"},
			invalid: []misfit{{"no", codeValueType}, {"Yes", codeValueType}, {"[a]", codeValueType}, {"{a: b}", codeValueType}, {"", codeValueType}, {"~", codeValueType}},
		},
		{
			name: "string_of_a_closed_set", form: word("overlap", "stop-first"),
			valid:   []string{"overlap", `"stop-first"`},
			invalid: []misfit{{"rolling", codeValueInvalid}, {"Overlap", codeValueInvalid}, {"true", codeValueInvalid}, {"[overlap]", codeValueType}},
		},
		{
			name: "string_of_a_pattern", form: str(hostLabels()),
			valid:   []string{"web-1", "a", "0a"},
			invalid: []misfit{{"Web_1", codeValueInvalid}, {"-web", codeValueInvalid}, {`""`, codeValueInvalid}, {"no", codeValueType}},
		},
		{
			name: "boolean", form: boolean(),
			valid:   []string{"true", "false"},
			invalid: []misfit{{"yes", codeValueType}, {"True", codeValueType}, {"1", codeValueType}, {"[true]", codeValueType}, {"", codeValueType}},
		},
		{
			name: "boolean_that_is_false_only", form: onlyFalse(),
			valid:   []string{"false"},
			invalid: []misfit{{"true", codeValueInvalid}, {"no", codeValueType}},
		},
		{
			name: "integer", form: integer(1, 10),
			valid:   []string{"1", "10", `"5"`},
			invalid: []misfit{{"0", codeValueInvalid}, {"11", codeValueInvalid}, {"-1", codeValueInvalid}, {"0x1", codeValueType}, {"07", codeValueType}, {"1.5", codeValueType}, {"one", codeValueType}},
		},
		{
			name: "integer_without_an_upper_end", form: integer(1, 0),
			valid:   []string{"1", "4194304"},
			invalid: []misfit{{"0", codeValueInvalid}},
		},
		{
			name: "decimal_number", form: decimal(processorShares()),
			valid:   []string{"1.5", "2", "0.25"},
			invalid: []misfit{{"0", codeValueInvalid}, {"0.00", codeValueInvalid}, {"1.555", codeValueInvalid}, {"-1", codeValueInvalid}, {"1e3", codeValueType}, {".inf", codeValueType}},
		},
		{
			name: "duration", form: period(time.Second, time.Minute),
			valid:   []string{"1s", "1m", "59s500ms"},
			invalid: []misfit{{"500ms", codeValueInvalid}, {"61s", codeValueInvalid}, {"0s", codeValueInvalid}, {"30", codeValueType}, {"30s1m", codeValueType}, {"-5s", codeValueType}},
		},
		{
			name: "duration_that_may_be_zero", form: periodOrZero(time.Second, time.Minute),
			valid:   []string{"0s", "1s"},
			invalid: []misfit{{"500ms", codeValueInvalid}},
		},
		{
			name: "duration_from_zero", form: period(0, time.Minute),
			valid:   []string{"0s", "0ms", "1m"},
			invalid: []misfit{{"2m", codeValueInvalid}},
		},
		{
			name: "duration_in_whole_seconds", form: period(time.Second, time.Hour).inWholeSeconds(),
			valid:   []string{"1s", "1m30s"},
			invalid: []misfit{{"1500ms", codeValueInvalid}},
		},
		{
			name: "size", form: sized(1<<10, 1<<20),
			valid:   []string{"1KiB", "1MiB", "512k", "1024B"},
			invalid: []misfit{{"512B", codeValueInvalid}, {"2MiB", codeValueInvalid}, {"512", codeValueType}, {"1 MiB", codeValueType}},
		},
		{
			name: "size_without_an_upper_end", form: sized(6<<20, 0),
			valid:   []string{"6MiB", "1TiB"},
			invalid: []misfit{{"1MiB", codeValueInvalid}},
		},
		{
			name: "list", form: listOf(str()).count(1, 2),
			valid:   []string{"[a]", "[a, b]", "\n  - a"},
			invalid: []misfit{{"[]", codeValueInvalid}, {"[a, b, c]", codeValueInvalid}, {"a", codeValueType}, {"{a: b}", codeValueType}, {"[[a]]", codeValueType}, {"[~]", codeValueType}, {"", codeValueType}},
		},
		{
			name: "map_of_names", form: mapOf(variableNames(), str()).count(0, 2),
			valid:   []string{"{}", "{A: x}", "{A: x, _b: 1}"},
			invalid: []misfit{{"{1A: x}", codeKeyInvalid}, {"{A: [x]}", codeValueType}, {"{A: 1, B: 2, C: 3}", codeValueInvalid}, {"[a]", codeValueType}, {"a", codeValueType}, {"", codeValueType}},
		},
		{
			name: "map_of_the_keys_of_the_index", form: closed,
			valid:   []string{"{}", "{port: 80}"},
			invalid: []misfit{{"{prt: 80}", codeKeyUnknown}, {"{port: 0}", codeValueInvalid}, {"{port: 80, other: 1}", codeKeyUnknown}, {"80", codeValueType}},
		},
		{
			name: "secret_reference", form: reference(),
			valid:   []string{"{secret: token}", "\n  secret: _t1"},
			invalid: []misfit{{"token", codeValueType}, {"{secret: 1x}", codeValueInvalid}, {"{secret: a, b: c}", codeValueType}, {"{name: a}", codeValueType}, {"{}", codeValueType}, {"{secret: [a]}", codeValueType}, {"[a]", codeValueType}},
		},
		{
			name: "boolean_or_string", form: either(boolean(), word("min", "max")),
			valid:   []string{"true", "false", "min", "max"},
			invalid: []misfit{{"full", codeValueInvalid}, {"True", codeValueType}, {"[min]", codeValueType}},
		},
		{
			name: "integer_or_string", form: either(integer(1, 10), word("unlimited")),
			valid:   []string{"5", "unlimited"},
			invalid: []misfit{{"0", codeValueInvalid}, {"none", codeValueInvalid}, {"0x5", codeValueType}},
		},
		{
			name: "string_or_list", form: either(str(nonEmpty()), listOf(str())),
			valid:   []string{"a", "[a]", "[]"},
			invalid: []misfit{{`""`, codeValueInvalid}, {"{a: b}", codeValueType}},
		},
		{
			name: "string_or_secret_reference", form: either(str(), reference()),
			valid:   []string{"a", "{secret: a}", "4"},
			invalid: []misfit{{"true", codeValueType}, {"{a: b}", codeValueType}, {"[a]", codeValueType}, {"", codeValueType}},
		},
		{
			name: "any_value", form: anything(),
			valid: []string{"", "~", "yes", "[1, {a: ~}]", "{x-a: {b: \"${C}\"}}"},
		},
	}
	check := func(t *testing.T, f form, written string) Diagnostics {
		t.Helper()
		s := &structure{report: &report{file: testFile}, schema: newSchema()}
		s.value(field(t, written), &f)
		return s.report.diags
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, written := range tt.valid {
				if diags := check(t, tt.form, written); len(diags) != 0 {
					t.Errorf("value %q: got %v, want no diagnostics", written, diags)
				}
			}
			for _, m := range tt.invalid {
				diags := check(t, tt.form, m.written)
				if len(diags) == 0 || diags[0].Code != m.code || diags[0].Severity != SeverityError {
					t.Errorf("value %q: got %v, want an error %s", m.written, diags, m.code)
					continue
				}
				if d := diags[0]; d.Line != 1 || d.Column < 1 || !strings.HasPrefix(d.Path, "key") {
					t.Errorf("value %q: got %+v, want line 1, a column and the key path", m.written, d)
				}
			}
		})
	}
}

// Spec: CFG-031
func TestStructure_Suggestion(t *testing.T) {
	known := []string{"command", "health", "hostname", "needs", "port", "ports"}
	tests := []struct {
		name    string
		unknown string
		want    string
	}{
		{name: "one_character_missing", unknown: "helth", want: "health"},
		{name: "one_character_missing_in_a_double_letter", unknown: "comand", want: "command"},
		{name: "one_character_too_many", unknown: "healthh", want: "health"},
		{name: "one_character_replaced", unknown: "need_", want: "needs"},
		{name: "two_characters_differ", unknown: "heal", want: "health"},
		{name: "three_characters_differ", unknown: "hea", want: ""},
		{name: "closest_of_several", unknown: "prt", want: "port"},
		{name: "first_of_several_at_the_same_distance", unknown: "portx", want: "port"},
		{name: "another_key", unknown: "replicas", want: ""},
		{name: "upper_case_differs", unknown: "PORT", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := ""
			if tt.want != "" {
				want = `did you mean "` + tt.want + `"?`
			}
			if got := suggestion(tt.unknown, known); got != want {
				t.Errorf("suggestion(%q): got %q, want %q", tt.unknown, got, want)
			}
		})
	}
	t.Run("diagnostic", func(t *testing.T) {
		_, diags := decodeText(t, service("helth: {path: /up}"), "1.4.0")
		want := `starshift.yaml:8:5: error: services.web.helth: unknown key (did you mean "health"?)`
		if len(diags) != 1 || diags[0].String() != want {
			t.Errorf("diagnostics:\n got %v\nwant %s", diags, want)
		}
	})
}

// Spec: CFG-010, CFG-047
func TestStructure_ClosedSetOfKeys(t *testing.T) {
	runStructureCases(t, []structureCase{
		{name: "minimal_configuration", text: minimal},
		{name: "extension_key_at_the_top_level", text: keys("x-note: {any: [thing, ~], yes: no}")},
		{
			name: "extension_key_in_a_service",
			text: service("x-note: text"),
			want: []expected{fault(codeKeyUnknown, "services.web.x-note", 8, "unknown key")},
		},
		{
			name: "extension_key_in_a_server_entry",
			text: server("host: 192.0.2.10", "x-note: text"),
			want: []expected{fault(codeKeyUnknown, "servers.web-1.x-note", 8)},
		},
		{
			name: "extension_key_in_an_entry_of_an_environment",
			text: keys("environments:", "  staging:", "    x-note: text"),
			want: []expected{fault(codeKeyNotPermitted, "environments.staging.x-note", 10, "at the top level of the file only")},
		},
		{
			name: "keys_that_are_not_in_the_index",
			text: keys("networks: {front: {}}", "state_dir: /srv/starshift", "services_: {}"),
			want: []expected{
				fault(codeKeyUnknown, "networks", 8),
				fault(codeKeyUnknown, "state_dir", 9),
				hinted("services_", 10, `did you mean "services"?`),
			},
		},
		{
			name: "key_of_a_service_that_is_not_in_the_index",
			text: service("replicas: 3"),
			want: []expected{fault(codeKeyUnknown, "services.web.replicas", 8)},
		},
		{
			name: "key_of_an_entry_that_is_a_key_elsewhere",
			text: keys("confirm: true", "host: 192.0.2.10"),
			want: []expected{fault(codeKeyUnknown, "confirm", 8), fault(codeKeyUnknown, "host", 9)},
		},
		{
			name: "unknown_keys_at_every_level",
			text: keys("deploy: {keep: 3}", "ingress: {timeouts: {read: 1m}, acme: {dns: {providr: x}}}", "registry: {transfer: {prt: 1}}"),
			want: []expected{
				fault(codeKeyUnknown, "deploy.keep", 8),
				fault(codeKeyUnknown, "ingress.timeouts.read", 9),
				hinted("ingress.acme.dns.providr", 9, `did you mean "provider"?`),
				hinted("registry.transfer.prt", 10, `did you mean "port"?`),
			},
		},
	})
}

// Spec: CFG-031
func TestStructure_WholeFileBeforeTheMerge(t *testing.T) {
	t.Run("error_in_an_entry_ends_the_loading_for_every_environment", func(t *testing.T) {
		text := keys("environments:", "  staging: {}", "  production:", "    services: {web: {port: eighty}}")
		cfg, diags := decodeText(t, text, "1.4.0")
		if cfg != nil {
			t.Fatalf("decode: got a configuration, want none: no environment can be selected")
		}
		compare(t, diags, []expected{fault(codeValueType, "environments.production.services.web.port", 11, "is no integer")})
		if diags[0].Environment != "production" {
			t.Errorf("environment of the diagnostic: got %q, want production", diags[0].Environment)
		}
	})
	t.Run("base_and_entries_may_each_hold_a_part", func(t *testing.T) {
		text := "version: 1\nproject: myapp\nservices:\n  web: {}\nenvironments:\n" +
			"  staging: {servers: {web-1: 192.0.2.10}}\n  production: {servers: {web-1: 192.0.2.20}}\n"
		cfg, diags := decodeText(t, text, "1.4.0")
		if cfg == nil || len(diags) != 0 {
			t.Fatalf("decode: got %v, want a configuration without diagnostics", diags)
		}
	})
	t.Run("null_value_in_an_entry_is_a_removal_and_in_the_base_an_error", func(t *testing.T) {
		text := service("port:", "hostname: ~") + "environments:\n  staging:\n    services: {web: {port: ~, hostname:}}\n    image: null\n"
		_, diags := decodeText(t, text, "1.4.0")
		compare(t, diags, []expected{
			fault(codeValueType, "services.web.port", 8, "the key has no value"),
			fault(codeValueType, "services.web.hostname", 9, "the key has no value"),
		})
	})
	t.Run("version_and_project_are_the_required_keys_of_the_file", func(t *testing.T) {
		_, diags := decodeText(t, "services:\n  web: {}\n", "1.4.0")
		compare(t, diags, []expected{fault(codeKeyMissing, "version", 1), fault(codeKeyMissing, "project", 1)})
	})
	t.Run("docker_compose_file", func(t *testing.T) {
		text := "name: shop\nservices:\n  web:\n    image: nginx:1.27\n    ports: [\"8080:80\"]\nnetworks:\n  front: {}\nvolumes:\n  data: {}\n"
		_, diags := decodeText(t, text, "1.4.0")
		compare(t, diags, []expected{
			fault(codeKeyMissing, "version", 1),
			fault(codeKeyMissing, "project", 1),
			hinted("name", 1, "guide for the migration from Docker Compose"),
			hinted("services.web.ports", 5, "use publish"),
			fault(codeKeyUnknown, "networks", 6),
			fault(codeKeyUnknown, "volumes", 8),
		})
		hints := 0
		for _, d := range diags {
			if strings.Contains(d.Hint, "Docker Compose") {
				hints++
			}
		}
		if hints != 1 {
			t.Errorf("hints to the migration guide: got %d, want 1", hints)
		}
	})
	t.Run("file_with_a_project_gets_no_hint_about_docker_compose", func(t *testing.T) {
		_, diags := decodeText(t, keys("networks: {front: {}}"), "1.4.0")
		compare(t, diags, []expected{fault(codeKeyUnknown, "networks", 8)})
		if diags[0].Hint != "" {
			t.Errorf("hint: got %q, want none", diags[0].Hint)
		}
	})
}

// Spec: CFG-034
func TestStructure_ReportsEverythingInOneRun(t *testing.T) {
	t.Run("problems_of_several_kinds_in_the_order_of_their_positions", func(t *testing.T) {
		text := service("helth: {path: /up}", "port: 0", "stop_timeout: 30", "labels: [a]") +
			"environments:\n  staging:\n    project: other\n    deploy: {keep_releases: 0}\n" + "deploy: {keep: 1}\n"
		_, diags := decodeText(t, text, "1.4.0")
		compare(t, diags, []expected{
			hinted("services.web.helth", 8, "health"),
			fault(codeValueInvalid, "services.web.port", 9),
			fault(codeValueType, "services.web.stop_timeout", 10),
			fault(codeValueType, "services.web.labels", 11),
			fault(codeKeyNotPermitted, "environments.staging.project", 14),
			fault(codeValueInvalid, "environments.staging.deploy.keep_releases", 15),
			fault(codeKeyUnknown, "deploy.keep", 16),
		})
	})
	t.Run("every_unknown_key_of_a_file", func(t *testing.T) {
		var text strings.Builder
		text.WriteString(minimal)
		for i := range 250 {
			fmt.Fprintf(&text, "unknown_%03d: %d\n", i, i)
		}
		_, diags := decodeText(t, text.String(), "1.4.0")
		if len(diags) != 250 {
			t.Fatalf("diagnostics: got %d, want 250", len(diags))
		}
		for i, d := range diags {
			if d.Code != codeKeyUnknown || d.Line != 8+i || d.Path != fmt.Sprintf("unknown_%03d", i) {
				t.Fatalf("diagnostic %d: got %v, want the unknown key of line %d", i, d, 8+i)
			}
		}
	})
}

// Spec: CFG-017, CFG-031
func TestStructure_ScalarThatTheSubstitutionChanges(t *testing.T) {
	tests := []struct {
		name string
		text string
		set  map[string]string
		// want holds the diagnostics of the effective configuration of the
		// environment default. The file itself is valid in every case.
		want []expected
	}{
		{
			name: "reference_is_checked_after_the_substitution",
			text: service("port: ${PORT}"), set: map[string]string{"PORT": "70000"},
			want: []expected{fault(codeValueInvalid, "services.web.port", 8, "the variable PORT", "1 to 65535")},
		},
		{
			name: "reference_whose_value_fits",
			text: service("port: ${PORT}", "stop_timeout: ${STOP:-45s}"), set: map[string]string{"PORT": "8080"},
		},
		{
			name: "two_dollar_signs_without_a_reference_are_checked_after_the_substitution",
			text: service("working_dir: $$HOME/app", "drain_timeout: 5$$"),
			want: []expected{
				fault(codeValueInvalid, "services.web.working_dir", 8, "an absolute path"),
				fault(codeValueType, "services.web.drain_timeout", 9, "is no duration"),
			},
		},
		{
			name: "two_dollar_signs_in_a_value_that_takes_them",
			text: service("environment: {PRICE: \"5$$\", PATH_INFO: /a$$b}", "command: [sh, -c, \"echo $$HOME\"]"),
		},
		{
			name: "single_dollar_sign_is_checked_in_the_file",
			text: service("environment: {PRICE: \"$5\"}", "user: \"app:$group\""),
		},
		{
			name: "value_that_is_never_substituted_is_checked_as_written",
			text: keys("hooks:", "  pre-deploy:", "    - run: echo $$ ${HOME}", "    - echo $$", "aliases: {tail: \"logs $$ ${SVC}\"}", "secrets: {token: {command: \"get $$ ${TOKEN}\"}}"),
		},
		{
			name: "substituted_value_of_an_item_and_of_a_map_of_names",
			text: service("cap_add: [\"${CAPABILITY}\"]", "labels: {tier: \"${TIER}\"}", "servers: [\"${SERVER}\"]"),
			set:  map[string]string{"CAPABILITY": "SYS_ADMIN", "TIER": "", "SERVER": "Web 1"},
			want: []expected{
				fault(codeValueInvalid, "services.web.cap_add[0]", 8, "the variable CAPABILITY"),
				fault(codeValueInvalid, "services.web.servers[0]", 10, "the variable SERVER"),
			},
		},
		{
			name: "substituted_name_of_a_secret_reference",
			text: service("environment: {TOKEN: {secret: \"${NAME}\"}}"), set: map[string]string{"NAME": "db-password"},
			want: []expected{fault(codeValueInvalid, "services.web.environment.TOKEN.secret", 8, "the variable NAME", "the name of a secret")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effective, diags := resolveText(t, tt.text, tt.set)
			compare(t, diags, tt.want)
			if got := effective != nil; got != (len(tt.want) == 0) {
				t.Errorf("effective configuration: got %t, want %t", got, len(tt.want) == 0)
			}
			for _, d := range diags {
				for name, value := range tt.set {
					if len(value) >= 4 && strings.Contains(d.String(), value) {
						t.Errorf("diagnostic: got %q, want it without the value of %s", d.String(), name)
					}
				}
			}
		})
	}

	t.Run("in_the_selected_environment_only", func(t *testing.T) {
		text := service("port: 8080") + "environments:\n  staging: {}\n  production:\n    services: {web: {port: \"${PORT}\", user: \"a b$$\"}}\n"
		set := map[string]string{"PORT": "eighty"}
		if effective, diags := resolveIn(t, text, "staging", set); effective == nil {
			t.Errorf("Resolve of staging: got %v, want an effective configuration", diags)
		}
		_, diags := resolveIn(t, text, "production", set)
		compare(t, diags, []expected{
			fault(codeValueType, "environments.production.services.web.port", 12, "the variable PORT"),
			fault(codeValueInvalid, "environments.production.services.web.user", 12),
		})
	})
	t.Run("value_that_the_entry_replaces_is_not_checked", func(t *testing.T) {
		text := service("port: ${PORT}") + "environments:\n  staging:\n    services: {web: {port: 8081}}\n"
		if effective, diags := resolveIn(t, text, "staging", map[string]string{"PORT": "eighty"}); effective == nil {
			t.Errorf("Resolve of staging: got %v, want an effective configuration", diags)
		}
	})
	t.Run("confirm_of_an_entry_is_never_substituted", func(t *testing.T) {
		_, diags := decodeText(t, keys("environments:", "  staging:", "    confirm: ${CONFIRM}"), "1.4.0")
		compare(t, diags, []expected{fault(codeValueType, "environments.staging.confirm", 10, "is no boolean")})
	})
}

// Spec: CFG-037
func TestStructure_TimingSettings(t *testing.T) {
	runStructureCases(t, []structureCase{
		{
			name: "timeouts_within_their_ranges",
			text: service("stop_timeout: 1h", "drain_timeout: 0s", "health: {readiness_timeout: 1s, interval: 100ms}") +
				"deploy: {readiness_timeout: 1h, drain_timeout: 0s, stop_timeout: 1s}\ntasks: {console: {service: web, command: sh, timeout: 0s}}\n",
		},
		{
			name: "negative_timeout",
			text: keys("deploy:", "  readiness_timeout: -5s"),
			want: []expected{fault(codeValueType, "deploy.readiness_timeout", 9, "is no duration")},
		},
		{
			name: "timeout_above_the_range_of_its_key",
			text: keys("deploy:", "  readiness_timeout: 2h", "  drain_timeout: 61m"),
			want: []expected{
				fault(codeValueInvalid, "deploy.readiness_timeout", 9, "outside the range", "1s to 1h"),
				fault(codeValueInvalid, "deploy.drain_timeout", 10, "outside the range", "0s to 1h"),
			},
		},
		{
			name: "timeout_below_the_range_of_its_key",
			text: service("stop_timeout: 0s", "health:", "  readiness_timeout: 500ms"),
			want: []expected{
				fault(codeValueInvalid, "services.web.stop_timeout", 8, "1s to 1h"),
				fault(codeValueInvalid, "services.web.health.readiness_timeout", 10, "1s to 1h"),
			},
		},
		{
			name: "zero_only_where_the_key_gives_it_a_meaning",
			text: keys("tasks:", "  console: {service: web, command: sh, timeout: 0s}", "secrets:", "  token: {command: get, timeout: 0s}"),
			want: []expected{fault(codeValueInvalid, "secrets.token.timeout", 11, "1s to 10m")},
		},
		{
			name: "stop_timeout_in_whole_seconds",
			text: keys("deploy:", "  stop_timeout: 1500ms"),
			want: []expected{fault(codeValueInvalid, "deploy.stop_timeout", 9, "in whole seconds")},
		},
		{
			name: "timeout_without_a_unit",
			text: service("stop_timeout: 30"),
			want: []expected{fault(codeValueType, "services.web.stop_timeout", 8, "has no unit")},
		},
	})
}

// Spec: CFG-038
func TestStructure_PathsOnTheOperatorMachine(t *testing.T) {
	runStructureCases(t, []structureCase{
		{
			name: "relative_paths",
			text: keys("build: {context: ., dockerfile: docker/Dockerfile}", "secrets: {token: {file: secrets/token}}", "registry: {verify: {key: keys/cosign.pub}}"),
		},
		{
			name: "absolute_path_and_home_directory_where_the_key_permits_them",
			text: server("host: 192.0.2.10", "identity: {file: ~/.ssh/deploy}") +
				"secrets:\n  a: {file: /run/secrets/a}\n  b: {file: ~/.config/b}\n",
		},
		{
			name: "absolute_path_where_the_key_permits_none",
			text: keys("build: {context: /srv/app, dockerfile: /srv/app/Dockerfile}", "registry: {verify: {key: /etc/cosign.pub}}"),
			want: []expected{
				fault(codeValueInvalid, "build.context", 8, "a relative path"),
				fault(codeValueInvalid, "build.dockerfile", 8, "a relative path"),
				fault(codeValueInvalid, "registry.verify.key", 9, "a relative path"),
			},
		},
		{
			name: "relative_identity_file",
			text: server("host: 192.0.2.10", "identity: {file: keys/deploy}"),
			want: []expected{fault(codeValueInvalid, "servers.web-1.identity.file", 8, "an absolute path or a path that starts with ~/")},
		},
		{
			name: "line_break_and_nul_character",
			text: keys("build: {context: \"a\\nb\"}", "secrets: {token: {file: \"a\\0b\"}}"),
			want: []expected{
				fault(codeValueInvalid, "build.context", 8, "without a NUL character and a line break"),
				fault(codeValueInvalid, "secrets.token.file", 9, "without a NUL character and a line break"),
			},
		},
		{
			name: "command_text_is_no_path",
			text: keys("hooks: {pre-deploy: [{run: \"/abs/missing.sh --flag\\n../other.sh\"}]}", "secrets: {token: {command: ../get-token}}"),
		},
	})
}

// Spec: CFG-039
func TestStructure_PathsOnServers(t *testing.T) {
	runStructureCases(t, []structureCase{
		{
			name: "absolute_paths",
			text: service("working_dir: /app", "volumes: [\"uploads:/data/uploads\", \"/srv/data:/data:ro\"]", "secrets: [{source: token, target: token.txt}]"),
		},
		{
			name: "relative_container_path",
			text: service("working_dir: data/uploads"),
			want: []expected{fault(codeValueInvalid, "services.web.working_dir", 8, "an absolute path")},
		},
		{
			name: "component_that_leads_upwards",
			text: service("working_dir: /data/../etc", "volumes:", "  - {source: /srv/../etc, target: /etc/host}"),
			want: []expected{
				fault(codeValueInvalid, "services.web.working_dir", 8, "without a .. component"),
				fault(codeValueInvalid, "services.web.volumes[0].source", 10, "an absolute, normalised path on the server"),
			},
		},
		{
			name: "no_key_for_the_state_directory",
			text: keys("state_dir: /srv/starshift"),
			want: []expected{fault(codeKeyUnknown, "state_dir", 8, "unknown key")},
		},
		{
			name: "target_of_a_secret_file_is_a_file_name_or_an_absolute_path",
			text: service("secrets:", "  - {source: token, target: etc/token}", "  - {source: token, target: /etc/app/token}", "  - {source: token, target: token}"),
			want: []expected{fault(codeValueInvalid, "services.web.secrets[0].target", 9, "a file name without /, or an absolute path")},
		},
	})
}

// Spec: CFG-031
func TestRules(t *testing.T) {
	tests := []struct {
		name     string
		rule     *rule
		accepted []string
		rejected []string
	}{
		{
			name: "server_name", rule: serverNames(),
			accepted: []string{"a", "web-1", "0", strings.Repeat("a", 63)},
			rejected: []string{"", "Web", "web_1", "-web", "web-", "web.1", strings.Repeat("a", 64)},
		},
		{
			name: "secret_name", rule: secretNames(),
			accepted: []string{"token", "_t", "DB_PASSWORD", "a1", strings.Repeat("a", 64)},
			rejected: []string{"", "1x", "db-password", "a.b", "a b", strings.Repeat("a", 65)},
		},
		{
			name: "host", rule: hosts(),
			accepted: []string{"203.0.113.10", "2001:db8::20", "web1.example.com", "my_alias", strings.Repeat("a", 253)},
			rejected: []string{"", "-oProxyCommand=id", "web1.example.com; reboot", "[2001:db8::20]", "user@host", "a b", strings.Repeat("a", 254)},
		},
		{
			name: "user", rule: users(),
			accepted: []string{"deploy", "_svc", "0day", "a.b-c"},
			rejected: []string{"", "-deploy", ".deploy", "deploy user", "a@b", strings.Repeat("a", 33)},
		},
		{
			name: "jump_server", rule: jumps(),
			accepted: []string{"bastion.example.com", "deploy@bastion.example.com", "deploy@bastion:2222", "[2001:db8::1]", "deploy@[2001:db8::1]:22"},
			rejected: []string{"", "@bastion", "deploy@", "bastion:0", "bastion:70000", "bastion:22:22", "[bastion]", "[2001:db8::1]:x", "a b@c", "2001:db8::1"},
		},
		{
			name: "repository", rule: repositories(),
			accepted: []string{"app", "shop/app", "registry.example.com/shop/app", "localhost:5000/app", "registry.example.com:5000/a/b_c/d-e", "a__b/c.d"},
			rejected: []string{"", "app:1.4", "app@sha256:" + strings.Repeat("a", 64), "https://registry.example.com/app", "Shop/App", "Registry.example.com/app", "a//b", "/app", "app/", "a_-b", "-app"},
		},
		{
			name: "image_reference", rule: images(),
			accepted: []string{"postgres:17.2", "app", "ghcr.io/owner/app:v1@sha256:" + strings.Repeat("0", 64), "Registry.example.com/app:1", "app@sha512:" + strings.Repeat("f", 128)},
			rejected: []string{"", "app:", "app:a b", "app@sha256:abc", "app@sha256:" + strings.Repeat("0", 63), "app@sha512:" + strings.Repeat("0", 64), "app@md5:" + strings.Repeat("0", 32), "app@" + strings.Repeat("0", 64), "https://x/app", "App:1", "a:b:c"},
		},
		{
			name: "image_reference_with_a_digest", rule: pinnedImages(),
			accepted: []string{"caddy@sha256:" + strings.Repeat("0", 64), "registry.example.com/caddy:2.11@sha256:" + strings.Repeat("a", 64)},
			rejected: []string{"caddy", "caddy:2.11", "caddy@sha256:" + strings.Repeat("A", 64)},
		},
		{
			name: "registry_address", rule: registryAddresses(),
			accepted: []string{"registry.example.com", "registry.example.com:5000", "ghcr.io", "192.0.2.1:5000", "localhost", "[2001:db8::1]:5000", "docker.io"},
			rejected: []string{"", "https://registry.example.com", "registry.example.com/v2", "registry.example.com:", "registry.example.com:0", "2001:db8::1", "a..b", "-a.example"},
		},
		{
			name: "relative_path", rule: relativePaths(),
			accepted: []string{".", "Dockerfile", "deploy/files/app.conf", "../shared/Dockerfile", "~/app.conf", "a b"},
			rejected: []string{"", "/srv/app", "a\nb", "a\x00b", "a\rb"},
		},
		{
			name: "identity_file", rule: identityFiles(),
			accepted: []string{"/home/deploy/.ssh/id_ed25519", "~/.ssh/deploy", "/a b/%h"},
			rejected: []string{"", "keys/deploy", "~deploy/.ssh/key", "/a\tb", "/a\nb"},
		},
		{
			name: "server_path", rule: serverPaths(),
			accepted: []string{"/", "/app", "/data/uploads/", "/a/./b", "/a/..b"},
			rejected: []string{"", "data/uploads", "/data/../etc", "/..", "/a\nb", "/a\x00b"},
		},
		{
			name: "mount_target", rule: mountTargets(),
			accepted: []string{"/data", "/var/lib/postgresql/data"},
			rejected: []string{"/", "data", "/data/", "/a//b", "/a/./b", "/a/../b", ""},
		},
		{
			name: "secret_target", rule: secretTargets(),
			accepted: []string{"token", "client.p12", "/etc/myapp/signing.pem", "/token"},
			rejected: []string{"", "etc/token", "/etc/app/", "/etc/../token", "/etc/./token", ".", "..", "a\nb"},
		},
		{
			name: "volume_entry", rule: volumeEntries(),
			accepted: []string{"uploads:/app/public/uploads", "/srv/certs:/etc/ssl/corporate:ro", "pg_data-1:/data:rw", "0:/data", strings.Repeat("a", 40) + ":/data"},
			rejected: []string{"", "/data", "./data:/data", "data/x:/data", "cache:/cache:nocopy", "a:/b:ro:x", "uploads:data", "uploads:/", "/srv/../etc:/etc/host", "Legacy.vol:/data", "_a:/data", strings.Repeat("a", 41) + ":/data"},
		},
		{
			name: "file_mode", rule: fileModes(),
			accepted: []string{"0444", "644", "0000", "1777"},
			rejected: []string{"", "44", "00444", "0888", "rw-r--r--", "0o644"},
		},
		{
			name: "host_name_of_a_route", rule: routeHosts(),
			accepted: []string{"example.com", "shop.example.com", "localhost", "xn--bcher-kva.example", "192.0.2.1", "2001:db8::1", "Example.COM"},
			rejected: []string{"", "example.com:8443", "https://example.com", "example.com/", "example.com.", "*.example.com", "-a.example.com", "a-.example.com", "[2001:db8::1]", "a..b", strings.Repeat("a", 64) + ".example.com", "fe80::1%eth0"},
		},
		{
			name: "path_prefix", rule: pathPrefixes(),
			accepted: []string{"/api", "/assets/v2", "/a.b/c_d/e-f/~g", "/" + strings.Repeat("a", 254)},
			rejected: []string{"", "/", "api", "/api/", "/a b", "/a//b", "/a?b", "/" + strings.Repeat("a", 255)},
		},
		{
			name: "address_or_range", rule: addressRanges(),
			accepted: []string{"192.0.2.1", "192.0.2.0/24", "2001:db8::1", "2001:db8::/32", "0.0.0.0/0"},
			rejected: []string{"", "192.0.2.300", "10.0.0.0/33", "example.com", "192.0.2.1:80", "fe80::1%eth0"},
		},
		{
			name: "trusted_proxy", rule: trustedProxies(),
			accepted: []string{"10.0.0.0/8", "192.0.2.1", "2001:db8:1::/48"},
			rejected: []string{"0.0.0.0/0", "::/0", "proxy.example.com"},
		},
		{
			name: "address_of_a_published_port", rule: bindAddresses(),
			accepted: []string{"10.0.0.5", "fd00:10::5", "0.0.0.0", "::", "127.0.0.1", "203.0.113.5"},
			rejected: []string{"", "224.0.0.1", "ff02::1", "255.255.255.255", "[::1]", "192.0.2.1:53", "10.0.0.0/8", "fe80::1%eth0", "localhost"},
		},
		{
			name: "address_of_the_metrics_listener", rule: internalAddresses(),
			accepted: []string{"127.0.0.1", "::1", "10.0.0.5", "172.16.0.1", "192.168.1.1", "fd00:10::5", "fe80::1", "169.254.1.1"},
			rejected: []string{"", "203.0.113.5", "0.0.0.0", "::", "2001:db8::1", "public", "172.32.0.1"},
		},
		{
			name: "header_of_an_access_log_entry", rule: loggedHeaders(),
			accepted: []string{"User-Agent", "Referer", "X-Request-ID"},
			rejected: []string{"", "Cookie", "cookie", "Set-Cookie", "AUTHORIZATION", "Proxy-Authorization", "X Header", "X_Header"},
		},
		{
			name: "status_of_the_probe", rule: statuses(),
			accepted: []string{"200", "100", "599", "200-399", "204-204"},
			rejected: []string{"", "99", "600", "200-", "-200", "500-200", "ok", "200-399-401", "0200"},
		},
		{
			name: "stop_signal", rule: signals(),
			accepted: []string{"SIGTERM", "SIGINT", "SIGQUIT", "SIGUSR1", "SIGRTMIN+3"},
			rejected: []string{"", "SIG", "TERM", "sigterm", "SIGKILL", "SIGSTOP", "15"},
		},
		{
			name: "restart_policy", rule: restartPolicies(),
			accepted: []string{"no", "always", "unless-stopped", "on-failure", "on-failure:1", "on-failure:100"},
			rejected: []string{"", "never", "on-failure:", "on-failure:0", "on-failure:101", "on-failure:01", "false"},
		},
		{
			name: "user_of_the_container_process", rule: userSpecs(),
			accepted: []string{"app", "1000", "1000:1000", "app:staff"},
			rejected: []string{"", "app:", ":staff", "a:b:c", "app user", "app:sta ff"},
		},
		{
			name: "percentage", rule: percentages(),
			accepted: []string{"1%", "50%", "100%"},
			rejected: []string{"", "0%", "101%", "50", "50 %", "5.5%", "050%"},
		},
		{
			name: "variable_passed_to_a_command", rule: passedVariables(),
			accepted: []string{"SECRET_STORE_TOKEN", "AWS_*", "_x"},
			rejected: []string{"", "*", "AWS-*", "1X", "A**", "*_TOKEN"},
		},
		{
			name: "json_pointer", rule: jsonPointers(),
			accepted: []string{"", "/data/username", "/a~0b/c~1d", "/"},
			rejected: []string{"data/token", "/a~", "/a~2"},
		},
		{
			name: "email_address", rule: emailAddresses(),
			accepted: []string{"ops@example.com", "a.b+c@example.org"},
			rejected: []string{"", "ops", "ops@", "@example.com", "a b@example.com", "a@b@example.com", "ops@exa mple.com"},
		},
		{
			name: "https_url", rule: httpsURLs(),
			accepted: []string{"https://acme.example.com/directory", "https://localhost:14000/dir"},
			rejected: []string{"", "http://acme.example.com/directory", "https://", "https:///directory", "https://a b", "acme.example.com"},
		},
		{
			name: "value_of_a_dns_provider", rule: dnsValues(),
			accepted: []string{"", "eu", "example.com", "a b", "ünïcode"},
			rejected: []string{"a{b}", "a\\b", "a\"b", "a`b", "a\nb", "a\tb"},
		},
		{
			name: "global_options_of_the_ingress", rule: globalOptions(),
			accepted: []string{"", "order example_filter first", "# admin off\norder a first\n", "administrator x"},
			rejected: []string{"admin off", "order a first\n  auto_https off\n", "\tservers {\n}", strings.Repeat("a", 16<<10+1)},
		},
		{
			name: "volume_source", rule: volumeSources(),
			accepted: []string{"uploads", "Legacy.vol", "/srv/data", "a", "/"},
			rejected: []string{"", "./data", "data/x", "/srv/../etc", "/srv/./data", "/srv//data", "/srv/data/", "-a", "a b"},
		},
		{
			name: "size_of_a_log_file", rule: logSizes(),
			accepted: []string{"20m", "1m", "1024k", "1g"},
			rejected: []string{"", "20", "20M", "1023k", "0m", "20mb", "1.5m", "m"},
		},
		{
			name: "docker_network", rule: networkNames(),
			accepted: []string{"monitoring", "shop-production-default", "a_b.c"},
			rejected: []string{"", "bridge", "host", "none", "starshift-edge", "-a", "a b"},
		},
		{
			name: "cache_entry", rule: cacheEntries(),
			accepted: []string{"type=registry,ref=registry.example.com/app:cache", "type=local,dest=.cache", "type=gha", "registry.example.com/app:cache"},
			rejected: []string{"", "type=inline", "type=s3,region=eu", "ref=x,type=azblob"},
		},
		{
			name: "hook_point", rule: among("a hook point", hookPoints()...),
			accepted: hookPoints(),
			rejected: []string{"", "before-deploy", "pre_deploy", "pre_update", "Pre-Deploy"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.rule.accepted == "" {
				t.Errorf("rule: got no description of what it accepts, want one")
			}
			for _, text := range tt.accepted {
				if !tt.rule.accepts(text) {
					t.Errorf("accepts(%q): got false, want true", text)
				}
			}
			for _, text := range tt.rejected {
				if tt.rule.accepts(text) {
					t.Errorf("accepts(%q): got true, want false", text)
				}
			}
		})
	}
}

// A file mode is written in quotes or as a block scalar. Without quotes
// it is an error that shows the quoted form: other readers of YAML take
// such a value as a number, and not all as the same one, so that a file
// which passed through one of them would state other permissions.
//
// Spec: CFG-007, SCT-017, DAT-031
func TestStructure_FileModeInQuotes(t *testing.T) {
	const source = "secrets:\n  api_key: {environment: API_KEY}\n"
	unquoted := func(path, text string) []expected {
		return []expected{{severity: SeverityError, code: codeValueType, path: path, line: 10, contains: []string{"quote this value", text}, hint: `"` + text + `"`}}
	}
	tests := []struct {
		name string
		text string
		want []expected
	}{
		{name: "mode_of_a_secret_file_in_double_quotes", text: service("image: nginx", "secrets:", `  - {source: api_key, mode: "0440"}`) + source},
		{name: "mode_of_a_secret_file_in_single_quotes", text: service("image: nginx", "secrets:", "  - {source: api_key, mode: '0440'}") + source},
		{
			// Case CFG-007-7.
			name: "mode_of_a_secret_file_without_quotes",
			text: service("image: nginx", "secrets:", "  - {source: api_key, mode: 0400}") + source,
			want: unquoted("services.web.secrets[0].mode", "0400"),
		},
		{
			// The value is refused for how it is written before its
			// content is looked at: a number that a reader of YAML made
			// of a mode is reported in the same way.
			name: "number_without_quotes_that_is_no_mode",
			text: service("image: nginx", "secrets:", "  - {source: api_key, mode: 256}") + source,
			want: unquoted("services.web.secrets[0].mode", "256"),
		},
		{name: "mode_of_a_provisioned_file_in_quotes", text: service("image: nginx", "files:", `  - {content: hello, target: /etc/motd, mode: "0644"}`)},
		{
			name: "mode_of_a_provisioned_file_without_quotes",
			text: service("image: nginx", "files:", "  - {content: hello, target: /etc/motd, mode: 0644}"),
			want: unquoted("services.web.files[0].mode", "0644"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := decodeText(t, tt.text, "1.4.0")
			compare(t, diags, tt.want)
		})
	}
}
