package script

import (
	"bytes"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// allBytes returns a content of the given size that holds every byte
// value, NUL included.
func allBytes(size int) string {
	content := make([]byte, size)
	for i := range content {
		content[i] = byte(i % 251)
	}
	return string(content)
}

func TestDirectory_WriteFile(t *testing.T) {
	f := newFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	f.mkdir(state.IngressDir)
	server := f.addServerLock()
	defer server()

	tests := []struct {
		name    string
		path    string
		before  string
		content string
		mode    fs.FileMode
	}{
		{name: "new_file", path: services + "/web.json", content: "{\"format\": 1}\n", mode: state.FileMode},
		{name: "replaced_file", path: services + "/worker.json", before: "old content, longer than the new one", content: "new", mode: state.FileMode},
		{name: "replaced_by_longer", path: services + "/api.json", before: "old", content: strings.Repeat("new ", 5000), mode: state.FileMode},
		{name: "empty_content", path: services + "/empty.json", before: "old", content: "", mode: state.FileMode},
		{name: "no_line_feed_at_the_end", path: services + "/cut.json", content: "no line feed", mode: state.FileMode},
		{name: "only_line_feeds", path: services + "/blank.json", content: "\n\n\n", mode: state.FileMode},
		{name: "every_byte", path: services + "/binary.json", content: allBytes(70000), mode: state.FileMode},
		{name: "shell_syntax", path: services + "/shell.json", content: "$(touch marker); `touch marker`\n'\"\\\n-rf\n", mode: state.FileMode},
		{name: "file_at_the_top", path: "freeze", content: "{}\n", mode: state.FileMode},
		{name: "ingress_file", path: state.LiveFile, content: "# starshift generation 1\n", mode: state.IngressFileMode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.before != "" {
				f.write(tt.path, tt.before)
			}
			if err := f.dir.WriteFile(t.Context(), tt.path, []byte(tt.content)); err != nil {
				t.Fatalf("WriteFile: got %v, want no error", err)
			}
			if got, _ := f.read(tt.path); got != tt.content {
				t.Errorf("content: got %d bytes %.60q, want %d bytes %.60q", len(got), got, len(tt.content), tt.content)
			}
			if got := f.mode(tt.path); got != tt.mode {
				t.Errorf("mode: got %s, want %s", got, tt.mode)
			}
		})
	}

	t.Run("nothing_else_is_left", func(t *testing.T) {
		for path := range f.snapshot() {
			base := path[strings.LastIndex(path, "/")+1:]
			if strings.HasPrefix(base, ".") || base == "marker" {
				t.Errorf("got the file %q, want no temporary file and no file that a value created", path)
			}
		}
	})
}

// Spec: STA-003, SEC-025
func TestDirectory_Modes(t *testing.T) {
	f := newFixture(t)
	server := f.addServerLock()
	defer server()
	generation := state.Generation(1)

	steps := []struct {
		name string
		run  func() error
		path string
		want fs.FileMode
	}{
		{
			name: "directory",
			run:  func() error { return f.dir.MakeDir(t.Context(), f.namespace.ReleasesDir()) },
			path: f.namespace.ReleasesDir(), want: state.DirMode,
		},
		{
			name: "file",
			run: func() error {
				return f.dir.WriteFile(t.Context(), f.namespace.ReleasesDir()+"/1-20261229-143015-3f9a1c2b.json", []byte("{}"))
			},
			path: f.namespace.ReleasesDir() + "/1-20261229-143015-3f9a1c2b.json", want: state.FileMode,
		},
		{
			name: "ingress_directory",
			run:  func() error { return f.dir.MakeDir(t.Context(), generation.SitesDir()) },
			path: generation.SitesDir(), want: state.IngressDirMode,
		},
		{
			name: "ingress_parent_directory",
			run:  func() error { return nil },
			path: state.IngressDir, want: state.IngressDirMode,
		},
		{
			name: "ingress_file",
			run:  func() error { return f.dir.WriteFile(t.Context(), generation.MainFile(), []byte("{}")) },
			path: generation.MainFile(), want: state.IngressFileMode,
		},
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			if err := step.run(); err != nil {
				t.Fatalf("got %v, want no error", err)
			}
			got := f.mode(step.path)
			if got != step.want {
				t.Errorf("mode of %s: got %s, want %s", step.path, got, step.want)
			}
			if !got.IsDir() && got.Perm()&0o111 != 0 {
				t.Errorf("mode of %s: got %s, want no execute permission bit", step.path, got)
			}
		})
	}
}

func TestDirectory_MakeDir(t *testing.T) {
	f := newFixture(t)
	releases := f.namespace.ReleasesDir()

	t.Run("creates_the_directory", func(t *testing.T) {
		if err := f.dir.MakeDir(t.Context(), releases); err != nil {
			t.Fatalf("MakeDir: got %v, want no error", err)
		}
		if got := f.mode(releases); got != state.DirMode {
			t.Errorf("mode: got %s, want %s", got, state.DirMode)
		}
	})
	t.Run("leaves_an_existing_directory", func(t *testing.T) {
		f.write(releases+"/kept.json", "kept")
		before := f.snapshot()
		if err := f.dir.MakeDir(t.Context(), releases); err != nil {
			t.Fatalf("MakeDir: got %v, want no error", err)
		}
		f.unchanged(before)
	})
	t.Run("creates_every_missing_directory", func(t *testing.T) {
		path := "projects/blog/staging/stateful"
		if err := f.dir.MakeDir(t.Context(), path); err != nil {
			t.Fatalf("MakeDir: got %v, want no error", err)
		}
		for _, directory := range []string{"projects/blog", "projects/blog/staging", path} {
			if got := f.mode(directory); got != state.DirMode {
				t.Errorf("mode of %s: got %s, want %s", directory, got, state.DirMode)
			}
		}
	})
	t.Run("refuses_a_file_in_the_way", func(t *testing.T) {
		before := f.snapshot()
		err := f.dir.MakeDir(t.Context(), releases+"/kept.json/below")
		var refused *RefusedError
		if !errors.As(err, &refused) || refused.Reason != RefusedDirectory || refused.Path != releases+"/kept.json" {
			t.Errorf("MakeDir: got %v, want a RefusedError that names %s", err, releases+"/kept.json")
		}
		f.unchanged(before)
	})
}

func TestDirectory_RemoveFile(t *testing.T) {
	f := newFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	f.mkdir(services + "/directory")

	t.Run("deletes_the_file", func(t *testing.T) {
		f.write(services+"/web.json", "content")
		f.write(services+"/kept.json", "kept")
		if err := f.dir.RemoveFile(t.Context(), services+"/web.json"); err != nil {
			t.Fatalf("RemoveFile: got %v, want no error", err)
		}
		if _, exists := f.read(services + "/web.json"); exists {
			t.Errorf("got the file, want it deleted")
		}
		if got, _ := f.read(services + "/kept.json"); got != "kept" {
			t.Errorf("another file: got %q, want it untouched", got)
		}
	})
	t.Run("counts_a_missing_file_as_deleted", func(t *testing.T) {
		before := f.snapshot()
		if err := f.dir.RemoveFile(t.Context(), services+"/web.json"); err != nil {
			t.Fatalf("RemoveFile: got %v, want no error", err)
		}
		f.unchanged(before)
	})
	t.Run("deletes_the_temporary_file_of_an_interrupted_write", func(t *testing.T) {
		f.write(services+"/api.json", "content")
		f.write(services+"/.api.json.tmp", "half")
		if err := f.dir.RemoveFile(t.Context(), services+"/api.json"); err != nil {
			t.Fatalf("RemoveFile: got %v, want no error", err)
		}
		if _, exists := f.read(services + "/.api.json.tmp"); exists {
			t.Errorf("got the temporary file, want it deleted")
		}
	})
	t.Run("refuses_a_directory", func(t *testing.T) {
		before := f.snapshot()
		err := f.dir.RemoveFile(t.Context(), services+"/directory")
		var refused *RefusedError
		if !errors.As(err, &refused) || refused.Reason != RefusedFile {
			t.Errorf("RemoveFile: got %v, want a RefusedError for the target", err)
		}
		f.unchanged(before)
	})
}

// A write that follows an interrupted write of the same file replaces
// what the interrupted one left.
func TestDirectory_WriteFile_AfterAnInterruptedWrite(t *testing.T) {
	f := newFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	f.write(services+"/web.json", "old")
	f.write(services+"/.web.json.tmp", strings.Repeat("half written ", 100))

	if err := f.dir.WriteFile(t.Context(), services+"/web.json", []byte("new")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	if got, _ := f.read(services + "/web.json"); got != "new" {
		t.Errorf("content: got %q, want %q", got, "new")
	}
	if _, exists := f.read(services + "/.web.json.tmp"); exists {
		t.Errorf("got the temporary file, want none")
	}
}

// Spec: HST-036
func TestScripts(t *testing.T) {
	names := map[string]bool{}
	for _, s := range Scripts() {
		t.Run(s.Name(), func(t *testing.T) {
			if names[s.Name()] {
				t.Errorf("name %q: got it twice, want every name once", s.Name())
			}
			names[s.Name()] = true
			if got := s.Digest(); len(got) != 64 || got != s.Digest() {
				t.Errorf("digest: got %q, want 64 hexadecimal characters, the same at every call", got)
			}
			if !strings.HasSuffix(s.Text(), "\n{ main; exit 70; }\n") {
				t.Errorf("text: got another last line, want the one compound command that ends the shell")
			}
			if strings.ContainsRune(s.Text(), 0) || strings.ContainsRune(s.Text(), '\r') {
				t.Errorf("text: got a NUL byte or a carriage return, want neither")
			}
		})
	}
	for _, want := range []string{"state-write", "state-mkdir", "state-remove", "lock-session"} {
		if !names[want] {
			t.Errorf("got no script %q, want one", want)
		}
	}

	t.Run("input_is_the_text_then_the_values", func(t *testing.T) {
		s := writeScript()
		var got bytes.Buffer
		if _, err := got.ReadFrom(s.Input([]byte("a\x00b\x00"))); err != nil {
			t.Fatalf("read the input: got %v, want no error", err)
		}
		if want := s.Text() + "a\x00b\x00"; got.String() != want {
			t.Errorf("got %d bytes, want the text followed by the values, %d bytes", got.Len(), len(want))
		}
	})
}
