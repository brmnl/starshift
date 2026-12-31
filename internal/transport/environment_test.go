package transport

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A program is found through the absolute entries of PATH only, as the
// client is. Nothing is started.
//
// Spec: SEC-014
func TestEnvironment_FindProgram(t *testing.T) {
	project := t.TempDir()
	system := t.TempDir()
	empty := t.TempDir()
	for _, directory := range []string{project, system} {
		if err := os.WriteFile(filepath.Join(directory, "tool"), []byte("no program that runs\n"), 0o700); err != nil { //nolint:gosec // The file stands for a program and is never started.
			t.Fatalf("writing the file: %v", err)
		}
	}
	if err := os.WriteFile(filepath.Join(empty, "plain"), []byte("no program\n"), 0o600); err != nil {
		t.Fatalf("writing the file: %v", err)
	}
	t.Chdir(project)
	separator := string(os.PathListSeparator)

	tests := []struct {
		name    string
		path    string
		program string
		want    string
	}{
		{name: "absolute_entry", path: system, program: "tool", want: filepath.Join(system, "tool")},
		{name: "current_directory_before_the_system", path: "." + separator + system, program: "tool", want: filepath.Join(system, "tool")},
		{name: "empty_entry_before_the_system", path: separator + system, program: "tool", want: filepath.Join(system, "tool")},
		{name: "current_directory_only", path: ".", program: "tool"},
		{name: "empty_entries_only", path: separator, program: "tool"},
		{name: "variable_not_set", path: "", program: "tool"},
		{name: "entry_without_the_program", path: empty, program: "tool"},
		{name: "file_without_execute_permission", path: empty, program: "plain"},
		{name: "name_with_a_folder", path: filepath.Dir(system), program: filepath.Join(filepath.Base(system), "tool")},
		{name: "name_of_the_parent", path: system, program: ".."},
		{name: "empty_name", path: system, program: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := Environment{Path: tt.path}.FindProgram(tt.program)
			if got != tt.want || found != (tt.want != "") {
				t.Errorf("FindProgram(%q) with PATH %q: got %q and %t, want %q and %t", tt.program, tt.path, got, found, tt.want, tt.want != "")
			}
		})
	}
}

// Spec: HST-013
func TestEnvironment_Client(t *testing.T) {
	full := map[string]string{ //nolint:gosec // The map is the environment of a test; its values are examples, and none is a credential.
		"PATH":             "/usr/local/bin:/usr/bin",
		"HOME":             "/home/operator",
		"USER":             "operator",
		"LOGNAME":          "operator",
		"SSH_AUTH_SOCK":    "/run/user/1000/agent.sock",
		"TERM":             "xterm-256color",
		"LANG":             "de_DE.UTF-8",
		"LC_ALL":           "de_DE.UTF-8",
		"LC_MESSAGES":      "de_DE.UTF-8",
		"API_TOKEN":        "s3cret",
		"DOCKER_HOST":      "ssh://elsewhere",
		"SSH_ASKPASS":      "/usr/bin/ask",
		"DISPLAY":          ":0",
		"STARSHIFT_OUTPUT": "json",
	}
	separator := string(os.PathListSeparator)
	tests := []struct {
		name      string
		variables map[string]string
		agent     bool
		terminal  bool
		want      []string
	}{
		{
			name:      "without_agent_and_terminal",
			variables: full,
			want:      []string{"PATH=/usr/local/bin:/usr/bin", "HOME=/home/operator", "USER=operator", "LOGNAME=operator"},
		},
		{
			name:      "with_agent",
			variables: full,
			agent:     true,
			want:      []string{"PATH=/usr/local/bin:/usr/bin", "HOME=/home/operator", "USER=operator", "LOGNAME=operator", "SSH_AUTH_SOCK=/run/user/1000/agent.sock"},
		},
		{
			name:      "with_terminal",
			variables: full,
			terminal:  true,
			want:      []string{"PATH=/usr/local/bin:/usr/bin", "HOME=/home/operator", "USER=operator", "LOGNAME=operator", "TERM=xterm-256color"},
		},
		{
			name:      "with_agent_and_terminal",
			variables: full,
			agent:     true,
			terminal:  true,
			want:      []string{"PATH=/usr/local/bin:/usr/bin", "HOME=/home/operator", "USER=operator", "LOGNAME=operator", "SSH_AUTH_SOCK=/run/user/1000/agent.sock", "TERM=xterm-256color"},
		},
		{
			name:      "agent_and_terminal_wanted_and_none_set",
			variables: map[string]string{"PATH": "/usr/bin", "LANG": "C.UTF-8"},
			agent:     true,
			terminal:  true,
			want:      []string{"PATH=/usr/bin"},
		},
		{
			name:      "relative_and_empty_entries_of_path",
			variables: map[string]string{"PATH": "." + separator + "/usr/bin" + separator + separator + "bin" + separator + "/bin", "HOME": "/root"},
			want:      []string{"PATH=/usr/bin" + separator + "/bin", "HOME=/root"},
		},
		{
			name:      "no_absolute_entry_of_path",
			variables: map[string]string{"PATH": "." + separator + "bin", "USER": "operator"},
			want:      []string{"USER=operator"},
		},
		{
			name:      "nothing_set",
			variables: map[string]string{},
			want:      []string{},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := environment(t, test.variables).Client(test.agent, test.terminal)
			if got == nil {
				t.Fatal("environment of the client: got nil, which a process reads as the whole environment of its parent")
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("environment of the client: got %q, want %q", got, test.want)
			}
		})
	}
}
