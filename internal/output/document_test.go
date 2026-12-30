package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// specification is the document that defines the JSON documents, seen from
// this package.
const specification = "../../docs/spec/15-cli-and-output.md"

// tableOf returns the rows of one table of a requirement of the
// specification, each as its cells: the table whose first heading is the
// given one.
func tableOf(t *testing.T, requirement, heading string) [][]string {
	t.Helper()
	content, err := os.ReadFile(specification)
	if err != nil {
		t.Fatalf("read the specification: got error %v, want none", err)
	}
	_, rest, found := strings.Cut(string(content), "\n### "+requirement+" ")
	if !found {
		t.Fatalf("requirement %s in %s: got none, want it", requirement, specification)
	}
	text, _, _ := strings.Cut(rest, "\n### ")

	var rows [][]string
	inTable := false
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "|") {
			inTable = false
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		for j := range cells {
			cells[j] = strings.TrimSpace(cells[j])
		}
		switch {
		case i+1 < len(lines) && strings.HasPrefix(lines[i+1], "|---"):
			// The row of the headings, which the ruled line follows.
			inTable = cells[0] == heading
		case inTable && !strings.HasPrefix(cells[0], "---"):
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("table %q of %s: got no row, want the table", heading, requirement)
	}
	return rows
}

// namesIn returns the names that a cell of a table writes as code.
func namesIn(cell string) []string {
	var names []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(cell, -1) {
		names = append(names, m[1])
	}
	return names
}

// membersOf returns the member names of a type of a document, in the order
// of their declaration.
func membersOf(t reflect.Type) []string {
	var names []string
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		names = append(names, name)
	}
	return names
}

// Spec: CLI-023
// Spec: CLI-030
func TestMembers_AreThoseOfTheSpecification(t *testing.T) {
	tests := []struct {
		name        string
		typ         reflect.Type
		requirement string
		heading     string
		// want holds the members that the requirement states in prose.
		want []string
	}{
		{name: "common_members", typ: reflect.TypeFor[Document](), requirement: "CLI-023", heading: "Common member"},
		{name: "structured_error", typ: reflect.TypeFor[ErrorEntry](), requirement: "CLI-030", heading: "Field"},
		{name: "scope", typ: reflect.TypeFor[Scope](), want: []string{"server", "service", "release", "operation", "phase"}},
		{name: "observed", typ: reflect.TypeFor[Observed](), want: []string{"summary"}},
		{name: "next_action", typ: reflect.TypeFor[NextAction](), want: []string{"action", "command"}},
		{name: "warning", typ: reflect.TypeFor[WarningEntry](), want: []string{"code", "message", "scope"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := tt.want
			if tt.requirement != "" {
				for _, row := range tableOf(t, tt.requirement, tt.heading) {
					want = append(want, namesIn(row[0])...)
				}
			}
			if got := membersOf(tt.typ); !slices.Equal(got, want) {
				t.Errorf("members of %s:\n got %v\nwant %v", tt.typ, got, want)
			}
		})
	}
}

// Spec: CLI-023
func TestOutcomes_AreThoseOfTheSpecification(t *testing.T) {
	rows := tableOf(t, "CLI-023", "`outcome`")
	var want []Outcome
	for _, row := range rows {
		var outcomes []Outcome
		for _, name := range namesIn(row[0]) {
			outcomes = append(outcomes, Outcome(name))
		}
		want = append(want, outcomes...)

		// A row that states exit classes as numbers: a command that ends
		// with the class and no further distinction has an outcome of
		// the row.
		for _, number := range regexp.MustCompile(`[0-9]+`).FindAllString(row[1], -1) {
			class, err := strconv.Atoi(number)
			if err != nil {
				t.Fatalf("exit class %q of the table: got error %v, want a number", number, err)
			}
			t.Run("class_"+number, func(t *testing.T) {
				if !exit.Class(class).Valid() {
					t.Fatalf("exit class of the table: got %d, want an exit class", class)
				}
				if got := OutcomeOf(exit.Class(class)); !slices.Contains(outcomes, got) {
					t.Errorf("OutcomeOf(%d): got %q, want one of %q", class, got, outcomes)
				}
			})
		}
	}
	if got := Outcomes(); !slices.Equal(got, want) {
		t.Errorf("Outcomes():\n got %q\nwant those of the table of CLI-023, %q", got, want)
	}
}

// Spec: CLI-023
func TestOutcomeOf(t *testing.T) {
	tests := []struct {
		class exit.Class
		want  Outcome
	}{
		{class: exit.Success, want: "succeeded"},
		{class: exit.Failed, want: "failed"},
		{class: exit.Usage, want: "usage_error"},
		{class: exit.InvalidConfiguration, want: "invalid_configuration"},
		{class: exit.Refused, want: "refused"},
		{class: exit.Partial, want: "partial"},
		{class: exit.LiveWithFailures, want: "live_with_failures"},
		{class: exit.ProblemsFound, want: "problems_found"},
		{class: exit.Interrupted, want: "interrupted"},
		{class: exit.Terminated, want: "interrupted"},
		{class: exit.Class(99), want: "failed"},
	}
	for _, tt := range tests {
		t.Run("class_"+strconv.Itoa(int(tt.class)), func(t *testing.T) {
			got := OutcomeOf(tt.class)
			if got != tt.want {
				t.Errorf("OutcomeOf(%d): got %q, want %q", tt.class, got, tt.want)
			}
			if !slices.Contains(Outcomes(), got) {
				t.Errorf("OutcomeOf(%d): got %q, want a value of the enumeration %q", tt.class, got, Outcomes())
			}
		})
	}
}

// Spec: CLI-023
func TestTimestampOf(t *testing.T) {
	tests := []struct {
		name string
		time time.Time
		want Timestamp
	}{
		{name: "utc", time: time.Date(2026, 12, 29, 10, 15, 2, 0, time.UTC), want: "2026-12-29T10:15:02Z"},
		{name: "east_of_utc", time: time.Date(2026, 12, 29, 11, 15, 2, 0, time.FixedZone("CET", 3600)), want: "2026-12-29T10:15:02Z"},
		{name: "west_of_utc_on_the_day_before", time: time.Date(2026, 12, 28, 19, 15, 2, 0, time.FixedZone("EST", -5*3600)), want: "2026-12-29T00:15:02Z"},
		{name: "fraction_of_a_second", time: time.Date(2026, 12, 29, 10, 15, 2, 999_999_999, time.UTC), want: "2026-12-29T10:15:02Z"},
		{name: "zero_time", time: time.Time{}, want: "0001-01-01T00:00:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TimestampOf(tt.time)
			if got != tt.want {
				t.Errorf("TimestampOf: got %q, want %q", got, tt.want)
			}
			if parsed, err := time.Parse(time.RFC3339, string(got)); err != nil || !strings.HasSuffix(string(got), "Z") {
				t.Errorf("TimestampOf: got %q (parsed as %v, error %v), want RFC 3339 form in UTC", got, parsed, err)
			}
			optional := OptionalTimestamp(tt.time)
			switch {
			case tt.time.IsZero() && optional != nil:
				t.Errorf("OptionalTimestamp of the zero time: got %q, want nil", *optional)
			case !tt.time.IsZero() && (optional == nil || *optional != tt.want):
				t.Errorf("OptionalTimestamp: got %v, want %q", optional, tt.want)
			}
		})
	}
}

// Spec: CLI-023
func TestOptional(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{name: "value", value: "web-1", want: `"web-1"`},
		{name: "no_value", value: "", want: `null`},
		{name: "word_null", value: "null", want: `"null"`},
		{name: "state_not_observed", value: Unknown, want: `"unknown"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(Optional(tt.value))
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("Optional(%q) in a document: got %s, want %s", tt.value, got, tt.want)
			}
		})
	}
}

// Spec: CLI-030
func TestErrorOf(t *testing.T) {
	tests := []struct {
		name string
		err  *exit.StructuredError
		want string
	}{
		{
			name: "no_scope_and_no_command",
			err: &exit.StructuredError{
				Class:    exit.Failed,
				Code:     "build.failed",
				Message:  "the build failed",
				Scope:    exit.Scope{Phase: "build"},
				Cause:    "the build ended with exit code 1",
				Observed: "nothing was published",
				Next:     []exit.Action{{Action: "fix the build and deploy again"}},
			},
			want: `{"class":1,"code":"build.failed","message":"the build failed",` +
				`"scope":{"server":null,"service":null,"release":null,"operation":null,"phase":"build"},` +
				`"cause":"the build ended with exit code 1","observed":{"summary":"nothing was published"},` +
				`"next":[{"action":"fix the build and deploy again","command":null}]}`,
		},
		{
			name: "full_scope_and_command",
			err: &exit.StructuredError{
				Class:    exit.Failed,
				Code:     "rollout.not_ready",
				Message:  "the new container of web did not become ready",
				Scope:    exit.Scope{Server: "web-1", Service: "web", Release: "20261229-101502-8b1f4e7a", Operation: "5c1e9a0b", Phase: "rollout"},
				Cause:    "the readiness check failed",
				Observed: "the previous release is still serving",
				Next:     []exit.Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}},
			},
			want: `{"class":1,"code":"rollout.not_ready","message":"the new container of web did not become ready",` +
				`"scope":{"server":"web-1","service":"web","release":"20261229-101502-8b1f4e7a","operation":"5c1e9a0b","phase":"rollout"},` +
				`"cause":"the readiness check failed","observed":{"summary":"the previous release is still serving"},` +
				`"next":[{"action":"fix the cause and deploy again","command":"starshift deploy"}]}`,
		},
		{
			name: "no_next_action",
			err:  &exit.StructuredError{Class: exit.Usage, Code: "usage.unknown_command", Message: "no command was given"},
			want: `{"class":2,"code":"usage.unknown_command","message":"no command was given",` +
				`"scope":{"server":null,"service":null,"release":null,"operation":null,"phase":null},` +
				`"cause":"","observed":{"summary":""},"next":[]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(ErrorOf(tt.err))
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("json.Marshal:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Spec: CLI-023
func TestNewDocument(t *testing.T) {
	started := time.Date(2026, 12, 29, 11, 15, 2, 0, time.FixedZone("CET", 3600))
	usage := &exit.StructuredError{
		Class: exit.Usage, Code: "usage.unknown_command", Message: "no command was given", Cause: "the command line names no command",
		Observed: "nothing was changed", Next: []exit.Action{{Action: "see the list of commands", Command: "starshift --help"}},
	}
	usageJSON := `{"class":2,"code":"usage.unknown_command","message":"no command was given",` +
		`"scope":{"server":null,"service":null,"release":null,"operation":null,"phase":null},` +
		`"cause":"the command line names no command","observed":{"summary":"nothing was changed"},` +
		`"next":[{"action":"see the list of commands","command":"starshift --help"}]}`
	tests := []struct {
		name   string
		common Common
		want   string
	}{
		{
			name:   "values_that_do_not_exist",
			common: Common{Schema: "version/v1", ToolVersion: "1.4.2", Started: started, Finished: started.Add(1500 * time.Millisecond)},
			want: `{"schema":"version/v1","tool_version":"1.4.2","command":null,"project":null,"environment":null,"operation":null,` +
				`"started_at":"2026-12-29T10:15:02Z","finished_at":"2026-12-29T10:15:03Z","duration_ms":1500,` +
				`"outcome":"succeeded","exit_class":0,"warnings":[],"errors":[],"log_file":null}`,
		},
		{
			name: "every_value",
			common: Common{
				Schema: "operation/v1", ToolVersion: "1.4.2", Command: "lock status", Project: "shop", Environment: "production",
				Operation: "5c1e9a0b", Started: started, Finished: started.Add(2*time.Minute + 999*time.Microsecond),
				Class: exit.Partial, Outcome: OutcomeUnknown,
				Warnings: []WarningEntry{{Code: "log.truncated", Message: "the local log file reached its limit", Scope: ScopeOf(exit.Scope{Server: "web-1"})}},
				Errors:   []*exit.StructuredError{usage},
				LogFile:  "/home/operator/.local/state/starshift/logs/20261229T101502Z-deploy-5c1e9a0b.jsonl",
			},
			want: `{"schema":"operation/v1","tool_version":"1.4.2","command":"lock status","project":"shop","environment":"production","operation":"5c1e9a0b",` +
				`"started_at":"2026-12-29T10:15:02Z","finished_at":"2026-12-29T10:17:02Z","duration_ms":120000,` +
				`"outcome":"unknown","exit_class":5,` +
				`"warnings":[{"code":"log.truncated","message":"the local log file reached its limit","scope":{"server":"web-1","service":null,"release":null,"operation":null,"phase":null}}],` +
				`"errors":[` + usageJSON + `],` +
				`"log_file":"/home/operator/.local/state/starshift/logs/20261229T101502Z-deploy-5c1e9a0b.jsonl"}`,
		},
		{
			name:   "outcome_of_the_class",
			common: Common{Schema: SchemaError, ToolVersion: "1.4.2", Started: started, Finished: started, Class: exit.Usage, Errors: []*exit.StructuredError{usage}},
			want: `{"schema":"error/v1","tool_version":"1.4.2","command":null,"project":null,"environment":null,"operation":null,` +
				`"started_at":"2026-12-29T10:15:02Z","finished_at":"2026-12-29T10:15:02Z","duration_ms":0,` +
				`"outcome":"usage_error","exit_class":2,"warnings":[],"errors":[` + usageJSON + `],"log_file":null}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(NewDocument(tt.common))
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("document:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// oneWrite is a standard output that counts the writes to it.
type oneWrite struct {
	bytes.Buffer
	writes int
}

func (w *oneWrite) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

// Spec: CLI-016
func TestWriteDocument(t *testing.T) {
	type sample struct {
		Document
		Version string   `json:"version"`
		Formats []int    `json:"formats"`
		Note    *string  `json:"note"`
		Markup  string   `json:"markup"`
		Lines   []string `json:"lines"`
	}
	document := sample{
		Document: NewDocument(Common{Schema: "sample/v1", ToolVersion: "1.4.2", Command: "sample"}),
		Version:  "1.4.2", Formats: []int{1}, Markup: "<a href=\"x\">&</a>", Lines: []string{"one\ntwo", "\x1b[31mred\x1b[0m"},
	}
	var stdout oneWrite
	if err := WriteDocument(&stdout, document); err != nil {
		t.Fatalf("WriteDocument: got error %v, want none", err)
	}
	got := stdout.String()
	if stdout.writes != 1 {
		t.Errorf("writes to standard output: got %d, want 1", stdout.writes)
	}
	if !strings.HasPrefix(got, "{\n") || !strings.HasSuffix(got, "\n}\n") || strings.HasSuffix(got, "\n\n") {
		t.Errorf("standard output: got %q, want one JSON object followed by one line feed", got)
	}
	if strings.Contains(got, "\x1b") {
		t.Errorf("standard output: got %q, want no control character", got)
	}
	decoder := json.NewDecoder(strings.NewReader(got))
	var decoded sample
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode standard output: got error %v, want one JSON document", err)
	}
	if decoder.More() {
		t.Errorf("standard output: got more than one JSON value, want exactly one document")
	}
	if !reflect.DeepEqual(decoded, document) {
		t.Errorf("document read back:\n got %+v\nwant %+v", decoded, document)
	}
}

type failingDocumentWriter struct{}

func (failingDocumentWriter) Write([]byte) (int, error) {
	return 0, os.ErrClosed
}

// Spec: CLI-016
func TestWriteDocument_Errors(t *testing.T) {
	t.Run("standard_output_is_closed", func(t *testing.T) {
		err := WriteDocument(failingDocumentWriter{}, NewDocument(Common{Schema: SchemaError}))
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("WriteDocument: got error %v, want one that wraps %v", err, os.ErrClosed)
		}
	})
	t.Run("document_that_cannot_be_encoded", func(t *testing.T) {
		var stdout bytes.Buffer
		err := WriteDocument(&stdout, struct {
			Value func() `json:"value"`
		}{})
		var unsupported *json.UnsupportedTypeError
		if !errors.As(err, &unsupported) {
			t.Errorf("WriteDocument: got error %v, want one that wraps a %T", err, unsupported)
		}
		if stdout.Len() != 0 {
			t.Errorf("standard output: got %q, want nothing", stdout.String())
		}
	})
}
