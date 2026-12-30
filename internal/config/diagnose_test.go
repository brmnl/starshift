package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// found is one diagnostic that a test expects: its severity, its code and
// its line.
type found struct {
	severity Severity
	code     string
	line     int
}

// foundIn returns the diagnostics as the tests compare them.
func foundIn(diags Diagnostics) []found {
	all := make([]found, 0, len(diags))
	for _, d := range diags {
		all = append(all, found{severity: d.Severity, code: d.Code, line: d.Line})
	}
	return all
}

// Spec: CFG-041
// Spec: CFG-018
func TestDiagnose(t *testing.T) {
	// The values of the service web start on line 8.
	references := service(
		"image: example/${NAME}:1.0",
		"environment:",
		"  REQUIRED: ${REGION:?set REGION to the region}",
		"  REQUIRED_WHEN_UNSET: ${ZONE?set ZONE}",
		"  WITH_DEFAULT: ${LEVEL:-info}",
		"  MALFORMED: ${1X}",
		"  DB_PASSWORD: ${DB_PASSWORD}",
		"  PORT: ${PORT}",
	)
	tests := []struct {
		name       string
		text       string
		set        map[string]string
		allowUnset bool
		want       []found
	}{
		{
			name: "valid_configuration",
			text: minimal,
		},
		{
			name: "every_variable_set",
			text: references,
			set:  map[string]string{"NAME": "web", "REGION": "eu", "ZONE": "a", "DB_PASSWORD": "example", "PORT": "8080"},
			want: []found{
				{SeverityError, codeVariableMalformed, 13},
				{SeverityWarning, codeVariableSensitive, 14},
			},
		},
		{
			name: "references_to_variables_that_are_not_set",
			text: references,
			want: []found{
				{SeverityError, codeVariableUnset, 8},
				{SeverityError, codeVariableRequired, 10},
				{SeverityError, codeVariableRequired, 11},
				{SeverityError, codeVariableMalformed, 13},
				{SeverityError, codeVariableUnset, 14},
				{SeverityWarning, codeVariableSensitive, 14},
				{SeverityError, codeVariableUnset, 15},
			},
		},
		{
			name:       "references_to_variables_that_are_not_set_are_allowed",
			text:       references,
			allowUnset: true,
			want: []found{
				{SeverityWarning, codeVariableUnset, 8},
				{SeverityWarning, codeVariableRequired, 10},
				{SeverityWarning, codeVariableRequired, 11},
				{SeverityError, codeVariableMalformed, 13},
				{SeverityWarning, codeVariableUnset, 14},
				{SeverityWarning, codeVariableSensitive, 14},
				{SeverityWarning, codeVariableUnset, 15},
			},
		},
		{
			name:       "empty_variable_counts_as_set",
			text:       references,
			set:        map[string]string{"NAME": "web", "REGION": "", "ZONE": "", "DB_PASSWORD": "", "PORT": "8080"},
			allowUnset: true,
			want: []found{
				{SeverityError, codeVariableRequired, 10},
				{SeverityError, codeVariableMalformed, 13},
				{SeverityWarning, codeVariableSensitive, 14},
			},
		},
		{
			name:       "value_of_a_set_variable_is_checked",
			text:       service("port: ${PORT}", "stop_timeout: ${STOP}"),
			set:        map[string]string{"PORT": "eighty"},
			allowUnset: true,
			want: []found{
				{SeverityError, codeValueType, 8},
				{SeverityWarning, codeVariableUnset, 9},
			},
		},
		{
			// The rules about the relationships find no value in a field
			// with a reference to a variable that is not set.
			name: "field_with_a_reference_is_checked_for_its_value",
			text: service("servers: [\"${SERVER}\"]", "secrets:", "  - ${SECRET_NAME}"),
			want: []found{
				{SeverityError, codeNoServer, 8},
				{SeverityError, codeVariableUnset, 8},
				{SeverityError, codeVariableUnset, 10},
				{SeverityWarning, codeVariableSensitive, 10},
			},
		},
		{
			name:       "field_with_a_reference_is_not_checked_for_its_value",
			text:       service("servers: [\"${SERVER}\"]", "secrets:", "  - ${SECRET_NAME}"),
			allowUnset: true,
			want: []found{
				{SeverityWarning, codeVariableUnset, 8},
				{SeverityWarning, codeVariableUnset, 10},
				{SeverityWarning, codeVariableSensitive, 10},
			},
		},
		{
			// An error of the rules at another field stays an error.
			name:       "error_at_another_field_stays",
			text:       service("servers: [\"${SERVER}\"]", "environment:", "  API_KEY: { secret: api_key }"),
			allowUnset: true,
			want: []found{
				{SeverityWarning, codeVariableUnset, 8},
				{SeverityError, codeReference, 10},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, diags := decodeText(t, tt.text, "1.4.0")
			if cfg == nil {
				t.Fatalf("decode: got %v, want a configuration", diags)
			}
			before := dump(cfg.Document)
			got, err := cfg.Diagnose(DefaultEnvironment, variables(tt.set), tt.allowUnset)
			if err != nil {
				t.Fatalf("Diagnose: got error %v, want none", err)
			}
			if after := dump(cfg.Document); after != before {
				t.Errorf("document of the file after Diagnose:\n got %s\nwant %s", after, before)
			}
			if !slices.Equal(foundIn(got), tt.want) {
				t.Errorf("Diagnose:\n got %v\nwant %v", foundIn(got), tt.want)
			}
			wellFormed(t, got)
			for _, d := range got {
				for _, value := range tt.set {
					if len(value) >= 4 && (strings.Contains(d.Message, value) || strings.Contains(d.Hint, value)) {
						t.Errorf("diagnostic: got %q, want no value of a variable in it", d.String())
					}
				}
			}

			// Without the option the diagnostics are those of Resolve.
			if tt.allowUnset {
				return
			}
			_, err = cfg.Resolve(DefaultEnvironment, variables(tt.set))
			var want Diagnostics
			var invalid *InvalidError
			if errors.As(err, &invalid) {
				want = invalid.Diagnostics
			}
			if got.HasErrors() != (err != nil) || (err != nil && !slices.Equal(got, want)) {
				t.Errorf("Diagnose:\n got %v\nwant the diagnostics of Resolve, %v", got, want)
			}
		})
	}
}

// Spec: CFG-041
func TestDiagnose_Environments(t *testing.T) {
	text := minimal +
		"environments:\n" +
		"  staging:\n" +
		"    image: example/web\n" +
		"  production:\n" +
		"    image: example/${PROD_IMAGE}\n"
	cfg, diags := decodeText(t, text, "1.4.0")
	if cfg == nil {
		t.Fatalf("decode: got %v, want a configuration", diags)
	}
	tests := []struct {
		name            string
		environment     string
		allowUnset      bool
		want            []found
		wantEnvironment string
		wantUndeclared  bool
	}{
		{name: "environment_without_the_reference", environment: "staging"},
		{
			name: "environment_with_the_reference", environment: "production",
			want: []found{{SeverityError, codeVariableUnset, 12}}, wantEnvironment: "production",
		},
		{
			name: "environment_with_the_reference_allowed", environment: "production", allowUnset: true,
			want: []found{{SeverityWarning, codeVariableUnset, 12}}, wantEnvironment: "production",
		},
		{name: "environment_that_is_not_declared", environment: "qa", wantUndeclared: true},
		{name: "default_of_a_configuration_with_environments", environment: DefaultEnvironment, allowUnset: true, wantUndeclared: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cfg.Diagnose(tt.environment, nil, tt.allowUnset)
			var selection *SelectionError
			if undeclared := errors.As(err, &selection); undeclared != tt.wantUndeclared || (err != nil && !undeclared) {
				t.Fatalf("Diagnose: got error %v, want a *SelectionError: %t", err, tt.wantUndeclared)
			}
			if !slices.Equal(foundIn(got), tt.want) {
				t.Errorf("Diagnose:\n got %v\nwant %v", foundIn(got), tt.want)
			}
			for _, d := range got {
				if d.Environment != tt.wantEnvironment {
					t.Errorf("environment of the diagnostic: got %q, want %q", d.Environment, tt.wantEnvironment)
				}
			}
		})
	}
}
