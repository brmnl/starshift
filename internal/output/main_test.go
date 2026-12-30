package output

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// updateFlag is the flag that writes the golden files again.
const updateFlag = "update"

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// checkGolden compares a text with a golden file below testdata. With
// the flag -update it writes the file again.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", filepath.FromSlash(name))
	directory, file := filepath.Split(path)
	if flag.Lookup(updateFlag).Value.String() == "true" {
		if err := os.MkdirAll(directory, 0o750); err != nil {
			t.Fatalf("create the folder of the golden files: got error %v, want none", err)
		}
		root, err := os.OpenRoot(directory)
		if err != nil {
			t.Fatalf("open %s: got error %v, want the folder", directory, err)
		}
		if err := errors.Join(root.WriteFile(file, []byte(got), 0o600), root.Close()); err != nil {
			t.Fatalf("write the golden file %s: got error %v, want none", path, err)
		}
	}
	want, err := fs.ReadFile(os.DirFS(directory), file)
	if err != nil {
		t.Fatalf("read the golden file %s: got error %v, want the file; run the test with -update to write it", path, err)
	}
	if got != string(want) {
		t.Errorf("%s:\n got %s\nwant %s\nrun the test with -update to write it again", path, got, want)
	}
}
