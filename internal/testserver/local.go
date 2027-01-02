//go:build integration

package testserver

import (
	"context"
	"net/netip"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// loadTimeout bounds the copy of an image of the machine into a test
// server and its push to a registry.
const loadTimeout = 5 * time.Minute

// loadScript loads an image from a file into the engine of a test server
// and pushes it under a reference. The first argument is the name of the
// image as the file holds it, the second the reference, and the third the
// file. The script writes what the push reports and removes the image and
// the file from the server again.
const loadScript = `set -eu
image=$1
reference=$2
file=$3
trap 'rm -f -- "$file"' EXIT
docker image load --quiet --input "$file" > /dev/null
docker image tag -- "$image" "$reference"
docker image push -- "$reference"
docker image rm -- "$reference" "$image" > /dev/null
`

// PublishLocal pushes an image that the machine of the test holds to the
// registry, as <Address>/<repository>:<tag>, and returns the digest of
// its manifest, "sha256:...". The image is saved to a file, copied into
// the first test server, loaded into its engine and pushed from there,
// and the engine holds nothing of it afterwards: nothing of the registry
// is published on the machine. A test that needs an image with a program
// of its own, such as the image of the ingress, builds it on the machine
// and publishes it with this method.
func (r *Registry) PublishLocal(ctx context.Context, t *testing.T, image, repository, tag string) string {
	t.Helper()
	reference := r.Address + "/" + repository + ":" + tag
	file := filepath.Join(t.TempDir(), "image.tar")
	if _, err := docker(ctx, loadTimeout, "image", "save", "--output", file, "--", image); err != nil {
		t.Fatalf("testserver: save the image %s: %v", image, err)
	}
	inside := "/tmp/" + r.name + "-image.tar"
	if _, err := docker(ctx, loadTimeout, "container", "cp", "--", file, r.publisher.name+":"+inside); err != nil {
		t.Fatalf("testserver: copy the image %s into the test server: %v", image, err)
	}
	output, _, err := runInput(ctx, loadTimeout, loadScript, "docker", "container", "exec", "--interactive", "--", r.publisher.name,
		"bash", "-s", "--", image, reference, inside)
	if err != nil {
		t.Fatalf("testserver: publish the image %s as %s: %v", image, reference, err)
	}
	found := regexp.MustCompile(`(?m)^.*: digest: (sha256:[0-9a-f]{64}) size: [0-9]+$`).FindStringSubmatch(output)
	if found == nil {
		t.Fatalf("testserver: publish the image %s: got the output %q of the push, want a line with the digest", reference, output)
	}
	return found[1]
}

// NetworkAddress returns the IPv4 address of the test server on its
// network, or its IPv6 address where the network has IPv6 only. A test reaches a port that a container of the server publishes
// at this address, from the machine on which the test server runs: the
// engine of the machine routes the address to the server, and nothing of
// it is published on the machine.
func (s *Server) NetworkAddress(ctx context.Context, t *testing.T) string {
	t.Helper()
	addresses := s.NetworkAddresses(ctx, t)
	for _, address := range addresses {
		if address.Is4() {
			return address.String()
		}
	}
	if len(addresses) == 0 {
		t.Fatalf("testserver: read the address of the test server: got none, want one")
	}
	return addresses[0].String()
}

// NetworkAddresses returns the addresses of the test server on its
// network: one IPv4 address, one IPv6 address, or both, as its Network
// states. They are reached as NetworkAddress says.
func (s *Server) NetworkAddresses(ctx context.Context, t *testing.T) []netip.Addr {
	t.Helper()
	output, err := docker(ctx, commandTimeout, "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{.GlobalIPv6Address}} {{end}}", "--", s.name)
	if err != nil {
		t.Fatalf("testserver: read the addresses of the test server: %v", err)
	}
	var addresses []netip.Addr
	for _, field := range strings.Fields(output) {
		// An address that the server does not have is an empty text, or a
		// text that is no address.
		if address, err := netip.ParseAddr(field); err == nil {
			addresses = append(addresses, address)
		}
	}
	return addresses
}
