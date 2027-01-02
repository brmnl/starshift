package transport

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// newRuntimeDir creates a runtime directory and removes it with the test.
func newRuntimeDir(t *testing.T, env Environment) *RuntimeDir {
	t.Helper()
	directory, err := NewRuntimeDir(isolated(t, env))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	t.Cleanup(func() {
		if err := directory.Remove(); err != nil {
			t.Errorf("Remove: got the error %v, want none", err)
		}
	})
	return directory
}

// shortPrivateDir returns a private folder as privateDir does, directly
// in the temporary directory of the system, and removes it when the test
// ends. A message shortens a path of more than 120 bytes, and on macOS the
// folders of t.TempDir pass that length, because the temporary directory
// of the system has a path of 49 bytes there (F-817).
func shortPrivateDir(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "private")
	if err != nil {
		t.Fatalf("creating a private folder: %v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(directory); err != nil {
			t.Errorf("removing %s: %v", directory, err)
		}
	})
	return directory
}

// privateDir returns a new folder of the test that grants no access to
// the group or to others, as a usable XDG_RUNTIME_DIR does.
func privateDir(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp(t.TempDir(), "private")
	if err != nil {
		t.Fatalf("creating a private folder: %v", err)
	}
	return directory
}

// recordedIn reports whether a working directory that a stand-in
// recorded is the directory. The stand-in records the directory with
// every link resolved, and on macOS the temporary folders of a test lie
// below a link (/var names /private/var; docs/design/assumptions.md,
// F-1269).
func recordedIn(t *testing.T, recorded, directory string) bool {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(directory)
	if err != nil {
		t.Fatalf("resolving %s: %v", directory, err)
	}
	return recorded == directory || recorded == resolved
}

// mode returns the permission bits of a file, without following a link.
func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("reading the mode: %v", err)
	}
	return info.Mode().Perm()
}

// content returns the text of a file.
func content(t *testing.T, path string) string {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("looking for %s: %v", path, err)
	}
	return err == nil
}

// Spec: HST-011, SEC-026, DST-016
func TestNewRuntimeDir_Location(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("writing a file: %v", err)
	}
	open := t.TempDir()
	if err := os.Chmod(open, 0o755); err != nil { //nolint:gosec // The test needs a folder that grants access to others.
		t.Fatalf("setting a mode: %v", err)
	}
	tests := []struct {
		name string
		// runtime returns the value of XDG_RUNTIME_DIR.
		runtime func(t *testing.T) string
		usable  bool
	}{
		{name: "private_folder", runtime: privateDir, usable: true},
		{name: "not_set", runtime: func(*testing.T) string { return "" }},
		{name: "relative", runtime: func(*testing.T) string { return "run" }},
		{name: "missing", runtime: func(t *testing.T) string { t.Helper(); return filepath.Join(t.TempDir(), "missing") }},
		{name: "a_file", runtime: func(*testing.T) string { return file }},
		{name: "open_to_others", runtime: func(*testing.T) string { return open }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, temporary := test.runtime(t), t.TempDir()
			directory := newRuntimeDir(t, Environment{RuntimeDir: runtime, TempDir: temporary})

			parent, name := filepath.Split(directory.Path())
			if test.usable {
				if want := filepath.Join(runtime, "starshift") + string(filepath.Separator); parent != want {
					t.Errorf("folder of the runtime directory: got %s, want %s", parent, want)
				}
				if !isRuntimeName(name, "") {
					t.Errorf("name of the runtime directory: got %q, want 26 random characters", name)
				}
				if got := mode(t, filepath.Join(runtime, "starshift")); got != 0o700 {
					t.Errorf("mode of the folder of starshift: got %04o, want 0700", got)
				}
			} else {
				if want := temporary + string(filepath.Separator); parent != want {
					t.Errorf("folder of the runtime directory: got %s, want the temporary directory %s", parent, want)
				}
				if !isRuntimeName(name, "starshift-") {
					t.Errorf("name of the runtime directory: got %q, want starshift- and 26 random characters", name)
				}
			}
			if got := mode(t, directory.Path()); got != 0o700 {
				t.Errorf("mode of the runtime directory: got %04o, want 0700", got)
			}
		})
	}
}

// Spec: SEC-026, DST-016
func TestTemporaryFolder(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "absolute", value: "/var/tmp", want: "/var/tmp"},
		{name: "not_normalised", value: "/var//tmp/./x/..", want: "/var/tmp"},
		{name: "not_set", value: "", want: "/tmp"},
		{name: "relative", value: "tmp", want: "/tmp"},
		{name: "current_directory", value: ".", want: "/tmp"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := temporaryFolder(test.value); got != test.want {
				t.Errorf("temporaryFolder(%q): got %q, want %q", test.value, got, test.want)
			}
		})
	}
}

// Spec: HST-011, SEC-026
func TestRuntimeDir_Modes(t *testing.T) {
	masks := map[string]int{"permissive_mask": 0, "usual_mask": 0o022, "mask_that_removes_owner_permissions": 0o277}
	for name, mask := range masks {
		t.Run(name, func(t *testing.T) {
			runtime, temporary := privateDir(t), t.TempDir()
			previous := syscall.Umask(mask)
			t.Cleanup(func() { syscall.Umask(previous) })

			for location, env := range map[string]Environment{
				"runtime":   {RuntimeDir: runtime, TempDir: temporary},
				"temporary": {TempDir: temporary},
			} {
				directory := newRuntimeDir(t, env)
				if got := mode(t, directory.Path()); got != 0o700 {
					t.Errorf("%s: mode of the runtime directory: got %04o, want 0700", location, got)
				}
				file, err := directory.WriteFile("ssh_config", []byte("Host *\n"))
				if err != nil {
					t.Fatalf("%s: WriteFile: got the error %v, want none", location, err)
				}
				if got := mode(t, file); got != 0o600 {
					t.Errorf("%s: mode of the file: got %04o, want 0600", location, got)
				}
			}
			if got := mode(t, filepath.Join(runtime, "starshift")); got != 0o700 {
				t.Errorf("mode of the folder of starshift: got %04o, want 0700", got)
			}
		})
	}
}

// Spec: SEC-026
func TestNewRuntimeDir_FolderNotPrivate(t *testing.T) {
	tests := []struct {
		name string
		// prepare creates $XDG_RUNTIME_DIR/starshift in the given state.
		prepare func(t *testing.T, folder string)
		mode    string
	}{
		{
			name: "access_for_group_and_others",
			prepare: func(t *testing.T, folder string) {
				t.Helper()
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
				if err := os.Chmod(folder, 0o755); err != nil { //nolint:gosec // The test needs a folder that grants access to others.
					t.Fatalf("setting the mode: %v", err)
				}
			},
			mode: "0755",
		},
		{
			name: "access_for_the_group",
			prepare: func(t *testing.T, folder string) {
				t.Helper()
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
				if err := os.Chmod(folder, 0o710); err != nil { //nolint:gosec // The test needs a folder that grants access to the group.
					t.Fatalf("setting the mode: %v", err)
				}
			},
			mode: "0710",
		},
		{
			name: "a_file",
			prepare: func(t *testing.T, folder string) {
				t.Helper()
				if err := os.WriteFile(folder, nil, 0o600); err != nil {
					t.Fatalf("writing the file: %v", err)
				}
			},
		},
		{
			name: "a_link_to_a_private_folder",
			prepare: func(t *testing.T, folder string) {
				t.Helper()
				if err := os.Symlink(t.TempDir(), folder); err != nil {
					t.Fatalf("creating the link: %v", err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// The message names the folder in full only below 120 bytes.
			runtime := shortPrivateDir(t)
			folder := filepath.Join(runtime, "starshift")
			test.prepare(t, folder)

			directory, err := NewRuntimeDir(isolated(t, Environment{RuntimeDir: runtime, TempDir: t.TempDir()}))
			if directory != nil {
				t.Errorf("NewRuntimeDir: got the directory %s, want none", directory.Path())
			}
			e := structured(t, err)
			if e.Class != exit.Refused {
				t.Errorf("class: got %d, want %d", e.Class, exit.Refused)
			}
			if !strings.Contains(e.Message, folder) || !strings.Contains(e.Message, "0700") {
				t.Errorf("message: got %q, want the folder %s and the expected mode 0700", e.Message, folder)
			}
			if !strings.Contains(e.Cause, test.mode) {
				t.Errorf("cause: got %q, want the mode found, %s", e.Cause, test.mode)
			}
			entries, err := os.ReadDir(runtime)
			if err != nil {
				t.Fatalf("listing the folder: %v", err)
			}
			if len(entries) != 1 {
				t.Errorf("content of XDG_RUNTIME_DIR: got %d entries, want the one that existed", len(entries))
			}
		})
	}
}

// Spec: HST-011, SEC-026
func TestRuntimeDir_WriteFile(t *testing.T) {
	directory := newRuntimeDir(t, Environment{RuntimeDir: privateDir(t), TempDir: t.TempDir()})
	path, err := directory.WriteFile("ssh_config", []byte("Host *\n"))
	if err != nil {
		t.Fatalf("WriteFile: got the error %v, want none", err)
	}
	if want := filepath.Join(directory.Path(), "ssh_config"); path != want {
		t.Errorf("path: got %s, want %s", path, want)
	}
	if got := content(t, path); got != "Host *\n" {
		t.Errorf("content: got %q, want the written text", got)
	}

	refusals := []struct {
		name string
		file string
	}{
		{name: "existing_file", file: "ssh_config"},
		{name: "empty_name", file: ""},
		{name: "the_directory", file: "."},
		{name: "parent_directory", file: "../escape"},
		{name: "absolute_path", file: filepath.Join(t.TempDir(), "escape")},
		{name: "subfolder", file: "sub/file"},
	}
	for _, test := range refusals {
		t.Run(test.name, func(t *testing.T) {
			if got, err := directory.WriteFile(test.file, []byte("x")); err == nil {
				t.Errorf("WriteFile(%q): got %s and no error, want an error", test.file, got)
			}
		})
	}
	if got := content(t, path); got != "Host *\n" {
		t.Errorf("content after the refused writes: got %q, want the first text", got)
	}
	if exists(t, filepath.Join(filepath.Dir(directory.Path()), "escape")) {
		t.Error("a file was written outside the runtime directory")
	}
}

// Spec: HST-011, SEC-026
func TestRuntimeDir_Remove(t *testing.T) {
	for name, env := range map[string]Environment{
		"runtime":   {RuntimeDir: privateDir(t), TempDir: t.TempDir()},
		"temporary": {TempDir: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			directory, err := NewRuntimeDir(isolated(t, env))
			if err != nil {
				t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
			}
			if _, err := directory.WriteFile("ssh_config", []byte("Host *\n")); err != nil {
				t.Fatalf("WriteFile: got the error %v, want none", err)
			}
			// A control socket and a folder stand for what later steps
			// of an invocation leave.
			if err := os.Mkdir(filepath.Join(directory.Path(), "folder"), 0o700); err != nil {
				t.Fatalf("creating a folder: %v", err)
			}
			if err := os.WriteFile(filepath.Join(directory.Path(), "folder", "file"), nil, 0o600); err != nil {
				t.Fatalf("writing a file: %v", err)
			}
			other := newRuntimeDir(t, env)

			if err := directory.Remove(); err != nil {
				t.Fatalf("Remove: got the error %v, want none", err)
			}
			if exists(t, directory.Path()) {
				t.Errorf("after Remove: %s exists, want it removed", directory.Path())
			}
			if !exists(t, other.Path()) {
				t.Errorf("after Remove: the directory of another invocation, %s, is gone", other.Path())
			}
			if err := directory.Remove(); err != nil {
				t.Errorf("second Remove: got the error %v, want none", err)
			}
		})
	}
}

// Spec: SEC-026
func TestNewRuntimeDir_UnpredictableName(t *testing.T) {
	env := Environment{RuntimeDir: privateDir(t), TempDir: t.TempDir()}
	seen := map[string]bool{}
	for range 16 {
		name := filepath.Base(newRuntimeDir(t, env).Path())
		if seen[name] {
			t.Fatalf("name %q was used twice", name)
		}
		seen[name] = true
	}
}

// abandon ends the use of a runtime directory as the end of its process
// does: the lock is given up, and the directory stays.
func abandon(t *testing.T, directory *RuntimeDir) {
	t.Helper()
	if err := errors.Join(directory.root.Close(), directory.parent.Close(), directory.lock.Close()); err != nil {
		t.Fatalf("giving up the runtime directory: %v", err)
	}
	directory.lock = nil
}

// Spec: SEC-026
func TestRemoveStaleRuntimeDirs(t *testing.T) {
	for name, env := range map[string]Environment{
		"runtime":   {RuntimeDir: privateDir(t), TempDir: t.TempDir()},
		"temporary": {TempDir: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			live := newRuntimeDir(t, env)
			if _, err := live.WriteFile("ssh_config", []byte("Host *\n")); err != nil {
				t.Fatalf("WriteFile: got the error %v, want none", err)
			}

			stale, err := NewRuntimeDir(isolated(t, env))
			if err != nil {
				t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
			}
			if _, err := stale.WriteFile("ssh_config", []byte("Host *\n")); err != nil {
				t.Fatalf("WriteFile: got the error %v, want none", err)
			}
			abandon(t, stale)

			// What does not have the name of a runtime directory, or is
			// no directory, belongs to someone else.
			folder := filepath.Dir(live.Path())
			unrelated := filepath.Join(folder, "starshift-notes")
			if err := os.Mkdir(unrelated, 0o700); err != nil {
				t.Fatalf("creating a folder: %v", err)
			}
			base := filepath.Base(live.Path())
			prefix := base[:len(base)-randomNameLength]
			file := filepath.Join(folder, prefix+strings.Repeat("A", randomNameLength))
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatalf("writing a file: %v", err)
			}
			target := t.TempDir()
			link := filepath.Join(folder, prefix+strings.Repeat("B", randomNameLength))
			if err := os.Symlink(target, link); err != nil {
				t.Fatalf("creating a link: %v", err)
			}

			var seen [][]string
			leftover := func(stale Stale) error {
				seen = append(seen, stale.Entries)
				return nil
			}
			if err := RemoveStaleRuntimeDirs(isolated(t, env), leftover); err != nil {
				t.Fatalf("RemoveStaleRuntimeDirs: got the error %v, want none", err)
			}
			if want := [][]string{{"ssh_config"}}; !reflect.DeepEqual(seen, want) {
				t.Errorf("entries given to the leftover: got %q, want %q: those of the stale directory alone", seen, want)
			}
			if exists(t, stale.Path()) {
				t.Errorf("the directory of an ended invocation, %s, exists, want it removed", stale.Path())
			}
			for what, path := range map[string]string{
				"the directory of a running invocation": live.Path(),
				"its file":                              filepath.Join(live.Path(), "ssh_config"),
				"a folder with another name":            unrelated,
				"a file with the name of a directory":   file,
				"a link with the name of a directory":   link,
				"the target of the link":                target,
			} {
				if !exists(t, path) {
					t.Errorf("%s, %s, is gone, want it kept", what, path)
				}
			}

			// The running invocation still uses its directory.
			if _, err := live.WriteFile("second", nil); err != nil {
				t.Errorf("WriteFile after the removal of stale directories: got the error %v, want none", err)
			}
		})
	}

	t.Run("nothing_to_remove", func(t *testing.T) {
		if err := RemoveStaleRuntimeDirs(isolated(t, Environment{RuntimeDir: privateDir(t), TempDir: t.TempDir()}), nil); err != nil {
			t.Errorf("RemoveStaleRuntimeDirs: got the error %v, want none", err)
		}
	})
}

// A stale directory whose leftover fails stays, and the error is
// returned; a later call whose leftover succeeds removes it. Without a
// leftover every stale directory is removed.
//
// Spec: SEC-026, IMG-037
func TestRemoveStaleRuntimeDirs_Leftover(t *testing.T) {
	env := Environment{RuntimeDir: privateDir(t), TempDir: t.TempDir()}
	stale, err := NewRuntimeDir(isolated(t, env))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	if _, err := stale.WriteFile("transfer-1", nil); err != nil {
		t.Fatalf("WriteFile: got the error %v, want none", err)
	}
	abandon(t, stale)
	refusal := errors.New("the local registry was not removed")
	refuse := func(Stale) error { return refusal }
	if err := RemoveStaleRuntimeDirs(isolated(t, env), refuse); !errors.Is(err, refusal) {
		t.Errorf("RemoveStaleRuntimeDirs with a leftover that fails: got the error %v, want the error of the leftover", err)
	}
	if !exists(t, filepath.Join(stale.Path(), "transfer-1")) {
		t.Errorf("the stale directory after a leftover that failed: got it removed, want it kept with its entries")
	}
	if err := RemoveStaleRuntimeDirs(isolated(t, env), func(Stale) error { return nil }); err != nil {
		t.Errorf("RemoveStaleRuntimeDirs with a leftover that succeeds: got the error %v, want none", err)
	}
	if exists(t, stale.Path()) {
		t.Errorf("the stale directory after a leftover that succeeded: got it kept, want it removed")
	}
	again, err := NewRuntimeDir(isolated(t, env))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	abandon(t, again)
	if err := RemoveStaleRuntimeDirs(isolated(t, env), nil); err != nil || exists(t, again.Path()) {
		t.Errorf("RemoveStaleRuntimeDirs without a leftover: got the error %v and the directory kept %t, want it removed", err, exists(t, again.Path()))
	}
}

// A runtime directory that an invocation abandons keeps the entries that
// the function accepts, with their content, and loses every other one; a
// later invocation finds it stale and reads the kept entries. A directory
// without a kept entry is removed, and a second call does nothing.
//
// Spec: SEC-026, IMG-037
func TestRuntimeDir_Abandon(t *testing.T) {
	env := Environment{RuntimeDir: privateDir(t), TempDir: t.TempDir()}
	marked := func(name string) bool { return strings.HasPrefix(name, "transfer-") }

	directory, err := NewRuntimeDir(isolated(t, env))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	for name, content := range map[string]string{"transfer-1": "noted\n", "ssh_config": "Host *\n"} {
		if _, err := directory.WriteFile(name, []byte(content)); err != nil {
			t.Fatalf("WriteFile: got the error %v, want none", err)
		}
	}
	if err := directory.root.Mkdir("docker-abc", 0o700); err != nil {
		t.Fatalf("Mkdir: got the error %v, want none", err)
	}
	if _, err := directory.WriteFile("docker-abc/config.json", nil); err == nil {
		t.Fatalf("WriteFile of a path: got no error, want one")
	}
	if err := directory.Abandon(marked); err != nil {
		t.Fatalf("Abandon: got the error %v, want none", err)
	}
	if err := directory.Abandon(marked); err != nil {
		t.Errorf("a second Abandon: got the error %v, want none", err)
	}
	if err := directory.Remove(); err != nil {
		t.Errorf("Remove after Abandon: got the error %v, want none", err)
	}
	entries, err := os.ReadDir(directory.Path())
	if err != nil || len(entries) != 1 || entries[0].Name() != "transfer-1" {
		t.Fatalf("the abandoned directory: got %v and the error %v, want the marker alone", entries, err)
	}
	var content []byte
	err = RemoveStaleRuntimeDirs(isolated(t, env), func(stale Stale) error {
		var readErr error
		content, readErr = stale.ReadFile("transfer-1", 1<<10)
		return readErr
	})
	if err != nil || string(content) != "noted\n" {
		t.Errorf("the kept marker read by a later invocation: got %q and the error %v, want its content", content, err)
	}
	if exists(t, directory.Path()) {
		t.Errorf("the abandoned directory after the later invocation: got it kept, want it removed")
	}

	unmarked, err := NewRuntimeDir(isolated(t, env))
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	if _, err := unmarked.WriteFile("ssh_config", nil); err != nil {
		t.Fatalf("WriteFile: got the error %v, want none", err)
	}
	if err := unmarked.Abandon(marked); err != nil || exists(t, unmarked.Path()) {
		t.Errorf("Abandon without a kept entry: got the error %v and the directory kept %t, want it removed", err, exists(t, unmarked.Path()))
	}
}

// openFolder returns a new folder of the test with one directory in it.
func openFolder(t *testing.T, name string) (*os.Root, string) {
	t.Helper()
	folder := t.TempDir()
	parent, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatalf("opening the folder: %v", err)
	}
	t.Cleanup(func() {
		if err := parent.Close(); err != nil {
			t.Errorf("closing the folder: %v", err)
		}
	})
	if err := parent.Mkdir(name, 0o700); err != nil {
		t.Fatalf("creating the directory: %v", err)
	}
	return parent, folder
}

// openDirectory opens a directory of the folder until the test ends.
func openDirectory(t *testing.T, parent *os.Root, name string) *os.File {
	t.Helper()
	directory, err := parent.Open(name)
	if err != nil {
		t.Fatalf("opening the directory: %v", err)
	}
	t.Cleanup(func() {
		if err := directory.Close(); err != nil {
			t.Errorf("closing the directory: %v", err)
		}
	})
	return directory
}

// Spec: SEC-026
func TestClaim_DirectoryTaken(t *testing.T) {
	const name = "directory"
	tests := []struct {
		name string
		// take does to the new directory what an invocation that removes
		// stale directories can do before the creator holds the lock.
		take func(t *testing.T, parent *os.Root)
	}{
		{
			name: "removed",
			take: func(t *testing.T, parent *os.Root) {
				t.Helper()
				if err := parent.RemoveAll(name); err != nil {
					t.Fatalf("removing the directory: %v", err)
				}
			},
		},
		{
			name: "locked",
			take: func(t *testing.T, parent *os.Root) {
				t.Helper()
				other := openDirectory(t, parent, name)
				if free, err := lockExclusive(other); err != nil || !free {
					t.Fatalf("locking the directory: got %t and the error %v, want the lock", free, err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parent, folder := openFolder(t, name)
			test.take(t, parent)
			directory, claimed, err := claim(parent, folder, name)
			if directory != nil || claimed || err != nil {
				t.Errorf("claim: got %v, %t and the error %v, want no directory, false and no error", directory, claimed, err)
			}
		})
	}

	t.Run("replaced_after_it_was_opened", func(t *testing.T) {
		parent, _ := openFolder(t, name)
		held := openDirectory(t, parent, name)
		if same, err := sameDirectory(parent, name, held); err != nil || !same {
			t.Fatalf("sameDirectory: got %t and the error %v, want true for the directory that was opened", same, err)
		}
		if err := parent.Rename(name, "moved"); err != nil {
			t.Fatalf("moving the directory: %v", err)
		}
		if same, err := sameDirectory(parent, name, held); err != nil || same {
			t.Errorf("sameDirectory: got %t and the error %v, want false for a name that is gone", same, err)
		}
		if err := parent.Mkdir(name, 0o700); err != nil {
			t.Fatalf("creating another directory: %v", err)
		}
		if same, err := sameDirectory(parent, name, held); err != nil || same {
			t.Errorf("sameDirectory: got %t and the error %v, want false for another directory with the name", same, err)
		}
	})
}

func TestIsRuntimeName(t *testing.T) {
	random := strings.Repeat("A", 20) + "234567"
	tests := []struct {
		name   string
		text   string
		prefix string
		want   bool
	}{
		{name: "random_part", text: random, want: true},
		{name: "with_prefix", text: "starshift-" + random, prefix: "starshift-", want: true},
		{name: "prefix_missing", text: random, prefix: "starshift-"},
		{name: "too_short", text: random[1:]},
		{name: "too_long", text: random + "A"},
		{name: "lower_case", text: strings.ToLower(random)},
		{name: "digit_outside_the_alphabet", text: strings.Repeat("A", 25) + "1"},
		{name: "empty", text: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isRuntimeName(test.text, test.prefix); got != test.want {
				t.Errorf("isRuntimeName(%q, %q): got %t, want %t", test.text, test.prefix, got, test.want)
			}
		})
	}
}
