package definition

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/inventory"
)

// updateFlag is the flag that writes the golden files again.
const updateFlag = "update"

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// The release, the version and the images of the tests.
const (
	testRelease = "20261229-143015-3f9a1c2b"
	testVersion = "4f2c9a7d1e8b3c6a5d0f9e2b7c4a1d8e3f6b0c52"
	testDigest  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	otherDigest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testImage   = "registry.example.com/shop@" + testDigest
)

// header begins the configuration of a test: project shop with one
// server.
const header = `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
`

// resolved is an effective configuration with its inventory.
type resolved struct {
	effective *config.Effective
	inventory *inventory.Inventory
}

// try loads the configuration of a text, which is written to a directory
// of the test, and resolves its one environment. It returns the error of
// Resolve for a configuration that is not valid.
func try(tb testing.TB, text string) (resolved, error) {
	tb.Helper()
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		return resolved{}, err
	}
	environment := config.DefaultEnvironment
	if len(cfg.Environments) > 0 {
		environment = cfg.Environments[0]
	}
	effective, err := cfg.Resolve(environment, nil)
	if err != nil {
		return resolved{}, err
	}
	inv, err := inventory.New(effective)
	if err != nil {
		tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	return resolved{effective: effective, inventory: inv}, nil
}

// resolve returns the effective configuration of a text that is valid,
// with its inventory.
func resolve(tb testing.TB, text string) resolved {
	tb.Helper()
	loaded, err := try(tb, text)
	if err != nil {
		var invalid *config.InvalidError
		if errors.As(err, &invalid) {
			tb.Fatalf("the configuration of the test: got the diagnostics %v, want a valid configuration", invalid.Diagnostics)
		}
		tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	return loaded
}

// request returns the request for a service on a server, with the image
// and the release of the tests.
func (r resolved) request(service, server string) Request {
	return Request{
		Effective: r.effective,
		Inventory: r.inventory,
		Service:   service,
		Server:    server,
		Image:     Image{Reference: testImage},
		Release:   Release{ID: testRelease, Version: testVersion},
	}
}

// build returns the definition of the container of a service on a server.
func (r resolved) build(tb testing.TB, service, server string) Container {
	tb.Helper()
	c, err := Build(r.request(service, server))
	if err != nil {
		tb.Fatalf("Build(%s on %s): got error %v, want a definition", service, server, err)
	}
	return c
}

// one returns the definition of the container of the service of a
// configuration with the header of the tests: the text holds the keys of
// the service app, each indented by four spaces.
func one(tb testing.TB, keys string) Container {
	tb.Helper()
	return resolve(tb, header+"services:\n  app:\n    enabled: true\n"+keys).build(tb, "app", "app-1")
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

// readGolden returns the content of a golden file below testdata.
func readGolden(t *testing.T, name string) []byte {
	t.Helper()
	content, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatalf("read the golden file: got %v; run the test with -update to create it", err)
	}
	return content
}

// indented returns a value as indented JSON with a line feed at its end.
func indented(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("encode the value: got %v, want no error", err)
	}
	return append(encoded, '\n')
}
