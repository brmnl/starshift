package cli

import (
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// volumeConfiguration declares a managed and an external volume.
const volumeConfiguration = removeConfiguration + `    volumes:
      - pgdata:/var/lib/postgresql
      - {source: archive, target: /archive, external: true}
      - {source: shop-default-reports, target: /reports, external: true}
`

// The usage errors of volume remove end the command with exit class 2
// before a server is contacted: no name, an empty name, a name together
// with --ingress, and a server that is not declared. No option selects all
// volumes.
//
// Case DAT-040-3.
//
// Spec: DAT-040, CLI-007, CLI-008
func TestVolumeRemove_UsageErrors(t *testing.T) {
	for _, tt := range []struct {
		name  string
		args  []string
		code  exit.Code
		names string
	}{
		{"no_subcommand", []string{"volume"}, exit.UsageMissingCommand, "volume"},
		{"no_name", []string{"volume", "remove"}, exit.UsageMissingArgument, "the name of a volume"},
		{"no_name_with_an_option", []string{"volume", "remove", "--yes", "--skip-hook", "finally"}, exit.UsageMissingArgument, "the name of a volume"},
		{"empty_name", []string{"volume", "remove", "pgdata", ""}, exit.UsageMissingArgument, "one of the names is empty"},
		{"name_with_the_ingress", []string{"volume", "remove", "pgdata", "--ingress"}, exit.UsageConflictingOptions, "--ingress"},
		{"server_that_is_not_declared", []string{"volume", "remove", "pgdata", "--servers", "web9"}, exit.UsageUnknownTarget, "web9"},
		{"all_volumes", []string{"volume", "remove", "--all"}, exit.UsageUnknownOption, "--all"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": volumeConfiguration}, nil)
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

// The options of a part that this version does not hold are refused
// before a server is contacted, also for a dry run.
//
// Spec: DAT-040
func TestVolumeRemove_NotBuilt(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"volume", "remove", "--ingress", "--dry-run"}, "--ingress: deleting the volumes of the ingress"},
		{[]string{"volume", "remove", "pgdata", "--yes", "--skip-hook", "finally"}, "--skip-hook: skipping hook entries"},
	} {
		s := newSite(t, map[string]string{"starshift.yaml": volumeConfiguration + hookNotes}, nil)
		got := s.run(invocation{args: tt.args, env: isolated()})
		if got.class != exit.Refused || codeOf(got.err) != string(exit.VolumeNotBuilt) || !strings.Contains(got.stderr, tt.want) || !strings.Contains(got.stderr, "no server was contacted") {
			t.Errorf("%q: got the class %d, the code %q and\n%s\nwant 4, %s and %q", tt.args, got.class, codeOf(got.err), got.stderr, exit.VolumeNotBuilt, tt.want)
		}
		if contacted := s.contacted(); len(contacted) != 0 || notesOf(t, s) != "" {
			t.Errorf("%q: got the servers %v contacted and the notes %q, want neither", tt.args, contacted, notesOf(t, s))
		}
	}
}

// An external volume of the configuration and a path are refused before
// a server is contacted, and --yes and --dry-run change nothing of it.
//
// Cases DAT-041-2 and DAT-041-5 at the level of the command.
//
// Spec: DAT-041
func TestVolumeRemove_RefusedByTheConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name string
		code exit.Code
		want string
	}{
		{"archive", exit.VolumeExternal, "external volumes are never deleted by starshift"},
		{"reports", exit.VolumeExternal, "declares shop-default-reports with external: true"},
		{"/srv/data", exit.VolumeBindMount, "bind mount sources are never deleted by starshift"},
	} {
		for _, mode := range []string{"--yes", "--dry-run"} {
			s := newSite(t, map[string]string{"starshift.yaml": volumeConfiguration}, nil)
			got := s.run(invocation{args: []string{"volume", "remove", "pgdata", tt.name, mode}, env: isolated()})
			if got.class != exit.Refused || codeOf(got.err) != string(tt.code) || !strings.Contains(got.stderr, tt.want) {
				t.Errorf("%s %s: got the class %d, the code %q and\n%s\nwant 4, %s and %q", tt.name, mode, got.class, codeOf(got.err), got.stderr, tt.code, tt.want)
			}
			if contacted := s.contacted(); len(contacted) != 0 {
				t.Errorf("%s %s: got the servers %v contacted, want none", tt.name, mode, contacted)
			}
		}
	}
}

// The help states that the command deletes data and asks for a typed
// confirmation, and what it refuses.
//
// Spec: CLI-002, DAT-040, DAT-041, DAT-042
func TestVolumeRemove_Help(t *testing.T) {
	got := run(t, nil, "volume", "remove", "--help")
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d with %q, want 0", got.class, got.stderr)
	}
	for _, want := range []string{
		"starshift volume remove <volume>...",
		"       starshift volume remove --ingress",
		"with all data in them",
		"cannot be undone",
		"<project>-<environment>, which has to be typed",
		"no pattern is matched",
		"The first error ends the\ncommand on every server",
		"--dry-run", "--lock-wait", "130", "143",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("help: got no %q in\n%s", want, got.stdout)
		}
	}
}

// volumeRemoveDocuments returns runs of volume remove that write a
// document: one that the configuration refuses and one whose server
// cannot be reached.
func volumeRemoveDocuments(t *testing.T) []written {
	t.Helper()
	s := newSite(t, map[string]string{"starshift.yaml": volumeConfiguration}, map[string]standInHost{
		"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
	})
	var all []written
	for _, in := range []invocation{
		{args: []string{"volume", "remove", "archive", "--yes", "--output", "json"}, env: isolated()},
		{args: []string{"volume", "remove", "pgdata", "--dry-run", "--output", "json"}, env: isolated()},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(in.args, "_"), got: s.run(in)})
	}
	return all
}
