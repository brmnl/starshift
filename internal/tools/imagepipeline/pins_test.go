package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// baseSumText is the file go.sum of the base of the tests of gate G2.
const baseSumText = `github.com/caddyserver/caddy/v2 v2.11.9 h1:abcDEF+/0=
github.com/caddyserver/caddy/v2 v2.11.9/go.mod h1:abc=
go.uber.org/zap v1.28.0 h1:zap=
`

const (
	golangOld = "golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868"
	golangNew = "golang:1.27.6-alpine3.24@sha256:81aa0000000000000000000000000000000000000000000000000000000081aa"
	alpineOld = "alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
	alpineNew = "alpine:3.24.5@sha256:0000000000000000000000000000000000000000000000000000000000000001"

	buildkitOld = "moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c"
	buildkitNew = "moby/buildkit:v0.35.3@sha256:0000000000000000000000000000000000000000000000000000000000000002"
)

// An automatic update passes gate G2 only when it changes the versions of
// modules that the files list already and the tags and digests of the base
// images, and nothing else.
//
// Spec: DST-044
func TestCheckPins(t *testing.T) {
	const caddyDiff = "diff --git a/caddy/go.mod b/caddy/go.mod\n--- a/caddy/go.mod\n+++ b/caddy/go.mod\n@@ -6 +6 @@ require (\n" +
		"-\tgithub.com/caddyserver/caddy/v2 v2.11.9\n+\tgithub.com/caddyserver/caddy/v2 v2.12.0\n" +
		"diff --git a/caddy/go.sum b/caddy/go.sum\n--- a/caddy/go.sum\n+++ b/caddy/go.sum\n@@ -1,2 +1,2 @@\n" +
		"-github.com/caddyserver/caddy/v2 v2.11.9 h1:abcDEF+/0=\n-github.com/caddyserver/caddy/v2 v2.11.9/go.mod h1:abc=\n" +
		"+github.com/caddyserver/caddy/v2 v2.12.0 h1:xyz=\n+github.com/caddyserver/caddy/v2 v2.12.0/go.mod h1:xyz=\n"
	const caddyNames = "M\tcaddy/go.mod\nM\tcaddy/go.sum\n"
	buildkitDiff := func(removed, added string) string {
		return "diff --git a/caddy/buildkit.Dockerfile b/caddy/buildkit.Dockerfile\n--- a/caddy/buildkit.Dockerfile\n+++ b/caddy/buildkit.Dockerfile\n@@ -8 +8 @@\n-" + removed + "\n+" + added + "\n"
	}
	buildDiff := func(removed, added string) string {
		return "diff --git a/caddy/Dockerfile b/caddy/Dockerfile\n--- a/caddy/Dockerfile\n+++ b/caddy/Dockerfile\n@@ -17 +17 @@\n-" + removed + "\n+" + added + "\n"
	}
	tests := []struct {
		name  string
		names string
		diff  string
		want  []string
	}{
		{name: "caddy_update", names: caddyNames, diff: caddyDiff},
		{name: "toolchain_update", names: "M\tcaddy/Dockerfile\n", diff: buildDiff("FROM --platform=$BUILDPLATFORM "+golangOld+" AS build", "FROM --platform=$BUILDPLATFORM "+golangNew+" AS build")},
		{name: "base_update", names: "M\tcaddy/Dockerfile\n", diff: buildDiff("FROM "+alpineOld, "FROM "+alpineNew)},
		{name: "buildkit_update", names: "M\tcaddy/buildkit.Dockerfile\n", diff: buildkitDiff("FROM "+buildkitOld, "FROM "+buildkitNew)},
		{
			name: "other_buildkit", names: "M\tcaddy/buildkit.Dockerfile\n", diff: buildkitDiff("FROM "+buildkitOld, "FROM evil/buildkit:v0.35.3@sha256:0000000000000000000000000000000000000000000000000000000000000003"),
			want: []string{`caddy/buildkit.Dockerfile: the line "FROM evil/buildkit:v0.35.3@sha256:0000000000000000000000000000000000000000000000000000000000000003" changes more than the tag and the digest of "FROM ` + buildkitOld + `"`},
		},
		{name: "nothing", want: []string{"the change changes no file"}},
		{
			name: "workflow", names: caddyNames + "M\t.github/workflows/ci.yml\n", diff: caddyDiff,
			want: []string{"a file outside the allowed list: .github/workflows/ci.yml (M)"},
		},
		{
			name: "checker", names: "M\tinternal/tools/imagepipeline/pins.go\n",
			want: []string{"a file outside the allowed list: internal/tools/imagepipeline/pins.go (M)"},
		},
		{
			name: "added_file", names: "A\tcaddy/go.work\n",
			want: []string{"a file outside the allowed list: caddy/go.work (A)"},
		},
		{
			name: "new_module", names: "M\tcaddy/go.mod\n",
			diff: "+++ b/caddy/go.mod\n+\tgithub.com/example/new v1.0.0 // indirect\n",
			want: []string{"caddy/go.mod: the module github.com/example/new is not listed before the change"},
		},
		{
			name: "removed_module", names: "M\tcaddy/go.mod\n",
			diff: "+++ b/caddy/go.mod\n-\tgo.uber.org/zap v1.28.0\n",
			want: []string{"caddy/go.mod: the module go.uber.org/zap is removed"},
		},
		{
			name: "indirect_mark", names: "M\tcaddy/go.mod\n",
			diff: "+++ b/caddy/go.mod\n-\tgo.uber.org/zap v1.28.0\n+\tgo.uber.org/zap v1.29.0 // indirect\n",
			want: []string{"caddy/go.mod: the requirement of go.uber.org/zap changes beyond its version"},
		},
		{
			name: "replace", names: "M\tcaddy/go.mod\n",
			diff: "+++ b/caddy/go.mod\n+replace github.com/caddyserver/caddy/v2 => github.com/fork/caddy/v2 v2.12.0\n",
			want: []string{`caddy/go.mod: the line "replace github.com/caddyserver/caddy/v2 => github.com/fork/caddy/v2 v2.12.0" is no requirement of a module`},
		},
		{
			name: "go_directive", names: "M\tcaddy/go.mod\n", diff: "+++ b/caddy/go.mod\n-go 1.27.5\n+go 1.28.0\n",
			want: []string{`caddy/go.mod: the line "go 1.27.5" is no requirement of a module`, `caddy/go.mod: the line "go 1.28.0" is no requirement of a module`},
		},
		{
			name: "toolchain_directive", names: "M\tcaddy/go.mod\n", diff: "+++ b/caddy/go.mod\n+toolchain go1.28.0\n",
			want: []string{`caddy/go.mod: the line "toolchain go1.28.0" is no requirement of a module`},
		},
		{
			name: "checksum_of_a_new_module", names: "M\tcaddy/go.sum\n", diff: "+++ b/caddy/go.sum\n+github.com/example/new v1.0.0 h1:new=\n",
			want: []string{"caddy/go.sum: the module github.com/example/new is not listed before the change"},
		},
		{
			name: "checksum_form", names: "M\tcaddy/go.sum\n", diff: "+++ b/caddy/go.sum\n+anything else\n",
			want: []string{`caddy/go.sum: the line "anything else" is no checksum of a module`},
		},
		{
			name: "other_image", names: "M\tcaddy/Dockerfile\n", diff: buildDiff("FROM "+alpineOld, "FROM evil/alpine:3.24.5@sha256:0000000000000000000000000000000000000000000000000000000000000001"),
			want: []string{`caddy/Dockerfile: the line "FROM evil/alpine:3.24.5@sha256:0000000000000000000000000000000000000000000000000000000000000001" changes more than the tag and the digest of "FROM ` + alpineOld + `"`},
		},
		{
			name: "other_stage", names: "M\tcaddy/Dockerfile\n", diff: buildDiff("FROM --platform=$BUILDPLATFORM "+golangOld+" AS build", "FROM "+golangNew+" AS build"),
			want: []string{`caddy/Dockerfile: the line "FROM ` + golangNew + ` AS build" changes more than the tag and the digest of "FROM --platform=$BUILDPLATFORM ` + golangOld + ` AS build"`},
		},
		{
			name: "no_digest", names: "M\tcaddy/Dockerfile\n", diff: buildDiff("FROM "+alpineOld, "FROM alpine:3.24.5"),
			want: []string{`caddy/Dockerfile: the line "FROM alpine:3.24.5" is no line FROM of an image by tag and digest`},
		},
		{
			name: "build_step", names: "M\tcaddy/Dockerfile\n", diff: "+++ b/caddy/Dockerfile\n+RUN wget http://example.test/x\n",
			want: []string{"caddy/Dockerfile: 0 lines are removed and 1 added, not the same lines FROM with new tags and digests"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := checkPins(tt.names, tt.diff, baseSumText); !slices.Equal(got, tt.want) {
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

// The build file and the file that names BuildKit pass the check of their own
// lines FROM, so that an update of them can pass gate G2.
//
// Spec: DST-044
func TestBuildFiles_NameTheirImagesByTagAndDigest(t *testing.T) {
	for file, want := range map[string]int{buildFileName: 2, buildkitFileName: 1} {
		var from []string
		for line := range strings.Lines(repositoryText(t, file)) {
			if strings.HasPrefix(line, "FROM ") {
				from = append(from, strings.TrimSpace(line))
			}
		}
		if len(from) != want {
			t.Errorf("%s: got the lines FROM %q, want %d", file, from, want)
			continue
		}
		if problems := checkBuildFile(file, &changedLines{removed: from, added: from}); len(problems) > 0 {
			t.Errorf("%s: %q", file, problems)
		}
	}
}
