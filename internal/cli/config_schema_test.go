package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/tools/jsonschema"
)

// Spec: CFG-046
// Spec: CLI-008
func TestConfigSchema(t *testing.T) {
	published, err := fs.ReadFile(os.DirFS(schemaDirectory()), "config-v1.schema.json")
	if err != nil {
		t.Fatalf("read the published schema: got error %v, want the file", err)
	}
	tests := []struct {
		name      string
		files     map[string]string
		env       map[string]string
		args      []string
		wantClass exit.Class
		wantCode  string
		wantText  string
	}{
		{name: "no_configuration_file"},
		{name: "invalid_configuration_file", files: map[string]string{"starshift.yaml": "{"}},
		{name: "supported_version", args: []string{"--format-version", "1"}},
		{name: "json_from_the_environment_has_no_effect", env: map[string]string{"STARSHIFT_OUTPUT": "json"}},
		{name: "output_text", args: []string{"--output", "text"}},
		{name: "newer_version", args: []string{"--format-version", "2"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", wantText: "supports the format version 1"},
		{name: "another_spelling", args: []string{"--format-version", "01"}, wantClass: exit.Usage, wantCode: "usage.invalid_value", wantText: `"01" is no supported version`},
		{name: "empty_version", args: []string{"--format-version", ""}, wantClass: exit.Usage, wantCode: "usage.invalid_value", wantText: "no supported version"},
		{name: "json_form", args: []string{"--output", "json"}, wantClass: exit.Usage, wantCode: "usage.option_not_applicable"},
		{name: "option_that_does_not_apply", args: []string{"--config", "a.yaml"}, wantClass: exit.Usage, wantCode: "usage.option_not_applicable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enter(t, tt.files)
			got := run(t, tt.env, append([]string{"config", "schema"}, tt.args...)...)
			if got.class != tt.wantClass {
				t.Fatalf("exit class: got %d, want %d\nstandard error: %s", got.class, tt.wantClass, got.stderr)
			}
			if tt.wantClass != exit.Success {
				if code := codeOf(got.err); code != tt.wantCode || !strings.Contains(got.stderr, tt.wantText) {
					t.Errorf("error: got the code %q and %s, want %s and a text with %q", code, got.stderr, tt.wantCode, tt.wantText)
				}
				return
			}
			if got.stdout != string(published) || got.stderr != "" {
				t.Errorf("output: got %d bytes and %q on standard error, want the %d bytes of the published schema and nothing", len(got.stdout), got.stderr, len(published))
			}
		})
	}
}

// The file that init creates names the address that the schema has as its
// identifier.
//
// Spec: CFG-046
func TestConfigSchema_IsNamedByTheFileOfInit(t *testing.T) {
	directory := enter(t, nil)
	if got := run(t, nil, "init", "--project", "shop"); got.class != exit.Success {
		t.Fatalf("init: got the exit class %d and %s, want 0", got.class, got.stderr)
	}
	file, err := fs.ReadFile(os.DirFS(directory), "starshift.yaml")
	if err != nil {
		t.Fatalf("read the file: got error %v, want none", err)
	}
	var schema struct {
		ID string `json:"$id"`
	}
	if err := json.Unmarshal([]byte(run(t, nil, "config", "schema").stdout), &schema); err != nil {
		t.Fatalf("decode the schema: got error %v, want none", err)
	}
	first, _, _ := strings.Cut(string(file), "\n")
	if want := "# yaml-language-server: $schema=" + schema.ID; first != want || schema.ID == "" {
		t.Errorf("first line of the file: got %q, want %q", first, want)
	}
}

// example is a configuration example of the documentation.
type example struct {
	// file is the document that holds it, and number its place among the
	// examples of this document, counted from 1.
	file   string
	number int
	text   string
}

func (e example) String() string {
	return filepath.Base(e.file) + "#" + strconv.Itoa(e.number)
}

// examples returns the YAML examples of the documentation.
func examples(t *testing.T) []example {
	t.Helper()
	root := os.DirFS(filepath.Join("..", ".."))
	var all []example
	read := func(file string) {
		text, err := fs.ReadFile(root, file)
		if err != nil {
			t.Fatalf("read %s: got error %v, want none", file, err)
		}
		number := 0
		var lines []string
		within := false
		for line := range strings.Lines(string(text)) {
			switch fence := strings.TrimSpace(line); {
			case !within && (fence == "```yaml" || fence == "```yml"):
				within, lines = true, nil
			case within && fence == "```":
				number++
				all = append(all, example{file: file, number: number, text: strings.Join(lines, "")})
				within = false
			case within:
				lines = append(lines, line)
			}
		}
	}
	read("README.md")
	err := fs.WalkDir(root, "docs", func(file string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(file, ".md") {
			read(file)
		}
		return err
	})
	if err != nil {
		t.Fatalf("list the documentation: got error %v, want none", err)
	}
	return all
}

// completions returns what an example lacks that shows only a part of a
// file, as the entry of an environment that is merged over it: the
// required keys and the definitions to which the example refers by name.
func completions() map[string]string {
	const servers = "servers: {web-1: 192.0.2.10}"
	return map[string]string{
		"01-configuration.md#1":                 servers,
		"02-servers-and-ssh.md#1":               "services: {web: {servers: [web]}}",
		"02-servers-and-ssh.md#2":               "servers: {web1: {host: 192.0.2.10}}\nservices: {web: {}}\nsecrets: {DEPLOY_KEY_PASSPHRASE: {environment: PASSPHRASE}}",
		"06-ingress.md#1":                       servers + "\nservices: {web: {port: 8080}}",
		"07-tls-and-request-handling.md#1":      servers + "\nservices: {web: {port: 8080}}\nsecrets: {shop_cert: {file: a.pem}, shop_key: {file: b.pem}}",
		"09-stateful-services-and-storage.md#1": "servers: {db1: 192.0.2.10}",
		"09-stateful-services-and-storage.md#2": servers,
		"09-stateful-services-and-storage.md#3": servers,
		"11-networking.md#1":                    servers + "\nservices: {db: {image: \"postgres:17.2\"}}",
		"12-secrets.md#1":                       servers + "\nservices: {web: {}}",
		"12-secrets.md#2":                       servers + "\nsecrets: {db_password: {environment: A}, api_key: {environment: B}, signing_key: {environment: C}}",
		"13-hooks.md#1":                         servers + "\nservices: {web: {}}\nsecrets: {chat_webhook: {environment: WEBHOOK}}",
		"13-hooks.md#2":                         servers + "\nservices: {web: {}}",
	}
}

// indented returns a text with each line moved to the right.
func indented(text string) string {
	return "    " + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n    ") + "\n"
}

// Every configuration example of the documentation is accepted by the
// schema and by config validate. An example that shows only a part of a
// file is completed first.
//
// Spec: CFG-046, DST-036
func TestConfigSchema_AcceptsTheExamplesOfTheDocumentation(t *testing.T) {
	validator, err := jsonschema.NewValidator([]byte(run(t, nil, "config", "schema").stdout))
	if err != nil {
		t.Fatalf("read the schema: got error %v, want a schema", err)
	}
	missing := completions()
	all := examples(t)
	if len(all) < len(missing) {
		t.Fatalf("examples: got %d, want at least the %d of the specification", len(all), len(missing))
	}
	for _, e := range all {
		t.Run(e.String(), func(t *testing.T) {
			completion, listed := missing[e.String()]
			delete(missing, e.String())
			text := e.text
			if listed {
				// An example that starts with a key of a service shows a
				// part of one.
				first, _, _ := strings.Cut(text, ":")
				if slices.Contains([]string{"routes", "volumes", "files"}, first) {
					text = "services:\n  web:\n" + indented(text)
				}
				text = "version: 1\nproject: shop\n" + text + "environments:\n  completed:\n" + indented(completion)
			}
			enter(t, map[string]string{"starshift.yaml": text})
			// An alias is checked against the commands of the program, and
			// the example names one that a version can lack.
			needsExec := strings.Contains(text, "console: exec ") && !slices.ContainsFunc(commands(), func(cmd command) bool { return cmd.name == "exec" })
			if got := run(t, map[string]string{"PG_MAX_CONNECTIONS": "100"}, "config", "validate"); got.class != exit.Success && !needsExec {
				t.Errorf("config validate on %s: got the exit class %d, want 0; complete the example in the table of this test if it shows a part of a file\n%s\n%s", e, got.class, got.stderr, text)
			}
			var read map[string]any
			if err := yaml.Unmarshal([]byte(text), &read); err != nil {
				t.Fatalf("read the example: got error %v, want none", err)
			}
			document, err := json.Marshal(read)
			if err != nil {
				t.Fatalf("write the example as JSON: got error %v, want none", err)
			}
			if problems := validator.Validate(document); len(problems) > 0 {
				t.Errorf("schema on %s: got %q, want it to accept the example", e, problems)
			}
		})
	}
	for name := range missing {
		t.Errorf("completion of %s: got one, want none for an example that does not exist", name)
	}
}
