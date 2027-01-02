//go:build integration

package cli

import (
	"context"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// deployedImages returns the references from which the running containers with the
// labels were created, each with its digest, separated by spaces. The list
// of the engine leaves the digest out.
func deployedImages(ctx context.Context, t *testing.T, server *testserver.Server, labels ...string) string {
	t.Helper()
	list := []string{"container", "ls", "--quiet", "--no-trunc"}
	for _, label := range labels {
		list = append(list, "--filter", label)
	}
	var images []string
	for _, id := range strings.Fields(server.Docker(ctx, t, list...)) {
		images = append(images, strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", id)))
	}
	return strings.Join(images, " ")
}

// routeName returns an address as the identifier of a route behind it
// writes it: a hyphen takes the place of each colon.
func routeName(address string) string {
	return strings.ReplaceAll(address, ":", "-")
}

// commandsBehindAJumpServer runs every command that connects to servers on
// a server behind a jump server, except server trust and server check, which
// TestIntegrationServerCheckAndSetup runs, and a deployment without a
// registry, which TestIntegrationDeployWithoutRegistry makes. The first test server is reached
// through its own SSH service as the jump server and through a further one
// inside it, which listens on a loopback address alone. The log of that
// service shows that each command came this way. The project has a name of
// its own, so that it meets nothing of the tests before it.
func commandsBehindAJumpServer(t *testing.T, project *deployProject) {
	t.Helper()
	ctx := context.Background()
	server := project.servers[0]
	inner := server.StartSSHService(ctx, t, "127.0.0.2", 2402)
	keyType, encoded, _ := strings.Cut(inner.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the inner SSH service: got error %v, want a key", err)
	}
	port := strconv.Itoa(server.Port)
	shape := deployShape{command: `[/usr/bin/sh, -c, "echo web-started; exec /usr/bin/sleep 600"]`}
	direct := "    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + port + "\n"
	behind := "    host: " + inner.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(inner.Port) + "\n    jump: " + server.Account + "@" + net.JoinHostPort(server.Address, port) + "\n"
	configuration := project.configuration(shape)
	if strings.Count(configuration, direct) != 1 {
		t.Fatalf("configuration: got %q, want the first test server once", configuration)
	}
	configuration = strings.Replace(configuration, direct, behind, 1)
	configuration = strings.Replace(configuration, "project: shop\n", "project: behind\n", 1)
	s := newSite(t, map[string]string{
		"starshift.yaml":         configuration,
		".starshift/known_hosts": project.known + knownHostsLine(routeName(server.Address)+"_"+port+"__127.0.0.2_2402", key, "web1"),
	}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	s.env["SHOP_TOKEN"] = deployToken

	connections := func() int { return strings.Count(inner.Log(ctx, t), "Accepted publickey") }
	invoke := func(t *testing.T, class exit.Class, in invocation) result {
		t.Helper()
		in.clock = true
		before := connections()
		got := s.run(in)
		if got.class != class {
			t.Errorf("%s: got the exit status %d and the code %q, want %d\nstandard output: %s\nstandard error: %s", strings.Join(in.args, " "), got.class, codeOf(got.err), class, got.stdout, got.stderr)
		}
		if connections() == before {
			t.Errorf("%s: got no connection to the server through the jump server, want one", strings.Join(in.args, " "))
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after %s: got %q, want no runtime directory", strings.Join(in.args, " "), left)
		}
		return got
	}
	// images returns the image of each container of web.
	images := func() string {
		return deployedImages(ctx, t, server, "label=dev.starshift.project=behind", "label=dev.starshift.service=web")
	}
	wantImage := func(t *testing.T, digest string) {
		t.Helper()
		if want := project.registry.Address + "/shop/app@" + digest; images() != want {
			t.Errorf("image of the one running container of web: got %q, want %q", images(), want)
		}
	}
	only := []string{"--servers", "web1"}

	t.Run("server_setup", func(t *testing.T) {
		got := invoke(t, exit.Success, invocation{args: slices.Concat([]string{"server", "setup"}, only)})
		if !strings.Contains(got.stderr, "no step is pending") {
			t.Errorf("standard error: got %q, want no pending step", got.stderr)
		}
	})
	t.Run("deploy", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"deploy", "--version", "v1"}, only)})
		wantImage(t, project.digestOne)
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"deploy", "--version", "v2"}, only)})
		wantImage(t, project.digestTwo)
	})
	t.Run("rollback", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"rollback", "--yes"}, only)})
		wantImage(t, project.digestOne)
	})
	t.Run("status", func(t *testing.T) {
		if got := invoke(t, exit.Success, invocation{args: slices.Concat([]string{"status"}, only)}); !strings.Contains(got.stdout, "web1") || !strings.Contains(got.stdout, "running") {
			t.Errorf("standard output: got %q, want web running on web1", got.stdout)
		}
	})
	t.Run("releases", func(t *testing.T) {
		if got := invoke(t, exit.Success, invocation{args: slices.Concat([]string{"releases"}, only)}); !strings.Contains(got.stdout, "web1: current release ") {
			t.Errorf("standard output: got %q, want the current release of web1", got.stdout)
		}
	})
	t.Run("followed_logs", func(t *testing.T) {
		got := invoke(t, exit.Success, invocation{args: slices.Concat([]string{"logs", "--services", "web", "--follow", "--timeout", "4s"}, only)})
		if !strings.Contains(got.stdout, "web-started") {
			t.Errorf("standard output: got %q, want the line of the container", got.stdout)
		}
		invoke(t, exit.Interrupted, invocation{
			args:    slices.Concat([]string{"logs", "--services", "web", "--follow"}, only),
			signals: &signalPlan{at: whenResultWritten, send: []os.Signal{syscall.SIGINT}},
		})
	})
	t.Run("run", func(t *testing.T) {
		got := invoke(t, 7, invocation{args: []string{"run", "web", "--servers", "web1", "--", "/usr/bin/sh", "-c", "echo out-of-the-run; echo err-of-the-run >&2; exit 7"}})
		if !strings.Contains(got.stdout, "out-of-the-run") || !strings.Contains(got.stderr, "err-of-the-run") {
			t.Errorf("streams: got %q and %q, want the output of the command", got.stdout, got.stderr)
		}
	})
	t.Run("lock_status", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"lock", "status"}, only)})
	})
	t.Run("recover", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"recover", "--hooks", "completed"}, only)})
	})
	t.Run("prune", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"prune", "--yes"}, only)})
		wantImage(t, project.digestOne)
	})
	t.Run("remove", func(t *testing.T) {
		invoke(t, exit.Success, invocation{args: slices.Concat([]string{"remove", "--yes"}, only)})
		if left := images(); left != "" {
			t.Errorf("containers of web: got %q, want none", left)
		}
	})
}
