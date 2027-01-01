//go:build integration

package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
)

// The remote commands of the tests. Each is a constant text.
const (
	remoteEcho       = "echo out; echo err >&2"
	remoteCat        = "cat"
	remoteCatToError = "cat >&2"
	remoteStatus3    = "exit 3"
	remoteStatus255  = "exit 255"
	remoteConnection = `echo "$SSH_CONNECTION"`
	remoteAnswer     = `echo ready; read -r line; echo "got $line"`
	remoteStay       = "echo ready; sleep 120"
	remoteHold       = "echo ready; cat > /dev/null"
	// remoteBrief prints the number of the sessions of its kind that are
	// open on the server at this moment, itself included, stays for a
	// moment and ends. Each such session holds a file of its own in one
	// folder of the server while it is open.
	remoteBrief    = `d=/tmp/starshift-test-places; mkdir -p "$d"; f=$(mktemp "$d/XXXXXX"); ls "$d" | wc -l; sleep 0.3; rm -f "$f"; echo ok`
	remoteMarker   = "touch /tmp/starshift-test-marker"
	remoteNoMarker = "test ! -e /tmp/starshift-test-marker"
	// remoteListener counts the listeners on the loopback address and the
	// port 5555 of the server.
	remoteListener = `grep -c "0100007F:15B3 00000000:0000 0A" /proc/net/tcp || true`

	forwardedPort = 5555

	// helperVariable names the server for the helper process of the test
	// of a killed invocation.
	helperVariable = "STARSHIFT_TEST_KILLED_INVOCATION"
)

// world is what the integration tests share: the test server and the
// OpenSSH client of the machine.
type world struct {
	server *testserver.Server
	client Client
}

// site is the dialer of one test with everything around it.
type site struct {
	t      *testing.T
	dialer *Dialer
	// project is the trust record of the project of the test, root the
	// project root and home the home directory that the client is given.
	project *ProjectTrust
	root    string
	home    string
	// retries holds the retries that the dialer reported.
	mu      sync.Mutex
	retries []Retry
	waits   []time.Duration
	masters []int
}

// clientEnvironment returns the environment of the client for a test: the
// search path of the machine, and folders of the test for everything
// else.
func clientEnvironment(t *testing.T) Environment {
	t.Helper()
	return environment(t, map[string]string{
		"PATH": os.Getenv("PATH"),
		"HOME": t.TempDir(),
	})
}

// address is one server entry of a test: a name, and the loopback address
// and port on which the test server is reached.
type address struct {
	name string
	host string
	port int
}

// surroundings states what a site is created from.
type surroundings struct {
	settings  Settings
	addresses []address
	// servers replaces addresses for entries that hold more than an
	// address. An entry without an identity file receives the identity.
	servers []Server
	// knownHosts is the content of the project file. Without it the file
	// holds the host key of the test server for each address.
	knownHosts *string
	// noProjectFile leaves the project without its folder .starshift.
	noProjectFile bool
	// variable is the value of the variable STARSHIFT_KNOWN_HOSTS.
	variable string
	// identity is the identity file. Without it the key of the account of
	// the test server is used.
	identity string
	// agent is the socket of an SSH agent, as the variable SSH_AUTH_SOCK
	// of the operator names it.
	agent string
}

// newSite creates a dialer for the given addresses. The project file of
// the test holds the host key of the test server for each address, unless
// the test gives the content of the file. Host key checking is never
// switched off. The dialer is closed with the test, and the test fails
// when a master that it started still runs afterwards or the runtime
// directory still exists.
func (w *world) newSite(t *testing.T, settings Settings, addresses []address, knownHosts *string, identity string) *site {
	t.Helper()
	return w.build(t, surroundings{settings: settings, addresses: addresses, knownHosts: knownHosts, identity: identity})
}

// build creates a site. Every site has the isolated profile unless its
// settings name another: no test reads a file of the account that runs
// the tests.
func (w *world) build(t *testing.T, around surroundings) *site {
	t.Helper()
	env := clientEnvironment(t)
	env.AuthSock = around.agent
	settings, identity := around.settings, around.identity
	if identity == "" {
		identity = w.server.IdentityFile
	}
	servers := make([]Server, 0, len(around.addresses))
	var trusted strings.Builder
	for _, a := range around.addresses {
		servers = append(servers, Server{Name: a.name, Host: a.host, User: w.server.Account, Port: a.port, IdentityFile: identity})
		trusted.WriteString("[" + a.host + "]:" + strconv.Itoa(a.port) + " " + w.server.HostKey + "\n")
	}
	for _, server := range around.servers {
		if server.IdentityFile == "" {
			server.IdentityFile = identity
		}
		servers = append(servers, server)
	}
	content := trusted.String()
	if around.knownHosts != nil {
		content = *around.knownHosts
	}
	// The name of the project root holds characters that the client would
	// interpret if they were not written literally.
	root := filepath.Join(t.TempDir(), "my project 100% ${HOME}")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatalf("creating the project root: %v", err)
	}
	if !around.noProjectFile {
		if err := os.Mkdir(filepath.Join(root, ".starshift"), 0o750); err != nil {
			t.Fatalf("creating the folder of the project: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, ".starshift", "known_hosts"), []byte(content), 0o600); err != nil {
			t.Fatalf("writing the project file: %v", err)
		}
	}
	project, err := NewProjectTrust(root)
	if err != nil {
		t.Fatalf("NewProjectTrust: got the error %v, want none", err)
	}
	if settings.Profile == 0 {
		settings.Profile = ProfileIsolated
	}
	configuration, err := NewConfiguration(settings, servers)
	if err != nil {
		t.Fatalf("NewConfiguration: got the error %v, want none", err)
	}
	runtime, err := NewRuntimeDir(env)
	if err != nil {
		t.Fatalf("NewRuntimeDir: got the error %v, want none", err)
	}
	generated, err := configuration.Write(runtime)
	if err != nil {
		t.Fatalf("Write: got the error %v, want none", err)
	}
	trust, err := NewTrust(project, around.variable, []string{filepath.Join(env.Home, "system_known_hosts"), filepath.Join(env.Home, "system_known_hosts2")}, runtime)
	if err != nil {
		t.Fatalf("NewTrust: got the error %v, want none", err)
	}
	s := &site{t: t, project: project, root: root, home: env.Home}
	dialer, err := NewDialer(DialerOptions{
		Client:        w.client,
		Environment:   env,
		Configuration: configuration,
		File:          generated,
		RuntimeDir:    runtime,
		Trust:         trust,
		OnRetry: func(r Retry) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.retries = append(s.retries, r)
		},
	})
	if err != nil {
		t.Fatalf("NewDialer: got the error %v, want none", err)
	}
	// The waits between retries are recorded and not waited for.
	dialer.sleep = func(_ context.Context, wait time.Duration) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.waits = append(s.waits, wait)
		return nil
	}
	s.dialer = dialer
	t.Cleanup(func() {
		if err := dialer.Close(context.Background()); err != nil {
			t.Errorf("Close of the dialer: got the error %v, want none", err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, pid := range s.masters {
			if !processGone(pid) {
				t.Errorf("master process %d: got a running process after Close, want none", pid)
			}
		}
		if exists(t, runtime.Path()) {
			t.Errorf("runtime directory %s: got a directory after Close, want none", runtime.Path())
		}
	})
	return s
}

// connect opens the connection to the server web1 of the site and notes
// its master, which must be gone when the test ends.
func (s *site) connect(ctx context.Context) *Connection {
	s.t.Helper()
	connection, err := s.dialer.Connect(ctx, Target{Server: "web1"})
	if err != nil {
		s.t.Fatalf("Connect to web1: got the error %v, want none", err)
	}
	s.note(connection)
	return connection
}

func (s *site) note(connection *Connection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.masters = append(s.masters, connection.pid)
}

// remote returns a remote command of the tests.
func remote(t *testing.T, text constantText) Command {
	t.Helper()
	command, err := NewCommand(text)
	if err != nil {
		t.Fatalf("NewCommand: got the error %v, want none", err)
	}
	return command
}

// output runs a remote command to its end and returns what it wrote and
// its outcome.
func output(ctx context.Context, t *testing.T, connection *Connection, text constantText, input []byte) (stdout, stderr string, outcome error) {
	t.Helper()
	session, err := connection.Start(ctx, remote(t, text))
	if err != nil {
		return "", "", err
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("Close of a session: got the error %v, want none", err)
		}
	}()
	var group sync.WaitGroup
	var out, errOut bytes.Buffer
	group.Go(func() {
		// A remote command that does not read its input closes it.
		_, _ = session.Stdin().Write(input)
		_ = session.Stdin().Close()
	})
	group.Go(func() { _, _ = io.Copy(&out, session.Stdout()) })
	group.Go(func() { _, _ = io.Copy(&errOut, session.Stderr()) })
	group.Wait()
	return out.String(), errOut.String(), session.Wait()
}

// relay passes connections on a loopback address to the test server. A
// test cuts or freezes the connections that pass through it.
type relay struct {
	listener net.Listener
	target   string
	accepted atomic.Int64
	frozen   atomic.Bool
	released chan struct{}

	mu          sync.Mutex
	connections []net.Conn
	group       sync.WaitGroup
}

// startRelay listens on the address, with port 0 for a free port, and
// passes every connection to the target.
func startRelay(t *testing.T, network, listen, target string) *relay {
	t.Helper()
	var config net.ListenConfig
	listener, err := config.Listen(context.Background(), network, listen)
	if err != nil {
		t.Skipf("listening on %s: %v", listen, err)
	}
	r := &relay{listener: listener, target: target, released: make(chan struct{})}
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
		r.accepted.Add(1)
		var dialer net.Dialer
		up, err := dialer.DialContext(context.Background(), "tcp", r.target)
		if err != nil {
			_ = down.Close()
			continue
		}
		r.mu.Lock()
		r.connections = append(r.connections, down, up)
		r.mu.Unlock()
		r.group.Go(func() { r.pass(up, down) })
		r.group.Go(func() { r.pass(down, up) })
	}
}

func (r *relay) pass(to, from net.Conn) {
	buffer := make([]byte, 32*1024)
	for {
		n, err := from.Read(buffer)
		if n > 0 {
			if r.frozen.Load() {
				<-r.released
				return
			}
			if _, err := to.Write(buffer[:n]); err != nil {
				return
			}
		}
		if err != nil {
			// The other direction ends when this one has ended.
			_ = to.Close()
			return
		}
	}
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

// freeze stops the passing of data in both directions and leaves the
// connections open, as a network path that drops every packet does.
func (r *relay) freeze() {
	r.frozen.Store(true)
}

func (r *relay) close() {
	_ = r.listener.Close()
	close(r.released)
	r.cut()
	r.group.Wait()
}

// listener returns a listener on a free port of the loopback address
// that handles each connection with the function, and its port.
func listener(t *testing.T, handle func(net.Conn)) int {
	t.Helper()
	var config net.ListenConfig
	l, err := config.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listening: %v", err)
	}
	var group sync.WaitGroup
	group.Go(func() {
		for {
			connection, err := l.Accept()
			if err != nil {
				return
			}
			group.Go(func() { handle(connection) })
		}
	})
	t.Cleanup(func() {
		_ = l.Close()
		group.Wait()
	})
	_, text, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(text)
	return port
}

// closedPort returns a port of the loopback address on which nothing
// listens.
func closedPort(t *testing.T) int {
	t.Helper()
	var config net.ListenConfig
	l, err := config.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listening: %v", err)
	}
	_, text, _ := net.SplitHostPort(l.Addr().String())
	port, _ := strconv.Atoi(text)
	if err := l.Close(); err != nil {
		t.Fatalf("closing the listener: %v", err)
	}
	return port
}

func (w *world) target() string {
	return net.JoinHostPort(w.server.Address, strconv.Itoa(w.server.Port))
}

// direct is the test server at its own address.
func (w *world) direct() []address {
	return []address{{name: "web1", host: w.server.Address, port: w.server.Port}}
}

// TestIntegration runs the tests that need the test server. They share
// one server and contact nothing but loopback addresses.
func TestIntegration(t *testing.T) {
	if os.Getenv(helperVariable) != "" {
		t.Skip("the helper process of another test")
	}
	ctx := context.Background()
	client, err := FindClient(ctx, NewEnvironment(func(name string) string {
		if name == "PATH" {
			return os.Getenv("PATH")
		}
		return ""
	}))
	if err != nil {
		t.Fatalf("FindClient: got the error %v, want the OpenSSH client of the machine", err)
	}
	w := &world{server: testserver.Start(ctx, t, testserver.EngineMinimum), client: client}
	t.Logf("OpenSSH client %s at %s", client.Version, client.Path)

	// The tests run at the same time. The group ends when all have ended,
	// and the test server is removed after it.
	t.Run("group", func(t *testing.T) {
		t.Run("sessions", w.testSessions)
		t.Run("streams", w.testStreams)
		t.Run("session_places", w.testSessionPlaces)
		t.Run("session_refused_by_the_server", w.testSessionRefused)
		t.Run("deadline_of_a_session", w.testSessionDeadline)
		t.Run("connection_cut", w.testConnectionCut)
		t.Run("master_killed", w.testMasterKilled)
		t.Run("keep_alives_unanswered", w.testKeepAlives)
		t.Run("not_reachable", w.testNotReachable)
		t.Run("retry_until_accepted", w.testRetryUntilAccepted)
		t.Run("failures_that_are_not_retried", w.testNotRetried)
		t.Run("timeouts", w.testTimeouts)
		t.Run("control_socket", w.testControlSocket)
		t.Run("several_servers", w.testSeveralServers)
		t.Run("forwarding", w.testForwarding)
		t.Run("ipv6", w.testIPv6)
		t.Run("idle_connection", w.testIdleConnection)
		t.Run("killed_invocation", w.testKilledInvocation)
		t.Run("recorded_host_key", w.testRecordedHostKey)
		t.Run("unknown_host_key", w.testUnknownHostKey)
		t.Run("unknown_host_key_at_a_terminal", w.testUnknownHostKeyAtATerminal)
		t.Run("changed_host_key", w.testChangedHostKey)
		t.Run("revoked_host_key", w.testRevokedHostKey)
		t.Run("host_key_fetched_and_recorded", w.testFetchAndRecord)
		t.Run("isolated_profile_and_the_files_of_the_operator", w.testIsolatedProfile)
		t.Run("known_hosts_variable", w.testKnownHostsVariable)
		t.Run("known_hosts_variable_with_another_key", w.testKnownHostsVariableWithAnotherKey)
		t.Run("identity_files", w.testIdentityFiles)
		t.Run("identity_effective_configuration", w.testEffectiveConfiguration)
		t.Run("known_hosts_of_the_configuration", w.testKnownHostsOfTheConfiguration)
		t.Run("jump_servers", w.testJumpServers)
		t.Run("jump_server_host_keys", w.testJumpServerHostKeys)
		t.Run("jump_server_hop_keys", w.testJumpServerHopKeys)
		t.Run("jump_server_failures", w.testJumpServerFailures)
		t.Run("jump_server_interrupted", w.testJumpServerInterrupted)
		t.Run("jump_server_with_one_host", w.testJumpServerWithOneHost)
		t.Run("jump_server_options", w.testJumpServerOptions)
	})
}

// Spec: HST-017, HST-036
func (w *world) testSessions(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)

	if got, ok := connection.Address(); !ok || got.String() != w.server.Address {
		t.Errorf("Address: got %v, %t, want %s", got, ok, w.server.Address)
	}
	if got := connection.Server(); got != "web1" {
		t.Errorf("Server: got %s, want web1", got)
	}

	stdout, stderr, outcome := output(ctx, t, connection, remoteEcho, nil)
	if stdout != "out\n" || stderr != "err\n" || outcome != nil {
		t.Errorf("session: got the output %q, the error output %q and the outcome %v, want \"out\\n\", \"err\\n\" and none", stdout, stderr, outcome)
	}

	tests := []struct {
		name   string
		text   constantText
		status int
	}{
		{name: "status_3", text: remoteStatus3, status: 3},
		{name: "status_255", text: remoteStatus255, status: 255},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, _, outcome := output(ctx, t, connection, test.text, nil)
			var failed *CommandError
			if !errors.As(outcome, &failed) || failed.Status != test.status {
				t.Errorf("outcome: got %v, want a command error with the status %d", outcome, test.status)
			}
		})
	}

	// Every session travels over the one connection: the server sees the
	// same source port for all of them, and one login.
	first, _, outcome := output(ctx, t, connection, remoteConnection, nil)
	if outcome != nil || strings.TrimSpace(first) == "" {
		t.Fatalf("session: got %q and %v, want the connection that the server sees", first, outcome)
	}
	for range 3 {
		if again, _, _ := output(ctx, t, connection, remoteConnection, nil); again != first {
			t.Errorf("connection of a later session: got %q, want the one of the first, %q", again, first)
		}
	}

	// A second connection to the same server is refused.
	if second, err := s.dialer.Connect(ctx, Target{Server: "web1"}); err == nil {
		s.note(second)
		t.Errorf("second Connect to web1: got a connection, want an error, because a server has one shared connection")
	}

	// The control socket lies in the runtime directory under a short
	// name that says nothing about the server.
	if !exists(t, filepath.Join(s.dialer.runtime.Path(), connection.name)) {
		t.Errorf("control socket: got none at %s, want one in the runtime directory", connection.name)
	}
	if len(connection.name) > maxSocketName || strings.Contains(connection.name, "127") || strings.Contains(connection.name, "web1") {
		t.Errorf("name of the control socket: got %q, want a short name that is not derived from the server", connection.name)
	}

	if err := connection.Close(ctx); err != nil {
		t.Errorf("Close: got the error %v, want none", err)
	}
	if !processGone(connection.pid) {
		t.Errorf("master process %d: got a running process after Close, want none", connection.pid)
	}
	if exists(t, filepath.Join(s.dialer.runtime.Path(), connection.name)) {
		t.Errorf("control socket: got one after Close, want none")
	}
	if _, err := connection.Start(ctx, remote(t, remoteEcho)); !errors.Is(err, ErrConnectionClosed) {
		t.Errorf("Start after Close: got %v, want ErrConnectionClosed", err)
	}
	if err := connection.Close(ctx); err != nil {
		t.Errorf("second Close: got the error %v, want none", err)
	}
	// The server can be connected to again.
	again := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, again, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session of a new connection: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-036
func (w *world) testStreams(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)

	// Every byte value, in an order that no text has.
	data := make([]byte, 1<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("random data: %v", err)
	}
	for i := range 256 {
		data[i] = byte(i)
	}
	stdout, stderr, outcome := output(ctx, t, connection, remoteCat, data)
	if outcome != nil || !bytes.Equal([]byte(stdout), data) || stderr != "" {
		t.Errorf("standard output: got %d bytes, %d bytes of error output and the outcome %v, want the %d bytes that were sent, unchanged", len(stdout), len(stderr), outcome, len(data))
	}
	stdout, stderr, outcome = output(ctx, t, connection, remoteCatToError, data)
	if outcome != nil || !bytes.Equal([]byte(stderr), data) || stdout != "" {
		t.Errorf("standard error: got %d bytes, %d bytes of output and the outcome %v, want the %d bytes that were sent, unchanged", len(stderr), len(stdout), outcome, len(data))
	}

	// A session whose two directions are used in turn.
	session, err := connection.Start(ctx, remote(t, remoteAnswer))
	if err != nil {
		t.Fatalf("Start: got the error %v, want none", err)
	}
	reader := bufio.NewReader(session.Stdout())
	if line, err := reader.ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("first line: got %q and %v, want \"ready\\n\"", line, err)
	}
	if _, err := io.WriteString(session.Stdin(), "a value; $(id)\n"); err != nil {
		t.Fatalf("writing to the session: %v", err)
	}
	if line, err := reader.ReadString('\n'); line != "got a value; $(id)\n" || err != nil {
		t.Errorf("answer: got %q and %v, want the value unchanged", line, err)
	}
	if err := session.Wait(); err != nil {
		t.Errorf("Wait: got %v, want none", err)
	}
	if err := session.Close(); err != nil {
		t.Errorf("Close: got %v, want none", err)
	}
}

// Spec: HST-039
func (w *world) testSessionPlaces(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)

	// Eight sessions are open at the same time.
	open := make([]*Session, 0, MaxSessions)
	for range MaxSessions {
		session, err := connection.Start(ctx, remote(t, remoteAnswer))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		open = append(open, session)
	}
	readers := make([]*bufio.Reader, len(open))
	for i, session := range open {
		readers[i] = bufio.NewReader(session.Stdout())
		if line, err := readers[i].ReadString('\n'); line != "ready\n" || err != nil {
			t.Fatalf("session %d: got %q and %v, want \"ready\\n\"", i+1, line, err)
		}
	}

	// A ninth waits for a place and does not fail.
	type started struct {
		session *Session
		err     error
	}
	ninth := make(chan started, 1)
	go func() {
		session, err := connection.Start(ctx, remote(t, remoteEcho))
		ninth <- started{session, err}
	}()
	select {
	case got := <-ninth:
		t.Fatalf("ninth session: got a start (%v) while eight are open, want it to wait", got.err)
	case <-time.After(time.Second):
	}
	// A wait for a place ends with its context.
	short, cancelShort := context.WithTimeout(ctx, 200*time.Millisecond)
	if _, err := connection.Start(short, remote(t, remoteEcho)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Start that waits for a place beyond its deadline: got %v, want an error that wraps context.DeadlineExceeded", err)
	}
	cancelShort()

	if _, err := io.WriteString(open[0].Stdin(), "x\n"); err != nil {
		t.Fatalf("writing to the first session: %v", err)
	}
	if err := open[0].Wait(); err != nil {
		t.Errorf("first session: got %v, want none", err)
	}
	select {
	case got := <-ninth:
		if got.err != nil {
			t.Fatalf("ninth session: got the error %v, want a start when a place is free", got.err)
		}
		content, _ := io.ReadAll(got.session.Stdout())
		if string(content) != "out\n" || got.session.Wait() != nil {
			t.Errorf("ninth session: got %q, want \"out\\n\"", content)
		}
		if err := got.session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("ninth session: got no start within 10s after a place was free")
	}
	for _, session := range open {
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
	}

	// Twelve requests that end by themselves, at the same moment: all are
	// answered, and the server never sees more than eight sessions open.
	var group sync.WaitGroup
	answers := make([]string, 12)
	for i := range answers {
		group.Go(func() {
			stdout, _, outcome := output(ctx, t, connection, remoteBrief, nil)
			if outcome != nil {
				t.Errorf("request %d: got %v, want none", i+1, outcome)
			}
			answers[i] = stdout
		})
	}
	group.Wait()
	highest := 0
	for i, answer := range answers {
		count, rest, _ := strings.Cut(answer, "\n")
		open, err := strconv.Atoi(strings.TrimSpace(count))
		if err != nil || rest != "ok\n" {
			t.Errorf("request %d: got %q, want the number of open sessions and \"ok\\n\"", i+1, answer)
			continue
		}
		highest = max(highest, open)
	}
	t.Logf("sessions open on the server at the same time: at most %d of 12 requests", highest)
	if highest > MaxSessions || highest < 2 {
		t.Errorf("sessions open on the server at the same time: got %d, want more than 1 and at most %d", highest, MaxSessions)
	}
}

// Spec: HST-039
func (w *world) testSessionRefused(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The test server permits ten sessions on a connection. The limit of
	// the dialer is raised for this test alone, so that the server
	// refuses the eleventh and the twelfth.
	const wanted, permitted = 12, 10
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, "")
	s.dialer.sessions = wanted
	connection := s.connect(ctx)

	sessions := make([]*Session, 0, wanted)
	for range wanted {
		session, err := connection.Start(ctx, remote(t, remoteHold))
		if err != nil {
			t.Fatalf("Start: got the error %v, want none", err)
		}
		sessions = append(sessions, session)
	}
	var ready, refused atomic.Int64
	var group sync.WaitGroup
	for _, session := range sessions {
		group.Go(func() {
			line, _ := bufio.NewReader(session.Stdout()).ReadString('\n')
			if line == "ready\n" {
				ready.Add(1)
				return
			}
			outcome := session.Wait()
			if code(outcome) != exit.SSHSessionLimit || exit.ClassOf(outcome) != exit.Refused {
				t.Errorf("session without a place on the server: got %v, want the error %s with the class %d", outcome, exit.SSHSessionLimit, exit.Refused)
				return
			}
			if e := structured(t, outcome); e.Scope.Server != "web1" {
				t.Errorf("session without a place on the server: got the server %q, want web1", e.Scope.Server)
			}
			refused.Add(1)
		})
	}
	group.Wait()
	if ready.Load() != permitted || refused.Load() != wanted-permitted {
		t.Errorf("sessions: got %d open and %d refused, want %d and %d", ready.Load(), refused.Load(), permitted, wanted-permitted)
	}
	// A refused session opened no connection of its own that logged in:
	// the relay saw the connection of the master, and for each refused
	// session one that ended before authentication.
	if got := relayed.accepted.Load(); got > 1+wanted-permitted {
		t.Errorf("connections to the server: got %d, want at most %d", got, 1+wanted-permitted)
	}
	for _, session := range sessions {
		if err := session.Close(); err != nil {
			t.Errorf("Close: got %v, want none", err)
		}
	}
	// The connection is still in use. The server frees the place of a
	// session a moment after its remote command has ended.
	deadline := time.Now().Add(10 * time.Second)
	for {
		stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil)
		if stdout == "out\n" && outcome == nil {
			break
		}
		if code(outcome) != exit.SSHSessionLimit || time.Now().After(deadline) {
			t.Fatalf("session after the refusals: got %q and %v, want \"out\\n\" and none", stdout, outcome)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Spec: HST-038
func (w *world) testSessionDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)

	limited, cancelLimited := context.WithTimeout(ctx, time.Second)
	defer cancelLimited()
	begin := time.Now()
	session, err := connection.Start(limited, remote(t, remoteStay))
	if err != nil {
		t.Fatalf("Start: got the error %v, want none", err)
	}
	// The streams end with the session.
	content, _ := io.ReadAll(session.Stdout())
	outcome := session.Wait()
	if !errors.Is(outcome, context.DeadlineExceeded) {
		t.Errorf("outcome: got %v, want an error that wraps context.DeadlineExceeded", outcome)
	}
	if elapsed := time.Since(begin); elapsed < 900*time.Millisecond || elapsed > 10*time.Second {
		t.Errorf("end of the session: got %s after its start, want about 1s, its deadline", elapsed.Round(time.Millisecond))
	}
	if string(content) != "ready\n" {
		t.Errorf("output before the deadline: got %q, want \"ready\\n\"", content)
	}
	if err := session.Close(); err != nil {
		t.Errorf("Close: got %v, want none", err)
	}
	// The connection is not lost by a deadline of one session.
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session after the deadline: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-041
func (w *world) testConnectionCut(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, "")
	connection := s.connect(ctx)

	session, err := connection.Start(ctx, remote(t, remoteStay))
	if err != nil {
		t.Fatalf("Start: got the error %v, want none", err)
	}
	reader := bufio.NewReader(session.Stdout())
	if line, err := reader.ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("first line: got %q and %v, want \"ready\\n\"", line, err)
	}
	relayed.cut()

	outcome := session.Wait()
	var lost *ConnectionLostError
	if !errors.As(outcome, &lost) || lost.Server != "web1" {
		t.Fatalf("outcome of the session in progress: got %v, want a lost connection to web1", outcome)
	}
	var failed *CommandError
	if errors.As(outcome, &failed) {
		t.Errorf("outcome of the session in progress: got a command error, want none, because the command did not report a status")
	}
	if err := session.Close(); err != nil {
		t.Errorf("Close: got %v, want none", err)
	}
	select {
	case <-connection.Lost():
	case <-time.After(5 * time.Second):
		t.Errorf("Lost: got an open channel, want a closed one")
	}
	// Nothing is sent again on the lost connection.
	before := relayed.accepted.Load()
	if _, err := connection.Start(ctx, remote(t, remoteMarker)); !errors.As(err, &lost) {
		t.Errorf("Start on the lost connection: got %v, want a lost connection", err)
	}
	if got := relayed.accepted.Load(); got != before {
		t.Errorf("connections to the server after the loss: got %d more, want none", got-before)
	}

	// The form that a user sees.
	e := structured(t, lost.Structured(false, ""))
	if e.Code != exit.SSHConnectionLost || e.Class != exit.Refused || e.Scope.Server != "web1" {
		t.Errorf("error while nothing was changed: got the code %s, the class %d and the server %q, want %s, %d and web1", e.Code, e.Class, e.Scope.Server, exit.SSHConnectionLost, exit.Refused)
	}
	e = structured(t, lost.Structured(true, "create the container of web"))
	if e.Code != exit.SSHConnectionLost || e.Class != exit.Partial {
		t.Errorf("error after a change: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHConnectionLost, exit.Partial)
	}
	var commands []string
	for _, next := range e.Next {
		commands = append(commands, next.Command)
	}
	if text := strings.Join(commands, "\n"); !strings.Contains(text, "starshift status") || !strings.Contains(text, "starshift recover") || !strings.Contains(e.Observed, "create the container of web") {
		t.Errorf("error after a change: got the commands %q and the observed state %q, want starshift status, starshift recover and the last change attempted", commands, e.Observed)
	}

	// To read, the connection is restored by a new Connect.
	restored := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, restored, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session of the restored connection: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
	if _, _, outcome := output(ctx, t, restored, remoteNoMarker, nil); outcome != nil {
		t.Errorf("marker on the server: got one (%v), want none, because nothing ran after the loss", outcome)
	}
	if !processGone(connection.pid) {
		t.Errorf("master process %d of the lost connection: got a running process, want none", connection.pid)
	}
}

// Spec: HST-041
func (w *world) testMasterKilled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, "")
	connection := s.connect(ctx)

	session, err := connection.Start(ctx, remote(t, remoteStay))
	if err != nil {
		t.Fatalf("Start: got the error %v, want none", err)
	}
	if line, err := bufio.NewReader(session.Stdout()).ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("first line: got %q and %v, want \"ready\\n\"", line, err)
	}
	if err := syscall.Kill(connection.pid, syscall.SIGKILL); err != nil {
		t.Fatalf("killing the master: %v", err)
	}
	var lost *ConnectionLostError
	if outcome := session.Wait(); !errors.As(outcome, &lost) {
		t.Errorf("outcome of the session in progress: got %v, want a lost connection", outcome)
	}
	if err := session.Close(); err != nil {
		t.Errorf("Close: got %v, want none", err)
	}
	if _, err := connection.Start(ctx, remote(t, remoteMarker)); !errors.As(err, &lost) {
		t.Errorf("Start on the lost connection: got %v, want a lost connection", err)
	}

	// A session process that finds no master opens no connection that
	// logs in. The socket of the killed master is still there, so a
	// client is started for this session; it must not run the command.
	orphan := &Connection{
		dialer: s.dialer, server: "web1", destination: connection.destination, name: connection.name,
		places: make(chan struct{}, MaxSessions), lost: make(chan struct{}), done: make(chan struct{}),
		sessions: map[*Session]struct{}{}, stop: func() {},
	}
	if !exists(t, filepath.Join(s.dialer.runtime.Path(), connection.name)) {
		t.Fatalf("control socket of the killed master: got none, want the file that the master left")
	}
	_, _, outcome := output(ctx, t, orphan, remoteMarker, nil)
	if !errors.As(outcome, &lost) {
		t.Errorf("session without a master: got %v, want a lost connection", outcome)
	}
	orphan.work.Wait()

	restored := s.connect(ctx)
	if _, _, outcome := output(ctx, t, restored, remoteNoMarker, nil); outcome != nil {
		t.Errorf("marker on the server: got one (%v), want none, because a session without a master runs nothing", outcome)
	}
}

// Spec: HST-038, HST-041
func (w *world) testKeepAlives(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, "")
	// The master is checked every second, so that the moment at which it
	// gives the connection up is seen at once.
	s.dialer.check = time.Second
	connection := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Fatalf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}

	// The path stops passing packets in both directions.
	relayed.freeze()
	begin := time.Now()
	select {
	case <-connection.Lost():
	case <-ctx.Done():
		t.Fatalf("Lost: got an open channel after %s without an answer to a keep-alive, want a lost connection after 45s", time.Since(begin).Round(time.Second))
	}
	// Three keep-alives at intervals of 15s stay unanswered. The first is
	// sent up to 15s after the last data.
	if elapsed := time.Since(begin); elapsed < 40*time.Second || elapsed > 70*time.Second {
		t.Errorf("loss of the connection: got %s after the path stopped, want about 45s to 60s", elapsed.Round(time.Second))
	}
	var lost *ConnectionLostError
	if _, err := connection.Start(ctx, remote(t, remoteEcho)); !errors.As(err, &lost) {
		t.Errorf("Start on the lost connection: got %v, want a lost connection", err)
	}
}

// Spec: HST-040, HST-042
func (w *world) testNotReachable(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: closedPort(t)}}, nil, "")
	results := s.dialer.ConnectAll(ctx, []Target{{Server: "web1"}})
	if len(results) != 1 || results[0].Connection != nil || results[0].Attempts != 4 {
		t.Fatalf("results: got %+v, want one result without a connection after 4 attempts", results)
	}
	e := structured(t, results[0].Err)
	if e.Code != exit.SSHRefused || e.Class != exit.Refused || e.Scope.Server != "web1" {
		t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1", e.Code, e.Class, e.Scope.Server, exit.SSHRefused, exit.Refused)
	}
	if !strings.Contains(e.Observed, "4 attempts") {
		t.Errorf("observed state: got %q, want the 4 attempts", e.Observed)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.retries) != 3 || len(s.waits) != 3 {
		t.Fatalf("retries: got %d retries and %d waits, want 3 and 3", len(s.retries), len(s.waits))
	}
	for i, retry := range s.retries {
		if retry.Server != "web1" || retry.Hop != "web1" || retry.Attempt != i+1 || retry.Reason != "connection refused" || retry.Code != exit.SSHRefused {
			t.Errorf("retry %d: got %+v, want the server and hop web1, the attempt %d and the reason \"connection refused\"", i+1, retry, i+1)
		}
		base := 2 * time.Second << i
		if s.waits[i] < base/2 || s.waits[i] > base*3/2 || retry.Wait != s.waits[i] {
			t.Errorf("wait before retry %d: got %s (reported as %s), want %s to %s", i+1, s.waits[i], retry.Wait, base/2, base*3/2)
		}
	}
}

// Spec: HST-040
func (w *world) testRetryUntilAccepted(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The port refuses two connections. The relay starts to listen on it
	// when the second retry is announced.
	port := closedPort(t)
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: port}}, nil, "")
	announce := s.dialer.onRetry
	s.dialer.onRetry = func(r Retry) {
		announce(r)
		if r.Attempt == 2 {
			startRelay(t, "tcp", "127.0.0.1:"+strconv.Itoa(port), w.target())
		}
	}
	connection, err := s.dialer.Connect(ctx, Target{Server: "web1"})
	if err != nil {
		t.Fatalf("Connect: got the error %v, want a connection at the third attempt", err)
	}
	s.note(connection)
	s.mu.Lock()
	retries := len(s.retries)
	s.mu.Unlock()
	if retries != 2 {
		t.Errorf("retries: got %d, want 2", retries)
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-040
func (w *world) testNotRetried(t *testing.T) {
	t.Parallel()
	other := filepath.Join(t.TempDir(), "other")
	generate := exec.CommandContext(context.Background(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", other) //nolint:gosec // The program is a fixed name, and the path lies in a temporary directory of the test.
	if out, err := generate.CombinedOutput(); err != nil {
		t.Fatalf("generating a key: %v\n%s", err, out)
	}
	publicKey, err := os.ReadFile(other + ".pub") //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil {
		t.Fatalf("reading the public key: %v", err)
	}
	// A key of the same type that is not the host key of the server.
	fields := strings.Fields(string(publicKey))
	if len(fields) < 2 {
		t.Fatalf("public key: got %q, want a key type and a key", publicKey)
	}
	otherKey := fields[0] + " " + fields[1]

	tests := []struct {
		name       string
		knownHosts func(host string, port int) string
		identity   string
		want       exit.Code
		command    string
	}{
		{
			name:       "unknown_host_key",
			knownHosts: func(string, int) string { return "" },
			want:       exit.SSHHostKeyUnknown,
			command:    "starshift server trust --servers web1",
		},
		{
			name: "changed_host_key",
			knownHosts: func(host string, port int) string {
				return "[" + host + "]:" + strconv.Itoa(port) + " " + otherKey + "\n"
			},
			want:    exit.SSHHostKeyChanged,
			command: "starshift server trust --servers web1 --replace",
		},
		{
			name: "revoked_host_key",
			knownHosts: func(host string, port int) string {
				return "[" + host + "]:" + strconv.Itoa(port) + " " + w.server.HostKey + "\n@revoked * " + w.server.HostKey + "\n"
			},
			want: exit.SSHHostKeyRevoked,
		},
		{
			name:     "key_that_the_server_rejects",
			identity: other,
			want:     exit.SSHAuthentication,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
			var knownHosts *string
			if test.knownHosts != nil {
				content := test.knownHosts("127.0.0.1", relayed.port())
				knownHosts = &content
			}
			s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, knownHosts, test.identity)
			connection, err := s.dialer.Connect(ctx, Target{Server: "web1"})
			if err == nil {
				s.note(connection)
				t.Fatalf("Connect: got a connection, want the error %s", test.want)
			}
			e := structured(t, err)
			if e.Code != test.want || e.Class != exit.Refused || e.Scope.Server != "web1" {
				t.Errorf("error: got the code %s, the class %d and the server %q, want %s, %d and web1", e.Code, e.Class, e.Scope.Server, test.want, exit.Refused)
			}
			if test.command != "" && e.Next[0].Command != test.command {
				t.Errorf("next action: got the command %q, want %q", e.Next[0].Command, test.command)
			}
			if got := relayed.accepted.Load(); got != 1 {
				t.Errorf("connection attempts that reached the server: got %d, want exactly 1", got)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.retries) != 0 {
				t.Errorf("retries: got %d, want none", len(s.retries))
			}
		})
	}
}

// Spec: HST-038, HST-040, CLI-009
func (w *world) testTimeouts(t *testing.T) {
	t.Parallel()
	// A listener that accepts a connection and stays silent.
	silent := func(connection net.Conn) {
		_, _ = io.Copy(io.Discard, connection)
		_ = connection.Close()
	}
	t.Run("no_answer_within_the_connect_timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s := w.newSite(t, Settings{ConnectTimeout: 2 * time.Second}, []address{{name: "web1", host: "127.0.0.1", port: listener(t, silent)}}, nil, "")
		begin := time.Now()
		_, err := s.dialer.Connect(ctx, Target{Server: "web1"})
		elapsed := time.Since(begin)
		e := structured(t, err)
		if e.Code != exit.SSHTimeout || e.Class != exit.Refused {
			t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHTimeout, exit.Refused)
		}
		if !strings.Contains(e.Cause, "connection timed out after 2s") || !strings.Contains(e.Cause, "--connect-timeout") {
			t.Errorf("cause: got %q, want \"connection timed out after 2s\" and the option --connect-timeout", e.Cause)
		}
		// Four attempts of 2s each; the waits between them are not waited
		// for in this test.
		if elapsed < 8*time.Second || elapsed > 20*time.Second {
			t.Errorf("four attempts: got %s, want about 8s", elapsed.Round(time.Millisecond))
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.retries) != 3 || s.retries[0].Reason != "connection timed out" {
			t.Errorf("retries: got %+v, want 3 with the reason \"connection timed out\"", s.retries)
		}
	})
	t.Run("authentication_not_completed_within_its_limit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s := w.newSite(t, Settings{ConnectTimeout: 30 * time.Second}, []address{{name: "web1", host: "127.0.0.1", port: listener(t, silent)}}, nil, "")
		// The time limit of the authentication is shortened. It counts
		// from the moment the client reports the connection as
		// established, and it ends the attempt long before the 30s that
		// the client itself would wait.
		s.dialer.authentication = time.Second
		begin := time.Now()
		_, err := s.dialer.Connect(ctx, Target{Server: "web1"})
		elapsed := time.Since(begin)
		e := structured(t, err)
		if e.Code != exit.SSHTimeout || !strings.Contains(e.Cause, "authentication") || !strings.Contains(e.Cause, "1s") {
			t.Errorf("error: got the code %s and the cause %q, want %s and the time limit of the authentication, 1s", e.Code, e.Cause, exit.SSHTimeout)
		}
		if elapsed < 900*time.Millisecond || elapsed > 10*time.Second {
			t.Errorf("end of the attempt: got %s, want about 1s", elapsed.Round(time.Millisecond))
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.retries) != 0 {
			t.Errorf("retries: got %d, want none", len(s.retries))
		}
	})
	t.Run("closed_before_the_identification", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		closing := func(connection net.Conn) { _ = connection.Close() }
		s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: listener(t, closing)}}, nil, "")
		results := s.dialer.ConnectAll(ctx, []Target{{Server: "web1"}})
		if got := code(results[0].Err); got != exit.SSHClosedEarly || results[0].Attempts != 4 {
			t.Errorf("result: got the error %v after %d attempts, want %s after 4", results[0].Err, results[0].Attempts, exit.SSHClosedEarly)
		}
	})
	t.Run("limit_of_the_invocation", func(t *testing.T) {
		limited, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s := w.newSite(t, Settings{Timeout: time.Second, ConnectTimeout: 30 * time.Second}, []address{{name: "web1", host: "127.0.0.1", port: listener(t, silent)}}, nil, "")
		results := s.dialer.ConnectAll(limited, []Target{{Server: "web1"}})
		e := structured(t, results[0].Err)
		if e.Code != exit.TimeoutInvocation || e.Class != exit.Failed {
			t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.TimeoutInvocation, exit.Failed)
		}
		if text := e.Message + " " + e.Cause; !strings.Contains(text, "--timeout") || !strings.Contains(text, "1s") || !strings.Contains(text, "web1") {
			t.Errorf("error: got %q, want the option --timeout, its value 1s and the step in progress", text)
		}
	})
}

// Spec: HST-017
func (w *world) testControlSocket(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	relayed := startRelay(t, "tcp", "127.0.0.1:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "127.0.0.1", port: relayed.port()}}, nil, "")
	// Something else lies where the control socket of the first
	// connection would be created.
	taken := filepath.Join(s.dialer.runtime.Path(), "c1")
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatalf("creating a folder: %v", err)
	}
	begin := time.Now()
	connection, err := s.dialer.Connect(ctx, Target{Server: "web1"})
	if err == nil {
		s.note(connection)
		t.Fatalf("Connect: got a connection, want the error %s", exit.SSHControlSocket)
	}
	e := structured(t, err)
	if e.Code != exit.SSHControlSocket || e.Class != exit.Refused {
		t.Errorf("error: got the code %s and the class %d, want %s and %d", e.Code, e.Class, exit.SSHControlSocket, exit.Refused)
	}
	if !strings.Contains(e.Cause, taken) || !strings.Contains(e.Cause, "already exists") {
		t.Errorf("cause: got %q, want the path %s and the reason", e.Cause, taken)
	}
	if elapsed := time.Since(begin); elapsed > 10*time.Second {
		t.Errorf("end of the attempt: got %s, want an end at once, not at the time limit", elapsed.Round(time.Millisecond))
	}
	if got := relayed.accepted.Load(); got != 1 {
		t.Errorf("connection attempts: got %d, want 1, because the failure is not retried", got)
	}
}

// Spec: HST-039, HST-042
func (w *world) testSeveralServers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// Five servers, each on a loopback address of its own. Two of them
	// cannot be reached.
	var addresses []address
	var targets []Target
	for i := range 5 {
		name := "web" + strconv.Itoa(i+1)
		host := "127.0.0." + strconv.Itoa(i+2)
		port := closedPort(t)
		if i != 1 && i != 3 {
			port = startRelay(t, "tcp", host+":0", w.target()).port()
		}
		addresses = append(addresses, address{name: name, host: host, port: port})
		targets = append(targets, Target{Server: name})
	}
	s := w.newSite(t, Settings{}, addresses, nil, "")
	results := s.dialer.ConnectAll(ctx, targets)
	if len(results) != len(targets) {
		t.Fatalf("results: got %d, want one for each of the %d servers", len(results), len(targets))
	}
	for i, result := range results {
		if result.Server != targets[i].Server {
			t.Errorf("result %d: got the server %s, want %s", i+1, result.Server, targets[i].Server)
		}
		if result.Connection != nil {
			s.note(result.Connection)
		}
		if i == 1 || i == 3 {
			if result.Connection != nil || code(result.Err) != exit.SSHRefused {
				t.Errorf("%s: got a connection or the error %v, want the error %s", result.Server, result.Err, exit.SSHRefused)
			}
			continue
		}
		if result.Err != nil || result.Connection == nil {
			t.Errorf("%s: got the error %v, want a connection", result.Server, result.Err)
			continue
		}
		if stdout, _, outcome := output(ctx, t, result.Connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
			t.Errorf("%s: got %q and %v, want \"out\\n\" and none", result.Server, stdout, outcome)
		}
	}
}

// Spec: HST-016
func (w *world) testForwarding(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)

	listeners := func() string {
		stdout, _, outcome := output(ctx, t, connection, remoteListener, nil)
		if outcome != nil {
			t.Fatalf("reading the listeners of the server: %v", outcome)
		}
		return strings.TrimSpace(stdout)
	}
	if got := listeners(); got != "0" {
		t.Fatalf("listeners on 127.0.0.1:%d of the server before the forwarding: got %s, want 0", forwardedPort, got)
	}
	forward, err := connection.forwardingArguments(forwardedPort, false)
	if err != nil {
		t.Fatalf("forwardingArguments: got the error %v, want none", err)
	}
	if text, err := s.dialer.control(ctx, forward); err != nil {
		t.Fatalf("control command that adds the forwarding: got the error %v and %q, want none", err, text)
	}
	if got := listeners(); got != "1" {
		t.Errorf("listeners on 127.0.0.1:%d of the server with the forwarding: got %s, want 1", forwardedPort, got)
	}
	cancelForwarding, err := connection.forwardingArguments(forwardedPort, true)
	if err != nil {
		t.Fatalf("forwardingArguments: got the error %v, want none", err)
	}
	if text, err := s.dialer.control(ctx, cancelForwarding); err != nil || text != "" {
		t.Fatalf("control command that cancels the forwarding: got the error %v and %q, want none", err, text)
	}
	if got := listeners(); got != "0" {
		t.Errorf("listeners on 127.0.0.1:%d of the server after the cancellation: got %s, want 0", forwardedPort, got)
	}
}

// Spec: HST-018
func (w *world) testIPv6(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The test server is published on the IPv4 loopback address. The
	// relay makes it reachable on the IPv6 loopback address.
	relayed := startRelay(t, "tcp6", "[::1]:0", w.target())
	s := w.newSite(t, Settings{}, []address{{name: "web1", host: "::1", port: relayed.port()}}, nil, "")
	connection := s.connect(ctx)
	if got, ok := connection.Address(); !ok || !got.Is6() || got.String() != "::1" {
		t.Errorf("Address: got %v, %t, want the IPv6 address ::1", got, ok)
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session over IPv6: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-017
func (w *world) testIdleConnection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)
	// The master would end after 55s without a client. The checks of the
	// connection keep it for an invocation that has no session for longer.
	select {
	case <-connection.Lost():
		t.Fatalf("Lost: got a lost connection, want an open one")
	case <-time.After(75 * time.Second):
	}
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Errorf("session after 75s without one: got %q and %v, want \"out\\n\" and none", stdout, outcome)
	}
}

// Spec: HST-017
func (w *world) testKilledInvocation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// A second process connects, reports the master and is killed. The
	// folders of the helper belong to this test.
	helper := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestKilledInvocationHelper$", "-test.v") //nolint:gosec // The program is the test binary itself.
	helper.Env = append(os.Environ(),
		helperVariable+"="+strings.Join([]string{w.server.Address, strconv.Itoa(w.server.Port), w.server.Account, w.server.IdentityFile, w.server.HostKey}, "\t"),
		"TMPDIR="+t.TempDir(),
	)
	stdout, err := helper.StdoutPipe()
	if err != nil {
		t.Fatalf("pipe of the helper: %v", err)
	}
	if err := helper.Start(); err != nil {
		t.Fatalf("starting the helper: %v", err)
	}
	var pid int
	var lines []string
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
		if text, ok := strings.CutPrefix(scanner.Text(), "master "); ok {
			pid, _ = strconv.Atoi(text)
			break
		}
	}
	if pid == 0 {
		_ = helper.Process.Kill()
		_ = helper.Wait()
		t.Fatalf("helper: got no master process, want one; the helper wrote:\n%s", strings.Join(lines, "\n"))
	}
	if err := helper.Process.Kill(); err != nil {
		t.Fatalf("killing the helper: %v", err)
	}
	killed := time.Now()
	_, _ = io.Copy(io.Discard, stdout)
	_ = helper.Wait()

	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		t.Fatalf("master process %d: got none right after the invocation was killed, want it to end by itself later", pid)
	}
	deadline := killed.Add(60 * time.Second)
	for !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("master process %d: got a running process 60s after the invocation was killed, want none", pid)
		}
		time.Sleep(100 * time.Millisecond)
	}
	elapsed := time.Since(killed)
	t.Logf("the master ended %s after the invocation was killed", elapsed.Round(100*time.Millisecond))
	if elapsed < 30*time.Second {
		t.Errorf("end of the master: got %s after the invocation was killed, want an end by itself after 30s to 60s", elapsed.Round(time.Second))
	}
}

// TestKilledInvocationHelper is the process that testKilledInvocation
// kills. It connects to the test server, runs a session, prints the
// process of the master and stays.
func TestKilledInvocationHelper(t *testing.T) {
	value := os.Getenv(helperVariable)
	if value == "" {
		t.Skip("runs only as the helper process of another test")
	}
	fields := strings.Split(value, "\t")
	if len(fields) != 5 {
		t.Fatalf("helper: got %d fields, want 5", len(fields))
	}
	port, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	ctx := context.Background()
	// The temporary directory of this process is a folder of the test
	// that started it, so everything the helper creates lies in there.
	client, err := FindClient(ctx, clientEnvironment(t))
	if err != nil {
		t.Fatalf("FindClient: %v", err)
	}
	w := &world{client: client, server: &testserver.Server{Address: fields[0], Port: port, Account: fields[2], IdentityFile: fields[3], HostKey: fields[4]}}
	s := w.newSite(t, Settings{}, w.direct(), nil, "")
	connection := s.connect(ctx)
	if stdout, _, outcome := output(ctx, t, connection, remoteEcho, nil); stdout != "out\n" || outcome != nil {
		t.Fatalf("session: got %q and %v", stdout, outcome)
	}
	if _, err := os.Stdout.WriteString("master " + strconv.Itoa(connection.pid) + "\n"); err != nil {
		t.Fatalf("helper: %v", err)
	}
	// The process is killed here.
	time.Sleep(5 * time.Minute)
}
