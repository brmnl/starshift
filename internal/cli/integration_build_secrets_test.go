//go:build integration

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/testserver"
)

// The command build hands a build secret to Buildx in its environment,
// and a step of the Dockerfile reads it through RUN --mount=type=secret.
// The first image checks the value by its digest and keeps nothing of it:
// neither its history, nor its configuration, nor the bytes of a layer
// hold the value, and a build with another value fails at that step. The
// second image copies the value into a file, which then holds it. The
// value that the second step prints is replaced in the standard error,
// and no value is in the JSON document, in the local log file of the
// operation or in another file of the operator machine (cases IMG-014-1,
// IMG-014-2, SCT-028). The log file holds the output of the build, also
// with --quiet, with the printed value replaced and no form of it that
// the filter recognises (case CLI-035-1).
//
// The build runs through the frame hook build, which starts the build of
// internal/localdocker as the command does: the machine of the tests may
// hold a Buildx that is older than the minimum of IMG-046, which the
// command checks before it builds.
//
// Spec: CLI-035, IMG-014, SCT-028, SCT-030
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
	marker := strings.ToLower(rand.Text())
	s := newSite(t, map[string]string{"starshift.yaml": configuration, "Dockerfile": checking(marker)}, nil)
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
		logFile := filepath.Join(s.home, "checked-1.jsonl")
		got := s.run(invocation{args: []string{"build", "--output", "json", "--quiet", "--log-file", logFile}, env: map[string]string{"STARSHIFT_VERSION": "checked-1"}, clock: true, build: build}) //nolint:contextcheck // An invocation has a context of its own.
		t.Logf("build: exit class %d\nstandard output:\n%s\nstandard error:\n%s", got.class, got.stdout, got.stderr)
		if got.class != exit.Success {
			t.Fatalf("build: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		clean(t, got)
		checkBuildLog(t, logFile, []string{"docker info "}, value)
		history := dockerOutput(ctx, t, "image", "history", "--no-trunc", "--format", "{{.CreatedBy}}", "--", repository+":checked-1")
		inspected := dockerOutput(ctx, t, "image", "inspect", "--", repository+":checked-1")
		if strings.Contains(history, value) || strings.Contains(inspected, value) {
			t.Errorf("image: got the value in its history or configuration, want it in neither\nhistory: %s", history)
		}
		if !strings.Contains(history, "/run/secrets/token") {
			t.Errorf("history: got %q, want the step that reads the secret", history)
		}
		// The bytes of every layer, decompressed, hold the file that the
		// step wrote and not the value that it read.
		held := layersHolding(ctx, t, repository+":checked-1", value, marker+"\n")
		if held[value] || !held[marker+"\n"] {
			t.Errorf("layers of the image: got the value %t and the file /marker %t, want only the file", held[value], held[marker+"\n"])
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
		logFile := filepath.Join(s.home, "copied-1.jsonl")
		got := s.run(invocation{args: []string{"build", "--log-file", logFile}, env: map[string]string{"STARSHIFT_VERSION": "copied-1"}, clock: true, build: build}) //nolint:contextcheck // An invocation has a context of its own.
		if got.class != exit.Success {
			t.Fatalf("build: got the exit class %d and the code %q, want 0\nstandard error: %s", got.class, codeOf(got.err), got.stderr)
		}
		clean(t, got)
		if !strings.Contains(got.stderr, "[redacted]") {
			t.Errorf("output of the build: got\n%s\nwant the printed value replaced", got.stderr)
		}
		// The operation log of the build does not carry the printed value
		// (SCT-028): the local log file of the invocation exists, and it
		// holds the value in no form that the filter knows.
		logs := logFilesOf(t, s.home, "build")
		if len(logs) == 0 {
			t.Errorf("local log files of build: got none below %s, want the file of each invocation", s.home)
		}
		for _, file := range logs {
			content, err := os.ReadFile(file) //nolint:gosec // A file of a folder of the test.
			if err != nil {
				t.Fatalf("read the log file: got error %v, want none", err)
			}
			for _, form := range []string{value, base64.StdEncoding.EncodeToString([]byte(value))} {
				if strings.Contains(string(content), form) {
					t.Errorf("log file %s: got the value of the build secret, want none", file)
				}
			}
		}
		// The log holds the line that printed the value, with the value
		// replaced, and no form of it that the filter recognises.
		checkBuildLog(t, logFile, []string{"docker info "}, value)
		if steps := stepOf(readLog(t, logFile), output.StepBuildImage); !slices.ContainsFunc(steps, func(step string) bool {
			return strings.HasPrefix(step, "step.output ") && strings.Contains(step, "[redacted]")
		}) {
			t.Errorf("output of the build in the operation log: got %q, want the printed value replaced", steps)
		}
		held := dockerOutput(ctx, t, "container", "run", "--rm", "--pull", "never", "--entrypoint", "cat", "--", repository+":copied-1", "/app/.npmrc")
		if held != value {
			t.Errorf("file /app/.npmrc of the image: got %d bytes, want the value of the build secret", len(held))
		}
		// The search of the layers finds the value where a layer holds it.
		if !layersHolding(ctx, t, repository+":copied-1", value)[value] {
			t.Errorf("layers of the image: got no layer with the value, want the layer of /app/.npmrc")
		}
	})
}

// layersHolding saves the image with the docker program of the machine
// and reports, for each text, whether the bytes of a file of the saved
// image hold it: the configuration, the manifests and every layer, a
// layer compressed with gzip after it was decompressed.
func layersHolding(ctx context.Context, t *testing.T, reference string, texts ...string) map[string]bool {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "image.tar")
	dockerOutput(ctx, t, "image", "save", "--output", archive, "--", reference)
	file, err := os.Open(archive) //nolint:gosec // A file of a folder of the test.
	if err != nil {
		t.Fatalf("open the saved image: got error %v, want none", err)
	}
	defer func() { _ = file.Close() }()
	held := map[string]bool{}
	files := tar.NewReader(file)
	for {
		header, err := files.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read the saved image: got error %v, want none", err)
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		content, err := io.ReadAll(files)
		if err != nil {
			t.Fatalf("read %s of the saved image: got error %v, want none", header.Name, err)
		}
		switch {
		case bytes.HasPrefix(content, []byte{0x1f, 0x8b}):
			unpacked, err := gzip.NewReader(bytes.NewReader(content))
			if err != nil {
				t.Fatalf("decompress %s of the saved image: got error %v, want none", header.Name, err)
			}
			if content, err = io.ReadAll(unpacked); err != nil {
				t.Fatalf("decompress %s of the saved image: got error %v, want none", header.Name, err)
			}
		case bytes.HasPrefix(content, []byte{0x28, 0xb5, 0x2f, 0xfd}):
			t.Fatalf("file %s of the saved image: got a layer compressed with zstd, which the test cannot read", header.Name)
		}
		for _, text := range texts {
			if bytes.Contains(content, []byte(text)) {
				held[text] = true
			}
		}
	}
	return held
}

// logFilesOf returns the local log files below a home directory that an
// invocation of the command wrote.
func logFilesOf(t *testing.T, home, command string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		if strings.HasSuffix(path, ".jsonl") && strings.Contains(filepath.Base(path), "-"+command+"-") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("search %s: got error %v, want none", home, err)
	}
	return found
}
