//go:build integration

package testserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// SSHService is a further SSH server inside a test server, with a host key
// of its own. It answers on a loopback address of the test server only, so
// it is reached through another SSH server of the same test server, as a
// server of a private network is reached through a jump server.
type SSHService struct {
	// Address and Port are where the service answers, inside the test
	// server.
	Address string
	Port    int
	// HostKey is the public host key, as key type and encoded key, read
	// from the container and not from a connection.
	HostKey string

	server    *Server
	directory string
}

// StartSSHService starts a further SSH server inside the test server. It
// has the configuration of the SSH server of the image, and the given
// lines take precedence over it. It ends with the test that started it, so
// that a later test finds the SSH server of the test server alone.
func (s *Server) StartSSHService(ctx context.Context, t *testing.T, address string, port int, lines ...string) *SSHService {
	t.Helper()
	service := &SSHService{Address: address, Port: port, server: s, directory: "/run/sshd-" + strconv.Itoa(port)}
	s.Exec(ctx, t, "install", "--directory", "--mode", "0700", "--", service.directory)
	s.Exec(ctx, t, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", service.directory+"/key")
	fields := strings.Fields(s.Exec(ctx, t, "cat", "--", service.directory+"/key.pub"))
	if len(fields) < 2 {
		t.Fatalf("testserver: host key of the SSH service on port %d: got %q, want a key type and a key", port, fields)
	}
	service.HostKey = fields[0] + " " + fields[1]

	// The first value of an option counts. Port and HostKey accumulate, so
	// the lines of the image for them are left out.
	var configuration strings.Builder
	fmt.Fprintf(&configuration, "Port %d\nListenAddress %s\nHostKey %s/key\nPidFile %s/pid\n", port, address, service.directory, service.directory)
	for _, line := range lines {
		configuration.WriteString(line + "\n")
	}
	for line := range strings.Lines(s.Exec(ctx, t, "cat", "--", "/etc/ssh/sshd_config")) {
		if !strings.HasPrefix(line, "Port ") && !strings.HasPrefix(line, "HostKey ") && !strings.HasPrefix(line, "PidFile ") {
			configuration.WriteString(line)
		}
	}
	s.ExecInput(ctx, t, configuration.String(), "install", "--mode", "0600", "--", "/dev/stdin", service.directory+"/config")
	s.Exec(ctx, t, "/usr/sbin/sshd", "-f", service.directory+"/config", "-E", service.directory+"/log")
	t.Cleanup(func() { service.signal(context.WithoutCancel(ctx), t, "KILL") })
	return service
}

// Log returns what the service has logged, which names every connection,
// every authentication and every session.
func (s *SSHService) Log(ctx context.Context, t *testing.T) string {
	t.Helper()
	return s.server.Exec(ctx, t, "cat", "--", s.directory+"/log")
}

// Freeze stops the service without ending it: a connection to it is
// accepted and never answered.
func (s *SSHService) Freeze(ctx context.Context, t *testing.T) {
	t.Helper()
	s.signal(ctx, t, "STOP")
}

// signal sends a signal to the process of the service that listens.
func (s *SSHService) signal(ctx context.Context, t *testing.T, name string) {
	t.Helper()
	s.server.Exec(ctx, t, "kill", "-"+name, strings.TrimSpace(s.server.Exec(ctx, t, "cat", "--", s.directory+"/pid")))
}
