package rules

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	// moduleRoot is the root of the module, seen from this package.
	moduleRoot = "../.."
	// toolsDir holds the development tools, which are programs of their own
	// and no product code.
	toolsDir = "internal/tools"
	// sampleModule is the module path of the sources that the tests of the
	// checks give as text.
	sampleModule = "example.test/app"
	// findingMark marks, in a source given as text, a line that a check must
	// report.
	findingMark = "// finding"
)

// source is one parsed Go file that is no test file.
type source struct {
	// module is the path of the module that holds the file.
	module string
	// pkg is the directory of the file below the root of the module, with
	// "/" as the separator, for example "internal/transport".
	pkg string
	// name is the path of the file below the root of the module.
	name string
	// fset holds the positions of syntax.
	fset *token.FileSet
	// syntax is the parsed file, with its comments.
	syntax *ast.File
	// imports maps the name by which the file uses a package to the import
	// path of the package. Blank imports and dot imports are not in it.
	imports map[string]string
}

// place is a package that a table names, with the reason. An entry covers
// the package and every package below it.
type place struct {
	pkg    string
	reason string
}

// phrase is a text of the source that a check would report and that stays
// for the stated reason: it is no breach of the rule, or it waits for its
// fix. An entry covers every text of the package that begins with start.
type phrase struct {
	pkg    string
	start  string
	reason string
}

// finding is one breach of a rule. A finding that concerns a table and no
// line of a file has the line 0 and the package as its file.
type finding struct {
	file string
	line int
	text string
}

func (f finding) String() string {
	if f.line == 0 {
		return fmt.Sprintf("%s: %s", f.file, f.text)
	}
	return fmt.Sprintf("%s:%d: %s", f.file, f.line, f.text)
}

// rule is what the message of a failed check says besides the finding.
type rule struct {
	// text is the rule in one sentence.
	text string
	// written names the documents that state the rule.
	written string
	// exception says how a justified exception is recorded.
	exception string
}

// testSupport returns the packages that are test support only: they hold
// fixtures and harnesses for tests, and no command of the product uses
// them. They are no product code. TestProductCode_ImportsNoTestSupport
// checks that no product code imports one.
func testSupport() []place {
	return []place{
		{
			pkg:    "internal/ingress/caddymodel",
			reason: "the model of the program of the ingress image for the tests against the model server",
		},
		{
			pkg:    "internal/ingress/switchtest",
			reason: "the harness that measures the traffic switch in integration tests, with its sample application",
		},
		{
			pkg:    "internal/systrace",
			reason: "the trace of what a program asks of the kernel, for the tests of the security properties",
		},
		{
			pkg:    "internal/testserver",
			reason: "the server in a container that integration tests deploy to",
		},
	}
}

// loadModule parses every Go file of the module that is no test file. It
// reads what exists when the test runs: no file and no package is named.
func loadModule(t *testing.T) []*source {
	t.Helper()
	return loadModuleAt(t, moduleRoot)
}

// loadModuleAt parses every Go file that is no test file of the module with
// the given root directory, seen from this package.
func loadModuleAt(t *testing.T, root string) []*source {
	t.Helper()
	tree := os.DirFS(root)
	module := modulePath(t, tree)
	fset := token.NewFileSet()
	var files []*source
	err := fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return enter(tree, name, entry.Name())
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		content, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		file, err := parseSource(fset, module, name, content)
		if err != nil {
			return err
		}
		files = append(files, file)
		return nil
	})
	if err != nil {
		t.Fatalf("read the Go files of the module: got error %v, want none", err)
	}
	if len(files) == 0 {
		t.Fatalf("Go files of the module below %s: got none, want the source of the product", root)
	}
	return files
}

// enter decides whether the walk of loadModule enters a directory. It
// passes over what holds no package of the module: hidden directories,
// test data, build output, the documents and other modules.
func enter(tree fs.FS, name, base string) error {
	if name == "." {
		return nil
	}
	if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") ||
		slices.Contains([]string{"bin", "dist", "docs", "testdata", "vendor"}, base) {
		return fs.SkipDir
	}
	_, err := fs.Stat(tree, path.Join(name, "go.mod"))
	switch {
	case err == nil:
		// A directory with a module file of its own is another module.
		return fs.SkipDir
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// modulePath reads the path of the module from its module file.
func modulePath(t *testing.T, tree fs.FS) string {
	t.Helper()
	content, err := fs.ReadFile(tree, "go.mod")
	if err != nil {
		t.Fatalf("read the module file: got error %v, want none", err)
	}
	found := regexp.MustCompile(`(?m)^module\s+(\S+)\s*$`).FindSubmatch(content)
	if found == nil {
		t.Fatalf("module file: got no module line, want one")
	}
	return string(found[1])
}

// parseSource parses one file and resolves the names of its imports.
func parseSource(fset *token.FileSet, module, name string, content []byte) (*source, error) {
	syntax, err := parser.ParseFile(fset, name, content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	file := &source{
		module:  module,
		pkg:     path.Dir(name),
		name:    name,
		fset:    fset,
		syntax:  syntax,
		imports: map[string]string{},
	}
	for _, spec := range syntax.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, fmt.Errorf("%s: import path %s: %w", name, spec.Path.Value, err)
		}
		switch {
		case spec.Name == nil:
			file.imports[defaultName(imported)] = imported
		case spec.Name.Name != "_" && spec.Name.Name != ".":
			file.imports[spec.Name.Name] = imported
		}
	}
	return file, nil
}

// defaultName returns the name by which a file uses a package that it
// imports without a name: the last element of the path, or the element
// before a major version such as "v4".
func defaultName(imported string) string {
	elements := strings.Split(imported, "/")
	last := elements[len(elements)-1]
	if len(elements) > 1 && regexp.MustCompile(`^v[0-9]+$`).MatchString(last) {
		return elements[len(elements)-2]
	}
	return last
}

// sample parses sources given as text, keyed by the path of each file
// below the root of a module with the path sampleModule.
func sample(t *testing.T, texts map[string]string) []*source {
	t.Helper()
	names := make([]string, 0, len(texts))
	for name := range texts {
		names = append(names, name)
	}
	sort.Strings(names)
	fset := token.NewFileSet()
	var files []*source
	for _, name := range names {
		file, err := parseSource(fset, sampleModule, name, []byte(texts[name]))
		if err != nil {
			t.Fatalf("parse the sample %s: got error %v, want none", name, err)
		}
		files = append(files, file)
	}
	return files
}

// marked returns the lines of the samples that carry the finding mark, in
// the form "file:line" and in ascending order.
func marked(texts map[string]string) []string {
	var lines []string
	for name, text := range texts {
		for number, line := range strings.Split(text, "\n") {
			if strings.Contains(line, findingMark) {
				lines = append(lines, fmt.Sprintf("%s:%d", name, number+1))
			}
		}
	}
	sort.Strings(lines)
	return lines
}

// expect compares the places of the findings of a check with the marked
// lines of the samples and with the further places in also. A line that
// has several findings counts once.
func expect(t *testing.T, got []finding, texts map[string]string, also ...string) {
	t.Helper()
	want := append(marked(texts), also...)
	sort.Strings(want)
	var places, messages []string
	for _, f := range got {
		places = append(places, fmt.Sprintf("%s:%d", f.file, f.line))
		messages = append(messages, f.String())
	}
	sort.Strings(places)
	places = slices.Compact(places)
	if !slices.Equal(places, want) {
		t.Errorf("places of the findings: got %v, want %v\nfindings:\n%s", places, want, strings.Join(messages, "\n"))
	}
	for _, f := range got {
		if strings.TrimSpace(f.text) == "" {
			t.Errorf("finding at %s:%d: got no text, want what was found and what is wanted", f.file, f.line)
		}
	}
}

// rules returns every rule that a test of this package reports.
func rules() map[string]rule {
	return map[string]rule{
		"context":      contextRule(),
		"descriptors":  descriptorRule(),
		"docker":       dockerRule(),
		"dot_import":   dotImportRule(),
		"network":      networkRule(),
		"paths":        pathRule(),
		"quiet":        quietRule(),
		"secrets":      secretRule(),
		"shells":       shellRule(),
		"starts":       startRule(),
		"streams":      streamRule(),
		"test_support": supportRule(),
		"two_modules":  separationRule(),
		"switch":       switchRule(),
		"linters":      linterRule(),
		"local_runner": localRunnerRule(),
	}
}

// The message of a failed check is of use only while it says where the
// rule is written down and while the files that it names exist.
func TestRules_NameFilesThatExist(t *testing.T) {
	tree := os.DirFS(moduleRoot)
	named := regexp.MustCompile(`[A-Za-z0-9_./-]+\.(?:md|yml|go)\b`)
	for name, r := range rules() {
		t.Run(name, func(t *testing.T) {
			for _, part := range []struct{ name, text string }{
				{name: "rule", text: r.text},
				{name: "documents", text: r.written},
				{name: "exception", text: r.exception},
			} {
				if strings.TrimSpace(part.text) == "" {
					t.Errorf("%s: got no text, want a sentence for the message of a failed check", part.name)
				}
			}
			if !named.MatchString(r.written) {
				t.Errorf("documents: got %q, want the file that states the rule", r.written)
			}
			for _, file := range named.FindAllString(r.written+" "+r.exception, -1) {
				if _, err := fs.Stat(tree, file); err != nil {
					t.Errorf("file %s: got error %v, want a file of the repository", file, err)
				}
			}
		})
	}
}

// report fails the test for every finding, with the rule, the documents
// that state it and the way to record an exception.
func report(t *testing.T, r rule, findings []finding) {
	t.Helper()
	for _, f := range findings {
		t.Errorf("%s\n\trule: %s\n\twritten down in: %s\n\texception: %s", f, r.text, r.written, r.exception)
	}
}

// product returns the files that are product code: every file that is
// neither a tool nor test support.
func product(files []*source, support []place) []*source {
	var kept []*source
	for _, file := range files {
		if !below(file.pkg, toolsDir) && !within(file.pkg, support) {
			kept = append(kept, file)
		}
	}
	return kept
}

// below reports whether pkg is the directory dir or lies below it.
func below(pkg, dir string) bool {
	return pkg == dir || strings.HasPrefix(pkg, dir+"/")
}

// within reports whether a table of packages covers pkg.
func within(pkg string, places []place) bool {
	for _, p := range places {
		if below(pkg, p.pkg) {
			return true
		}
	}
	return false
}

// excused reports whether a table of phrases covers the text in pkg, and
// records the entry as used.
func excused(pkg, text string, phrases []phrase, used map[int]bool) bool {
	for i, p := range phrases {
		if p.pkg == pkg && strings.HasPrefix(text, p.start) {
			used[i] = true
			return true
		}
	}
	return false
}

// unusedPhrases returns a finding for every phrase that covers no text
// although its package exists.
func unusedPhrases(files []*source, phrases []phrase, used map[int]bool, table string) []finding {
	var findings []finding
	for i, p := range phrases {
		if !used[i] && exists(files, p.pkg) {
			findings = append(findings, finding{file: p.pkg, text: fmt.Sprintf(
				"got an entry of %s for a text that begins with %q, and the package holds no such text: want the entry removed", table, p.start)})
		}
	}
	return findings
}

// exists reports whether the files hold a file of the package pkg.
func exists(files []*source, pkg string) bool {
	return slices.ContainsFunc(files, func(file *source) bool { return file.pkg == pkg })
}

// at returns a finding at the position of a node.
func (s *source) at(node ast.Node, format string, args ...any) finding {
	return finding{file: s.name, line: s.fset.Position(node.Pos()).Line, text: fmt.Sprintf(format, args...)}
}

// local returns the directory of an import path below the root of the
// module, and false for a package of another module.
func (s *source) local(imported string) (string, bool) {
	if imported == s.module {
		return ".", true
	}
	return strings.CutPrefix(imported, s.module+"/")
}

// selector resolves an expression of the form "name.Member", where name
// is a package that the file imports. It returns the import path of the
// package and the member.
//
// A local variable with the name of an imported package is taken for the
// package. This can report a use that is none; it cannot hide one.
func (s *source) selector(expr ast.Expr) (imported, member string, ok bool) {
	selected, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	name, ok := selected.X.(*ast.Ident)
	if !ok {
		return "", "", false
	}
	imported, ok = s.imports[name.Name]
	return imported, selected.Sel.Name, ok
}

// is reports whether the expression names the member of the package.
func (s *source) is(expr ast.Expr, imported string, members ...string) bool {
	got, member, ok := s.selector(expr)
	return ok && got == imported && slices.Contains(members, member)
}

// walk calls visit for every node of the declarations of the file, with
// the function declaration that holds the node, or nil for a node outside
// every function.
func (s *source) walk(visit func(function *ast.FuncDecl, node ast.Node)) {
	for _, decl := range s.syntax.Decls {
		function, _ := decl.(*ast.FuncDecl)
		ast.Inspect(decl, func(node ast.Node) bool {
			if node != nil {
				visit(function, node)
			}
			return true
		})
	}
}

// texts calls visit for every text of the file: every string literal
// except the paths of imports and the tags of struct fields.
func (s *source) texts(visit func(function *ast.FuncDecl, literal *ast.BasicLit, text string)) {
	skipped := map[*ast.BasicLit]bool{}
	s.walk(func(function *ast.FuncDecl, node ast.Node) {
		switch n := node.(type) {
		case *ast.ImportSpec:
			skipped[n.Path] = true
		case *ast.Field:
			if n.Tag != nil {
				skipped[n.Tag] = true
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING || skipped[n] {
				return
			}
			if text, err := strconv.Unquote(n.Value); err == nil {
				visit(function, n, text)
			}
		}
	})
}

// functionName returns the name of a function declaration as the tables
// write it: "name" for a function, "Type.name" for a method and "" for
// nil, which stands for the code outside every function.
func functionName(function *ast.FuncDecl) string {
	if function == nil {
		return ""
	}
	if function.Recv == nil || len(function.Recv.List) == 0 {
		return function.Name.Name
	}
	receiver := function.Recv.List[0].Type
	for {
		switch r := receiver.(type) {
		case *ast.StarExpr:
			receiver = r.X
			continue
		case *ast.IndexExpr:
			receiver = r.X
			continue
		case *ast.IndexListExpr:
			receiver = r.X
			continue
		case *ast.ParenExpr:
			receiver = r.X
			continue
		case *ast.Ident:
			return r.Name + "." + function.Name.Name
		}
		return "?." + function.Name.Name
	}
}

// describe names a function for a message.
func describe(function *ast.FuncDecl) string {
	if function == nil {
		return "the code outside every function"
	}
	return "the function " + functionName(function)
}

func dotImportRule() rule {
	return rule{
		text:      "product code imports no package with a dot, so that every use of a package names it",
		written:   "internal/rules/doc.go: the checks of this package know a package by the name before the dot",
		exception: "none: import the package under its name",
	}
}

// A dot import would hide the use of a package from every check of this
// package.
func TestProductCode_HasNoDotImport(t *testing.T) {
	t.Parallel()
	report(t, dotImportRule(), checkDotImports(product(loadModule(t), testSupport())))
}

// checkDotImports reports every dot import.
func checkDotImports(files []*source) []finding {
	var findings []finding
	for _, file := range files {
		for _, spec := range file.syntax.Imports {
			if spec.Name != nil && spec.Name.Name == "." {
				findings = append(findings, file.at(spec, "got a dot import of %s, want the package imported under its name", spec.Path.Value))
			}
		}
	}
	return findings
}

func TestCheckDotImports(t *testing.T) {
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{name: "named_imports", texts: map[string]string{"internal/app/app.go": `package app

import (
	"fmt"
	text "strings"
)

func name() string { return fmt.Sprint(text.ToUpper("a")) }
`}},
		{name: "dot_import", texts: map[string]string{"internal/app/app.go": `package app

import . "os/exec" // finding

func start() *Cmd { return Command("true") }
`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkDotImports(sample(t, tt.texts)), tt.texts)
		})
	}
}

func supportRule() rule {
	return rule{
		text:      "product code imports neither a package that is test support only nor a development tool",
		written:   "internal/rules/doc.go; CONTRIBUTING.md, \"Go\": everything of the product lives under internal",
		exception: "none: a package that the product uses is product code and leaves testSupport() in internal/rules/source_test.go",
	}
}

// The classification of a package as test support holds only while no
// product code uses it.
func TestProductCode_ImportsNoTestSupport(t *testing.T) {
	t.Parallel()
	files := loadModule(t)
	if !exists(files, "cmd/starshift") {
		t.Fatalf("packages of the module: got none in cmd/starshift, want the main package of the product")
	}
	report(t, supportRule(), checkSupport(product(files, testSupport()), testSupport()))
}

// checkSupport reports every import of a test support package or of a
// development tool.
func checkSupport(files []*source, support []place) []finding {
	var findings []finding
	for _, file := range files {
		for _, spec := range file.syntax.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			pkg, ok := file.local(imported)
			if !ok {
				continue
			}
			switch {
			case within(pkg, support):
				findings = append(findings, file.at(spec, "got an import of %s, which is test support only, want no such import in product code", pkg))
			case below(pkg, toolsDir):
				findings = append(findings, file.at(spec, "got an import of %s, which is a development tool, want no such import in product code", pkg))
			}
		}
	}
	return findings
}

func TestCheckSupport(t *testing.T) {
	support := []place{{pkg: "internal/fixture", reason: "a fixture of the tests"}}
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{name: "product_imports_product", texts: map[string]string{"internal/app/app.go": `package app

import "example.test/app/internal/other"

func name() string { return other.Name() }
`}},
		{name: "product_imports_test_support_and_a_tool", texts: map[string]string{"internal/app/app.go": `package app

import (
	"example.test/app/internal/fixture/server" // finding
	"example.test/app/internal/tools/check" // finding
)

func name() string { return server.Name() + check.Name() }
`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkSupport(sample(t, tt.texts), support), tt.texts)
		})
	}
}

func TestProduct(t *testing.T) {
	files := sample(t, map[string]string{
		"cmd/app/main.go":                    "package main\n",
		"internal/app/app.go":                "package app\n",
		"internal/fixture/fixture.go":        "package fixture\n",
		"internal/fixture/server/server.go":  "package server\n",
		"internal/fixtures/fixtures.go":      "package fixtures\n",
		"internal/tools/check/main.go":       "package main\n",
		"internal/toolsmith/toolsmith.go":    "package toolsmith\n",
		"internal/ingress/switchtest/app.go": "package switchtest\n",
	})
	var got []string
	for _, file := range product(files, []place{{pkg: "internal/fixture", reason: "a fixture of the tests"}}) {
		got = append(got, file.pkg)
	}
	want := []string{"cmd/app", "internal/app", "internal/fixtures", "internal/ingress/switchtest", "internal/toolsmith"}
	if !slices.Equal(got, want) {
		t.Errorf("packages of product code: got %v, want %v", got, want)
	}
}

func TestFunctionName(t *testing.T) {
	files := sample(t, map[string]string{"internal/app/app.go": `package app

type T struct{}

type G[K comparable] struct{}

func plain() {}

func (T) value() {}

func (t *T) pointer() {}

func (g *G[K]) generic() {}
`})
	var got []string
	for _, decl := range files[0].syntax.Decls {
		if function, ok := decl.(*ast.FuncDecl); ok {
			got = append(got, functionName(function))
		}
	}
	want := []string{"plain", "T.value", "T.pointer", "G.generic"}
	if !slices.Equal(got, want) {
		t.Errorf("names of the functions: got %v, want %v", got, want)
	}
	if got := functionName(nil); got != "" {
		t.Errorf("functionName(nil): got %q, want the empty name of the code outside every function", got)
	}
}

func TestDefaultName(t *testing.T) {
	tests := []struct {
		imported string
		want     string
	}{
		{imported: "os", want: "os"},
		{imported: "os/exec", want: "exec"},
		{imported: "math/rand/v2", want: "rand"},
		{imported: "go.yaml.in/yaml/v4", want: "yaml"},
		{imported: "example.test/app/internal/secret", want: "secret"},
	}
	for _, tt := range tests {
		t.Run(tt.imported, func(t *testing.T) {
			if got := defaultName(tt.imported); got != tt.want {
				t.Errorf("defaultName(%q): got %q, want %q", tt.imported, got, tt.want)
			}
		})
	}
}

// The message of a failed check names the place, the rule, the document
// and the way to an exception.
func TestFinding_String(t *testing.T) {
	tests := []struct {
		name    string
		finding finding
		want    string
	}{
		{name: "line_of_a_file", finding: finding{file: "internal/app/app.go", line: 7, text: "got x, want y"}, want: "internal/app/app.go:7: got x, want y"},
		{name: "entry_of_a_table", finding: finding{file: "internal/app", text: "got x, want y"}, want: "internal/app: got x, want y"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.finding.String(); got != tt.want {
				t.Errorf("String(): got %q, want %q", got, tt.want)
			}
		})
	}
}
