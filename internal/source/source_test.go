package source

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// repository creates a Git work tree with one commit of the files, with
// an identity of the test and no configuration of the account.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath(Program); err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("create the folder of %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for _, arguments := range [][]string{{"init", "--quiet"}, {"add", "--all"}, {"commit", "--quiet", "--no-verify", "--message", "one"}} {
		cmd := exec.CommandContext(t.Context(), Program, append([]string{"-C", dir}, arguments...)...) //nolint:gosec // constant arguments of the test
		cmd.Env = append(environ(t), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", arguments[0], err, output)
		}
	}
	return dir
}

// environ is the environment of git in the tests: the search path and a
// home directory of the test.
func environ(t *testing.T) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1"}
}

// getenv reads the environment of the tests.
func getenv(t *testing.T) func(string) string {
	t.Helper()
	home := t.TempDir()
	return func(name string) string {
		switch name {
		case "PATH":
			return os.Getenv("PATH")
		case "HOME":
			return home
		case "GIT_CONFIG_NOSYSTEM":
			return "1"
		}
		return ""
	}
}

// The snapshot holds the files of the commit without the paths that have
// the attribute export-ignore and without uncommitted changes, and the
// work tree, the commit and the changes are read.
//
// Spec: IMG-010, IMG-011, IMG-012
func TestSnapshot(t *testing.T) {
	t.Parallel()
	dir := repository(t, map[string]string{
		"Dockerfile":     "FROM scratch\n",
		"app/main.txt":   "one\n",
		"secret.txt":     "left out\n",
		".gitattributes": "secret.txt export-ignore\n",
	})
	git, err := Find(getenv(t))
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	top, err := git.WorkTree(t.Context(), filepath.Join(dir, "app"))
	if resolved, _ := filepath.EvalSymlinks(dir); err != nil || top != resolved {
		t.Fatalf("WorkTree: got %q and %v, want %q", top, err, resolved)
	}
	commit, err := git.Commit(t.Context(), top)
	if err != nil || len(commit) != 40 {
		t.Fatalf("Commit: got %q and %v, want 40 hexadecimal characters", commit, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app/main.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changes, err := git.Changes(t.Context(), top)
	slices.Sort(changes)
	if err != nil || !slices.Equal(changes, []string{"app/main.txt", "new.txt"}) {
		t.Errorf("Changes: got %q and %v, want app/main.txt and new.txt", changes, err)
	}
	if submodules, err := git.Submodules(t.Context(), top, commit, "."); err != nil || len(submodules) != 0 {
		t.Errorf("Submodules: got %q and %v, want none", submodules, err)
	}
	dest := t.TempDir()
	if err := git.Snapshot(t.Context(), top, commit, dest); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dest, "app/main.txt")) //nolint:gosec // a file of the snapshot of the test
	if err != nil || string(content) != "one\n" {
		t.Errorf("file of the snapshot: got %q and %v, want the committed content", content, err)
	}
	for _, absent := range []string{"secret.txt", "new.txt"} {
		if _, err := os.Lstat(filepath.Join(dest, absent)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s in the snapshot: got %v, want none", absent, err)
		}
	}
	if _, err := git.WorkTree(t.Context(), t.TempDir()); !errors.Is(err, ErrNoWorkTree) {
		t.Errorf("WorkTree outside a work tree: got %v, want %v", err, ErrNoWorkTree)
	}
}

// recorded is a Recorder of a test, which keeps what it receives.
type recorded struct {
	mu      sync.Mutex
	entries []string
}

func (r *recorded) Started(command []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, "started: "+strings.Join(command, " "))
}

func (r *recorded) Ended(command []string, outcome string, _ time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, "ended: "+strings.Join(command, " ")+": "+outcome)
}

// Every start of git reaches the recorder, with its argument list and how
// it ended, the archive of a snapshot and a command that fails among
// them; a Git without a recorder records nothing.
//
// Spec: CLI-035
func TestGit_Recording(t *testing.T) {
	t.Parallel()
	dir := repository(t, map[string]string{"Dockerfile": "FROM scratch\n"})
	plain, err := Find(getenv(t))
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	record := &recorded{}
	git := plain.Recording(record)
	commit, err := git.Commit(t.Context(), dir)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if err := git.Snapshot(t.Context(), dir, commit, t.TempDir()); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if _, err := git.WorkTree(t.Context(), t.TempDir()); !errors.Is(err, ErrNoWorkTree) {
		t.Fatalf("WorkTree outside a work tree: got %v, want %v", err, ErrNoWorkTree)
	}
	if _, err := plain.Commit(t.Context(), dir); err != nil {
		t.Fatalf("Commit without a recorder: %v", err)
	}
	options := "git -C " + dir + " -c core.fsmonitor=false -c core.quotePath=false "
	got := record.entries
	want := []string{
		"started: " + options + "rev-parse --verify --end-of-options HEAD^{commit}",
		"ended: " + options + "rev-parse --verify --end-of-options HEAD^{commit}: exit status 0",
		"started: " + options + "archive --format=tar --end-of-options " + commit,
		"ended: " + options + "archive --format=tar --end-of-options " + commit + ": exit status 0",
	}
	if len(got) != 6 || !slices.Equal(got[:4], want) || !strings.HasPrefix(got[4], "started: git -C ") || !strings.HasSuffix(got[5], "rev-parse --is-inside-work-tree --show-toplevel: exit status 128") {
		t.Errorf("recorded:\n got %q\nwant %q, then the start and the failure of rev-parse outside a work tree", got, want)
	}
}

// The files with the attribute filter=lfs are those of the commit below
// the prefix, by the attributes of the commit: a change of the attributes
// in the work tree does not count (case IMG-011-6).
//
// Spec: IMG-011
func TestLargeFiles(t *testing.T) {
	t.Parallel()
	dir := repository(t, map[string]string{
		".gitattributes":      "*.bin filter=lfs diff=lfs merge=lfs -text\nassets/keep.txt filter=lfs\n",
		"app/Dockerfile":      "FROM scratch\n",
		"app/assets/big.bin":  "version https://git-lfs.github.com/spec/v1\n",
		"app/assets/keep.txt": "plain\n",
		"app/docs/notes.txt":  "plain\n",
		"other/big.bin":       "version https://git-lfs.github.com/spec/v1\n",
	})
	git, err := Find(getenv(t))
	if err != nil {
		t.Fatalf("Find: %v", err)
	}
	top, err := git.WorkTree(t.Context(), dir)
	if err != nil {
		t.Fatalf("WorkTree: %v", err)
	}
	commit, err := git.Commit(t.Context(), top)
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	// The attributes of the work tree name no file.
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		prefix string
		want   []string
	}{
		{prefix: "app", want: []string{"app/assets/big.bin"}},
		{prefix: ".", want: []string{"app/assets/big.bin", "other/big.bin"}},
		{prefix: "app/docs", want: nil},
	}
	for _, tt := range tests {
		got, err := git.LargeFiles(t.Context(), top, commit, tt.prefix)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("LargeFiles of %s: got %q and %v, want %q", tt.prefix, got, err, tt.want)
		}
	}
}

func TestListed(t *testing.T) {
	t.Parallel()
	paths := make([]string, 25)
	for i := range paths {
		paths[i] = string(rune('a' + i))
	}
	if shown, more := Listed(paths); len(shown) != 20 || more != 5 {
		t.Errorf("Listed of 25: got %d and %d, want 20 and 5", len(shown), more)
	}
	if shown, more := Listed(paths[:3]); len(shown) != 3 || more != 0 {
		t.Errorf("Listed of 3: got %d and %d, want 3 and 0", len(shown), more)
	}
}
