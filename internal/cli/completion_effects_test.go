package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// A request for candidates checks no variable of starshift: an invalid
// value changes nothing and is not reported.
//
// Spec: CLI-040
func TestCompletion_InvalidVariables(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": completionProject})
	env := map[string]string{"STARSHIFT_OUTPUT": "xml", "STARSHIFT_LOG_DIR": "relative", "STARSHIFT_SSH_PROFILE": "other"}
	found, _ := candidates(t, env, "lock", "status", "--servers", "web")
	if want := []string{"web-1", "web-2"}; !slices.Equal(found, want) {
		t.Errorf("candidates: got %q, want %q", found, want)
	}
}

// A result that cannot be written ends the request with the exit class 1
// and writes nothing to standard error.
//
// Spec: CLI-040
func TestCompletion_ResultThatCannotBeWritten(t *testing.T) {
	enter(t, map[string]string{"starshift.yaml": completionProject})
	got := runTo(t, nil, &failingOutput{}, "__complete", "dep")
	if got.class != exit.Failed || got.stderr != "" {
		t.Errorf("request: got the exit class %d and %q on standard error, want 1 and nothing", got.class, got.stderr)
	}
}

// failingOutput is a standard output to which nothing can be written.
type failingOutput struct{}

func (failingOutput) Write([]byte) (int, error) { return 0, os.ErrClosed }
func (failingOutput) String() string            { return "" }

// largeConfiguration returns a valid configuration file of 1 MiB: servers
// and services with long variables, as a large project writes them.
func largeConfiguration(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("version: 1\nproject: large\nimage: registry.example.com/large/web\nservers:\n")
	for i := range 60 {
		fmt.Fprintf(&b, "  web-%d: {host: 192.0.2.%d, groups: [front]}\n", i, i+1)
	}
	b.WriteString("services:\n")
	for i := 0; ; i++ {
		var service strings.Builder
		fmt.Fprintf(&service, "  service-%d:\n    command: [run]\n    servers: [front]\n    environment:\n", i)
		for v := range 16 {
			fmt.Fprintf(&service, "      VARIABLE_%d: %s\n", v, strings.Repeat("v", 48))
		}
		if b.Len()+service.Len() > 1<<20 {
			break
		}
		b.WriteString(service.String())
	}
	return b.String()
}

// Candidates should be produced within 200ms for a configuration file of 1
// MiB. The test measures the fastest of several requests and fails only at
// ten times that time, times the slowdown of the race detector where it
// runs, so that it guards against a gross regression and
// passes on a loaded machine.
//
// Spec: CLI-040
func TestCompletion_LargeConfiguration(t *testing.T) {
	text := largeConfiguration(t)
	enter(t, map[string]string{"starshift.yaml": text})
	if got := run(t, nil, "config", "validate"); got.class != exit.Success {
		t.Fatalf("config validate: got the exit class %d, want a valid file\n%s", got.class, got.stderr)
	}
	const target = 200 * time.Millisecond
	bound := 10 * raceSlowdown * target
	fastest := time.Duration(1 << 62)
	for range 5 {
		start := time.Now()
		found, _ := candidates(t, nil, "status", "--services", "service-100")
		if elapsed := time.Since(start); elapsed < fastest {
			fastest = elapsed
		}
		if !slices.Contains(found, "service-100") {
			t.Fatalf("candidates: got %d of them, want service-100 among them", len(found))
		}
	}
	t.Logf("fastest request for candidates for a file of %d bytes: %v; target %v", len(text), fastest, target)
	if fastest > bound {
		t.Errorf("fastest request for candidates: got %v, want at most %v, ten times the target of %v and %d times for the race detector", fastest, bound, target, raceSlowdown)
	}
}

// completionLines returns command lines of the command completion and of
// requests for completion candidates, for words of every kind.
func completionLines() [][]string {
	return [][]string{
		{"completion", "bash"},
		{"completion", "zsh", "-vv"},
		{"completion", "fish", "--output", "text"},
		{"__complete", ""},
		{"__complete", "deploy", "--servers", ""},
		{"__complete", "deploy", "--environment", ""},
		{"__complete", "--environment", "production", "status", "--services", ""},
		{"__complete", "logs", "--services", "w"},
		{"__complete", "run", ""},
		{"__complete", "run", "web", "--", ""},
		{"__complete", "deploy", "--skip-hook", "pre-"},
		{"__complete", "deploy", "--config", ""},
		{"__complete", "deploy", "--"},
		// The aliases of the configuration are neither expanded nor run.
		{"__complete", "ship", ""},
		{"__complete", "check", "--"},
		{"__completeNoDesc", "config", "show", "--servers", ""},
	}
}

// Producing a completion script or candidates starts no program, runs no
// declared command, resolves no secret, reads no variable of a secret and
// writes no file, log files included, for a configuration with declared
// commands, for a template file and for a configuration with shell syntax
// in its keys and values. Nothing is written to standard error. Cases
// CLI-040-1 and CLI-040-4, and SEC-010-1 for completion.
//
// Spec: CLI-040
// Spec: SEC-010
func TestCompletion_ExecutesNothing(t *testing.T) {
	const plain, template = "starshift.yaml", "starshift.yaml.tmpl"
	recognised := map[string]bool{}
	for _, v := range variables() {
		recognised[v.name] = true
	}
	configurations := []struct {
		name string
		file string
		text string
	}{
		{name: "declared_commands_and_secret_sources", file: plain, text: hostileConfiguration},
		{name: "template_with_declared_commands", file: template, text: hostileConfiguration + "{{ with envOr \"REGION\" \"\" }}# {{ . }}{{ end }}\n"},
		{name: "shell_syntax_in_keys_and_values", file: plain, text: injectedConfiguration},
	}
	for _, configuration := range configurations {
		for _, args := range completionLines() {
			t.Run(configuration.name+"/starshift_"+strings.Join(args, "_"), func(t *testing.T) {
				s := newSandbox(t, map[string]string{configuration.file: configuration.text, "secret-source": "content-of-the-secret-file\n"})
				before := s.files(t)
				var looked []string
				var stdout, stderr strings.Builder
				err := Run(t.Context(), Invocation{
					Args:   args,
					Getenv: s.getenv,
					LookupEnv: func(name string) (string, bool) {
						looked = append(looked, name)
						value, set := s.env[name]
						return value, set
					},
					Stdout: &stdout,
					Stderr: &stderr,
					Now:    time.Now,
				})
				if err != nil || stderr.Len() > 0 {
					t.Errorf("run: got error %v and %q on standard error, want neither", err, stderr.String())
				}
				// No program was started, no declared command ran and no
				// file was written: the sandbox is as it was.
				if after := s.files(t); !slices.Equal(before, after) {
					t.Errorf("files after the command:\n got %q\nwant those before it, %q", after, before)
				}
				if s.read["WATCHED_SECRET_VARIABLE"] {
					t.Errorf("variables read: got the variable of a secret source among them, want it left alone")
				}
				for name := range s.read {
					if !recognised[name] {
						t.Errorf("variable read as an input of starshift: got %s, want only the recognised variables", name)
					}
				}
				for _, name := range looked {
					if name != "REGION" {
						t.Errorf("variable read for the configuration: got %s, want only REGION, which the file refers to", name)
					}
				}
				for _, value := range []string{"value-of-the-watched-secret", "content-of-the-secret-file"} {
					if strings.Contains(stdout.String(), value) {
						t.Errorf("standard output:\n got %q\nwant it not to contain %q", stdout.String(), value)
					}
				}
				// The configuration with shell syntax is not valid and
				// gives no names.
				if configuration.text == injectedConfiguration && slices.Contains(args, "--servers") && stdout.String() != ":4\n" {
					t.Errorf("candidates of a configuration that is not valid: got %q, want none", stdout.String())
				}
			})
		}
	}
}

// Producing candidates does not open the file of a secret: a named pipe
// without a writer in its place would hold the request for ever.
//
// Spec: CLI-040
// Spec: SEC-010
func TestCompletion_DoesNotOpenTheFileOfASecret(t *testing.T) {
	for _, args := range completionLines() {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			s := newSandbox(t, map[string]string{"starshift.yaml": hostileConfiguration})
			if err := syscall.Mkfifo(filepath.Join(s.project, "secret-source"), 0o600); err != nil {
				t.Skipf("create a named pipe: %v", err)
			}
			done := make(chan result, 1)
			go func() {
				done <- invoke(t, s.getenv, &bytes.Buffer{}, args...)
			}()
			select {
			case got := <-done:
				if got.class != exit.Success || got.stderr != "" {
					t.Errorf("run: got the exit class %d and %q on standard error, want 0 and nothing", got.class, got.stderr)
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("command: got no end within 30s, want it to end without opening the file of the secret")
			}
		})
	}
}
