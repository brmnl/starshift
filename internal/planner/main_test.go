package planner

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
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/state"
)

// updateFlag is the flag that writes the golden files again.
const updateFlag = "update"

// TestMain adds the flag -update to the tests of this package.
func TestMain(m *testing.M) {
	flag.Bool(updateFlag, false, "write the golden files in testdata again")
	m.Run()
}

// The versions, the manifest hashes and the image digests of the tests.
const (
	versionOne  = "4f2a91c"
	versionTwo  = "9d0e3b7"
	manifestOne = "sha256:3f9a1c2b00000000000000000000000000000000000000000000000000000001"
	manifestTwo = "sha256:7c4d2e9a00000000000000000000000000000000000000000000000000000002"
	manifestTri = "sha256:a1b2c3d400000000000000000000000000000000000000000000000000000003"
	digestOne   = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	digestTwo   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	repository  = "registry.example.com/shop"
)

// The identifiers of the releases that the times of the tests give.
const (
	releaseOne = "20261229-143015-3f9a1c2b"
	releaseTwo = "20261230-091500-7c4d2e9a"
)

// firstTime and secondTime are the times of the operator machine in the
// first and in a later run of a test.
func firstTime() time.Time  { return time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC) }
func secondTime() time.Time { return time.Date(2026, time.December, 30, 9, 15, 0, 0, time.UTC) }

// shop is the configuration of most tests: three servers, the service
// web, which is replaced with overlap, and the service worker, which
// needs web and is replaced stop-first.
const shop = `version: 1
project: shop
servers:
  web1: {host: 203.0.113.11, user: deploy}
  web2: {host: 203.0.113.12, user: deploy}
  web3: {host: 203.0.113.13, user: deploy}
services:
  web:
    servers: [web1, web2, web3]
    command: [bin/web]
  worker:
    servers: [web1, web2, web3]
    command: [bin/worker]
    replacement: stop-first
    needs: [web]
`

// fixture is an effective configuration with its inventory.
type fixture struct {
	effective *config.Effective
	inventory *inventory.Inventory
}

// load loads the configuration of a text, which is written to a
// directory of the test, and resolves its one environment.
func load(tb testing.TB, text string) fixture {
	tb.Helper()
	dir := tb.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		tb.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(context.Background(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	effective, err := cfg.Resolve(config.DefaultEnvironment, nil)
	if err != nil {
		var invalid *config.InvalidError
		if errors.As(err, &invalid) {
			tb.Fatalf("the configuration of the test: got the diagnostics %v, want a valid configuration", invalid.Diagnostics)
		}
		tb.Fatalf("the configuration of the test: got error %v, want a valid configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		tb.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	return fixture{effective: effective, inventory: inv}
}

// release returns a release of the tests: every application service
// with the image of the digest.
func (f fixture) release(version, manifest, digest string) Release {
	images := map[string]definition.Image{}
	for _, service := range f.inventory.Services {
		if !service.Stateful {
			images[service.Name] = definition.Image{Reference: repository + "@" + digest}
		}
	}
	return Release{Version: version, ManifestHash: manifest, Images: images, Operator: "ana@laptop", ToolVersion: "1.0.0"}
}

// request returns the request of a deployment of the first release of
// the tests, at the first time, for the values of --servers and of
// --services. Every targeted server holds nothing yet.
func (f fixture) request(tb testing.TB, servers, services []string) Request {
	tb.Helper()
	scope, err := f.inventory.Scope(servers, services)
	if err != nil {
		tb.Fatalf("Scope: got error %v, want a scope", err)
	}
	r := Request{
		Mode:      ModeDeploy,
		Effective: f.effective,
		Inventory: f.inventory,
		Scope:     scope,
		Options:   Options{LimitedToServers: len(servers) > 0, LimitedToServices: len(services) > 0},
		Release:   f.release(versionOne, manifestOne, digestOne),
		Now:       firstTime(),
		Observed:  map[string]Observation{},
	}
	for _, server := range scope.Servers {
		r.Observed[server.Name] = Observation{Records: Records{Missing: true}}
	}
	return r
}

// recordOf returns the release record that the run of a server writes:
// the record of the run with a status and with the result of every
// selected service. results holds the results that are not done.
func recordOf(run Run, seq uint64, status string, results map[string]string) state.Release {
	record := state.Release{
		Format:       state.Format,
		Release:      run.Release,
		Seq:          seq,
		Kind:         state.ReleaseDeploy,
		Status:       status,
		ManifestHash: run.ManifestHash,
		Version:      run.Version,
		Scope:        state.Scope{All: true},
		Services:     map[string]state.ReleaseService{},
		Stateful:     map[string]state.ReleaseStateful{},
		Operation:    "00000000000000000000000000000001",
		Operator:     run.Operator,
		ToolVersion:  run.ToolVersion,
		Created:      firstTime(),
	}
	if run.Limited {
		record.Scope = state.Scope{Services: []string{}}
	}
	if status == state.StatusFailed {
		reason := state.ReasonError
		record.Reason = &reason
	}
	for _, member := range run.Members {
		entry := state.ReleaseService{
			Image:          member.Container.Image,
			Platform:       member.Platform,
			DefinitionHash: member.Container.Hash,
			Definition:     member.Rendered,
			Files:          json.RawMessage("[]"),
			Assets:         json.RawMessage("null"),
			Routes:         json.RawMessage("[]"),
			Mode:           member.Container.Mode,
		}
		if !member.NotSelected {
			entry.Recreate = member.Recreate
			if run.Limited {
				record.Scope.Services = append(record.Scope.Services, member.Name)
			}
			if status != state.StatusPending {
				result := state.ResultDone
				if other, stated := results[member.Name]; stated {
					result = other
				}
				entry.Result = &result
			}
		}
		record.Services[member.Name] = entry
	}
	return record
}

// after returns the observation of a server on which a further record
// was written. A succeeded record is the current release from then on.
func after(obs Observation, record state.Release) Observation {
	records := obs.Records
	records.Missing, records.Highest, records.Newest = false, record.Seq, &record
	if record.Status == state.StatusSucceeded {
		records.Current, records.Newer = &record, nil
	} else {
		records.Newer = append([]state.Release{record}, records.Newer...)
	}
	obs.Records = records
	return obs
}

// seen returns what a comparison of every selected member of every run
// of a draft returns on servers that hold exactly what their records
// state: the model of the servers of the tests. A service whose records
// describe no container is created; one whose described container has
// the wanted definition hash and image is unchanged, unless the release
// recreates it and another release created it; every other one is
// replaced.
//
// A stateful service of a rollback runs.
func seen(d *Draft) map[string]map[string]Compared {
	compared := map[string]map[string]Compared{}
	for _, run := range d.Runs {
		compared[run.Server] = map[string]Compared{}
		records := d.request.Observed[run.Server].Records
		for _, member := range run.Members {
			if member.NotSelected {
				continue
			}
			entry, record, found := describing(records, member.Name)
			matches := found && sameHash(entry, member.Container.Hash) && sameDigest(entry.Image, member.Container.Definition.ImageDigest)
			switch {
			case !found:
				compared[run.Server][member.Name] = Compared{Action: comparedCreate}
			case matches && (!member.Recreate || record.Release == run.Release):
				compared[run.Server][member.Name] = Compared{Action: comparedUnchanged}
			default:
				compared[run.Server][member.Name] = Compared{Action: comparedReplace}
			}
		}
		for _, stateful := range run.Stateful {
			if stateful.RecordOnly {
				compared[run.Server][stateful.Name] = Compared{Action: statefulNone, Stateful: &Found{State: foundRunning, Image: databaseImage}}
			}
		}
	}
	return compared
}

// planned prepares a request and returns the plan for servers that hold
// what their records state.
func planned(tb testing.TB, r Request) (*Draft, *Plan) {
	tb.Helper()
	draft, err := Prepare(r)
	if err != nil {
		tb.Fatalf("Prepare: got error %v, want a draft", err)
	}
	plan, err := draft.Plan(seen(draft))
	if err != nil {
		tb.Fatalf("Plan: got error %v, want a plan", err)
	}
	return draft, plan
}

// deployed returns the observation of every targeted server after the
// run of a plan succeeded on each of its servers: a server on which the
// plan held no change keeps its observation.
func deployed(r Request, plan *Plan) map[string]Observation {
	observed := map[string]Observation{}
	for name, obs := range r.Observed {
		observed[name] = obs
		if run, runs := plan.Run(name); runs {
			observed[name] = after(obs, recordOf(run, obs.Records.Highest+1, state.StatusSucceeded, nil))
		}
	}
	return observed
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

// indented returns a value as indented JSON with a line feed at its end.
func indented(t *testing.T, value any) []byte {
	t.Helper()
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("encode the value: got %v, want no error", err)
	}
	return append(encoded, '\n')
}

// databaseImage is the image that the record of the stateful service db
// names.
const databaseImage = "docker.io/library/postgres@sha256:5555555555555555555555555555555555555555555555555555555555555555"
