package transport

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// newProject returns the trust record of a project in a new folder of the
// test, and the project root.
func newProject(t *testing.T) (*ProjectTrust, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatalf("creating the project root: %v", err)
	}
	project, err := NewProjectTrust(root)
	if err != nil {
		t.Fatalf("NewProjectTrust: got the error %v, want none", err)
	}
	return project, root
}

// writeProjectFile writes the project file of a project root.
func writeProjectFile(t *testing.T, root, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, projectFolder), 0o750); err != nil {
		t.Fatalf("creating the folder of the project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, projectFolder, projectKnownHosts), []byte(content), 0o600); err != nil {
		t.Fatalf("writing the project file: %v", err)
	}
}

// readProjectFile returns the content of the project file, and false when
// the file does not exist.
func readProjectFile(t *testing.T, root string) (string, bool) {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS(root), projectKnownHostsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatalf("reading the project file: %v", err)
	}
	return string(content), true
}

// entries returns the names in the folder of starshift of a project root.
func entries(t *testing.T, root string) []string {
	t.Helper()
	found, err := os.ReadDir(filepath.Join(root, projectFolder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading the folder of the project: %v", err)
	}
	names := make([]string, 0, len(found))
	for _, entry := range found {
		names = append(names, entry.Name())
	}
	return names
}

func TestNewProjectTrust(t *testing.T) {
	tests := []struct {
		name  string
		root  string
		valid bool
	}{
		{name: "absolute", root: "/srv/project", valid: true},
		{name: "with_characters_that_the_client_could_interpret", root: `/srv/my "project" 100% ${HOME} ~ #1`, valid: true},
		{name: "relative", root: "project"},
		{name: "empty", root: ""},
		{name: "with_a_line_feed", root: "/srv/pro\nject"},
		{name: "with_invalid_utf8", root: "/srv/pro\xffject"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project, err := NewProjectTrust(test.root)
			if (err == nil) != test.valid {
				t.Fatalf("NewProjectTrust: got the error %v, want valid %t", err, test.valid)
			}
			if test.valid && project.File() != test.root+"/.starshift/known_hosts" {
				t.Errorf("File: got %s, want %s/.starshift/known_hosts", project.File(), test.root)
			}
		})
	}
}

// The project file holds a key for a lookup name when a line with a key
// names it, as the OpenSSH client decides it: in clear text, by a
// pattern, by a hashed name or by the line of a certificate authority. A
// line that revokes a key holds none.
//
// Spec: HST-023, OPR-024
func TestProjectTrust_Holds(t *testing.T) {
	first, second := exampleKey(t, 1), exampleKey(t, 2)
	project, root := newProject(t)
	names := []string{"192.0.2.11", "[192.0.2.12]:2222", "db1.example.com", "WEB3.example.com", "tools.example.com", "192.0.2.12"}

	got, err := project.Holds(names)
	if err != nil || slices.Contains(got, true) || len(got) != len(names) {
		t.Fatalf("Holds of a project without a file: got %v and the error %v, want no name held", got, err)
	}
	if _, exists := readProjectFile(t, root); exists || len(entries(t, root)) != 0 {
		t.Errorf("after Holds: got a folder of the project, want nothing created")
	}

	writeProjectFile(t, root, "# keys of the project\n"+
		"192.0.2.11 ssh-ed25519 "+first.Encoded()+" web1\n"+
		"[192.0.2.12]:2222 ssh-ed25519 "+second.Encoded()+" web2\n"+
		"@cert-authority *.example.com,!tools.example.com ssh-ed25519 "+first.Encoded()+" authority\n"+
		"@revoked tools.example.com ssh-ed25519 "+second.Encoded()+"\n"+
		"not a line of a known hosts file\n")
	before, _ := readProjectFile(t, root)
	got, err = project.Holds(names)
	if err != nil {
		t.Fatalf("Holds: got the error %v, want none", err)
	}
	if want := []bool{true, true, true, true, false, false}; !slices.Equal(got, want) {
		t.Errorf("Holds(%q): got %v, want %v", names, got, want)
	}
	if after, _ := readProjectFile(t, root); after != before {
		t.Errorf("project file after Holds: got\n%s\nwant it unchanged", after)
	}
}

// Spec: HST-023, CFG-004
func TestProjectTrust_Add(t *testing.T) {
	ctx := context.Background()
	first, second := exampleKey(t, 1), exampleRSAKey(t, 2)

	t.Run("folder_and_files_are_created", func(t *testing.T) {
		project, root := newProject(t)
		if got, err := project.Records(); err != nil || len(got) != 0 {
			t.Fatalf("Records of a project without a file: got %v and the error %v, want none", got, err)
		}
		changed, err := project.Add(ctx, "[203.0.113.10]:2222", []HostKey{first, second}, "web1")
		if err != nil || !changed {
			t.Fatalf("Add: got changed %t and the error %v, want a change", changed, err)
		}
		// One line per key: the lookup name in clear text, the key and
		// the server name as the comment.
		want := "[203.0.113.10]:2222 ssh-ed25519 " + first.Encoded() + " web1\n" +
			"[203.0.113.10]:2222 ssh-rsa " + second.Encoded() + " web1\n"
		if got, _ := readProjectFile(t, root); got != want {
			t.Errorf("project file: got\n%s\nwant\n%s", got, want)
		}
		if got := strings.Join(entries(t, root), " "); got != "known_hosts trust.lock" {
			t.Errorf("folder of the project: got %q, want the project file and the lock file only", got)
		}
		lock, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil || lock.Size() != 0 || !lock.Mode().IsRegular() {
			t.Errorf("lock file: got %v and the error %v, want an empty regular file", lock, err)
		}
		// The files hold public data: the owner can write them, and no
		// more than the file mode creation mask of the process allows.
		for _, name := range []string{projectFolder, projectKnownHostsPath, projectFolder + "/" + projectTrustLock} {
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
		got, err := project.Records()
		if err != nil || len(got) != 2 || got[0] != (TrustRecord{Name: "[203.0.113.10]:2222", Key: first, Comment: "web1", Line: 1}) || got[1].Key != second || got[1].Line != 2 {
			t.Errorf("Records: got %+v and the error %v, want the two records", got, err)
		}
	})

	t.Run("every_other_line_is_kept", func(t *testing.T) {
		project, root := newProject(t)
		before := exampleKnownHosts(t) + "\n" + spacedKnownHosts(t)
		writeProjectFile(t, root, before)
		changed, err := project.Add(ctx, "[203.0.113.99]:2222", []HostKey{first}, "web9")
		if err != nil || !changed {
			t.Fatalf("Add: got changed %t and the error %v, want a change", changed, err)
		}
		want := before + "\n" + "[203.0.113.99]:2222 ssh-ed25519 " + first.Encoded() + " web9\n"
		if got, _ := readProjectFile(t, root); got != want {
			t.Errorf("project file: got\n%q\nwant every line that it held and the new line,\n%q", got, want)
		}
	})

	t.Run("recorded_key_changes_no_file", func(t *testing.T) {
		project, root := newProject(t)
		// The file has no line break at its end and a mode of its own.
		before := "# keys\n" + recordLine("web1.example.com", first, "web1")
		writeProjectFile(t, root, before)
		file := filepath.Join(root, projectFolder, projectKnownHosts)
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(file, old, old); err != nil {
			t.Fatalf("setting the time of the project file: %v", err)
		}
		changed, err := project.Add(ctx, "web1.example.com", []HostKey{first}, "web1")
		if err != nil || changed {
			t.Fatalf("Add of a recorded key: got changed %t and the error %v, want no change", changed, err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatalf("project file: %v", err)
		}
		if got, _ := readProjectFile(t, root); got != before || !info.ModTime().Equal(old) {
			t.Errorf("project file: got %q, changed at %s, want it byte for byte unchanged and not written", got, info.ModTime())
		}
	})

	t.Run("mode_of_an_existing_file_is_kept", func(t *testing.T) {
		project, root := newProject(t)
		// The file exists with a mode that is not the one of a new file.
		writeProjectFile(t, root, "")
		file := filepath.Join(root, projectFolder, projectKnownHosts)
		if _, err := project.Add(ctx, "web1.example.com", []HostKey{first}, "web1"); err != nil {
			t.Fatalf("Add: got the error %v, want none", err)
		}
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode of the project file: got %v and the error %v, want 0600 as before", info, err)
		}
	})

	t.Run("other_keys_of_the_host_are_not_added_to", func(t *testing.T) {
		project, root := newProject(t)
		before := recordLine("web1.example.com", first, "web1") + "\n"
		writeProjectFile(t, root, before)
		changed, err := project.Add(ctx, "web1.example.com", []HostKey{second}, "web1")
		var conflict *RecordedKeysError
		if !errors.As(err, &conflict) || changed {
			t.Fatalf("Add: got changed %t and the error %v, want a RecordedKeysError", changed, err)
		}
		if len(conflict.Recorded) != 1 || conflict.Recorded[0].Key != first || conflict.Recorded[0].Line != 1 || !strings.Contains(conflict.Error(), "web1.example.com") {
			t.Errorf("RecordedKeysError: got %+v, want the recorded key in line 1", conflict)
		}
		if got, _ := readProjectFile(t, root); got != before {
			t.Errorf("project file: got %q, want it unchanged, %q", got, before)
		}
	})

	t.Run("values_that_are_refused", func(t *testing.T) {
		project, root := newProject(t)
		tests := []struct {
			name   string
			host   string
			keys   []HostKey
			server string
		}{
			{name: "pattern_as_name", host: "*.example.com", keys: []HostKey{first}, server: "web1"},
			{name: "two_names", host: "a,b", keys: []HostKey{first}, server: "web1"},
			{name: "name_with_a_space", host: "web1 web2", keys: []HostKey{first}, server: "web1"},
			{name: "marker_as_name", host: "@revoked", keys: []HostKey{first}, server: "web1"},
			{name: "no_key", host: "web1.example.com", server: "web1"},
			{name: "zero_key", host: "web1.example.com", keys: []HostKey{{}}, server: "web1"},
			{name: "comment_with_a_line_feed", host: "web1.example.com", keys: []HostKey{first}, server: "web1\n* ssh-ed25519 AAAA"},
			{name: "comment_with_a_space", host: "web1.example.com", keys: []HostKey{first}, server: "web 1"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				if changed, err := project.Add(ctx, test.host, test.keys, test.server); err == nil || changed {
					t.Errorf("Add: got changed %t and the error %v, want an error and no change", changed, err)
				}
				if names := entries(t, root); len(names) != 0 {
					t.Errorf("folder of the project: got %v, want nothing created", names)
				}
			})
		}
	})
}

// Spec: HST-023, HST-026
func TestProjectTrust_Replace(t *testing.T) {
	ctx := context.Background()
	project, root := newProject(t)
	before := exampleKnownHosts(t) + "\n" + spacedKnownHosts(t)
	writeProjectFile(t, root, before)
	replacement := exampleKey(t, 9)

	changed, err := project.Replace(ctx, "web1.example.com", []HostKey{replacement}, "web1")
	if err != nil || !changed {
		t.Fatalf("Replace: got changed %t and the error %v, want a change", changed, err)
	}
	got, _ := readProjectFile(t, root)
	// The two earlier lines of the host are gone; lines with a marker,
	// with a pattern or a hashed name and the lines of other hosts stay.
	var want []string
	for _, line := range strings.Split(before, "\n") {
		if !strings.HasPrefix(line, "web1.example.com ") {
			want = append(want, line)
		}
	}
	want = append(want, recordLine("web1.example.com", replacement, "web1"))
	if got != strings.Join(want, "\n")+"\n" {
		t.Errorf("project file: got\n%s\nwant\n%s", got, strings.Join(want, "\n")+"\n")
	}
	for _, kept := range []string{markerAuthority + " *.example.com", markerRevoked + " *", "*.example.org,!old.example.org", hashedStart, "alias,web9.example.com"} {
		if !strings.Contains(got, kept) {
			t.Errorf("project file: got no line with %q, want it kept", kept)
		}
	}

	// The same keys again change nothing.
	if changed, err := project.Replace(ctx, "web1.example.com", []HostKey{replacement}, "web1"); err != nil || changed {
		t.Errorf("second Replace: got changed %t and the error %v, want no change", changed, err)
	}
	if again, _ := readProjectFile(t, root); again != got {
		t.Errorf("project file after the second Replace: got %q, want it unchanged", again)
	}
}

// On macOS the open that creates the lock file can fail with "no such
// file or directory" while another invocation creates the same file
// (F-1270). The open is made again, a bounded number of times, and a
// failure that stays is reported.
//
// Spec: HST-023
func TestProjectTrust_LockFileNotFoundWhileItIsCreated(t *testing.T) {
	tests := []struct {
		name     string
		failures int
		wantErr  bool
	}{
		{name: "one_failed_open", failures: 1},
		{name: "failed_opens_below_the_bound", failures: lockOpenAttempts - 1},
		{name: "failed_opens_up_to_the_bound", failures: lockOpenAttempts, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project, root := newProject(t)
			opens := 0
			project.openLock = func(r *os.Root, name string) (*os.File, error) {
				opens++
				if opens <= tt.failures {
					return nil, &fs.PathError{Op: "openat", Path: name, Err: syscall.ENOENT}
				}
				return openLockFile(r, name)
			}
			_, err := project.Add(context.Background(), "web1.example.com", []HostKey{exampleKey(t, 1)}, "web1")
			if tt.wantErr {
				var e *exit.StructuredError
				if !errors.As(err, &e) || e.Code != exit.TrustFile || !strings.Contains(e.Message, "cannot be opened") {
					t.Errorf("Add: got the error %v, want %s for a lock file that cannot be opened", err, exit.TrustFile)
				}
				if opens != lockOpenAttempts {
					t.Errorf("opens of the lock file: got %d, want %d", opens, lockOpenAttempts)
				}
				return
			}
			if err != nil {
				t.Fatalf("Add: got the error %v, want none", err)
			}
			if got, _ := readProjectFile(t, root); !strings.Contains(got, "web1.example.com") {
				t.Errorf("project file: got %q, want the record of web1.example.com", got)
			}
			if want := tt.failures + 1; opens != want {
				t.Errorf("opens of the lock file: got %d, want %d", opens, want)
			}
		})
	}
}

// Spec: HST-023
func TestProjectTrust_ConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	_, root := newProject(t)
	before := "# keys of the project\n" + exampleLine(t, "old.example.com", 99) + "\n"
	writeProjectFile(t, root, before)

	// Every writer has a record of its own, as every invocation has.
	const writers = 20
	keys := make([]HostKey, writers)
	for i := range keys {
		keys[i] = exampleKey(t, i)
	}
	failures := make([]error, writers)
	var group sync.WaitGroup
	for i := range writers {
		group.Go(func() {
			project, err := NewProjectTrust(root)
			if err != nil {
				failures[i] = err
				return
			}
			project.pause = 5 * time.Millisecond
			_, failures[i] = project.Add(ctx, "web"+strconv.Itoa(i)+".example.com", []HostKey{keys[i]}, "web"+strconv.Itoa(i))
		})
	}
	group.Wait()
	for i, err := range failures {
		var e *exit.StructuredError
		switch {
		case errors.As(err, &e):
			t.Errorf("writer %d: got the error %v, caused by %s, want none", i, err, e.Cause)
		case err != nil:
			t.Errorf("writer %d: got the error %v, want none", i, err)
		}
	}
	got, _ := readProjectFile(t, root)
	if !strings.HasPrefix(got, before) {
		t.Errorf("project file: got %q, want it to begin with every line that it held, %q", got, before)
	}
	for i := range writers {
		if want := exampleLine(t, "web"+strconv.Itoa(i)+".example.com", i) + " web" + strconv.Itoa(i) + "\n"; strings.Count(got, want) != 1 {
			t.Errorf("project file: got %d lines %q, want exactly 1", strings.Count(got, want), want)
		}
	}
	if lines := strings.Count(got, "\n"); lines != writers+2 {
		t.Errorf("project file: got %d lines, want %d", lines, writers+2)
	}
	if got := strings.Join(entries(t, root), " "); got != "known_hosts trust.lock" {
		t.Errorf("folder of the project: got %q, want the project file and the lock file only", got)
	}
}

// Spec: HST-023
func TestProjectTrust_Lock(t *testing.T) {
	key := exampleKey(t, 1)
	// hold takes the lock as another invocation does and returns the
	// function that gives it up.
	hold := func(t *testing.T, root string) func() {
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

	t.Run("not_obtained_within_the_wait", func(t *testing.T) {
		project, root := newProject(t)
		if project.wait != 30*time.Second {
			t.Errorf("wait for the lock: got %s, want 30s", project.wait)
		}
		project.wait, project.pause = 150*time.Millisecond, 10*time.Millisecond
		defer hold(t, root)()
		changed, err := project.Add(context.Background(), "web1.example.com", []HostKey{key}, "web1")
		if changed {
			t.Errorf("Add: got a change, want none")
		}
		e := structured(t, err)
		if e.Code != exit.TrustLock || e.Class != exit.Refused || !strings.Contains(e.Message, "150ms") {
			t.Errorf("error: got %+v, want the code %s, the class %d and the wait in the message", e, exit.TrustLock, exit.Refused)
		}
		if _, exists := readProjectFile(t, root); exists {
			t.Errorf("project file: got a file, want nothing recorded")
		}
		if got := strings.Join(entries(t, root), " "); got != "trust.lock" {
			t.Errorf("folder of the project: got %q, want the lock file only", got)
		}
	})

	t.Run("wait_counted_in_the_waits_that_are_given", func(t *testing.T) {
		project, root := newProject(t)
		var waits []time.Duration
		other := project.WithSleep(func(_ context.Context, wait time.Duration) error {
			waits = append(waits, wait)
			return nil
		})
		if project.WithSleep(nil) != project || other == project || other.File() != project.File() {
			t.Fatalf("WithSleep: want the same record without a function, and another record of the same project with one")
		}
		defer hold(t, root)()
		started := time.Now()
		_, err := other.Add(context.Background(), "web1.example.com", []HostKey{key}, "web1")
		if e := structured(t, err); e.Code != exit.TrustLock || !strings.Contains(e.Message, "30s") {
			t.Errorf("error: got %+v, want the code %s and the wait of 30s in the message", e, exit.TrustLock)
		}
		// The wait of 30s is made of 300 waits of 100ms, none on the clock.
		if len(waits) != 300 || slices.ContainsFunc(waits, func(wait time.Duration) bool { return wait != 100*time.Millisecond }) {
			t.Errorf("waits: got %d, want 300 of 100ms each", len(waits))
		}
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Errorf("Add: got the refusal after %s, want it without a wait on the clock", elapsed.Round(time.Millisecond))
		}
	})

	t.Run("obtained_when_the_other_writer_ends", func(t *testing.T) {
		project, root := newProject(t)
		project.pause = 10 * time.Millisecond
		release := hold(t, root)
		timer := time.AfterFunc(100*time.Millisecond, release)
		defer timer.Stop()
		started := time.Now()
		changed, err := project.Add(context.Background(), "web1.example.com", []HostKey{key}, "web1")
		if err != nil || !changed {
			t.Fatalf("Add: got changed %t and the error %v, want a change", changed, err)
		}
		if waited := time.Since(started); waited < 80*time.Millisecond {
			t.Errorf("Add: got the result after %s, want it only after the lock was given up", waited)
		}
	})

	t.Run("caller_ends_the_wait", func(t *testing.T) {
		project, root := newProject(t)
		project.pause = 10 * time.Millisecond
		defer hold(t, root)()
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		changed, err := project.Add(ctx, "web1.example.com", []HostKey{key}, "web1")
		if !errors.Is(err, context.DeadlineExceeded) || changed {
			t.Errorf("Add: got changed %t and the error %v, want the error of the context", changed, err)
		}
		if _, exists := readProjectFile(t, root); exists {
			t.Errorf("project file: got a file, want nothing recorded")
		}
	})

	t.Run("lock_file_is_never_replaced", func(t *testing.T) {
		project, root := newProject(t)
		release := hold(t, root)
		release()
		before, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil {
			t.Fatalf("lock file: %v", err)
		}
		for i := range 3 {
			if _, err := project.Add(context.Background(), "web"+strconv.Itoa(i)+".example.com", []HostKey{key}, "web1"); err != nil {
				t.Fatalf("Add: got the error %v, want none", err)
			}
		}
		after, err := os.Stat(filepath.Join(root, projectFolder, projectTrustLock))
		if err != nil || !os.SameFile(before, after) || after.Size() != 0 {
			t.Errorf("lock file: got %v and the error %v, want the same empty file as before", after, err)
		}
	})
}

// Spec: HST-023
func TestProjectTrust_InterruptedWrite(t *testing.T) {
	ctx := context.Background()
	key := exampleKey(t, 1)

	t.Run("replacement_that_cannot_be_written_leaves_the_file", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("the administrator can write to every folder")
		}
		project, root := newProject(t)
		before := exampleLine(t, "old.example.com", 2) + "\n"
		writeProjectFile(t, root, before)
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
		changed, err := project.Add(ctx, "web1.example.com", []HostKey{key}, "web1")
		e := structured(t, err)
		if e.Code != exit.TrustFile || e.Class != exit.Refused || changed {
			t.Errorf("Add: got changed %t and the error %+v, want the code %s and the class %d", changed, e, exit.TrustFile, exit.Refused)
		}
		if got, _ := readProjectFile(t, root); got != before {
			t.Errorf("project file: got %q, want the previous content, %q", got, before)
		}
	})

	t.Run("file_of_a_killed_writer_is_removed", func(t *testing.T) {
		project, root := newProject(t)
		before := exampleLine(t, "old.example.com", 2) + "\n"
		writeProjectFile(t, root, before)
		// A writer that was killed before it renamed its file left it.
		left := filepath.Join(root, projectFolder, replacementStart+"KILLED"+replacementEnd)
		if err := os.WriteFile(left, []byte("half a li"), 0o600); err != nil {
			t.Fatalf("writing the file of a killed writer: %v", err)
		}
		if got, _ := readProjectFile(t, root); got != before {
			t.Fatalf("project file beside the file of a killed writer: got %q, want the previous content", got)
		}
		if _, err := project.Add(ctx, "web1.example.com", []HostKey{key}, "web1"); err != nil {
			t.Fatalf("Add: got the error %v, want none", err)
		}
		if got := strings.Join(entries(t, root), " "); got != "known_hosts trust.lock" {
			t.Errorf("folder of the project: got %q, want the project file and the lock file only", got)
		}
		want := before + recordLine("web1.example.com", key, "web1") + "\n"
		if got, _ := readProjectFile(t, root); got != want {
			t.Errorf("project file: got %q, want %q", got, want)
		}
	})
}

// Spec: HST-023, CFG-004
func TestProjectTrust_StaysBelowTheProjectRoot(t *testing.T) {
	ctx := context.Background()
	key := exampleKey(t, 1)
	outsideContent := exampleLine(t, "outside.example.com", 5) + "\n"

	tests := []struct {
		name string
		// arrange prepares the project root; outside is a folder that does
		// not belong to the project.
		arrange func(t *testing.T, root, outside string)
	}{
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
			name: "file_is_a_link_to_a_file_outside",
			arrange: func(t *testing.T, root, outside string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(root, projectFolder), 0o750); err != nil {
					t.Fatalf("creating the folder of the project: %v", err)
				}
				if err := os.Symlink(filepath.Join(outside, projectKnownHosts), filepath.Join(root, projectFolder, projectKnownHosts)); err != nil {
					t.Fatalf("creating the link: %v", err)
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
		},
		{
			name: "file_is_a_folder",
			arrange: func(t *testing.T, root, _ string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, projectFolder, projectKnownHosts), 0o750); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
			},
		},
		{
			name: "lock_file_is_a_folder",
			arrange: func(t *testing.T, root, _ string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, projectFolder, projectTrustLock), 0o750); err != nil {
					t.Fatalf("creating the folder: %v", err)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			project, root := newProject(t)
			outside := t.TempDir()
			for _, name := range []string{projectKnownHosts, projectTrustLock} {
				if err := os.WriteFile(filepath.Join(outside, name), []byte(outsideContent), 0o600); err != nil {
					t.Fatalf("writing a file outside the project: %v", err)
				}
			}
			test.arrange(t, root, outside)

			changed, err := project.Add(ctx, "web1.example.com", []HostKey{key}, "web1")
			e := structured(t, err)
			if e.Code != exit.TrustFile || e.Class != exit.Refused || changed {
				t.Errorf("Add: got changed %t and the error %+v, want the code %s and the class %d", changed, e, exit.TrustFile, exit.Refused)
			}
			// Nothing outside the project was read as a record or written.
			for _, name := range []string{projectKnownHosts, projectTrustLock} {
				content, err := os.ReadFile(filepath.Join(outside, name)) //nolint:gosec // The file lies in a temporary directory of the test.
				if err != nil || string(content) != outsideContent {
					t.Errorf("file %s outside the project: got %q and the error %v, want it unchanged", name, content, err)
				}
			}
			if found, err := os.ReadDir(outside); err != nil || len(found) != 2 {
				t.Errorf("folder outside the project: got %d entries and the error %v, want the 2 files as before", len(found), err)
			}
		})
	}

	t.Run("records_of_a_file_outside_are_not_read", func(t *testing.T) {
		project, root := newProject(t)
		outside := t.TempDir()
		if err := os.WriteFile(filepath.Join(outside, projectKnownHosts), []byte(outsideContent), 0o600); err != nil {
			t.Fatalf("writing a file outside the project: %v", err)
		}
		if err := os.Symlink(outside, filepath.Join(root, projectFolder)); err != nil {
			t.Fatalf("creating the link: %v", err)
		}
		got, err := project.Records()
		if e := structured(t, err); e.Code != exit.TrustFile || got != nil {
			t.Errorf("Records: got %v and the error %+v, want no record and the code %s", got, e, exit.TrustFile)
		}
	})

	t.Run("link_inside_the_project_is_followed", func(t *testing.T) {
		project, root := newProject(t)
		if err := os.Mkdir(filepath.Join(root, "trust"), 0o750); err != nil {
			t.Fatalf("creating a folder of the project: %v", err)
		}
		if err := os.Symlink("trust", filepath.Join(root, projectFolder)); err != nil {
			t.Fatalf("creating the link: %v", err)
		}
		if _, err := project.Add(ctx, "web1.example.com", []HostKey{key}, "web1"); err != nil {
			t.Fatalf("Add: got the error %v, want none", err)
		}
		content, err := os.ReadFile(filepath.Join(root, "trust", projectKnownHosts)) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil || string(content) != recordLine("web1.example.com", key, "web1")+"\n" {
			t.Errorf("file in the folder of the project: got %q and the error %v, want the record", content, err)
		}
	})
}
