package rules

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	execPackage = "os/exec"

	// fromLookup: the function takes the program from the lookup of its
	// package, which searches the absolute entries of a search path.
	fromLookup = "lookup"
	// fromParameter: the function is not exported and receives the path of
	// the program from its callers in the package.
	fromParameter = "parameter"
	// fromConstant: the program is an absolute path that is a constant of
	// the package. HKS-005 and SCT-004 name "/bin/sh" for declared
	// commands; docs/design/threat-model.md, C-1, notes that SEC-014
	// lists sh among the programs that are looked up.
	fromConstant = "constant"
)

// startSite is one function of product code that starts a program.
type startSite struct {
	pkg string
	// function is the name of the function, "Type.name" for a method.
	function string
	// program states how the function names the program: fromLookup,
	// fromParameter or fromConstant.
	program string
	// lookup is the function whose result names the program, for
	// fromLookup.
	lookup string
	// system is set for a program that only one operating system has: the
	// function then stands in a file for that system alone, and every
	// argument is a text written in the call.
	system string
	reason string
}

// startSites returns every function of product code that starts a
// program, with the reason. A function that is not listed and starts a
// program fails TestProductCode_StartsPrograms.
func startSites() []startSite {
	return []startSite{
		{
			pkg:      "internal/hook",
			function: "command",
			program:  fromConstant,
			reason: "the shell of a hook entry: HKS-005 names /bin/sh, and the text of the key run of a declared entry is its one argument after -c, unchanged; " +
				"the environment is the one of HKS-006 and nothing else of the environment of starshift; " +
				"it is the one function of the package that creates a command, so nothing but the text of a declared entry runs (HKS-003); " +
				"internal/subprocess starts the command, in a session of its own and as a child process of the invocation (internal/stop)",
		},
		{
			pkg:      "internal/cosign",
			function: "Verifier.command",
			program:  fromLookup,
			lookup:   "lookPath",
			reason: "cosign on the operator machine, for the verification of the signature of an image of the ingress of the project (ING-002): " +
				"the one function of the package that creates a command, with the program that the lookup finds in the absolute entries of PATH (SEC-014); " +
				"the argument lists are those of the package, with the identity and the issuer of DST-043 as constants and \"--\" before the reference (SEC-016), " +
				"which the package accepts only with a digest; the environment holds the search path, the home directory, the proxy and the trust settings, " +
				"and nothing else of the environment of starshift; every verification has a deadline and is a child process of the invocation (internal/stop)",
		},
		{
			pkg:      "internal/localdocker",
			function: "Client.command",
			program:  fromLookup,
			lookup:   "lookPath",
			reason: "the docker program on the operator machine, for the queries of doctor (OPR-024): the one function of the package that creates a command, " +
				"with the program that the lookup finds in the absolute entries of PATH (SEC-014) and an argument list that is a constant of the package, " +
				"so that no value becomes part of an argument; the environment holds the search path, the home directory and the variables that select " +
				"the configuration of Docker, the engine and the builder, and nothing else of the environment of starshift; " +
				"every start has a deadline and is a child process of the invocation (internal/stop)",
		},
		{
			pkg:      "internal/script",
			function: "LocalRunner.command",
			program:  fromLookup,
			lookup:   "lookPath",
			reason: "Bash for the fixed scripts on the machine of the caller: the constant command line of Shell, " +
				"which reads the text and the values from standard input",
		},
		{
			pkg:      "internal/secret",
			function: "command",
			program:  fromConstant,
			reason: "the shell of a secret command: SCT-004 names /bin/sh, and the command string of the loaded configuration is its one argument after -c, unchanged; " +
				"the environment is the one of SCT-005 and nothing else of the environment of starshift; " +
				"internal/subprocess starts the command, in a session of its own and as a child process of the invocation (internal/stop)",
		},
		{
			pkg:      "internal/source",
			function: "Git.command",
			program:  fromLookup,
			lookup:   "lookPath",
			reason: "the git program on the operator machine, for the version and the snapshot of a build (IMG-010 to IMG-012): the one function of the package that creates a command, " +
				"with the program that the lookup finds in the absolute entries of PATH (SEC-014) and an argument list in which every value is one argument of its own; " +
				"the environment holds the search path, the home directory and the variables that select the configuration of Git, optional locks off and no prompt; " +
				"every start has a deadline and is a child process of the invocation (internal/stop)",
		},
		{
			pkg:      "internal/transport",
			function: "command",
			program:  fromParameter,
			reason: "the OpenSSH client: the one function of the package that starts it, with the path of the Client, " +
				"which FindClient finds through the absolute entries of PATH, and an argument list that the package built",
		},
		{
			pkg:      "internal/transport",
			function: "processTable",
			program:  fromConstant,
			system:   "darwin",
			reason: "the list of the processes of macOS, which has no other source that needs no further dependency: SEC-014 names /bin/ps, for macOS only, " +
				"to find the processes that the client started for jump servers (HST-015); the arguments are constants, the environment holds the language and the time zone, " +
				"the start has a deadline, and the output is refused as a whole when it has another form than expected",
		},
	}
}

func startRule() rule {
	return rule{
		text: "a program is started only through exec.CommandContext, with an argument list and an explicit environment, " +
			"by a function that the table of the places that start a program lists; " +
			"the program is named by the lookup of the package or by a constant absolute path",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 1; docs/spec/16-security.md, SEC-014 to SEC-016",
		exception: "add the function to startSites() in internal/rules/programs_test.go, with the way it names the program and the reason; " +
			"exec.Command, exec.LookPath and the other ways to start a process have no exception",
	}
}

// The check covers these rows in part:
//
//   - SEC-027, row "No value in a shell command line (SEC-015 to SEC-017)":
//     on the operator machine a program starts with an argument list and
//     not through a shell, in the listed functions only.
//   - SEC-014: the path of a program is the result of the lookup of the
//     package or a constant absolute path, and never a bare name that
//     the Go library would look up in every entry of PATH.
//
// It cannot see what a listed function receives: whether an argument
// holds a value that could be read as an option, whether "--" precedes
// the operands (SEC-016), whether the context carries a deadline, and
// whether every caller passes a path that the lookup returned.
//
// Spec: SEC-014, SEC-015, SEC-027
func TestProductCode_StartsPrograms(t *testing.T) {
	t.Parallel()
	report(t, startRule(), checkStarts(product(loadModule(t), testSupport()), startSites()))
}

// checkStarts reports every way of starting a program that the rule does
// not allow, every function that starts one and is not in the table, and
// every entry of the table that starts none.
func checkStarts(files []*source, sites []startSite) []finding {
	var findings []finding
	used := map[int]bool{}
	for _, file := range files {
		calls := map[ast.Expr]bool{}
		file.walk(func(function *ast.FuncDecl, node ast.Node) {
			switch n := node.(type) {
			case *ast.CallExpr:
				if file.is(n.Fun, execPackage, "CommandContext") {
					calls[n.Fun] = true
					findings = append(findings, checkStart(files, file, function, n, sites, used)...)
				}
				if name, ok := n.Fun.(*ast.Ident); ok && name.Name == "new" && len(n.Args) == 1 && file.is(n.Args[0], execPackage, "Cmd") {
					findings = append(findings, file.at(n, "got a command made with new(exec.Cmd), want exec.CommandContext"))
				}
			case *ast.CompositeLit:
				if file.is(n.Type, execPackage, "Cmd") {
					findings = append(findings, file.at(n, "got a command written as a literal of exec.Cmd, want exec.CommandContext"))
				}
			case *ast.SelectorExpr:
				findings = append(findings, checkStarter(file, n, calls)...)
			}
		})
	}
	for i, site := range sites {
		if !used[i] && exists(files, site.pkg) {
			findings = append(findings, finding{file: site.pkg, text: fmt.Sprintf(
				"got an entry of startSites() for %s, which starts no program: want the entry removed", site.function)})
		}
	}
	return findings
}

// checkStarter reports a name that starts a process in another way than
// a call of exec.CommandContext.
func checkStarter(file *source, selected *ast.SelectorExpr, calls map[ast.Expr]bool) []finding {
	switch {
	case file.is(selected, execPackage, "CommandContext"):
		if !calls[selected] {
			return []finding{file.at(selected, "got exec.CommandContext used as a value, want a call at the place that starts the program")}
		}
	case file.is(selected, execPackage, "Command"):
		return []finding{file.at(selected, "got exec.Command, want exec.CommandContext, so that the program has a deadline")}
	case file.is(selected, execPackage, "LookPath"):
		return []finding{file.at(selected, "got exec.LookPath, want the lookup of the package, which searches the absolute entries of PATH only")}
	case file.is(selected, "os", "StartProcess"), file.is(selected, "syscall", "Exec", "ForkExec", "StartProcess"):
		return []finding{file.at(selected, "got a process started through %s, want exec.CommandContext", selected.Sel.Name)}
	}
	return nil
}

// checkStart checks one call of exec.CommandContext.
func checkStart(files []*source, file *source, function *ast.FuncDecl, call *ast.CallExpr, sites []startSite, used map[int]bool) []finding {
	index := slices.IndexFunc(sites, func(site startSite) bool {
		return site.pkg == file.pkg && site.function == functionName(function)
	})
	if index < 0 || function == nil {
		return []finding{file.at(call, "got a program started in %s of %s, want a function that startSites() lists", describe(function), file.pkg)}
	}
	used[index] = true
	site := sites[index]
	if len(call.Args) < 2 {
		return []finding{file.at(call, "got a call without a program, want exec.CommandContext(ctx, program, arguments...)")}
	}
	findings := checkProgram(files, file, function, call.Args[1], site)
	if site.system != "" && !strings.HasSuffix(file.name, "_"+site.system+".go") {
		findings = append(findings, file.at(call, "got a program of %s started in a file for every system, want a file whose name ends with _%s.go", site.system, site.system))
	}

	for _, argument := range call.Args[2:] {
		if _, written := argument.(*ast.BasicLit); site.system != "" && !written {
			findings = append(findings, file.at(argument, "got an argument that is no text written in the call, want constant arguments for a program of %s", site.system))
			continue
		}
		if !plain(argument) {
			findings = append(findings, file.at(argument, "got an argument that is computed in the call, want an argument list that holds one value in each element"))
		}
	}

	variable := assignedTo(function, call)
	if variable == "" {
		return append(findings, file.at(call, "got a command that no variable holds, want cmd := exec.CommandContext(...) and an explicit environment in cmd.Env"))
	}
	fields := assignedFields(function, variable)
	if !fields["Env"] {
		findings = append(findings, file.at(call, "got no assignment to %s.Env in the function, want an explicit environment", variable))
	}
	for _, field := range []string{"Path", "Args"} {
		if fields[field] {
			findings = append(findings, file.at(call, "got an assignment to %s.%s in the function, want the program and the arguments given to exec.CommandContext", variable, field))
		}
	}
	return findings
}

// checkProgram checks that a call names its program in the way that the
// entry of the table states.
func checkProgram(files []*source, file *source, function *ast.FuncDecl, program ast.Expr, site startSite) []finding {
	name, isName := program.(*ast.Ident)
	switch site.program {
	case fromLookup:
		if !isName || !assignedFrom(function, name.Name, site.lookup) {
			return []finding{file.at(program, "got a program that is no variable assigned from %s in this function, want the result of the lookup of the package", site.lookup)}
		}
	case fromParameter:
		var findings []finding
		if !isName || !isParameter(function, name.Name) {
			findings = append(findings, file.at(program, "got a program that is no parameter of the function, want the path that the callers in the package pass"))
		}
		if function.Name.IsExported() {
			findings = append(findings, file.at(function, "got an exported function that starts the program its caller names, want a function that only its package can call"))
		}
		return findings
	case fromConstant:
		text, ok := constantText(files, file, program)
		switch {
		case !ok:
			return []finding{file.at(program, "got a program that is neither a text nor a text constant of the package, want the absolute path of the program as a constant")}
		case !strings.HasPrefix(text, "/"):
			return []finding{file.at(program, "got the program %q, a name that the Go library would look up in every entry of PATH, want an absolute path, or the lookup of the package", text)}
		}
	default:
		return []finding{file.at(program, "got the unknown way %q of naming the program in startSites(), want %q, %q or %q", site.program, fromLookup, fromParameter, fromConstant)}
	}
	return nil
}

// constantText returns the text of an expression that is a string
// literal or a text constant that the package of the file declares
// outside every function.
func constantText(files []*source, file *source, expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(e.Value)
		return text, err == nil
	case *ast.Ident:
		for _, other := range files {
			if other.pkg != file.pkg {
				continue
			}
			for _, decl := range other.syntax.Decls {
				general, ok := decl.(*ast.GenDecl)
				if !ok || general.Tok != token.CONST {
					continue
				}
				for _, spec := range general.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, name := range value.Names {
						if name.Name == e.Name && i < len(value.Values) {
							return constantText(files, file, value.Values[i])
						}
					}
				}
			}
		}
	}
	return "", false
}

// assignedFrom reports whether the function assigns the variable from a
// call of the function with the name lookup.
func assignedFrom(function *ast.FuncDecl, variable, lookup string) bool {
	found := false
	ast.Inspect(function, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok || len(assignment.Rhs) != 1 {
			return true
		}
		call, ok := assignment.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		name, ok := call.Fun.(*ast.Ident)
		if !ok || name.Name != lookup {
			return true
		}
		for _, left := range assignment.Lhs {
			if target, ok := left.(*ast.Ident); ok && target.Name == variable {
				found = true
			}
		}
		return true
	})
	return found
}

// isParameter reports whether the function has a parameter with the name.
func isParameter(function *ast.FuncDecl, name string) bool {
	for _, field := range function.Type.Params.List {
		for _, parameter := range field.Names {
			if parameter.Name == name {
				return true
			}
		}
	}
	return false
}

// plain reports whether an argument is a value that exists before the
// call: a name, a member, a literal, an element or a part of a slice, or
// a list of such values. A call and a concatenation are not plain.
func plain(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.Ident, *ast.BasicLit:
		return true
	case *ast.SelectorExpr:
		return plain(e.X)
	case *ast.IndexExpr:
		return plain(e.X) && plain(e.Index)
	case *ast.SliceExpr:
		return plain(e.X) && (e.Low == nil || plain(e.Low)) && (e.High == nil || plain(e.High)) && (e.Max == nil || plain(e.Max))
	case *ast.ParenExpr:
		return plain(e.X)
	case *ast.CompositeLit:
		return !slices.ContainsFunc(e.Elts, func(element ast.Expr) bool { return !plain(element) })
	}
	return false
}

// assignedTo returns the name of the variable to which the function
// assigns the result of the call, or the empty string.
func assignedTo(function *ast.FuncDecl, call *ast.CallExpr) string {
	variable := ""
	ast.Inspect(function, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for i, right := range assignment.Rhs {
			if right != ast.Expr(call) || i >= len(assignment.Lhs) {
				continue
			}
			if target, ok := assignment.Lhs[i].(*ast.Ident); ok {
				variable = target.Name
			}
		}
		return true
	})
	return variable
}

// assignedFields returns the fields of the variable that the function
// assigns.
func assignedFields(function *ast.FuncDecl, variable string) map[string]bool {
	fields := map[string]bool{}
	ast.Inspect(function, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, left := range assignment.Lhs {
			selected, ok := left.(*ast.SelectorExpr)
			if !ok {
				continue
			}
			if owner, ok := selected.X.(*ast.Ident); ok && owner.Name == variable {
				fields[selected.Sel.Name] = true
			}
		}
		return true
	})
	return fields
}

func TestCheckStarts(t *testing.T) {
	sites := []startSite{
		{pkg: "internal/app", function: "Runner.command", program: fromLookup, lookup: "lookPath", reason: "the sample"},
		{pkg: "internal/client", function: "command", program: fromParameter, reason: "the sample"},
		{pkg: "internal/exported", function: "Start", program: fromParameter, reason: "the sample"},
		{pkg: "internal/hook", function: "start", program: fromConstant, reason: "the sample"},
		{pkg: "internal/unknown", function: "start", program: "guess", reason: "the sample"},
		{pkg: "internal/list", function: "list", program: fromConstant, system: "darwin", reason: "the sample"},
	}
	const hook = `package hook

import (
	"context"
	"os/exec"
)

const shell = "/bin/sh"

const bare = "sh"

`
	const lookup = `package app

import (
	"context"
	"os/exec"
)

type Runner struct{}

func lookPath(name string) (string, error) { return "/usr/bin/" + name, nil }

`
	const list = `package list

import (
	"context"
	"os/exec"
)

`
	const client = `package client

import (
	"context"
	"os/exec"
)

`
	tests := []struct {
		name  string
		texts map[string]string
		also  []string
	}{
		{
			name: "listed_functions",
			texts: map[string]string{
				"internal/app/app.go": lookup + `func (r Runner) command(ctx context.Context, arguments []string) (*exec.Cmd, error) {
	program, err := lookPath("tool")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, program, arguments[1:]...)
	cmd.Env = []string{"LC_ALL=C"}
	return cmd, nil
}
`,
				"internal/client/client.go": client + `func command(ctx context.Context, path string, arguments, environment []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, arguments...)
	cmd.Env = environment
	return cmd
}
`,
			},
		},
		{
			name: "function_that_is_not_listed",
			texts: map[string]string{"internal/other/other.go": `package other

import (
	"context"
	"os/exec"
)

func start(ctx context.Context, path string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path) // finding
	cmd.Env = []string{}
	return cmd
}
`},
		},
		{
			name: "command_without_a_context",
			texts: map[string]string{"internal/other/other.go": `package other

import "os/exec"

func start() error {
	return exec.Command("true").Run() // finding
}
`},
		},
		{
			name: "package_imported_under_another_name",
			texts: map[string]string{"internal/other/other.go": `package other

import run "os/exec"

func start() error {
	return run.Command("true").Run() // finding
}
`},
		},
		{
			name: "other_ways_to_start_a_process",
			texts: map[string]string{"internal/other/other.go": `package other

import (
	"os"
	"os/exec"
	"syscall"
)

func start() {
	_, _ = exec.LookPath("tool") // finding
	_, _ = os.StartProcess("/bin/true", nil, nil) // finding
	_ = syscall.Exec("/bin/true", nil, nil) // finding
	_, _ = syscall.ForkExec("/bin/true", nil, nil) // finding
	_ = &exec.Cmd{Path: "/bin/true"} // finding
	_ = new(exec.Cmd) // finding
	create := exec.CommandContext // finding
	_ = create
}
`},
		},
		{
			name: "program_named_by_a_constant",
			texts: map[string]string{
				"internal/app/app.go": lookup + `func (r Runner) command(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tool") // finding
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "program_from_another_function_than_the_lookup",
			texts: map[string]string{
				"internal/app/app.go": lookup + `func (r Runner) command(ctx context.Context) *exec.Cmd {
	program := exec.ErrNotFound.Error()
	cmd := exec.CommandContext(ctx, program) // finding
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "program_that_is_no_parameter",
			texts: map[string]string{
				"internal/client/client.go": client + `const tool = "tool"

func command(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, tool) // finding
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "exported_function_that_starts_what_its_caller_names",
			texts: map[string]string{
				"internal/exported/exported.go": `package exported

import (
	"context"
	"os/exec"
)

func Start(ctx context.Context, path string) *exec.Cmd { // finding
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "program_named_by_an_absolute_path",
			texts: map[string]string{
				"internal/hook/hook.go": hook + `func start(ctx context.Context, run string, environment []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shell, "-c", "--", run)
	cmd.Env = environment
	return cmd
}
`,
			},
		},
		{
			name: "program_of_one_system",
			texts: map[string]string{
				"internal/list/list_darwin.go": list + `func list(ctx context.Context) {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-A")
	cmd.Env = []string{}
}
`,
			},
		},
		{
			name: "program_of_one_system_in_a_file_for_every_system",
			texts: map[string]string{
				"internal/list/list.go": list + `func list(ctx context.Context) {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-A") // finding
	cmd.Env = []string{}
}
`,
			},
		},
		{
			name: "program_of_one_system_with_a_value_as_argument",
			texts: map[string]string{
				"internal/list/list_darwin.go": list + `func list(ctx context.Context, pid string) {
	cmd := exec.CommandContext(ctx, "/bin/ps", "-p", pid) // finding
	cmd.Env = []string{}
}
`,
			},
		},
		{
			name: "program_named_by_a_bare_name",
			texts: map[string]string{
				"internal/hook/hook.go": hook + `func start(ctx context.Context, run, program string, environment []string) {
	first := exec.CommandContext(ctx, "sh", "-c", "--", run) // finding
	first.Env = environment
	second := exec.CommandContext(ctx, bare, "-c", "--", run) // finding
	second.Env = environment
	third := exec.CommandContext(ctx, program, "-c", "--", run) // finding
	third.Env = environment
}
`,
			},
		},
		{
			name: "entry_with_an_unknown_way_of_naming_the_program",
			texts: map[string]string{
				"internal/unknown/unknown.go": `package unknown

import (
	"context"
	"os/exec"
)

func start(ctx context.Context, path string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path) // finding
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "argument_computed_in_the_call",
			texts: map[string]string{
				"internal/client/client.go": client + `func command(ctx context.Context, path, value string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, "-c",
		"echo "+value) // finding
	cmd.Env = []string{}
	return cmd
}
`,
			},
		},
		{
			name: "no_explicit_environment",
			texts: map[string]string{
				"internal/client/client.go": client + `func command(ctx context.Context, path string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path) // finding
	return cmd
}
`,
			},
		},
		{
			name: "command_that_no_variable_holds",
			texts: map[string]string{
				"internal/client/client.go": client + `func command(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, path).Run() // finding
}
`,
			},
		},
		{
			name: "program_replaced_after_the_call",
			texts: map[string]string{
				"internal/client/client.go": client + `func command(ctx context.Context, path, other string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path) // finding
	cmd.Env = []string{}
	cmd.Path = other
	return cmd
}
`,
			},
		},
		{
			name: "entry_that_starts_nothing",
			texts: map[string]string{
				"internal/client/client.go": "package client\n\nfunc command() {}\n",
			},
			also: []string{"internal/client:0"},
		},
		{
			name: "entry_of_a_package_that_does_not_exist",
			texts: map[string]string{
				"internal/other/other.go": "package other\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkStarts(sample(t, tt.texts), sites), tt.texts, tt.also...)
		})
	}
}

// The texts that name a program.

// shells returns the names of the programs that are shells.
func shells() []string {
	return []string{"ash", "bash", "csh", "dash", "fish", "ksh", "sh", "tcsh", "zsh"}
}

// shellPlaces returns the packages that may name a shell as a program
// and hold the text of a script: the three places of rule 2. What hook
// entries and secret commands share lies in internal/subprocess, which is
// no place of the table: it starts the command that a place created and
// names no program itself.
func shellPlaces() []place {
	return []place{
		{pkg: "internal/hook", reason: "hook entries: the text of a declared command is passed to sh as it is written (HKS-005)"},
		{pkg: "internal/script", reason: "the fixed scripts sent to servers, and the constant command line of the shell that reads them (HST-036)"},
		{pkg: "internal/secret", reason: "secret commands: the text of a declared command is passed to sh as it is written (SCT-004)"},
	}
}

// shellPhrases returns the texts outside the three places that the check
// reports and that stay, each with its reason: a text that names a shell
// and starts none, or a finding that waits for its fix. There is none.
func shellPhrases() []phrase {
	const shellOfAScript = "the name of a shell for which the command completion writes a completion script, " +
		"which the person loads in that shell; starshift starts no shell for it (CLI-039)"
	return []phrase{
		{pkg: "internal/cli/static", start: "bash", reason: shellOfAScript},
		{pkg: "internal/cli/static", start: "zsh", reason: shellOfAScript},
		{pkg: "internal/cli/static", start: "fish", reason: shellOfAScript},
	}
}

func shellRule() rule {
	return rule{
		text: "a shell is used in exactly three places, each in one package: hook entries, secret commands and the fixed scripts sent to servers; " +
			"no other package names a shell as a program or holds the text of a script, nothing is added to the text of a declared command, " +
			"and the text of a fixed script is a constant",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 2; docs/spec/16-security.md, SEC-015",
		exception: "a text that names a shell and starts none, such as a message, goes into shellPhrases() in internal/rules/programs_test.go with the reason; " +
			"a fourth place that uses a shell needs a change of the rule first",
	}
}

// The check covers this row in part:
//
//   - SEC-027, row "No value in a shell command line (SEC-015 to SEC-017)":
//     only the three places can hand a text to a shell; there, a text
//     follows "-c" and "--" and is a plain value to which nothing is
//     added, and the text of a script is a constant.
//
// It reads texts only. It cannot see a shell whose name is put together
// from parts or arrives as a value, a script that is read from a file
// other than an embedded *.sh file, a value that a place adds to a
// declared command before the line that names "-c", or a value that a
// place joins to a script constant where it uses the constant. Whether
// a text is a script is decided by the marks of shell syntax in it, which
// is a heuristic.
//
// Spec: SEC-015, SEC-027
func TestProductCode_UsesAShellInThreePlaces(t *testing.T) {
	t.Parallel()
	report(t, shellRule(), checkShells(product(loadModule(t), testSupport()), shellPlaces(), shellPhrases()))
}

// checkShells reports, outside the places, every text that names a shell
// as a program, every text that looks like a script and every embedded
// script file; and inside the places, every text after "-c" that is not
// a plain value and every script text that is no constant.
func checkShells(files []*source, places []place, phrases []phrase) []finding {
	var findings []finding
	used := map[int]bool{}
	for _, file := range files {
		if within(file.pkg, places) {
			findings = append(findings, checkCommandTexts(file)...)
			findings = append(findings, checkScriptConstants(file)...)
			continue
		}
		file.texts(func(_ *ast.FuncDecl, literal *ast.BasicLit, text string) {
			script := scriptText(text)
			if !script && !namesProgram(text, shells()) {
				return
			}
			if excused(file.pkg, text, phrases, used) {
				return
			}
			if script {
				findings = append(findings, file.at(literal, "got a text that looks like a shell script (%s), want script texts in the packages of shellPlaces() only", abbreviate(text)))
				return
			}
			findings = append(findings, file.at(literal, "got the text %s, which names a shell as a program, want that in the packages of shellPlaces() only", abbreviate(text)))
		})
		for _, group := range file.syntax.Comments {
			for _, comment := range group.List {
				if embedsScript(comment.Text) {
					findings = append(findings, file.at(comment, "got an embedded script file (%s), want script texts in the packages of shellPlaces() only", comment.Text))
				}
			}
		}
	}
	return append(findings, unusedPhrases(files, phrases, used, "shellPhrases()")...)
}

// checkScriptConstants reports every text that looks like a script and
// is not part of a constant declaration. A constant cannot hold a value
// that is known only when the program runs.
func checkScriptConstants(file *source) []finding {
	constant := map[*ast.BasicLit]bool{}
	ast.Inspect(file.syntax, func(node ast.Node) bool {
		declaration, ok := node.(*ast.GenDecl)
		if !ok || declaration.Tok != token.CONST {
			return true
		}
		ast.Inspect(declaration, func(inner ast.Node) bool {
			if literal, ok := inner.(*ast.BasicLit); ok {
				constant[literal] = true
			}
			return true
		})
		return false
	})
	var findings []finding
	file.texts(func(_ *ast.FuncDecl, literal *ast.BasicLit, text string) {
		if scriptText(text) && !constant[literal] {
			findings = append(findings, file.at(literal, "got a script text (%s) outside a constant declaration, want the text as a constant, so that no value becomes part of it", abbreviate(text)))
		}
	})
	return findings
}

// checkCommandTexts reports every argument list in which the text "-c"
// is not followed by the text "--" and then by a plain name: the text of
// a declared command reaches the shell as it is written, and as an
// operand, so that a text which begins with "-" is no option of the
// shell (SEC-016).
func checkCommandTexts(file *source) []finding {
	var findings []finding
	isText := func(element ast.Expr, want string) bool {
		literal, ok := element.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return false
		}
		text, err := strconv.Unquote(literal.Value)
		return err == nil && text == want
	}
	check := func(elements []ast.Expr) {
		for i, element := range elements[:max(len(elements)-1, 0)] {
			if !isText(element, "-c") {
				continue
			}
			if !isText(elements[i+1], "--") {
				findings = append(findings, file.at(elements[i+1], "got no \"--\" after \"-c\", want the text of the declared command after \"-c\", \"--\", so that the shell reads no text as an option"))
				continue
			}
			if i+2 >= len(elements) {
				continue
			}
			switch elements[i+2].(type) {
			case *ast.Ident, *ast.SelectorExpr:
			default:
				findings = append(findings, file.at(elements[i+2], "got a text after \"-c\", \"--\" that is computed or constant, want the text of the declared command as a plain value, with nothing added"))
			}
		}
	}
	file.walk(func(_ *ast.FuncDecl, node ast.Node) {
		switch n := node.(type) {
		case *ast.CallExpr:
			check(n.Args)
		case *ast.CompositeLit:
			check(n.Elts)
		}
	})
	return findings
}

func TestCheckShells(t *testing.T) {
	places := []place{{pkg: "internal/hook", reason: "the sample"}}
	tests := []struct {
		name    string
		texts   map[string]string
		phrases []phrase
		also    []string
	}{
		{
			name: "shell_in_its_place",
			texts: map[string]string{"internal/hook/hook.go": `package hook

func shell() []string { return []string{"/bin/sh", "-c"} }

func arguments(entry struct{ Run string }) []string { return []string{"sh", "-c", "--", entry.Run} }

const text = "set -eu\nif [ -n \"$1\" ]; then\n\tprintf '%s' \"$1\"\nfi\n"
`},
		},
		{
			name: "texts_that_name_no_shell",
			texts: map[string]string{"internal/app/app.go": `package app

import "fmt"

func messages(name string) []string {
	return []string{
		"the shell could not be started",
		"run the command in the project root",
		"ssh",
		"/etc/bash.bashrc",
		"docker_socket",
		"hooks.<hook point>[].run",
		"starshift exec web -- sh",
		fmt.Sprintf("the key %s is given as ${NAME} or as \"$NAME\"", name),
		"starshift deploy --version \"$(git rev-parse HEAD)\"",
	}
}
`},
		},
		{
			name: "shell_named_as_a_program",
			texts: map[string]string{"internal/app/app.go": `package app

func commands() [][]string {
	return [][]string{
		{"sh", "-c", "true"}, // finding
		{"/bin/bash"}, // finding
		{"/usr/bin/env", "bash"}, // finding
		{"bash --noprofile --norc -s"}, // finding
		{"sudo -n bash --noprofile --norc -s"}, // finding
		{"exec /bin/sh"}, // finding
	}
}
`},
		},
		{
			name: "script_text",
			texts: map[string]string{"internal/app/app.go": `package app

const script = "#!/bin/sh\necho done\n" // finding

const strict = "set -eu\nmkdir -p /var/lib/app\n" // finding

const loop = "for name in a b; do\n\tprintf '%s' \"$name\"\ndone\n" // finding
`},
		},
		{
			name: "embedded_script_file",
			texts: map[string]string{"internal/app/app.go": `package app

import _ "embed"

//go:embed setup.sh // finding
var setup string

//go:embed notes.txt
var notes string
`},
		},
		{
			name: "text_added_to_a_declared_command",
			texts: map[string]string{"internal/hook/hook.go": `package hook

import "os/exec"

func arguments(run, directory string) [][]string {
	return [][]string{
		{"sh", "-c", "--", run},
		{"sh", "-c", "--",
			"cd " + directory + " && " + run}, // finding
		{"sh", "-c",
			run}, // finding
	}
}

func start(run string) *exec.Cmd {
	return exec.Command("sh", "-c", "--",
		"exec "+run) // finding
}
`},
		},
		{
			name: "script_text_that_is_no_constant",
			texts: map[string]string{"internal/hook/hook.go": `package hook

import "fmt"

const fixed = "set -eu\n" + "mkdir -p /var/lib/app\n"

func composed(directory string) string {
	const local = "set -eu\nexit 0\n"
	return local + fmt.Sprintf("set -eu\nmkdir -p %s\n", directory) // finding
}

func other(directory string) string {
	return "#!/bin/sh\ncd " + directory // finding
}
`},
		},
		{
			name: "phrase_with_a_reason",
			texts: map[string]string{"internal/app/app.go": `package app

const message = "bash 4.0 or later is needed on the server"

const other = "bash is started here" // finding
`},
			phrases: []phrase{{pkg: "internal/app", start: "bash 4.0 or later", reason: "a message"}},
		},
		{
			name:    "phrase_that_covers_nothing",
			texts:   map[string]string{"internal/app/app.go": "package app\n"},
			phrases: []phrase{{pkg: "internal/app", start: "bash 4.0 or later", reason: "a message"}},
			also:    []string{"internal/app:0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkShells(sample(t, tt.texts), places, tt.phrases), tt.texts, tt.also...)
		})
	}
}
