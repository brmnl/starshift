//go:build integration

package cli

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// publishingSite returns a site of a project whose image has a registry
// on 127.0.0.1 of the machine, with declared credentials, and a test
// server that reaches the registry. The project folder is a Git work tree
// with one commit.
func publishingSite(ctx context.Context, t *testing.T) (*site, *testserver.Server, *testserver.LoopbackRegistry) {
	t.Helper()
	server := testserver.Start(ctx, t, testserver.EngineNewest)
	server.SetUp(ctx, t)
	registry := testserver.StartLoopbackRegistry(ctx, t, server)
	keyType, encoded, _ := strings.Cut(server.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the test server: got error %v, want a key", err)
	}
	configuration := "version: 1\nproject: shelf\nimage: " + registry.Address + "/shelf/app\n" +
		"registry:\n  username: " + registry.Username + "\n  password: {secret: registry_password}\n" +
		"secrets:\n  registry_password: {environment: SHELF_REGISTRY_PASSWORD}\n" +
		"servers:\n  web1:\n    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile + "\n" +
		"services:\n  web:\n    servers: [web1]\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n" +
		"hooks:\n"
	for _, point := range []string{"pre-build", "post-build", "pre-deploy", "pre-switch", "pre-batch", "post-batch", "post-deploy", "on-failure", "finally"} {
		configuration += "  " + point + ":\n    - " + noting("IMAGE", "IMAGE_DIGEST", "IMAGE_PLATFORMS", "FAILED_PHASE") + "\n"
		if point == "post-build" {
			// This entry fails while the project holds the file reject.
			configuration += "    - {name: scan, run: \"test ! -e reject\"}\n"
		}
	}
	s := newSite(t, map[string]string{
		"starshift.yaml":         configuration,
		"Dockerfile":             testserver.RegistryDockerfile(strings.ToLower(rand.Text())),
		".starshift/known_hosts": knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), key, "web1"),
	}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	s.env["SHELF_REGISTRY_PASSWORD"] = registry.Password
	commitAll(ctx, t, s.project)
	return s, server, registry
}

// localBuild returns the frame hook of a build that the test makes on the
// machine, from the source that starshift prepared, with the count of
// builds. What the build prints goes to the output of the request, as
// that of a build of starshift does. The machine of the tests may hold a
// Buildx that is older than the minimum of IMG-046.
func localBuild(t *testing.T, builds *int) func(ctx context.Context, request buildRequest) (string, error) {
	t.Helper()
	return func(ctx context.Context, request buildRequest) (string, error) {
		*builds++
		return testserver.BuildLocalTo(ctx, t, request.Context, request.Dockerfile, request.Tag, request.Output), nil
	}
}

// checkBuildLog checks that an operation log holds the output of a build
// as the lines of the step build_image, which succeeded, and each command
// whose words begin as one of commands; and that it holds no form of any
// of the values that the filter of known secret values recognises
// (CLI-035, SCT-028).
func checkBuildLog(t *testing.T, path string, commands []string, values ...string) {
	t.Helper()
	events := readLog(t, path)
	steps := stepOf(events, output.StepBuildImage)
	lines := 0
	for _, step := range steps {
		if strings.HasPrefix(step, "step.output ") {
			lines++
		}
	}
	if len(steps) < 3 || steps[0] != "step.started" || steps[len(steps)-1] != "step.finished done" || lines == 0 {
		t.Errorf("events of the step build_image: got %q, want its start, the lines of the build and its end with done", steps)
	}
	ran := commandsOf(events)
	for _, want := range commands {
		if !slices.ContainsFunc(ran, func(command string) bool { return strings.HasPrefix(command, want) }) {
			t.Errorf("commands in the operation log: got %q, want one that begins with %q", ran, want)
		}
	}
	content, err := os.ReadFile(path) //nolint:gosec // A file of the test.
	if err != nil {
		t.Fatalf("read the operation log: got error %v, want the file", err)
	}
	for _, value := range values {
		if held := heldForms(string(content), value); len(held) > 0 {
			t.Errorf("operation log: got %d forms of a secret value, want none", len(held))
		}
	}
}

// noted returns the lines that the hook entries of a site appended to the
// file notes of the project, and removes the file.
func (s *site) noted(t *testing.T) []string {
	t.Helper()
	path := filepath.Join(s.project, "notes")
	content, err := os.ReadFile(path) //nolint:gosec // A file of the project of the test.
	if err != nil {
		t.Fatalf("read the notes of the hook entries: got error %v, want none", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove the notes of the hook entries: got error %v, want none", err)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// points returns the hook points of lines that noting wrote.
func points(lines []string) string {
	var found []string
	for _, line := range lines {
		point, _, _ := strings.Cut(line, "|")
		found = append(found, point)
	}
	return strings.Join(found, " ")
}

// A deployment that builds, for a project whose image has a registry: the
// version tag is looked up, the image is built, pushed to the registry
// with the declared credentials through a temporary Docker configuration
// directory, and confirmed; the server pulls it from the registry by its
// digest. The same version again is not built a second time, and with
// --no-cache it is refused. Wrong credentials fail the publication.
// Nothing is left in the runtime directory. The hook points run in their
// order, post-build on the local image before anything is pushed; a
// failing entry of it keeps the version tag from being written, and a
// version that is published runs neither pre-build nor post-build.
//
// The command build with --quiet writes the output of the build and each
// command of the publication to its log file, with no form of the
// password of the registry (case CLI-035-1).
//
// Spec: CLI-035, HKS-004, HKS-007, HKS-012, HKS-013, IMG-022, IMG-024, IMG-025, IMG-026, IMG-027, IMG-030, REL-012, SCT-022, SCT-028, SEC-026
func TestIntegrationDeployWithRegistry(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	s, server, registry := publishingSite(ctx, t)

	builds := 0
	got := s.run(invocation{args: []string{"deploy"}, clock: true, build: localBuild(t, &builds)})
	if got.class != exit.Success {
		t.Fatalf("deploy: got the exit class %d and the code %q, want 0\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), got.stdout, got.stderr)
	}
	t.Logf("deploy: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
	if builds != 1 {
		t.Errorf("builds: got %d, want 1", builds)
	}
	notes := s.noted(t)
	if got, want := points(notes), "pre-build post-build pre-deploy pre-switch pre-batch post-batch post-deploy finally"; got != want {
		t.Errorf("hook points: got %q, want %q", got, want)
	}
	for _, line := range notes {
		// The image, its digest, its platforms and the failed phase.
		fields := strings.Split(line, "|")
		image, digest := fields[1], fields[2]
		_, released, published := strings.Cut(image, registry.Address+"/shelf/app@")
		switch fields[0] {
		case "pre-build":
			if image != "" || digest != "" {
				t.Errorf("pre-build: got %q, want no image", line)
			}
		case "post-build":
			if !strings.HasPrefix(image, "sha256:") || digest != "" || fields[3] == "" {
				t.Errorf("post-build: got %q, want the image ID, no release digest and the platforms of the build", line)
			}
		default:
			if !published || digest != released || fields[3] == "" {
				t.Errorf("%s: got %q, want the published reference with its digest and the platforms", fields[0], line)
			}
		}
	}
	for _, want := range []string{"build: started", "publish: started", "pull_image"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("progress: got no %q in\n%s", want, got.stderr)
		}
	}
	id := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--no-trunc", "--filter", "label=dev.starshift.service=web"))
	listed := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}} {{.State.Status}}", id))
	if want := registry.Address + "/shelf/app@sha256:"; !strings.HasPrefix(listed, want) || !strings.HasSuffix(listed, " running") {
		t.Errorf("container of web: got %q, want a running container of %s<digest>", listed, want)
	}
	if strings.Contains(got.stderr, registry.Password) || strings.Contains(got.stdout, registry.Password) {
		t.Errorf("output: got the password of the registry, want it nowhere")
	}
	if left := s.leftovers(); len(left) != 0 {
		t.Errorf("after the run: got %q, want no runtime directory", left)
	}

	t.Run("published_version", func(t *testing.T) {
		builds := 0
		got := s.run(invocation{args: []string{"deploy"}, clock: true, build: localBuild(t, &builds)})
		if got.class != exit.Success || builds != 0 {
			t.Errorf("deploy: got the exit class %d and %d builds, want 0 and none\nstandard error: %s", got.class, builds, got.stderr)
		}
		if !strings.Contains(got.stderr, "already published") {
			t.Errorf("message: got %q, want the statement that the version is published", got.stderr)
		}
		if got, want := points(s.noted(t)), "post-deploy finally"; got != want {
			t.Errorf("hook points: got %q, want %q: the version is published and the release is live", got, want)
		}
	})
	t.Run("post_build_entry_that_fails", func(t *testing.T) {
		reject := filepath.Join(s.project, "reject")
		if err := os.WriteFile(reject, nil, 0o600); err != nil {
			t.Fatalf("write the file reject: got error %v, want none", err)
		}
		before := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--no-trunc"))
		for _, command := range []string{"deploy", "build"} {
			builds := 0
			got := s.run(invocation{args: []string{command}, clock: true, build: localBuild(t, &builds), env: map[string]string{"STARSHIFT_VERSION": "scanned-1"}}) //nolint:contextcheck // An invocation has a context of its own.
			// A second run that builds again shows that no version tag
			// was written.
			if got.class != exit.Failed || codeOf(got.err) != string(exit.HookFailed) || builds != 1 || !strings.Contains(got.stderr, "scan") || strings.Contains(got.stderr, "publish: started") {
				t.Errorf("%s: got the exit class %d, the code %q and %d builds, want 1, hook.failed, one build and no publication\nstandard error: %s", command, got.class, codeOf(got.err), builds, got.stderr)
			}
			notes := s.noted(t)
			if got, want := points(notes), "pre-build post-build on-failure finally"; got != want || !strings.HasSuffix(notes[2], "|post-build") {
				t.Errorf("%s: got the hook points %q with %q, want %q and the failure at post-build", command, got, notes, want)
			}
		}
		if after := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--no-trunc")); after != before {
			t.Errorf("containers of the server: got %q, want %q", after, before)
		}
		if err := os.Remove(reject); err != nil {
			t.Fatalf("remove the file reject: got error %v, want none", err)
		}
		builds := 0
		got := s.run(invocation{args: []string{"build"}, clock: true, build: localBuild(t, &builds), env: map[string]string{"STARSHIFT_VERSION": "scanned-1"}}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Success || builds != 1 {
			t.Errorf("build without the failure: got the exit class %d and %d builds, want 0 and one\nstandard error: %s", got.class, builds, got.stderr)
		}
		if got, want := points(s.noted(t)), "pre-build post-build finally"; got != want {
			t.Errorf("hook points of build: got %q, want %q", got, want)
		}
	})
	t.Run("published_version_with_no_cache", func(t *testing.T) {
		builds := 0
		got := s.run(invocation{args: []string{"deploy", "--no-cache"}, clock: true, build: localBuild(t, &builds)})
		if got.class != exit.Refused || codeOf(got.err) != "build.version_published" || builds != 0 {
			t.Errorf("deploy: got the exit class %d, the code %q and %d builds, want 4, %q and none\nstandard error: %s", got.class, codeOf(got.err), builds, exit.BuildVersionPublished, got.stderr)
		}
	})
	t.Run("command_build", func(t *testing.T) {
		builds := 0
		logFile := filepath.Join(s.home, "build-1.jsonl")
		got := s.run(invocation{args: []string{"build", "--version", "build-1", "--output", "json", "--quiet", "--log-file", logFile}, clock: true, build: localBuild(t, &builds)})
		t.Logf("build: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
		if got.class != exit.Success || builds != 1 {
			t.Fatalf("build: got the exit class %d and %d builds, want 0 and one\nstandard error: %s", got.class, builds, got.stderr)
		}
		for _, want := range []string{`"schema": "operation/v1"`, `"version": "build-1"`, `"reference": "` + registry.Address + `/shelf/app@sha256:`, `"built": true`, `"published": true`} {
			if !strings.Contains(got.stdout, want) {
				t.Errorf("document: got no %s in\n%s", want, got.stdout)
			}
		}
		// With --quiet the output of the build reaches the log file and
		// not the standard error, and so do the commands of the
		// publication, with no form of the password of the registry
		// (case CLI-035-1).
		tag := registry.Address + "/shelf/app:build-1"
		checkBuildLog(t, logFile, []string{
			"docker info ",
			"docker context show",
			"docker buildx imagetools inspect --format {{json .Manifest}} -- " + tag,
			"docker image tag -- sha256:",
			"docker image push -- " + tag,
			"docker buildx imagetools inspect --raw -- " + registry.Address + "/shelf/app@sha256:",
		}, registry.Password)
		if strings.Contains(got.stderr, "DONE") {
			t.Errorf("standard error with --quiet: got the output of the build, want none\n%s", got.stderr)
		}
		if files := filesHolding(t, registry.Password, s.home, s.runtime, s.temporary); len(files) > 0 {
			t.Errorf("files: got the password of the registry in %q, want it in no file", files)
		}
		again := s.run(invocation{args: []string{"build", "--version", "build-1"}, clock: true, build: localBuild(t, &builds)})
		if again.class != exit.Success || builds != 1 || !strings.Contains(again.stdout, "Built:       no") || !strings.Contains(again.stdout, "Published:   yes") {
			t.Errorf("build again: got the exit class %d and %d builds, want 0 and no further build\nstandard output: %s\nstandard error: %s", again.class, builds, again.stdout, again.stderr)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
	})
	t.Run("tag_written_during_the_build", func(t *testing.T) {
		// Another publisher writes the version tag with another image
		// after the lookup and before the push: nothing is pushed, and
		// the tag is never moved (IMG-025).
		other := func(ctx context.Context, request buildRequest) (string, error) {
			built := testserver.BuildLocal(ctx, t, request.Context, request.Dockerfile, request.Tag)
			registry.Push(ctx, t, testserver.RegistryImage(), "shelf/app", "conflict-1")
			return built, nil
		}
		got := s.run(invocation{args: []string{"build", "--version", "conflict-1"}, clock: true, build: other})
		if got.class != exit.Refused || codeOf(got.err) != "publish.tag_conflict" {
			t.Errorf("build: got the exit class %d and the code %q, want 4 and publish.tag_conflict\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
	})
	t.Run("credentials_that_the_registry_rejects", func(t *testing.T) {
		builds := 0
		got := s.run(invocation{args: []string{"deploy"}, clock: true, build: localBuild(t, &builds), env: map[string]string{"STARSHIFT_VERSION": "rejected-1", "SHELF_REGISTRY_PASSWORD": "wrong-password"}})
		if got.class != exit.Failed || codeOf(got.err) != "publish.failed" {
			t.Errorf("deploy: got the exit class %d and the code %q, want 1 and %q\nstandard error: %s", got.class, codeOf(got.err), exit.PublishFailed, got.stderr)
		}
		if notes := s.noted(t); !strings.HasSuffix(" "+points(notes), " on-failure finally") {
			t.Errorf("hook points: got %q, want on-failure and finally at the end", notes)
		}
		if left := s.leftovers(); len(left) != 0 {
			t.Errorf("after the run: got %q, want no runtime directory", left)
		}
	})
}
