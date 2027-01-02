package transport

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The texts that the client writes to its log when it checks a host key,
// as OpenSSH 10.2 wrote them.

// keyLog is the log of a client up to the moment it has received the
// host key of the server.
func keyLog(key HostKey) string {
	return "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 2222.\r\n" +
		"debug1: Connection established.\r\n" +
		"debug1: Remote protocol version 2.0, remote software version OpenSSH_10.2\r\n" +
		"debug1: Authenticating to 203.0.113.10:2222 as 'deploy'\r\n" +
		"debug1: kex: host key algorithm: " + key.Type() + "\r\n" +
		"debug1: Server host key: " + key.Type() + " " + key.Fingerprint() + "\r\n"
}

// unknownLog is the log of a client that was given no known hosts file of
// the user and received a key that no file holds.
func unknownLog(key HostKey) string {
	return keyLog(key) + "debug1: checking without port identifier\r\nHost key verification failed.\r\n"
}

// unknownLogWithUserFile is the same for a client that has a known hosts
// file of the user.
func unknownLogWithUserFile(key HostKey) string {
	return keyLog(key) + "debug1: checking without port identifier\r\nNo ED25519 host key is known for [203.0.113.10]:2222 and you have requested strict checking.\r\nHost key verification failed.\r\n"
}

// changedLog is the log of a client that received a key that differs from
// the recorded ones. The client names one line of one file.
func changedLog(key HostKey, file string, line int) string {
	return keyLog(key) +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\r\n" +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"IT IS POSSIBLE THAT SOMEONE IS DOING SOMETHING NASTY!\r\n" +
		"Someone could be eavesdropping on you right now (man-in-the-middle attack)!\r\n" +
		"It is also possible that a host key has just been changed.\r\n" +
		"The fingerprint for the ED25519 key sent by the remote host is\n" + key.Fingerprint() + ".\r\n" +
		"Please contact your system administrator.\r\n" +
		"Add correct host key in " + file + " to get rid of this message.\r\n" +
		"Offending RSA key in " + file + ":" + strconv.Itoa(line) + "\r\n" +
		"  remove with:\r\n" +
		"  ssh-keygen -f '" + file + "' -R '[203.0.113.10]:2222'\r\n" +
		"Host key for [203.0.113.10]:2222 has changed and you have requested strict checking.\r\n" +
		"Host key verification failed.\r\n"
}

// revokedLog is the log of a client that received a revoked key.
func revokedLog(key HostKey) string {
	return keyLog(key) +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"@       WARNING: REVOKED HOST KEY DETECTED!               @\r\n" +
		"@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n" +
		"The ED25519 host key for [203.0.113.10]:2222 is marked as revoked.\r\n" +
		"This could mean that a stolen key is being used to\r\nimpersonate this host.\r\n" +
		"ED25519 host key for [203.0.113.10]:2222 was revoked and you have requested strict checking.\r\n" +
		"Host key verification failed.\r\n"
}

// acceptedLog is the log of a client that found the key in a file.
func acceptedLog(key HostKey, file string, line int) string {
	return keyLog(key) +
		"debug1: Host '[203.0.113.10]:2222' is known and matches the ED25519 host key.\r\n" +
		"debug1: Found key in " + file + ":" + strconv.Itoa(line) + "\r\n"
}

// fetchLog is the log of a client that fetches a host key: it states how
// it would start the program for known host keys, which does not exist.
func fetchLog(program, name string, key HostKey) string {
	return "debug3: subprocess: KnownHostsCommand-ORDER command \"" + program + " " + name + " NONE NONE\" running as operator (flags 0x1a)\r\n" +
		"Could not stat KnownHostsCommand-ORDER \"" + program + "\": No such file or directory\r\n" +
		keyLog(key) +
		"debug3: subprocess: KnownHostsCommand-HOSTNAME command \"" + program + " " + name + " " + key.Type() + " " + key.Encoded() + "\" running as operator (flags 0x1a)\r\n" +
		"Could not stat KnownHostsCommand-HOSTNAME \"" + program + "\": No such file or directory\r\n" +
		"debug1: checking without port identifier\r\n" +
		"Host key verification failed.\r\n"
}

const noKeyTypeLog = "debug1: Authenticating to 203.0.113.10:2222 as 'deploy'\r\nUnable to negotiate with 203.0.113.10 port 2222: no matching host key type found. Their offer: ssh-ed25519,rsa-sha2-512,rsa-sha2-256\r\n"

// Spec: HST-025, HST-026
func TestClientText_HostKey(t *testing.T) {
	key := exampleKey(t, 1)

	t.Run("presented_key", func(t *testing.T) {
		tests := []struct {
			name string
			log  string
			want PresentedKey
		}{
			{name: "ed25519", log: keyLog(key), want: PresentedKey{Type: "ssh-ed25519", Fingerprint: key.Fingerprint()}},
			{name: "rsa", log: keyLog(exampleRSAKey(t, 2)), want: PresentedKey{Type: "ssh-rsa", Fingerprint: exampleRSAKey(t, 2).Fingerprint()}},
			{name: "no_line", log: "debug1: Connection established.\r\n"},
			{name: "line_that_is_no_debug_line", log: "Server host key: ssh-ed25519 " + key.Fingerprint() + "\r\n"},
			{name: "fingerprint_of_another_hash", log: "debug1: Server host key: ssh-ed25519 MD5:16:27:ac:a5:76:28:2d:36:63:1b:56:4d:eb:df:a6:48\r\n"},
			{name: "fingerprint_with_more_text", log: "debug1: Server host key: ssh-ed25519 " + key.Fingerprint() + " and more\r\n"},
			{name: "type_with_a_control_character", log: "debug1: Server host key: ssh\x1b[31m " + key.Fingerprint() + "\r\n"},
			{name: "no_type", log: "debug1: Server host key: " + key.Fingerprint() + "\r\n"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, ok := parseClientText([]byte(test.log)).presentedKey()
				if got != test.want || ok != (test.want != PresentedKey{}) {
					t.Errorf("presentedKey: got %+v and %t, want %+v", got, ok, test.want)
				}
			})
		}
	})

	t.Run("endpoint", func(t *testing.T) {
		tests := []struct {
			name string
			log  string
			host string
			port string
		}{
			{name: "ipv4", log: "debug1: Authenticating to 203.0.113.10:2222 as 'deploy'\r\n", host: "203.0.113.10", port: "2222"},
			{name: "ipv6", log: "debug1: Authenticating to 2001:db8::20:22 as 'deploy'\r\n", host: "2001:db8::20", port: "22"},
			{name: "name", log: "debug1: Authenticating to web1.example.com:22 as 'deploy'\r\n", host: "web1.example.com", port: "22"},
			{name: "no_line", log: "debug1: Connection established.\r\n"},
			{name: "no_port", log: "debug1: Authenticating to web1.example.com as 'deploy'\r\n"},
			{name: "port_out_of_range", log: "debug1: Authenticating to web1.example.com:70000 as 'deploy'\r\n"},
			{name: "host_with_a_control_character", log: "debug1: Authenticating to web1\x1b[31m:22 as 'deploy'\r\n"},
			{name: "no_account", log: "debug1: Authenticating to web1.example.com:22\r\n"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				host, port := parseClientText([]byte(test.log)).endpoint()
				if host != test.host || port != test.port {
					t.Errorf("endpoint: got %q and %q, want %q and %q", host, port, test.host, test.port)
				}
			})
		}
	})

	t.Run("changed_key", func(t *testing.T) {
		text := parseClientText([]byte(changedLog(key, `/home/operator/my \\files/known hosts:1`, 12)))
		if name, ok := text.changedName(); !ok || name != "[203.0.113.10]:2222" {
			t.Errorf("changedName: got %q and %t, want [203.0.113.10]:2222", name, ok)
		}
		// The client writes a backslash of a path twice.
		file := `/home/operator/my \files/known hosts:1`
		places, files := text.offending()
		if !slices.Equal(places, []place{{file: file, line: 12}}) || !slices.Equal(files, []string{file}) {
			t.Errorf("offending: got %+v and %q, want line 12 of %s", places, files, file)
		}
		for _, log := range []string{
			"Host key for web1 example has changed and you have requested strict checking.\r\n",
			"Host key for web1.example.com has changed\r\n",
			"debug1: Host key for web1.example.com has changed and you have requested strict checking.\r\n",
			"Offending RSA key in relative/known_hosts:3\r\nOffending RSA key in /system/ssh_known_hosts:0\r\nOffending RSA key in /system/ssh_known_hosts\r\nOffending RSA key in /system/ssh_known_hosts:x\r\n",
		} {
			text := parseClientText([]byte(log))
			if name, ok := text.changedName(); ok {
				t.Errorf("changedName of %q: got %q, want none", log, name)
			}
			if _, files := text.offending(); len(files) != 0 {
				t.Errorf("offending of %q: got the files %q, want none", log, files)
			}
		}
	})

	t.Run("accepted_key", func(t *testing.T) {
		text := parseClientText([]byte(acceptedLog(key, "/project/.starshift/known_hosts", 3)))
		presented, found, ok := text.verifiedKey()
		if !ok || presented.Fingerprint != key.Fingerprint() || found != (place{file: "/project/.starshift/known_hosts", line: 3}) {
			t.Errorf("verifiedKey: got %+v, %+v and %t, want the key and line 3 of the project file", presented, found, ok)
		}
		// A client that does not name the place of the key.
		presented, found, ok = parseClientText([]byte(keyLog(key))).verifiedKey()
		if !ok || presented.Fingerprint != key.Fingerprint() || found != (place{}) {
			t.Errorf("verifiedKey without a place: got %+v, %+v and %t, want the key and no place", presented, found, ok)
		}
		if _, _, ok := parseClientText([]byte("debug1: Found key in /project/known_hosts:3\r\n")).verifiedKey(); ok {
			t.Errorf("verifiedKey without a key: got true, want false")
		}
	})

	t.Run("fetched_key", func(t *testing.T) {
		other := exampleKey(t, 2)
		tests := []struct {
			name string
			log  string
			want bool
		}{
			{name: "key", log: fetchLog("/run/user/1000/starshift/ABC/no-program", "[203.0.113.10]:2222", key), want: true},
			{name: "program_path_with_spaces_and_quotes", log: fetchLog(`"/run/my \"dir\" 100%/no-program"`, "[203.0.113.10]:2222", key), want: true},
			{name: "no_line_for_the_key", log: keyLog(key) + "Host key verification failed.\r\n"},
			{name: "line_for_the_order_only", log: keyLog(key) + "debug3: subprocess: KnownHostsCommand-ORDER command \"/x [203.0.113.10]:2222 NONE NONE\" running as operator (flags 0x1a)\r\n"},
			{name: "key_with_another_fingerprint_than_the_client_states", log: strings.Replace(fetchLog("/x/no-program", "[203.0.113.10]:2222", key), key.Encoded(), other.Encoded(), 1)},
			{name: "key_without_the_line_of_the_fingerprint", log: strings.Replace(fetchLog("/x/no-program", "[203.0.113.10]:2222", key), "Server host key", "Server key", 1)},
			{name: "name_that_is_a_pattern", log: fetchLog("/x/no-program", "*", key)},
			{name: "arguments_cut_short", log: keyLog(key) + "debug3: subprocess: KnownHostsCommand-HOSTNAME command \"/x ssh-ed25519 " + key.Encoded() + "\" running as operator (flags 0x1a)\r\n"},
			{name: "line_without_its_end", log: keyLog(key) + "debug3: subprocess: KnownHostsCommand-HOSTNAME command \"/x [203.0.113.10]:2222 ssh-ed25519 " + key.Encoded() + "\r\n"},
		}
		for _, test := range tests {
			t.Run(test.name, func(t *testing.T) {
				got, ok := parseClientText([]byte(test.log)).fetchedKey()
				if ok != test.want {
					t.Fatalf("fetchedKey: got %t, want %t", ok, test.want)
				}
				if ok && (got.name != "[203.0.113.10]:2222" || got.key != key) {
					t.Errorf("fetchedKey: got %+v, want the key under [203.0.113.10]:2222", got)
				}
			})
		}
	})
}

// Spec: HST-022, HST-025, HST-026
func TestDiagnose_HostKey(t *testing.T) {
	key := exampleKey(t, 1)
	tests := []struct {
		name string
		log  string
		want exit.Code
	}{
		{name: "unknown_without_a_file_of_the_user", log: unknownLog(key), want: exit.SSHHostKeyUnknown},
		{name: "unknown_with_a_file_of_the_user", log: unknownLogWithUserFile(key), want: exit.SSHHostKeyUnknown},
		{name: "changed", log: changedLog(key, "/project/.starshift/known_hosts", 1), want: exit.SSHHostKeyChanged},
		{name: "revoked", log: revokedLog(key), want: exit.SSHHostKeyRevoked},
		// A text that states another reason, or that does not show that
		// the key was received, is not taken for an unknown key.
		{name: "verification_failed_with_another_message", log: keyLog(key) + "No matching host key fingerprint found in DNS.\r\nHost key verification failed.\r\n", want: exit.SSHUnclassified},
		{name: "verification_failed_before_a_key_was_received", log: "debug1: Connection established.\r\nHost key verification failed.\r\n", want: exit.SSHUnclassified},
		{name: "key_received_and_no_message", log: keyLog(key), want: exit.SSHUnclassified},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := diagnose(parseClientText([]byte(test.log)), Settings{Profile: ProfileIsolated}, Server{Name: "web1"}.own())
			if got.code != test.want || got.transient {
				t.Errorf("diagnose: got the code %s and transient %t, want %s and a failure that is not tried again", got.code, got.transient, test.want)
			}
			if got.hostKey() != (test.want != exit.SSHUnclassified) {
				t.Errorf("hostKey: got %t for the code %s", got.hostKey(), got.code)
			}
			// Without the details of the trust sources the error still
			// has every part.
			err := got.err("web1", 1)
			e := structured(t, err)
			var failed *HostKeyError
			if errors.As(err, &failed) != got.hostKey() {
				t.Errorf("error: got %T, want a HostKeyError exactly for a failure of the host key check", err)
			}
			if got.hostKey() && (failed.Code != test.want || failed.Server != "web1" || failed.Error() != e.Error() || e.Observed != observedHostKey) {
				t.Errorf("HostKeyError: got %+v with the observed state %q, want the code %s, the server web1 and the observed state of a host key check", failed, e.Observed, test.want)
			}
		})
	}
}

// hostKeyFake creates a fake whose client fails once with the log that
// the function returns for the project root of the fake.
func hostKeyFake(t *testing.T, settings Settings, trusted sources, log func(f *fake) string) *fake {
	t.Helper()
	servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222}}
	f := newFake(t, behaviour{}, settings, servers, trusted)
	f.behave(behaviour{Attempts: []attempt{{Log: log(f), Status: 255}}})
	return f
}

// Spec: HST-022, HST-025, HST-026
func TestConnect_HostKeyNotAccepted(t *testing.T) {
	presented := exampleKey(t, 1)
	recorded, recordedRSA := exampleKey(t, 2), exampleRSAKey(t, 3)
	variable := recordLine("*.example.com", exampleKey(t, 4), "") + "\n"

	tests := []struct {
		name     string
		settings Settings
		trusted  sources
		// file is the content of the project file.
		file string
		log  func(f *fake) string
		want exit.Code
		// cause holds texts that the cause states, with the placeholder
		// for the fingerprint of the presented key.
		cause   []string
		command string
		// next is the number of next actions.
		next     int
		recorded []RecordedKey
	}{
		{
			name:    "unknown_with_the_isolated_profile",
			trusted: sources{knownHosts: variable},
			log:     func(*fake) string { return unknownLog(presented) },
			want:    exit.SSHHostKeyUnknown,
			cause: []string{
				"the server web1, reached directly at 203.0.113.10 port 2222,",
				"the ssh-ed25519 host key with the SHA-256 fingerprint " + presented.Fingerprint(),
				"none of the trust sources of the isolated profile holds it: the project file .starshift/known_hosts; the variable STARSHIFT_KNOWN_HOSTS",
			},
			command: "starshift server trust --servers web1",
			next:    1,
		},
		{
			name:     "unknown_with_the_operator_profile",
			settings: Settings{Profile: ProfileOperator},
			log:      func(*fake) string { return unknownLogWithUserFile(presented) },
			want:     exit.SSHHostKeyUnknown,
			cause: []string{
				presented.Fingerprint(),
				"none of the trust sources of the operator profile holds it: the project file .starshift/known_hosts; the known hosts files of the operator and of the system, as the OpenSSH client resolves them",
			},
			command: "starshift server trust --servers web1",
			next:    1,
		},
		{
			name:    "unknown_without_a_trust_source",
			trusted: sources{noProject: true},
			log:     func(*fake) string { return unknownLog(presented) },
			want:    exit.SSHHostKeyUnknown,
			cause:   []string{presented.Fingerprint(), "the isolated profile has no trust source"},
			command: "starshift server trust --servers web1",
			next:    1,
		},
		{
			name: "unknown_and_the_client_states_no_key",
			log: func(*fake) string {
				return "No ED25519 host key is known for [203.0.113.10]:2222 and you have requested strict checking.\r\nHost key verification failed.\r\n"
			},
			want:    exit.SSHHostKeyUnknown,
			cause:   []string{"the server web1, reached directly, presented a host key whose fingerprint the OpenSSH client did not report"},
			command: "starshift server trust --servers web1",
			next:    1,
		},
		{
			name: "changed_with_two_recorded_keys",
			file: "# keys\n" + recordLine("[203.0.113.10]:2222", recorded, "web1") + "\n" + recordLine("[203.0.113.10]:2222", recordedRSA, "web1") + "\n" + recordLine("[203.0.113.11]:2222", exampleKey(t, 5), "web2") + "\n",
			// The client names the last line that differs, here the RSA
			// key; the error lists every recorded key of the server.
			log: func(f *fake) string {
				return changedLog(presented, filepath.Join(f.project, ".starshift", "known_hosts"), 3)
			},
			want: exit.SSHHostKeyChanged,
			cause: []string{
				"the server web1, reached directly at 203.0.113.10 port 2222,",
				"presented the ssh-ed25519 host key with the SHA-256 fingerprint " + presented.Fingerprint(),
				"which differs from every key recorded for it: the ssh-ed25519 key with the fingerprint " + recorded.Fingerprint() + " in the project file .starshift/known_hosts, line 2; the ssh-rsa key with the fingerprint " + recordedRSA.Fingerprint() + " in the project file .starshift/known_hosts, line 3",
				"either the server was replaced or reinstalled, or the connection is intercepted",
			},
			command: "starshift server trust --servers web1 --replace",
			next:    1,
			recorded: []RecordedKey{
				{Type: "ssh-ed25519", Fingerprint: recorded.Fingerprint(), Source: sourceProject, Line: 2},
				{Type: "ssh-rsa", Fingerprint: recordedRSA.Fingerprint(), Source: sourceProject, Line: 3},
			},
		},
		{
			name:    "changed_with_a_key_in_the_variable",
			trusted: sources{knownHosts: recordLine("[203.0.113.10]:2222", recorded, "") + "\n"},
			log:     func(f *fake) string { return changedLog(presented, filepath.Join(f.runtime.Path(), "known_hosts"), 1) },
			want:    exit.SSHHostKeyChanged,
			cause:   []string{"the ssh-ed25519 key with the fingerprint " + recorded.Fingerprint() + " in the variable STARSHIFT_KNOWN_HOSTS, line 1"},
			command: "starshift server trust --servers web1 --replace",
			// The second action says that the other source is corrected
			// by hand.
			next:     2,
			recorded: []RecordedKey{{Type: "ssh-ed25519", Fingerprint: recorded.Fingerprint(), Source: sourceVariable, Line: 1}},
		},
		{
			name: "changed_and_the_name_is_not_stated",
			file: recordLine("web1.internal", recorded, "web1") + "\n",
			log: func(f *fake) string {
				return strings.Replace(changedLog(presented, filepath.Join(f.project, ".starshift", "known_hosts"), 1), "Host key for [203.0.113.10]:2222 has changed", "Host key has changed", 1)
			},
			want:     exit.SSHHostKeyChanged,
			cause:    []string{"the ssh-ed25519 key with the fingerprint " + recorded.Fingerprint() + " in the project file .starshift/known_hosts, line 1"},
			command:  "starshift server trust --servers web1 --replace",
			next:     1,
			recorded: []RecordedKey{{Type: "ssh-ed25519", Fingerprint: recorded.Fingerprint(), Source: sourceProject, Line: 1}},
		},
		{
			name:  "revoked",
			file:  recordLine("[203.0.113.10]:2222", presented, "web1") + "\n" + markerRevoked + " " + recordLine("*", presented, "") + "\n",
			log:   func(*fake) string { return revokedLog(presented) },
			want:  exit.SSHHostKeyRevoked,
			cause: []string{presented.Fingerprint(), "which a trust source marks as revoked"},
			next:  1,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := hostKeyFake(t, test.settings, test.trusted, test.log)
			if test.file != "" {
				writeProjectFile(t, f.project, test.file)
			}
			connection, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
			if connection != nil {
				f.note(connection)
				t.Fatalf("Connect: got a connection, want the error %s", test.want)
			}
			e := structured(t, err)
			if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" || !strings.Contains(e.Message, "web1") {
				t.Errorf("error: got %+v, want the code %s, the class %d and the server web1", e, test.want, exit.Refused)
			}
			for _, part := range test.cause {
				if !strings.Contains(e.Cause, part) {
					t.Errorf("cause: got %q, want %q in it", e.Cause, part)
				}
			}
			if e.Observed != "the connection was ended before authentication and was not tried again; no server was changed" {
				t.Errorf("observed state: got %q, want that the connection ended before authentication and was not tried again", e.Observed)
			}
			if len(e.Next) != test.next || e.Next[0].Command != test.command {
				t.Errorf("next actions: got %+v, want %d with the command %q first", e.Next, test.next, test.command)
			}
			if test.want != exit.SSHHostKeyRevoked && !strings.Contains(e.Next[0].Action, "through a trusted channel") {
				t.Errorf("next action: got %q, want that the fingerprint is obtained through a trusted channel", e.Next[0].Action)
			}
			if test.want != exit.SSHHostKeyRevoked && !strings.Contains(e.Next[0].Action, "only what the network presented") {
				t.Errorf("next action: got %q, want that the fingerprint shown is what the network presented", e.Next[0].Action)
			}
			for _, text := range []string{e.Message, e.Cause, e.Next[0].Action} {
				if strings.Contains(text, "keyscan") || strings.Contains(text, "StrictHostKeyChecking") {
					t.Errorf("error: got %q, want no advice to read keys over the network or to weaken the check", text)
				}
			}

			var failed *HostKeyError
			if !errors.As(err, &failed) {
				t.Fatalf("error: got %T, want a HostKeyError", err)
			}
			if failed.Code != test.want || failed.Server != "web1" || !slices.Equal(failed.Recorded, test.recorded) {
				t.Errorf("HostKeyError: got the code %s, the server %s and the recorded keys %+v, want %s, web1 and %+v", failed.Code, failed.Server, failed.Recorded, test.want, test.recorded)
			}
			if strings.Contains(e.Cause, "did not report") != (failed.Presented == PresentedKey{}) {
				t.Errorf("presented key: got %+v with the cause %q", failed.Presented, e.Cause)
			}

			// The connection is attempted once, and nothing is written.
			if got := len(f.opening()); got != 1 {
				t.Errorf("starts of the client: got %d, want exactly 1", got)
			}
			f.mu.Lock()
			if len(f.retries) != 0 || len(f.waits) != 0 {
				t.Errorf("retries: got %d and %d waits, want none", len(f.retries), len(f.waits))
			}
			f.mu.Unlock()
			if f.project != "" {
				content, exists := readProjectFile(t, f.project)
				if content != test.file || exists != (test.file != "") {
					t.Errorf("project file: got %q, want it unchanged, %q", content, test.file)
				}
			}
		})
	}

	t.Run("after_failures_that_are_tried_again", func(t *testing.T) {
		f := hostKeyFake(t, Settings{}, sources{}, func(*fake) string { return "" })
		f.behave(behaviour{Attempts: []attempt{
			{Log: refusedLog, Status: 255},
			{Log: unknownLog(presented), Status: 255},
			{Log: refusedLog, Status: 255},
		}})
		_, err := f.dialer.Connect(context.Background(), Target{Server: "web1"})
		if e := structured(t, err); e.Code != exit.SSHHostKeyUnknown || !strings.HasPrefix(e.Observed, "2 attempts were made; ") {
			t.Errorf("error: got the code %s and the observed state %q, want %s after 2 attempts", e.Code, e.Observed, exit.SSHHostKeyUnknown)
		}
		if got := len(f.opening()); got != 2 {
			t.Errorf("starts of the client: got %d, want 2: none after the unknown host key", got)
		}
	})
}

// Spec: HST-023, HST-028
func TestConnection_HostKey(t *testing.T) {
	key := exampleKey(t, 1)
	tests := []struct {
		name    string
		trusted sources
		log     func(f *fake) string
		want    VerifiedKey
		known   bool
	}{
		{
			name: "found_in_the_project_file",
			log: func(f *fake) string {
				return acceptedLog(key, filepath.Join(f.project, ".starshift", "known_hosts"), 4)
			},
			want:  VerifiedKey{PresentedKey: PresentedKey{Type: "ssh-ed25519", Fingerprint: key.Fingerprint()}, Source: sourceProject, Line: 4},
			known: true,
		},
		{
			name:    "found_in_the_variable",
			trusted: sources{knownHosts: recordLine("[203.0.113.10]:2222", key, "") + "\n"},
			log:     func(f *fake) string { return acceptedLog(key, filepath.Join(f.runtime.Path(), "known_hosts"), 1) },
			want:    VerifiedKey{PresentedKey: PresentedKey{Type: "ssh-ed25519", Fingerprint: key.Fingerprint()}, Source: sourceVariable, Line: 1},
			known:   true,
		},
		{
			name:  "found_in_a_file_of_the_operator",
			log:   func(*fake) string { return acceptedLog(key, "/home/operator/.ssh/known_hosts", 12) },
			want:  VerifiedKey{PresentedKey: PresentedKey{Type: "ssh-ed25519", Fingerprint: key.Fingerprint()}, Source: `the file "/home/operator/.ssh/known_hosts"`, Line: 12},
			known: true,
		},
		{
			name:  "place_not_stated",
			log:   func(*fake) string { return keyLog(key) },
			want:  VerifiedKey{PresentedKey: PresentedKey{Type: "ssh-ed25519", Fingerprint: key.Fingerprint()}},
			known: true,
		},
		{
			name: "key_not_stated",
			log:  func(*fake) string { return establishedLog },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222}}
			f := newFake(t, behaviour{}, Settings{}, servers, test.trusted)
			f.behave(behaviour{Attempts: []attempt{{Log: test.log(f)}}})
			connection := f.connect("web1")
			if got, ok := connection.HostKey(); got != test.want || ok != test.known {
				t.Errorf("HostKey: got %+v and %t, want %+v and %t", got, ok, test.want, test.known)
			}
		})
	}
}

// fetching returns the starts of the stand-in that fetched a host key.
func (f *fake) fetching() []record {
	f.t.Helper()
	var records []record
	for _, r := range starts(f.t, f.directory) {
		if strings.Contains(strings.Join(r.Args, " "), "KnownHostsCommand=") {
			records = append(records, r)
		}
	}
	return records
}

// Spec: HST-022, HST-029
func TestFetchHostKeys(t *testing.T) {
	ed25519, rsa := exampleKey(t, 1), exampleRSAKey(t, 2)
	servers := []Server{{Name: "web1", Host: "203.0.113.10", User: "deploy", Port: 2222, IdentityFile: "/keys/deploy"}}
	const name = "[203.0.113.10]:2222"

	t.Run("keys_of_two_types", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{Profile: ProfileOperator, Interactive: true}, servers)
		program := filepath.Join(f.runtime.Path(), "no-program")
		f.behave(behaviour{Attempts: []attempt{
			{Log: fetchLog(program, name, ed25519), Status: 255},
			{Log: noKeyTypeLog, Status: 255},
			{Log: fetchLog(program, name, rsa), Status: 255},
		}})
		offer, err := f.dialer.FetchHostKeys(context.Background(), "web1")
		if err != nil {
			t.Fatalf("FetchHostKeys: got the error %v, want none", err)
		}
		if offer.Server != "web1" || offer.Name != name || !slices.Equal(offer.Keys, []HostKey{ed25519, rsa}) {
			t.Errorf("FetchHostKeys: got %+v, want the two keys under %s", offer, name)
		}

		started := f.fetching()
		if len(started) != 3 {
			t.Fatalf("starts of the client: got %d, want 3, one for each group of key types", len(started))
		}
		groups := []string{"ssh-ed25519", "ecdsa-sha2-nistp256,ecdsa-sha2-nistp384,ecdsa-sha2-nistp521", "rsa-sha2-512,rsa-sha2-256"}
		for i, start := range started {
			if i == 0 {
				goldenArguments(t, "fetch", f, start.Args)
			}
			// The generated file and the enforced options come first, so
			// host key checking is in force, and no trust source follows.
			want := append([]string{"-F", generatedFile(t, f, start.Args)}, wantCommandLine(true)...)
			if !slices.Equal(start.Args[:len(want)], want) {
				t.Errorf("start %d: got %q, want the generated file and the enforced options first, %q", i, start.Args[:len(want)], want)
			}
			for _, option := range []string{
				"UserKnownHostsFile=none",
				"GlobalKnownHostsFile=none",
				"NoHostAuthenticationForLocalhost=no",
				"IdentityAgent=none",
				"HostKeyAlgorithms=" + groups[i],
				`KnownHostsCommand="` + program + `" %H %t %K`,
			} {
				if !slices.Contains(start.Args, option) {
					t.Errorf("start %d: got %q, want the option %s", i, start.Args, option)
				}
			}
			if n := len(start.Args); start.Args[n-2] != "--" || start.Args[n-1] != "203.0.113.10" {
				t.Errorf("start %d: got the end %q, want \"--\" and the destination", i, start.Args[n-2:])
			}
			// No agent, no terminal and no control socket: the client can
			// offer no credential and shares no connection.
			if slices.ContainsFunc(start.Env, func(variable string) bool { return strings.HasPrefix(variable, "SSH_AUTH_SOCK=") }) {
				t.Errorf("start %d: got the environment %q, want no SSH_AUTH_SOCK", i, start.Env)
			}
			if slices.Contains(start.Args, "-S") || slices.Contains(start.Args, "ControlMaster=yes") {
				t.Errorf("start %d: got %q, want no control socket", i, start.Args)
			}
		}
		// Nothing is recorded, and nothing stays in the runtime directory.
		if names := entries(t, f.project); len(names) != 0 {
			t.Errorf("folder of the project: got %v, want nothing written", names)
		}
		if f.runtime.has("no-program") {
			t.Errorf("runtime directory: got a file under the name of the program that does not exist")
		}
		for i := range 3 {
			if log := "c" + strconv.Itoa(i+1) + ".log"; f.runtime.has(log) {
				t.Errorf("runtime directory: got the log %s after the fetch, want it removed", log)
			}
		}
	})

	failures := []struct {
		name     string
		attempts func(program string) []attempt
		want     exit.Code
		starts   int
		retries  int
	}{
		{
			name:     "no_key_of_any_type",
			attempts: func(string) []attempt { return []attempt{{Log: noKeyTypeLog, Status: 255}} },
			want:     exit.SSHUnclassified,
			starts:   3,
		},
		{
			name: "key_that_differs_from_the_fingerprint_of_the_client",
			attempts: func(program string) []attempt {
				return []attempt{{Log: strings.Replace(fetchLog(program, name, ed25519), ed25519.Encoded(), exampleKey(t, 9).Encoded(), 1), Status: 255}}
			},
			want:   exit.SSHUnclassified,
			starts: 1,
		},
		{
			name:     "client_that_does_not_state_the_key",
			attempts: func(string) []attempt { return []attempt{{Log: unknownLog(ed25519), Status: 255}} },
			want:     exit.SSHUnclassified,
			starts:   1,
		},
		{
			name: "two_lookup_names",
			attempts: func(program string) []attempt {
				return []attempt{{Log: fetchLog(program, name, ed25519), Status: 255}, {Log: fetchLog(program, "[203.0.113.10]:2200", rsa), Status: 255}}
			},
			want:   exit.SSHUnclassified,
			starts: 2,
		},
		{
			name: "name_that_does_not_exist",
			attempts: func(string) []attempt {
				return []attempt{{Log: "ssh: Could not resolve hostname web1.example.com: Name or service not known\r\n", Status: 255}}
			},
			want:   exit.SSHNameUnresolved,
			starts: 1,
		},
		{
			name:     "server_that_refuses_every_connection",
			attempts: func(string) []attempt { return []attempt{{Log: refusedLog, Status: 255}} },
			want:     exit.SSHRefused,
			starts:   4,
			retries:  3,
		},
	}
	for _, test := range failures {
		t.Run(test.name, func(t *testing.T) {
			f := newFake(t, behaviour{}, Settings{}, servers)
			f.behave(behaviour{Attempts: test.attempts(filepath.Join(f.runtime.Path(), "no-program"))})
			offer, err := f.dialer.FetchHostKeys(context.Background(), "web1")
			e := structured(t, err)
			if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" || len(offer.Keys) != 0 {
				t.Errorf("FetchHostKeys: got %+v and the error %+v, want no key and the code %s", offer, e, test.want)
			}
			if got := len(f.fetching()); got != test.starts {
				t.Errorf("starts of the client: got %d, want %d", got, test.starts)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.retries) != test.retries {
				t.Errorf("retries: got %d, want %d", len(f.retries), test.retries)
			}
		})
	}

	t.Run("retried_until_the_server_answers", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, servers)
		program := filepath.Join(f.runtime.Path(), "no-program")
		f.behave(behaviour{Attempts: []attempt{
			{Log: refusedLog, Status: 255},
			{Log: fetchLog(program, name, ed25519), Status: 255},
			{Log: noKeyTypeLog, Status: 255},
		}})
		offer, err := f.dialer.FetchHostKeys(context.Background(), "web1")
		if err != nil || !slices.Equal(offer.Keys, []HostKey{ed25519}) {
			t.Errorf("FetchHostKeys: got %+v and the error %v, want the one key", offer, err)
		}
	})

	t.Run("unknown_server", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, servers)
		if _, err := f.dialer.FetchHostKeys(context.Background(), "web9"); err == nil {
			t.Errorf("FetchHostKeys for a server without a section: got no error, want one")
		}
		if got := len(f.fetching()); got != 0 {
			t.Errorf("starts of the client: got %d, want none", got)
		}
	})

	t.Run("time_limit", func(t *testing.T) {
		f := newFake(t, behaviour{Attempts: []attempt{{Hang: true}}}, Settings{ConnectTimeout: time.Second}, servers)
		f.dialer.authentication = 100 * time.Millisecond
		_, err := f.dialer.FetchHostKeys(context.Background(), "web1")
		if e := structured(t, err); e.Code != exit.SSHTimeout {
			t.Errorf("FetchHostKeys: got the code %s, want %s", e.Code, exit.SSHTimeout)
		}
	})

	t.Run("closed_dialer", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, servers)
		if err := f.dialer.Close(context.Background()); err != nil {
			t.Fatalf("Close: got the error %v, want none", err)
		}
		if _, err := f.dialer.FetchHostKeys(context.Background(), "web1"); !errors.Is(err, ErrDialerClosed) {
			t.Errorf("FetchHostKeys after Close: got %v, want ErrDialerClosed", err)
		}
	})

	t.Run("name_of_the_absent_program_is_taken", func(t *testing.T) {
		f := newFake(t, behaviour{}, Settings{}, servers)
		if _, err := f.runtime.WriteFile("no-program", []byte("#!/bin/sh\n")); err != nil {
			t.Fatalf("WriteFile: got the error %v, want none", err)
		}
		_, err := f.dialer.FetchHostKeys(context.Background(), "web1")
		if e := structured(t, err); e.Code != exit.SSHUnclassified {
			t.Errorf("FetchHostKeys: got the code %s, want %s", e.Code, exit.SSHUnclassified)
		}
		if got := len(f.fetching()); got != 0 {
			t.Errorf("starts of the client: got %d, want none, so that the file can never be started", got)
		}
	})
}

// Spec: HST-012, HST-022
func TestHostKeyChecking_InEveryStart(t *testing.T) {
	key := exampleKey(t, 1)
	servers := []Server{{Name: "web1", Host: "localhost", User: "deploy", Port: 2222}}
	for _, profile := range []Profile{ProfileOperator, ProfileIsolated} {
		for _, interactive := range []bool{false, true} {
			for _, trusted := range []sources{{}, {noProject: true}, {knownHosts: recordLine("localhost", key, "") + "\n"}} {
				name := profile.String() + "_interactive_" + strconv.FormatBool(interactive) + "_project_" + strconv.FormatBool(!trusted.noProject) + "_variable_" + strconv.FormatBool(trusted.knownHosts != "")
				t.Run(name, func(t *testing.T) {
					f := newFake(t, behaviour{}, Settings{Profile: profile, Interactive: interactive, ConnectTimeout: time.Minute, ConnectParallel: 2}, servers, trusted)
					connection := f.connect("web1")
					session, err := connection.Start(context.Background(), remoteCommand(t))
					if err != nil {
						t.Fatalf("Start: got the error %v, want none", err)
					}
					if err := session.Stdin().Close(); err != nil {
						t.Fatalf("closing the input of the session: %v", err)
					}
					if err := session.Wait(); err != nil {
						t.Fatalf("Wait: got the error %v, want none", err)
					}
					if err := session.Close(); err != nil {
						t.Fatalf("Close of the session: got the error %v, want none", err)
					}
					f.behave(behaviour{Attempts: []attempt{{Log: noKeyTypeLog, Status: 255}}})
					if _, err := f.dialer.FetchHostKeys(context.Background(), "web1"); err == nil {
						t.Fatalf("FetchHostKeys: got no error, want one from a server without a key")
					}

					checked := 0
					for _, start := range starts(t, f.directory) {
						if slices.Contains(start.Args, "-O") || slices.Contains(start.Args, "-V") || slices.Contains(start.Args, "-G") {
							// A control command, the reading of the version
							// and the printing of the effective configuration
							// open no connection.
							continue
						}
						checked++
						var values []string
						for i, argument := range start.Args {
							if i > 0 && start.Args[i-1] == "-o" && strings.HasPrefix(strings.ToLower(argument), "stricthostkeychecking") {
								values = append(values, argument)
							}
						}
						if !slices.Equal(values, []string{"StrictHostKeyChecking=yes"}) {
							t.Errorf("start %q: got the settings %q, want StrictHostKeyChecking=yes exactly once", start.Args, values)
						}
						// No start accepts the host key of a loopback
						// address without a check.
						if !slices.Contains(start.Args, "NoHostAuthenticationForLocalhost=no") {
							t.Errorf("start %q: got no NoHostAuthenticationForLocalhost=no", start.Args)
						}
						joined := strings.Join(start.Args, "\n")
						for _, weaker := range []string{"accept-new", "StrictHostKeyChecking=no", "StrictHostKeyChecking=off", "StrictHostKeyChecking=ask", "UpdateHostKeys=yes", "UpdateHostKeys=ask", "VerifyHostKeyDNS=yes"} {
							if strings.Contains(joined, weaker) {
								t.Errorf("start %q: got %s, want no setting that weakens the check", start.Args, weaker)
							}
						}
					}
					// The master, the session and three fetches.
					if checked != 5 {
						t.Errorf("starts that open a connection: got %d, want 5", checked)
					}
					// The generated file states the same for every hop.
					content, err := os.ReadFile(FileOf(f.dialer.file, "web1"))
					if err != nil {
						t.Fatalf("reading the generated file: %v", err)
					}
					if got := strings.Count(string(content), "StrictHostKeyChecking"); got != 1 || !strings.Contains(string(content), "    StrictHostKeyChecking yes\n") {
						t.Errorf("generated file: got %d settings of StrictHostKeyChecking, want the one line with yes", got)
					}
				})
			}
		}
	}
}
