package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The two lines of the audit log that docs/design/design.md, section 3.3,
// describes, as the tests of package state hold them.
const (
	designStart = `{"time":"2026-12-29T14:30:20Z","event":"start","operation":"3f9a1c2b5d6e7f8091a2b3c4d5e6f708","kind":"deploy","project":"shop","environment":"production","release":"20261229-143015-3f9a1c2b","servers":["web1","web2"],"services":["web","worker"],"account":"deploy","operator":"ana@laptop","tool_version":"1.0.0"}`
	designEnd   = `{"time":"2026-12-29T14:32:05Z","event":"end","operation":"3f9a1c2b5d6e7f8091a2b3c4d5e6f708","kind":"deploy","project":"shop","environment":"production","release":"20261229-143015-3f9a1c2b","servers":["web1","web2"],"services":["web","worker"],"account":"deploy","operator":"ana@laptop","tool_version":"1.0.0","outcome":"succeeded","exit_class":0,"duration_ms":105000,"skipped_hooks":["notify"]}`
)

// A succeeded deployment to two servers leaves a start entry and an end
// entry in the audit log of each, with the same operation identifier, the
// release, the account of each server and the outcome. The lines are
// those of the design, and their times are those of the clock of each
// server.
//
// Spec: STA-025, STA-007
func TestStartAndEnd_Deployment(t *testing.T) {
	web1 := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
	web2 := newSiteAt(t, "web2", "2027-01-01T00:00:00Z")
	deploy := deployment(t, operation)
	second := web2.server()
	second.Account = "ops"

	for _, server := range []Server{web1.server(), second} {
		if err := Start(t.Context(), server, deploy); err != nil {
			t.Fatalf("Start on %s: got %v, want no error", server.Name, err)
		}
	}
	web1.setClock("2026-12-29T14:32:05Z")
	web2.setClock("2027-01-01T00:01:45Z")
	result := Result{Outcome: Succeeded, ExitClass: exit.Success, Duration: 105 * time.Second, SkippedHooks: []string{"notify"}}
	for _, server := range []Server{web1.server(), second} {
		if err := End(t.Context(), server, deploy, result); err != nil {
			t.Fatalf("End on %s: got %v, want no error", server.Name, err)
		}
	}

	if got, want := web1.lines(), []string{designStart, designEnd}; !slices.Equal(got, want) {
		t.Errorf("audit log of web1: got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	entries := web2.entries()
	if len(entries) != 2 {
		t.Fatalf("audit log of web2: got %d entries, want 2", len(entries))
	}
	for n, want := range []struct {
		event string
		time  string
	}{{state.EventStart, "2027-01-01T00:00:00Z"}, {state.EventEnd, "2027-01-01T00:01:45Z"}} {
		entry := entries[n]
		if entry.Event != want.event || !entry.Time.Equal(at(t, want.time)) || entry.Operation != operation ||
			entry.Release != release || entry.Account != "ops" || entry.Kind != "deploy" {
			t.Errorf("entry %d of web2: got %+v, want the %s entry of the operation with the release, the account \"ops\" and the time %s", n, entry, want.event, want.time)
		}
	}
	if entries[1].Outcome != "succeeded" || entries[0].Outcome != "" {
		t.Errorf("outcomes of web2: got %q in the start entry and %q in the end entry, want none and \"succeeded\"", entries[0].Outcome, entries[1].Outcome)
	}
}

// Every field of an entry is filled from the description of the
// operation, from the server and, at the end, from the result. A field
// that does not apply is absent.
//
// Spec: STA-025, TSK-030
func TestStartAndEnd_EveryField(t *testing.T) {
	const clock = "2031-02-03T04:05:06Z"
	common := func(event, kind string) state.AuditEntry {
		return state.AuditEntry{
			Time: at(t, clock), Event: event, Operation: operation, Kind: kind,
			Project: "shop", Environment: "production",
			Servers: []string{"web1"}, Services: []string{"web"},
			Account: "deploy", Operator: "ana@laptop", ToolVersion: "1.4.0-rc.1+build.7",
		}
	}
	base := func(kind Kind) Operation {
		return Operation{
			ID: operation, Kind: kind, Namespace: shop(t),
			Servers: []string{"web1"}, Services: []string{"web"},
			Operator: "ana@laptop", ToolVersion: "1.4.0-rc.1+build.7",
		}
	}
	with := func(entry state.AuditEntry, change func(e *state.AuditEntry)) state.AuditEntry {
		change(&entry)
		return entry
	}
	tests := []struct {
		name      string
		operation Operation
		result    Result
		start     state.AuditEntry
		end       state.AuditEntry
		// absent names members that the end entry does not have.
		absent []string
	}{
		{
			name:      "failed_deployment",
			operation: operationWith(base(KindDeploy), func(o *Operation) { o.Release = release }),
			result:    Result{Outcome: Failed, ExitClass: exit.Failed, Duration: 1500 * time.Millisecond, Error: exit.LockHeld},
			start:     with(common(state.EventStart, "deploy"), func(e *state.AuditEntry) { e.Release = release }),
			end: with(common(state.EventEnd, "deploy"), func(e *state.AuditEntry) {
				e.Release = release
				e.Outcome, e.ExitClass, e.DurationMS, e.Error = "failed", new(1), new(int64(1500)), json.RawMessage(`"lock.held"`)
			}),
			absent: []string{"task", "run", "exit_status", "skipped_hooks", "volumes", "hooks"},
		},
		{
			name:      "partial_rollback_with_skipped_hooks",
			operation: operationWith(base(KindRollback), func(o *Operation) { o.Release = release }),
			result: Result{
				Outcome: Partial, ExitClass: exit.Partial, Duration: 2 * time.Minute, Error: exit.SSHConnectionLost,
				SkippedHooks: []string{"notify", "post-deploy", "post-build[2]"},
			},
			start: with(common(state.EventStart, "rollback"), func(e *state.AuditEntry) { e.Release = release }),
			end: with(common(state.EventEnd, "rollback"), func(e *state.AuditEntry) {
				e.Release = release
				e.Outcome, e.ExitClass, e.DurationMS, e.Error = "partial", new(5), new(int64(120000)), json.RawMessage(`"ssh.connection_lost"`)
				e.SkippedHooks = []string{"notify", "post-deploy", "post-build[2]"}
			}),
			absent: []string{"task", "run", "exit_status", "volumes", "hooks"},
		},
		{
			name: "run_of_a_task",
			operation: operationWith(base(KindRun), func(o *Operation) {
				o.Release, o.Task, o.Run = release, "migrate", "7c1d0a9b8e7f"
			}),
			result: Result{Outcome: Exited, ExitClass: exit.Success, Duration: 3 * time.Second, ExitStatus: new(0)},
			start: with(common(state.EventStart, "run"), func(e *state.AuditEntry) {
				e.Release, e.Task, e.Run = release, "migrate", "7c1d0a9b8e7f"
			}),
			end: with(common(state.EventEnd, "run"), func(e *state.AuditEntry) {
				e.Release, e.Task, e.Run = release, "migrate", "7c1d0a9b8e7f"
				e.Outcome, e.ExitClass, e.DurationMS, e.ExitStatus = "exited", new(0), new(int64(3000)), new(0)
			}),
			absent: []string{"error", "skipped_hooks", "volumes", "hooks"},
		},
		{
			name:      "run_that_reached_its_time_limit",
			operation: operationWith(base(KindRun), func(o *Operation) { o.Task, o.Run = "-", "7c1d0a9b8e7f" }),
			result:    Result{Outcome: TimedOut, ExitClass: exit.Failed, Duration: 10 * time.Minute},
			start:     with(common(state.EventStart, "run"), func(e *state.AuditEntry) { e.Task, e.Run = "-", "7c1d0a9b8e7f" }),
			end: with(common(state.EventEnd, "run"), func(e *state.AuditEntry) {
				e.Task, e.Run = "-", "7c1d0a9b8e7f"
				e.Outcome, e.ExitClass, e.DurationMS = "timed_out", new(1), new(int64(600000))
			}),
			absent: []string{"release", "error", "exit_status", "skipped_hooks", "volumes", "hooks"},
		},
		{
			name:      "detached_run",
			operation: operationWith(base(KindRun), func(o *Operation) { o.Task, o.Run = "report", "000000000000" }),
			result:    Result{Outcome: Started, ExitClass: exit.Success},
			start:     with(common(state.EventStart, "run"), func(e *state.AuditEntry) { e.Task, e.Run = "report", "000000000000" }),
			end: with(common(state.EventEnd, "run"), func(e *state.AuditEntry) {
				e.Task, e.Run = "report", "000000000000"
				e.Outcome, e.ExitClass, e.DurationMS = "started", new(0), new(int64(0))
			}),
			absent: []string{"exit_status"},
		},
		{
			name:      "exec_with_an_exit_status",
			operation: base(KindExec),
			// The command ends with a status that is no exit class.
			result: Result{Outcome: Exited, ExitClass: exit.Class(17), Duration: 250 * time.Millisecond, ExitStatus: new(17)},
			start:  common(state.EventStart, "exec"),
			end: with(common(state.EventEnd, "exec"), func(e *state.AuditEntry) {
				e.Outcome, e.ExitClass, e.DurationMS, e.ExitStatus = "exited", new(17), new(int64(250)), new(17)
			}),
			absent: []string{"task", "run", "release"},
		},
		{
			name:      "exec_whose_outcome_is_not_known",
			operation: base(KindExec),
			result:    Result{Outcome: Unknown, ExitClass: exit.Partial, Duration: time.Second, Error: exit.SSHConnectionLost},
			start:     common(state.EventStart, "exec"),
			end: with(common(state.EventEnd, "exec"), func(e *state.AuditEntry) {
				e.Outcome, e.ExitClass, e.DurationMS, e.Error = "unknown", new(5), new(int64(1000)), json.RawMessage(`"ssh.connection_lost"`)
			}),
			absent: []string{"exit_status"},
		},
		{
			// An operation on the server as a whole has no project and no
			// environment.
			name: "server_exec",
			operation: Operation{
				ID: operation, Kind: KindServerExec, Servers: []string{"web1", "web-2", "0"},
				Operator: "ana@laptop", ToolVersion: "1.4.0-rc.1+build.7",
			},
			result: Result{Outcome: Failed, ExitClass: exit.Failed, Duration: 40 * time.Millisecond},
			start: with(common(state.EventStart, "server exec"), func(e *state.AuditEntry) {
				e.Project, e.Environment, e.Servers, e.Services = "", "", []string{"web1", "web-2", "0"}, []string{}
			}),
			end: with(common(state.EventEnd, "server exec"), func(e *state.AuditEntry) {
				e.Project, e.Environment, e.Servers, e.Services = "", "", []string{"web1", "web-2", "0"}, []string{}
				e.Outcome, e.ExitClass, e.DurationMS = "failed", new(1), new(int64(40))
			}),
			absent: []string{"project", "environment", "release", "exit_status", "error"},
		},
		{
			name:      "volume_remove",
			operation: operationWith(base(KindVolumeRemove), func(o *Operation) { o.Volumes = []string{"pgdata", "starshift-ingress-data", "Cache_1.v2"} }),
			result:    Result{Outcome: Succeeded, ExitClass: exit.Success, Duration: time.Second},
			start: with(common(state.EventStart, "volume remove"), func(e *state.AuditEntry) {
				e.Volumes = []string{"pgdata", "starshift-ingress-data", "Cache_1.v2"}
			}),
			end: with(common(state.EventEnd, "volume remove"), func(e *state.AuditEntry) {
				e.Volumes = []string{"pgdata", "starshift-ingress-data", "Cache_1.v2"}
				e.Outcome, e.ExitClass, e.DurationMS = "succeeded", new(0), new(int64(1000))
			}),
			absent: []string{"hooks", "skipped_hooks"},
		},
		{
			name:      "recover_with_an_answer_for_the_hook_entries",
			operation: operationWith(base(KindRecover), func(o *Operation) { o.Hooks = HooksRerun }),
			result:    Result{Outcome: Unchanged, ExitClass: exit.Success, Duration: time.Millisecond},
			start:     with(common(state.EventStart, "recover"), func(e *state.AuditEntry) { e.Hooks = "rerun" }),
			end: with(common(state.EventEnd, "recover"), func(e *state.AuditEntry) {
				e.Hooks = "rerun"
				e.Outcome, e.ExitClass, e.DurationMS = "unchanged", new(0), new(int64(1))
			}),
			absent: []string{"volumes"},
		},
		{
			name:      "interrupted_lock_command",
			operation: base(KindLockFreeze),
			result:    Result{Outcome: NotStarted, ExitClass: exit.Interrupted, Duration: 0},
			start:     common(state.EventStart, "lock freeze"),
			end: with(common(state.EventEnd, "lock freeze"), func(e *state.AuditEntry) {
				e.Outcome, e.ExitClass, e.DurationMS = "not_started", new(130), new(int64(0))
			}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSiteAt(t, "web1", clock)
			if err := Start(t.Context(), s.server(), tt.operation); err != nil {
				t.Fatalf("Start: got %v, want no error", err)
			}
			if err := End(t.Context(), s.server(), tt.operation, tt.result); err != nil {
				t.Fatalf("End: got %v, want no error", err)
			}
			entries := s.entries()
			if len(entries) != 2 {
				t.Fatalf("got %d entries, want 2", len(entries))
			}
			if !reflect.DeepEqual(entries[0], tt.start) {
				t.Errorf("start entry: got %+v, want %+v", entries[0], tt.start)
			}
			if !reflect.DeepEqual(entries[1], tt.end) {
				t.Errorf("end entry: got %+v, want %+v", entries[1], tt.end)
			}
			lines := s.lines()
			for _, member := range []string{"outcome", "exit_class", "duration_ms", "error", "exit_status", "skipped_hooks"} {
				if strings.Contains(lines[0], `"`+member+`"`) {
					t.Errorf("start entry: got the member %q in %s, want it only in an end entry", member, lines[0])
				}
			}
			for _, member := range tt.absent {
				if strings.Contains(lines[1], `"`+member+`"`) {
					t.Errorf("end entry: got the member %q in %s, want it absent", member, lines[1])
				}
			}
			if strings.Contains(lines[0]+lines[1], `"format"`) || strings.Contains(lines[0]+lines[1], "null") {
				t.Errorf("got a format or a null in %s and %s, want neither", lines[0], lines[1])
			}
		})
	}
}

// operationWith returns the operation after a change.
func operationWith(operation Operation, change func(o *Operation)) Operation {
	change(&operation)
	return operation
}

// canaries are texts that no entry and no message may hold: a secret
// value, the text of a command, its arguments, an environment value and
// output. Each holds white space, as such texts do: a text that is one
// visible word cannot be told from the identity of an operator.
func canaries() map[string]string {
	return map[string]string{
		"secret_value":      "hunter2 correct horse",
		"command_text":      `psql --password=hunter2 -c "select 1"`,
		"arguments":         "--token hunter2",
		"environment_value": "TOKEN=hunter2 of the task",
		"output":            "connected to db\nhunter2 rows: 3\n",
	}
}

// attempts returns, for each field that takes a text, a description of an
// operation and a result in which the field holds the given text. Every
// other field is valid for the kind.
func attempts(tb testing.TB, text string) map[string]struct {
	server    func(Server) Server
	operation Operation
	result    *Result
} {
	tb.Helper()
	deploy := deployment(tb, operation)
	run := operationWith(deploy, func(o *Operation) { o.Kind, o.Task, o.Run = KindRun, "migrate", "7c1d0a9b8e7f" })
	done := Result{Outcome: Succeeded, ExitClass: exit.Success, Duration: time.Second}
	same := func(s Server) Server { return s }
	type attempt = struct {
		server    func(Server) Server
		operation Operation
		result    *Result
	}
	return map[string]attempt{
		"operation":    {same, operationWith(deploy, func(o *Operation) { o.ID = text }), nil},
		"kind":         {same, operationWith(deploy, func(o *Operation) { o.Kind = Kind(text) }), nil},
		"release":      {same, operationWith(deploy, func(o *Operation) { o.Release = text }), nil},
		"servers":      {same, operationWith(deploy, func(o *Operation) { o.Servers = []string{"web1", text} }), nil},
		"services":     {same, operationWith(deploy, func(o *Operation) { o.Services = []string{text, "web"} }), nil},
		"account":      {func(s Server) Server { s.Account = text; return s }, deploy, nil},
		"operator":     {same, operationWith(deploy, func(o *Operation) { o.Operator = text }), nil},
		"tool_version": {same, operationWith(deploy, func(o *Operation) { o.ToolVersion = text }), nil},
		"task":         {same, operationWith(run, func(o *Operation) { o.Task = text }), nil},
		"run":          {same, operationWith(run, func(o *Operation) { o.Run = text }), nil},
		"volumes": {same, operationWith(deploy, func(o *Operation) {
			o.Kind, o.Volumes = KindVolumeRemove, []string{"pgdata", text}
		}), nil},
		"hooks":         {same, operationWith(deploy, func(o *Operation) { o.Kind, o.Hooks = KindRecover, Hooks(text) }), nil},
		"outcome":       {same, deploy, &Result{Outcome: Outcome(text), ExitClass: exit.Success}},
		"error":         {same, deploy, &Result{Outcome: Failed, ExitClass: exit.Failed, Error: exit.Code(text)}},
		"skipped_hooks": {same, deploy, resultWith(done, func(r *Result) { r.SkippedHooks = []string{"notify", text} })},
	}
}

// resultWith returns a pointer to the result after a change.
func resultWith(result Result, change func(r *Result)) *Result {
	change(&result)
	return &result
}

// No secret value, no command text, no argument, no environment value and
// no output enters an entry: no field takes a free text, and a value
// outside the form of its field is refused before anything is sent. The
// test gives such a text to every field in turn. Neither the audit log
// nor the error holds it.
//
// Spec: STA-025, TSK-030
func TestEntry_HoldsNoSecretNoCommandAndNoOutput(t *testing.T) {
	s := newSite(t, "web1")
	for kind, text := range canaries() {
		for field, attempt := range attempts(t, text) {
			t.Run(kind+"_as_"+field, func(t *testing.T) {
				server := attempt.server(s.server())
				var err error
				if attempt.result == nil {
					err = Start(t.Context(), server, attempt.operation)
				} else {
					err = End(t.Context(), server, attempt.operation, *attempt.result)
				}
				var failed *AppendError
				var refused *FieldError
				if !errors.As(err, &failed) || !errors.As(err, &refused) || refused.Field != field {
					t.Fatalf("got %v, want an AppendError with a FieldError for %q", err, field)
				}
				if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), strings.TrimSpace(text)) {
					t.Errorf("got the message %q, want none that holds the text", err)
				}
			})
		}
	}
	// Nothing was sent to the server: no entry and no lock file exists.
	if got := s.names(); !slices.Equal(got, []string{state.LocksDir}) {
		t.Errorf("state directory: got %q, want only the directory of the lock files", got)
	}

	// A field that does not belong to the kind is refused too, so that no
	// entry holds more than its command has.
	deploy := deployment(t, operation)
	misplaced := map[string]struct {
		operation Operation
		result    *Result
	}{
		"task":        {operationWith(deploy, func(o *Operation) { o.Task = "migrate" }), nil},
		"run":         {operationWith(deploy, func(o *Operation) { o.Run = "7c1d0a9b8e7f" }), nil},
		"volumes":     {operationWith(deploy, func(o *Operation) { o.Volumes = []string{"pgdata"} }), nil},
		"hooks":       {operationWith(deploy, func(o *Operation) { o.Hooks = HooksCompleted }), nil},
		"exit_status": {deploy, &Result{Outcome: Succeeded, ExitStatus: new(0)}},
		"outcome":     {deploy, &Result{Outcome: Exited}},
		"exit_class":  {deploy, &Result{Outcome: Succeeded, ExitClass: exit.Class(17)}},
		"duration_ms": {deploy, &Result{Outcome: Succeeded, Duration: -time.Second}},
	}
	t.Run("misplaced_exit_status_of_a_command", func(t *testing.T) {
		run := operationWith(deploy, func(o *Operation) { o.Kind, o.Task, o.Run = KindRun, "migrate", "7c1d0a9b8e7f" })
		for _, class := range []exit.Class{-1, 256} {
			_, err := encode(run, "deploy", state.EventEnd, &Result{Outcome: Exited, ExitClass: class})
			var refused *FieldError
			if !errors.As(err, &refused) || refused.Field != "exit_class" {
				t.Errorf("exit class %d: got %v, want a FieldError for \"exit_class\"", class, err)
			}
		}
	})
	for field, attempt := range misplaced {
		t.Run("misplaced_"+field, func(t *testing.T) {
			_, err := encode(attempt.operation, "deploy", state.EventEnd, attempt.result)
			var refused *FieldError
			if !errors.As(err, &refused) || refused.Field != field {
				t.Errorf("got %v, want a FieldError for %q", err, field)
			}
		})
	}
}

// holds reports whether the field of an entry holds the text.
func holds(entry state.AuditEntry, field, text string) bool {
	switch field {
	case "operation":
		return entry.Operation == text
	case "kind":
		return entry.Kind == text
	case "release":
		return entry.Release == text
	case "servers":
		return slices.Contains(entry.Servers, text)
	case "services":
		return slices.Contains(entry.Services, text)
	case "account":
		return entry.Account == text
	case "operator":
		return entry.Operator == text
	case "tool_version":
		return entry.ToolVersion == text
	case "task":
		return entry.Task == text
	case "run":
		return entry.Run == text
	case "volumes":
		return slices.Contains(entry.Volumes, text)
	case "hooks":
		return entry.Hooks == text
	case "outcome":
		return entry.Outcome == text
	case "error":
		return text == "" && entry.Error == nil || string(entry.Error) == `"`+text+`"`
	case "skipped_hooks":
		return slices.Contains(entry.SkippedHooks, text)
	default:
		return false
	}
}

// hostileTexts are texts that a shell, a JSON text or a terminal would
// act on, and texts that are no valid text or very long.
func hostileTexts() map[string]string {
	var low []byte
	for b := 1; b < 32; b++ {
		low = append(low, byte(b))
	}
	return map[string]string{
		"empty":                  "",
		"line_feed":              "ana\nlaptop",
		"line_feed_at_the_end":   "ana@laptop\n",
		"carriage_return":        "ana\r\nlaptop",
		"tab":                    "ana\tlaptop",
		"space":                  "ana laptop",
		"no_break_space":         "ana\u00a0laptop",
		"line_separator":         "ana\u2028laptop",
		"direction_override":     "ana\u202elaptop",
		"zero_width_joiner":      "ana\u200dlaptop",
		"nul_byte":               "ana\x00laptop",
		"delete_character":       "ana\x7flaptop",
		"escape_sequence":        "ana\x1b[31mlaptop",
		"every_low_byte":         string(low),
		"bytes_that_are_no_text": "ana\xff\xfe\x80laptop",
		"cut_character":          "caf\xc3",
		"very_long":              strings.Repeat("a", 5000),
		"longer_than_a_line":     strings.Repeat("ab", 70000),
		"double_quote":           `ana"laptop`,
		"single_quote":           `ana'laptop`,
		"backslash":              `ana\laptop\\`,
		"json_members":           `ana","event":"end","outcome":"succeeded`,
		"json_object":            `{"time":"0001-01-01T00:00:00Z",}`,
		"substitution":           `$(touch${IFS}marker)`,
		"backquotes":             "`touch${IFS}marker`",
		"variable":               `$HOME${PATH}$0$$`,
		"semicolon":              `a;touch${IFS}marker`,
		"redirection":            `a>marker<marker|marker&`,
		"glob":                   `*?[a-z]{a,b}~`,
		"format":                 `%s%d%n%%`,
		"option":                 `-rf`,
		"path":                   `../../etc/passwd`,
		"html":                   `<b>&amp;</b>`,
		"letters_of_a_language":  "zoë@büro",
		"symbols":                "ana@laptop✓",
	}
}

// Hostile content in a field ends in one of two ways: the value is
// refused and nothing is sent, or the audit log gains exactly one valid
// line that holds the value as it was given. Nothing else happens on the
// server.
//
// Spec: SEC-015, SEC-017
func TestEntry_HostileContent(t *testing.T) {
	s := newSite(t, "web1")
	accepted := 0
	for name, text := range hostileTexts() {
		for field, attempt := range attempts(t, text) {
			t.Run(name+"_as_"+field, func(t *testing.T) {
				before := len(s.lines())
				server := attempt.server(s.server())
				var err error
				if attempt.result == nil {
					err = Start(t.Context(), server, attempt.operation)
				} else {
					err = End(t.Context(), server, attempt.operation, *attempt.result)
				}
				entries := s.entries()
				if err != nil {
					var refused *FieldError
					if !errors.As(err, &refused) || refused.Field != field {
						t.Errorf("got %v, want no error or a FieldError for %q", err, field)
					}
					if len(entries) != before {
						t.Errorf("got %d lines after a refusal, want the %d of before", len(entries), before)
					}
					return
				}
				accepted++
				if len(entries) != before+1 {
					t.Fatalf("got %d lines, want one more than the %d of before", len(entries), before)
				}
				if entry := entries[len(entries)-1]; !holds(entry, field, text) {
					t.Errorf("got the entry %+v, want the value in its field %q as it was given", entry, field)
				}
			})
		}
	}
	// A text that is one visible word is an identity as an operator
	// machine may declare it, whatever a shell or a JSON text would make of
	// its characters.
	if accepted < 30 {
		t.Errorf("got %d accepted values, want the texts that are one visible word accepted as an operator and as an account", accepted)
	}
	if got := s.names(); !slices.Equal(got, []string{state.AuditFile, state.LocksDir, state.AuditLockFile}) {
		t.Errorf("state directory: got %q, want the audit log and the lock file only", got)
	}
}

// An entry of more than 4096 bytes is shortened by cutting its lists from
// their ends, the list that takes the most bytes first. Every other field
// stays, and the line that is appended is as long as the limit allows.
//
// Spec: STA-025
func TestEntry_IsShortened(t *testing.T) {
	numbered := func(prefix string, count int) []string {
		list := make([]string, count)
		for n := range list {
			list[n] = fmt.Sprintf("%s-%04d", prefix, n)
		}
		return list
	}
	tests := []struct {
		name      string
		operation Operation
		result    *Result
		// cut names the lists that are shortened.
		cut []string
	}{
		{
			name:      "many_services",
			operation: operationWith(deployment(t, operation), func(o *Operation) { o.Services = numbered("service", 600) }),
			cut:       []string{"services"},
		},
		{
			name: "many_servers_and_services",
			operation: operationWith(deployment(t, operation), func(o *Operation) {
				o.Servers, o.Services = numbered("server", 400), numbered("service", 400)
			}),
			cut: []string{"servers", "services"},
		},
		{
			name: "many_volumes",
			operation: operationWith(deployment(t, operation), func(o *Operation) {
				o.Kind, o.Volumes = KindVolumeRemove, numbered("volume", 900)
			}),
			cut: []string{"volumes"},
		},
		{
			name:      "many_skipped_hooks_in_an_end_entry",
			operation: operationWith(deployment(t, operation), func(o *Operation) { o.Services = numbered("service", 100) }),
			result:    &Result{Outcome: Succeeded, ExitClass: exit.Success, Duration: time.Hour, SkippedHooks: numbered("hook", 800)},
			cut:       []string{"skipped_hooks"},
		},
		{
			name:      "a_line_of_exactly_the_limit",
			operation: operationWith(deployment(t, operation), func(o *Operation) { o.Services = exactly(t, deployment(t, operation)) }),
		},
		{
			name:      "one_hundred_thousand_names",
			operation: operationWith(deployment(t, operation), func(o *Operation) { o.Servers = numbered("server", 100000) }),
			cut:       []string{"servers"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, "web1")
			var err error
			if tt.result == nil {
				err = Start(t.Context(), s.server(), tt.operation)
			} else {
				err = End(t.Context(), s.server(), tt.operation, *tt.result)
			}
			if err != nil {
				t.Fatalf("got %v, want no error", err)
			}
			line := s.lines()[0]
			entry := s.entries()[0]
			if len(line)+1 > script.MaxAuditLine {
				t.Fatalf("got a line of %d bytes with its line feed, want at most %d", len(line)+1, script.MaxAuditLine)
			}
			var skipped []string
			if tt.result != nil {
				skipped = tt.result.SkippedHooks
			}
			lists := []struct {
				name      string
				got, full []string
			}{
				{"servers", entry.Servers, tt.operation.Servers},
				{"services", entry.Services, tt.operation.Services},
				{"skipped_hooks", entry.SkippedHooks, skipped},
				{"volumes", entry.Volumes, tt.operation.Volumes},
			}
			for _, list := range lists {
				shortened := len(list.got) < len(list.full)
				if len(list.got) > len(list.full) || !slices.Equal(list.got, list.full[:len(list.got)]) {
					t.Errorf("%s: got %d names that are not the first of the %d given", list.name, len(list.got), len(list.full))
				}
				if shortened != slices.Contains(tt.cut, list.name) {
					t.Errorf("%s: got %d of %d names, want the list shortened: %t", list.name, len(list.got), len(list.full), slices.Contains(tt.cut, list.name))
				}
				// A list that was shortened is as long as the line allows: its
				// next name would not have fitted.
				if shortened && len(tt.cut) == 1 && len(line)+1+len(list.full[len(list.got)])+3 <= script.MaxAuditLine {
					t.Errorf("%s: got a line of %d bytes, want the next name of %d bytes kept, which fits", list.name, len(line)+1, len(list.full[len(list.got)]))
				}
			}
			// Lists that are both too long are cut to a similar size: neither
			// is emptied for the other.
			if len(tt.cut) == 2 {
				if difference := listSize(entry.Servers) - listSize(entry.Services); len(entry.Servers) == 0 || len(entry.Services) == 0 || difference > 35 || difference < -35 {
					t.Errorf("got %d servers and %d services, want two lists of a similar size", len(entry.Servers), len(entry.Services))
				}
			}
			if entry.Operation != operation || entry.Operator != "ana@laptop" || entry.Account != "deploy" || entry.Release != release {
				t.Errorf("got %+v, want every field that is no list as it was given", entry)
			}
			if tt.result != nil && (entry.Outcome != "succeeded" || entry.DurationMS == nil || *entry.DurationMS != 3600000) {
				t.Errorf("got the outcome %q and the duration %v, want them as they were given", entry.Outcome, entry.DurationMS)
			}
		})
	}
}

// exactly returns a list of services with which the start entry of the
// operation has exactly the greatest number of bytes.
func exactly(t *testing.T, operation Operation) []string {
	t.Helper()
	operation.Services = nil
	line, err := encode(operation, "deploy", state.EventStart, nil)
	if err != nil {
		t.Fatalf("encode: got %v, want no error", err)
	}
	// Each name takes its length, two quotes and a comma; the first one
	// has no comma.
	room := script.MaxAuditLine - len(line) + 1
	var services []string
	for room > 0 {
		length := min(32, room-3)
		if rest := room - length - 3; rest > 0 && rest < 4 {
			length -= 4
		}
		services = append(services, strings.Repeat("s", length))
		room -= length + 3
	}
	operation.Services = services
	if line, err = encode(operation, "deploy", state.EventStart, nil); err != nil || len(line) != script.MaxAuditLine {
		t.Fatalf("got a line of %d bytes and %v, want one of exactly %d bytes", len(line), err, script.MaxAuditLine)
	}
	return services
}

// What a missing entry means for the operation: without its start entry
// an operation ends with exit class 1 before it changes anything, except
// "server exec" and "server shell", which run with a warning. A missing
// end entry is a warning, and an operation that had succeeded ends with
// exit class 6, except one that runs a command of the user.
//
// Spec: STA-025
func TestAppendError_WhatFollows(t *testing.T) {
	tests := []struct {
		kind  Kind
		event string
		stops bool
		// classes maps the exit class without the error to the one with it.
		classes map[exit.Class]exit.Class
	}{
		{KindDeploy, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed, exit.Partial: exit.Failed}},
		{KindRollback, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed}},
		{KindRun, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed}},
		{KindExec, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed}},
		{KindLockFreeze, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed}},
		{KindVolumeRemove, state.EventStart, true, map[exit.Class]exit.Class{exit.Success: exit.Failed}},
		{KindServerExec, state.EventStart, false, map[exit.Class]exit.Class{exit.Success: exit.Success, exit.Failed: exit.Failed, exit.Partial: exit.Partial}},
		{KindServerShell, state.EventStart, false, map[exit.Class]exit.Class{exit.Success: exit.Success, exit.Refused: exit.Refused}},
		{KindDeploy, state.EventEnd, false, map[exit.Class]exit.Class{
			exit.Success: exit.LiveWithFailures, exit.Failed: exit.Failed, exit.Partial: exit.Partial,
			exit.LiveWithFailures: exit.LiveWithFailures, exit.Interrupted: exit.Interrupted,
		}},
		{KindRollback, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.LiveWithFailures, exit.Failed: exit.Failed}},
		{KindRun, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.Success, exit.Failed: exit.Failed}},
		{KindExec, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.Success, exit.Class(3): exit.Class(3)}},
		{KindServiceUpdate, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.LiveWithFailures}},
		{KindRemove, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.LiveWithFailures, exit.Partial: exit.Partial}},
		{KindServerSetup, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.LiveWithFailures, exit.ProblemsFound: exit.ProblemsFound}},
		{KindServerExec, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.Success}},
		{KindServerShell, state.EventEnd, false, map[exit.Class]exit.Class{exit.Success: exit.Success}},
	}
	for _, tt := range tests {
		t.Run(strings.ReplaceAll(string(tt.kind), " ", "_")+"_"+tt.event, func(t *testing.T) {
			cause := &script.FailedError{Script: "audit-append", Stage: script.StageAppend, Status: 84}
			err := &AppendError{Server: "web1", Kind: tt.kind, Event: tt.event, Cause: cause}
			if got := err.Stops(); got != tt.stops {
				t.Errorf("Stops: got %t, want %t", got, tt.stops)
			}
			for class, want := range tt.classes {
				if got := err.ExitClass(class); got != want {
					t.Errorf("ExitClass(%d): got %d, want %d", class, got, want)
				}
			}
			var failed *script.FailedError
			if !errors.As(error(err), &failed) || failed != cause {
				t.Errorf("got %v, want the cause found in the error", err)
			}
			if message := err.Error(); !strings.Contains(message, tt.event+" entry") || !strings.Contains(message, `"web1"`) {
				t.Errorf("got the message %q, want the entry and the server named", message)
			}
		})
	}

	t.Run("message_holds_no_text_of_the_caller", func(t *testing.T) {
		err := &AppendError{Server: "web\n1\x1b[31m", Kind: Kind("psql --password=hunter2"), Event: "hunter2", Cause: &FieldError{Field: "kind"}}
		if message := err.Error(); strings.Contains(message, "hunter2") || strings.ContainsAny(message, "\n\x1b") {
			t.Errorf("got the message %q, want neither the kind nor a control character in it", message)
		}
	})
}

// An audit log that cannot be written: the start entry of a deployment
// is refused, the error says that the operation stops with exit class 1,
// and nothing on the server was changed. "server exec" on a server without
// a state directory goes on.
//
// Spec: STA-025
func TestStartAndEnd_AuditLogThatCannotBeWritten(t *testing.T) {
	link := func(target, name string) func(s *site) {
		return func(s *site) {
			if err := s.files.Symlink(target, name); err != nil {
				s.t.Fatalf("create a symbolic link: got %v, want no error", err)
			}
		}
	}
	tests := []struct {
		name    string
		prepare func(s *site)
		// root is added to the path of the site; empty for the site itself.
		root string
		// reason is the reason of the RefusedError, or empty for a
		// FailedError at the stage.
		reason string
		stage  string
	}{
		{name: "no_state_directory", prepare: func(*site) {}, root: "/missing", reason: script.RefusedRoot},
		{name: "state_directory_is_a_file", prepare: func(s *site) { s.write("file", "") }, root: "/file", reason: script.RefusedRoot},
		{
			name: "no_directory_of_the_lock_files", reason: script.RefusedSetup,
			prepare: func(s *site) {
				if err := s.files.RemoveAll(state.LocksDir); err != nil {
					s.t.Fatalf("remove the directory of the lock files: got %v, want no error", err)
				}
			},
		},
		{name: "audit_log_is_a_directory", prepare: func(s *site) { s.mkdir(state.AuditFile) }, reason: script.RefusedFile},
		{name: "audit_log_is_a_symbolic_link", prepare: link("elsewhere", state.AuditFile), reason: script.RefusedFile},
		{
			name: "audit_log_may_not_be_written", stage: script.StageAppend,
			prepare: func(s *site) {
				if os.Geteuid() == 0 {
					s.t.Skip("the superuser writes every file")
				}
				s.write(state.AuditFile, "")
				if err := s.files.Chmod(state.AuditFile, 0o400); err != nil {
					s.t.Fatalf("change the mode of the audit log: got %v, want no error", err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, "web1")
			tt.prepare(s)
			s.write(state.VersionFile, "{\"format\": 1}\n")
			server := s.server()
			server.Root += tt.root
			before := s.names()
			// The audit log of a case in which it is a file.
			previous := ""
			if tt.reason != script.RefusedFile {
				previous, _ = s.read(state.AuditFile)
			}

			check := func(what string, err error, kind Kind, event string) *AppendError {
				t.Helper()
				var failed *AppendError
				if !errors.As(err, &failed) || failed.Server != "web1" || failed.Kind != kind || failed.Event != event {
					t.Fatalf("%s: got %v, want an AppendError for the %s entry of %q on web1", what, err, event, kind)
				}
				var refused *script.RefusedError
				var broken *script.FailedError
				switch {
				case tt.reason != "" && (!errors.As(err, &refused) || refused.Reason != tt.reason):
					t.Errorf("%s: got %v, want a RefusedError with the reason %q as the cause", what, err, tt.reason)
				case tt.stage != "" && (!errors.As(err, &broken) || broken.Stage != tt.stage):
					t.Errorf("%s: got %v, want a FailedError at the stage %q as the cause", what, err, tt.stage)
				}
				return failed
			}

			deploy := deployment(t, operation)
			failed := check("Start of a deployment", Start(t.Context(), server, deploy), KindDeploy, state.EventStart)
			if !failed.Stops() || failed.ExitClass(exit.Success) != exit.Failed {
				t.Errorf("Start of a deployment: got Stops %t and the exit class %d, want the operation stopped with exit class 1", failed.Stops(), failed.ExitClass(exit.Success))
			}
			failed = check("End of a deployment", End(t.Context(), server, deploy, Result{Outcome: Succeeded}), KindDeploy, state.EventEnd)
			if failed.Stops() || failed.ExitClass(exit.Success) != exit.LiveWithFailures {
				t.Errorf("End of a deployment: got Stops %t and the exit class %d, want a warning and exit class 6", failed.Stops(), failed.ExitClass(exit.Success))
			}
			serverExec := Operation{ID: operation, Kind: KindServerExec, Servers: []string{"web1"}, Operator: "ana@laptop", ToolVersion: "1.0.0"}
			failed = check("Start of server exec", Start(t.Context(), server, serverExec), KindServerExec, state.EventStart)
			if failed.Stops() || failed.ExitClass(exit.Success) != exit.Success {
				t.Errorf("Start of server exec: got Stops %t and the exit class %d, want the command to run with a warning", failed.Stops(), failed.ExitClass(exit.Success))
			}

			// Nothing was changed: no file was created, and the audit log
			// holds what it held.
			after := s.names()
			if tt.reason == script.RefusedFile || tt.stage != "" {
				// The lock file of the audit lock is created when it is first
				// needed, before the audit log is looked at.
				after = slices.DeleteFunc(after, func(name string) bool { return name == state.AuditLockFile })
			}
			if !slices.Equal(after, before) {
				t.Errorf("state directory: got %q, want it as before: %q", after, before)
			}
			if tt.reason != script.RefusedFile {
				if now, _ := s.read(state.AuditFile); now != previous {
					t.Errorf("audit log: got %q, want it as before: %q", now, previous)
				}
			}
		})
	}

	t.Run("no_runner", func(t *testing.T) {
		err := Start(t.Context(), Server{Name: "web1", Account: "deploy"}, deployment(t, operation))
		var failed *AppendError
		if !errors.As(err, &failed) || !errors.Is(err, ErrNoRunner) || !failed.Stops() {
			t.Errorf("got %v, want an AppendError with ErrNoRunner that stops the operation", err)
		}
	})
	t.Run("context_has_ended", func(t *testing.T) {
		s := newSite(t, "web1")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := Start(ctx, s.server(), deployment(t, operation))
		var failed *AppendError
		if !errors.As(err, &failed) || !errors.Is(err, context.Canceled) {
			t.Errorf("got %v, want an AppendError with the error of the context", err)
		}
		if got := s.lines(); len(got) != 0 {
			t.Errorf("audit log: got %q, want no entry", got)
		}
	})
	t.Run("default_state_directory", func(t *testing.T) {
		if got := (Server{}).root(); got != state.Dir {
			t.Errorf("state directory of a server that names none: got %q, want %q", got, state.Dir)
		}
	})
}

// Operations that write at the same moment each leave their two entries
// as whole lines, each once, and the start entry of an operation stands
// before its end entry.
//
// Spec: STA-025, STA-026
func TestStartAndEnd_ManyOperationsAtTheSameTime(t *testing.T) {
	t.Parallel()
	const operations = 16
	s := newSite(t, "web1")
	var running sync.WaitGroup
	failures := make(chan error, 2*operations)
	for n := range operations {
		running.Go(func() {
			description := deployment(t, fmt.Sprintf("%032x", n+1))
			if n%2 == 1 {
				// Operations of another project, and one on the server as a
				// whole.
				description.Namespace = state.Namespace{}
				description.Kind, description.Release, description.Services = KindIngressSetup, "", nil
			}
			if err := Start(t.Context(), s.server(), description); err != nil {
				failures <- err
				return
			}
			if err := End(t.Context(), s.server(), description, Result{Outcome: Succeeded, Duration: time.Duration(n) * time.Second}); err != nil {
				failures <- err
			}
		})
	}
	running.Wait()
	close(failures)
	for err := range failures {
		t.Errorf("got %v, want no error", err)
	}

	entries := s.entries()
	if len(entries) != 2*operations {
		t.Fatalf("got %d entries, want %d", len(entries), 2*operations)
	}
	events := map[string][]string{}
	for _, entry := range entries {
		events[entry.Operation] = append(events[entry.Operation], entry.Event)
	}
	if len(events) != operations {
		t.Errorf("got entries of %d operations, want %d", len(events), operations)
	}
	for id, found := range events {
		if !slices.Equal(found, []string{state.EventStart, state.EventEnd}) {
			t.Errorf("operation %s: got the entries %q, want its start entry followed by its end entry, each once", id, found)
		}
	}
}

// An entry waits while another process holds the audit lock, and is
// appended when the lock is free.
//
// Spec: STA-026
func TestStart_WaitsForTheAuditLock(t *testing.T) {
	t.Parallel()
	s := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
	s.write(state.AuditLockFile, "")
	held, err := s.files.Open(state.AuditLockFile)
	if err != nil {
		t.Fatalf("open the lock file: got %v, want no error", err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("take the audit lock: got %v, want no error", err)
	}
	result := make(chan error, 1)
	go func() { result <- Start(t.Context(), s.server(), deployment(t, operation)) }()

	time.Sleep(300 * time.Millisecond)
	if got := s.lines(); len(got) != 0 {
		t.Errorf("audit log while the lock is held: got %q, want no entry", got)
	}
	// Closing the file ends the hold of the lock.
	if err := held.Close(); err != nil {
		t.Fatalf("release the audit lock: got %v, want no error", err)
	}
	if err := <-result; err != nil {
		t.Fatalf("Start: got %v, want no error", err)
	}
	if got := s.lines(); !slices.Equal(got, []string{designStart}) {
		t.Errorf("audit log: got %q, want the start entry", got)
	}
}

// With an audit log of 1.1 MiB, the start entry of an operation starts a
// new file: the earlier generation holds the previous content, and the
// audit log holds the new entry only.
//
// Spec: STA-026
func TestStart_SizeOfTheAuditLog(t *testing.T) {
	s := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
	previous := filler(1153434)
	s.write(state.AuditFile, previous)
	s.write(state.EarlierAuditFile, "what the generation before held\n")
	if err := Start(t.Context(), s.server(), deployment(t, operation)); err != nil {
		t.Fatalf("Start: got %v, want no error", err)
	}
	if got := s.lines(); !slices.Equal(got, []string{designStart}) {
		t.Errorf("audit log: got %d lines, want the new entry only", len(got))
	}
	if got, _ := s.read(state.EarlierAuditFile); got != previous {
		t.Errorf("earlier generation: got %d bytes, want the %d bytes of the previous file", len(got), len(previous))
	}
}

// The limits of the audit log, as its documentation states them: the
// audit log is a record for operators and no evidence.
//
// Spec: STA-027
func TestLimitsOfTheAuditLog(t *testing.T) {
	t.Run("every_account_with_access_changes_or_deletes_it", func(t *testing.T) {
		s := newSiteAt(t, "web1", "2026-12-29T14:30:20Z")
		if err := Start(t.Context(), s.server(), deployment(t, operation)); err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		// A program that does not use starshift changes an entry, and then
		// deletes the file. Nothing holds it back, and nothing notices.
		forged := strings.Replace(designStart, "ana@laptop", "eve@elsewhere", 1) + "\n"
		s.write(state.AuditFile, forged)
		log, err := Read(t.Context(), s.runner, s.root)
		if err != nil || len(log.Entries) != 1 || log.Entries[0].Operator != "eve@elsewhere" || log.Skipped != 0 {
			t.Errorf("Read after a change by hand: got %+v and %v, want the changed entry and no error", log, err)
		}
		if err := s.files.Remove(state.AuditFile); err != nil {
			t.Fatalf("delete the audit log: got %v, want no error", err)
		}
		if err := End(t.Context(), s.server(), deployment(t, operation), Result{Outcome: Succeeded}); err != nil {
			t.Fatalf("End after the deletion: got %v, want no error", err)
		}
		if got := s.entries(); len(got) != 1 || got[0].Event != state.EventEnd {
			t.Errorf("audit log after the deletion: got %d entries, want the end entry only", len(got))
		}
	})

	t.Run("operator_is_declared_and_not_verified", func(t *testing.T) {
		s := newSite(t, "web1")
		declared := operationWith(deployment(t, operation), func(o *Operation) { o.Operator = "root@production-console" })
		if err := Start(t.Context(), s.server(), declared); err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		if got := s.entries()[0].Operator; got != "root@production-console" {
			t.Errorf("operator: got %q, want the declared identity as it was given", got)
		}
	})

	t.Run("times_come_from_the_clock_of_each_server", func(t *testing.T) {
		// Two servers whose clocks differ by a year receive the entry of
		// one operation at the same moment.
		early := newSiteAt(t, "web1", "2026-06-01T12:00:00Z")
		late := newSiteAt(t, "web2", "2027-06-01T12:00:00Z")
		for _, s := range []*site{early, late} {
			if err := Start(t.Context(), s.server(), deployment(t, operation)); err != nil {
				t.Fatalf("Start on %s: got %v, want no error", s.name, err)
			}
		}
		first, second := early.entries()[0], late.entries()[0]
		if !first.Time.Equal(at(t, "2026-06-01T12:00:00Z")) || !second.Time.Equal(at(t, "2027-06-01T12:00:00Z")) {
			t.Errorf("times: got %s and %s, want the time on the clock of each server", first.Time, second.Time)
		}
	})

	t.Run("older_entries_are_lost", func(t *testing.T) {
		s := newSite(t, "web1")
		if err := Start(t.Context(), s.server(), deployment(t, otherOperation)); err != nil {
			t.Fatalf("Start: got %v, want no error", err)
		}
		// What many further operations add, twice: the file changes twice.
		for range 2 {
			current, _ := s.read(state.AuditFile)
			s.write(state.AuditFile, current+filler(script.MaxAuditFile))
			if err := Start(t.Context(), s.server(), deployment(t, operation)); err != nil {
				t.Fatalf("Start: got %v, want no error", err)
			}
		}
		s.wantNowhere(otherOperation)
		current, _ := s.read(state.AuditFile)
		earlier, _ := s.read(state.EarlierAuditFile)
		if total := len(current) + len(earlier); total > 2*(script.MaxAuditFile+script.MaxAuditLine) {
			t.Errorf("both files: got %d bytes, want at most about 2 MiB", total)
		}
	})
}
