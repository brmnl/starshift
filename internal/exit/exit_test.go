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
		// A command that only prints records ends with the class 1 when a
		// server could not be read, whatever the class of the error of
		// that server on its own.
		{name: "class_of_a_command", err: &ClassError{Class: Failed, Err: refused}, want: Failed},
		{name: "wrapped_class_of_a_command", err: fmt.Errorf("lock status: %w", &ClassError{Class: Failed, Err: refused}), want: Failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassOf(tt.err); got != tt.want {
				t.Errorf("ClassOf(%v): got %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

// The error of a command keeps the class that it leads to on its own,
// and its code and message, when the command ends with another class.
//
// Spec: CLI-029, CLI-030
func TestClassError(t *testing.T) {
	refused := &StructuredError{Class: Refused, Code: "ssh.refused", Message: "the server web1 refused the connection"}
	err := error(&ClassError{Class: Failed, Err: refused})
	var own *StructuredError
	if !errors.As(err, &own) || own != refused || own.Class != Refused {
		t.Errorf("error of the command: got %v, want the error with its own class 4", own)
	}
	if got, want := err.Error(), refused.Error(); got != want {
		t.Errorf("Error(): got %q, want %q", got, want)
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
