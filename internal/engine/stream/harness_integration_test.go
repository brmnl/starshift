//go:build integration

package stream_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// serverName is the name of the test server in the inventory of a test.
const serverName = "web1"

// scriptTimeout bounds one test script on the test server.
const scriptTimeout = 2 * time.Minute

// site is the dialer of one test with its connections to one test server.
// Everything that it creates on the machine lies in one temporary
// directory of the test: the home directory, the temporary directory and
// the runtime directory of the client processes. No file of the account
// that runs the tests is read, and no agent is used.
type site struct {
	t      *testing.T
	dialer *transport.Dialer
	folder string
	// relay passes the connections of the site to the test server, so
	// that a test can cut them.
	relay *relay
}

// newSite creates a dialer that reaches the test server through a relay
// of the test on the loopback address. The trust source of the site holds
// the host key of the test server, which was read from the server itself.
// The dialer is closed with the test, and the test fails when a process
// of the site still runs afterwards.
func newSite(t *testing.T, server *testserver.Server) *site {
	t.Helper()
	ctx := t.Context()
	client, err := transport.FindClient(ctx, transport.NewEnvironment(func(name string) string {
		if name == "PATH" {
			return os.Getenv("PATH")
		}
		return ""
	}))
	if err != nil {
		t.Fatalf("FindClient: got %v, want the OpenSSH client of the machine", err)
	}
	folder := t.TempDir()
	for _, name := range []string{"home", "tmp", "run"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
			t.Fatalf("create the folders of the site: got %v, want no error", err)
		}
	}
	values := map[string]string{
		"PATH":            os.Getenv("PATH"),
		"HOME":            filepath.Join(folder, "home"),
		"TMPDIR":          filepath.Join(folder, "tmp"),
		"XDG_RUNTIME_DIR": filepath.Join(folder, "run"),
	}
	env := transport.NewEnvironment(func(name string) string { return values[name] })

	r := startRelay(ctx, t, net.JoinHostPort(server.Address, strconv.Itoa(server.Port)))
	servers := []transport.Server{{Name: serverName, Host: relayHost, User: server.Account, Port: r.port(), IdentityFile: server.IdentityFile}}
	trusted := "[" + relayHost + "]:" + strconv.Itoa(r.port()) + " " + server.HostKey + "\n"
	configuration, err := transport.NewConfiguration(transport.Settings{Profile: transport.ProfileIsolated}, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got %v, want no error", err)
	}
	runtime, err := transport.NewRuntimeDir(env)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got %v, want no error", err)
	}
	generated, err := configuration.Write(runtime)
	if err != nil {
		t.Fatalf("Write: got %v, want no error", err)
	}
	trust, err := transport.NewTrust(nil, trusted, nil, runtime)
	if err != nil {
		t.Fatalf("NewTrust: got %v, want no error", err)
	}
	dialer, err := transport.NewDialer(transport.DialerOptions{
		Client:        client,
		Environment:   env,
		Configuration: configuration,
		File:          generated,
		RuntimeDir:    runtime,
		Trust:         trust,
	})
	if err != nil {
		t.Fatalf("NewDialer: got %v, want no error", err)
	}
	s := &site{t: t, dialer: dialer, folder: folder, relay: r}
	t.Cleanup(func() {
		// The context of a test has ended when its clean-up runs.
		if err := dialer.Close(context.WithoutCancel(ctx)); err != nil {
			t.Errorf("Close of the dialer: got %v, want no error", err)
		}
		noProcessIn(t, folder)
	})
	return s
}

// connect opens the shared connection of the site to the test server.
func (s *site) connect(ctx context.Context) *transport.Connection {
	s.t.Helper()
	connection, err := s.dialer.Connect(ctx, transport.Target{Server: serverName})
	if err != nil {
		s.t.Fatalf("Connect: got %v, want a connection", err)
	}
	return connection
}

// run runs a test script on the test server, in the shell that reads the
// fixed scripts, and returns what it wrote. A script that ends with a
// status other than zero fails the test.
func run(ctx context.Context, t *testing.T, connection *transport.Connection, text string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, scriptTimeout)
	defer cancel()
	command, err := transport.NewCommand(script.RemoteCommand)
	if err != nil {
		t.Fatalf("NewCommand: got %v, want the command of the shell", err)
	}
	session, err := connection.Start(ctx, command)
	if err != nil {
		t.Fatalf("start a test script: got %v, want a session", err)
	}
	var stdout, stderr bytes.Buffer
	var streams sync.WaitGroup
	streams.Go(func() { _, _ = io.Copy(&stdout, session.Stdout()) })
	streams.Go(func() { _, _ = io.Copy(&stderr, session.Stderr()) })
	if _, err := io.WriteString(session.Stdin(), text); err != nil {
		t.Errorf("send a test script: got %v, want no error", err)
	}
	_ = session.Stdin().Close()
	streams.Wait()
	outcome := session.Wait()
	if err := session.Close(); err != nil {
		t.Errorf("Close of the session of a test script: got %v, want no error", err)
	}
	if outcome != nil {
		t.Fatalf("test script: got the outcome %v, want the status 0\noutput:\n%s\nerror output:\n%s", outcome, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// relayHost is the loopback address on which a relay listens.
const relayHost = "127.0.0.1"

// relay passes connections on a loopback address to a test server. A test
// cuts the connections that pass through it.
type relay struct {
	listener net.Listener
	target   string

	mu          sync.Mutex
	connections []net.Conn
	group       sync.WaitGroup
}

// startRelay listens on a free port of the loopback address and passes
// every connection to the target. It lasts until the test ends.
func startRelay(ctx context.Context, t *testing.T, target string) *relay {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(context.WithoutCancel(ctx), "tcp", net.JoinHostPort(relayHost, "0"))
	if err != nil {
		t.Fatalf("listen on the loopback address: got %v, want a listener", err)
	}
	r := &relay{listener: listener, target: target}
	r.group.Go(r.accept)
	t.Cleanup(r.close)
	return r
}

func (r *relay) port() int {
	_, text, _ := net.SplitHostPort(r.listener.Addr().String())
	port, _ := strconv.Atoi(text)
	return port
}

func (r *relay) accept() {
	for {
		down, err := r.listener.Accept()
		if err != nil {
			return
		}
		var dialer net.Dialer
		up, err := dialer.DialContext(context.Background(), "tcp", r.target)
		if err != nil {
			_ = down.Close()
			continue
		}
		r.mu.Lock()
		r.connections = append(r.connections, down, up)
		r.mu.Unlock()
		r.group.Go(func() { pass(up, down) })
		r.group.Go(func() { pass(down, up) })
	}
}

// pass copies one direction of a connection and ends the other direction
// when this one has ended.
func pass(to, from net.Conn) {
	_, _ = io.Copy(to, from)
	_ = to.Close()
}

// cut closes every connection that passes through the relay.
func (r *relay) cut() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, connection := range r.connections {
		_ = connection.Close()
	}
	r.connections = nil
}

func (r *relay) close() {
	_ = r.listener.Close()
	r.cut()
	r.group.Wait()
}

// noProcessIn fails the test unless every process that works in the
// directory has ended. The client processes of a site work in its runtime
// directory.
func noProcessIn(t *testing.T, directory string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		found := processesIn(directory)
		if len(found) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("got the processes %v with a working directory in %s after 15 seconds, want none left", found, directory)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processesIn returns the identifiers of the processes whose working
// directory is the given directory or lies below it.
func processesIn(directory string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var found []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		// A process of another account, and one that has just ended,
		// cannot be read; neither is a process of this test.
		cwd, err := os.Readlink("/proc/" + entry.Name() + "/cwd")
		if err != nil {
			continue
		}
		cwd = strings.TrimSuffix(cwd, " (deleted)")
		if cwd == directory || strings.HasPrefix(cwd, directory+"/") {
			found = append(found, pid)
		}
	}
	return found
}

// nothingLeft fails the test when an object of a test server still exists
// on the Docker Engine of the machine. It is registered before the test
// server is started and so runs after the server was removed.
func nothingLeft(t *testing.T, names func() []string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, name := range names() {
			filter := "name=^" + name + "$"
			listings := map[string][]string{
				"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
				"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
			}
			for kind, arguments := range listings {
				found, err := docker(ctx, arguments...)
				if err != nil {
					t.Errorf("list the %ss named %s: got %v, want a listing", kind, name, err)
					continue
				}
				if strings.TrimSpace(found) != "" {
					t.Errorf("%s of the test server %s: got %q after the test, want none left", kind, name, strings.TrimSpace(found))
				}
			}
			if !t.Failed() {
				t.Logf("no container, network, volume or image of %s is left", name)
			}
		}
	})
}
