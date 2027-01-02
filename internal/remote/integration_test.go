//go:build integration

package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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

	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// helperVariable names the server and the lock for the helper process of
// the tests of a killed client.
const helperVariable = "STARSHIFT_TEST_REMOTE_KILLED_CLIENT"

// The names of the two test servers in the inventory of the tests.
const (
	web1 = "web1"
	web2 = "web2"
)

// world is what the integration tests share: two test servers and the
// OpenSSH client of the machine.
type world struct {
	client  transport.Client
	servers []*testserver.Server
	// objects holds the name of the container, the network, the volume and
	// the image of each test server.
	objects []string
}

// TestIntegration runs the tests that need the test servers. They share
// two servers and contact nothing but loopback addresses.
func TestIntegration(t *testing.T) {
	if os.Getenv(helperVariable) != "" {
		t.Skip("the helper process of another test")
	}
	ctx := context.Background()
	client, err := transport.FindClient(ctx, transport.NewEnvironment(func(name string) string {
		if name == "PATH" {
			return os.Getenv("PATH")
		}
		return ""
	}))
	if err != nil {
		t.Fatalf("FindClient: got the error %v, want the OpenSSH client of the machine", err)
	}
	t.Logf("OpenSSH client %s at %s", client.Version, client.Path)

	w := &world{client: client}
	// This function is registered first and so runs last, after the test
	// servers have been removed.
	t.Cleanup(func() { w.nothingLeft(t) })
	for range 2 {
		w.servers = append(w.servers, testserver.Start(ctx, t, testserver.EngineMinimum))
	}
	t.Run("servers", w.testServers)
	if t.Failed() {
		return
	}

	// The tests of the group run at the same time. The group ends when all
	// have ended.
	t.Run("group", func(t *testing.T) {
		t.Run("values_arrive_unchanged", w.testValues)
		t.Run("changes", w.testChanges)
		t.Run("large_files", w.testLargeFiles)
		t.Run("hostile_names", w.testHostileNames)
		t.Run("result_lines", w.testResultLines)
		t.Run("lost_lock", w.testLostLock)
		t.Run("deadline", w.testDeadline)
		t.Run("stream", w.testStream)
		t.Run("take_and_release", w.testTakeAndRelease)
		t.Run("ends_of_a_session", w.testSessionEnds)
		t.Run("held_lock", w.testHeldLock)
		t.Run("server_not_reached", w.testServerNotReached)
		t.Run("freeze", w.testFreeze)
		t.Run("lock_wait", w.testLockWait)
		t.Run("heartbeats_beyond_the_lifetime", w.testHeartbeats)
		t.Run("client_killed", w.testClientKilled)
		t.Run("client_killed_on_a_dead_path", w.testClientKilledOnDeadPath)
		t.Run("connection_cut", w.testConnectionCut)
		t.Run("path_dead", w.testPathDead)
		t.Run("script_in_progress_when_the_connection_is_cut", w.testScriptCut)
	})
	// The restart disturbs every other test of its server, so it runs alone.
	t.Run("server_restarted", w.testServerRestarted)
}

// nothingLeft fails the test when an object of a test server of this test
// still exists.
func (w *world) nothingLeft(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, name := range w.objects {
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
	}
	if len(w.objects) > 0 && !t.Failed() {
		t.Logf("no container, network, volume or image of %s is left", strings.Join(w.objects, " and "))
	}
}

// docker runs one command of the docker program and returns its standard
// output. No shell is involved.
func docker(ctx context.Context, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", arguments...) //nolint:gosec // The program has a fixed name, and the arguments are constants and names of test servers.
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
	}
	return stdout.String(), nil
}

// address is one server entry of a test: a name, the test server, and the
// loopback address and port on which the test reaches it.
type address struct {
	name   string
	server *testserver.Server
	host   string
	port   int
}

// direct is a test server at its own address.
func (w *world) direct(name string, index int) address {
	server := w.servers[index]
	return address{name: name, server: server, host: server.Address, port: server.Port}
}

// relayed is a test server behind a relay of the test. The relay of the
// second server listens on another loopback address than the first server
// has: one invocation reaches two servers only at two addresses, and both
// test servers publish their port on the same one.
func (w *world) relayed(ctx context.Context, t *testing.T, name string, index int) (address, *relay) {
	t.Helper()
	server := w.servers[index]
	host := "127.0.0." + strconv.Itoa(index+1)
	r := startRelay(ctx, t, host, net.JoinHostPort(server.Address, strconv.Itoa(server.Port)))
	return address{name: name, server: server, host: host, port: r.port()}, r
}

// both returns the two test servers as the servers of one invocation: the
// first at its own address, the second behind a relay.
func (w *world) both(ctx context.Context, t *testing.T) []address {
	t.Helper()
	second, _ := w.relayed(ctx, t, web2, 1)
	return []address{w.direct(web1, 0), second}
}

// site is the dialer of one test with its connections. Everything that it
// creates on the machine lies in one temporary directory of the test.
type site struct {
	t      *testing.T
	dialer *transport.Dialer
	folder string
	closed sync.Once
}

// newSite creates a dialer for the addresses. The trust sources of the
// site hold the host key of the test server of each address, which was
// read from the server itself, and host key checking is never switched
// off. The dialer is closed with the test, and the test fails when a
// process of the site still runs afterwards.
func (w *world) newSite(t *testing.T, addresses ...address) *site {
	t.Helper()
	folder := t.TempDir()
	for _, name := range []string{"home", "tmp"} {
		if err := os.Mkdir(filepath.Join(folder, name), 0o700); err != nil {
			t.Fatalf("create the folders of the site: got %v, want no error", err)
		}
	}
	values := map[string]string{
		"PATH":   os.Getenv("PATH"),
		"HOME":   filepath.Join(folder, "home"),
		"TMPDIR": filepath.Join(folder, "tmp"),
	}
	env := transport.NewEnvironment(func(name string) string { return values[name] })

	servers := make([]transport.Server, 0, len(addresses))
	var trusted strings.Builder
	for _, a := range addresses {
		servers = append(servers, transport.Server{Name: a.name, Host: a.host, User: a.server.Account, Port: a.port, IdentityFile: a.server.IdentityFile})
		trusted.WriteString("[" + a.host + "]:" + strconv.Itoa(a.port) + " " + a.server.HostKey + "\n")
	}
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
	// The keys are given as the value of the variable for known hosts,
	// the one trust source of a site without a project.
	trust, err := transport.NewTrust(nil, trusted.String(), nil, runtime)
	if err != nil {
		t.Fatalf("NewTrust: got %v, want no error", err)
	}
	dialer, err := transport.NewDialer(transport.DialerOptions{
		Client:        w.client,
		Environment:   env,
		Configuration: configuration,
		File:          generated,
		RuntimeDir:    runtime,
		Trust:         trust,
	})
	if err != nil {
		t.Fatalf("NewDialer: got %v, want no error", err)
	}
	s := &site{t: t, dialer: dialer, folder: folder}
	t.Cleanup(s.close)
	return s
}

// close closes the dialer and fails the test when a process that the site
// started still runs. The client processes of a site work in its runtime
// directory, which lies in the folder of the site.
func (s *site) close() {
	s.closed.Do(func() {
		if err := s.dialer.Close(context.Background()); err != nil {
			s.t.Errorf("Close of the dialer: got %v, want no error", err)
		}
		noProcessIn(s.t, s.folder)
	})
}

// connect opens the shared connection to a server of the site.
func (s *site) connect(ctx context.Context, server string) *transport.Connection {
	s.t.Helper()
	connection, err := s.dialer.Connect(ctx, transport.Target{Server: server})
	if err != nil {
		s.t.Fatalf("Connect to %s: got %v, want a connection", server, err)
	}
	return connection
}

// runner returns the Runner of a connection.
func runner(t *testing.T, connection *transport.Connection) *Runner {
	t.Helper()
	r, err := New(connection)
	if err != nil {
		t.Fatalf("New: got %v, want a runner", err)
	}
	return r
}

// relay passes connections on a loopback address to a test server. A test
// cuts or freezes the connections that pass through it.
type relay struct {
	listener net.Listener
	target   string
	frozen   atomic.Bool
	released chan struct{}

	mu          sync.Mutex
	connections []net.Conn
	group       sync.WaitGroup
}

// startRelay listens on a free port of a loopback address and passes
// every connection to the target.
func startRelay(ctx context.Context, t *testing.T, host, target string) *relay {
	t.Helper()
	var config net.ListenConfig
	// The relay lasts until the test ends, whatever ends ctx.
	listener, err := config.Listen(context.WithoutCancel(ctx), "tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatalf("listen on the loopback address %s: got %v, want a listener", host, err)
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

// The test scripts. Each is a constant text that the shell of the fixed
// scripts reads from its standard input, as it reads a fixed script: the
// values follow the text, each followed by one NUL byte, and the last line
// is one compound command that ends the shell.
const (
	probePrelude = `set -u
LC_ALL=C
export LC_ALL
value() { IFS= read -r -d '' "$1" || exit 64; }
`
	probeEpilogue = `{ main; exit; }
`

	// toolsProbe prints the versions of the programs of the server and the
	// name of its host.
	toolsProbe = probePrelude + `main() {
	local name
	printf 'bash %s\n' "$BASH_VERSION"
	sync --version | head -n 1
	flock --version
	printf 'kernel %s\n' "$(uname -r)"
	IFS= read -r name </etc/hostname
	printf 'host %s\n' "$name"
}
` + probeEpilogue

	// factsProbe shows two behaviours of the utilities that the fixed
	// scripts allow for: whether mkdir sets the set-group-ID bit from its
	// mode, and whether sync accepts a name that is no valid text. Values:
	// state directory, name.
	factsProbe = probePrelude + `main() {
	local root name
	value root
	value name
	mkdir -m 2770 -- "$root/facts" || exit 1
	printf 'mkdir %s\n' "$(stat -c %a -- "$root/facts")"
	: >"$root/facts/$name" || exit 1
	if sync -- "$root/facts/$name"; then
		printf 'sync-name accepted\n'
	else
		printf 'sync-name refused\n'
	fi
	if sync -- "$root/facts"; then
		printf 'sync-directory accepted\n'
	else
		printf 'sync-directory refused\n'
	fi
	rm -r -- "$root/facts" || exit 1
}
` + probeEpilogue

	// prepareProbe creates a state directory as far as a lock session
	// needs it: the directory and its directory of lock files. Values:
	// state directory.
	prepareProbe = probePrelude + `main() {
	local root
	value root
	umask 0077
	mkdir -- "$root" "$root/locks" || exit 1
	chmod -- 2770 "$root" "$root/locks" || exit 1
	sync -- "$root/locks" "$root" || exit 1
}
` + probeEpilogue

	// snapshotProbe prints every entry below the state directory: path,
	// kind, mode and size, each followed by a NUL byte, and after them the
	// content of a regular file. Values: state directory.
	snapshotProbe = probePrelude + `main() {
	local root path kind mode size
	value root
	cd -- "$root" || exit 3
	while IFS= read -r -d '' path; do
		size=0
		if [[ -L $path ]]; then
			kind=link
		elif [[ -d $path ]]; then
			kind=directory
		elif [[ -f $path ]]; then
			kind=file
			size=$(stat -c %s -- "$path") || exit 1
		else
			kind=other
		fi
		mode=$(stat -c %a -- "$path") || exit 1
		printf '%s\0%s\0%s\0%s\0' "${path#./}" "$kind" "$mode" "$size"
		if [[ $kind == file ]]; then
			head -c "$size" -- "$path" || exit 1
		fi
	done < <(find . -mindepth 1 -print0)
}
` + probeEpilogue

	// readProbe prints a file. Its status is 4 for a file that does not
	// exist. Values: state directory, path.
	readProbe = probePrelude + `main() {
	local root path
	value root
	value path
	if [[ ! -e $root/$path && ! -L $root/$path ]]; then
		exit 4
	fi
	cat -- "$root/$path" || exit 1
}
` + probeEpilogue

	// freeProbe tries a kernel lock on a file without waiting and gives it
	// up at once. It prints "free", "held" or "missing". Values: state
	// directory, path.
	freeProbe = probePrelude + `main() {
	local root path status
	value root
	value path
	if [[ ! -e $root/$path ]]; then
		printf 'missing\n'
		exit 0
	fi
	exec 9<"$root/$path" || exit 1
	flock -x -n -E 90 9
	status=$?
	case "$status" in
	0) printf 'free\n' ;;
	90) printf 'held\n' ;;
	*) exit 1 ;;
	esac
}
` + probeEpilogue

	// quietProbe waits until no fixed script and no end of a lock session
	// holds a step lock, at most for the seconds given. Values: state
	// directory, step lock, seconds.
	quietProbe = probePrelude + `main() {
	local root path seconds
	value root
	value path
	value seconds
	exec 9<"$root/$path" || exit 1
	flock -x -w "$seconds" -E 90 9
}
` + probeEpilogue

	// holdProbe takes a kernel lock on a file, prints "held" and keeps the
	// lock until it reads a line or the end of its input. Values: state
	// directory, path, "shared" or "exclusive".
	holdProbe = probePrelude + `main() {
	local root path mode line
	value root
	value path
	value mode
	exec 9<"$root/$path" || exit 1
	case "$mode" in
	shared) flock -s -n 9 || exit 1 ;;
	*) flock -x -n 9 || exit 1 ;;
	esac
	printf 'held\n'
	IFS= read -r line
	exit 0
}
` + probeEpilogue

	// processesProbe prints the processes whose working directory is the
	// state directory or lies below it, one per line. Every fixed script
	// and every lock session works in the state directory, and so do the
	// utilities that they start. Values: state directory.
	processesProbe = probePrelude + `main() {
	local root entry cwd
	value root
	for entry in /proc/[0-9]*; do
		cwd=$(readlink -- "$entry/cwd" 2>/dev/null) || continue
		cwd=${cwd% (deleted)}
		if [[ $cwd == "$root" || $cwd == "$root"/* ]]; then
			printf '%s %s\n' "${entry#/proc/}" "$(tr '\0' ' ' <"$entry/cmdline" 2>/dev/null)"
		fi
	done
}
` + probeEpilogue

	// killProbe kills the processes that processesProbe prints. Values:
	// state directory.
	killProbe = probePrelude + `main() {
	local root entry cwd
	value root
	for entry in /proc/[0-9]*; do
		cwd=$(readlink -- "$entry/cwd" 2>/dev/null) || continue
		if [[ $cwd == "$root" || $cwd == "$root"/* ]]; then
			kill -KILL "${entry#/proc/}" 2>/dev/null
		fi
	done
	exit 0
}
` + probeEpilogue

	// storeProbe writes its remaining input to a file, without a lock and
	// not durably, as a person with access to the state directory could.
	// Values: state directory, path; then the content.
	storeProbe = probePrelude + `main() {
	local root path
	value root
	value path
	umask 0007
	mkdir -p -- "$root/${path%/*}" || exit 1
	cat >"$root/$path" || exit 1
}
` + probeEpilogue

	// markersProbe prints every file named "marker" in the places where a
	// value that was run as a command would have created one. Values:
	// state directory.
	markersProbe = probePrelude + `main() {
	local root
	value root
	find "$root" "$HOME" /tmp -name marker -print 2>/dev/null
	exit 0
}
` + probeEpilogue

	// echoProbe reads a number and that many values, and prints each value
	// followed by a NUL byte.
	echoProbe = probePrelude + `main() {
	local count item number=0
	value count
	while [[ $number -lt $count ]]; do
		number=$((number + 1))
		value item
		printf '%s\0' "$item"
	done
	exit 0
}
` + probeEpilogue
)

// framed joins values in the framing of the fixed scripts: each value is
// followed by one NUL byte.
func framed(values ...string) []byte {
	var input []byte
	for _, value := range values {
		input = append(input, value...)
		input = append(input, 0)
	}
	return input
}

// start starts a test script as one session of the connection, with the
// constant command of the fixed scripts, and sends the text and the input.
func start(ctx context.Context, t *testing.T, connection *transport.Connection, text string, input []byte) *transport.Session {
	t.Helper()
	command, err := transport.NewCommand(script.RemoteCommand)
	if err != nil {
		t.Fatalf("NewCommand: got %v, want the command of the fixed scripts", err)
	}
	session, err := connection.Start(ctx, command)
	if err != nil {
		t.Fatalf("start a test script on %s: got %v, want a session", connection.Server(), err)
	}
	if _, err := io.WriteString(session.Stdin(), text); err != nil {
		t.Errorf("send a test script to %s: got %v, want no error", connection.Server(), err)
	}
	if _, err := session.Stdin().Write(input); err != nil {
		t.Errorf("send the input of a test script to %s: got %v, want no error", connection.Server(), err)
	}
	return session
}

// probe runs a test script to its end and returns what it wrote and its
// exit status.
func probe(ctx context.Context, t *testing.T, connection *transport.Connection, text string, input []byte) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	session := start(ctx, t, connection, text, input)
	// The script may have closed its input already.
	_ = session.Stdin().Close()
	var stdout, stderr bytes.Buffer
	var streams sync.WaitGroup
	streams.Go(func() { _, _ = io.Copy(&stdout, session.Stdout()) })
	streams.Go(func() { _, _ = io.Copy(&stderr, session.Stderr()) })
	streams.Wait()
	outcome := session.Wait()
	if err := session.Close(); err != nil {
		t.Errorf("Close of the session of a test script: got %v, want no error", err)
	}
	status, ended := statusOf(outcome)
	if !ended {
		t.Fatalf("test script on %s: got the outcome %v and the error output %q, want an exit status", connection.Server(), outcome, stderr.String())
	}
	if stderr.Len() > 0 {
		t.Logf("test script on %s wrote to standard error: %q", connection.Server(), stderr.String())
	}
	return stdout.String(), status
}

// place is the state directory of one test on one test server, with a
// connection of the test for the fixed scripts and for the test scripts.
// The directory lies in the home directory of the account, because the
// account cannot create /var/lib/starshift.
type place struct {
	t          *testing.T
	name       string
	connection *transport.Connection
	runner     *Runner
	root       string
	// abandoned is true when the connection of the place has ended and
	// another place of the same directory looks for the processes.
	abandoned bool
}

// newPlace connects the site to a server and creates a state directory of
// its own for the test. When the test ends, it fails if a fixed script or
// a lock session still runs in that directory.
func newPlace(ctx context.Context, t *testing.T, s *site, server string) *place {
	t.Helper()
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatalf("random name: got %v, want no error", err)
	}
	p := &place{
		t:    t,
		name: server,
		root: "/home/" + testserver.Account + "/starshift-test-state-" + hex.EncodeToString(random),
	}
	p.connection = s.connect(ctx, server)
	p.runner = runner(t, p.connection)
	if _, status := probe(ctx, t, p.connection, prepareProbe, framed(p.root)); status != 0 {
		t.Fatalf("create the state directory %s on %s: got the status %d, want 0", p.root, server, status)
	}
	t.Cleanup(p.noProcess)
	return p
}

// noProcess fails the test unless every process that works in the state
// directory has ended.
func (p *place) noProcess() {
	p.t.Helper()
	if p.abandoned {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	deadline := time.Now().Add(15 * time.Second)
	for {
		found, status := probe(ctx, p.t, p.connection, processesProbe, framed(p.root))
		if status == 0 && found == "" {
			return
		}
		if time.Now().After(deadline) {
			p.t.Errorf("%s: got the processes %q in %s after 15 seconds (status %d), want none left", p.name, found, p.root, status)
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// server returns the place as a server of an operation.
func (p *place) server() lock.Server {
	return lock.Server{Name: p.name, Account: testserver.Account, Runner: p.runner, Root: p.root}
}

// entry is one entry of a state directory.
type entry struct {
	kind    string
	mode    string
	content string
}

// snapshot returns every entry below the state directory.
func (p *place) snapshot(ctx context.Context) map[string]entry {
	p.t.Helper()
	output, status := probe(ctx, p.t, p.connection, snapshotProbe, framed(p.root))
	if status != 0 {
		p.t.Fatalf("%s: list %s: got the status %d, want 0", p.name, p.root, status)
	}
	found := map[string]entry{}
	rest := output
	for rest != "" {
		var fields [4]string
		for i := range fields {
			field, after, ok := strings.Cut(rest, "\x00")
			if !ok {
				p.t.Fatalf("%s: list %s: got a listing that ends within an entry", p.name, p.root)
			}
			fields[i], rest = field, after
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size > len(rest) {
			p.t.Fatalf("%s: list %s: got the size %q of %q with %d bytes left", p.name, p.root, fields[3], fields[0], len(rest))
		}
		found[fields[0]] = entry{kind: fields[1], mode: fields[2], content: rest[:size]}
		rest = rest[size:]
	}
	return found
}

// unchanged fails the test when the state directory differs from a
// snapshot.
func (p *place) unchanged(ctx context.Context, before map[string]entry) {
	p.t.Helper()
	after := p.snapshot(ctx)
	for path, now := range after {
		if was, existed := before[path]; !existed || was != now {
			p.t.Errorf("%s: %q: got %+v, want it as before (%+v, existed: %t)", p.name, path, now, was, existed)
		}
	}
	for path := range before {
		if _, exists := after[path]; !exists {
			p.t.Errorf("%s: %q: got no such entry, want it as before", p.name, path)
		}
	}
}

// read returns the content of a file of the state directory, and false
// when the file does not exist.
func (p *place) read(ctx context.Context, path string) (string, bool) {
	p.t.Helper()
	content, status := probe(ctx, p.t, p.connection, readProbe, framed(p.root, path))
	switch status {
	case 0:
		return content, true
	case 4:
		return "", false
	default:
		p.t.Fatalf("%s: read %s: got the status %d, want 0 or 4", p.name, path, status)
		return "", false
	}
}

// store writes a file of the state directory without a lock.
func (p *place) store(ctx context.Context, path, content string) {
	p.t.Helper()
	if _, status := probe(ctx, p.t, p.connection, storeProbe, append(framed(p.root, path), content...)); status != 0 {
		p.t.Fatalf("%s: write %s: got the status %d, want 0", p.name, path, status)
	}
}

// free reports whether nobody holds a kernel lock on a lock file of the
// state directory. A lock file that does not exist is free. The test takes
// the lock for a moment to find out, so it does not ask while an
// operation of its own tries the lock.
func (p *place) free(ctx context.Context, path string) bool {
	p.t.Helper()
	answer, status := probe(ctx, p.t, p.connection, freeProbe, framed(p.root, path))
	if status != 0 {
		p.t.Fatalf("%s: try the lock %s: got the status %d, want 0", p.name, path, status)
	}
	return answer != "held\n"
}

// wantFree fails the test unless the lock is free and its holder file
// names nobody.
func (p *place) wantFree(ctx context.Context, files state.Lock) {
	p.t.Helper()
	if !p.free(ctx, files.File) {
		p.t.Errorf("%s: got a held kernel lock on %s, want it free", p.name, files.File)
	}
	if got, _ := p.read(ctx, files.HolderFile); got != "" {
		p.t.Errorf("%s: holder file %s: got %q, want it empty or missing", p.name, files.HolderFile, got)
	}
}

// wantHeld fails the test unless the lock is held and its holder file has
// the content.
func (p *place) wantHeld(ctx context.Context, files state.Lock, holder string) {
	p.t.Helper()
	if p.free(ctx, files.File) {
		p.t.Errorf("%s: got a free kernel lock on %s, want it held", p.name, files.File)
	}
	if got, _ := p.read(ctx, files.HolderFile); got != holder {
		p.t.Errorf("%s: holder file %s: got %q, want %q", p.name, files.HolderFile, got, holder)
	}
}

// quiet waits until no fixed script holds the step lock any more.
func (p *place) quiet(ctx context.Context, files state.Lock) {
	p.t.Helper()
	if _, status := probe(ctx, p.t, p.connection, quietProbe, framed(p.root, files.StepFile, "30")); status != 0 {
		p.t.Fatalf("%s: wait for the step lock %s: got the status %d, want 0 within 30 seconds", p.name, files.StepFile, status)
	}
}

// hold takes a kernel lock on a file of the state directory in a session
// of its own and returns the function that gives it up.
func (p *place) hold(ctx context.Context, path, mode string) func() {
	p.t.Helper()
	session := start(ctx, p.t, p.connection, holdProbe, framed(p.root, path, mode))
	line := make([]byte, len("held\n"))
	if _, err := io.ReadFull(session.Stdout(), line); err != nil || string(line) != "held\n" {
		_ = session.Close()
		p.t.Fatalf("%s: hold the lock %s: got %q and %v, want the lock", p.name, path, line, err)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			// The end of the input ends the script.
			_ = session.Stdin().Close()
			if outcome := session.Wait(); outcome != nil {
				p.t.Errorf("%s: end of the hold on %s: got %v, want the status 0", p.name, path, outcome)
			}
			if err := session.Close(); err != nil {
				p.t.Errorf("%s: Close of the hold on %s: got %v, want no error", p.name, path, err)
			}
		})
	}
	p.t.Cleanup(release)
	return release
}

// shop returns the namespace of the tests.
func shop(t *testing.T) state.Namespace {
	t.Helper()
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return namespace
}

// started is the start time of the operations of the tests.
func started() time.Time {
	return time.Date(2026, time.December, 29, 14, 30, 20, 0, time.UTC)
}

// newOperation returns a new operation identifier.
func newOperation(t *testing.T) string {
	t.Helper()
	operation, err := lock.NewOperation()
	if err != nil {
		t.Fatalf("NewOperation: got %v, want an identifier", err)
	}
	return operation
}

// requestOf returns the request of a deployment with the operation
// identifier.
func requestOf(t *testing.T, operation string) lock.Request {
	t.Helper()
	return lock.Request{
		Operation:   operation,
		Namespace:   shop(t),
		Kind:        "deploy",
		Release:     "20261229-143015-3f9a1c2b",
		Operator:    "ana@laptop",
		Started:     started(),
		ToolVersion: "1.0.0",
	}
}

// holderOf returns the holder file that requestOf leaves.
func holderOf(operation string) string {
	return operation + "\nkind=deploy\nrelease=20261229-143015-3f9a1c2b\noperator=ana@laptop\naccount=" + testserver.Account + "\n" +
		"started=2026-12-29T14:30:20Z\ntool_version=1.0.0\n"
}

// lockOf returns the files of a lock of the layout that a script needs.
func lockOf(files state.Lock) script.Lock {
	return script.Lock{File: files.File, StepFile: files.StepFile, HolderFile: files.HolderFile}
}

// within returns a context that ends after the given time, and with the
// test.
func within(t *testing.T, limit time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	t.Cleanup(cancel)
	return ctx
}

// take takes the lock of the request on the servers, with the times of
// the product, and releases it when the test ends, if the test has not
// done so.
func take(ctx context.Context, t *testing.T, request lock.Request, servers ...lock.Server) *lock.Set {
	t.Helper()
	set, err := lock.Take(ctx, request, servers)
	if err != nil {
		t.Fatalf("Take: got %v, want the locks", err)
	}
	releaseAtEnd(ctx, t, set)
	return set
}

// releaseAtEnd releases a Set when the test ends, also when ctx has ended
// by then.
func releaseAtEnd(ctx context.Context, t *testing.T, set *lock.Set) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		_ = set.Release(ctx) // the test has stated how the locks end; here they only must end
	})
}

// await fails the test unless the condition holds within the limit. It
// returns the time that passed.
func await(t *testing.T, what string, limit time.Duration, condition func() bool) time.Duration {
	t.Helper()
	begin := time.Now()
	for !condition() {
		if time.Since(begin) > limit {
			t.Fatalf("got no %s within %s, want it", what, limit)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Since(begin)
}

// noProcessIn fails the test unless every process whose working directory
// is the given directory, or lies below it, has ended.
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
		// A process of another account, and one that has just ended, cannot
		// be read; neither is a process of this test.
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

// endProcessesIn ends the processes that work in the directory and
// returns how many there were. The test fails when one does not end.
func endProcessesIn(t *testing.T, directory string) int {
	t.Helper()
	found := processesIn(directory)
	for _, pid := range found {
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("end the process %d: got %v, want no error", pid, err)
		}
	}
	noProcessIn(t, directory)
	return len(found)
}

// Spec: HST-037
func (w *world) testServers(t *testing.T) {
	ctx := within(t, 2*time.Minute)
	s := w.newSite(t, w.both(ctx, t)...)
	for _, name := range []string{web1, web2} {
		p := newPlace(ctx, t, s, name)
		tools, status := probe(ctx, t, p.connection, toolsProbe, nil)
		if status != 0 {
			t.Fatalf("%s: versions of the programs: got the status %d, want 0", name, status)
		}
		t.Logf("%s: %s", name, strings.ReplaceAll(strings.TrimSpace(tools), "\n", "; "))
		// Ubuntu 26.04 ships the core utilities of uutils, whose sync
		// refuses a name that is no valid text (F-3203).
		utilities, named := "GNU coreutils", "accepted"
		if w.servers[0].Distribution == testserver.Ubuntu2604 {
			utilities, named = "uutils coreutils", "refused"
		}
		if !strings.Contains(tools, utilities) || !strings.Contains(tools, "util-linux") {
			t.Errorf("%s: got the programs %q, want %s and the flock of util-linux", name, tools, utilities)
		}
		for line := range strings.SplitSeq(tools, "\n") {
			if host, ok := strings.CutPrefix(line, "host "); ok && strings.HasPrefix(host, "starshift-test-") {
				w.objects = append(w.objects, host)
			}
		}

		// The two behaviours in which the utilities of the machines of the
		// local tests differ from GNU coreutils.
		facts, status := probe(ctx, t, p.connection, factsProbe, framed(p.root, "caf\xc3"))
		if want := "mkdir 2770\nsync-name " + named + "\nsync-directory accepted\n"; status != 0 || facts != want {
			t.Errorf("%s: mkdir and sync: got %q with the status %d, want %q", name, facts, status, want)
		}
	}
	if len(w.objects) != len(w.servers) {
		t.Fatalf("names of the test servers: got %v, want one for each of the %d servers", w.objects, len(w.servers))
	}
}
