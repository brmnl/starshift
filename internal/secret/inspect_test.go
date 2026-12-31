package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The sources are looked at without a value: a variable for whether it
// is set, a file as it is before it is read, and a command not at all.
// The command of the test would write a marker file.
//
// Spec: OPR-024
func TestInspectSources(t *testing.T) {
	p := newProject(t)
	marker := filepath.Join(p.root, "ran")
	p.script("#!/bin/sh\n: > " + marker + "\n")
	p.write("keys/present.pem", []byte("content-of-the-present-file"), 0o600)
	p.write("keys/open.pem", []byte("content-of-the-open-file"), 0o644)
	if err := os.Mkdir(filepath.Join(p.root, "keys", "folder"), 0o700); err != nil {
		t.Fatalf("create the folder: got error %v, want none", err)
	}
	p.set("API_TOKEN", "value-of-the-variable")
	p.set("EMPTY_TOKEN", "")

	r := p.resolver(
		Definition{Name: "fetched", Kind: SourceCommand, Source: fetcher},
		Definition{Name: "token", Kind: SourceEnvironment, Source: "API_TOKEN"},
		Definition{Name: "empty", Kind: SourceEnvironment, Source: "EMPTY_TOKEN"},
		Definition{Name: "unset", Kind: SourceEnvironment, Source: "MISSING_TOKEN"},
		Definition{Name: "present", Kind: SourceFile, Source: "keys/present.pem"},
		Definition{Name: "absent", Kind: SourceFile, Source: "keys/absent.pem"},
		Definition{Name: "open", Kind: SourceFile, Source: "keys/open.pem"},
		Definition{Name: "folder", Kind: SourceFile, Source: "keys/folder"},
		Definition{Name: "outside", Kind: SourceFile, Source: "../outside.pem"},
	)
	problems := r.InspectSources()

	want := []struct{ name, reason string }{
		{"unset", "the environment variable MISSING_TOKEN is not set"},
		{"absent", "the file keys/absent.pem does not exist"},
		{"open", "the file keys/open.pem has the mode 0644, which grants access to the group or to others"},
		{"folder", "the file keys/folder is a directory, not a regular file"},
		{"outside", "the file ../outside.pem lies outside the project root"},
	}
	if len(problems) != len(want) {
		t.Fatalf("problems: got %d, %+v, want %d", len(problems), problems, len(want))
	}
	for i, problem := range problems {
		if problem.Name != want[i].name || problem.Reason != want[i].reason {
			t.Errorf("problem %d: got the secret %q with the reason %q, want %q with %q", i, problem.Name, problem.Reason, want[i].name, want[i].reason)
		}
		if problem.Cause == "" || problem.Next == "" {
			t.Errorf("problem of %s: got the cause %q and the next action %q, want both", problem.Name, problem.Cause, problem.Next)
		}
		for _, text := range []string{problem.Reason, problem.Cause, problem.Next} {
			if strings.Contains(text, "value-of-the-variable") || strings.Contains(text, "content-of-the") {
				t.Errorf("problem of %s: got %q, want no value of a source", problem.Name, text)
			}
		}
	}
	if !strings.Contains(problems[2].Next, "chmod 600 -- ") {
		t.Errorf("next action of the open file: got %q, want the command that limits the access", problems[2].Next)
	}
	if _, err := os.Lstat(marker); err == nil {
		t.Errorf("command of a secret: got the marker file %s, want no command run", marker)
	}

	// Nothing was resolved: no value is known, and a later resolution
	// reads the source.
	if _, known := r.Value("token"); known {
		t.Errorf("value of token after the inspection: got one, want none before Resolve")
	}
	wantValue(t, r, "token", []byte("value-of-the-variable"))
	wantValue(t, r, "present", []byte("content-of-the-present-file"))
}
