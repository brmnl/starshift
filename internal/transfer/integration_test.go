//go:build integration

package transfer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/localdocker"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/testserver"
)

// freePort returns a port on 127.0.0.1 that was free a moment ago.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", Address+":0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("close the listener: %v", err)
	}
	return port
}

// machineDocker returns the docker program of the machine with the
// environment of the test process.
func machineDocker() *localdocker.Client {
	return localdocker.New(localdocker.NewEnvironment(os.Getenv), 0)
}

// settings returns the settings of a local registry of a test, with a
// runtime directory of the test.
func settings(t *testing.T) Settings {
	t.Helper()
	operation, err := lock.NewOperation()
	if err != nil {
		t.Fatalf("NewOperation: %v", err)
	}
	runtime := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(runtime, 0o700); err != nil {
		t.Fatalf("create the runtime directory: %v", err)
	}
	return Settings{Image: testserver.RegistryImage(), Port: freePort(t), Operation: operation, Runtime: runtime}
}

// The local registry refuses every request without the credential, holds
// the pushed image under its digest and its version tag, accepts no
// upload once it is sealed, and leaves no container, no tag and no file.
//
// Spec: IMG-033, IMG-026, IMG-037, SEC-021
func TestIntegrationLocalRegistry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	docker := machineDocker()
	s := settings(t)
	repository := "starshift-test-" + strings.ToLower(s.Operation[:12])
	imageID := testserver.LocalImage(ctx, t, repository, "built")

	registry, err := Start(ctx, docker, s)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := registry.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	if status := statusOf(ctx, t, registry, http.MethodGet, "/v2/", false); status != http.StatusUnauthorized {
		t.Errorf("request without the credential: got the status %d, want 401", status)
	}

	pushed, err := registry.Push(ctx, imageID, "app", "v1")
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if pushed.Digest != imageID && !strings.HasPrefix(pushed.Digest, "sha256:") {
		t.Errorf("Push: got the digest %q, want a digest", pushed.Digest)
	}
	if want := Registry(s.Port) + "/app@" + pushed.Digest; pushed.Reference != want {
		t.Errorf("Push: got the reference %q, want %q", pushed.Reference, want)
	}
	if _, err := docker.InspectImage(ctx, Registry(s.Port)+"/app:v1"); !errors.Is(err, localdocker.ErrNoSuchImage) {
		t.Errorf("tag of the push in the local image store: got the error %v, want %v", err, localdocker.ErrNoSuchImage)
	}
	if image, err := docker.InspectImage(ctx, imageID); err != nil || len(image.Tags) != 1 {
		t.Errorf("the built image: got %+v and the error %v, want it with its own tag", image, err)
	}
	// Before the seal an upload with the credential is accepted (202).
	if status := statusOf(ctx, t, registry, http.MethodPost, "/v2/probe/blobs/uploads/", true); status != http.StatusAccepted {
		t.Errorf("upload before the seal: got the status %d, want 202", status)
	}

	if err := registry.Seal(ctx); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	// F-607: the read-only mode refuses uploads, a manifest put and a
	// deletion with 405 and serves what was pushed.
	for _, request := range []struct {
		method, target string
		want           int
	}{
		{http.MethodPost, "/v2/app/blobs/uploads/", http.StatusMethodNotAllowed},
		{http.MethodPut, "/v2/app/manifests/v2", http.StatusMethodNotAllowed},
		{http.MethodDelete, "/v2/app/manifests/" + pushed.Digest, http.StatusMethodNotAllowed},
		{http.MethodHead, "/v2/app/manifests/" + pushed.Digest, http.StatusOK},
	} {
		if status := statusOf(ctx, t, registry, request.method, request.target, true); status != request.want {
			t.Errorf("%s %s in read-only mode: got the status %d, want %d", request.method, request.target, status, request.want)
		}
	}
	if status := statusOf(ctx, t, registry, http.MethodHead, "/v2/app/manifests/"+pushed.Digest, false); status != http.StatusUnauthorized {
		t.Errorf("read without the credential in read-only mode: got the status %d, want 401", status)
	}
	if _, err := registry.Push(ctx, imageID, "app", "v2"); err == nil {
		t.Errorf("Push after the seal: got no error, want one")
	}

	if err := registry.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if left := testserver.LocalContainers(ctx, t, Name(s.Operation)); len(left) > 0 {
		t.Errorf("containers after Close: got %q, want none", left)
	}
	entries, err := os.ReadDir(s.Runtime)
	if err != nil || len(entries) > 0 {
		t.Errorf("runtime directory after Close: got %d entries and the error %v, want none", len(entries), err)
	}
}

// statusOf sends one request to the registry and returns the status. It
// accepts the media types of indexes and manifests, as the product does:
// the registry answers 404 for an OCI manifest that a request does not
// accept, and an engine with the containerd image store pushes one.
func statusOf(ctx context.Context, t *testing.T, registry *LocalRegistry, method, target string, authorised bool) int {
	t.Helper()
	accept := map[string]string{"Accept": strings.Join([]string{mediaOCIIndex, mediaOCIManifest, mediaDockerList, mediaDockerImage}, ", ")}
	status, _, err := registry.request(ctx, method, target, authorised, accept)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	return status
}
