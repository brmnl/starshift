package exit

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// Spec: CLI-028
func TestClass_Valid(t *testing.T) {
	valid := map[Class]bool{0: true, 1: true, 2: true, 3: true, 4: true, 5: true, 6: true, 7: true, 130: true, 143: true}
	for c := Class(-1); c <= 255; c++ {
		t.Run(fmt.Sprintf("class_%d", c), func(t *testing.T) {
			if got, want := c.Valid(), valid[c]; got != want {
				t.Errorf("Class(%d).Valid(): got %t, want %t", c, got, want)
			}
		})
	}
}

// Spec: CLI-029
func TestClassOf(t *testing.T) {
	refused := &StructuredError{Class: Refused, Code: "lock.held", Message: "the lock is held"}
	tests := []struct {
		name string
		err  error
		want Class
	}{
		{name: "no_error", err: nil, want: Success},
		{name: "structured_error", err: refused, want: Refused},
		{name: "wrapped_structured_error", err: fmt.Errorf("deploy: %w", refused), want: Refused},
		{name: "other_error", err: errors.New("unexpected"), want: Failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassOf(tt.err); got != tt.want {
				t.Errorf("ClassOf(%v): got %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

// Spec: CLI-030
func TestStructuredError_MarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		err  *StructuredError
		want string
	}{
		{
			name: "no_scope_and_no_command",
			err: &StructuredError{
				Class:    Failed,
				Code:     "build.failed",
				Message:  "the build failed",
				Scope:    Scope{Phase: "build"},
				Cause:    "the build ended with exit code 1",
				Observed: "nothing was published",
				Next:     []Action{{Action: "fix the build and deploy again"}},
			},
			want: `{"class":1,"code":"build.failed","message":"the build failed",` +
				`"scope":{"server":null,"service":null,"release":null,"operation":null,"phase":"build"},` +
				`"cause":"the build ended with exit code 1","observed":{"summary":"nothing was published"},` +
				`"next":[{"action":"fix the build and deploy again","command":null}]}`,
		},
		{
			name: "full_scope_and_command",
			err: &StructuredError{
				Class:    Failed,
				Code:     "rollout.not_ready",
				Message:  "the new container of web did not become ready",
				Scope:    Scope{Server: "web-1", Service: "web", Release: "20261229-101502-8b1f4e7a", Operation: "5c1e9a0b", Phase: "rollout"},
				Cause:    "the readiness check failed",
				Observed: "the previous release is still serving",
				Next:     []Action{{Action: "fix the cause and deploy again", Command: "starshift deploy"}},
			},
			want: `{"class":1,"code":"rollout.not_ready","message":"the new container of web did not become ready",` +
				`"scope":{"server":"web-1","service":"web","release":"20261229-101502-8b1f4e7a","operation":"5c1e9a0b","phase":"rollout"},` +
				`"cause":"the readiness check failed","observed":{"summary":"the previous release is still serving"},` +
				`"next":[{"action":"fix the cause and deploy again","command":"starshift deploy"}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.err)
			if err != nil {
				t.Fatalf("json.Marshal: got error %v, want none", err)
			}
			if string(got) != tt.want {
				t.Errorf("json.Marshal:\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// Spec: CLI-030
func TestStructuredError_Error(t *testing.T) {
	tests := []struct {
		name string
		err  *StructuredError
		want string
	}{
		{
			name: "message_and_code",
			err:  &StructuredError{Class: Usage, Code: "usage.unknown_command", Message: "\"plan\" is not a command"},
			want: "\"plan\" is not a command (usage.unknown_command)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error(): got %q, want %q", got, tt.want)
			}
		})
	}
}
