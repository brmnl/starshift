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
			s := builtSite(t, "finally: []")
			path := filepath.Join(s.project, "starshift.yaml")
			content, err := os.ReadFile(path) //nolint:gosec // A file of the project of the test.
			if err != nil {
				t.Fatalf("read the configuration: got error %v, want none", err)
			}
			text := strings.Replace(string(content), "build: {source: working_tree, ", "build: {context: app, ", 1)
			files := map[string]string{"starshift.yaml": text, ".gitattributes": "*.bin filter=lfs -text\n", "app/Dockerfile": "FROM scratch\n"}
			for name, content := range tt.files {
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
