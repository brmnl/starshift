//go:build hostsuite

package hostsuite

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The accounts that .github/host-suite/prepare-server.sh adds to the
// server. Both accept the key of the suite, and neither has a password.
const (
	// administrator may become root through sudo without a password.
	administrator = "deploy"
	// visitor is named by no rule of sudo.
	visitor = "visitor"

	// markFile is the file with which the preparation marks a server that
	// may be destroyed, and markText its content.
	markFile = "/etc/starshift-host-suite"
	markText = "disposable"

	commandTimeout = 2 * time.Minute
	// loadTimeout bounds what moves images or installs packages.
	loadTimeout = 10 * time.Minute
)

// The command lines that the suite runs on the server over SSH. Each is a
// constant: the values of a command reach it on its standard input.
const (
	// asRoot runs the program and the arguments that its standard input
	// holds, each ended by a zero byte, as root.
	asRoot = "xargs -0 sudo -n"
	// loadImages loads the archive of images on its standard input.
	loadImages = "sudo -n docker image load --quiet"
	// readMark prints the mark of the preparation.
	readMark = "cat " + markFile
)

// server is the server of the suite, seen by the suite itself and not by
// starshift.
type server struct {
	settings
	// keyType and key are its public host key, which the suite was given
	// and did not learn from a connection.
	keyType, key string
	// known is the known hosts file that holds this key alone.
	known string
}

// newServer reads the host key of the server and checks the mark of the
// preparation. Nothing was changed on the server when it returns.
func newServer(ctx context.Context, t *testing.T, where settings) *server {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(where.dir, "host_key.pub"))
	if err != nil {
		t.Fatalf("public host key of the server: %v", err)
	}
	fields := strings.Fields(string(content))
	if len(fields) < 2 {
		t.Fatalf("public host key of the server: got %q, want a key type and a key", content)
	}
	s := &server{settings: where, keyType: fields[0], key: fields[1], known: filepath.Join(t.TempDir(), "known_hosts")}
	line := "[" + s.address + "]:" + strconv.Itoa(s.port) + " " + s.keyType + " " + s.key + "\n"
	if s.port == 22 {
		line = s.address + " " + s.keyType + " " + s.key + "\n"
	}
	if err := os.WriteFile(s.known, []byte(line), 0o600); err != nil { //nolint:gosec // The path lies in a temporary directory of the test.
		t.Fatalf("known hosts file of the suite: %v", err)
	}
	stdout, stderr, err := s.run(ctx, commandTimeout, readMark, nil)
	if err != nil || strings.TrimSpace(stdout) != markText {
		t.Fatalf("mark %s of the server: got %q and error %v, want %q: the suite changes no server that .github/host-suite/prepare-server.sh has not prepared\n%s", markFile, stdout, err, markText, stderr)
	}
	return s
}

// fingerprint returns the fingerprint of the host key, as ssh-keygen
// prints it.
func (s *server) fingerprint(t *testing.T) string {
	t.Helper()
	blob, err := base64.StdEncoding.DecodeString(s.key)
	if err != nil {
		t.Fatalf("public host key of the server: %v", err)
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// run runs one of the constant command lines on the server, as the
// administrator.
func (s *server) run(ctx context.Context, limit time.Duration, line string, stdin io.Reader) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-F", "none", "-T", //nolint:gosec // The command line is a constant of the package, and the other arguments are the settings of the suite.
		"-i", filepath.Join(s.dir, "identity"), "-l", administrator, "-p", strconv.Itoa(s.port),
		"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=20",
		"-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile="+s.known, "-o", "GlobalKnownHostsFile=none",
		"--", s.address, line)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	var out, diagnostics strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &out, &diagnostics
	err = cmd.Run()
	return out.String(), diagnostics.String(), err
}

// try runs a program with its arguments as root on the server.
func (s *server) try(ctx context.Context, limit time.Duration, program ...string) (stdout, stderr string, err error) {
	return s.run(ctx, limit, asRoot, strings.NewReader(strings.Join(program, "\x00")+"\x00"))
}

// root runs a program with its arguments as root on the server and returns
// its standard output without the white space around it. The test ends when
// the program fails.
func (s *server) root(ctx context.Context, t *testing.T, program ...string) string {
	t.Helper()
	stdout, stderr, err := s.try(ctx, commandTimeout, program...)
	if err != nil {
		t.Fatalf("%s on the server: %v\n%s%s", program[0], err, stdout, stderr)
	}
	return strings.TrimSpace(stdout)
}

// script runs a fixed Bash script as root on the server, with arguments.
func (s *server) script(ctx context.Context, t *testing.T, text string, args ...string) string {
	t.Helper()
	return s.root(ctx, t, append([]string{"bash", "-c", text, "bash"}, args...)...)
}

// present reports whether a path exists on the server.
func (s *server) present(ctx context.Context, t *testing.T, path string) bool {
	t.Helper()
	return s.script(ctx, t, `if [[ -e $1 || -L $1 ]]; then echo present; else echo absent; fi`, path) == "present"
}

// web returns the address of the HTTP port of the ingress of the server.
func (s *server) web() string {
	return net.JoinHostPort(s.address, httpPort)
}
