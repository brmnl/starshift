package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/transport"
)

// The addresses of the servers of inventoryConfiguration.
const (
	addressWeb1  = "192.0.2.11"
	addressWeb2  = "192.0.2.12"
	addressDB1   = "db1.example.com"
	addressTools = "192.0.2.14"
	// nameWeb2 is the lookup name of web2, which has a port of its own.
	nameWeb2 = "[192.0.2.12]:2222"
)

// isolated selects the isolated profile, with which an invocation reads no
// file of the operator and of the system.
func isolated() map[string]string {
	return map[string]string{"STARSHIFT_SSH_PROFILE": "isolated"}
}

// trustCase is one run of server trust on a site of its own.
type trustCase struct {
	name string
	// configuration is the configuration file, inventoryConfiguration
	// when it is empty.
	configuration string
	// recorded is the content of the project file before the run. Without
	// it the project has no folder .starshift.
	recorded string
	// operator is the content of the file .ssh/known_hosts of the account.
	operator string
	// knownHosts holds the lines of the effective configuration of the
	// client that state where it looks known host keys up, and home the
	// content of further files of the home directory of the account, by
	// their names. In both, "<home>" stands for that directory. Without
	// knownHosts the client states the files that it reads by default.
	knownHosts string
	home       map[string]string
	hosts      map[string]standInHost
	in         invocation
	// wantClass is the exit class, and wantCode the code of the error with
	// which the run ends.
	wantClass exit.Class
	wantCode  exit.Code
	// wantFile is the content of the project file after the run, and
	// wantNoFile states that the project has none.
	wantFile   string
	wantNoFile bool
	// wantContacted holds the addresses of the servers that were
	// contacted.
	wantContacted []string
	// wantResolved holds the addresses of the servers for which the
	// client printed its effective configuration, in ascending order. It
	// is compared when it is not nil.
	wantResolved []string
	// want holds texts of the output.
	wantStdout []string
	wantStderr []string
}

// run runs the case and compares the transcript of the run with its
// golden file.
func (c trustCase) run(t *testing.T, golden goldenFiles) {
	t.Helper()
	configuration := c.configuration
	if configuration == "" {
		configuration = inventoryConfiguration
	}
	files := map[string]string{"starshift.yaml": configuration}
	if c.recorded != "" {
		files[".starshift/known_hosts"] = c.recorded
	}
	s := newSite(t, files, c.hosts)
	if c.operator != "" {
		s.write(s.home, ".ssh/known_hosts", c.operator)
	}
	for name, content := range c.home {
		s.write(s.home, name, strings.ReplaceAll(content, "<home>", s.home))
	}
	if c.knownHosts != "" {
		s.behave(standInBehaviour{Version: clientVersion, Hosts: c.hosts, KnownHosts: strings.ReplaceAll(c.knownHosts, "<home>", s.home)})
	}
	got := s.run(c.in)
	golden.check(t, c.name+".golden", s.transcript(c.in, got))

	if got.class != c.wantClass {
		t.Errorf("exit class: got %d, want %d\nstandard error: %s", got.class, c.wantClass, got.stderr)
	}
	if code := codeOf(got.err); code != string(c.wantCode) {
		t.Errorf("error code: got %q, want %q", code, c.wantCode)
	}
	content, exists := s.projectFile()
	if exists == c.wantNoFile || content != c.wantFile {
		t.Errorf("project file after the run: got %q, existing %t, want %q, missing %t", content, exists, c.wantFile, c.wantNoFile)
	}
	if contacted := s.contacted(); !slices.Equal(contacted, c.wantContacted) {
		t.Errorf("servers contacted: got %q, want %q", contacted, c.wantContacted)
	}
	for _, want := range c.wantStdout {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
		}
	}
	for _, want := range c.wantStderr {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
		}
	}
	// Whatever the outcome, no credential and no agent reached the client,
	// and every start named the generated file and ended the options
	// before the address.
	for _, start := range s.starts() {
		if slices.ContainsFunc(start.Env, func(variable string) bool { return strings.HasPrefix(variable, "SSH_AUTH_SOCK=") }) {
			t.Errorf("environment of the client: got %q, want no agent for the fetch of a host key", start.Env)
		}
		// A client behind jump servers gets its debug level first.
		start.Args = slices.DeleteFunc(start.Args, func(argument string) bool { return argument == "-v" })
		if n := len(start.Args); start.Args[0] != "-F" || start.Args[n-2] != "--" || !below(t, start.Dir, s.runtime) {
			t.Errorf("start of the client: got %q in %s, want the generated file first, -- before the address and the runtime directory as the working directory", start.Args, start.Dir)
		}
	}
	// The effective configuration is printed once for a server at most,
	// from the generated file, without an agent and without an option
	// that names a trust source.
	var resolved []string
	for _, start := range s.resolutions() {
		n := len(start.Args)
		if start.Args[1] != "-F" || start.Args[n-2] != "--" || !below(t, start.Dir, s.runtime) ||
			slices.ContainsFunc(start.Args, func(argument string) bool {
				return strings.Contains(argument, "KnownHostsFile=") || strings.Contains(argument, "KnownHostsCommand=")
			}) ||
			slices.ContainsFunc(start.Env, func(variable string) bool { return strings.HasPrefix(variable, "SSH_AUTH_SOCK=") }) {
			t.Errorf("start of the client for its effective configuration: got %q in %s with %q, want the generated file, no trust source, no agent, -- before the address and the runtime directory as the working directory", start.Args, start.Dir, start.Env)
		}
		if address := start.Args[n-1]; slices.Contains(resolved, address) || !slices.Contains(c.wantContacted, address) {
			t.Errorf("starts of the client for its effective configuration: got a second one, or one for a server whose keys were not read, for %s after %q", address, resolved)
		}
		resolved = append(resolved, start.Args[n-1])
	}
	slices.Sort(resolved)
	if c.wantResolved != nil && !slices.Equal(resolved, c.wantResolved) {
		t.Errorf("servers whose effective configuration was printed: got %q, want %q", resolved, c.wantResolved)
	}
	// Nothing writes a file of the operator.
	for name, content := range c.home {
		file := filepath.Join(s.home, filepath.FromSlash(name))
		if after, err := os.ReadFile(file); err != nil || string(after) != strings.ReplaceAll(content, "<home>", s.home) { //nolint:gosec // The file lies in a temporary directory of the test.
			t.Errorf("file %s of the operator after the run: got %q and the error %v, want it as it was written", name, after, err)
		}
	}
}

// Spec: HST-029
// Spec: CLI-013
func TestServerTrust_NewServer(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	ed, rsa := hostKey(t, 1), rsaHostKey(t, 1)
	one := map[string]standInHost{addressWeb1: {Keys: offered(ed, rsa)}}
	both := knownHostsLine(addressWeb1, ed, "web1") + knownHostsLine(addressWeb1, rsa, "web1")
	tests := []trustCase{
		{
			// Case HST-029-1: one line for each offered key.
			name: "terminal_and_the_answer_yes", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated(), terminal: true, answers: "yes\n"},
			wantFile:      both,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, confirmed by the typed answer\n", ".starshift/known_hosts trusts 1 of 1 selected server.\n"},
			wantStderr: []string{
				"Server web1 at 192.0.2.11 port 22 offers these host keys:\n  ssh-ed25519  " + ed.Fingerprint() + "\n  ssh-rsa  " + rsa.Fingerprint() + "\n",
				"Compare them with values obtained through a trusted channel.",
				"Type \"yes\" to confirm: ",
			},
		},
		{
			// Case HST-029-2: only the answer yes records.
			name: "terminal_and_the_answer_y", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated(), terminal: true, answers: "y\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
		},
		{
			name: "terminal_and_the_answer_in_upper_case", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated(), terminal: true, answers: "YES\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
		},
		{
			name: "terminal_and_the_end_of_input", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated(), terminal: true},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
		},
		{
			// A question is shown at every verbosity.
			name: "terminal_quiet_and_the_answer_yes", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--quiet"}, env: isolated(), terminal: true, answers: "yes\n"},
			wantFile:      both,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"Type \"yes\" to confirm: "},
		},
		{
			// Case HST-029-3: without a terminal nothing is asked and
			// nothing is recorded.
			name: "no_terminal", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationRequired,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"--fingerprint", ed.Fingerprint()},
		},
		{
			// A server that the configuration reaches on a port of its own
			// is recorded under its lookup name.
			name: "terminal_and_a_port_of_its_own", hosts: map[string]standInHost{addressWeb2: {Port: 2222, Keys: offered(ed)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web2"}, env: isolated(), terminal: true, answers: "yes\n"},
			wantFile:      knownHostsLine(nameWeb2, ed, "web2"),
			wantContacted: []string{addressWeb2},
			wantStderr:    []string{"Server web2 at 192.0.2.12 port 2222 offers these host keys:"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-029
// Spec: HST-023
func TestServerTrust_AlreadyTrusted(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	ed, rsa, other := hostKey(t, 1), rsaHostKey(t, 1), hostKey(t, 9)
	// The project file holds further lines, which stay as they are.
	recorded := "# Host keys of the project.\n\n" + knownHostsLine(addressWeb1, ed, "web1") + knownHostsLine("other.example.com", other, "")
	tests := []trustCase{
		{
			// Case HST-029-5: no file is changed.
			name: "trusted_server", recorded: recorded,
			hosts:         map[string]standInHost{addressWeb1: {Keys: offered(ed, rsa)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated()},
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: trusted\n", "the project file .starshift/known_hosts, line 3\n"},
		},
		{
			// With --accept-new the keys of a server that the project
			// file knows are neither replaced nor added to.
			name: "trusted_server_and_accept_new", recorded: recorded,
			hosts:         map[string]standInHost{addressWeb1: {Keys: offered(ed, rsa)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new"}, env: isolated()},
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
		},
		{
			name: "trusted_server_and_json", recorded: recorded,
			hosts:         map[string]standInHost{addressWeb1: {Keys: offered(ed)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--output", "json"}, env: isolated()},
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{`"outcome": "unchanged"`, `"changed": false`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-030
func TestServerTrust_Fingerprint(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	ed, rsa, other := hostKey(t, 1), rsaHostKey(t, 1), hostKey(t, 9)
	second := hostKey(t, 2)
	one := map[string]standInHost{addressWeb1: {Keys: offered(ed, rsa)}}
	tests := []trustCase{
		{
			// Case HST-030-1: exactly the key with the given fingerprint.
			name: "fingerprint_of_one_of_two_keys", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--fingerprint", ed.Fingerprint()}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, ed, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, confirmed by a given fingerprint\n"},
		},
		{
			// With the option no question is asked, also on a terminal.
			name: "fingerprint_on_a_terminal", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--fingerprint=" + rsa.Fingerprint()}, env: isolated(), terminal: true},
			wantFile:      knownHostsLine(addressWeb1, rsa, "web1"),
			wantContacted: []string{addressWeb1},
		},
		{
			// Case HST-030-2: the offered fingerprints are printed.
			name: "fingerprint_that_matches_no_key", hosts: one,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--fingerprint", other.Fingerprint()}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.TrustFingerprintMismatch,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"  offered   ssh-ed25519  " + ed.Fingerprint() + "\n", "  offered   ssh-rsa  " + rsa.Fingerprint() + "\n"},
			wantStderr:    []string{ed.Fingerprint(), rsa.Fingerprint()},
		},
		{
			// One fingerprint for a key of each of two servers, given in
			// one use of the option and in two.
			name: "fingerprints_of_two_servers",
			hosts: map[string]standInHost{
				addressWeb1: {Keys: offered(ed, rsa)},
				addressWeb2: {Port: 2222, Keys: offered(second)},
			},
			in:            invocation{args: []string{"server", "trust", "--servers", "web", "--fingerprint", ed.Fingerprint() + "," + second.Fingerprint()}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, ed, "web1") + knownHostsLine(nameWeb2, second, "web2"),
			wantContacted: []string{addressWeb1, addressWeb2},
		},
		{
			// Case HST-030-4.
			name: "fingerprint_of_another_hash", hosts: one,
			in:         invocation{args: []string{"server", "trust", "--fingerprint", "MD5:16:27:ac:a5:76:28:2d:36:63:1b:56:4d:eb:df:a6:48"}, env: isolated()},
			wantClass:  exit.Usage,
			wantCode:   exit.UsageInvalidValue,
			wantNoFile: true,
		},
		{
			name: "fingerprint_with_padding", hosts: one,
			in:         invocation{args: []string{"server", "trust", "--fingerprint", ed.Fingerprint() + "="}, env: isolated()},
			wantClass:  exit.Usage,
			wantCode:   exit.UsageInvalidValue,
			wantNoFile: true,
		},
		{
			name: "fingerprint_with_accept_new", hosts: one,
			in:         invocation{args: []string{"server", "trust", "--accept-new", "--fingerprint", ed.Fingerprint()}, env: isolated()},
			wantClass:  exit.Usage,
			wantCode:   exit.UsageConflictingOptions,
			wantNoFile: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-031
func TestServerTrust_AcceptNew(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	keyA, keyB, keyC := hostKey(t, 1), hostKey(t, 2), rsaHostKey(t, 3)
	offersB := map[string]standInHost{addressWeb1: {Keys: offered(keyB)}}
	operator := "# keys of the operator\n" + knownHostsLine(addressWeb1, keyA, "")
	tests := []trustCase{
		{
			// Case HST-031-1: recorded with the fingerprints and the
			// warning, at every verbosity.
			name: "accept_new", hosts: map[string]standInHost{addressWeb1: {Keys: offered(keyA, keyC)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1") + knownHostsLine(addressWeb1, keyC, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, not verified\n"},
			wantStderr:    []string{"Warning: the host keys of the server web1 were recorded without verification: ssh-ed25519 " + keyA.Fingerprint() + "; ssh-rsa " + keyC.Fingerprint()},
		},
		{
			// Cases HST-004-3 and HST-011-6: two servers at one address
			// with different ports are enrolled together, each with the
			// values of its own entry and under its own lookup name.
			name: "two_servers_with_one_address", hosts: map[string]standInHost{addressWeb1: {Keys: offered(keyA)}},
			configuration: strings.Replace(
				strings.Replace(oneServerConfiguration, "services:", "  web2:\n    host: "+addressWeb1+"\n    user: deploy\n    port: 2222\nservices:", 1),
				"    port: 8080\n", "    port: 8080\n    servers: [web1]\n", 1),
			in:            invocation{args: []string{"server", "trust", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1") + knownHostsLine("["+addressWeb1+"]:2222", keyA, "web2"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, not verified\n", "web2: recorded, not verified\n"},
		},
		{
			// Case HST-031-2.
			name: "accept_new_and_another_key_in_the_project_file", hosts: offersB,
			recorded:      knownHostsLine(addressWeb1, keyA, "web1"),
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new"}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1"),
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"--replace"},
		},
		{
			// Case HST-031-3: the file of the operator is an active trust
			// source of the operator profile.
			name: "accept_new_and_another_key_in_the_file_of_the_operator", hosts: offersB, operator: operator,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new"}},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{keyA.Fingerprint(), keyB.Fingerprint(), ".ssh/known_hosts\", line 2", "--replace"},
		},
		{
			// Case HST-031-4: exactly the offered key that the file of
			// the operator holds, and the file is named.
			name: "accept_new_and_the_same_key_in_the_file_of_the_operator", operator: operator,
			hosts:         map[string]standInHost{addressWeb1: {Keys: offered(keyA, keyC)}},
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new"}},
			wantFile:      knownHostsLine(addressWeb1, keyA, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: recorded, held by another trust source\n"},
			wantStderr:    []string{".ssh/known_hosts\", line 2"},
		},
		{
			// Case HST-031-5: the file of the operator is no trust source
			// of the isolated profile.
			name: "accept_new_with_the_isolated_profile", hosts: offersB, operator: operator,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--accept-new", "--ssh-profile", "isolated"}},
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"Warning: the host keys of the server web1 were recorded without verification"},
		},
		{
			// The value of the variable is a trust source of both
			// profiles.
			name:  "accept_new_and_the_same_key_in_the_variable",
			hosts: map[string]standInHost{addressWeb1: {Keys: offered(keyA, keyC)}},
			in: invocation{
				args: []string{"server", "trust", "--servers", "web1", "--accept-new"},
				env:  map[string]string{"STARSHIFT_SSH_PROFILE": "isolated", "STARSHIFT_KNOWN_HOSTS": knownHostsLine("192.0.2.*", keyC, "")},
			},
			wantFile:      knownHostsLine(addressWeb1, keyC, "web1"),
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"the variable STARSHIFT_KNOWN_HOSTS, line 1"},
		},
		{
			// Case HST-031-6.
			name: "accept_new_with_replace", hosts: offersB,
			in:         invocation{args: []string{"server", "trust", "--accept-new", "--replace"}, env: isolated()},
			wantClass:  exit.Usage,
			wantCode:   exit.UsageConflictingOptions,
			wantNoFile: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-026
func TestServerTrust_ChangedKey(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	keyA, keyB, other := hostKey(t, 1), hostKey(t, 2), hostKey(t, 9)
	offersB := map[string]standInHost{addressWeb1: {Keys: offered(keyB)}}
	// The project file holds the old key, a line with a marker and the
	// line of another server.
	marked := "@cert-authority *.example.com " + other.Type() + " " + other.Encoded() + "\n"
	recorded := knownHostsLine(addressWeb1, keyA, "web1") + marked + knownHostsLine(addressTools, other, "tools")
	replaced := marked + knownHostsLine(addressTools, other, "tools") + knownHostsLine(addressWeb1, keyB, "web1")
	operator := knownHostsLine(addressWeb1, keyA, "")
	tests := []trustCase{
		{
			// Case HST-026-2.
			name: "changed_key_on_a_terminal_without_replace", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, env: isolated(), terminal: true, answers: "yes\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
			wantStderr: []string{
				"--replace", keyB.Fingerprint(),
				"the ssh-ed25519 key with the fingerprint " + keyA.Fingerprint() + " in the project file .starshift/known_hosts, line 1",
				"either the server was replaced or reinstalled, or the connection is intercepted",
			},
		},
		{
			// Without --replace nothing is recorded, whatever the other
			// options.
			name: "changed_key_and_its_fingerprint_without_replace", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--fingerprint", keyB.Fingerprint()}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
		},
		{
			// Case HST-026-3: the old lines of the server are removed;
			// lines with markers and lines of other servers stay.
			name: "changed_key_replaced_with_its_fingerprint", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace", "--fingerprint", keyB.Fingerprint()}, env: isolated()},
			wantFile:      replaced,
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{"web1: replaced, confirmed by a given fingerprint\n"},
			wantStderr:    []string{"Recorded keys:\n  ssh-ed25519  " + keyA.Fingerprint() + "  the project file .starshift/known_hosts, line 1\n", "Offered keys:\n  ssh-ed25519  " + keyB.Fingerprint() + "\n"},
		},
		{
			// Case HST-026-4.
			name: "changed_key_and_a_wrong_fingerprint_with_replace", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace", "--fingerprint", keyA.Fingerprint()}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.TrustFingerprintMismatch,
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
		},
		{
			// Case HST-026-5: the key is written to the project file, and
			// the file of the operator is not changed.
			name: "changed_key_in_the_file_of_the_operator_replaced", hosts: offersB, operator: operator,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace", "--fingerprint", keyB.Fingerprint()}},
			wantFile:      knownHostsLine(addressWeb1, keyB, "web1"),
			wantContacted: []string{addressWeb1},
		},
		{
			name: "changed_key_in_the_file_of_the_operator_without_replace", hosts: offersB, operator: operator,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1"}, terminal: true, answers: "yes\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"remove the stale key from every other trust source by hand"},
		},
		{
			name: "changed_key_replaced_on_a_terminal", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace"}, env: isolated(), terminal: true, answers: "yes\n"},
			wantFile:      replaced,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"Replace the recorded keys of web1 in .starshift/known_hosts with the offered keys? Type \"yes\" to confirm: "},
		},
		{
			name: "changed_key_and_replace_declined", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace"}, env: isolated(), terminal: true, answers: "no\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
		},
		{
			name: "changed_key_and_replace_without_a_terminal", hosts: offersB, recorded: recorded,
			in:            invocation{args: []string{"server", "trust", "--servers", "web1", "--replace"}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationRequired,
			wantFile:      recorded,
			wantContacted: []string{addressWeb1},
		},
		{
			// A key in the value of the variable that differs from the
			// offered key is a changed key as well.
			name: "changed_key_in_the_variable", hosts: offersB,
			in: invocation{
				args: []string{"server", "trust", "--servers", "web1", "--accept-new"},
				env:  map[string]string{"STARSHIFT_SSH_PROFILE": "isolated", "STARSHIFT_KNOWN_HOSTS": knownHostsLine(addressWeb1, keyA, "")},
			},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantNoFile:    true,
			wantContacted: []string{addressWeb1},
			wantStderr:    []string{"the variable STARSHIFT_KNOWN_HOSTS, line 1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}

	// The file of the operator is byte for byte as it was.
	t.Run("file_of_the_operator_is_not_written", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, offersB)
		file := s.write(s.home, ".ssh/known_hosts", operator)
		before, err := os.Stat(file)
		if err != nil {
			t.Fatalf("read the file of the operator: got error %v, want none", err)
		}
		got := s.run(invocation{args: []string{"server", "trust", "--servers", "web1", "--replace", "--fingerprint", keyB.Fingerprint()}})
		if got.class != exit.Success {
			t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		after, err := os.Stat(file)
		content, readErr := os.ReadFile(file) //nolint:gosec // The file lies in a temporary directory of the test.
		if err != nil || readErr != nil || string(content) != operator || !after.ModTime().Equal(before.ModTime()) {
			t.Errorf("file of the operator: got %q, changed at %v, want it as it was written at %v", content, after.ModTime(), before.ModTime())
		}
	})
}

// Spec: HST-006
// Spec: HST-029
// Spec: HST-042
// Spec: CLI-007
func TestServerTrust_SeveralServers(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	web1, web2, db1, tools := hostKey(t, 1), hostKey(t, 2), hostKey(t, 3), hostKey(t, 4)
	all := map[string]standInHost{
		addressWeb1:  {Keys: offered(web1)},
		addressWeb2:  {Port: 2222, Keys: offered(web2)},
		addressDB1:   {Keys: offered(db1)},
		addressTools: {Keys: offered(tools)},
	}
	everyLine := knownHostsLine(addressWeb1, web1, "web1") + knownHostsLine(nameWeb2, web2, "web2") +
		knownHostsLine(addressDB1, db1, "db1") + knownHostsLine(addressTools, tools, "tools")
	tests := []trustCase{
		{
			// Without --servers the command acts on the whole inventory,
			// in its order.
			name: "whole_inventory", hosts: all,
			in:            invocation{args: []string{"server", "trust", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      everyLine,
			wantContacted: []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantStdout:    []string{".starshift/known_hosts trusts 4 of 4 selected servers.\n"},
		},
		{
			// Case HST-006-1: a group.
			name: "group", hosts: all,
			in:            invocation{args: []string{"server", "trust", "--servers", "web", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, web1, "web1") + knownHostsLine(nameWeb2, web2, "web2"),
			wantContacted: []string{addressWeb1, addressWeb2},
		},
		{
			// Case HST-006-2: an exclusion.
			name: "all_without_one_server", hosts: all,
			in:            invocation{args: []string{"server", "trust", "--servers", "all,-db1", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, web1, "web1") + knownHostsLine(nameWeb2, web2, "web2") + knownHostsLine(addressTools, tools, "tools"),
			wantContacted: []string{addressWeb1, addressWeb2, addressTools},
		},
		{
			// Case HST-006-3: the servers that two groups share.
			name: "servers_of_two_groups",
			configuration: strings.NewReplacer(
				"    host: 192.0.2.11\n    user: deploy\n    groups: [web]\n", "    host: 192.0.2.11\n    user: deploy\n    groups: [web, eu]\n",
				"    port: 2222\n    groups: [web]\n", "    port: 2222\n    groups: [web, ap]\n",
				"    groups: [data]\n", "    groups: [data, eu]\n",
			).Replace(inventoryConfiguration),
			hosts:         all,
			in:            invocation{args: []string{"server", "trust", "--servers", "web+eu", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, web1, "web1"),
			wantContacted: []string{addressWeb1},
			wantStdout:    []string{".starshift/known_hosts trusts 1 of 1 selected server.\n"},
		},
		{
			// Cases HST-006-4 and HST-006-5: the option given twice, and
			// the order of the inventory whatever the order of the terms.
			name: "pattern_and_a_server_in_two_uses_of_the_option", hosts: all,
			in:            invocation{args: []string{"server", "trust", "--servers", "db1", "--servers", "web*", "--accept-new", "--quiet"}, env: isolated()},
			wantFile:      knownHostsLine(addressWeb1, web1, "web1") + knownHostsLine(nameWeb2, web2, "web2") + knownHostsLine(addressDB1, db1, "db1"),
			wantContacted: []string{addressWeb1, addressWeb2, addressDB1},
			wantStdout:    []string{"web1: recorded, not verified\n", ".starshift/known_hosts trusts 3 of 3 selected servers.\n"},
		},
		{
			// A failure on one server does not stop the others, every
			// server has one result, and the exit class is 4 when it
			// applies to any server. The questions follow the order of
			// the inventory: yes for web1, no for web2.
			name:     "different_outcomes_on_a_terminal",
			recorded: knownHostsLine(addressTools, tools, "tools"),
			hosts: map[string]standInHost{
				addressWeb1:  {Keys: offered(web1)},
				addressWeb2:  {Port: 2222, Keys: offered(web2)},
				addressDB1:   {Log: "ssh: Could not resolve hostname db1.example.com: Name or service not known\r\n"},
				addressTools: {Keys: offered(tools)},
			},
			in:            invocation{args: []string{"server", "trust"}, env: isolated(), terminal: true, answers: "yes\nno\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantFile:      knownHostsLine(addressTools, tools, "tools") + knownHostsLine(addressWeb1, web1, "web1"),
			wantContacted: []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantStdout: []string{
				"web1: recorded, confirmed by the typed answer\n", "web2: not trusted (confirmation.declined)\n",
				"db1: not trusted (ssh.name_unresolved)\n", "tools: trusted\n", ".starshift/known_hosts trusts 2 of 4 selected servers.\n",
			},
			wantStderr: []string{"(confirmation.declined)\n  Scope:     server web2\n", "(ssh.name_unresolved)\n  Scope:     server db1\n"},
		},
		{
			name:     "different_outcomes_and_json",
			recorded: knownHostsLine(addressTools, tools, "tools"),
			hosts: map[string]standInHost{
				addressWeb1:  {Keys: offered(web1)},
				addressWeb2:  {Port: 2222, Keys: offered(web2)},
				addressDB1:   {Log: "ssh: Could not resolve hostname db1.example.com: Name or service not known\r\n"},
				addressTools: {Keys: offered(tools)},
			},
			in:            invocation{args: []string{"server", "trust", "--fingerprint", web1.Fingerprint(), "--output", "json"}, env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.TrustFingerprintMismatch,
			wantFile:      knownHostsLine(addressTools, tools, "tools") + knownHostsLine(addressWeb1, web1, "web1"),
			wantContacted: []string{addressWeb1, addressWeb2, addressTools, addressDB1},
			wantStdout:    []string{`"schema": "server-trust/v1"`, `"exit_class": 4`, `"outcome": "refused"`, `"changed": true`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-007
// Spec: CLI-003
// Spec: CLI-007
func TestServerTrust_SelectionErrors(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	tests := []struct {
		name      string
		selection string
		wantCode  exit.Code
		want      []string
	}{
		// Case HST-007-1.
		{name: "selection_of_a_name_that_does_not_exist", selection: "wbe1", wantCode: exit.UsageUnknownTarget, want: []string{"wbe1", "web1", "web2", "db1", "tools", "web", "data"}},
		// Case HST-007-2.
		{name: "selection_with_an_exclusion_that_does_not_exist", selection: "all,-web3", wantCode: exit.UsageUnknownTarget, want: []string{"web3"}},
		// Case HST-007-3.
		{name: "selection_of_exclusions_only", selection: "-db1", wantCode: exit.UsageEmptySelection, want: []string{"all,-db1"}},
		// Case HST-007-4.
		{name: "selection_that_is_empty", selection: "web,-web", wantCode: exit.UsageEmptySelection},
		{name: "selection_with_an_empty_term", selection: "web,,db1", wantCode: exit.UsageInvalidValue, want: []string{"term 2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := trustCase{
				name:       tt.name,
				hosts:      map[string]standInHost{addressWeb1: {Keys: offered(hostKey(t, 1))}},
				in:         invocation{args: []string{"server", "trust", "--servers=" + tt.selection, "--accept-new"}, env: isolated()},
				wantClass:  exit.Usage,
				wantCode:   tt.wantCode,
				wantNoFile: true,
				wantStderr: append(tt.want, "Usage: starshift server trust "),
			}
			// No server is contacted: the case wants no start of the client.
			c.run(t, golden)
		})
	}

	// An invalid configuration ends the command with exit class 3 before
	// the names of the selection are checked.
	t.Run("invalid_configuration_before_the_selection", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": brokenConfiguration}, nil)
		got := s.run(invocation{args: []string{"server", "trust", "--servers", "wbe1"}, env: isolated()})
		if got.class != exit.InvalidConfiguration || codeOf(got.err) != string(exit.ConfigInvalid) || strings.Contains(got.stderr, "wbe1") {
			t.Errorf("run: got the exit class %d and %q, want 3 with the diagnostics of the configuration and nothing about the selection", got.class, got.stderr)
		}
		if starts := s.starts(); len(starts) != 0 {
			t.Errorf("starts of the client: got %d, want none", len(starts))
		}
	})
}

// Spec: HST-005
// Spec: HST-009
// Spec: HST-010
// Spec: HST-028
// Spec: HST-038
// Spec: HST-039
func TestServerTrust_BeforeAServerIsContacted(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	key := hostKey(t, 1)
	one := map[string]standInHost{addressWeb1: {Keys: offered(key)}}
	withoutUser := strings.Replace(oneServerConfiguration, "    user: deploy\n", "", 1)
	withJump := strings.Replace(oneServerConfiguration, "    user: deploy\n", "    user: deploy\n    jump: ops@bastion.example.com\n    identity: {secret: deploy_key}\n", 1)
	tests := []struct {
		name string
		trustCase
		// version is what the client reports, and noClient removes it.
		version  string
		noClient bool
	}{
		{
			// Case HST-009-1: an old client ends the command before a
			// connection is opened.
			name:    "client_that_is_too_old",
			version: "OpenSSH_8.4p1 Debian-5, OpenSSL 1.1.1n  15 Mar 2022\n",
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--accept-new"}, env: isolated()},
				wantClass: exit.Refused, wantCode: exit.SSHClientUnsupported, wantNoFile: true,
				wantStderr: []string{"version 8.4 was found, version 8.9 or later is needed"},
			},
		},
		{
			// Case HST-009-2.
			name:     "client_that_is_missing",
			noClient: true,
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--accept-new"}, env: isolated()},
				wantClass: exit.Refused, wantCode: exit.SSHClientMissing, wantNoFile: true,
				wantStderr: []string{"the program ssh was not found"},
			},
		},
		{
			// Case HST-010-4.
			name: "profile_of_the_variable_that_is_none",
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--accept-new"}, env: map[string]string{"STARSHIFT_SSH_PROFILE": "private"}},
				wantClass: exit.Usage, wantCode: exit.UsageInvalidEnvironmentVariable, wantNoFile: true,
				wantStderr: []string{"STARSHIFT_SSH_PROFILE", "operator or isolated"},
			},
		},
		{
			name: "profile_of_the_option_that_is_none",
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--ssh-profile", "private"}},
				wantClass: exit.Usage, wantCode: exit.UsageInvalidValue, wantNoFile: true,
			},
		},
		{
			// Case HST-005-1, for the first command that contacts servers:
			// the isolated profile needs the account.
			name: "isolated_profile_without_an_account",
			trustCase: trustCase{
				configuration: withoutUser,
				in:            invocation{args: []string{"server", "trust", "--accept-new"}, env: isolated()},
				wantClass:     exit.InvalidConfiguration, wantCode: exit.ConfigInvalid, wantNoFile: true,
				wantStderr: []string{"servers.web1.user", "server web1"},
			},
		},
		{
			// Case HST-028-3.
			name: "variable_with_a_line_that_is_no_known_hosts_line",
			trustCase: trustCase{
				in: invocation{args: []string{"server", "trust", "--accept-new"}, env: map[string]string{
					"STARSHIFT_SSH_PROFILE": "isolated",
					"STARSHIFT_KNOWN_HOSTS": knownHostsLine(addressWeb1, key, "") + "this is no line\n",
				}},
				wantClass: exit.Usage, wantCode: exit.UsageInvalidEnvironmentVariable, wantNoFile: true,
				wantStderr: []string{"STARSHIFT_KNOWN_HOSTS", "line 2"},
			},
		},
		{
			// Case HST-038-4.
			name: "connect_timeout_outside_its_range",
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--connect-timeout", "0s"}, env: isolated()},
				wantClass: exit.Usage, wantCode: exit.UsageInvalidValue, wantNoFile: true,
				wantStderr: []string{"1s to 5m"},
			},
		},
		{
			name: "connect_parallel_outside_its_range",
			trustCase: trustCase{
				in:        invocation{args: []string{"server", "trust", "--connect-parallel", "65"}, env: isolated()},
				wantClass: exit.Usage, wantCode: exit.UsageInvalidValue, wantNoFile: true,
				wantStderr: []string{"from 1 to 64"},
			},
		},
		{
			// The client would authenticate to the jump server with an
			// identity that this version does not resolve.
			name: "secret_identity_behind_a_jump_server",
			trustCase: trustCase{
				configuration: withJump + "secrets:\n  deploy_key: {environment: DEPLOY_KEY}\n",
				in:            invocation{args: []string{"server", "trust", "--accept-new"}, env: isolated()},
				wantClass:     exit.Refused, wantCode: exit.SSHIdentitySecretUnsupported, wantNoFile: true,
				wantStdout: []string{"web1, hop 1 of 2, bastion.example.com: not trusted (ssh.identity_secret_unsupported)\n"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := tt.trustCase
			c.name = tt.name
			if c.configuration == "" {
				c.configuration = oneServerConfiguration
			}
			c.hosts = one
			files := map[string]string{"starshift.yaml": c.configuration}
			s := newSite(t, files, c.hosts)
			if tt.version != "" {
				s.behave(standInBehaviour{Version: tt.version, Hosts: one})
			}
			if tt.noClient {
				s.withoutClient()
			}
			got := s.run(c.in)
			golden.check(t, c.name+".golden", s.transcript(c.in, got))
			if got.class != c.wantClass || codeOf(got.err) != string(c.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), c.wantClass, c.wantCode, got.stderr)
			}
			for _, want := range c.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			for _, want := range c.wantStdout {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("standard output:\n got %q\nwant it to contain %q", got.stdout, want)
				}
			}
			// No connection was opened, and nothing was recorded.
			if starts := s.starts(); len(starts) != 0 {
				t.Errorf("starts of the client that open a connection: got %d, want none", len(starts))
			}
			if _, exists := s.projectFile(); exists {
				t.Errorf("project file: got one, want nothing recorded")
			}
		})
	}
}

// Spec: HST-040
// Spec: HST-042
// Spec: CLI-009
func TestServerTrust_ServerThatIsNotReached(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	tests := []struct {
		name string
		host standInHost
		args []string
		// clock makes the waits pass on the clock, and limitHeld makes the
		// limit of --timeout pass when the stand-in hangs.
		clock        bool
		limitHeld    bool
		wantClass    exit.Class
		wantCode     exit.Code
		wantAttempts int
		wantStderr   []string
	}{
		{
			// A transient failure is tried again three times, and each
			// retry is stated with the server, the hop, the number of the
			// attempt and the reason.
			name:      "server_that_refuses_the_connection",
			host:      standInHost{Log: "ssh: connect to host 192.0.2.11 port 22: Connection refused\r\n"},
			wantClass: exit.Refused, wantCode: exit.SSHRefused, wantAttempts: 4,
			wantStderr: []string{
				"Server web1, hop web1: attempt 1 failed (ssh.refused: connection refused); it is made again.\n",
				"Server web1, hop web1: attempt 3 failed (ssh.refused: connection refused); it is made again.\n",
				"4 attempts were made",
			},
		},
		{
			name:      "server_whose_name_does_not_exist",
			host:      standInHost{Log: "ssh: Could not resolve hostname 192.0.2.11: Name or service not known\r\n"},
			wantClass: exit.Refused, wantCode: exit.SSHNameUnresolved, wantAttempts: 1,
		},
		{
			// Case HST-038-2, as far as a stand-in shows it: the limit
			// of the option is named.
			name:      "server_that_does_not_answer",
			host:      standInHost{Log: "ssh: connect to host 192.0.2.11 port 22: Connection timed out\r\n"},
			args:      []string{"--connect-timeout", "3s"},
			wantClass: exit.Refused, wantCode: exit.SSHTimeout, wantAttempts: 4,
			wantStderr: []string{"connection timed out after 3s, the time limit of --connect-timeout"},
		},
		{
			// The limit of --timeout ends the invocation, and the error
			// names the option and its value.
			name:      "limit_of_the_invocation",
			host:      standInHost{Hang: true},
			args:      []string{"--timeout", "1s"},
			clock:     true,
			limitHeld: true,
			wantClass: exit.Failed, wantCode: exit.TimeoutInvocation, wantAttempts: 1,
			wantStderr: []string{"--timeout 1s"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: tt.host})
			in := invocation{args: append([]string{"server", "trust", "--accept-new"}, tt.args...), env: isolated(), clock: tt.clock, limitHeld: tt.limitHeld}
			got := s.run(in)
			golden.check(t, tt.name+".golden", s.transcript(in, got))
			if got.class != tt.wantClass || codeOf(got.err) != string(tt.wantCode) {
				t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), tt.wantClass, tt.wantCode, got.stderr)
			}
			if starts := s.starts(); len(starts) != tt.wantAttempts {
				t.Errorf("starts of the client that open a connection: got %d, want %d", len(starts), tt.wantAttempts)
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			if _, exists := s.projectFile(); exists {
				t.Errorf("project file: got one, want nothing recorded")
			}
		})
	}
}

// Spec: HST-010
// Spec: CLI-011
// Spec: CLI-021
func TestServerTrust_Verbosity(t *testing.T) {
	key := hostKey(t, 1)
	hosts := map[string]standInHost{addressWeb1: {Keys: offered(key)}}
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want []string
		not  []string
	}{
		{
			name: "normal",
			want: []string{"Reading the host keys of 1 server of the environment default: web1.\n"},
			not:  []string{"SSH profile"},
		},
		{
			name: "quiet", args: []string{"--quiet"},
			not: []string{"Reading the host keys", "SSH profile"},
		},
		{
			name: "verbose_names_the_default_profile", args: []string{"--verbose"},
			want: []string{"SSH profile: operator.\n"},
			not:  []string{"STARSHIFT_SSH_PROFILE"},
		},
		{
			name: "verbose_names_the_variable_of_the_profile", args: []string{"--verbose"}, env: isolated(),
			want: []string{"The SSH profile, isolated, is set by the environment variable STARSHIFT_SSH_PROFILE.\n", "SSH profile: isolated.\n"},
		},
		{
			name: "option_takes_precedence_over_the_variable", args: []string{"--verbose", "--ssh-profile", "operator"}, env: isolated(),
			want: []string{"SSH profile: operator.\n"},
			not:  []string{"STARSHIFT_SSH_PROFILE"},
		},
	}
	var results []string
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
			got := s.run(invocation{args: append([]string{"server", "trust", "--fingerprint", key.Fingerprint()}, tt.args...), env: tt.env})
			if got.class != exit.Success {
				t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
			}
			for _, want := range tt.want {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error:\n got %q\nwant it to contain %q", got.stderr, want)
				}
			}
			for _, not := range tt.not {
				if strings.Contains(got.stderr, not) {
					t.Errorf("standard error:\n got %q\nwant it without %q", got.stderr, not)
				}
			}
			results = append(results, got.stdout)
		})
	}
	// Verbosity changes neither the result nor the exit class.
	for _, result := range results {
		if result != results[0] {
			t.Errorf("results at the levels of verbosity: got %q, want the same result at each", results)
		}
	}
}

// Spec: HST-011
// Spec: HST-012
// Spec: HST-013
// Spec: SEC-016
func TestServerTrust_StartsOfTheClient(t *testing.T) {
	key := hostKey(t, 1)
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Keys: offered(key)}})
	got := s.run(invocation{
		args: []string{"server", "trust", "--accept-new", "--connect-timeout", "7s"},
		env: map[string]string{
			"STARSHIFT_SSH_PROFILE": "isolated",
			"SSH_AUTH_SOCK":         "/run/user/1000/agent.sock",
			"API_TOKEN":             "s3cret",
			"LANG":                  "de_DE.UTF-8",
			"TERM":                  "xterm-256color",
		},
	})
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
	starts := s.starts()
	if len(starts) != 3 {
		t.Fatalf("starts of the client: got %d, want 3, one for each group of key types", len(starts))
	}
	for _, start := range starts {
		// The environment of the client holds the four variables and no
		// other: no agent, no terminal and no variable of the invocation.
		if want := []string{"PATH=" + s.client, "HOME=" + s.home, "USER=operator", "LOGNAME=operator"}; !slices.Equal(start.Env, want) {
			t.Errorf("environment of the client: got %q, want %q", start.Env, want)
		}
		// The generated file lies in the runtime directory of the
		// invocation, which is the working directory of the client.
		if file := start.Args[1]; start.Args[0] != "-F" || file != filepath.Join(start.Dir, "ssh_config.web1") || !below(t, start.Dir, filepath.Join(s.runtime, "starshift")) {
			t.Errorf("start of the client: got %q in %s, want -F with the generated file of the server in the runtime directory below %s", start.Args[:2], start.Dir, s.runtime)
		}
		for _, option := range []string{"StrictHostKeyChecking=yes", "UpdateHostKeys=no", "BatchMode=yes", "UserKnownHostsFile=none", "GlobalKnownHostsFile=none", "IdentityAgent=none"} {
			if !slices.Contains(start.Args, option) {
				t.Errorf("arguments of the client: got %q, want the option %s", start.Args, option)
			}
		}
		if n, separator := len(start.Args), slices.Index(start.Args, "--"); separator != n-2 || start.Args[n-1] != addressWeb1 {
			t.Errorf("arguments of the client: got %q, want -- once, before the address", start.Args)
		}
	}
	// The runtime directory is removed when the invocation ends.
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the invocation: got %q, want no runtime directory", left)
	}
}

// holdTrustLock takes the lock of the project file of a site, as another
// invocation that records trust holds it, and returns the function that
// gives it up.
func holdTrustLock(t *testing.T, s *site) func() {
	t.Helper()
	file := s.write(s.project, ".starshift/trust.lock", "")
	lock, err := os.Open(file) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		t.Fatalf("open the lock file: got error %v, want none", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("take the lock of the project file: got error %v, want none", err)
	}
	return func() {
		if err := lock.Close(); err != nil {
			t.Errorf("give up the lock of the project file: got error %v, want none", err)
		}
	}
}

// Spec: HST-023
func TestServerTrust_ProjectFile(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	key := hostKey(t, 1)
	hosts := map[string]standInHost{addressWeb1: {Keys: offered(key)}}
	in := invocation{args: []string{"server", "trust", "--accept-new", "--quiet"}, env: isolated()}

	t.Run("created_with_its_folder_and_its_lock_file", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		if got := s.run(in); got.class != exit.Success {
			t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		entries, err := os.ReadDir(filepath.Join(s.project, ".starshift"))
		if err != nil {
			t.Fatalf("read the folder of the project: got error %v, want the folder", err)
		}
		var names []string
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil {
				t.Fatalf("read %s: got error %v, want none", entry.Name(), err)
			}
			names = append(names, entry.Name())
			if entry.Name() == "trust.lock" && info.Size() != 0 {
				t.Errorf("lock file: got %d bytes, want it empty", info.Size())
			}
		}
		if want := []string{"known_hosts", "trust.lock"}; !slices.Equal(names, want) {
			t.Errorf("folder .starshift: got %q, want %q", names, want)
		}
		// A second run changes nothing: the server is trusted.
		before, _ := s.projectFile()
		if got := s.run(in); got.class != exit.Success || !strings.Contains(got.stdout, "web1: trusted\n") {
			t.Errorf("second run: got the exit class %d and %q, want 0 and the server as trusted", got.class, got.stdout)
		}
		if after, _ := s.projectFile(); after != before {
			t.Errorf("project file after the second run: got %q, want it unchanged, %q", after, before)
		}
	})

	t.Run("lock_that_another_invocation_holds", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		defer holdTrustLock(t, s)()
		// The waits of the invocation return at once, so the 30s for the
		// lock pass without a wait on the clock.
		got := s.run(in)
		golden.check(t, "lock_that_another_invocation_holds.golden", s.transcript(in, got))
		if got.class != exit.Refused || codeOf(got.err) != string(exit.TrustLock) || !strings.Contains(got.stderr, "30s") {
			t.Errorf("run: got the exit class %d and %q, want 4 with the code trust.lock and the wait of 30s", got.class, got.stderr)
		}
		if _, exists := s.projectFile(); exists {
			t.Errorf("project file: got one, want nothing recorded")
		}
	})

	t.Run("project_file_that_is_a_folder", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration, ".starshift/known_hosts/keep": ""}, hosts)
		got := s.run(in)
		golden.check(t, "project_file_that_is_a_folder.golden", transcript(s.project, in.args, got))
		if got.class != exit.Refused || codeOf(got.err) != string(exit.TrustFile) {
			t.Errorf("run: got the exit class %d and the code %q, want 4 and trust.file", got.class, codeOf(got.err))
		}
		if starts := s.starts(); len(starts) != 0 {
			t.Errorf("starts of the client that open a connection: got %d, want none", len(starts))
		}
	})

	t.Run("runtime_folder_that_is_not_private", func(t *testing.T) {
		s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
		folder := filepath.Join(s.runtime, "starshift")
		if err := os.Mkdir(folder, 0o755); err != nil { //nolint:gosec // The folder grants access to others on purpose.
			t.Fatalf("create the folder: got error %v, want none", err)
		}
		if err := os.Chmod(folder, 0o755); err != nil { //nolint:gosec // The folder grants access to others on purpose.
			t.Fatalf("set the mode of the folder: got error %v, want none", err)
		}
		got := s.run(in)
		if got.class != exit.Refused || codeOf(got.err) != string(exit.RuntimeDirectory) {
			t.Errorf("run: got the exit class %d and the code %q, want 4 and runtime.directory\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		if starts := s.starts(); len(starts) != 0 {
			t.Errorf("starts of the client that open a connection: got %d, want none", len(starts))
		}
	})
}

// manyServers returns a valid configuration with the given number of
// servers, the stand-in servers that offer one key each, and the lines
// that record these keys, in the order of the inventory.
func manyServers(t *testing.T, count int) (configuration string, hosts map[string]standInHost, lines []string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\nservers:\n")
	hosts = map[string]standInHost{}
	for i := 1; i <= count; i++ {
		name, address := "web"+strconv.Itoa(i), "192.0.2."+strconv.Itoa(i)
		b.WriteString("  " + name + ":\n    host: " + address + "\n    user: deploy\n")
		key := hostKey(t, byte(i))
		hosts[address] = standInHost{Keys: offered(key)}
		lines = append(lines, knownHostsLine(address, key, name))
	}
	b.WriteString("services:\n  web:\n    port: 8080\n    servers: [web1]\n")
	return b.String(), hosts, lines
}

// Spec: HST-023
// Spec: HST-039
// Spec: HST-042
func TestServerTrust_ConcurrentWriters(t *testing.T) {
	// Case HST-023-5: one invocation for 20 new servers, which are
	// processed at the same time. The project file holds the keys of all
	// and every line that it held before.
	t.Run("one_invocation_for_many_servers", func(t *testing.T) {
		configuration, hosts, lines := manyServers(t, 20)
		before := "# Host keys of the project.\n" + knownHostsLine("other.example.com", hostKey(t, 99), "other")
		s := newSite(t, map[string]string{"starshift.yaml": configuration, ".starshift/known_hosts": before}, hosts)
		got := s.run(invocation{args: []string{"server", "trust", "--accept-new", "--quiet", "--connect-parallel", "64"}, env: isolated()})
		if got.class != exit.Success {
			t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		if content, _ := s.projectFile(); content != before+strings.Join(lines, "") {
			t.Errorf("project file: got %q, want the lines that it held and one for each of the 20 servers, in the order of the inventory", content)
		}
		if contacted := s.contacted(); len(contacted) != 20 {
			t.Errorf("servers contacted: got %d, want 20", len(contacted))
		}
	})

	// Case HST-023-4: two invocations that are started at the same moment
	// in one project, each for one new server. The engine identities of
	// the case wait for the command that reads them.
	t.Run("two_invocations_in_one_project", func(t *testing.T) {
		web1, web2 := hostKey(t, 1), hostKey(t, 2)
		s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, map[string]standInHost{
			addressWeb1: {Keys: offered(web1)},
			addressWeb2: {Port: 2222, Keys: offered(web2)},
		})
		servers := []string{"web1", "web2"}
		results := make([]result, len(servers))
		var group sync.WaitGroup
		for i, server := range servers {
			group.Go(func() {
				// The waits pass on the clock: an invocation that finds the
				// lock held tries again until the other has written.
				results[i] = s.runTo(invocation{args: []string{"server", "trust", "--servers", server, "--accept-new", "--quiet"}, env: isolated(), clock: true}, &bytes.Buffer{})
			})
		}
		group.Wait()
		for i, got := range results {
			if got.class != exit.Success {
				t.Errorf("invocation for %s: got the exit class %d, want 0\nstandard error: %s", servers[i], got.class, got.stderr)
			}
		}
		content, _ := s.projectFile()
		lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
		slices.Sort(lines)
		want := []string{strings.TrimSuffix(knownHostsLine(addressWeb1, web1, "web1"), "\n"), strings.TrimSuffix(knownHostsLine(nameWeb2, web2, "web2"), "\n")}
		slices.Sort(want)
		if !slices.Equal(lines, want) {
			t.Errorf("project file: got %q, want the keys of both servers, %q", lines, want)
		}
	})
}

// Spec: HST-029
// Spec: CLI-002
func TestServerTrust_Help(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	for name, args := range map[string][]string{
		"help":                   {"server", "trust", "--help"},
		"help_of_the_subcommand": {"server", "--help"},
	} {
		t.Run(name, func(t *testing.T) {
			got := run(t, nil, args...)
			golden.check(t, name+".golden", got.stdout)
			if got.class != exit.Success || got.stderr != "" {
				t.Errorf("run: got the exit class %d and %q on standard error, want 0 and nothing", got.class, got.stderr)
			}
		})
	}
	help := run(t, nil, "server", "trust", "--help").stdout
	for _, want := range []string{
		"starshift server trust [--servers <selection>] [--fingerprint <fingerprint>]... [--accept-new] [--replace]",
		"The command changes no server",
		"compare them with values obtained\nthrough a trusted channel",
		"--servers <selection>", "Default: the whole inventory.",
		"--fingerprint <fingerprint>", "--accept-new", "--replace", "counts only when typed on the command line",
		"--ssh-profile <operator|isolated>", "--connect-timeout <duration>", "--connect-parallel <number>", "--timeout <duration>",
		"\n  0    ", "\n  2    ", "\n  3    ", "\n  4    ",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help of server trust:\n got %q\nwant it to contain %q", help, want)
		}
	}
	// A fingerprint of an example is one that the option accepts.
	for _, example := range commandNamedOrFail(t, commandServerTrust).examples {
		if _, value, found := strings.Cut(example, "--fingerprint "); found {
			value, _, _ = strings.Cut(value, " ")
			if _, valid := transport.ParseFingerprint(value); !valid {
				t.Errorf("example %q: got the fingerprint %q, want one that --fingerprint accepts", example, value)
			}
		}
	}
	// No text of the command recommends recording keys without a
	// comparison of fingerprints.
	if strings.Contains(help, "ssh-keyscan") {
		t.Errorf("help of server trust: got %q, want no program that reads keys over the network", help)
	}
	if overview := run(t, nil, "--help").stdout; !strings.Contains(overview, "Servers and ingress:\n  server check     Check whether servers are ready for deployments\n  server setup     Show or run the steps that prepare servers\n  server trust     Record the host keys of servers\n") {
		t.Errorf("overview:\n got %q\nwant the command server trust in the group of the servers", overview)
	}
}

// Spec: HST-022
func TestServerTrust_NoOptionAcceptsAKeyWithoutItsOwnAct(t *testing.T) {
	// A server that no trust source knows, on a terminal, with every
	// option of the command line that does not grant trust: nothing is
	// recorded unless the answer is yes.
	key := hostKey(t, 1)
	hosts := map[string]standInHost{addressWeb1: {Keys: offered(key)}}
	for _, opt := range commandNamedOrFail(t, commandServerTrust).allOptions() {
		if slices.Contains([]string{optionFingerprint, optionAcceptNew, optionHelp, optionQuiet}, opt.name) {
			continue
		}
		t.Run(opt.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, hosts)
			args := append([]string{"server", "trust"}, use(opt)...)
			if opt.name == optionEnvironment {
				args = []string{"server", "trust", "--environment", "default"}
			}
			if opt.name == optionServers {
				args = []string{"server", "trust", "--servers", "web1"}
			}
			got := s.run(invocation{args: args, env: isolated(), terminal: true, answers: "\n"})
			if got.class != exit.Refused || codeOf(got.err) != string(exit.ConfirmationDeclined) {
				t.Errorf("run with --%s: got the exit class %d and the code %q, want 4 and confirmation.declined\nstandard error: %s", opt.name, got.class, codeOf(got.err), got.stderr)
			}
			if _, exists := s.projectFile(); exists {
				t.Errorf("project file after a run with --%s: got one, want nothing recorded", opt.name)
			}
		})
	}
}

// commandNamedOrFail returns the command with the name.
func commandNamedOrFail(t *testing.T, name string) command {
	t.Helper()
	cmd, found := commandNamed(commands(), name)
	if !found {
		t.Fatalf("command %s: got none of that name, want the command", name)
	}
	return cmd
}

// recordedKeys returns the keys that a project file records under a
// lookup name.
func recordedKeys(t *testing.T, s *site, name string) []transport.HostKey {
	t.Helper()
	project, err := transport.NewProjectTrust(s.project)
	if err != nil {
		t.Fatalf("NewProjectTrust: got error %v, want none", err)
	}
	records, err := project.Records()
	if err != nil {
		t.Fatalf("Records: got error %v, want none", err)
	}
	var keys []transport.HostKey
	for _, record := range records {
		if record.Name == name {
			keys = append(keys, record.Key)
		}
	}
	return keys
}

// Spec: HST-029
// Spec: CLI-023
func TestServerTrust_Document(t *testing.T) {
	ed, rsa := hostKey(t, 1), rsaHostKey(t, 1)
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Keys: offered(ed, rsa)}})
	got := s.run(invocation{args: []string{"server", "trust", "--fingerprint", ed.Fingerprint(), "--output", "json"}, env: isolated()})
	if got.class != exit.Success {
		t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
	doc := decode(t, got.stdout)
	for member, want := range map[string]any{
		"schema": "server-trust/v1", "command": "server trust", "project": "myapp", "environment": "default",
		"outcome": "succeeded", "exit_class": float64(0), "ssh_profile": "isolated", "known_hosts_file": ".starshift/known_hosts", "changed": true,
	} {
		if doc[member] != want {
			t.Errorf("member %s: got %v, want %v", member, doc[member], want)
		}
	}
	want := `[{"engine_identity_deferred":true,"hops":[{"change":"recorded","confirmed_by":"fingerprint","host":"192.0.2.11","known":[],"lookup_name":"192.0.2.11",` +
		`"offered":[{"fingerprint":"` + ed.Fingerprint() + `","type":"ssh-ed25519"},{"fingerprint":"` + rsa.Fingerprint() + `","type":"ssh-rsa"}],` +
		`"recorded":[{"fingerprint":"` + ed.Fingerprint() + `","type":"ssh-ed25519"}],"trusted":true}],"name":"web1","outcome":"succeeded","trusted":true}]`
	if servers := mustJSON(t, doc["servers"]); servers != want {
		t.Errorf("member servers:\n got %s\nwant %s", servers, want)
	}
	if keys := recordedKeys(t, s, addressWeb1); !slices.Equal(keys, []transport.HostKey{ed}) {
		t.Errorf("keys in the project file: got %v, want the one key with the given fingerprint", keys)
	}
}

// trustDocuments runs server trust in the ways that are known to write
// its document without an error: for a server that is enrolled, for one
// that is trusted already, on streams that are terminals, and for a key
// that takes the place of another.
func trustDocuments(t *testing.T) []written {
	t.Helper()
	ed, rsa := hostKey(t, 1), rsaHostKey(t, 1)
	s := newSite(t, map[string]string{"starshift.yaml": inventoryConfiguration}, map[string]standInHost{
		addressWeb1:  {Keys: offered(ed, rsa)},
		addressWeb2:  {Port: 2222, Keys: offered(hostKey(t, 2))},
		addressTools: {Keys: offered(hostKey(t, 4))},
	})
	variable := map[string]string{"STARSHIFT_SSH_PROFILE": "isolated", "STARSHIFT_KNOWN_HOSTS": knownHostsLine(addressTools, rsa, "")}
	var all []written
	for _, in := range []invocation{
		{args: []string{"server", "trust", "--servers", "web1", "--fingerprint", ed.Fingerprint(), "--output", "json"}, env: isolated()},
		{args: []string{"server", "trust", "--servers", "web1", "--output", "json", "-vv"}, env: isolated()},
		{args: []string{"server", "trust", "--servers", "web", "--output", "json"}, env: isolated(), terminal: true, answers: "yes\n"},
		{args: []string{"server", "trust", "--servers", "tools", "--replace", "--output=json"}, env: variable, terminal: true, answers: "yes\n"},
	} {
		all = append(all, written{name: "starshift_" + strings.Join(in.args, "_"), got: s.run(in)})
	}
	return all
}

// Spec: HST-011
// Spec: SEC-026
func TestServerTrust_RuntimeDirectory(t *testing.T) {
	key := hostKey(t, 1)
	s := newSite(t, map[string]string{"starshift.yaml": oneServerConfiguration}, map[string]standInHost{addressWeb1: {Keys: offered(key)}})
	// A runtime directory that an invocation left when it was killed: no
	// process holds its lock.
	stale := filepath.Join(s.runtime, "starshift", "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatalf("create the directory of the killed invocation: got error %v, want none", err)
	}
	if err := os.WriteFile(filepath.Join(stale, "ssh_config"), []byte("# left behind\n"), 0o600); err != nil {
		t.Fatalf("write a file of the killed invocation: got error %v, want none", err)
	}

	// A static command leaves the directory in place.
	if got := s.run(invocation{args: []string{"version", "--short"}}); got.class != exit.Success {
		t.Fatalf("version: got the exit class %d, want 0", got.class)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("directory of the killed invocation after a static command: got error %v, want it in place", err)
	}

	// A command that contacts servers removes it, and its own directory
	// with it: the folder is private and empty afterwards.
	got := s.run(invocation{args: []string{"server", "trust", "--accept-new", "--quiet"}, env: isolated()})
	if got.class != exit.Success {
		t.Fatalf("server trust: got the exit class %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the command: got %q, want neither the directory of the killed invocation nor one of this invocation", left)
	}
	info, err := os.Stat(filepath.Join(s.runtime, "starshift"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("folder of the runtime directories: got %v and error %v, want it with the mode 0700", info, err)
	}
	// The directory of the invocation held the generated file while the
	// client ran: every start of the client names a file below the folder.
	for _, start := range s.starts() {
		if !strings.HasPrefix(start.Args[1], filepath.Join(s.runtime, "starshift")+string(filepath.Separator)) {
			t.Errorf("generated file of a start of the client: got %s, want a file below the folder of the runtime directories", start.Args[1])
		}
	}
}
