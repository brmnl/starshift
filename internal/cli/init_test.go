package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// filesBelow returns the content of every file below a directory by its
// path, and an empty content for a directory.
func filesBelow(t *testing.T, directory string) map[string]string {
	t.Helper()
	files := map[string]string{}
	root := os.DirFS(directory)
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		if !entry.Type().IsRegular() {
			files[path] = ""
			return nil
		}
		content, err := fs.ReadFile(root, path)
		files[path] = string(content)
		return err
	})
	if err != nil {
		t.Fatalf("read the files below %s: got error %v, want none", directory, err)
	}
	return files
}

// Spec: CFG-040
// Spec: SEC-010
func TestInit(t *testing.T) {
	const first = "# yaml-language-server: $schema=" + config.SchemaURL + "\nversion: 1\n"
	tests := []struct {
		name      string
		directory string
		files     map[string]string
		env       map[string]string
		args      []string
		// created is the file that the command creates, and holds what its
		// text contains.
		created string
		holds   []string
		// valid states that config validate accepts the file as it is.
		valid  bool
		stdout []string
	}{
		{
			name: "name_from_the_directory", directory: "My App", created: "starshift.yaml",
			holds:  []string{first + "project: my-app\n", "servers: {}\n", "services:\n  web: {}\n"},
			stdout: []string{"Created starshift.yaml\n", "Project: my-app (from the name of the current directory)", "no Dockerfile was found; give --image", "fill in the key servers", "No public exposure is configured", "starshift config validate\n"},
		},
		{
			name: "dockerfile_and_compose_file", directory: "shop", files: map[string]string{"Dockerfile": "FROM scratch\n", "compose.yaml": "not: [read", "docker-compose.yml": ""},
			args: []string{"--address", "192.0.2.10"}, created: "starshift.yaml", valid: true,
			holds:  []string{"project: shop\n", "servers:\n  server-1:\n    host: \"192.0.2.10\"\n"},
			stdout: []string{"built from the project (a Dockerfile was found)", "server-1 at 192.0.2.10 (from --address)", "Not read: compose.yaml, docker-compose.yml.", "migration from Docker Compose"},
		},
		{
			name: "every_option", directory: "123", args: []string{"--project", "no", "--address", "web.example.com", "--address", "2001:db8::1", "--image", "registry.example.com/team/app", "--config", "app.yaml"},
			created: "app.yaml", valid: true,
			holds:  []string{"project: \"no\"\nimage: \"registry.example.com/team/app\"\n", "  server-1:\n    host: \"web.example.com\"\n  server-2:\n    host: \"2001:db8::1\"\n", "  web:\n    servers: [server-1, server-2]\n"},
			stdout: []string{"Project: no (from --project)", "registry.example.com/team/app (from --image); no Dockerfile", "starshift config validate --config app.yaml\n"},
		},
		{
			name: "file_that_the_variable_names", directory: "shop", files: map[string]string{"deploy/Dockerfile": "", "deploy/compose.yml": "", "compose.yaml": ""}, env: map[string]string{"STARSHIFT_CONFIG": "deploy/app.yaml"},
			args: []string{"--address", "192.0.2.10,192.0.2.11"}, created: "deploy/app.yaml", valid: true, holds: []string{"server-2"},
			stdout: []string{"Created deploy/app.yaml\n", "Project: shop ", "a Dockerfile was found", "Not read: compose.yml."},
		},
		{
			name: "dockerfile_outside_the_directory_of_the_file", directory: "shop", files: map[string]string{"deploy/README": "", "Dockerfile": ""},
			args: []string{"--config", "deploy/app.yaml"}, created: "deploy/app.yaml", stdout: []string{"no Dockerfile was found"},
		},
		{name: "directory_named_dockerfile", directory: "shop", files: map[string]string{"Dockerfile/README": ""}, created: "starshift.yaml", stdout: []string{"no Dockerfile was found"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{filepath.Join(tt.directory, "keep"): "kept\n"}
			for name, content := range tt.files {
				files[filepath.Join(tt.directory, name)] = content
			}
			dir := filepath.Join(enter(t, files), tt.directory)
			t.Chdir(dir)
			before := filesBelow(t, dir)
			got := run(t, tt.env, append([]string{"init"}, tt.args...)...)
			if got.class != exit.Success || got.stderr != "" {
				t.Fatalf("starshift init: got the class %d and %q, want 0 and no error output", got.class, got.stderr)
			}
			after := filesBelow(t, dir)
			text := after[tt.created]
			for _, want := range tt.holds {
				if !strings.Contains(text, want) {
					t.Errorf("%s:\n got %q\nwant it to contain %q", tt.created, text, want)
				}
			}
			for _, want := range tt.stdout {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
				}
			}
			// The command adds the one file and changes no other.
			delete(after, tt.created)
			if len(after) != len(before) {
				t.Errorf("files after the command: got %q, want %q and %s", after, before, tt.created)
			}
			for name, content := range before {
				if after[name] != content {
					t.Errorf("file %s: got %q, want it unchanged, %q", name, after[name], content)
				}
			}
			// The file has no error but the missing servers.
			checked := run(t, tt.env, "config", "validate", "--config", tt.created)
			if tt.valid && (checked.class != exit.Success || checked.stderr != "") {
				t.Errorf("starshift config validate: got the class %d and %q, want 0 and nothing", checked.class, checked.stderr)
			}
			if !tt.valid && (checked.class != exit.InvalidConfiguration || !strings.Contains(checked.stderr, "servers: ") || !strings.Contains(checked.stderr, "1 error, 0 warnings")) {
				t.Errorf("starshift config validate: got the class %d and %q, want 3 and the missing server alone", checked.class, checked.stderr)
			}
		})
	}
}

// Spec: CFG-040
func TestInit_CreatesNothing(t *testing.T) {
	tests := []struct {
		name      string
		directory string
		files     map[string]string
		args      []string
		env       map[string]string
		wantClass exit.Class
		wantCode  string
		want      string
	}{
		{name: "another_candidate_exists", directory: "app", files: map[string]string{"app/starshift.yml": "a: 1\n"}, wantClass: exit.Refused, wantCode: "config.exists", want: "starshift.yml exists already"},
		{name: "template_file_exists", directory: "app", files: map[string]string{"app/starshift.yaml.tmpl": ""}, wantClass: exit.Refused, wantCode: "config.exists", want: "starshift.yaml.tmpl"},
		{name: "target_exists", directory: "app", files: map[string]string{"app/app.yaml": "a: 1\n"}, args: []string{"--config", "app.yaml"}, wantClass: exit.Refused, wantCode: "config.exists", want: "app.yaml"},
		{name: "candidate_beside_another_target", directory: "app", files: map[string]string{"app/starshift.yaml": ""}, args: []string{"--config", "app.yaml"}, wantClass: exit.Refused, wantCode: "config.exists", want: "starshift.yaml"},
		{name: "directory_with_the_name", directory: "app", files: map[string]string{"app/starshift.yaml/x": ""}, wantClass: exit.Refused, wantCode: "config.exists"},
		{name: "name_that_gives_no_project_name", directory: "123", wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--project"},
		{name: "reserved_name", directory: "Starshift", wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "reserved"},
		{name: "invalid_project_name", directory: "app", args: []string{"--project", "My App"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: `"My App" is not a value of --project`},
		{name: "invalid_address", directory: "app", args: []string{"--address", "a b"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--address"},
		{name: "address_with_yaml", directory: "app", args: []string{"--address", "a\"\nhooks: {}"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--address"},
		{name: "empty_address", directory: "app", args: []string{"--address", "192.0.2.10,"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--address"},
		{name: "address_twice", directory: "app", args: []string{"--address", "192.0.2.10", "--address", "192.0.2.10"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "twice"},
		{name: "image_with_a_tag", directory: "app", args: []string{"--image", "app:1"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--image"},
		{name: "image_with_a_reference", directory: "app", args: []string{"--image", "${IMAGE}"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "--image"},
		{name: "template_file", directory: "app", args: []string{"--config", "app.yaml.tmpl"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "template"},
		{name: "template_file_of_the_variable", directory: "app", env: map[string]string{"STARSHIFT_CONFIG": "a.tmpl"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", want: "template"},
		{name: "empty_path", directory: "app", args: []string{"--config="}, wantClass: exit.Usage, wantCode: "usage.invalid_value"},
		{name: "directory_that_does_not_exist", directory: "app", args: []string{"--config", "deploy/app.yaml"}, wantClass: exit.Failed, wantCode: "config.write_failed", want: "deploy"},
		{name: "argument", directory: "app", args: []string{"app"}, wantClass: exit.Usage, wantCode: "usage.unexpected_argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{filepath.Join(tt.directory, "keep"): ""}
			for name, content := range tt.files {
				files[name] = content
			}
			dir := enter(t, files)
			t.Chdir(filepath.Join(dir, tt.directory))
			before := filesBelow(t, dir)
			got := run(t, tt.env, append([]string{"init"}, tt.args...)...)
			if got.class != tt.wantClass || codeOf(got.err) != tt.wantCode || got.stdout != "" || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("starshift init: got the class %d, the code %q, the output %q and %q, want %d, %q, no output and %q", got.class, codeOf(got.err), got.stdout, got.stderr, tt.wantClass, tt.wantCode, tt.want)
			}
			if after := filesBelow(t, dir); len(after) != len(before) {
				t.Errorf("files after the command: got %q, want %q", after, before)
			}
		})
	}
}

// A link that leads nowhere counts as an existing file: the command
// neither follows nor replaces it. A directory that refuses a new file is
// a failure, and nothing is left.
//
// Spec: CFG-040
func TestInit_LinkAndDirectoryWithoutPermission(t *testing.T) {
	dir := enter(t, map[string]string{"app/keep": "", "closed/keep": ""})
	link := filepath.Join(dir, "app", "starshift.yaml")
	if err := os.Symlink("../elsewhere.yaml", link); err != nil {
		t.Fatalf("create a symbolic link: got error %v, want none", err)
	}
	t.Chdir(filepath.Join(dir, "app"))
	if got := run(t, nil, "init"); got.class != exit.Refused {
		t.Errorf("starshift init beside a link that leads nowhere: got the class %d, want 4", got.class)
	}
	if _, err := os.Lstat(filepath.Join(dir, "elsewhere.yaml")); err == nil {
		t.Errorf("target of the link: got it created, want nothing")
	}
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("the account may write to every directory")
	}
	closed := filepath.Join(dir, "closed")
	if err := os.Chmod(closed, 0o500); err != nil { //nolint:gosec // The test needs a directory that it can enter and not write to.
		t.Fatalf("take the write permission of the directory away: got error %v, want none", err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) }) //nolint:gosec // The cleanup of the test needs the permissions back.
	t.Chdir(closed)
	if got := run(t, nil, "init"); got.class != exit.Failed || codeOf(got.err) != "config.write_failed" {
		t.Errorf("starshift init without the permission to write: got the class %d and the code %q, want 1 and config.write_failed", got.class, codeOf(got.err))
	}
}

// initDocuments returns documents of the command init for the check
// against its schema.
func initDocuments(t *testing.T) []written {
	t.Helper()
	dir := enter(t, map[string]string{"a/Dockerfile": "", "a/compose.yml": "", "b/keep": ""})
	var all []written
	for name, args := range map[string][]string{
		"a": {"init", "--output", "json", "--address", "192.0.2.10"},
		"b": {"init", "--output", "json", "--project", "app"},
	} {
		t.Chdir(filepath.Join(dir, name))
		all = append(all, written{name: "init_in_" + name, got: run(t, nil, args...)})
	}
	slices.SortFunc(all, func(x, y written) int { return strings.Compare(x.name, y.name) })
	return all
}

// Spec: CFG-040
// Spec: CLI-023
func TestInit_Document(t *testing.T) {
	documents := initDocuments(t)
	a, b := decode(t, documents[0].got.stdout), decode(t, documents[1].got.stdout)
	if a["project"] != "a" || a["project_source"] != "directory" || a["image"] != nil || a["image_source"] != "dockerfile" || len(a["to_fill_in"].([]any)) != 0 || len(a["not_read"].([]any)) != 1 || len(a["servers"].([]any)) != 1 {
		t.Errorf("document with a Dockerfile: got %v, want the name of the directory, the Dockerfile, one server and the file that was not read", a)
	}
	if b["project_source"] != "option" || b["image_source"] != "none" || len(b["to_fill_in"].([]any)) != 2 || b["file"] != "starshift.yaml" {
		t.Errorf("document without anything: got %v, want the name of the option, and the image and the servers to fill in", b)
	}
}

// The file exists when its result cannot be written: the error says so, and
// does not ask for a repetition, which init would refuse.
//
// Spec: CFG-040
// Spec: CLI-028
func TestInit_ResultThatCannotBeWritten(t *testing.T) {
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			dir := enter(t, nil)
			got := runTo(t, nil, &fullDisk{}, "init", "--project", "app", "--output", form)
			if _, err := os.Stat(filepath.Join(dir, config.DefaultName)); err != nil {
				t.Errorf("configuration file: got error %v, want the file", err)
			}
			if got.class != exit.Failed || codeOf(got.err) != string(exit.OutputNotWritten) {
				t.Errorf("end of the command: got the exit class %d and the code %q, want 1 and %s", got.class, codeOf(got.err), exit.OutputNotWritten)
			}
			if !strings.Contains(got.stderr, "the configuration file starshift.yaml was created") || !strings.Contains(got.stderr, "not to be repeated") || strings.Contains(got.stderr, "changed nothing") {
				t.Errorf("standard error: got %q, want that the file was created and that the command is not to be repeated", got.stderr)
			}
		})
	}
}
