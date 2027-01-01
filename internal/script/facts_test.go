package script

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/script/scripttest"
)

// The script states what the checks of a server need: the shell and the
// utilities of the fixed scripts, the socket of the engine, the state
// directory with its owner, its group and its mode, and the names of the
// server. It starts stat and no other program.
//
// Spec: HST-032, HST-037, STA-002, STA-003
func TestReadFacts(t *testing.T) {
	scripttest.Require(t)
	local := LocalRunner{Path: os.Getenv("PATH")}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.MkdirAll(filepath.Join(state, "locks"), 0o750); err != nil {
		t.Fatalf("create the state directory: got %v, want no error", err)
	}
	// The mode of STA-003: the directory passes its group on.
	if err := os.Chmod(state, 0o770|os.ModeSetgid); err != nil { //nolint:gosec // The mode is that of the state directory of a server, in a temporary directory of the test.
		t.Fatalf("set the mode of the state directory: got %v, want no error", err)
	}
	if err := os.Chmod(filepath.Join(state, "locks"), 0o750|os.ModeSetgid); err != nil { //nolint:gosec // A mode of the test, in a temporary directory of the test.
		t.Fatalf("set the mode of the directory of the lock files: got %v, want no error", err)
	}
	// The owner and the group of what the test creates.
	created, err := os.Stat(state)
	if err != nil {
		t.Fatalf("read the state directory: got %v, want no error", err)
	}
	owner, isUnix := created.Sys().(*syscall.Stat_t)
	if !isUnix {
		t.Skipf("the owner of a directory cannot be read on this system")
	}
	socket := filepath.Join(dir, "docker.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatalf("listen on a socket of the test: got %v, want no error", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("host name: got %v, want no error", err)
	}
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		t.Skipf("the kernel release cannot be read: %v", err)
	}

	t.Run("a_server_that_is_set_up", func(t *testing.T) {
		facts, err := ReadFacts(t.Context(), local, state, socket)
		if err != nil {
			t.Fatalf("ReadFacts: got %v, want the facts", err)
		}
		if facts.BashMajor < 4 || len(facts.MissingTools) != 0 {
			t.Errorf("shell and utilities: got Bash %d.%d and missing %v, want Bash 4 or later and nothing missing", facts.BashMajor, facts.BashMinor, facts.MissingTools)
		}
		if facts.Socket != KindSocket {
			t.Errorf("socket: got %q, want %q", facts.Socket, KindSocket)
		}
		if facts.State != KindDirectory || !facts.Usable || !facts.Setgid || facts.Sticky || !facts.Locks {
			t.Errorf("state directory: got %+v, want a directory that the account uses, with the group passed on, without the sticky bit and with the lock files", facts)
		}
		if facts.FileSystem == "" || facts.FileSystem == "unknown" {
			t.Errorf("file system: got %q, want the type of the mount table", facts.FileSystem)
		}
		// The rights are those that the test gave, read with stat.
		for name, tt := range map[string]struct {
			got  Rights
			mode string
		}{"state directory": {facts.StateRights, "2770"}, "directory of the lock files": {facts.LockRights, "2750"}} {
			if !tt.got.Read || tt.got.UID != owner.Uid || tt.got.GID != owner.Gid || tt.got.Mode != tt.mode {
				t.Errorf("rights of the %s: got %+v, want the user %d, the group %d and the mode %s", name, tt.got, owner.Uid, owner.Gid, tt.mode)
			}
		}
		if !facts.SocketRights.Read || facts.SocketRights.UID != owner.Uid {
			t.Errorf("rights of the socket: got %+v, want them read, with the user %d", facts.SocketRights, owner.Uid)
		}
		if facts.Host != host || facts.Kernel != strings.TrimSpace(string(release)) {
			t.Errorf("names: got the host %q and the kernel %q, want %q and %q", facts.Host, facts.Kernel, host, strings.TrimSpace(string(release)))
		}
	})
	t.Run("what_is_missing", func(t *testing.T) {
		tests := []struct {
			name   string
			root   string
			socket string
			check  func(Facts) bool
		}{
			{"no_state_directory", filepath.Join(dir, "absent"), socket, func(f Facts) bool {
				return f.State == KindMissing && !f.Usable && !f.Locks && !f.StateRights.Read && !f.LockRights.Read
			}},
			{"a_file_in_its_place", socket, socket, func(f Facts) bool { return f.State == KindOther && !f.StateRights.Read }},
			{"no_socket", state, filepath.Join(dir, "absent.sock"), func(f Facts) bool { return f.Socket == KindMissing && !f.SocketRights.Read }},
			{"a_directory_in_the_place_of_the_socket", state, dir, func(f Facts) bool { return f.Socket == KindOther && !f.SocketRights.Read }},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				facts, err := ReadFacts(t.Context(), local, tt.root, tt.socket)
				if err != nil || !tt.check(facts) {
					t.Errorf("ReadFacts: got %+v and %v, want the fact of the case", facts, err)
				}
			})
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(state, link); err != nil {
			t.Fatalf("create a symbolic link: got %v, want no error", err)
		}
		if facts, err := ReadFacts(t.Context(), local, link, socket); err != nil || facts.State != KindLink {
			t.Errorf("ReadFacts of a symbolic link: got %+v and %v, want the kind %q", facts, err, KindLink)
		}
		plain := filepath.Join(dir, "plain")
		if err := os.Mkdir(plain, 0o700); err != nil {
			t.Fatalf("create a directory: got %v, want no error", err)
		}
		if facts, err := ReadFacts(t.Context(), local, plain, socket); err != nil || facts.Setgid || facts.Locks || facts.StateRights.Mode != "700" || facts.LockRights.Read {
			t.Errorf("ReadFacts of a directory that was not set up: got %+v and %v, want neither the group bit nor the lock files, and the mode 700", facts, err)
		}
		// A mode that others may write is stated as it is.
		open := filepath.Join(dir, "open")
		if err := os.Mkdir(open, 0o700); err != nil {
			t.Fatalf("create a directory: got %v, want no error", err)
		}
		if err := os.Chmod(open, 0o777|os.ModeSetgid|os.ModeSticky); err != nil { //nolint:gosec // The mode is one that the check of a state directory refuses, in a temporary directory of the test.
			t.Fatalf("set the mode of a directory: got %v, want no error", err)
		}
		if facts, err := ReadFacts(t.Context(), local, open, socket); err != nil || facts.StateRights.Mode != "3777" || !facts.Sticky {
			t.Errorf("ReadFacts of a directory that others may write: got %+v and %v, want the mode 3777", facts, err)
		}
	})
	t.Run("only_the_shell", func(t *testing.T) {
		// With a search path that holds the shell alone the script names
		// every utility as missing, states the rights as not read and still
		// ends.
		facts, err := ReadFacts(t.Context(), LocalRunner{Path: toolDir(t, "bash")}, state, socket)
		want := []string{"flock", "env", "chmod", "date", "df", "head", "mkdir", "mv", "rm", "sha256sum", "stat", "sync", "tail", "wc"}
		if err != nil || !slices.Equal(facts.MissingTools, want) {
			t.Errorf("ReadFacts: got the missing utilities %v and %v, want %v", facts.MissingTools, err, want)
		}
		if facts.State != KindDirectory || !facts.Locks || facts.StateRights.Read || facts.LockRights.Read || facts.SocketRights.Read {
			t.Errorf("ReadFacts without stat: got %+v, want the state directory found and no rights read", facts)
		}
	})
	t.Run("only_the_shell_and_stat", func(t *testing.T) {
		// stat is the one program that the script starts.
		facts, err := ReadFacts(t.Context(), LocalRunner{Path: toolDir(t, "bash", "stat")}, state, socket)
		if err != nil || !facts.StateRights.Read || !facts.LockRights.Read || !facts.SocketRights.Read {
			t.Errorf("ReadFacts with the shell and stat: got %+v and %v, want every rights read", facts, err)
		}
	})
	t.Run("a_stat_that_answers_in_another_form", func(t *testing.T) {
		for name, text := range map[string]string{
			"fails":          "#!/bin/sh\nexit 1\n",
			"other_words":    "#!/bin/sh\necho 'drwxrws--- root docker'\n",
			"a_name_too_few": "#!/bin/sh\necho '0 989 2770 root'\n",
			"a_second_line":  "#!/bin/sh\necho '0 989 2770 root docker'\necho '0 989 2770 root docker'\n",
			"a_mode_of_text": "#!/bin/sh\necho '0 989 drwxrws--- root docker'\n",
			"nothing":        "#!/bin/sh\n",
		} {
			facts, err := ReadFacts(t.Context(), LocalRunner{Path: searchPath(standIn(t, "stat", text))}, state, socket)
			if err != nil || facts.StateRights.Read || facts.LockRights.Read || facts.SocketRights.Read {
				t.Errorf("ReadFacts with a stat that answers %s: got %+v and %v, want no rights read", name, facts, err)
			}
		}
		// Names that are no plain names are stated as a dash, and the
		// numbers are kept.
		odd := "#!/bin/sh\nprintf '%s\\n' '1000 54321 2770 DOMAIN+user some$group'\n"
		facts, err := ReadFacts(t.Context(), LocalRunner{Path: searchPath(standIn(t, "stat", odd))}, state, socket)
		if want := (Rights{Read: true, UID: 1000, GID: 54321, Mode: "2770"}); err != nil || facts.StateRights != want {
			t.Errorf("ReadFacts with names that are no plain names: got %+v and %v, want %+v", facts.StateRights, err, want)
		}
		// A name with a blank, as a directory service can give it: the
		// numbers are stated, and no name.
		blank := "#!/bin/sh\necho '0 1234 2770 root domain users'\n"
		facts, err = ReadFacts(t.Context(), LocalRunner{Path: searchPath(standIn(t, "stat", blank))}, state, socket)
		if want := (Rights{Read: true, GID: 1234, Mode: "2770"}); err != nil || facts.StateRights != want {
			t.Errorf("ReadFacts with a name that holds a blank: got %+v and %v, want %+v", facts.StateRights, err, want)
		}
	})
	t.Run("values_that_are_no_paths", func(t *testing.T) {
		for _, values := range [][2]string{{"relative", socket}, {state, "relative"}, {"/", socket}, {state + "/", socket}} {
			if _, err := ReadFacts(t.Context(), local, values[0], values[1]); describe(err) != "failed values" {
				t.Errorf("ReadFacts(%q, %q): got %v, want the failure of the values", values[0], values[1], err)
			}
		}
		if _, err := ReadFacts(t.Context(), local, "", socket); err == nil {
			t.Errorf("ReadFacts without a state directory: got no error, want one")
		}
	})
}

// Spec: HST-036
func TestReadFacts_Answers(t *testing.T) {
	const complete = "bash 5 2\nsocket socket\nsocketrights 0 989 660 root docker\nipv6 yes\nstate directory\naccess yes\nsetgid yes\nsticky no\nlocks yes\n" +
		"rights 0 989 2770 root docker\nlockrights 0 989 2770 root -\nfilesystem ext4\nhost web1\nkernel 6.12.0\nend\n"
	tests := []struct {
		name   string
		status int
		stdout string
		want   string
	}{
		{name: "facts", status: 0, stdout: "starshift facts\n" + complete, want: ""},
		{name: "missing_utilities", status: 0, stdout: "starshift facts\nmissing flock\nmissing sync\n" + complete, want: ""},
		{name: "cut_before_the_end", status: 0, stdout: "starshift facts\n" + strings.TrimSuffix(complete, "end\n"), want: "failed shell"},
		{name: "a_fact_twice", status: 0, stdout: "starshift facts\nhost other\n" + complete, want: "failed shell"},
		{name: "a_line_that_the_script_does_not_write", status: 0, stdout: "starshift facts\nmotd welcome\n" + complete, want: "failed shell"},
		{name: "a_kind_that_is_none", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "state directory", "state fifo", 1), want: "failed shell"},
		{name: "a_word_that_is_none", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "ipv6 yes", "ipv6 maybe", 1), want: "failed shell"},
		{name: "a_version_that_is_none", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "bash 5 2", "bash five", 1), want: "failed shell"},
		{name: "rights_that_were_not_read", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989 2770 root docker", "rights unread", 1), want: ""},
		{name: "rights_without_a_name", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989 2770 root docker", "rights 0 989 2770 root", 1), want: "failed shell"},
		{name: "rights_with_a_mode_that_is_none", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989 2770", "rights 0 989 2780", 1), want: "failed shell"},
		{name: "rights_with_a_long_mode", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989 2770", "rights 0 989 02770", 1), want: "failed shell"},
		{name: "rights_with_a_user_that_is_no_number", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989", "rights root 989", 1), want: "failed shell"},
		{name: "rights_with_a_group_above_32_bits", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989", "rights 0 4294967296", 1), want: "failed shell"},
		{name: "rights_with_a_name_that_is_no_plain_name", status: 0, stdout: "starshift facts\n" + strings.Replace(complete, "rights 0 989 2770 root docker", "rights 0 989 2770 root \x1b[31mdocker", 1), want: "failed shell"},
		{name: "rights_twice", status: 0, stdout: "starshift facts\nrights unread\n" + complete, want: "failed shell"},
		{name: "no_names", status: 0, stdout: "starshift facts\nbash 5 2\nsocket socket\nipv6 yes\nstate missing\nend\n", want: "failed shell"},
		{name: "another_status", status: 84, stdout: "starshift facts\n" + complete, want: "failed shell"},
		{name: "malformed", status: 83, stdout: "starshift malformed\n", want: "failed values"},
		{name: "output_of_a_start_up_file", status: 0, stdout: "welcome\nstarshift facts\n" + complete, want: "failed shell"},
		{name: "no_output", status: 0, stdout: "", want: "failed shell"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			facts, err := ReadFacts(t.Context(), answered{out: Output{Status: tt.status, Stdout: []byte(tt.stdout)}}, "/var/lib/starshift", "")
			if got := describe(err); (err == nil && tt.want != "") || (err != nil && got != tt.want) {
				t.Errorf("ReadFacts: got %+v and %q, want %q", facts, got, tt.want)
			}
			if tt.name == "missing_utilities" && !slices.Equal(facts.MissingTools, []string{"flock", "sync"}) {
				t.Errorf("missing utilities: got %v, want flock and sync", facts.MissingTools)
			}
			if want := (Rights{Read: true, GID: 989, Mode: "2770", User: "root", Group: "docker"}); tt.name == "facts" && facts.StateRights != want {
				t.Errorf("rights of the state directory: got %+v, want %+v", facts.StateRights, want)
			}
			if want := (Rights{Read: true, GID: 989, Mode: "2770", User: "root"}); tt.name == "facts" && (facts.LockRights != want || facts.SocketRights.GID != 989) {
				t.Errorf("rights of the lock files and of the socket: got %+v and %+v, want %+v and the group 989", facts.LockRights, facts.SocketRights, want)
			}
			if tt.name == "rights_that_were_not_read" && (facts.StateRights.Read || !facts.LockRights.Read) {
				t.Errorf("rights that were not read: got %+v, want them stated as not read", facts.StateRights)
			}
		})
	}
	if ServerFacts().Name() != "server-facts" || !slices.Contains(Scripts(), ServerFacts()) {
		t.Errorf("Scripts: got no script server-facts, want one")
	}
}
