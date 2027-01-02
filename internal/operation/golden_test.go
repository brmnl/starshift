package operation

import (
	"bytes"
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/planner"
)

// shopOneByOne returns shop with batches of one server, so that no two
// servers are rolled out at the same time and the events of a run have
// one order.
func shopOneByOne() string {
	return strings.Replace(shop, "  batch_size: 2\n", "  batch_size: 1\n", 1)
}

// What is new in every run and is replaced in a golden file: the suffix
// of a container name, and the identifier of a container in the name of
// a kept log tail.
var (
	containerSuffix = regexp.MustCompile(`(shop-default-(?:web|worker)-[0-9]{8}-[0-9]{6}-[0-9a-f]{8})-[a-z0-9]{4}`)
	tailIdentifier  = regexp.MustCompile(`-[0-9a-f]{12}\.log`)
)

// normalised returns a text of a run without what is new in every run.
func normalised(text string) string {
	text = containerSuffix.ReplaceAllString(text, "$1-xxxx")
	return tailIdentifier.ReplaceAllString(text, "-000000000000.log")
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

// presented is what one deployment wrote through the presentation of a
// command, with a fixed clock: the plain lines of standard error, the
// final summary of standard output, and the JSON document of the kind
// operation.
type presented struct {
	result   Result
	summary  output.Summary
	text     string
	document Document
	encoded  []byte
}

// present runs one deployment of a release against the servers
// themselves, through an output.Run with plain line output.
func (w *world) present(t *testing.T, run int, release planner.Release) presented {
	t.Helper()
	var stdout, stderr bytes.Buffer
	fixed := time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC)
	events := output.NewRun(output.RunSetup{
		Header: output.Header{
			ToolVersion: toolVersion,
			Command:     "deploy",
			Arguments:   []string{"deploy", "--version", release.Version, "--yes"},
			Project:     "shop",
			Environment: w.effective.Environment,
			Platform:    "linux/amd64",
			Operation:   operationOf(run),
		},
		Settings: output.Settings{Progress: output.PlainLines},
		Stdout:   &stdout,
		Stderr:   &stderr,
		Now:      func() time.Time { return fixed },
	})
	result := Deploy(t.Context(), w.request(run, release, w.direct(), events))
	summary, err := events.Finish(result.Final())
	if err != nil {
		t.Fatalf("Finish: got %v, want no error", err)
	}
	p := presented{result: result, summary: summary, document: NewDocument(toolVersion, summary, result)}
	p.text = normalised("--- standard error ---\n" + stderr.String() + "--- standard output ---\n" + stdout.String())
	encoded, err := json.MarshalIndent(p.document, "", "  ")
	if err != nil {
		t.Fatalf("encode the document: got %v, want no error", err)
	}
	p.encoded = []byte(normalised(string(encoded)) + "\n")
	return p
}

// The output of three deployments, as the presentation of a command
// writes it with a fixed clock: the plain lines of the progress, the
// final summary, and the JSON document of the kind operation with the
// plan as its member. The servers are rolled out one after another, so
// that the events have one order.
//
// Spec: CLI-018, CLI-020, CLI-023, CLI-019, REL-035, REL-036, REL-012, OPR-029
func TestDeploy_Golden(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// release is the release of the run over the first release, and
		// broken a server on which its new container fails.
		release func(w *world) planner.Release
		broken  string
		class   exit.Class
		outcome output.Outcome
	}{
		{name: "succeeded", release: (*world).two, class: exit.Success, outcome: output.OutcomeSucceeded},
		// Cases CLI-020-1 and CLI-029-1.
		{name: "partial", release: (*world).two, broken: web2, class: exit.Partial, outcome: output.OutcomePartial},
		// Cases CLI-020-2 and REL-019-1.
		{name: "unchanged", release: (*world).one, class: exit.Success, outcome: output.OutcomeUnchanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, shopOneByOne())
			w.deployed()
			if tt.broken != "" {
				w.broken(tt.broken, imageTwo)
			}
			got := w.present(t, 1, tt.release(w))
			if got.result.Class != tt.class || got.result.Outcome != tt.outcome {
				t.Fatalf("result: got the class %d and the outcome %s with %s, want %d and %s", got.result.Class, got.result.Outcome, codes(got.result), tt.class, tt.outcome)
			}
			golden(t, filepath.Join("deploy", tt.name+".txt"), []byte(got.text))
			golden(t, filepath.Join("deploy", tt.name+".json"), got.encoded)

			// What the two forms have in common.
			doc := got.document
			if doc.Schema != SchemaOperation || doc.ExitClass != tt.class || doc.Outcome != tt.outcome || doc.StateAfter != got.result.StateAfter {
				t.Errorf("document: got the schema %q, the class %d, the outcome %s and the state %s, want those of the result", doc.Schema, doc.ExitClass, doc.Outcome, doc.StateAfter)
			}
			if len(doc.Servers) != 3 || len(got.summary.Servers) != 3 {
				t.Fatalf("servers: got %d in the document and %d in the summary, want one for each of the 3 targeted servers", len(doc.Servers), len(got.summary.Servers))
			}
			for index, server := range doc.Servers {
				if row := got.summary.Servers[index]; row.Name != server.Name || row.Outcome != server.Outcome {
					t.Errorf("server %d: got %s %s in the summary and %s %s in the document, want the same", index+1, row.Name, row.Outcome, server.Name, server.Outcome)
				}
			}
			if doc.Plan == nil || doc.Plan.Mode != "deploy" || len(doc.Plan.Servers) != 3 {
				t.Errorf("plan of the document: got %+v, want the plan of the deployment with its 3 servers", doc.Plan)
			}
			if len(doc.Errors) != len(got.result.Errors) {
				t.Errorf("errors of the document: got %d, want the %d of the result", len(doc.Errors), len(got.result.Errors))
			}
			// Case REL-036-1: the total duration and one for each phase
			// that ran.
			if !strings.Contains(got.text, "Duration:") || len(doc.Phases) == 0 {
				t.Errorf("durations: got the text %q with %d phases in the document, want the total duration and the phases", got.text, len(doc.Phases))
			}
			// Case CLI-019-1: no percentage and no estimate.
			if strings.Contains(got.text, "%") && !strings.Contains(got.text, "100%") {
				t.Errorf("progress: got a percentage in %q, want none", got.text)
			}
		})
	}
}

// Every member of the document is present in every document, a release
// that no server has is null, one that is not known is the string
// unknown, and a list without an entry is an empty list.
//
// Spec: CLI-023, REL-035
func TestNewDocument_Conventions(t *testing.T) {
	result := Result{
		Operation:  operationOf(1),
		Version:    versionTwo,
		Class:      exit.Refused,
		Outcome:    output.OutcomeRefused,
		StateAfter: output.AfterUnchanged,
		Servers: []Server{
			{Name: web1, Outcome: output.ServerNotStarted, BeforeUnknown: true, CurrentUnknown: true},
			{Name: web2, Outcome: output.ServerNotStarted},
			{Name: web3, Outcome: output.ServerSucceeded, Batch: 2, Before: releaseOne, Current: releaseTwo, Services: []Service{{Name: web, Outcome: output.ServiceDone}}, Stateful: []Stateful{
				{Name: database, Action: "create", Outcome: output.ServiceDone},
				{Name: "search", Action: "none", Left: true, NotApplied: []string{"image"}},
			}},
		},
	}
	started := time.Date(2026, time.December, 29, 14, 30, 15, 0, time.UTC)
	summary := output.Summary{
		Command: "deploy", Project: "shop", Environment: "default", Started: started, Finished: started.Add(1500 * time.Millisecond),
		Phases: []output.PhaseResult{{Name: output.PhaseLock, State: output.StateFailed, Duration: time.Second}},
		Servers: []output.ServerResult{
			{Name: web3, Duration: 2 * time.Second, Services: []output.ServiceResult{{Name: web, Duration: time.Second}}},
		},
	}
	encoded, err := json.Marshal(NewDocument(toolVersion, summary, result))
	if err != nil {
		t.Fatalf("encode the document: got %v, want no error", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("decode the document: got %v, want no error", err)
	}
	for _, name := range []string{
		"schema", "tool_version", "command", "project", "environment", "operation", "started_at", "finished_at", "duration_ms",
		"outcome", "exit_class", "warnings", "errors", "log_file",
		"release", "version", "state_after", "phases", "servers", "mixed", "next", "plan",
	} {
		if _, present := members[name]; !present {
			t.Errorf("member %s: got none in %s, want every member present", name, encoded)
		}
	}
	for name, want := range map[string]string{
		"schema": `"operation/v1"`, "release": "null", "plan": "null", "next": "[]", "warnings": "[]", "errors": "[]", "log_file": "null",
		"exit_class": "4", "outcome": `"refused"`, "state_after": `"unchanged"`, "duration_ms": "1500", "mixed": "false",
		"phases": `[{"name":"lock","outcome":"failed","duration_ms":1000}]`,
		"servers": `[{"name":"web1","batch":null,"outcome":"not_started","release":"unknown","before":"unknown","detail":null,"duration_ms":0,"services":[],"stateful":[]},` +
			`{"name":"web2","batch":null,"outcome":"not_started","release":null,"before":null,"detail":null,"duration_ms":0,"services":[],"stateful":[]},` +
			`{"name":"web3","batch":2,"outcome":"succeeded","release":"` + releaseTwo + `","before":"` + releaseOne + `","detail":null,"duration_ms":2000,` +
			`"services":[{"name":"web","outcome":"done","duration_ms":1000,"release":null}],` +
			`"stateful":[{"name":"db","action":"create","outcome":"done","left":false,"not_applied":[]},` +
			`{"name":"search","action":"none","outcome":null,"left":true,"not_applied":["image"]}]}]`,
	} {
		if got := string(members[name]); got != want {
			t.Errorf("member %s:\n got %s\nwant %s", name, got, want)
		}
	}
}

// Every document of the kind operation holds the lists of the schema file,
// also the document of a task: runs, and images, which only the command
// build fills, are empty lists and never null.
//
// Spec: CLI-023
func TestNewTaskDocument_Lists(t *testing.T) {
	encoded, err := json.Marshal(NewTaskDocument(toolVersion, output.Summary{Command: "run"}, TaskResult{Class: exit.Success, Outcome: output.OutcomeSucceeded}))
	if err != nil {
		t.Fatalf("encode the document: got %v, want no error", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		t.Fatalf("decode the document: got %v, want no error", err)
	}
	for _, name := range []string{"runs", "images", "phases", "servers", "next"} {
		if got := string(members[name]); got != "[]" {
			t.Errorf("member %s: got %s, want []", name, got)
		}
	}
}
