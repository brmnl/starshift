package transport_test

import (
	"testing"

	"github.com/brmnl/starshift/internal/transport"
)

// scriptShell is a remote command as another package declares it: an
// untyped constant of its own source code.
const scriptShell = "bash -s"

// A package other than transport creates a remote command from a
// constant. A text that is computed while the program runs has the type
// string, which the compiler does not accept in its place.
//
// Spec: HST-036, SEC-015
func TestNewCommand_FromAnotherPackage(t *testing.T) {
	command, err := transport.NewCommand(scriptShell)
	if err != nil {
		t.Fatalf("NewCommand: got the error %v, want none", err)
	}
	if got := command.String(); got != scriptShell {
		t.Errorf("String: got %q, want %q", got, scriptShell)
	}
	if got := (transport.Command{}).String(); got != "" {
		t.Errorf("String of the zero value: got %q, want the empty text", got)
	}
}
