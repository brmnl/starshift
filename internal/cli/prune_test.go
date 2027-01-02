package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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

// hookNotes holds an entry at every hook point of a command that removes
// objects and at one that such a command does not run. Each entry appends
// what it received to the file notes.
const hookNotes = "hooks:\n" +
	"  post-deploy: [" + noteEntry + "]\n" +
	"  on-failure: [" + noteEntry + "]\n" +
	"  finally: [" + noteEntry + "]\n"

const noteEntry = `"echo \"$STARSHIFT_HOOK $STARSHIFT_COMMAND $STARSHIFT_OUTCOME $STARSHIFT_EXIT_CODE [$STARSHIFT_FAILED_PHASE] [$STARSHIFT_RELEASE$STARSHIFT_VERSION] [$STARSHIFT_SERVICES] $STARSHIFT_SERVERS\" >>notes"`

// The option --skip-hook, which this version does not hold yet, is
// refused before a server is contacted, also for a dry run.
//
// Spec: OPR-036
func TestPrune_NotBuilt(t *testing.T) {
	refusesSkipHook(t, "prune", exit.PruneNotBuilt)
}

// refusesSkipHook runs a command with --skip-hook and expects the refusal
// with the given code, no hook entry and no contacted server.
func refusesSkipHook(t *testing.T, command string, code exit.Code) {
	t.Helper()
	for _, mode := range []string{"--yes", "--dry-run"} {
		s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration + hookNotes}, nil)
		got := s.run(invocation{args: []string{command, mode, "--skip-hook", "finally"}, env: isolated()})
		if got.class != exit.Refused || codeOf(got.err) != string(code) || got.stdout != "" {
			t.Fatalf("%s: got the class %d, the code %q and the standard output %q, want 4, %s and no output\n%s", mode, got.class, codeOf(got.err), got.stdout, code, got.stderr)
		}
		for _, want := range []string{"--skip-hook: skipping hook entries", "no server was contacted"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("%s: got no %q in %q", mode, want, got.stderr)
			}
		}
		if contacted := s.contacted(); len(contacted) != 0 || notesOf(t, s) != "" {
			t.Errorf("%s: got the servers %v contacted and the notes %q, want neither", mode, contacted, notesOf(t, s))
		}
	}
}

// notesOf returns what the hook entries of a site wrote.
func notesOf(t *testing.T, s *site) string {
	t.Helper()
	notes, err := os.ReadFile(filepath.Join(s.project, "notes"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read the notes of the entries: got error %v, want none", err)
	}
	return string(notes)
}

// The commands prune and remove run the entries of on-failure and
// finally, and no other hook point. They run after a refusal as well, and
// their results are in the document. A dry run runs none.
//
// Spec: HKS-004, HKS-007, HKS-013, HKS-016, OPR-030, OPR-036, CLI-023
func TestHookEntriesOfPruneAndRemove(t *testing.T) {
	for _, command := range []string{"prune", "remove"} {
		t.Run(command, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": removeConfiguration + hookNotes}, map[string]standInHost{
				"192.0.2.11": refusing("192.0.2.11"), "192.0.2.12": refusing("192.0.2.12"),
			})
			s.env["PATH"] += string(os.PathListSeparator) + os.Getenv("PATH")
			for _, mode := range []string{"--dry-run", "--yes"} {
				got := s.run(invocation{args: []string{command, mode, "--output", "json"}, env: isolated()})
				if got.class != exit.Refused || codeOf(got.err) != string(exit.SSHRefused) {
					t.Fatalf("%s: got the class %d and the code %q, want 4 and %s\n%s", mode, got.class, codeOf(got.err), exit.SSHRefused, got.stderr)
				}
				entries, listed := decode(t, got.stdout)["hooks"].([]any)
				if !listed {
					t.Fatalf("%s: got no list of hook entries in %s", mode, got.stdout)
				}
				if mode == "--dry-run" {
					if len(entries) != 0 || notesOf(t, s) != "" {
						t.Errorf("dry run: got the entries %v and the notes %q, want none", entries, notesOf(t, s))
					}
					continue
				}
				want := "on-failure " + command + " refused 4 [lock] [] [] web1,web2\nfinally " + command + " refused 4 [lock] [] [] web1,web2\n"
				if notes := notesOf(t, s); notes != want {
					t.Errorf("entries that ran: got %q, want %q", notes, want)
				}
				if len(entries) != 2 {
					t.Fatalf("document: got the entries %v, want two", entries)
				}
				for index, point := range []string{"on-failure", "finally"} {
					if entry, _ := entries[index].(map[string]any); entry["hook_point"] != point || entry["status"] != "succeeded" {
						t.Errorf("entry %d of the document: got %v, want that of %s with the status succeeded", index+1, entry, point)
					}
				}
			}
			s.noStandInLeft()
		})
	}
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
