//go:build integration

package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transfer"
	"github.com/brmnl/starshift/internal/transport"
)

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

// ownRegistries looks for the local registries of the deployments of a site
// and keeps the operations that it has seen. Other tests start local
// registries on the same machine at the same time, so it looks only for the
// containers that carry the operations of this site in their names.
type ownRegistries struct {
	site       *site
	operations map[string]bool
}

// marked adds the operations that the markers in the runtime directories of
// the site name, and returns their number. A deployment that was ended at
// once leaves its marker, and may have left no operation in its log file.
func (o *ownRegistries) marked(t *testing.T) int {
	t.Helper()
	markers, err := filepath.Glob(filepath.Join(o.site.runtime, "starshift", "*", "transfer-*"))
	if err != nil {
		t.Fatalf("look for the markers of the site: %v", err)
	}
	for _, marker := range markers {
		o.operations[strings.TrimPrefix(filepath.Base(marker), "transfer-")] = true
	}
	return len(markers)
}

// existing returns the local registries of the known operations that exist
// on the machine.
func (o *ownRegistries) existing(ctx context.Context, t *testing.T) []string {
	t.Helper()
	var names []string
	for operation := range o.operations {
		names = append(names, testserver.LocalContainers(ctx, t, transfer.Name(operation))...)
	}
	return names
}

// left returns the local registries of the deployments of the site that
// exist on the machine. It is called after each deployment, and fails the
// test when the log files of the site name no further operation: it would
// then look for nothing.
func (o *ownRegistries) left(ctx context.Context, t *testing.T) []string {
	t.Helper()
	before := len(o.operations)
	stated := regexp.MustCompile(`"operation":"([0-9a-f]{32})"`)
	err := filepath.WalkDir(o.site.home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.Contains(entry.Name(), "-deploy-") {
			return err
		}
		content, err := os.ReadFile(path) //nolint:gosec // a file below the home directory of the test
		if found := stated.FindSubmatch(content); found != nil {
			o.operations[string(found[1])] = true
		}
		return err
	})
	if err != nil {
		t.Fatalf("read the log files of the site: %v", err)
	}
	if len(o.operations) == before {
		t.Fatalf("operations in the log files of the site: got %d as before the deployment, want one more", before)
	}
	return o.existing(ctx, t)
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
// the next deployment without a registry, which then proceeds; so is the
// tag of its push in the local image store, where it still names the
// image that the marker records. An invocation that is ended at once by
// a second signal while its local registry runs keeps the marker, and the
// next deployment removes that registry.
//
// Cases IMG-035-1, IMG-035-3, IMG-037-1, IMG-037-4 to IMG-037-7.
//
// The machine of the tests may hold a Buildx that is older than the
// minimum of IMG-046: the build itself is then made by the test, from the
// snapshot that starshift prepared, through the frame hook build.
//
// The log file of the deployment holds the output of the build and each
// command of the local registry (CLI-035).
//
// Spec: CLI-035, IMG-011, IMG-032, IMG-033, IMG-034, IMG-035, IMG-037, IMG-042, SEC-021, SEC-026, HST-015, HST-016, REL-011, REL-012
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
		"servers:\n  web1:\n    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile + "\n" +
		"services:\n  web:\n    servers: [web1]\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n"
	s := newSite(t, map[string]string{
		"starshift.yaml":         configuration,
		"Dockerfile":             testserver.RegistryDockerfile(marker),
		".starshift/known_hosts": knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), key, "web1"),
	}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	commitAll(ctx, t, s.project)
	registries := &ownRegistries{site: s, operations: map[string]bool{}}

	var built string
	var contexts []string
	build := func(ctx context.Context, request buildRequest) (string, error) {
		contexts = append(contexts, request.Context)
		if request.Labels["org.opencontainers.image.version"] == "" || request.Labels["org.opencontainers.image.revision"] == "" {
			return "", fmt.Errorf("the build has the labels %v, want the version and the revision", request.Labels)
		}
		built = testserver.BuildLocalTo(ctx, t, request.Context, request.Dockerfile, request.Tag, request.Output)
		return built, nil
	}

	logFile := filepath.Join(s.home, "deploy.jsonl")
	got := s.run(invocation{args: []string{"deploy", "--log-file", logFile}, clock: true, build: build})
	if got.class != exit.Success {
		t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), got.stdout, got.stderr)
	}
	t.Logf("deploy: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
	// The log holds the output of the build and each command of the local
	// registry: the credential of the invocation reaches the registry
	// through the standard input and the push through a temporary Docker
	// configuration directory, and no argument holds it (CLI-035).
	registry := "127.0.0.1:" + strconv.Itoa(port)
	checkBuildLog(t, logFile, []string{
		"docker container create --name starshift-transfer-",
		"docker container cp -- - starshift-transfer-",
		"docker container start -- starshift-transfer-",
		"docker image tag -- sha256:",
		"docker image push -- " + registry + "/shelf/app:",
		"docker container restart --timeout 10 -- starshift-transfer-",
		"docker container rm --force --volumes -- starshift-transfer-",
	})
	// The Docker configuration of a push holds the credential as the
	// base64 encoding of "starshift:<credential>", whose start does not
	// depend on the credential.
	if content, err := os.ReadFile(logFile); err != nil || strings.Contains(string(content), base64.StdEncoding.EncodeToString([]byte("starshift:"))[:12]) { //nolint:gosec // A file of the test.
		t.Errorf("operation log: got the error %v or the start of the encoded credential of the local registry, want neither", err)
	}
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
	if left := registries.left(ctx, t); len(left) > 0 {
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
		if left := registries.left(ctx, t); len(left) > 0 {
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
		operation, err := lock.NewOperation()
		if err != nil {
			t.Fatalf("NewOperation: %v", err)
		}
		left := transfer.Name(operation)
		t.Cleanup(func() { _, _ = dockerList(context.WithoutCancel(ctx), "container", "rm", "--force", "--", left) })
		if _, err := testserver.Create(ctx, t, time.Minute, "container run", "--detach", "--name", left, "--label", "dev.starshift.operation="+operation,
			"--publish", "127.0.0.1:"+strconv.Itoa(port)+":5000", "--", testserver.RegistryImage()); err != nil {
			t.Fatalf("start the registry of the killed invocation: %v", err)
		}
		stale := filepath.Join(s.runtime, "starshift", rand.Text())
		if err := os.Mkdir(stale, 0o700); err != nil {
			t.Fatalf("create the runtime directory of the killed invocation: %v", err)
		}
		// It was killed between the tag of its push and the removal of the
		// tag. The marker records that tag, and one that another party
		// moved to another image since.
		pushTag := "127.0.0.1:" + strconv.Itoa(port) + "/shelf/app:left-1"
		movedTag := "127.0.0.1:" + strconv.Itoa(port) + "/shelf/app:moved-1"
		t.Cleanup(func() { _, _ = dockerList(context.WithoutCancel(ctx), "image", "rm", "--", pushTag, movedTag) })
		dockerOutput(ctx, t, "image", "tag", "--", built, pushTag)
		dockerOutput(ctx, t, "image", "tag", "--", testserver.RegistryImage(), movedTag)
		record := built + " " + pushTag + "\n" + built + " " + movedTag + "\n"
		if err := os.WriteFile(filepath.Join(stale, "transfer-"+operation), []byte(record), 0o600); err != nil {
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
		// The leftovers are removed before the build, which then gives the
		// name of the version to the new image.
		var untagged, kept bool
		rebuild := func(ctx context.Context, request buildRequest) (string, error) {
			_, err := dockerList(ctx, "image", "inspect", "--", pushTag)
			untagged = err != nil
			id, err := dockerList(ctx, "image", "inspect", "--format", "{{.Id}}", "--", built)
			kept = err == nil && id == built
			return testserver.BuildLocal(ctx, t, request.Context, other, request.Tag), nil
		}
		got := s.run(invocation{args: []string{"deploy"}, clock: true, build: rebuild}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Success {
			t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		if !untagged || !kept {
			t.Errorf("before the build: got the tag of the push removed %t and its image kept %t, want both", untagged, kept)
		}
		t.Logf("deploy after a killed invocation: exit class %d\nstandard error:\n%s", got.class, got.stderr)
		if !strings.Contains(got.stderr, "Removed the local registry "+left) {
			t.Errorf("message: got %q, want the removal of %s", got.stderr, left)
		}
		if !strings.Contains(got.stderr, "Removed the tag "+pushTag+" from the local image store") {
			t.Errorf("message: got %q, want the removal of the tag %s", got.stderr, pushTag)
		}
		if _, err := dockerList(ctx, "image", "inspect", "--", movedTag); err != nil {
			t.Errorf("tag that names another image: got %v, want it kept", err)
		}
		if names := append(registries.left(ctx, t), testserver.LocalContainers(ctx, t, left)...); len(names) != 0 {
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
	t.Run("second_signal_while_the_registry_runs", func(t *testing.T) {
		// The invocation is ended at once by a second signal once its
		// local registry exists: it cannot wait for the removal, so the
		// registry stays, and so does the marker in its runtime directory
		// (IMG-037).
		t.Cleanup(func() {
			// Only the registries of this site: other tests have theirs on
			// the same machine.
			registries.marked(t)
			for _, name := range registries.existing(context.WithoutCancel(ctx), t) {
				_, _ = dockerList(context.WithoutCancel(ctx), "container", "rm", "--force", "--", name)
			}
		})
		other := filepath.Join(t.TempDir(), "Dockerfile")
		if err := os.WriteFile(other, []byte(testserver.RegistryDockerfile(strings.ToLower(rand.Text()))), 0o600); err != nil {
			t.Fatalf("write the Dockerfile: %v", err)
		}
		rebuild := func(ctx context.Context, request buildRequest) (string, error) {
			return testserver.BuildLocal(ctx, t, request.Context, other, request.Tag), nil
		}
		ready := make(chan struct{})
		watch, stopWatch := context.WithTimeout(ctx, 5*time.Minute)
		defer stopWatch()
		var watching sync.WaitGroup
		watching.Go(func() {
			// The marker names the container, which is created after it.
			for {
				if markers, _ := filepath.Glob(filepath.Join(s.runtime, "starshift", "*", "transfer-*")); len(markers) > 0 {
					name := "starshift-transfer-" + strings.TrimPrefix(filepath.Base(markers[0]), "transfer-")
					if found, err := dockerList(watch, "container", "ls", "--all", "--filter", "name=^"+name+"$", "--format", "{{.Names}}"); err == nil && found == name {
						close(ready)
						return
					}
				}
				select {
				case <-watch.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		})
		got := s.run(invocation{args: []string{"deploy"}, clock: true, build: rebuild, //nolint:contextcheck // An invocation has a context of its own.
			signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT, syscall.SIGINT}, ready: ready}})
		stopWatch()
		watching.Wait()
		if got.class != exit.Interrupted || codeOf(got.err) != string(exit.InterruptedSignal) {
			t.Fatalf("deploy: got the exit class %d and the code %q, want 130 and interrupted.signal\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		left := s.leftovers()
		if len(left) != 1 {
			t.Fatalf("runtime directories after the end at once: got %q, want one", left)
		}
		entries, err := os.ReadDir(left[0])
		if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "transfer-") {
			t.Fatalf("entries of the runtime directory after the end at once: got %v and %v, want the marker alone", entries, err)
		}
		registry := transfer.Name(strings.TrimPrefix(entries[0].Name(), "transfer-"))
		// The operation is known from here on, so that the next deployment
		// has to add one of its own.
		if marked := registries.marked(t); marked != 1 {
			t.Fatalf("markers after the end at once: got %d, want 1", marked)
		}
		if names := testserver.LocalContainers(ctx, t, registry); len(names) != 1 {
			t.Errorf("local registry after the end at once: got %q, want %s kept", names, registry)
		}

		again := s.run(invocation{args: []string{"deploy"}, clock: true, build: rebuild}) //nolint:contextcheck // An invocation has a context of its own.
		if again.class != exit.Success {
			t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard error: %s", again.class, codeOf(again.err), again.stderr)
		}
		if !strings.Contains(again.stderr, "Removed the local registry "+registry) {
			t.Errorf("message: got %q, want the removal of %s", again.stderr, registry)
		}
		if names := registries.left(ctx, t); len(names) != 0 {
			t.Errorf("local registries after the deployment: got %q, want none", names)
		}
		if leftovers := s.leftovers(); len(leftovers) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", leftovers)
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
	// Case HST-015-10: the forwarding to the local registry belongs to the
	// server behind the jump server. This test makes the deployment because
	// no other test may hold a local registry while it looks for them.
	t.Run("behind_a_jump_server", func(t *testing.T) {
		inner := server.StartSSHService(ctx, t, "127.0.0.2", 2403)
		innerType, innerKey, _ := strings.Cut(inner.HostKey, " ")
		innerHostKey, err := transport.ParseHostKey(innerType, innerKey)
		if err != nil {
			t.Fatalf("host key of the inner SSH service: got error %v, want a key", err)
		}
		sshPort := strconv.Itoa(server.Port)
		direct := "    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + sshPort + "\n"
		behind := "    host: " + inner.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(inner.Port) + "\n    jump: " + server.Account + "@" + net.JoinHostPort(server.Address, sshPort) + "\n"
		if strings.Count(configuration, direct) != 1 {
			t.Fatalf("configuration: got %q, want the test server once", configuration)
		}
		s.write(s.project, "starshift.yaml", strings.Replace(configuration, direct, behind, 1))
		s.write(s.project, ".starshift/known_hosts", knownHostsLine("["+server.Address+"]:"+sshPort, key, "web1")+
			knownHostsLine(routeName(server.Address)+"_"+sshPort+"__127.0.0.2_2403", innerHostKey, "web1"))
		// A new commit makes an image that the server does not hold.
		s.write(s.project, "Dockerfile", testserver.RegistryDockerfile(strings.ToLower(rand.Text())))
		commitAll(ctx, t, s.project)
		image := func() string {
			return deployedImages(ctx, t, server, "label=dev.starshift.service=web")
		}
		before := image()
		got := refused(t, invocation{args: []string{"deploy"}, build: build}, exit.Success, "")
		if !strings.Contains(got.stderr, "verify_forwarding") || !strings.Contains(got.stderr, "pull_image") {
			t.Errorf("progress: got %q, want the forwarding verified and the image pulled", got.stderr)
		}
		if after := image(); after == before || !strings.HasPrefix(after, "127.0.0.1:"+strconv.Itoa(port)+"/shelf/app@sha256:") {
			t.Errorf("image of the one running container of web: got %q after %q, want a new image of the local registry", after, before)
		}
		if log := inner.Log(ctx, t); !strings.Contains(log, "Accepted publickey") {
			t.Errorf("log of the inner SSH service: got %q, want a connection through the jump server", log)
		}
		if table := server.Exec(ctx, t, "cat", "/proc/net/tcp"); strings.Contains(table, listening) {
			t.Errorf("listeners of the server on the port %d after the deployment: got one, want none", port)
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
