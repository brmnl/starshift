package lock

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// An operation identifier has 32 lower-case hexadecimal characters that
// encode 16 bytes of the random source, and two identifiers differ.
//
// Spec: STA-007
func TestNewOperation(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		operation, err := NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: got %v, want no error", err)
		}
		if !state.ValidOperation(operation) {
			t.Fatalf("NewOperation: got %q, want 32 lower-case hexadecimal characters", operation)
		}
		if seen[operation] {
			t.Fatalf("NewOperation: got %q twice, want every identifier once", operation)
		}
		seen[operation] = true
	}

	t.Run("encodes_16_bytes_of_the_source", func(t *testing.T) {
		source := bytes.NewReader([]byte("\x3f\x9a\x1c\x2b\x5d\x6e\x7f\x80\x91\xa2\xb3\xc4\xd5\xe6\xf7\x08 and more"))
		got, err := newOperation(source)
		if err != nil || got != operation {
			t.Errorf("got %q and %v, want %q", got, err, operation)
		}
		if rest := source.Len(); rest != len(" and more") {
			t.Errorf("got %d bytes left in the source, want exactly 16 read", rest)
		}
	})
	t.Run("source_that_ends_early", func(t *testing.T) {
		if got, err := newOperation(strings.NewReader("too short")); err == nil || got != "" {
			t.Errorf("got %q and %v, want an error and no identifier", got, err)
		}
	})
}

// Spec: STA-009
func TestParseHolder(t *testing.T) {
	full := Holder{
		Operation: operation, Kind: "deploy", Release: "20261229-143015-3f9a1c2b",
		Operator: "ana@laptop", Account: "deploy", Started: started(), ToolVersion: "1.0.0",
	}
	tests := []struct {
		name string
		data string
		want Holder
		ok   bool
	}{
		{name: "file_of_the_design", data: holderOf(operation), want: full, ok: true},
		{name: "operation_only", data: operation + "\n", want: Holder{Operation: operation}, ok: true},
		{name: "operation_without_a_line_feed", data: operation, want: Holder{Operation: operation}, ok: true},
		{name: "empty_file_of_a_free_lock", data: ""},
		{name: "empty_first_line", data: "\n" + operation + "\n"},
		{name: "operation_in_upper_case", data: strings.ToUpper(operation) + "\n"},
		{name: "operation_too_short", data: operation[:31] + "\n"},
		{name: "operation_with_a_carriage_return", data: operation + "\r\nkind=deploy\n"},
		{name: "json", data: `{"operation": "` + operation + `"}`},
		{
			name: "unknown_lines_and_lines_without_a_value",
			data: operation + "\nhost=laptop\nkind\n\nkind=deploy\n=x\n",
			want: Holder{Operation: operation, Kind: "deploy"}, ok: true,
		},
		{
			name: "first_line_of_a_key_counts",
			data: operation + "\nkind=deploy\nkind=rollback\n",
			want: Holder{Operation: operation, Kind: "deploy"}, ok: true,
		},
		{
			name: "value_with_an_equals_sign",
			data: operation + "\noperator=a=b\n",
			want: Holder{Operation: operation, Operator: "a=b"}, ok: true,
		},
		{
			name: "start_time_that_cannot_be_read",
			data: operation + "\nstarted=yesterday\n",
			want: Holder{Operation: operation}, ok: true,
		},
		{
			name: "start_time_in_another_zone",
			data: operation + "\nstarted=2026-12-29T15:30:20+01:00\n",
			want: Holder{Operation: operation, Started: started()}, ok: true,
		},
		{
			name: "value_that_is_too_long",
			data: operation + "\nkind=" + strings.Repeat("a", 300) + "\n",
			want: Holder{Operation: operation, Kind: strings.Repeat("a", 256)}, ok: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseHolder([]byte(tt.data))
			if ok != tt.ok || !got.Started.Equal(tt.want.Started) {
				t.Fatalf("got %+v (readable: %t), want %+v (readable: %t)", got, ok, tt.want, tt.ok)
			}
			got.Started, tt.want.Started = time.Time{}, time.Time{}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}

	t.Run("what_is_written_is_read", func(t *testing.T) {
		lines := full.info()
		got, ok := ParseHolder([]byte(operation + "\n" + strings.Join(lines, "\n") + "\n"))
		if !ok || got != full {
			t.Errorf("got %+v (readable: %t), want %+v", got, ok, full)
		}
	})
	t.Run("empty_fields_have_no_line", func(t *testing.T) {
		got := Holder{Operation: operation, Kind: "prune", Operator: "ana@laptop"}.info()
		if want := []string{"kind=prune", "operator=ana@laptop"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("value_that_cannot_stand_in_a_line_is_left_out", func(t *testing.T) {
		got := Holder{Operation: operation, Kind: "deploy", Account: "deploy\n" + otherOperation}.info()
		if want := []string{"kind=deploy"}; !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

// Spec: STA-009
func FuzzParseHolder(f *testing.F) {
	for _, seed := range []string{
		"", holderOf(operation), operation, operation + "\n", operation + "\nkind=\x1b[31m\n", "\n\n",
		operation + "\nstarted=2026-12-29T14:30:20Z\nstarted=x\n", operation + "\r\n", operation + "\n=\n==\nkind\n",
		operation + "\noperator=\xff\xfe\n", strings.Repeat(operation+"\n", 3),
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		holder, ok := ParseHolder(data)
		if !ok {
			if holder != (Holder{}) {
				t.Errorf("got %+v for a file that cannot be read, want no field", holder)
			}
			return
		}
		if !state.ValidOperation(holder.Operation) || !bytes.HasPrefix(data, []byte(holder.Operation)) {
			t.Errorf("got the operation %q, want the first line, an operation identifier", holder.Operation)
		}
		for _, value := range []string{holder.Kind, holder.Release, holder.Operator, holder.Account, holder.ToolVersion} {
			if strings.ContainsRune(value, '\n') || len(value) > 256 {
				t.Errorf("got the value %q, want one line of at most 256 bytes", value)
			}
		}
		// What a message says about the holder holds no control character.
		if described := holder.describe(); strings.ContainsFunc(described, unicode.IsControl) || !utf8.ValidString(described) {
			t.Errorf("got the description %q, want no control character and valid text", described)
		}
	})
}

// Spec: STA-009
func TestParseFreeze(t *testing.T) {
	tests := []struct {
		name string
		data string
		want Freeze
	}{
		{
			name: "file_of_the_design",
			data: `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "database migration window"}`,
			want: Freeze{Readable: true, Operator: "ana@laptop", Account: "deploy", Time: "2026-12-29T09:00:00Z", Reason: "database migration window"},
		},
		{
			name: "indented_with_an_unknown_member",
			data: "{\n  \"format\": 1,\n  \"reason\": \"x\",\n  \"later\": [1, 2]\n}\n",
			want: Freeze{Readable: true, Reason: "x"},
		},
		{name: "empty", data: ""},
		{name: "no_json", data: "frozen"},
		{name: "cut", data: `{"format": 1, "reason": "x`},
		{name: "list", data: `[1]`},
		{name: "no_format", data: `{"reason": "x"}`},
		{name: "later_format", data: `{"format": 2, "reason": "x"}`},
		{name: "format_as_text", data: `{"format": "1", "reason": "x"}`},
		{name: "reason_that_is_no_text", data: `{"format": 1, "reason": 5}`},
		{
			name: "reason_that_is_too_long",
			data: `{"format": 1, "reason": "` + strings.Repeat("ä", 1500) + `"}`,
			want: Freeze{Readable: true, Reason: strings.Repeat("ä", 1000)},
		},
	}
	for _, tt := range tests {
		for _, serverWide := range []bool{false, true} {
			name := tt.name + "/lock"
			if serverWide {
				name = tt.name + "/server"
			}
			t.Run(name, func(t *testing.T) {
				want := tt.want
				want.ServerWide = serverWide
				if got := ParseFreeze([]byte(tt.data), serverWide); got != want {
					t.Errorf("got %+v, want %+v", got, want)
				}
			})
		}
	}
}

// Spec: STA-009
func FuzzParseFreeze(f *testing.F) {
	for _, seed := range []string{
		"", "{}", `{"format": 1}`, `{"format": 1, "operator": "ana@laptop", "account": "deploy", "time": "2026-12-29T09:00:00Z", "reason": "x"}`,
		`{"format": 1, "reason": "\u001b[31m\n"}`, `{"format": 1, "reason": 1}`, `{"format": 2}`, `[`, `null`, `{"format": 1, "reason": "\ud800"}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		freeze := ParseFreeze(data, false)
		if !freeze.Readable && freeze != (Freeze{}) {
			t.Errorf("got %+v for a file that cannot be read, want no field", freeze)
		}
		if len(freeze.Reason) > 2000 || len(freeze.Operator) > 256 {
			t.Errorf("got a reason of %d bytes and an operator of %d, want at most 2000 and 256", len(freeze.Reason), len(freeze.Operator))
		}
		if described := freeze.describe(); strings.ContainsFunc(described, unicode.IsControl) || !utf8.ValidString(described) {
			t.Errorf("got the description %q, want no control character and valid text", described)
		}
	})
}

// What a server wrote into a holder file or a freeze file reaches a
// message with its control characters replaced, and every refusal has a
// declared code of exit class 4, a cause, an observed state and a next
// action.
//
// Spec: STA-009, SEC-017
func TestTakeError_Refusal(t *testing.T) {
	request := requestOf(t, operation)
	lock := script.Lock{File: "locks/shop/production/lock"}
	hostile := otherOperation + "\nkind=deploy\x1b[31m\noperator=ana\x07@laptop\rroot\nrelease=\xff\xfe\n"
	tests := []struct {
		name     string
		failed   TakeError
		code     exit.Code
		message  string
		cause    string
		observed string
	}{
		{
			name: "held_on_two_servers",
			failed: TakeError{Request: request, Failures: []Failure{
				failureOf("web2", false, &script.HeldError{Lock: lock, Holder: []byte(holderOf(otherOperation))}),
				failureOf("web3", false, &script.HeldError{Lock: lock, Holder: []byte(otherOperation + "\n")}),
			}},
			code:    exit.LockHeld,
			message: "the lock of shop/production is held on web2 and web3",
			cause: "web2: held by operation " + otherOperation + ", command deploy, release 20261229-143015-3f9a1c2b, operator ana@laptop, since 2026-12-29T14:30:20Z; " +
				"web3: held by operation " + otherOperation + ", command unknown, release unknown, operator unknown, since unknown",
		},
		{
			name: "held_with_a_holder_file_that_cannot_be_read",
			failed: TakeError{Request: request, Failures: []Failure{
				failureOf("web1", false, &script.HeldError{Lock: lock, Holder: []byte("\x00\x01")}),
			}},
			code:    exit.LockHeld,
			message: "the lock of shop/production is held on web1",
			cause:   "web1: held; the record of the holder cannot be read",
		},
		{
			name: "held_with_control_characters_in_the_holder_file",
			failed: TakeError{Request: request, Failures: []Failure{
				failureOf("web1", false, &script.HeldError{Lock: lock, Holder: []byte(hostile)}),
			}},
			code:    exit.LockHeld,
			message: "the lock of shop/production is held on web1",
			cause:   "web1: held by operation " + otherOperation + ", command deploy?[31m, release ?, operator ana?@laptop?root, since unknown",
		},
		{
			name: "held_on_three_servers_after_waiting",
			failed: TakeError{Request: request, Waited: 5 * time.Minute, Failures: []Failure{
				failureOf("web1", false, &script.HeldError{Lock: lock}),
				failureOf("web2", false, &script.HeldError{Lock: lock}),
				failureOf("web3", false, &script.HeldError{Lock: lock}),
			}},
			code:    exit.LockHeld,
			message: "the lock of shop/production is still held on web1, web2 and web3 after 300s",
			cause: "web1: held; the record of the holder cannot be read; web2: held; the record of the holder cannot be read; " +
				"web3: held; the record of the holder cannot be read",
		},
		{
			name: "frozen_with_control_characters_in_the_reason",
			failed: TakeError{Request: request, Failures: []Failure{
				failureOf("web1", false, &script.FrozenError{File: "freeze", ServerWide: true, Content: []byte(`{"format": 1, "operator": "ana", "time": "now", "reason": "a\u001b[31m\nb"}`)}),
			}},
			code:    exit.LockFrozen,
			message: "a freeze refuses the command on web1",
			cause:   "web1: frozen for the whole server by ana at now: a?[31m?b",
		},
		{
			name: "a_release_failed",
			failed: TakeError{
				Request: request, ReleaseErr: &ReleaseError{Server: "web1", Cause: errors.New("stale\nholder")},
				Failures: []Failure{failureOf("web2", false, &script.HeldError{Lock: lock})},
			},
			code:    exit.LockHeld,
			message: "the lock of shop/production is held on web2",
			cause:   "web2: held; the record of the holder cannot be read",
			observed: "nothing was changed; a lock that the operation took was not released in an orderly way and becomes free by itself: " +
				"the lock on web1 was not released in an orderly way: stale?holder",
		},
		{
			name: "session_that_failed",
			failed: TakeError{Request: request, ServerWide: true, Failures: []Failure{
				failureOf("web1", true, &script.RefusedError{Path: "locks", Reason: script.RefusedSetup}),
			}},
			code:    exit.LockSessionFailed,
			message: "the server-wide lock could not be taken on web1",
			cause:   `web1: the path "locks" was refused (setup); nothing was changed`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refusal := tt.failed.Refusal()
			if refusal.Class != exit.Refused || refusal.Code != tt.code {
				t.Errorf("got class %d and code %q, want class 4 and %q", refusal.Class, refusal.Code, tt.code)
			}
			if _, declared := exit.LookupCode(refusal.Code); !declared {
				t.Errorf("code %q: got no declaration, want one", refusal.Code)
			}
			if refusal.Message != tt.message {
				t.Errorf("message: got %q, want %q", refusal.Message, tt.message)
			}
			if refusal.Cause != tt.cause {
				t.Errorf("cause: got %q, want %q", refusal.Cause, tt.cause)
			}
			if tt.observed == "" {
				tt.observed = "nothing was changed, and the operation holds no lock"
			}
			if refusal.Observed != tt.observed {
				t.Errorf("observed: got %q, want %q", refusal.Observed, tt.observed)
			}
			if refusal.Scope.Server != tt.failed.Failures[0].Server || refusal.Scope.Operation != operation {
				t.Errorf("scope: got %+v, want the first server and the operation", refusal.Scope)
			}
			if len(refusal.Next) == 0 || refusal.Next[0].Action == "" {
				t.Errorf("next actions: got %+v, want one or more", refusal.Next)
			}
			all := refusal.Message + refusal.Cause + refusal.Observed + tt.failed.Error()
			if strings.ContainsFunc(all, unicode.IsControl) || !utf8.ValidString(all) {
				t.Errorf("got %q, want no control character and valid text", all)
			}
		})
	}
}

// The errors of the package name the server and never repeat a control
// character of their cause.
//
// Spec: SEC-017
func TestErrors(t *testing.T) {
	cause := errors.New("lost\x1b[31m\nconnection")
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "lost", err: &LostError{Server: "web1", Cause: cause}, want: "the lock on web1 is lost: lost?[31m?connection"},
		{name: "lost_without_a_cause", err: &LostError{Server: "web1"}, want: "the lock on web1 is lost"},
		{name: "no_answer", err: &NoAnswerError{After: 20 * time.Second}, want: "the lock session did not answer a heartbeat within 20s"},
		{name: "not_locked", err: &NotLockedError{Server: "web1"}, want: "the operation holds no lock on web1"},
		{name: "not_covered", err: &NotCoveredError{Server: "web1", Path: "a\nb"}, want: `no lock that the operation holds on web1 covers "a\nb"`},
		{name: "already_held", err: &AlreadyHeldError{Server: "web1"}, want: "the operation holds the server-wide lock on web1 already"},
		{name: "release", err: &ReleaseError{Server: "web1", Cause: cause}, want: "the lock on web1 was not released in an orderly way: lost?[31m?connection"},
		{name: "release_of_the_server_wide_lock", err: &ReleaseError{Server: "web1", ServerWide: true, Cause: cause}, want: "the server-wide lock on web1 was not released in an orderly way: lost?[31m?connection"},
		{name: "request", err: &RequestError{Field: "Operation"}, want: "the request for a lock has no valid Operation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if !errors.Is(&LostError{Server: "web1", Cause: cause}, cause) || !errors.Is(&ReleaseError{Server: "web1", Cause: cause}, cause) {
		t.Errorf("got an error without its cause, want the cause kept for inspection")
	}
	for state, want := range map[State]string{None: "none", Locked: "locked", Lost: "lost"} {
		if got := state.String(); got != want {
			t.Errorf("State(%d): got %q, want %q", state, got, want)
		}
	}
}
