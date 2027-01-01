package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	// acceptedModules is the recorded list of accepted modules.
	acceptedModules = "testdata/accepted-modules.txt"
	// moduleRoot is the folder of the module, as the tests of this
	// package see it.
	moduleRoot = "../.."
	// maxDirect is the greatest number of direct runtime dependencies.
	maxDirect = 8
	// listTimeout bounds one run of the Go command.
	listTimeout = 5 * time.Minute
)

// acceptedModule is one line of the list of accepted modules.
type acceptedModule struct {
	path    string
	licence string
	direct  bool
	// origin is the decision record of a direct dependency, or the
	// direct dependency that brings an indirect one.
	origin string
}

// readAccepted reads the list of accepted modules.
func readAccepted(text string) ([]acceptedModule, error) {
	var modules []acceptedModule
	for number, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 4 || (fields[2] != "direct" && fields[2] != "indirect") {
			return nil, fmt.Errorf("line %d: got %q, want a path, a licence, direct or indirect, and the origin", number+1, line)
		}
		if slices.ContainsFunc(modules, func(m acceptedModule) bool { return m.path == fields[0] }) {
			return nil, fmt.Errorf("line %d: %s is listed twice", number+1, fields[0])
		}
		modules = append(modules, acceptedModule{path: fields[0], licence: fields[1], direct: fields[2] == "direct", origin: fields[3]})
	}
	return modules, nil
}

// heldModule is a module that provides a package of the program: its path,
// whether the module file requires it directly, and its folder.
type heldModule struct {
	path   string
	direct bool
	folder string
}

// programModules returns the modules that the program holds on a platform,
// without the module of starshift.
func programModules(ctx context.Context, t *testing.T, platform string) []heldModule {
	t.Helper()
	goos, arch, _ := strings.Cut(platform, "/")
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-mod=readonly", "-deps",
		"-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Indirect}}\t{{.Dir}}{{end}}{{end}}", "--", ".")
	cmd.Env = []string{"GOOS=" + goos, "GOARCH=" + arch, "CGO_ENABLED=0"}
	for _, name := range []string{"PATH", "HOME", "XDG_CACHE_HOME", "TMPDIR", "GOCACHE", "GOMODCACHE", "GOPATH", "GOROOT", "GOPROXY", "GOTOOLCHAIN"} {
		if value, found := os.LookupEnv(name); found {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: got error %v, want none: %s", err, strings.TrimSpace(stderr.String()))
	}
	var modules []heldModule
	for line := range strings.Lines(string(output)) {
		fields := strings.Split(strings.TrimRight(line, "\n"), "\t")
		if len(fields) != 3 || slices.ContainsFunc(modules, func(m heldModule) bool { return m.path == fields[0] }) {
			continue
		}
		modules = append(modules, heldModule{path: fields[0], direct: fields[1] == "false", folder: fields[2]})
	}
	return modules
}

// differences compares the modules of the program with the accepted ones.
func differences(held []heldModule, accepted []acceptedModule) []string {
	var found []string
	for _, module := range held {
		at := slices.IndexFunc(accepted, func(a acceptedModule) bool { return a.path == module.path })
		switch {
		case at < 0:
			found = append(found, "the program holds the module "+module.path+", which is not accepted")
		case accepted[at].direct != module.direct:
			found = append(found, fmt.Sprintf("the module file requires %s directly: %t, and the list states %t", module.path, module.direct, accepted[at].direct))
		}
	}
	for _, module := range accepted {
		if !slices.ContainsFunc(held, func(h heldModule) bool { return h.path == module.path }) {
			found = append(found, "the program does not hold the accepted module "+module.path)
		}
	}
	direct := 0
	for _, module := range held {
		if module.direct {
			direct++
		}
	}
	if direct > maxDirect {
		found = append(found, fmt.Sprintf("the program has %d direct runtime dependencies, and at most %d are allowed", direct, maxDirect))
	}
	return found
}

// licenceTexts returns, for each licence that SEC-030 accepts, a sentence
// that its text holds and no other accepted licence does. The MIT licence
// is told from the ISC licence by its first sentence.
func licenceTexts() map[string]string {
	return map[string]string{
		"Apache-2.0":   "Apache License Version 2.0, January 2004",
		"MIT":          "Permission is hereby granted, free of charge, to any person obtaining a copy of this software",
		"BSD-3-Clause": "Neither the name of",
		"BSD-2-Clause": "Redistributions in binary form must reproduce the above copyright notice",
		"ISC":          "Permission to use, copy, modify, and/or distribute this software for any purpose",
	}
}

// licenceOf returns the text of the licence files of a module, with its
// white space reduced to single spaces.
func licenceOf(t *testing.T, folder string) string {
	t.Helper()
	tree := os.DirFS(folder)
	names, err := fs.Glob(tree, "LICENSE*")
	if err != nil || len(names) == 0 {
		t.Fatalf("licence of the module in %s: got the files %q and error %v, want one", folder, names, err)
	}
	// The first name in the order of the alphabet is the one without a
	// further ending where a module has several.
	content, err := fs.ReadFile(tree, names[0])
	if err != nil {
		t.Fatalf("read the licence: got error %v, want none", err)
	}
	return strings.Join(strings.Fields(string(content)), " ")
}

// The program holds on every platform of DST-001 exactly the modules of
// the recorded list, each under an accepted licence, and at most 8 direct
// dependencies, each with its decision record.
//
// Spec: SEC-030
func TestProgram_HoldsTheAcceptedModules(t *testing.T) {
	content, err := os.ReadFile(acceptedModules)
	if err != nil {
		t.Fatalf("read the list: got error %v, want none", err)
	}
	accepted, err := readAccepted(string(content))
	if err != nil {
		t.Fatalf("%s: got error %v, want none", acceptedModules, err)
	}
	for _, module := range accepted {
		if licenceTexts()[module.licence] == "" {
			t.Errorf("licence of %s: got %s, want one that SEC-030 accepts", module.path, module.licence)
		}
		if module.direct {
			record, err := fs.ReadFile(os.DirFS(moduleRoot), module.origin)
			if err != nil || !strings.Contains(string(record), module.path) {
				t.Errorf("decision record of %s: got %s with error %v, want a record that names the module", module.path, module.origin, err)
			}
		} else if !slices.ContainsFunc(accepted, func(m acceptedModule) bool { return m.direct && m.path == module.origin }) {
			t.Errorf("origin of %s: got %s, want a direct dependency of the list", module.path, module.origin)
		}
	}
	for _, platform := range []string{"linux/amd64", "linux/arm64", "darwin/arm64"} {
		t.Run(strings.ReplaceAll(platform, "/", "_"), func(t *testing.T) {
			held := programModules(t.Context(), t, platform)
			for _, difference := range differences(held, accepted) {
				t.Errorf("%s: %s (SEC-030; %s)", platform, difference, acceptedModules)
			}
			for _, module := range held {
				at := slices.IndexFunc(accepted, func(a acceptedModule) bool { return a.path == module.path })
				if at < 0 {
					continue
				}
				if text := licenceOf(t, module.folder); !strings.Contains(text, licenceTexts()[accepted[at].licence]) {
					t.Errorf("licence of %s: got a text without the words of %s, want the licence of the list", module.path, accepted[at].licence)
				}
			}
		})
	}
}

// Spec: SEC-030
func TestDifferences(t *testing.T) {
	accepted := []acceptedModule{{path: "example.com/a", direct: true}, {path: "example.com/b"}}
	var many []heldModule
	var manyAccepted []acceptedModule
	for i := range maxDirect + 1 {
		path := fmt.Sprintf("example.com/m%d", i)
		many = append(many, heldModule{path: path, direct: true})
		manyAccepted = append(manyAccepted, acceptedModule{path: path, direct: true})
	}
	tests := []struct {
		name     string
		held     []heldModule
		accepted []acceptedModule
		want     []string
	}{
		{name: "equal", held: []heldModule{{path: "example.com/a", direct: true}, {path: "example.com/b"}}, accepted: accepted},
		{
			name: "module_that_is_not_accepted", accepted: accepted,
			held: []heldModule{{path: "example.com/a", direct: true}, {path: "example.com/b"}, {path: "example.com/c"}},
			want: []string{"the program holds the module example.com/c, which is not accepted"},
		},
		{
			name: "module_that_is_gone", accepted: accepted, held: []heldModule{{path: "example.com/a", direct: true}},
			want: []string{"the program does not hold the accepted module example.com/b"},
		},
		{
			name: "module_that_became_direct", accepted: accepted,
			held: []heldModule{{path: "example.com/a", direct: true}, {path: "example.com/b", direct: true}},
			want: []string{"the module file requires example.com/b directly: true, and the list states false"},
		},
		{
			name: "too_many_direct_dependencies", accepted: manyAccepted, held: many,
			want: []string{"the program has 9 direct runtime dependencies, and at most 8 are allowed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := differences(tt.held, tt.accepted); !slices.Equal(got, tt.want) {
				t.Errorf("differences: got %q, want %q", got, tt.want)
			}
		})
	}
}
