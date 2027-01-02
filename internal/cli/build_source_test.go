package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// commitAll makes the project folder of a site a Git work tree with one
// commit of all its files. The identity of the commit is one of the test,
// and no configuration of the account is read.
func commitAll(ctx context.Context, t *testing.T, dir string) {
	t.Helper()
	for _, arguments := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "--all"},
		{"commit", "--quiet", "--no-verify", "--message", "project"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, arguments...)...) //nolint:gosec // The arguments are constants of the test.
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: got error %v and %q, want none", arguments[0], err, output)
		}
	}
}

// committedSite returns a site of builtSite whose image is built from a
// snapshot of the commit, with the build context app, the attribute
// filter=lfs for the files *.bin, and the extra files, all in one commit.
// The git of the command reads no configuration of the machine or of the
// account, so that a filter of the machine, such as that of the Git
// extension for large files, changes no file of the test.
func committedSite(t *testing.T, extra map[string]string) *site {
	t.Helper()
	s := builtSite(t, "finally: []")
	s.env["GIT_CONFIG_NOSYSTEM"] = "1"
	path := filepath.Join(s.project, "starshift.yaml")
	content, err := os.ReadFile(path) //nolint:gosec // A file of the project of the test.
	if err != nil {
		t.Fatalf("read the configuration: got error %v, want none", err)
	}
	text := strings.Replace(string(content), "build: {source: working_tree, ", "build: {context: app, ", 1)
	files := map[string]string{"starshift.yaml": text, ".gitattributes": "*.bin filter=lfs -text\n", "app/Dockerfile": "FROM scratch\n"}
	for name, content := range extra {
		files[name] = content
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(s.project, name)), 0o700); err != nil {
			t.Fatalf("create the folder of %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(s.project, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	commitAll(t.Context(), t, s.project)
	return s
}

// A project that the command reaches through a symbolic link is built
// from a snapshot of its commit: Git names the top directory of the work
// tree with every link resolved (F-1120), and the build context is found
// in it all the same. The build receives the context in the snapshot,
// and no path is named as uncommitted.
//
// Spec: IMG-011, IMG-013
func TestBuild_ProjectThroughLink(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	s := committedSite(t, nil)
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(s.project, link); err != nil {
		t.Fatalf("create the link: %v", err)
	}
	var built string
	in := invocation{args: []string{"build", "--config", filepath.Join(link, "starshift.yaml")}}
	in.build = func(_ context.Context, request buildRequest) (string, error) {
		built = request.Context
		return builtImage, nil
	}
	got := s.run(in)
	if got.class != exit.Success {
		t.Fatalf("build: got the class %d and the code %q, want 0\n%s", got.class, codeOf(got.err), got.stderr)
	}
	if filepath.Base(built) != "app" || strings.HasPrefix(built, s.project) || strings.HasPrefix(built, link) {
		t.Errorf("build context: got %q, want the folder app of the snapshot", built)
	}
	if strings.Contains(got.stderr, "uncommitted") {
		t.Errorf("standard error: got\n%s\nwant no uncommitted path", got.stderr)
	}
}

// A build from a snapshot of the commit warns about the files of the
// build context that have the attribute filter=lfs in the commit, and
// names them; a file outside the build context is not named. The build
// proceeds (case IMG-011-6, with TestLargeFiles in internal/source).
//
// Spec: IMG-011
func TestBuild_LargeFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git is not installed: %v", err)
	}
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "one",
			files: map[string]string{"app/assets/big.bin": "pointer\n", "other/big.bin": "pointer\n"},
			want:  "Warning: 1 file of the build context has the attribute filter=lfs, and its content in the build depends on the large-file objects available on this machine: app/assets/big.bin.",
		},
		{
			name:  "two",
			files: map[string]string{"app/a.bin": "pointer\n", "app/b.bin": "pointer\n"},
			want:  "Warning: 2 files of the build context have the attribute filter=lfs, and their content in the build depends on the large-file objects available on this machine: app/a.bin, app/b.bin.",
		},
		{name: "none", files: map[string]string{"other/big.bin": "pointer\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := committedSite(t, tt.files)
			got, _ := s.builds(invocation{args: []string{"build"}}, nil)
			if got.class != exit.Success {
				t.Fatalf("build: got the class %d and the code %q, want 0\n%s", got.class, codeOf(got.err), got.stderr)
			}
			if tt.want == "" {
				if strings.Contains(got.stderr, "filter=lfs") {
					t.Errorf("standard error: got\n%s\nwant no warning about large files", got.stderr)
				}
				return
			}
			if !strings.Contains(got.stderr, tt.want) {
				t.Errorf("standard error: got\n%s\nwant %q", got.stderr, tt.want)
			}
		})
	}
}
