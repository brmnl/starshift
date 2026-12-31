package transport

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Engine identities in the two forms that a Docker Engine reports: a
// UUID, and the older form of twelve groups separated by colons.
const (
	engineIdentityA = "5c1e0a3e-58f3-4c1b-9b7e-0d7c2f1a4b10"
	engineIdentityB = "ABCD:EFGH:IJKL:MNOP:QRST:UVWX:YZ23:4567:ABCD:EFGH:IJKL:MNOP"
	engineIdentityC = "9f2b7c44-0a1d-4e55-8c3a-6b1f0e2d7a91"
)

// newEngines returns the record of engine identities of a project in a
// new folder of the test, and the project root.
func newEngines(t *testing.T) (*ProjectEngines, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatalf("creating the project root: %v", err)
	}
	engines, err := NewProjectEngines(root)
	if err != nil {
		t.Fatalf("NewProjectEngines: got the error %v, want none", err)
	}
	return engines, root
}

// writeEnginesFile writes the record of engine identities of a project
// root.
func writeEnginesFile(t *testing.T, root, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, projectFolder), 0o750); err != nil {
		t.Fatalf("creating the folder of the project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, projectFolder, enginesName), []byte(content), 0o600); err != nil {
		t.Fatalf("writing the record of engine identities: %v", err)
	}
}

// readEnginesFile returns the content of the record of engine identities,
// and false when the file does not exist.
func readEnginesFile(t *testing.T, root string) (string, bool) {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(root), enginesPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatalf("reading the record of engine identities: %v", err)
	}
	return string(content), true
}

// holdTrustLock takes the lock of the project as another invocation does
// and returns the function that gives it up.
func holdTrustLock(t *testing.T, root string) func() {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, projectFolder), 0o750); err != nil {
		t.Fatalf("creating the folder of the project: %v", err)
	}
	lock, err := os.OpenFile(filepath.Join(root, projectFolder, projectTrustLock), os.O_RDONLY|os.O_CREATE, 0o600) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		t.Fatalf("opening the lock file: %v", err)
	}
	if free, err := lockExclusive(lock); err != nil || !free {
		t.Fatalf("taking the lock: got %t and the error %v, want the lock", free, err)
	}
	return func() {
		if err := lock.Close(); err != nil {
			t.Errorf("closing the lock file: %v", err)
		}
	}
}

func TestNewProjectEngines(t *testing.T) {
	tests := []struct {
		name  string
		root  string
		valid bool
	}{
		{name: "absolute", root: "/srv/project", valid: true},
		{name: "with_a_space", root: "/srv/my project", valid: true},
		{name: "relative", root: "project"},
		{name: "empty", root: ""},
		{name: "with_a_line_feed", root: "/srv/pro\nject"},
		{name: "with_invalid_utf8", root: "/srv/pro\xffject"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engines, err := NewProjectEngines(test.root)
			if (err == nil) != test.valid {
				t.Fatalf("NewProjectEngines: got the error %v, want valid %t", err, test.valid)
			}
			if test.valid && engines.File() != test.root+"/.starshift/engines" {
				t.Errorf("File: got %s, want %s/.starshift/engines", engines.File(), test.root)
			}
		})
	}
}

// The record is text with one line per server of an environment: the
// environment, the server name and the engine identity. A record is keyed
// by environment and server name. Comments and lines that are no record
// record nothing.
//
// Spec: HST-034
func TestProjectEngines_Identities(t *testing.T) {
	tests := []struct {
		name string
		// content is the content of the file; absent says that the project
		// has no file.
		content     string
		absent      bool
		environment string
		want        map[string]string
	}{
		{
			name:        "no_file",
			absent:      true,
			environment: "production",
			want:        map[string]string{},
		},
		{
			name:        "empty_file",
			environment: "production",
			want:        map[string]string{},
		},
		{
			name:        "one_line_per_server",
			content:     "production web1 " + engineIdentityA + "\nproduction web2 " + engineIdentityB + "\n",
			environment: "production",
			want:        map[string]string{"web1": engineIdentityA, "web2": engineIdentityB},
		},
		{
			name:        "last_line_without_a_line_break",
			content:     "production web1 " + engineIdentityA,
			environment: "production",
			want:        map[string]string{"web1": engineIdentityA},
		},
		{
			name: "comments_and_lines_that_are_no_record",
			content: "# engines of the project\n" +
				"\n" +
				"#production web9 " + engineIdentityC + "\n" +
				"production web1 " + engineIdentityA + "\n" +
				"production web2\n" +
				"production web3 " + engineIdentityB + " fourth\n" +
				"Production web4 " + engineIdentityB + "\n" +
				"production web_5 " + engineIdentityB + "\n" +
				"production web6 not/an/identity\n" +
				"production web7 " + strings.Repeat("a", 129) + "\n",
			environment: "production",
			want:        map[string]string{"web1": engineIdentityA},
		},
		{
			name: "two_environments_with_one_server_name",
			content: "production web1 " + engineIdentityA + "\n" +
				"staging web1 " + engineIdentityB + "\n",
			environment: "staging",
			want:        map[string]string{"web1": engineIdentityB},
		},
		{
			name:        "environment_without_a_record",
			content:     "production web1 " + engineIdentityA + "\n",
			environment: "staging",
			want:        map[string]string{},
		},
		{
			name: "first_line_of_a_server_is_its_record",
			content: "production web1 " + engineIdentityA + "\n" +
				"production web1 " + engineIdentityB + "\n",
			environment: "production",
			want:        map[string]string{"web1": engineIdentityA},
		},
		{
			name: "tabs_spaces_and_carriage_returns",
			content: "production\tweb1  " + engineIdentityA + "\r\n" +
				" production web2 " + engineIdentityB + " \r\n",
			environment: "production",
			want:        map[string]string{"web1": engineIdentityA, "web2": engineIdentityB},
		},
		{
			name:        "longest_names_and_identity",
			content:     strings.Repeat("e", 32) + " " + strings.Repeat("s", 63) + " " + strings.Repeat("i", 128) + "\n",
			environment: strings.Repeat("e", 32),
			want:        map[string]string{strings.Repeat("s", 63): strings.Repeat("i", 128)},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engines, root := newEngines(t)
			if !test.absent {
				writeEnginesFile(t, root, test.content)
			}
			got, err := engines.Identities(test.environment)
			if err != nil {
				t.Fatalf("Identities(%q): got the error %v, want none", test.environment, err)
			}
			if got == nil || !maps.Equal(got, test.want) {
				t.Errorf("Identities(%q): got %v, want %v", test.environment, got, test.want)
			}
			// Reading writes and creates nothing.
			after, exists := readEnginesFile(t, root)
			if exists == test.absent || after != test.content {
				t.Errorf("file after Identities: got %q, existing %t, want it as before", after, exists)
			}
			if test.absent && len(entries(t, root)) != 0 {
				t.Errorf("folder of the project: got %v, want nothing created", entries(t, root))
			}
		})
	}

	t.Run("environment_that_is_no_name", func(t *testing.T) {
		engines, root := newEngines(t)
		writeEnginesFile(t, root, "production web1 "+engineIdentityA+"\n")
		for _, environment := range []string{"", "Production", "production web1", "#production", strings.Repeat("e", 33)} {
			if got, err := engines.Identities(environment); err == nil || got != nil {
				t.Errorf("Identities(%q): got %v and the error %v, want an error", environment, got, err)
			}
		}
	})
}

// Spec: HST-034, HST-023
func TestProjectEngines_Record(t *testing.T) {
	ctx := context.Background()

	t.Run("folder_and_files_are_created", func(t *testing.T) {
		engines, root := newEngines(t)
		recorded, err := engines.Record(ctx, "production", map[string]string{"web2": engineIdentityB, "web1": engineIdentityA})
		if err != nil || !slices.Equal(recorded, []string{"web1", "web2"}) {
			t.Fatalf("Record: got %v and the error %v, want web1 and web2 recorded", recorded, err)
		}
		// One line per server: the environment, the server name and the
		// identity, separated by single spaces.
		want := "production web1 " + engineIdentityA + "\n" + "production web2 " + engineIdentityB + "\n"
		if got, _ := readEnginesFile(t, root); got != want {
			t.Errorf("file: got\n%s\nwant\n%s", got, want)
		}
		if got := strings.Join(entries(t, root), " "); got != "engines trust.lock" {
			t.Errorf("folder of the project: got %q, want the record and the lock file only", got)
		}
		lock, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil || lock.Size() != 0 || !lock.Mode().IsRegular() {
			t.Errorf("lock file: got %v and the error %v, want an empty regular file", lock, err)
		}
		// The files hold public data: the owner can write them, and no
		// more than the file mode creation mask of the process allows.
		for _, name := range []string{projectFolder, enginesPath, projectFolder + "/" + projectTrustLock} {
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			limit := projectFileMode
			if info.IsDir() {
				limit = projectDirMode
			}
			if mode := info.Mode().Perm(); mode&0o600 != 0o600 || mode&^limit != 0 {
				t.Errorf("mode of %s: got %04o, want access for the owner and at most %04o", name, mode, limit)
			}
		}
		got, err := engines.Identities("production")
		if want := map[string]string{"web1": engineIdentityA, "web2": engineIdentityB}; err != nil || !maps.Equal(got, want) {
			t.Errorf("Identities: got %v and the error %v, want %v", got, err, want)
		}
	})

	t.Run("comments_and_other_lines_are_kept", func(t *testing.T) {
		engines, root := newEngines(t)
		// The last line has no line break.
		before := "# engines of the project\n" +
			"\n" +
			"staging web1 " + engineIdentityB + "\n" +
			"a line that is no record\r\n" +
			"\t# an indented line"
		writeEnginesFile(t, root, before)
		recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA})
		if err != nil || !slices.Equal(recorded, []string{"web1"}) {
			t.Fatalf("Record: got %v and the error %v, want web1 recorded", recorded, err)
		}
		want := before + "\n" + "production web1 " + engineIdentityA + "\n"
		if got, _ := readEnginesFile(t, root); got != want {
			t.Errorf("file: got\n%q\nwant every line that it held and the new line,\n%q", got, want)
		}
	})

	t.Run("second_record_changes_no_file", func(t *testing.T) {
		engines, root := newEngines(t)
		// The file has no line break at its end.
		before := "# engines\nproduction web1 " + engineIdentityA
		writeEnginesFile(t, root, before)
		file := filepath.Join(root, projectFolder, enginesName)
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(file, old, old); err != nil {
			t.Fatalf("setting the time of the file: %v", err)
		}
		recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA})
		if err != nil || len(recorded) != 0 {
			t.Fatalf("Record of a recorded identity: got %v and the error %v, want no server recorded", recorded, err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatalf("file: %v", err)
		}
		if got, _ := readEnginesFile(t, root); got != before || !info.ModTime().Equal(old) {
			t.Errorf("file: got %q, changed at %s, want it byte for byte unchanged and not written", got, info.ModTime())
		}
	})

	t.Run("recorded_server_is_left_as_it_is", func(t *testing.T) {
		engines, root := newEngines(t)
		before := "production web1 " + engineIdentityA + "\n"
		writeEnginesFile(t, root, before)
		// The engine of web1 reports another identity, and web2 is new.
		recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityB, "web2": engineIdentityC})
		if err != nil || !slices.Equal(recorded, []string{"web2"}) {
			t.Fatalf("Record: got %v and the error %v, want web2 recorded only", recorded, err)
		}
		want := before + "production web2 " + engineIdentityC + "\n"
		if got, _ := readEnginesFile(t, root); got != want {
			t.Errorf("file: got %q, want the record of web1 as before and the one of web2, %q", got, want)
		}
	})

	t.Run("two_environments_with_one_server_name", func(t *testing.T) {
		engines, root := newEngines(t)
		for _, record := range []struct{ environment, identity string }{{"production", engineIdentityA}, {"staging", engineIdentityB}} {
			recorded, err := engines.Record(ctx, record.environment, map[string]string{"web1": record.identity})
			if err != nil || !slices.Equal(recorded, []string{"web1"}) {
				t.Fatalf("Record in %s: got %v and the error %v, want web1 recorded", record.environment, recorded, err)
			}
		}
		want := "production web1 " + engineIdentityA + "\n" + "staging web1 " + engineIdentityB + "\n"
		if got, _ := readEnginesFile(t, root); got != want {
			t.Errorf("file: got %q, want one line for each environment, %q", got, want)
		}
		for environment, identity := range map[string]string{"production": engineIdentityA, "staging": engineIdentityB} {
			got, err := engines.Identities(environment)
			if err != nil || !maps.Equal(got, map[string]string{"web1": identity}) {
				t.Errorf("Identities(%q): got %v and the error %v, want web1 with %s", environment, got, err, identity)
			}
		}
	})

	t.Run("mode_of_an_existing_file_is_kept", func(t *testing.T) {
		engines, root := newEngines(t)
		// The file exists with a mode that is not the one of a new file.
		writeEnginesFile(t, root, "")
		if _, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA}); err != nil {
			t.Fatalf("Record: got the error %v, want none", err)
		}
		info, err := os.Stat(filepath.Join(root, projectFolder, enginesName))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode of the file: got %v and the error %v, want 0600 as before", info, err)
		}
	})

	t.Run("no_server_creates_nothing", func(t *testing.T) {
		engines, root := newEngines(t)
		for _, identities := range []map[string]string{nil, {}} {
			if recorded, err := engines.Record(ctx, "production", identities); err != nil || len(recorded) != 0 {
				t.Errorf("Record without a server: got %v and the error %v, want nothing recorded", recorded, err)
			}
		}
		if names := entries(t, root); len(names) != 0 {
			t.Errorf("folder of the project: got %v, want nothing created", names)
		}
	})

	t.Run("values_that_are_refused", func(t *testing.T) {
		engines, root := newEngines(t)
		tests := []struct {
			name        string
			environment string
			server      string
			identity    string
		}{
			{name: "empty_environment", environment: "", server: "web1", identity: engineIdentityA},
			{name: "environment_with_a_capital", environment: "Production", server: "web1", identity: engineIdentityA},
			{name: "environment_that_begins_a_comment", environment: "#production", server: "web1", identity: engineIdentityA},
			{name: "environment_of_33_characters", environment: strings.Repeat("e", 33), server: "web1", identity: engineIdentityA},
			{name: "empty_server", environment: "production", server: "", identity: engineIdentityA},
			{name: "server_with_a_space", environment: "production", server: "web 1", identity: engineIdentityA},
			{name: "server_with_a_line_feed", environment: "production", server: "web1\nproduction web2", identity: engineIdentityA},
			{name: "server_of_64_characters", environment: "production", server: strings.Repeat("s", 64), identity: engineIdentityA},
			{name: "empty_identity", environment: "production", server: "web1", identity: ""},
			{name: "identity_with_a_space", environment: "production", server: "web1", identity: "abc def"},
			{name: "identity_with_a_line_feed", environment: "production", server: "web1", identity: engineIdentityA + "\nproduction web2 " + engineIdentityB},
			{name: "identity_with_a_slash", environment: "production", server: "web1", identity: "abc/def"},
			{name: "identity_of_129_characters", environment: "production", server: "web1", identity: strings.Repeat("a", 129)},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				// A second server with valid values is not recorded either.
				identities := map[string]string{test.server: test.identity, "web0": engineIdentityC}
				if recorded, err := engines.Record(ctx, test.environment, identities); err == nil || recorded != nil {
					t.Errorf("Record: got %v and the error %v, want an error and nothing recorded", recorded, err)
				}
				if changed, err := engines.Replace(ctx, test.environment, test.server, test.identity); err == nil || changed {
					t.Errorf("Replace: got changed %t and the error %v, want an error and no change", changed, err)
				}
				if names := entries(t, root); len(names) != 0 {
					t.Errorf("folder of the project: got %v, want nothing created", names)
				}
			})
		}
	})
}

// Spec: HST-034, HST-023
func TestProjectEngines_Replace(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		before  string
		absent  bool
		want    string
		changed bool
	}{
		{
			name:    "no_file",
			absent:  true,
			want:    "production web1 " + engineIdentityC + "\n",
			changed: true,
		},
		{
			name: "record_is_replaced_in_its_place",
			before: "# engines of the project\n" +
				"production web0 " + engineIdentityB + "\n" +
				"production web1 " + engineIdentityA + "\n" +
				"\n" +
				"a line that is no record\n" +
				"production web2 " + engineIdentityB + "\n",
			want: "# engines of the project\n" +
				"production web0 " + engineIdentityB + "\n" +
				"production web1 " + engineIdentityC + "\n" +
				"\n" +
				"a line that is no record\n" +
				"production web2 " + engineIdentityB + "\n",
			changed: true,
		},
		{
			name:    "server_without_a_record_is_appended",
			before:  "# engines\nproduction web2 " + engineIdentityA,
			want:    "# engines\nproduction web2 " + engineIdentityA + "\nproduction web1 " + engineIdentityC + "\n",
			changed: true,
		},
		{
			name: "record_of_another_environment_stays",
			before: "staging web1 " + engineIdentityA + "\n" +
				"production web1 " + engineIdentityB + "\n",
			want: "staging web1 " + engineIdentityA + "\n" +
				"production web1 " + engineIdentityC + "\n",
			changed: true,
		},
		{
			name:   "equal_identity_changes_nothing",
			before: "production web1 " + engineIdentityC,
			want:   "production web1 " + engineIdentityC,
		},
		{
			name: "later_lines_of_the_server_are_removed",
			before: "production web1 " + engineIdentityA + "\n" +
				"# between\n" +
				"production web1 " + engineIdentityB + "\n" +
				"production\tweb1\t" + engineIdentityC + "\r\n",
			want: "production web1 " + engineIdentityC + "\n" +
				"# between\n",
			changed: true,
		},
		{
			name: "later_line_is_removed_beside_an_equal_record",
			before: "production web1 " + engineIdentityC + "\n" +
				"production web1 " + engineIdentityA + "\n",
			want:    "production web1 " + engineIdentityC + "\n",
			changed: true,
		},
		{
			name:    "commented_record_is_no_record",
			before:  "#production web1 " + engineIdentityA + "\n",
			want:    "#production web1 " + engineIdentityA + "\n" + "production web1 " + engineIdentityC + "\n",
			changed: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engines, root := newEngines(t)
			if !test.absent {
				writeEnginesFile(t, root, test.before)
			}
			changed, err := engines.Replace(ctx, "production", "web1", engineIdentityC)
			if err != nil || changed != test.changed {
				t.Fatalf("Replace: got changed %t and the error %v, want changed %t", changed, err, test.changed)
			}
			got, _ := readEnginesFile(t, root)
			if got != test.want {
				t.Errorf("file: got\n%q\nwant\n%q", got, test.want)
			}
			identities, err := engines.Identities("production")
			if err != nil || identities["web1"] != engineIdentityC {
				t.Errorf("Identities: got %v and the error %v, want web1 with %s", identities, err, engineIdentityC)
			}
			// The same identity again changes nothing.
			if changed, err := engines.Replace(ctx, "production", "web1", engineIdentityC); err != nil || changed {
				t.Errorf("second Replace: got changed %t and the error %v, want no change", changed, err)
			}
			if again, _ := readEnginesFile(t, root); again != got {
				t.Errorf("file after the second Replace: got %q, want it unchanged", again)
			}
		})
	}
}

// A record that is no regular file, that is reached through a symbolic
// link which leads out of the project, or that is too large is refused,
// by the reader and by the writers.
//
// Spec: HST-034, HST-023
func TestProjectEngines_FileThatIsRefused(t *testing.T) {
	ctx := context.Background()
	outsideContent := "production web1 " + engineIdentityB + "\n"

	tests := []struct {
		name string
		// arrange prepares the project root; outside is a folder that does
		// not belong to the project.
		arrange func(t *testing.T, root, outside string)
		// readable says that the record itself can be read, so that only
		// a change is refused.
		readable bool
	}{
		{
			name: "file_is_a_link_to_a_file_outside",
			arrange: func(t *testing.T, root, outside string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(root, projectFolder), 0o750); err != nil {
					t.Fatalf("creating the folder of the project: %v", err)
				}
				if err := os.Symlink(filepath.Join(outside, enginesName), filepath.Join(root, projectFolder, enginesName)); err != nil {
					t.Fatalf("creating the link: %v", err)
				}
			},
		},
		{
			name: "folder_is_a_link_to_a_folder_outside",
			arrange: func(t *testing.T, root, outside string) {
				t.Helper()
				if err := os.Symlink(outside, filepath.Join(root, projectFolder)); err != nil {
					t.Fatalf("creating the link: %v", err)
				}
			},
		},
		{
			name: "file_is_a_folder",
			arrange: func(t *testing.T, root, _ string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, projectFolder, enginesName), 0o750); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
			},
		},
		{
			name: "file_is_too_large",
			arrange: func(t *testing.T, root, _ string) {
				t.Helper()
				writeEnginesFile(t, root, "production web2 "+engineIdentityB+"\n")
				if err := os.Truncate(filepath.Join(root, projectFolder, enginesName), maxEnginesSize+1); err != nil {
					t.Fatalf("setting the size of the file: %v", err)
				}
			},
		},
		{
			name: "lock_file_is_a_link_to_a_file_outside",
			arrange: func(t *testing.T, root, outside string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(root, projectFolder), 0o750); err != nil {
					t.Fatalf("creating the folder of the project: %v", err)
				}
				if err := os.Symlink(filepath.Join(outside, projectTrustLock), filepath.Join(root, projectFolder, projectTrustLock)); err != nil {
					t.Fatalf("creating the link: %v", err)
				}
			},
			readable: true,
		},
		{
			name: "lock_file_is_a_folder",
			arrange: func(t *testing.T, root, _ string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, projectFolder, projectTrustLock), 0o750); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
			},
			readable: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			engines, root := newEngines(t)
			outside := t.TempDir()
			for _, name := range []string{enginesName, projectTrustLock} {
				if err := os.WriteFile(filepath.Join(outside, name), []byte(outsideContent), 0o600); err != nil {
					t.Fatalf("writing a file outside the project: %v", err)
				}
			}
			test.arrange(t, root, outside)
			before := entries(t, root)

			refused := func(t *testing.T, call string, err error) {
				t.Helper()
				e := structured(t, err)
				if e.Code != exit.TrustFile || e.Class != exit.Refused {
					t.Errorf("%s: got the error %+v, want the code %s and the class %d", call, e, exit.TrustFile, exit.Refused)
				}
				if text := e.Message + " " + e.Next[0].Action; !strings.Contains(text, enginesName) || strings.Contains(text, projectKnownHosts) {
					t.Errorf("%s: got the message %q and the action %q, want them to name the file %s and not %s", call, e.Message, e.Next[0].Action, enginesName, projectKnownHosts)
				}
			}
			identities, err := engines.Identities("production")
			if test.readable {
				if err != nil || len(identities) != 0 {
					t.Errorf("Identities: got %v and the error %v, want no record and no error", identities, err)
				}
			} else {
				if identities != nil {
					t.Errorf("Identities: got %v, want no record", identities)
				}
				refused(t, "Identities", err)
				if e := structured(t, err); !strings.Contains(e.Message, enginesPath) {
					t.Errorf("Identities: got the message %q, want it to name %s", e.Message, enginesPath)
				}
			}
			recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA})
			if recorded != nil {
				t.Errorf("Record: got %v, want nothing recorded", recorded)
			}
			refused(t, "Record", err)
			changed, err := engines.Replace(ctx, "production", "web1", engineIdentityA)
			if changed {
				t.Errorf("Replace: got a change, want none")
			}
			refused(t, "Replace", err)

			// Nothing outside the project was read as a record or written,
			// and nothing was left in the folder of the project. A lock
			// file that was missing is the one file that a refused change
			// creates.
			for _, name := range []string{enginesName, projectTrustLock} {
				content, err := fs.ReadFile(os.DirFS(outside), name)
				if err != nil || string(content) != outsideContent {
					t.Errorf("file %s outside the project: got %q and the error %v, want it unchanged", name, content, err)
				}
			}
			if found, err := os.ReadDir(outside); err != nil || len(found) != 2 {
				t.Errorf("folder outside the project: got %d entries and the error %v, want the 2 files as before", len(found), err)
			}
			after := slices.DeleteFunc(entries(t, root), func(name string) bool {
				return name == projectTrustLock && !slices.Contains(before, projectTrustLock)
			})
			if !slices.Equal(after, before) {
				t.Errorf("folder of the project: got %v, want %v as before, and a lock file at most", after, before)
			}
		})
	}

	t.Run("link_inside_the_project_is_followed", func(t *testing.T) {
		engines, root := newEngines(t)
		if err := os.Mkdir(filepath.Join(root, "trust"), 0o750); err != nil {
			t.Fatalf("creating a folder of the project: %v", err)
		}
		if err := os.Symlink("trust", filepath.Join(root, projectFolder)); err != nil {
			t.Fatalf("creating the link: %v", err)
		}
		if _, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA}); err != nil {
			t.Fatalf("Record: got the error %v, want none", err)
		}
		content, err := fs.ReadFile(os.DirFS(root), "trust/"+enginesName)
		if err != nil || string(content) != "production web1 "+engineIdentityA+"\n" {
			t.Errorf("file in the folder of the project: got %q and the error %v, want the record", content, err)
		}
	})

	t.Run("file_of_the_greatest_size_is_read", func(t *testing.T) {
		engines, root := newEngines(t)
		record := "production web1 " + engineIdentityA + "\n"
		writeEnginesFile(t, root, record+"#"+strings.Repeat("c", maxEnginesSize-len(record)-2)+"\n")
		got, err := engines.Identities("production")
		if err != nil || !maps.Equal(got, map[string]string{"web1": engineIdentityA}) {
			t.Errorf("Identities of a file of %d bytes: got %v and the error %v, want the record of web1", maxEnginesSize, got, err)
		}
	})
}

// Every change is made under the exclusive lock on .starshift/trust.lock.
// A writer that does not obtain it within 30s records nothing.
//
// Spec: HST-034, HST-023
func TestProjectEngines_Lock(t *testing.T) {
	changes := []struct {
		name   string
		change func(ctx context.Context, engines *ProjectEngines) (bool, error)
	}{
		{name: "Record", change: func(ctx context.Context, engines *ProjectEngines) (bool, error) {
			recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA})
			return len(recorded) != 0, err
		}},
		{name: "Replace", change: func(ctx context.Context, engines *ProjectEngines) (bool, error) {
			return engines.Replace(ctx, "production", "web1", engineIdentityA)
		}},
	}
	for _, test := range changes {
		t.Run(test.name, func(t *testing.T) {
			t.Run("not_obtained_within_the_wait", func(t *testing.T) {
				engines, root := newEngines(t)
				var waits []time.Duration
				waiting := engines.WithSleep(func(_ context.Context, wait time.Duration) error {
					waits = append(waits, wait)
					return nil
				})
				if engines.WithSleep(nil) != engines || waiting == engines || waiting.File() != engines.File() {
					t.Fatalf("WithSleep: want the same record without a function, and another record of the same project with one")
				}
				before := "staging web1 " + engineIdentityB + "\n"
				writeEnginesFile(t, root, before)
				defer holdTrustLock(t, root)()
				started := time.Now()
				changed, err := test.change(context.Background(), waiting)
				if changed {
					t.Errorf("%s: got a change, want none", test.name)
				}
				e := structured(t, err)
				if e.Code != exit.TrustLock || e.Class != exit.Refused || !strings.Contains(e.Message, enginesPath) || !strings.Contains(e.Message, "30s") {
					t.Errorf("error: got %+v, want the code %s, the class %d, and the file %s and the wait of 30s in the message", e, exit.TrustLock, exit.Refused, enginesPath)
				}
				// The wait of 30s is made of 300 waits of 100ms, none on the clock.
				if len(waits) != 300 || slices.ContainsFunc(waits, func(wait time.Duration) bool { return wait != 100*time.Millisecond }) {
					t.Errorf("waits: got %d, want 300 of 100ms each", len(waits))
				}
				if elapsed := time.Since(started); elapsed > 10*time.Second {
					t.Errorf("%s: got the refusal after %s, want it without a wait on the clock", test.name, elapsed.Round(time.Millisecond))
				}
				if got, _ := readEnginesFile(t, root); got != before {
					t.Errorf("file: got %q, want it unchanged, %q", got, before)
				}
				if got := strings.Join(entries(t, root), " "); got != "engines trust.lock" {
					t.Errorf("folder of the project: got %q, want the record and the lock file only", got)
				}
			})

			t.Run("obtained_when_the_other_writer_ends", func(t *testing.T) {
				engines, root := newEngines(t)
				release := holdTrustLock(t, root)
				// The other writer ends in the third wait for the lock.
				waits := 0
				waiting := engines.WithSleep(func(context.Context, time.Duration) error {
					if waits++; waits == 3 {
						release()
					}
					return nil
				})
				changed, err := test.change(context.Background(), waiting)
				if err != nil || !changed || waits != 3 {
					t.Fatalf("%s: got changed %t and the error %v after %d waits, want a change after 3 waits", test.name, changed, err, waits)
				}
				if got, _ := readEnginesFile(t, root); got != "production web1 "+engineIdentityA+"\n" {
					t.Errorf("file: got %q, want the record of web1", got)
				}
			})

			t.Run("context_that_ended_begins_no_change", func(t *testing.T) {
				engines, root := newEngines(t)
				reason := errors.New("the invocation was stopped")
				ctx, end := context.WithCancelCause(context.Background())
				end(reason)
				changed, err := test.change(ctx, engines)
				if changed || !errors.Is(err, reason) {
					t.Errorf("%s: got changed %t and the error %v, want no change and the reason of the context", test.name, changed, err)
				}
				if names := entries(t, root); len(names) != 0 {
					t.Errorf("folder of the project: got %v, want nothing created", names)
				}
			})

			t.Run("context_that_ends_in_the_wait_ends_it", func(t *testing.T) {
				engines, root := newEngines(t)
				defer holdTrustLock(t, root)()
				reason := errors.New("the invocation was stopped")
				ctx, end := context.WithCancelCause(context.Background())
				defer end(nil)
				// The signal arrives in the first wait for the lock.
				waiting := engines.WithSleep(func(ctx context.Context, _ time.Duration) error {
					end(reason)
					return ctx.Err()
				})
				changed, err := test.change(ctx, waiting)
				if changed || !errors.Is(err, reason) {
					t.Errorf("%s: got changed %t and the error %v, want no change and the reason of the context", test.name, changed, err)
				}
				if _, exists := readEnginesFile(t, root); exists {
					t.Errorf("file: got a file, want nothing recorded")
				}
			})
		})
	}

	t.Run("lock_of_the_host_keys_is_the_same_lock", func(t *testing.T) {
		engines, root := newEngines(t)
		trust, err := NewProjectTrust(root)
		if err != nil {
			t.Fatalf("NewProjectTrust: got the error %v, want none", err)
		}
		if _, err := trust.Add(context.Background(), "web1.example.com", []HostKey{exampleKey(t, 1)}, "web1"); err != nil {
			t.Fatalf("Add: got the error %v, want none", err)
		}
		before, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil {
			t.Fatalf("lock file: %v", err)
		}
		if _, err := engines.Record(context.Background(), "production", map[string]string{"web1": engineIdentityA}); err != nil {
			t.Fatalf("Record: got the error %v, want none", err)
		}
		// The lock file is never deleted or replaced, and stays empty.
		after, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil || !os.SameFile(before, after) || after.Size() != 0 {
			t.Errorf("lock file: got %v and the error %v, want the same empty file as before", after, err)
		}
		if got := strings.Join(entries(t, root), " "); got != "engines known_hosts trust.lock" {
			t.Errorf("folder of the project: got %q, want the two records and the lock file only", got)
		}
		if keys, _ := readProjectFile(t, root); keys != recordLine("web1.example.com", exampleKey(t, 1), "web1")+"\n" {
			t.Errorf("project file of host keys: got %q, want it unchanged by the record of an engine", keys)
		}
	})
}

// Spec: HST-034, HST-023
func TestProjectEngines_ConcurrentWriters(t *testing.T) {
	ctx := context.Background()

	t.Run("every_writer_ends_recorded", func(t *testing.T) {
		tests := []struct {
			name    string
			writers int
		}{
			{name: "two_writers", writers: 2},
			{name: "twenty_writers", writers: 20},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				_, root := newEngines(t)
				before := "# engines of the project\nstaging old " + engineIdentityC + "\n"
				writeEnginesFile(t, root, before)

				// Every writer has a record of its own, as every invocation has.
				identity := func(i int) string { return "engine-" + strconv.Itoa(i) }
				failures := make([]error, test.writers)
				recorded := make([][]string, test.writers)
				var group sync.WaitGroup
				for i := range test.writers {
					group.Go(func() {
						engines, err := NewProjectEngines(root)
						if err != nil {
							failures[i] = err
							return
						}
						engines.pause = 5 * time.Millisecond
						recorded[i], failures[i] = engines.Record(ctx, "production", map[string]string{"web" + strconv.Itoa(i): identity(i)})
					})
				}
				group.Wait()
				for i := range test.writers {
					if failures[i] != nil || !slices.Equal(recorded[i], []string{"web" + strconv.Itoa(i)}) {
						t.Errorf("writer %d: got %v and the error %v, want its server recorded", i, recorded[i], failures[i])
					}
				}
				got, _ := readEnginesFile(t, root)
				if !strings.HasPrefix(got, before) {
					t.Errorf("file: got %q, want it to begin with every line that it held, %q", got, before)
				}
				for i := range test.writers {
					if want := "production web" + strconv.Itoa(i) + " " + identity(i) + "\n"; strings.Count(got, want) != 1 {
						t.Errorf("file: got %d lines %q, want exactly 1", strings.Count(got, want), want)
					}
				}
				if lines := strings.Count(got, "\n"); lines != test.writers+2 {
					t.Errorf("file: got %d lines, want %d", lines, test.writers+2)
				}
				if got := strings.Join(entries(t, root), " "); got != "engines trust.lock" {
					t.Errorf("folder of the project: got %q, want the record and the lock file only", got)
				}
			})
		}
	})

	// The file is read again under the lock: of two writers with the same
	// server, the second finds the record of the first and writes nothing.
	t.Run("one_server_is_recorded_once", func(t *testing.T) {
		_, root := newEngines(t)
		identities := []string{engineIdentityA, engineIdentityB}
		failures := make([]error, len(identities))
		recorded := make([][]string, len(identities))
		var group sync.WaitGroup
		for i := range identities {
			group.Go(func() {
				engines, err := NewProjectEngines(root)
				if err != nil {
					failures[i] = err
					return
				}
				engines.pause = 5 * time.Millisecond
				recorded[i], failures[i] = engines.Record(ctx, "production", map[string]string{"web1": identities[i]})
			})
		}
		group.Wait()
		winner := -1
		for i := range identities {
			if failures[i] != nil {
				t.Fatalf("writer %d: got the error %v, want none", i, failures[i])
			}
			if len(recorded[i]) != 0 {
				if winner >= 0 {
					t.Fatalf("writers: got both recorded, want the record of one only")
				}
				winner = i
			}
		}
		if winner < 0 {
			t.Fatalf("writers: got none recorded, want one")
		}
		if got, _ := readEnginesFile(t, root); got != "production web1 "+identities[winner]+"\n" {
			t.Errorf("file: got %q, want the one line of the writer that recorded", got)
		}
	})
}

// Spec: HST-034, HST-023
func TestProjectEngines_InterruptedWrite(t *testing.T) {
	ctx := context.Background()

	t.Run("replacement_that_cannot_be_written_leaves_the_file", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("the administrator can write to every folder")
		}
		engines, root := newEngines(t)
		before := "production web2 " + engineIdentityB + "\n"
		writeEnginesFile(t, root, before)
		// The lock file exists, and the folder accepts no new file.
		if err := os.WriteFile(filepath.Join(root, projectFolder, projectTrustLock), nil, 0o600); err != nil {
			t.Fatalf("writing the lock file: %v", err)
		}
		folder := filepath.Join(root, projectFolder)
		if err := os.Chmod(folder, 0o500); err != nil { //nolint:gosec // The folder lies in a temporary directory of the test.
			t.Fatalf("setting the mode of the folder: %v", err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(folder, 0o700); err != nil { //nolint:gosec // The folder lies in a temporary directory of the test.
				t.Errorf("setting the mode of the folder: %v", err)
			}
		})
		recorded, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA})
		e := structured(t, err)
		if e.Code != exit.TrustFile || e.Class != exit.Refused || recorded != nil {
			t.Errorf("Record: got %v and the error %+v, want nothing recorded, the code %s and the class %d", recorded, e, exit.TrustFile, exit.Refused)
		}
		if got, _ := readEnginesFile(t, root); got != before {
			t.Errorf("file: got %q, want the previous content, %q", got, before)
		}
	})

	t.Run("file_of_a_killed_writer_is_removed", func(t *testing.T) {
		engines, root := newEngines(t)
		before := "production web2 " + engineIdentityB + "\n"
		writeEnginesFile(t, root, before)
		// A writer that was killed before it renamed its file left it. The
		// file of a writer of host keys is not one of this record.
		left := enginesReplacementStart + "KILLED" + replacementEnd
		other := replacementStart + "KILLED" + replacementEnd
		for _, name := range []string{left, other} {
			if err := os.WriteFile(filepath.Join(root, projectFolder, name), []byte("half a li"), 0o600); err != nil {
				t.Fatalf("writing the file of a killed writer: %v", err)
			}
		}
		if got, err := engines.Identities("production"); err != nil || !maps.Equal(got, map[string]string{"web2": engineIdentityB}) {
			t.Fatalf("Identities beside the file of a killed writer: got %v and the error %v, want the previous record", got, err)
		}
		if _, err := engines.Record(ctx, "production", map[string]string{"web1": engineIdentityA}); err != nil {
			t.Fatalf("Record: got the error %v, want none", err)
		}
		if got, want := strings.Join(entries(t, root), " "), other+" engines trust.lock"; got != want {
			t.Errorf("folder of the project: got %q, want %q", got, want)
		}
		want := before + "production web1 " + engineIdentityA + "\n"
		if got, _ := readEnginesFile(t, root); got != want {
			t.Errorf("file: got %q, want %q", got, want)
		}
	})
}

// FuzzEngines gives arbitrary text as the content of the record of engine
// identities, and arbitrary values of a record. Every line is kept as it
// stands, a line is a record only with three valid fields, and an
// identity that is recorded is read again as the one record of its
// server.
//
// Spec: HST-034
func FuzzEngines(f *testing.F) {
	record := "production web1 " + engineIdentityA
	for _, seed := range []struct{ content, environment, server, identity string }{
		{"", "production", "web1", engineIdentityA},
		{record, "production", "web1", engineIdentityB},
		{record + "\n", "staging", "web1", engineIdentityB},
		{"# comment\n\n" + record + "\r\n" + record, "production", "web2", engineIdentityC},
		{"production\tweb1  " + engineIdentityB + "\n" + record + "\n#" + record + "\n", "production", "web1", engineIdentityC},
		{"production web1\nproduction web1 a b\n web1 " + engineIdentityA + "\nPRODUCTION web1 x\n", "production", "web1", "x"},
		{"production web1 \x00\n\xff\nproduction web1 a/b\n", "production", "1", "a:b_c-d"},
		{record + "\n", "", "", ""},
		{record + "\n", "production web1", "web1\n", "a b"},
	} {
		f.Add(seed.content, seed.environment, seed.server, seed.identity)
	}
	f.Fuzz(func(t *testing.T, content, environment, server, identity string) {
		lines := parseEngines([]byte(content))

		// Every line is written again as it stands.
		want := content
		if content != "" && !strings.HasSuffix(content, "\n") {
			want += "\n"
		}
		if got := string(formatEngines(lines)); got != want {
			t.Fatalf("formatEngines(parseEngines(%q)): got %q, want %q", content, got, want)
		}
		for i, line := range lines {
			if strings.Contains(line.text, "\n") {
				t.Fatalf("line %d of %q: got a line break inside the line %q", i+1, content, line.text)
			}
			if !line.record {
				if line.environment != "" || line.server != "" || line.identity != "" {
					t.Fatalf("line %d of %q: got the fields of a record in a line that is none, %+v", i+1, content, line)
				}
				continue
			}
			if checkEngineEnvironment(line.environment) != nil || checkEngine(line.server, line.identity) != nil || strings.HasPrefix(line.text, "#") {
				t.Fatalf("line %d of %q: got the record %+v, want none in a comment and valid fields in a record", i+1, content, line)
			}
			// The line that starshift writes for the record is read as
			// the same record.
			if again := parseEngineLine(engineLineText(line.environment, line.server, line.identity)); !again.record || again.environment != line.environment || again.server != line.server || again.identity != line.identity {
				t.Fatalf("line %d of %q: got %+v from the written line of the record %+v", i+1, content, again, line)
			}
		}

		if checkEngineEnvironment(environment) != nil || checkEngine(server, identity) != nil {
			return
		}
		// An identity that replaces the record of a server is its one
		// record afterwards, and every other line stays, in its order.
		names := func(line engineLine) bool {
			return line.record && line.environment == environment && line.server == server
		}
		after, changed := replaceEngine(lines, environment, server, identity)
		read := parseEngines(formatEngines(after))
		var found []string
		for _, line := range read {
			if names(line) {
				found = append(found, line.identity)
			}
		}
		if !slices.Equal(found, []string{identity}) {
			t.Fatalf("replaceEngine in %q for %s %s: got the identities %q, want only %q", content, environment, server, found, identity)
		}
		texts := func(lines []engineLine) []string {
			var kept []string
			for _, line := range lines {
				if !names(line) {
					kept = append(kept, line.text)
				}
			}
			return kept
		}
		if !slices.Equal(texts(read), texts(lines)) {
			t.Fatalf("replaceEngine in %q: got the other lines %q, want %q", content, texts(read), texts(lines))
		}
		if !changed && string(formatEngines(after)) != want {
			t.Fatalf("replaceEngine in %q: got no change reported and the content %q", content, formatEngines(after))
		}
		// The same identity again changes nothing.
		if _, again := replaceEngine(read, environment, server, identity); again {
			t.Fatalf("second replaceEngine in %q for %s %s: got a change, want none", content, environment, server)
		}
	})
}
