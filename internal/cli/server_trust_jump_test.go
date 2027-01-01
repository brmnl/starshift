package cli

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

const (
	// addressBastion is the address of the jump server of the tests, and
	// addressRelay that of a second one behind it.
	addressBastion = "bastion.example.com"
	addressRelay   = "10.0.0.5"
	// The names under which the host keys of the hops behind the first one
	// are looked up (HST-024).
	routeWeb1  = "bastion.example.com_22__192.0.2.11_22"
	routeRelay = "bastion.example.com_22__10.0.0.5_2200"
	routeLong  = "bastion.example.com_22__10.0.0.5_2200__192.0.2.11_22"
)

// behind returns oneServerConfiguration with its server reached through the
// jump servers.
func behind(jump string) string {
	return strings.ReplaceAll(oneServerConfiguration, "    user: deploy\n", "    user: deploy\n    jump: "+jump+"\n")
}

// Spec: HST-015
// Spec: HST-024
// Spec: HST-029
// Spec: HST-030
// Spec: HST-031
func TestServerTrust_BehindJumpServers(t *testing.T) {
	golden := goldenFolder(t, "server-trust")
	bastion, relay, server, other := hostKey(t, 3), hostKey(t, 5), hostKey(t, 1), hostKey(t, 9)
	one := behind("ops@bastion.example.com")
	two := behind("[ops@bastion.example.com, \"ops@10.0.0.5:2200\"]")
	shared := strings.Replace(one, "services:\n", "  web2:\n    host: 192.0.2.12\n    user: deploy\n    jump: ops@bastion.example.com\nservices:\n", 1) + "    servers: [web1, web2]\n"
	hosts := map[string]standInHost{addressBastion: {Keys: offered(bastion)}, addressWeb1: {Keys: offered(server)}}
	bastionLine, serverLine := knownHostsLine(addressBastion, bastion, "web1"), knownHostsLine(routeWeb1, server, "web1")
	trust := func(options ...string) []string { return append([]string{"server", "trust"}, options...) }
	tests := []trustCase{
		{
			// Case HST-029-4: the server is asked about only after the
			// keys of its jump server were recorded.
			name: "jump_terminal_and_the_answers_yes", configuration: one, hosts: hosts,
			in:            invocation{args: trust(), env: isolated(), terminal: true, answers: "yes\nyes\n"},
			wantFile:      bastionLine + serverLine,
			wantContacted: []string{addressWeb1, addressBastion},
			wantStderr: []string{
				"Jump server bastion.example.com of the server web1, hop 1 of 2, at bastion.example.com port 22 offers these host keys:",
				"Server web1, hop 2 of 2, at 192.0.2.11 port 22, looked up under " + routeWeb1 + ", offers these host keys:",
			},
		},
		{
			name: "jump_terminal_and_the_server_declined", configuration: one, hosts: hosts,
			in:            invocation{args: trust(), env: isolated(), terminal: true, answers: "yes\nno\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantFile:      bastionLine,
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			// A hop behind one that is not trusted is not reached.
			name: "jump_terminal_and_the_jump_server_declined", configuration: one, hosts: hosts,
			in:            invocation{args: trust(), env: isolated(), terminal: true, answers: "no\n"},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationDeclined,
			wantNoFile:    true,
			wantContacted: []string{addressBastion},
			wantStdout:    []string{"web1, hop 2 of 2, 192.0.2.11: not reached, because a hop before it is not trusted\n"},
		},
		{
			name: "jump_no_terminal", configuration: one, hosts: hosts,
			in:            invocation{args: trust(), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationRequired,
			wantNoFile:    true,
			wantContacted: []string{addressBastion},
			wantStderr:    []string{bastion.Fingerprint()},
		},
		{
			// Case HST-030-3: one fingerprint for a key of each hop.
			name: "jump_fingerprints_of_both_hops", configuration: one, hosts: hosts,
			in:            invocation{args: trust("--fingerprint", bastion.Fingerprint(), "--fingerprint", server.Fingerprint()), env: isolated()},
			wantFile:      bastionLine + serverLine,
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			name: "jump_fingerprint_of_the_server_only", configuration: one, hosts: hosts,
			in:            invocation{args: trust("--fingerprint", server.Fingerprint()), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.TrustFingerprintMismatch,
			wantNoFile:    true,
			wantContacted: []string{addressBastion},
		},
		{
			name: "jump_accept_new", configuration: two,
			hosts: map[string]standInHost{
				addressBastion: {Keys: offered(bastion)},
				addressRelay:   {Keys: offered(relay)},
				addressWeb1:    {Keys: offered(server)},
			},
			in: invocation{args: trust("--accept-new"), env: isolated()},
			wantFile: knownHostsLine(addressBastion, bastion, "web1") + knownHostsLine(routeRelay, relay, "web1") +
				knownHostsLine(routeLong, server, "web1"),
			wantContacted: []string{addressRelay, addressWeb1, addressBastion},
		},
		{
			name: "jump_trusted", configuration: one, hosts: hosts,
			recorded:      bastionLine + serverLine,
			in:            invocation{args: trust(), env: isolated()},
			wantFile:      bastionLine + serverLine,
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			// The key that the project file holds for the address of the
			// server, as it is reached directly, is no key of the hop.
			name: "jump_key_recorded_for_the_direct_address", configuration: one, hosts: hosts,
			recorded:      bastionLine + knownHostsLine(addressWeb1, server, "web1"),
			in:            invocation{args: trust(), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.ConfirmationRequired,
			wantFile:      bastionLine + knownHostsLine(addressWeb1, server, "web1"),
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			name: "jump_changed_key_of_the_jump_server", configuration: one, hosts: hosts,
			recorded:      knownHostsLine(addressBastion, other, "web1") + serverLine,
			in:            invocation{args: trust("--accept-new"), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantFile:      knownHostsLine(addressBastion, other, "web1") + serverLine,
			wantContacted: []string{addressBastion},
		},
		{
			name: "jump_changed_key_of_the_server", configuration: one, hosts: hosts,
			recorded:      bastionLine + knownHostsLine(routeWeb1, other, "web1"),
			in:            invocation{args: trust("--accept-new"), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHHostKeyChanged,
			wantFile:      bastionLine + knownHostsLine(routeWeb1, other, "web1"),
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			name: "jump_server_behind_it_not_reached", configuration: one,
			hosts:         map[string]standInHost{addressBastion: {Keys: offered(bastion)}},
			in:            invocation{args: trust("--accept-new"), env: isolated()},
			wantClass:     exit.Refused,
			wantCode:      exit.SSHRefused,
			wantFile:      bastionLine,
			wantContacted: []string{addressWeb1, addressBastion},
		},
		{
			// One jump server of two servers is asked about once.
			name: "jump_shared_by_two_servers", configuration: shared,
			hosts: map[string]standInHost{
				addressBastion: {Keys: offered(bastion)},
				addressWeb1:    {Keys: offered(server)},
				addressWeb2:    {Keys: offered(relay)},
			},
			in:            invocation{args: trust(), env: isolated(), terminal: true, answers: "yes\nyes\nyes\n"},
			wantFile:      bastionLine + serverLine + knownHostsLine("bastion.example.com_22__192.0.2.12_22", relay, "web2"),
			wantContacted: []string{addressWeb1, addressWeb2, addressBastion},
		},
		{
			name: "jump_document", configuration: one, hosts: hosts,
			in:            invocation{args: trust("--accept-new", "--output", "json"), env: isolated()},
			wantFile:      bastionLine + serverLine,
			wantContacted: []string{addressWeb1, addressBastion},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, golden) })
	}
}

// Spec: HST-029
//
// The client that fetches the key of the first hop is given no agent. The
// client for a later hop passes the agent on to the processes of the jump
// servers, where the client authenticates, and does not use it itself. No
// trust source is given for the hop whose key is fetched.
func TestServerTrust_StartsOfTheClientBehindAJumpServer(t *testing.T) {
	bastion, server := hostKey(t, 3), hostKey(t, 1)
	for _, withFile := range []bool{false, true} {
		s := newSite(t, map[string]string{"starshift.yaml": behind("ops@bastion.example.com")}, map[string]standInHost{addressBastion: {Keys: offered(bastion)}, addressWeb1: {Keys: offered(server)}})
		if withFile {
			key := s.write(s.home, "deploy_key", "a key that the stand-in does not read\n")
			s.write(s.project, "starshift.yaml", strings.Replace(behind("ops@bastion.example.com"), "    user: deploy\n", "    user: deploy\n    identity: {file: "+strconv.Quote(key)+"}\n", 1))
		}
		got := s.run(invocation{args: []string{"server", "trust", "--accept-new"}, env: map[string]string{"STARSHIFT_SSH_PROFILE": "isolated", "SSH_AUTH_SOCK": "/run/user/1000/agent"}})
		if got.class != exit.Success {
			t.Fatalf("exit class: got %d, want 0\nstandard error: %s", got.class, got.stderr)
		}
		starts := s.starts()
		if len(starts) != 6 {
			t.Fatalf("starts of the client: got %d, want 6, one for each hop and group of key types", len(starts))
		}
		for _, start := range starts {
			later := start.Args[len(start.Args)-1] == addressWeb1
			agent := slices.Contains(start.Env, "SSH_AUTH_SOCK=/run/user/1000/agent")
			if want := later && !withFile; agent != want {
				t.Errorf("identity file %t, start for %s: got the agent %t, want %t", withFile, start.Args[len(start.Args)-1], agent, want)
			}
			for _, option := range []string{"StrictHostKeyChecking=yes", "UserKnownHostsFile=none", "GlobalKnownHostsFile=none", "IdentityAgent=none"} {
				if !slices.Contains(start.Args, option) {
					t.Errorf("arguments of the client: got %q, want the option %s", start.Args, option)
				}
			}
		}
	}
}

// When the result cannot be written, the error names every hop whose keys
// stay in the project file. A refusal of a hop stands.
//
// Spec: CLI-029, HST-029
func TestServerTrust_ResultNotWrittenBehindAJumpServer(t *testing.T) {
	for _, test := range []struct{ name, answers, want string }{
		{name: "both_hops", answers: "yes\nyes\n", want: "the host keys of the jump server bastion.example.com of the server web1, web1 were recorded in the project file"},
		{name: "jump_server_only", answers: "yes\nno\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSite(t, map[string]string{"starshift.yaml": behind("ops@bastion.example.com")}, map[string]standInHost{addressBastion: {Keys: offered(hostKey(t, 3))}, addressWeb1: {Keys: offered(hostKey(t, 1))}})
			got := s.runTo(invocation{args: []string{"server", "trust"}, env: isolated(), terminal: true, answers: test.answers}, &fullDisk{})
			if got.class == exit.Success || !strings.Contains(got.stderr, test.want) {
				t.Errorf("run: got the exit class %d and %q, want an error with %q", got.class, got.stderr, test.want)
			}
			if test.want == "" && codeOf(got.err) != string(exit.ConfirmationDeclined) {
				t.Errorf("run: got the code %q, want the refusal to stand, %q", codeOf(got.err), exit.ConfirmationDeclined)
			}
		})
	}
}
