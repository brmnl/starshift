//go:build integration

package testserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// answerPoll is the time between two requests to a registry that starts:
// it answers a request within a fraction of a second once it runs.
const answerPoll = 100 * time.Millisecond

// LoopbackRegistry is a registry of a test on 127.0.0.1 of the machine:
// the official registry image, published on a free port of 127.0.0.1
// alone, with plain HTTP and the Basic credentials of the test. The
// Docker Engine of the machine reaches a registry on a loopback address
// without TLS, and so does Buildx (F-951, F-1112), so nothing of the
// machine is changed. Each attached test server reaches it under the same
// address through a remote forwarding of an SSH connection of the test,
// from 127.0.0.1 of the server.
//
// A test of a run that publishes to a registry uses it: the registry of
// StartRegistry serves TLS on the networks of the test servers, which the
// docker program of the machine neither resolves nor trusts.
type LoopbackRegistry struct {
	// Address is the registry address, 127.0.0.1:<port>.
	Address string
	// Username and Password are the credentials that the registry accepts.
	Username string
	Password string

	name string
}

// Name returns the name of the container of the registry.
func (r *LoopbackRegistry) Name() string {
	return r.name
}

// StartLoopbackRegistry starts a LoopbackRegistry that the given test
// servers reach, and removes the container and ends the forwardings when
// the test ends. The image of the registry is pulled when the machine
// does not hold it, and it stays there.
func StartLoopbackRegistry(ctx context.Context, t *testing.T, servers ...*Server) *LoopbackRegistry {
	t.Helper()
	name, err := newName()
	if err != nil {
		t.Fatalf("testserver: %v", err)
	}
	password := strings.ToLower(name) + "-secret"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("testserver: hash the password of the registry: %v", err)
	}
	if err := provideImage(ctx, registryImage); err != nil {
		t.Fatalf("testserver: %v", err)
	}
	port, err := freePort(ctx)
	if err != nil {
		t.Fatalf("testserver: %v", err)
	}
	registry := &LoopbackRegistry{Address: "127.0.0.1:" + strconv.Itoa(port), Username: "tester", Password: password, name: name}
	removeWhenDone(ctx, t, "container", "rm", "--force", "--volumes", "--", name)
	if _, err := docker(ctx, commandTimeout, "container", "create",
		"--name", name,
		"--pull", "never",
		"--publish", registry.Address+":"+registryPort,
		"--mount", "type=tmpfs,dst="+registryData,
		"--env", "REGISTRY_HTTP_ADDR=:"+registryPort,
		"--env", "REGISTRY_AUTH=htpasswd",
		"--env", "REGISTRY_AUTH_HTPASSWD_REALM=test",
		"--env", "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd",
		"--", registryImage,
	); err != nil {
		t.Fatalf("testserver: create the container of the registry: %v", err)
	}
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "htpasswd"), []byte(registry.Username+":"+string(hash)+"\n"), 0o600); err != nil {
		t.Fatalf("testserver: write the password file of the registry: %v", err)
	}
	if _, err := docker(ctx, commandTimeout, "container", "cp", "--", directory, name+":/auth"); err != nil {
		t.Fatalf("testserver: copy the password file into the container of the registry: %v", err)
	}
	if _, err := docker(ctx, commandTimeout, "container", "start", "--", name); err != nil {
		t.Fatalf("testserver: start the container of the registry: %v", err)
	}
	if err := registry.await(ctx); err != nil {
		t.Fatalf("testserver: %v\nlog of the registry:\n%s", err, containerLog(ctx, name))
	}
	for _, server := range servers {
		server.forward(ctx, t, port)
	}
	t.Logf("testserver: the registry %s answers", registry.Address)
	return registry
}

// freePort returns a port on 127.0.0.1 of the machine that was free a
// moment ago.
func freePort(ctx context.Context) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a free port: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	return port, listener.Close()
}

// await waits until the registry answers /v2/ with 401, as a registry
// with Basic credentials does for a request without them.
func (r *LoopbackRegistry) await(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, Timeout: commandTimeout}
	var last error
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+r.Address+"/v2/", nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusUnauthorized {
				return nil
			}
			err = fmt.Errorf("the status %d", response.StatusCode)
		}
		last = err
		if !sleep(ctx, answerPoll) {
			return fmt.Errorf("the registry %s did not answer within %s: %w", r.Address, readyTimeout, last)
		}
	}
}

// forward opens an SSH connection to the test server with a remote
// forwarding from 127.0.0.1:<port> of the server to the same address of
// the machine, and waits until the server listens there. The connection
// reads no file of the account: no configuration, no known hosts and no
// agent. It ends when the test ends.
func (s *Server) forward(ctx context.Context, t *testing.T, port int) {
	t.Helper()
	directory := t.TempDir()
	knownHosts := filepath.Join(directory, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(s.KnownHostsLine()+"\n"), 0o600); err != nil {
		t.Fatalf("testserver: write the known hosts of the forwarding: %v", err)
	}
	address := "127.0.0.1:" + strconv.Itoa(port)
	detached, cancel := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(detached, "ssh", //nolint:gosec // The arguments are paths of the test, the address of the test server and a port of the test.
		"-F", "none", "-N", "-T",
		"-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile="+knownHosts, "-o", "GlobalKnownHostsFile=none",
		"-o", "ExitOnForwardFailure=yes", "-o", "ServerAliveInterval=10", "-o", "ConnectTimeout=10",
		"-i", s.IdentityFile, "-p", strconv.Itoa(s.Port),
		"-R", address+":"+address,
		"--", s.Account+"@"+s.Address)
	cmd.Env = environment()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("testserver: start the forwarding to %s: %v", s.name, err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() {
		cancel()
		// The process ends through the cancellation, with an error that
		// states the signal.
		if err := <-ended; err != nil {
			t.Logf("testserver: the forwarding to %s ended: %v", s.name, err)
		}
	})
	listening := fmt.Sprintf(":%04X 00000000:0000 0A ", port)
	limited, stop := context.WithTimeout(ctx, readyTimeout)
	defer stop()
	for {
		table, err := docker(limited, commandTimeout, "container", "exec", "--", s.name, "cat", "/proc/net/tcp")
		if err == nil && strings.Contains(table, listening) {
			return
		}
		select {
		case err := <-ended:
			ended <- err
			t.Fatalf("testserver: the forwarding to %s ended: %v\n%s", s.name, err, stderr.String())
		default:
		}
		if !sleep(limited, pollInterval) {
			t.Fatalf("testserver: the test server %s does not listen on %s within %s", s.name, address, readyTimeout)
		}
	}
}

// Push gives an image of the machine the tag <Address>/<repository>:<tag>
// and pushes it to the registry with the credentials of the registry, in a
// Docker configuration directory of the test. The tag is removed from the
// machine afterwards. A test uses it to write a version tag as another
// publisher would.
func (r *LoopbackRegistry) Push(ctx context.Context, t *testing.T, image, repository, tag string) {
	t.Helper()
	config := t.TempDir()
	auth := base64.StdEncoding.EncodeToString([]byte(r.Username + ":" + r.Password))
	if err := os.WriteFile(filepath.Join(config, "config.json"), []byte(`{"auths":{"`+r.Address+`":{"auth":"`+auth+`"}}}`), 0o600); err != nil {
		t.Fatalf("testserver: write the Docker configuration of the push: %v", err)
	}
	reference := r.Address + "/" + repository + ":" + tag
	if _, err := docker(ctx, commandTimeout, "image", "tag", "--", image, reference); err != nil {
		t.Fatalf("testserver: tag the image %s: %v", image, err)
	}
	defer func() {
		if _, err := docker(context.WithoutCancel(ctx), commandTimeout, "image", "rm", "--no-prune", "--", reference); err != nil {
			t.Errorf("testserver: remove the tag %s: %v", reference, err)
		}
	}()
	if _, err := docker(ctx, loadTimeout, "--config", config, "image", "push", "--", reference); err != nil {
		t.Fatalf("testserver: push %s: %v", reference, err)
	}
}
