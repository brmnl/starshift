package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// fuzzedCommandLines returns the command lines that the fuzz test of the
// configuration commands runs on a file with arbitrary content, each with
// the exit classes that it may end with.
func fuzzedCommandLines(file string) []struct {
	args    []string
	classes []exit.Class
} {
	validated := []exit.Class{exit.Success, exit.InvalidConfiguration}
	// A file can declare environments of which none is used without a
	// selection, and it can lack the part that a key path names.
	shown := []exit.Class{exit.Success, exit.Usage, exit.InvalidConfiguration}
	return []struct {
		args    []string
		classes []exit.Class
	}{
		{args: []string{"config", "validate", "--config", file}, classes: validated},
		{args: []string{"config", "validate", "--config", file, "--output", "json"}, classes: validated},
		{args: []string{"config", "validate", "--config", file, "--output", "json", "--allow-unset", "--strict"}, classes: validated},
		{args: []string{"config", "show", "--config", file}, classes: shown},
		{args: []string{"config", "show", "--config", file, "--output", "json"}, classes: shown},
		{args: []string{"config", "show", "services", "--config", file, "--environment", "production"}, classes: shown},
	}
}

// FuzzConfigCommands gives arbitrary bytes to the commands of the
// configuration as their configuration file. A command ends with one of
// its exit classes and never with a crash, it reports an error exactly
// when the class is not 0, and what it writes to standard output as a
// JSON document is valid against the schema file of the document.
//
// Spec: SEC-032
// Spec: CFG-041
// Spec: CFG-043
func FuzzConfigCommands(f *testing.F) {
	for _, seed := range []string{
		"", minimalConfiguration, validConfiguration, brokenConfiguration, twoEnvironments, productionVariable, syntaxError,
		hostileConfiguration, injectedConfiguration, threeProblems(), manyUnknownKeys(3),
		"version: 2\nproject: myapp\n", "version: 1\nproject: myapp\nminimum_tool_version: \"9.9\"\n",
		"\x00\xff", "a: &a [*a]", "version: 1\nproject: myapp\n---\nversion: 1\n", "- a\n- b\n", "{", "version: 1\nproject: ${NAME}\n",
		minimalConfiguration + "environments:\n  production: {}\n  qa: {servers: null}\n",
		minimalConfiguration + "environments: {Prod_1: {project: other}, default: , x: [a]}\n",
	} {
		f.Add([]byte(seed))
	}
	validators := schemaValidators(f)
	f.Fuzz(func(t *testing.T, content []byte) {
		file := filepath.Join(t.TempDir(), "starshift.yaml")
		if err := os.WriteFile(file, content, 0o600); err != nil {
			t.Fatalf("write the configuration file: got error %v, want none", err)
		}
		for _, line := range fuzzedCommandLines(file) {
			got := run(t, nil, line.args...)
			name := strings.Join(line.args[:2], " ")
			if !slices.Contains(line.classes, got.class) {
				t.Errorf("exit class of %s: got %d, want one of %v", name, got.class, line.classes)
			}
			if (got.class == exit.Success) != (got.err == nil) {
				t.Errorf("error of %s: got %v with the exit class %d, want an error exactly when the class is not 0", name, got.err, got.class)
			}
			if got.class != exit.Success && !strings.Contains("\n"+got.stderr, "\nError: ") {
				t.Errorf("standard error of %s: got %q, want the error", name, got.stderr)
			}
			if strings.HasPrefix(got.stdout, "{") {
				checkDocument(t, validators, got)
			}
		}
	})
}
