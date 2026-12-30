package transport

import (
	"os"
	"slices"
	"testing"
)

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
