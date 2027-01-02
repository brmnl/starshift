//go:build integration

package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/testserver"
)

// The command build hands a build secret to Buildx in its environment,
// and a step of the Dockerfile reads it through RUN --mount=type=secret.
// The first image checks the value by its digest and keeps nothing of it:
// neither its history nor its configuration holds the value, and a build
// with another value fails at that step. The second image copies the
// value into a file, which then holds it. The value that the second step
// prints is replaced in the standard error, and no value is in the JSON
// document or in a file of the operator machine (cases IMG-014-1,
// IMG-014-2).
//
// The build runs through the frame hook build, which starts the build of
// internal/localdocker as the command does: the machine of the tests may
// hold a Buildx that is older than the minimum of IMG-046, which the
// command checks before it builds.
//
// Spec: IMG-014, SCT-028, SCT-030
func TestIntegrationBuildSecrets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	testserver.ProvideRegistryImage(ctx, t)
	client := localdocker.New(localdocker.NewEnvironment(os.Getenv), 0)
	info, err := client.Info(ctx)
	if err != nil || !info.Engine.Answers {
		t.Fatalf("docker info: got %+v and error %v, want an engine that answers", info.Engine, err)
	}
	value := "build-secret-" + strings.ToLower(rand.Text())
	sum := sha256.Sum256([]byte(value))
	repository := "starshift-test-" + strings.ToLower(rand.Text()[:12]) + "/app"
	configuration := "version: 1\nproject: shelf\nimage: " + repository + "\n" +
		"build: {source: working_tree, platforms: [linux/amd64], secrets: [token]}\n" +
		"registry: {transfer: {image: \"" + testserver.RegistryImage() + "\"}}\n" +
		"servers:\n  web1: {host: 192.0.2.11, user: deploy}\n" +
		"secrets:\n  token: {environment: SHELF_TOKEN}\n" +
		"services:\n  web: {command: [registry, serve, /etc/distribution/config.yml]}\n"
	checking := func(marker string) string {
		return "FROM " + testserver.RegistryImage() + "\n" +
			"RUN --mount=type=secret,id=token,required=true echo \"" + hex.EncodeToString(sum[:]) + "  /run/secrets/token\" | sha256sum -c - && echo " + marker + " >/marker\n"
	}
	s := newSite(t, map[string]string{"starshift.yaml": configuration, "Dockerfile": checking(strings.ToLower(rand.Text()))}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["SHELF_TOKEN"] = value
	build := func(ctx context.Context, request buildRequest) (string, error) {
		return client.Build(ctx, request, info.Engine.Store)
	}
	removeImage := func(tag string) {
		t.Cleanup(func() { _, _ = dockerList(context.WithoutCancel(ctx), "image", "rm", "--force", "--", tag) })
	}
	clean := func(t *testing.T, got result) {
		t.Helper()
		if strings.Contains(got.stdout, value) || strings.Contains(got.stderr, value) {
			t.Errorf("output: got the value of the build secret, want none\nstandard output: %s\nstandard error: %s", got.stdout, got.stderr)
		}
		if files := filesHolding(t, value, s.home, s.runtime, s.temporary, s.project); len(files) > 0 {
			t.Errorf("files: got the value of the build secret in %q, want it in no file", files)
		}
	}

	t.Run("read_and_kept_nowhere", func(t *testing.T) {
		removeImage(repository + ":checked-1")
		got := s.run(invocation{args: []string{"build", "--output", "json"}, env: map[string]string{"STARSHIFT_VERSION": "checked-1"}, clock: true, build: build}) //nolint:contextcheck // An invocation has a context of its own.
		t.Logf("build: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
		if got.class != exit.Success {
			t.Fatalf("build: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		clean(t, got)
		history := dockerOutput(ctx, t, "image", "history", "--no-trunc", "--format", "{{.CreatedBy}}", "--", repository+":checked-1")
		inspected := dockerOutput(ctx, t, "image", "inspect", "--", repository+":checked-1")
		if strings.Contains(history, value) || strings.Contains(inspected, value) {
			t.Errorf("image: got the value in its history or configuration, want it in neither\nhistory: %s", history)
		}
		if !strings.Contains(history, "/run/secrets/token") {
			t.Errorf("history: got %q, want the step that reads the secret", history)
		}
	})

	t.Run("another_value", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(s.project, "Dockerfile"), []byte(checking(strings.ToLower(rand.Text()))), 0o600); err != nil {
			t.Fatalf("write the Dockerfile: %v", err)
		}
		removeImage(repository + ":checked-2")
		got := s.run(invocation{args: []string{"build"}, env: map[string]string{"STARSHIFT_VERSION": "checked-2", "SHELF_TOKEN": "another-value-of-the-token"}, clock: true, build: build})
		if got.class != exit.Failed || codeOf(got.err) != string(exit.BuildFailed) {
			t.Errorf("build: got the exit class %d and the code %q, want 1 and build.failed: the step reads the secret\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
	})

	t.Run("copied_into_the_image", func(t *testing.T) {
		copying := "FROM " + testserver.RegistryImage() + "\n" +
			"RUN --mount=type=secret,id=token,required=true mkdir -p /app && cp /run/secrets/token /app/.npmrc && cat /run/secrets/token && echo && echo " + strings.ToLower(rand.Text()) + " >/marker\n"
		if err := os.WriteFile(filepath.Join(s.project, "Dockerfile"), []byte(copying), 0o600); err != nil {
			t.Fatalf("write the Dockerfile: %v", err)
		}
		removeImage(repository + ":copied-1")
		got := s.run(invocation{args: []string{"build"}, env: map[string]string{"STARSHIFT_VERSION": "copied-1"}, clock: true, build: build}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Success {
			t.Fatalf("build: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		clean(t, got)
		if !strings.Contains(got.stderr, "[redacted]") {
			t.Errorf("output of the build: got\n%s\nwant the printed value replaced", got.stderr)
		}
		held := dockerOutput(ctx, t, "container", "run", "--rm", "--pull", "never", "--entrypoint", "cat", "--", repository+":copied-1", "/app/.npmrc")
		if held != value {
			t.Errorf("file /app/.npmrc of the image: got %d bytes, want the value of the build secret", len(held))
		}
	})
}
