package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// repositoryText returns the content of a file of the repository.
func repositoryText(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// proxyServer answers the file .info of the versions of Caddy that it is
// given, as the module proxy does.
func proxyServer(t *testing.T, releases map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/github.com/caddyserver/caddy/v2/@v/"
		version, found := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, prefix), ".info")
		at, known := releases[version]
		if !strings.HasPrefix(r.URL.Path, prefix) || !found || !known {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"Version": version, "Time": at})
	}))
	t.Cleanup(server.Close)
	return server
}

// The time of a build is the release time of the Caddy version at the
// module proxy, so that every build of the same inputs has the same times.
//
// Spec: DST-043
func TestReleaseTime(t *testing.T) {
	server := proxyServer(t, map[string]string{"v2.11.9": "2026-11-04T23:05:11Z", "v2.11.8": "not a time"})
	got, err := releaseTime(t.Context(), server.Client(), server.URL, "2.11.9")
	if err != nil || !got.Equal(time.Date(2026, 11, 4, 23, 5, 11, 0, time.UTC)) {
		t.Errorf("releaseTime: got %s and error %v, want 2026-11-04T23:05:11Z", got, err)
	}
	for _, version := range []string{"2.11.8", "2.99.0"} {
		if got, err := releaseTime(t.Context(), server.Client(), server.URL, version); err == nil {
			t.Errorf("releaseTime(%s): got %s and no error, want an error", version, got)
		}
	}
}

func TestEscapeModulePath(t *testing.T) {
	if got, err := escapeModulePath("github.com/BurntSushi/toml"); err != nil || got != "github.com/!burnt!sushi/toml" {
		t.Errorf("escapeModulePath: got %q and error %v", got, err)
	}
	if _, err := escapeModulePath("example.com/a!b"); err == nil {
		t.Error("escapeModulePath: got no error for a path with !")
	}
}

func TestRunInputs(t *testing.T) {
	server := proxyServer(t, map[string]string{"v2.11.9": "2026-11-04T23:05:11Z"})
	r := newRepo(t)
	r.commit(firstTime(), firstImage())
	var out bytes.Buffer
	if err := runInputs(t.Context(), &out, r.dir, server.URL); err != nil {
		t.Fatalf("runInputs: %v", err)
	}
	want := "caddy=2.11.9\nmodule=1.0.0\nversion=2.11.9-1.0.0\nsource-date-epoch=1793833511\ncreated=2026-11-04T23:05:11Z\n"
	if out.String() != want {
		t.Errorf("runInputs: got\n%s\nwant\n%s", out.String(), want)
	}
}

// Gate G3: an update to a Caddy version passes only when the version was
// released at least 72 hours before, as the module proxy states it. A change
// that keeps the Caddy version passes.
//
// Spec: DST-044
func TestRunAge(t *testing.T) {
	server := proxyServer(t, map[string]string{"v2.12.0": "2027-01-05T10:00:00Z"})
	r := newRepo(t)
	r.commit(firstTime(), firstImage())
	r.run(time.Time{}, "switch", "--quiet", "--create", "update")
	r.commit(laterTime(), map[string]string{"caddy/go.mod": moduleText("v2.12.0")})
	released := time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		now  time.Time
		pass bool
	}{
		"three_days":         {now: released.Add(72 * time.Hour), pass: true},
		"a_minute_too_early": {now: released.Add(72*time.Hour - time.Minute)},
		"same_day":           {now: released.Add(time.Hour)},
	} {
		t.Run(name, func(t *testing.T) {
			err := runAge(t.Context(), &bytes.Buffer{}, r.dir, "main", "update", server.URL, tt.now)
			if (err == nil) != tt.pass {
				t.Errorf("runAge: got error %v, want passing %t", err, tt.pass)
			}
		})
	}
	t.Run("same_version", func(t *testing.T) {
		if err := runAge(t.Context(), &bytes.Buffer{}, r.dir, "main", "main", server.URL, released); err != nil {
			t.Errorf("runAge: got error %v, want none without a new Caddy version", err)
		}
	})
	t.Run("unknown_version", func(t *testing.T) {
		r.commit(laterTime(), map[string]string{"caddy/go.mod": moduleText("v2.13.0")})
		if err := runAge(t.Context(), &bytes.Buffer{}, r.dir, "main", "update", server.URL, released.Add(1000*time.Hour)); err == nil {
			t.Error("runAge: got no error for a version that the proxy does not know")
		}
	})
}

// officialInfo is the build information of an official program in the
// tests.
func officialInfo() *debug.BuildInfo {
	return &debug.BuildInfo{
		GoVersion: "go1.27.3",
		Path:      "caddy",
		Main:      debug.Module{Path: "caddy", Version: "(devel)"},
		Deps: []*debug.Module{
			{Path: "github.com/caddyserver/caddy/v2", Version: "v2.11.9", Sum: "h1:caddy="},
			{Path: "go.uber.org/zap", Version: "v1.28.0", Sum: "h1:zap="},
		},
		Settings: []debug.BuildSetting{
			{Key: "-buildmode", Value: "exe"},
			{Key: "-compiler", Value: "gc"},
			{Key: "-tags", Value: "nobadger,nomysql,nopgx"},
			{Key: "-trimpath", Value: "true"},
			{Key: "CGO_ENABLED", Value: "0"},
			{Key: "GOARCH", Value: "amd64"},
			{Key: "GOOS", Value: "linux"},
			{Key: "vcs", Value: "git"},
			{Key: "vcs.revision", Value: "0d98caea"},
		},
	}
}

// ourInfo is the build information of the program of the image that matches
// officialInfo.
func ourInfo() *debug.BuildInfo {
	info := officialInfo()
	info.GoVersion = "go1.27.5"
	info.Path = switchModule + "/cmd/caddy"
	info.Main = debug.Module{Path: switchModule, Version: "(devel)"}
	info.Deps = slices.Clone(info.Deps)
	info.Settings = slices.DeleteFunc(slices.Clone(info.Settings), func(s debug.BuildSetting) bool { return strings.HasPrefix(s.Key, "vcs") })
	return info
}

// Gate G5: the program of the image holds every module of the official
// program with the same path, version and checksum, and the switch module as
// the one addition, built with the same settings.
//
// Spec: DST-043
func TestComparePrograms(t *testing.T) {
	if problems := comparePrograms(ourInfo(), officialInfo()); len(problems) > 0 {
		t.Errorf("comparePrograms: got %q, want none", problems)
	}
	tests := []struct {
		name   string
		change func(*debug.BuildInfo)
		want   string
	}{
		{name: "other_version", change: func(i *debug.BuildInfo) {
			i.Deps[1] = &debug.Module{Path: "go.uber.org/zap", Version: "v1.29.0", Sum: "h1:zap="}
		}, want: "the program holds go.uber.org/zap v1.29.0 h1:zap=, the official program go.uber.org/zap v1.28.0 h1:zap="},
		{name: "other_checksum", change: func(i *debug.BuildInfo) {
			i.Deps[1] = &debug.Module{Path: "go.uber.org/zap", Version: "v1.28.0", Sum: "h1:other="}
		}, want: "the program holds go.uber.org/zap v1.28.0 h1:other=, the official program go.uber.org/zap v1.28.0 h1:zap="},
		{name: "added_module", change: func(i *debug.BuildInfo) {
			i.Deps = append(i.Deps, &debug.Module{Path: "example.com/extra", Version: "v1.0.0", Sum: "h1:x="})
		}, want: "the program adds example.com/extra v1.0.0 h1:x="},
		{name: "missing_module", change: func(i *debug.BuildInfo) { i.Deps = i.Deps[:1] }, want: "the program lacks go.uber.org/zap v1.28.0 h1:zap="},
		{name: "replaced_module", change: func(i *debug.BuildInfo) {
			i.Deps[0] = &debug.Module{Path: "github.com/caddyserver/caddy/v2", Version: "v2.11.9", Sum: "h1:caddy=", Replace: &debug.Module{Path: "example.com/fork", Version: "v2.11.9"}}
		}, want: "the program replaces github.com/caddyserver/caddy/v2 with example.com/fork v2.11.9 "},
		{name: "other_main_module", change: func(i *debug.BuildInfo) { i.Main.Path = "example.com/other" }, want: "the main module is example.com/other, not " + switchModule},
		{name: "other_tags", change: func(i *debug.BuildInfo) { i.Settings[2].Value = "" }, want: `the build setting -tags is "", in the official program "nobadger,nomysql,nopgx"`},
		{name: "other_architecture", change: func(i *debug.BuildInfo) { i.Settings[5].Value = "arm64" }, want: `the build setting GOARCH is "arm64", in the official program "amd64"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ours := ourInfo()
			tt.change(ours)
			if problems := comparePrograms(ours, officialInfo()); !slices.Contains(problems, tt.want) {
				t.Errorf("comparePrograms: got %q, want %q among them", problems, tt.want)
			}
		})
	}
}

// The command reads the build information from the files of the programs: a
// program compared with itself fails only in its main module.
func TestRunComparePrograms(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = runComparePrograms(&bytes.Buffer{}, self, self)
	if err == nil || !strings.Contains(err.Error(), "the main module is ") {
		t.Errorf("runComparePrograms: got error %v, want only the main module named", err)
	}
	if err := runComparePrograms(&bytes.Buffer{}, filepath.Join(t.TempDir(), "none"), self); err == nil {
		t.Error("runComparePrograms: got no error for a missing program")
	}
}

// The bill of materials names the image by its digest, the base image, the
// program with its toolchain, and every module with its version and
// checksum, and it depends on its inputs only.
//
// Spec: DST-043
func TestSBOM(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	at := time.Date(2026, 11, 4, 23, 5, 11, 0, time.UTC)
	document, err := sbom(ourInfo(), "ghcr.io/brmnl/starshift-ingress", digest, "alpine:3.24.4@sha256:f59a", at)
	if err != nil {
		t.Fatal(err)
	}
	again, err := sbom(ourInfo(), "ghcr.io/brmnl/starshift-ingress", digest, "alpine:3.24.4@sha256:f59a", at)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(document)
	second, _ := json.Marshal(again)
	if !bytes.Equal(first, second) {
		t.Error("sbom: two documents of the same inputs differ")
	}
	text := string(first)
	for _, want := range []string{
		`"spdxVersion":"SPDX-2.3"`, `"created":"2026-11-04T23:05:11Z"`, `"SPDXID":"SPDXRef-Image"`,
		`"referenceLocator":"pkg:golang/go.uber.org/zap@v1.28.0"`, `"comment":"Go module; checksum h1:zap="`,
		`"referenceLocator":"pkg:golang/stdlib@1.27.5"`, `"name":"alpine:3.24.4@sha256:f59a"`, `"name":"` + switchModule + `"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("sbom: got no %s in %s", want, text)
		}
	}
	if len(document.Packages) != 4+len(ourInfo().Deps) || len(document.Relationships) != len(document.Packages) {
		t.Errorf("sbom: got %d packages and %d relationships", len(document.Packages), len(document.Relationships))
	}
	if _, err := sbom(ourInfo(), "ghcr.io/brmnl/starshift-ingress", "latest", "alpine", at); err == nil {
		t.Error("sbom: got no error for a reference without a digest")
	}
}
