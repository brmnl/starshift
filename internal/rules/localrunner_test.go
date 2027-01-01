package rules

import (
	"go/ast"
	"testing"
)

// localRunnerRule is the rule that no command runs a fixed script on the
// operator machine in the place of a server.
func localRunnerRule() rule {
	return rule{
		text: "the runner that starts a fixed script on the machine of the caller stands for a server in tests, and no command uses it: " +
			"its error for a script that hangs lists the processes of the script",
		written:   "internal/script/local.go; docs/plans/0002-implementation-and-tests.md",
		exception: "there is none: a command reaches a server through internal/transport",
	}
}

// modelServer is the package of the model of a server, which runs the
// fixed scripts locally. Only tests and test support import it.
const modelServer = "internal/engine/model"

func TestProductCode_UsesNoLocalRunner(t *testing.T) {
	t.Parallel()
	report(t, localRunnerRule(), checkLocalRunner(product(loadModule(t), testSupport())))
}

// checkLocalRunner reports every use of the local runner outside its own
// package and the model of a server, and every import of that model.
func checkLocalRunner(files []*source) []finding {
	var findings []finding
	for _, file := range files {
		if below(file.pkg, modelServer) {
			continue
		}
		for _, spec := range file.syntax.Imports {
			if spec.Path.Value == `"`+file.module+"/"+modelServer+`"` {
				findings = append(findings, file.at(spec, "imports the model of a server, want it in tests only"))
			}
		}
		file.walk(func(_ *ast.FuncDecl, node ast.Node) {
			if expr, ok := node.(ast.Expr); ok && file.is(expr, file.module+"/internal/script", "LocalRunner") {
				findings = append(findings, file.at(node, "uses the local runner of fixed scripts, want a runner of internal/transport"))
			}
		})
	}
	return findings
}

func TestCheckLocalRunner(t *testing.T) {
	texts := map[string]string{
		"cmd/app/main.go": `package main

import (
	"example.test/app/internal/engine/model" // finding
	"example.test/app/internal/script"
)

var runner = script.LocalRunner{} // finding
var server = model.New()
var other = script.Deadline
`,
		"internal/engine/model/server.go": `package model

import "example.test/app/internal/script"

var runner = script.LocalRunner{}
`,
	}
	expect(t, checkLocalRunner(sample(t, texts)), texts)
}
