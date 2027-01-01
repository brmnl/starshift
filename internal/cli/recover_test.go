package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// The usage errors of recover end the command with exit class 2 before a
// server is contacted.
//
// Case STA-022-5.
//
// Spec: STA-022, STA-024, CLI-008
func TestRecover_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names string
	}{
		{"resume_with_abort", []string{"recover", "--resume", "--abort"}, exit.UsageConflictingOptions, "--abort"},
		{"answer_that_is_none", []string{"recover", "--hooks", "maybe"}, exit.UsageInvalidValue, "maybe"},
		{"argument", []string{"recover", "web1"}, exit.UsageUnexpectedArgument, "web1"},
		{"server_that_is_not_declared", []string{"recover", "--hooks", "rerun", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.code) || !strings.Contains(got.stderr, tt.names) || got.stdout != "" {
				t.Errorf("got the class %d, the code %q and %q, want 2, the code %s and the name %q", got.class, codeOf(got.err), got.stderr, tt.code, tt.names)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// The parts of recover that this version does not hold are refused before
// a server is contacted, and the refusal names the part and what completes
// an interrupted run.
//
// Spec: STA-022
func TestRecover_NotBuilt(t *testing.T) {
	for name, args := range map[string][]string{
		"without --hooks": {"recover"},
		"--resume":        {"recover", "--resume", "--hooks", "completed"},
		"--abort":         {"recover", "--abort"},
		"--skip-hook":     {"recover", "--hooks", "rerun", "--skip-hook", "finally"},
	} {
		t.Run(label(name), func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, nil)
			got := s.run(invocation{args: args})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.RecoverNotBuilt) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and the standard output %q, want 4, %s and no output", got.class, codeOf(got.err), got.stdout, exit.RecoverNotBuilt)
			}
			for _, want := range []string{name, "no server was contacted", "starshift status", "starshift deploy"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error: got no %q in %q", want, got.stderr)
				}
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// A server that cannot be reached refuses the command, which writes the
// document of a command that changes servers.
//
// Spec: STA-024, CLI-023, CLI-024
func TestRecover_ServerThatCannotBeReached(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	got := s.run(invocation{args: []string{"recover", "--hooks", "completed", "--output", "json"}, env: isolated()})
	if got.class != exit.Refused || codeOf(got.err) != string(exit.SSHRefused) {
		t.Fatalf("got the class %d and the code %q, want 4 and %s\nstandard error: %s", got.class, codeOf(got.err), exit.SSHRefused, got.stderr)
	}
	doc := decode(t, got.stdout)
	if servers, _ := doc["servers"].([]any); doc["schema"] != "operation/v1" || doc["command"] != "recover" || doc["state_after"] != "unchanged" || len(servers) != 2 {
		t.Errorf("document: got %s, want the document of an operation with two servers and nothing changed", got.stdout)
	}
	s.noStandInLeft()
}

// Spec: CLI-002, STA-024
func TestRecover_Help(t *testing.T) {
	got := run(t, nil, "recover", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{"starshift recover --hooks completed|rerun", "--resume", "--abort", "--lock-wait", "This version does not hold the report of interrupted runs", "recorded as failed"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}
