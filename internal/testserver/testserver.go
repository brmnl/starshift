//go:build integration

package testserver

import (
	"bufio"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
)

// The versions of Docker Engine that the tests use. EngineMinimum is the
// minimum that a server needs (HST-033). EngineNewest is the newest stable
// version in the package repository of Docker for Debian 13; it is raised
// by hand when a newer version is published.
const (
	EngineMinimum = "29.8.2"
	EngineNewest  = "29.10.2"
)

// Account is the account of a test server that may log in. It is a member
// of the group of the Docker socket and has no other privilege, unless an
// option of Start gives it a rule of sudo.
const Account = "deploy"

const (
	namePrefix = "starshift-test-"

	// loopback is the address on which the SSH port of a test server is
	// published.
	loopback = "127.0.0.1"

	imageDir              = "image"
	identityName          = "id_ed25519"
	engineDataDir         = "/var/lib/docker"
	hostKeyFile           = "/etc/ssh/ssh_host_ed25519_key.pub"
	authorizedKeyVariable = "TESTSERVER_AUTHORIZED_KEY"
	rootLoginVariable     = "TESTSERVER_ROOT_LOGIN"
	rootRuleVariable      = "TESTSERVER_ROOT_RULE"
	sshGreeting           = "SSH-2.0-"

	// The values of rootRuleVariable, as the entry point of the image
	// reads them.
	ruleWithoutPassword = "without-password"
	ruleWithPassword    = "with-password"

	// The state directory of a server, the directory of its lock files in
	// it, the group of the Docker socket of the test server, the mode of
	// both directories and the mode of the file VERSION.
	stateDir    = "/var/lib/starshift"
	locksDir    = "locks"
	socketGroup = "docker"
	stateMode   = "2770"
	versionMode = "0660"

	buildTimeout   = 5 * time.Minute
	commandTimeout = 30 * time.Second
	// programTimeout bounds a program that a test runs inside a test
	// server, such as a pull by the engine of the server.
	programTimeout = 2 * time.Minute
	readyTimeout   = 90 * time.Second
	removeTimeout  = time.Minute
	greetingWait   = 2 * time.Second
	pollInterval   = 250 * time.Millisecond

	// logLines is the number of lines of the container log that a failure
	// shows.
	logLines = "40"
)

// imageFiles holds the build context of the image.
//
//go:embed image
var imageFiles embed.FS

// Server describes a running test server.
type Server struct {
	// Address is the loopback address on which the SSH server answers.
	Address string
	// Port is the port of the SSH server on Address.
	Port int
	// Account is the account that may log in.
	Account string
	// IdentityFile is the path of the private key of the account. The key
	// was generated for this test and lies in a temporary directory of it.
	IdentityFile string
	// HostKey is the public host key of the server, as key type and
	// encoded key, read from the container and not from a connection.
	HostKey string
	// EngineVersion is the version that the Docker Engine of the server
	// reports.
	EngineVersion string

	// name is the name of the container of the server.
	name string
}

// Pause stops every process of the test server until Resume: its SSH
// server then accepts no connection or answers nothing on one, as a
// server does that is overloaded or cut off. The server is resumed when
// the test ends, also when the test fails.
func (s *Server) Pause(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, err := docker(ctx, commandTimeout, "container", "pause", "--", s.name); err != nil {
		t.Fatalf("testserver: pause the container: %v", err)
	}
	ctx = context.WithoutCancel(ctx)
	t.Cleanup(func() {
		// A container that was resumed before answers with an error, which
		// changes nothing.
		_, _ = docker(ctx, commandTimeout, "container", "unpause", "--", s.name)
	})
}

// Resume lets the processes of a test server that Pause stopped run again
// and waits until its SSH server answers.
func (s *Server) Resume(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, err := docker(ctx, commandTimeout, "container", "unpause", "--", s.name); err != nil {
		t.Fatalf("testserver: resume the container: %v", err)
	}
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	if err := awaitGreeting(ctx, net.JoinHostPort(s.Address, strconv.Itoa(s.Port))); err != nil {
		t.Fatalf("testserver: %v", err)
	}
}

// Name returns the name that the container, the image, the network and
// the volume of the test server carry, by which a test finds out that
// none of them is left when it has ended.
func (s *Server) Name() string {
	return s.name
}

// PrepareState creates the state directory of the server with the
// directory of its lock files, as the setup of a server leaves them:
// owned by root, with the group of the Docker socket and the mode 2770.
// The account of the tests cannot create them, so the directories are
// created inside the container, as its administrator. A server that has
// them already is left as it is.
func (s *Server) PrepareState(ctx context.Context, t *testing.T) {
	t.Helper()
	if _, err := docker(ctx, commandTimeout, "container", "exec", "--", s.name,
		"install", "--directory", "--mode", stateMode, "--owner", "root", "--group", socketGroup,
		"--", stateDir, stateDir+"/"+locksDir,
	); err != nil {
		t.Fatalf("testserver: create the state directory: %v", err)
	}
}

// SetUp leaves the state directory of the server as the setup of a server
// leaves it: the directories of PrepareState, and the file VERSION as step
// 7 of the setup script writes it for the engine of the server, with the
// format of the state directory, the minimum version of starshift and the
// identity of that engine, the mode 0660 and the group of the Docker
// socket. A second call writes the same file again.
func (s *Server) SetUp(ctx context.Context, t *testing.T) {
	t.Helper()
	s.PrepareState(ctx, t)
	identity := strings.TrimSpace(s.Docker(ctx, t, "info", "--format", "{{.ID}}"))
	content, err := state.Version{Format: state.Format, MinTool: state.MinTool, EngineID: identity}.Encode()
	if err != nil {
		t.Fatalf("testserver: form the file %s for the engine %q: %v", state.VersionFile, identity, err)
	}
	// The content reaches the program on its standard input, and the
	// program writes it to the file with the owner, the group and the mode.
	if _, _, err := runInput(ctx, commandTimeout, string(content), "docker", "container", "exec", "--interactive", "--", s.name,
		"install", "--mode", versionMode, "--owner", "root", "--group", socketGroup,
		"--", "/dev/stdin", stateDir+"/"+state.VersionFile,
	); err != nil {
		t.Fatalf("testserver: write the file %s: %v", state.VersionFile, err)
	}
}

// Docker runs the docker program inside the test server, against the
// engine of the server, and returns its standard output. A test reads the
// containers, networks and images of the server with it. A command that
// fails ends the test.
func (s *Server) Docker(ctx context.Context, t *testing.T, args ...string) string {
	t.Helper()
	return s.Exec(ctx, t, append([]string{"docker"}, args...)...)
}

// Exec runs a program inside the test server as its administrator and
// returns its standard output. A test reads files of the state directory
// with it. No shell is involved: each argument reaches the program as it
// is. A program that fails ends the test.
func (s *Server) Exec(ctx context.Context, t *testing.T, args ...string) string {
	t.Helper()
	output, err := docker(ctx, programTimeout, append([]string{"container", "exec", "--", s.name}, args...)...)
	if err != nil {
		t.Fatalf("testserver: run a program in the test server: %v", err)
	}
	return output
}

// ExecInput runs a program inside the test server as its administrator,
// with the input on its standard input, and returns its standard output
// and its standard error. A test runs a saved setup script with it, as an
// administrator of a server does. No shell is involved beyond the program
// that the test names. A program that fails ends the test.
func (s *Server) ExecInput(ctx context.Context, t *testing.T, input string, args ...string) (stdout, stderr string) {
	t.Helper()
	stdout, stderr, err := runInput(ctx, programTimeout, input, "docker", append([]string{"container", "exec", "--interactive", "--", s.name}, args...)...)
	if err != nil {
		t.Fatalf("testserver: run a program in the test server: %v\n%s", err, stderr)
	}
	return stdout, stderr
}

// KnownHostsLine returns the line of a known hosts file that makes an
// OpenSSH client trust the host key of the server at its address and port.
func (s *Server) KnownHostsLine() string {
	if s.Port == 22 {
		return s.Address + " " + s.HostKey + "\n"
	}
	return "[" + s.Address + "]:" + strconv.Itoa(s.Port) + " " + s.HostKey + "\n"
}

// Option changes one property of a test server that Start or
// StartAdministered starts. Without an option the server is the one that
// every test had before the options existed: sudo is installed and no rule
// of it names Account, and the data directory of the engine is a volume.
type Option func(*settings)

// settings is what the options of one test server ask for.
type settings struct {
	// rootLogin lets the key of the test log in as the administrator.
	rootLogin bool
	// rootRule is the value of rootRuleVariable, or empty.
	rootRule string
	// dataMegabytes is the size of the file system in memory that holds
	// the data directory of the engine, or zero for a volume.
	dataMegabytes int
}

// RootWithoutPassword gives Account the right to run every command as
// root through sudo without a password, as the account of most servers
// has it. "server setup --apply" then runs its script through "sudo -n".
// The rule is a file of its own in /etc/sudoers.d of the server, with the
// owner and the mode that sudo requires, and visudo checks it before the
// server answers.
func RootWithoutPassword() Option {
	return func(s *settings) { s.rootRule = ruleWithoutPassword }
}

// RootWithPassword names Account in a rule of sudo that asks for the
// password of the account. The account has none, so "sudo -n" refuses it
// with the answer of an account whose password is needed.
func RootWithPassword() Option {
	return func(s *settings) { s.rootRule = ruleWithPassword }
}

// DataDirectory holds the data directory of the engine of the server on a
// file system in memory of the given size in mebibytes, in the place of a
// volume. A test of the free space of a server uses it; such an engine has
// room for no image of a size worth naming.
func DataDirectory(megabytes int) Option {
	return func(s *settings) { s.dataMegabytes = megabytes }
}

// Start builds the image of the test server with Docker Engine at the given
// version, starts a test server and waits until its SSH server and its
// engine answer. The server, its image, its network and its volume are
// removed when the test ends, also when the test fails. A failure ends the
// test, so Start is called from the goroutine of the test.
func Start(ctx context.Context, t *testing.T, engineVersion string, options ...Option) *Server {
	t.Helper()
	return start(ctx, t, engineVersion, options)
}

// Administrator is the account of a test server of StartAdministered
// that may log in beside Account: its administrator.
const Administrator = "root"

// StartAdministered starts a test server as Start does, on which the key
// of the test may log in as the administrator as well. The one case of
// "server setup --apply" for an account that is root uses it: the setup
// script then runs directly, without sudo. Every other test reaches a
// server as Account.
func StartAdministered(ctx context.Context, t *testing.T, engineVersion string, options ...Option) *Server {
	t.Helper()
	return start(ctx, t, engineVersion, append([]Option{func(s *settings) { s.rootLogin = true }}, options...))
}

// start starts a test server with the options.
func start(ctx context.Context, t *testing.T, engineVersion string, options []Option) *Server {
	t.Helper()
	var asked settings
	for _, option := range options {
		option(&asked)
	}
	if asked.dataMegabytes < 0 {
		t.Fatalf("testserver: the size %d of the data directory is negative", asked.dataMegabytes)
	}

	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(engineVersion) {
		t.Fatalf("testserver: the engine version %q is not of the form 29.8.2", engineVersion)
	}
	name, err := newName()
	if err != nil {
		t.Fatalf("testserver: %v", err)
	}
	identityFile, publicKey, err := newIdentity(ctx, t.TempDir(), name)
	if err != nil {
		t.Fatalf("testserver: generate the key of the account: %v", err)
	}
	buildContext := t.TempDir()
	if err := writeImageFiles(buildContext); err != nil {
		t.Fatalf("testserver: write the build context: %v", err)
	}

	// The removals run in the reverse order: container, image, volume,
	// network.
	if _, err := Create(ctx, t, commandTimeout, "network create", "--", name); err != nil {
		t.Fatalf("testserver: create the network: %v", err)
	}
	removeWhenDone(ctx, t, "network", "rm", "--", name)

	// The data directory of the engine: a volume, or a file system in
	// memory on which programs run and devices work, as on a disk.
	dataDir := []string{"--mount", "type=volume,src=" + name + ",dst=" + engineDataDir}
	if asked.dataMegabytes > 0 {
		dataDir = []string{"--tmpfs", engineDataDir + ":rw,exec,suid,dev,size=" + strconv.Itoa(asked.dataMegabytes) + "m"}
	} else {
		if _, err := Create(ctx, t, commandTimeout, "volume create", "--", name); err != nil {
			t.Fatalf("testserver: create the volume: %v", err)
		}
		removeWhenDone(ctx, t, "volume", "rm", "--", name)
	}

	if _, err := Create(ctx, t, buildTimeout, "build",
		"--progress", "plain",
		"--build-arg", "ENGINE_VERSION="+engineVersion,
		"--tag", name,
		"--", buildContext,
	); err != nil {
		t.Fatalf("testserver: build the image: %v", err)
	}
	removeWhenDone(ctx, t, "image", "rm", "--", name)

	// A start that fails can leave a container behind, so the removal is
	// registered first. With --force it succeeds when no container exists.
	removeWhenDone(ctx, t, "container", "rm", "--force", "--volumes", "--", name)
	run := []string{
		"--detach",
		"--name", name,
		"--hostname", name,
		"--pull", "never",
		// An engine inside a container needs a privileged container. The
		// control group namespace of its own lets the engine manage the
		// groups of its containers below the group of the test server.
		"--privileged",
		"--cgroupns", "private",
		"--network", name,
		"--publish", loopback + "::22/tcp",
		"--env", authorizedKeyVariable + "=" + publicKey,
	}
	run = append(run, dataDir...)
	if asked.rootLogin {
		run = append(run, "--env", rootLoginVariable+"=yes")
	}
	if asked.rootRule != "" {
		run = append(run, "--env", rootRuleVariable+"="+asked.rootRule)
	}
	if _, err := Create(ctx, t, commandTimeout, "run", append(run, "--", name)...); err != nil {
		t.Fatalf("testserver: start the container: %v", err)
	}

	server, err := awaitServer(ctx, name)
	if err != nil {
		t.Fatalf("testserver: %v\nlog of the container:\n%s", err, containerLog(ctx, name))
	}
	if server.EngineVersion != engineVersion {
		t.Fatalf("testserver: got Docker Engine %s, want %s", server.EngineVersion, engineVersion)
	}
	server.IdentityFile = identityFile
	t.Logf("testserver: %s with Docker Engine %s answers on %s port %d", name, server.EngineVersion, server.Address, server.Port)
	return server
}

// newName returns a name for the objects of one test server. Its random
// part keeps the servers of tests that run at the same time apart.
func newName() (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("random name: %w", err)
	}
	return namePrefix + hex.EncodeToString(random), nil
}

// newIdentity generates a key pair without a passphrase in the directory
// and returns the path of the private key and the public key.
func newIdentity(ctx context.Context, dir, comment string) (identityFile, publicKey string, err error) {
	identityFile = filepath.Join(dir, identityName)
	if _, _, err := run(ctx, commandTimeout, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", comment, "-f", identityFile); err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", "", err
	}
	content, err := root.ReadFile(identityName + ".pub")
	if closeErr := root.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", err
	}
	return identityFile, strings.TrimSpace(string(content)), nil
}

// writeImageFiles writes the build context of the image to the directory.
func writeImageFiles(dir string) error {
	entries, err := imageFiles.ReadDir(imageDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		content, err := imageFiles.ReadFile(path.Join(imageDir, entry.Name()))
		if err != nil {
			return err
		}
		// The Dockerfile sets the mode of each file in the image.
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// removeWhenDone registers a docker command that removes an object of a
// test server when the test ends. The context of a test is cancelled before
// its clean-up runs, so the command gets a deadline of its own.
func removeWhenDone(ctx context.Context, t *testing.T, args ...string) {
	t.Helper()
	ctx = context.WithoutCancel(ctx)
	t.Cleanup(func() {
		if _, err := docker(ctx, removeTimeout, args...); err != nil {
			t.Errorf("testserver: %v", err)
		}
	})
}

// awaitServer waits until the engine and the SSH server of the container
// answer and returns the description of the server, without the identity
// file.
func awaitServer(ctx context.Context, name string) (*Server, error) {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()

	engineVersion, err := awaitEngine(ctx, name)
	if err != nil {
		return nil, err
	}
	published, err := docker(ctx, commandTimeout, "container", "port", "--", name, "22/tcp")
	if err != nil {
		return nil, fmt.Errorf("read the published port: %w", err)
	}
	_, portText, err := net.SplitHostPort(firstLine(published))
	if err != nil {
		return nil, fmt.Errorf("read the published port: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("read the published port: %w", err)
	}
	if err := awaitGreeting(ctx, net.JoinHostPort(loopback, portText)); err != nil {
		return nil, err
	}
	// The host key comes from the container itself, so that a test never
	// has to trust the key that a connection presents.
	hostKey, err := docker(ctx, commandTimeout, "container", "exec", "--", name, "cat", "--", hostKeyFile)
	if err != nil {
		return nil, fmt.Errorf("read the host key: %w", err)
	}
	fields := strings.Fields(hostKey)
	if len(fields) < 2 {
		return nil, fmt.Errorf("read the host key: got %q, want a key type and a key", hostKey)
	}
	return &Server{
		Address:       loopback,
		Port:          port,
		Account:       Account,
		HostKey:       fields[0] + " " + fields[1],
		EngineVersion: engineVersion,
		name:          name,
	}, nil
}

// awaitEngine waits until the Docker Engine inside the container answers
// and returns its version. It gives up when the context ends or the
// container has stopped.
func awaitEngine(ctx context.Context, name string) (string, error) {
	for {
		version, err := docker(ctx, commandTimeout, "container", "exec", "--", name,
			"docker", "version", "--format", "{{.Server.Version}}")
		if err == nil {
			return strings.TrimSpace(version), nil
		}
		running, inspectErr := docker(ctx, commandTimeout, "container", "inspect", "--format", "{{.State.Running}}", "--", name)
		if inspectErr == nil && strings.TrimSpace(running) != "true" {
			return "", errors.New("the container of the test server has stopped")
		}
		if !sleep(ctx, pollInterval) {
			return "", fmt.Errorf("the Docker Engine of the test server did not answer within %s: %w", readyTimeout, err)
		}
	}
}

// awaitGreeting waits until an SSH server sends its protocol version on the
// address. A published port accepts connections before the server listens,
// so an accepted connection alone shows nothing.
func awaitGreeting(ctx context.Context, address string) error {
	for {
		err := readGreeting(ctx, address)
		if err == nil {
			return nil
		}
		if !sleep(ctx, pollInterval) {
			return fmt.Errorf("the SSH server of the test server did not answer within %s: %w", readyTimeout, err)
		}
	}
}

// readGreeting connects to the address and reads the first line.
func readGreeting(ctx context.Context, address string) (err error) {
	ctx, cancel := context.WithTimeout(ctx, greetingWait)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return err
		}
	}
	line, err := bufio.NewReader(io.LimitReader(conn, 256)).ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, sshGreeting) {
		return fmt.Errorf("got the greeting %q, want one that begins with %s", line, sshGreeting)
	}
	return nil
}

// containerLog returns the last lines that the container wrote, or the
// reason why they cannot be read.
func containerLog(ctx context.Context, name string) string {
	stdout, stderr, err := run(context.WithoutCancel(ctx), commandTimeout, "docker", "container", "logs", "--tail", logLines, "--", name)
	if err != nil {
		return err.Error()
	}
	return stdout + stderr
}

// sleep waits for the duration and reports whether the context is still
// alive afterwards.
func sleep(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// firstLine returns the text up to the first line break.
func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}
