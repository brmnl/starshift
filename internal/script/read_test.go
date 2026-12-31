package script

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/state"
)

// reader returns the Reader of a fixture, with the real shell and
// utilities.
func (f *fixture) reader() Reader {
	return Reader{Runner: LocalRunner{Path: os.Getenv("PATH")}, Root: f.root}
}

// describe names the error of a read by its type and its distinguishing
// fields: "" for none, "missing PATH", "large PATH", "refused PATH REASON"
// or "failed STAGE".
func describe(err error) string {
	var missing *MissingError
	var large *TooLargeError
	var refused *RefusedError
	var failed *FailedError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &missing):
		if !errors.Is(err, fs.ErrNotExist) {
			return "missing, which does not wrap fs.ErrNotExist"
		}
		return "missing " + missing.Path
	case errors.As(err, &large):
		return "large " + large.Path + " " + strconv.Itoa(large.Limit)
	case errors.As(err, &refused):
		return "refused " + refused.Path + " " + refused.Reason
	case errors.As(err, &failed):
		return "failed " + failed.Stage
	default:
		return "another error: " + err.Error()
	}
}

// A read returns the file as it is, whatever bytes it holds, needs no
// lock and changes nothing.
//
// Spec: STA-001
func TestReader_ReadFile(t *testing.T) {
	f := bareFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)

	tests := []struct {
		name    string
		path    string
		content string
	}{
		{name: "record", path: services + "/web.json", content: "{\n  \"format\": 1\n}\n"},
		{name: "empty_file", path: services + "/empty.json", content: ""},
		{name: "no_line_feed_at_the_end", path: services + "/cut.json", content: "no line feed"},
		{name: "only_line_feeds", path: services + "/blank.json", content: "\n\n\n"},
		{name: "every_byte", path: services + "/binary.json", content: allBytes(40000)},
		{name: "the_lines_of_the_script_as_content", path: services + "/line.json", content: "starshift missing\nstarshift content\nabc\nstarshift end\n"},
		{name: "the_last_line_of_the_script_as_content", path: services + "/end.json", content: "starshift end\n"},
		{name: "shell_syntax", path: services + "/shell.json", content: "$(touch marker); `touch marker`\n'\"\\\n-rf\n"},
		{name: "file_at_the_top", path: state.VersionFile, content: "{\"format\": 1}\n"},
		{name: "exactly_the_limit", path: services + "/limit.json", content: allBytes(MaxRead)},
	}
	for _, tt := range tests {
		f.write(tt.path, tt.content)
	}
	before := f.snapshot()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.reader().ReadFile(t.Context(), tt.path)
			if err != nil {
				t.Fatalf("ReadFile: got %v, want no error", err)
			}
			if string(got) != tt.content {
				t.Errorf("content: got %d bytes %.60q, want %d bytes %.60q", len(got), got, len(tt.content), tt.content)
			}
		})
	}
	f.unchanged(before)
}

// A read works while an operation holds the lock, and for a file that
// only the group of the state directory may read.
//
// Spec: STA-001, STA-008
func TestReader_ReadsUnderTheLockOfAnotherOperation(t *testing.T) {
	f := prepared(t)
	path := f.namespace.ServicesDir() + "/web.json"
	if err := f.dir.WriteFile(t.Context(), path, []byte("written by the holder")); err != nil {
		t.Fatalf("WriteFile: got %v, want no error", err)
	}
	before := f.snapshot()
	got, err := f.reader().ReadFile(t.Context(), path)
	if err != nil || string(got) != "written by the holder" {
		t.Errorf("ReadFile: got %q and %v, want the content that the holder wrote and no error", got, err)
	}
	names, err := f.reader().ReadDir(t.Context(), f.namespace.Dir())
	if want := []string{"holder", "services"}; err != nil || !slices.Equal(names, want) {
		t.Errorf("ReadDir: got %q and %v, want %q and no error", names, err, want)
	}
	f.unchanged(before)
	if f.free(f.lock.File) {
		t.Errorf("got a free lock after the reads, want it held as before")
	}
}

// What does not exist is missing, for a file and for a directory, and
// also when a directory on the way to it does not exist. What exceeds the
// limit is not returned in part.
func TestReader_MissingAndTooLarge(t *testing.T) {
	f := bareFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	f.write(services+"/large.json", allBytes(MaxRead+1))
	f.write(services+"/huge.json", allBytes(3*MaxRead))
	crowded := f.namespace.LogsDir()
	f.mkdir(crowded)
	// 1300 names of 50 bytes take more than the limit.
	for i := range 1300 {
		f.write(fmt.Sprintf("%s/20261229T143015Z-worker-%024d.log", crowded, i), "")
	}
	before := f.snapshot()

	files := []struct {
		name string
		path string
		want string
	}{
		{name: "file", path: services + "/web.json", want: "missing " + services + "/web.json"},
		{name: "file_at_the_top", path: state.VersionFile, want: "missing " + state.VersionFile},
		{name: "directory_on_the_way", path: f.namespace.ReleasesDir() + "/1-20261229-143015-3f9a1c2b.json", want: "missing " + f.namespace.ReleasesDir() + "/1-20261229-143015-3f9a1c2b.json"},
		{name: "first_directory_on_the_way", path: "ingress/gen/7/Caddyfile", want: "missing ingress/gen/7/Caddyfile"},
		{name: "one_byte_above_the_limit", path: services + "/large.json", want: "large " + services + "/large.json " + strconv.Itoa(MaxRead)},
		{name: "far_above_the_limit", path: services + "/huge.json", want: "large " + services + "/huge.json " + strconv.Itoa(MaxRead)},
	}
	for _, tt := range files {
		t.Run("ReadFile_"+tt.name, func(t *testing.T) {
			content, err := f.reader().ReadFile(t.Context(), tt.path)
			if got := describe(err); got != tt.want || content != nil {
				t.Errorf("got %d bytes and %q (%v), want no content and %q", len(content), got, err, tt.want)
			}
		})
	}
	directories := []struct {
		name string
		path string
		want string
	}{
		{name: "directory", path: f.namespace.ReleasesDir(), want: "missing " + f.namespace.ReleasesDir()},
		{name: "directory_on_the_way", path: "projects/blog/staging/releases", want: "missing projects/blog/staging/releases"},
		{name: "directory_at_the_top", path: "ingress", want: "missing ingress"},
		{name: "names_above_the_limit", path: crowded, want: "large " + crowded + " " + strconv.Itoa(MaxRead)},
	}
	for _, tt := range directories {
		t.Run("ReadDir_"+tt.name, func(t *testing.T) {
			names, err := f.reader().ReadDir(t.Context(), tt.path)
			if got := describe(err); got != tt.want || names != nil {
				t.Errorf("got %d names and %q (%v), want no names and %q", len(names), got, err, tt.want)
			}
		})
	}
	f.unchanged(before)
}

// The names of a directory arrive unchanged, in the order of their bytes,
// whatever bytes they hold. A name that starts with a dot is left out.
//
// Spec: STA-001, SEC-015
func TestReader_ReadDir(t *testing.T) {
	f := bareFixture(t)
	releases := f.namespace.ReleasesDir()
	f.mkdir(releases)
	f.mkdir(f.namespace.ServicesDir())
	f.mkdir(f.namespace.LogsDir())
	for _, name := range []string{"9-20261220-101500-9b8c7d6e.json", "10-20261229-143015-3f9a1c2b.json", "2-20261220-101500-9b8c7d6e.json", ".3-20261229-143015-3f9a1c2b.json.tmp"} {
		f.write(releases+"/"+name, "{}")
	}
	f.mkdir(releases + "/directory")
	if err := f.files.Symlink("2-20261220-101500-9b8c7d6e.json", releases+"/link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}

	hostile := f.namespace.ServicesDir()
	var written []string
	for _, value := range hostileValues() {
		// A utility of this machine may refuse a name that is no valid
		// text; such a name is then no entry of the directory.
		if err := f.files.WriteFile(hostile+"/"+value, []byte("x"), 0o600); err != nil {
			if utf8.ValidString(value) && len(value) < 200 {
				t.Fatalf("write a file with the name %q: got %v, want no error", value, err)
			}
			continue
		}
		written = append(written, value)
	}
	slices.Sort(written)
	before := f.snapshot()

	tests := []struct {
		name string
		path string
		want []string
	}{
		{
			name: "records", path: releases,
			want: []string{"10-20261229-143015-3f9a1c2b.json", "2-20261220-101500-9b8c7d6e.json", "9-20261220-101500-9b8c7d6e.json", "directory", "link"},
		},
		{name: "empty_directory", path: f.namespace.LogsDir(), want: []string{}},
		{name: "hostile_names", path: hostile, want: written},
		{name: "directory_at_the_top", path: state.ProjectsDir, want: []string{"shop"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.reader().ReadDir(t.Context(), tt.path)
			if err != nil {
				t.Fatalf("ReadDir: got %v, want no error", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("names: got %q, want %q", got, tt.want)
			}
		})
	}
	f.unchanged(before)
}

// A hostile value in place of a path names exactly the file or the
// directory with that name: it is read when it exists and missing
// otherwise, and nothing else happens.
//
// Spec: SEC-015
func TestReader_HostilePaths(t *testing.T) {
	t.Parallel()
	f := bareFixture(t)
	services := f.namespace.ServicesDir()
	f.mkdir(services)
	f.write(services+"/a", "matched by a pattern")
	f.write(services+"/b", "matched by a pattern")
	before := f.snapshot()

	for name, value := range hostileValues() {
		t.Run(name, func(t *testing.T) {
			directory := services + "/" + value
			path := directory + "/" + value
			for _, read := range []string{directory, path} {
				_, fileErr := f.reader().ReadFile(t.Context(), read)
				_, dirErr := f.reader().ReadDir(t.Context(), read)
				if got, want := describe(fileErr), "missing "+read; got != want {
					t.Errorf("ReadFile of %q: got %q, want %q", read, got, want)
				}
				if got, want := describe(dirErr), "missing "+read; got != want {
					t.Errorf("ReadDir of %q: got %q, want %q", read, got, want)
				}
			}
			f.unchanged(before)

			defer func() {
				if err := f.files.RemoveAll(directory); err != nil {
					t.Errorf("remove the directory: got %v, want no error", err)
				}
				f.unchanged(before)
			}()
			if err := f.files.Mkdir(directory, 0o750); err != nil {
				t.Skipf("this machine refuses a directory with the name: %v", err)
			}
			content := "content of " + value
			if err := f.files.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Skipf("this machine refuses a file with the name: %v", err)
			}
			got, err := f.reader().ReadFile(t.Context(), path)
			if err != nil || string(got) != content {
				t.Errorf("ReadFile: got %q and %v, want %q and no error", got, err, content)
			}
			names, err := f.reader().ReadDir(t.Context(), directory)
			if err != nil || !slices.Equal(names, []string{value}) {
				t.Errorf("ReadDir: got %q and %v, want the one name %q and no error", names, err, value)
			}
		})
	}
}

// A path that could leave the state directory, a path through a symbolic
// link and a target of the wrong kind are refused, and so is a state
// directory that is not what it must be.
//
// Spec: SEC-015, SEC-018, STA-002
func TestReader_Refuses(t *testing.T) {
	f := bareFixture(t)
	f.write(state.VersionFile, "{\"format\": 1}\n")
	f.mkdir("projects/real")
	f.write("projects/real/file", "content")
	if err := f.files.Symlink("real", "projects/link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	if err := f.files.Symlink("../VERSION", "projects/file-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	if err := os.Symlink(f.root, f.root+"-link"); err != nil {
		t.Fatalf("create a symbolic link: got %v, want no error", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(f.root + "-link"); err != nil {
			t.Errorf("remove the symbolic link: got %v, want no error", err)
		}
	})
	before := f.snapshot()

	paths := []struct {
		name string
		path string
		// file and directory are the errors of ReadFile and of ReadDir.
		file      string
		directory string
	}{
		{name: "empty", path: "", file: "refused  path", directory: "refused  path"},
		{name: "absolute", path: "/etc/passwd", file: "refused /etc/passwd path", directory: "refused /etc/passwd path"},
		{name: "parent", path: "../outside", file: "refused ../outside path", directory: "refused ../outside path"},
		{name: "parent_inside", path: "projects/../VERSION", file: "refused projects/../VERSION path", directory: "refused projects/../VERSION path"},
		{name: "current_directory", path: ".", file: "refused . path", directory: "refused . path"},
		{name: "dot_component", path: "projects/./real/file", file: "refused projects/./real/file path", directory: "refused projects/./real/file path"},
		{name: "temporary_file", path: "projects/real/.file.tmp", file: "refused projects/real/.file.tmp path", directory: "refused projects/real/.file.tmp path"},
		{name: "empty_component", path: "projects//real", file: "refused projects//real path", directory: "refused projects//real path"},
		{name: "slash_at_the_end", path: "projects/real/", file: "refused projects/real/ path", directory: "refused projects/real/ path"},
		{name: "locks", path: "locks", file: "refused locks locks", directory: "refused locks locks"},
		{name: "below_locks", path: "locks/audit.lock", file: "refused locks/audit.lock locks", directory: "refused locks/audit.lock locks"},
		{name: "link_on_the_way", path: "projects/link/file", file: "refused projects/link directory", directory: "refused projects/link directory"},
		{name: "file_on_the_way", path: "VERSION/file", file: "refused VERSION directory", directory: "refused VERSION directory"},
		{name: "link_to_a_file", path: "projects/file-link", file: "refused projects/file-link file", directory: "refused projects/file-link directory"},
		{name: "link_to_a_directory", path: "projects/link", file: "refused projects/link file", directory: "refused projects/link directory"},
		{name: "directory", path: "projects/real", file: "refused projects/real file"},
		{name: "file", path: "projects/real/file", directory: "refused projects/real/file directory"},
	}
	for _, tt := range paths {
		t.Run("path_"+tt.name, func(t *testing.T) {
			_, err := f.reader().ReadFile(t.Context(), tt.path)
			if got := describe(err); got != tt.file {
				t.Errorf("ReadFile: got %q (%v), want %q", got, err, tt.file)
			}
			_, err = f.reader().ReadDir(t.Context(), tt.path)
			if got := describe(err); got != tt.directory {
				t.Errorf("ReadDir: got %q (%v), want %q", got, err, tt.directory)
			}
		})
	}

	roots := []struct {
		name string
		root string
	}{
		{name: "relative", root: "var/lib/starshift"},
		{name: "empty", root: ""},
		{name: "the_root_directory", root: "/"},
		{name: "slash_at_the_end", root: f.root + "/"},
		{name: "symbolic_link", root: f.root + "-link"},
		{name: "missing", root: f.root + "/missing"},
		{name: "file", root: f.root + "/VERSION"},
	}
	for _, tt := range roots {
		t.Run("root_"+tt.name, func(t *testing.T) {
			r := Reader{Runner: f.reader().Runner, Root: tt.root}
			want := "refused " + tt.root + " root"
			_, err := r.ReadFile(t.Context(), state.VersionFile)
			if got := describe(err); got != want {
				t.Errorf("ReadFile: got %q (%v), want %q", got, err, want)
			}
			_, err = r.ReadDir(t.Context(), state.ProjectsDir)
			if got := describe(err); got != want {
				t.Errorf("ReadDir: got %q (%v), want %q", got, err, want)
			}
		})
	}
	f.unchanged(before)
}

// A value that the framing cannot carry starts no script.
//
// Spec: HST-036, SEC-015
func TestReader_RefusesValuesItCannotSend(t *testing.T) {
	r := Reader{Runner: noRunner{t: t}, Root: "/var/lib/starshift"}
	var value *ValueError
	if _, err := r.ReadFile(t.Context(), "projects/a\x00b"); !errors.As(err, &value) {
		t.Errorf("ReadFile: got %v, want a ValueError", err)
	}
	if _, err := r.ReadDir(t.Context(), "projects/a\x00b"); !errors.As(err, &value) {
		t.Errorf("ReadDir: got %v, want a ValueError", err)
	}
	r.Root = "/var/lib\x00/starshift"
	if _, err := r.ReadFile(t.Context(), state.VersionFile); !errors.As(err, &value) {
		t.Errorf("ReadFile: got %v, want a ValueError", err)
	}
}

// fixedRunner answers every script with one output.
type fixedRunner struct {
	out Output
}

func (r fixedRunner) Run(context.Context, Script, []byte) (Output, error) {
	return r.out, nil
}

// The answer of a reading script is taken only from a result line, an
// exit status and a number of bytes that agree. Everything else is a
// failure of the shell, so that no output of a server is mistaken for the
// content of a file, for its absence or for the names of a directory.
func TestReader_Interpret(t *testing.T) {
	const path = "projects/shop/production/releases"
	tests := []struct {
		name   string
		status int
		stdout string
		// file and directory describe the results of ReadFile and of
		// ReadDir: the error, or the content and the names.
		file      string
		directory string
	}{
		{name: "content", status: 0, stdout: "starshift content\nabcstarshift end\n", file: "content abc", directory: "failed shell"},
		{name: "empty_content", status: 0, stdout: "starshift content\nstarshift end\n", file: "content ", directory: "failed shell"},
		{name: "content_with_a_line_feed", status: 0, stdout: "starshift content\na\nb\nstarshift end\n", file: "content a\nb\n", directory: "failed shell"},
		{name: "content_that_ends_like_the_output", status: 0, stdout: "starshift content\nstarshift end\nstarshift end\n", file: "content starshift end\n", directory: "failed shell"},
		{name: "content_at_the_limit", status: 0, stdout: "starshift content\n" + strings.Repeat("a", 61440) + "starshift end\n", file: "content " + strings.Repeat("a", 61440), directory: "failed shell"},
		{name: "content_above_the_limit", status: 0, stdout: "starshift content\n" + strings.Repeat("a", 61441) + "starshift end\n", file: "large " + path + " 61440", directory: "failed shell"},
		{name: "names", status: 0, stdout: "starshift names 2 4\na\x00b\x00", file: "failed shell", directory: "names a,b"},
		{name: "no_names", status: 0, stdout: "starshift names 0 0\n", file: "failed shell", directory: "names "},
		{name: "missing", status: 91, stdout: "starshift missing\n", file: "missing " + path, directory: "missing " + path},
		{name: "too_large", status: 92, stdout: "starshift too-large\n", file: "large " + path + " 61440", directory: "large " + path + " 61440"},
		{name: "refused_root", status: 82, stdout: "starshift refused root\n", file: "refused /var/lib/starshift root", directory: "refused /var/lib/starshift root"},
		{name: "refused_path", status: 82, stdout: "starshift refused path\n", file: "refused " + path + " path", directory: "refused " + path + " path"},
		{name: "refused_locks", status: 82, stdout: "starshift refused locks\n", file: "refused " + path + " locks", directory: "refused " + path + " locks"},
		{name: "refused_file", status: 82, stdout: "starshift refused file\n", file: "refused " + path + " file", directory: "refused " + path + " file"},
		{name: "refused_directory", status: 82, stdout: "starshift refused directory 2\n", file: "refused projects/shop directory", directory: "refused projects/shop directory"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", file: "failed values", directory: "failed values"},
		{name: "failed_open", status: 84, stdout: "starshift failed open\n", file: "failed open", directory: "failed open"},
		{name: "failed_read", status: 84, stdout: "starshift failed read\n", file: "failed read", directory: "failed read"},

		{name: "no_output", status: 0, stdout: "", file: "failed shell", directory: "failed shell"},
		{name: "content_with_another_status", status: 84, stdout: "starshift content\nabcstarshift end\n", file: "failed shell", directory: "failed shell"},
		{name: "content_cut", status: 0, stdout: "starshift content\nab", file: "failed shell", directory: "failed shell"},
		{name: "content_cut_in_its_last_line", status: 0, stdout: "starshift content\nabcstarshift end", file: "failed shell", directory: "failed shell"},
		{name: "content_without_its_last_line", status: 0, stdout: "starshift content\n", file: "failed shell", directory: "failed shell"},
		{name: "content_without_line_feed", status: 0, stdout: "starshift content", file: "failed shell", directory: "failed shell"},
		{name: "content_with_a_word_more", status: 0, stdout: "starshift content 3\nabcstarshift end\n", file: "failed shell", directory: "failed shell"},
		{name: "content_more_than_the_script_prints", status: 0, stdout: "starshift content\n" + strings.Repeat("a", 61442) + "starshift end\n", file: "failed shell", directory: "failed shell"},
		{name: "content_after_other_output", status: 0, stdout: "x\nstarshift content\nstarshift end\n", file: "failed shell", directory: "failed shell"},
		{name: "only_the_last_line", status: 0, stdout: "starshift end\n", file: "failed shell", directory: "failed shell"},
		{name: "names_cut", status: 0, stdout: "starshift names 2 4\na\x00b", file: "failed shell", directory: "failed shell"},
		{name: "names_fewer_than_stated", status: 0, stdout: "starshift names 3 4\na\x00b\x00", file: "failed shell", directory: "failed shell"},
		{name: "names_more_than_stated", status: 0, stdout: "starshift names 1 4\na\x00b\x00", file: "failed shell", directory: "failed shell"},
		{name: "names_with_an_empty_name", status: 0, stdout: "starshift names 2 3\na\x00\x00", file: "failed shell", directory: "failed shell"},
		{name: "names_without_the_last_nul_byte", status: 0, stdout: "starshift names 2 4\na\x00bc", file: "failed shell", directory: "failed shell"},
		{name: "missing_with_status_zero", status: 0, stdout: "starshift missing\n", file: "failed shell", directory: "failed shell"},
		{name: "missing_without_its_line", status: 91, stdout: "", file: "failed shell", directory: "failed shell"},
		{name: "missing_with_content", status: 91, stdout: "starshift missing\nabc", file: "failed shell", directory: "failed shell"},
		{name: "missing_with_more_words", status: 91, stdout: "starshift missing 1\n", file: "failed shell", directory: "failed shell"},
		{name: "too_large_with_the_status_of_missing", status: 91, stdout: "starshift too-large\n", file: "failed shell", directory: "failed shell"},
		{name: "refused_unknown_reason", status: 82, stdout: "starshift refused everything\n", file: "failed shell", directory: "failed shell"},
		{name: "refused_directory_too_deep", status: 82, stdout: "starshift refused directory 5\n", file: "failed shell", directory: "failed shell"},
		{name: "failed_unknown_stage", status: 84, stdout: "starshift failed rename\n", file: "failed shell", directory: "failed shell"},
		{name: "done", status: 0, stdout: "starshift done\n", file: "failed shell", directory: "failed shell"},
		{name: "syntax_error", status: 2, stdout: "", file: "failed shell", directory: "failed shell"},
		{name: "end_of_main", status: 70, stdout: "", file: "failed shell", directory: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := Output{Status: tt.status, Stdout: []byte(tt.stdout), Stderr: []byte("diagnostics")}
			r := Reader{Runner: fixedRunner{out: out}, Root: "/var/lib/starshift"}

			content, err := r.ReadFile(t.Context(), path)
			got := describe(err)
			if err == nil {
				got = "content " + string(content)
			}
			if got != tt.file {
				t.Errorf("ReadFile: got %q (%v), want %q", got, err, tt.file)
			}
			var failed *FailedError
			if errors.As(err, &failed) && (failed.Script != "state-read" || failed.Status != tt.status || failed.Stderr != "diagnostics") {
				t.Errorf("ReadFile: got %+v, want the script, the status and the diagnostics", failed)
			}

			names, err := r.ReadDir(t.Context(), path)
			got = describe(err)
			if err == nil {
				got = "names " + strings.Join(names, ",")
			}
			if got != tt.directory {
				t.Errorf("ReadDir: got %q (%v), want %q", got, err, tt.directory)
			}
			if errors.As(err, &failed) && failed.Script != "state-list" {
				t.Errorf("ReadDir: got the script %q, want state-list", failed.Script)
			}
		})
	}
}

// Spec: SEC-017
func TestReader_ErrorsQuoteWhatAServerWrote(t *testing.T) {
	hostile := "a\x1b[31mb\nc\x07"
	errs := map[string]error{
		"missing":   &MissingError{Path: hostile},
		"too_large": &TooLargeError{Path: hostile, Limit: MaxRead},
	}
	for name, err := range errs {
		t.Run(name, func(t *testing.T) {
			if message := err.Error(); strings.ContainsAny(message, "\x1b\n\x07") {
				t.Errorf("got %q, want no control character in the message", message)
			}
		})
	}
}

// The reading scripts belong to the fixed scripts, and the limit of the
// texts is the limit of the package.
//
// Spec: HST-036
func TestReadScripts(t *testing.T) {
	names := map[string]bool{}
	for _, s := range Scripts() {
		names[s.Name()] = true
	}
	for _, s := range readScripts() {
		if !names[s.Name()] {
			t.Errorf("Scripts: got no script %q, want one", s.Name())
		}
	}
	// The script that reads a file prints one byte more than the limit, by
	// which its caller knows a file that exceeds it.
	if want := "head -c " + strconv.Itoa(MaxRead+1) + " <&5"; strings.Count(StateRead().Text(), want) != 1 {
		t.Errorf("state-read: got a text without %q, want the limit of the package in it", want)
	}
	if want := "-gt " + strconv.Itoa(MaxRead) + " ]]"; strings.Count(StateList().Text(), want) != 1 {
		t.Errorf("state-list: got a text without %q, want the limit of the package in it", want)
	}
	if StateRead().Name() != "state-read" || StateList().Name() != "state-list" {
		t.Errorf("names: got %q and %q, want state-read and state-list", StateRead().Name(), StateList().Name())
	}
}

// The reading scripts run with Bash and head on the search path, and with
// nothing else.
//
// Spec: HST-037
func TestReadScripts_NeedOnlyTheStatedUtilities(t *testing.T) {
	f := bareFixture(t)
	f.write(state.VersionFile, "{\"format\": 1}\n")
	r := Reader{Runner: LocalRunner{Path: toolDir(t, "bash", "head")}, Root: f.root}
	if got, err := r.ReadFile(t.Context(), state.VersionFile); err != nil || string(got) != "{\"format\": 1}\n" {
		t.Errorf("ReadFile: got %q and %v, want the content and no error", got, err)
	}
	if _, err := r.ReadFile(t.Context(), "missing"); describe(err) != "missing missing" {
		t.Errorf("ReadFile of a missing file: got %v, want a MissingError", err)
	}
	r.Runner = LocalRunner{Path: toolDir(t, "bash")}
	if got, err := r.ReadDir(t.Context(), state.ProjectsDir); describe(err) != "missing projects" {
		t.Errorf("ReadDir of a missing directory: got %q and %v, want a MissingError", got, err)
	}
	f.mkdir(state.ProjectsDir + "/shop")
	if got, err := r.ReadDir(t.Context(), state.ProjectsDir); err != nil || !slices.Equal(got, []string{"shop"}) {
		t.Errorf("ReadDir: got %q and %v, want the one name and no error", got, err)
	}
}

// A reading script whose text or values arrive cut returns no content
// and no names, at whatever byte the input ends.
//
// Spec: HST-036
func TestReadScripts_CutInput(t *testing.T) {
	t.Parallel()
	for _, s := range readScripts() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			f := bareFixture(t)
			f.write("freeze", "content")
			f.mkdir("projects")
			target := "freeze"
			if s.name == StateList().name {
				target = "projects"
			}
			values, err := frame(f.root, target)
			if err != nil {
				t.Fatalf("frame the values: got %v, want no error", err)
			}
			input := s.text + string(values)
			before := f.snapshot()

			var cuts []int
			for cut := 0; cut < len(s.text)-200; cut += 23 {
				cuts = append(cuts, cut)
			}
			for cut := len(s.text) - 200; cut < len(input); cut++ {
				cuts = append(cuts, cut)
			}
			runner := LocalRunner{Path: os.Getenv("PATH")}
			for _, cut := range cuts {
				text, rest := input[:min(cut, len(s.text))], ""
				if cut > len(s.text) {
					rest = input[len(s.text):cut]
				}
				out, err := runner.Run(t.Context(), Script{name: s.name, text: text}, []byte(rest))
				if err != nil {
					t.Fatalf("cut at byte %d of %d: got %v, want a script that runs to its end", cut, len(input), err)
				}
				_, isContent := parseContent(out)
				_, isNames := parseNames(out)
				if isContent || isNames {
					t.Errorf("cut at byte %d of %d: got an answer, want none", cut, len(input))
				}
			}
			f.unchanged(before)

			out, err := runner.Run(t.Context(), s, values)
			_, isContent := parseContent(out)
			_, isNames := parseNames(out)
			if err != nil || (!isContent && !isNames) {
				t.Errorf("whole input: got %v and no answer, want an answer", err)
			}
		})
	}
}

// Bytes that follow the values are never read as commands.
//
// Spec: HST-036, SEC-015
func TestReadScripts_BytesAfterTheValues(t *testing.T) {
	f := bareFixture(t)
	f.write("freeze", "content")
	f.mkdir("projects")
	trailing := "\ntouch marker\n: >marker\n{ touch marker; }\n"
	runner := LocalRunner{Path: os.Getenv("PATH")}
	for _, s := range readScripts() {
		t.Run(s.name, func(t *testing.T) {
			target := "freeze"
			if s.name == StateList().name {
				target = "projects"
			}
			values, err := frame(f.root, target)
			if err != nil {
				t.Fatalf("frame the values: got %v, want no error", err)
			}
			out, err := runner.Run(t.Context(), s, append(values, trailing...))
			_, isContent := parseContent(out)
			_, isNames := parseNames(out)
			if err != nil || (!isContent && !isNames) {
				t.Errorf("got %v and no answer, want an answer", err)
			}
			for found := range f.snapshot() {
				if strings.HasSuffix(found, "marker") {
					t.Errorf("got the file %q, want no command read from the bytes after the values", found)
				}
			}
		})
	}
}

// What a server answers to a reading script is parsed without a failure
// of the program, and what is accepted is exactly what the result line
// announces.
//
// Spec: SEC-032
func FuzzReader_Output(f *testing.F) {
	f.Add(0, []byte("starshift content\nabcstarshift end\n"))
	f.Add(0, []byte("starshift content\nstarshift end\n"))
	f.Add(0, []byte("starshift names 2 4\na\x00b\x00"))
	f.Add(0, []byte("starshift names 0 0\n"))
	f.Add(91, []byte("starshift missing\n"))
	f.Add(92, []byte("starshift too-large\n"))
	f.Add(82, []byte("starshift refused directory 2\n"))
	f.Add(0, []byte("starshift content 99999999999999999999\n"))
	f.Add(0, []byte("starshift names 99999999999999999999 0\n"))
	f.Add(0, []byte("starshift names -1 0\n"))
	f.Fuzz(func(t *testing.T, status int, stdout []byte) {
		out := Output{Status: status, Stdout: stdout}
		r := Reader{Runner: fixedRunner{out: out}, Root: "/var/lib/starshift"}
		content, err := r.ReadFile(t.Context(), "projects/shop/production")
		if err == nil {
			want := fmt.Sprintf("starshift content\n%sstarshift end\n", content)
			if status != 0 || string(stdout) != want || len(content) > MaxRead {
				t.Errorf("ReadFile: got %d bytes of content from the status %d and %.80q, want none", len(content), status, stdout)
			}
		}
		names, err := r.ReadDir(t.Context(), "projects/shop/production")
		if err == nil {
			joined := ""
			for _, name := range names {
				joined += name + "\x00"
			}
			want := fmt.Sprintf("starshift names %d %d\n%s", len(names), len(joined), joined)
			if status != 0 || string(stdout) != want || len(joined) > MaxRead {
				t.Errorf("ReadDir: got %d names from the status %d and %.80q, want none", len(names), status, stdout)
			}
		}
	})
}
