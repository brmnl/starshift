//go:build integration

package testserver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// registryImage is the official image of the registry, at a version of the
// line 3 and as the index for all platforms. To raise it, take the version
// from the annotation "org.opencontainers.image.version" and the digest
// from the first line "Digest" of "docker buildx imagetools inspect
// registry:3".
const registryImage = "registry:3.1.5@sha256:b16f50434f3fc0f545c4b340b166b0d80f229c027859729bff1407396d006586"

const (
	// registryPort is the port on which a registry listens, on its
	// networks only: no port of it is published on the machine.
	registryPort = "5000"
	// registryData is the directory in which the registry keeps the images.
	// A file system in memory lies there, so that the registry leaves no
	// volume.
	registryData = "/var/lib/registry"
	// registryKeys is the directory of the registry container that holds
	// its certificate and its key, under the names below.
	registryKeys    = "/tls"
	keysDir         = "tls"
	certificateName = "registry.crt"
	keyName         = "registry.key"
	authorityName   = "ca.crt"
	// trustDir is the directory in which Docker Engine looks for the
	// certificate authorities of a registry, in a directory with the
	// address of the registry as its name (F-957).
	trustDir = "/etc/docker/certs.d"

	// certificateLife is the time for which the certificates of a registry
	// are valid, and certificateSkew the time before their generation from
	// which they are valid, for a clock that differs.
	certificateLife = 24 * time.Hour
	certificateSkew = time.Hour
)

// reachScript opens a connection to the host of its first argument on the
// port of its second argument and ends with the status zero when the host
// accepted it. It runs in a test server, with the name resolution of the
// engine of that server.
const reachScript = `exec 3<>"/dev/tcp/$1/$2"
`

// publishScript makes an image in the engine of a test server and pushes
// it. The first argument is the reference of the image, and every further
// argument is one Dockerfile instruction that is applied to it. The image
// is made from five programs of the server and the libraries that they
// load, so no registry is contacted but the one of the reference. The
// script writes what the push reports and removes the image from the
// engine again.
const publishScript = `set -eu
reference=$1
shift
directory=$(mktemp -d)
trap 'rm -r -- "$directory"' EXIT
libraries=$(for program in sleep sh cat env true; do ldd "/usr/bin/$program"; done | grep -o '/[^ ]*' | sort -u | sed 's|^/||')
tar -c -h -C / -f "$directory/files.tar" usr/bin/sleep usr/bin/sh usr/bin/cat usr/bin/env usr/bin/true $libraries
changes=()
for change in "$@"; do
  changes+=(--change "$change")
done
docker image import "${changes[@]}" -- "$directory/files.tar" "$reference" > /dev/null
docker image push -- "$reference"
docker image rm -- "$reference" > /dev/null
`

// Registry is a registry of a test: the official registry image as a
// container on the network of one or more test servers.
//
// The registry answers with TLS only, as every registry of a configuration
// does (IMG-004). StartRegistry generates a certificate authority and a
// certificate for the name of the registry, and each attached test server
// holds the certificate of the authority where its engine looks for it:
// the engine verifies the registry and does not list it as insecure.
type Registry struct {
	// Address is the registry address by which the engine of every
	// attached test server reaches it: <name>:<port>.
	Address string

	// name is the name of the container of the registry, which is its name
	// on the networks of the test servers as well.
	name string
	// publisher is the test server whose engine makes and pushes the images
	// of Publish.
	publisher *Server
}

// Name returns the name of the container of the registry, by which a test
// finds out that it is not left when the test has ended. The registry has
// no image, no network and no volume of its own.
func (r *Registry) Name() string {
	return r.name
}

// StartRegistry starts a registry that the engines of the given test
// servers reach and trust, and removes it and everything it created when
// the test ends, also when the test fails. The image of the registry is
// pulled when the machine does not hold it, and it stays there.
//
// The test is the one that started the test servers, or a subtest of it:
// the registry is then removed before the networks of the servers are. A
// failure ends the test, so StartRegistry is called from the goroutine of
// the test.
func StartRegistry(ctx context.Context, t *testing.T, servers ...*Server) *Registry {
	t.Helper()
	if len(servers) == 0 {
		t.Fatalf("testserver: a registry needs at least one test server")
	}
	name, err := newName()
	if err != nil {
		t.Fatalf("testserver: %v", err)
	}
	registry := &Registry{Address: name + ":" + registryPort, name: name, publisher: servers[0]}
	files := t.TempDir()
	if err := writeCertificates(files, name); err != nil {
		t.Fatalf("testserver: generate the certificates of the registry: %v", err)
	}
	if err := provideImage(ctx, registryImage); err != nil {
		t.Fatalf("testserver: %v", err)
	}

	// A start that fails can leave a container behind, so the removal is
	// registered first. With --force it succeeds when no container exists.
	removeWhenDone(ctx, t, "container", "rm", "--force", "--volumes", "--", name)
	if _, err := docker(ctx, commandTimeout, "container", "create",
		"--name", name,
		"--hostname", name,
		"--pull", "never",
		// The name of the registry on the network of the first test server.
		// The engine of a test server resolves it through the name
		// resolution of the Docker Engine of the machine, which the test
		// server uses as every container of a network does (F-958).
		"--network", servers[0].name,
		"--network-alias", name,
		"--mount", "type=tmpfs,dst="+registryData,
		"--env", "REGISTRY_HTTP_ADDR=:"+registryPort,
		"--env", "REGISTRY_HTTP_TLS_CERTIFICATE="+registryKeys+"/"+certificateName,
		"--env", "REGISTRY_HTTP_TLS_KEY="+registryKeys+"/"+keyName,
		"--", registryImage,
	); err != nil {
		t.Fatalf("testserver: create the container of the registry: %v", err)
	}
	// The certificate and the key are copied into the container before its
	// start. A copy works with every Docker Engine that the docker program
	// of the machine reaches, also with one that does not see the
	// temporary directory of the test, as a bind mount would require.
	if _, err := docker(ctx, commandTimeout, "container", "cp", "--", filepath.Join(files, keysDir), name+":"+registryKeys); err != nil {
		t.Fatalf("testserver: copy the certificate into the container of the registry: %v", err)
	}
	if _, err := docker(ctx, commandTimeout, "container", "start", "--", name); err != nil {
		t.Fatalf("testserver: start the container of the registry: %v", err)
	}
	for _, server := range servers[1:] {
		if _, err := docker(ctx, commandTimeout, "network", "connect", "--alias", name, "--", server.name, name); err != nil {
			t.Fatalf("testserver: attach the registry to the network of the test server %s: %v", server.name, err)
		}
	}
	for _, server := range servers {
		registry.trust(ctx, t, server, filepath.Join(files, authorityName))
	}
	for _, server := range servers {
		if err := registry.await(ctx, server); err != nil {
			t.Fatalf("testserver: %v\nlog of the registry:\n%s", err, containerLog(ctx, name))
		}
	}
	t.Logf("testserver: the registry %s answers", registry.Address)
	return registry
}

// trust installs the certificate of the authority of the registry in a
// test server, in the directory that the engine reads when it contacts the
// registry (F-957): no restart and no setting of the daemon is needed. The
// directory is removed when the test ends, where the test server still
// exists then.
func (r *Registry) trust(ctx context.Context, t *testing.T, server *Server, authorityFile string) {
	t.Helper()
	directory := trustDir + "/" + r.Address
	if _, err := docker(ctx, commandTimeout, "container", "exec", "--", server.name,
		"install", "--directory", "--mode", "0755", "--", directory,
	); err != nil {
		t.Fatalf("testserver: create the directory of the certificate authority in the test server %s: %v", server.name, err)
	}
	// The context of a test is cancelled before its clean-up runs.
	detached := context.WithoutCancel(ctx)
	t.Cleanup(func() {
		_, err := docker(detached, removeTimeout, "container", "exec", "--", server.name, "rm", "--recursive", "--", directory)
		if err == nil {
			return
		}
		// A test server that was removed before holds no directory.
		if _, missing := docker(detached, removeTimeout, "container", "inspect", "--format", "{{.Id}}", "--", server.name); missing == nil {
			t.Errorf("testserver: remove the directory of the certificate authority: %v", err)
		}
	})
	if _, err := docker(ctx, commandTimeout, "container", "cp", "--", authorityFile, server.name+":"+directory+"/"+authorityName); err != nil {
		t.Fatalf("testserver: copy the certificate of the authority into the test server %s: %v", server.name, err)
	}
}

// await waits until the registry accepts a connection from a test server,
// by the name and the port of its address.
func (r *Registry) await(ctx context.Context, server *Server) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	for {
		_, _, err := runInput(ctx, commandTimeout, reachScript, "docker", "container", "exec", "--interactive", "--", server.name,
			"bash", "-s", "--", r.name, registryPort)
		if err == nil {
			return nil
		}
		if !sleep(ctx, pollInterval) {
			return fmt.Errorf("the registry %s did not answer the test server %s within %s: %w", r.Address, server.name, readyTimeout, err)
		}
	}
}

// Publish makes a small image in the engine of the first test server, from
// programs of that server and the libraries they load, with the given
// Dockerfile instructions applied, as "docker import --change" applies
// them. It pushes the image to the registry as <Address>/<repository>:<tag>,
// removes it from the engine of the test server again, and returns the
// digest of its manifest, "sha256:...": the digest that
// <Address>/<repository>@<digest> names. Calls with different instructions
// give images with different digests.
//
// The image holds /usr/bin/sleep, /usr/bin/sh, /usr/bin/cat, /usr/bin/env
// and /usr/bin/true, and states no command. The reference and the
// instructions reach the script of the fixture as its arguments.
func (r *Registry) Publish(ctx context.Context, t *testing.T, repository, tag string, changes ...string) string {
	t.Helper()
	reference := r.Address + "/" + repository + ":" + tag
	arguments := append([]string{"container", "exec", "--interactive", "--", r.publisher.name, "bash", "-s", "--", reference}, changes...)
	output, _, err := runInput(ctx, programTimeout, publishScript, "docker", arguments...)
	if err != nil {
		t.Fatalf("testserver: publish the image %s: %v", reference, err)
	}
	// The push ends with a line of the form "<tag>: digest: sha256:<digest>
	// size: <size>", which states the digest of the manifest as the
	// registry holds it.
	found := regexp.MustCompile(`(?m)^.*: digest: (sha256:[0-9a-f]{64}) size: [0-9]+$`).FindStringSubmatch(output)
	if found == nil {
		t.Fatalf("testserver: publish the image %s: got the output %q of the push, want a line with the digest", reference, output)
	}
	return found[1]
}

// PublishIndex makes an image index in the registry, as
// <Address>/<repository>:<tag>, from images that Publish pushed to the same
// repository under the given tags, and returns the digest of the index,
// "sha256:...". The index names each image with its platform, as the index
// of an image for several platforms does. The docker program of the first
// test server writes the index to the registry; the engine of the server
// holds nothing of it.
func (r *Registry) PublishIndex(ctx context.Context, t *testing.T, repository, tag string, members ...string) string {
	t.Helper()
	reference := r.Address + "/" + repository + ":" + tag
	create := []string{"container", "exec", "--", r.publisher.name, "docker", "manifest", "create", "--", reference}
	for _, member := range members {
		create = append(create, r.Address+"/"+repository+":"+member)
	}
	if _, err := docker(ctx, programTimeout, create...); err != nil {
		t.Fatalf("testserver: form the image index %s: %v", reference, err)
	}
	// With --purge the docker program keeps no copy of the index in the
	// test server. It writes the digest of the index that it pushed.
	output, err := docker(ctx, programTimeout, "container", "exec", "--", r.publisher.name, "docker", "manifest", "push", "--purge", "--", reference)
	if err != nil {
		t.Fatalf("testserver: publish the image index %s: %v", reference, err)
	}
	found := regexp.MustCompile(`(?m)^sha256:[0-9a-f]{64}$`).FindString(output)
	if found == "" {
		t.Fatalf("testserver: publish the image index %s: got the output %q of the push, want the digest", reference, output)
	}
	return found
}

// provideImage pulls an image to the machine unless the machine holds it.
func provideImage(ctx context.Context, image string) error {
	if _, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{.Id}}", "--", image); err == nil {
		return nil
	}
	if _, err := docker(ctx, buildTimeout, "image", "pull", "--quiet", "--", image); err != nil {
		return fmt.Errorf("pull the image %s: %w", image, err)
	}
	return nil
}

// writeCertificates generates a certificate authority and a certificate
// for a server of the given name, and writes them to the directory: the
// certificate of the authority, and in a directory of their own the
// certificate and the key of the server. The key of the authority is not
// kept.
func writeCertificates(directory, name string) error {
	now := time.Now()
	authorityKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	authority := &x509.Certificate{
		Subject:               pkix.Name{CommonName: name + " certificate authority"},
		NotBefore:             now.Add(-certificateSkew),
		NotAfter:              now.Add(certificateLife),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	if authority.SerialNumber, err = serialNumber(); err != nil {
		return err
	}
	authorityBytes, err := x509.CreateCertificate(rand.Reader, authority, authority, &authorityKey.PublicKey, authorityKey)
	if err != nil {
		return err
	}
	serverKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	server := &x509.Certificate{
		Subject:     pkix.Name{CommonName: name},
		DNSNames:    []string{name},
		NotBefore:   now.Add(-certificateSkew),
		NotAfter:    now.Add(certificateLife),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if server.SerialNumber, err = serialNumber(); err != nil {
		return err
	}
	serverBytes, err := x509.CreateCertificate(rand.Reader, server, authority, &serverKey.PublicKey, authorityKey)
	if err != nil {
		return err
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(serverKey)
	if err != nil {
		return err
	}

	// The registry runs as the administrator of its container, who reads
	// the key whatever its owner and its mode are after the copy.
	keys := filepath.Join(directory, keysDir)
	if err := os.Mkdir(keys, 0o700); err != nil {
		return err
	}
	files := []struct {
		path  string
		kind  string
		bytes []byte
	}{
		{filepath.Join(directory, authorityName), "CERTIFICATE", authorityBytes},
		{filepath.Join(keys, certificateName), "CERTIFICATE", serverBytes},
		{filepath.Join(keys, keyName), "PRIVATE KEY", keyBytes},
	}
	for _, file := range files {
		content := pem.EncodeToMemory(&pem.Block{Type: file.kind, Bytes: file.bytes})
		if err := os.WriteFile(file.path, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// serialNumber returns a random serial number for a certificate.
func serialNumber() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
}
