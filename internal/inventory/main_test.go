package inventory

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
)

// updateFlag is the flag that writes the golden files again.
const updateFlag = "update"

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// example is the example inventory of the test cases: web1 and web2 in
// the group web, db1 in the group data, and tools, in that order. The
// service web runs on the group web, worker on web2 and db on db1.
const example = `version: 1
project: myapp
servers:
  web1: {host: 203.0.113.10, user: deploy, groups: [web]}
  web2: {host: 203.0.113.11, user: deploy, groups: [web]}
  db1: {host: "2001:db8::20", user: deploy, port: 2222, groups: [data]}
  tools: 198.51.100.7
services:
  web: {servers: [web]}
  worker: {servers: [web2]}
  db: {servers: [db1]}
`

// regions is the inventory of the case with two groups for each server:
// web1 in web and eu, web2 in web and ap, db1 in data and eu.
const regions = `version: 1
project: myapp
servers:
  web1: {host: 203.0.113.10, groups: [web, eu]}
  web2: {host: 203.0.113.11, groups: [web, ap]}
  db1: {host: 203.0.113.20, groups: [data, eu]}
services:
  web: {servers: [web]}
`

// single is an inventory with one server.
const single = `version: 1
project: myapp
servers:
  web1: {host: 203.0.113.10, user: deploy}
services:
  web: {}
`

// load returns the inventory of a configuration that is written to a
// directory of the test and loaded from it.
func load(tb testing.TB, text, environment string) *Inventory {
	tb.Helper()
	inv, err := New(resolve(tb, text, environment))
	if err != nil {
		tb.Fatalf("New: got error %v, want an inventory", err)
	}
	return inv
}

// resolve returns the effective configuration of one environment of a
// configuration that is written to a directory of the test.
func resolve(tb testing.TB, text, environment string) *config.Effective {
	tb.Helper()
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		tb.Fatalf("Load: got error %v, want a configuration", err)
	}
	if environment == "" {
		environment = config.DefaultEnvironment
	}
	effective, err := cfg.Resolve(environment, nil)
	if err != nil {
		var invalid *config.InvalidError
		if errors.As(err, &invalid) {
			tb.Fatalf("Resolve: got the diagnostics %v, want an effective configuration", invalid.Diagnostics)
		}
		tb.Fatalf("Resolve: got error %v, want an effective configuration", err)
	}
	return effective
}

// golden compares got with the golden file of the name below testdata.
// With the flag -update it writes the file instead.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if update := flag.Lookup(updateFlag); update != nil && update.Value.String() == "true" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("create the directory of the golden file: %v", err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatalf("write the golden file: %v", err)
		}
		return
	}
	want, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatalf("read the golden file: got %v; run the test with -update to create it", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s:\n got %s\nwant %s", name, got, want)
	}
}

// structured returns the structured error that err is, and fails the test
// for every other error and for an error that lacks a part.
func structured(t *testing.T, err error) *exit.StructuredError {
	t.Helper()
	var e *exit.StructuredError
	if !errors.As(err, &e) {
		t.Fatalf("error: got %v (%T), want a *exit.StructuredError", err, err)
	}
	if e.Message == "" || e.Cause == "" || e.Observed == "" || len(e.Next) == 0 || e.Next[0].Action == "" {
		t.Errorf("structured error: got %+v, want a message, a cause, an observed state and a next action", e)
	}
	declaration, declared := exit.LookupCode(e.Code)
	if !declared {
		t.Fatalf("code: got %q, want a declared code", e.Code)
	}
	fits := false
	for _, class := range declaration.Classes {
		fits = fits || class == e.Class
	}
	if !fits {
		t.Errorf("class of %s: got %d, want one of %v", e.Code, e.Class, declaration.Classes)
	}
	return e
}

// describe writes a structured error for a golden file.
func describe(e *exit.StructuredError) string {
	var b strings.Builder
	fmt.Fprintf(&b, "class:    %d\ncode:     %s\nmessage:  %s\n", e.Class, e.Code, e.Message)
	if e.Scope.Service != "" {
		fmt.Fprintf(&b, "scope:    service %s\n", e.Scope.Service)
	}
	fmt.Fprintf(&b, "cause:    %s\nobserved: %s\n", e.Cause, e.Observed)
	for _, next := range e.Next {
		fmt.Fprintf(&b, "next:     %s\n", next.Action)
		if next.Command != "" {
			fmt.Fprintf(&b, "command:  %s\n", next.Command)
		}
	}
	return b.String()
}

// names returns the names of servers.
func names(servers []Server) []string {
	list := make([]string, len(servers))
	for i, server := range servers {
		list[i] = server.Name
	}
	return list
}

// serviceNames returns the names of services.
func serviceNames(services []Service) []string {
	list := make([]string, len(services))
	for i, service := range services {
		list[i] = service.Name
	}
	return list
}

// values returns the values of an option as a command receives them from
// a command line such as "web,-db1" or "web* db1", in which a space
// separates two uses of the option. An empty line means that the option
// was not given.
func values(line string) []string {
	if line == "" {
		return nil
	}
	return strings.Split(line, " ")
}
