//go:build integration

package testserver_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

const (
	// sessions is the number of sessions that a server permits on one
	// connection (HST-037).
	sessions = 8

	sshTimeout = time.Minute

	// shell is the command line of a session that reads a script from its
	// standard input.
	shell = "bash -s"

	// held is the command line of a session that reports that it is open
	// and stays open until its standard input ends.
	held = "echo open; read -r _ || true"

	// rootShell is the command line of a session that reads a script from
	// its standard input as root, through sudo, which asks for nothing.
	rootShell = "sudo -n bash -s"
)

// environmentScript reports what the account finds on the server. It writes
// one line "name=value" per item.
const environmentScript = `set -eu
printf 'account=%s\n' "$(id -un)"
printf 'engine=%s\n' "$(docker version --format '{{.Server.Version}}')"
printf 'cgroup=%s\n' "$(docker info --format '{{.CgroupVersion}}')"
printf 'security=%s\n' "$(docker info --format '{{json .SecurityOptions}}')"
printf 'swarm=%s\n' "$(docker info --format '{{.Swarm.LocalNodeState}}')"
printf 'bash=%s.%s\n' "${BASH_VERSINFO[0]}" "${BASH_VERSINFO[1]}"
printf 'flock=%s\n' "$(flock --version)"
printf 'sync=%s\n' "$(sync --version | head -n 1)"
directory="$(mktemp -d)"
: > "$directory/file"
flock "$directory/file" sync "$directory/file"
sync "$directory"
rm -r "$directory"
printf 'operands=accepted\n'
`

// containerScript runs a container on a dual-stack network of the engine of
// the server. The image is made from a program of the server that needs no
// library, so no registry is contacted.
const containerScript = `set -eu
tar -c -C /usr/libexec/docker docker-init | docker import - probe > /dev/null
docker network create --ipv6 probe > /dev/null
printf 'ipv6=%s\n' "$(docker network inspect --format '{{.EnableIPv6}}' probe)"
printf 'subnets=%s\n' "$(docker network inspect --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' probe)"
printf 'container=%s\n' "$(docker run --rm --network probe --memory 64m --pids-limit 32 probe /docker-init --version)"
`

// TestStart starts a test server with each version of the engine and checks
// that it provides what a server has to provide: the engine of HST-033, and
// the SSH server and the programs of HST-037. It tests the test server, not
// starshift, and so carries no requirement mark.
//
// The same servers carry the checks of the rest of the fixture: the state
// directory as the setup of a server leaves it, and the registry of the
// tests, which the second case shares between its server and one further
// server with the engine at the other version. The last two checks record
// what a daemon states about insecure registries and about user namespace
// remapping (F-950, F-951). Nothing of a test server or a registry is left
// on the machine afterwards.
//
// The first server is started without an option: sudo is installed, and
// no rule names the account. The second is started with the option that
// lets the account become root without a password.
func TestStart(t *testing.T) {
	tests := []struct {
		name   string
		engine string
		// shared is the version of the engine of a second test server that
		// shares the registry, or empty.
		shared string
		// root states that the account may become root without a password.
		root bool
	}{
		{name: "Minimum", engine: testserver.EngineMinimum},
		{name: "Newest", engine: testserver.EngineNewest, shared: testserver.EngineMinimum, root: true},
	}
	started := &names{}
	nothingLeft(t, started)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			var options []testserver.Option
			if tc.root {
				options = append(options, testserver.RootWithoutPassword())
			}
			before := time.Now()
			server := testserver.Start(ctx, t, tc.engine, options...)
			started.add(server.Name())
			client := newClient(t, server)

			t.Run("Description", func(t *testing.T) {
				checkDescription(t, server, tc.engine)
			})
			t.Run("Environment", func(t *testing.T) {
				checkEnvironment(ctx, t, client, tc.engine)
			})
			t.Run("Platform", func(t *testing.T) {
				checkPlatform(ctx, t, server, client, testserver.Debian13, testserver.IPv4)
			})
			// The log shows the engine since the given moment, and the
			// start of the engine is not in the log of a later one.
			t.Run("Log", func(t *testing.T) {
				if got := server.Log(ctx, before); !strings.Contains(got, "API listen on") {
					t.Errorf("log since the start: got\n%s\nwant the message of the engine that its API listens", got)
				}
				if got := server.Log(ctx, time.Now()); strings.Contains(got, "API listen on") {
					t.Errorf("log since now: got\n%s\nwant no message from the start of the engine", got)
				}
			})
			t.Run("Root", func(t *testing.T) {
				checkRoot(ctx, t, server, client, tc.root)
			})
			t.Run("Sessions", func(t *testing.T) {
				checkSessions(ctx, t, client)
			})
			t.Run("Container", func(t *testing.T) {
				checkContainer(ctx, t, client)
			})
			t.Run("State", func(t *testing.T) {
				checkState(ctx, t, server, client)
			})
			t.Run("SetUp", func(t *testing.T) {
				checkSetUp(ctx, t, server, client)
			})
			t.Run("Registry", func(t *testing.T) {
				checkRegistry(ctx, t, started, client, server, tc.shared)
			})
			t.Run("InsecureRegistries", func(t *testing.T) {
				checkInsecure(ctx, t, server)
			})
			// The last check: it starts the test server again.
			t.Run("Remapping", func(t *testing.T) {
				checkRemapping(ctx, t, server)
			})
		})
	}
}

// checkDescription checks what Start returns.
func checkDescription(t *testing.T, server *testserver.Server, engine string) {
	t.Helper()
	if server.Address != "127.0.0.1" {
		t.Errorf("got the address %q, want 127.0.0.1", server.Address)
	}
	if server.Port < 1 || server.Port > 65535 {
		t.Errorf("got the port %d, want one from 1 to 65535", server.Port)
	}
	if server.Account != testserver.Account {
		t.Errorf("got the account %q, want %q", server.Account, testserver.Account)
	}
	if server.EngineVersion != engine {
		t.Errorf("got the engine version %q, want %q", server.EngineVersion, engine)
	}
	if !strings.HasPrefix(server.HostKey, "ssh-ed25519 ") {
		t.Errorf("got the host key %q, want a key of the type ssh-ed25519", server.HostKey)
	}
	info, err := os.Stat(server.IdentityFile)
	if err != nil {
		t.Fatalf("got no identity file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("got the mode %o for the identity file, want 600", got)
	}
}

// checkEnvironment logs in as the account and checks the engine and the
// programs of the server. The core utilities of Ubuntu 26.04 are those of
// uutils, which count their versions from 0 (HST-037).
func checkEnvironment(ctx context.Context, t *testing.T, c *client, engine string) {
	t.Helper()
	output := c.script(ctx, t, environmentScript)
	t.Logf("the server reports:\n%s", output)
	got := parseItems(output)

	exact := []struct {
		item string
		want string
	}{
		{item: "account", want: testserver.Account},
		{item: "engine", want: engine},
		{item: "cgroup", want: "2"},
		{item: "swarm", want: "inactive"},
		{item: "operands", want: "accepted"},
	}
	for _, tc := range exact {
		if got[tc.item] != tc.want {
			t.Errorf("got %s %q, want %q", tc.item, got[tc.item], tc.want)
		}
	}

	if !strings.Contains(got["security"], "name=seccomp") {
		t.Errorf("got the security options %s, want seccomp among them", got["security"])
	}
	if strings.Contains(got["security"], "rootless") {
		t.Errorf("got the security options %s, want an engine that is not in rootless mode", got["security"])
	}

	syncPrefix, syncMinimum := "sync (GNU coreutils) ", "8.24"
	if c.server.Distribution == testserver.Ubuntu2604 {
		syncPrefix, syncMinimum = "sync (uutils coreutils) ", "0"
	}
	versions := []struct {
		item    string
		prefix  string
		minimum string
	}{
		{item: "engine", prefix: "", minimum: testserver.EngineMinimum},
		{item: "bash", prefix: "", minimum: "4.0"},
		{item: "sync", prefix: syncPrefix, minimum: syncMinimum},
		{item: "flock", prefix: "flock from util-linux ", minimum: "0"},
	}
	for _, tc := range versions {
		version, found := strings.CutPrefix(got[tc.item], tc.prefix)
		if !found {
			t.Errorf("got %s %q, want it to begin with %q", tc.item, got[tc.item], tc.prefix)
			continue
		}
		atLeast, err := versionAtLeast(version, tc.minimum)
		if err != nil {
			t.Errorf("got %s %q, want a version: %v", tc.item, got[tc.item], err)
			continue
		}
		if !atLeast {
			t.Errorf("got %s version %s, want %s or later", tc.item, version, tc.minimum)
		}
	}
}

// checkRoot checks what sudo answers the account. On a server that was
// started with RootWithoutPassword the account becomes root without a
// password, by a rule in a file of its own with the owner and the mode
// that sudo requires. On every other server sudo is installed, no rule
// names the account, and sudo runs nothing for it.
func checkRoot(ctx context.Context, t *testing.T, server *testserver.Server, c *client, permitted bool) {
	t.Helper()
	version, _, _ := strings.Cut(server.Exec(ctx, t, "sudo", "--version"), "\n")
	t.Logf("sudo of the test server: %s", version)
	server.Exec(ctx, t, "visudo", "--check")
	stdout, stderr, status := c.answer(ctx, t, rootShell, "id -u\n")
	rule := strings.TrimSpace(server.Exec(ctx, t, "bash", "-c",
		`if [[ -e $1 ]]; then stat -c '%U %G %a' -- "$1"; cat -- "$1"; else echo none; fi`, "bash", "/etc/sudoers.d/"+testserver.Account))
	if !permitted {
		t.Logf("sudo -n for an account that no rule names: status %d, error output %q", status, stderr)
		if status == 0 || stdout != "" || stderr == "" || rule != "none" {
			t.Errorf("sudo for an account that no rule names: got the status %d, the output %q, the error output %q and the rule %q, want a refusal with a message and no rule", status, stdout, stderr, rule)
		}
		return
	}
	if status != 0 || strings.TrimSpace(stdout) != "0" || stderr != "" {
		t.Errorf("sudo for the account: got the status %d, the output %q and the error output %q, want the user 0 and nothing else", status, stdout, stderr)
	}
	if want := "root root 440\n" + testserver.Account + " ALL=(root) NOPASSWD: ALL"; rule != want {
		t.Errorf("rule of the account: got %q, want %q", rule, want)
	}
}

// checkSessions opens the permitted number of sessions on one connection
// and checks that all of them are open at the same time.
func checkSessions(ctx context.Context, t *testing.T, c *client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, sshTimeout)
	defer cancel()

	// The path of a socket is short. The name of a test is part of the
	// temporary directory of the test, so the socket gets a directory of
	// its own.
	dir, err := os.MkdirTemp("", "ssh")
	if err != nil {
		t.Fatalf("create the directory of the control socket: %v", err)
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove the directory of the control socket: %v", err)
		}
	}()
	socket := filepath.Join(dir, "control")

	// The connection: a client that authenticates, opens no session of its
	// own and serves the control socket.
	connection := c.command(ctx, c.options("-o", "ControlMaster=yes", "-o", "ControlPath="+socket, "-N"), "")
	connectionErrors := &diagnostics{}
	connection.Stderr = connectionErrors
	if err := connection.Start(); err != nil {
		t.Fatalf("start the connection: %v", err)
	}
	defer func() {
		cancel()
		// The connection ends because its context ends.
		var exitErr *exec.ExitError
		if err := connection.Wait(); err != nil && !errors.As(err, &exitErr) {
			t.Errorf("wait for the connection: %v", err)
		}
	}()
	for {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("got no control socket within %s: %s", sshTimeout, connectionErrors.String())
		case <-time.After(50 * time.Millisecond):
		}
	}

	// The sessions have no key and trust no host key, so a session can
	// only be opened on the connection above and never on one of its own.
	shared := []string{
		"-F", "none",
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=no",
		"-o", "ControlPath=" + socket,
		"-o", "IdentityAgent=none",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityFile=none",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "GlobalKnownHostsFile=/dev/null",
	}
	type session struct {
		cmd    *exec.Cmd
		stdin  io.WriteCloser
		stdout *bufio.Reader
		stderr *diagnostics
	}
	// A session that cannot be started ends the loop. The sessions that
	// were started are still closed and waited for below.
	var opened []session
	for range sessions {
		cmd := c.command(ctx, shared, held)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Errorf("open the input of a session: %v", err)
			break
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Errorf("open the output of a session: %v", err)
			break
		}
		stderr := &diagnostics{}
		cmd.Stderr = stderr
		if err := cmd.Start(); err != nil {
			t.Errorf("start a session: %v", err)
			break
		}
		opened = append(opened, session{cmd: cmd, stdin: stdin, stdout: bufio.NewReader(stdout), stderr: stderr})
	}

	// Every session stays open until its input ends, so after this loop
	// all sessions that reported are open at the same time.
	open := 0
	for _, s := range opened {
		line, err := s.stdout.ReadString('\n')
		if err == nil && strings.TrimSpace(line) == "open" {
			open++
			continue
		}
		t.Logf("a session did not open: %v: %s", err, strings.TrimSpace(s.stderr.String()))
	}
	if open != sessions {
		t.Errorf("got %d open sessions on one connection, want %d", open, sessions)
	}

	for _, s := range opened {
		if err := s.stdin.Close(); err != nil {
			t.Errorf("close the input of a session: %v", err)
		}
	}
	failed := 0
	for _, s := range opened {
		if err := s.cmd.Wait(); err != nil {
			failed++
		}
	}
	if failed != 0 {
		t.Errorf("got %d sessions that ended with a failure, want 0", failed)
	}
}

// checkContainer checks that the engine of the server runs a container with
// resource limits on a network with IPv4 and IPv6.
func checkContainer(ctx context.Context, t *testing.T, c *client) {
	t.Helper()
	output := c.script(ctx, t, containerScript)
	t.Logf("the server reports:\n%s", output)
	got := parseItems(output)

	if got["ipv6"] != "true" {
		t.Errorf("got ipv6 %q for the network, want \"true\"", got["ipv6"])
	}
	families := map[bool]int{}
	for subnet := range strings.FieldsSeq(got["subnets"]) {
		families[strings.Contains(subnet, ":")]++
	}
	if families[false] != 1 || families[true] != 1 {
		t.Errorf("got the subnets %q, want one IPv4 and one IPv6 subnet", got["subnets"])
	}
	if !strings.HasPrefix(got["container"], "tini version ") {
		t.Errorf("got the output %q of the container, want it to begin with \"tini version \"", got["container"])
	}
}

// stateScript reports the state directory of the server as the account
// finds it, and whether the account can create a directory in it.
const stateScript = `set -eu
if [ ! -e /var/lib/starshift ]; then
  printf 'state=missing\n'
  exit 0
fi
printf 'state=%s\n' "$(stat -c '%U %G %a' /var/lib/starshift)"
printf 'locks=%s\n' "$(stat -c '%U %G %a' /var/lib/starshift/locks)"
mkdir /var/lib/starshift/locks/probe
printf 'created=%s\n' "$(stat -c '%U %G' /var/lib/starshift/locks/probe)"
rmdir /var/lib/starshift/locks/probe
`

// checkState checks that a new server has no state directory, and that
// PrepareState creates it as the setup of a server leaves it: the account
// of the tests can then create what it needs in it, with the group of the
// Docker socket.
func checkState(ctx context.Context, t *testing.T, server *testserver.Server, c *client) {
	t.Helper()
	if got := parseItems(c.script(ctx, t, stateScript)); got["state"] != "missing" {
		t.Errorf("got the state directory %q on a new server, want none", got["state"])
	}
	// A second call leaves the directories as they are.
	server.PrepareState(ctx, t)
	server.PrepareState(ctx, t)
	got := parseItems(c.script(ctx, t, stateScript))
	for item, want := range map[string]string{"state": "root docker 2770", "locks": "root docker 2770", "created": "deploy docker"} {
		if got[item] != want {
			t.Errorf("got %s %q, want %q", item, got[item], want)
		}
	}
}

// client runs commands on a test server through the OpenSSH client of the
// machine, with the key of the account and the host key of the server.
type client struct {
	server     *testserver.Server
	knownHosts string
}

// newClient writes the known hosts file for the server and returns a
// client for it.
func newClient(t *testing.T, server *testserver.Server) *client {
	t.Helper()
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(server.KnownHostsLine()), 0o600); err != nil {
		t.Fatalf("write the known hosts file: %v", err)
	}
	return &client{server: server, knownHosts: knownHosts}
}

// options returns the options of a connection that reads no configuration
// file, offers only the key of the account and accepts only the host key
// of the server, followed by the given options.
func (c *client) options(more ...string) []string {
	options := []string{
		"-F", "none",
		"-o", "BatchMode=yes",
		"-o", "IdentityAgent=none",
		"-o", "IdentitiesOnly=yes",
		"-o", "IdentityFile=" + c.server.IdentityFile,
		"-o", "PreferredAuthentications=publickey",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + c.knownHosts,
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "UpdateHostKeys=no",
		"-o", "ConnectTimeout=10",
	}
	return append(options, more...)
}

// command returns the OpenSSH client with the options, for the account and
// the address of the server. The command line of the session is one of the
// constants of this file; an empty one is left out.
func (c *client) command(ctx context.Context, options []string, commandLine string) *exec.Cmd {
	args := append([]string{}, options...)
	args = append(args,
		"-o", "Port="+strconv.Itoa(c.server.Port),
		"-o", "User="+c.server.Account,
		"--", c.server.Address,
	)
	if commandLine != "" {
		args = append(args, commandLine)
	}
	cmd := exec.CommandContext(ctx, "ssh", args...) //nolint:gosec // The arguments are constants, the description of the test server and paths of temporary directories.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// script runs a script on the server as the account and returns its
// output. The script reaches the shell on standard input.
func (c *client) script(ctx context.Context, t *testing.T, script string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, sshTimeout)
	defer cancel()
	cmd := c.command(ctx, c.options(), shell)
	cmd.Stdin = strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run a script on the server: %v\noutput:\n%s\nerror output:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.String()
}

// answer runs a command line of this file on the server as the account,
// with the input on its standard input, and returns what it wrote and its
// exit status. A command that ends with a status other than zero is no
// failure of the test; a session that could not be opened is one.
func (c *client) answer(ctx context.Context, t *testing.T, commandLine, input string) (stdout, stderr string, status int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, sshTimeout)
	defer cancel()
	cmd := c.command(ctx, c.options(), commandLine)
	cmd.Stdin = strings.NewReader(input)
	var out, diagnostics bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &diagnostics
	err := cmd.Run()
	var exited *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exited) && exited.ExitCode() > 0 && exited.ExitCode() != 255:
		status = exited.ExitCode()
	default:
		t.Fatalf("run a command on the server: %v\noutput:\n%s\nerror output:\n%s", err, out.String(), diagnostics.String())
	}
	return out.String(), diagnostics.String(), status
}

// diagnostics collects the error output of a program. It can be read while
// the program still runs.
type diagnostics struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (d *diagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buffer.Write(p)
}

func (d *diagnostics) String() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.buffer.String()
}

// parseItems reads lines of the form "name=value".
func parseItems(output string) map[string]string {
	items := map[string]string{}
	for line := range strings.Lines(output) {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found {
			items[name] = value
		}
	}
	return items
}

// versionAtLeast reports whether a version of numbers separated by full
// stops is the minimum or later. A missing number counts as zero.
func versionAtLeast(version, minimum string) (bool, error) {
	got := strings.Split(version, ".")
	want := strings.Split(minimum, ".")
	for i := range max(len(got), len(want)) {
		g, w := 0, 0
		var err error
		if i < len(got) {
			if g, err = strconv.Atoi(got[i]); err != nil {
				return false, err
			}
		}
		if i < len(want) {
			if w, err = strconv.Atoi(want[i]); err != nil {
				return false, err
			}
		}
		if g != w {
			return g > w, nil
		}
	}
	return true, nil
}
