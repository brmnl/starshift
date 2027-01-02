package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testDigests is a file of digests as build.sh writes it.
const testDigests = "index sha256:1111111111111111111111111111111111111111111111111111111111111111\n" +
	"linux/amd64 sha256:2222222222222222222222222222222222222222222222222222222222222222\n" +
	"linux/arm64 sha256:3333333333333333333333333333333333333333333333333333333333333333\n"

// writeRecord writes a record of the gates of a pull request, as the job
// "G7 identical build" of ci.yml keeps it, with the given files, and
// returns its directory.
func writeRecord(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The two updates of the maintainer's example: each pull request is tested
// on the same base, and the main branch holds both after the second merge.
// After the first merge the content is the tree that its pull request
// tested, and the gates of the pull request stand. After the second merge
// the content is a tree that no pull request tested, and the gates run on
// the main branch.
//
// Spec: DST-044
func TestDecideGates_TwoUpdatesMergedCloseTogether(t *testing.T) {
	r := newRepo(t)
	base := r.commit(firstTime(), firstImage())
	r.run(firstTime(), "checkout", "--quiet", "-b", "update-caddy")
	caddyUpdate := r.commit(laterTime(), map[string]string{"caddy/go.mod": moduleText("v2.12.0")})
	r.run(firstTime(), "checkout", "--quiet", "-b", "update-base", base)
	baseUpdate := r.commit(laterTime(), map[string]string{"caddy/Dockerfile": "FROM alpine:3.25\n"})
	testedTree := func(commit string) string { return r.run(firstTime(), "rev-parse", commit+":caddy") }

	// Both pull requests are merged by squashing, one after the other.
	r.run(firstTime(), "checkout", "--quiet", "main")
	afterFirst := r.commit(laterTime(), map[string]string{"caddy/go.mod": moduleText("v2.12.0")})
	afterSecond := r.commit(laterTime(), map[string]string{"caddy/Dockerfile": "FROM alpine:3.25\n"})

	first := writeRecord(t, map[string]string{"tree": testedTree(caddyUpdate) + "\n", "digests": testDigests})
	got, err := decideGates(t.Context(), r.dir, afterFirst, first)
	if err != nil {
		t.Fatalf("decideGates after the first merge: got error %v, want none", err)
	}
	if got.where != gatesPullRequest || got.tree != testedTree(caddyUpdate) {
		t.Errorf("after the first merge: got %+v, want the gates of the pull request and the tree %s", got, testedTree(caddyUpdate))
	}

	second := writeRecord(t, map[string]string{"tree": testedTree(baseUpdate) + "\n", "digests": testDigests})
	got, err = decideGates(t.Context(), r.dir, afterSecond, second)
	if err != nil {
		t.Fatalf("decideGates after the second merge: got error %v, want none", err)
	}
	if got.where != gatesMain || got.tree != testedTree(afterSecond) {
		t.Errorf("after the second merge: got %+v, want the gates on the main branch and the tree %s", got, testedTree(afterSecond))
	}
	if !strings.Contains(got.reason, testedTree(baseUpdate)) || !strings.Contains(got.reason, testedTree(afterSecond)) {
		t.Errorf("reason: got %q, want both trees named", got.reason)
	}
}

// A change outside caddy/ changes no tree: the gates of the pull request
// that last changed the content stand.
//
// Spec: DST-044
func TestDecideGates_AChangeOutsideTheFolderKeepsTheTree(t *testing.T) {
	r := newRepo(t)
	revision := r.commit(firstTime(), firstImage())
	r.commit(laterTime(), map[string]string{"README.md": "text\n"})
	record := writeRecord(t, map[string]string{"tree": r.run(firstTime(), "rev-parse", "HEAD:caddy") + "\n", "digests": testDigests})
	for _, commit := range []string{revision, "HEAD"} {
		got, err := decideGates(t.Context(), r.dir, commit, record)
		if err != nil {
			t.Fatalf("decideGates %s: got error %v, want none", commit, err)
		}
		if got.where != gatesPullRequest {
			t.Errorf("decideGates %s: got %+v, want the gates of the pull request", commit, got)
		}
	}
}

// Without a usable record the gates run on the main branch: the record is
// only ever a reason to test less there, never a reason to publish an
// image that no gate tested.
//
// Spec: DST-044
func TestDecideGates_WithoutAUsableRecordTheGatesRunOnMain(t *testing.T) {
	r := newRepo(t)
	revision := r.commit(firstTime(), firstImage())
	tree := r.run(firstTime(), "rev-parse", "HEAD:caddy")
	otherDigests := strings.Replace(testDigests, "linux/arm64", "linux/riscv64", 1)
	for name, record := range map[string]string{
		"none":                "",
		"missing_directory":   filepath.Join(t.TempDir(), "absent"),
		"no_tree":             writeRecord(t, map[string]string{"digests": testDigests}),
		"no_digests":          writeRecord(t, map[string]string{"tree": tree + "\n"}),
		"empty_tree":          writeRecord(t, map[string]string{"tree": "", "digests": testDigests}),
		"tree_not_a_name":     writeRecord(t, map[string]string{"tree": "caddy\n", "digests": testDigests}),
		"tree_twice":          writeRecord(t, map[string]string{"tree": tree + "\n" + tree + "\n", "digests": testDigests}),
		"tree_in_capitals":    writeRecord(t, map[string]string{"tree": strings.ToUpper(tree) + "\n", "digests": testDigests}),
		"digests_empty":       writeRecord(t, map[string]string{"tree": tree + "\n", "digests": ""}),
		"digests_of_platform": writeRecord(t, map[string]string{"tree": tree + "\n", "digests": otherDigests}),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := decideGates(t.Context(), r.dir, revision, record)
			if err != nil {
				t.Fatalf("decideGates: got error %v, want none", err)
			}
			if got.where != gatesMain || got.tree != tree || got.reason == "" {
				t.Errorf("decideGates: got %+v, want the gates on the main branch with a reason and the tree %s", got, tree)
			}
		})
	}
}

// A revision that does not exist, that has no folder caddy or that git
// would read as an option ends the run: nothing is decided for it.
//
// Spec: DST-044
func TestDecideGates_RefusesARevisionWithoutTheFolder(t *testing.T) {
	r := newRepo(t)
	r.commit(firstTime(), firstImage())
	outside := r.commit(laterTime(), map[string]string{"README.md": "text\n"})
	r.run(firstTime(), "rm", "--quiet", "-r", "caddy")
	r.run(firstTime(), "commit", "--quiet", "-m", "remove")
	record := writeRecord(t, map[string]string{"tree": r.run(firstTime(), "rev-parse", outside+":caddy") + "\n", "digests": testDigests})
	for _, revision := range []string{"", "HEAD", "0000000000000000000000000000000000000000", "--all"} {
		if got, err := decideGates(t.Context(), r.dir, revision, record); err == nil {
			t.Errorf("decideGates %q: got %+v, want an error", revision, got)
		}
	}
	if _, err := decideGates(t.Context(), "-C", outside, record); err == nil {
		t.Error("decideGates with a repository that begins with a dash: got no error, want one")
	}
}

// The output is in the form of the file that GITHUB_OUTPUT names, one line
// for each key, the reason on one line.
//
// Spec: DST-044
func TestRunGates(t *testing.T) {
	r := newRepo(t)
	revision := r.commit(firstTime(), firstImage())
	tree := r.run(firstTime(), "rev-parse", "HEAD:caddy")
	record := writeRecord(t, map[string]string{"tree": tree + "\n", "digests": testDigests})
	for name, tc := range map[string]struct {
		record string
		want   string
	}{
		"pull_request": {record, "gates=pull-request\ntree=" + tree + "\n"},
		"main":         {"", "gates=main\ntree=" + tree + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if err := runGates(t.Context(), &out, r.dir, revision, tc.record); err != nil {
				t.Fatalf("runGates: got error %v, want none", err)
			}
			got, reason, found := strings.Cut(out.String(), "reason=")
			if got != tc.want || !found || reason == "\n" || strings.Count(reason, "\n") != 1 || !strings.HasSuffix(reason, "\n") {
				t.Errorf("output: got\n%s\nwant\n%sreason=<one line>", out.String(), tc.want)
			}
		})
	}
}

// Spec: DST-044
func TestParseDigests(t *testing.T) {
	want := map[string]string{
		"index":       "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"linux/amd64": "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"linux/arm64": "sha256:3333333333333333333333333333333333333333333333333333333333333333",
	}
	got, err := parseDigests([]byte(testDigests))
	if err != nil {
		t.Fatalf("parseDigests: got error %v, want none", err)
	}
	if !maps.Equal(got, want) {
		t.Errorf("parseDigests: got %v, want %v", got, want)
	}
	lines := strings.SplitAfter(testDigests, "\n")
	for name, content := range map[string]string{
		"no_index":        lines[1] + lines[2],
		"no_arm64":        lines[0] + lines[1],
		"twice":           testDigests + lines[2],
		"other_platform":  testDigests + "linux/riscv64 sha256:4444444444444444444444444444444444444444444444444444444444444444\n",
		"short_digest":    strings.Replace(testDigests, "1111111111111111", "11", 1),
		"other_algorithm": strings.Replace(testDigests, "index sha256:", "index sha512:", 1),
		"capitals":        strings.Replace(testDigests, "2222", "AAAA", 1),
		"blank_line":      lines[0] + "\n" + lines[1] + lines[2],
		"carriage_return": strings.ReplaceAll(testDigests, "\n", "\r\n"),
		"two_spaces":      strings.Replace(testDigests, "index ", "index  ", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseDigests([]byte(content)); err == nil {
				t.Errorf("parseDigests: got %v, want an error", got)
			}
		})
	}
}
