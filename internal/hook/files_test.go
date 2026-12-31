package hook

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A command string that is one word with "/" is looked at as the path of
// a file. Every other command string is not inspected, and nothing runs:
// the script of the test would write a marker file.
//
// Spec: OPR-024
func TestInspectFiles(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	marker := filepath.Join(root, "ran")
	script := []byte("#!/bin/sh\n: > " + marker + "\n")
	writeFile(t, filepath.Join(root, "scripts", "notify.sh"), script, 0o700)
	writeFile(t, filepath.Join(root, "scripts", "plain.sh"), script, 0o600)
	writeFile(t, filepath.Join(outside, "tool"), script, 0o700)
	if err := os.Mkdir(filepath.Join(root, "scripts", "folder"), 0o700); err != nil {
		t.Fatalf("create the folder: got error %v, want none", err)
	}
	if err := os.Symlink(filepath.Join(outside, "tool"), filepath.Join(root, "scripts", "link")); err != nil {
		t.Fatalf("create the link: got error %v, want none", err)
	}
	// The current directory of the test is not the project root.
	t.Chdir(outside)

	declared := map[Point][]Entry{
		PreBuild: {
			local("pre-build[1]", "scripts/notify.sh"),
			local("pre-build[2]", "./scripts/notify.sh"),
			local("pre-build[3]", " scripts/notify.sh\n"),
			local("pre-build[4]", filepath.Join(outside, "tool")),
			local("pre-build[5]", "scripts/link"),
			local("pre-build[6]", ".starshift/hooks/notify.sh"),
			local("pre-build[7]", "scripts/plain.sh"),
			local("pre-build[8]", "scripts/folder"),
			local("pre-build[9]", filepath.Join(outside, "missing")),
		},
		PostBuild: {
			// Command strings that are not inspected.
			local("post-build[1]", "make test"),
			local("post-build[2]", "notify"),
			local("post-build[3]", "scripts/missing.sh --verbose"),
			local("post-build[4]", "\"scripts/missing.sh\""),
			local("post-build[5]", "$HOME/bin/missing"),
			local("post-build[6]", "~/bin/missing"),
			local("post-build[7]", "TOOL=/opt/missing"),
			local("post-build[8]", "scripts/missing.sh;true"),
			local("post-build[9]", "scripts/*.sh"),
			local("post-build[10]", ""),
		},
		PreSwitch: {
			// An entry that runs in a container names no file of the
			// operator machine.
			{ID: "migrate", Run: "bin/migrate", In: InRelease, Service: "web"},
			local("pre-switch[2]", "bin/migrate"),
		},
	}
	got := InspectFiles(root, declared)
	want := []FileProblem{
		{Point: PreBuild, Entry: "pre-build[6]", Path: ".starshift/hooks/notify.sh", Problem: "does not exist"},
		{Point: PreBuild, Entry: "pre-build[7]", Path: "scripts/plain.sh", Problem: "is not executable"},
		{Point: PreBuild, Entry: "pre-build[8]", Path: "scripts/folder", Problem: "is a directory"},
		{Point: PreBuild, Entry: "pre-build[9]", Path: filepath.Join(outside, "missing"), Problem: "does not exist"},
		{Point: PreSwitch, Entry: "pre-switch[2]", Path: "bin/migrate", Problem: "does not exist"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("InspectFiles:\n got %+v\nwant %+v", got, want)
	}
	if _, err := os.Lstat(marker); err == nil {
		t.Errorf("script of a hook entry: got the marker file %s, want nothing run", marker)
	}
	if got := InspectFiles(root, nil); got != nil {
		t.Errorf("InspectFiles without entries: got %+v, want none", got)
	}
}

// The path that a check of the shell looks at is the one by which an
// entry is started, which the requirement names.
//
// Spec: HKS-005, OPR-024
func TestShell(t *testing.T) {
	if got, want := Shell(), "/bin/sh"; got != want {
		t.Errorf("Shell: got %q, want %q", got, want)
	}
	if got := command(t.Context(), "true", t.TempDir(), nil).Path; got != Shell() {
		t.Errorf("program of an entry: got %q, want the path of Shell, %q", got, Shell())
	}
}
