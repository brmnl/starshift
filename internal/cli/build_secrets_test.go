package cli

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/secret"
)

// secretSite returns a site of builtSite whose build names the build
// secrets, with a second declared secret key from SHOP_KEY and a secret
// note that a command reads.
func secretSite(t *testing.T, secrets string, hooks ...string) *site {
	t.Helper()
	s := builtSite(t, hooks...)
	path := filepath.Join(s.project, "starshift.yaml")
	content, err := os.ReadFile(path) //nolint:gosec // A file of the project of the test.
	if err != nil {
		t.Fatalf("read the configuration: got error %v, want none", err)
	}
	text := strings.Replace(string(content), "platforms: [linux/amd64]}", "platforms: [linux/amd64], secrets: "+secrets+"}", 1)
	text = strings.Replace(text, "secrets:\n  token: {environment: SHOP_TOKEN}\n",
		"secrets:\n  token: {environment: SHOP_TOKEN}\n  key: {environment: SHOP_KEY}\n  note: {command: \"touch ran; echo note-value-0c1d2e3f\"}\n", 1)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil { //nolint:gosec // A file of the project of the test.
		t.Fatalf("write the configuration: got error %v, want none", err)
	}
	return s
}

// filesHolding returns the files below the folders that hold the text.
func filesHolding(t *testing.T, text string, folders ...string) []string {
	t.Helper()
	var found []string
	for _, folder := range folders {
		err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			content, err := os.ReadFile(path) //nolint:gosec // A file of a folder of the test.
			if err != nil {
				return err
			}
			if strings.Contains(string(content), text) {
				found = append(found, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("search %s: got error %v, want none", folder, err)
		}
	}
	return found
}

// The build secrets reach the build as values of the type of a secret,
// with their names, after the entries of pre-build have their secrets and
// before pre-build runs. A value that the build prints is replaced in the
// standard error, and no value is in the JSON document, in the operation
// log or in another file of the operator machine (cases IMG-014-1,
// IMG-014-2).
//
// Spec: IMG-014, SCT-013, SCT-028, SCT-030
func TestBuild_Secrets(t *testing.T) {
	const first = "token-value-5e6f7a8b"
	const second = "key-value-9c0d1e2f"
	s := secretSite(t, "[token, key]", "pre-build: ["+noting()+"]")
	s.env["SHOP_TOKEN"] = first
	s.env["SHOP_KEY"] = second
	var received []string
	in := invocation{args: []string{"build", "--output", "json"}}
	in.build = func(_ context.Context, request buildRequest) (string, error) {
		for _, one := range request.Secrets {
			received = append(received, one.Name+"="+string(one.Sealed.Reveal()))
		}
		// A build step that prints a value.
		if _, err := request.Output.Write([]byte("#5 0.1 " + first + "\n")); err != nil {
			return "", err
		}
		return builtImage, nil
	}
	notes := filepath.Join(s.project, "notes")
	got := s.run(in)
	if got.class != exit.Success {
		t.Fatalf("build: got the class %d and the code %q, want 0\n%s", got.class, codeOf(got.err), got.stderr)
	}
	if want := []string{"token=" + first, "key=" + second}; !slices.Equal(received, want) {
		t.Errorf("build secrets of the build: got %d of them, want token and key with their values", len(received))
	}
	for _, value := range []string{first, second} {
		if strings.Contains(got.stdout, value) || strings.Contains(got.stderr, value) {
			t.Errorf("output: got a value of a build secret, want none\nstandard output: %s\nstandard error: %s", got.stdout, got.stderr)
		}
		if files := filesHolding(t, value, s.home, s.runtime, s.temporary, s.project); len(files) > 0 {
			t.Errorf("files: got a value of a build secret in %q, want it in no file", files)
		}
	}
	if !strings.Contains(got.stderr, "#5 0.1 [redacted]") {
		t.Errorf("output of the build: got\n%s\nwant the printed value replaced", got.stderr)
	}
	if _, err := os.Stat(notes); err != nil {
		t.Errorf("pre-build: got %v, want the entry run", err)
	}
	if _, err := os.Stat(filepath.Join(s.project, "ran")); err == nil {
		t.Errorf("secret note: got its command run, want no secret resolved that the build does not name")
	}
}

// A build secret that cannot be resolved or delivered ends the command
// with exit class 4 before any entry runs and before the build starts,
// and every such secret is reported (case IMG-014-5). A version that is
// already published resolves no build secret (IMG-027).
//
// Spec: IMG-014, SCT-013, SCT-014, SCT-016
func TestBuild_SecretFailures(t *testing.T) {
	tests := []struct {
		name   string
		listed string
		env    map[string]string
		// code is the code of the error, and empty for a build that
		// succeeds.
		code  exit.Code
		named []string
	}{
		{name: "not_set", listed: "[token, key]", env: map[string]string{"SHOP_KEY": "key-value"}, code: exit.SecretSourceMissing, named: []string{"token"}},
		{name: "both_not_set", listed: "[token, key]", code: exit.SecretSourceMissing, named: []string{"token", "key"}},
		{name: "too_large", listed: "[token]", env: map[string]string{"SHOP_TOKEN": strings.Repeat("a", 64<<10+1)}, code: exit.SecretNotDeliverable, named: []string{"larger than 64 KiB"}},
		{name: "largest", listed: "[token, key]", env: map[string]string{"SHOP_TOKEN": strings.Repeat("a", 64<<10), "SHOP_KEY": "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := secretSite(t, tt.listed, "pre-build: ["+noting()+"]", "finally: ["+noting("OUTCOME", "EXIT_CODE")+"]")
			for name, value := range tt.env {
				s.env[name] = value
			}
			got, notes := s.builds(invocation{args: []string{"build"}}, nil)
			if codeOf(got.err) != string(tt.code) {
				t.Fatalf("build: got the class %d and the code %q, want the code %q\n%s", got.class, codeOf(got.err), tt.code, got.stderr)
			}
			if tt.code == "" {
				if want := []string{"pre-build", "build", "finally|succeeded|0"}; !slices.Equal(notes, want) {
					t.Errorf("steps: got %q, want %q", notes, want)
				}
				return
			}
			if got.class != exit.Refused {
				t.Errorf("build: got the class %d, want 4", got.class)
			}
			if want := []string{"finally|refused|4"}; !slices.Equal(notes, want) {
				t.Errorf("steps: got %q, want %q: no pre-build and no build", notes, want)
			}
			for _, named := range tt.named {
				if !strings.Contains(got.stderr, named) {
					t.Errorf("message: got\n%s\nwant %q named", got.stderr, named)
				}
			}
		})
	}
}

// The values of the build secrets of one build have at most 256 KiB
// together, and a value with a NUL byte cannot be delivered (case
// IMG-014-5). The check holds no value in its message.
//
// Spec: IMG-014, SCT-014
func TestBuildSecrets_Limits(t *testing.T) {
	resolver := resolverOf(t, map[string]string{
		"a": strings.Repeat("a", 64<<10), "b": strings.Repeat("b", 64<<10), "c": strings.Repeat("c", 64<<10),
		"d": strings.Repeat("d", 64<<10), "e": "e-value", "nul": "nul\x00value",
	})
	secrets, failures := buildSecrets([]string{"a", "b", "c", "d", "e", "nul"}, resolver)
	var names []string
	for _, one := range secrets {
		names = append(names, one.Name)
	}
	if want := []string{"a", "b", "c", "d"}; !slices.Equal(names, want) {
		t.Errorf("delivered: got %q, want %q", names, want)
	}
	if len(failures) != 2 {
		t.Fatalf("failures: got %d, want 2", len(failures))
	}
	for i, want := range []string{"the build secret e cannot be delivered to the build: with it the build secrets of the build are larger than 256 KiB together", "the build secret nul cannot be delivered to the build: its value holds a NUL byte"} {
		if failures[i].Message != want || failures[i].Code != exit.SecretNotDeliverable || failures[i].Class != exit.Refused {
			t.Errorf("failure %d: got %q with %q, want %q with secret.not_deliverable", i, failures[i].Message, failures[i].Code, want)
		}
		if strings.Contains(failures[i].Error(), "e-value") || strings.Contains(failures[i].Error(), "nul\x00") {
			t.Errorf("failure %d: got a value in %q, want none", i, failures[i].Error())
		}
	}
}

// resolverOf returns a resolver that has resolved the secrets of values:
// each from an environment variable of its name, and one whose value
// holds a NUL byte from a binary file.
func resolverOf(t *testing.T, values map[string]string) *secret.Resolver {
	t.Helper()
	root := t.TempDir()
	var definitions []secret.Definition
	var names []string
	for name, value := range values {
		names = append(names, name)
		if strings.ContainsRune(value, 0) {
			if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o600); err != nil {
				t.Fatalf("write the file of %s: got error %v, want none", name, err)
			}
			definitions = append(definitions, secret.Definition{Name: name, Kind: secret.SourceFile, Source: name, Format: secret.FormatBinary})
			continue
		}
		definitions = append(definitions, secret.Definition{Name: name, Kind: secret.SourceEnvironment, Source: "VALUE_" + name})
	}
	resolver := secret.NewResolver(secret.Options{
		Definitions: definitions,
		Root:        root,
		Home:        t.TempDir(),
		Lookup: func(variable string) (string, bool) {
			value, found := values[strings.TrimPrefix(variable, "VALUE_")]
			return value, found
		},
		Known: &secret.Set{},
	})
	report, err := resolver.Resolve(context.Background(), names...)
	if err != nil || len(report.Failures) > 0 {
		t.Fatalf("Resolve: got error %v and %d failures, want none", err, len(report.Failures))
	}
	return resolver
}

// config validate checks a build secret whose source is a command and
// does not run the command (case IMG-014-4).
//
// Spec: IMG-014, SCT-011
func TestConfigValidate_BuildSecretCommand(t *testing.T) {
	s := secretSite(t, "[note]", "finally: []")
	if got := s.run(invocation{args: []string{"config", "validate"}}); got.class != exit.Success {
		t.Fatalf("config validate: got the class %d, want 0\n%s", got.class, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(s.project, "ran")); err == nil {
		t.Errorf("secret note: got its command run, want it not run")
	}
}
