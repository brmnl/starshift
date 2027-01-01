package model

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/script/scripttest"
)

// A model that was set up states its state directory and the directory of
// its lock files as a server does that server setup prepared: with the
// owner root and the mode 2770, and with the group of what the test
// creates, which is the group of the socket of the test as well. The
// scripts run unchanged: the runner of the model translates the user of
// the test to root in the answer of the script of the facts, and in no
// other answer.
func TestSetUp_RightsOfTheStateDirectory(t *testing.T) {
	scripttest.Require(t)
	ctx := context.Background()
	s := newServer(t)
	s.SetUp(t)
	socket := filepath.Join(t.TempDir(), "docker.sock")
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		t.Fatalf("listen on a socket of the test: got %v, want no error", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	facts, err := script.ReadFacts(ctx, s.Runner(), s.Files().Root(), socket)
	if err != nil {
		t.Fatalf("ReadFacts through the runner of the model: got %v, want the facts", err)
	}
	for name, rights := range map[string]script.Rights{"state directory": facts.StateRights, "directory of the lock files": facts.LockRights} {
		if !rights.Read || rights.UID != 0 || rights.User != "root" || rights.Mode != "2770" || rights.GID != facts.SocketRights.GID {
			t.Errorf("rights of the %s: got %+v, want the owner root, the mode 2770 and the group %d of the socket", name, rights, facts.SocketRights.GID)
		}
	}
	if !facts.SocketRights.Read || facts.SocketRights.UID != 0 {
		t.Errorf("rights of the socket: got %+v, want them read, with the owner root", facts.SocketRights)
	}

	// The machine itself states the user of the test.
	plain, err := script.ReadFacts(ctx, s.Runner().LocalRunner, s.Files().Root(), socket)
	if err != nil {
		t.Fatalf("ReadFacts through the runner of the machine: got %v, want the facts", err)
	}
	//nolint:gosec // The number of a user fits 32 bits.
	if user := uint32(os.Getuid()); plain.StateRights.UID != user || plain.StateRights.Mode != "2770" || plain.StateRights.GID != facts.StateRights.GID {
		t.Errorf("rights by the machine: got %+v, want the user %d and the group and the mode that the model states", plain.StateRights, user)
	}

	// A mode that the test changes is stated as it is.
	if err := os.Chmod(s.Files().Root(), 0o777|os.ModeSetgid); err != nil { //nolint:gosec // The mode is one that the check of a state directory refuses, in a temporary directory of the test.
		t.Fatalf("change the mode of the state directory: got %v, want no error", err)
	}
	if facts, err := script.ReadFacts(ctx, s.Runner(), s.Files().Root(), socket); err != nil || facts.StateRights.Mode != "2777" || facts.StateRights.UID != 0 {
		t.Errorf("ReadFacts after the change of the mode: got %+v and %v, want the mode 2777 and the owner root", facts.StateRights, err)
	}

	// Another script keeps its answer byte for byte.
	survey, err := script.ReadSurvey(ctx, s.Runner(), s.Files().Root(), socket)
	if err != nil || survey.EUID != os.Geteuid() {
		t.Errorf("ReadSurvey through the runner of the model: got the user %d and %v, want the user %d of the test", survey.EUID, err, os.Geteuid())
	}
}
