package rules

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// wrappers returns the programs that start the program named after them.
func wrappers() []string {
	return []string{"doas", "env", "exec", "nohup", "setsid", "sudo"}
}

// namesProgram reports whether a text has the form of a program name or
// of a command line that starts one of the programs: its first word is
// the program, or its first word is a wrapper such as "env" and a later
// word is the program.
func namesProgram(text string, programs []string) bool {
	words := strings.Fields(text)
	if len(words) == 0 {
		return false
	}
	if isProgram(words[0], programs) {
		return true
	}
	if !isProgram(words[0], wrappers()) {
		return false
	}
	return slices.ContainsFunc(words[1:], func(word string) bool { return isProgram(word, programs) })
}

// isProgram reports whether a word is one of the programs: its bare name,
// or a path to it in a directory of programs, such as "/usr/bin/docker".
// A path such as "/var/lib/docker" names a directory of data and no
// program.
func isProgram(word string, programs []string) bool {
	if !strings.Contains(word, "/") {
		return slices.Contains(programs, word)
	}
	directory := path.Base(path.Dir(word))
	return slices.Contains(programs, path.Base(word)) && (directory == "bin" || directory == "sbin")
}

// scriptText reports whether a text looks like a shell script. A line
// that selects an interpreter or sets shell options decides alone;
// otherwise the text needs two kinds of marks of shell syntax, so that an
// example with one expansion is no script.
func scriptText(text string) bool {
	kinds := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#!/") {
			return true
		}
		if options, ok := strings.CutPrefix(line, "set -"); ok && options != "" && options[0] >= 'a' && options[0] <= 'z' {
			return true
		}
		for _, word := range []string{"then", "fi", "do", "done", "esac"} {
			if line == word {
				kinds[word] = true
			}
		}
		for _, mark := range []string{"; then", "; do", ";;"} {
			if strings.Contains(line, mark) {
				kinds[mark] = true
			}
		}
		if strings.Contains(line, "$(") || strings.Contains(line, "\"$") {
			kinds["expansion"] = true
		}
	}
	return len(kinds) >= 2
}

// embedsScript reports whether a comment is a directive that embeds a
// script file.
func embedsScript(comment string) bool {
	patterns, ok := strings.CutPrefix(comment, "//go:embed ")
	if !ok {
		return false
	}
	return slices.ContainsFunc(strings.Fields(patterns), func(pattern string) bool {
		pattern = strings.Trim(pattern, "\"`")
		return strings.HasSuffix(pattern, ".sh") || strings.HasSuffix(pattern, ".bash")
	})
}

// abbreviate returns the start of a text, quoted, for a message.
func abbreviate(text string) string {
	const limit = 60
	if len(text) > limit {
		return strconv.Quote(text[:limit]) + "..."
	}
	return strconv.Quote(text)
}

func TestNamesProgram(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{name: "bare_name", text: "docker", want: true},
		{name: "command_line", text: "docker system dial-stdio", want: true},
		{name: "path_in_a_directory_of_programs", text: "/usr/bin/docker", want: true},
		{name: "path_in_a_directory_of_system_programs", text: "/usr/local/sbin/docker info", want: true},
		{name: "behind_a_wrapper", text: "env -u DOCKER_HOST docker system dial-stdio", want: true},
		{name: "behind_two_wrappers", text: "exec sudo -n /usr/bin/docker info", want: true},
		{name: "empty", text: "", want: false},
		{name: "spaces_only", text: "  \n", want: false},
		{name: "directory_of_data", text: "/var/lib/docker", want: false},
		{name: "socket", text: "/var/run/docker.sock", want: false},
		{name: "word_that_contains_the_name", text: "docker_socket", want: false},
		{name: "name_in_a_sentence", text: "the docker program is missing", want: false},
		{name: "name_after_a_word_that_is_no_wrapper", text: "starshift exec web -- docker", want: false},
		{name: "relative_path", text: "./docker", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := namesProgram(tt.text, []string{"docker"}); got != tt.want {
				t.Errorf("namesProgram(%q): got %t, want %t", tt.text, got, tt.want)
			}
		})
	}
}

func TestScriptText(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{name: "interpreter_line", text: "#!/bin/sh\necho done\n", want: true},
		{name: "shell_options", text: "set -f -u\numask 0077\n", want: true},
		{name: "shell_options_in_one_line", text: "set -e; ./deploy", want: true},
		{name: "condition", text: "if [ -d /srv ]; then\n\techo found\nfi\n", want: true},
		{name: "loop_with_an_expansion", text: "for f in *; do printf '%s' \"$f\"; done", want: true},
		{name: "case", text: "case \"$1\" in\n\ta) echo a ;;\nesac\n", want: true},
		{name: "empty", text: "", want: false},
		{name: "sentence", text: "the configuration file was not found", want: false},
		{name: "one_expansion", text: "starshift deploy --version \"$(git rev-parse HEAD)\"", want: false},
		{name: "substitution_of_the_configuration", text: "image: registry.example.com/app:${VERSION}", want: false},
		{name: "set_without_an_option", text: "set - the positional values", want: false},
		{name: "words_inside_a_sentence", text: "what to do when the work is done", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := scriptText(tt.text); got != tt.want {
				t.Errorf("scriptText(%q): got %t, want %t", tt.text, got, tt.want)
			}
		})
	}
}

func TestEmbedsScript(t *testing.T) {
	tests := []struct {
		name    string
		comment string
		want    bool
	}{
		{name: "script_file", comment: "//go:embed setup.sh", want: true},
		{name: "second_pattern", comment: "//go:embed notes.txt scripts/lock.bash", want: true},
		{name: "quoted_pattern", comment: "//go:embed \"setup.sh\"", want: true},
		{name: "other_file", comment: "//go:embed schema.json", want: false},
		{name: "ordinary_comment", comment: "// setup.sh is sent to the server", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := embedsScript(tt.comment); got != tt.want {
				t.Errorf("embedsScript(%q): got %t, want %t", tt.comment, got, tt.want)
			}
		})
	}
}
