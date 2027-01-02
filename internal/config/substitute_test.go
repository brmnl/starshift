package config

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// variables returns a lookup over a fixed set of variables.
func variables(set map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := set[name]
		return value, ok
	}
}

// resolveText loads a text as the file starshift.yaml and runs the steps 5
// and 6 of the order of evaluation for the environment default with the
// given variables. It returns the effective configuration and its
// warnings, or nil and every diagnostic.
func resolveText(t *testing.T, text string, set map[string]string) (*Effective, Diagnostics) {
	t.Helper()
	return resolveIn(t, text, DefaultEnvironment, set)
}

// resolveIn does the same for a declared environment: it merges the entry
// of the environment over the base configuration, substitutes the
// variables and checks the substituted values. The rules about the
// relationships of the effective configuration, step 10, are not run, so
// that a test of the merge or of the substitution needs no complete
// configuration; validateIn runs them.
func resolveIn(t *testing.T, text, environment string, set map[string]string) (*Effective, Diagnostics) {
	t.Helper()
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	before := dump(cfg.Document)
	r := &report{file: cfg.Source.Name}
	document, removed := cfg.substituted(environment, variables(set), r)
	if after := dump(cfg.Document); after != before {
		t.Fatalf("document of the file after the merge and the substitution:\n got %s\nwant %s", after, before)
	}
	r.diags.sortByPosition()
	if r.diags.HasErrors() {
		return nil, r.diags
	}
	if _, found := document.Entry(keyEnvironments); found {
		t.Fatalf("effective configuration: got the key environments, want none")
	}
	return &Effective{Environment: environment, Document: document, Removed: removed, Warnings: r.diags}, r.diags
}

// validateIn loads a text as the file starshift.yaml and resolves the
// effective configuration of an environment with every step, the rules
// about its relationships included. It returns the effective configuration
// and its warnings, or nil and every diagnostic.
func validateIn(t *testing.T, text, environment string, set map[string]string) (*Effective, Diagnostics) {
	t.Helper()
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	before := dump(cfg.Document)
	effective, err := cfg.Resolve(environment, variables(set))
	if after := dump(cfg.Document); after != before {
		t.Fatalf("document of the file after Resolve:\n got %s\nwant %s", after, before)
	}
	if err == nil {
		if effective == nil || effective.Document == nil || effective.Environment != environment {
			t.Fatalf("Resolve: got neither the effective configuration of %s nor an error", environment)
		}
		if effective.Warnings.HasErrors() {
			t.Fatalf("Resolve: got an effective configuration with errors %v", effective.Warnings)
		}
		return effective, effective.Warnings
	}
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("Resolve: got error %v (%T), want an *InvalidError", err, err)
	}
	if effective != nil || !invalid.Diagnostics.HasErrors() || invalid.Source.Name != testFile {
		t.Fatalf("Resolve: got configuration %t and error %+v, want only an *InvalidError with an error", effective != nil, invalid)
	}
	return nil, invalid.Diagnostics
}

// Spec: CFG-016
func TestExpand(t *testing.T) {
	set := map[string]string{"NAME": "value", "EMPTY": "", "_x9": "under", "HOME": "/home/user", "A": "1", "B": "2"}
	tests := []struct {
		name string
		text string
		want string
		// names are the variables that the text refers to.
		names []string
		// codes are the codes of the problems. The text is then unchanged.
		codes []string
		// parts are parts of the message of the first problem.
		parts []string
	}{
		{name: "no_reference", text: "plain text", want: "plain text"},
		{name: "empty_text", text: "", want: ""},
		{name: "set", text: "${NAME}", want: "value", names: []string{"NAME"}},
		{name: "set_and_empty", text: "${EMPTY}", want: "", names: []string{"EMPTY"}},
		{name: "not_set", text: "${MISSING}", names: []string{"MISSING"}, codes: []string{codeVariableUnset}, parts: []string{"the variable MISSING is not set"}},
		{name: "name_with_underscore_and_digits", text: "${_x9}", want: "under", names: []string{"_x9"}},

		{name: "default_or_empty_when_set", text: "${NAME:-text}", want: "value", names: []string{"NAME"}},
		{name: "default_or_empty_when_empty", text: "${EMPTY:-text}", want: "text", names: []string{"EMPTY"}},
		{name: "default_or_empty_when_not_set", text: "${MISSING:-text}", want: "text", names: []string{"MISSING"}},
		{name: "default_when_set", text: "${NAME-text}", want: "value", names: []string{"NAME"}},
		{name: "default_when_empty", text: "${EMPTY-text}", want: "", names: []string{"EMPTY"}},
		{name: "default_when_not_set", text: "${MISSING-text}", want: "text", names: []string{"MISSING"}},
		{name: "empty_default", text: "a${MISSING:-}b", want: "ab", names: []string{"MISSING"}},

		{name: "required_or_empty_when_set", text: "${NAME:?message}", want: "value", names: []string{"NAME"}},
		{
			name: "required_or_empty_when_empty", text: "${EMPTY:?give a value}", names: []string{"EMPTY"},
			codes: []string{codeVariableRequired}, parts: []string{"the variable EMPTY is empty: give a value"},
		},
		{
			name: "required_or_empty_when_not_set", text: "${MISSING:?give a value}", names: []string{"MISSING"},
			codes: []string{codeVariableRequired}, parts: []string{"the variable MISSING is not set: give a value"},
		},
		{name: "required_when_set", text: "${NAME?message}", want: "value", names: []string{"NAME"}},
		{name: "required_when_empty", text: "${EMPTY?message}", want: "", names: []string{"EMPTY"}},
		{
			name: "required_when_not_set", text: "${MISSING?give a value}", names: []string{"MISSING"},
			codes: []string{codeVariableRequired}, parts: []string{"the variable MISSING is not set: give a value"},
		},
		{
			name: "required_without_a_message", text: "${MISSING:?}", names: []string{"MISSING"},
			codes: []string{codeVariableRequired}, parts: []string{"the variable MISSING is not set"},
		},

		{name: "several_references_with_text_around_them", text: "a-${A}-b-${B}-c", want: "a-1-b-2-c", names: []string{"A", "B"}},
		{name: "same_variable_twice", text: "${A}${A}", want: "11", names: []string{"A"}},
		{name: "references_side_by_side", text: "${A}${B}", want: "12", names: []string{"A", "B"}},
		{name: "text_is_literal_and_ends_at_the_first_brace", text: "${MISSING:-a${A}b}", want: "a${Ab}", names: []string{"MISSING"}},
		{name: "text_keeps_dollars", text: "${MISSING:-$$ $HOME}", want: "$$ $HOME", names: []string{"MISSING"}},
		{name: "text_keeps_colons_and_spaces", text: "${MISSING:-a: b -c ?d}", want: "a: b -c ?d", names: []string{"MISSING"}},
		{name: "text_that_starts_with_a_hyphen", text: "${MISSING--x}", want: "-x", names: []string{"MISSING"}},

		{name: "escaped_dollar", text: "a$$b", want: "a$b"},
		{name: "escaped_reference", text: "$${HOME}", want: "${HOME}"},
		{name: "escaped_dollar_before_a_reference", text: "$$${A}", want: "$1", names: []string{"A"}},
		{name: "four_dollars", text: "$$$$", want: "$$"},
		{name: "three_dollars", text: "$$$", want: "$$"},
		{name: "variable_without_braces", text: "echo $HOME", want: "echo $HOME"},
		{name: "dollar_before_a_space", text: "cost: 5$ per unit", want: "cost: 5$ per unit"},
		{name: "dollar_at_the_end", text: "5$", want: "5$"},
		{name: "dollar_alone", text: "$", want: "$"},
		{name: "dollar_before_a_digit", text: "$1", want: "$1"},
		{name: "dollar_before_a_parenthesis", text: "$(id)", want: "$(id)"},
		{name: "closing_brace_alone", text: "a}b", want: "a}b"},

		{name: "empty_braces", text: "${}", codes: []string{codeVariableMalformed}, parts: []string{"malformed", "followed by no name"}},
		{name: "name_that_starts_with_a_digit", text: "${1X}", codes: []string{codeVariableMalformed}, parts: []string{"malformed", "starts with a letter or an underscore"}},
		{name: "no_closing_brace", text: "${NAME", codes: []string{codeVariableMalformed}, parts: []string{"malformed", "has no closing }"}},
		{name: "no_closing_brace_after_text", text: "a ${NAME:-text", codes: []string{codeVariableMalformed}, parts: []string{"has no closing }"}},
		{name: "open_brace_at_the_end", text: "a${", codes: []string{codeVariableMalformed}, parts: []string{"has no closing }"}},
		{name: "name_with_a_hyphen_first", text: "${-x}", codes: []string{codeVariableMalformed}, parts: []string{"starts with a letter or an underscore"}},
		{name: "space_in_the_braces", text: "${ NAME }", codes: []string{codeVariableMalformed}, parts: []string{"starts with a letter or an underscore"}},
		{name: "space_after_the_name", text: "${NAME }", codes: []string{codeVariableMalformed}, parts: []string{"the name NAME is followed by none of"}},
		{name: "colon_alone", text: "${NAME:}", codes: []string{codeVariableMalformed}, parts: []string{"the name NAME is followed by none of"}},
		{name: "operator_of_another_notation", text: "${NAME:+text}", codes: []string{codeVariableMalformed}, parts: []string{"the name NAME is followed by none of"}},
		{name: "dot_in_the_name", text: "${NAME.x}", codes: []string{codeVariableMalformed}, parts: []string{"the name NAME is followed by none of"}},
		{name: "nested_reference", text: "${${A}}", codes: []string{codeVariableMalformed}, parts: []string{"starts with a letter or an underscore"}},
		{
			name: "every_problem_is_found", text: "${MISSING} ${} ${OTHER} ${1X}", names: []string{"MISSING", "OTHER"},
			codes: []string{codeVariableUnset, codeVariableMalformed, codeVariableUnset, codeVariableMalformed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := expand(tt.text, variables(set))
			var codes []string
			for _, p := range got.problems {
				codes = append(codes, p.code)
			}
			if !slices.Equal(codes, tt.codes) {
				t.Fatalf("problems: got %v (%+v), want %v", codes, got.problems, tt.codes)
			}
			want := tt.want
			if len(tt.codes) > 0 {
				want = tt.text
			}
			if got.text != want {
				t.Errorf("text: got %q, want %q", got.text, want)
			}
			if !slices.Equal(got.variables, tt.names) {
				t.Errorf("variables: got %v, want %v", got.variables, tt.names)
			}
			for _, part := range tt.parts {
				if !strings.Contains(got.problems[0].message, part) {
					t.Errorf("message: got %q, want it to contain %q", got.problems[0].message, part)
				}
			}
		})
	}
}

// Spec: CFG-016, CFG-036
func TestExpand_ReadsOnlyTheVariablesOfReferences(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "escaped_reference", text: "$${HOME} and a$$b"},
		{name: "variable_without_braces", text: "echo $HOME"},
		{name: "malformed_reference", text: "${HOME"},
		{name: "text_of_a_default", text: "${A:-${HOME}}", want: []string{"A"}},
		{name: "each_reference_once", text: "${A} ${B:-x} ${A}", want: []string{"A", "B", "A"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var read []string
			expand(tt.text, func(name string) (string, bool) {
				read = append(read, name)
				return "", true
			})
			if !slices.Equal(read, tt.want) {
				t.Errorf("variables read: got %v, want %v", read, tt.want)
			}
		})
	}
}

// Spec: CFG-016
func TestExpand_ResultIsNotScannedAgain(t *testing.T) {
	set := map[string]string{"A": "${B} $$ ${", "B": "never"}
	got := expand("x ${A} y", variables(set))
	if got.text != "x ${B} $$ ${ y" || len(got.problems) != 0 {
		t.Errorf("expand: got %q and problems %+v, want the value of A as it is", got.text, got.problems)
	}
}

// service returns a configuration whose service web has the given lines,
// each indented as a key of the service.
func service(lines ...string) string {
	text := "version: 1\nproject: myapp\nservers:\n  web-1:\n    host: 192.0.2.10\nservices:\n  web:\n"
	for _, line := range lines {
		text += "    " + line + "\n"
	}
	return text
}

// Spec: CFG-016
func TestResolve_Substitution(t *testing.T) {
	tests := []struct {
		name string
		// written is the value of the variable VALUE of the service web.
		written string
		set     map[string]string
		want    string
	}{
		{name: "default_when_not_set", written: "${LOG_LEVEL:-info}", want: "info"},
		{name: "default_when_set", written: "${LOG_LEVEL:-info}", set: map[string]string{"LOG_LEVEL": "debug"}, want: "debug"},
		{name: "default_only_when_not_set_and_the_variable_is_empty", written: "${REGION-eu}", set: map[string]string{"REGION": ""}, want: ""},
		{name: "variable_without_braces", written: "echo $HOME", set: map[string]string{"HOME": "/home/user"}, want: "echo $HOME"},
		{name: "escaped_reference", written: "$${HOME}", set: map[string]string{"HOME": "/home/user"}, want: "${HOME}"},
		{name: "escaped_dollar", written: "a$$b", want: "a$b"},
		{name: "dollar_before_a_space", written: `"cost: 5$ per unit"`, want: "cost: 5$ per unit"},
		{name: "reference_in_double_quotes", written: `"https://${APP_DOMAIN}/"`, set: map[string]string{"APP_DOMAIN": "example.org"}, want: "https://example.org/"},
		{name: "reference_in_single_quotes", written: `'${A} and ${B}'`, set: map[string]string{"A": "1", "B": "2"}, want: "1 and 2"},
		{name: "reference_in_a_block_scalar", written: "|\n        first ${A}\n        second", set: map[string]string{"A": "1"}, want: "first 1\nsecond\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effective, diags := resolveText(t, service("environment:", "  VALUE: "+tt.written), tt.set)
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			if got := lookup(t, effective.Document, "services", "web", "environment", "VALUE").Text; got != tt.want {
				t.Errorf("effective value: got %q, want %q", got, tt.want)
			}
		})
	}
}

// Spec: CFG-016
func TestResolve_RequiredVariableThatIsNotSet(t *testing.T) {
	text := service("environment:", `  PUBLIC_URL: "https://${APP_DOMAIN:?set APP_DOMAIN to the public host name}/"`)
	effective, diags := resolveText(t, text, nil)
	if effective != nil {
		t.Fatalf("Resolve: got an effective configuration, want an error")
	}
	compare(t, diags, []expected{{
		severity: SeverityError, code: codeVariableRequired, path: "services.web.environment.PUBLIC_URL", line: 9,
		contains: []string{"APP_DOMAIN", "set APP_DOMAIN to the public host name"},
	}})
	want := `starshift.yaml:9:19: error: services.web.environment.PUBLIC_URL: the variable APP_DOMAIN is not set: set APP_DOMAIN to the public host name`
	if got := diags[0].String(); got != want {
		t.Errorf("diagnostic:\n got %s\nwant %s", got, want)
	}
}

// Spec: CFG-016
func TestResolve_MalformedReference(t *testing.T) {
	tests := []struct {
		name    string
		written string
	}{
		{name: "empty_braces", written: `"${}"`},
		{name: "name_that_starts_with_a_digit", written: `"${1X}"`},
		{name: "no_closing_brace", written: `"${VAR"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := resolveText(t, service("image: "+tt.written), map[string]string{"VAR": "set"})
			compare(t, diags, []expected{{
				severity: SeverityError, code: codeVariableMalformed, path: "services.web.image", line: 8,
				contains: []string{"the variable reference is malformed"},
			}})
			if !strings.Contains(diags[0].Hint, "${NAME:-text}") || !strings.Contains(diags[0].Hint, "$$") {
				t.Errorf("hint: got %q, want it to state the forms", diags[0].Hint)
			}
		})
	}
}

// Spec: CFG-017
func TestResolve_ValuesThatAreNeverSubstituted(t *testing.T) {
	text := service(
		"stateful: true",
		"pre_update:",
		"  - backup ${TARGET} $$",
		"  - run: dump ${TARGET} $$",
		"    name: dump-${STAGE}",
		"labels:",
		"  ${STAGE}: \"${STAGE}\"",
	) +
		"secrets:\n" +
		"  token:\n" +
		"    command: printf '%s' \"${TOKEN}\" $$\n" +
		"    pass_environment: [\"${STAGE}_TOKEN\"]\n" +
		"hooks:\n" +
		"  pre-deploy:\n" +
		"    - echo ${HOME} $$\n" +
		"    - run: echo ${HOME} $$\n" +
		"      name: notify-${STAGE}\n" +
		"aliases:\n" +
		"  tail: \"logs --services ${SVC} $$\"\n"

	var read []string
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	effective, err := cfg.Resolve(DefaultEnvironment, func(name string) (string, bool) {
		read = append(read, name)
		if name == "STAGE" {
			return "prod", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Resolve: got error %v, want none: TOKEN, HOME, TARGET and SVC are not set and never read", err)
	}
	if len(effective.Warnings) != 0 {
		t.Errorf("warnings: got %v, want none: the variable TOKEN is not referred to", effective.Warnings)
	}
	tests := []struct {
		name string
		path []string
		want string
	}{
		{name: "hook_entry_written_as_a_string", path: []string{"hooks", "pre-deploy", "0"}, want: "echo ${HOME} $$"},
		{name: "run_of_a_hook_entry", path: []string{"hooks", "pre-deploy", "1", "run"}, want: "echo ${HOME} $$"},
		{name: "other_key_of_a_hook_entry", path: []string{"hooks", "pre-deploy", "1", "name"}, want: "notify-prod"},
		{name: "command_of_a_secret", path: []string{"secrets", "token", "command"}, want: `printf '%s' "${TOKEN}" $$`},
		{name: "other_key_of_a_secret", path: []string{"secrets", "token", "pass_environment", "0"}, want: "prod_TOKEN"},
		{name: "pre_update_entry_written_as_a_string", path: []string{"services", "web", "pre_update", "0"}, want: "backup ${TARGET} $$"},
		{name: "run_of_a_pre_update_entry", path: []string{"services", "web", "pre_update", "1", "run"}, want: "dump ${TARGET} $$"},
		{name: "other_key_of_a_pre_update_entry", path: []string{"services", "web", "pre_update", "1", "name"}, want: "dump-prod"},
		{name: "value_under_aliases", path: []string{"aliases", "tail"}, want: "logs --services ${SVC} $$"},
		{name: "key", path: []string{"services", "web", "labels", "${STAGE}"}, want: "prod"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := valueAt(t, effective.Document, tt.path...).node.Text; got != tt.want {
				t.Errorf("effective value: got %q, want %q", got, tt.want)
			}
		})
	}
	if slices.ContainsFunc(read, func(name string) bool { return name != "STAGE" }) {
		t.Errorf("variables read: got %v, want only STAGE", read)
	}
}

// Spec: CFG-017
func TestLoad_ReferenceInAKeyThatIsNeverSubstituted(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []expected
	}{
		{
			name: "project",
			text: "version: 1\nproject: ${NAME}\n",
			want: []expected{{
				severity: SeverityError, code: codeVariableNotAllowed, path: "project", line: 2,
				contains: []string{"variable substitution is not allowed in project"},
			}},
		},
		{
			name: "project_with_text_around_the_reference",
			text: "version: 1\nproject: \"app-${STAGE:-dev}\"\n",
			want: []expected{{severity: SeverityError, code: codeVariableNotAllowed, path: "project", line: 2}},
		},
		{
			name: "version",
			text: "version: ${FORMAT}\nproject: app\n",
			want: []expected{{
				severity: SeverityError, code: codeVariableNotAllowed, path: "version", line: 1,
				contains: []string{"variable substitution is not allowed in version"},
			}},
		},
		{
			name: "minimum_tool_version",
			text: "version: 1\nminimum_tool_version: \"${MINIMUM}\"\nproject: app\n",
			want: []expected{{
				severity: SeverityError, code: codeVariableNotAllowed, path: "minimum_tool_version", line: 2,
				contains: []string{"variable substitution is not allowed in minimum_tool_version"},
			}},
		},
		{
			name: "all_three_are_reported_in_one_run",
			text: "version: ${FORMAT}\nminimum_tool_version: ${MINIMUM}\nproject: ${NAME}\n",
			want: []expected{
				{severity: SeverityError, code: codeVariableNotAllowed, path: "version", line: 1},
				{severity: SeverityError, code: codeVariableNotAllowed, path: "minimum_tool_version", line: 2},
				{severity: SeverityError, code: codeVariableNotAllowed, path: "project", line: 3},
			},
		},
		{
			// A "$$" stays as written and is then no character of a name.
			name: "escaped_dollar_in_project",
			text: "version: 1\nproject: app$$\n",
			want: []expected{{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NAME", "app")
			t.Setenv("FORMAT", "1")
			t.Setenv("MINIMUM", "1.0")
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg != nil {
				t.Errorf("decode: got a configuration, want none")
			}
			compare(t, diags, tt.want)
		})
	}
}

// Spec: CFG-017
func TestResolve_SubstitutedValueIsOneScalar(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "map_with_a_line_break", value: "a: b\nc: d"},
		{name: "flow_map", value: "{a: b}"},
		{name: "flow_list", value: "[a, b]"},
		{name: "list_item", value: "- a\n- b"},
		{name: "alias", value: "*anchor"},
		{name: "tag", value: "!!binary aGVsbG8="},
		{name: "comment", value: "a # b"},
		{name: "quotes", value: `say "hi": 'now'`},
		{name: "second_document", value: "---\nproject: other"},
		{name: "reference", value: "${OTHER}"},
	}
	text := service("environment:", "  NOTE: ${NOTE}", `  QUOTED: "<${NOTE}>"`, "command: [bin/server, \"${NOTE}\"]")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effective, diags := resolveText(t, text, map[string]string{"NOTE": tt.value})
			if effective == nil || len(diags) != 0 {
				t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
			}
			web := lookup(t, effective.Document, "services", "web")
			environment := lookup(t, web, "environment")
			command := lookup(t, web, "command")
			if len(effective.Document.Entries) != 4 || len(web.Entries) != 2 || len(environment.Entries) != 2 || len(command.Items) != 2 {
				t.Fatalf("structure: got %s, want the keys and entries of the file", dump(effective.Document))
			}
			for _, tc := range []struct {
				node *Node
				want string
			}{
				{node: lookup(t, environment, "NOTE"), want: tt.value},
				{node: lookup(t, environment, "QUOTED"), want: "<" + tt.value + ">"},
				{node: command.Items[1], want: tt.value},
			} {
				if tc.node.Kind != KindScalar || tc.node.Text != tc.want {
					t.Errorf("effective value: got kind %d and %q, want one scalar %q", tc.node.Kind, tc.node.Text, tc.want)
				}
				if !slices.Equal(tc.node.Variables, []string{"NOTE"}) {
					t.Errorf("variables of the value: got %v, want NOTE", tc.node.Variables)
				}
			}
		})
	}
}

// A value that is not valid UTF-8 could not reach a container as it is:
// the requests to Docker Engine and every record hold UTF-8, and its bytes
// would be replaced by others without a word. Each form of a reference
// that would use the value is an error, which names the variable and the
// key and not the value. A reference that does not use the value is none.
//
// Spec: CFG-017
func TestResolve_ValueThatIsNotUTF8(t *testing.T) {
	set := map[string]string{"NOTE": "caf\xe9"}
	for _, form := range []string{"${NOTE}", "${NOTE:-text}", "${NOTE-text}", "${NOTE:?message}", "${NOTE?message}", "before ${NOTE} after"} {
		t.Run(form, func(t *testing.T) {
			effective, diags := resolveText(t, service("environment:", `  A: "`+form+`"`), set)
			if effective != nil || len(diags) != 1 || diags[0].Code != codeVariableEncoding || diags[0].Path != "services.web.environment.A" {
				t.Fatalf("Resolve: got diagnostics %v, want only the error %s of the key", diags, codeVariableEncoding)
			}
			if text := diags[0].Message; !strings.Contains(text, "NOTE") || strings.Contains(text, "caf") {
				t.Errorf("message: got %q, want the name of the variable and not its value", text)
			}
		})
	}
	t.Run("reference_that_does_not_use_the_value", func(t *testing.T) {
		effective, diags := resolveText(t, service("environment:", `  A: "$${NOTE} ${OTHER:-text}"`), set)
		if effective == nil || len(diags) != 0 {
			t.Errorf("Resolve: got diagnostics %v, want none", diags)
		}
	})
}

// Spec: CFG-017, CFG-031
func TestResolve_SubstitutedValueHasTheTypeOfItsKey(t *testing.T) {
	text := service(
		"port: ${PORT}",
		"init: ${INIT}",
		"stop_timeout: ${STOP}",
		"mem_limit: ${MEMORY}",
		"cpus: \"${CPUS}\"",
		"environment:",
		"  HOST: ${HOST}",
		"image: registry.example/${IMAGE}:${TAG}",
	)
	set := map[string]string{
		"PORT": "8080", "INIT": "true", "STOP": "1m30s", "MEMORY": "512m", "CPUS": "1.5", "HOST": "", "IMAGE": "web", "TAG": "1.10",
	}

	t.Run("values_that_fit", func(t *testing.T) {
		effective, diags := resolveText(t, text, set)
		if effective == nil || len(diags) != 0 {
			t.Fatalf("Resolve: got diagnostics %v, want an effective configuration without any", diags)
		}
		r := &report{file: testFile}
		web := valueAt(t, effective.Document, "services", "web")
		at := func(key string) value { return valueAt(t, web.node, key) }
		port, _ := r.integer(at("port"), "")
		initProcess, _ := r.boolean(at("init"), "")
		stop, _ := r.duration(at("stop_timeout"), defaultSpan(), "")
		memory, _ := r.size(at("mem_limit"), "")
		cpus, _ := r.decimal(at("cpus"), "")
		// A substituted value that is empty is the empty string and no
		// null value.
		host, isString := r.text(valueAt(t, web.node, "environment", "HOST"), "")
		image, _ := r.text(at("image"), "")
		if len(r.diags) != 0 {
			t.Fatalf("typed readers: got %v, want no diagnostics", r.diags)
		}
		if port != 8080 || !initProcess || stop != 90*time.Second || memory != 512<<20 || cpus != "1.5" ||
			host != "" || !isString || image != "registry.example/web:1.10" {
			t.Errorf("typed values: got %d, %t, %s, %d, %q, %q and %q", port, initProcess, stop, memory, cpus, host, image)
		}
	})

	// A value that does not fit is reported after the substitution, with
	// the variable and the key path and without the value.
	misfits := []struct {
		name     string
		variable string
		value    string
		key      string
		code     string
		parts    []string
	}{
		{
			name: "integer", variable: "PORT", value: "eighty", key: "port", code: codeValueType,
			parts: []string{"the value that the reference to the variable PORT gives is no integer"},
		},
		{
			name: "integer_with_a_leading_zero", variable: "PORT", value: "08080", key: "port", code: codeValueType,
			parts: []string{"the variable PORT", "a leading zero is not accepted"},
		},
		{
			name: "empty_integer", variable: "PORT", value: "", key: "port", code: codeValueType,
			parts: []string{"the variable PORT", "is no integer"},
		},
		{
			name: "integer_outside_the_range", variable: "PORT", value: "65536", key: "port", code: codeValueInvalid,
			parts: []string{"the variable PORT", "is not accepted", "an integer from 1 to 65535"},
		},
		{
			name: "boolean", variable: "INIT", value: "yes-please", key: "init", code: codeValueType,
			parts: []string{"the variable INIT", "use true or false"},
		},
		{
			name: "duration", variable: "STOP", value: "90seconds", key: "stop_timeout", code: codeValueType,
			parts: []string{"the variable STOP", "is no duration"},
		},
		{
			name: "duration_outside_the_range", variable: "STOP", value: "86401s", key: "stop_timeout", code: codeValueInvalid,
			parts: []string{"the variable STOP", "outside the range", "1s to 1h"},
		},
		{
			name: "size", variable: "MEMORY", value: "512megabytes", key: "mem_limit", code: codeValueType,
			parts: []string{"the variable MEMORY", "is no size"},
		},
		{
			name: "size_outside_the_range", variable: "MEMORY", value: "1024KiB", key: "mem_limit", code: codeValueInvalid,
			parts: []string{"the variable MEMORY", "is not accepted", "a size of 6MiB or more"},
		},
		{
			name: "decimal_number", variable: "CPUS", value: "1,5000", key: "cpus", code: codeValueType,
			parts: []string{"the variable CPUS", "is no decimal number"},
		},
		{
			name: "string_outside_the_pattern", variable: "TAG", value: "not a tag", key: "image", code: codeValueInvalid,
			parts: []string{"the references to the variables IMAGE and TAG give", "is not accepted", "an image reference"},
		},
	}
	for _, tt := range misfits {
		t.Run(tt.name, func(t *testing.T) {
			changed := map[string]string{}
			for name, value := range set {
				changed[name] = value
			}
			changed[tt.variable] = tt.value
			effective, diags := resolveText(t, text, changed)
			if effective != nil {
				t.Fatalf("Resolve: got an effective configuration, want an error")
			}
			compare(t, diags, []expected{{
				severity: SeverityError, code: tt.code, path: "services.web." + tt.key, line: diags[0].Line, contains: tt.parts,
			}})
			if d := diags[0]; tt.value != "" && strings.Contains(d.String(), tt.value) {
				t.Errorf("diagnostic: got %q, want it without the value %q", d.String(), tt.value)
			}
		})
	}

	t.Run("several_variables_are_named", func(t *testing.T) {
		_, diags := resolveText(t, service("port: ${HIGH}${LOW}"), map[string]string{"HIGH": "80", "LOW": "x"})
		compare(t, diags, []expected{{
			severity: SeverityError, code: codeValueType, path: "services.web.port", line: 8,
			contains: []string{"the value that the references to the variables HIGH and LOW give is no integer"},
		}})
	})

	t.Run("scalar_where_the_key_takes_a_map", func(t *testing.T) {
		_, diags := resolveText(t, service("health: ${HEALTH}"), map[string]string{"HEALTH": "{path: /up}"})
		compare(t, diags, []expected{{
			severity: SeverityError, code: codeValueType, path: "services.web.health", line: 8,
			contains: []string{"the variable HEALTH", "is one scalar", "required is a map"},
		}})
	})

	// A string field takes what a substitution gives as it is, also a text
	// that needs quotes when it is written in the file.
	for _, word := range []string{"no", "yes", "null", "~", "true", "0777"} {
		t.Run("string_"+word, func(t *testing.T) {
			effective, _ := resolveText(t, service("environment:", "  HOST: ${HOST}", "labels:", "  note: ${HOST:-"+word+"}"), map[string]string{"HOST": word})
			if effective == nil {
				t.Fatalf("Resolve: got no effective configuration, want one")
			}
			r := &report{file: testFile}
			host, _ := r.text(valueAt(t, effective.Document, "services", "web", "environment", "HOST"), "")
			note, _ := r.text(valueAt(t, effective.Document, "services", "web", "labels", "note"), "")
			if host != word || note != word || len(r.diags) != 0 {
				t.Errorf("text: got %q, %q and diagnostics %v, want %q twice and no diagnostics", host, note, r.diags, word)
			}
		})
	}
}

// Spec: CFG-017
func TestResolve_OnlyTheEffectiveConfigurationIsSubstituted(t *testing.T) {
	text := "version: 1\n" +
		"project: myapp\n" +
		"image: registry.example/${BASE_IMAGE}\n" +
		"servers:\n" +
		"  web-1: {host: \"${BASE_HOST}\"}\n" +
		"  old-1: {host: \"${OLD_HOST}\"}\n" +
		"services:\n" +
		"  web:\n" +
		"    environment:\n" +
		"      TOKEN_URL: ${BASE_TOKEN_URL}\n" +
		"      REGION: ${REGION}\n" +
		"    command: [bin/server, \"${BASE_FLAG}\"]\n" +
		"environments:\n" +
		"  staging:\n" +
		"    image: registry.example/${STAGING_IMAGE}\n" +
		"    servers:\n" +
		"      old-1: null\n" +
		"    services:\n" +
		"      web:\n" +
		"        environment:\n" +
		"          TOKEN_URL: ${STAGING_URL}\n" +
		"        command: [bin/server]\n" +
		"  production:\n" +
		"    services:\n" +
		"      web:\n" +
		"        environment:\n" +
		"          TOKEN_URL: ${PROD_TOKEN_URL}\n" +
		"          BROKEN: \"${\"\n"
	set := map[string]string{"BASE_HOST": "192.0.2.10", "REGION": "eu", "STAGING_IMAGE": "web-staging", "STAGING_URL": "https://staging.example"}

	// The variables of the values that staging replaces or removes, and
	// those of production, are not set and are never read.
	var read []string
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	effective, err := cfg.Resolve("staging", func(name string) (string, bool) {
		read = append(read, name)
		value, ok := set[name]
		return value, ok
	})
	if err != nil {
		t.Fatalf("Resolve: got error %v, want none", err)
	}
	want := `{version: 1, project: myapp, image: registry.example/web-staging, servers: {web-1: {host: "192.0.2.10"}}, ` +
		`services: {web: {environment: {TOKEN_URL: https://staging.example, REGION: eu}, command: [bin/server]}}}`
	if got := dump(written(effective.Document)); got != want {
		t.Errorf("effective configuration without its defaults:\n got %s\nwant %s", got, want)
	}
	slices.Sort(read)
	if want := []string{"BASE_HOST", "REGION", "STAGING_IMAGE", "STAGING_URL"}; !slices.Equal(read, want) {
		t.Errorf("variables read: got %v, want %v", read, want)
	}

	t.Run("the_other_environment_needs_its_own_variables", func(t *testing.T) {
		_, diags := resolveIn(t, text, "production", set)
		var paths []string
		for _, d := range diags {
			paths = append(paths, d.Code+" "+d.Path)
		}
		want := []string{
			codeVariableUnset + " image",
			codeVariableUnset + " servers.old-1.host",
			codeVariableUnset + " services.web.command[1]",
			codeVariableUnset + " environments.production.services.web.environment.TOKEN_URL",
			codeVariableSensitive + " environments.production.services.web.environment.TOKEN_URL",
			codeVariableMalformed + " environments.production.services.web.environment.BROKEN",
		}
		if !slices.Equal(paths, want) {
			t.Errorf("diagnostics:\n got %v\nwant %v", paths, want)
		}
	})
}

// Spec: CFG-018
func TestResolve_UnsetVariablesAreCollected(t *testing.T) {
	text := service(
		"image: registry.example/web:${A}",          // line 8
		"environment:",                              // line 9
		"  REGION: ${B}",                            // line 10
		"  ZONE: ${C:-a}",                           // line 11
		"  EMPTY: ${D}",                             // line 12
		"  BOTH: \"${A}${E}\"",                      // line 13
		"labels: {tier: \"${F:?name the tier}\"}",   // line 14
		"command: [bin/server, --region, \"${B}\"]", // line 15
	)
	_, diags := resolveText(t, text, map[string]string{"D": ""})
	compare(t, diags, []expected{
		{severity: SeverityError, code: codeVariableUnset, path: "services.web.image", line: 8, contains: []string{"the variable A is not set"}},
		{severity: SeverityError, code: codeVariableUnset, path: "services.web.environment.REGION", line: 10, contains: []string{"the variable B is not set"}},
		{severity: SeverityError, code: codeVariableUnset, path: "services.web.environment.BOTH", line: 13, contains: []string{"the variable A is not set"}},
		{severity: SeverityError, code: codeVariableUnset, path: "services.web.environment.BOTH", line: 13, contains: []string{"the variable E is not set"}},
		{severity: SeverityError, code: codeVariableRequired, path: "services.web.labels.tier", line: 14, contains: []string{"the variable F is not set: name the tier"}},
		{severity: SeverityError, code: codeVariableUnset, path: "services.web.command[2]", line: 15, contains: []string{"the variable B is not set"}},
	})
	if want := "set A, or give the reference a default: ${A:-text}"; diags[0].Hint != want {
		t.Errorf("hint: got %q, want %q", diags[0].Hint, want)
	}
}

// Spec: CFG-018
func TestResolve_VariableWithASensitiveName(t *testing.T) {
	text := service(
		"environment:",
		"  DATABASE_PASSWORD: ${DB_PASSWORD}",
		"  API: \"${api_token:-none} ${Region}\"",
		"  TWICE: \"${DB_PASSWORD}${DB_PASSWORD}\"",
		"  UNSET: ${SIGNING_SECRET:-}",
		"  PLAIN: ${REGION}",
		"  ESCAPED: $${DB_PASSWORD}",
	)
	const password = "s3cret-value"
	effective, diags := resolveText(t, text, map[string]string{"DB_PASSWORD": password, "REGION": "eu", "Region": "eu"})
	if effective == nil {
		t.Fatalf("Resolve: got %v, want an effective configuration: a warning does not make it invalid", diags)
	}
	compare(t, diags, []expected{
		{severity: SeverityWarning, code: codeVariableSensitive, path: "services.web.environment.DATABASE_PASSWORD", line: 9, contains: []string{"DB_PASSWORD", "sensitive name"}},
		{severity: SeverityWarning, code: codeVariableSensitive, path: "services.web.environment.API", line: 10, contains: []string{"api_token"}},
		{severity: SeverityWarning, code: codeVariableSensitive, path: "services.web.environment.TWICE", line: 11, contains: []string{"DB_PASSWORD"}},
		{severity: SeverityWarning, code: codeVariableSensitive, path: "services.web.environment.UNSET", line: 12, contains: []string{"SIGNING_SECRET"}},
	})
	for _, d := range diags {
		if !strings.Contains(d.Hint, "secret") {
			t.Errorf("hint: got %q, want it to recommend a secret", d.Hint)
		}
		if strings.Contains(d.String(), password) {
			t.Errorf("diagnostic: got %q, want it without the value of the variable", d.String())
		}
	}
	if got := lookup(t, effective.Document, "services", "web", "environment", "DATABASE_PASSWORD").Text; got != password {
		t.Errorf("effective value: got %q, want the value of the variable", got)
	}
}

// Spec: CFG-018
func TestIsSensitive(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "DB_PASSWORD", want: true},
		{name: "db_password", want: true},
		{name: "MYSQL_PASSWD", want: true},
		{name: "CLIENT_SECRET", want: true},
		{name: "Secrets", want: true},
		{name: "API_TOKEN", want: true},
		{name: "TOKENIZER", want: true},
		{name: "STRIPE_API_KEY", want: true},
		{name: "APIKEY", want: true},
		{name: "AWS_ACCESS_KEY_ID", want: true},
		{name: "SSH_PRIVATE_KEY", want: true},
		{name: "GOOGLE_CREDENTIALS", want: true},
		{name: "LOG_LEVEL", want: false},
		{name: "REGION", want: false},
		{name: "PUBLIC_KEY", want: false},
		{name: "API_URL", want: false},
		{name: "PASS", want: false},
		{name: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isSensitive(tt.name); got != tt.want {
				t.Errorf("isSensitive(%q): got %t, want %t", tt.name, got, tt.want)
			}
		})
	}
}

// Spec: CFG-018
func TestResolve_DiagnosticsHoldNoValueOfAVariable(t *testing.T) {
	const supplied = "tok-9f3a71c2"
	text := service(
		"port: ${API_TOKEN}",
		"environment:",
		"  A: ${API_TOKEN}${MISSING}",
		"  B: \"${API_TOKEN} ${\"",
		"  C: ${API_TOKEN:?}${OTHER:?not set}",
	)
	_, diags := resolveText(t, text, map[string]string{"API_TOKEN": supplied})
	if len(diags) < 5 {
		t.Fatalf("diagnostics: got %v, want the errors and the warnings of four values", diags)
	}
	for _, d := range diags {
		if strings.Contains(d.String(), supplied) {
			t.Errorf("diagnostic: got %q, want it without the value of the variable", d.String())
		}
	}
}

// Spec: CFG-009
func TestResolve_ReferenceInAValueThatCameFromAnAnchor(t *testing.T) {
	text := "version: 1\n" + // line 1
		"project: myapp\n" + // line 2
		"x-env: &env\n" + // line 3
		"  REGION: ${REGION}\n" + // line 4
		"servers:\n" + // line 5
		"  web-1: {host: 192.0.2.10}\n" + // line 6
		"services:\n" + // line 7
		"  web:\n" + // line 8
		"    environment: *env\n" + // line 9
		"  worker:\n" + // line 10
		"    environment:\n" + // line 11
		"      <<: *env\n" + // line 12
		"      QUEUE: default\n" // line 13
	t.Run("not_set", func(t *testing.T) {
		_, diags := resolveText(t, text, nil)
		compare(t, diags, []expected{
			{
				severity: SeverityError, code: codeVariableUnset, path: "services.web.environment.REGION", line: 9,
				contains: []string{"the variable REGION is not set", "the alias on line 9 refers to the anchor on line 3, and the value is written on line 4"},
			},
			{
				severity: SeverityError, code: codeVariableUnset, path: "services.worker.environment.REGION", line: 12,
				contains: []string{"the alias on line 12 refers to the anchor on line 3, and the value is written on line 4"},
			},
		})
	})
	t.Run("set", func(t *testing.T) {
		effective, diags := resolveText(t, text, map[string]string{"REGION": "eu"})
		if effective == nil {
			t.Fatalf("Resolve: got %v, want an effective configuration", diags)
		}
		want := `{web: {environment: {REGION: eu}}, worker: {environment: {QUEUE: default, REGION: eu}}}`
		if got := dump(lookup(t, effective.Document, "services")); got != want {
			t.Errorf("services:\n got %s\nwant %s", got, want)
		}
		// The origin of a substituted value stays known.
		region := valueAt(t, effective.Document, "services", "web", "environment", "REGION")
		if region.alias.Line != 9 || region.anchor.Line != 3 || region.node.Pos.Line != 4 {
			t.Errorf("origin: got alias on line %d, anchor on line %d and value on line %d, want 9, 3 and 4",
				region.alias.Line, region.anchor.Line, region.node.Pos.Line)
		}
	})
}

// Spec: CFG-016
func TestResolve_WithoutALookup(t *testing.T) {
	cfg, _ := decodeText(t, service("image: ${IMAGE:-web:1.4}", "hostname: ${HOST}"), "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got no configuration, want one")
	}
	t.Setenv("HOST", "from-the-process")
	effective, err := cfg.Resolve(DefaultEnvironment, nil)
	var invalid *InvalidError
	if effective != nil || !errors.As(err, &invalid) {
		t.Fatalf("Resolve: got configuration %t and error %v, want an *InvalidError: no variable is set", effective != nil, err)
	}
	compare(t, invalid.Diagnostics, []expected{{severity: SeverityError, code: codeVariableUnset, path: "services.web.hostname", line: 9}})
}

// FuzzExpand checks the substitution syntax against its rule, stated
// independently of the scanner: the same text has a malformed reference for
// both or for neither, and a text without one gives the same result and
// names the same variables.
func FuzzExpand(f *testing.F) {
	seeds := []string{
		"", "plain", "${A}", "${A:-text}", "${A-text}", "${A:?message}", "${A?message}", "${B}", "${B:-text}", "${B-text}",
		"${B:?message}", "${B?message}", "${C}", "${C:-text}", "${C-}", "${C:?}", "${C?message}", "$$", "$${A}", "a$$b", "$$$",
		"echo $HOME", "cost: 5$ per unit", "$", "${}", "${1X}", "${A", "${A:}", "${A:+x}", "${ A }", "${A:-a${B}c}", "${A}${B}${C}",
		"${_}", "${_a1:-}", "$${", "${$}", "${A?}}", "}{$", "\x00${A}\xff", "${A:-\n}", "${É}",
	}
	for _, seed := range seeds {
		f.Add(seed, "value")
	}
	// A value that is not valid UTF-8 is refused where it is used.
	f.Add("${A}", "\xff")
	f.Add("${A:-text}", "\xff")
	// One token of the syntax: an escaped dollar, a reference in one of the
	// five forms, or a "${" that starts none of them.
	token := regexp.MustCompile(`\$\$|\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:-|:\?|-|\?)([^}]*))?\}|\$\{`)
	f.Fuzz(func(t *testing.T, text, value string) {
		// A is set, B is set and empty, and every other variable is not set.
		lookup := func(name string) (string, bool) {
			switch name {
			case "A":
				return value, true
			case "B":
				return "", true
			}
			return "", false
		}
		got := expand(text, lookup)

		var want strings.Builder
		var names []string
		malformed, failed := false, false
		last := 0
		for _, m := range token.FindAllStringSubmatchIndex(text, -1) {
			want.WriteString(text[last:m[0]])
			last = m[1]
			switch text[m[0]:m[1]] {
			case "$$":
				want.WriteByte('$')
			case "${":
				malformed = true
			default:
				name, operator, operand := text[m[2]:m[3]], "", ""
				if m[4] >= 0 {
					operator, operand = text[m[4]:m[5]], text[m[6]:m[7]]
				}
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
				found, set := lookup(name)
				filled := set && found != ""
				switch {
				case operator == "" && !set, operator == ":?" && !filled, operator == "?" && !set:
					failed = true
				case operator == ":-" && !filled, operator == "-" && !set:
					want.WriteString(operand)
				case !utf8.ValidString(found):
					failed = true
				default:
					want.WriteString(found)
				}
			}
		}
		want.WriteString(text[last:])

		gotMalformed := slices.ContainsFunc(got.problems, func(p problem) bool { return p.code == codeVariableMalformed })
		if gotMalformed != malformed {
			t.Fatalf("expand(%q): got malformed %t (%+v), want %t", text, gotMalformed, got.problems, malformed)
		}
		for _, p := range got.problems {
			if p.code == "" || p.message == "" {
				t.Fatalf("expand(%q): got the problem %+v, want a code and a message", text, p)
			}
		}
		// A text whose dollars are all escaped comes back as it was.
		if again := expand(strings.ReplaceAll(text, "$", "$$"), lookup); again.text != text || len(again.problems) != 0 || len(again.variables) != 0 {
			t.Fatalf("expand of the escaped %q: got %q, problems %+v and variables %v, want the text itself", text, again.text, again.problems, again.variables)
		}
		if malformed {
			return
		}
		if !slices.Equal(got.variables, names) {
			t.Fatalf("expand(%q): got the variables %v, want %v", text, got.variables, names)
		}
		if gotFailed := len(got.problems) > 0; gotFailed != failed {
			t.Fatalf("expand(%q): got problems %+v, want an error %t", text, got.problems, failed)
		}
		if failed {
			if got.text != text {
				t.Fatalf("expand(%q): got %q with a problem, want the text as written", text, got.text)
			}
			return
		}
		if got.text != want.String() {
			t.Fatalf("expand(%q): got %q, want %q", text, got.text, want.String())
		}
	})
}
