package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// moduleText is a module file of the switch module that requires Caddy
// at the given version.
func moduleText(caddy string) string {
	return "module github.com/brmnl/starshift/caddy\n\ngo 1.27.5\n\nrequire (\n\tgithub.com/caddyserver/caddy/v2 " + caddy + "\n\tgo.uber.org/zap v1.28.0\n)\n"
}

// versionText is a source file of the switch module with the given version.
func versionText(version string) string {
	return "package trafficswitch\n\nconst (\n\t// Version is the version of the module.\n\tVersion = \"" + version + "\"\n\tLine = 1\n)\n"
}

// testRepo is a repository of git in a temporary directory, with no
// configuration of the account or of the machine.
type testRepo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, ".gitconfig-none"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	r := &testRepo{t: t, dir: filepath.Join(dir, "repo")}
	r.run(time.Time{}, "init", "--quiet", "--initial-branch=main", r.dir)
	return r
}

// run runs git in the repository, with the time of a commit where the time
// is given.
func (r *testRepo) run(at time.Time, args ...string) string {
	r.t.Helper()
	cmd := exec.CommandContext(r.t.Context(), "git", args...) //nolint:gosec // The program is fixed; the arguments are those of the test.
	if args[0] != "init" {
		cmd = exec.CommandContext(r.t.Context(), "git", append([]string{"-C", r.dir, "-c", "user.name=Test", "-c", "user.email=test@example.test", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...) //nolint:gosec // The program is fixed; the arguments are those of the test.
	}
	cmd.Env = os.Environ()
	if !at.IsZero() {
		stamp := at.Format(time.RFC3339)
		cmd.Env = append(cmd.Env, "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

// commit writes the files and commits them at the given time, and returns
// the commit.
func (r *testRepo) commit(at time.Time, files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		path := filepath.Join(r.dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.run(at, "add", "--all")
	r.run(at, "commit", "--quiet", "--allow-empty", "--message", "change")
	return r.run(time.Time{}, "rev-parse", "HEAD")
}

// firstImage returns the content of the folder caddy of the first commit of
// the tests.
func firstImage() map[string]string {
	return map[string]string{
		"caddy/go.mod":                             moduleText("v2.11.9"),
		"caddy/go.sum":                             "",
		"caddy/Dockerfile":                         "FROM alpine\n",
		"caddy/Caddyfile":                          ":80\n",
		"caddy/cmd/caddy/main.go":                  "package main\n",
		"caddy/trafficswitch/handler.go":           versionText("1.0.0"),
		"caddy/trafficswitch/handler_test.go":      "package trafficswitch\n",
		"caddy/internal/table/table.go":            "package table\n",
		"caddy/vulnerabilities-accepted.txt":       "",
		"caddy/withdrawn-images.txt":               "",
		"caddy/internal/table/testdata/state.json": "{}\n",
	}
}

// firstTime is the time of the first commit of the tests, and laterTime that
// of a later commit.
func firstTime() time.Time { return time.Date(2027, 1, 4, 9, 15, 42, 0, time.UTC) }

func laterTime() time.Time { return firstTime().Add(26 * time.Hour) }

// The precise tag holds the Caddy version, the version of the module and the
// time of the commit that last changed what the image is built from, in UTC.
// A change of a test, of the data of a test or of a file that the build does
// not read changes neither the tag nor the revision.
//
// Spec: DST-043
func TestPlan_NamesTheImageOfTheContent(t *testing.T) {
	r := newRepo(t)
	first := r.commit(firstTime().In(time.FixedZone("CET", 3600)), firstImage())
	r.run(time.Time{}, "tag", "caddy/v1.0.0")
	for _, files := range []map[string]string{
		{"caddy/trafficswitch/handler_test.go": "package trafficswitch\n\n// more\n"},
		{"caddy/internal/table/testdata/state.json": "{\"a\":1}\n"},
		{"caddy/vulnerabilities-accepted.txt": "# none\n"},
		{"caddy/withdrawn-images.txt": "# none\n"},
		{"README.md": "text\n"},
	} {
		r.commit(laterTime(), files)
	}

	got, err := plan(t.Context(), r.dir)
	if err != nil {
		t.Fatalf("plan: got error %v, want none", err)
	}
	want := image{caddy: "2.11.9", module: "1.0.0", line: 1, revision: first, created: firstTime().Truncate(time.Second), moduleTag: "caddy/v1.0.0", moduleTagFound: true}
	if got != want {
		t.Errorf("plan: got %+v, want %+v", got, want)
	}
	if tag := got.tag(); tag != "2.11.9-1.0.0-20270104T0915Z" {
		t.Errorf("precise tag: got %s, want 2.11.9-1.0.0-20270104T0915Z", tag)
	}

	var out bytes.Buffer
	if err := runPlan(t.Context(), &out, r.dir); err != nil {
		t.Fatalf("runPlan: got error %v, want none", err)
	}
	wantOut := "caddy=2.11.9\nmodule=1.0.0\nline=1\nrevision=" + first + "\ncreated=2027-01-04T09:15:42Z\ntag=2.11.9-1.0.0-20270104T0915Z\nmodule-tag=caddy/v1.0.0\nmodule-tag-state=ready\n"
	if out.String() != wantOut {
		t.Errorf("output: got\n%s\nwant\n%s", out.String(), wantOut)
	}
}

// Every change of what the image is built from names a new image: a new
// revision and a new time, and with a new Caddy version a new tag.
//
// Spec: DST-044
func TestPlan_AChangeOfTheContentNamesANewImage(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"caddy_version": {"caddy/go.mod": moduleText("v2.12.0")},
		"checksums":     {"caddy/go.sum": "example.com/a v1.0.0 h1:abc=\n"},
		"base_image":    {"caddy/Dockerfile": "FROM alpine:3.25\n"},
		"configuration": {"caddy/Caddyfile": ":8080\n"},
		"program":       {"caddy/cmd/caddy/main.go": "package main\n\n// more\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.commit(firstTime(), firstImage())
			r.run(time.Time{}, "tag", "caddy/v1.0.0")
			second := r.commit(laterTime(), files)
			got, err := plan(t.Context(), r.dir)
			if err != nil {
				t.Fatalf("plan: got error %v, want none", err)
			}
			if got.revision != second || !got.created.Equal(laterTime()) {
				t.Errorf("plan: got revision %s at %s, want %s at %s", got.revision, got.created, second, laterTime())
			}
			if name == "caddy_version" && got.tag() != "2.12.0-1.0.0-20270105T1115Z" {
				t.Errorf("precise tag: got %s, want 2.12.0-1.0.0-20270105T1115Z", got.tag())
			}
		})
	}
}

// An image is built only for a version of the switch module that its tag
// names, with the source of the module at that tag. Without the tag the plan
// states that it waits; a module that changed after its tag, or a tag outside
// the history, is refused.
//
// Spec: DST-043
func TestPlan_TheTagOfTheModule(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		r := newRepo(t)
		r.commit(firstTime(), firstImage())
		got, err := plan(t.Context(), r.dir)
		if err != nil || got.moduleTagFound || got.moduleTag != "caddy/v1.0.0" {
			t.Errorf("plan: got %+v and error %v, want the tag caddy/v1.0.0 as not found", got, err)
		}
		var out bytes.Buffer
		if err := runPlan(t.Context(), &out, r.dir); err != nil || !strings.Contains(out.String(), "module-tag-state=waiting\n") {
			t.Errorf("runPlan: got %q and error %v, want the state waiting", out.String(), err)
		}
	})
	t.Run("raised_with_its_tag", func(t *testing.T) {
		r := newRepo(t)
		r.commit(firstTime(), firstImage())
		r.run(time.Time{}, "tag", "caddy/v1.0.0")
		r.commit(laterTime(), map[string]string{"caddy/trafficswitch/handler.go": versionText("1.1.0")})
		r.run(time.Time{}, "tag", "caddy/v1.1.0")
		if got, err := plan(t.Context(), r.dir); err != nil || !got.moduleTagFound || got.module != "1.1.0" {
			t.Errorf("plan: got %+v and error %v, want the version 1.1.0 with its tag", got, err)
		}
	})
	t.Run("annotated_tag", func(t *testing.T) {
		r := newRepo(t)
		r.commit(firstTime(), firstImage())
		r.run(time.Time{}, "tag", "--annotate", "--message", "version 1.0.0", "caddy/v1.0.0")
		if got, err := plan(t.Context(), r.dir); err != nil || !got.moduleTagFound {
			t.Errorf("plan: got %+v and error %v, want the annotated tag found", got, err)
		}
	})
	for name, files := range map[string]map[string]string{
		"module_changed":  {"caddy/trafficswitch/handler.go": versionText("1.0.0") + "\nvar x = 1\n"},
		"package_changed": {"caddy/internal/table/table.go": "package table\n\nvar x = 1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.commit(firstTime(), firstImage())
			r.run(time.Time{}, "tag", "caddy/v1.0.0")
			r.commit(laterTime(), files)
			_, err := plan(t.Context(), r.dir)
			if err == nil || !strings.Contains(err.Error(), "changed after the tag caddy/v1.0.0") {
				t.Errorf("plan: got error %v, want the module changed after its tag", err)
			}
		})
	}
	t.Run("tag_outside_the_history", func(t *testing.T) {
		r := newRepo(t)
		r.commit(firstTime(), firstImage())
		r.run(time.Time{}, "switch", "--quiet", "--create", "side")
		r.commit(laterTime(), map[string]string{"other.txt": "x\n"})
		r.run(time.Time{}, "tag", "caddy/v1.0.0")
		r.run(time.Time{}, "switch", "--quiet", "main")
		_, err := plan(t.Context(), r.dir)
		if err == nil || !strings.Contains(err.Error(), "not in the history of HEAD") {
			t.Errorf("plan: got error %v, want the tag outside the history refused", err)
		}
	})
	t.Run("option_as_repository", func(t *testing.T) {
		if _, err := plan(t.Context(), "-C/"); err == nil {
			t.Error("plan: got no error, want an argument with a dash refused")
		}
	})
}

// The run of a tag checks that the tag names a commit of the main branch
// whose switch module has the version of the tag.
//
// Spec: DST-043
func TestTag(t *testing.T) {
	r := newRepo(t)
	r.commit(firstTime(), firstImage())
	r.run(time.Time{}, "tag", "caddy/v1.0.0")
	r.run(time.Time{}, "tag", "caddy/v1.0.1")
	r.run(time.Time{}, "switch", "--quiet", "--create", "side")
	r.commit(laterTime(), map[string]string{"caddy/trafficswitch/handler.go": versionText("1.1.0")})
	r.run(time.Time{}, "tag", "caddy/v1.1.0")
	r.run(time.Time{}, "switch", "--quiet", "main")

	var out bytes.Buffer
	if err := runTag(t.Context(), &out, r.dir, "caddy/v1.0.0", "main"); err != nil || !strings.Contains(out.String(), "whose switch module has the version 1.0.0") {
		t.Errorf("runTag: got %q and error %v, want the tag accepted", out.String(), err)
	}
	for tag, want := range map[string]string{
		"caddy/v1.0.1":  "whose switch module has the version 1.0.0",
		"caddy/v1.1.0":  "which is not a commit of main",
		"caddy/v9.0.0":  "does not exist",
		"caddy/v1.0":    "is not of the form",
		"v1.0.0":        "is not of the form",
		"caddy/v1.0.0x": "is not of the form",
	} {
		t.Run(tag, func(t *testing.T) {
			err := runTag(t.Context(), &bytes.Buffer{}, r.dir, tag, "main")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("runTag: got error %v, want one with %q", err, want)
			}
		})
	}
}

func TestCaddyVersion(t *testing.T) {
	for text, want := range map[string]string{
		moduleText("v2.11.9"):        "2.11.9",
		moduleText("v2.12.0-beta.1"): "2.12.0-beta.1",
		"module x\n\nrequire github.com/caddyserver/caddy/v2 v2.11.9\n": "2.11.9",
	} {
		if got, err := caddyVersion([]byte(text)); err != nil || got != want {
			t.Errorf("caddyVersion: got %q and error %v, want %q", got, err, want)
		}
	}
	for name, text := range map[string]string{
		"pseudo_version": moduleText("v2.11.10-0.20270101120000-0123456789ab"),
		"no_v":           moduleText("2.11.9"),
		"no_caddy":       "module x\n\nrequire go.uber.org/zap v1.28.0\n",
		"other_module":   "module x\n\nrequire github.com/caddyserver/caddy v1.0.0\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := caddyVersion([]byte(text)); err == nil {
				t.Errorf("caddyVersion: got %q and no error, want an error", got)
			}
		})
	}
}

func TestSwitchModuleVersion(t *testing.T) {
	if version, line, err := switchModuleVersion([]byte(versionText("2.3.4"))); err != nil || version != "2.3.4" || line != 2 {
		t.Errorf("switchModuleVersion: got %q, line %d and error %v, want 2.3.4 of line 2", version, line, err)
	}
	for name, text := range map[string]string{
		"no_constant":   "package trafficswitch\n\nconst Line = 1\n",
		"variable":      "package trafficswitch\n\nvar Version = \"1.0.0\"\n",
		"not_a_literal": "package trafficswitch\n\nconst Version = prefix + \"1.0.0\"\n",
		"with_v":        versionText("v1.0.0"),
		"two_numbers":   versionText("1.0"),
		"line_zero":     versionText("0.9.0"),
		"no_go":         "Version = 1.0.0",
	} {
		t.Run(name, func(t *testing.T) {
			if version, _, err := switchModuleVersion([]byte(text)); err == nil {
				t.Errorf("switchModuleVersion: got %q and no error, want an error", version)
			}
		})
	}
}

// The version of the module in the repository is read as the pipeline reads
// it.
func TestSwitchModuleVersion_OfTheRepository(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", versionFile))
	if err != nil {
		t.Fatal(err)
	}
	if version, line, err := switchModuleVersion(content); err != nil || line < 1 {
		t.Errorf("switchModuleVersion of %s: got %q, line %d and error %v, want a version", versionFile, version, line, err)
	}
}

// What the build file copies into the image lies in the paths that the plan
// counts as the content of the image.
//
// Spec: DST-044
func TestContentPaths_HoldWhatTheBuildFileCopies(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "caddy", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	var sources []string
	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || !strings.EqualFold(fields[0], "COPY") || strings.HasPrefix(fields[1], "--from=") {
			continue
		}
		for _, field := range fields[1 : len(fields)-1] {
			if !strings.HasPrefix(field, "--") {
				sources = append(sources, "caddy/"+strings.TrimSuffix(strings.TrimPrefix(field, "./"), "/"))
			}
		}
	}
	if len(sources) == 0 {
		t.Fatal("build file: got no COPY from the build context, want the files of the image")
	}
	for _, source := range sources {
		if !slices.Contains(contentPaths(), source) {
			t.Errorf("the build file copies %s, which the content paths %q do not name", source, contentPaths())
		}
	}
	if !slices.Contains(contentPaths(), "caddy/Dockerfile") {
		t.Error("the content paths do not name the build file")
	}
}

func TestParsePrecise(t *testing.T) {
	for tag, want := range map[string]int{
		"2.11.9-1.0.0-20270104T0915Z":        1,
		"2.12.0-beta.1-2.3.4-20270104T0915Z": 2,
	} {
		if got, ok := parsePrecise(tag); !ok || got.line != want || got.tag != tag {
			t.Errorf("parsePrecise(%q): got %+v and %t, want line %d", tag, got, ok, want)
		}
	}
	for _, tag := range []string{
		"line-1", "latest", "sha256-0123456789abcdef.sig", "2.11.9-1.0.0", "2.11.9-1.0-20270104T0915Z",
		"2.11.9-1.0.0-20270104T0915", "2.11.9-1.0.0-20271304T0915Z", "v2.11.9-1.0.0-20270104T0915Z", "-1.0.0-20270104T0915Z",
	} {
		if got, ok := parsePrecise(tag); ok {
			t.Errorf("parsePrecise(%q): got %+v, want no precise tag", tag, got)
		}
	}
}

// The tag of a line names the newest image of the line that is not withdrawn,
// and never a withdrawn one. Tags of another line or of another form do not
// count.
//
// Spec: DST-043, DST-044
func TestLineTarget(t *testing.T) {
	tags := []string{
		"line-1", "line-2", "sha256-abc.sig",
		"2.11.8-1.0.0-20261220T1000Z",
		"2.11.9-1.0.0-20270104T0915Z",
		"2.11.9-1.1.0-20270110T0800Z",
		"2.12.0-2.0.0-20270201T0000Z",
		"2.11.10-1.1.0-20270110T0800Z",
	}
	tests := []struct {
		name      string
		line      int
		withdrawn []string
		want      string
	}{
		{name: "newest", line: 1, want: "2.11.9-1.1.0-20270110T0800Z"},
		{name: "newest_withdrawn", line: 1, withdrawn: []string{"2.11.9-1.1.0-20270110T0800Z"}, want: "2.11.10-1.1.0-20270110T0800Z"},
		{name: "two_withdrawn", line: 1, withdrawn: []string{"2.11.9-1.1.0-20270110T0800Z", "2.11.10-1.1.0-20270110T0800Z"}, want: "2.11.9-1.0.0-20270104T0915Z"},
		{name: "other_line", line: 2, withdrawn: []string{"2.11.9-1.1.0-20270110T0800Z"}, want: "2.12.0-2.0.0-20270201T0000Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withdrawn := map[string]bool{}
			for _, tag := range tt.withdrawn {
				withdrawn[tag] = true
			}
			if got, err := lineTarget(tags, tt.line, withdrawn); err != nil || got != tt.want {
				t.Errorf("lineTarget: got %q and error %v, want %q", got, err, tt.want)
			}
		})
	}
	t.Run("every_image_withdrawn", func(t *testing.T) {
		if got, err := lineTarget(tags, 2, map[string]bool{"2.12.0-2.0.0-20270201T0000Z": true}); err == nil {
			t.Errorf("lineTarget: got %q and no error, want an error", got)
		}
	})
	t.Run("no_image", func(t *testing.T) {
		if got, err := lineTarget([]string{"line-3"}, 3, nil); err == nil {
			t.Errorf("lineTarget: got %q and no error, want an error", got)
		}
	})
}

// The list of withdrawn images names precise tags, each with a date and a
// reason; anything else is refused, so that a tag written wrongly never
// leaves a faulty image on its line unnoticed.
//
// Spec: DST-044
func TestParseWithdrawn(t *testing.T) {
	got, err := parseWithdrawn([]byte("# Withdrawn images.\n\n2.11.9-1.0.0-20270104T0915Z 2027-01-05 rejects a route\n"))
	if err != nil || len(got) != 1 || !got["2.11.9-1.0.0-20270104T0915Z"] {
		t.Errorf("parseWithdrawn: got %v and error %v, want the one tag", got, err)
	}
	for name, text := range map[string]string{
		"line_tag":   "line-1 2027-01-05 reason\n",
		"no_reason":  "2.11.9-1.0.0-20270104T0915Z 2027-01-05\n",
		"no_date":    "2.11.9-1.0.0-20270104T0915Z rejects a route\n",
		"bad_date":   "2.11.9-1.0.0-20270104T0915Z 2027-02-30 reason\n",
		"twice":      "2.11.9-1.0.0-20270104T0915Z 2027-01-05 a\n2.11.9-1.0.0-20270104T0915Z 2027-01-06 b\n",
		"digest":     "sha256:0123 2027-01-05 reason\n",
		"tag_typo":   "2.11.9-1.0.0-2027014T0915Z 2027-01-05 reason\n",
		"image_name": "ghcr.io/brmnl/starshift-ingress:2.11.9-1.0.0-20270104T0915Z 2027-01-05 reason\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseWithdrawn([]byte(text)); err == nil {
				t.Errorf("parseWithdrawn: got %v and no error, want an error", got)
			}
		})
	}
}

// The list of withdrawn images in the repository is read as the pipeline
// reads it.
//
// Spec: DST-044
func TestParseWithdrawn_OfTheRepository(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "caddy", "withdrawn-images.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseWithdrawn(content); err != nil {
		t.Errorf("caddy/withdrawn-images.txt: %v", err)
	}
}

func TestRunLine(t *testing.T) {
	list := filepath.Join(t.TempDir(), "withdrawn.txt")
	if err := os.WriteFile(list, []byte("2.11.9-1.1.0-20270110T0800Z 2027-01-11 rejects a route\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	in := strings.NewReader("line-1\n2.11.9-1.0.0-20270104T0915Z\n2.11.9-1.1.0-20270110T0800Z\n")
	if err := runLine(in, &out, 1, list); err != nil || out.String() != "2.11.9-1.0.0-20270104T0915Z\n" {
		t.Errorf("runLine: got %q and error %v, want the image before the withdrawn one", out.String(), err)
	}
	if err := runLine(strings.NewReader(""), &out, 0, list); err == nil {
		t.Error("runLine: got no error without a line, want one")
	}
}

// A change of Dependabot is merged without a person only when it raises
// pinned versions below caddy/ and does nothing else.
//
// Spec: DST-044
func TestCheckPins(t *testing.T) {
	const caddyDiff = `diff --git a/caddy/go.mod b/caddy/go.mod
index 1..2 100644
--- a/caddy/go.mod
+++ b/caddy/go.mod
@@ -6 +6 @@ require (
-	github.com/caddyserver/caddy/v2 v2.11.9
+	github.com/caddyserver/caddy/v2 v2.12.0
@@ -20,0 +21 @@ require (
+	github.com/example/new v1.0.0 // indirect
diff --git a/caddy/go.sum b/caddy/go.sum
--- a/caddy/go.sum
+++ b/caddy/go.sum
@@ -1,2 +1,2 @@
-github.com/caddyserver/caddy/v2 v2.11.9 h1:abcDEF+/0=
-github.com/caddyserver/caddy/v2 v2.11.9/go.mod h1:abc=
+github.com/caddyserver/caddy/v2 v2.12.0 h1:xyz=
+github.com/caddyserver/caddy/v2 v2.12.0/go.mod h1:xyz=
`
	const baseDiff = `diff --git a/caddy/Dockerfile b/caddy/Dockerfile
--- a/caddy/Dockerfile
+++ b/caddy/Dockerfile
@@ -17 +17 @@
-FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24@sha256:73cc AS build
+FROM --platform=$BUILDPLATFORM golang:1.27.6-alpine3.24@sha256:81aa AS build
`
	tests := []struct {
		name  string
		names string
		diff  string
		want  []string
	}{
		{name: "caddy_update", names: "M\tcaddy/go.mod\nM\tcaddy/go.sum\n", diff: caddyDiff},
		{name: "base_image_update", names: "M\tcaddy/Dockerfile\n", diff: baseDiff},
		{name: "nothing", want: []string{"the change changes no file"}},
		{
			name: "other_file", names: "M\tcaddy/go.mod\nM\tcaddy/trafficswitch/handler.go\n", diff: caddyDiff,
			want: []string{"the file caddy/trafficswitch/handler.go is changed (M), which holds no pinned version that the change may raise"},
		},
		{
			name: "added_file", names: "A\tcaddy/go.work\n",
			want: []string{"the file caddy/go.work is changed (A), which holds no pinned version that the change may raise"},
		},
		{
			name: "replace", names: "M\tcaddy/go.mod\n",
			diff: "+++ b/caddy/go.mod\n+replace github.com/caddyserver/caddy/v2 => github.com/fork/caddy/v2 v2.12.0\n",
			want: []string{`caddy/go.mod: the line "replace github.com/caddyserver/caddy/v2 => github.com/fork/caddy/v2 v2.12.0" is no pinned version`},
		},
		{
			name: "go_directive", names: "M\tcaddy/go.mod\n", diff: "+++ b/caddy/go.mod\n-go 1.27.5\n+go 1.28.0\n",
			want: []string{`caddy/go.mod: the line "go 1.27.5" is no pinned version`, `caddy/go.mod: the line "go 1.28.0" is no pinned version`},
		},
		{
			name: "toolchain", names: "M\tcaddy/go.mod\n", diff: "+++ b/caddy/go.mod\n+toolchain go1.28.0\n",
			want: []string{`caddy/go.mod: the line "toolchain go1.28.0" is no pinned version`},
		},
		{
			name: "tool", names: "M\tcaddy/go.mod\n", diff: "+++ b/caddy/go.mod\n+tool v1.0.0\n",
			want: []string{`caddy/go.mod: the line "tool v1.0.0" is no pinned version`},
		},
		{
			name: "build_step", names: "M\tcaddy/Dockerfile\n", diff: "+++ b/caddy/Dockerfile\n+RUN wget http://example.test/x\n",
			want: []string{`caddy/Dockerfile: the line "RUN wget http://example.test/x" is no pinned version`},
		},
		{
			name: "checksum_form", names: "M\tcaddy/go.sum\n", diff: "+++ b/caddy/go.sum\n+anything else\n",
			want: []string{`caddy/go.sum: the line "anything else" is no pinned version`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := checkPins(tt.names, tt.diff); !slices.Equal(got, tt.want) {
				t.Errorf("checkPins: got %q, want %q", got, tt.want)
			}
		})
	}
}

// The check reads the change from the commit where the two branches meet,
// so that a change of the main branch after the start of the pull request
// does not count as part of it.
//
// Spec: DST-044
func TestRunPins(t *testing.T) {
	r := newRepo(t)
	r.commit(firstTime(), firstImage())
	r.run(time.Time{}, "switch", "--quiet", "--create", "dependabot")
	r.commit(laterTime(), map[string]string{"caddy/go.mod": moduleText("v2.12.0")})
	r.run(time.Time{}, "switch", "--quiet", "main")
	r.commit(laterTime(), map[string]string{"caddy/trafficswitch/handler.go": versionText("1.0.0") + "\nvar x = 1\n"})

	var out bytes.Buffer
	if err := runPins(context.Background(), &out, r.dir, "main", "dependabot"); err != nil {
		t.Errorf("runPins: got error %v, want the update accepted", err)
	}
	r.run(time.Time{}, "switch", "--quiet", "dependabot")
	r.commit(laterTime(), map[string]string{"caddy/cmd/caddy/main.go": "package main\n\n// more\n"})
	if err := runPins(context.Background(), &out, r.dir, "main", "dependabot"); err == nil || !strings.Contains(err.Error(), "caddy/cmd/caddy/main.go") {
		t.Errorf("runPins: got error %v, want the change of the program refused", err)
	}
	if err := runPins(context.Background(), &out, r.dir, "--output=x", "dependabot"); err == nil {
		t.Error("runPins: got no error, want an argument with a dash refused")
	}
}
