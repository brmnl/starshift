package config

import "testing"

// Spec: CFG-034
func TestDiagnostic_String(t *testing.T) {
	tests := []struct {
		name string
		d    Diagnostic
		want string
	}{
		{
			name: "all_fields",
			d: Diagnostic{
				Severity: SeverityError, Code: "key.unknown", File: "starshift.yaml", Line: 14, Column: 5,
				Path: "services.web.helth", Message: "unknown key", Hint: `did you mean "health"?`,
			},
			want: `starshift.yaml:14:5: error: services.web.helth: unknown key (did you mean "health"?)`,
		},
		{
			name: "warning_without_hint",
			d: Diagnostic{
				Severity: SeverityWarning, Code: "tool.development_build", File: "deploy/staging.yaml", Line: 2, Column: 23,
				Path: "minimum_tool_version", Message: "not checked",
			},
			want: "deploy/staging.yaml:2:23: warning: minimum_tool_version: not checked",
		},
		{
			name: "no_key_path",
			d:    Diagnostic{Severity: SeverityError, Code: codeSyntax, File: "starshift.yaml", Line: 8, Column: 1, Message: "YAML syntax error"},
			want: "starshift.yaml:8:1: error: YAML syntax error",
		},
		{
			name: "no_position",
			d:    Diagnostic{Severity: SeverityError, Code: codeLimitSize, File: "starshift.yaml", Message: "too large"},
			want: "starshift.yaml: error: too large",
		},
		{
			name: "line_without_column",
			d:    Diagnostic{Severity: SeverityError, Code: codeSyntax, File: "starshift.yaml", Line: 3, Message: "YAML syntax error"},
			want: "starshift.yaml:3: error: YAML syntax error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.d.String(); got != tt.want {
				t.Errorf("String():\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Spec: CFG-034
func TestDiagnostics_SortByPosition(t *testing.T) {
	ds := Diagnostics{
		{Line: 40, Column: 3, Message: "third"},
		{Line: 14, Column: 9, Message: "second"},
		{Line: 14, Column: 5, Message: "first"},
		{Line: 40, Column: 3, Message: "fourth"},
		{Message: "without_position"},
	}
	ds.sortByPosition()
	want := []string{"without_position", "first", "second", "third", "fourth"}
	for i, message := range want {
		t.Run(message, func(t *testing.T) {
			if ds[i].Message != message {
				t.Errorf("diagnostic %d: got %q, want %q", i, ds[i].Message, message)
			}
		})
	}
}

// Spec: CFG-033
func TestDiagnostics_HasErrors(t *testing.T) {
	tests := []struct {
		name string
		ds   Diagnostics
		want bool
	}{
		{name: "none", ds: nil, want: false},
		{name: "warnings_only", ds: Diagnostics{{Severity: SeverityWarning}, {Severity: SeverityWarning}}, want: false},
		{name: "warning_and_error", ds: Diagnostics{{Severity: SeverityWarning}, {Severity: SeverityError}}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.ds.HasErrors(); got != tt.want {
				t.Errorf("HasErrors(): got %t, want %t", got, tt.want)
			}
		})
	}
}
