package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

const specFixture = "# 06. Ingress\n" +
	"\n" +
	"Requirements have this form:\n" +
	"\n" +
	"```\n" +
	"### ING-099 Example in a code block\n" +
	"**Tier:** Core\n" +
	"```\n" +
	"\n" +
	"### ING-001 Shared ingress\n" +
	"**Tier:** Core\n" +
	"The ingress shall be shared.\n" +
	"\n" +
	"### ING-002 Image\n" +
	"\n" +
	"**Tier:** Core\n" +
	"\n" +
	"### ING-003 Metrics\n" +
	"**Tier:** Release 1\n"

// testFile returns a test file with one test under the given comment lines.
func testFile(comments ...string) string {
	return "package x\n\nimport \"testing\"\n\n" + strings.Join(comments, "\n") + "\nfunc TestX(t *testing.T) {}\n"
}

func messages(problems []problem) []string {
	var all []string
	for _, p := range problems {
		all = append(all, p.String())
	}
	return all
}

func TestParseRequirements(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		want         map[string]string
		wantProblems []string
	}{
		{
			name:    "tiers_and_code_block",
			content: specFixture,
			want:    map[string]string{"ING-001": "Core", "ING-002": "Core", "ING-003": "Release 1"},
		},
		{
			name:         "missing_tier",
			content:      "### ING-001 Shared ingress\nThe ingress shall be shared.\n",
			want:         map[string]string{},
			wantProblems: []string{"docs/spec/06-ingress.md:1: requirement ING-001 has no tier line"},
		},
		{
			name:         "missing_tier_at_the_end",
			content:      "### ING-001 Shared ingress\n",
			want:         map[string]string{},
			wantProblems: []string{"docs/spec/06-ingress.md:1: requirement ING-001 has no tier line"},
		},
		{
			name:         "unknown_tier",
			content:      "### ING-001 Shared ingress\n**Tier:** Later\n",
			want:         map[string]string{},
			wantProblems: []string{`docs/spec/06-ingress.md:2: requirement ING-001 has the unknown tier "Later"`},
		},
		{
			name:         "defined_twice",
			content:      "### ING-001 Shared ingress\n**Tier:** Core\n### ING-001 Again\n**Tier:** Core\n",
			want:         map[string]string{"ING-001": "Core"},
			wantProblems: []string{"docs/spec/06-ingress.md:3: requirement ING-001 is defined more than once"},
		},
		{
			name:    "other_headings",
			content: "## 1. Ingress\n### Not a requirement\n#### ING-004 Too deep\n### ING-5 Short number\n",
			want:    map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := map[string]string{}
			problems := messages(parseRequirements("docs/spec/06-ingress.md", []byte(tt.content), got))
			if len(got) != len(tt.want) {
				t.Errorf("requirements: got %v, want %v", got, tt.want)
			}
			for id, tier := range tt.want {
				if got[id] != tier {
					t.Errorf("tier of %s: got %q, want %q", id, got[id], tier)
				}
			}
			if !slices.Equal(problems, tt.wantProblems) {
				t.Errorf("problems: got %q, want %q", problems, tt.wantProblems)
			}
		})
	}
}

func TestParseTestFile(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		want         map[string][]string
		wantProblems []string
	}{
		{
			name:    "one_identifier",
			content: testFile("// Spec: ING-001"),
			want:    map[string][]string{"ING-001": {"x_test.go:5"}},
		},
		{
			name:    "several_identifiers",
			content: testFile("// Spec: ING-001, ING-002", "// Spec: ING-003"),
			want:    map[string][]string{"ING-001": {"x_test.go:5"}, "ING-002": {"x_test.go:5"}, "ING-003": {"x_test.go:6"}},
		},
		{
			name:    "text_in_a_string_is_no_comment",
			content: "package x\n\nconst fixture = \"// Spec: ING-001\"\n",
			want:    map[string][]string{},
		},
		{
			name:         "case_number_in_place_of_a_requirement",
			content:      testFile("// Spec: ING-001-2"),
			want:         map[string][]string{},
			wantProblems: []string{`x_test.go:5: comment "// Spec: ING-001-2" does not have the form "// Spec: XXX-000"`},
		},
		{
			name:         "other_spelling",
			content:      testFile("//spec: ING-001"),
			want:         map[string][]string{},
			wantProblems: []string{`x_test.go:5: comment "//spec: ING-001" does not have the form "// Spec: XXX-000"`},
		},
		{
			name:         "no_identifier",
			content:      testFile("// Spec:"),
			want:         map[string][]string{},
			wantProblems: []string{`x_test.go:5: comment "// Spec:" does not have the form "// Spec: XXX-000"`},
		},
		{
			name:    "other_comment",
			content: testFile("// Specification of the ingress."),
			want:    map[string][]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := map[string][]string{}
			found, err := parseTestFile("x_test.go", []byte(tt.content), got)
			if err != nil {
				t.Fatalf("parseTestFile: got error %v, want none", err)
			}
			if len(got) != len(tt.want) {
				t.Errorf("tests: got %v, want %v", got, tt.want)
			}
			for id, places := range tt.want {
				if !slices.Equal(got[id], places) {
					t.Errorf("places of %s: got %v, want %v", id, got[id], places)
				}
			}
			if problems := messages(found); !slices.Equal(problems, tt.wantProblems) {
				t.Errorf("problems: got %q, want %q", problems, tt.wantProblems)
			}
		})
	}
}

func TestParsePending(t *testing.T) {
	tests := []struct {
		name         string
		content      string
		want         map[string]bool
		wantProblems []string
	}{
		{
			name:    "entries_comments_and_empty_lines",
			content: "# Not complete.\n\nING-001\nING-002 partial\n",
			want:    map[string]bool{"ING-001": false, "ING-002": true},
		},
		{name: "empty", content: "", want: map[string]bool{}},
		{
			name:         "not_in_ascending_order",
			content:      "ING-002\nING-001\n",
			want:         map[string]bool{"ING-001": false, "ING-002": false},
			wantProblems: []string{pendingFile + ":2: ING-001 is not in ascending order or is listed twice"},
		},
		{
			name:         "listed_twice",
			content:      "ING-001\nING-001 partial\n",
			want:         map[string]bool{"ING-001": true},
			wantProblems: []string{pendingFile + ":2: ING-001 is not in ascending order or is listed twice"},
		},
		{
			name:         "other_text",
			content:      "ING-001 done\n ING-002\n",
			want:         map[string]bool{},
			wantProblems: []string{pendingFile + `:1: line "ING-001 done" is neither "XXX-000" nor "XXX-000 partial"`, pendingFile + `:2: line " ING-002" is neither "XXX-000" nor "XXX-000 partial"`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := parsePending([]byte(tt.content))
			if len(got) != len(tt.want) {
				t.Errorf("entries: got %v, want %v", got, tt.want)
			}
			for id, partial := range tt.want {
				if value, listed := got[id]; !listed || value != partial {
					t.Errorf("entry %s: got partial %t (listed: %t), want partial %t", id, value, listed, partial)
				}
			}
			if problems := messages(found); !slices.Equal(problems, tt.wantProblems) {
				t.Errorf("problems: got %q, want %q", problems, tt.wantProblems)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	tiers := map[string]string{"ING-001": "Core", "ING-002": "Core", "ING-003": "Release 1"}
	tests := []struct {
		name    string
		tests   map[string][]string
		pending map[string]bool
		want    []string
	}{
		{
			name:    "every_core_requirement_tested_or_listed",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}},
			pending: map[string]bool{"ING-002": false},
		},
		{
			name:    "partial_requirement_with_a_test",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}, "ING-002": {"a_test.go:9"}},
			pending: map[string]bool{"ING-002": true},
		},
		{
			name:    "release_1_requirement_needs_no_test",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}, "ING-002": {"a_test.go:9"}, "ING-003": {"a_test.go:12"}},
			pending: map[string]bool{},
		},
		{
			name:    "core_requirement_without_test_and_not_listed",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}},
			pending: map[string]bool{},
			want:    []string{"docs/spec: Core requirement ING-002 has no test and is not listed in " + pendingFile},
		},
		{
			name:    "comment_names_no_requirement",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}, "ING-002": {"a_test.go:9"}, "ING-777": {"a_test.go:14", "b_test.go:3"}},
			pending: map[string]bool{},
			want:    []string{"a_test.go:14: the comment names ING-777, which is no requirement", "b_test.go:3: the comment names ING-777, which is no requirement"},
		},
		{
			name:    "listed_requirement_has_a_test",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}, "ING-002": {"a_test.go:9"}},
			pending: map[string]bool{"ING-002": false},
			want:    []string{pendingFile + `: ING-002 has a test (a_test.go:9): mark it "partial", or remove it when all its cases are covered`},
		},
		{
			name:    "partial_requirement_without_a_test",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}},
			pending: map[string]bool{"ING-002": true},
			want:    []string{pendingFile + `: ING-002 is marked "partial" and has no test`},
		},
		{
			name:    "listed_identifier_is_no_core_requirement",
			tests:   map[string][]string{"ING-001": {"a_test.go:5"}, "ING-002": {"a_test.go:9"}},
			pending: map[string]bool{"ING-003": false, "ING-777": false},
			want: []string{
				pendingFile + ": ING-003 is a Release 1 requirement; the list holds Core requirements only",
				pendingFile + ": ING-777 is no requirement",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := messages(check(state{tiers: tiers, tests: tt.tests, pending: tt.pending}))
			if !slices.Equal(got, tt.want) {
				t.Errorf("problems:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	tests := []struct {
		name    string
		base    state
		current state
		want    []string
	}{
		{
			name:    "list_shrank",
			base:    state{tiers: map[string]string{"ING-001": "Core", "ING-002": "Core"}, pending: map[string]bool{"ING-001": false, "ING-002": false}},
			current: state{pending: map[string]bool{"ING-002": true}},
		},
		{
			name:    "entry_for_a_new_requirement",
			base:    state{tiers: map[string]string{"ING-001": "Core"}, pending: map[string]bool{"ING-001": false}},
			current: state{pending: map[string]bool{"ING-001": false, "ING-049": false}},
		},
		{
			name:    "entry_for_a_requirement_that_became_core",
			base:    state{tiers: map[string]string{"ING-001": "Core", "ING-003": "Release 1"}, pending: map[string]bool{}},
			current: state{pending: map[string]bool{"ING-003": false}},
		},
		{
			name:    "entry_added_for_a_complete_requirement",
			base:    state{tiers: map[string]string{"ING-001": "Core", "ING-002": "Core"}, pending: map[string]bool{"ING-002": false}},
			current: state{pending: map[string]bool{"ING-001": true, "ING-002": false}},
			want:    []string{pendingFile + ": ING-001 was added to the list; the list only shrinks"},
		},
		{
			name:    "entry_lost_its_mark",
			base:    state{tiers: map[string]string{"ING-001": "Core"}, pending: map[string]bool{"ING-001": true}},
			current: state{pending: map[string]bool{"ING-001": false}},
			want:    []string{pendingFile + `: ING-001 lost its mark "partial"; the list only shrinks`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := messages(compare(tt.base, tt.current))
			if !slices.Equal(got, tt.want) {
				t.Errorf("problems:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestReadState(t *testing.T) {
	tests := []struct {
		name        string
		tree        fstest.MapFS
		wantSummary string
		want        []string
		wantError   bool
	}{
		{
			name: "consistent_tree",
			tree: fstest.MapFS{
				"docs/spec/06-ingress.md":             {Data: []byte(specFixture)},
				"internal/ingress/ingress_test.go":    {Data: []byte(testFile("// Spec: ING-001"))},
				"internal/ingress/testdata/x_test.go": {Data: []byte(testFile("// Spec: ING-777"))},
				".cache/x_test.go":                    {Data: []byte(testFile("// Spec: ING-777"))},
				pendingFile:                           {Data: []byte("ING-002\n")},
			},
			wantSummary: "Core: 2 requirements, 1 complete, 0 partial, 1 without a test.\nRelease 1: 1 requirements, 0 with a test.",
		},
		{
			name: "no_list",
			tree: fstest.MapFS{
				"docs/spec/06-ingress.md":          {Data: []byte(specFixture)},
				"internal/ingress/ingress_test.go": {Data: []byte(testFile("// Spec: ING-001"))},
			},
			wantSummary: "Core: 2 requirements, 1 complete, 0 partial, 1 without a test.\nRelease 1: 1 requirements, 0 with a test.",
			want:        []string{"docs/spec: Core requirement ING-002 has no test and is not listed in " + pendingFile},
		},
		{
			name:      "no_specification",
			tree:      fstest.MapFS{"internal/ingress/ingress_test.go": {Data: []byte(testFile("// Spec: ING-001"))}},
			wantError: true,
		},
		{
			name: "test_file_that_does_not_parse",
			tree: fstest.MapFS{
				"docs/spec/06-ingress.md":          {Data: []byte(specFixture)},
				"internal/ingress/ingress_test.go": {Data: []byte("package")},
			},
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			current, found, err := readState(tt.tree)
			if (err != nil) != tt.wantError {
				t.Fatalf("readState: got error %v, want an error: %t", err, tt.wantError)
			}
			if err != nil {
				return
			}
			got := messages(append(found, check(current)...))
			if !slices.Equal(got, tt.want) {
				t.Errorf("problems:\n got %q\nwant %q", got, tt.want)
			}
			if summary := summarise(current); summary != tt.wantSummary {
				t.Errorf("summary:\n got %q\nwant %q", summary, tt.wantSummary)
			}
		})
	}
}

// The release workflow runs the tests of SEC-027 from this list, so a test
// that names the requirement is listed, and a comment that the list would
// miss fails.
func TestListTests(t *testing.T) {
	const integration = "//go:build integration\n\n"
	body := "package x\n\nimport \"testing\"\n\n" +
		"// Spec: SEC-027, SEC-011\nfunc TestA(t *testing.T) {}\n\n" +
		"func TestB(t *testing.T) {\n\t// Spec: SEC-0270\n\tt.Run(\"c\", func(t *testing.T) {\n\t\t// Spec: SEC-027\n\t})\n}\n\n" +
		"// Spec: SEC-032\nfunc FuzzC(f *testing.F) {}\n\n" +
		"// Spec: SEC-027\nfunc TestA2(t *testing.T) {}\n"
	tests := []struct {
		name      string
		tree      fstest.MapFS
		id        string
		want      []string
		wantError bool
	}{
		{
			name: "doc_comment_and_body",
			tree: fstest.MapFS{"internal/x/x_test.go": {Data: []byte(body)}},
			id:   "SEC-027",
			want: []string{"./internal/x TestA", "./internal/x TestA2", "./internal/x TestB"},
		},
		{
			name: "fuzz_function",
			tree: fstest.MapFS{"internal/x/x_test.go": {Data: []byte(body)}},
			id:   "SEC-032",
			want: []string{"./internal/x FuzzC"},
		},
		{
			name: "integration_tag",
			tree: fstest.MapFS{
				"internal/y/y_test.go":          {Data: []byte(integration + testFile("// Spec: SEC-027"))},
				"internal/z/z_test.go":          {Data: []byte("//go:build !integration\n\n" + testFile("// Spec: SEC-027"))},
				"internal/y/testdata/x_test.go": {Data: []byte(testFile("// Spec: SEC-027"))},
			},
			id:   "SEC-027",
			want: []string{"./internal/y TestX integration", "./internal/z TestX"},
		},
		{
			name:      "comment_outside_a_test",
			tree:      fstest.MapFS{"internal/x/x_test.go": {Data: []byte("package x\n\n// Spec: SEC-027\nvar cases = 1\n")}},
			id:        "SEC-027",
			wantError: true,
		},
		{
			name:      "no_identifier",
			tree:      fstest.MapFS{},
			id:        "SEC-27",
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := listTests(tt.tree, tt.id)
			if (err != nil) != tt.wantError {
				t.Fatalf("listTests: got error %v, want an error: %t", err, tt.wantError)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("listTests: got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRun_Base(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	// A hook, or a command of a rebase, runs with variables that name the
	// repository it belongs to. They must not reach the commands of this
	// test, which would then change that repository.
	elsewhere := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(elsewhere, "other.git"))
	t.Setenv("GIT_WORK_TREE", elsewhere)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(elsewhere, "index"))
	t.Cleanup(func() {
		if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
			t.Errorf("directory named by the git variables: got %d entries (error %v), want it untouched", len(entries), err)
		}
	})
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatalf("create the directory of %s: got error %v, want none", name, err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", name, err)
		}
	}
	commit := func(message string) {
		t.Helper()
		for _, args := range [][]string{
			{"add", "--all"},
			{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "--message", message},
		} {
			if _, err := git(context.Background(), root, args...); err != nil {
				t.Fatalf("git %s: got error %v, want none", args[0], err)
			}
		}
	}
	if _, err := git(context.Background(), root, "init", "--quiet", "--initial-branch", "main"); err != nil {
		t.Fatalf("git init: got error %v, want none", err)
	}

	write("docs/spec/06-ingress.md", specFixture)
	commit("specification")
	write("internal/ingress/ingress_test.go", testFile("// Spec: ING-001"))
	write(pendingFile, "ING-002\n")
	commit("list")

	tests := []struct {
		name        string
		pending     string
		testFile    string
		base        string
		want        []string
		wantSummary string
		wantError   bool
	}{
		{name: "unchanged_list", pending: "ING-002\n", testFile: testFile("// Spec: ING-001"), base: "HEAD"},
		{name: "entry_became_partial", pending: "ING-002 partial\n", testFile: testFile("// Spec: ING-001, ING-002"), base: "HEAD"},
		{
			name: "entry_added", pending: "ING-001\nING-002\n", testFile: testFile(), base: "HEAD",
			want: []string{pendingFile + ": ING-001 was added to the list; the list only shrinks"},
		},
		{
			name: "base_without_a_list", pending: "ING-001\nING-002\n", testFile: testFile(), base: "HEAD~1",
			wantSummary: "The base commit has no list; the list is not compared.",
		},
		{name: "no_base", pending: "ING-001\nING-002\n", testFile: testFile(), base: ""},
		{name: "base_that_is_no_commit", pending: "ING-002\n", testFile: testFile("// Spec: ING-001"), base: "no-such-commit", wantError: true},
		{name: "base_that_looks_like_an_option", pending: "ING-002\n", testFile: testFile("// Spec: ING-001"), base: "--all", wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			write(pendingFile, tt.pending)
			write("internal/ingress/ingress_test.go", tt.testFile)
			problems, summary, err := run(context.Background(), root, tt.base)
			if (err != nil) != tt.wantError {
				t.Fatalf("run: got error %v, want an error: %t", err, tt.wantError)
			}
			if got := messages(problems); !slices.Equal(got, tt.want) {
				t.Errorf("problems:\n got %q\nwant %q", got, tt.want)
			}
			if !strings.Contains(summary, tt.wantSummary) {
				t.Errorf("summary: got %q, want it to contain %q", summary, tt.wantSummary)
			}
		})
	}
}

func TestWithoutGitVariables(t *testing.T) {
	tests := []struct {
		name        string
		environment []string
		want        []string
	}{
		{name: "no_variable", environment: nil, want: []string{}},
		{
			name:        "git_variables_are_left_out",
			environment: []string{"PATH=/usr/bin", "GIT_DIR=/a/.git", "HOME=/home/x", "GIT_INDEX_FILE=/a/index", "GITHUB_SHA=abc", "EDITOR=git_editor"},
			want:        []string{"PATH=/usr/bin", "HOME=/home/x", "GITHUB_SHA=abc", "EDITOR=git_editor"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withoutGitVariables(tt.environment); !slices.Equal(got, tt.want) {
				t.Errorf("withoutGitVariables: got %q, want %q", got, tt.want)
			}
		})
	}
}
