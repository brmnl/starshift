package cli

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// The system-wide known hosts files are a value of the invocation. Every
// invocation of a test of this package names files of its own, so that no
// test reads a file of the machine: the helper that runs an invocation
// refuses a site without them.
func TestSite_RefusesAnInvocationWithoutItsOwnSystemKnownHosts(t *testing.T) {
	folder, elsewhere := t.TempDir(), t.TempDir()
	own := []string{filepath.Join(folder, "ssh_known_hosts"), filepath.Join(folder, "ssh_known_hosts2")}
	tests := []struct {
		name    string
		files   []string
		folder  string
		refused bool
	}{
		{name: "own_files", files: own, folder: folder},
		{name: "no_file", files: nil, folder: folder, refused: true},
		{name: "empty_list", files: []string{}, folder: folder, refused: true},
		{name: "file_of_another_folder", files: []string{own[0], filepath.Join(elsewhere, "ssh_known_hosts2")}, folder: folder, refused: true},
		{name: "file_above_the_folder", files: []string{filepath.Join(folder, "..", "ssh_known_hosts")}, folder: folder, refused: true},
		{name: "the_folder_itself", files: []string{folder}, folder: folder, refused: true},
		{name: "relative_file", files: []string{"ssh_known_hosts"}, folder: folder, refused: true},
		// A site that was not built by newSite has no folder: its files
		// are then names without a folder.
		{name: "site_without_a_folder", files: (&site{}).systemKnownHosts(), folder: "", refused: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ownSystemKnownHosts(tt.files, tt.folder)
			if got := err != nil; got != tt.refused {
				t.Errorf("ownSystemKnownHosts(%q, %q): got the error %v, want refused: %t", tt.files, tt.folder, err, tt.refused)
			}
		})
	}

	t.Run("site", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, nil)
		if err := ownSystemKnownHosts(s.systemKnownHosts(), s.system); err != nil {
			t.Errorf("files of a site: got the error %v, want none", err)
		}
		// The folder is a temporary directory of the test, as the other
		// folders of the site are.
		if filepath.Dir(s.system) != filepath.Dir(s.home) {
			t.Errorf("folder of the system-wide files: got %q, want a temporary directory of the test beside %q", s.system, s.home)
		}
	})
}

// With the operator profile, the system-wide known hosts files that the
// invocation names are trust sources: a key that one of them holds for a
// server is read from that file, and from no file of the machine.
//
// Spec: HST-023
// Spec: HST-010
func TestServerTrust_SystemKnownHostsOfTheInvocation(t *testing.T) {
	recorded, offeredKey := hostKey(t, 1), hostKey(t, 2)
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
		addressWeb1: {Keys: offered(offeredKey)},
	})
	system := s.systemKnownHosts()
	s.write(s.system, filepath.Base(system[1]), knownHostsLine(addressWeb1, recorded, ""))

	got := s.run(invocation{args: []string{"server", "trust", "--accept-new"}})
	// The file of the site holds another key for the server, so the key
	// that the server offers is a changed key and is not recorded.
	if got.class == exit.Success {
		t.Errorf("run: got the exit class %d, want a refusal\nstandard output: %s", got.class, got.stdout)
	}
	if !strings.Contains(got.stderr, system[1]) || !strings.Contains(got.stderr, recorded.Fingerprint()) {
		t.Errorf("standard error:\n got %q\nwant the file %q of the site and the key that it holds", got.stderr, system[1])
	}
	if content, exists := s.projectFile(); exists {
		t.Errorf("project file: got %q, want none: the key was not recorded", content)
	}
	// The stand-in states the files of the site as the files of the
	// system in its effective configuration.
	if len(s.resolutions()) == 0 {
		t.Errorf("effective configuration: got no start that printed it, want one with the operator profile")
	}

	// With the isolated profile the files are no trust source.
	isolatedSite := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{
		addressWeb1: {Keys: offered(offeredKey)},
	})
	isolatedSite.write(isolatedSite.system, filepath.Base(system[1]), knownHostsLine(addressWeb1, recorded, ""))
	if got := isolatedSite.run(invocation{args: []string{"server", "trust", "--accept-new"}, env: isolated()}); got.class != exit.Success {
		t.Errorf("run with the isolated profile: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
}

// With the operator profile, every client that opens a shared connection
// is given the system-wide known hosts files that the invocation names as
// its last global known hosts files, and every file of that option lies
// below a folder of the site. With the isolated profile the client is not
// given them.
//
// Spec: HST-010
func TestLockStatus_SystemKnownHostsOfTheInvocation(t *testing.T) {
	globalFiles := func(t *testing.T, s *site) []string {
		t.Helper()
		var opened []string
		for _, start := range s.starts() {
			if !slices.Contains(start.Args, "ControlMaster=yes") {
				continue
			}
			i := slices.IndexFunc(start.Args, func(argument string) bool { return strings.HasPrefix(argument, "GlobalKnownHostsFile=") })
			if i < 0 {
				t.Fatalf("start of the client: got %q, want the option GlobalKnownHostsFile", start.Args)
			}
			opened = append(opened, strings.TrimPrefix(start.Args[i], "GlobalKnownHostsFile="))
		}
		if len(opened) != 1 {
			t.Fatalf("clients that opened a connection: got %d, want 1", len(opened))
		}
		return strings.Split(opened[0], " ")
	}
	hosts := map[string]standInHost{addressWeb1: {Script: freeLocks()}}

	t.Run("operator", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		if got := s.run(invocation{args: []string{"lock", "status"}}); got.class != exit.Success {
			t.Fatalf("run: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		system := s.systemKnownHosts()
		files := globalFiles(t, s)
		if want := []string{`"` + system[0] + `"`, `"` + system[1] + `"`}; len(files) < 2 || !slices.Equal(files[len(files)-2:], want) {
			t.Errorf("global known hosts files of the client: got %q, want them to end with %q", files, want)
		}
		for _, file := range files {
			own := slices.ContainsFunc([]string{s.system, s.project, s.runtime, s.temporary}, func(folder string) bool {
				return strings.HasPrefix(strings.Trim(file, `"`), folder+string(filepath.Separator))
			})
			if !own {
				t.Errorf("global known hosts files of the client: got the file %s, want only files of the site", file)
			}
		}
	})

	t.Run("isolated", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		if got := s.run(invocation{args: []string{"lock", "status"}, env: isolated()}); got.class != exit.Success {
			t.Fatalf("run: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		for _, file := range globalFiles(t, s) {
			if strings.Contains(file, s.system) {
				t.Errorf("global known hosts files of the client: got the file %s, want no system-wide file with the isolated profile", file)
			}
		}
	})
}
