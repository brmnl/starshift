//go:build integration

package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// The tests of this file run the command server trust against the test
// server, a container on the loopback address of the machine, with the
// OpenSSH client of the machine. Every invocation uses the isolated
// profile and folders of its test, so no file of the account that runs
// the tests is read or written.

// trustedServer is the test server as the tests of server trust see it.
type trustedServer struct {
	server *testserver.Server
	// key is the host key of the server, read from the container and not
	// from a connection, and name its lookup name.
	key  transport.HostKey
	name string
	// runtimes holds the runtime folders of the sites of the tests.
	runtimes []string
}

// site returns a site whose project has the test server as its one
// server, web1, and whose search path is that of the machine, so that the
// OpenSSH client of the machine is found. recorded is the content of the
// project file, and none when it is empty.
func (ts *trustedServer) site(t *testing.T, recorded string) *site {
	t.Helper()
	configuration := "version: 1\nproject: myapp\nimage: registry.example.com/myapp/web\nservers:\n  web1:\n" +
		"    host: " + ts.server.Address + "\n    user: " + ts.server.Account + "\n    port: " + strconv.Itoa(ts.server.Port) + "\n" +
		"    identity:\n      file: " + ts.server.IdentityFile + "\nservices:\n  web:\n    port: 8080\n"
	files := map[string]string{"starshift.yaml": configuration}
	if recorded != "" {
		files[".starshift/known_hosts"] = recorded
	}
	s := newSite(t, files, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	ts.runtimes = append(ts.runtimes, s.runtime)
	return s
}

// connect opens a shared connection to the test server with the trust
// sources of the project of the site alone, runs nothing on it and closes
// it. It returns the host key that the client accepted.
func (ts *trustedServer) connect(t *testing.T, s *site) (transport.VerifiedKey, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	environment := transport.NewEnvironment(func(name string) string { return s.env[name] })
	client, err := transport.FindClient(ctx, environment)
	if err != nil {
		t.Fatalf("FindClient: got error %v, want the OpenSSH client of the machine", err)
	}
	configuration, err := transport.NewConfiguration(transport.Settings{Profile: transport.ProfileIsolated}, []transport.Server{{
		Name: "web1", Host: ts.server.Address, User: ts.server.Account, Port: ts.server.Port, IdentityFile: ts.server.IdentityFile,
	}})
	if err != nil {
		t.Fatalf("NewConfiguration: got error %v, want none", err)
	}
	runtime, err := transport.NewRuntimeDir(environment)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got error %v, want none", err)
	}
	file, err := configuration.Write(runtime)
	if err != nil {
		t.Fatalf("Write: got error %v, want none", err)
	}
	project, err := transport.NewProjectTrust(s.project)
	if err != nil {
		t.Fatalf("NewProjectTrust: got error %v, want none", err)
	}
	trust, err := transport.NewTrust(project, "", nil, runtime)
	if err != nil {
		t.Fatalf("NewTrust: got error %v, want none", err)
	}
	dialer, err := transport.NewDialer(transport.DialerOptions{
		Client: client, Environment: environment, Configuration: configuration, File: file, RuntimeDir: runtime, Trust: trust,
	})
	if err != nil {
		t.Fatalf("NewDialer: got error %v, want none", err)
	}
	defer func() {
		if err := dialer.Close(context.Background()); err != nil {
			t.Errorf("Close of the dialer: got error %v, want none", err)
		}
	}()
	connection, err := dialer.Connect(ctx, transport.Target{Server: "web1"})
	if err != nil {
		return transport.VerifiedKey{}, err
	}
	accepted, _ := connection.HostKey()
	return accepted, nil
}

// Spec: HST-022, HST-023, HST-025, HST-026, HST-029, HST-030, HST-031
func TestIntegrationServerTrust(t *testing.T) {
	ctx := context.Background()
	server := testserver.Start(ctx, t, testserver.EngineMinimum)
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	ts := &trustedServer{server: server, key: key, name: "[" + server.Address + "]:" + strconv.Itoa(server.Port)}
	line := knownHostsLine(ts.name, key, "web1")
	other := hostKey(t, 7)
	stale := knownHostsLine(ts.name, other, "web1")

	// refused reports that a connection is ended at the check of the host
	// key, with the given code.
	refused := func(t *testing.T, s *site, want exit.Code) {
		t.Helper()
		if _, err := ts.connect(t, s); codeOf(err) != string(want) {
			t.Errorf("connection with the trust of the project: got the error %v, want %s", err, want)
		}
	}
	// accepted reports that a connection is opened, with the host key of
	// the server from the given line of the project file.
	accepted := func(t *testing.T, s *site, line int) {
		t.Helper()
		got, err := ts.connect(t, s)
		if err != nil {
			t.Fatalf("connection with the trust of the project: got the error %v, want a connection", err)
		}
		if got.Fingerprint != key.Fingerprint() || got.Source != "the project file .starshift/known_hosts" || got.Line != line {
			t.Errorf("accepted host key: got %+v, want the key of the server from line %d of the project file", got, line)
		}
	}
	// check compares the outcome of one run and the project file after it.
	check := func(t *testing.T, s *site, got result, wantClass exit.Class, wantCode exit.Code, wantFile string) {
		t.Helper()
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("run: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if content, _ := s.projectFile(); content != wantFile {
			t.Errorf("project file after the run: got %q, want %q", content, wantFile)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if entries, err := os.ReadDir(s.home); err != nil || len(entries) != 0 {
			t.Errorf("home directory of the test: got %d entries and error %v, want nothing written", len(entries), err)
		}
	}

	t.Run("new_server_with_its_fingerprint", func(t *testing.T) {
		s := ts.site(t, "")
		// Before the command the server is not trusted.
		refused(t, s, exit.SSHHostKeyUnknown)
		got := s.run(invocation{args: []string{"server", "trust", "--fingerprint", key.Fingerprint()}, clock: true})
		check(t, s, got, exit.Success, "", line)
		if !strings.Contains(got.stdout, "web1: recorded, confirmed by a given fingerprint\n") || !strings.Contains(got.stdout, key.Fingerprint()) {
			t.Errorf("standard output: got %q, want the server as recorded with the fingerprint of its key", got.stdout)
		}
		// Afterwards a connection is opened, and the key comes from the
		// project file.
		accepted(t, s, 1)
		if names, err := filepath.Glob(filepath.Join(s.project, ".starshift", "*")); err != nil || len(names) != 2 {
			t.Errorf("folder .starshift: got %q and error %v, want the project file and the lock file", names, err)
		}

		// A second run finds the server trusted and changes nothing.
		again := s.run(invocation{args: []string{"server", "trust"}, clock: true})
		check(t, s, again, exit.Success, "", line)
		if !strings.Contains(again.stdout, "web1: trusted\n") {
			t.Errorf("standard output of the second run: got %q, want the server as trusted", again.stdout)
		}
	})

	t.Run("new_server_on_a_terminal", func(t *testing.T) {
		s := ts.site(t, "")
		declined := s.run(invocation{args: []string{"server", "trust"}, terminal: true, answers: "y\n", clock: true})
		check(t, s, declined, exit.Refused, exit.ConfirmationDeclined, "")
		for _, want := range []string{"Server web1 at " + server.Address + " port " + strconv.Itoa(server.Port) + " offers these host keys:", "  " + key.Type() + "  " + key.Fingerprint() + "\n"} {
			if !strings.Contains(declined.stderr, want) {
				t.Errorf("standard error: got %q, want it to contain %q", declined.stderr, want)
			}
		}
		refused(t, s, exit.SSHHostKeyUnknown)

		confirmed := s.run(invocation{args: []string{"server", "trust"}, terminal: true, answers: "yes\n", clock: true})
		check(t, s, confirmed, exit.Success, "", line)
		accepted(t, s, 1)
	})

	t.Run("new_server_without_a_terminal", func(t *testing.T) {
		s := ts.site(t, "")
		got := s.run(invocation{args: []string{"server", "trust"}, clock: true})
		check(t, s, got, exit.Refused, exit.ConfirmationRequired, "")
		if !strings.Contains(got.stderr, key.Fingerprint()) {
			t.Errorf("standard error: got %q, want the fingerprint that the server offers", got.stderr)
		}
		refused(t, s, exit.SSHHostKeyUnknown)
	})

	t.Run("new_server_accepted_without_comparison", func(t *testing.T) {
		s := ts.site(t, "")
		got := s.run(invocation{args: []string{"server", "trust", "--accept-new", "--output", "json"}, clock: true})
		check(t, s, got, exit.Success, "", line)
		if !strings.Contains(got.stderr, "Warning: the host keys of the server web1 were recorded without verification: "+key.Type()+" "+key.Fingerprint()) {
			t.Errorf("standard error: got %q, want the warning with the recorded fingerprint", got.stderr)
		}
		doc := decode(t, got.stdout)
		if doc["schema"] != "server-trust/v1" || doc["changed"] != true || doc["outcome"] != "succeeded" {
			t.Errorf("document: got the schema %v, changed %v and the outcome %v, want server-trust/v1, true and succeeded", doc["schema"], doc["changed"], doc["outcome"])
		}
		accepted(t, s, 1)
	})

	t.Run("fingerprint_that_does_not_match", func(t *testing.T) {
		s := ts.site(t, "")
		got := s.run(invocation{args: []string{"server", "trust", "--fingerprint", other.Fingerprint()}, clock: true})
		check(t, s, got, exit.Refused, exit.TrustFingerprintMismatch, "")
		if !strings.Contains(got.stderr, key.Fingerprint()) {
			t.Errorf("standard error: got %q, want the fingerprint that the server offers", got.stderr)
		}
		refused(t, s, exit.SSHHostKeyUnknown)
	})

	t.Run("changed_key", func(t *testing.T) {
		// The project recorded another key for the address, as for a
		// server that was reinstalled since. A further line stays.
		further := knownHostsLine("other.example.com", other, "other")
		s := ts.site(t, stale+further)
		refused(t, s, exit.SSHHostKeyChanged)

		for name, args := range map[string][]string{
			"without_replace":                     {"server", "trust"},
			"with_its_fingerprint_and_no_replace": {"server", "trust", "--fingerprint", key.Fingerprint()},
			"with_accept_new":                     {"server", "trust", "--accept-new"},
		} {
			got := s.run(invocation{args: args, clock: true})
			check(t, s, got, exit.Refused, exit.SSHHostKeyChanged, stale+further)
			for _, want := range []string{"--replace", key.Fingerprint(), other.Fingerprint(), "the project file .starshift/known_hosts, line 1"} {
				if !strings.Contains(got.stderr, want) {
					t.Errorf("standard error of the run %s: got %q, want it to contain %q", name, got.stderr, want)
				}
			}
		}
		wrong := s.run(invocation{args: []string{"server", "trust", "--replace", "--fingerprint", other.Fingerprint()}, clock: true})
		check(t, s, wrong, exit.Refused, exit.TrustFingerprintMismatch, stale+further)
		refused(t, s, exit.SSHHostKeyChanged)

		replaced := s.run(invocation{args: []string{"server", "trust", "--replace", "--fingerprint", key.Fingerprint()}, clock: true})
		check(t, s, replaced, exit.Success, "", further+line)
		if !strings.Contains(replaced.stdout, "web1: replaced, confirmed by a given fingerprint\n") {
			t.Errorf("standard output: got %q, want the server as replaced", replaced.stdout)
		}
		accepted(t, s, 2)
	})

	// Case HST-011-2, with the OpenSSH client of the machine: the server
	// accepts no connection or answers nothing, the client waits for it,
	// and the signal ends the wait. Nothing is left on the machine, and
	// the project file is unchanged.
	t.Run("signal_while_the_server_does_not_answer", func(t *testing.T) {
		further := knownHostsLine("other.example.com", other, "other")
		s := ts.site(t, further)
		server.Pause(ctx, t)

		// The client waits for the server when its log, which lies in the
		// runtime directory of the invocation, states the connection.
		ready, watched := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(watched)
			deadline := time.Now().Add(time.Minute)
			for time.Now().Before(deadline) {
				logs, err := filepath.Glob(filepath.Join(s.runtime, "starshift", "*", "*.log"))
				if err != nil {
					break
				}
				for _, name := range logs {
					content, err := os.ReadFile(name) //nolint:gosec // The file lies in a temporary directory of the test.
					if err == nil && strings.Contains(string(content), "Connecting to "+server.Address) {
						close(ready)
						return
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("log of the client: got no connection attempt within a minute, want one to the paused server")
			close(ready)
		}()
		got := s.run(invocation{ //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
			args: []string{"server", "trust", "--accept-new", "--connect-timeout", "2m"}, clock: true,
			signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready},
		})
		<-watched
		check(t, s, got, exit.Interrupted, exit.InterruptedSignal, further)
		for _, want := range []string{
			"SIGINT received: stopping in an orderly way; a second signal ends starshift at once\n",
			"the signal SIGINT was received while the host keys of the server web1 were being read",
		} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("standard error: got %q, want it to contain %q", got.stderr, want)
			}
		}
		if want := "web1: not trusted (interrupted.signal)\n.starshift/known_hosts trusts 0 of 1 selected server.\n"; got.stdout != want {
			t.Errorf("standard output: got %q, want %q", got.stdout, want)
		}
		if names, err := filepath.Glob(filepath.Join(s.project, ".starshift", "*")); err != nil || len(names) != 1 {
			t.Errorf("folder .starshift: got %q and error %v, want the project file alone: no change was begun", names, err)
		}

		// The same command, run again when the server answers, completes.
		server.Resume(ctx, t)
		again := s.run(invocation{args: []string{"server", "trust", "--accept-new"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own, as the main function gives it one.
		check(t, s, again, exit.Success, "", further+line)
		accepted(t, s, 2)
	})

	// Nothing of the client stays behind: no process whose arguments name
	// a file in a runtime folder of these tests still runs. Every client
	// that an invocation starts is given such a file.
	t.Run("no_process_left", func(t *testing.T) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Skipf("read the process table: %v", err)
		}
		for _, entry := range entries {
			if _, err := strconv.Atoi(entry.Name()); err != nil {
				continue
			}
			line, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
			if err != nil {
				continue
			}
			arguments := strings.Split(string(line), "\x00")
			if slices.ContainsFunc(arguments, func(argument string) bool {
				return slices.ContainsFunc(ts.runtimes, func(runtime string) bool { return strings.HasPrefix(argument, runtime) })
			}) {
				t.Errorf("processes: got %q still running, want no process of an invocation of these tests", arguments)
			}
		}
	})
}
