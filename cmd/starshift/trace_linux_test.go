package main

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/systrace"
)

// hostileProject is a valid configuration whose declared commands and
// secret sources show in a trace when one of them is used. The host is a
// name, which a lookup would show.
const hostileProject = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web-1:
    host: server.example.com
    user: deploy
secrets:
  from_command:
    command: touch marker-of-a-secret-command; printf value
  from_file:
    file: secret-source
services:
  web:
    port: 8080
    environment:
      REGION: ${REGION:-eu}
      DEPLOY_TOKEN: { secret: from_command }
    secrets:
      - from_file
hooks:
  pre-build:
    - touch marker-of-pre-build
  pre-deploy:
    - touch marker-of-pre-deploy
  on-failure:
    - touch marker-of-on-failure
  finally:
    - touch marker-of-finally
aliases:
  ship: deploy
  check: config validate
`

// templateOfHostileProject returns the same project as a template file,
// whose output holds the value of a variable and a name that a lookup
// would show.
func templateOfHostileProject() string {
	return `{{ $region := envOr "REGION" "$(touch marker-of-template)" }}` +
		strings.Replace(hostileProject, "REGION: ${REGION:-eu}", "REGION: {{ $region | quote }}", 1) +
		`{{ range split "," "a,b" }}# {{ . }}{{ end }}` + "\n"
}

// injectedProject is a configuration that is not valid and holds shell
// syntax in keys and values.
const injectedProject = `version: 1
project: "$(touch marker-of-project)"
image: "registry.example.com/web; touch marker-of-image"
servers:
  "web-1; touch marker-of-server":
    host: "$(touch marker-of-host)"
services:
  web:
    environment:
      A: "${A:-$(touch marker-of-default)}"
    "| touch marker-of-key": 1
hooks:
  "pre-build; touch marker-of-hook-point": []
`

// buildProgram builds the program as it is shipped and returns its path.
// The test binary does not stand in for it: the race detector needs cgo,
// and with cgo the C library of some systems asks the name service cache
// daemon for the account, through a socket that the shipped program never
// opens.
func buildProgram(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "starshift")
	build := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", binary, ".") //nolint:gosec // The program and its arguments are constants and a path of the test.
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the program: got error %v, want none\n%s", err, out)
	}
	return binary
}

// traceProgram runs the program as a process of its own under a trace, in
// a project that holds the given files, a file named as a secret source,
// and with stand-ins for the programs that
// starshift starts, and returns what it asked of the kernel.
func traceProgram(t *testing.T, binary string, files map[string]string, args ...string) (events []systrace.Event, project string, exit int, stderr string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the folder of the test: got error %v, want none", err)
	}
	project = filepath.Join(root, "project")
	programs := filepath.Join(root, "bin")
	home := filepath.Join(root, "home")
	runtime := filepath.Join(root, "run")
	for _, folder := range []string{project, programs, home, runtime} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatalf("create a folder of the test: got error %v, want none", err)
		}
	}
	all := map[string]string{"secret-source": "content-of-the-secret-file\n"}
	maps.Copy(all, files)
	for name, content := range all {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	for _, name := range []string{"ssh", "docker", "git", "sh"} {
		const reply = "#!/bin/sh\necho 'OpenSSH_9.9p1, OpenSSL 3.0.13 30 Jan 2024' >&2\n"
		if err := os.WriteFile(filepath.Join(programs, name), []byte(reply), 0o700); err != nil { //nolint:gosec // The stand-in is a program and has to be executable by its owner.
			t.Fatalf("write the stand-in of %s: got error %v, want none", name, err)
		}
	}
	cmd := exec.CommandContext(t.Context(), binary, args...) //nolint:gosec // The program is the binary that the test built.
	cmd.Dir = project
	cmd.Env = []string{
		"PATH=" + programs, "HOME=" + home, "USER=operator", "LOGNAME=operator",
		"XDG_RUNTIME_DIR=" + runtime, "TMPDIR=" + root, "STARSHIFT_SSH_PROFILE=isolated",
	}
	var out, errors bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errors
	events, exit, err = systrace.Run(cmd)
	if err != nil {
		t.Fatalf("trace of the program: got error %v, want none", err)
	}
	return events, project, exit, errors.String()
}

// forbidden returns the events that no static command may cause: a
// process, a program other than starshift itself, a socket, a change of a
// file, and the opening of the file of a secret.
func forbidden(events []systrace.Event, project string) []string {
	var found []string
	for _, event := range events {
		if event.Kind == systrace.Read && event.Name != filepath.Join(project, "secret-source") {
			continue
		}
		found = append(found, event.String())
	}
	return found
}

// The program runs under a trace, built once for both parts.
//
// Spec: SEC-010
// Spec: SEC-027
// Spec: CFG-036
func TestProgram_UnderATrace(t *testing.T) {
	binary := buildProgram(t)
	t.Run("static_commands", func(t *testing.T) { checkStaticCommands(t, binary) })
	t.Run("template_file", func(t *testing.T) { checkTemplateFile(t, binary) })
	t.Run("init", func(t *testing.T) { checkInit(t, binary) })
	t.Run("command_that_is_not_static", func(t *testing.T) { checkCommandThatIsNotStatic(t, binary) })
	t.Run("completion_writes_no_file", func(t *testing.T) { checkCompletionWritesNoFile(t, binary) })
}

// checkStaticCommands checks that a static command and the help of a
// command start no process, create no socket, change no file and do not
// open the file of a secret, for a configuration with declared commands and
// for one with shell syntax in its keys and values. The structural check of
// the package cli states the same about the source, on every platform.
//
// Cases SEC-010-1 and SEC-010-3 for the commands that exist, and the trace
// of case SEC-027-1.
func checkStaticCommands(t *testing.T, binary string) {
	t.Helper()
	commands := [][]string{
		{"version"},
		{"version", "--output", "json"},
		{"--help"},
		{"config", "validate"},
		{"config", "validate", "--strict", "-vv"},
		{"config", "render"},
		{"check"},
		{"config", "show"},
		{"config", "show", "secrets", "--output", "json"},
		{"deploy", "--help"},
		{"rollback", "--help"},
		{"run", "--help"},
		{"doctor", "--help"},
		{"server", "setup", "--help"},
		{"completion", "bash"},
		{"completion", "zsh"},
		{"__complete", "deploy", "--servers", ""},
		{"__complete", "--environment", "production", "logs", "--services", ""},
		{"__complete", "ship", ""},
	}
	for name, configuration := range map[string]string{"declared_commands": hostileProject, "shell_syntax": injectedProject} {
		for _, args := range commands {
			t.Run(name+"/starshift_"+strings.Join(args, "_"), func(t *testing.T) {
				t.Parallel()
				events, project, exit, stderr := traceProgram(t, binary, map[string]string{"starshift.yaml": configuration}, args...)
				// The word check is an alias of the first configuration
				// and is unknown in the second.
				reads := args[0] == "config" || args[0] == "check"
				// A request for completion candidates reads the
				// configuration for the value of an option that names
				// something of it, and a file that is not valid gives no
				// names.
				request := strings.HasPrefix(args[0], "__")
				want := 0
				switch {
				case configuration != injectedProject || !reads || slices.Contains(args, "render"):
				case args[0] == "check":
					want = 2
				default:
					want = 3
				}
				if exit != want {
					t.Errorf("status: got %d, want %d\nstandard error: %s", exit, want, stderr)
				}
				if found := forbidden(events, project); len(found) > 0 {
					t.Errorf("trace: got %q, want no process, socket or change, and the file of the secret left alone", found)
				}
				// The trace saw the program at work. The general help
				// reads the aliases of the configuration (HKS-025).
				opened := slices.ContainsFunc(events, func(e systrace.Event) bool {
					return e.Kind == systrace.Read && e.Name == filepath.Join(project, "starshift.yaml")
				})
				if want := reads || args[0] == "--help" || (request && strings.HasPrefix(args[len(args)-2], "--")); opened != want {
					t.Errorf("configuration file opened: got %t, want %t", opened, want)
				}
			})
		}
	}
}

// checkTemplateFile checks that a command which renders a template file
// starts no process, creates no socket, changes no file, and opens no file
// of the project but the template file.
//
// Case CFG-021-5, and case SEC-010-1 for a template file.
//
// Spec: CFG-021
func checkTemplateFile(t *testing.T, binary string) {
	t.Helper()
	const name = "starshift.yaml.tmpl"
	for _, args := range [][]string{{"config", "validate"}, {"config", "render"}, {"config", "show"}, {"check"}, {"--help"}} {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			t.Parallel()
			events, project, exit, stderr := traceProgram(t, binary, map[string]string{name: templateOfHostileProject()}, args...)
			if exit != 0 {
				t.Errorf("status: got %d, want 0\nstandard error: %s", exit, stderr)
			}
			if found := forbidden(events, project); len(found) > 0 {
				t.Errorf("trace: got %q, want no process, socket or change", found)
			}
			var opened []string
			for _, event := range events {
				if inside, found := strings.CutPrefix(event.Name, project+"/"); found && event.Kind == systrace.Read && !slices.Contains(opened, inside) {
					opened = append(opened, inside)
				}
			}
			if !slices.Equal(opened, []string{name}) {
				t.Errorf("files of the project that were opened: got %q, want the template file alone", opened)
			}
		})
	}
}

// checkInit checks that init starts no process, creates no socket, changes
// no file but the one that it creates, and reads no content of the project.
//
// Spec: CFG-040
func checkInit(t *testing.T, binary string) {
	t.Helper()
	files := map[string]string{"Dockerfile": "FROM scratch\n", "compose.yaml": "services: {}\n"}
	events, project, exit, stderr := traceProgram(t, binary, files, "init", "--project", "app", "--address", "server.example.com")
	if exit != 0 {
		t.Errorf("status: got %d, want 0\nstandard error: %s", exit, stderr)
	}
	created := filepath.Join(project, "starshift.yaml")
	changed := false
	for _, event := range events {
		switch {
		case event.Kind == systrace.Change && event.Name == created:
			changed = true
		case event.Kind != systrace.Read:
			t.Errorf("trace: got %q, want the creation of starshift.yaml alone", event)
		case strings.HasPrefix(event.Name, project+"/"):
			t.Errorf("trace: got %q, want no file of the project opened to be read", event)
		}
	}
	if !changed {
		t.Errorf("trace: got no creation of %s, want it", created)
	}
}

// checkCompletionWritesNoFile runs the program as a process of its own,
// with a home directory and a project of the test and without a variable
// that names a folder of its own, so that every folder of the program lies
// below the home directory. The command completion and requests for
// completion candidates, each run ten times, leave every file as it was
// and write nothing to standard error. Cases CLI-040-2 and CLI-040-4: the
// host of the server is a name, and the program contacts nothing.
func checkCompletionWritesNoFile(t *testing.T, binary string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the folder of the test: got error %v, want none", err)
	}
	project, home := filepath.Join(root, "project"), filepath.Join(root, "home")
	for _, folder := range []string{project, home} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatalf("create a folder of the test: got error %v, want none", err)
		}
	}
	for name, content := range map[string]string{"starshift.yaml": hostileProject, "secret-source": "content-of-the-secret-file\n"} {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	tree := func() []string {
		var entries []string
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			entries = append(entries, fmt.Sprintf("%s %v %d %s", path, info.Mode(), info.Size(), info.ModTime()))
			return nil
		})
		if err != nil {
			t.Fatalf("list %s: got error %v, want none", root, err)
		}
		return entries
	}
	before := tree()
	for _, args := range [][]string{
		{"completion", "bash"},
		{"completion", "zsh"},
		{"completion", "fish"},
		{"__complete", "deploy", "--servers", ""},
		{"__complete", "logs", "--services", ""},
		{"__complete", "ship", ""},
		{"__completeNoDesc", "dep"},
	} {
		for range 10 {
			cmd := exec.CommandContext(t.Context(), binary, args...) //nolint:gosec // The program is the binary that the test built.
			cmd.Dir = project
			cmd.Env = []string{"PATH=" + filepath.Join(root, "bin"), "HOME=" + home}
			var out, errors bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &errors
			if err := cmd.Run(); err != nil || errors.Len() > 0 {
				t.Fatalf("starshift %s: got error %v and %q on standard error, want neither", strings.Join(args, " "), err, errors.String())
			}
			if args[1] == "deploy" && out.String() != "web-1\tserver\nall\tevery server\n:4\n" {
				t.Fatalf("candidates of the servers: got %q, want web-1 and all", out.String())
			}
		}
	}
	if after := tree(); !slices.Equal(before, after) {
		t.Errorf("files after completion:\n got %q\nwant those before it, %q", after, before)
	}
}

// checkCommandThatIsNotStatic checks that the trace shows what a command
// does that is not static: server trust starts the OpenSSH client. Without
// this the check of the static commands would also pass with a trace that
// sees nothing.
func checkCommandThatIsNotStatic(t *testing.T, binary string) {
	t.Helper()
	events, project, _, stderr := traceProgram(t, binary, map[string]string{"starshift.yaml": hostileProject}, "server", "trust", "--accept-new")
	client := filepath.Join(filepath.Dir(project), "bin", "ssh")
	if !slices.ContainsFunc(events, func(e systrace.Event) bool { return e.Kind == systrace.Start && e.Name == client }) {
		t.Errorf("trace of server trust: got %q, want the start of %s\nstandard error: %s", forbidden(events, project), client, stderr)
	}
}
