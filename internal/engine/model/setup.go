package model

import (
	"os"
	"testing"

	"github.com/brmnl/starshift/internal/state"
)

// SetUp makes the server one that "server setup" has prepared: its state
// directory and the directory of its lock files have the mode 2770, and
// the state directory holds the file VERSION for the engine of the model.
// The checks that a command makes of the state directory of a server
// before it changes the server pass on such a server
// (docs/spec/02-servers-and-ssh.md, HST-037;
// docs/spec/05-state-locking-and-recovery.md, STA-002, STA-003): the
// Runner of the model states its owner as root, and its group is the
// group of what the test creates, the socket of the engine included. That
// socket, which the fixed script of the facts looks at, is no part of the
// model: a test names a socket of its own.
func (s *Server) SetUp(tb testing.TB) {
	tb.Helper()
	root := s.files.root
	if err := root.Chmod(".", 0o770|os.ModeSetgid); err != nil {
		tb.Fatalf("set the mode of the state directory of the model: got %v, want no error", err)
	}
	if err := root.MkdirAll(state.LocksDir, 0o750); err != nil {
		tb.Fatalf("create the directory of the lock files of the model: got %v, want no error", err)
	}
	// The file mode mask of the test does not decide the mode.
	if err := root.Chmod(state.LocksDir, 0o770|os.ModeSetgid); err != nil {
		tb.Fatalf("set the mode of the directory of the lock files of the model: got %v, want no error", err)
	}
	version, err := state.Version{Format: state.Format, MinTool: "1.0", EngineID: s.id}.Encode()
	if err != nil {
		tb.Fatalf("encode the file VERSION of the model: got %v, want no error", err)
	}
	s.files.WriteFile(tb, state.VersionFile, version)
}
