//go:build integration

package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	runner "github.com/brmnl/starshift/internal/remote"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// The tests of this file run the command lock status against the test
// server, a container on the loopback address of the machine, with the
// OpenSSH client of the machine. Every invocation uses the isolated
// profile, the key that was generated for the test server and folders of
// its test: no file of the account that runs the tests is read or
// written, and no agent is used.

// dial opens a shared connection of the test to the test server, beside
// the connections of the invocations, with the trust sources of the
// project of the site. The connection is closed with the test.
func (ts *trustedServer) dial(t *testing.T, s *site) *transport.Connection {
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
	t.Cleanup(func() {
		if err := dialer.Close(context.Background()); err != nil {
			t.Errorf("Close of the dialer: got error %v, want none", err)
		}
	})
	connection, err := dialer.Connect(ctx, transport.Target{Server: "web1"})
	if err != nil {
		t.Fatalf("Connect: got error %v, want a connection of the test to the test server", err)
	}
	return connection
}

// dockerList runs one listing of the docker program and returns what it
// printed. No shell is involved.
func dockerList(ctx context.Context, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", arguments...) //nolint:gosec // The program has a fixed name, and the arguments are constants and the name of the test server.
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// newKeyFile generates a key pair without a passphrase in a temporary
// directory of the test and returns the path of the private key. No
// server accepts the key.
func newKeyFile(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	file := filepath.Join(t.TempDir(), "id_ed25519")
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", file) //nolint:gosec // The program has a fixed name, and the path lies in a temporary directory of the test.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate a key pair: got error %v and the output %q, want a key", err, output)
	}
	return file
}

// Cases STA-016-1 and STA-016-2, with a lock session in place of a
// deployment, STA-016-4 for the server-wide lock, and STA-011-1 as far as
// lock status shows it.
//
// Spec: STA-016, STA-008, STA-011, HST-017, HST-019, HST-020, HST-036, HST-042
func TestIntegrationLockStatus(t *testing.T) {
	ctx := context.Background()
	var server *testserver.Server
	// This function is registered first and so runs last, after the test
	// server has been removed.
	t.Cleanup(func() {
		if server == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		name := server.Name()
		filter := "name=^" + name + "$"
		for kind, arguments := range map[string][]string{
			"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
			"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
			"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
			"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
		} {
			found, err := dockerList(ctx, arguments...)
			if err != nil || found != "" {
				t.Errorf("%s of the test server %s after the test: got %q and error %v, want none left", kind, name, found, err)
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %s is left", name)
		}
	})
	server = testserver.Start(ctx, t, testserver.EngineMinimum)
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	ts := &trustedServer{server: server, key: key, name: "[" + server.Address + "]:" + strconv.Itoa(server.Port)}
	line := knownHostsLine(ts.name, key, "web1")
	namespace, err := state.NewNamespace("myapp", "default")
	if err != nil {
		t.Fatalf("NewNamespace: got error %v, want none", err)
	}

	// status runs lock status on a site and checks what every run leaves
	// on the machine: no runtime directory, and nothing in the home
	// directory of the test.
	status := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, options ...string) result {
		t.Helper()
		got := s.run(invocation{args: slices.Concat([]string{"lock", "status"}, options), clock: true})
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("lock status: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		if entries, err := os.ReadDir(s.home); err != nil || len(entries) != 0 {
			t.Errorf("home directory of the test: got %d entries and error %v, want nothing written", len(entries), err)
		}
		return got
	}
	free := "web1:\n  lock of myapp, environment default: free\n  server-wide lock: free\nLocks read on 1 of 1 selected server.\n"

	t.Run("fresh_server", func(t *testing.T) {
		s := ts.site(t, "")
		// Before the host key is recorded, no connection is opened.
		untrusted := status(t, s, exit.Failed, exit.SSHHostKeyUnknown)
		if want := "web1: not read (ssh.host_key_unknown)\n"; !strings.Contains(untrusted.stdout, want) {
			t.Errorf("standard output before server trust: got %q, want it to contain %q", untrusted.stdout, want)
		}
		trusted := s.run(invocation{args: []string{"server", "trust", "--fingerprint", key.Fingerprint()}, clock: true})
		if trusted.class != exit.Success {
			t.Fatalf("server trust: got the exit class %d, want 0\nstandard error: %s", trusted.class, trusted.stderr)
		}
		// The server was never set up: it has no state directory, which is
		// told apart from free locks.
		got := status(t, s, exit.Failed, exit.StateDirectoryMissing)
		if want := "web1: not read (state.directory_missing)\nLocks read on 0 of 1 selected server.\n"; got.stdout != want {
			t.Errorf("standard output: got %q, want %q", got.stdout, want)
		}
		if !strings.Contains(got.stderr, "the directory /var/lib/starshift does not exist on the server") {
			t.Errorf("standard error: got %q, want the state directory that is missing", got.stderr)
		}
		doc := decode(t, status(t, s, exit.Failed, exit.StateDirectoryMissing, "--output", "json").stdout)
		if doc["schema"] != "lock-status/v1" || doc["outcome"] != "failed" || doc["exit_class"] != float64(1) {
			t.Errorf("document: got the schema %v, the outcome %v and the exit class %v, want lock-status/v1, failed and 1", doc["schema"], doc["outcome"], doc["exit_class"])
		}
	})

	server.PrepareState(ctx, t)
	// The connection of the test, over which a lock session holds the
	// lock while the invocations read it. It has a site of its own, so
	// that its runtime directory is none of an invocation.
	holdingSite := ts.site(t, line)
	holding := ts.dial(t, holdingSite)
	scripts, err := runner.New(holding)
	if err != nil {
		t.Fatalf("runner of the connection of the test: got error %v, want none", err)
	}
	reader := script.Reader{Runner: scripts, Root: state.Dir}

	t.Run("server_that_is_set_up", func(t *testing.T) {
		s := ts.site(t, line)
		for range 2 {
			if got := status(t, s, exit.Success, ""); got.stdout != free {
				t.Errorf("standard output: got %q, want %q", got.stdout, free)
			}
		}
		// The command created nothing: the server has no directory of a
		// project, which the first operation creates.
		within, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if names, err := reader.ReadDir(within, state.ProjectsDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("directory of the projects after lock status: got %q and error %v, want none created", names, err)
		}
	})

	t.Run("held_lock", func(t *testing.T) {
		s := ts.site(t, line)
		within, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		operation, err := lock.NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: got error %v, want an identifier", err)
		}
		request := lock.Request{
			Operation: operation, Namespace: namespace, Kind: "deploy", Release: "20261229-143015-3f9a1c2b",
			Operator: "ana@laptop", Started: time.Date(2026, time.December, 29, 14, 30, 20, 0, time.UTC), ToolVersion: "1.0.0",
		}
		set, err := lock.Take(within, request, []lock.Server{{Name: "web1", Account: server.Account, Runner: scripts}})
		if err != nil {
			t.Fatalf("Take over the connection of the test: got error %v, want the lock", err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(within), 2*time.Minute)
			defer cancel()
			_ = set.Release(ctx) // the test has stated how the lock ends; here it only must end
		})
		guard := set.Guards()[0]
		holder := "    holder: operation " + operation + ", command deploy, release 20261229-143015-3f9a1c2b, operator ana@laptop, account " + server.Account + ", since 2026-12-29T14:30:20Z\n"

		// The lock is read several times while its session holds it.
		for range 3 {
			got := status(t, s, exit.Success, "")
			if want := "web1:\n  lock of myapp, environment default: held\n" + holder + "  server-wide lock: free\nLocks read on 1 of 1 selected server.\n"; got.stdout != want {
				t.Errorf("standard output while the lock is held: got %q, want %q", got.stdout, want)
			}
		}
		doc := decode(t, status(t, s, exit.Success, "", "--output", "json").stdout)
		servers, _ := doc["servers"].([]any)
		if len(servers) != 1 {
			t.Fatalf("servers of the document: got %d, want 1", len(servers))
		}
		entry, _ := servers[0].(map[string]any)
		held, _ := entry["lock"].(map[string]any)
		record, _ := held["holder"].(map[string]any)
		if held["state"] != "held" || held["holder_record"] != "readable" || record["operation"] != operation || record["stale"] != false || record["started_at"] != "2026-12-29T14:30:20Z" {
			t.Errorf("lock of the document: got %v, want it held by the operation %s", held, operation)
		}

		// The holder kept its lock through every read: its session
		// answers, and it changes a file under the lock.
		if err := guard.Check(within); err != nil {
			t.Errorf("Check of the holder after the reads: got error %v, want none", err)
		}
		if got := guard.State(); got != lock.Locked {
			t.Errorf("state of the holder after the reads: got %s, want locked", got)
		}
		if err := guard.WriteFile(within, namespace.Dir()+"/changed", []byte("under the lock")); err != nil {
			t.Errorf("WriteFile of the holder after the reads: got error %v, want none", err)
		}

		// For one change of the ingress the holder takes the server-wide
		// lock as well.
		if err := guard.TakeServerWide(within); err != nil {
			t.Fatalf("TakeServerWide: got error %v, want the lock", err)
		}
		got := status(t, s, exit.Success, "")
		if want := "  server-wide lock: held\n" + holder; !strings.Contains(got.stdout, want) {
			t.Errorf("standard output during a change of the ingress: got %q, want it to contain %q", got.stdout, want)
		}
		if err := guard.ReleaseServerWide(within); err != nil {
			t.Fatalf("ReleaseServerWide: got error %v, want none", err)
		}
		if got := status(t, s, exit.Success, ""); !strings.Contains(got.stdout, "  server-wide lock: free\n") || !strings.Contains(got.stdout, "environment default: held\n") {
			t.Errorf("standard output after the change of the ingress: got %q, want the server-wide lock free and the lock held", got.stdout)
		}

		// After the release the lock is free, and no holder is shown.
		if err := set.Release(within); err != nil {
			t.Fatalf("Release: got error %v, want none", err)
		}
		if got := status(t, s, exit.Success, ""); got.stdout != free {
			t.Errorf("standard output after the release: got %q, want %q", got.stdout, free)
		}
	})

	// The reach of an operation gives it the engine of the server and the
	// runner of the fixed scripts over one shared connection.
	//
	// Spec: HST-032
	t.Run("reach_of_an_operation", func(t *testing.T) {
		within, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		entry := inventory.Server{Name: "web1", Host: server.Address, User: server.Account, Port: server.Port}
		r := newReach([]*contact{{server: entry, started: true, connection: holding}})
		link, err := r.Server(within, entry)
		if err != nil {
			t.Fatalf("Server: got error %v, want the link of the server", err)
		}
		if link.Account != server.Account || link.Root != "" {
			t.Errorf("link: got the account %q and the state directory %q, want the account %q and the default directory", link.Account, link.Root, server.Account)
		}
		info, err := link.Engine.Info(within)
		if err != nil || info.ID == "" || info.Version != testserver.EngineMinimum {
			t.Errorf("Info through the link: got %+v and error %v, want the engine of the test server at %s", info, err, testserver.EngineMinimum)
		}
		operation, err := lock.NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: got error %v, want an identifier", err)
		}
		request := lock.Request{
			Operation: operation, Namespace: namespace, Kind: "deploy", Release: "20261229-143015-3f9a1c2b",
			Operator: "ana@laptop", Started: time.Date(2026, time.December, 29, 14, 30, 20, 0, time.UTC), ToolVersion: "1.0.0",
		}
		set, err := lock.Take(within, request, []lock.Server{{Name: "web1", Account: link.Account, Runner: link.Runner}})
		if err != nil {
			t.Fatalf("Take through the runner of the link: got error %v, want the lock", err)
		}
		// A request to the engine while the lock session holds its place
		// on the same connection.
		if _, err := link.Engine.ContainerList(within, nil); err != nil {
			t.Errorf("ContainerList while the lock is held: got error %v, want the containers", err)
		}
		if err := set.Release(within); err != nil {
			t.Errorf("Release: got error %v, want none", err)
		}
		again, err := r.Server(within, entry)
		if err != nil || again.Engine != link.Engine {
			t.Errorf("Server a second time: got error %v and another engine, want the same link", err)
		}
		if err := r.close(); err != nil {
			t.Errorf("close: got error %v, want none", err)
		}
		if _, err := link.Engine.Info(within); err == nil {
			t.Errorf("Info after close: got no error, want the engine closed")
		}
	})

	t.Run("identity_that_the_server_refuses", func(t *testing.T) {
		// The same server, with a key that its account does not accept.
		other := *server
		other.IdentityFile = newKeyFile(t)
		stranger := &trustedServer{server: &other, key: key, name: ts.name}
		s := stranger.site(t, line)
		ts.runtimes = append(ts.runtimes, stranger.runtimes...)
		got := status(t, s, exit.Failed, exit.SSHAuthentication)
		if want := "web1: not read (ssh.authentication)\nLocks read on 0 of 1 selected server.\n"; got.stdout != want {
			t.Errorf("standard output: got %q, want %q", got.stdout, want)
		}
		if !strings.Contains(got.stderr, "Error: the authentication on the server web1 failed (ssh.authentication)\n") {
			t.Errorf("standard error: got %q, want the error of the authentication", got.stderr)
		}
	})

	// Nothing of the client stays behind: no process whose arguments name
	// a file in a runtime folder of these tests still runs, apart from the
	// connection of the test, which is closed with the test.
	t.Run("no_process_left", func(t *testing.T) {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			t.Skipf("read the process table: %v", err)
		}
		runtimes := slices.DeleteFunc(slices.Clone(ts.runtimes), func(runtime string) bool { return runtime == holdingSite.runtime })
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
				return slices.ContainsFunc(runtimes, func(runtime string) bool { return strings.HasPrefix(argument, runtime) })
			}) {
				t.Errorf("processes: got %q still running, want no process of an invocation of these tests", arguments)
			}
		}
	})
}
