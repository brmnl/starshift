package rules

import (
	"go/ast"
	"go/token"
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
	// reveal is the name of the one method of the type that returns the
	// bytes of a secret.
	reveal string
	// inner is the name of the method of the type that returns the bytes
	// to the code of its own package, or empty where the type has none.
	inner string
}

// secretValue returns the type of rule 4: secret.Value, whose bytes
// leave through the method Reveal only. Inside the package the method
// bytes returns them without a copy.
func secretValue() secretType {
	return secretType{pkg: "internal/secret", name: "Value", reveal: "Reveal", inner: "bytes"}
}

func secretRule() rule {
	return rule{
		text: "a secret is a value of the type secret.Value; no code formats, logs, serialises or converts such a value, " +
			"puts it into an error message or passes it to a program as an argument, and none does so with the bytes that Reveal returns; " +
			"only the methods of the type itself are outside the rule, because they give the fixed text for each of these uses",
		written:   "CONTRIBUTING.md, \"Rules specific to this project\", rule 4; AGENTS.md, \"Rules that tools do not enforce\"; docs/spec/12-secrets.md, SCT-027 and SCT-030",
		exception: "none: pass the value on as a secret.Value, and call Reveal only where the secret is handed to its consumer",
	}
}

// The check covers these requirements in part:
//
//   - SCT-027: a secret value is a distinct type, and no code renders one
//     in another way than through the methods of the type, which give the
//     fixed text: no value is formatted, logged, serialised or converted.
//   - SCT-030, rows "Command-line arguments" and "Command echoes": no
//     secret value and none of its bytes is an argument of a program that
//     is started, or a part of a formatted text.
//
// It reads the package of the type as well, which holds the sources and
// the resolution of secrets: there only the methods of the type are left
// out, and the method that returns the bytes to the package counts as
// Reveal does.
//
// It is no test of the row "File modes and absence of secrets in files
// (SEC-025, SEC-026)" of SEC-027: that row asks for a search for marker
// values in files, arguments, records and logs, and this check looks at
// no write to a file. The tests that search for marker values carry that
// row.
//
// It knows a secret value by its declaration: a parameter, a result, a
// receiver or a variable that is declared with the type, and a member
// whose name is the name of a struct field of the type anywhere in the
// module. It knows the bytes of a secret by the call of the method
// Reveal, whatever the call is made on, also inside a conversion, a
// slice or a joined text. It cannot see a variable that ":=" declares, a
// struct that holds a secret and is formatted as a whole, the bytes of a
// secret once a variable holds them, the content of a source before it
// becomes a value of the type, or a logger whose methods have other names
// than the usual ones.
//
// Spec: SCT-027, SCT-030
func TestProductCode_KeepsSecretsOutOfTexts(t *testing.T) {
	t.Parallel()
	files := product(loadModule(t), testSupport())
	secret := secretValue()
	if !declaresSecret(files, secret) {
		t.Errorf("the package %s: got no type %s with a method %s, want both, because the check knows a secret by these names; "+
			"change secretValue() in internal/rules/secrets_test.go together with the type", secret.pkg, secret.name, secret.reveal)
	}
	report(t, secretRule(), checkSecrets(files, secret))
}

// declaresSecret reports whether the package of the secret type declares
// the type and its method that returns the bytes.
func declaresSecret(files []*source, secret secretType) bool {
	var hasType, hasMethod bool
	for _, file := range files {
		if file.pkg != secret.pkg {
			continue
		}
		for _, decl := range file.syntax.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if declared, ok := spec.(*ast.TypeSpec); ok && declared.Name.Name == secret.name {
						hasType = true
					}
				}
			case *ast.FuncDecl:
				if d.Name.Name == secret.reveal && d.Recv != nil && len(d.Recv.List) == 1 && holdsSecret(file, d.Recv.List[0].Type, secret) {
					hasMethod = true
				}
			}
		}
	}
	return hasType && hasMethod
}

// checkSecrets reports every secret value that is an argument of a
// function that formats, logs or serialises, that makes an error or a
// command, or that converts the value to a text, and the bytes of a
// secret that are an argument of such a function. A conversion of the
// bytes alone is no finding: an environment variable of the consumer
// needs one. The methods of the secret type are not looked at: they are
// the type.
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
		// The method that returns the bytes to the package of the type
		// exists there only.
		accessors := []string{secret.reveal}
		if file.pkg == secret.pkg && secret.inner != "" {
			accessors = append(accessors, secret.inner)
		}
		for _, decl := range file.syntax.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok || methodOfSecret(file, function, secret) {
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
					switch {
					case isSecret(argument):
						findings = append(findings, file.at(argument, "got a secret value given to %s, want no secret value in a text, a log, a serialised form, an error or an argument list", target))
					case conversion(call) == "" && revealed(argument, accessors):
						findings = append(findings, file.at(argument, "got the bytes of a secret, as %s returns them, given to %s, want the bytes of a secret in no text, log, serialised form, error or argument list", secret.reveal, target))
					}
				}
				return true
			})
		}
	}
	return findings
}

// methodOfSecret reports whether a function is a method of the secret
// type, in the package that declares the type.
func methodOfSecret(file *source, function *ast.FuncDecl, secret secretType) bool {
	return file.pkg == secret.pkg && function.Recv != nil && len(function.Recv.List) == 1 &&
		holdsSecret(file, function.Recv.List[0].Type, secret)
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

// revealed reports whether an expression is the bytes of a secret: a call
// of one of the methods that return them, or a conversion, a slice or a
// joined text of such bytes.
func revealed(expr ast.Expr, accessors []string) bool {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return revealed(e.X, accessors)
	case *ast.SliceExpr:
		return revealed(e.X, accessors)
	case *ast.BinaryExpr:
		return e.Op == token.ADD && (revealed(e.X, accessors) || revealed(e.Y, accessors))
	case *ast.CallExpr:
		if conversion(e) != "" {
			return len(e.Args) == 1 && revealed(e.Args[0], accessors)
		}
		method, ok := e.Fun.(*ast.SelectorExpr)
		return ok && slices.Contains(accessors, method.Sel.Name) && len(e.Args) == 0
	}
	return false
}

// conversion names the conversion to a text that a call is, and returns
// the empty string for every other call.
func conversion(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if fun.Name == "string" {
			return "the conversion string()"
		}
	case *ast.ArrayType:
		if element, ok := fun.Elt.(*ast.Ident); ok && fun.Len == nil && (element.Name == "byte" || element.Name == "rune") {
			return "the conversion []" + element.Name + "()"
		}
	}
	return ""
}

// sink names the function of a call when a secret value must not be one
// of its arguments, and returns the empty string for every other call.
func sink(file *source, call *ast.CallExpr) string {
	if name := conversion(call); name != "" {
		return name
	}
	fun, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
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
	secret := secretType{pkg: "internal/secret", name: "Value", reveal: "Reveal", inner: "bytes"}
	const declared = `package secret

import "fmt"

type Value struct{ content func() []byte }

func (v Value) String() string { return "[redacted]" }

func (v Value) Format(state fmt.State, _ rune) { fmt.Fprint(state, v.String()) }

func (v Value) Reveal() []byte { return append([]byte(nil), v.bytes()...) }

func (v Value) bytes() []byte { return v.content() }

func (v Value) size() string { return fmt.Sprint(len(v.bytes())) }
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
			name: "package_of_the_type_passes_values_on",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/secret/source.go": `package secret

import "fmt"

type resolved struct{ sealed Value }

func resolve(name string, content []byte, known func(string, Value)) (resolved, error) {
	if len(content) == 0 {
		return resolved{}, fmt.Errorf("the secret %s is empty", name)
	}
	value := Value{content: func() []byte { return content }}
	known(name, value)
	return resolved{sealed: value}, nil
}

func same(a, b Value) bool { return string(a.bytes()) == string(b.bytes()) }
`,
			},
		},
		{
			name: "package_of_the_type_formats_a_value",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/secret/source.go": `package secret

import (
	"errors"
	"fmt"
)

type resolved struct{ sealed Value }

func debug(v Value, r resolved) error {
	_ = fmt.Sprintf("%d bytes: %s", len(v.Reveal()), v.Reveal()) // finding
	_ = fmt.Sprintf("the value %s", v.bytes()) // finding
	_ = fmt.Sprint(r.sealed) // finding
	return errors.New("refused: " + string(v.bytes())) // finding
}
`,
			},
		},
		{
			name: "inner_method_outside_the_package_of_the_type",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/app/app.go": `package app

import "fmt"

type buffer struct{ data []byte }

func (b buffer) bytes() []byte { return b.data }

func show(b buffer) string { return fmt.Sprintf("%s", b.bytes()) }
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
			name: "bytes_handed_to_the_consumer",
			texts: map[string]string{
				"internal/secret/secret.go": declared,
				"internal/app/app.go": `package app

import (
	"context"
	"fmt"
	"os/exec"

	"example.test/app/internal/secret"
)

func environment(name string, value secret.Value) []string {
	return []string{name + "=" + string(value.Reveal())}
}

func upload(ctx context.Context, name string, value secret.Value, send func(context.Context, []byte) error) error {
	if err := send(ctx, value.Reveal()); err != nil {
		return fmt.Errorf("upload the secret %s: %w", name, err)
	}
	return nil
}

func start(ctx context.Context, value secret.Value) *exec.Cmd {
	command := exec.CommandContext(ctx, "/usr/bin/tool", "--token-from-environment")
	command.Env = environment("TOKEN", value)
	return command
}
`,
			},
		},
		{
			name: "bytes_formatted_logged_and_passed_as_arguments",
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
	Password secret.Value
	Tokens   []secret.Value
}

type logger interface{ Infof(format string, args ...any) }

func use(ctx context.Context, name string, value secret.Value, r registry, l logger, resolve func(string) secret.Value) error {
	_ = fmt.Sprintf("%s=%s", name, value.Reveal()) // finding
	_ = fmt.Errorf("the secret %s has the value %q", name, string(value.Reveal())) // finding
	slog.Info("resolved", "name", name, "value", value.Reveal()) // finding
	l.Infof("password begins with %s", r.Password.Reveal()[:4]) // finding
	_, _ = json.Marshal(string(r.Tokens[0].Reveal())) // finding
	_ = errors.New("refused: " + string(value.Reveal())) // finding
	_ = exec.CommandContext(ctx, "tool", "--password", string(value.Reveal())) // finding
	token := resolve(name)
	_ = fmt.Sprint((token.Reveal())) // finding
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

func TestDeclaresSecret(t *testing.T) {
	secret := secretType{pkg: "internal/secret", name: "Value", reveal: "Reveal"}
	tests := []struct {
		name  string
		texts map[string]string
		want  bool
	}{
		{
			name: "type_and_method",
			texts: map[string]string{"internal/secret/secret.go": `package secret

type Value struct{ content func() []byte }

func (v Value) Reveal() []byte { return v.content() }
`},
			want: true,
		},
		{
			name: "method_in_another_file_on_a_pointer",
			texts: map[string]string{
				"internal/secret/secret.go": "package secret\n\ntype (\n\tother struct{}\n\tValue struct{ content func() []byte }\n)\n",
				"internal/secret/reveal.go": "package secret\n\nfunc (v *Value) Reveal() []byte { return v.content() }\n",
			},
			want: true,
		},
		{
			name: "type_without_the_method",
			texts: map[string]string{"internal/secret/secret.go": `package secret

type Value struct{ content func() []byte }

func (v Value) Expose() []byte { return v.content() }
`},
		},
		{
			name: "method_of_another_type",
			texts: map[string]string{"internal/secret/secret.go": `package secret

type Value struct{ content func() []byte }

type other struct{}

func (o other) Reveal() []byte { return nil }

func Reveal(v Value) []byte { return v.content() }
`},
		},
		{
			name: "type_in_another_package",
			texts: map[string]string{"internal/app/app.go": `package app

type Value struct{ content func() []byte }

func (v Value) Reveal() []byte { return v.content() }
`},
		},
		{name: "no_package", texts: map[string]string{"internal/app/app.go": "package app\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := declaresSecret(sample(t, tt.texts), secret); got != tt.want {
				t.Errorf("declaresSecret: got %t, want %t", got, tt.want)
			}
		})
	}
}
