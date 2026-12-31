package config

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"sort"
	"strings"
	"testing"
)

const (
	// structureDir holds the configurations of the golden tests of the
	// structural validation, each with the diagnostics that are expected
	// of it in a file of the same name that ends in ".golden".
	structureDir = "testdata/structure"
	// updateFlag is the flag that writes the golden files again.
	updateFlag = "update"
	// setPrefix starts a comment line of a configuration of the golden
	// tests that sets a variable for the substitution: "# set NAME=value".
	setPrefix = "# set "
)

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in "+structureDir+" again")
	m.Run()
}

// goldenLine writes one diagnostic as a line of a golden file: the code,
// the line of the human-readable format and, for a diagnostic of the entry
// of an environment, the environment.
func goldenLine(d Diagnostic) string {
	line := "  [" + d.Code + "] " + d.String()
	if d.Environment != "" {
		line += " {environment " + d.Environment + "}"
	}
	return line + "\n"
}

// goldenSection writes the diagnostics of one stage under its title.
func goldenSection(title string, diags Diagnostics) string {
	section := title + "\n"
	if len(diags) == 0 {
		return section + "  no diagnostics\n"
	}
	for _, d := range diags {
		section += goldenLine(d)
	}
	return section
}

// variablesOf returns the variables that the comment lines of a
// configuration of the golden tests set.
func variablesOf(text string) map[string]string {
	set := map[string]string{}
	for line := range strings.SplitSeq(text, "\n") {
		if assignment, found := strings.CutPrefix(line, setPrefix); found {
			name, value, _ := strings.Cut(assignment, "=")
			set[name] = value
		}
	}
	return set
}

// validate loads a text as the file of the given name and resolves each of
// its environments, as a command that validates the whole file does. For a
// file whose structure is not valid it goes on with the parts that are
// valid, so that one run reports every problem. It returns the diagnostics
// as the text of a golden file, and those of each stage: of the file, and
// of each environment.
func validate(t *testing.T, name, text string) (string, []Diagnostics) {
	t.Helper()
	cfg, err := decode(Source{Name: name}, []byte(text), "1.4.0")
	var invalid *InvalidError
	var stages []Diagnostics
	switch {
	case errors.As(err, &invalid):
		stages = append(stages, invalid.Diagnostics)
		if cfg = invalid.Partial; cfg == nil {
			return goldenSection("file", invalid.Diagnostics), stages
		}
	case err != nil:
		t.Fatalf("decode: got error %v (%T), want none or an *InvalidError", err, err)
	default:
		stages = append(stages, cfg.Warnings)
	}
	golden := goldenSection("file", stages[0])
	environments := cfg.Environments
	if len(environments) == 0 {
		environments = []string{DefaultEnvironment}
	}
	for _, environment := range environments {
		var diags Diagnostics
		effective, err := cfg.Resolve(environment, variables(variablesOf(text)))
		switch {
		case errors.As(err, &invalid):
			if effective != nil {
				t.Fatalf("Resolve(%q): got an effective configuration together with the error %v", environment, err)
			}
			diags = invalid.Diagnostics
		case err != nil:
			t.Fatalf("Resolve(%q): got error %v (%T), want none or an *InvalidError", environment, err, err)
		default:
			diags = effective.Warnings
		}
		stages = append(stages, diags)
		golden += goldenSection("environment "+environment, diags)
	}
	return golden, stages
}

// fixtures returns the folder of the golden tests and the names of its
// configurations.
func fixtures(tb testing.TB) (fs.FS, []string) {
	tb.Helper()
	folder := os.DirFS(structureDir)
	names, err := fs.Glob(folder, "*.yaml")
	if err != nil || len(names) == 0 {
		tb.Fatalf("list %s: got %d configurations and error %v, want the configurations", structureDir, len(names), err)
	}
	return folder, names
}

// writeGolden writes a golden file again.
func writeGolden(t *testing.T, name, content string) {
	t.Helper()
	root, err := os.OpenRoot(structureDir)
	if err != nil {
		t.Fatalf("open %s: got error %v, want the folder", structureDir, err)
	}
	if err := root.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Errorf("write the golden file: got error %v, want none", err)
	}
	if err := root.Close(); err != nil {
		t.Errorf("close %s: got error %v, want none", structureDir, err)
	}
}

// Spec: CFG-010, CFG-031, CFG-032, CFG-033, CFG-034, CFG-037, CFG-039, CFG-047
func TestStructure_Golden(t *testing.T) {
	update := flag.Lookup(updateFlag).Value.String() == "true"
	folder, names := fixtures(t)
	for _, name := range names {
		t.Run(strings.TrimSuffix(name, ".yaml"), func(t *testing.T) {
			text, err := fs.ReadFile(folder, name)
			if err != nil {
				t.Fatalf("read the configuration: got error %v, want none", err)
			}
			got, stages := validate(t, name, string(text))

			// Every diagnostic is located and carries a code, and those of
			// one stage stand in the order of their positions.
			for _, diags := range stages {
				for _, d := range diags {
					if d.File != name || d.Line < 1 || d.Column < 1 || d.Code == "" || d.Path == "" || d.Message == "" {
						t.Errorf("diagnostic: got %+v, want file, line, column, code, key path and message", d)
					}
				}
				inOrder := sort.SliceIsSorted(diags, func(i, j int) bool {
					return diags[i].Line < diags[j].Line || (diags[i].Line == diags[j].Line && diags[i].Column < diags[j].Column)
				})
				if !inOrder {
					t.Errorf("diagnostics: got %v, want them in the order of their positions", diags)
				}
			}

			// No diagnostic holds the value of a variable.
			for variable, value := range variablesOf(string(text)) {
				if len(value) >= 4 && strings.Contains(got, value) {
					t.Errorf("diagnostics: got the value of the variable %s in\n%s\nwant no value of a variable", variable, got)
				}
			}

			goldenName := strings.TrimSuffix(name, ".yaml") + ".golden"
			if update {
				writeGolden(t, goldenName, got)
			}
			want, err := fs.ReadFile(folder, goldenName)
			if err != nil {
				t.Fatalf("read the golden file: got error %v, want the file; run the test with -update to write it", err)
			}
			if got != string(want) {
				t.Errorf("diagnostics of %s:\n got:\n%s\nwant:\n%s\nrun the test with -update to write the golden file again", name, got, want)
			}
		})
	}
}

// keysUsed returns the paths of the keys of the index that a configuration
// of the golden tests holds, and the diagnostics of its validation.
func keysUsed(t *testing.T, name string) (map[string]bool, string) {
	t.Helper()
	folder, _ := fixtures(t)
	text, err := fs.ReadFile(folder, name)
	if err != nil {
		t.Fatalf("read the configuration: got error %v, want none", err)
	}
	root, diags := Parse(name, text)
	if root == nil || len(diags) != 0 {
		t.Fatalf("Parse: got document %t and diagnostics %v, want a document and no diagnostics", root != nil, diags)
	}
	used := map[string]bool{}
	s := &structure{report: &report{file: name}, schema: newSchema(), visit: func(k *key) { used[k.path] = true }}
	s.file(top(root))
	if len(s.report.diags) != 0 {
		t.Fatalf("structure of %s: got %v, want no diagnostics", name, s.report.diags)
	}
	golden, _ := validate(t, name, string(text))
	return used, golden
}

// Spec: CFG-031, CFG-047
func TestStructure_CompleteConfigurations(t *testing.T) {
	tests := []struct {
		name string
		file string
		tier tier
	}{
		{name: "every_key_of_the_core_tier", file: "complete-core.yaml", tier: core},
		{name: "every_key_of_the_release_1_tier", file: "complete-release1.yaml", tier: release1},
	}
	// A key that the index marks as one of the Release 1 tier stands in the
	// table of a Core requirement, so either configuration may hold it.
	anywhere := map[string]bool{}
	for _, tt := range tests {
		used, _ := keysUsed(t, tt.file)
		for path := range used {
			anywhere[path] = true
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			used, golden := keysUsed(t, tt.file)
			for _, k := range index() {
				if k.later != "" {
					used[k.path] = anywhere[k.path]
				}
				if !k.implied && k.tier == tt.tier && !used[k.path] {
					t.Errorf("%s: got no key %s, want every key of the tier %s", tt.file, k.path, tt.tier)
				}
			}
			// The configuration is valid as a whole and in each of its
			// environments.
			if strings.Contains(golden, "[") {
				t.Errorf("%s: got diagnostics\n%s\nwant none", tt.file, golden)
			}
		})
	}
}
