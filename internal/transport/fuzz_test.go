package transport

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
)

// FuzzConfiguration gives arbitrary values to every field of a server
// entry. A value is refused as an invalid configuration, or it reaches
// the generated file and the argument list as exactly one argument: it
// adds no line, no directive and no option, and OpenSSH reads back what
// was given.
//
// Spec: HST-014, SEC-016
func FuzzConfiguration(f *testing.F) {
	f.Add("web1", "203.0.113.10", "deploy", 22, "/home/operator/.ssh/deploy", false)
	f.Add("db1", "2001:db8::20", "", 0, "", false)
	f.Add("web1", "prod-web1", "deploy", 2222, "~/keys/deploy key 100%", true)
	f.Add("web1", "-oProxyCommand=id", "deploy", 22, "", true)
	f.Add("web1", "web1.example.com; reboot", "deploy", 22, "", true)
	f.Add("web1", "web1\n    ProxyCommand touch /tmp/marker", "deploy", 22, "", false)
	f.Add("web1", "web1", "deploy%h", 22, "", false)
	f.Add("web1", "web1", "deploy\nProxyCommand id", 22, "", false)
	f.Add("web1", "web1", "-l", 70000, "", false)
	f.Add("web1", "web1", "deploy", 22, "/keys/a\"\n    ProxyCommand touch /tmp/marker\n#\"", true)
	f.Add("web1", "web1", "deploy", 22, `/keys/a\`, true)
	f.Add("web1", "web1", "deploy", 22, `/keys/a\"b`, true)
	f.Add("web1", "web1", "deploy", 22, `/keys/a\\" ProxyCommand id "`, true)
	f.Add("web1", "web1", "deploy", 22, "/keys/' # %% %h ${HOME} $HOME", true)
	f.Add("web1", "web1", "deploy", 22, "~/", false)
	f.Add("web1\n# x", "*", "deploy", 22, "none", false)
	f.Add("all", "!web1,web2", "root", -1, "-F/etc/passwd", true)

	f.Fuzz(func(t *testing.T, name, host, user string, port int, identityFile string, isolated bool) {
		settings := Settings{Profile: ProfileOperator}
		if isolated {
			settings.Profile = ProfileIsolated
		}
		server := Server{Name: name, Host: host, User: user, Port: port, IdentityFile: identityFile}
		configuration, err := NewConfiguration(settings, []Server{server})
		if err != nil {
			var e *exit.StructuredError
			if !errors.As(err, &e) || e.Class != exit.InvalidConfiguration {
				t.Fatalf("refused server %+v: got the error %v, want an invalid configuration", server, err)
			}
			return
		}

		directives, err := parseConfiguration(configuration.Content())
		if err != nil {
			t.Fatalf("generated file for %+v: got the error %v, want a file that OpenSSH reads as written", server, err)
		}
		want := []directive{{"Host", []string{"*"}}}
		want = append(want, wantEnforced(false, "15")...)
		want = append(want, directive{"Host", []string{host}})
		if user != "" {
			want = append(want, directive{"User", []string{user}})
		}
		if port != 0 {
			want = append(want, directive{"Port", []string{strconv.Itoa(port)}})
		}
		switch {
		case identityFile != "":
			want = append(want,
				directive{"IdentityFile", []string{strings.ReplaceAll(identityFile, "%", "%%")}},
				directive{"IdentitiesOnly", []string{"yes"}},
			)
		case isolated:
			want = append(want, directive{"IdentityFile", []string{"none"}})
		}
		if !isolated {
			want = append(want, directive{"Match", []string{"all"}}, directive{"Include", []string{"/etc/ssh/ssh_config"}})
		}
		if !sameDirectives(directives, want) {
			t.Fatalf("generated file for %+v: got %v, want %v", server, directives, want)
		}

		// What the validation accepted has the form that keeps a value in
		// its place.
		if host == "" || host[0] == '-' || strings.ContainsAny(host, " \t\r\n\x00*?!,@%\"'#=/\\[]") {
			t.Errorf("accepted host %q: want none that is empty, starts with a hyphen or holds a character with a meaning for OpenSSH", host)
		}
		if strings.HasPrefix(user, "-") || strings.ContainsAny(user, " \t\r\n\x00%@\"'#=") {
			t.Errorf("accepted user %q: want none that starts with a hyphen or holds a character with a meaning for OpenSSH", user)
		}
		if port < 0 || port > 65535 {
			t.Errorf("accepted port %d: want one from 1 to 65535, or none", port)
		}
		if isolated && user == "" {
			t.Error("accepted server without user: want none with the isolated profile")
		}

		for _, purpose := range []Purpose{PurposeResolve, PurposeConnect} {
			arguments, err := configuration.Arguments(exampleFile, name, purpose)
			if err != nil {
				t.Fatalf("Arguments: got the error %v, want none", err)
			}
			fixed := append([]string{"-F", exampleFile}, wantCommandLine(false)...)
			if purpose == PurposeResolve {
				fixed = append([]string{"-G"}, fixed...)
			}
			if want := append(fixed, "--", host); !slices.Equal(arguments, want) {
				t.Fatalf("arguments for %+v: got %q, want %q", server, arguments, want)
			}
		}
	})
}

// FuzzConnectTimeout gives arbitrary durations to the time limit of a
// connection. A duration is refused as a usage error, or the generated
// file holds a whole number of seconds from 1 to 300 that is not shorter
// than the duration.
//
// Spec: HST-012
func FuzzConnectTimeout(f *testing.F) {
	for _, seed := range []time.Duration{0, 1, time.Second, 1500 * time.Millisecond, 15 * time.Second, 5 * time.Minute, 5*time.Minute + 1, -time.Second, 1<<63 - 1, -1 << 63} {
		f.Add(int64(seed))
	}
	f.Fuzz(func(t *testing.T, nanoseconds int64) {
		timeout := time.Duration(nanoseconds)
		configuration, err := NewConfiguration(Settings{Profile: ProfileIsolated, ConnectTimeout: timeout}, nil)
		if err != nil {
			var e *exit.StructuredError
			if !errors.As(err, &e) || e.Class != exit.Usage {
				t.Fatalf("refused duration %s: got the error %v, want a usage error", timeout, err)
			}
			if timeout == 0 || (timeout >= time.Second && timeout <= 5*time.Minute) {
				t.Fatalf("duration %s: got a refusal, want it accepted", timeout)
			}
			return
		}
		directives, err := parseConfiguration(configuration.Content())
		if err != nil {
			t.Fatalf("generated file: got the error %v", err)
		}
		text := value(directives, "ConnectTimeout")
		seconds, err := strconv.Atoi(text)
		if err != nil || seconds < 1 || seconds > 300 {
			t.Fatalf("ConnectTimeout for %s: got %q, want a whole number from 1 to 300", timeout, text)
		}
		if limit := time.Duration(seconds) * time.Second; timeout != 0 && (limit < timeout || limit-timeout >= time.Second) {
			t.Fatalf("ConnectTimeout for %s: got %d, want the duration with a part of a second counted as a whole one", timeout, seconds)
		}
	})
}

// FuzzArgumentsFile gives arbitrary paths as the generated file. A path
// is refused, or it is absolute and follows -F as one argument.
//
// Spec: SEC-016
func FuzzArgumentsFile(f *testing.F) {
	for _, seed := range []string{exampleFile, "", "ssh_config", "-F", "-oProxyCommand=id", "/tmp/a b", "/tmp/a\x00b", "~/ssh_config", "none"} {
		f.Add(seed)
	}
	configuration, err := NewConfiguration(Settings{Profile: ProfileOperator}, []Server{{Name: "web1", Host: "203.0.113.10"}})
	if err != nil {
		f.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	f.Fuzz(func(t *testing.T, file string) {
		arguments, err := configuration.Arguments(file, "web1", PurposeConnect)
		if err != nil {
			return
		}
		if !strings.HasPrefix(file, "/") || strings.ContainsRune(file, 0) {
			t.Fatalf("accepted file %q: want only an absolute path without a NUL character", file)
		}
		if i := slices.Index(arguments, "-F"); i != 0 || arguments[1] != file {
			t.Fatalf("arguments for the file %q: got %q, want -F and the file first", file, arguments)
		}
		if n := len(arguments); arguments[n-2] != "--" || arguments[n-1] != "203.0.113.10" {
			t.Fatalf("arguments for the file %q: got %q, want them to end with -- and the destination", file, arguments)
		}
	})
}

// FuzzParseVersion gives arbitrary text as the output of the client. The
// parser ends without a failure, and a version that it reports stands in
// the text.
func FuzzParseVersion(f *testing.F) {
	for _, seed := range []string{
		"OpenSSH_8.9p1 Ubuntu-3ubuntu0.10, OpenSSL 3.0.2 15 Mar 2022\n",
		"OpenSSH_10.7p2, OpenSSL 3.5.5 27 Jan 2026\n",
		"OpenSSH_9.9, LibreSSL 4.0.0\n",
		"OpenSSH_for_Windows_9.5p1, LibreSSL 3.8.2\n",
		"Dropbear v2022.83\n",
		"OpenSSH_",
		"OpenSSH_9.",
		"OpenSSH_99999999999999999999.1",
		"\nOpenSSH_1.2\n",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, output string) {
		version, ok := ParseVersion(output)
		if !ok {
			if version != (Version{}) {
				t.Fatalf("ParseVersion(%q): got %v without success, want the zero value", output, version)
			}
			return
		}
		if version.Major < 0 || version.Major > 9999 || version.Minor < 0 || version.Minor > 9999 {
			t.Fatalf("ParseVersion(%q): got %v, want numbers of one to four digits", output, version)
		}
		if !strings.Contains(output, versionPrefix) {
			t.Fatalf("ParseVersion(%q): got %v, want no version for text that does not name OpenSSH", output, version)
		}
	})
}

// FuzzParseProfile gives arbitrary text as the name of a profile. Only
// the two names are accepted, and an accepted name is reproduced.
//
// Spec: HST-010
func FuzzParseProfile(f *testing.F) {
	for _, seed := range []string{"operator", "isolated", "", "private", "Operator", "isolated\n", "operator "} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, name string) {
		profile, ok := ParseProfile(name)
		if ok != (name == "operator" || name == "isolated") {
			t.Fatalf("ParseProfile(%q): got %t, want only operator and isolated accepted", name, ok)
		}
		if ok && profile.String() != name {
			t.Fatalf("ParseProfile(%q): got the profile %s", name, profile)
		}
		if !ok && profile.valid() {
			t.Fatalf("ParseProfile(%q): got the profile %s without success", name, profile)
		}
	})
}

// FuzzDiagnose gives arbitrary text as the log of a client that failed.
// The classification ends without a failure, gives a declared code, and
// marks as transient only the four failures that are retried. A text
// without a message of the client is never classified.
//
// Spec: HST-040
func FuzzDiagnose(f *testing.F) {
	for _, seed := range []string{
		"",
		refusedLog,
		deniedLog,
		establishedLog + "Connection closed by 203.0.113.10 port 22\r\n",
		"ssh: Could not resolve hostname web1.example.com: Temporary failure in name resolution\r\n",
		"ssh: Could not resolve hostname web1.example.com: Name or service not known\r\n",
		"ssh: connect to host 2001:db8::20 port 22: Network is unreachable\r\n",
		"Connection timed out during banner exchange\r\nConnection to 203.0.113.10 port 22 timed out\r\n",
		"No ED25519 host key is known for [203.0.113.10]:2222 and you have requested strict checking.\r\nHost key verification failed.\r\n",
		"Host key for 203.0.113.10 has changed and you have requested strict checking.\r\n",
		"ED25519 host key for 203.0.113.10 was revoked and you have requested strict checking.\r\n",
		"ControlSocket c1 already exists, disabling multiplexing\r\n",
		"debug1: Connecting to db1 [not an address] port 22.\r\ndebug1: connect to address  port 22: x\r\n",
		"debug1: \r\ndebug2:\r\ndebug9: x\r\n\r\r\n",
		"debug1: Connection refused\r\n",
		"\x00\xff\x1b[31m",
	} {
		f.Add(seed)
	}
	retried := []exit.Code{exit.SSHNameTemporary, exit.SSHRefused, exit.SSHTimeout, exit.SSHClosedEarly}
	f.Fuzz(func(t *testing.T, log string) {
		text := parseClientText([]byte(log))
		got := diagnose(text, Settings{Profile: ProfileIsolated})
		if _, declared := exit.LookupCode(got.code); !declared {
			t.Fatalf("diagnose(%q): got the code %q, want a declared code", log, got.code)
		}
		if got.transient != slices.Contains(retried, got.code) {
			t.Fatalf("diagnose(%q): got the code %s and transient %t, want only the four retried failures as transient", log, got.code, got.transient)
		}
		if len(text.messages) == 0 && got.code != exit.SSHUnclassified {
			t.Fatalf("diagnose(%q): got the code %s for a text without a message, want %s", log, got.code, exit.SSHUnclassified)
		}
		if got.reason == "" || got.cause == "" {
			t.Fatalf("diagnose(%q): got the reason %q and the cause %q, want both", log, got.reason, got.cause)
		}
		e := got.structured("web1", 4)
		if e.Code != got.code || e.Class != exit.Refused || e.Message == "" || len(e.Next) == 0 {
			t.Fatalf("diagnose(%q): got the error %+v, want the code %s with a message and a next action", log, e, got.code)
		}
		if shown := text.shown(); strings.ContainsFunc(shown, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			t.Fatalf("shown text of %q: got %q, want no control character", log, shown)
		}
		if address, ok := text.address(); ok && !address.IsValid() {
			t.Fatalf("address of %q: got an address that is not valid", log)
		}
	})
}

// FuzzParseMasterPID gives arbitrary text as the answer of a master to a
// check. A process identifier that is read stands in the text and is
// that of a process other than the first.
func FuzzParseMasterPID(f *testing.F) {
	for _, seed := range []string{
		"Master running (pid=1368931)\r\n",
		"Master running (pid=1)\r\n",
		"Master running (pid=-5)\r\n",
		"Master running (pid=99999999999999999999)\r\n",
		"Master running (pid=",
		"Control socket connect(c1): No such file or directory\r\n",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, output string) {
		pid, ok := parseMasterPID(output)
		if !ok {
			if pid != 0 {
				t.Fatalf("parseMasterPID(%q): got %d without success, want 0", output, pid)
			}
			return
		}
		if pid < 2 || !strings.Contains(output, masterRunning) || !strings.Contains(output, strconv.Itoa(pid)+")") {
			t.Fatalf("parseMasterPID(%q): got %d, want a process identifier above 1 that the text holds", output, pid)
		}
	})
}

// FuzzNewCommand gives arbitrary text as a remote command. An accepted
// text is kept unchanged and holds only printable ASCII characters, so
// that it is one argument of the client and one line for the server.
//
// Spec: HST-036
func FuzzNewCommand(f *testing.F) {
	for _, seed := range []string{"bash -s", exampleCommand, "", " ", "a\nb", "a\x00b", "-V", "café", strings.Repeat("a", 4097)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		command, err := NewCommand(constantText(text))
		if err != nil {
			if command.String() != "" {
				t.Fatalf("NewCommand(%q): got %q with an error, want no command", text, command)
			}
			return
		}
		if command.String() != text || text == "" || len(text) > 4096 {
			t.Fatalf("NewCommand(%q): got %q, want the text unchanged and 1 to 4096 characters", text, command)
		}
		if strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' }) {
			t.Fatalf("NewCommand(%q): got it accepted, want only printable ASCII characters", text)
		}
	})
}
