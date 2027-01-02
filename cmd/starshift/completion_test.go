package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// buildProgram builds the program as it is shipped and returns its path.
// The test binary does not stand in for it: the race detector needs cgo,
// and with cgo the C library of some systems asks the name service cache
// daemon for the account, through a socket that the shipped program never
// opens. The program is written into folder, which outlives the caller
// where several subtests share the program.
func buildProgram(t *testing.T, folder string) string {
	t.Helper()
	binary := filepath.Join(folder, "starshift")
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", binary, ".") //nolint:gosec // The program and its arguments are constants and a path of the test.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the program: got error %v, want none\n%s", err, out)
	}
	return binary
}

// Each shell loads the completion script that the program writes for it
// and asks for the candidates of a command line, as a person who presses
// the key of completion does. The program is found through the search
// path under its name. A shell that the machine does not have is skipped;
// nothing is installed.
const (
	// bashRequest loads the script of bash and completes the words of its
	// arguments. The function that the script takes from the package
	// bash-completion is given in its simplest form, so that the test
	// depends on no package beside bash.
	bashRequest = `_get_comp_words_by_ref() {
    shift 2
    cur=${COMP_WORDS[COMP_CWORD]}
    prev=${COMP_WORDS[COMP_CWORD-1]}
    words=("${COMP_WORDS[@]}")
    cword=$COMP_CWORD
}
source "$1"
shift
COMP_WORDS=(starshift "$@")
COMP_CWORD=$(( ${#COMP_WORDS[@]} - 1 ))
COMP_LINE="${COMP_WORDS[*]}"
COMP_POINT=${#COMP_LINE}
__start_starshift
printf '%s\n' "${COMPREPLY[@]}"
`
	// zshRequest loads the script of zsh and completes the words of its
	// arguments. The functions of the completion system that the script
	// calls are given in their simplest form: _describe prints the
	// candidates as the script hands them over.
	zshRequest = `compdef() { : }
compadd() { : }
_arguments() { : }
_describe() { print -rl -- "${completions[@]}" }
source "$1"
shift
words=(starshift "$@")
CURRENT=${#words}
_starshift
`
	// fishRequest loads the script of fish and completes the command line
	// of its second argument. The home directory of the test holds no
	// configuration of fish.
	fishRequest = `source $argv[1]
complete --do-complete "$argv[2]"
`
)

// completionProject is a configuration with the services web and worker.
const completionProject = `version: 1
project: shop
image: registry.example.com/shop/web
servers:
  web-1: server.example.com
services:
  web: {port: 8080}
  worker: {command: [work]}
`

// Cases CLI-039-1 and CLI-039-2 in each shell.
//
// Spec: CLI-039
func TestCompletion_InTheShells(t *testing.T) {
	shells := map[string]func(t *testing.T, shell, script string, words []string) []string{
		"bash": func(t *testing.T, shell, script string, words []string) []string {
			t.Helper()
			return askShell(t, shell, append([]string{"--norc", "--noprofile", "-c", bashRequest, "bash", script}, words...))
		},
		"zsh": func(t *testing.T, shell, script string, words []string) []string {
			t.Helper()
			found := askShell(t, shell, append([]string{"-f", "-c", zshRequest, "zsh", script}, words...))
			// zsh takes a candidate and its description separated by a
			// colon, and a colon in the candidate escaped.
			for i, line := range found {
				value, _, _ := strings.Cut(line, ":")
				found[i] = value
			}
			return found
		},
		"fish": func(t *testing.T, shell, script string, words []string) []string {
			t.Helper()
			found := askShell(t, shell, []string{"-c", fishRequest, script, strings.Join(append([]string{"starshift"}, words...), " ")})
			for i, line := range found {
				value, _, _ := strings.Cut(line, "\t")
				found[i] = value
			}
			return found
		},
	}
	// The folder of the program belongs to the parent test: the folder of
	// the subtest that builds it is removed when that subtest ends.
	programs, binary := t.TempDir(), ""
	for _, name := range []string{"bash", "zsh", "fish"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("the machine has no %s: %v", name, err)
			}
			if binary == "" {
				binary = buildProgram(t, programs)
			}
			folder := t.TempDir()
			for file, content := range map[string]string{"starshift.yaml": completionProject} {
				if err := os.WriteFile(filepath.Join(folder, file), []byte(content), 0o600); err != nil {
					t.Fatalf("write %s: got error %v, want none", file, err)
				}
			}
			script := filepath.Join(folder, "completion."+name)
			out, err := exec.CommandContext(t.Context(), binary, "completion", name).Output() //nolint:gosec // The program is the binary that the test built.
			if err != nil {
				t.Fatalf("starshift completion %s: got error %v, want none", name, err)
			}
			if err := os.WriteFile(script, out, 0o600); err != nil {
				t.Fatalf("write the script: got error %v, want none", err)
			}
			t.Chdir(folder)
			t.Setenv("PATH", filepath.Dir(binary)+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("HOME", t.TempDir())
			for _, tt := range []struct {
				words []string
				want  []string
			}{
				{words: []string{"dep"}, want: []string{"deploy"}},
				{words: []string{"logs", "--services", ""}, want: []string{"web", "worker", "all"}},
				{words: []string{"config", "s"}, want: []string{"show", "schema"}},
			} {
				found := shells[name](t, shell, script, tt.words)
				for i, line := range found {
					// bash adds the description to each of several
					// candidates after white space.
					if fields := strings.Fields(line); len(fields) > 0 {
						found[i] = fields[0]
					}
				}
				if !slices.Equal(found, tt.want) {
					t.Errorf("%s completes %q: got %q, want %q", name, tt.words, found, tt.want)
				}
			}
		})
	}
}

// askShell runs a shell with the given arguments and returns the lines of
// its standard output, without empty ones.
func askShell(t *testing.T, shell string, args []string) []string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), shell, args...) //nolint:gosec // The shell is a program of the machine, and its arguments are constants of the test and paths.
	var out, errors bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errors
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: got error %v, want none\nstandard error: %s", shell, err, errors.String())
	}
	var lines []string
	for line := range strings.SplitSeq(out.String(), "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
