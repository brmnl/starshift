package script

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script states whether a path exists and resolves its symbolic
// links, and it needs the shell alone.
//
// Spec: DAT-024, DAT-027, DAT-028, HST-037
func TestReadPaths(t *testing.T) {
	scripttest.Require(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: got %v, want no error", err)
	}
	at := func(name string) string { return filepath.Join(root, name) }
	for _, name := range []string{"data/reports", "odd name\n", "closed/inner", "sealed"} {
		if err := os.MkdirAll(at(name), 0o700); err != nil {
			t.Fatalf("MkdirAll: got %v, want no error", err)
		}
	}
	if err := os.WriteFile(at("data/file"), nil, 0o600); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	for link, target := range map[string]string{
		"current": "data", "chain": "current/reports", "to-file": "data/file", "dangling": "absent", "odd": "odd name\n", "to-sealed": "sealed",
	} {
		if err := os.Symlink(target, at(link)); err != nil {
			t.Fatalf("Symlink: got %v, want no error", err)
		}
	}
	for _, name := range []string{"closed", "sealed"} {
		if err := os.Chmod(at(name), 0); err != nil {
			t.Fatalf("Chmod: got %v, want no error", err)
		}
		t.Cleanup(func() { _ = os.Chmod(at(name), 0o700) }) //nolint:gosec // The test removes its own directory afterwards.
	}
	found := func(name string) Path { return Path{State: PathFound, Resolved: at(name)} }
	tests := []struct {
		name    string
		path    string
		want    Path
		account bool // only where the account of the test is not root
	}{
		{name: "directory", path: at("data"), want: found("data")},
		{name: "file", path: at("data/file"), want: found("data/file")},
		{name: "root", path: "/", want: Path{State: PathFound, Resolved: "/"}},
		{name: "trailing_slash", path: at("data") + "/", want: found("data")},
		{name: "link_to_a_directory", path: at("current"), want: found("data")},
		{name: "below_a_link", path: at("current/reports"), want: found("data/reports")},
		{name: "file_below_a_link", path: at("current/file"), want: found("data/file")},
		{name: "link_through_a_link", path: at("chain"), want: found("data/reports")},
		{name: "line_feed_in_the_name", path: at("odd"), want: found("odd name\n")},
		{name: "link_to_a_file", path: at("to-file"), want: Path{State: PathLink}},
		{name: "link_that_leads_nowhere", path: at("dangling"), want: Path{State: PathHidden}},
		{name: "missing", path: at("absent"), want: Path{State: PathMissing}},
		{name: "missing_below_a_missing_one", path: at("absent/further/down"), want: Path{State: PathMissing}},
		{name: "missing_below_a_file", path: at("data/file/inner"), want: Path{State: PathMissing}},
		{name: "directory_that_cannot_be_entered", path: at("sealed"), want: found("sealed"), account: true},
		{name: "link_to_a_directory_that_cannot_be_entered", path: at("to-sealed"), want: Path{State: PathHidden}, account: true},
		{name: "below_a_directory_that_cannot_be_entered", path: at("closed/inner"), want: Path{State: PathHidden}, account: true},
		{name: "expansion", path: "/$(touch " + at("made") + ")", want: Path{State: PathMissing}},
	}
	var paths []string
	for _, tt := range tests {
		paths = append(paths, tt.path)
	}
	runner := LocalRunner{Path: toolDir(t, "bash")}
	read, err := ReadPaths(t.Context(), runner, paths)
	if err != nil {
		t.Fatalf("ReadPaths: got %v, want no error", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.account && os.Geteuid() == 0 {
				t.Skip("root enters every directory")
			}
			if got := read[tt.path]; got != tt.want {
				t.Errorf("%q: got %+v, want %+v", tt.path, got, tt.want)
			}
		})
	}
	if _, err := os.Lstat(at("made")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a path that holds a command: got %v, want the command not carried out", err)
	}

	t.Run("more_paths_than_one_run_takes", func(t *testing.T) {
		var many []string
		for index := range 2*maxPaths + 1 {
			many = append(many, at("absent"+strconv.Itoa(index)))
		}
		read, err := ReadPaths(t.Context(), runner, append(many, at("current")))
		if err != nil || len(read) != len(many)+1 || read[at("current")] != found("data") {
			t.Errorf("ReadPaths: got %d answers and %v, want %d with the last one resolved", len(read), err, len(many)+1)
		}
	})
	t.Run("paths_that_are_refused", func(t *testing.T) {
		for _, path := range []string{"", "relative", "--help", "/a\x00b"} {
			var value *ValueError
			if _, err := ReadPaths(t.Context(), runner, []string{path}); !errors.As(err, &value) {
				t.Errorf("ReadPaths(%q): got %v, want a *ValueError", path, err)
			}
		}
	})
}
