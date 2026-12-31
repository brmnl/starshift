package script

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The script states what the checks of a server need: the shell and the
// utilities of the fixed scripts, the socket of the engine, the state
// directory and the names of the server. It starts no program.
//
// Spec: HST-032, HST-037, STA-002
func TestReadFacts(t *testing.T) {
	requireTools(t)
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
			{"no_state_directory", filepath.Join(dir, "absent"), socket, func(f Facts) bool { return f.State == KindMissing && !f.Usable && !f.Locks }},
			{"a_file_in_its_place", socket, socket, func(f Facts) bool { return f.State == KindOther }},
			{"no_socket", state, filepath.Join(dir, "absent.sock"), func(f Facts) bool { return f.Socket == KindMissing }},
			{"a_directory_in_the_place_of_the_socket", state, dir, func(f Facts) bool { return f.Socket == KindOther }},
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
		if facts, err := ReadFacts(t.Context(), local, plain, socket); err != nil || facts.Setgid || facts.Locks {
			t.Errorf("ReadFacts of a directory that was not set up: got %+v and %v, want neither the group bit nor the lock files", facts, err)
		}
	})
	t.Run("only_the_shell", func(t *testing.T) {
		// The script starts no program: with a search path that holds the
		// shell alone it names every utility as missing and still ends.
		facts, err := ReadFacts(t.Context(), LocalRunner{Path: toolDir(t, "bash")}, state, socket)
		want := []string{"flock", "env", "chmod", "date", "head", "mkdir", "mv", "rm", "sha256sum", "sync", "tail", "wc"}
		if err != nil || !slices.Equal(facts.MissingTools, want) {
			t.Errorf("ReadFacts: got the missing utilities %v and %v, want %v", facts.MissingTools, err, want)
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
	const complete = "bash 5 2\nsocket socket\nipv6 yes\nstate directory\naccess yes\nsetgid yes\nsticky no\nlocks yes\nfilesystem ext4\nhost web1\nkernel 6.12.0\nend\n"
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
		})
	}
	if ServerFacts().Name() != "server-facts" || !slices.Contains(Scripts(), ServerFacts()) {
		t.Errorf("Scripts: got no script server-facts, want one")
	}
}
