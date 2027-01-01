//go:build integration

package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// commitAll makes the project folder of a site a Git work tree with one
// commit of all its files. The identity of the commit is one of the test,
// and no configuration of the account is read.
func commitAll(ctx context.Context, t *testing.T, dir string) {
	t.Helper()
	for _, arguments := range [][]string{
		{"init", "--quiet", "--initial-branch=main"},
		{"add", "--all"},
		{"commit", "--quiet", "--no-verify", "--message", "project"},
	} {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, arguments...)...) //nolint:gosec // The arguments are constants of the test.
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid",
		}
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: got error %v and %q, want none", arguments[0], err, output)
		}
	}
}

// freeLoopbackPort returns a port on 127.0.0.1 of the machine that was
// free a moment ago.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return port
}

// A deployment that builds, for a project without a registry: the image
// is built from a snapshot of the commit, pushed to the local registry,
// and pulled by the server through the forwarding of its SSH connection,
// by its digest and with the credential of the invocation, and gives the
// image the stable tag of its version. Afterwards nothing of the delivery
// is left: no container of the local registry on the machine, no
// listener on the server, and no file in the runtime directory. A local
// registry that a killed invocation left, with its runtime directory,
// stays through a command that uses no local registry and is removed by
// the next deployment without a registry, which then proceeds.
//
// Cases IMG-035-1, IMG-035-3, IMG-037-1, IMG-037-4, IMG-037-5.
//
// The machine of the tests may hold a Buildx that is older than the
// minimum of IMG-046: the build itself is then made by the test, from the
// snapshot that starshift prepared, through the frame hook build.
//
// Spec: IMG-011, IMG-032, IMG-033, IMG-034, IMG-035, IMG-037, IMG-042, SEC-021, SEC-026, HST-016, REL-011, REL-012
func TestIntegrationDeployWithoutRegistry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	server := testserver.Start(ctx, t, testserver.EngineNewest)
	server.SetUp(ctx, t)
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	port := freeLoopbackPort(t)
	marker := strings.ToLower(rand.Text())
	configuration := "version: 1\nproject: shelf\nimage: shelf/app\n" +
		"registry:\n  transfer:\n    port: " + strconv.Itoa(port) + "\n    image: " + testserver.RegistryImage() + "\n" +
		"servers:\n  web1:\n    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(server.Port) + "\n    identity:\n      file: " + server.IdentityFile + "\n" +
		"services:\n  web:\n    servers: [web1]\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n"
	s := newSite(t, map[string]string{
		"starshift.yaml":         configuration,
		"Dockerfile":             testserver.RegistryDockerfile(marker),
		".starshift/known_hosts": knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), key, "web1"),
	}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	commitAll(ctx, t, s.project)

	var built string
	var contexts []string
	build := func(ctx context.Context, request buildRequest) (string, error) {
		contexts = append(contexts, request.Context)
		if request.Labels["org.opencontainers.image.version"] == "" || request.Labels["org.opencontainers.image.revision"] == "" {
			return "", fmt.Errorf("the build has the labels %v, want the version and the revision", request.Labels)
		}
		built = testserver.BuildLocal(ctx, t, request.Context, request.Dockerfile, request.Tag)
		return built, nil
	}

	got := s.run(invocation{args: []string{"deploy"}, clock: true, build: build})
	if got.class != exit.Success {
		t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), got.stdout, got.stderr)
	}
	t.Logf("deploy: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
	if len(contexts) != 1 || strings.HasPrefix(contexts[0], s.project) {
		t.Errorf("build context: got %q, want one directory outside the work tree: the snapshot", contexts)
	}
	for _, want := range []string{"build: started", "publish: started", "forward", "verify_forwarding", "pull_image"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("progress: got no %q in\n%s", want, got.stderr)
		}
	}
	id := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "label=dev.starshift.service=web"))
	listed := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}} {{.State.Status}}", id))
	if want := "127.0.0.1:" + strconv.Itoa(port) + "/shelf/app@sha256:"; !strings.HasPrefix(listed, want) || !strings.HasSuffix(listed, " running") {
		t.Errorf("container of web: got %q, want a running container of %s<digest>", listed, want)
	}
	if left := testserver.LocalContainers(ctx, t, "starshift-transfer-"); len(left) > 0 {
		t.Errorf("local registries after the deployment: got %q, want none", left)
	}
	// A listening socket has the state 0A and no remote address.
	listening := fmt.Sprintf(":%04X 00000000:0000 0A ", port)
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		if table := server.Exec(ctx, t, "cat", file); strings.Contains(table, listening) {
			t.Errorf("listeners of the server on the port %d after the deployment: got one in %s, want none", port, file)
		}
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}
	if built != "" {
		if tags := strings.TrimSpace(dockerOutput(ctx, t, "image", "inspect", "--format", "{{len .RepoTags}}", "--", built)); tags != "1" {
			t.Errorf("tags of the built image: got %s, want 1: the tag of the push is removed, the image stays", tags)
		}
	}
	// The server gave the delivered image the stable tag of its version
	// (IMG-035).
	const stable = "starshift.invalid/shelf-default/shelf/app:"
	delivered := strings.Fields(listed)[0]
	stableTags := func(reference string) []string {
		t.Helper()
		var tags []string
		for line := range strings.Lines(server.Docker(ctx, t, "image", "inspect", "--format", "{{range .RepoTags}}{{println .}}{{end}}", "--", reference)) {
			if tag := strings.TrimSpace(line); strings.HasPrefix(tag, "starshift.invalid/") {
				tags = append(tags, tag)
			}
		}
		return tags
	}
	firstTags := stableTags(delivered)
	if len(firstTags) != 1 || !strings.HasPrefix(firstTags[0], stable) || strings.HasPrefix(firstTags[0], stable+"sha256-") {
		t.Errorf("stable tags of the delivered image: got %q, want one tag %s<version>", firstTags, stable)
	}

	refused := func(t *testing.T, in invocation, class exit.Class, code exit.Code) result {
		t.Helper()
		in.clock = true
		got := s.run(in) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != class || codeOf(got.err) != string(code) {
			t.Errorf("deploy: got the exit class %d and the code %q, want %d and %q\nstandard error: %s", got.class, codeOf(got.err), class, code, got.stderr)
		}
		if left := testserver.LocalContainers(ctx, t, "starshift-transfer-"); len(left) > 0 {
			t.Errorf("local registries after the run: got %q, want none", left)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
		return got
	}
	t.Run("registry_left_by_a_killed_invocation", func(t *testing.T) {
		// An invocation that was killed left its runtime directory, with
		// the marker of its operation, and its local registry, which holds
		// the port (IMG-037). The same commit is built again into another
		// image (IMG-035).
		operation := strings.Repeat("e", 32)
		left := "starshift-transfer-" + operation
		t.Cleanup(func() { _, _ = dockerList(context.WithoutCancel(ctx), "container", "rm", "--force", "--", left) })
		dockerOutput(ctx, t, "container", "run", "--detach", "--name", left, "--label", "dev.starshift.operation="+operation,
			"--publish", "127.0.0.1:"+strconv.Itoa(port)+":5000", "--", testserver.RegistryImage())
		stale := filepath.Join(s.runtime, "starshift", rand.Text())
		if err := os.Mkdir(stale, 0o700); err != nil {
			t.Fatalf("create the runtime directory of the killed invocation: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stale, "transfer-"+operation), nil, 0o600); err != nil {
			t.Fatalf("write the marker: %v", err)
		}
		// A command that uses no local registry leaves both.
		if got := s.run(invocation{args: []string{"status"}, clock: true}); got.class != exit.Success { //nolint:contextcheck // An invocation has a context of its own.
			t.Fatalf("status: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		if _, err := os.Stat(stale); err != nil {
			t.Errorf("runtime directory of the killed invocation after status: got %v, want it kept", err)
		}
		if names := testserver.LocalContainers(ctx, t, left); len(names) != 1 {
			t.Errorf("local registry of the killed invocation after status: got %q, want it kept", names)
		}

		other := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(other, []byte(testserver.RegistryDockerfile(strings.ToLower(rand.Text()))), 0o600); err != nil {
			t.Fatalf("write the Dockerfile: %v", err)
		}
		rebuild := func(ctx context.Context, request buildRequest) (string, error) {
			return testserver.BuildLocal(ctx, t, request.Context, other, request.Tag), nil
		}
		got := s.run(invocation{args: []string{"deploy"}, clock: true, build: rebuild}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Success {
			t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		t.Logf("deploy after a killed invocation: exit class %d\nstandard error:\n%s", got.class, got.stderr)
		if !strings.Contains(got.stderr, "Removed the local registry "+left) {
			t.Errorf("message: got %q, want the removal of %s", got.stderr, left)
		}
		if names := testserver.LocalContainers(ctx, t, "starshift-transfer-"); len(names) != 0 {
			t.Errorf("local registries after the deployment: got %q, want none", names)
		}
		if leftovers := s.leftovers(); len(leftovers) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", leftovers)
		}
		running := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--quiet", "--no-trunc", "--filter", "label=dev.starshift.service=web", "--filter", "status=running"))
		second := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", running))
		_, digest, _ := strings.Cut(second, "@sha256:")
		if second == delivered || digest == "" {
			t.Fatalf("image of the container of web: got %q, want another image of the local registry than %s", second, delivered)
		}
		if got := stableTags(delivered); !slices.Equal(got, firstTags) {
			t.Errorf("stable tags of the first image: got %q, want %q", got, firstTags)
		}
		if got, want := stableTags(second), stable+"sha256-"+digest; !slices.Equal(got, []string{want}) {
			t.Errorf("stable tags of the second image of the version: got %q, want %s", got, want)
		}
	})
	t.Run("build_that_fails", func(t *testing.T) {
		failing := func(context.Context, buildRequest) (string, error) { return "", fmt.Errorf("the stage 2 failed") }
		refused(t, invocation{args: []string{"deploy"}, build: failing}, exit.Failed, "build.failed")
	})
	t.Run("working_tree_with_changes", func(t *testing.T) {
		if err := os.WriteFile(s.project+"/notes.txt", []byte("draft\n"), 0o600); err != nil {
			t.Fatalf("write an untracked file: %v", err)
		}
		defer func() { _ = os.Remove(s.project + "/notes.txt") }()
		got := refused(t, invocation{args: []string{"deploy", "--working-tree"}, build: build}, exit.Refused, "build.source_refused")
		if !strings.Contains(got.stderr, "notes.txt") {
			t.Errorf("message: got %q, want the path notes.txt", got.stderr)
		}
	})
	t.Run("image_that_cannot_be_pushed", func(t *testing.T) {
		absent := func(context.Context, buildRequest) (string, error) { return "sha256:" + strings.Repeat("0", 64), nil }
		refused(t, invocation{args: []string{"deploy"}, build: absent}, exit.Failed, "transfer.failed")
	})
	t.Run("port_in_use_on_the_server", func(t *testing.T) {
		// A process of the server listens on the port of the forwarding:
		// the registry of the deployed image, on 127.0.0.1 of the server.
		image := strings.Fields(listed)[0]
		server.Docker(ctx, t, "container", "run", "--detach", "--name", "occupant", "--network", "host",
			"--env", "REGISTRY_HTTP_ADDR=127.0.0.1:"+strconv.Itoa(port), image)
		defer server.Docker(ctx, t, "container", "rm", "--force", "occupant")
		deadline := time.Now().Add(time.Minute)
		for !strings.Contains(server.Exec(ctx, t, "cat", "/proc/net/tcp"), listening) {
			if time.Now().After(deadline) {
				t.Fatalf("listener of the occupant on the server: got none within a minute, want one")
			}
			time.Sleep(100 * time.Millisecond)
		}
		// A new commit makes an image that the server does not hold.
		if err := os.WriteFile(s.project+"/Dockerfile", []byte(testserver.RegistryDockerfile(strings.ToLower(rand.Text()))), 0o600); err != nil {
			t.Fatalf("write the Dockerfile: %v", err)
		}
		commitAll(ctx, t, s.project)
		got := refused(t, invocation{args: []string{"deploy"}, build: build}, exit.Refused, "image.delivery_refused")
		if !strings.Contains(got.stderr, "registry.transfer.port") {
			t.Errorf("message: got %q, want the key registry.transfer.port", got.stderr)
		}
	})
}

// dockerOutput runs one command of the docker program of the machine.
func dockerOutput(ctx context.Context, t *testing.T, arguments ...string) string {
	t.Helper()
	found, err := dockerList(ctx, arguments...)
	if err != nil {
		t.Fatalf("docker %s: %v", arguments[0], err)
	}
	return found
}
