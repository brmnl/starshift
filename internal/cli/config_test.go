package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// diagnosticAt returns a diagnostic of the base configuration at a line.
func diagnosticAt(line int, path, message string) config.Diagnostic {
	return config.Diagnostic{Severity: config.SeverityError, Code: "key.missing", File: "starshift.yaml", Line: line, Column: 1, Path: path, Message: message}
}

// Spec: CFG-034
// Spec: CFG-041
func TestCombineDiagnostics(t *testing.T) {
	const concerns = "; this concerns the effective configuration of the environment "
	missing := diagnosticAt(1, "servers", "the required key is missing")
	unknown := diagnosticAt(4, "services.web.helth", "unknown key")
	late := diagnosticAt(9, "services.web.port", "the port is required")
	written := diagnosticAt(12, "environments.production.image", "the variable IMG is not set")
	written.Environment = "production"
	named := func(d config.Diagnostic, environment string) config.Diagnostic {
		d.Environment = environment
		d.Message += concerns + environment
		return d
	}
	tests := []struct {
		name           string
		file           config.Diagnostics
		environments   []string
		perEnvironment []config.Diagnostics
		want           config.Diagnostics
	}{
		{name: "nothing", want: config.Diagnostics{}},
		{name: "file_alone", file: config.Diagnostics{unknown}, want: config.Diagnostics{unknown}},
		{
			name:         "one_environment",
			file:         config.Diagnostics{unknown},
			environments: []string{"default"}, perEnvironment: []config.Diagnostics{{missing, late}},
			want: config.Diagnostics{missing, unknown, late},
		},
		{
			// A problem of the base configuration is found in every
			// environment and reported once.
			name:         "problem_in_every_environment",
			environments: []string{"staging", "production"}, perEnvironment: []config.Diagnostics{{missing}, {missing}},
			want: config.Diagnostics{missing},
		},
		{
			name:         "problem_in_one_environment_of_two",
			environments: []string{"staging", "production"}, perEnvironment: []config.Diagnostics{{}, {missing}},
			want: config.Diagnostics{named(missing, "production")},
		},
		{
			name:         "problem_in_two_environments_of_three",
			environments: []string{"staging", "production", "qa"}, perEnvironment: []config.Diagnostics{{late}, {missing}, {missing, late}},
			want: config.Diagnostics{named(missing, "production"), named(missing, "qa"), named(late, "staging"), named(late, "qa")},
		},
		{
			// A value that is written in the entry of an environment names
			// the environment already.
			name:         "problem_of_a_value_of_an_entry",
			environments: []string{"staging", "production"}, perEnvironment: []config.Diagnostics{{}, {written}},
			want: config.Diagnostics{written},
		},
		{
			name:         "same_problem_twice_in_the_file_and_in_an_environment",
			file:         config.Diagnostics{unknown},
			environments: []string{"staging", "production"}, perEnvironment: []config.Diagnostics{{unknown}, {unknown, written}},
			want: config.Diagnostics{unknown, written},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := combineDiagnostics(tt.file, tt.environments, tt.perEnvironment)
			if !slices.Equal(got, tt.want) {
				t.Errorf("combineDiagnostics:\n got %v\nwant %v", got, tt.want)
			}
		})
	}
}

// Spec: CFG-034
// Spec: CFG-041
func TestConfigValidate_NamesTheEnvironmentOfAProblem(t *testing.T) {
	// The base configuration has no server. Two environments add one, and
	// the third does not: case CFG-031-5.
	text := "version: 1\nproject: myapp\nservices:\n  web: {}\nenvironments:\n" +
		"  staging:\n    servers:\n      web-1:\n        host: 192.0.2.10\n" +
		"  production:\n    servers:\n      web-2:\n        host: 192.0.2.11\n" +
		"  qa: {}\n"
	enter(t, map[string]string{"starshift.yaml": text})
	got := run(t, nil, "config", "validate", "--output", "json")
	if got.class != exit.InvalidConfiguration {
		t.Fatalf("exit class: got %d, want 3", got.class)
	}
	doc := decode(t, got.stdout)
	diagnostics, _ := doc["diagnostics"].([]any)
	if len(diagnostics) != 1 {
		t.Fatalf("diagnostics: got %d, want the one of the environment qa", len(diagnostics))
	}
	entry, _ := diagnostics[0].(map[string]any)
	message, _ := entry["message"].(string)
	if entry["environment"] != "qa" || entry["path"] != "servers" || !strings.HasSuffix(message, "the environment qa") {
		t.Errorf("diagnostic: got %v, want the missing key servers with the environment qa", entry)
	}
	if want := mustJSON(t, []any{"staging", "production", "qa"}); mustJSON(t, doc["environments"]) != want {
		t.Errorf("environments: got %v, want %s", doc["environments"], want)
	}
}
