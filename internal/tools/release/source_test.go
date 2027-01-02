package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The source archive holds every file of the commit below
// starshift-<version>, in the order of the paths, with the commit time,
// the owner 0 and the modes of git; it is the same bytes in a second run,
// and the Go command builds the program from it without the network.
//
// Spec: DST-002, DST-007
func TestSourceArchive(t *testing.T) {
	toolsOrSkip(t)
	const version = "0.3.0"
	repo := fakeRepository(t, version)
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	first, err := sourceArchive(t.Context(), repo, version, at)
	if err != nil {
		t.Fatalf("sourceArchive: got error %v, want none", err)
	}
	second, err := sourceArchive(t.Context(), repo, version, at)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("sourceArchive a second time: got other bytes or error %v, want the same bytes", err)
	}
	entries, err := readArchive(first)
	if err != nil {
		t.Fatalf("readArchive: got error %v, want none", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.header.Name)
		if e.header.Uid != 0 || e.header.Gid != 0 || e.header.Uname != "" || !e.header.ModTime.Equal(at) || e.header.Mode != 0o644 {
			t.Errorf("%s: got the owner %d:%d %q, the time %v and the mode %o, want 0:0 without a name, %v and 0644",
				e.header.Name, e.header.Uid, e.header.Gid, e.header.Uname, e.header.ModTime, e.header.Mode, at)
		}
	}
	want := []string{
		"starshift-0.3.0/LICENSE", "starshift-0.3.0/NOTICE", "starshift-0.3.0/cmd/starshift/main.go",
		"starshift-0.3.0/cmd/starshift/testdata/accepted-modules.txt",
		"starshift-0.3.0/docs/reference/schemas/a-v1.schema.json", "starshift-0.3.0/docs/reference/schemas/b-v1.schema.json",
		"starshift-0.3.0/go.mod", "starshift-0.3.0/install.sh",
	}
	if !slices.Equal(names, want) {
		t.Errorf("entries: got %q, want %q", names, want)
	}

	// The build from the unpacked archive, without a module proxy and
	// without the version control of the repository.
	unpacked := t.TempDir()
	archive := filepath.Join(t.TempDir(), sourceArchiveName(version))
	if err := os.WriteFile(archive, first, 0o600); err != nil {
		t.Fatalf("write the archive: got error %v, want none", err)
	}
	if output, err := exec.CommandContext(t.Context(), "tar", "-xzf", archive, "-C", unpacked).CombinedOutput(); err != nil { //nolint:gosec // Folders of the test.
		t.Fatalf("tar: got error %v and output %s, want none", err, output)
	}
	build := exec.CommandContext(t.Context(), "go", "build", "-mod=vendor", "-o", filepath.Join(t.TempDir(), "starshift"), "./cmd/starshift") //nolint:gosec // A folder of the test.
	build.Dir = filepath.Join(unpacked, "starshift-"+version)
	build.Env = append(goEnvironment(), "GOPROXY=off", "GOFLAGS=-mod=vendor", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Errorf("go build -mod=vendor from the source archive: got error %v and output %s, want none", err, output)
	}
}

// An executable file keeps the mode 0755, a folder vendor in the commit
// is refused, and a symbolic link is refused.
//
// Spec: DST-002
func TestSourceArchive_Files(t *testing.T) {
	toolsOrSkip(t)
	commit := func(t *testing.T, repo string) {
		t.Helper()
		for _, args := range [][]string{
			{"add", "--all"},
			{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message", "more"},
		} {
			if _, err := git(t.Context(), repo, args...); err != nil {
				t.Fatalf("git %s: got error %v, want none", args[0], err)
			}
		}
	}
	t.Run("executable", func(t *testing.T) {
		repo := fakeRepository(t, "0.3.0")
		if err := os.WriteFile(filepath.Join(repo, "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // An executable file of the test.
			t.Fatalf("write: got error %v, want none", err)
		}
		commit(t, repo)
		archive, err := sourceArchive(t.Context(), repo, "0.3.0", time.Unix(0, 0))
		if err != nil {
			t.Fatalf("sourceArchive: got error %v, want none", err)
		}
		entries, err := readArchive(archive)
		if err != nil {
			t.Fatalf("readArchive: got error %v, want none", err)
		}
		for _, e := range entries {
			if e.header.Name == "starshift-0.3.0/run.sh" && e.header.Mode != 0o755 {
				t.Errorf("run.sh: got the mode %o, want 0755", e.header.Mode)
			}
		}
	})
	for _, tt := range []struct {
		name    string
		prepare func(repo string) error
		want    string
	}{
		{
			name: "vendor",
			prepare: func(repo string) error {
				if err := os.Mkdir(filepath.Join(repo, "vendor"), 0o750); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(repo, "vendor", "modules.txt"), nil, 0o600)
			},
			want: "the commit holds vendor/modules.txt",
		},
		{
			name:    "symbolic_link",
			prepare: func(repo string) error { return os.Symlink("LICENSE", filepath.Join(repo, "COPYING")) },
			want:    "the commit holds COPYING, which is no regular file",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := fakeRepository(t, "0.3.0")
			if err := tt.prepare(repo); err != nil {
				t.Fatalf("prepare: got error %v, want none", err)
			}
			commit(t, repo)
			if _, err := sourceArchive(t.Context(), repo, "0.3.0", time.Unix(0, 0)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("sourceArchive: got error %v, want one that contains %q", err, tt.want)
			}
		})
	}
}

// The check accepts the source archive of the commit and reports one that
// holds another file, lacks one, or has another time.
//
// Spec: DST-002, DST-007
func TestCheckSourceArchive(t *testing.T) {
	toolsOrSkip(t)
	const version = "0.3.0"
	repo := fakeRepository(t, version)
	at, err := commitTime(t.Context(), repo)
	if err != nil {
		t.Fatalf("commitTime: got error %v, want none", err)
	}
	files, err := commitFiles(t.Context(), repo)
	if err != nil {
		t.Fatalf("commitFiles: got error %v, want none", err)
	}
	name := sourceArchiveName(version)
	tests := []struct {
		name  string
		files []sourceFile
		at    time.Time
		want  []string
	}{
		{name: "the_commit", files: files, at: at},
		{
			name: "further_file", files: append(slices.Clone(files), sourceFile{name: "zz.txt"}), at: at,
			want: []string{name + " is not the source of the commit with the modules of go mod vendor (DST-002): further file starshift-0.3.0/zz.txt"},
		},
		{
			name: "missing_file", files: files[1:], at: at,
			want: []string{name + " is not the source of the commit with the modules of go mod vendor (DST-002): missing file starshift-0.3.0/" + files[0].name},
		},
		{
			name: "another_time", files: files, at: at.Add(time.Second),
			want: []string{name + " is not the source of the commit with the modules of go mod vendor (DST-002)"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assets := t.TempDir()
			archive, err := makeSourceTar("starshift-"+version, tt.at, tt.files)
			if err != nil {
				t.Fatalf("makeSourceTar: got error %v, want none", err)
			}
			if err := os.WriteFile(filepath.Join(assets, name), archive, 0o600); err != nil {
				t.Fatalf("write: got error %v, want none", err)
			}
			got, err := checkSourceArchive(t.Context(), repo, version, assets)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkSourceArchive: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
}
