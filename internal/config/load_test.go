package config

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/version"
)

// decodeText checks a text as the content of the file starshift.yaml. It
// returns the configuration and its warnings, or nil and every diagnostic
// of a file that is not valid.
func decodeText(t *testing.T, text, tool string) (*Config, Diagnostics) {
	t.Helper()
	cfg, err := decode(Source{Name: testFile}, []byte(text), tool)
	if err == nil {
		if cfg == nil {
			t.Fatalf("decode: got neither a configuration nor an error")
		}
		if cfg.Warnings.HasErrors() {
			t.Fatalf("decode: got a configuration with errors %v", cfg.Warnings)
		}
		return cfg, cfg.Warnings
	}
	var invalid *InvalidError
	if !errors.As(err, &invalid) {
		t.Fatalf("decode: got error %v (%T), want an *InvalidError", err, err)
	}
	if cfg != nil {
		t.Fatalf("decode: got a configuration together with the error %v", err)
	}
	if !invalid.Diagnostics.HasErrors() {
		t.Fatalf("decode: got an *InvalidError without an error: %v", invalid.Diagnostics)
	}
	return nil, invalid.Diagnostics
}

// expected is what a test expects of one diagnostic.
type expected struct {
	severity Severity
	code     string
	path     string
	line     int
	contains []string
	// hint is a part of the hint. An empty hint is not checked.
	hint string
}

// compare checks the diagnostics of a file against what is expected, in
// order.
func compare(t *testing.T, got Diagnostics, want []expected) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("diagnostics: got %d (%v), want %d", len(got), got, len(want))
	}
	for i, w := range want {
		d := got[i]
		if d.Severity != w.severity || d.Code != w.code || d.Path != w.path || d.Line != w.line {
			t.Errorf("diagnostic %d: got %v %s for %q on line %d, want %v %s for %q on line %d",
				i, d.Severity, d.Code, d.Path, d.Line, w.severity, w.code, w.path, w.line)
		}
		if d.File != testFile || d.Column < 1 {
			t.Errorf("diagnostic %d: got file %q and column %d, want %q and a column", i, d.File, d.Column, testFile)
		}
		for _, part := range w.contains {
			if !strings.Contains(d.Message, part) {
				t.Errorf("diagnostic %d: got message %q, want it to contain %q", i, d.Message, part)
			}
		}
		if w.hint != "" && !strings.Contains(d.Hint, w.hint) {
			t.Errorf("diagnostic %d: got hint %q, want it to contain %q", i, d.Hint, w.hint)
		}
	}
}

// Spec: CFG-011
func TestLoad_FormatVersion(t *testing.T) {
	notAnInteger := []expected{{severity: SeverityError, code: codeValueType, path: "version", line: 1, contains: []string{"integer", "format version 1"}}}
	noSuchVersion := []expected{{severity: SeverityError, code: codeValueInvalid, path: "version", line: 1, contains: []string{"format version 1"}}}
	tests := []struct {
		name string
		text string
		want []expected
	}{
		{name: "version_1", text: "version: 1\nproject: app\n"},
		{name: "version_1_in_quotes", text: "version: \"1\"\nproject: app\n"},
		{
			name: "missing",
			text: "project: app\n",
			want: []expected{{severity: SeverityError, code: codeKeyMissing, path: "version", line: 1, contains: []string{"required key"}}},
		},
		{
			name: "missing_together_with_another_problem",
			text: "# a file without a version\nproject: My_App\n",
			want: []expected{
				{severity: SeverityError, code: codeKeyMissing, path: "version", line: 2},
				{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2},
			},
		},
		{
			name: "invalid_together_with_another_problem",
			text: "version: one\nproject: My_App\n",
			want: []expected{
				{severity: SeverityError, code: codeValueType, path: "version", line: 1},
				{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2},
			},
		},
		{name: "word", text: "version: one\nproject: app\n", want: notAnInteger},
		{name: "fraction", text: "version: 1.0\nproject: app\n", want: notAnInteger},
		{name: "boolean", text: "version: true\nproject: app\n", want: notAnInteger},
		{name: "leading_zero", text: "version: 01\nproject: app\n", want: notAnInteger},
		{name: "hexadecimal", text: "version: 0x1\nproject: app\n", want: notAnInteger},
		{name: "exponent", text: "version: 1e0\nproject: app\n", want: notAnInteger},
		{name: "plus_sign", text: "version: +1\nproject: app\n", want: notAnInteger},
		{name: "digit_separator", text: "version: 1_0\nproject: app\n", want: notAnInteger},
		{name: "no_value", text: "version:\nproject: app\n", want: notAnInteger},
		{name: "null", text: "version: ~\nproject: app\n", want: notAnInteger},
		{name: "list", text: "version: [1]\nproject: app\n", want: notAnInteger},
		{name: "map", text: "version: {major: 1}\nproject: app\n", want: notAnInteger},
		{name: "zero", text: "version: 0\nproject: app\n", want: noSuchVersion},
		{name: "negative", text: "version: -1\nproject: app\n", want: noSuchVersion},
		{name: "negative_beyond_the_range_of_integers", text: "version: -99999999999999999999\nproject: app\n", want: noSuchVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.3.2")
			compare(t, diags, tt.want)
			if len(tt.want) == 0 && cfg.Version != 1 {
				t.Errorf("format version: got %d, want 1", cfg.Version)
			}
		})
	}
}

// Spec: CFG-011
func TestLoad_FormatVersionThatIsNewer(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		found string
	}{
		{name: "version_2", text: "version: 2\nproject: app\n", found: "2"},
		{name: "version_beyond_the_range_of_integers", text: "version: 99999999999999999999\nproject: app\n", found: "99999999999999999999"},
		{
			name:  "nothing_else_is_reported",
			text:  "version: 2\nproject: My_App\nimage: !!str app\nservices: {}\nservices: {}\n",
			found: "2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decode(Source{Name: testFile}, []byte(tt.text), "1.3.2")
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("decode: got error %v, want an *InvalidError", err)
			}
			// One message names the version found, the newest supported
			// version and the running version.
			compare(t, invalid.Diagnostics, []expected{{
				severity: SeverityError, code: codeUnsupportedVersion, path: "version", line: 1,
				contains: []string{"format version " + tt.found, "starshift 1.3.2", "supports is 1", "a newer starshift is needed"},
			}})
			if !invalid.UnsupportedVersion() {
				t.Errorf("UnsupportedVersion(): got false, want true")
			}
		})
	}
}

// Spec: CFG-012
func TestLoad_MinimumToolVersion(t *testing.T) {
	const key = "minimum_tool_version"
	invalid := []expected{{severity: SeverityError, code: codeValueInvalid, path: key, line: 2, contains: []string{"MAJOR.MINOR", "MAJOR.MINOR.PATCH"}}}
	noString := []expected{{severity: SeverityError, code: codeValueType, path: key, line: 2, contains: []string{"MAJOR.MINOR", "MAJOR.MINOR.PATCH"}}}
	tooOld := func(required, running string) []expected {
		return []expected{{severity: SeverityError, code: codeToolTooOld, path: key, line: 2, contains: []string{"starshift " + required, "running version is " + running}}}
	}
	tests := []struct {
		name  string
		value string
		tool  string
		want  []expected
	}{
		{name: "older_patch_release_of_the_previous_minor_version", value: `"1.4"`, tool: "1.3.2", want: tooOld("1.4.0", "1.3.2")},
		{name: "equal_version", value: `"1.4"`, tool: "1.4.0"},
		{name: "plain_scalar", value: "1.4", tool: "1.4.0"},
		{name: "newer_patch_version", value: `"1.4"`, tool: "1.4.7"},
		{name: "newer_major_version", value: `"1.4"`, tool: "2.0.0"},
		{name: "patch_version_required", value: `"1.4.1"`, tool: "1.4.0", want: tooOld("1.4.1", "1.4.0")},
		{name: "patch_version_met", value: "1.4.1", tool: "1.4.1"},
		{name: "older_major_version", value: `"2.0"`, tool: "1.99.99", want: tooOld("2.0.0", "1.99.99")},
		{name: "parts_are_compared_as_numbers", value: "1.10", tool: "1.9.0", want: tooOld("1.10.0", "1.9.0")},
		{name: "plain_1_10_is_not_read_as_1_1", value: "1.10", tool: "1.10.0"},
		{name: "pre_release_is_lower_than_its_version", value: `"1.4"`, tool: "1.4.0-rc.1", want: tooOld("1.4.0", "1.4.0-rc.1")},
		{name: "pre_release_of_a_newer_version", value: `"1.4"`, tool: "1.5.0-rc.1"},

		{name: "word", value: "latest", tool: "1.4.0", want: invalid},
		{name: "major_version_only", value: `"1"`, tool: "1.4.0", want: invalid},
		{name: "four_parts", value: "1.2.3.4", tool: "1.4.0", want: invalid},
		{name: "leading_v", value: "v1.4", tool: "1.4.0", want: invalid},
		{name: "pre_release", value: "1.4.0-rc.1", tool: "1.4.0", want: invalid},
		{name: "leading_zero", value: `"1.04"`, tool: "1.4.0", want: invalid},
		{name: "letter_in_a_part", value: "1.x", tool: "1.4.0", want: invalid},
		{name: "empty_part", value: "1..4", tool: "1.4.0", want: invalid},
		{name: "negative_part", value: `"-1.4"`, tool: "1.4.0", want: invalid},
		{name: "part_beyond_the_range_of_integers", value: "1.99999999999999999999", tool: "1.4.0", want: invalid},
		{name: "empty_string", value: `""`, tool: "1.4.0", want: invalid},
		{name: "invalid_form_in_a_development_build", value: "latest", tool: version.Development, want: invalid},
		{name: "no_value", value: "", tool: "1.4.0", want: noString},
		{name: "list", value: "[1, 4]", tool: "1.4.0", want: noString},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := "version: 1\n" + key + ": " + tt.value + "\nproject: app\n"
			cfg, diags := decodeText(t, text, tt.tool)
			compare(t, diags, tt.want)
			if got := cfg != nil; got != (len(tt.want) == 0) {
				t.Errorf("configuration is loaded: got %t, want %t", got, len(tt.want) == 0)
			}
		})
	}
}

// Spec: CFG-012
func TestLoad_MinimumToolVersionIsCheckedFirst(t *testing.T) {
	tests := []struct {
		name string
		text string
	}{
		{name: "other_problems_are_not_reported", text: "version: one\nminimum_tool_version: \"9.0\"\nimage: !!str app\nx: 1\nx: 2\n"},
		{name: "before_the_format_version", text: "version: 2\nminimum_tool_version: \"9.0\"\nproject: app\n"},
		{name: "key_at_the_end_of_the_file", text: "project: My_App\nminimum_tool_version: \"9.0\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, diags := decodeText(t, tt.text, "1.4.0")
			if len(diags) != 1 || diags[0].Code != codeToolTooOld {
				t.Fatalf("diagnostics: got %v, want only %s", diags, codeToolTooOld)
			}
			for _, part := range []string{"9.0.0", "1.4.0"} {
				if !strings.Contains(diags[0].Message, part) {
					t.Errorf("message: got %q, want it to name %s", diags[0].Message, part)
				}
			}
		})
	}
}

// Spec: CFG-012, CFG-033
func TestLoad_MinimumToolVersionInADevelopmentBuild(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "higher_than_every_release", value: `"99.0"`},
		{name: "lowest_version", value: `"0.0"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := "version: 1\nminimum_tool_version: " + tt.value + "\nproject: app\n"
			cfg, diags := decodeText(t, text, version.Development)
			if cfg == nil {
				t.Fatalf("configuration: got none and %v, want it loaded", diags)
			}
			compare(t, diags, []expected{{
				severity: SeverityWarning, code: codeToolNotEvaluated, path: "minimum_tool_version", line: 2,
				contains: []string{version.Development, "not checked"},
			}})
		})
	}
}

// Spec: CFG-014
func TestLoad_Project(t *testing.T) {
	allowed := []string{"1 to 32 characters", "lower-case letters a to z", "digits", "hyphens", "starts with a letter", "ends with a letter or a digit"}
	invalid := []expected{{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2, contains: allowed}}
	noString := []expected{{severity: SeverityError, code: codeValueType, path: "project", line: 2, contains: allowed}}
	tests := []struct {
		name  string
		value string
		// project is the name of a valid configuration.
		project string
		want    []expected
	}{
		{name: "one_letter", value: "a", project: "a"},
		{name: "letters", value: "myapp", project: "myapp"},
		{name: "letters_digits_and_hyphens", value: "my-app-2", project: "my-app-2"},
		{name: "two_hyphens_in_a_row", value: "a--b", project: "a--b"},
		{name: "quoted", value: `"shop"`, project: "shop"},
		{name: "32_characters", value: strings.Repeat("a", 32), project: strings.Repeat("a", 32)},
		{name: "reserved_name_as_a_part", value: "starshift-demo", project: "starshift-demo"},

		{name: "upper_case_and_underscore", value: "My_App", want: invalid},
		{name: "33_characters", value: strings.Repeat("a", 33), want: invalid},
		{name: "empty_string", value: `""`, want: invalid},
		{name: "starts_with_a_digit", value: "1app", want: invalid},
		{name: "starts_with_a_hyphen", value: `"-app"`, want: invalid},
		{name: "ends_with_a_hyphen", value: "app-", want: invalid},
		{name: "dot", value: "my.app", want: invalid},
		{name: "space", value: "my app", want: invalid},
		{name: "letter_outside_a_to_z", value: "zürich", want: invalid},
		{name: "line_break", value: "|\n  app", want: invalid},
		{
			name: "variable_reference", value: "${NAME}",
			want: []expected{{
				severity: SeverityError, code: codeVariableNotAllowed, path: "project", line: 2,
				contains: []string{"variable substitution is not allowed in project"},
			}},
		},
		{
			name: "reserved_name", value: "starshift",
			want: []expected{{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2, contains: []string{"starshift", "reserved"}}},
		},
		{name: "no_value", value: "", want: noString},
		{name: "null", value: "null", want: noString},
		{name: "list", value: "[app]", want: noString},
		{name: "map", value: "{name: app}", want: noString},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, "version: 1\nproject: "+tt.value+"\n", "1.4.0")
			compare(t, diags, tt.want)
			if len(tt.want) == 0 && cfg.Project != tt.project {
				t.Errorf("project: got %q, want %q", cfg.Project, tt.project)
			}
		})
	}
}

// Spec: CFG-014
func TestLoad_ProjectIsRequiredAndNotOverridden(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		_, diags := decodeText(t, "version: 1\n", "1.4.0")
		compare(t, diags, []expected{{severity: SeverityError, code: codeKeyMissing, path: "project", line: 1, contains: []string{"required key"}}})
	})
	t.Run("environment_variable_has_no_effect", func(t *testing.T) {
		t.Setenv("STARSHIFT_PROJECT", "other")
		dir := t.TempDir()
		write(t, dir, "starshift.yaml", minimal)
		cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want none", err)
		}
		if cfg.Project != "myapp" {
			t.Errorf("project: got %q, want myapp", cfg.Project)
		}
	})
}

// Spec: CFG-007
func TestLoad_HeaderValuesAreTypedByTheirKeys(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []expected
	}{
		{
			name: "plain_no_as_project",
			text: "version: 1\nproject: no\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "project", line: 2, contains: []string{"quote this value"}}},
		},
		{
			name: "plain_boolean_word_in_upper_case_as_project",
			text: "version: 1\nproject: Yes\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "project", line: 2, contains: []string{"quote this value"}}},
		},
		{
			name: "plain_tilde_as_project",
			text: "version: 1\nproject: ~\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "project", line: 2, contains: []string{"the key has no value"}}},
		},
		{
			name: "plain_null_as_minimum_tool_version",
			text: "version: 1\nminimum_tool_version: Null\nproject: app\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "minimum_tool_version", line: 2, contains: []string{"the key has no value"}}},
		},
		{name: "quoted_no_as_project", text: "version: 1\nproject: \"no\"\n"},
		{name: "quoted_on_as_project", text: "version: 1\nproject: 'on'\n"},
		{
			name: "plain_number_as_project_is_taken_as_written",
			text: "version: 1\nproject: 0777\n",
			want: []expected{{severity: SeverityError, code: codeValueInvalid, path: "project", line: 2, contains: []string{"starts with a letter"}}},
		},
		{
			name: "plain_off_as_minimum_tool_version",
			text: "version: 1\nminimum_tool_version: off\nproject: app\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "minimum_tool_version", line: 2, contains: []string{"quote this value", "MAJOR.MINOR"}}},
		},
		{name: "plain_number_as_minimum_tool_version_is_taken_as_written", text: "version: 1\nminimum_tool_version: 1.10\nproject: app\n"},
		{
			name: "leading_zero_in_version",
			text: "version: 0777\nproject: app\n",
			want: []expected{{
				severity: SeverityError, code: codeValueType, path: "version", line: 1,
				contains: []string{"a leading zero is not accepted", "octal forms are not supported"},
			}},
		},
		{
			name: "hexadecimal_form_in_version",
			text: "version: 0x1\nproject: app\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "version", line: 1, contains: []string{"hexadecimal forms are not supported"}}},
		},
		{
			name: "boolean_word_in_version",
			text: "version: yes\nproject: app\n",
			want: []expected{{severity: SeverityError, code: codeValueType, path: "version", line: 1, contains: []string{"the value is no integer"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The running version is 1.10.0, so that the plain scalar 1.10
			// is met only when it is not read as the number 1.1.
			cfg, diags := decodeText(t, tt.text, "1.10.0")
			compare(t, diags, tt.want)
			if got := cfg != nil; got != (len(tt.want) == 0) {
				t.Errorf("configuration is loaded: got %t, want %t", got, len(tt.want) == 0)
			}
		})
	}
}

// Spec: CFG-010
func TestLoad_ExtensionKeys(t *testing.T) {
	t.Run("content_is_not_validated_and_is_left_out", func(t *testing.T) {
		// What the extension key holds would be an error in every other
		// place: an unknown key, a null value, a boolean word without
		// quotes, a variable reference in a key that takes none.
		text := "x-defaults:\n" +
			"  anything:\n" +
			"  flag: yes\n" +
			"  project: ${NAME}\n" +
			"  nested: {x-more: [1, ~]}\n" +
			"  command: &command [\"bin/worker\"]\n" +
			"x-: text\n" +
			"x-list: [a, b]\n" +
			minimal +
			"tasks:\n  cleanup: {service: web, command: *command}\n"
		cfg, diags := decodeText(t, text, "1.4.0")
		if cfg == nil || len(diags) != 0 {
			t.Fatalf("decode: got configuration %t and diagnostics %v, want a configuration and no diagnostics", cfg != nil, diags)
		}
		for _, e := range cfg.Document.Entries {
			if strings.HasPrefix(e.Key, "x-") {
				t.Errorf("document: got the extension key %q, want none", e.Key)
			}
		}
		// The anchor of an extension key stays usable.
		want := `["bin/worker"]`
		if got := dump(lookup(t, cfg.Document, "tasks", "cleanup", "command")); got != want {
			t.Errorf("value of the alias:\n got %s\nwant %s", got, want)
		}
		if got, want := len(cfg.Document.Entries), 5; got != want {
			t.Errorf("top-level keys: got %d, want %d", got, want)
		}
	})
	t.Run("document_without_extension_keys_is_kept_as_it_is", func(t *testing.T) {
		cfg, _ := decodeText(t, minimal, "1.4.0")
		if cfg == nil {
			t.Fatalf("decode: got no configuration, want one")
		}
		if got, want := dump(cfg.Document), `{version: 1, project: myapp, servers: {web-1: {host: 192.0.2.10}}, services: {web: {}}}`; got != want {
			t.Errorf("document:\n got %s\nwant %s", got, want)
		}
	})
	t.Run("key_that_only_holds_the_prefix_elsewhere_is_no_extension_key", func(t *testing.T) {
		_, diags := decodeText(t, minimal+"ax-b: 1\nX-c: 2\n", "1.4.0")
		compare(t, diags, []expected{
			{severity: SeverityError, code: codeKeyUnknown, path: "ax-b", line: 8, contains: []string{"unknown key"}},
			{severity: SeverityError, code: codeKeyUnknown, path: "X-c", line: 9, contains: []string{"unknown key"}},
		})
	})

	// The content of an extension key follows the accepted subset and the
	// limits.
	rejected := []struct {
		name string
		text string
		code string
		line int
	}{
		{name: "duplicate_key", text: minimal + "x-a:\n  k: 1\n  k: 2\n", code: codeDuplicateKey, line: 10},
		{name: "explicit_tag", text: minimal + "x-a: !!binary aGVsbG8=\n", code: codeTag, line: 8},
		{name: "nesting_beyond_the_limit", text: minimal + "x-a: " + strings.Repeat("[", 32) + strings.Repeat("]", 32) + "\n", code: codeLimitDepth, line: 8},
		{name: "extension_key_twice", text: minimal + "x-a: 1\nx-a: 2\n", code: codeDuplicateKey, line: 9},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg != nil || len(diags) != 1 || diags[0].Code != tt.code || diags[0].Line != tt.line {
				t.Errorf("decode: got configuration %t and diagnostics %v, want only %s on line %d", cfg != nil, diags, tt.code, tt.line)
			}
		})
	}
}

// Spec: CFG-015
func TestLoad_MinimalConfiguration(t *testing.T) {
	t.Run("version_project_one_server_and_one_service", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "starshift.yaml", minimal)
		cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
		if err != nil {
			t.Fatalf("Load: got error %v, want none", err)
		}
		if cfg.Version != 1 || cfg.Project != "myapp" || len(cfg.Warnings) != 0 {
			t.Errorf("Load: got version %d, project %q and warnings %v, want 1, myapp and none", cfg.Version, cfg.Project, cfg.Warnings)
		}
		want := `{version: 1, project: myapp, servers: {web-1: {host: 192.0.2.10}}, services: {web: {}}}`
		if got := dump(cfg.Document); got != want {
			t.Errorf("document:\n got %s\nwant %s", got, want)
		}
	})
	t.Run("version_and_project_are_required", func(t *testing.T) {
		_, diags := decodeText(t, "servers:\n  web-1:\n    host: 192.0.2.10\nservices:\n  web: {}\n", "1.4.0")
		compare(t, diags, []expected{
			{severity: SeverityError, code: codeKeyMissing, path: "version", line: 1},
			{severity: SeverityError, code: codeKeyMissing, path: "project", line: 1},
		})
	})
}

// Spec: CFG-006
func TestLoad_FileBeyondTheSizeLimit(t *testing.T) {
	tests := []struct {
		name string
		size int64
		// code is empty for a file that is read.
		code string
	}{
		{name: "2_MiB", size: 2 << 20, code: codeLimitSize},
		{name: "1_MiB_and_one_byte", size: 1<<20 + 1, code: codeLimitSize},
		{name: "1_MiB", size: 1 << 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "starshift.yaml", padded(int(tt.size)))
			cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
			if tt.code == "" {
				if err != nil || cfg == nil {
					t.Fatalf("Load: got error %v, want a configuration", err)
				}
				return
			}
			var invalid *InvalidError
			if !errors.As(err, &invalid) || cfg != nil {
				t.Fatalf("Load: got configuration %t and error %v, want an *InvalidError", cfg != nil, err)
			}
			if len(invalid.Diagnostics) != 1 || invalid.Diagnostics[0].Code != tt.code {
				t.Fatalf("diagnostics: got %v, want only %s", invalid.Diagnostics, tt.code)
			}
			for _, part := range []string{"1 MiB", strconv.FormatInt(tt.size, 10) + " bytes"} {
				if !strings.Contains(invalid.Diagnostics[0].Message, part) {
					t.Errorf("message: got %q, want it to contain %q", invalid.Diagnostics[0].Message, part)
				}
			}
		})
	}
}

// Spec: CFG-034
func TestInvalidError(t *testing.T) {
	tests := []struct {
		name string
		text string
		// want is the text of the error.
		want string
		// unsupported is true for a format version that is not supported.
		unsupported bool
	}{
		{
			name: "one_error",
			text: "version: [1\n",
			want: "starshift.yaml:2:1: error: YAML syntax error: did not find expected ',' or ']' while parsing a flow sequence",
		},
		{
			name: "two_errors",
			text: "version: 1\nproject: starshift\nproject: other\n",
			want: "starshift.yaml:2:10: error: project: the project name starshift is reserved (and 1 more error)",
		},
		{
			name: "three_errors",
			text: "version: 1\nproject: starshift\nproject: other\nproject: third\n",
			want: "starshift.yaml:2:10: error: project: the project name starshift is reserved (and 2 more errors)",
		},
		{
			name: "unsupported_format_version",
			text: "version: 3\nproject: app\n",
			want: "starshift.yaml:1:10: error: version: the file has the format version 3; the newest format version that " +
				"starshift 1.4.0 supports is 1; a newer starshift is needed (install a newer version of starshift)",
			unsupported: true,
		},
		{
			name: "unmet_minimum_tool_version",
			text: "version: 1\nproject: app\nminimum_tool_version: \"2.1\"\n",
			want: "starshift.yaml:3:23: error: minimum_tool_version: this file requires starshift 2.1.0 or newer; " +
				"the running version is 1.4.0 (upgrade starshift to 2.1.0 or newer)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decode(Source{Name: testFile}, []byte(tt.text), "1.4.0")
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("decode: got error %v (%T), want an *InvalidError", err, err)
			}
			if got := err.Error(); got != tt.want {
				t.Errorf("Error():\n got %s\nwant %s", got, tt.want)
			}
			if got := invalid.UnsupportedVersion(); got != tt.unsupported {
				t.Errorf("UnsupportedVersion(): got %t, want %t", got, tt.unsupported)
			}
			if invalid.Source.Name != testFile {
				t.Errorf("source: got %q, want %q", invalid.Source.Name, testFile)
			}
		})
	}
}

// A template file is found like a plain file, and its rendered output is
// loaded like the content of one.
func TestLoad_TemplateFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "starshift.yaml.tmpl", minimal)
	cfg, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
	if err != nil {
		t.Fatalf("Load: got error %v, want a configuration", err)
	}
	if cfg.Source.Name != "starshift.yaml.tmpl" || !cfg.Source.Template || cfg.Project != "myapp" {
		t.Errorf("Load: got the source %+v and the project %q, want the template file and myapp", cfg.Source, cfg.Project)
	}
}

// snapshot lists every file below dir with its mode, size and modification
// time.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries = append(entries, fmt.Sprintf("%s %v %d %s", path, info.Mode(), info.Size(), info.ModTime()))
		return nil
	})
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	return entries
}

// Spec: CFG-036
func TestLoad_ChangesNoFile(t *testing.T) {
	// Command text in the configuration is data during loading.
	text := minimal +
		"secrets:\n  token:\n    command: touch created-by-a-secret\n" +
		"hooks:\n  pre-deploy:\n    - run: touch created-by-a-hook\n" +
		"aliases:\n  ship: deploy --yes\n"
	tests := []struct {
		name  string
		file  string
		text  string
		valid bool
	}{
		{name: "valid_configuration", file: "starshift.yaml", text: text, valid: true},
		{name: "invalid_configuration", file: "starshift.yaml", text: text + "project: other\n"},
		{name: "template_file", file: "starshift.yaml.tmpl", text: text, valid: true},
		{name: "template_file_with_an_error", file: "starshift.yaml.tmpl", text: text + "{{ env \"NOT_SET\" }}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tt.file, tt.text)
			write(t, dir, ".starshift/known_hosts", "")
			before := snapshot(t, dir)
			_, err := Load(t.Context(), Options{Dir: dir, ToolVersion: "1.4.0"})
			if got := err == nil; got != tt.valid {
				t.Errorf("Load succeeds: got %t (%v), want %t", got, err, tt.valid)
			}
			after := snapshot(t, dir)
			if strings.Join(before, "\n") != strings.Join(after, "\n") {
				t.Errorf("files of the project:\n got %v\nwant %v", after, before)
			}
		})
	}
}

// Spec: CFG-036
func TestPackage_ImportsNothingThatActs(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("list the files of the package: %v", err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		t.Run(file, func(t *testing.T) {
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", file, err)
			}
			for _, spec := range parsed.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatalf("import path %s: %v", spec.Path.Value, err)
				}
				// Loading starts no process and opens no connection. The
				// package net/netip only reads the text of an address.
				switch {
				case path == "net/netip":
				case path == "os/exec", path == "os/signal", path == "syscall", path == "plugin", path == "net", strings.HasPrefix(path, "net/"):
					t.Errorf("import: got %q, want no package that starts a process or opens a connection", path)
				}
				// The YAML library is read in one file only.
				if strings.HasPrefix(path, "go.yaml.in/") && file != "parse.go" {
					t.Errorf("import: got %q in %s, want it in parse.go only", path, file)
				}
			}
		})
	}
}

// Spec: CFG-036
func TestLoad_EndsWhenTheContextIsDone(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "starshift.yaml", minimal)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cfg, err := Load(ctx, Options{Dir: dir})
	if cfg != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Load: got configuration %t and error %v, want none and context.Canceled", cfg != nil, err)
	}
}

// wellFormed checks that every diagnostic names the file and carries a
// severity, a code and a message, and that the diagnostics stand in the
// order of their positions.
func wellFormed(t *testing.T, diags Diagnostics) {
	t.Helper()
	for i, d := range diags {
		if d.File != testFile || d.Code == "" || d.Message == "" || (d.Severity != SeverityError && d.Severity != SeverityWarning) {
			t.Fatalf("diagnostic: got %+v, want file, severity, code and message", d)
		}
		if i > 0 && (d.Line < diags[i-1].Line || (d.Line == diags[i-1].Line && d.Column < diags[i-1].Column)) {
			t.Fatalf("diagnostics: got %v before %v, want the order of their positions", diags[i-1], d)
		}
	}
}

// FuzzDecode checks the whole way from the text of a file to a
// configuration: it never panics, it returns a configuration or an
// *InvalidError with at least one diagnostic of the severity error, and a
// configuration that it returns is within the limits. The structural
// validation runs on every input: on the file as a whole, and on the
// effective configuration of each environment after the substitution. A
// configuration that is returned has a valid structure, and no diagnostic
// holds the value of a variable. No input takes longer than a limit that is
// far above the time of any valid file: one that is reached is a hang.
//
// Spec: SEC-032
func FuzzDecode(f *testing.F) {
	seeds := []string{
		"",
		minimal,
		"version: 1\nproject: app\nminimum_tool_version: \"1.4\"\n",
		"version: 1\nproject: app\nminimum_tool_version: \"9.9.9\"\n",
		"version: 1\nproject: app\nminimum_tool_version: latest\n",
		"version: 2\nproject: app\n",
		"version: one\nproject: My_App\n",
		"version: 1\nproject: starshift\n",
		"project: &p app\nversion: 1\nname: *p\n",
		"base: &base {version: 1, project: app}\n<<: *base\n",
		"version: [1]\nproject: {a: b}\nminimum_tool_version: [1, 4]\n",
		"version: 1\nversion: 1\nproject: app\n",
		"version: !!int 1\nproject: app\n",
		"version: 1\nproject: app\n---\nversion: 1\n",
		"version: 99999999999999999999\nproject: " + strings.Repeat("a", 33) + "\n",
		nestedFlow(33),
		aliasBomb(),
		minimal + "x-env: &env {A: \"${A}\", B: \"${BB:-b}\"}\nlabels: *env\nhooks:\n  pre-deploy:\n    - echo ${HOME} $$\n",
		minimal + "image: \"${\"\naliases: {tail: \"logs ${SVC}\"}\nenvironments:\n  staging:\n    image: \"${IMAGE}\"\n",
		minimal + "environments:\n  staging: {confirm: true, services: {web: {port: 80}, api: null}, servers: null}\n  production: {}\n",
		minimal + "x-s: &s {a: {b: 1}}\nlabels: *s\nenvironments:\n  a: {labels: {a: {c: [~]}, <<: *s}}\n  b: *s\n",
		minimal + "environments: {Prod_1: {project: other}, default: , x: [a]}\n",
		minimal + "helth: 1\nservices_: {}\nx-a: {b: ~}\ndeploy: {keep_releases: 0, readiness_timeout: \"${T}\", stop_timeout: 5$$}\n",
		service("port: ${PORT}", "tls: off", "routes: [{hosts: [a.example.com], tls: {mode: files, key: {secret: k}}}]", "volumes: [\"a:/b:ro\", {source: a}]"),
		"name: shop\nservices: {web: {ports: [\"80:80\"], x-note: 1}}\nnetworks: {}\nvolumes: {}\n",
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	// The configurations of the golden tests use every key of the index.
	folder, names := fixtures(f)
	for _, name := range names {
		text, err := fs.ReadFile(folder, name)
		if err != nil {
			f.Fatalf("read %s: got error %v, want none", name, err)
		}
		f.Add(text)
	}
	// The configurations of the golden tests of the built-in defaults use
	// each kind of service.
	withDefaults := os.DirFS(defaultsDir)
	names, err := fs.Glob(withDefaults, "*.yaml")
	if err != nil || len(names) == 0 {
		f.Fatalf("list %s: got %d configurations and error %v, want the configurations", defaultsDir, len(names), err)
	}
	for _, name := range names {
		text, err := fs.ReadFile(withDefaults, name)
		if err != nil {
			f.Fatalf("read %s: got error %v, want none", name, err)
		}
		f.Add(text)
	}
	// The value that every variable has. No diagnostic may hold it.
	const variableValue = "a: [b]\n- value of "
	const limit = 30 * time.Second
	f.Fuzz(func(t *testing.T, data []byte) {
		start := time.Now()
		defer func() {
			if passed := time.Since(start); passed > limit {
				t.Errorf("loading of %d bytes: took %v, want at most %v", len(data), passed, limit)
			}
		}()
		cfg, err := decode(Source{Name: testFile}, data, "1.4.0")
		if err != nil {
			var invalid *InvalidError
			if cfg != nil || !errors.As(err, &invalid) || !invalid.Diagnostics.HasErrors() {
				t.Fatalf("decode: got configuration %t and error %v, want only an *InvalidError with an error", cfg != nil, err)
			}
			if invalid.Error() == "" {
				t.Fatalf("Error(): got an empty text")
			}
			wellFormed(t, invalid.Diagnostics)
			// A file whose structure is not valid is validated further
			// for its valid parts. It never has an effective
			// configuration.
			if partial := invalid.Partial; partial != nil {
				names := partial.Environments
				if len(names) == 0 {
					names = []string{DefaultEnvironment}
				}
				for _, name := range names {
					effective, err := partial.Resolve(name, func(name string) (string, bool) { return variableValue + name, len(name)%2 == 0 })
					var further *InvalidError
					if effective != nil || !errors.As(err, &further) {
						t.Fatalf("Resolve(%q) of a file that is not valid: got configuration %t and error %v, want only an *InvalidError", name, effective != nil, err)
					}
					wellFormed(t, further.Diagnostics)
					for _, d := range further.Diagnostics {
						if strings.Contains(d.String(), variableValue) {
							t.Fatalf("Resolve(%q): got the diagnostic %q, want it without the value of a variable", name, d.String())
						}
					}
				}
			}
			return
		}
		wellFormed(t, cfg.Warnings)
		if cfg == nil || cfg.Document == nil {
			t.Fatalf("decode: got neither a configuration with its document nor an error")
		}
		if len(data) > maxSize {
			t.Fatalf("decode: got a configuration from %d bytes, want an error beyond %d bytes", len(data), maxSize)
		}
		if cfg.Warnings.HasErrors() {
			t.Fatalf("warnings: got an error among %v", cfg.Warnings)
		}
		if cfg.Version != FormatVersion || !isName(cfg.Project) || cfg.Project == reservedProjectName {
			t.Fatalf("configuration: got version %d and project %q, want version %d and a valid name", cfg.Version, cfg.Project, FormatVersion)
		}
		values, depth := measure(cfg.Document)
		if values > maxValues || depth > maxDepth {
			t.Fatalf("document: got %d values and %d levels, want at most %d and %d", values, depth, maxValues, maxDepth)
		}

		// A configuration that is returned has a valid structure: the
		// validation of its document finds nothing.
		again := &structure{report: &report{file: testFile}, schema: newSchema()}
		again.file(top(cfg.Document))
		if again.report.diags.HasErrors() {
			t.Fatalf("structure of a configuration that was returned: got %v, want no error", again.report.diags)
		}

		// Every environment has an effective configuration or diagnostics.
		// Without an entry, the effective configuration has the structure
		// of the document, whatever the variables hold.
		names := cfg.Environments
		if len(names) == 0 {
			names = []string{DefaultEnvironment}
		}
		for _, name := range names {
			effective, err := cfg.Resolve(name, func(name string) (string, bool) { return variableValue + name, len(name)%2 == 0 })
			if err != nil {
				var invalid *InvalidError
				if effective != nil || !errors.As(err, &invalid) || !invalid.Diagnostics.HasErrors() {
					t.Fatalf("Resolve(%q): got configuration %t and error %v, want only an *InvalidError with an error", name, effective != nil, err)
				}
				wellFormed(t, invalid.Diagnostics)
				for _, d := range invalid.Diagnostics {
					if strings.Contains(d.String(), variableValue) {
						t.Fatalf("Resolve(%q): got the diagnostic %q, want it without the value of a variable", name, d.String())
					}
				}
				continue
			}
			wellFormed(t, effective.Warnings)
			if effective == nil || effective.Document == nil || effective.Warnings.HasErrors() {
				t.Fatalf("Resolve(%q): got neither an effective configuration without errors nor an error", name)
			}
			if _, found := effective.Document.Entry(keyEnvironments); found {
				t.Fatalf("Resolve(%q): got the key environments in the effective configuration", name)
			}
			// What the file holds of the effective configuration is within
			// the limits of the document. The built-in defaults stand
			// beside it: each is marked, has no place in the file, and is
			// of the form of its key.
			held := written(effective.Document)
			if merged, levels := measure(held); merged > values || levels > depth {
				t.Fatalf("Resolve(%q): got %d values and %d levels, want at most the %d and %d of the document", name, merged, levels, values, depth)
			}
			if problem := faultOfDefaults(top(effective.Document), newSchema()); problem != "" {
				t.Fatalf("Resolve(%q): got a default that is not sound: %s", name, problem)
			}
			if len(cfg.Environments) > 0 {
				continue
			}
			base := without(cfg.Document, func(key string) bool { return key == keyEnvironments })
			if got, want := shape(held), shape(base); got != want {
				t.Fatalf("structure of the effective configuration without its defaults:\n got %s\nwant %s", got, want)
			}
		}
		if _, err := cfg.Resolve("not-declared", nil); !errors.As(err, new(*SelectionError)) {
			t.Fatalf("Resolve of an environment that is not declared: got error %v, want a *SelectionError", err)
		}
	})
}

// shape writes the structure of a value: its keys and the kinds of its
// values, without the text of a scalar.
func shape(n *Node) string {
	switch n.Kind {
	case KindMap:
		parts := make([]string, 0, len(n.Entries))
		for _, e := range n.Entries {
			parts = append(parts, strconv.Quote(e.Key)+": "+shape(e.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case KindList:
		parts := make([]string, 0, len(n.Items))
		for _, item := range n.Items {
			parts = append(parts, shape(item))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return "scalar"
	}
}
