package transport

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// The debug lines of a client that reached the other side, and of one
// that also received its identification.
const (
	logConnected  = "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 22.\r\ndebug1: Connection established.\r\ndebug1: Local version string SSH-2.0-OpenSSH_10.2p1\r\n"
	logIdentified = logConnected + "debug1: Remote protocol version 2.0, remote software version OpenSSH_10.0p2 Debian-7\r\ndebug1: Authenticating to 203.0.113.10:22 as 'deploy'\r\n"
)

// Spec: HST-040, HST-018
func TestDiagnose(t *testing.T) {
	tests := []struct {
		name      string
		log       string
		want      exit.Code
		transient bool
		// cause is a text that the cause holds.
		cause string
	}{
		// The failures that are retried.
		{
			name:      "connection_refused",
			log:       "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 22.\r\ndebug1: connect to address 203.0.113.10 port 22: Connection refused\r\nssh: connect to host 203.0.113.10 port 22: Connection refused\r\n",
			want:      exit.SSHRefused,
			transient: true,
		},
		{
			name:      "connection_timed_out",
			log:       "ssh: connect to host 203.0.113.10 port 22: Connection timed out\r\n",
			want:      exit.SSHTimeout,
			transient: true,
			cause:     "connection timed out after 15s",
		},
		{
			name:      "connection_timed_out_as_another_system_writes_it",
			log:       "ssh: connect to host 203.0.113.10 port 22: Operation timed out\r\n",
			want:      exit.SSHTimeout,
			transient: true,
		},
		{
			name:      "timed_out_during_the_banner_exchange",
			log:       logConnected + "Connection timed out during banner exchange\r\nConnection to 203.0.113.10 port 22 timed out\r\n",
			want:      exit.SSHTimeout,
			transient: true,
			cause:     "--connect-timeout",
		},
		{
			name:      "temporary_failure_of_name_resolution",
			log:       "ssh: Could not resolve hostname web1.example.com: Temporary failure in name resolution\r\n",
			want:      exit.SSHNameTemporary,
			transient: true,
		},
		{
			name:      "closed_before_the_identification",
			log:       logConnected + "Connection closed by 203.0.113.10 port 22\r\n",
			want:      exit.SSHClosedEarly,
			transient: true,
		},
		{
			name:      "reset_before_the_identification",
			log:       logConnected + "kex_exchange_identification: read: Connection reset by peer\r\nConnection reset by 203.0.113.10 port 22\r\n",
			want:      exit.SSHClosedEarly,
			transient: true,
		},
		{
			name:      "closed_before_the_identification_as_an_older_client_writes_it",
			log:       "kex_exchange_identification: Connection closed by remote host\r\nConnection closed by 203.0.113.10 port 22\r\n",
			want:      exit.SSHClosedEarly,
			transient: true,
		},
		// The failures that are not retried.
		{
			name: "name_does_not_exist",
			log:  "ssh: Could not resolve hostname web1.example.com: Name or service not known\r\n",
			want: exit.SSHNameUnresolved,
		},
		{
			name: "name_without_an_address",
			log:  "ssh: Could not resolve hostname web1.example.com: No address associated with hostname\r\n",
			want: exit.SSHNameUnresolved,
		},
		{
			name:  "network_unreachable",
			log:   "debug1: Connecting to 2001:db8::20 [2001:db8::20] port 22.\r\ndebug1: connect to address 2001:db8::20 port 22: Network is unreachable\r\nssh: connect to host 2001:db8::20 port 22: Network is unreachable\r\n",
			want:  exit.SSHUnreachable,
			cause: "2001:db8::20 (IPv6)",
		},
		{
			name:  "no_route",
			log:   "debug1: Connecting to 203.0.113.10 [203.0.113.10] port 22.\r\ndebug1: connect to address 203.0.113.10 port 22: No route to host\r\nssh: connect to host 203.0.113.10 port 22: No route to host\r\n",
			want:  exit.SSHUnreachable,
			cause: "203.0.113.10 (IPv4)",
		},
		{
			name: "address_family_of_the_name_not_available",
			log:  "ssh: Could not resolve hostname db1.example.com: Address family for hostname not supported\r\n",
			want: exit.SSHUnreachable,
		},
		{
			name: "unknown_host_key",
			log:  logIdentified + "No ED25519 host key is known for [203.0.113.10]:2222 and you have requested strict checking.\r\nHost key verification failed.\r\n",
			want: exit.SSHHostKeyUnknown,
		},
		{
			name: "changed_host_key",
			log:  logIdentified + "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\n@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\r\n@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\r\nIT IS POSSIBLE THAT SOMEONE IS DOING SOMETHING NASTY!\r\nOffending ED25519 key in /project/.starshift/known_hosts:1\r\nHost key for 203.0.113.10 has changed and you have requested strict checking.\r\nHost key verification failed.\r\n",
			want: exit.SSHHostKeyChanged,
		},
		{
			name: "revoked_host_key",
			log:  logIdentified + "@       WARNING: REVOKED HOST KEY DETECTED!               @\r\nThe ED25519 host key for 203.0.113.10 is marked as revoked.\r\nED25519 host key for 203.0.113.10 was revoked and you have requested strict checking.\r\nHost key verification failed.\r\n",
			want: exit.SSHHostKeyRevoked,
		},
		{
			name: "key_rejected",
			log:  logIdentified + "deploy@203.0.113.10: Permission denied (publickey).\r\n",
			want: exit.SSHAuthentication,
		},
		{
			name: "too_many_keys_offered",
			log:  logIdentified + "Received disconnect from 203.0.113.10 port 22:2: Too many authentication failures\r\nDisconnected from 203.0.113.10 port 22\r\n",
			want: exit.SSHAuthentication,
		},
		{
			name: "control_socket_path_too_long",
			log:  logIdentified + "unix_listener: path \"c1.KxeWExu1BZYf1CC6\" too long for Unix domain socket\r\n",
			want: exit.SSHControlSocket,
		},
		{
			name: "control_socket_exists",
			log:  logIdentified + "ControlSocket c1 already exists, disabling multiplexing\r\n",
			want: exit.SSHControlSocket,
		},
		// The failures that are not classified.
		{
			name:  "closed_after_the_identification",
			log:   logIdentified + "Connection closed by 203.0.113.10 port 22\r\n",
			want:  exit.SSHUnclassified,
			cause: "Connection closed by 203.0.113.10 port 22",
		},
		{
			name:  "closed_at_an_unknown_moment",
			log:   "Connection closed by 203.0.113.10 port 22\r\n",
			want:  exit.SSHUnclassified,
			cause: "Connection closed by 203.0.113.10 port 22",
		},
		{
			name: "name_resolution_with_another_text",
			log:  "ssh: Could not resolve hostname web1.example.com: System error\r\n",
			want: exit.SSHUnclassified,
		},
		{
			name: "connect_with_another_text",
			log:  "ssh: connect to host 203.0.113.10 port 22: Permission denied\r\n",
			want: exit.SSHUnclassified,
		},
		{
			name: "host_key_verification_with_another_text",
			log:  "No matching host key fingerprint found in DNS.\r\nHost key verification failed.\r\n",
			want: exit.SSHUnclassified,
		},
		{
			name: "identity_file_that_cannot_be_read",
			log:  "Load key \"/home/operator/.ssh/deploy\": Permission denied\r\n",
			want: exit.SSHUnclassified,
		},
		{
			name: "nothing_printed",
			log:  "",
			want: exit.SSHUnclassified,
		},
		{
			name: "debug_lines_only",
			log:  "debug1: Connection refused\r\ndebug1: Permission denied (publickey).\r\n",
			want: exit.SSHUnclassified,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := diagnose(parseClientText([]byte(test.log)), Settings{Profile: ProfileIsolated}, Server{Name: "web1"}.own())
			if got.code != test.want || got.transient != test.transient {
				t.Errorf("diagnose: got the code %s and transient %t, want %s and %t", got.code, got.transient, test.want, test.transient)
			}
			if got.reason == "" || got.cause == "" || !strings.Contains(got.cause, test.cause) {
				t.Errorf("diagnose: got the reason %q and the cause %q, want both, and %q in the cause", got.reason, got.cause, test.cause)
			}
			e := structured(t, got.structured("web1", 1))
			if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" || !strings.Contains(e.Message, "web1") {
				t.Errorf("error: got %+v, want the code %s, the class %d and the server web1", e, test.want, exit.Refused)
			}
			if declaration, ok := exit.LookupCode(e.Code); !ok || !slices.Contains(declaration.Classes, e.Class) {
				t.Errorf("error: got the code %s with the class %d, want a declared code and one of its classes", e.Code, e.Class)
			}
		})
	}
}

// Spec: HST-038
func TestDiagnose_ConnectTimeout(t *testing.T) {
	log := []byte("ssh: connect to host 203.0.113.10 port 22: Connection timed out\r\n")
	tests := []struct {
		name    string
		timeout time.Duration
		want    string
	}{
		{name: "default", timeout: 0, want: "connection timed out after 15s"},
		{name: "three_seconds", timeout: 3 * time.Second, want: "connection timed out after 3s"},
		{name: "two_minutes", timeout: 2 * time.Minute, want: "connection timed out after 2m"},
		{name: "part_of_a_second", timeout: 1500 * time.Millisecond, want: "connection timed out after 2s"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := diagnose(parseClientText(log), Settings{Profile: ProfileIsolated, ConnectTimeout: test.timeout}, Server{Name: "web1"}.own())
			if got.code != exit.SSHTimeout || !strings.Contains(got.cause, test.want) || !strings.Contains(got.cause, "--connect-timeout") {
				t.Errorf("diagnose: got the code %s and the cause %q, want %s, %q and the option --connect-timeout", got.code, got.cause, exit.SSHTimeout, test.want)
			}
		})
	}
}

func TestParseClientText(t *testing.T) {
	log := "debug1: Connecting to web1.example.com [2001:db8::20] port 22.\r\n" +
		"debug1: connect to address 2001:db8::20 port 22: Connection refused\r\n" +
		"debug1: Connecting to web1.example.com [203.0.113.10] port 22.\r\n" +
		"OpenSSH_9.6 is no version line without a library\r\n" +
		"debug2: fd 3 setting O_NONBLOCK\n" +
		"debug3: something\r\n" +
		"\r\n" +
		"debug: not a debug line of the client\r\n" +
		"debug4: neither\r\n" +
		"Authenticated to web1.example.com ([203.0.113.10]:22) using \"publickey\".\r\n"
	text := parseClientText([]byte(log))
	wantMessages := []string{"OpenSSH_9.6 is no version line without a library", "debug: not a debug line of the client", "debug4: neither", "Authenticated to web1.example.com ([203.0.113.10]:22) using \"publickey\"."}
	if !slices.Equal(text.messages, wantMessages) {
		t.Errorf("messages: got %q, want %q", text.messages, wantMessages)
	}
	if len(text.debug) != 5 || text.debug[3] != "fd 3 setting O_NONBLOCK" {
		t.Errorf("debug lines: got %q, want 5 lines without their prefix", text.debug)
	}
	if address, ok := text.address(); !ok || address.String() != "203.0.113.10" || family(address) != "IPv4" {
		t.Errorf("address: got %v, %t, want the address that was tried last, 203.0.113.10", address, ok)
	}
	if !text.says("Authenticated to") || text.says("Connection refused") || !text.reached("Connecting to") || text.reached("Authenticated") {
		t.Errorf("says and reached: got a debug line taken for a message or a message for a debug line")
	}

	tests := []struct {
		name string
		log  string
		want string
	}{
		{name: "address_that_failed_last", log: "debug1: Connecting to db1 [203.0.113.10] port 22.\r\ndebug1: connect to address 2001:db8::20 port 22: Network is unreachable\r\n", want: "2001:db8::20"},
		{name: "no_address", log: "debug1: Executing proxy command: exec proxy\r\n", want: ""},
		{name: "no_valid_address", log: "debug1: Connecting to db1 [not an address] port 22.\r\n", want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			address, ok := parseClientText([]byte(test.log)).address()
			if got := address.String(); (test.want == "") == ok || (ok && got != test.want) {
				t.Errorf("address: got %s, %t, want %q", got, ok, test.want)
			}
		})
	}

	long := parseClientText([]byte(strings.Repeat("a line of the client\x1b[31m\r\n", 100)))
	if shown := long.shown(); len(shown) > 2*shownTextLimit || strings.ContainsAny(shown, "\x1b\r\n") || !strings.HasSuffix(shown, "...\"") {
		t.Errorf("shown text: got %d bytes, %q, want a shortened text on one line without control characters", len(shown), shown)
	}
}

func TestSpell(t *testing.T) {
	tests := []struct {
		duration time.Duration
		want     string
	}{
		{duration: 0, want: "0s"},
		{duration: -time.Second, want: "0s"},
		{duration: 300 * time.Millisecond, want: "300ms"},
		{duration: time.Second, want: "1s"},
		{duration: 15 * time.Second, want: "15s"},
		{duration: 90 * time.Second, want: "1m30s"},
		{duration: 5 * time.Minute, want: "5m"},
		{duration: 10 * time.Minute, want: "10m"},
		{duration: time.Hour + 500*time.Millisecond, want: "1h500ms"},
		{duration: 25 * time.Hour, want: "25h"},
		{duration: time.Microsecond, want: "0s"},
	}
	for _, test := range tests {
		t.Run(test.want, func(t *testing.T) {
			if got := spell(test.duration); got != test.want {
				t.Errorf("spell(%d): got %q, want %q", test.duration, got, test.want)
			}
		})
	}
}
