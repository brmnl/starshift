package rules

import (
	"go/ast"
	"slices"
	"testing"
)

func contextRule() rule {
	return rule{
		text:      "context.Context is the first parameter of a function and is never stored in a struct",
		written:   "CONTRIBUTING.md, \"Engineering rules\", \"Go\"",
		exception: "none: pass the context to the function that needs it",
	}
}

// The linter reports a struct field of the type context.Context
// (containedctx), and a comment can switch that report off. This check
// has no such switch, and it also reports a context behind a pointer, in
// a slice, an array, a map or a channel, or as a type argument.
//
// It cannot see a context behind a type of another name, such as a type
// that is declared as context.Context, or one that a function value
// holds on to.
func TestProductCode_StoresNoContextInAStruct(t *testing.T) {
	t.Parallel()
	report(t, contextRule(), checkContextFields(product(loadModule(t), testSupport())))
}

// checkContextFields reports every struct field whose type is
// context.Context or is built from it.
func checkContextFields(files []*source) []finding {
	var findings []finding
	for _, file := range files {
		file.walk(func(_ *ast.FuncDecl, node ast.Node) {
			structure, ok := node.(*ast.StructType)
			if !ok {
				return
			}
			for _, field := range structure.Fields.List {
				if holdsContext(file, field.Type) {
					findings = append(findings, file.at(field, "got a struct field that holds a context.Context, want the context as the first parameter of the functions that need it"))
				}
			}
		})
	}
	return findings
}

// holdsContext reports whether a type expression is context.Context or is
// built from it. The parameters of a function type do not count: a field
// may hold a function that takes a context.
func holdsContext(file *source, expr ast.Expr) bool {
	holds := func(inner ast.Expr) bool { return inner != nil && holdsContext(file, inner) }
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		return file.is(e, "context", "Context")
	case *ast.StarExpr:
		return holds(e.X)
	case *ast.ParenExpr:
		return holds(e.X)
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

func TestCheckContextFields(t *testing.T) {
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{
			name: "context_as_a_parameter",
			texts: map[string]string{"internal/app/app.go": `package app

import "context"

type Context struct{ name string }

type runner struct {
	name   string
	own    Context
	cancel context.CancelFunc
	run    func(ctx context.Context) error
}

func (r *runner) start(ctx context.Context) error { return r.run(ctx) }
`},
		},
		{
			name: "context_stored_in_a_struct",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"context"
	"sync/atomic"
)

type runner struct {
	name string
	ctx  context.Context // finding
}

type embedded struct {
	context.Context // finding
}

type hidden struct {
	pointer *context.Context // finding
	list    []context.Context // finding
	byName  map[string]context.Context // finding
	queue   chan context.Context // finding
	latest  atomic.Pointer[context.Context] // finding
}

func local() {
	var session struct {
		ctx context.Context // finding
	}
	_ = session
}
`},
		},
		{
			name: "package_under_another_name",
			texts: map[string]string{"internal/app/app.go": `package app

import std "context"

type runner struct {
	ctx std.Context // finding
}
`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkContextFields(sample(t, tt.texts)), tt.texts)
		})
	}
}
