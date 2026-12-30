package script

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// syncStandIn takes the place of sync for a test that kills a script at a
// chosen point. It stops at the flush of a file or of a directory, as the
// file "at" beside it states, and leaves the file "reached"; every other
// call runs the real program. Nothing else can stop a script between two
// of its commands.
const syncStandIn = `#!/bin/sh
here=${0%/*}
for last; do :; done
if [ -d "$last" ]; then kind=directory; else kind=file; fi
if [ "$kind" = "$(cat "$here/at")" ]; then
	: >"$here/reached"
	exec sleep 600
fi
exec "$(cat "$here/real")" "$@"
`

// blockedSync is a Directory whose scripts stop at a flush, and the means
// to wait for that point. The test kills the script there by cancelling
// its context.
type blockedSync struct {
	t     *testing.T
	dir   Directory
	files *os.Root
}

// blockSync returns the Directory of the fixture with a search path on
// which the stand-in comes before the real sync. The scripts stop at the
// flush of a "file" or of a "directory".
func blockSync(t *testing.T, f *fixture, at string) *blockedSync {
	t.Helper()
	realSync, err := exec.LookPath("sync")
	if err != nil {
		t.Fatalf("find sync: got %v, want no error", err)
	}
	directory := t.TempDir()
	files, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatalf("open the directory of the stand-in: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := files.Close(); err != nil {
			t.Errorf("close the directory of the stand-in: got %v, want no error", err)
		}
	})
	for name, content := range map[string]string{"sync": syncStandIn, "at": at, "real": realSync} {
		if err := files.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got %v, want no error", name, err)
		}
	}
	if err := files.Chmod("sync", 0o700); err != nil {
		t.Fatalf("make the stand-in executable: got %v, want no error", err)
	}

	dir := f.dir
	dir.Runner = LocalRunner{Path: directory + string(os.PathListSeparator) + os.Getenv("PATH")}
	return &blockedSync{t: t, dir: dir, files: files}
}

// wait returns when a script has reached the flush at which it stops.
func (b *blockedSync) wait() {
	b.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := b.files.Stat("reached"); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.t.Fatalf("got no script at the flush within 20 seconds, want one")
}

// awaitFree fails the test unless the step lock of the fixture becomes
// free: the killed script and every utility it started have ended.
func awaitFree(t *testing.T, f *fixture) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f.free(f.lock.StepFile) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("got a step lock that is still held 10 seconds after the script was killed, want it free")
}

// A script that is killed before the rename leaves the old file, and one
// that is killed between the rename and the flush of the directory leaves
// the new file. Either is complete, and the next write succeeds. Nothing
// is written outside the directory of the target.
//
// Spec: SEC-025
func TestWriteFile_Killed(t *testing.T) {
	const fresh = "new content, which is longer than the old content\n"
	tests := []struct {
		name string
		// old is the content before the write; empty for a new file.
		old  string
		at   string
		want string
	}{
		{name: "replace_before_the_rename", old: "old\n", at: "file", want: "old\n"},
		{name: "replace_between_the_rename_and_the_flush", old: "old\n", at: "directory", want: fresh},
		{name: "new_file_before_the_rename", at: "file", want: ""},
		{name: "new_file_between_the_rename_and_the_flush", at: "directory", want: fresh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			services := f.namespace.ServicesDir()
			path := services + "/web.json"
			f.mkdir(services)
			if tt.old != "" {
				f.write(path, tt.old)
			}
			blocked := blockSync(t, f, tt.at)
			ctx, kill := context.WithCancel(t.Context())
			defer kill()
			result := make(chan error, 1)
			go func() { result <- blocked.dir.WriteFile(ctx, path, []byte(fresh)) }()

			blocked.wait()
			if got, exists := f.read(path); got != tt.want || exists != (tt.want != "") {
				t.Errorf("at the point of the kill: got %q (exists: %t), want %q", got, exists, tt.want)
			}
			// Before the rename, the new content waits in a temporary file
			// beside the target, with the mode of the target.
			if tt.at == "file" {
				if got, _ := f.read(services + "/.web.json.tmp"); got != fresh {
					t.Errorf("temporary file: got %q, want the new content beside the target", got)
				}
				if got := f.mode(services + "/.web.json.tmp"); got != state.FileMode {
					t.Errorf("mode of the temporary file: got %s, want %s", got, state.FileMode)
				}
			}
			kill()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Errorf("WriteFile: got %v, want the error of the cancelled context", err)
			}
			if got, exists := f.read(path); got != tt.want || exists != (tt.want != "") {
				t.Errorf("after the kill: got %q (exists: %t), want %q", got, exists, tt.want)
			}
			awaitFree(t, f)

			if err := f.dir.WriteFile(t.Context(), path, []byte("newer\n")); err != nil {
				t.Fatalf("the next WriteFile: got %v, want no error", err)
			}
			if got, _ := f.read(path); got != "newer\n" {
				t.Errorf("after the next write: got %q, want %q", got, "newer\n")
			}
			if _, exists := f.read(services + "/.web.json.tmp"); exists {
				t.Errorf("got a temporary file after the next write, want none")
			}
		})
	}
}

// A deletion and a new directory that were not flushed are in place, and
// the same change run again succeeds.
func TestRemoveFileAndMakeDir_KilledBeforeTheFlush(t *testing.T) {
	t.Run("remove", func(t *testing.T) {
		f := newFixture(t)
		path := f.namespace.Dir() + "/freeze"
		f.write(path, "{}")
		blocked := blockSync(t, f, "directory")
		ctx, kill := context.WithCancel(t.Context())
		defer kill()
		result := make(chan error, 1)
		go func() { result <- blocked.dir.RemoveFile(ctx, path) }()
		blocked.wait()
		kill()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Errorf("RemoveFile: got %v, want the error of the cancelled context", err)
		}
		if _, exists := f.read(path); exists {
			t.Errorf("got the file, want it deleted")
		}
		awaitFree(t, f)
		if err := f.dir.RemoveFile(t.Context(), path); err != nil {
			t.Errorf("the next RemoveFile: got %v, want no error", err)
		}
	})
	t.Run("make_dir", func(t *testing.T) {
		f := newFixture(t)
		path := f.namespace.ReleasesDir()
		blocked := blockSync(t, f, "directory")
		ctx, kill := context.WithCancel(t.Context())
		defer kill()
		result := make(chan error, 1)
		go func() { result <- blocked.dir.MakeDir(ctx, path) }()
		blocked.wait()
		kill()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Errorf("MakeDir: got %v, want the error of the cancelled context", err)
		}
		awaitFree(t, f)
		if err := f.dir.MakeDir(t.Context(), path); err != nil {
			t.Errorf("the next MakeDir: got %v, want no error", err)
		}
		if !f.mode(path).IsDir() {
			t.Errorf("got no directory, want one")
		}
	})
}
