//go:build hostsuite

package hostsuite

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

// The registry of the suite is a container of the engine that "server
// setup" installed. It answers with TLS on the loopback address of the
// server alone, under a name that only /etc/hosts of the server knows.
const (
	registryName    = "registry.starshift.test"
	registryAddress = registryName + ":5000"
	// registryContainer is the name of its container.
	registryContainer = "host-suite-registry"
)

// The images that .github/host-suite/build.sh saved in images.tar.
const (
	localIngress = "host-suite/ingress:local"
	localAppOne  = "host-suite/app:v1"
	localAppTwo  = "host-suite/app:v2"
)

// startRegistryScript starts the registry. Its arguments are the image,
// the name of the container, the host name, the certificate and the key.
// The engine finds the certificate where it looks for the authority of a
// registry (F-957), so no setting of the daemon is changed.
const startRegistryScript = `set -eu
image=$1 container=$2 host=$3 certificate=$4 key=$5
directory=/root/$container
install -d -m 0700 -- "$directory"
printf %s "$certificate" > "$directory/registry.crt"
printf %s "$key" > "$directory/registry.key"
install -D -m 0644 -- "$directory/registry.crt" "/etc/docker/certs.d/$host:5000/ca.crt"
printf '127.0.0.1 %s\n' "$host" >> /etc/hosts
docker image pull --quiet -- "$image"
docker container run --detach --name "$container" --restart always --publish 127.0.0.1:5000:5000 \
  --mount "type=bind,src=$directory,dst=/tls,readonly" --mount type=tmpfs,dst=/var/lib/registry \
  --env REGISTRY_HTTP_TLS_CERTIFICATE=/tls/registry.crt --env REGISTRY_HTTP_TLS_KEY=/tls/registry.key -- "$image"
for _ in $(seq 60); do
  if curl --silent --fail --cacert "$directory/registry.crt" --output /dev/null "https://$host:5000/v2/"; then exit 0; fi
  sleep 1
done
docker container logs -- "$container" >&2
exit 1
`

// publishScript pushes a local image under another reference and removes
// both names from the engine, so that a deployment pulls it. The engine
// keeps an image that a container uses.
const publishScript = `set -eu
docker image tag -- "$1" "$2"
docker image push -- "$2"
if [[ -z $(docker container ls --all --quiet --filter "ancestor=$1") ]]; then
  docker image rm -- "$2" "$1" > /dev/null
fi
`

// startRegistry starts the registry on the server.
func (s *server) startRegistry(ctx context.Context, t *testing.T) {
	t.Helper()
	certificate, key := certificateFor(t, registryName)
	stdout, stderr, err := s.try(ctx, loadTimeout, "bash", "-c", startRegistryScript, "bash", testserver.RegistryImage(), registryContainer, registryName, certificate, key)
	if err != nil {
		t.Fatalf("start the registry on the server: %v\n%s%s", err, stdout, stderr)
	}
}

// publishApplication loads the images of the suite into the engine and
// publishes both versions of the application. The registry keeps its
// content in memory, so a restart of its container empties it.
func (s *server) publishApplication(ctx context.Context, t *testing.T) {
	t.Helper()
	s.loadArchive(ctx, t)
	s.publish(ctx, t, localAppOne, "shop/app", "v1")
	s.publish(ctx, t, localAppTwo, "shop/app", "v2")
}

// loadArchive loads the images of the suite into the engine.
func (s *server) loadArchive(ctx context.Context, t *testing.T) {
	t.Helper()
	images, err := os.Open(filepath.Join(s.dir, "images.tar"))
	if err != nil {
		t.Fatalf("images of the suite: %v", err)
	}
	defer func() { _ = images.Close() }()
	if stdout, stderr, err := s.run(ctx, loadTimeout, loadImages, images); err != nil {
		t.Fatalf("load the images of the suite: %v\n%s%s", err, stdout, stderr)
	}
}

// publish pushes one of the loaded images to the registry and returns its
// reference with the digest of its manifest.
func (s *server) publish(ctx context.Context, t *testing.T, image, repository, tag string) string {
	t.Helper()
	output := s.script(ctx, t, publishScript, image, registryAddress+"/"+repository+":"+tag)
	found := regexp.MustCompile(`(?m)^.*: digest: (sha256:[0-9a-f]{64}) size: [0-9]+$`).FindStringSubmatch(output)
	if found == nil {
		t.Fatalf("push of %s: got %q, want a line with the digest", image, output)
	}
	return registryAddress + "/" + repository + "@" + found[1]
}

// certificateFor returns a certificate for a host name, signed by its own
// key, and that key, both as PEM text.
func certificateFor(t *testing.T, host string) (certificate, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key of the registry: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &private.PublicKey, private)
	if err != nil {
		t.Fatalf("certificate of the registry: %v", err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatalf("key of the registry: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded}))
}
