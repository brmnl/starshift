package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	// releaseTags are the build tags of the official program of Caddy, as
	// its release configuration states them. They leave three database
	// drivers out of the program.
	releaseTags = "nobadger,nomysql,nopgx"
	// officialModules lists the Go modules of the official program of the
	// Caddy version that the module file names: one line for each module,
	// with its path, its version and its checksum, as "caddy build-info"
	// of the official image prints them. The file is written new when the
	// Caddy version changes.
	officialModules = "testdata/official-modules.txt"
	// thisModule is the path of the Go module of this folder.
	thisModule = "github.com/brmnl/starshift/caddy"
	// listTimeout bounds one run of the Go command.
	listTimeout = 5 * time.Minute
)

// programModules returns the Go modules that provide a package of the
// program for linux on the given architecture, in the form of the file
// officialModules, without the module of this folder.
func programModules(ctx context.Context, t *testing.T, arch string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-mod=readonly", "-deps", "-tags", releaseTags,
		"-f", "{{with .Module}}{{.Path}} {{.Version}} {{.Sum}}{{end}}", "--", ".")
	cmd.Env = []string{"GOOS=linux", "GOARCH=" + arch, "CGO_ENABLED=0"}
	for _, name := range []string{"PATH", "HOME", "XDG_CACHE_HOME", "TMPDIR", "GOCACHE", "GOMODCACHE", "GOPATH", "GOROOT", "GOPROXY", "GOTOOLCHAIN"} {
		if value, found := os.LookupEnv(name); found {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	var modules []string
	for line := range strings.Lines(string(output)) {
		line = strings.TrimSpace(line)
		// The standard library has no module, and the module of this
		// folder has no version.
		if line == "" || line == thisModule || strings.HasPrefix(line, thisModule+" ") {
			continue
		}
		modules = append(modules, line)
	}
	slices.Sort(modules)
	return slices.Compact(modules)
}

// The program holds the Go modules of the official program of the same Caddy
// version, at the same versions and with the same checksums, and the switch
// module as the only addition.
//
// Spec: SEC-030
func TestProgram_HoldsTheModulesOfTheOfficialProgram(t *testing.T) {
	content, err := os.ReadFile(officialModules)
	if err != nil {
		t.Fatal(err)
	}
	var official []string
	for line := range strings.Lines(string(content)) {
		if line = strings.TrimSpace(line); line != "" {
			official = append(official, line)
		}
	}
	slices.Sort(official)
	if len(official) == 0 || !slices.ContainsFunc(official, func(line string) bool {
		return strings.HasPrefix(line, "github.com/caddyserver/caddy/v2 ")
	}) {
		t.Fatalf("%s: got %d modules without Caddy, want the list of the official program", officialModules, len(official))
	}
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			got := programModules(t.Context(), t, arch)
			for _, module := range got {
				if _, found := slices.BinarySearch(official, module); !found {
					t.Errorf("module of the program that the official program does not hold: %s", module)
				}
			}
			for _, module := range official {
				if _, found := slices.BinarySearch(got, module); !found {
					t.Errorf("module of the official program that the program does not hold: %s", module)
				}
			}
		})
	}
}

// The build file of the image builds the program with the settings of the
// official program: its build tags, without cgo and without the paths of the
// build machine.
func TestBuildFile_UsesTheSettingsOfTheOfficialProgram(t *testing.T) {
	content, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"-tags " + releaseTags, "-trimpath", "CGO_ENABLED=0", "-mod=readonly", `-ldflags "-s -w"`, "./cmd/caddy"} {
		if !strings.Contains(string(content), setting) {
			t.Errorf("build file of the image: got no %q, want the setting of the official program", setting)
		}
	}
}
