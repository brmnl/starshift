package rules

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

const (
	// switchRoot is the root of the Go module of the switch module, seen
	// from this package, and switchDir the same folder below the root of
	// the repository.
	switchRoot = "../../caddy"
	switchDir  = "caddy"
	// caddyModules is the beginning of the import path of every package of
	// Caddy.
	caddyModules = "github.com/caddyserver/"
)

func separationRule() rule {
	return rule{
		text: "the command-line tool and the switch module are two Go modules that share no code: " +
			"no file of the module at the root imports the module of the folder caddy or a package of Caddy, and its module file requires neither",
		written: "docs/proposals/0003-traffic-switch-by-a-caddy-module.md, \"The repository\"; docs/spec/16-security.md, SEC-030; CONTRIBUTING.md, \"Dependencies\"",
		exception: "none: what both sides need to agree on is the interface of the switch module on the administration endpoint, " +
			"which each side states for itself",
	}
}

// The limit of direct runtime dependencies counts the binary of starshift
// (SEC-030). The check keeps the dependencies of Caddy out of it: test files
// are read as well, because a test that imported the switch module would put
// Caddy into the module file.
//
// Spec: SEC-030
func TestModule_ImportsNeitherTheSwitchModuleNorCaddy(t *testing.T) {
	t.Parallel()
	tree := os.DirFS(moduleRoot)
	other := modulePath(t, os.DirFS(switchRoot))
	if own := modulePath(t, tree); !strings.HasPrefix(other, own+"/") {
		t.Fatalf("module path of the folder %s: got %s, want a path below %s", switchDir, other, own)
	}
	requirement := regexp.MustCompile(`(?m)^\s*(?:require\s+)?(` + regexp.QuoteMeta(caddyModules) + `|` + regexp.QuoteMeta(other) + `)\S*\s+v`)
	var findings []finding
	fset := token.NewFileSet()
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return enter(tree, name, entry.Name())
		}
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		switch {
		case name == "go.mod":
			if found := requirement.Find(content); found != nil {
				findings = append(findings, finding{file: name, text: fmt.Sprintf("got the requirement %q, want no requirement of Caddy or of the switch module", strings.TrimSpace(string(found)))})
			}
		case strings.HasSuffix(name, ".go"):
			file, err := parser.ParseFile(fset, name, content, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				imported, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				if imported == other || strings.HasPrefix(imported, other+"/") || strings.HasPrefix(imported, caddyModules) {
					findings = append(findings, finding{file: name, line: fset.Position(spec.Pos()).Line, text: fmt.Sprintf("got an import of %s, want no package of Caddy or of the switch module", imported)})
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read the files of the module: got error %v, want none", err)
	}
	report(t, separationRule(), findings)
}

// switchImports returns the beginnings of the import paths that the switch
// module may import besides the standard library: its own packages, Caddy,
// and the logging package that the interfaces of Caddy hand out. The linter
// configuration of the folder holds the same list.
func switchImports() []string {
	return []string{"github.com/caddyserver/caddy/v2", "go.uber.org/zap"}
}

// switchSpeakers returns the packages of the switch module that import
// net/http: they serve requests that Caddy accepted, and open no connection.
func switchSpeakers() []place {
	return []place{{
		pkg: "trafficswitch",
		reason: "the handler of a route and the handlers of the administration endpoint: Caddy accepts the connections and calls them; " +
			"the members of net/http that send a request or accept connections stay findings",
	}}
}

// switchPlaces returns the packages of the switch module that open
// network connections.
func switchPlaces() []place {
	return []place{{
		pkg: "internal/probe",
		reason: "the readiness probe, the subcommand caddy starshift-probe, which starshift runs by exec in the ingress container (ING-031, SVC-016): " +
			"one HTTP request or one TCP connection to the address that its arguments name, without a proxy; it is no part of the handler or of the administration endpoint, " +
			"and the process of the ingress never runs it",
	}}
}

func switchRule() rule {
	return rule{
		text: "the switch module adds nothing to the program of Caddy but itself and acts on nothing but its pointer files: " +
			"it imports the standard library, Caddy and the logging package of Caddy only, starts no program, opens a network connection only in its readiness probe, " +
			"and opens files through an os.Root of the directory of the pointer files only, apart from the file of root certificates of its readiness probe, which it opens through an os.Root of the folder of that file",
		written: "docs/proposals/0003-traffic-switch-by-a-caddy-module.md, \"The repository\" and \"Security\"; docs/spec/16-security.md, SEC-030; docs/spec/06-ingress.md, ING-049",
		exception: "none in the module: an import of another module needs a decision record and an entry in switchImports() in internal/rules/switchmodule_test.go " +
			"and in caddy/.golangci.yml; a package that serves requests of Caddy goes into switchSpeakers(), and one that opens connections into switchPlaces()",
	}
}

// The second table of the rules: what holds for the product code of the
// switch module. The checks are those of the command-line tool, with tables
// of their own that allow no program, no connection and no file by its path.
//
// The check reads the files that are no tests. It cannot see what Caddy
// does, which the module calls.
//
// Spec: ING-049, SEC-030
func TestSwitchModule_AddsNothingAndActsOnItsFilesOnly(t *testing.T) {
	t.Parallel()
	files := loadModuleAt(t, switchRoot)
	var findings []finding
	for _, file := range files {
		for _, spec := range file.syntax.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: import path %s: %v", file.name, spec.Path.Value, err)
			}
			if _, own := file.local(imported); own || !otherModule(imported) {
				continue
			}
			allowed := false
			for _, prefix := range switchImports() {
				allowed = allowed || imported == prefix || strings.HasPrefix(imported, prefix+"/")
			}
			if !allowed {
				findings = append(findings, file.at(spec, "got an import of %s, want the standard library, Caddy and the logging package of Caddy only", imported))
			}
		}
	}
	findings = append(findings, checkStarts(files, nil)...)
	findings = append(findings, checkNetwork(files, switchPlaces(), switchSpeakers())...)
	findings = append(findings, checkPaths(files, nil)...)
	findings = append(findings, checkDotImports(files)...)
	findings = append(findings, checkContextFields(files)...)
	for i := range findings {
		findings[i].file = switchDir + "/" + findings[i].file
	}
	report(t, switchRule(), findings)
}

func linterRule() rule {
	return rule{
		text: "both Go modules are checked with the same linters and the same settings; " +
			"the linter configuration of the switch module differs in its list of allowed imports and in the texts of its messages only",
		written:   "docs/proposals/0003-traffic-switch-by-a-caddy-module.md, \"The repository\"; .golangci.yml; caddy/.golangci.yml",
		exception: "none: change both files together",
	}
}

// lintConfig is what the two linter configurations must agree on.
type lintConfig struct {
	Version string `yaml:"version"`
	Linters struct {
		Default  string   `yaml:"default"`
		Enable   []string `yaml:"enable"`
		Settings struct {
			Depguard struct {
				Rules map[string]struct {
					ListMode string   `yaml:"list-mode"`
					Allow    []string `yaml:"allow"`
				} `yaml:"rules"`
			} `yaml:"depguard"`
			Forbidigo struct {
				AnalyzeTypes bool `yaml:"analyze-types"`
				Forbid       []struct {
					Pattern string `yaml:"pattern"`
				} `yaml:"forbid"`
			} `yaml:"forbidigo"`
			Nolintlint map[string]bool `yaml:"nolintlint"`
		} `yaml:"settings"`
		Exclusions struct {
			Generated string `yaml:"generated"`
		} `yaml:"exclusions"`
	} `yaml:"linters"`
	Formatters struct {
		Enable   []string       `yaml:"enable"`
		Settings map[string]any `yaml:"settings"`
	} `yaml:"formatters"`
}

// readLintConfig reads a linter configuration below the root of the
// repository.
func readLintConfig(t *testing.T, name string) lintConfig {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(moduleRoot), name)
	if err != nil {
		t.Fatalf("read %s: got error %v, want none", name, err)
	}
	var config lintConfig
	if err := yaml.Unmarshal(content, &config); err != nil {
		t.Fatalf("parse %s: got error %v, want none", name, err)
	}
	return config
}

// The switch module is checked with the same strictness as the command-line
// tool, and its allow-list holds what switchImports() names and nothing
// else.
//
// Spec: SEC-030
func TestSwitchModule_IsLintedAsTheCommandLineTool(t *testing.T) {
	t.Parallel()
	root, module := readLintConfig(t, ".golangci.yml"), readLintConfig(t, switchDir+"/.golangci.yml")
	var findings []finding
	differs := func(what string, got, want any) {
		if !reflect.DeepEqual(got, want) {
			findings = append(findings, finding{file: switchDir + "/.golangci.yml", text: fmt.Sprintf("%s: got %v, want %v as in .golangci.yml", what, got, want)})
		}
	}
	differs("version", module.Version, root.Version)
	differs("default linters", module.Linters.Default, root.Linters.Default)
	differs("enabled linters", module.Linters.Enable, root.Linters.Enable)
	differs("forbidden patterns", module.Linters.Settings.Forbidigo, root.Linters.Settings.Forbidigo)
	differs("settings of nolintlint", module.Linters.Settings.Nolintlint, root.Linters.Settings.Nolintlint)
	differs("exclusion of generated files", module.Linters.Exclusions.Generated, root.Linters.Exclusions.Generated)
	differs("formatters", module.Formatters, root.Formatters)

	own := modulePath(t, os.DirFS(switchRoot))
	want := []string{"$gostd", own + "/"}
	for _, prefix := range switchImports() {
		want = append(want, prefix+"$")
		if strings.HasPrefix(prefix, caddyModules) {
			want = append(want, prefix+"/")
		}
	}
	rules := module.Linters.Settings.Depguard.Rules
	if got := rules["dependencies"]; len(rules) != 1 || got.ListMode != "strict" || !reflect.DeepEqual(got.Allow, want) {
		findings = append(findings, finding{file: switchDir + "/.golangci.yml", text: fmt.Sprintf(
			"allowed imports: got %+v, want one strict rule that allows %v", rules, want)})
	}
	report(t, linterRule(), findings)
}
