package exit

import (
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
