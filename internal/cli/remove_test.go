package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// removeConfiguration is a project of two servers with an application
// service and a stateful service.
const removeConfiguration = rollbackConfiguration

// The usage errors of remove end the command with exit class 2 before a
// server is contacted: --stateful together with --services, a value of
// --stateful that is no name written in full, a server that the
// environment does not hold, a selection of services that is malformed,
// a pattern that selects no service, and an argument.
//
// Spec: OPR-030, CLI-007, CLI-008
func TestRemove_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names string
	}{
		{"stateful_with_services", []string{"remove", "--services", "web", "--stateful", "db"}, exit.UsageConflictingOptions, "--stateful"},
		{"stateful_with_a_pattern", []string{"remove", "--stateful", "d*"}, exit.UsageInvalidValue, "d*"},
		{"stateful_with_the_word_all", []string{"remove", "--stateful", "all"}, exit.UsageInvalidValue, "all"},
		{"server_that_is_not_declared", []string{"remove", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
		{"empty_term_of_the_selection", []string{"remove", "--services", "web,,db"}, exit.UsageInvalidValue, "--services"},
		{"pattern_that_selects_nothing", []string{"remove", "--services", "api*"}, exit.UsageUnknownTarget, "api*"},
		{"argument", []string{"remove", "web"}, exit.UsageUnexpectedArgument, "web"},
		{"option_of_deploy", []string{"remove", "--version", "1.4.0"}, exit.UsageUnknownOption, "--version"},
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

// What the command line or the configuration asks of a removal and this
// version does not hold yet is refused before a server is contacted: the
// option --skip-hook, and entries of the hook points on-failure and
// finally, which the command would run.
//
// Spec: OPR-030, HKS-004
func TestRemove_NotBuilt(t *testing.T) {
	tests := []struct {
		name          string
		configuration string
		args          []string
		wants         []string
	}{
		{"skipped_hook", removeConfiguration, []string{"remove", "--yes", "--skip-hook", "finally"}, []string{"--skip-hook"}},
		{
			"hook_entries", removeConfiguration + "hooks:\n  finally:\n    - run: echo done\n  on-failure:\n    - run: echo failed\n    - run: echo again\n",
			[]string{"remove", "--yes"},
			[]string{"the hook point on-failure has 2 entries", "the hook point finally has 1 entries"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": tt.configuration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.RemoveNotBuilt) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and the standard output %q, want 4, %s and no output\n%s", got.class, codeOf(got.err), got.stdout, exit.RemoveNotBuilt, got.stderr)
			}
			for _, want := range append(tt.wants, "no server was contacted") {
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

// The help of remove states that the command changes servers and asks
// for a confirmation, its two scopes, what it never deletes, and that a
// second run completes an interrupted removal. No command removes a
// single image or directory.
//
// Case OPR-039-3 as far as remove concerns it.
//
// Spec: CLI-002, OPR-030, OPR-034, OPR-039
func TestRemove_Help(t *testing.T) {
	got := run(t, nil, "remove", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift remove [--servers <selection>] [--services <selection>] [--stateful <names>]",
		"The command changes servers and\nasks for a confirmation, which --yes gives.",
		"With --services it acts in the service scope",
		"The command never deletes a volume",
		"again observes what is left and completes the removal",
		"--dry-run",
		"--stateful",
		"--skip-hook",
		"--lock-wait",
		"starshift remove --services worker --yes",
		"130",
		"143",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
	overview := run(t, nil, "--help")
	if !strings.Contains(overview.stdout, "remove") || !strings.Contains(overview.stdout, "Remove what was deployed") {
		t.Errorf("overview: got no line of remove in\n%s", overview.stdout)
	}
}

// refusing is a server whose shared connection is not opened: the
// client reports that the connection was refused.
func refusing(address string) standInHost {
	return standInHost{Connection: standInConnection{Log: "ssh: connect to host " + address + " port 22: Connection refused\r\n"}}
}

// A targeted server that cannot be reached refuses the removal on every
// server with exit class 4 before anything is changed, and the command
// writes its own document, which names every targeted server as not
// started and holds no plan.
//
// Case OPR-035-1 at the level of the command.
//
// Spec: OPR-035, OPR-032, CLI-023
func TestRemove_ServerThatCannotBeReached(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	got := s.run(invocation{args: []string{"remove", "--yes", "--output", "json"}, env: isolated()})
	if got.class != exit.Refused || codeOf(got.err) != string(exit.SSHRefused) {
		t.Fatalf("got the class %d and the code %q, want 4 and %s\nstandard error: %s", got.class, codeOf(got.err), exit.SSHRefused, got.stderr)
	}
	doc := decode(t, got.stdout)
	servers, _ := doc["servers"].([]any)
	if doc["schema"] != "remove/v1" || doc["command"] != "remove" || doc["exit_class"] != float64(4) || doc["plan"] != nil || doc["dry_run"] != false || len(servers) != 2 {
		t.Fatalf("document: got %s, want the document of remove with the exit class 4, two servers and no plan", got.stdout)
	}
	for _, entry := range servers {
		server, _ := entry.(map[string]any)
		if server["outcome"] != "not_started" {
			t.Errorf("server of the document: got %v, want it not started", server)
		}
	}
	s.noStandInLeft()
}

// removeDocuments returns runs of remove that write a document of the
// kind remove: a removal whose servers cannot be reached.
func removeDocuments(t *testing.T) []written {
	t.Helper()
	s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	var all []written
	for _, in := range []invocation{
		{args: []string{"remove", "--yes", "--output", "json"}, env: isolated()},
		{args: []string{"remove", "--dry-run", "--services", "web", "--servers", "web1", "--output", "json"}, env: isolated()},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(in.args, "_"), got: s.run(in)})
	}
	return all
}
