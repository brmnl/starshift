package rules

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// quiet is a package that must not reach code that acts on the world.
type quiet struct {
	pkg string
	// forbidden holds the packages of the standard library that the
	// package must not reach: neither the package itself imports one, nor
	// a package of the module that it imports, directly or through
	// others. An entry that ends with "/" covers every package below it.
	forbidden []string
	// permitted holds the packages that forbidden covers and that are
	// allowed all the same.
	permitted []string
	// within holds, by a package of the module that the package reaches,
	// the packages that forbidden covers and that this one package may
	// import all the same. The same import in any other package that is
	// reached stays a finding.
	within map[string][]string
	// modules holds the beginnings of the import paths of the other
	// modules that the package may reach. Every other module is refused,
	// because the check does not read the source of another module.
	modules []string
	reason  string
}

// quietPackages returns the packages that must not reach code that acts.
func quietPackages() []quiet {
	// What starts a process, handles signals, loads code or opens a
	// connection.
	acts := []string{"net", "net/", "os/exec", "os/signal", "plugin", "syscall"}
	return []quiet{
		{
			pkg:       "internal/config",
			forbidden: acts,
			permitted: []string{"net/netip"},
			modules:   []string{"go.yaml.in/yaml/"},
			reason: "loading, rendering and validating a configuration starts no process and opens no connection (CFG-036, SEC-010); " +
				"it reads files, so the package os is allowed; net/netip only reads the text of an address; the YAML library reads the text of the file",
		},
		{
			pkg:       "internal/inventory",
			forbidden: acts,
			permitted: []string{"net/netip"},
			modules:   []string{"go.yaml.in/yaml/"},
			reason: "a selection of servers or services is evaluated and refused before any server is contacted (HST-007); " +
				"the package reaches internal/config, so the packages and the module that are allowed there are allowed here",
		},
		{
			pkg: "internal/cli/static",
			// The package syscall is not forbidden here: internal/output
			// takes the lock of a log file through it. The checks of the
			// programs and of the connections report the members of that
			// package that start a process or open a socket, in every
			// package of the product.
			forbidden: []string{"net", "net/", "os/exec", "os/signal", "plugin"},
			permitted: []string{"net/netip"},
			modules:   []string{"go.yaml.in/yaml/", "golang.org/x/term", "github.com/spf13/cobra"},
			reason: "a static command contacts no server, resolves no secret and runs no hook (rule 7; SEC-010): the package holds the code of the static commands, " +
				"apart from the package of the command line, which holds the commands that contact servers; " +
				"it reaches internal/config and internal/output, so what is allowed there is allowed here; the terminal library only reads whether a stream is a terminal; " +
				"the command-line library writes the text of the completion scripts and names the words and the directives of a request for completion candidates (CLI-039, CLI-040), " +
				"and it imports no package that starts a process or opens a connection",
		},
		{
			pkg:       "internal/definition",
			forbidden: acts,
			permitted: []string{"net/netip"},
			modules:   []string{"go.yaml.in/yaml/"},
			reason: "the definition of a container and its hash are computed from the configuration alone, so that no server is needed for them (REL-002); " +
				"the package reaches internal/config, so the packages and the module that are allowed there are allowed here",
		},
		{
			pkg:       "internal/planner",
			forbidden: append(slices.Clone(acts), "io/ioutil", "log", "log/", "os", "os/"),
			permitted: []string{"net/netip"},
			// The planner builds the definition of a container from the
			// effective configuration, and the configuration package reads
			// the file. No other package on the way may import os.
			within:  map[string][]string{"internal/config": {"os"}},
			modules: []string{"go.yaml.in/yaml/"},
			reason: "the planner turns configuration and observed state into a list of operations and performs no input or output (rule 5): " +
				"it reads no file, writes no log, starts no process and opens no connection; " +
				"it reaches internal/config, internal/inventory and internal/definition for the effective configuration and the definitions, " +
				"so the package os is allowed in internal/config alone, which reads the file, and the YAML library reads the text of the file; " +
				"the package itself and every other package that it reaches import neither",
		},
	}
}

func quietRule() rule {
	return rule{
		text: "the planner performs no input or output, loading a configuration has no side effects, a selection is evaluated before a server is contacted, " +
			"and a static command contacts no server: " +
			"none of these packages reaches, through the imports of the module, a package that starts a process or opens a connection",
		written: "CONTRIBUTING.md, \"Rules specific to this project\", rules 5 and 7; docs/spec/01-configuration.md, CFG-036; " +
			"docs/spec/02-servers-and-ssh.md, HST-007; docs/spec/16-security.md, SEC-010; docs/plans/0002-implementation-and-tests.md, \"Packages\"",
		exception: "a package that only reads text, or a module that only parses, goes into the entry of quietPackages() in internal/rules/imports_test.go, " +
			"under permitted or modules, with the reason; a package that acts has no exception: move the code that needs it out of the package",
	}
}

// The check covers this row in part:
//
//   - SEC-027, row "Static commands execute nothing (SEC-010)", the
//     structural check: the code of the static commands, which lies in
//     internal/cli/static, and the code that loads and validates a
//     configuration cannot reach a package that starts programs or opens
//     connections.
//
// It follows the imports of the files that are no tests, package by
// package. It cannot see what a function does with a package that is
// allowed, such as os, what another module does, or what the package of
// the command line does before it calls a static command: that package
// holds the commands that contact servers as well, and the test of the
// trace covers it.
//
// Spec: CFG-036, HST-007, SEC-010, SEC-027
func TestProductCode_QuietPackagesReachNothingThatActs(t *testing.T) {
	t.Parallel()
	report(t, quietRule(), checkQuiet(loadModule(t), quietPackages()))
}

// checkQuiet reports every import of a forbidden package and of a module
// that is not allowed, in each quiet package and in every package of the
// module that it reaches.
func checkQuiet(files []*source, packages []quiet) []finding {
	var findings []finding
	for _, q := range packages {
		// via holds, for every reached package, the package that imports it.
		via := map[string]string{q.pkg: ""}
		queue := []string{q.pkg}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			for _, file := range files {
				if file.pkg != current {
					continue
				}
				for _, spec := range file.syntax.Imports {
					imported, err := strconv.Unquote(spec.Path.Value)
					if err != nil {
						continue
					}
					if pkg, ok := file.local(imported); ok {
						if _, seen := via[pkg]; !seen {
							via[pkg] = current
							queue = append(queue, pkg)
						}
						continue
					}
					switch {
					case otherModule(imported):
						if !covers(q.modules, imported) {
							findings = append(findings, file.at(spec, "got an import of the module package %s, which %s reaches (%s), want only the modules that quietPackages() allows",
								imported, q.pkg, chain(via, current)))
						}
					case covers(q.forbidden, imported) && !covers(q.permitted, imported) && !covers(q.within[current], imported):
						findings = append(findings, file.at(spec, "got an import of %s, which %s reaches (%s), want no package that the entry of quietPackages() forbids",
							imported, q.pkg, chain(via, current)))
					}
				}
			}
		}
	}
	return findings
}

// otherModule reports whether an import path belongs to another module
// and not to the standard library: its first element holds a dot.
func otherModule(imported string) bool {
	first, _, _ := strings.Cut(imported, "/")
	return strings.Contains(first, ".")
}

// covers reports whether a list of import paths covers the path. An entry
// that ends with "/" covers every path that begins with it.
func covers(entries []string, imported string) bool {
	return slices.ContainsFunc(entries, func(entry string) bool {
		if strings.HasSuffix(entry, "/") {
			return strings.HasPrefix(imported, entry)
		}
		return imported == entry
	})
}

// chain returns the way of the imports from a quiet package to pkg.
func chain(via map[string]string, pkg string) string {
	way := []string{pkg}
	for via[pkg] != "" {
		pkg = via[pkg]
		way = append(way, pkg)
	}
	slices.Reverse(way)
	return strings.Join(way, " imports ")
}

func TestCheckQuiet(t *testing.T) {
	packages := []quiet{
		{
			pkg:       "internal/config",
			forbidden: []string{"net", "net/", "os/exec"},
			permitted: []string{"net/netip"},
			modules:   []string{"go.yaml.in/yaml/"},
			reason:    "the sample",
		},
		{
			pkg:       "internal/planner",
			forbidden: []string{"log", "net", "os", "os/", "syscall"},
			within:    map[string][]string{"internal/config": {"os"}},
			modules:   []string{"go.yaml.in/yaml/"},
			reason:    "the sample",
		},
	}
	tests := []struct {
		name  string
		texts map[string]string
	}{
		{
			name: "allowed_imports",
			texts: map[string]string{
				"internal/config/load.go": `package config

import (
	"net/netip"
	"os"

	"go.yaml.in/yaml/v4"

	"example.test/app/internal/size"
)
`,
				"internal/size/size.go": `package size

import "strconv"
`,
				"internal/planner/plan.go": `package planner

import (
	"sort"

	"example.test/app/internal/size"
)
`,
				// A package that no quiet package reaches may act.
				"internal/transport/client.go": `package transport

import "os/exec"
`,
			},
		},
		{
			name: "forbidden_package_imported_directly",
			texts: map[string]string{"internal/config/load.go": `package config

import (
	"net" // finding
	"net/http" // finding
	"os/exec" // finding
)
`},
		},
		{
			name: "forbidden_package_reached_through_the_module",
			texts: map[string]string{
				"internal/config/load.go": `package config

import "example.test/app/internal/secret"
`,
				"internal/secret/secret.go": `package secret

import "example.test/app/internal/command"
`,
				"internal/command/command.go": `package command

import (
	"context"
	"os/exec" // finding
)
`,
				// Packages that import each other end the walk.
				"internal/command/back.go": `package command

import "example.test/app/internal/config"
`,
			},
		},
		{
			name: "module_that_is_not_allowed",
			texts: map[string]string{
				"internal/config/load.go": `package config

import "github.com/moby/moby/client" // finding
`,
				// The module that the planner reaches through the
				// configuration is allowed, and no other.
				"internal/planner/plan.go": `package planner

import (
	"go.yaml.in/yaml/v4"
	"golang.org/x/term" // finding
)
`,
			},
		},
		{
			name: "planner_that_reads_a_file",
			texts: map[string]string{
				"internal/planner/plan.go": `package planner

import (
	"io/fs"
	"os" // finding
	"os/user" // finding
)
`,
			},
		},
		{
			name: "planner_that_reaches_os_through_the_configuration",
			texts: map[string]string{
				"internal/planner/plan.go": `package planner

import (
	"example.test/app/internal/config"
	"example.test/app/internal/definition"
	"example.test/app/internal/inventory"
)
`,
				"internal/config/load.go": `package config

import (
	"os"

	"go.yaml.in/yaml/v4"
)
`,
				"internal/inventory/inventory.go": `package inventory

import "example.test/app/internal/config"
`,
				"internal/definition/build.go": `package definition

import (
	"example.test/app/internal/config"
	"example.test/app/internal/inventory"
)
`,
			},
		},
		{
			name: "planner_that_reaches_os_by_another_way",
			texts: map[string]string{
				"internal/planner/plan.go": `package planner

import (
	"example.test/app/internal/config"
	"example.test/app/internal/definition"
	"example.test/app/internal/deploy"
)
`,
				// The configuration package may import os, and nothing
				// else that the planner must not reach.
				"internal/config/load.go": `package config

import (
	"log" // finding
	"os"
	"os/user" // finding
	"syscall" // finding
)
`,
				// The same import in another package on the way stays a
				// finding.
				"internal/definition/build.go": `package definition

import (
	"os" // finding

	"example.test/app/internal/config"
)
`,
				"internal/deploy/run.go": `package deploy

import "example.test/app/internal/engine"
`,
				"internal/engine/engine.go": `package engine

import (
	"net" // finding
	"os" // finding
	"os/exec" // finding
)
`,
			},
		},
		{
			name: "no_quiet_package",
			texts: map[string]string{"internal/app/app.go": `package app

import "os/exec"
`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, checkQuiet(sample(t, tt.texts), packages), tt.texts)
		})
	}
}

func TestChain(t *testing.T) {
	via := map[string]string{"internal/config": "", "internal/secret": "internal/config", "internal/command": "internal/secret"}
	const want = "internal/config imports internal/secret imports internal/command"
	if got := chain(via, "internal/command"); got != want {
		t.Errorf("chain: got %q, want %q", got, want)
	}
}
