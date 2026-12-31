package rules

import (
	"go/ast"
	"testing"
)

func descriptorRule() rule {
	return rule{
		text: "a program that starshift starts receives its standard input, standard output and standard error and no other open file: " +
			"no code hands a further file to a command",
		written:   "docs/spec/16-security.md, SEC-011; docs/design/threat-model.md, section 7, row 22",
		exception: "none: a program receives a value through its environment, its standard input or a socket that it opens by its path",
	}
}

// The standard library hands a child process the standard streams and
// the files of the field ExtraFiles of a command, and it opens every file
// of its own with the close-on-exec mark. A file that was open when
// starshift itself was started is marked at the start of the program
// (subprocess.MarkInherited). What is left is the field, which this check
// covers: no product code names it.
//
// The check covers this row in part:
//
//   - SEC-027, row "What a started program is and receives": no code
//     passes a file to a program on purpose.
//
// It reads names only. It cannot see a file that reaches a program
// through a system call below the package os/exec, which the rule on the
// places that start a program reports (TestProductCode_StartsPrograms).
//
// Spec: SEC-011, SEC-027
func TestProductCode_HandsNoFileToAProgram(t *testing.T) {
	t.Parallel()
	report(t, descriptorRule(), checkExtraFiles(product(loadModule(t), testSupport())))
}

// checkExtraFiles reports every place that names the field ExtraFiles:
// as a field of a value, or as a key of a composite literal.
func checkExtraFiles(files []*source) []finding {
	const field = "ExtraFiles"
	var findings []finding
	for _, file := range files {
		file.walk(func(_ *ast.FuncDecl, node ast.Node) {
			switch n := node.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == field {
					findings = append(findings, file.at(n, "got the field ExtraFiles of a command, want a command that receives the standard streams and no other file"))
				}
			case *ast.KeyValueExpr:
				if key, ok := n.Key.(*ast.Ident); ok && key.Name == field {
					findings = append(findings, file.at(n, "got the field ExtraFiles of a command, want a command that receives the standard streams and no other file"))
				}
			}
		})
	}
	return findings
}

func TestCheckExtraFiles(t *testing.T) {
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{
			name: "command_with_the_standard_streams",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"context"
	"os"
	"os/exec"
)

func start(ctx context.Context, path string, output *os.File) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path)
	cmd.Stdout, cmd.Stderr = output, output
	return cmd
}
`},
		},
		{
			name: "file_handed_to_a_command",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"context"
	"os"
	"os/exec"
)

func start(ctx context.Context, path string, lock *os.File) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path)
	cmd.ExtraFiles = []*os.File{lock} // finding
	return cmd
}

func literal(path string, lock *os.File) *exec.Cmd {
	return &exec.Cmd{
		Path:       path,
		ExtraFiles: []*os.File{lock}, // finding
	}
}
`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkExtraFiles(sample(t, tt.texts)), tt.texts)
		})
	}
}
