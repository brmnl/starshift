package transport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// Spec: HST-009
func TestFindClient_Version(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   Version
		code   exit.Code
		found  string
	}{
		{name: "minimum", output: "OpenSSH_8.9p1 Ubuntu-3ubuntu0.10, OpenSSL 3.0.2 15 Mar 2022\n", want: Version{Major: 8, Minor: 9}},
		{name: "newer_minor", output: "OpenSSH_9.6p1 Ubuntu-3ubuntu13.5, OpenSSL 3.0.13 30 Jan 2024\n", want: Version{Major: 9, Minor: 6}},
		{name: "newer_major_with_lower_minor", output: "OpenSSH_10.0p2 Debian-7, OpenSSL 3.5.1 1 Jul 2025\n", want: Version{Major: 10, Minor: 0}},
		{name: "without_portable_suffix", output: "OpenSSH_9.9, LibreSSL 4.0.0\n", want: Version{Major: 9, Minor: 9}},
		{name: "older_minor", output: "OpenSSH_8.4p1 Debian-5+deb11u3, OpenSSL 1.1.1w  11 Sep 2023\n", code: exit.SSHClientUnsupported, found: "8.4"},
		{name: "older_major_with_higher_minor", output: "OpenSSH_7.11p1, OpenSSL 1.0.2k-fips  26 Jan 2017\n", code: exit.SSHClientUnsupported, found: "7.11"},
		{name: "another_client", output: "Dropbear v2022.83\n", code: exit.SSHClientUnsupported, found: "Dropbear v2022.83"},
		{name: "no_output", output: "", code: exit.SSHClientUnsupported},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := installStandIn(t, behaviour{Output: test.output})
			got, err := FindClient(context.Background(), environment(t, map[string]string{"PATH": directory}))
			if test.code == "" {
				if err != nil {
					t.Fatalf("FindClient: got the error %v, want none", err)
				}
				want := Client{Path: filepath.Join(directory, clientProgram), Version: test.want}
				if got != want {
					t.Errorf("FindClient: got %+v, want %+v", got, want)
				}
			} else {
				e := structured(t, err)
				if e.Code != test.code || e.Class != exit.Refused {
					t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, test.code, exit.Refused)
				}
				if text := e.Message + " " + e.Cause; !strings.Contains(text, test.found) {
					t.Errorf("error: got %q, want the version found, %q", text, test.found)
				}
				if !strings.Contains(e.Message, "8.9") {
					t.Errorf("message: got %q, want the version needed, 8.9", e.Message)
				}
			}
			r, ok := started(t, directory)
			if !ok {
				t.Fatal("the client was not started, want one start to read the version")
			}
			if want := []string{"-V"}; !slices.Equal(r.Args, want) {
				t.Errorf("arguments of the version check: got %q, want %q", r.Args, want)
			}
		})
	}
}

// Case HST-009-4: the OpenSSH client that the operating system ships
// passes the version check. The search path holds the folders of the
// system only, so that no client of a package manager is found. On macOS
// the client is /usr/bin/ssh (docs/design/assumptions.md, F-816), and the
// test fails without it; a Linux machine without a client in these
// folders skips it. The client is asked for its version only.
//
// Spec: HST-009
func TestFindClient_SystemClient(t *testing.T) {
	const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"
	client, err := FindClient(t.Context(), environment(t, map[string]string{"PATH": systemPath}))
	var e *exit.StructuredError
	if runtime.GOOS != "darwin" && errors.As(err, &e) && e.Code == exit.SSHClientMissing {
		t.Skipf("no OpenSSH client in the folders of the system: %v", err)
	}
	if err != nil {
		t.Fatalf("FindClient with the client of the system: got the error %v, want the client accepted", err)
	}
	if want := "/usr/bin/ssh"; runtime.GOOS == "darwin" && client.Path != want {
		t.Errorf("client of macOS: got %s, want %s", client.Path, want)
	}
	if !client.Version.AtLeast(MinimumVersion()) {
		t.Errorf("version: got %s, want %s or later", client.Version, MinimumVersion())
	}
	t.Logf("the client of the system: %s, OpenSSH %s", client.Path, client.Version)
}

// Spec: HST-009
func TestFindClient_NoVersion(t *testing.T) {
	t.Run("file_that_cannot_be_executed", func(t *testing.T) {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, clientProgram), []byte("no program\n"), 0o700); err != nil { //nolint:gosec // The test needs a file with an execute permission bit that is no program.
			t.Fatalf("writing the file: %v", err)
		}
		_, err := FindClient(context.Background(), environment(t, map[string]string{"PATH": directory}))
		if e := structured(t, err); e.Code != exit.SSHClientUnsupported || e.Class != exit.Refused {
			t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHClientUnsupported, exit.Refused)
		}
	})
	t.Run("no_answer_within_the_deadline", func(t *testing.T) {
		directory := installStandIn(t, behaviour{Hang: true})
		_, err := findClient(context.Background(), environment(t, map[string]string{"PATH": directory}), 500*time.Millisecond)
		e := structured(t, err)
		if e.Code != exit.SSHClientUnsupported {
			t.Errorf("code: got %s, want %s", e.Code, exit.SSHClientUnsupported)
		}
		if !strings.Contains(e.Cause, "500ms") {
			t.Errorf("cause: got %q, want the deadline of 500ms", e.Cause)
		}
	})
	t.Run("ended_by_the_caller", func(t *testing.T) {
		directory := installStandIn(t, behaviour{Hang: true})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := FindClient(ctx, environment(t, map[string]string{"PATH": directory}))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error: got %v, want one that wraps context.Canceled", err)
		}
	})
}

// Spec: HST-009, SEC-014
func TestFindClient_SearchPath(t *testing.T) {
	// The current directory is a project folder that holds a program with
	// the name of the client. It must never be started.
	project := t.TempDir()
	installStandInAt(t, project, behaviour{Output: "OpenSSH_9.9p1\n"})
	if err := os.Mkdir(filepath.Join(project, "tools"), 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	installStandInAt(t, filepath.Join(project, "tools"), behaviour{Output: "OpenSSH_9.9p1\n"})
	t.Chdir(project)

	system := installStandIn(t, behaviour{Output: "OpenSSH_9.9p1\n"})
	empty := t.TempDir()
	notExecutable := t.TempDir()
	if err := os.WriteFile(filepath.Join(notExecutable, clientProgram), []byte("no program\n"), 0o600); err != nil {
		t.Fatalf("writing the file: %v", err)
	}
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, clientProgram), 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "absolute_entry", path: system, want: system},
		{name: "current_directory_before_the_system", path: "." + string(os.PathListSeparator) + system, want: system},
		{name: "empty_entry_before_the_system", path: string(os.PathListSeparator) + system, want: system},
		{name: "relative_folder_before_the_system", path: "tools" + string(os.PathListSeparator) + system, want: system},
		{name: "entries_without_the_program", path: empty + string(os.PathListSeparator) + filepath.Join(empty, "missing") + string(os.PathListSeparator) + system, want: system},
		{name: "file_without_execute_permission", path: notExecutable + string(os.PathListSeparator) + system, want: system},
		{name: "folder_with_the_name_of_the_program", path: folder + string(os.PathListSeparator) + system, want: system},
		{name: "current_directory_only", path: "."},
		{name: "empty_entries_only", path: string(os.PathListSeparator)},
		{name: "relative_folder_only", path: "tools"},
		{name: "no_entry_with_the_program", path: empty},
		{name: "variable_not_set", path: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := FindClient(context.Background(), environment(t, map[string]string{"PATH": test.path}))
			if test.want != "" {
				if err != nil {
					t.Fatalf("FindClient: got the error %v, want none", err)
				}
				if want := filepath.Join(test.want, clientProgram); got.Path != want {
					t.Errorf("path: got %s, want %s", got.Path, want)
				}
			} else {
				e := structured(t, err)
				if e.Code != exit.SSHClientMissing || e.Class != exit.Refused {
					t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHClientMissing, exit.Refused)
				}
				if !strings.Contains(e.Message, clientProgram) {
					t.Errorf("message: got %q, want the name of the missing program", e.Message)
				}
			}
			for _, directory := range []string{project, filepath.Join(project, "tools")} {
				if _, ran := started(t, directory); ran {
					t.Errorf("the program in %s was started, want no start of a program below the current directory", directory)
				}
			}
		})
	}
}

// Spec: HST-013
func TestFindClient_Environment(t *testing.T) {
	directory := installStandIn(t, behaviour{Output: "OpenSSH_9.9p1\n"})
	env := environment(t, map[string]string{
		"PATH":          directory,
		"HOME":          "/home/operator",
		"USER":          "operator",
		"LOGNAME":       "operator",
		"SSH_AUTH_SOCK": "/run/user/1000/agent.sock",
		"TERM":          "xterm-256color",
		"LANG":          "de_DE.UTF-8",
		"LC_ALL":        "de_DE.UTF-8",
		"API_TOKEN":     "s3cret",
	})
	if _, err := FindClient(context.Background(), env); err != nil {
		t.Fatalf("FindClient: got the error %v, want none", err)
	}
	r, ok := started(t, directory)
	if !ok {
		t.Fatal("the client was not started, want one start to read the version")
	}
	want := []string{"PATH=" + directory, "HOME=/home/operator", "USER=operator", "LOGNAME=operator"}
	slices.Sort(want)
	slices.Sort(r.Env)
	if !slices.Equal(r.Env, want) {
		t.Errorf("environment of the version check: got %q, want %q", r.Env, want)
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   Version
		ok     bool
	}{
		{name: "portable", output: "OpenSSH_10.7p2, OpenSSL 3.5.5 27 Jan 2026\n", want: Version{Major: 10, Minor: 7}, ok: true},
		{name: "without_line_end", output: "OpenSSH_8.9", want: Version{Major: 8, Minor: 9}, ok: true},
		{name: "after_another_line", output: "warning: something else\nOpenSSH_9.0p1\n", want: Version{Major: 9, Minor: 0}, ok: true},
		{name: "empty", output: ""},
		{name: "not_at_line_start", output: " OpenSSH_9.0p1\n"},
		{name: "other_case", output: "openssh_9.0p1\n"},
		{name: "no_minor", output: "OpenSSH_9\n"},
		{name: "no_major", output: "OpenSSH_.9\n"},
		{name: "no_number", output: "OpenSSH_for_Windows_9.5p1, LibreSSL 3.8.2\n"},
		{name: "negative", output: "OpenSSH_-9.5\n"},
		{name: "too_many_digits", output: "OpenSSH_99999.1\n"},
		{name: "too_many_digits_in_minor", output: "OpenSSH_9.99999\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := ParseVersion(test.output)
			if got != test.want || ok != test.ok {
				t.Errorf("ParseVersion(%q): got %v, %t, want %v, %t", test.output, got, ok, test.want, test.ok)
			}
		})
	}
}

func TestVersion_AtLeast(t *testing.T) {
	tests := []struct {
		name    string
		version Version
		want    bool
	}{
		{name: "equal", version: Version{Major: 8, Minor: 9}, want: true},
		{name: "later_minor", version: Version{Major: 8, Minor: 10}, want: true},
		{name: "later_major", version: Version{Major: 9, Minor: 0}, want: true},
		{name: "earlier_minor", version: Version{Major: 8, Minor: 8}},
		{name: "earlier_major", version: Version{Major: 7, Minor: 99}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.version.AtLeast(MinimumVersion()); got != test.want {
				t.Errorf("%s at least %s: got %t, want %t", test.version, MinimumVersion(), got, test.want)
			}
		})
	}
}
