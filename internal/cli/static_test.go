package cli

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// modulePath is the import path of the module.
const modulePath = "github.com/brmnl/starshift"

// hostileConfiguration is a valid configuration whose declared commands
// and secret sources leave a trace when one of them is used: each command
// creates a marker file, the variable of a secret is one that the test
// watches, and the file of a secret is one that the test provides.
const hostileConfiguration = `version: 1
project: myapp
image: registry.example.com/myapp/web
servers:
  web-1:
    host: 192.0.2.10
secrets:
  from_command:
    command: touch marker-of-a-secret-command; printf value
  from_variable:
    environment: WATCHED_SECRET_VARIABLE
  from_file:
    file: secret-source
services:
  web:
    port: 8080
    environment:
      REGION: ${REGION:-eu}
      API_KEY: { secret: from_variable }
      DEPLOY_TOKEN: { secret: from_command }
    secrets:
      - from_file
hooks:
  pre-build:
    - touch marker-of-pre-build
  post-build:
    - touch marker-of-post-build
  pre-deploy:
    - touch marker-of-pre-deploy
  pre-switch:
    - touch marker-of-pre-switch
  pre-batch:
    - touch marker-of-pre-batch
  post-batch:
    - touch marker-of-post-batch
  post-deploy:
    - touch marker-of-post-deploy
  on-failure:
    - touch marker-of-on-failure
  finally:
    - run: touch marker-of-finally
aliases:
  ship: deploy
  check: config validate
environments:
  staging: {}
  production:
    hooks:
      pre-deploy:
        - touch marker-of-pre-deploy-in-production
`

// injectedConfiguration is a configuration that is not valid and holds
// shell syntax in keys and values of every kind.
const injectedConfiguration = `version: 1
project: "$(touch marker-of-project)"
image: "registry.example.com/web; touch marker-of-image"
servers:
  "web-1; touch marker-of-server":
    host: "$(touch marker-of-host)"
    user: "` + "`touch marker-of-user`" + `"
services:
  web:
    command: ["sh", "-c", "touch marker-of-command"]
    environment:
      A: "${A:-$(touch marker-of-default)}"
      B: "${B:?$(touch marker-of-message)}"
    "| touch marker-of-key": 1
secrets:
  token:
    command: touch marker-of-a-secret-command
hooks:
  pre-build:
    - touch marker-of-pre-build
  "pre-build; touch marker-of-hook-point": []
aliases:
  "ship; touch marker-of-alias": "deploy; touch marker-of-alias-value"
`

// staticCommandLines returns command lines of the static commands that
// read a configuration.
func staticCommandLines() [][]string {
	return [][]string{
		{"config", "validate"},
		{"config", "validate", "--output", "json"},
		{"config", "validate", "--environment", "production", "--strict"},
		{"config", "validate", "--allow-unset", "-vv"},
		{"config", "validate", "--help"},
		{"config", "--help"},
		{"config", "show", "--environment", "staging"},
		{"config", "show", "--environment", "production", "--output", "json"},
		{"config", "show", "secrets", "--environment", "staging", "-vv"},
		{"config", "show", "--help"},
		{"config", "render"},
		{"config", "render", "--line-numbers", "--output", "text"},
		{"config", "render", "--help"},
		{"config", "schema"},
		{"config", "schema", "--format-version", "1"},
		// The help of a command that contacts servers is static as well.
		{"server", "--help"},
		{"server", "trust", "--help"},
		{"server", "trust", "--servers", "web-1", "--accept-new", "-h"},
		{"lock", "--help"},
		{"lock", "status", "--help"},
		{"lock", "status", "--servers", "web-1", "-h"},
		{"releases", "--help"},
		{"releases", "20261229-143015-3f9a1c2b", "--definition", "--servers", "web-1", "-h"},
		// So is the help of the command that reads the version of the
		// client.
		{"doctor", "--help"},
		{"doctor", "--environment", "staging", "-h"},
		// So are an alias of a static command and the overview, which
		// lists the aliases.
		{"check"},
		{"--help"},
	}
}

// sandbox is a directory that holds everything that a run of a test could
// change: the project, the home directory with the folders of the user,
// and the programs that the search path offers.
type sandbox struct {
	root    string
	project string
	// env holds the environment of the invocation.
	env map[string]string
	// read holds the names of the variables that the invocation read.
	read map[string]bool
}

// newSandbox creates the sandbox with the files of the project and makes
// the project the current working directory. The search path of the
// process and of the invocation offers only programs that leave a marker
// file when they are started.
func newSandbox(t *testing.T, files map[string]string) *sandbox {
	t.Helper()
	root := t.TempDir()
	s := &sandbox{root: root, project: filepath.Join(root, "project"), read: map[string]bool{}}
	programs := filepath.Join(root, "programs")
	for _, dir := range []string{s.project, programs, filepath.Join(root, "home"), filepath.Join(root, "run")} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("create %s: got error %v, want none", dir, err)
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(s.project, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	for _, program := range []string{"ssh", "docker", "git", "sh", "bash", "touch", "printf", "deploy", "starshift"} {
		script := "#!/bin/sh\n: > '" + filepath.Join(root, "started-"+program) + "'\n"
		if err := os.WriteFile(filepath.Join(programs, program), []byte(script), 0o700); err != nil { //nolint:gosec // The file is a program that the test would find started, so it is executable.
			t.Fatalf("write the program %s: got error %v, want none", program, err)
		}
	}
	s.env = map[string]string{
		"PATH":                    programs,
		"HOME":                    filepath.Join(root, "home"),
		"XDG_STATE_HOME":          filepath.Join(root, "home", "state"),
		"XDG_CACHE_HOME":          filepath.Join(root, "home", "cache"),
		"XDG_RUNTIME_DIR":         filepath.Join(root, "run"),
		"STARSHIFT_LOG_DIR":       filepath.Join(root, "home", "logs"),
		"WATCHED_SECRET_VARIABLE": "value-of-the-watched-secret",
		"REGION":                  "eu-central",
	}
	for _, name := range []string{"PATH", "HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(name, s.env[name])
	}
	t.Chdir(s.project)
	return s
}

// getenv returns the value of a variable of the sandbox and notes that it
// was read.
func (s *sandbox) getenv(name string) string {
	s.read[name] = true
	return s.env[name]
}

// files lists every file of the sandbox with its mode, its size and its
// modification time.
func (s *sandbox) files(t *testing.T) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(s.root, func(path string, entry fs.DirEntry, err error) error {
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
		t.Fatalf("list %s: got error %v, want none", s.root, err)
	}
	return entries
}

// Spec: SEC-010
// Spec: CFG-036
func TestStaticCommands_ExecuteNothing(t *testing.T) {
	const plain, template = "starshift.yaml", "starshift.yaml.tmpl"
	configurations := []struct {
		name string
		file string
		text string
		// wantClass is the exit class of a command that reads the
		// configuration.
		wantClass exit.Class
	}{
		{name: "declared_commands_and_secret_sources", file: plain, text: hostileConfiguration, wantClass: exit.Success},
		{name: "template_with_declared_commands", file: template, text: hostileConfiguration + "{{ with envOr \"REGION\" \"\" }}# {{ . }}{{ end }}\n", wantClass: exit.Success},
		{name: "shell_syntax_in_keys_and_values", file: plain, text: injectedConfiguration, wantClass: exit.InvalidConfiguration},
	}
	for _, configuration := range configurations {
		for _, args := range staticCommandLines() {
			t.Run(configuration.name+"/starshift_"+strings.Join(args, "_"), func(t *testing.T) {
				s := newSandbox(t, map[string]string{
					configuration.file: configuration.text,
					"secret-source":    "content-of-the-secret-file\n",
				})
				before := s.files(t)
				got := invoke(t, s.getenv, &bytes.Buffer{}, args...)
				after := s.files(t)

				// The command config render validates nothing, and config
				// schema reads no configuration.
				wantClass := configuration.wantClass
				if helpRequested(args) || slices.Contains(args, "render") || slices.Contains(args, "schema") {
					wantClass = exit.Success
				}
				if got.class != wantClass {
					t.Errorf("exit class: got %d, want %d\nstandard error: %s", got.class, wantClass, got.stderr)
				}
				// No program was started, no declared command ran and no
				// file was written: the sandbox is as it was.
				if !slices.Equal(before, after) {
					t.Errorf("files after the command:\n got %q\nwant those before it, %q", after, before)
				}
				// No secret was resolved: the variable of the secret was
				// not read, and neither its value nor the content of the
				// file of a secret is in the output.
				if s.read["WATCHED_SECRET_VARIABLE"] {
					t.Errorf("variables read: got the variable of a secret source among them, want it left alone")
				}
				for _, value := range []string{"value-of-the-watched-secret", "content-of-the-secret-file"} {
					if strings.Contains(got.stdout, value) || strings.Contains(got.stderr, value) {
						t.Errorf("output:\n got %q and %q\nwant neither to contain %q", got.stdout, got.stderr, value)
					}
				}
			})
		}
	}
}

// Spec: SEC-010
// Spec: CFG-036
func TestStaticCommands_ReadOnlyTheVariablesThatTheConfigurationRefersTo(t *testing.T) {
	recognised := map[string]bool{}
	for _, v := range variables() {
		recognised[v.name] = true
	}
	for _, args := range staticCommandLines() {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			s := newSandbox(t, map[string]string{"starshift.yaml": hostileConfiguration, "secret-source": "content\n"})
			var looked []string
			var stdout, stderr bytes.Buffer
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
			if err != nil {
				t.Fatalf("Run: got error %v, want none\nstandard error: %s", err, stderr.String())
			}
			for name := range s.read {
				if !recognised[name] {
					t.Errorf("variable read as an input of starshift: got %s, want only the recognised variables", name)
				}
			}
			// The configuration refers to the one variable REGION.
			for _, name := range looked {
				if name != "REGION" {
					t.Errorf("variable read for the configuration: got %s, want only REGION, which the file refers to", name)
				}
			}
			// The command config render replaces no reference, and config
			// schema reads no configuration.
			if wantsLookup := !helpRequested(args) && !slices.Contains(args, "render") && !slices.Contains(args, "schema"); wantsLookup != (len(looked) > 0) {
				t.Errorf("variables read for the configuration: got %q, want REGION exactly when the configuration is read: %t", looked, wantsLookup)
			}
		})
	}
}

// Spec: SEC-010
func TestStaticCommands_DoNotOpenTheFileOfASecret(t *testing.T) {
	for _, args := range staticCommandLines() {
		t.Run("starshift_"+strings.Join(args, "_"), func(t *testing.T) {
			s := newSandbox(t, map[string]string{"starshift.yaml": hostileConfiguration})
			// The file of the secret is a named pipe without a writer: a
			// command that opened it would wait and never end.
			if err := syscall.Mkfifo(filepath.Join(s.project, "secret-source"), 0o600); err != nil {
				t.Skipf("create a named pipe: %v", err)
			}
			done := make(chan result, 1)
			go func() {
				done <- invoke(t, s.getenv, &bytes.Buffer{}, args...)
			}()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatalf("command: got no end within 30s, want it to end without opening the file of the secret")
			}
		})
	}
}

// importsOf returns the import paths of the product files of a package of
// the module, given by its directory below the root of the module. With
// names it reads those files of the package only.
func importsOf(t *testing.T, directory string, names ...string) []string {
	t.Helper()
	folder := os.DirFS(filepath.Join(moduleRoot, filepath.FromSlash(directory)))
	if len(names) == 0 {
		var err error
		names, err = fs.Glob(folder, "*.go")
		if err != nil || len(names) == 0 {
			t.Fatalf("list the files of %s: got %d files and error %v, want the files", directory, len(names), err)
		}
	}
	var imports []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := fs.ReadFile(folder, name)
		if err != nil {
			t.Fatalf("read %s/%s: got error %v, want none", directory, name, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s/%s: got error %v, want none", directory, name, err)
		}
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("import path %s: got error %v, want none", spec.Path.Value, err)
			}
			if !slices.Contains(imports, path) {
				imports = append(imports, path)
			}
		}
	}
	return imports
}

// acts reports whether a package of the standard library starts a
// program, handles signals, loads code or opens a connection. The package
// net/netip only reads the text of an address.
func acts(path string) bool {
	if path == "net/netip" {
		return false
	}
	return path == "os/exec" || path == "os/signal" || path == "plugin" || path == "net" || strings.HasPrefix(path, "net/")
}

// staticPackage is the package that holds the code of the static
// commands, as a directory below the root of the module.
const staticPackage = "internal/cli/static"

// The package of the command line holds every command, also the commands
// that contact servers. The code of the static commands therefore lies in
// a package of its own, and the check follows that code only: the package
// and every package of the module that it reaches. That package cannot
// reach the package of the command line, so no static command can call
// the code of a command that contacts servers.
//
// Spec: SEC-010
func TestStaticCommands_ReachNoCodeThatStartsProgramsOrOpensConnections(t *testing.T) {
	checked := map[string]bool{}
	pending := []string{staticPackage}
	for len(pending) > 0 {
		directory := pending[0]
		pending = pending[1:]
		if checked[directory] {
			continue
		}
		checked[directory] = true
		t.Run(strings.ReplaceAll(directory, "/", "_"), func(t *testing.T) {
			for _, path := range importsOf(t, directory) {
				if inModule, found := strings.CutPrefix(path, modulePath+"/"); found {
					pending = append(pending, inModule)
					continue
				}
				if acts(path) {
					t.Errorf("import of %s: got %q, want no package that starts a program or opens a connection", directory, path)
				}
			}
		})
	}
	for _, directory := range []string{staticPackage, "internal/config", "internal/output", "internal/exit"} {
		if !checked[directory] {
			t.Errorf("packages checked: got %v, want %s among them", checked, directory)
		}
	}
	for _, directory := range []string{"internal/cli", "internal/transport", "internal/script", "internal/lock"} {
		if checked[directory] {
			t.Errorf("packages that the static commands reach: got %s among them, want neither the package of the command line nor a package that contacts a server", directory)
		}
	}
}

// staticCommandFiles returns the files of this package that define the
// static commands: each holds the definition of its command and the
// function that reads the options and calls the package of the static
// commands.
func staticCommandFiles() map[string]string {
	return map[string]string{
		commandVersion:        "version.go",
		commandInit:           "init.go",
		commandConfigValidate: "config_validate.go",
		commandConfigShow:     "config_show.go",
		commandConfigRender:   "config_render.go",
		commandConfigSchema:   "config_schema.go",
		commandCompletion:     "completion.go",
	}
}

// localCommands returns the commands that are neither static commands
// nor commands that contact servers, each with the reason. Such a command
// works on the operator machine alone and may start a program there, so
// it is none of the static commands of SEC-010, and it accepts no option
// of the connections.
func localCommands() map[string]string {
	return map[string]string{
		commandDoctor: "it reads the version of the OpenSSH client and asks the docker program of the operator machine with queries that only read, " +
			"which starts the two programs, and contacts no server without --remote (OPR-023); " +
			"its own tests show every start of the two programs and that it starts nothing else",
		commandBuild: "it builds and publishes the versioned images with the docker program and Buildx of the operator machine and Git, " +
			"and contacts no server (IMG-022); the registry is contacted by the docker program",
	}
}

// The file of a static command in this package holds no work of its own:
// it imports the package of the static commands and, of the module,
// nothing but the packages of the exit classes and of the output.
//
// Spec: SEC-010
func TestStaticCommands_AreRunByThePackageOfTheStaticCommands(t *testing.T) {
	allowed := []string{modulePath + "/" + staticPackage, modulePath + "/internal/exit", modulePath + "/internal/output"}
	// Every command is a static command of the table, a command that
	// contacts servers, which accepts the options of the connections, or
	// a command of the table of the commands that work on the operator
	// machine alone.
	for _, cmd := range commands() {
		_, static := staticCommandFiles()[cmd.name]
		_, local := localCommands()[cmd.name]
		kinds := 0
		for _, is := range []bool{static, local, contactsServers(cmd)} {
			if is {
				kinds++
			}
		}
		if kinds != 1 {
			t.Errorf("command %s: got it in the table of the static commands: %t, in the table of the local commands: %t, and as a command that contacts servers: %t, want exactly one of the three",
				cmd.name, static, local, contactsServers(cmd))
		}
	}
	for name, reason := range localCommands() {
		if _, found := commandNamed(commands(), name); !found || reason == "" {
			t.Errorf("local command %s: got a command of that name: %t, and the reason %q, want a command with its reason", name, found, reason)
		}
	}
	for name, file := range staticCommandFiles() {
		t.Run(label(name), func(t *testing.T) {
			if _, found := commandNamed(commands(), name); !found {
				t.Fatalf("command %s: got none of that name, want the table of the static commands to name commands", name)
			}
			imports := importsOf(t, "internal/cli", file)
			if !slices.Contains(imports, allowed[0]) {
				t.Errorf("imports of %s: got %q, want the package of the static commands among them", file, imports)
			}
			for _, path := range imports {
				inModule := strings.HasPrefix(path, modulePath+"/")
				if acts(path) || (inModule && !slices.Contains(allowed, path)) {
					t.Errorf("import of %s: got %q, want of the module only %q, and no package that starts a program or opens a connection", file, path, allowed)
				}
			}
		})
	}
}
