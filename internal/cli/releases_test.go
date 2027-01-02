package cli

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The tests of this file run the command releases with the stand-in for
// the client. A stand-in opens no connection and starts no shell: a
// session answers what the fixed scripts that read the state directory
// write for the files that the case states for its server, in the form
// that the scripts state. The files are release records in the form in
// which a deployment writes them. The scripts themselves, with the real
// shell, are tested in the packages script and deploy, and the command
// against a real server in the integration tests. The stand-in has no
// engine: what the command shows comes from the records alone.

// The releases of the cases, in the order in which they were created,
// with their versions.
const (
	releaseP = "20261220-101500-9b8c7d6e"
	releaseQ = "20261229-143015-3f9a1c2b"
	releaseR = "20261230-090000-5d6e7f80"
	versionP = "3e1b80a"
	versionQ = "4f2a91c"
	versionR = "7c0d2e5"
)

// releasesNamespace returns the namespace of the project and environment
// of the cases.
func releasesNamespace(t *testing.T) state.Namespace {
	t.Helper()
	namespace, err := state.NewNamespace("myapp", "default")
	if err != nil {
		t.Fatalf("NewNamespace: got error %v, want none", err)
	}
	return namespace
}

// releaseRecord returns a release record as a deployment writes it, for
// one of the releases of the cases: with the services web and worker, and
// with the fields that its status asks for. The record was created five
// seconds after its release and closed forty seconds later. The changes
// are applied to it in their order.
func releaseRecord(t *testing.T, seq uint64, release, status string, changes ...func(*state.Release)) state.Release {
	t.Helper()
	begun, err := time.Parse("20060102-150405", release[:15])
	if err != nil {
		t.Fatalf("time of the release %s: got error %v, want none", release, err)
	}
	created := begun.Add(5 * time.Second)
	digest := strings.Repeat(release[16:], 8)
	record := state.Release{
		Format:       state.Format,
		Release:      release,
		Seq:          seq,
		Kind:         state.ReleaseDeploy,
		Status:       status,
		ManifestHash: "sha256:" + digest,
		Version:      map[string]string{releaseP: versionP, releaseQ: versionQ, releaseR: versionR}[release],
		Scope:        state.Scope{All: true},
		Services:     map[string]state.ReleaseService{},
		Stateful:     map[string]state.ReleaseStateful{},
		Operation:    release[16:] + "5d6e7f8091a2b3c4d5e6f708",
		Operator:     "ana@laptop",
		ToolVersion:  "1.4.2",
		Created:      created,
	}
	for _, service := range []struct{ name, mode string }{{"web", state.ModeStartFirst}, {"worker", state.ModeStopFirst}} {
		image := "registry.example.com/myapp/" + service.name + "@sha256:" + digest
		entry := state.ReleaseService{
			Image:          image,
			Platform:       "linux/amd64",
			DefinitionHash: "1:" + digest,
			Definition: json.RawMessage(`{"image": "` + image + `", "command": ["bin/` + service.name + `"], "environment": {"LOG_LEVEL": "info"}, ` +
				`"secrets": [{"name": "database_password", "delivery": "file"}]}`),
			Files:  json.RawMessage(`[]`),
			Assets: json.RawMessage(`null`),
			Routes: json.RawMessage(`[]`),
			Mode:   service.mode,
		}
		switch status {
		case state.StatusSucceeded:
			result := state.ResultDone
			entry.Result = &result
		case state.StatusFailed:
			result := state.ResultFailed
			if service.name == "worker" {
				result = state.ResultNotStarted
			}
			entry.Result = &result
		}
		record.Services[service.name] = entry
	}
	if status != state.StatusPending {
		finished := created.Add(40 * time.Second)
		record.Finished = &finished
	}
	if status == state.StatusFailed {
		reason := state.ReasonError
		record.Reason = &reason
		record.Error = json.RawMessage(`{"phase": "rollout", "service": "web", "class": 1, "code": "rollout.not_ready", ` +
			`"message": "the new container of web did not become ready"}`)
	}
	for _, change := range changes {
		change(&record)
	}
	return record
}

// asRollback makes a record that of a rollback, a day after the release
// of the cases that was created last.
func asRollback(r *state.Release) {
	r.Kind = state.ReleaseRollback
	r.Created = time.Date(2026, time.December, 31, 8, 0, 5, 0, time.UTC)
	finished := r.Created.Add(40 * time.Second)
	r.Finished = &finished
	r.Operator = "ben@laptop"
}

// limitedToWorker makes a record one of a run that was limited to the
// service worker.
func limitedToWorker(r *state.Release) {
	r.Scope = state.Scope{Services: []string{"worker"}}
}

// superseded makes a record one that a run of another release found
// pending and closed.
func superseded(r *state.Release) {
	reason := state.ReasonSuperseded
	r.Reason, r.Error = &reason, nil
	for name, service := range r.Services {
		service.Result = nil
		r.Services[name] = service
	}
}

// afterRelease returns the change that states the current release of the server
// when the record was created.
func afterRelease(previous string) func(*state.Release) {
	return func(r *state.Release) { r.Previous = &previous }
}

// versionFile is the file VERSION of a state directory of the format that
// this version supports.
const versionFile = `{"format": 1, "min_tool": "1.0", "engine_id": "2f6b1c0e-engine"}` + "\n"

// recordedState returns the files of a state directory that was set up
// and that holds the records.
func recordedState(t *testing.T, records ...state.Release) map[string]string {
	t.Helper()
	namespace := releasesNamespace(t)
	files := map[string]string{state.VersionFile: versionFile}
	for _, record := range records {
		file, err := namespace.ReleaseFile(record.Seq, record.Release)
		if err != nil {
			t.Fatalf("ReleaseFile: got error %v, want none", err)
		}
		content, err := record.Encode()
		if err != nil {
			t.Fatalf("encode the record %d of %s: got error %v, want none", record.Seq, record.Release, err)
		}
		files[file] = string(content)
	}
	return files
}

// withFiles returns the files of a state directory with further files, each by
// its path relative to the state directory.
func withFiles(files, further map[string]string) map[string]string {
	all := maps.Clone(files)
	maps.Copy(all, further)
	return all
}

// recording returns a server whose state directory holds the records.
func recording(t *testing.T, records ...state.Release) standInHost {
	t.Helper()
	return standInHost{State: recordedState(t, records...)}
}

// gateOf returns the file of the pre-switch entries of the release Q and
// its content: the entry migrate, which completed on web1, and an entry
// without a name, which was skipped.
func gateOf(t *testing.T) map[string]string {
	t.Helper()
	file, err := releasesNamespace(t).ReleaseGateFile(releaseQ)
	if err != nil {
		t.Fatalf("ReleaseGateFile: got error %v, want none", err)
	}
	run := "7c1d0a9b8e2f"
	gate := state.Gate{
		Format: state.Format, Subject: releaseQ, Servers: []string{"web1", "web2"},
		Entries: []state.GateEntry{
			{Name: "migrate", Where: "web1", Run: &run, State: state.EntryCompleted, Operation: "3f9a1c2b5d6e7f8091a2b3c4d5e6f708", Time: time.Date(2026, time.December, 29, 14, 30, 31, 0, time.UTC)},
			{Name: "2", Where: "operator", State: state.EntrySkipped, Operation: "3f9a1c2b5d6e7f8091a2b3c4d5e6f708", Time: time.Date(2026, time.December, 29, 14, 30, 33, 0, time.UTC)},
		},
	}
	content, err := gate.Encode()
	if err != nil {
		t.Fatalf("encode the gate: got error %v, want none", err)
	}
	return map[string]string{file: string(content)}
}

// releasesCase is one invocation of releases, on a site of its own.
type releasesCase struct {
	name string
	// configuration is the configuration file, inventoryConfiguration
	// when it is empty.
	configuration string
	hosts         map[string]standInHost
	in            invocation
	// wantClass is the exit class, and wantCode the code of the first
	// error of the run, empty for a run without an error.
	wantClass exit.Class
	wantCode  exit.Code
	// wantContacted holds the addresses of the servers that were
	// contacted.
	wantContacted []string
	// wantState is the state of the environment, and wantCurrent the
	// current release of every server, in the order of the inventory, in
	// the document of a run with JSON output: an identifier, none or
	// unknown. A case without a state ended before it could construct
	// its document.
	wantState   state.EnvironmentState
	wantCurrent []string
	wantStdout  []string
	wantStderr  []string
}

// run runs the case, with text output and with JSON output, and compares
// the transcript of each run with its golden file.
func (c releasesCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	for _, form := range []string{outputText, outputJSON} {
		t.Run(form, func(t *testing.T) {
			configuration := c.configuration
			if configuration == "" {
				configuration = inventoryConfiguration
			}
			s := newSite(t, map[string]string{"starshift.yaml": configuration}, c.hosts)
			in := c.in
			in.env = isolated()
			if form == outputJSON {
				in.args = slices.Concat(in.args, []string{"--output", "json"})
			}
			got := s.run(in)
			golden.check(t, c.name+"_"+form+".golden", s.transcript(in, got))

			if got.class != c.wantClass || codeOf(got.err) != string(c.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), c.wantClass, c.wantCode, got.stderr)
			}
			if contacted := s.contacted(); !slices.Equal(contacted, c.wantContacted) {
				t.Errorf("servers contacted: got %q, want %q", contacted, c.wantContacted)
			}
			if left := s.leftovers(); len(left) != 0 {
				t.Errorf("after the run: got %q, want no runtime directory", left)
			}
			// The command changes nothing on the operator machine either:
			// the project holds its configuration file and nothing else.
			if entries, err := os.ReadDir(s.project); err != nil || len(entries) != 1 {
				t.Errorf("project after the run: got %d entries and error %v, want the configuration file alone", len(entries), err)
			}
			s.checkReadingSessions(t)
			for _, want := range c.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if form == outputText {
				for _, want := range c.wantStdout {
					if !strings.Contains(got.stdout, want) {
						t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
					}
				}
				return
			}
			if c.wantState == "" {
				// The command ended before it could construct its document.
				return
			}
			doc := decode(t, got.stdout)
			if doc["schema"] != string(schemaReleases) || doc["command"] != commandReleases || doc["project"] != "myapp" || doc["environment"] != "default" {
				t.Errorf("document: got the schema %v, the command %v, the project %v and the environment %v, want those of the run", doc["schema"], doc["command"], doc["project"], doc["environment"])
			}
			if doc["state"] != string(c.wantState) {
				t.Errorf("state of the environment in the document: got %v, want %s", doc["state"], c.wantState)
			}
			var current []string
			servers, _ := doc["servers"].([]any)
			for _, server := range servers {
				entry, _ := server.(map[string]any)
				release, recorded := entry["current_release"].(string)
				if !recorded {
					release = "none"
				}
				current = append(current, release)
				// A server that was not read has the current release
				// unknown, and never a release.
				if entry["outcome"] != "succeeded" && release != "unknown" {
					t.Errorf("server %v with the outcome %v: got the current release %s, want unknown", entry["name"], entry["outcome"], release)
				}
			}
			if !slices.Equal(current, c.wantCurrent) {
				t.Errorf("current releases of the servers in the document: got %q, want %q", current, c.wantCurrent)
			}
			if doc["exit_class"] != float64(c.wantClass) {
				t.Errorf("exit class of the document: got %v, want %d", doc["exit_class"], c.wantClass)
			}
			wantOutcome := map[exit.Class]string{exit.Success: "succeeded", exit.Failed: "failed", exit.Interrupted: "interrupted", exit.Terminated: "interrupted"}[c.wantClass]
			if doc["outcome"] != wantOutcome {
				t.Errorf("outcome of the document: got %v, want %s", doc["outcome"], wantOutcome)
			}
		})
	}
}

// checkReadingSessions fails the test unless every session of the site
// ran the one constant remote command and received the text of a fixed
// script that only reads, followed by its values and by nothing else: for
// a script that reads the state directory the state directory and one
// path below the directory of the project myapp and the environment
// default, or the file VERSION, and for the script that reads a file the
// offset and the length of a piece besides. No value is part of a command
// line, no script that changes a file or takes a lock was sent, and no
// path names a lock.
func (s *site) checkReadingSessions(t *testing.T) {
	t.Helper()
	for _, session := range s.sessions() {
		if session.Command != script.RemoteCommand {
			t.Errorf("remote command of a session of %s: got %q, want the constant %q", session.Destination, session.Command, script.RemoteCommand)
		}
		values, reads, want := "", false, 0
		for reading, count := range map[script.Script]int{script.StateList(): 2, script.StateRead(): 4} {
			if rest, sent := strings.CutPrefix(session.Input, reading.Text()); sent {
				values, reads, want = rest, true, count
			}
		}
		if _, status := strings.CutPrefix(session.Input, script.LockStatus().Text()); status {
			// The script that reads the status of locks tells a server
			// without a state directory from another. It takes no lock.
			continue
		}
		fields := strings.Split(values, "\x00")
		if !reads || len(fields) != want+1 || fields[0] != state.Dir || fields[want] != "" {
			t.Errorf("standard input of a session of %s: got %d bytes that end with %q, want the text of a fixed script that reads the state directory and its %d values", session.Destination, len(session.Input), values, want)
			continue
		}
		// The offset and the length of a piece are numbers.
		if want == 4 && (strings.Trim(fields[2], "0123456789") != "" || fields[2] == "" || fields[3] != strconv.Itoa(script.MaxRead)) {
			t.Errorf("piece that a session of %s asked for: got the offset %q and the length %q, want a number and %d", session.Destination, fields[2], fields[3], script.MaxRead)
		}
		if path := fields[1]; path != state.VersionFile && !strings.HasPrefix(path, "projects/myapp/default/releases") && !strings.HasPrefix(path, "projects/myapp/default/hooks/") {
			t.Errorf("path that a session of %s read: got %q, want the file VERSION, the release records or the record of the pre-switch entries of the project and environment", session.Destination, path)
		}
	}
	for _, start := range s.starts() {
		separator := slices.Index(start.Args, "--")
		if separator < 0 || !strings.HasPrefix(start.Dir, s.runtime) {
			t.Errorf("start of the client: got %q in %s, want -- before the address and the runtime directory as the working directory", start.Args, start.Dir)
			continue
		}
		// What follows the address is the remote command of a session.
		if rest := start.Args[separator+2:]; len(rest) > 1 || (len(rest) == 1 && rest[0] != script.RemoteCommand) {
			t.Errorf("start of the client: got %q after the address, want nothing or the constant remote command", rest)
		}
	}
}

// Case REL-041-1: after the releases P and Q, Q is listed first as
// current on every server, P as succeeded earlier, and the environment is
// uniform. Case REL-006-1: servers with different current releases make
// the environment mixed, and each server is shown with its current
// release. Case REL-006-3: only current releases are compared, so a
// release that replaced one service is uniform as well. Case REL-005-3:
// the list comes from the records alone, whatever containers exist.
//
// Spec: REL-041
// Spec: REL-006
// Spec: REL-005
// Spec: CLI-023
func TestReleases_List(t *testing.T) {
	golden := goldenFolder(t, "releases")
	p := func(seq uint64, changes ...func(*state.Release)) state.Release {
		return releaseRecord(t, seq, releaseP, state.StatusSucceeded, changes...)
	}
	q := func(seq uint64, changes ...func(*state.Release)) state.Release {
		return releaseRecord(t, seq, releaseQ, state.StatusSucceeded, append([]func(*state.Release){afterRelease(releaseP)}, changes...)...)
	}
	web := []string{"releases", "--servers", "web"}
	three := []string{"releases", "--servers", "web,db1"}
	tests := []releasesCase{
		{
			// A server that was set up and on which nothing was deployed,
			// and one whose directory of release records is empty.
			name: "no_release",
			hosts: map[string]standInHost{
				addressWeb1: recording(t),
				addressWeb2: {Port: 2222, State: withFiles(recordedState(t), map[string]string{"projects/myapp/default/releases/": ""})},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentNone,
			wantCurrent:   []string{"none", "none"},
			wantStdout: []string{
				"Environment default of the project myapp: none\nNo release is recorded on the servers that were read.\n",
				"Servers:\n  web1: no current release\n  web2: no current release\nRelease records read on 2 of 2 selected servers.\n",
			},
		},
		{
			name: "one_release_on_three_servers",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1)),
				addressWeb2: {Port: 2222, State: recordedState(t, p(1))},
				addressDB1:  recording(t, p(4)),
			},
			in:            invocation{args: three},
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseP, releaseP, releaseP},
			wantStdout: []string{
				"Environment default of the project myapp: uniform\nReleases, newest first (1 of 1):\n",
				"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  current on 3 of 3 servers\n",
				"Servers:\n  web1: current release " + releaseP + "\n  web2: current release " + releaseP + "\n  db1: current release " + releaseP + "\n",
			},
		},
		{
			// Case REL-041-1.
			name: "two_releases_deployed_in_this_order",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1), q(2)),
				addressWeb2: {Port: 2222, State: recordedState(t, p(7), q(8))},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseQ, releaseQ},
			wantStdout: []string{
				"Environment default of the project myapp: uniform\nReleases, newest first (2 of 2):\n" +
					"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  current on 2 of 2 servers\n" +
					"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  succeeded earlier on 2 of 2 servers\n",
			},
		},
		{
			// Case REL-006-1: two servers with the current release P and
			// one with Q.
			name: "mixed_environment",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1)),
				addressWeb2: {Port: 2222, State: recordedState(t, p(1))},
				addressDB1:  recording(t, p(1), q(2)),
			},
			in:            invocation{args: three},
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentMixed,
			wantCurrent:   []string{releaseP, releaseP, releaseQ},
			wantStdout: []string{
				"Environment default of the project myapp: mixed\n",
				"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  current on 1 of 3 servers\n",
				"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  current on 2 of 3, succeeded earlier on 1\n",
				"  db1: current release " + releaseQ + "\n",
			},
		},
		{
			// A server on which nothing was deployed differs from one
			// that has a current release.
			name: "one_server_without_a_release",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1)),
				addressWeb2: {Port: 2222, State: recordedState(t)},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentMixed,
			wantCurrent:   []string{releaseP, "none"},
			wantStdout:    []string{"current on 1 of 2 servers\n", "  web2: no current release\n"},
		},
		{
			// Case REL-006-3: Q replaced the service worker on both
			// servers and left web in the container of P.
			name: "release_limited_to_services",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1), q(2, limitedToWorker)),
				addressWeb2: {Port: 2222, State: recordedState(t, p(1), q(2, limitedToWorker))},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseQ, releaseQ},
			wantStdout:    []string{"Environment default of the project myapp: uniform\n", "current on 2 of 2 servers, limited to services\n"},
		},
		{
			// The order of the releases on a server is that of the
			// sequence numbers, never that of the identifiers: after a
			// rollback the release with the smaller identifier is current
			// and is listed first.
			name: "rollback_to_the_release_before",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1), q(2), p(3, asRollback, afterRelease(releaseQ))),
				addressWeb2: {Port: 2222, State: recordedState(t, p(1), q(2), p(3, asRollback, afterRelease(releaseQ)))},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseP, releaseP},
			wantStdout: []string{
				"  " + releaseP + "  version " + versionP + "  rollback  2026-12-31T08:00:05Z  ben@laptop  current on 2 of 2 servers\n" +
					"  " + releaseQ + "  version " + versionQ + "  deploy    2026-12-29T14:30:20Z  ana@laptop  succeeded earlier on 2 of 2 servers\n",
			},
		},
		{
			// The list holds the newest releases, as many as --limit
			// states, and says how many the servers record.
			name: "limit",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1), q(2), releaseRecord(t, 3, releaseR, state.StatusSucceeded, afterRelease(releaseQ))),
			},
			in:            invocation{args: []string{"releases", "--servers", "web1", "--limit", "2"}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseR},
			wantStdout: []string{
				"Releases, newest first (2 of 3):\n  " + releaseR + "  version " + versionR + "  deploy  2026-12-30T09:00:05Z  ana@laptop  current on 1 of 1 server\n" +
					"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  succeeded earlier on 1 of 1 server\nServers:\n",
			},
		},
		{
			// What a record of a server holds reaches the terminal without
			// its control characters.
			name: "control_characters_in_a_record",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p(1, func(r *state.Release) { r.Version, r.Operator = "3e1b\x1b[31m80a", "ana\ronline" })),
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseP},
			wantStdout:    []string{"  version 3e1b?[31m80a  deploy  2026-12-20T10:15:05Z  ana?online  current on 1 of 1 server\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Case REL-041-3: a failed deployment of the release R is listed with the
// status failed, and R is current on no server. A pending record is
// marked as a run that is open or was interrupted, and the current
// release of its server stays the release before (case STA-020-5, as far
// as releases shows it). A record that a run of another release closed is
// failed with the reason superseded.
//
// Spec: REL-041
// Spec: REL-006
// Spec: STA-020
func TestReleases_FailedAndPendingRecords(t *testing.T) {
	golden := goldenFolder(t, "releases")
	p := releaseRecord(t, 1, releaseP, state.StatusSucceeded)
	web := []string{"releases", "--servers", "web"}
	tests := []releasesCase{
		{
			name: "failed_and_pending_record",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p, releaseRecord(t, 2, releaseR, state.StatusFailed, afterRelease(releaseP))),
				addressWeb2: {Port: 2222, State: recordedState(t, p, releaseRecord(t, 2, releaseR, state.StatusPending, afterRelease(releaseP)))},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseP, releaseP},
			wantStdout: []string{
				"Environment default of the project myapp: uniform\n",
				"  " + releaseR + "  version " + versionR + "  deploy  2026-12-30T09:00:05Z  ana@laptop  pending on 1 of 2, failed on 1\n",
				"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  current on 2 of 2 servers\n",
				"  web1: current release " + releaseP + "\n",
				"  web2: current release " + releaseP + "; record 2 of the release " + releaseR + " is pending: a run is open or was interrupted\n",
			},
		},
		{
			// Case REL-041-3: the first deployment of an environment
			// failed on both servers.
			name: "failed_deployment",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, releaseRecord(t, 1, releaseR, state.StatusFailed)),
				addressWeb2: {Port: 2222, State: recordedState(t, releaseRecord(t, 1, releaseR, state.StatusFailed, func(r *state.Release) {
					reason := state.ReasonNotStarted
					r.Reason = &reason
				}))},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentNone,
			wantCurrent:   []string{"none", "none"},
			wantStdout: []string{
				"Environment default of the project myapp: none\n",
				"  " + releaseR + "  version " + versionR + "  deploy  2026-12-30T09:00:05Z  ana@laptop  failed on 2 of 2 servers\n",
				"  web1: no current release\n  web2: no current release\n",
			},
		},
		{
			// A run of R found the record of Q pending and closed it. R
			// then succeeded.
			name: "superseded_record",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p,
					releaseRecord(t, 2, releaseQ, state.StatusFailed, afterRelease(releaseP), superseded),
					releaseRecord(t, 3, releaseR, state.StatusSucceeded, afterRelease(releaseP))),
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseR},
			wantStdout: []string{
				"  " + releaseR + "  version " + versionR + "  deploy  2026-12-30T09:00:05Z  ana@laptop  current on 1 of 1 server\n" +
					"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  failed on 1 of 1 server\n" +
					"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  succeeded earlier on 1 of 1 server\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}

	// The reason of the superseded record is shown with the release.
	t.Run("reason_of_a_superseded_record", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
			addressWeb1: recording(t, p, releaseRecord(t, 2, releaseQ, state.StatusFailed, afterRelease(releaseP), superseded)),
		})
		got := s.run(invocation{args: []string{"releases", releaseQ}, env: isolated()})
		if want := "  record 2: deploy, failed, reason superseded, scope all, created 2026-12-29T14:30:20Z, finished 2026-12-29T14:31:00Z\n"; got.class != exit.Success || !strings.Contains(got.stdout, want) {
			t.Errorf("run: got the exit class %d and the standard output %q, want 0 and the line %q", got.class, got.stdout, want)
		}
	})
}

// With a release identifier the command shows that release in detail: for
// each server its records with sequence number, kind, status, reason and
// times, for each service the image, the definition hash, the replacement
// mode and the result, and the recorded state of each pre-switch entry.
// Case REL-041-2: with --definition the stored definitions are printed,
// from the record alone. A release that no server records ends the
// command with exit class 1.
//
// Spec: REL-041
// Spec: REL-004
// Spec: CLI-023
func TestReleases_OneRelease(t *testing.T) {
	golden := goldenFolder(t, "releases")
	p := releaseRecord(t, 1, releaseP, state.StatusSucceeded)
	q := releaseRecord(t, 2, releaseQ, state.StatusSucceeded, afterRelease(releaseP))
	failedQ := releaseRecord(t, 2, releaseQ, state.StatusFailed, afterRelease(releaseP))
	continuedQ := releaseRecord(t, 3, releaseQ, state.StatusSucceeded, afterRelease(releaseP), func(r *state.Release) {
		r.Created = r.Created.Add(10 * time.Minute)
		finished := r.Created.Add(40 * time.Second)
		r.Finished = &finished
	})
	hosts := map[string]standInHost{
		addressWeb1: {State: withFiles(recordedState(t, p, q), gateOf(t))},
		addressWeb2: {Port: 2222, State: withFiles(recordedState(t, p, failedQ, continuedQ), gateOf(t))},
		addressDB1:  recording(t, p),
	}
	three := func(arguments ...string) []string {
		return append([]string{"releases", "--servers", "web,db1"}, arguments...)
	}
	image := "registry.example.com/myapp/web@sha256:" + strings.Repeat("3f9a1c2b", 8)
	tests := []releasesCase{
		{
			name: "one_release_by_its_identifier", hosts: hosts,
			in:            invocation{args: three(releaseQ)},
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentMixed,
			wantCurrent:   []string{releaseQ, releaseQ, releaseP},
			wantStdout: []string{
				"Release " + releaseQ + ": version " + versionQ + ", current on 2 of 3 servers\n",
				"web1:\n  record 2: deploy, succeeded, scope all, created 2026-12-29T14:30:20Z, finished 2026-12-29T14:31:00Z\n" +
					"    version " + versionQ + ", manifest hash sha256:" + strings.Repeat("3f9a1c2b", 8) + ", previous release " + releaseP + "\n" +
					"    operation 3f9a1c2b5d6e7f8091a2b3c4d5e6f708, operator ana@laptop, recorded by starshift 1.4.2\n" +
					"    service web: image " + image + ", platform linux/amd64, definition hash 1:" + strings.Repeat("3f9a1c2b", 8) + ", mode start-first, result done\n",
				"    service worker: image registry.example.com/myapp/worker@sha256:" + strings.Repeat("3f9a1c2b", 8) + ", platform linux/amd64, definition hash 1:" + strings.Repeat("3f9a1c2b", 8) + ", mode stop-first, result done\n" +
					"  pre-switch entries:\n" +
					"    migrate: completed, where web1, run 7c1d0a9b8e2f, operation 3f9a1c2b5d6e7f8091a2b3c4d5e6f708, at 2026-12-29T14:30:31Z\n" +
					"    2: skipped, where operator, operation 3f9a1c2b5d6e7f8091a2b3c4d5e6f708, at 2026-12-29T14:30:33Z\n",
				// The records of a server are the newest first.
				"web2:\n  record 3: deploy, succeeded, scope all, created 2026-12-29T14:40:20Z, finished 2026-12-29T14:41:00Z\n",
				"  record 2: deploy, failed, reason error, scope all, created 2026-12-29T14:30:20Z, finished 2026-12-29T14:31:00Z\n",
				"    error: phase rollout, service web, exit class 1: the new container of web did not become ready (rollout.not_ready)\n" +
					"    service web: image " + image + ", platform linux/amd64, definition hash 1:" + strings.Repeat("3f9a1c2b", 8) + ", mode start-first, result failed\n" +
					"    service worker: image registry.example.com/myapp/worker@sha256:" + strings.Repeat("3f9a1c2b", 8) + ", platform linux/amd64, definition hash 1:" + strings.Repeat("3f9a1c2b", 8) + ", mode stop-first, result not_started\n",
				"db1: not recorded\n",
				"Servers:\n  web1: current release " + releaseQ + "\n  web2: current release " + releaseQ + "\n  db1: current release " + releaseP + "\n",
			},
		},
		{
			// Case REL-041-2.
			name: "one_release_with_its_definitions", hosts: hosts,
			in:            invocation{args: three(releaseQ, "--definition")},
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentMixed,
			wantCurrent:   []string{releaseQ, releaseQ, releaseP},
			wantStdout: []string{
				"    service web: image " + image + ", platform linux/amd64, definition hash 1:" + strings.Repeat("3f9a1c2b", 8) + ", mode start-first, result done\n" +
					"      definition:\n        {\n          \"image\": \"" + image + "\",\n          \"command\": [\n            \"bin/web\"\n          ],\n" +
					"          \"environment\": {\n            \"LOG_LEVEL\": \"info\"\n          },\n" +
					"          \"secrets\": [\n            {\n              \"name\": \"database_password\",\n              \"delivery\": \"file\"\n            }\n          ]\n        }\n",
			},
		},
		{
			name: "identifier_that_no_server_holds", hosts: hosts,
			in:            invocation{args: three(releaseR)},
			wantClass:     exit.Failed,
			wantCode:      exit.ReleaseNotRecorded,
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentMixed,
			wantCurrent:   []string{releaseQ, releaseQ, releaseP},
			wantStdout: []string{
				"Release " + releaseR + ": recorded on no selected server that was read\nServers:\n  web1: current release " + releaseQ + "\n",
				"Release records read on 3 of 3 selected servers.\n",
			},
			wantStderr: []string{
				"Error: the release " + releaseR + " is recorded on no selected server (release.not_recorded)\n  Scope:     release " + releaseR + "\n",
				"starshift releases\n",
			},
		},
		{
			// A record of the pre-switch entries that cannot be parsed
			// says nothing about an entry: every entry counts as started.
			name: "pre_switch_entries_that_cannot_be_read",
			hosts: map[string]standInHost{
				addressWeb1: {State: withFiles(recordedState(t, p, q), map[string]string{"projects/myapp/default/hooks/" + releaseQ + ".json": `{"format": 1, "subj`})},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1", releaseQ}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseQ},
			wantStdout:    []string{"  pre-switch entries: unknown; their record cannot be read, so every entry counts as started with an outcome that is not known\n"},
		},
		{
			// The answer of the operator for a record that could not be
			// read names no entry and holds for all of them.
			name: "pre_switch_entries_completed_as_a_whole",
			hosts: map[string]standInHost{
				addressWeb1: {State: withFiles(recordedState(t, p, q), map[string]string{"projects/myapp/default/hooks/" + releaseQ + ".json": `{"format": 1, "subject": "` + releaseQ + `", "servers": ["web1"], "entries": [], "completed": true}`})},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1", releaseQ}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseQ},
			wantStdout:    []string{"  pre-switch entries: every entry is recorded as completed, as the operator stated\n"},
		},
		{
			name: "release_without_pre_switch_entries",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, p, q),
			},
			in:            invocation{args: []string{"releases", releaseP, "--servers", "web1"}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUniform,
			wantCurrent:   []string{releaseQ},
			wantStdout: []string{
				"Release " + releaseP + ": version " + versionP + ", succeeded earlier on 1 of 1 server\n",
				"    version " + versionP + ", manifest hash sha256:" + strings.Repeat("9b8c7d6e", 8) + ", previous release none\n",
				"  pre-switch entries: none recorded\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}

	// The document holds the records and the pre-switch entries of the
	// release for each server, and the stored definitions exactly with
	// --definition.
	for _, definition := range []bool{false, true} {
		t.Run("document_with_definitions_"+strconv.FormatBool(definition), func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, hosts)
			args := three(releaseQ, "--output", "json")
			if definition {
				args = append(args, "--definition")
			}
			doc := decode(t, s.run(invocation{args: args, env: isolated()}).stdout)
			detail, _ := doc["detail"].(map[string]any)
			servers, _ := detail["servers"].([]any)
			if detail["release"] != releaseQ || len(servers) != 3 {
				t.Fatalf("detail of the document: got the release %v and %d servers, want %s and the 3 selected servers", detail["release"], len(servers), releaseQ)
			}
			var counts []int
			for _, server := range servers {
				entry, _ := server.(map[string]any)
				records, _ := entry["records"].([]any)
				counts = append(counts, len(records))
				for _, record := range records {
					services, _ := record.(map[string]any)["services"].([]any)
					for _, service := range services {
						if shown := service.(map[string]any)["definition"] != nil; shown != definition {
							t.Errorf("definition of a service of %v: got one: %t, want one exactly with --definition", entry["name"], shown)
						}
					}
				}
				gate, _ := entry["pre_switch"].(map[string]any)
				entries, _ := gate["entries"].([]any)
				if want := map[string]int{"web1": 2, "web2": 2, "db1": 0}[entry["name"].(string)]; len(entries) != want {
					t.Errorf("pre-switch entries of %v: got %d, want %d", entry["name"], len(entries), want)
				}
			}
			if want := []int{1, 2, 0}; !slices.Equal(counts, want) {
				t.Errorf("records of the release on the servers: got %v, want %v", counts, want)
			}
			releases, _ := doc["releases"].([]any)
			if len(releases) != 1 || doc["limit"] != nil || doc["recorded"] != float64(2) {
				t.Errorf("list of the document: got %d releases, the limit %v and %v recorded, want the named release alone, no limit and 2 recorded", len(releases), doc["limit"], doc["recorded"])
			}
		})
	}
}

// Cases REL-006-6 and REL-006-7: a record that cannot be read is not
// counted and is reported with its file name. When it is newer than the
// newest succeeded record, the current release of the server is unknown,
// and the older release is listed as recorded and is not taken in its
// place; when it is older, the current release is derived from the
// records above it. Case DST-027-2, for releases: a record of a later
// format is shown as a record that cannot be read, with a warning that
// names the minimum version of starshift, and nothing is changed.
//
// Spec: REL-006
// Spec: REL-041
// Spec: DST-027
func TestReleases_UnreadableRecords(t *testing.T) {
	golden := goldenFolder(t, "releases")
	broken := `{"format": 1, "rel`
	directory := "projects/myapp/default/releases/"
	p := func(seq uint64) state.Release { return releaseRecord(t, seq, releaseP, state.StatusSucceeded) }
	q := func(seq uint64) state.Release {
		return releaseRecord(t, seq, releaseQ, state.StatusSucceeded, afterRelease(releaseP))
	}
	web := []string{"releases", "--servers", "web"}
	tests := []releasesCase{
		{
			// Case REL-006-6 on web1, and case REL-006-7 on web2.
			name: "unreadable_record",
			hosts: map[string]standInHost{
				addressWeb1: {State: withFiles(recordedState(t, p(41)), map[string]string{directory + "42-" + releaseQ + ".json": broken})},
				addressWeb2: {Port: 2222, State: withFiles(recordedState(t, p(41), q(42)), map[string]string{directory + "40-" + releaseR + ".json": broken})},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown", releaseQ},
			wantStdout: []string{
				"Environment default of the project myapp: unknown\n",
				"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  current on 1 of 2 servers\n",
				"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  succeeded earlier on 2 of 2 servers\n",
				"  web1: current release unknown: a record that is newer than the newest succeeded record cannot be read\n  web2: current release " + releaseQ + "\n",
				"Unreadable records:\n  web1: /var/lib/starshift/projects/myapp/default/releases/42-" + releaseQ + ".json: ",
				"  web2: /var/lib/starshift/projects/myapp/default/releases/40-" + releaseR + ".json: ",
				"Release records read on 2 of 2 selected servers.\n",
			},
		},
		{
			// A record under the name of another, a file whose name is
			// not that of a record, and a record above the size that is
			// read. The file without a sequence number changes nothing.
			name: "files_that_are_no_records",
			hosts: map[string]standInHost{
				addressWeb1: {State: withFiles(recordedState(t, p(1), q(2)), map[string]string{
					directory + "3-" + releaseR + ".json": recordedState(t, q(2))[directory+"2-"+releaseQ+".json"],
				})},
				addressWeb2: {Port: 2222, State: withFiles(recordedState(t, p(1), q(2)), map[string]string{
					directory + "notes.txt":               "notes\n",
					directory + "1-" + releaseR + ".json": strings.Repeat(" ", script.MaxFile+2),
				})},
			},
			in:            invocation{args: web},
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown", releaseQ},
			wantStdout: []string{
				"  web1: /var/lib/starshift/projects/myapp/default/releases/3-" + releaseR + ".json: the record states another sequence number or another release than the name of its file\n",
				"  web2: /var/lib/starshift/projects/myapp/default/releases/1-" + releaseR + ".json: the file has more than the 16777216 bytes that are read of a file of the state directory\n",
				"  web2: /var/lib/starshift/projects/myapp/default/releases/notes.txt: the name is not that of a release record\n",
			},
		},
		{
			// Case DST-027-2, for releases.
			name: "record_of_a_later_format",
			hosts: map[string]standInHost{
				addressWeb1: {State: withFiles(recordedState(t, p(1)), map[string]string{
					directory + "2-" + releaseQ + ".json": `{"format": 2, "release": "` + releaseQ + `", "seq": 2, "state": "live"}`,
					state.VersionFile:                     `{"format": 2, "min_tool": "2.0", "engine_id": "2f6b1c0e-engine"}`,
				})},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStdout: []string{
				"  " + releaseP + "  version " + versionP + "  deploy  2026-12-20T10:15:05Z  ana@laptop  succeeded earlier on 1 of 1 server\n",
				"  web1: /var/lib/starshift/projects/myapp/default/releases/2-" + releaseQ + ".json: the record has the format 2; this version of starshift supports the format 1\n",
			},
			wantStderr: []string{
				"Warning: the server web1 holds 1 release record of a later format than this version of starshift supports, which is shown as a record that cannot be read; " +
					"the state directory names starshift 2.0 as the minimum version that reads it\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Case REL-006-2 and case CLI-029-13, for releases: a server that cannot
// be read is shown as unknown, the others are listed, the state of the
// environment is unknown, and the exit class is 1. A server is not read
// for every reason: it cannot be reached, it accepts no identity, it has
// no state directory, or its state directory cannot be read.
//
// Spec: REL-041
// Spec: REL-006
// Spec: CLI-029
// Spec: HST-042
func TestReleases_ServersThatAreNotRead(t *testing.T) {
	golden := goldenFolder(t, "releases")
	q := releaseRecord(t, 2, releaseQ, state.StatusSucceeded)
	tests := []releasesCase{
		{
			// Case REL-006-2: one of three servers cannot be reached.
			name: "server_that_cannot_be_reached",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, q),
				addressWeb2: {Port: 2222, State: recordedState(t, q)},
				addressDB1: {Connection: standInConnection{
					Log: "debug1: Connecting to db1.example.com [198.51.100.20] port 22.\r\nssh: connect to host db1.example.com port 22: Network is unreachable\r\n",
				}},
			},
			in:            invocation{args: []string{"releases", "--servers", "web,db1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHUnreachable,
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{releaseQ, releaseQ, "unknown"},
			wantStdout: []string{
				"Environment default of the project myapp: unknown\n",
				"  " + releaseQ + "  version " + versionQ + "  deploy  2026-12-29T14:30:20Z  ana@laptop  current on 2 of 3 servers\n",
				"  web1: current release " + releaseQ + "\n  web2: current release " + releaseQ + "\n  db1: unknown, not read (ssh.unreachable)\n",
				"Release records read on 2 of 3 selected servers.\n",
			},
			wantStderr: []string{"Error: the server db1 cannot be reached (ssh.unreachable)\n  Scope:     server db1\n"},
		},
		{
			name: "server_that_fails_to_authenticate",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, q),
				addressWeb2: {Port: 2222, Connection: standInConnection{Log: "deploy@192.0.2.12: Permission denied (publickey).\r\n"}},
			},
			in:            invocation{args: []string{"releases", "--servers", "web"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHAuthentication,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{releaseQ, "unknown"},
			wantStdout:    []string{"  web2: unknown, not read (ssh.authentication)\nRelease records read on 1 of 2 selected servers.\n"},
			wantStderr:    []string{"Error: the authentication on the server web2 failed (ssh.authentication)\n  Scope:     server web2\n"},
		},
		{
			// A server that was never set up records no release and is
			// told apart from a server on which nothing was deployed.
			name: "server_without_a_state_directory",
			hosts: map[string]standInHost{
				addressWeb1: {NoStateDirectory: true},
				addressWeb2: {Port: 2222, State: recordedState(t, q)},
			},
			in:            invocation{args: []string{"releases", "--servers", "web"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateDirectoryMissing,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown", releaseQ},
			wantStdout:    []string{"  web1: unknown, not read (state.directory_missing)\n  web2: current release " + releaseQ + "\n"},
			wantStderr: []string{
				"Error: the server web1 has no state directory (state.directory_missing)\n",
				"the directory /var/lib/starshift does not exist on the server",
				"starshift server setup --servers web1\n",
			},
		},
		{
			name: "state_directory_that_is_a_link",
			hosts: map[string]standInHost{
				addressWeb1: {StateLink: true},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateDirectoryUnusable,
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStderr:    []string{"the state directory /var/lib/starshift is a symbolic link or no directory"},
		},
		{
			// An answer that is not the answer of the script is never read
			// as a record.
			name: "answer_that_is_not_understood",
			hosts: map[string]standInHost{
				addressWeb1: {Script: standInScript{Stdout: "bash: head: command not found\nstarshift names 0 0\n", Status: 127}},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.StateReadFailed,
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStdout:    []string{"  web1: unknown, not read (state.read_failed)\nRelease records read on 0 of 1 selected server.\n"},
			wantStderr:    []string{"fixed script state-list failed (shell, exit status 127)"},
		},
		{
			// The connection ends while a script runs. The scripts only
			// read, so nothing was changed.
			name: "connection_that_ends_during_the_read",
			hosts: map[string]standInHost{
				addressWeb1: {State: recordedState(t, q), Script: standInScript{Lost: true}},
			},
			in:            invocation{args: []string{"releases", "--servers", "web1"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHConnectionLost,
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStderr:    []string{"Error: the connection to the server web1 ended (ssh.connection_lost)\n", "nothing was changed on the server by this invocation"},
		},
		{
			// The release may be recorded on the server that was not
			// read: both errors are reported.
			name: "release_on_no_server_that_was_read",
			hosts: map[string]standInHost{
				addressWeb1: recording(t, q),
				addressWeb2: {Port: 2222, Connection: standInConnection{Log: "deploy@192.0.2.12: Permission denied (publickey).\r\n"}},
			},
			in:            invocation{args: []string{"releases", releaseP, "--servers", "web"}},
			wantClass:     exit.Failed,
			wantCode:      exit.SSHAuthentication,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{releaseQ, "unknown"},
			wantStderr: []string{
				"Error: the authentication on the server web2 failed (ssh.authentication)\n",
				"Error: the release " + releaseP + " is recorded on no selected server (release.not_recorded)\n",
				"that was read on 1 of 2 selected servers names the release",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// The command line of releases takes one release identifier at most, in
// its full form, and a limit of one or more. An option that has no effect
// for the form of the command is stated and is no error. Nothing is
// contacted for a command line that is not valid.
//
// Spec: REL-041
// Spec: CLI-003
func TestReleases_CommandLine(t *testing.T) {
	hosts := map[string]standInHost{addressWeb1: recording(t, releaseRecord(t, 1, releaseP, state.StatusSucceeded))}
	rejected := []struct {
		name     string
		args     []string
		wantCode exit.Code
		want     string
	}{
		{name: "identifier_in_a_short_form", args: []string{"releases", "9b8c7d6e"}, wantCode: exit.UsageInvalidValue, want: `"9b8c7d6e" is not a release identifier`},
		{name: "identifier_in_upper_case", args: []string{"releases", "20261220-101500-9B8C7D6E"}, wantCode: exit.UsageInvalidValue, want: "is not a release identifier"},
		{name: "two_identifiers", args: []string{"releases", releaseP, releaseQ}, wantCode: exit.UsageUnexpectedArgument, want: "releases takes at most 1 argument"},
		{name: "limit_of_zero", args: []string{"releases", "--limit", "0"}, wantCode: exit.UsageInvalidValue, want: `"0" is not a value of --limit`},
		{name: "limit_that_is_no_number", args: []string{"releases", "--limit", "all"}, wantCode: exit.UsageInvalidValue, want: `"all" is not a value of --limit`},
		{name: "limit_with_a_sign", args: []string{"releases", "--limit=-1"}, wantCode: exit.UsageInvalidValue, want: `"-1" is not a value of --limit`},
		{name: "option_of_services", args: []string{"releases", "--services", "web"}, wantCode: exit.UsageOptionNotApplicable, want: "--services does not apply to releases"},
		{name: "option_that_takes_a_lock", args: []string{"releases", "--lock-wait", "5m"}, wantCode: exit.UsageOptionNotApplicable, want: "--lock-wait does not apply to releases"},
		{name: "confirmation", args: []string{"releases", "--yes"}, wantCode: exit.UsageOptionNotApplicable, want: "--yes does not apply to releases"},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
			got := s.run(invocation{args: tt.args, env: isolated()})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.wantCode) || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("run: got the exit class %d, the code %q and the standard error %q, want 2, %q and the text %q", got.class, codeOf(got.err), got.stderr, tt.wantCode, tt.want)
			}
			if !strings.Contains(got.stderr, "Usage: starshift releases [<release>]") {
				t.Errorf("standard error: got %q, want the synopsis of the command", got.stderr)
			}
			if starts := s.allStarts(); len(starts) != 0 || got.stdout != "" {
				t.Errorf("run: got %d starts of the client and the standard output %q, want nothing before the command line is valid", len(starts), got.stdout)
			}
		})
	}

	withoutEffect := []struct {
		name string
		args []string
		want string
	}{
		{name: "definition_without_a_release", args: []string{"releases", "--definition"}, want: "The option --definition has no effect without a release identifier.\n"},
		{name: "limit_with_a_release", args: []string{"releases", releaseP, "--limit", "3"}, want: "The option --limit has no effect with a release identifier.\n"},
	}
	for _, tt := range withoutEffect {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
			got := s.run(invocation{args: tt.args, env: isolated()})
			if got.class != exit.Success || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("run: got the exit class %d and the standard error %q, want 0 and the notice %q", got.class, got.stderr, tt.want)
			}
		})
	}

	// The default of --limit is 20.
	t.Run("default_limit", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		doc := decode(t, s.run(invocation{args: []string{"releases", "--output", "json"}, env: isolated()}).stdout)
		if doc["limit"] != float64(20) {
			t.Errorf("limit of the document: got %v, want 20", doc["limit"])
		}
	})
}

// The help of releases states the argument, the options of REL-041 and no
// others, and the exit classes, and the overview lists the command among
// the commands of releases and recovery.
//
// Spec: REL-041
// Spec: CLI-002
// Spec: CLI-042
func TestReleases_Help(t *testing.T) {
	golden := goldenFolder(t, "releases")
	got := run(t, nil, "releases", "--help")
	golden.check(t, "help.golden", got.stdout)
	if got.class != exit.Success || got.stderr != "" {
		t.Errorf("run: got the exit class %d and %q on standard error, want 0 and nothing", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift releases [<release>] [--definition] [--limit <number>] [--servers <selection>]",
		"takes no lock and changes nothing",
		"--definition ", "--limit <number>", "Default: 20.", "--servers <selection>", "Default: the whole inventory.",
		"--ssh-profile <operator|isolated>", "--connect-timeout <duration>", "--connect-parallel <number>", "--timeout <duration>",
		"\n  0    ", "\n  1    ", "\n  2    ", "\n  3    ", "\n  4    ",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help of releases:\n got %q\nwant it to contain %q", got.stdout, want)
		}
	}
	cmd := commandNamedOrFail(t, commandReleases)
	var own []string
	for _, opt := range cmd.options {
		own = append(own, opt.name)
	}
	if want := []string{optionDefinition, optionLimit}; !slices.Equal(own, want) || cmd.maxArguments != 1 {
		t.Errorf("command releases: got the options %q and at most %d arguments, want the options of REL-041, %q, and one argument", own, cmd.maxArguments, want)
	}
	// An identifier of an example is one that the command accepts.
	for _, example := range cmd.examples {
		for _, word := range strings.Fields(example)[2:] {
			if !strings.HasPrefix(word, "-") && strings.Count(word, "-") == 2 && !state.ValidRelease(word) {
				t.Errorf("example %q: got the release identifier %q, want one that the command accepts", example, word)
			}
		}
	}
	if overview := run(t, nil, "--help").stdout; !strings.Contains(overview, "\n  releases         List releases\n") {
		t.Errorf("overview:\n got %q\nwant the command releases in the group of releases and recovery", overview)
	}
}

// The debug log names the fixed scripts by their stable names and the
// SHA-256 digests of their texts.
//
// Spec: HST-036
func TestReleases_DebugLogNamesTheScripts(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: recording(t)})
	got := s.run(invocation{args: []string{"releases", "-vv"}, env: isolated()})
	if got.class != exit.Success {
		t.Fatalf("run: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
	for _, reading := range []script.Script{script.StateList(), script.StateRead()} {
		if want := "Fixed script " + reading.Name() + ", SHA-256 " + reading.Digest() + ".\n"; !strings.Contains(got.stderr, want) {
			t.Errorf("standard error: got %q, want the line %q", got.stderr, want)
		}
	}
}

// All selected servers are read at the same time, within the limit of
// --connect-parallel, and every server is reported once, in the order of
// the inventory, whatever the order in which the servers answered. Each
// server is read with one listing and one read for each of its records.
//
// Spec: REL-041
// Spec: HST-039
func TestReleases_ManyServers(t *testing.T) {
	const count = 12
	var configuration strings.Builder
	configuration.WriteString("version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\nservers:\n")
	hosts := map[string]standInHost{}
	var want strings.Builder
	want.WriteString("Servers:\n")
	for i := range count {
		name, address := "node"+strconv.Itoa(i+1), "192.0.2."+strconv.Itoa(i+101)
		configuration.WriteString("  " + name + ":\n    host: " + address + "\n    user: deploy\n")
		hosts[address] = recording(t, releaseRecord(t, 1, releaseP, state.StatusSucceeded), releaseRecord(t, 2, releaseQ, state.StatusSucceeded))
		want.WriteString("  " + name + ": current release " + releaseQ + "\n")
	}
	configuration.WriteString("services:\n  web:\n    port: 8080\n    servers: [node1]\n")
	want.WriteString("Release records read on 12 of 12 selected servers.\n")
	for _, parallel := range []string{"1", "3", "64"} {
		t.Run("connect_parallel_"+parallel, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": configuration.String()}, hosts)
			got := s.run(invocation{args: []string{"releases", "--connect-parallel", parallel}, env: isolated()})
			if got.class != exit.Success || !strings.HasSuffix(got.stdout, want.String()) || !strings.Contains(got.stdout, "current on 12 of 12 servers\n") {
				t.Errorf("run: got the exit class %d and the standard output %q, want 0 and its end %q\nstandard error: %s", got.class, got.stdout, want.String(), got.stderr)
			}
			if sessions := s.sessions(); len(sessions) != 3*count {
				t.Errorf("sessions: got %d, want one listing and two reads for each of the %d servers", len(sessions), count)
			}
			s.checkReadingSessions(t)
		})
	}
}

// The first signal begins the orderly end of releases: no further server
// is started, a server that was not started has the result not_started,
// the work in progress is ended, the connections are closed, the runtime
// directory is removed, and the result so far is reported. The exit class
// is that of the signal. The limit of --timeout ends the command in the
// same way, with exit class 1.
//
// Case HST-042-3, for releases.
//
// Spec: CLI-032
// Spec: CLI-009
// Spec: HST-042
func TestSignal_OrderlyEndOfReleases(t *testing.T) {
	golden := goldenFolder(t, "releases")
	q := releaseRecord(t, 2, releaseQ, state.StatusSucceeded)
	// web2 does not answer while its connection is opened.
	connecting := map[string]standInHost{
		addressWeb1:  recording(t, q),
		addressWeb2:  {Port: 2222, Connection: standInConnection{Hang: true}},
		addressDB1:   recording(t, q),
		addressTools: recording(t, q),
	}
	// web1 does not answer while its records are read.
	reading := map[string]standInHost{
		addressWeb1: {State: recordedState(t, q), Script: standInScript{Hang: true}},
	}
	tests := []releasesCase{
		{
			// With one connection at a time, the servers after web2 are not
			// started. The connection to web1 is open, and its records are
			// not read any more.
			name: "signal_while_a_connection_is_opened", hosts: connecting,
			in: invocation{
				args:    []string{"releases", "--connect-parallel", "1"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass:     exit.Interrupted,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb1, addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown", "unknown", "unknown", "unknown"},
			wantStdout: []string{
				"Environment default of the project myapp: unknown\nNo release is recorded on the servers that were read.\n",
				"  web1: unknown, not read (interrupted.signal)\n  web2: unknown, not read (interrupted.signal)\n  db1: unknown, not started (interrupted.signal)\n  tools: unknown, not started (interrupted.signal)\n",
				"Release records read on 0 of 4 selected servers.\n",
			},
			wantStderr: []string{
				signalLine("SIGINT"),
				"the signal SIGINT was received while the connection to the server web2 was being established",
				"the work on the servers web1 and web2 was ended, and no work was started on the servers db1 and tools",
			},
		},
		{
			name: "sigterm_while_a_connection_is_opened", hosts: connecting,
			in: invocation{
				args:    []string{"releases", "--servers", "web2"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGTERM}},
			},
			wantClass:     exit.Terminated,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb2},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStdout:    []string{"  web2: unknown, not read (interrupted.signal)\nRelease records read on 0 of 1 selected server.\n"},
			wantStderr:    []string{signalLine("SIGTERM")},
		},
		{
			// The connections are open, and a script of web1 runs: the
			// session is ended, and the connections are closed.
			name: "signal_while_the_records_are_read", hosts: reading,
			in: invocation{
				args:    []string{"releases", "--servers", "web1"},
				signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass:     exit.Interrupted,
			wantCode:      exit.InterruptedSignal,
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStderr: []string{
				"the signal SIGINT was received while the release records of the server web1 were being read",
				"a fixed script that was reading may still run on a server, where it changes nothing",
			},
		},
		{
			name: "signal_before_a_server_is_contacted", hosts: connecting,
			in: invocation{
				args:    []string{"releases"},
				signals: &signalPlan{at: whenVariableRead, send: []os.Signal{syscall.SIGINT}},
			},
			wantClass: exit.Interrupted,
			wantCode:  exit.InterruptedSignal,
		},
		{
			name: "limit_of_the_invocation", hosts: reading,
			in:            invocation{args: []string{"releases", "--servers", "web1", "--timeout", "1s"}, clock: true, limitHeld: true},
			wantClass:     exit.Failed,
			wantCode:      exit.TimeoutInvocation,
			wantContacted: []string{addressWeb1},
			wantState:     state.EnvironmentUnknown,
			wantCurrent:   []string{"unknown"},
			wantStderr:    []string{"the time limit of the invocation was reached: --timeout 1s", "while the release records of the server web1 were being read"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// A second signal ends releases at once, with the exit class of the
// first: the clients are ended, and nothing is left on the operator
// machine.
//
// Spec: CLI-033
func TestSignal_SecondSignalEndsReleasesAtOnce(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
		addressWeb1: {State: recordedState(t), Script: standInScript{Hang: true}},
	})
	got := s.run(invocation{
		args:    []string{"releases"},
		env:     isolated(),
		signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT, syscall.SIGTERM}},
		// The orderly stop cannot end before the second signal: it stays
		// at its result until the run has returned.
		stdoutBlocks: true,
	})
	if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
		t.Errorf("run: got the exit class %d and the code %q, want 130 and interrupted.signal", got.class, codeOf(got.err))
	}
	// The line of the second signal shows which of the two ended the run.
	if want := "Reading the release records of the project myapp, environment default, on 1 server: web1.\n" + signalLine("SIGINT") + "SIGTERM received again: ending at once; the command changes no server; next: run the command again\n"; got.stderr != want {
		t.Errorf("standard error:\n got %q\nwant %q", got.stderr, want)
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}
}

// A signal that arrives when every server was read changes nothing: the
// result is complete, and the exit class is that of the result.
//
// Spec: CLI-032
func TestSignal_AfterTheWorkOfReleases(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
		addressWeb1: recording(t, releaseRecord(t, 1, releaseP, state.StatusSucceeded)),
	})
	got := s.run(invocation{
		args:    []string{"releases"},
		env:     isolated(),
		signals: &signalPlan{at: whenResultWritten, send: []os.Signal{syscall.SIGINT}},
	})
	if got.class != exit.Success || !strings.Contains(got.stdout, "  web1: current release "+releaseP+"\nRelease records read on 1 of 1 selected server.\n") {
		t.Errorf("run: got the exit class %d and the standard output %q, want 0 and the whole result\nstandard error: %s", got.class, got.stdout, got.stderr)
	}
}

// releasesDocuments runs releases in the ways that are known to write its
// document without an error: for an environment without a release, for
// releases with failed, pending and unreadable records and a record of a
// later format, and for one release with its records, its pre-switch
// entries and its stored definitions.
func releasesDocuments(t *testing.T) []written {
	t.Helper()
	p := releaseRecord(t, 1, releaseP, state.StatusSucceeded)
	q := releaseRecord(t, 2, releaseQ, state.StatusSucceeded, afterRelease(releaseP), limitedToWorker)
	directory := "projects/myapp/default/releases/"
	s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, map[string]standInHost{
		addressWeb1: {State: withFiles(recordedState(t, p, q, releaseRecord(t, 3, releaseR, state.StatusFailed, afterRelease(releaseQ))), gateOf(t))},
		addressWeb2: {Port: 2222, State: withFiles(recordedState(t, p, q, releaseRecord(t, 3, releaseR, state.StatusPending, afterRelease(releaseQ))), map[string]string{
			directory + "4-" + releaseR + ".json":                `{"format": 1, "rel`,
			directory + "notes.txt":                              "notes\n",
			"projects/myapp/default/hooks/" + releaseQ + ".json": `{"format": 1, "subj`,
		})},
		addressDB1: {State: withFiles(recordedState(t, p), map[string]string{
			directory + "2-" + releaseQ + ".json": `{"format": 2}`,
			state.VersionFile:                     `{"format": 2, "min_tool": "2.0", "engine_id": "2f6b1c0e-engine"}`,
		})},
		addressTools: recording(t),
	})
	var all []written
	for _, in := range []invocation{
		{args: []string{"releases", "--output", "json"}, env: isolated()},
		{args: []string{"releases", "--servers", "tools", "--output", "json", "-vv"}, env: isolated()},
		{args: []string{"releases", "--limit", "1", "--output=json"}, env: isolated(), terminal: true},
		{args: []string{"releases", releaseQ, "--output", "json"}, env: isolated()},
		{args: []string{"releases", releaseQ, "--definition", "--servers", "web", "--output", "json"}, env: isolated()},
		{args: []string{"releases", releaseR, "--definition", "--output", "json"}, env: isolated()},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(in.args, "_"), got: s.run(in)})
	}
	return all
}

// The releases are ordered by the time at which the newest record of each
// was created, the newest first, whatever the sequence numbers on the
// servers are, and releases of one time by their identifiers, the later
// identifier first.
//
// Spec: REL-041
func TestSummarise_OrderOfReleases(t *testing.T) {
	early := time.Date(2026, 12, 29, 14, 30, 20, 0, time.UTC)
	late := early.Add(time.Hour)
	record := func(release string, seq uint64, created time.Time) state.Release {
		return state.Release{Release: release, Seq: seq, Status: state.StatusSucceeded, Created: created}
	}
	server := func(name string, records ...state.Release) *serverRecords {
		s := &serverRecords{contact: &contact{}, read: true}
		s.server.Name = name
		s.history.Records = records
		return s
	}
	tests := []struct {
		name    string
		servers []*serverRecords
		want    []string
	}{
		{
			// The sequence numbers of web2 are far above those of web1.
			name: "by_the_time_of_the_newest_record",
			servers: []*serverRecords{
				server("web1", record(releaseP, 2, late), record(releaseQ, 1, early)),
				server("web2", record(releaseQ, 40, early)),
			},
			want: []string{releaseP, releaseQ},
		},
		{
			name: "releases_of_one_time_by_their_identifiers",
			servers: []*serverRecords{
				server("web1", record(releaseP, 1, early)),
				server("web2", record(releaseR, 1, early)),
				server("web3", record(releaseQ, 1, early)),
			},
			want: []string{releaseR, releaseQ, releaseP},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, summary := range summarise(tt.servers) {
				got = append(got, summary.release)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("order of the releases: got %q, want %q", got, tt.want)
			}
		})
	}
}
