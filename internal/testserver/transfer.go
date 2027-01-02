//go:build integration

package testserver

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// RegistryImage returns the reference of the pinned image of the
// registry, with its digest. The tests of the local registry use it as
// registry.transfer.image, and the images of LocalImage are built from
// it.
func RegistryImage() string {
	return registryImage
}

// ProvideRegistryImage pulls the pinned image of the registry when the
// machine does not hold it. The image stays on the machine.
func ProvideRegistryImage(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := provideImage(ctx, registryImage); err != nil {
		t.Fatalf("testserver: %v", err)
	}
}

// RegistryDockerfile returns a Dockerfile of an image that runs and
// needs no registry to be built: the pinned image of the registry, which
// the machine holds once ProvideRegistryImage has run, with a file that
// holds the text of marker, so that each test builds an image of its own.
// A container of the image runs the registry on its port 5000.
func RegistryDockerfile(marker string) string {
	return "FROM " + registryImage + "\nRUN echo " + marker + " > /marker\n"
}

// LocalImage builds an image of RegistryDockerfile on the machine for
// linux/amd64, under the name <repository>:<tag>, and returns its image
// ID as the local image store states it. The image and its name are
// removed when the test ends. What a killed test leaves is removed later
// only when the repository begins with "starshift-test-".
func LocalImage(ctx context.Context, t *testing.T, repository, tag string) string {
	t.Helper()
	ProvideRegistryImage(ctx, t)
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "Dockerfile"), []byte(RegistryDockerfile(strings.ToLower(rand.Text()))), 0o600); err != nil {
		t.Fatalf("testserver: write the Dockerfile: %v", err)
	}
	name := repository + ":" + tag
	removeWhenDone(ctx, t, "image", "rm", "--force", "--", name)
	if err := create(ctx, t, buildTimeout, "buildx build", "--builder", "default", "--load", "--pull=false",
		"--platform", "linux/amd64", "--provenance=false", "--tag", name, "--", directory); err != nil {
		t.Fatalf("testserver: build the image %s: %v", name, err)
	}
	id, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{.Id}}", "--", name)
	if err != nil {
		t.Fatalf("testserver: inspect the image %s: %v", name, err)
	}
	return strings.TrimSpace(id)
}

// BuildLocal builds an image on the machine from a build context and a
// Dockerfile, for linux/amd64 and under the name tag, with the default
// builder and without a pull, and returns its image ID as the local image
// store states it. The image and its name are removed when the test
// ends. A test of a deployment that builds uses it where the machine has
// no Buildx of the minimum version of starshift.
func BuildLocal(ctx context.Context, t *testing.T, contextDir, dockerfile, tag string) string {
	t.Helper()
	return BuildLocalTo(ctx, t, contextDir, dockerfile, tag, io.Discard)
}

// BuildLocalTo does what BuildLocal does and writes what the build
// printed, in the plain form of its progress, to out once the build has
// ended.
func BuildLocalTo(ctx context.Context, t *testing.T, contextDir, dockerfile, tag string, out io.Writer) string {
	t.Helper()
	ProvideRegistryImage(ctx, t)
	removeWhenDone(ctx, t, "image", "rm", "--force", "--", tag)
	_, printed, err := run(ctx, buildTimeout, "docker", "buildx", "build", "--builder", "default", "--load", "--pull=false", "--progress", "plain",
		"--platform", "linux/amd64", "--provenance=false", "--file", dockerfile, "--tag", tag, "--", contextDir)
	if err != nil {
		t.Fatalf("testserver: build the image %s: %v", tag, err)
	}
	if _, err := io.WriteString(out, printed); err != nil {
		t.Fatalf("testserver: write the output of the build of %s: %v", tag, err)
	}
	id, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{.Id}}", "--", tag)
	if err != nil {
		t.Fatalf("testserver: inspect the image %s: %v", tag, err)
	}
	return strings.TrimSpace(id)
}

// LocalContainers returns the names of the containers of the machine,
// running or not, whose name begins with prefix. A test checks with it
// that nothing of it is left.
func LocalContainers(ctx context.Context, t *testing.T, prefix string) []string {
	t.Helper()
	output, err := docker(ctx, commandTimeout, "container", "ls", "--all", "--format", "{{.Names}}")
	if err != nil {
		t.Fatalf("testserver: list the containers of the machine: %v", err)
	}
	var names []string
	for line := range strings.Lines(output) {
		if name := strings.TrimSpace(line); strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	return names
}
