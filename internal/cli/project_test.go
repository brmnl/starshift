package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// goldenDirectory is the folder of the golden files, seen from this
// package.
const goldenDirectory = "testdata/golden"

// goldenFiles is the folder of the golden files of one test. A test takes
// it before it changes its current working directory.
type goldenFiles struct {
	// directory is the absolute path of the folder.
	directory string
}

// goldenFolder returns the folder below goldenDirectory with the given
// name. It is called while the current working directory is that of the
// package.
func goldenFolder(t *testing.T, name string) goldenFiles {
	t.Helper()
	working, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	return goldenFiles{directory: filepath.Join(working, filepath.FromSlash(goldenDirectory), name)}
}

// validConfiguration is a configuration without an error and without a
// warning. It declares the one environment staging, which a command uses
// without a selection, the server web-1 and the service web, and it refers
// to no variable.
const validConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    port: 8080
    environment:
      LOG_LEVEL: info
environments:
  staging:
    services:
      web:
        environment:
          LOG_LEVEL: debug
`

// brokenConfiguration is a configuration with two errors: an unknown key
// on line 8 and a duration without a unit on line 9.
const brokenConfiguration = `version: 1
project: myapp
servers:
  web-1:
    host: 192.0.2.10
services:
  web:
    helth: {}
    stop_timeout: 30
`

// projectFiles returns the files of the project in which the tests run
// that concern every command.
func projectFiles() map[string]string {
	return map[string]string{
		"starshift.yaml": validConfiguration,
		"broken.yaml":    brokenConfiguration,
	}
}

// enter creates a directory with the given files, each named by its path
// with slashes, and makes it the current working directory until the test
// ends. It returns the directory as messages name it.
func enter(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatalf("open the directory of the test: got error %v, want none", err)
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := root.MkdirAll(path.Dir(name), 0o750); err != nil {
			t.Fatalf("create the directory of %s: got error %v, want none", name, err)
		}
		if err := root.WriteFile(name, []byte(files[name]), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	dir := root.Name()
	if err := root.Close(); err != nil {
		t.Fatalf("close the directory of the test: got error %v, want none", err)
	}
	t.Chdir(dir)
	working, err := os.Getwd()
	if err != nil {
		t.Fatalf("read the current working directory: got error %v, want none", err)
	}
	return working
}

// inProject makes a directory with the files of projectFiles the current
// working directory of the test.
func inProject(t *testing.T) {
	t.Helper()
	enter(t, projectFiles())
}

// transcript returns one run as the text of a golden file: the command
// line, the exit class and the two standard streams. The directory of the
// test is written as <dir>, so that the text is the same in every run.
func transcript(dir string, args []string, got result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "$ starshift %s\n", strings.Join(args, " "))
	fmt.Fprintf(&b, "exit class: %d\n", got.class)
	for _, stream := range []struct{ name, content string }{
		{"standard output", got.stdout},
		{"standard error", got.stderr},
	} {
		fmt.Fprintf(&b, "--- %s ---\n", stream.name)
		b.WriteString(strings.ReplaceAll(stream.content, dir, "<dir>"))
		if stream.content != "" && !strings.HasSuffix(stream.content, "\n") {
			b.WriteString("\n(no line feed at the end)\n")
		}
	}
	return b.String()
}

// check compares a text with the golden file of the name. With the flag
// -update it writes the file again.
func (g goldenFiles) check(t *testing.T, name, got string) {
	t.Helper()
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.MkdirAll(g.directory, 0o750); err != nil {
			t.Fatalf("create the folder of the golden files: got error %v, want none", err)
		}
		root, err := os.OpenRoot(g.directory)
		if err != nil {
			t.Fatalf("open %s: got error %v, want the folder", g.directory, err)
		}
		if err := errors.Join(root.WriteFile(name, []byte(got), 0o600), root.Close()); err != nil {
			t.Fatalf("write the golden file %s: got error %v, want none", name, err)
		}
	}
	want, err := fs.ReadFile(os.DirFS(g.directory), name)
	if err != nil {
		t.Fatalf("read the golden file %s: got error %v, want the file; run the test with -update to write it", name, err)
	}
	if got != string(want) {
		t.Errorf("%s:\n got %s\nwant %s\nrun the test with -update to write it again", name, got, want)
	}
}
