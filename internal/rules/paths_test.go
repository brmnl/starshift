package rules

import (
	"fmt"
	"go/ast"
	"slices"
	"testing"
)

// pathFunctions returns, by package, the functions of the standard
// library that take the path of a file or of a directory and reach it
// outside every os.Root. os.OpenRoot and os.OpenInRoot are not among
// them: they are the way that the rule asks for.
func pathFunctions() map[string][]string {
	return map[string][]string{
		"io/ioutil": {"ReadDir", "ReadFile", "TempDir", "TempFile", "WriteFile"},
		"os": {
			"Chdir", "Chmod", "Chown", "Chtimes", "CopyFS", "Create", "CreateTemp", "DirFS", "Lchown", "Link", "Lstat",
			"Mkdir", "MkdirAll", "MkdirTemp", "Open", "OpenFile", "ReadDir", "ReadFile", "Readlink", "Remove", "RemoveAll",
			"Rename", "Stat", "Symlink", "Truncate", "WriteFile",
		},
		"path/filepath": {"EvalSymlinks", "Glob", "Walk", "WalkDir"},
	}
}

// pathSite is one function of product code that names a file by its path
// outside an os.Root.
type pathSite struct {
	pkg string
	// function is the name of the function, "Type.name" for a method.
	function string
	// call is the function of the standard library, such as "os.Stat".
	call string
	// reason says why the path is safe: where it comes from.
	reason string
}

// pathSites returns every function of product code that names a file by
// its path outside an os.Root, with the reason why the path is safe. A
// function that is not listed fails TestProductCode_OpensFilesThroughARoot.
func pathSites() []pathSite {
	return []pathSite{
		{
			pkg: "internal/config", function: "Locate", call: "os.Lstat",
			reason: "looks in the directory of the project for the fixed names of a configuration file; the names are constants of the program, " +
				"nothing is opened, and the file is then read through an os.Root",
		},
		{
			pkg: "internal/config", function: "inParent", call: "os.Lstat",
			reason: "looks in the parent directories for the same fixed names, for a hint in an error; nothing is opened",
		},
		{
			pkg: "internal/transport", function: "Trust.content", call: "os.Stat",
			reason: "a known hosts file of the operator or of the system, by the absolute path under which the OpenSSH client named it in its effective configuration or in its own messages; " +
				"the path comes from the client configuration of the operator, not from the project or a server; only its kind is read",
		},
		{
			pkg: "internal/transport", function: "Trust.content", call: "os.Open",
			reason: "the same file, read up to a size limit to list the keys that it holds for a host, for the decision of server trust and for a diagnostic; " +
				"the client reads the file by this path and follows a link in it; nothing is written",
		},
		{
			pkg: "internal/transport", function: "spacedPath", call: "os.Lstat",
			reason: "a path that consecutive entries of a list of known hosts files of the effective configuration of the OpenSSH client form when spaces join them; " +
				"the entries come from the client configuration of the operator, not from the project or a server; only the existence is read, " +
				"to refuse a list that can be read in two ways, and nothing is opened",
		},
		{
			pkg: "internal/subprocess", function: "MarkInherited", call: "os.ReadDir",
			reason: "the directory in which the system lists the open descriptors of the process; the path is a constant of the program, " +
				"only the names of its entries are read, and nothing is opened through them",
		},
		{
			pkg: "internal/config", function: "locateExplicit", call: "os.Stat",
			reason: "the path that the operator gives with --config or STARSHIFT_CONFIG: it comes from the command line or the environment, " +
				"not from a configuration or a server; only its kind is read, and the file is then read through an os.Root",
		},
		{
			pkg: "internal/output", function: "openLogDirectory", call: "os.MkdirAll",
			reason: "the base of the local log files: the state directory that XDG_STATE_HOME or HOME names, or the parent of the directory that STARSHIFT_LOG_DIR names, " +
				"an absolute path of the environment of the operator, not of the project or of a server; it is created where it is missing, " +
				"and the folders of starshift and every log file below it are reached through an os.Root",
		},
		{
			pkg: "internal/secret", function: "unconfined.Stat", call: "os.Stat",
			reason: "the file of a secret that the configuration names by an absolute path or below the home directory of the user: " +
				"SCT-003 permits both, CFG-038 lists the key among those that take an absolute path, and a symbolic link in such a path is followed; " +
				"the path comes from the configuration of the operator machine and never from a server (SCT-015); only kind, mode and size are read; " +
				"a relative path is opened through an os.Root of the project root",
		},
		{
			pkg: "internal/secret", function: "unconfined.OpenFile", call: "os.OpenFile",
			reason: "the same file, opened for reading without blocking and read up to the limit of 1 MiB; nothing is written",
		},
		{
			pkg: "internal/cosign", function: "lookPath", call: "os.Stat",
			reason: "the lookup of the program cosign: a constant name in an absolute directory of PATH; only kind and mode are read",
		},
		{
			pkg: "internal/localdocker", function: "lookPath", call: "os.Stat",
			reason: "the lookup of the docker program: a constant name in an absolute directory of PATH; only kind and mode are read",
		},
		{
			pkg: "internal/publish", function: "existing", call: "os.Stat",
			reason: "the entries of the Docker configuration directory of the operator, which DOCKER_CONFIG or the home directory names and no configuration or server: " +
				"constant names whose kind is read, to link them from the temporary Docker configuration directory of a publication (SCT-022)",
		},
		{
			pkg: "internal/source", function: "lookPath", call: "os.Stat",
			reason: "the lookup of the git program: a constant name in an absolute directory of PATH; only kind and mode are read",
		},
		{
			pkg: "internal/script", function: "lookPath", call: "os.Stat",
			reason: "the lookup of a program: a constant name in an absolute directory of the search path; only kind and mode are read",
		},
		{
			pkg: "internal/transport", function: "UserConfigurationExists", call: "os.Stat",
			reason: "the fixed name .ssh/config in the home directory of the account, which the caller passes as an absolute path; the file is not read",
		},
		{
			pkg: "internal/transport", function: "lookPath", call: "os.Stat",
			reason: "the lookup of a program: a constant name in an absolute directory of PATH; only kind and mode are read",
		},
		{
			pkg: "internal/transport", function: "identityFileInfo", call: "os.Stat",
			reason: "the identity file of a server, which HST-020 allows as an absolute path or as a path in the home directory of the account on the operator machine; " +
				"the OpenSSH client opens the file by this path and follows a link in it, which an os.Root would refuse, so the check looks at the same path; " +
				"only existence and kind are read, and the file is never opened",
		},
		{
			pkg: "internal/transport", function: "usableRuntimeDir", call: "os.Stat",
			reason: "the runtime directory that XDG_RUNTIME_DIR names, an absolute path of the environment of the operator; only kind, owner and mode are read, " +
				"and everything below it is reached through an os.Root",
		},
		{
			pkg: "internal/cli", function: "workTree", call: "os.Lstat",
			reason: "the check local.git of doctor (OPR-024): looks from the project root upwards for the fixed name of the folder of Git, " +
				"to tell whether the project lies in a Git working tree without starting Git (SEC-014); " +
				"the name is a constant of the program, only its existence is read, and nothing is opened",
		},
		{
			pkg: "internal/cli", function: "publisher.prepare", call: "filepath.EvalSymlinks",
			reason: "a build from the commit (IMG-011): resolves the links of the project root, the folder of the configuration file that the command line " +
				"or the working directory names, to compare it with the top directory of the work tree, which Git names with every link resolved (F-1120); " +
				"no path of the configuration takes part, and nothing is opened",
		},
		{
			pkg: "internal/cli", function: "shellProblem", call: "os.Stat",
			reason: "the check local.shell of doctor (OPR-024): looks at the shell that runs hook entries and secret commands on the operator machine " +
				"(DST-017); the path is a constant of the program, the one by which hook entries start the shell, or a file that a test names in its place, " +
				"only its kind and its permission bits are read, and nothing is opened or started",
		},
		{
			pkg: "internal/hook", function: "fileProblem", call: "os.Stat",
			reason: "the check local.hook_files of doctor (OPR-024): the run of a local hook entry that is one word with a slash, the path of a program or script; " +
				"the shell starts the file by this path, resolved against the folder of the configuration file, and follows a link in it, " +
				"which an os.Root would refuse, so the check looks at the same path; the path comes from the configuration of the operator machine and never from a server; " +
				"only existence, kind and mode are read, and the file is neither opened nor started",
		},
		{
			pkg: "internal/output", function: "logFolderInfo", call: "os.Stat",
			reason: "the check local.log_directory of doctor (OPR-024): the base of the local log files, the state directory that XDG_STATE_HOME or HOME names, " +
				"or the parent of the directory that STARSHIFT_LOG_DIR names, and the directories that lead to it; an absolute path of the environment of the operator, " +
				"not of the project or of a server; only kind and mode are read, and nothing is created or opened",
		},
		{
			pkg: "internal/output", function: "logFolderInfo", call: "os.Lstat",
			reason: "the same check: a folder of starshift below that base, which is no symbolic link; only kind and mode are read, " +
				"and nothing is created or opened, because doctor changes nothing on the operator machine",
		},
	}
}

func pathRule() rule {
	return rule{
		text: "a path that comes from the configuration or from a server is validated with filepath.IsLocal and opened through an os.Root; " +
			"a function names a file by its path outside an os.Root only where the path is of the program's own choosing, the runtime directory or a temporary directory",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rule 6; docs/spec/01-configuration.md, CFG-038; docs/spec/16-security.md, SEC-018 and SEC-026",
		exception: "add the function and the call to pathSites() in internal/rules/paths_test.go, with the reason why the path is safe: where it comes from; " +
			"a path from the configuration or from a server has no exception: open an os.Root and use its methods",
	}
}

// The check covers this row in part:
//
//   - SEC-027, row "Path validation (SEC-018; CFG-038)": product code
//     reaches a file by its path only in the listed functions, so a path
//     of the configuration that leaves its root through ".." or a link
//     is refused by the os.Root that opens it.
//
// It cannot see whether the path of a listed function is what the reason
// says, at which directory an os.Root was opened, whether a path was
// validated with filepath.IsLocal, or a file that is reached through the
// package syscall or through a file system value.
//
// Spec: CFG-038, SEC-027
func TestProductCode_OpensFilesThroughARoot(t *testing.T) {
	t.Parallel()
	report(t, pathRule(), checkPaths(product(loadModule(t), testSupport()), pathSites()))
}

// checkPaths reports every use of a path function in a function that the
// table does not list, and every entry of the table that matches no use.
func checkPaths(files []*source, sites []pathSite) []finding {
	watched := pathFunctions()
	var findings []finding
	used := map[int]bool{}
	for _, file := range files {
		file.walk(func(function *ast.FuncDecl, node ast.Node) {
			selected, ok := node.(*ast.SelectorExpr)
			if !ok {
				return
			}
			imported, member, ok := file.selector(selected)
			if !ok || !slices.Contains(watched[imported], member) {
				return
			}
			call := defaultName(imported) + "." + member
			index := slices.IndexFunc(sites, func(site pathSite) bool {
				return site.pkg == file.pkg && site.function == functionName(function) && site.call == call
			})
			if index < 0 || function == nil {
				findings = append(findings, file.at(selected, "got %s in %s of %s, want a method of an os.Root, or the function and the call in pathSites()",
					call, describe(function), file.pkg))
				return
			}
			used[index] = true
		})
	}
	for i, site := range sites {
		if !used[i] && exists(files, site.pkg) {
			findings = append(findings, finding{file: site.pkg, text: fmt.Sprintf(
				"got an entry of pathSites() for %s in %s, which does not use it: want the entry removed", site.call, site.function)})
		}
	}
	return findings
}

func TestCheckPaths(t *testing.T) {
	sites := []pathSite{
		{pkg: "internal/app", function: "lookPath", call: "os.Stat", reason: "the sample"},
		{pkg: "internal/app", function: "Dir.clean", call: "os.RemoveAll", reason: "the sample"},
	}
	const listed = `
func lookPath(directory, name string) bool {
	info, err := os.Stat(filepath.Join(directory, name))
	return err == nil && info.Mode().IsRegular()
}

type Dir struct{ path string }

func (d *Dir) clean() error { return os.RemoveAll(d.path) }
`
	tests := []struct {
		name  string
		texts map[string]string
		also  []string
	}{
		{
			name: "root_and_listed_functions",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"io"
	"os"
	"path/filepath"
)

func read(directory, name string) ([]byte, error) {
	if !filepath.IsLocal(name) {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}
` + listed},
		},
		{
			name: "file_opened_by_its_path",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"os"
	"path/filepath"
)

func read(path string) ([]byte, error) {
	return os.ReadFile(path) // finding
}

func write(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil { // finding
		return err
	}
	return os.WriteFile(path, content, 0o600) // finding
}

func list(pattern string) ([]string, error) {
	return filepath.Glob(pattern) // finding
}
` + listed},
		},
		{
			name: "listed_function_with_another_call",
			texts: map[string]string{"internal/app/app.go": `package app

import (
	"os"
	"path/filepath"
)

func extra(path string) error {
	open := os.Open // finding
	_, err := open(path)
	return err
}
` + listed + `
func (d *Dir) create() error { return os.Mkdir(d.path, 0o700) } // finding
`},
		},
		{
			name: "package_under_another_name_and_the_old_package",
			texts: map[string]string{"internal/other/other.go": `package other

import (
	"io/ioutil"
	system "os"
)

func read(path string) ([]byte, error) {
	if _, err := system.Lstat(path); err != nil { // finding
		return nil, err
	}
	return ioutil.ReadFile(path) // finding
}
`},
		},
		{
			name:  "entries_that_match_nothing",
			texts: map[string]string{"internal/app/app.go": "package app\n"},
			also:  []string{"internal/app:0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkPaths(sample(t, tt.texts), sites), tt.texts, tt.also...)
		})
	}
}
