package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// TestMain adds the flag -update, which writes the golden files anew.
func TestMain(m *testing.M) {
	flag.Bool("update", false, "write the golden files in testdata anew")
	m.Run()
}

// updating reports whether the flag -update was given.
func updating() bool {
	update := flag.Lookup("update")
	return update != nil && update.Value.String() == "true"
}

// format is one format of this package, in a form that the tests of all
// formats share.
type format struct {
	// name is also the name of the fixtures of the format, without the
	// extension.
	name string
	// extension is the extension of the fixtures.
	extension string
	kind      Kind
	// carriesFormat is false for the audit line, which has no format of
	// its own.
	carriesFormat bool
	// recode decodes the content of a file and encodes the result again.
	recode func(file string, data []byte) ([]byte, error)
}

func (f format) fixture() string { return f.name + f.extension }

func formats() []format {
	return []format{
		{name: "version", extension: ".json", kind: KindVersion, carriesFormat: true, recode: func(file string, data []byte) ([]byte, error) {
			v, err := DecodeVersion(file, data)
			if err != nil {
				return nil, err
			}
			return v.Encode()
		}},
		{name: "release", extension: ".json", kind: KindRelease, carriesFormat: true, recode: func(file string, data []byte) ([]byte, error) {
			r, err := DecodeRelease(file, data)
			if err != nil {
				return nil, err
			}
			return r.Encode()
		}},
		{name: "service", extension: ".json", kind: KindService, carriesFormat: true, recode: func(file string, data []byte) ([]byte, error) {
			s, err := DecodeService(file, data)
			if err != nil {
				return nil, err
			}
			return s.Encode()
		}},
		{name: "stateful", extension: ".json", kind: KindStateful, carriesFormat: true, recode: func(file string, data []byte) ([]byte, error) {
			s, err := DecodeStateful(file, data)
			if err != nil {
				return nil, err
			}
			return s.Encode()
		}},
		{name: "gate", extension: ".json", kind: KindGate, carriesFormat: true, recode: func(file string, data []byte) ([]byte, error) {
			g, err := DecodeGate(file, data)
			if err != nil {
				return nil, err
			}
			return g.Encode()
		}},
		{name: "audit", extension: ".jsonl", kind: KindAudit, recode: recodeAudit},
	}
}

// recodeAudit decodes every line of an audit log and encodes it again.
func recodeAudit(file string, data []byte) ([]byte, error) {
	var out []byte
	for line := range bytes.Lines(data) {
		entry, err := DecodeAuditEntry(file, line)
		if err != nil {
			return nil, err
		}
		encoded, err := entry.Line()
		if err != nil {
			return nil, err
		}
		out = append(out, encoded...)
	}
	if out == nil {
		return nil, &UnreadableError{File: file, Kind: KindAudit, Reason: "no line"}
	}
	return out, nil
}

// testdata opens the directory of the fixtures and the golden files.
func testdata(tb testing.TB) *os.Root {
	tb.Helper()
	root, err := os.OpenRoot("testdata")
	if err != nil {
		tb.Fatalf("open testdata: got %v, want no error", err)
	}
	tb.Cleanup(func() {
		if err := root.Close(); err != nil {
			tb.Errorf("close testdata: got %v, want no error", err)
		}
	})
	return root
}

// readFixture reads a file of a directory below testdata.
func readFixture(tb testing.TB, directory, name string) []byte {
	tb.Helper()
	data, err := testdata(tb).ReadFile(directory + "/" + name)
	if err != nil {
		tb.Fatalf("read the fixture: got %v, want no error", err)
	}
	return data
}

// compareGolden compares got with the golden file of the name. With the
// flag -update it writes the file instead.
func compareGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	root := testdata(t)
	if updating() {
		if err := root.MkdirAll("golden", 0o750); err != nil {
			t.Fatalf("create the directory of the golden files: got %v, want no error", err)
		}
		if err := root.WriteFile("golden/"+name, got, 0o600); err != nil {
			t.Fatalf("write the golden file: got %v, want no error", err)
		}
		return
	}
	want, err := root.ReadFile("golden/" + name)
	if err != nil {
		t.Fatalf("read the golden file: got %v, want no error; run the tests with -update to create it", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s: got\n%s\nwant\n%s", name, got, want)
	}
}

// kept reports whether everything that the JSON value in holds is also in
// out: every member of every object and every element of every list, with
// the same value. A time may be written in another form of the same
// instant, and a member that is null or an empty text may be left out.
func kept(in, out any) bool {
	switch in := in.(type) {
	case map[string]any:
		out, ok := out.(map[string]any)
		if !ok {
			return false
		}
		for name, value := range in {
			other, present := out[name]
			if !present && (value == nil || value == "") {
				continue
			}
			if !present || !kept(value, other) {
				return false
			}
		}
		return true
	case []any:
		out, ok := out.([]any)
		if !ok || len(in) != len(out) {
			return false
		}
		for i := range in {
			if !kept(in[i], out[i]) {
				return false
			}
		}
		return true
	case string:
		out, ok := out.(string)
		if !ok {
			return false
		}
		if in == out {
			return true
		}
		first, err := time.Parse(time.RFC3339Nano, in)
		if err != nil {
			return false
		}
		second, err := time.Parse(time.RFC3339Nano, out)
		return err == nil && first.Equal(second)
	default:
		return reflect.DeepEqual(in, out)
	}
}

// keptAll reports whether every JSON document of in is kept in the
// document at the same position of out.
func keptAll(in, out []byte) bool {
	first, second := json.NewDecoder(bytes.NewReader(in)), json.NewDecoder(bytes.NewReader(out))
	for first.More() {
		var a, b any
		if first.Decode(&a) != nil || second.Decode(&b) != nil || !kept(a, b) {
			return false
		}
	}
	return !second.More()
}

// Spec: STA-001, STA-004
func TestFormats_Golden(t *testing.T) {
	for _, f := range formats() {
		t.Run(f.name, func(t *testing.T) {
			design := readFixture(t, "design", f.fixture())
			got, err := f.recode(f.fixture(), design)
			if err != nil {
				t.Fatalf("decode and encode the example of the design: got %v, want no error", err)
			}
			compareGolden(t, f.fixture(), got)
			if !keptAll(design, got) {
				t.Errorf("got\n%s\nwant every member of the example of the design\n%s", got, design)
			}
			again, err := f.recode(f.fixture(), got)
			if err != nil {
				t.Fatalf("decode and encode the golden file: got %v, want no error", err)
			}
			if !bytes.Equal(again, got) {
				t.Errorf("second encoding: got\n%s\nwant the first encoding\n%s", again, got)
			}
			if !bytes.HasSuffix(got, []byte("\n")) {
				t.Errorf("got no line feed at the end, want one")
			}
		})
	}
}

// Spec: STA-004
func TestDecode_Fields(t *testing.T) {
	operation := "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"
	at := func(value string) time.Time {
		t.Helper()
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			t.Fatalf("parse the time: got %v, want no error", err)
		}
		return parsed
	}

	t.Run("version", func(t *testing.T) {
		got, err := DecodeVersion(VersionFile, readFixture(t, "design", "version.json"))
		want := Version{Format: 1, MinTool: "1.0", EngineID: "7TRN:IPZB:QYBB:VPBQ:UMPP:KARE:6ZNR:XE6T:7EWV:PKF4:ZOJD:TPYS"}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
	t.Run("release", func(t *testing.T) {
		got, err := DecodeRelease("release.json", readFixture(t, "design", "release.json"))
		want := Release{
			Format: 1, Release: "20261229-143015-3f9a1c2b", Seq: 7, Kind: ReleaseDeploy, Status: StatusPending,
			ManifestHash: "sha256:3f9a1c2b0c5d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f",
			Version:      "8b1f4e7a0d4e5f6c8b1f4e7a0d4e5f6c8b1f4e7a",
			Previous:     new("20261220-101500-9b8c7d6e"),
			Scope:        Scope{All: true},
			Services: map[string]ReleaseService{"web": {
				Image:          "registry.example.com/shop/web@sha256:5d41402abc4b2a76b9719d911017c5925d41402abc4b2a76b9719d911017c592",
				Platform:       "linux/amd64",
				DefinitionHash: "1:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
				Definition:     json.RawMessage(`{}`), Files: json.RawMessage(`[]`), Assets: json.RawMessage(`null`), Routes: json.RawMessage(`[]`),
				Mode: ModeStartFirst,
			}},
			Stateful:  map[string]ReleaseStateful{"db": {Action: "none"}},
			Operation: operation, Operator: "ana@laptop", ToolVersion: "1.0.0",
			Created: at("2026-12-29T14:30:21Z"), Error: json.RawMessage(`null`),
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
	t.Run("service", func(t *testing.T) {
		got, err := DecodeService("worker.json", readFixture(t, "design", "service.json"))
		want := Service{
			Format: 1, Service: "worker", Wanted: WantedRunning, Release: "20261229-143015-3f9a1c2b",
			Container: &Container{
				ID:   "4c01db0b339c8f5a4a3f6e1d2b7c9e0f4c01db0b339c8f5a4a3f6e1d2b7c9e0f",
				Name: "shop-production-worker-20261229-143015-3f9a1c2b-k7q2",
			},
			Operation: operation, Time: at("2026-12-29T14:31:02Z"),
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
	t.Run("stateful", func(t *testing.T) {
		got, err := DecodeStateful("db.json", readFixture(t, "design", "stateful.json"))
		want := Stateful{
			Format: 1, Service: "db", Wanted: WantedRunning,
			Current: Definition{
				Image:          "postgres@sha256:5d41402abc4b2a76b9719d911017c5925d41402abc4b2a76b9719d911017c592",
				Platform:       "linux/amd64",
				DefinitionHash: "1:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
				Definition:     json.RawMessage(`{}`), Files: json.RawMessage(`[]`), Routes: json.RawMessage(`[]`),
				Operation: operation, Operator: "ana@laptop", Time: at("2026-12-29T14:30:40Z"),
			},
			Container: &Container{ID: "9b8c7d6e339c8f5a4a3f6e1d2b7c9e0f4c01db0b339c8f5a4a3f6e1d2b7c9e0f", Name: "shop-production-db"},
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
	t.Run("gate", func(t *testing.T) {
		got, err := DecodeGate("gate.json", readFixture(t, "design", "gate.json"))
		want := Gate{
			Format: 1, Subject: "20261229-143015-3f9a1c2b", Servers: []string{"web1", "web2"},
			Entries: []GateEntry{{
				Name: "migrate", Where: "web1", Run: new("7c1d0a9b8e7f"), State: EntryCompleted,
				Operation: operation, Time: at("2026-12-29T14:30:55Z"),
			}},
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
	t.Run("audit", func(t *testing.T) {
		_, last, _ := bytes.Cut(readFixture(t, "design", "audit.jsonl"), []byte("\n"))
		got, err := DecodeAuditEntry(AuditFile, last)
		want := AuditEntry{
			Time: at("2026-12-29T14:32:05Z"), Event: EventEnd, Operation: operation, Kind: "deploy",
			Project: "shop", Environment: "production", Release: "20261229-143015-3f9a1c2b",
			Servers: []string{"web1", "web2"}, Services: []string{"web", "worker"},
			Account: "deploy", Operator: "ana@laptop", ToolVersion: "1.0.0",
			Outcome: "succeeded", ExitClass: new(0), DurationMS: new(int64(105000)), SkippedHooks: []string{"notify"},
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v and %v, want %+v", got, err, want)
		}
	})
}

// Spec: STA-004, DST-024, DST-027
func TestFormats_UnknownFieldsAreKept(t *testing.T) {
	for _, f := range formats() {
		t.Run(f.name, func(t *testing.T) {
			in := readFixture(t, "unknown", f.fixture())
			got, err := f.recode(f.fixture(), in)
			if err != nil {
				t.Fatalf("decode and encode a file with fields of a later version: got %v, want no error", err)
			}
			compareGolden(t, "unknown-"+f.fixture(), got)
			if !keptAll(in, got) {
				t.Errorf("got\n%s\nwant every member of\n%s", got, in)
			}
			again, err := f.recode(f.fixture(), got)
			if err != nil || !bytes.Equal(again, got) {
				t.Errorf("second encoding: got\n%s\nand %v, want the first encoding\n%s", again, err, got)
			}
		})
	}
}

// Spec: STA-002, STA-004, DST-027
func TestDecode_UnsupportedFormat(t *testing.T) {
	for _, f := range formats() {
		if !f.carriesFormat {
			continue
		}
		t.Run(f.name, func(t *testing.T) {
			// Nothing but the format is as format 1 has it.
			_, err := f.recode("some/"+f.fixture(), []byte(`{"layout": [1, 2], "format": 2, "service": 7}`))
			var unsupported *UnsupportedFormatError
			if !errors.As(err, &unsupported) {
				t.Fatalf("got %v, want an UnsupportedFormatError", err)
			}
			if unsupported.File != "some/"+f.fixture() || unsupported.Kind != f.kind || unsupported.Found != 2 {
				t.Errorf("got %+v, want the file, the kind and the format 2", unsupported)
			}
			if !strings.Contains(err.Error(), "some/"+f.fixture()) {
				t.Errorf("got %q, want the file named", err)
			}
		})
	}

	t.Run("version_names_the_minimum_version", func(t *testing.T) {
		_, err := DecodeVersion(VersionFile, []byte(`{"format": 2, "min_tool": "3.0.0", "engine_id": {"id": "x"}}`))
		var unsupported *UnsupportedFormatError
		if !errors.As(err, &unsupported) || unsupported.MinTool != "3.0.0" {
			t.Fatalf("got %v, want an UnsupportedFormatError with the minimum version 3.0.0", err)
		}
		refusal := unsupported.Refusal("web1")
		if refusal.Class != exit.Refused || refusal.Code != exit.StateUnsupportedFormat {
			t.Errorf("got class %d and code %q, want class 4 and state.unsupported_format", refusal.Class, refusal.Code)
		}
		if !strings.Contains(refusal.Message, "3.0.0") || !strings.Contains(refusal.Message, "web1") {
			t.Errorf("got the message %q, want the server and the version 3.0.0 named", refusal.Message)
		}
		if refusal.Scope.Server != "web1" || !strings.Contains(refusal.Cause, VersionFile) || refusal.Observed == "" || len(refusal.Next) == 0 {
			t.Errorf("got %+v, want the server, the file, an observed state and a next action", refusal)
		}
	})

	t.Run("minimum_version_in_another_form", func(t *testing.T) {
		tests := map[string]string{
			"control_characters": `{"format": 2, "min_tool": "3.0.0\u001b[31m"}`,
			"not_a_text":         `{"format": 2, "min_tool": 3}`,
			"missing":            `{"format": 2}`,
			"too_long":           `{"format": 2, "min_tool": "1` + strings.Repeat("0", 64) + `"}`,
		}
		for name, content := range tests {
			t.Run(name, func(t *testing.T) {
				_, err := DecodeVersion(VersionFile, []byte(content))
				var unsupported *UnsupportedFormatError
				if !errors.As(err, &unsupported) || unsupported.MinTool != "" {
					t.Fatalf("got %v, want an UnsupportedFormatError without a minimum version", err)
				}
				if message := unsupported.Refusal("web1").Message; !strings.Contains(message, "a later version") {
					t.Errorf("got the message %q, want a later version named", message)
				}
			})
		}
	})
}

// Spec: STA-005
func TestDecode_Unreadable(t *testing.T) {
	const marker = "MARKER-VALUE"
	general := map[string]string{
		"empty":              ``,
		"not_json":           `format: 1`,
		"truncated":          `{"format": 1, "serv`,
		"list":               `[{"format": 1}]`,
		"text":               `"` + marker + `"`,
		"null":               `null`,
		"two_documents":      `{"format": 1} {"format": 1}`,
		"format_missing":     `{"service": "` + marker + `"}`,
		"format_zero":        `{"format": 0}`,
		"format_negative":    `{"format": -1}`,
		"format_text":        `{"format": "1"}`,
		"format_fraction":    `{"format": 1.5}`,
		"format_null":        `{"format": null}`,
		"format_other_case":  `{"Format": 1}`,
		"only_the_format":    `{"format": 1}`,
		"wrong_type":         `{"format": 1, "service": ["` + marker + `"], "release": {"x": "` + marker + `"}, "min_tool": 1, "subject": 7}`,
		"control_characters": "{\"format\": 1, \"\x1b[31m\": 1",
	}
	for _, f := range formats() {
		if !f.carriesFormat {
			continue
		}
		for name, content := range general {
			t.Run(f.name+"/"+name, func(t *testing.T) {
				file := "projects/shop/production/" + f.fixture()
				_, err := f.recode(file, []byte(content))
				var unreadable *UnreadableError
				if !errors.As(err, &unreadable) {
					t.Fatalf("got %v, want an UnreadableError", err)
				}
				if unreadable.File != file || unreadable.Kind != f.kind || unreadable.Reason == "" {
					t.Errorf("got %+v, want the file, the kind and a reason", unreadable)
				}
				message := err.Error()
				if !strings.Contains(message, file) {
					t.Errorf("got %q, want the file named", message)
				}
				if strings.Contains(message, marker) || strings.ContainsRune(message, '\x1b') {
					t.Errorf("got %q, want no content of the file in the message", message)
				}
			})
		}
	}

	// A change of one member of a valid file that its format does not allow.
	changes := []struct {
		format string
		name   string
		old    string
		new    string
	}{
		{format: "version", name: "engine_missing", old: `"engine_id": "7TRN`, new: `"engine": "7TRN`},
		{format: "version", name: "min_tool_empty", old: `"min_tool": "1.0"`, new: `"min_tool": ""`},
		{format: "release", name: "release", old: `"release": "20261229-143015-3f9a1c2b"`, new: `"release": "../../../etc/passwd"`},
		{format: "release", name: "seq_zero", old: `"seq": 7`, new: `"seq": 0`},
		{format: "release", name: "seq_negative", old: `"seq": 7`, new: `"seq": -7`},
		{format: "release", name: "kind", old: `"kind": "deploy"`, new: `"kind": "` + marker + `"`},
		{format: "release", name: "status", old: `"status": "pending"`, new: `"status": "done"`},
		{format: "release", name: "reason_without_failure", old: `"reason": null`, new: `"reason": "error"`},
		{format: "release", name: "failure_without_reason", old: `"status": "pending"`, new: `"status": "failed"`},
		{format: "release", name: "previous", old: `"previous": "20261220-101500-9b8c7d6e"`, new: `"previous": "none"`},
		{format: "release", name: "scope_text", old: `"scope": "all"`, new: `"scope": "web"`},
		{format: "release", name: "scope_name", old: `"scope": "all"`, new: `"scope": ["web", "a/b"]`},
		{format: "release", name: "scope_null", old: `"scope": "all"`, new: `"scope": null`},
		{format: "release", name: "service_name", old: `"services": {"web"`, new: `"services": {"../web"`},
		{format: "release", name: "mode", old: `"mode": "start-first"`, new: `"mode": "overlap"`},
		{format: "release", name: "result", old: `"recreate": false, "result": null`, new: `"recreate": false, "result": "ok"`},
		{format: "release", name: "recreate_null", old: `"recreate": false`, new: `"recreate": null`},
		{format: "release", name: "stateful_name", old: `"stateful": {"db"`, new: `"stateful": {"DB"`},
		{format: "release", name: "stateful_result", old: `"action": "none", "result": null`, new: `"action": "none", "result": "ok"`},
		{format: "release", name: "operation", old: `"operation": "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"`, new: `"operation": "` + marker + `"`},
		{format: "release", name: "created", old: `"created": "2026-12-29T14:30:21Z"`, new: `"created": "` + marker + `"`},
		{format: "release", name: "finished", old: `"finished": null`, new: `"finished": "yesterday"`},
		{format: "service", name: "service", old: `"service": "worker"`, new: `"service": "work er"`},
		{format: "service", name: "wanted", old: `"wanted": "running"`, new: `"wanted": "paused"`},
		{format: "service", name: "release", old: `"release": "20261229-143015-3f9a1c2b"`, new: `"release": ""`},
		{format: "service", name: "replacing_with_a_container", old: `"replacing": false`, new: `"replacing": true`},
		{format: "service", name: "replacing_text", old: `"replacing": false`, new: `"replacing": "false"`},
		{format: "service", name: "container_without_identifier", old: `"id": "4c01db0b339c8f5a4a3f6e1d2b7c9e0f4c01db0b339c8f5a4a3f6e1d2b7c9e0f"`, new: `"id": ""`},
		{format: "service", name: "container_text", old: `"container": {`, new: `"container": "x", "other": {`},
		{format: "service", name: "time", old: `"time": "2026-12-29T14:31:02Z"`, new: `"time": 1798554662`},
		{format: "stateful", name: "current_missing", old: `"current": {`, new: `"former": {`},
		{format: "stateful", name: "current_null", old: `"previous": null`, new: `"previous": null, "current": null`},
		{format: "stateful", name: "current_operation", old: `"operation": "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"`, new: `"operation": "x"`},
		{format: "stateful", name: "previous", old: `"previous": null`, new: `"previous": {"image": "x"}`},
		{format: "stateful", name: "earlier", old: `"earlier": null`, new: `"earlier": {}`},
		{format: "stateful", name: "returning_empty", old: `"returning": null`, new: `"returning": ""`},
		{format: "stateful", name: "updating", old: `"updating": false`, new: `"updating": 0`},
		{format: "stateful", name: "wanted", old: `"wanted": "running"`, new: `"wanted": ""`},
		{format: "gate", name: "subject", old: `"subject": "20261229-143015-3f9a1c2b"`, new: `"subject": ""`},
		{format: "gate", name: "servers_missing", old: `"servers": ["web1", "web2"]`, new: `"hosts": []`},
		{format: "gate", name: "entries_null", old: `"entries": [`, new: `"entries": null, "other": [`},
		{format: "gate", name: "entry_state", old: `"state": "completed"`, new: `"state": "unknown"`},
		{format: "gate", name: "entry_name", old: `"name": "migrate"`, new: `"name": ""`},
		{format: "gate", name: "entry_operation", old: `"operation": "3f9a1c2b5d6e7f8091a2b3c4d5e6f708"`, new: `"operation": null`},
		{format: "gate", name: "entry_text", old: `"entries": [`, new: `"entries": ["` + marker + `",`},
	}
	for _, f := range formats() {
		for _, change := range changes {
			if change.format != f.name {
				continue
			}
			t.Run(f.name+"/"+change.name, func(t *testing.T) {
				design := string(readFixture(t, "design", f.fixture()))
				if strings.Count(design, change.old) == 0 {
					t.Fatalf("the fixture does not hold %q", change.old)
				}
				content := strings.Replace(design, change.old, change.new, 1)
				_, err := f.recode(f.fixture(), []byte(content))
				var unreadable *UnreadableError
				if !errors.As(err, &unreadable) {
					t.Fatalf("got %v, want an UnreadableError", err)
				}
				if strings.Contains(err.Error(), marker) {
					t.Errorf("got %q, want no content of the file in the message", err)
				}
			})
		}
	}
}

// Spec: STA-005
func TestDecodeAuditEntry_Unreadable(t *testing.T) {
	valid := `{"time":"2026-12-29T14:30:20Z","event":"start","operation":"3f9a1c2b5d6e7f8091a2b3c4d5e6f708","kind":"deploy","servers":["web1"],"services":[],"account":"deploy","operator":"ana@laptop","tool_version":"1.0.0"}`
	tests := []struct {
		name string
		line string
		ok   bool
	}{
		{name: "valid", line: valid, ok: true},
		{name: "valid_with_line_feed", line: valid + "\n", ok: true},
		{name: "empty", line: ""},
		{name: "half_a_line", line: valid[:60]},
		{name: "two_objects", line: valid + valid},
		{name: "list", line: `[` + valid + `]`},
		{name: "event", line: strings.Replace(valid, `"start"`, `"begin"`, 1)},
		{name: "operation", line: strings.Replace(valid, `3f9a1c2b5d6e7f8091a2b3c4d5e6f708`, `x`, 1)},
		{name: "kind_missing", line: strings.Replace(valid, `"kind":"deploy",`, ``, 1)},
		{name: "time", line: strings.Replace(valid, `2026-12-29T14:30:20Z`, `now`, 1)},
		{name: "exit_class_text", line: strings.Replace(valid, `"kind":"deploy"`, `"kind":"deploy","exit_class":"0"`, 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeAuditEntry(AuditFile, []byte(tt.line))
			var unreadable *UnreadableError
			switch {
			case tt.ok && err != nil:
				t.Errorf("got %v, want no error", err)
			case !tt.ok && (!errors.As(err, &unreadable) || unreadable.File != AuditFile || unreadable.Kind != KindAudit):
				t.Errorf("got %v, want an UnreadableError that names the audit log", err)
			}
		})
	}
}

// Spec: STA-005
func TestUnreadableError_Repair(t *testing.T) {
	tests := []struct {
		kind Kind
		want []string
	}{
		{kind: KindVersion, want: []string{"starshift server setup"}},
		{kind: KindRelease, want: []string{"starshift deploy", "starshift prune"}},
		{kind: KindService, want: []string{"starshift deploy", "starshift rollback", "starshift recover --resume", "starshift recover --abort"}},
		{kind: KindStateful, want: []string{""}},
		{kind: KindGate, want: []string{"starshift recover --hooks completed", "starshift recover --hooks rerun"}},
		{kind: KindAudit, want: nil},
	}
	for _, tt := range tests {
		t.Run(strings.ReplaceAll(tt.kind.String(), " ", "_"), func(t *testing.T) {
			err := &UnreadableError{File: "file", Kind: tt.kind, Reason: "reason"}
			var got []string
			for _, action := range err.Repair() {
				if action.Action == "" {
					t.Errorf("got an action without a sentence, want one")
				}
				got = append(got, action.Command)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("commands of the repair: got %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("stateful_names_the_command", func(t *testing.T) {
		err := &UnreadableError{File: "file", Kind: KindStateful, Reason: "reason"}
		if got := err.Repair()[0].Action; !strings.Contains(got, "service update") {
			t.Errorf("got %q, want service update named", got)
		}
	})
}

// Spec: STA-005
func TestEncode_RefusesWhatDecodeRefuses(t *testing.T) {
	tests := map[string]func() ([]byte, error){
		"version":       func() ([]byte, error) { return Version{}.Encode() },
		"version_other": func() ([]byte, error) { return Version{Format: 2, MinTool: "1.0", EngineID: "x"}.Encode() },
		"release":       func() ([]byte, error) { return Release{Format: Format}.Encode() },
		"service":       func() ([]byte, error) { return Service{Format: Format}.Encode() },
		"stateful":      func() ([]byte, error) { return Stateful{Format: Format}.Encode() },
		"gate":          func() ([]byte, error) { return Gate{Format: Format}.Encode() },
		"audit":         func() ([]byte, error) { return AuditEntry{}.Line() },
	}
	for name, encode := range tests {
		t.Run(name, func(t *testing.T) {
			if got, err := encode(); err == nil {
				t.Errorf("got %q, want an error", got)
			}
		})
	}
}

// Spec: STA-001
func TestEncode_TextAsWritten(t *testing.T) {
	gate := Gate{
		Format: Format, Subject: "1:9f86 & <sha256:5d41>", Servers: []string{}, Entries: []GateEntry{},
	}
	got, err := gate.Encode()
	if err != nil {
		t.Fatalf("got %v, want no error", err)
	}
	if want := `"subject": "1:9f86 & <sha256:5d41>"`; !strings.Contains(string(got), want) {
		t.Errorf("got %s, want %s in it", got, want)
	}
}
