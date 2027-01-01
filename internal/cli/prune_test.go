package cli

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// The usage errors of prune end the command with exit class 2 before a
// server is contacted. No option changes the number of releases that are
// kept, and none selects services or single objects.
//
// Case OPR-036-1 as far as the command line shows it.
//
// Spec: OPR-036, OPR-039, CLI-007, CLI-008
func TestPrune_UsageErrors(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		code  exit.Code
		names string
	}{
		{"server_that_is_not_declared", []string{"prune", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
		{"argument", []string{"prune", "images"}, exit.UsageUnexpectedArgument, "images"},
		{"number_of_releases", []string{"prune", "--keep-releases", "1"}, exit.UsageUnknownOption, "--keep-releases"},
		{"selection_of_services", []string{"prune", "--services", "web"}, exit.UsageOptionNotApplicable, "--services"},
		{"volumes", []string{"prune", "--volumes"}, exit.UsageUnknownOption, "--volumes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Usage || codeOf(got.err) != string(tt.code) || !strings.Contains(got.stderr, tt.names) || got.stdout != "" {
				t.Errorf("got the class %d, the code %q, the standard output %q and\n%s\nwant 2, %s and an error that names %s", got.class, codeOf(got.err), got.stdout, got.stderr, tt.code, tt.names)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("servers that were contacted: got %v, want none", contacted)
			}
		})
	}
}

// No command removes a single image or directory, and none concerns the
// build cache. The one form that removes a single container is "run" with
// the option --remove.
//
// Case OPR-039-3.
//
// Spec: OPR-039
func TestNoCommandForSingleObjects(t *testing.T) {
	objects := regexp.MustCompile(`(?i)\b(images?|containers?|director(y|ies)|cache)\b`)
	var removes []string
	for _, c := range commands() {
		if objects.MatchString(c.name) {
			t.Errorf("command %q: got one that is named after a single kind of object, want none", c.name)
		}
		for _, o := range c.options {
			if strings.Contains(o.name, "remove") || strings.Contains(o.name, "delete") {
				removes = append(removes, c.name+" --"+o.name)
			}
		}
	}
	if want := []string{"run --remove"}; !slices.Equal(removes, want) {
		t.Errorf("options that remove an object: got %q, want %q", removes, want)
	}
}

// hookEntries are entries of the two hook points that prune runs.
const hookEntries = "hooks:\n  finally:\n    - run: echo done\n  on-failure:\n    - run: echo failed\n"

// What the command line or the configuration asks of a clean-up and this
// version does not hold yet is refused before a server is contacted: the
// option --skip-hook, and entries of the hook points on-failure and
// finally. A dry run runs no entry, so it is not refused for them.
//
// Spec: OPR-036, HKS-004
func TestPrune_NotBuilt(t *testing.T) {
	tests := []struct {
		name          string
		configuration string
		args          []string
		wants         []string
	}{
		{"skipped_hook", removeConfiguration, []string{"prune", "--yes", "--skip-hook", "finally"}, []string{"--skip-hook"}},
		{"hook_entries", removeConfiguration + hookEntries, []string{"prune", "--yes"}, []string{"the hook point on-failure has 1 entries", "the hook point finally has 1 entries"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": tt.configuration}, nil)
			got := s.run(invocation{args: tt.args})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.PruneNotBuilt) || got.stdout != "" {
				t.Fatalf("got the class %d, the code %q and the standard output %q, want 4, %s and no output\n%s", got.class, codeOf(got.err), got.stdout, exit.PruneNotBuilt, got.stderr)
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
	t.Run("dry_run_with_hook_entries", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration + hookEntries}, map[string]standInHost{
			"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
		})
		got := s.run(invocation{args: []string{"prune", "--dry-run"}, env: isolated()})
		if codeOf(got.err) != string(exit.SSHRefused) || len(s.contacted()) == 0 {
			t.Errorf("got the code %q and the servers %v contacted, want %s from the servers", codeOf(got.err), s.contacted(), exit.SSHRefused)
		}
		s.noStandInLeft()
	})
}

// The help of prune states that the command changes servers and asks for
// a confirmation, what it deletes, and what it never deletes.
//
// Spec: CLI-002, OPR-036, OPR-037
func TestPrune_Help(t *testing.T) {
	got := run(t, nil, "prune", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift prune [--servers <selection>] [--dry-run] [--yes]",
		"The command changes servers and asks for a\nconfirmation, which --yes gives.",
		"It deletes the leftovers of services",
		"It never deletes a current container",
		"a volume of starshift or an external volume",
		"--dry-run", "--skip-hook", "--lock-wait",
		"starshift prune --servers web1,web2 --yes",
		"130", "143",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
	overview := run(t, nil, "--help")
	if !strings.Contains(overview.stdout, "prune") || !strings.Contains(overview.stdout, "Delete what is no longer needed") {
		t.Errorf("overview: got no line of prune in\n%s", overview.stdout)
	}
}

// A targeted server that cannot be reached refuses the clean-up on every
// server with exit class 4. The document of the command names every
// targeted server as not started, without a list of objects.
//
// Spec: OPR-036, CLI-023
func TestPrune_ServerThatCannotBeReached(t *testing.T) {
	s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	got := s.run(invocation{args: []string{"prune", "--yes", "--output", "json"}, env: isolated()})
	if got.class != exit.Refused || codeOf(got.err) != string(exit.SSHRefused) {
		t.Fatalf("got the class %d and the code %q, want 4 and %s\nstandard error: %s", got.class, codeOf(got.err), exit.SSHRefused, got.stderr)
	}
	doc := decode(t, got.stdout)
	servers, _ := doc["servers"].([]any)
	if doc["schema"] != "prune/v1" || doc["command"] != "prune" || doc["exit_class"] != float64(4) || doc["dry_run"] != false || len(servers) != 2 {
		t.Fatalf("document: got %s, want the document of prune with the exit class 4 and two servers", got.stdout)
	}
	for _, entry := range servers {
		server, _ := entry.(map[string]any)
		if server["outcome"] != "not_started" || server["candidates"] != nil {
			t.Errorf("server of the document: got %v, want it not started and without a list", server)
		}
	}
	s.noStandInLeft()
}

// pruneDocuments returns runs of prune that write a document of the kind
// prune: a clean-up whose servers cannot be reached.
func pruneDocuments(t *testing.T) []written {
	t.Helper()
	s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	var all []written
	for _, in := range []invocation{
		{args: []string{"prune", "--yes", "--output", "json"}, env: isolated()},
		{args: []string{"prune", "--dry-run", "--servers", "web1", "--output", "json"}, env: isolated()},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(in.args, "_"), got: s.run(in)})
	}
	return all
}
