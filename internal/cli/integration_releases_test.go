//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/engine/model"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// The tests of this file run the command releases against the test
// server, a container on the loopback address of the machine, with the
// OpenSSH client of the machine. Every invocation uses the isolated
// profile, the key that was generated for the test server and folders of
// its test: no file of the account that runs the tests is read or
// written, and no agent is used.
//
// The release records are written by the path by which a deployment
// writes them: the run of a release on one server opens and closes its
// record through the fixed scripts, over a connection of the test and
// under the lock that a lock session holds on the test server. The engine
// of that run is the model server, because no client of a real engine
// exists yet: the model holds the containers, and the engine of the test
// server holds none. What releases shows therefore comes from the records
// alone, as for a release whose containers were all removed.

// The images of the releases of this file, and the image of a process
// that never becomes healthy.
const (
	integrationImageP   = "registry.example.com/myapp/web@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	integrationImageQ   = "registry.example.com/myapp/web@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	integrationImageBad = "registry.example.com/myapp/web@sha256:3333333333333333333333333333333333333333333333333333333333333333"
)

// recordWriter writes release records on the test server as a deployment
// does.
type recordWriter struct {
	scripts   *runner.Runner
	account   string
	namespace state.Namespace
	clock     *model.Clock
	engine    *model.Server
	// settings holds, for a release, the number of variables in the
	// environment of each of its services. With many variables the record
	// of the release is larger than one run of the script that reads a
	// file returns.
	settings map[string]int
}

// integrationSettings is the number of variables of a service of the
// release whose record takes several hundred kilobytes.
const integrationSettings = 1500

// definitionOf returns the definition of a service of a release with the
// image.
func (w *recordWriter) definitionOf(release, image string) deploy.Definition {
	return deploy.Definition{
		Release:       release,
		Image:         image,
		Hash:          "1:" + image[len(image)-64:],
		RestartPolicy: engine.RestartUnlessStopped,
		StopTimeout:   30 * time.Second,
		Readiness:     deploy.Readiness{Check: deploy.CheckHealth, Timeout: 30 * time.Second},
	}
}

// run runs a release on the test server under the lock of the project
// and environment: it takes the lock, reads the records, opens the record
// of the run and, unless the run is interrupted, handles the services and
// closes the record. It returns the report of the run and its error.
func (w *recordWriter) run(ctx context.Context, t *testing.T, release, version, image string, interrupted bool) (deploy.Report, error) {
	t.Helper()
	operation, err := lock.NewOperation()
	if err != nil {
		t.Fatalf("NewOperation: got error %v, want an identifier", err)
	}
	request := lock.Request{
		Operation: operation, Namespace: w.namespace, Kind: "deploy", Release: release,
		Operator: "ana@laptop", Started: w.clock.Now(), ToolVersion: "1.4.2",
	}
	set, err := lock.Take(ctx, request, []lock.Server{{Name: "web1", Account: w.account, Runner: w.scripts}})
	if err != nil {
		t.Fatalf("Take over the connection of the test: got error %v, want the lock", err)
	}
	defer func() {
		if err := set.Release(context.WithoutCancel(ctx)); err != nil {
			t.Errorf("Release: got error %v, want none", err)
		}
	}()
	guard := set.Guards()[0]
	server := &deploy.Server{
		Name:      "web1",
		Engine:    w.engine,
		Lock:      guard,
		Directory: guard,
		Reader:    script.Reader{Runner: w.scripts, Root: state.Dir},
		Clock:     w.clock,
		Operation: operation,
	}
	var environment strings.Builder
	for number := range w.settings[release] {
		if number > 0 {
			environment.WriteString(", ")
		}
		fmt.Fprintf(&environment, `{"name": "SETTING_%04d", "value": "value %d of the release"}`, number, number)
	}
	member := func(name string) deploy.Member {
		return deploy.Member{
			Service: deploy.Service{
				Target: deploy.Target{Namespace: w.namespace, Name: name}, Mode: deploy.StartFirst,
				Definition: w.definitionOf(release, image),
			},
			Platform: "linux/amd64",
			Rendered: json.RawMessage(`{"image": "` + image + `", "command": ["bin/` + name + `"], "secrets": [{"name": "database_password", "delivery": "file"}], "environment": [` + environment.String() + `]}`),
		}
	}
	plan := deploy.Plan{
		Namespace: w.namespace,
		Release: deploy.Release{
			ID: release, ManifestHash: "sha256:" + strings.Repeat(release[16:], 8), Version: version,
			Operator: "ana@laptop", ToolVersion: "1.4.2",
		},
		Members: []deploy.Member{member("web"), member("worker")},
	}
	records, err := server.Records(ctx, w.namespace)
	if err != nil {
		t.Fatalf("Records: got error %v, want the records of the server", err)
	}
	rollout, err := server.Open(ctx, plan, records)
	if err != nil {
		t.Fatalf("Open: got error %v, want the pending record", err)
	}
	if interrupted {
		return deploy.Report{}, nil
	}
	return rollout.Run(ctx)
}

// Cases REL-041-1, REL-041-2 and REL-041-3, cases REL-005-3 and
// REL-006-6, and cases STA-001-2 and STA-001-3 as far as releases shows
// them, against records that the run of a release wrote on the test
// server.
//
// Spec: REL-041, REL-004, REL-005, REL-006, STA-001, STA-020, HST-042
func TestIntegrationReleases(t *testing.T) {
	ctx := context.Background()
	var server *testserver.Server
	// This function is registered first and so runs last, after the test
	// server has been removed.
	t.Cleanup(func() {
		if server == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		name := server.Name()
		filter := "name=^" + name + "$"
		for kind, arguments := range map[string][]string{
			"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
			"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
			"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
			"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
		} {
			found, err := dockerList(ctx, arguments...)
			if err != nil || found != "" {
				t.Errorf("%s of the test server %s after the test: got %q and error %v, want none left", kind, name, found, err)
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %s is left", name)
		}
	})
	server = testserver.Start(ctx, t, testserver.EngineMinimum)
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	ts := &trustedServer{server: server, key: key, name: "[" + server.Address + "]:" + strconv.Itoa(server.Port)}
	line := knownHostsLine(ts.name, key, "web1")
	namespace := releasesNamespace(t)
	validators := schemaValidators(t)

	// releases runs the command on a site and checks what every run
	// leaves on the machine: no runtime directory, and nothing in the home
	// directory of the test. A run with JSON output wrote one document
	// that is valid against its schema file.
	releases := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, options ...string) result {
		t.Helper()
		got := s.run(invocation{args: slices.Concat([]string{"releases"}, options), clock: true})
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("releases: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if entries, err := os.ReadDir(s.home); err != nil || len(entries) != 0 {
			t.Errorf("home directory of the test: got %d entries and error %v, want nothing written", len(entries), err)
		}
		if slices.Contains(options, "json") {
			if identifier := checkDocument(t, validators, got); identifier != string(schemaReleases) {
				t.Errorf("document: got the schema %s, want %s", identifier, schemaReleases)
			}
		}
		return got
	}
	// snapshot returns every entry of the state directory of the test
	// server with its kind, its size, its inode and the time of its last
	// change.
	snapshot := func(t *testing.T) string {
		t.Helper()
		within, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		found, err := dockerList(within, "container", "exec", "--", server.Name(), "find", state.Dir, "-printf", `%p %y %s %i %T@ %C@\n`)
		if err != nil || found == "" {
			t.Fatalf("list the state directory of the test server: got %q and error %v, want its entries", found, err)
		}
		lines := strings.Split(found, "\n")
		slices.Sort(lines)
		return strings.Join(lines, "\n")
	}

	t.Run("server_without_a_state_directory", func(t *testing.T) {
		s := ts.site(t, line)
		got := releases(t, s, exit.Failed, exit.StateDirectoryMissing)
		for _, want := range []string{"Environment default of the project myapp: unknown\n", "  web1: unknown, not read (state.directory_missing)\nRelease records read on 0 of 1 selected server.\n"} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got %q, want it to contain %q", got.stdout, want)
			}
		}
		if !strings.Contains(got.stderr, "the directory /var/lib/starshift does not exist on the server") {
			t.Errorf("standard error: got %q, want the state directory that is missing", got.stderr)
		}
		doc := decode(t, releases(t, s, exit.Failed, exit.StateDirectoryMissing, "--output", "json").stdout)
		if doc["state"] != "unknown" || doc["outcome"] != "failed" || doc["exit_class"] != float64(1) {
			t.Errorf("document: got the state %v, the outcome %v and the exit class %v, want unknown, failed and 1", doc["state"], doc["outcome"], doc["exit_class"])
		}
	})

	server.PrepareState(ctx, t)
	// The connection of the test, over which the records are written. It
	// has a site of its own, so that its runtime directory is none of an
	// invocation.
	writingSite := ts.site(t, line)
	scripts, err := runner.New(ts.dial(t, writingSite))
	if err != nil {
		t.Fatalf("runner of the connection of the test: got error %v, want none", err)
	}
	reader := script.Reader{Runner: scripts, Root: state.Dir}
	clock := model.NewClock()
	writer := &recordWriter{scripts: scripts, account: server.Account, namespace: namespace, clock: clock, engine: model.New(t, clock, model.Options{})}
	// The record of the release Q is read in several pieces.
	writer.settings = map[string]int{releaseQ: integrationSettings}
	healthy := model.Process{Health: engine.HealthHealthy, HealthAfter: 2 * time.Second, Signals: map[string]model.Reaction{engine.SignalTerminate: {After: time.Second}}}
	writer.engine.AddImage(model.Image{Process: healthy}, integrationImageP)
	writer.engine.AddImage(model.Image{Process: healthy}, integrationImageQ)
	writer.engine.AddImage(model.Image{Process: model.Process{Health: engine.HealthUnhealthy, HealthAfter: 2 * time.Second}}, integrationImageBad)

	t.Run("server_that_is_set_up", func(t *testing.T) {
		s := ts.site(t, line)
		got := releases(t, s, exit.Success, "")
		if want := "Environment default of the project myapp: none\nNo release is recorded on the servers that were read.\nServers:\n  web1: no current release\nRelease records read on 1 of 1 selected server.\n"; got.stdout != want {
			t.Errorf("standard output: got %q, want %q", got.stdout, want)
		}
		// The command created nothing: the server has no directory of a
		// project, which the first operation creates.
		within, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if names, err := reader.ReadDir(within, state.ProjectsDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("directory of the projects after releases: got %q and error %v, want none created", names, err)
		}
	})

	t.Run("two_releases", func(t *testing.T) {
		within, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		for _, release := range []struct{ id, version, image string }{{releaseP, versionP, integrationImageP}, {releaseQ, versionQ, integrationImageQ}} {
			report, err := writer.run(within, t, release.id, release.version, release.image, false)
			if err != nil || report.Outcome != deploy.ServerSucceeded {
				t.Fatalf("run of the release %s: got the outcome %q and error %v, want a server that succeeded", release.id, report.Outcome, err)
			}
			clock.Advance(time.Hour)
		}
		s := ts.site(t, line)

		// The record of Q takes several hundred kilobytes, far more than
		// one run of the script that reads a file returns.
		large, err := namespace.ReleaseFile(2, releaseQ)
		if err != nil {
			t.Fatalf("ReleaseFile: got error %v, want the name of the record", err)
		}
		if content, err := reader.ReadFile(within, large); err != nil || len(content) < 5*script.MaxRead {
			t.Fatalf("record of the release %s: got %d bytes and error %v, want more than %d bytes", releaseQ, len(content), err, 5*script.MaxRead)
		}

		// Case REL-041-1, on one server. The engine of the test server
		// holds no container of either release: case REL-005-3.
		got := releases(t, s, exit.Success, "")
		for _, want := range []string{
			"Environment default of the project myapp: uniform\nReleases, newest first (2 of 2):\n  " + releaseQ + "  version " + versionQ + "  deploy  ",
			"  ana@laptop  current on 1 of 1 server\n  " + releaseP + "  version " + versionP + "  deploy  ",
			"  ana@laptop  succeeded earlier on 1 of 1 server\nServers:\n  web1: current release " + releaseQ + "\nRelease records read on 1 of 1 selected server.\n",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got %q, want it to contain %q", got.stdout, want)
			}
		}
		doc := decode(t, releases(t, s, exit.Success, "", "--output", "json").stdout)
		listed, _ := doc["releases"].([]any)
		if doc["state"] != "uniform" || doc["recorded"] != float64(2) || len(listed) != 2 {
			t.Fatalf("document: got the state %v, %v recorded and %d releases, want uniform and the two releases", doc["state"], doc["recorded"], len(listed))
		}
		first, _ := listed[0].(map[string]any)
		if current, _ := first["current_on"].([]any); first["release"] != releaseQ || len(current) != 1 || current[0] != "web1" {
			t.Errorf("first release of the document: got %v, want %s as current on web1", first, releaseQ)
		}

		// Case REL-041-2: the records of one release, with the stored
		// definitions.
		detail := releases(t, s, exit.Success, "", releaseP, "--definition")
		for _, want := range []string{
			"Release " + releaseP + ": version " + versionP + ", succeeded earlier on 1 of 1 server\nweb1:\n  record 1: deploy, succeeded, scope all, created ",
			"    service web: image " + integrationImageP + ", platform linux/amd64, definition hash 1:" + strings.Repeat("1", 64) + ", mode start-first, result done\n" +
				"      definition:\n        {\n          \"image\": \"" + integrationImageP + "\",\n          \"command\": [\n            \"bin/web\"\n          ],\n",
			"    service worker: image " + integrationImageP + ", ",
			"              \"name\": \"database_password\",\n",
			"  pre-switch entries: none recorded\n",
		} {
			if !strings.Contains(detail.stdout, want) {
				t.Errorf("standard output of the release: got %q, want it to contain %q", detail.stdout, want)
			}
		}
		documented := decode(t, releases(t, s, exit.Success, "", releaseQ, "--definition", "--output", "json").stdout)
		servers, _ := documented["detail"].(map[string]any)["servers"].([]any)
		if len(servers) != 1 {
			t.Fatalf("servers of the detail: got %d, want 1", len(servers))
		}
		records, _ := servers[0].(map[string]any)["records"].([]any)
		if len(records) != 1 {
			t.Fatalf("records of the release in the document: got %d, want 1", len(records))
		}
		record, _ := records[0].(map[string]any)
		services, _ := record["services"].([]any)
		if record["seq"] != float64(2) || record["status"] != "succeeded" || record["previous_release"] != releaseP || record["scope_all"] != true || len(services) != 2 {
			t.Errorf("record of the document: got %v, want the succeeded record 2 after %s with its two services", record, releaseP)
		}
		for _, service := range services {
			entry, _ := service.(map[string]any)
			definition, _ := entry["definition"].(map[string]any)
			if entry["image"] != integrationImageQ || entry["result"] != "done" || definition["image"] != integrationImageQ {
				t.Errorf("service of the document: got %.300v, want the image and the stored definition of the release", entry)
			}
			// The whole definition arrived, to its last variable.
			environment, _ := definition["environment"].([]any)
			last, _ := environment[max(0, len(environment)-1):][0].(map[string]any)
			if len(environment) != integrationSettings || last["name"] != fmt.Sprintf("SETTING_%04d", integrationSettings-1) {
				t.Errorf("environment of a service of the document: got %d variables that end with %v, want the %d of the record", len(environment), last, integrationSettings)
			}
		}

		// A release that the server does not record.
		missing := releases(t, s, exit.Failed, exit.ReleaseNotRecorded, releaseR)
		if !strings.Contains(missing.stdout, "Release "+releaseR+": recorded on no selected server that was read\n") {
			t.Errorf("standard output: got %q, want the release that is not recorded", missing.stdout)
		}

		// Case STA-001-3: a second operator machine, with a project and
		// folders of its own, lists the same releases.
		if other := releases(t, ts.site(t, line), exit.Success, ""); other.stdout != got.stdout {
			t.Errorf("standard output on a second site: got %q, want that of the first, %q", other.stdout, got.stdout)
		}
	})

	t.Run("failed_and_interrupted_run", func(t *testing.T) {
		within, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		// Case REL-041-3: a deployment of R whose containers do not
		// become ready.
		report, err := writer.run(within, t, releaseR, versionR, integrationImageBad, false)
		if err == nil || report.Status != state.StatusFailed {
			t.Fatalf("run of the release %s: got the status %q and error %v, want a failed record", releaseR, report.Status, err)
		}
		s := ts.site(t, line)
		got := releases(t, s, exit.Success, "")
		for _, want := range []string{
			"Environment default of the project myapp: uniform\nReleases, newest first (3 of 3):\n  " + releaseR + "  version " + versionR + "  deploy  ",
			"  ana@laptop  failed on 1 of 1 server\n  " + releaseQ + "  version " + versionQ + "  deploy  ",
			"  ana@laptop  current on 1 of 1 server\n",
			"Servers:\n  web1: current release " + releaseQ + "\n",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output after the failed run: got %q, want it to contain %q", got.stdout, want)
			}
		}
		detail := releases(t, s, exit.Success, "", releaseR)
		for _, want := range []string{"  record 3: deploy, failed, reason error, scope all, created ", "    error: phase rollout, service web, exit class 1: ", ", mode start-first, result failed\n"} {
			if !strings.Contains(detail.stdout, want) {
				t.Errorf("standard output of the failed release: got %q, want it to contain %q", detail.stdout, want)
			}
		}

		// A run that was interrupted after it wrote its record leaves the
		// record pending, and the current release stays the one before.
		clock.Advance(time.Hour)
		if _, err := writer.run(within, t, releaseR, versionR, integrationImageBad, true); err != nil {
			t.Fatalf("interrupted run of the release %s: got error %v, want the pending record", releaseR, err)
		}
		got = releases(t, s, exit.Success, "")
		for _, want := range []string{
			"  ana@laptop  pending on 1 of 1 server\n",
			"  web1: current release " + releaseQ + "; record 4 of the release " + releaseR + " is pending: a run is open or was interrupted\n",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output after the interrupted run: got %q, want it to contain %q", got.stdout, want)
			}
		}
	})

	t.Run("nothing_is_changed", func(t *testing.T) {
		// Case STA-001-2, for releases: the command is run several times
		// in each of its forms, and no entry of the state directory was
		// added, removed or changed.
		s := ts.site(t, line)
		before := snapshot(t)
		for range 5 {
			releases(t, s, exit.Success, "")
			releases(t, s, exit.Success, "", releaseQ, "--definition", "--output", "json")
		}
		if after := snapshot(t); after != before {
			t.Errorf("state directory after the runs:\n got %s\nwant it unchanged:\n%s", after, before)
		}
	})

	t.Run("unreadable_record", func(t *testing.T) {
		// Case REL-006-6: a record above the newest succeeded record that
		// cannot be parsed, written under the lock by a fixed script.
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		operation, err := lock.NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: got error %v, want an identifier", err)
		}
		set, err := lock.Take(within, lock.Request{
			Operation: operation, Namespace: namespace, Kind: "deploy", Release: releaseR,
			Operator: "ana@laptop", Started: clock.Now(), ToolVersion: "1.4.2",
		}, []lock.Server{{Name: "web1", Account: server.Account, Runner: scripts}})
		if err != nil {
			t.Fatalf("Take over the connection of the test: got error %v, want the lock", err)
		}
		file := namespace.ReleasesDir() + "/5-" + releaseR + ".json"
		writeErr := set.Guards()[0].WriteFile(within, file, []byte(`{"format": 1, "rel`))
		if err := errors.Join(writeErr, set.Release(within)); err != nil {
			t.Fatalf("write the record that cannot be parsed: got error %v, want none", err)
		}
		s := ts.site(t, line)
		got := releases(t, s, exit.Success, "")
		for _, want := range []string{
			"Environment default of the project myapp: unknown\n",
			"  " + releaseQ + "  version " + versionQ + "  deploy  ",
			"  web1: current release unknown: a record that is newer than the newest succeeded record cannot be read",
			"Unreadable records:\n  web1: " + state.Dir + "/" + file + ": ",
		} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("standard output: got %q, want it to contain %q", got.stdout, want)
			}
		}
		doc := decode(t, releases(t, s, exit.Success, "", "--output", "json").stdout)
		servers, _ := doc["servers"].([]any)
		if len(servers) != 1 {
			t.Fatalf("servers of the document: got %d, want 1", len(servers))
		}
		entry, _ := servers[0].(map[string]any)
		unreadable, _ := entry["unreadable_records"].([]any)
		if doc["state"] != "unknown" || entry["current_release"] != "unknown" || len(unreadable) != 1 || unreadable[0].(map[string]any)["file"] != state.Dir+"/"+file {
			t.Errorf("document: got the state %v and the server %v, want the current release unknown and the file of the record", doc["state"], entry)
		}
	})

	t.Run("identity_that_the_server_refuses", func(t *testing.T) {
		// The same server, with a key that its account does not accept.
		other := *server
		other.IdentityFile = newKeyFile(t)
		stranger := &trustedServer{server: &other, key: key, name: ts.name}
		s := stranger.site(t, line)
		ts.runtimes = append(ts.runtimes, stranger.runtimes...)
		got := releases(t, s, exit.Failed, exit.SSHAuthentication)
		if want := "  web1: unknown, not read (ssh.authentication)\nRelease records read on 0 of 1 selected server.\n"; !strings.Contains(got.stdout, want) {
			t.Errorf("standard output: got %q, want it to contain %q", got.stdout, want)
		}
		if !strings.Contains(got.stderr, "Error: the authentication on the server web1 failed (ssh.authentication)\n") {
			t.Errorf("standard error: got %q, want the error of the authentication", got.stderr)
		}
	})

	// Nothing of the client stays behind: no process whose arguments name
	// a file in a runtime folder of these tests still runs, apart from the
	// connection of the test, which is closed with the test.
	t.Run("no_process_left", func(t *testing.T) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Skipf("read the process table: %v", err)
		}
		runtimes := slices.DeleteFunc(slices.Clone(ts.runtimes), func(runtime string) bool { return runtime == writingSite.runtime })
		for _, entry := range entries {
			if _, err := strconv.Atoi(entry.Name()); err != nil {
				continue
			}
			line, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			if err != nil {
				continue
			}
			arguments := strings.Split(string(line), "\x00")
			if slices.ContainsFunc(arguments, func(argument string) bool {
				return slices.ContainsFunc(runtimes, func(runtime string) bool { return strings.HasPrefix(argument, runtime) })
			}) {
				t.Errorf("processes: got %q still running, want no process of an invocation of these tests", arguments)
			}
		}
	})
}
