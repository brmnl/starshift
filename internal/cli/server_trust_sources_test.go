package cli

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// The tests of the trust sources that the SSH configuration of the
// operator names. The stand-in prints the effective configuration of the
// client, and every file that it names lies in the home directory of the
// test.

// knownHostsOf returns the lines of an effective configuration that name
// the known hosts files of the user and the global ones.
func knownHostsOf(user, global string) string {
	return "globalknownhostsfile " + global + "\nuserknownhostsfile " + user + "\n"
}

// Spec: HST-010
// Spec: HST-023
// Spec: HST-026
// Spec: HST-029
// Spec: HST-031
func TestServerTrust_KnownHostsOfTheConfiguration(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	keyA, keyB, keyC := hostKey(t, 1), hostKey(t, 2), rsaHostKey(t, 3)
	offersA := map[string]standInHost{addressWeb1: {Keys: offered(keyA, keyC)}}
	offersB := map[string]standInHost{addressWeb1: {Keys: offered(keyB)}}
	// The one file that holds a key of web1 is a file that only the SSH
	// configuration of the operator names.
	const file = "<home>/keys/known_hosts"
	named := knownHostsOf(file, "none")
	holdsA := map[string]string{"keys/known_hosts": "# keys of the operator\n" + knownHostsLine(addressWeb1, keyA, "")}
	place := `keys/known_hosts", line 2`
	acceptNew := invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new"}}
	tests := []trustCase{
		{
			// A key that differs from the one in the file is a changed
			// key, whatever the other options (cases HST-031-3 and
			// HST-026-2 for a file of the configuration).
			name: "configured_file_with_another_key_and_accept_new", hosts: offersB, knownHosts: named, home: holdsA,
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantResolved:  []string{addressWeb1},
			wantStdout:    []string{"web1: not trusted (ssh.host_key_changed)\n"},
			wantStderr:    []string{keyA.Fingerprint(), keyB.Fingerprint(), place, "--replace", "remove the stale key from every other trust source by hand"},
		},
		{
			// Exactly the offered key that the file holds is recorded, and
			// the file is named (case HST-031-4 for a file of the
			// configuration).
			name: "configured_file_with_the_same_key_and_accept_new", hosts: offersA, knownHosts: named, home: holdsA,
			in:            acceptNew,
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1"),
			wantContacted: []string{addressWeb1},
			wantResolved:  []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, held by another trust source\n"},
			wantStderr:    []string{place},
		},
		{
			// The key of another source is no confirmation by itself:
			// without a terminal and without an option nothing is
			// recorded.
			name: "configured_file_with_the_same_key_without_a_terminal", hosts: offersA, knownHosts: named, home: holdsA,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationRequired,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
		},
		{
			// On a terminal the key of the file is shown with its place.
			name: "configured_file_with_the_same_key_on_a_terminal", hosts: offersA, knownHosts: named, home: holdsA,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, terminal: true, answers: "yes\n"},
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1") + knownHostsLine(addressWeb1, keyC, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, confirmed by the typed answer\n"},
			wantStderr:    []string{"Keys that trust sources hold for it:\n  ssh-ed25519  " + keyA.Fingerprint() + "  the file \"", place + "\n"},
		},
		{
			name: "configured_file_with_another_key_on_a_terminal", hosts: offersB, knownHosts: named, home: holdsA,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, terminal: true, answers: "yes\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{place, "--replace"},
		},
		{
			// Case HST-026-5 for a file of the configuration: the key is
			// written to the project file, and the file is not changed.
			name: "configured_file_with_another_key_replaced", hosts: offersB, knownHosts: named, home: holdsA,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace", "--fingerprint", keyB.Fingerprint()}},
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: replaced, confirmed by a given fingerprint\n"},
			wantStderr:    []string{"Recorded keys:\n  ssh-ed25519  " + keyA.Fingerprint() + "  the file \"", place + "\n"},
		},
		{
			// A global file of the configuration is consulted as well.
			name: "configured_global_file_with_another_key_and_accept_new", hosts: offersB, knownHosts: knownHostsOf("none", file), home: holdsA,
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{place},
		},
		{
			// The document names the file and the line as well.
			name: "configured_file_with_another_key_as_json", hosts: offersB, knownHosts: named, home: holdsA,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new", "--output", "json"}},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{`keys/known_hosts\"",` + "\n" + `              "line": 2`, `"fingerprint": "` + keyA.Fingerprint() + `",` + "\n" + `              "source": "the file \"`},
		},
		{
			// A file that does not exist holds no key. The file that the
			// account has by default is no trust source when the
			// configuration names another.
			name: "configured_file_that_does_not_exist_and_accept_new", hosts: offersB, knownHosts: named,
			operator:      knownHostsLine(addressWeb1, keyA, ""),
			in:            acceptNew,
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, not verified\n"},
			wantStderr:    []string{"Warning: the host keys of the server web1 were recorded without verification"},
		},
		{
			// "none" names no file.
			name: "configuration_without_a_file_and_accept_new", hosts: offersB, knownHosts: knownHostsOf("none", "none"),
			operator:      knownHostsLine(addressWeb1, keyA, ""),
			in:            acceptNew,
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, not verified\n"},
		},
		{
			// A file that exists and cannot be read: the server is not
			// taken as new.
			name: "configured_file_that_is_a_folder_and_accept_new", hosts: offersB, knownHosts: named,
			home:          map[string]string{"keys/known_hosts/keep": ""},
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.TrustSourceUnreadable,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: not trusted (trust.source_unreadable)\n"},
			wantStderr:    []string{`keys/known_hosts" exists and is no regular file`, "--ssh-profile isolated"},
		},
		{
			// A path with a space cannot be told from two entries.
			name: "configured_file_with_a_space_in_its_path_and_accept_new", hosts: offersB,
			knownHosts:    knownHostsOf("<home>/my keys/known_hosts", "none"),
			home:          map[string]string{"my keys/known_hosts": knownHostsLine(addressWeb1, keyA, "")},
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.TrustSourceUnreadable,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{`the setting UserKnownHostsFile of the effective configuration of the OpenSSH client holds the entry "keys/known_hosts", which is not read as a file`},
		},
		{
			// The program is a trust source that is not started.
			name: "configured_program_for_known_host_keys_and_accept_new", hosts: offersB,
			knownHosts:    named + "knownhostscommand /usr/local/bin/host-keys %H %t\n",
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.TrustKnownHostsCommand,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: not trusted (trust.known_hosts_command)\n"},
			wantStderr:    []string{"KnownHostsCommand", "--ssh-profile isolated"},
		},
		{
			// The offered key is known through a file that was read: the
			// program does not stand in the way.
			name: "configured_program_and_the_same_key_in_a_file_and_accept_new", hosts: offersA,
			knownHosts: named + "knownhostscommand /usr/local/bin/host-keys %H %t\n", home: holdsA,
			in:            acceptNew,
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, held by another trust source\n"},
		},
		{
			name: "configured_file_with_a_certificate_authority_and_accept_new", hosts: offersB, knownHosts: named,
			home:          map[string]string{"keys/known_hosts": "# authority\n@cert-authority 192.0.2.* " + keyC.Type() + " " + keyC.Encoded() + "\n"},
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.TrustCertificateAuthority,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: not trusted (trust.certificate_authority)\n"},
			wantStderr:    []string{place, keyC.Fingerprint()},
		},
		{
			name: "configured_file_with_a_revoked_key_and_accept_new", hosts: offersB, knownHosts: named,
			home:          map[string]string{"keys/known_hosts": "# revoked\n@revoked * " + keyB.Type() + " " + keyB.Encoded() + "\n"},
			in:            acceptNew,
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyRevoked,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: not trusted (ssh.host_key_revoked)\n"},
			wantStderr:    []string{place, keyB.Fingerprint()},
		},
		{
			// A revoked key is not reported as trusted where the project
			// file holds it.
			name: "configured_file_that_revokes_the_key_of_the_project_file", hosts: offersB, knownHosts: named,
			recorded:      knownHostsLine(addressWeb1, keyB, "web1"),
			home:          map[string]string{"keys/known_hosts": "@revoked * " + keyB.Type() + " " + keyB.Encoded() + "\n"},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyRevoked,
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
		},
		{
			// Case HST-031-5 for a file of the configuration: the isolated
			// profile reads none of these, and the client is not started
			// for its effective configuration.
			name: "configured_sources_with_the_isolated_profile", hosts: offersB,
			knownHosts: knownHostsOf(file+" <home>/keys/folder relative", file) + "knownhostscommand /usr/local/bin/host-keys %H %t\n",
			home: map[string]string{
				"keys/known_hosts": knownHostsLine(addressWeb1, keyA, "") + "@cert-authority * " + keyC.Type() + " " + keyC.Encoded() + "\n" + "@revoked * " + keyB.Type() + " " + keyB.Encoded() + "\n",
				"keys/folder/keep": "",
			},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new", "--ssh-profile", "isolated"}},
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
			wantResolved:  []string{},
			wantStdout:    []string{"web1: recorded, not verified\n"},
			wantStderr:    []string{"Warning: the host keys of the server web1 were recorded without verification"},
		},
		{
			// The client prints its effective configuration once for each
			// server whose keys are read, before it connects to the server.
			name: "configured_file_and_several_servers", knownHosts: named,
			hosts: map[string]standInHost{
				addressWeb1:  {Keys: offered(keyA)},
				addressWeb2:  {Keys: offered(keyB), Port: 2222},
				addressTools: {Keys: offered(keyC)},
			},
			home:      map[string]string{"keys/known_hosts": knownHostsLine(nameWeb2, keyB, "") + knownHostsLine(addressTools, keyA, "")},
			in:        invocation{args: []string{"server", "trust", "--accept-new"}},
			wantClass: exit.Refused,
			// The error of the first server that was refused, db1, which
			// the stand-in does not know.
			wantCode:      exit.SSHRefused,
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1") + knownHostsLine(nameWeb2, keyB, "web2"),
			wantContacted: []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantResolved:  []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantStdout: []string{
				"web1: recorded, not verified\n", "web2: recorded, held by another trust source\n",
				"db1: not trusted (ssh.refused)\n", "tools: not trusted (ssh.host_key_changed)\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if strings.Contains(tt.name, "isolated") != (tt.wantResolved != nil && len(tt.wantResolved) == 0) {
				t.Fatalf("case %s: want the starts for the effective configuration stated as none exactly for the isolated profile", tt.name)
			}
			tt.run(t, golden)
		})
	}
}

// After the first signal the client is not started again. With the
// operator profile, a server that the project file trusts is still
// reported as trusted: its trust sources are read from the effective
// configuration that the client printed before the keys of the server
// were read. A key that another source holds is then not recorded any
// more.
//
// Spec: CLI-032
// Spec: HST-042
// Spec: HST-029
func TestServerTrust_OrderlyEndWithTheOperatorProfile(t *testing.T) {
	web1, web2 := hostKey(t, 1), hostKey(t, 2)
	// web1 is trusted already, a file of the configuration holds the key
	// of web2, and db1 does not answer.
	recorded := knownHostsLine(addressWeb1, web1, "web1")
	s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration, ".starshift/known_hosts": recorded}, nil)
	s.write(s.home, "keys/known_hosts", knownHostsLine(nameWeb2, web2, ""))
	s.behave(standInBehaviour{
		Version: clientVersion,
		Hosts: map[string]standInHost{
			addressWeb1: {Keys: offered(web1)},
			addressWeb2: {Port: 2222, Keys: offered(web2)},
			addressDB1:  {Hang: true},
		},
		KnownHosts: knownHostsOf(s.home+"/keys/known_hosts", "none"),
	})
	got := s.run(invocation{
		args:    []string{"server", "trust", "--accept-new", "--connect-parallel", "1"},
		signals: &signalPlan{at: whenClientHangs, send: []os.Signal{syscall.SIGINT}},
	})
	if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
		t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), exit.Interrupted, exit.InterruptedSignal, got.stderr)
	}
	for _, want := range []string{
		"web1: trusted\n", "web2: not trusted (interrupted.signal)\n", "db1: not trusted (interrupted.signal)\n", "tools: not started (interrupted.signal)\n",
		".starshift/known_hosts trusts 1 of 4 selected servers.\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
		}
	}
	if content, _ := s.projectFile(); content != recorded {
		t.Errorf("project file after the run: got %q, want it as before, %q", content, recorded)
	}
	// One start for each server whose keys were read or were being read,
	// and none after the signal.
	var resolved []string
	for _, start := range s.resolutions() {
		resolved = append(resolved, start.Args[len(start.Args)-1])
	}
	if want := []string{addressWeb1, addressWeb2, addressDB1}; !slices.Equal(resolved, want) {
		t.Errorf("servers whose effective configuration was printed: got %q, want %q", resolved, want)
	}
}
