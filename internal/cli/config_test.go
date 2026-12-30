package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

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
