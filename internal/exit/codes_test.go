package exit

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	// moduleRoot is the root of the repository, seen from this package.
	moduleRoot = "../.."
	// publishedList is the generated list of error codes.
	publishedList = moduleRoot + "/docs/reference/error-codes.md"
	// updateFlag is the flag that writes the generated files again.
	updateFlag = "update"
)

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write "+publishedList+" again from the declaration of the error codes")
	m.Run()
}

// Spec: CLI-031
func TestCodes(t *testing.T) {
	form := regexp.MustCompile(`^[a-z][a-z_]*\.[a-z][a-z0-9_]*$`)
	declarations := Codes()
	if len(declarations) == 0 {
		t.Fatalf("Codes(): got no declaration, want one for every code")
	}
	previous := Code("")
	for _, declaration := range declarations {
		t.Run(string(declaration.Code), func(t *testing.T) {
			if !form.MatchString(string(declaration.Code)) {
				t.Errorf("code: got %q, want the form <area>.<condition> in lower case with underscores", declaration.Code)
			}
			if declaration.Code <= previous {
				t.Errorf("order: got %q after %q, want ascending order and every code once", declaration.Code, previous)
			}
			if len(declaration.Classes) == 0 {
				t.Errorf("classes: got none, want one or more")
			}
			for i, class := range declaration.Classes {
				if !class.Valid() || class == Success {
					t.Errorf("class: got %d, want an exit class of a failure", class)
				}
				if i > 0 && class <= declaration.Classes[i-1] {
					t.Errorf("classes: got %v, want ascending order and every class once", declaration.Classes)
				}
			}
			for _, text := range []struct{ name, value string }{
				{name: "meaning", value: declaration.Meaning},
				{name: "typical next action", value: declaration.Next},
			} {
				if strings.TrimSpace(text.value) == "" {
					t.Errorf("%s: got none, want a sentence", text.name)
				}
				if strings.ContainsAny(text.value, "|\n") || strings.HasSuffix(text.value, ".") {
					t.Errorf("%s: got %q, want one line for a table cell, without a full stop at the end", text.name, text.value)
				}
			}
			got, ok := LookupCode(declaration.Code)
			if !ok || got.Code != declaration.Code {
				t.Errorf("LookupCode(%q): got %q, %t, want the declaration", declaration.Code, got.Code, ok)
			}
		})
		previous = declaration.Code
	}
}

// Spec: CLI-031
func TestLookupCode_NotDeclared(t *testing.T) {
	tests := []struct {
		name string
		code Code
	}{
		{name: "empty", code: ""},
		{name: "unknown_condition", code: "usage.unknown_word"},
		{name: "unknown_area", code: "plan.failed"},
		{name: "other_letter_case", code: "Usage.Unknown_Command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, ok := LookupCode(tt.code); ok {
				t.Errorf("LookupCode(%q): got the declaration of %q, want none", tt.code, got.Code)
			}
		})
	}
}

// Spec: CLI-031
func TestCodes_EveryConstantIsDeclared(t *testing.T) {
	constants := codeConstants(t)
	var declared []Code
	for _, declaration := range Codes() {
		declared = append(declared, declaration.Code)
	}
	for name, code := range constants {
		t.Run(name, func(t *testing.T) {
			if !slices.Contains(declared, code) {
				t.Errorf("constant %s: got no declaration of %q in Codes(), want one", name, code)
			}
		})
	}
	for _, code := range declared {
		t.Run(string(code), func(t *testing.T) {
			count := 0
			for _, value := range constants {
				if value == code {
					count++
				}
			}
			if count != 1 {
				t.Errorf("constants with the value %q: got %d, want 1", code, count)
			}
		})
	}
}

// Spec: CLI-031
func TestEveryErrorIsCreatedWithADeclaredCode(t *testing.T) {
	constants := codeConstants(t)
	files := productFiles(t)
	if !slices.Contains(files, filepath.Join(moduleRoot, "internal", "cli", "report.go")) {
		t.Fatalf("product files: got %v, want the files of the module", files)
	}
	created := 0
	for _, name := range files {
		problems, count := undeclaredCodes(t, name, nil, constants)
		created += count
		for _, problem := range problems {
			t.Errorf("%s", problem)
		}
	}
	if created == 0 {
		t.Errorf("errors created in the product code: got none, want the check to find them")
	}
}

// Spec: CLI-031
func TestUndeclaredCodes(t *testing.T) {
	constants := map[string]Code{"UsageUnknownCommand": UsageUnknownCommand}
	tests := []struct {
		name string
		body string
		want int
	}{
		{name: "declared_constant", body: `return &exit.StructuredError{Class: exit.Usage, Code: exit.UsageUnknownCommand}`, want: 0},
		{name: "declared_constant_inside_the_package", body: `return &StructuredError{Class: Usage, Code: UsageUnknownCommand}`, want: 0},
		{name: "text_of_a_declared_code", body: `return &exit.StructuredError{Code: "usage.unknown_command"}`, want: 1},
		{name: "text_of_another_code", body: `return &exit.StructuredError{Code: "plan.failed"}`, want: 1},
		{name: "constant_that_does_not_exist", body: `return &exit.StructuredError{Code: exit.PlanFailed}`, want: 1},
		{name: "constant_of_another_package", body: `return &exit.StructuredError{Code: plan.UsageUnknownCommand}`, want: 1},
		{name: "code_from_a_variable", body: `return &exit.StructuredError{Code: code}`, want: 1},
		{name: "converted_text", body: `return &exit.StructuredError{Code: exit.Code("plan.failed")}`, want: 2},
		{name: "no_code", body: `return &exit.StructuredError{Class: exit.Usage}`, want: 1},
		{name: "fields_without_names", body: `return &exit.StructuredError{exit.Usage, "plan.failed", "", exit.Scope{}, "", "", nil}`, want: 1},
		{name: "code_assigned_later", body: `e := &exit.StructuredError{Code: exit.UsageUnknownCommand}; e.Code = "plan.failed"; return e`, want: 1},
		{name: "declared_constant_assigned_later", body: `e := &exit.StructuredError{Code: exit.UsageUnknownCommand}; e.Code = exit.UsageUnknownCommand; return e`, want: 0},
		{name: "conversion_alone", body: `return exit.Code(name)`, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := "package sample\n\nfunc create() any {\n\t" + tt.body + "\n}\n"
			got, _ := undeclaredCodes(t, "sample.go", []byte(source), constants)
			if len(got) != tt.want {
				t.Errorf("problems found in %q: got %d (%v), want %d", tt.body, len(got), got, tt.want)
			}
		})
	}
}

// Spec: CLI-031
func TestPublishedListOfCodes(t *testing.T) {
	want := renderCodes(Codes())
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.MkdirAll(filepath.Dir(publishedList), 0o750); err != nil {
			t.Fatalf("create the folder of the list: got error %v, want none", err)
		}
		if err := os.WriteFile(publishedList, []byte(want), 0o600); err != nil {
			t.Fatalf("write the list: got error %v, want none", err)
		}
	}
	got, err := os.ReadFile(publishedList)
	if err != nil {
		t.Fatalf("read the list: got error %v, want the file; run the test with -update to write it", err)
	}
	if string(got) != want {
		t.Errorf("%s:\n got %q\nwant %q\nrun the test with -update to write it again", publishedList, got, want)
	}
}

// renderCodes writes the published list of error codes.
func renderCodes(declarations []CodeDeclaration) string {
	var b strings.Builder
	b.WriteString("# Error codes\n\n")
	b.WriteString("Every error that `starshift` reports carries a code of the form `<area>.<condition>` ([15-cli-and-output.md](../spec/15-cli-and-output.md), CLI-030, CLI-031). ")
	b.WriteString("A code identifies one condition. It never changes its meaning and never moves to another exit class; new codes can be added in any release. ")
	b.WriteString("A program decides by the exit class ([00-overview.md](../spec/00-overview.md), section 7) and may use the code for finer distinctions.\n\n")
	b.WriteString("This list holds every code that this version of `starshift` can report, each with the exit class that the error leads to on its own. ")
	b.WriteString("It is written from the declaration in `internal/exit/codes.go` and is not changed by hand: `go test ./internal/exit -update` writes it again, and a test fails when the two differ.\n\n")
	b.WriteString("| Code | Exit class | Meaning | Typical next action |\n|---|---|---|---|\n")
	for _, declaration := range declarations {
		classes := make([]string, 0, len(declaration.Classes))
		for _, class := range declaration.Classes {
			classes = append(classes, strconv.Itoa(int(class)))
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", declaration.Code, strings.Join(classes, " or "), declaration.Meaning, declaration.Next)
	}
	return b.String()
}

// codeConstants reads the constants of the type Code from the source of
// this package and returns the value of each by its name.
func codeConstants(t *testing.T) map[string]Code {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "codes.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse codes.go: got error %v, want none", err)
	}
	constants := map[string]Code{}
	for _, decl := range file.Decls {
		general, ok := decl.(*ast.GenDecl)
		if !ok || general.Tok != token.CONST {
			continue
		}
		for _, spec := range general.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if typeName, ok := value.Type.(*ast.Ident); !ok || typeName.Name != "Code" {
				continue
			}
			for i, name := range value.Names {
				literal, ok := value.Values[i].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					t.Fatalf("constant %s: got a value that is no text, want the code as text", name.Name)
				}
				text, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatalf("constant %s: got error %v, want the code as text", name.Name, err)
				}
				constants[name.Name] = Code(text)
			}
		}
	}
	if len(constants) == 0 {
		t.Fatalf("constants of the type Code in codes.go: got none, want one for every code")
	}
	return constants
}

// productFiles returns the Go files of the module that are no tests.
func productFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(moduleRoot, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			base := entry.Name()
			if name != moduleRoot && (strings.HasPrefix(base, ".") || slices.Contains([]string{"bin", "dist", "docs", "testdata", "vendor"}, base)) {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			files = append(files, name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("list the files of the module: got error %v, want none", err)
	}
	return files
}

// undeclaredCodes checks one Go file: every structured error that it
// creates names its fields and takes its code from a constant of this
// package, a code is assigned only from such a constant, and no text is
// converted to a code. It returns the problems found and the number of
// structured errors that the file creates. A nil source is read from the
// file.
func undeclaredCodes(t *testing.T, name string, source []byte, constants map[string]Code) ([]string, int) {
	t.Helper()
	files := token.NewFileSet()
	var src any
	if source != nil {
		src = source
	}
	file, err := parser.ParseFile(files, name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: got error %v, want none", name, err)
	}
	// Inside this package the names are used without the package name.
	inPackage := file.Name.Name == "exit"

	// isType reports whether the expression names the type of this package.
	isType := func(expr ast.Expr, typeName string) bool {
		switch e := expr.(type) {
		case *ast.Ident:
			return inPackage && e.Name == typeName
		case *ast.SelectorExpr:
			pkg, ok := e.X.(*ast.Ident)
			return ok && pkg.Name == "exit" && e.Sel.Name == typeName
		}
		return false
	}
	// isDeclared reports whether the expression is a constant of the codes.
	isDeclared := func(expr ast.Expr) bool {
		switch e := expr.(type) {
		case *ast.Ident:
			_, ok := constants[e.Name]
			return inPackage && ok
		case *ast.SelectorExpr:
			pkg, isIdent := e.X.(*ast.Ident)
			_, ok := constants[e.Sel.Name]
			return isIdent && pkg.Name == "exit" && ok
		}
		return false
	}

	var problems []string
	report := func(node ast.Node, message string) {
		problems = append(problems, fmt.Sprintf("%s: %s", files.Position(node.Pos()), message))
	}
	created := 0
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.CompositeLit:
			if !isType(n.Type, "StructuredError") {
				return true
			}
			created++
			hasCode := false
			for _, element := range n.Elts {
				field, ok := element.(*ast.KeyValueExpr)
				if !ok {
					report(n, "got a structured error with fields without names, want every field named")
					return true
				}
				if key, ok := field.Key.(*ast.Ident); ok && key.Name == "Code" {
					hasCode = true
					if !isDeclared(field.Value) {
						report(field.Value, "got a code that is no constant of the package exit, want a declared code")
					}
				}
			}
			if !hasCode {
				report(n, "got a structured error without a code, want a declared code")
			}
		case *ast.AssignStmt:
			for i, left := range n.Lhs {
				selector, ok := left.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "Code" || i >= len(n.Rhs) {
					continue
				}
				if !isDeclared(n.Rhs[i]) {
					report(n.Rhs[i], "got a code assigned from something other than a constant of the package exit, want a declared code")
				}
			}
		case *ast.CallExpr:
			if isType(n.Fun, "Code") {
				report(n, "got a value converted to a code, want a declared code")
			}
		}
		return true
	})
	return problems, created
}
