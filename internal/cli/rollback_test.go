package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// rollbackConfiguration is a project of two servers with an application
// service and a stateful service.
const rollbackConfiguration = `version: 1
project: shop
servers:
  web1: {host: 192.0.2.11, user: deploy}
  web2: {host: 192.0.2.12, user: deploy}
services:
  web:
    image: registry.example.com/shop/web:1.4.0
    servers: [web1, web2]
    command: [bin/web]
  db:
    image: registry.example.com/shop/db:18
    servers: [web1]
    stateful: true
`

// The usage errors of rollback end the command with exit class 2 before
// a server is contacted: an argument that has not the form of a release
// identifier, an abbreviated identifier included, a second argument, a
// server that the environment does not hold, and a selection of services
// that is malformed or names a stateful service.
//
// Spec: REL-038, REL-029, CLI-007
func TestRollback_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names string
	}{
		{"release_without_its_form", []string{"rollback", "latest"}, exit.UsageInvalidValue, "latest"},
		{"abbreviated_release", []string{"rollback", "20261229-143015"}, exit.UsageInvalidValue, "20261229-143015"},
		{"two_releases", []string{"rollback", "20261229-143015-3f9a1c2b", "20261229-143015-7c4d2e9a"}, exit.UsageUnexpectedArgument, "20261229-143015-7c4d2e9a"},
		{"server_that_is_not_declared", []string{"rollback", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
		{"stateful_service", []string{"rollback", "--services", "db"}, exit.UsageInvalidValue, "db"},
		{"empty_term_of_the_selection", []string{"rollback", "--services", "web,,db"}, exit.UsageInvalidValue, "--services"},
		{"option_of_deploy", []string{"rollback", "--version", "1.4.0"}, exit.UsageUnknownOption, "--version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": rollbackConfiguration}, nil)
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

// What the command line asks of a rollback and this version does not
// hold yet is refused before a server is contacted, and the error names
// every such option.
//
// Spec: REL-038, REL-043
func TestRollback_NotBuilt(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": rollbackConfiguration}, nil)
	got := s.run(invocation{args: []string{"rollback", "--dry-run", "--skip-hook", "pre-deploy", "--skip-capacity-check", "--allow-ipv6-route-hazard"}})
	if got.class != exit.Refused || codeOf(got.err) != string(exit.RollbackNotBuilt) || got.stdout != "" {
		t.Fatalf("got the class %d, the code %q and the standard output %q, want 4, %s and no output", got.class, codeOf(got.err), got.stdout, exit.RollbackNotBuilt)
	}
	for _, want := range []string{"--dry-run", "--skip-hook", "--skip-capacity-check", "--allow-ipv6-route-hazard", "no server was contacted"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error: got no %q in %q", want, got.stderr)
		}
	}
	if contacted := s.contacted(); len(contacted) != 0 {
		t.Errorf("servers that were contacted: got %v, want none", contacted)
	}
}

// The help of rollback states that the command changes servers and asks
// for a confirmation, what a rollback does not restore, and how secrets
// are treated.
//
// Spec: CLI-002, REL-040, SCT-026
func TestRollback_Help(t *testing.T) {
	got := run(t, nil, "rollback", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift rollback [<release>]",
		"It always asks before it takes",
		"It restores no data, no database schema and no",
		"a credential that was revoked at",
		"--dry-run",
		"--lock-wait",
		"130",
		"143",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}
