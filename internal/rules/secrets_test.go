package rules

import (
	"go/ast"
	"slices"
	"strings"
	"testing"
)

// secretType names the type of secret values.
type secretType struct {
	// pkg is the package that declares the type.
	pkg string
	// name is the name of the type.
	name string
}

// secretValue returns the type of rule 4: secret.Value.
func secretValue() secretType {
	return secretType{pkg: "internal/secret", name: "Value"}
}

func secretRule() rule {
	return rule{
		text: "a secret is a value of the type secret.Value; outside internal/secret no code formats, logs, serialises or converts such a value, " +
			"puts it into an error message or passes it to a program as an argument",
		written:   "CONTRIBUTING.md, \"Rules specific to this project\", rule 4; AGENTS.md, \"Rules that tools do not enforce\"; docs/spec/12-secrets.md, SCT-027 and SCT-030",
		exception: "none: pass the value on as a secret.Value, and let the package internal/secret hand it to the place that consumes it",
	}
}

// The check is ready for the package internal/secret, which does not
// exist when this is written. It finds nothing until a file imports that
// package. From then on it is a test of SCT-027 and SCT-030 and of the
// row "File modes and absence of secrets in files (SEC-025, SEC-026)" of
// SEC-027, and it then carries their comment.
//
// It knows a secret value by its declaration: a parameter, a result, a
// receiver or a variable that is declared with the type, and a member
// whose name is the name of a struct field of the type anywhere in the
// module. It cannot see a variable that ":=" declares, a struct that
// holds a secret and is formatted as a whole, the result of a method
// that returns the value in another type, or a logger whose methods have
// other names than the usual ones.
func TestProductCode_KeepsSecretsOutOfTexts(t *testing.T) {
	t.Parallel()
	files := product(loadModule(t), testSupport())
	if !exists(files, secretValue().pkg) {
		t.Logf("the package %s does not exist yet: the check has no secret value to look for", secretValue().pkg)
	}
	report(t, secretRule(), checkSecrets(files, secretValue()))
}

// checkSecrets reports, outside the package of the secret type, every
// secret value that is an argument of a function that formats, logs or
// serialises, that makes an error or a command, or that converts the
// value to a text.
func checkSecrets(files []*source, secret secretType) []finding {
	fields := map[string]bool{}
	for _, file := range files {
		file.walk(func(_ *ast.FuncDecl, node ast.Node) {
			structure, ok := node.(*ast.StructType)
			if !ok {
				return
			}
			for _, field := range structure.Fields.List {
				if !holdsSecret(file, field.Type, secret) {
					continue
				}
				for _, name := range field.Names {
					fields[name.Name] = true
				}
			}
		})
	}
	var findings []finding
	for _, file := range files {
		if below(file.pkg, secret.pkg) {
			continue
		}
		for _, decl := range file.syntax.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			known := secretNames(file, function, secret)
			isSecret := func(expr ast.Expr) bool { return secretExpr(expr, known, fields) }
			ast.Inspect(function, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				target := sink(file, call)
				if target == "" {
					return true
				}
				for _, argument := range call.Args {
					if isSecret(argument) {
						findings = append(findings, file.at(argument, "got a secret value given to %s, want no secret value in a text, a log, a serialised form, an error or an argument list", target))
					}
				}
				return true
			})
		}
	}
	return findings
}

// holdsSecret reports whether a type expression is the secret type or is
// built from it: a pointer, a slice, an array, a map, a channel or a type
// with the secret type as a type argument.
func holdsSecret(file *source, expr ast.Expr, secret secretType) bool {
	holds := func(inner ast.Expr) bool { return inner != nil && holdsSecret(file, inner, secret) }
	switch e := expr.(type) {
	case *ast.Ident:
		return file.pkg == secret.pkg && e.Name == secret.name
	case *ast.SelectorExpr:
		imported, member, ok := file.selector(e)
		if !ok || member != secret.name {
			return false
		}
		pkg, ok := file.local(imported)
		return ok && pkg == secret.pkg
	case *ast.StarExpr:
		return holds(e.X)
	case *ast.ParenExpr:
		return holds(e.X)
	case *ast.Ellipsis:
		return holds(e.Elt)
	case *ast.ArrayType:
		return holds(e.Elt)
	case *ast.ChanType:
		return holds(e.Value)
	case *ast.MapType:
		return holds(e.Key) || holds(e.Value)
	case *ast.IndexExpr:
		return holds(e.Index)
	case *ast.IndexListExpr:
		return slices.ContainsFunc(e.Indices, holds)
	}
	return false
}

// secretNames returns the names that a function declares with a type
// that holds the secret type: receivers, parameters and results, also of
// the function literals inside it, and declared variables.
func secretNames(file *source, function *ast.FuncDecl, secret secretType) map[string]bool {
	known := map[string]bool{}
	add := func(list *ast.FieldList) {
		if list == nil {
			return
		}
		for _, field := range list.List {
			if !holdsSecret(file, field.Type, secret) {
				continue
			}
			for _, name := range field.Names {
				known[name.Name] = true
			}
		}
	}
	add(function.Recv)
	ast.Inspect(function, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncType:
			add(n.Params)
			add(n.Results)
		case *ast.ValueSpec:
			if n.Type != nil && holdsSecret(file, n.Type, secret) {
				for _, name := range n.Names {
					known[name.Name] = true
				}
			}
		}
		return true
	})
	return known
}

// secretExpr reports whether an expression is a known secret value: a
// known name, a member with the name of a secret field, or an element,
// the address or the target of one.
func secretExpr(expr ast.Expr, known, fields map[string]bool) bool {
	switch e := expr.(type) {
	case *ast.Ident:
		return known[e.Name]
	case *ast.SelectorExpr:
		return fields[e.Sel.Name]
	case *ast.ParenExpr:
		return secretExpr(e.X, known, fields)
	case *ast.StarExpr:
		return secretExpr(e.X, known, fields)
	case *ast.UnaryExpr:
		return secretExpr(e.X, known, fields)
	case *ast.IndexExpr:
		return secretExpr(e.X, known, fields)
	case *ast.SliceExpr:
		return secretExpr(e.X, known, fields)
	}
	return false
}

// sink names the function of a call when a secret value must not be one
// of its arguments, and returns the empty string for every other call.
func sink(file *source, call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		// A conversion to a text.
		if fun.Name == "string" {
			return "the conversion string()"
		}
	case *ast.ArrayType:
		if element, ok := fun.Elt.(*ast.Ident); ok && fun.Len == nil && (element.Name == "byte" || element.Name == "rune") {
			return "the conversion []" + element.Name + "()"
		}
	case *ast.SelectorExpr:
		imported, member, ok := file.selector(fun)
		if !ok {
			if methodSink(fun.Sel.Name) {
				return "the method " + fun.Sel.Name
			}
			return ""
		}
		name := defaultName(imported) + "." + member
		switch {
		case imported == "fmt", imported == "log", imported == "log/slog":
			return name
		case member == "Marshal", member == "MarshalIndent":
			return name
		case imported == "errors" && member == "New":
			return name
		case imported == execPackage && (member == "CommandContext" || member == "Command"):
			return name
		}
	}
	return ""
}

// methodSink reports whether a method name is one of the usual names of
// a method that formats, logs or serialises its arguments.
func methodSink(name string) bool {
	if name == "Encode" || name == "Marshal" {
		return true
	}
	name = strings.TrimSuffix(name, "Context")
	name = strings.TrimSuffix(name, "ln")
	name = strings.TrimSuffix(name, "f")
	return slices.Contains([]string{"Print", "Debug", "Info", "Warn", "Error", "Fatal", "Panic", "Log"}, name)
}

func TestCheckSecrets(t *testing.T) {
	secret := secretType{pkg: "internal/secret", name: "Value"}
	const declared = `package secret

type Value struct{ text string }

func (v Value) String() string { return "[redacted]" }

func describe(v Value) string { return "secret of " + string(rune(len(v.text))) }
`
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{
			name: "values_passed_on",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/app/app.go": `package app

import (
	"fmt"

	"example.test/app/internal/secret"
)

type registry struct {
	User     string
	Password secret.Value
}

func deliver(name string, value secret.Value, send func(secret.Value) error) error {
	if err := send(value); err != nil {
		return fmt.Errorf("deliver the secret %s: %w", name, err)
	}
	return nil
}

func login(r registry, send func(string, secret.Value) error) error {
	return send(r.User, r.Password)
}
`,
			},
		},
		{
			name: "package_of_the_type",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/secret/source.go": `package secret

import "fmt"

func debug(v Value) string { return fmt.Sprintf("%d bytes", len(v.text)) }
`,
			},
		},
		{
			name: "no_secret_package",
			texts: map[string]string{"internal/app/app.go": `package app

import "fmt"

type Value struct{}

func show(v Value) string { return fmt.Sprint(v) }
`},
		},
		{
			name: "secret_formatted_logged_and_serialised",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/app/app.go": `package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"

	"example.test/app/internal/secret"
)

type registry struct {
	User     string
	Password *secret.Value
	Tokens   []secret.Value
}

type logger interface{ Infof(format string, args ...any) }

func use(ctx context.Context, name string, value secret.Value, r registry, l logger) error {
	_ = fmt.Sprintf("%s=%v", name, value) // finding
	_ = fmt.Errorf("the secret %s has the value %s", name, &value) // finding
	slog.Info("resolved", "name", name, "value", value) // finding
	l.Infof("password %v", r.Password) // finding
	_, _ = json.Marshal(r.Tokens[0]) // finding
	_ = errors.New(string(r.Tokens[0])) // finding
	_ = exec.CommandContext(ctx, "tool", "--password", string(value)) // finding
	var other secret.Value
	_ = []byte(other) // finding
	return nil
}
`,
			},
		},
		{
			name: "secret_under_another_import_name",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/app/app.go": `package app

import (
	"fmt"

	hidden "example.test/app/internal/secret"
)

func show(value hidden.Value) string {
	return fmt.Sprint(value) // finding
}
`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkSecrets(sample(t, tt.texts), secret), tt.texts)
		})
	}
}
