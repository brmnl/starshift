//go:build integration

package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// envIngressImage names the image of the ingress on the machine of the
// test, as "make ingress-image" builds it. Without the variable the
// integration test of the ingress is skipped: the essential integration
// run builds no image of the ingress. "make integration-ingress" builds
// the image and sets the variable.
const envIngressImage = "STARSHIFT_INGRESS_IMAGE"

// officialCaddy is the official image of the Caddy version of the
// ingress image: an image of Caddy without the switch module.
const officialCaddy = "caddy:2.11.9"

// The host names of the two applications of the test, and the header
// with which an application names the version of its release.
const (
	webHost       = "shop.test"
	streamHost    = "stream.shop.test"
	releaseHeader = "X-Switchtest-Release"
)

// webProject is the fixture of the integration test of the ingress: two
// test servers, a registry with the image of the ingress under the tag of
// its line, and two versions of an application that answers HTTP
// requests and holds event streams open.
type webProject struct {
	registry *testserver.Registry
	servers  []*testserver.Server
	known    string
	// addresses holds the address of each server at which the ports that
	// its ingress publishes are reached from the machine of the test.
	addresses []string
	// ingressDigest is the digest of the image of the ingress, and
	// plainDigest that of the official image of Caddy.
	ingressDigest string
	plainDigest   string
	// app is the folder from which the images of the application are built.
	app string
	// built names the images that the fixture built on the machine.
	built []string
}

// hostDocker runs the docker program of the machine of the test. A test
// fixture is the one place outside internal/localdocker that starts it.
func hostDocker(ctx context.Context, t *testing.T, limit time.Duration, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // The arguments are constants, names that the test generates and paths of its temporary directories.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "DOCKER_HOST=" + os.Getenv("DOCKER_HOST")}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args[:min(len(args), 3)], " "), err, output)
	}
}

// hostBuild builds an image on the machine of the test. What a killed test
// leaves of it is removed by a later one.
func hostBuild(ctx context.Context, t *testing.T, limit time.Duration, args ...string) {
	t.Helper()
	if _, err := testserver.Create(ctx, t, limit, "build", args...); err != nil {
		t.Fatal(err)
	}
}

// startWebShop starts the fixture. image is the image of the ingress on
// the machine.
func startWebShop(ctx context.Context, t *testing.T, image string) *webProject {
	t.Helper()
	project := &webProject{}
	// Registered first, and so run last: nothing of the fixture is left.
	t.Cleanup(func() { //nolint:contextcheck // The check runs when the test has ended, with a time limit of its own.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for _, name := range project.built {
			if _, err := dockerList(ctx, "image", "rm", "--", name); err != nil {
				t.Errorf("remove the image %s of the test: %v", name, err)
			}
		}
		var names []string
		for _, server := range project.servers {
			names = append(names, server.Name())
		}
		if project.registry != nil {
			names = append(names, project.registry.Name())
		}
		for _, name := range names {
			filter := "name=^" + name + "$"
			for kind, arguments := range map[string][]string{
				"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
				"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
			} {
				found, err := dockerList(ctx, arguments...)
				if err != nil || found != "" {
					t.Errorf("%s of %s after the test: got %q and error %v, want none left", kind, name, found, err)
				}
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %s is left", strings.Join(names, ", "))
		}
	})
	first := testserver.Start(ctx, t, testserver.EngineMinimum)
	project.servers = append(project.servers, first)
	second := testserver.Start(ctx, t, testserver.EngineNewest)
	project.servers = append(project.servers, second)
	project.registry = testserver.StartRegistry(ctx, t, first, second)
	for index, server := range project.servers {
		keyType, encoded, _ := strings.Cut(server.HostKey, " ")
		key, err := transport.ParseHostKey(keyType, encoded)
		if err != nil {
			t.Fatalf("host key of the test server: got error %v, want a key", err)
		}
		project.known += knownHostsLine("["+server.Address+"]:"+strconv.Itoa(server.Port), key, "web"+strconv.Itoa(index+1))
		project.addresses = append(project.addresses, server.NetworkAddress(ctx, t))
		server.SetUp(ctx, t)
	}

	// The image of the ingress, under the tag of its line.
	project.ingressDigest = project.registry.PublishLocal(ctx, t, image, "starshift-ingress", "line-1")

	// The application of the harness of the traffic switch, as an image
	// without anything else, in versions that differ in a label.
	dir := t.TempDir()
	build := exec.CommandContext(ctx, "go", "build", "-tags", "integration", "-trimpath", "-o", filepath.Join(dir, "app"), "github.com/brmnl/starshift/internal/ingress/switchtest/app") //nolint:gosec // The arguments are constants and a path of the temporary directory of the test.
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the application of the test: %v\n%s", err, output)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\nCOPY app /app\nENTRYPOINT [\"/app\"]\n"), 0o600); err != nil {
		t.Fatalf("write the build file of the application: %v", err)
	}
	project.app = dir
	for _, version := range []string{"v1", "v2", "v3", "stream"} {
		name := project.registry.Name() + "-app:" + version
		hostBuild(ctx, t, 5*time.Minute, "--quiet", "--label", "build="+version, "--tag", name, "--", dir)
		project.built = append(project.built, name)
		project.registry.PublishLocal(ctx, t, name, "shop/app", version)
	}
	return project
}

// webShape is what a test changes of the configuration of the project.
type webShape struct {
	// servers are the servers of web, by their names. Empty means web1.
	servers []string
	// startup is the time for which a new container of web is not ready.
	startup string
	// note is the value of a variable of web. Another value gives web
	// another definition.
	note string
	// more holds further top-level keys of the configuration.
	more string
}

// configuration returns the configuration of the project: web runs the
// project image with one route over HTTP, and stream runs an image that
// the configuration names by its tag, with a route of its own that the
// ingress serves with a certificate of its internal certificate
// authority, so that a deployment of another version replaces web alone.
func (p *webProject) configuration(shape webShape) string {
	names := shape.servers
	if len(names) == 0 {
		names = []string{"web1"}
	}
	var b strings.Builder
	b.WriteString("version: 1\nproject: shop\nregistry:\n  server: " + p.registry.Address + "\nimage: shop/app\nservers:\n")
	for index, server := range p.servers {
		// The test servers run on the architecture of the machine of the
		// test, and the images of the test are built for it.
		fmt.Fprintf(&b, "  web%d:\n    host: %s\n    user: %s\n    port: %d\n    platform: linux/%s\n    identity:\n      file: %s\n", index+1, server.Address, server.Account, server.Port, runtime.GOARCH, server.IdentityFile)
	}
	b.WriteString("deploy:\n  drain_timeout: 20s\nservices:\n  web:\n    servers: [" + strings.Join(names, ", ") + "]\n    port: 8080\n")
	if shape.startup != "" {
		b.WriteString("    command: [\"-startup\", " + shape.startup + "]\n")
	}
	if shape.note != "" {
		b.WriteString("    environment:\n      NOTE: " + shape.note + "\n")
	}
	b.WriteString("    stop_timeout: 2s\n    health:\n      path: /ready\n      readiness_timeout: 20s\n")
	b.WriteString("    routes:\n      - hosts: [" + webHost + "]\n        tls: \"off\"\n")
	b.WriteString("  stream:\n    image: " + p.registry.Address + "/shop/app:stream\n    servers: [" + strings.Join(names, ", ") + "]\n    port: 8080\n")
	b.WriteString("    stop_timeout: 2s\n    health:\n      path: /ready\n")
	b.WriteString("    routes:\n      - hosts: [" + streamHost + "]\n        tls: internal\n")
	b.WriteString(shape.more)
	return b.String()
}

// site returns a project folder with the configuration and the known
// hosts file of the project.
func (p *webProject) site(t *testing.T, shape webShape) *site {
	t.Helper()
	s := newSite(t, map[string]string{"starshift.yaml": p.configuration(shape), ".starshift/known_hosts": p.known}, nil)
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	return s
}

// The images of the ACME test server of the tests, Pebble and its DNS
// server (F-1153). Each is the index of version 2.7.0, by its digest.
const (
	pebbleImage       = "ghcr.io/letsencrypt/pebble:2.7.0@sha256:c156cabea562e43ed0060bddc03539c07de40e311b52c6b0e5ea710a496e56b8"
	challtestsrvImage = "ghcr.io/letsencrypt/pebble-challtestsrv:2.7.0@sha256:26789c714fc40ab2de771fb34c06d13232b8ca4f96f77995483d5dfe8744f276"
	// autoHost is the host name of the route with the TLS mode auto.
	autoHost = "auto.shop.test"
)

// pebbleConfig is the configuration of Pebble: the challenges go to the
// ports 80 and 443 of the ingress, and the certificate of its directory
// is the one of its image, which names the host name pebble.
const pebbleConfig = `{"pebble": {"listenAddress": "0.0.0.0:14000", "managementListenAddress": "0.0.0.0:15000",
 "certificate": "test/certs/localhost/cert.pem", "privateKey": "test/certs/localhost/key.pem",
 "httpPort": 80, "tlsPort": 443, "ocspResponderURL": "", "externalAccountBindingRequired": false}}
`

// startACME starts Pebble and its DNS server in the engine of a test
// server, on the edge network of the ingress, whose container must exist:
// the DNS server answers every host name with the address of the ingress
// container on that network, so Pebble validates the challenges against
// the ingress. It returns what a deployment gives the seam of the
// certificate authority, and the root certificate of the certificates
// that Pebble issues. The containers go with the test server.
func (p *webProject) startACME(ctx context.Context, t *testing.T, server *testserver.Server) (*ingress.ACME, *x509.CertPool) {
	t.Helper()
	// Each image is pulled by its digest and named by its tag, under
	// which the engine of the test server loads it.
	local := func(image string) string {
		hostDocker(ctx, t, 10*time.Minute, "pull", "--quiet", image)
		name, digest, _ := strings.Cut(image, "@")
		repository, _, _ := strings.Cut(name, ":2")
		hostDocker(ctx, t, time.Minute, "image", "tag", repository+"@"+digest, name)
		return name
	}
	pebble := p.registry.Address + "/pebble@" + p.registry.PublishLocal(ctx, t, local(pebbleImage), "pebble", "2.7.0")
	dns := p.registry.Address + "/challtestsrv@" + p.registry.PublishLocal(ctx, t, local(challtestsrvImage), "challtestsrv", "2.7.0")
	edge := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", `{{(index .NetworkSettings.Networks "starshift-edge").IPAddress}}`, "starshift-ingress"))
	server.Docker(ctx, t, "container", "run", "--detach", "--name", "challtestsrv", "--network", "starshift-edge", "--", dns,
		"-defaultIPv4", edge, "-defaultIPv6", "", "-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", "", "-dns01", ":8053")
	resolver := strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", `{{(index .NetworkSettings.Networks "starshift-edge").IPAddress}}`, "challtestsrv"))
	server.ExecInput(ctx, t, pebbleConfig, "tee", "/root/pebble.json")
	// The management port is published on the test server, where the
	// test reads the root of the certificates that Pebble issues.
	server.Docker(ctx, t, "container", "run", "--detach", "--name", "pebble", "--network", "starshift-edge", "--network-alias", "pebble",
		"--publish", strconv.Itoa(pebbleManagement)+":"+strconv.Itoa(pebbleManagement),
		"--env", "PEBBLE_VA_NOSLEEP=1", "--env", "PEBBLE_WFE_NONCEREJECT=0",
		"--mount", "type=bind,src=/root/pebble.json,dst=/config/pebble.json,readonly",
		"--", pebble, "-config", "/config/pebble.json", "-dnsserver", resolver+":8053")
	// The root of the certificate of the directory lies below the
	// directory of the ingress configuration, which the ingress container
	// mounts at /etc/caddy. The root of the certificates that Pebble
	// issues follows it in the same file: Caddy trusts the file when it
	// talks to the directory, and the certificate check after the
	// activation trusts it as a root of the certificate of the host name
	// (TLS-005).
	const rootFile = "/var/lib/starshift/ingress/acme-root.pem"
	server.Exec(ctx, t, "docker", "container", "cp", "pebble:/test/certs/pebble.minica.pem", rootFile)
	directoryRoot := x509.NewCertPool()
	if !directoryRoot.AppendCertsFromPEM([]byte(server.Exec(ctx, t, "cat", rootFile))) {
		t.Fatalf("root of the directory of Pebble: got no certificate in %s, want one", rootFile)
	}
	issuerPEM := pebbleIssuer(ctx, t, net.JoinHostPort(server.NetworkAddress(ctx, t), strconv.Itoa(pebbleManagement)), directoryRoot)
	issuer := x509.NewCertPool()
	if !issuer.AppendCertsFromPEM(issuerPEM) {
		t.Fatalf("root of the certificates of Pebble: got %q, want a PEM certificate", issuerPEM)
	}
	server.ExecInput(ctx, t, string(issuerPEM), "tee", "-a", rootFile)
	server.Exec(ctx, t, "chmod", "0644", rootFile)
	return &ingress.ACME{Directory: "https://pebble:14000/dir", Root: "/etc/caddy/acme-root.pem"}, issuer
}

// pebbleManagement is the management port of Pebble.
const pebbleManagement = 15000

// pebbleIssuer returns the root certificate of the certificates that
// Pebble issues, which it makes anew at every start, from its management
// port at address. The connection trusts the root of the directory
// certificate, which names the host name pebble.
func pebbleIssuer(ctx context.Context, t *testing.T, address string, directoryRoot *x509.CertPool) []byte {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy:           nil,
		TLSClientConfig: &tls.Config{ServerName: "pebble", RootCAs: directoryRoot, MinVersion: tls.VersionTLS12},
	}}
	deadline := time.Now().Add(time.Minute)
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+"/roots/0", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		if err == nil {
			var body []byte
			body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
			_ = response.Body.Close()
			switch {
			case err == nil && response.StatusCode == http.StatusOK:
				return body
			case err == nil:
				err = fmt.Errorf("status %d", response.StatusCode)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("root of the certificates of Pebble at %s: got %v, want the certificate", address, err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("root of the certificates of Pebble: %v", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// cosignStandIn places a stand-in for cosign in a folder of the test and
// returns the folder. It records each start in the file starts.txt beside
// it, answers the question for the version with cosign 3.1.7, and ends a
// verification with the status given. No test starts cosign or contacts
// a signing service.
func cosignStandIn(t *testing.T, status int) string {
	t.Helper()
	folder := t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$(dirname \"$0\")/starts.txt\"\n" +
		"case \"$1\" in\n" +
		"version) printf '{\\n  \"gitVersion\": \"v3.1.7\"\\n}\\n' ;;\n" +
		"verify) [ " + strconv.Itoa(status) + " -eq 0 ] || echo 'Error: no matching signatures' >&2; exit " + strconv.Itoa(status) + " ;;\n" +
		"*) exit 64 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(folder, "cosign"), []byte(script), 0o700); err != nil { //nolint:gosec // The stand-in is a program of the test and must be executable.
		t.Fatalf("place the stand-in for cosign: %v", err)
	}
	return folder
}

// cosignStarts returns the starts that a stand-in for cosign recorded,
// one argument list on each line.
func cosignStarts(t *testing.T, folder string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, "starts.txt")) //nolint:gosec // The file lies in a temporary directory of the test.
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read the starts of the stand-in for cosign: %v", err)
	}
	return string(data)
}

// request sends one request to the ingress of a server, for a host name,
// on a new connection, and returns the status and the version that the
// application named.
func (p *webProject) request(ctx context.Context, client *http.Client, server int, host string) (status int, release string, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(p.addresses[server], "80")+"/", nil)
	if err != nil {
		return 0, "", err
	}
	request.Host = host
	response, err := client.Do(request)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return response.StatusCode, "", err
	}
	if sum := response.Header.Get("X-Switchtest-Checksum"); response.StatusCode == http.StatusOK && sum != "" {
		digest := sha256.Sum256(body)
		if hex.EncodeToString(digest[:]) != sum {
			return response.StatusCode, "", fmt.Errorf("the body has not the checksum that the application named")
		}
	}
	return response.StatusCode, response.Header.Get(releaseHeader), nil
}

// load sends a steady stream of requests to web through the ingress of
// the first server until it is stopped: one every 20 ms, half of them on
// a new connection each and half on connections that are kept open. It
// counts the requests, and records every request that did not get a
// complete response with status 200.
type load struct {
	sent     atomic.Int64
	mu       sync.Mutex
	failures []string
	releases map[string]int
	stop     context.CancelFunc
	done     sync.WaitGroup
}

func (p *webProject) startLoad(ctx context.Context) *load {
	ctx, stop := context.WithCancel(ctx)
	l := &load{stop: stop, releases: map[string]int{}}
	kept := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 8}}
	fresh := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	l.done.Go(func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		var requests sync.WaitGroup
		defer requests.Wait()
		for number := 0; ; number++ {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			client := kept
			if number%2 == 0 {
				client = fresh
			}
			requests.Go(func() {
				// A request that was sent is completed after the load
				// was stopped.
				status, release, err := p.request(context.WithoutCancel(ctx), client, 0, webHost)
				l.sent.Add(1)
				l.mu.Lock()
				defer l.mu.Unlock()
				if err != nil || status != http.StatusOK {
					l.failures = append(l.failures, fmt.Sprintf("request %d: status %d, error %v", number, status, err))
					return
				}
				l.releases[release]++
			})
		}
	})
	return l
}

// end stops the load and returns its result.
func (l *load) end() (sent int64, failures []string, releases map[string]int) {
	l.stop()
	l.done.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sent.Load(), l.failures, l.releases
}

// connected opens a connection to the HTTP port of a server and sends a
// text on it.
func (p *webProject) connected(ctx context.Context, t *testing.T, server int, text string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(p.addresses[server], "80"))
	if err != nil {
		t.Fatalf("connection to the ingress: got %v, want none", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if _, err := io.WriteString(conn, text); err != nil {
		t.Fatalf("write to the ingress: got %v, want none", err)
	}
	return conn
}

// closedAfter sends a text to the ingress of a server and returns the time
// after which the ingress closed the connection.
func (p *webProject) closedAfter(ctx context.Context, t *testing.T, server int, text string) time.Duration {
	t.Helper()
	conn := p.connected(ctx, t, server, text)
	start := time.Now()
	_, _ = io.Copy(io.Discard, conn)
	return time.Since(start)
}

// answerTo sends a text to the ingress of a server and returns the first
// bytes of its answer.
func (p *webProject) answerTo(ctx context.Context, t *testing.T, server int, text string) string {
	t.Helper()
	answer := make([]byte, 64)
	n, _ := io.ReadFull(p.connected(ctx, t, server, text), answer)
	return string(answer[:n])
}

// eventStream is one server-sent event stream through the ingress.
type eventStream struct {
	cancel context.CancelFunc
	// events counts the events that arrived, and closed is closed when
	// the stream has ended, with err as its end.
	events atomic.Int64
	closed chan struct{}
	err    error
}

// openStream opens an event stream of an application through the ingress
// of the first server and waits for its first event. With secure the
// stream is opened over HTTPS, with the host name as the server name of
// the connection; the certificate of the internal certificate authority
// of the ingress is not verified, because no trust store holds its root.
// The ingress issues that certificate when it first loads the route, so
// the first connections can fail, and the stream is opened again until
// one succeeds.
func (p *webProject) openStream(ctx context.Context, t *testing.T, host string, secure bool) *eventStream {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	s := &eventStream{cancel: cancel, closed: make(chan struct{})}
	address := "http://" + net.JoinHostPort(p.addresses[0], "80") + "/events"
	transport := &http.Transport{DisableKeepAlives: true}
	if secure {
		address = "https://" + net.JoinHostPort(p.addresses[0], "443") + "/events"
		transport.TLSClientConfig = &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12} //nolint:gosec // The test has no trust store with the root of the internal certificate authority.
	}
	var response *http.Response
	// The bound only guards against a hang.
	for deadline := time.Now().Add(time.Minute); ; {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			t.Fatalf("event stream: %v", err)
		}
		request.Host = host
		response, err = (&http.Client{Transport: transport}).Do(request) //nolint:bodyclose // The goroutine below reads the stream and closes the body at its end.
		if err == nil {
			break
		}
		if !secure || time.Now().After(deadline) {
			t.Fatalf("open the event stream of %s: got %v, want a response", host, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		t.Fatalf("event stream of %s: got the status %d, want 200", host, response.StatusCode)
	}
	first := make(chan struct{})
	go func() {
		defer close(s.closed)
		defer func() { _ = response.Body.Close() }()
		reader := bufio.NewReader(response.Body)
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				s.err = err
				return
			}
			if strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, ":") {
				if s.events.Add(1) == 1 {
					close(first)
				}
			}
		}
	}()
	select {
	case <-first:
	case <-s.closed:
		t.Fatalf("event stream of %s: got its end before its first event: %v", host, s.err)
	case <-time.After(30 * time.Second):
		t.Fatalf("event stream of %s: got no event within 30s", host)
	}
	return s
}

// redirect sends one request over HTTP for a host name to the ingress of
// the first server, and returns the status and the location of the
// answer without following it.
func (p *webProject) redirect(ctx context.Context, t *testing.T, host string) (status int, location string) {
	t.Helper()
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(p.addresses[0], "80")+"/a?b=c", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	request.Host = host
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("request over HTTP for %s: got %v, want a response", host, err)
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, response.Header.Get("Location")
}

// open reports whether the stream is still open.
func (s *eventStream) open() bool {
	select {
	case <-s.closed:
		return false
	default:
		return true
	}
}

// webPointer is the pointer file of the service web on a server.
const webPointer = "/var/lib/starshift/ingress/upstreams/shop-default/web"

// pointerOf returns the upstream alias that the pointer file of web holds
// on a server.
func pointerOf(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	return strings.TrimSpace(server.Exec(ctx, t, "cat", webPointer))
}

// recordedImage returns the image that the settings of the live
// generation of the ingress of a server record.
func recordedImage(ctx context.Context, t *testing.T, server *testserver.Server) string {
	t.Helper()
	first, _, _ := strings.Cut(server.Exec(ctx, t, "head", "-n", "1", "/var/lib/starshift/ingress/live.caddy"), ";")
	generation := strings.TrimPrefix(first, "# starshift generation ")
	var settings struct {
		Image string `json:"image"`
	}
	if err := json.Unmarshal([]byte(server.Exec(ctx, t, "cat", "/var/lib/starshift/ingress/gen/"+generation+"/settings.json")), &settings); err != nil {
		t.Fatalf("settings of the generation %s: %v", generation, err)
	}
	return settings.Image
}

// TestIntegrationIngress deploys a web application through the shared
// ingress of real test servers, with the image of the ingress that is
// built from the folder caddy: the first deployment creates the ingress
// from the image that the tag of the line names in the registry of the
// test, and a redeployment is a traffic switch under load.
//
// Cases ING-009-1, ING-009-2 and ING-009-4, and SEC-019-1 for the creation
// of the ingress by a deployment.
//
// Spec: SEC-019, SEC-027, ING-009
// Spec: NET-009, ING-045, TLS-003, TLS-005, TLS-015, TLS-028, TLS-029, ING-001, ING-002, ING-003, ING-004, ING-005, ING-006, ING-007, ING-008, ING-012, ING-014, ING-015, ING-016, ING-023, ING-026, ING-030, ING-031, ING-032, ING-033, ING-034, ING-049, NET-004, NET-005, NET-012, SVC-016, REL-014, REL-021, TLS-012, TLS-014, SVC-050, SVC-052
func TestIntegrationIngress(t *testing.T) {
	image := os.Getenv(envIngressImage)
	if image == "" {
		t.Skipf("%s is not set: the test needs the image of the ingress, which \"make integration-ingress\" builds", envIngressImage)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Minute)
	defer cancel()
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	project := startWebShop(ctx, t, image)
	first, second := project.servers[0], project.servers[1]
	repository := project.registry.Address + "/starshift-ingress"
	recorded := repository + "@" + project.ingressDigest
	main := project.site(t, webShape{})
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

	deploy := func(t *testing.T, s *site, wantClass exit.Class, wantCode exit.Code, in invocation) result {
		t.Helper()
		in.ingressRepository = repository
		in.clock = true
		began := time.Now()
		got := s.run(in) //nolint:contextcheck // An invocation has a context of its own.
		took := time.Since(began)
		// The transcript of the command, for the log of the test.
		t.Logf("$ starshift %s\nexit status %d\nstandard output:\n%sstandard error:\n%s", strings.Join(in.args, " "), got.class, got.stdout, got.stderr)
		if got.class != wantClass {
			// The clock of the command is not that of the machine, so the
			// time that it took is stated here. The log of each engine
			// shows what the command waited for.
			for _, server := range project.servers {
				t.Logf("log of %s port %d since the start of the command, which took %s:\n%s", server.Address, server.Port, took, server.Log(ctx, began))
			}
			t.Fatalf("%v: got exit class %d, want %d\nstdout:\n%s\nstderr:\n%s", in.args, got.class, wantClass, got.stdout, got.stderr)
		}
		if wantCode != "" && !strings.Contains(got.stderr, "("+string(wantCode)+")") {
			t.Fatalf("%v: got the standard error %q, want the code %s", in.args, got.stderr, wantCode)
		}
		return got
	}

	// Case ING-045-3: a server without an ingress has no log of one.
	t.Run("server_without_an_ingress", func(t *testing.T) {
		got := deploy(t, main, exit.Refused, "ingress.not_installed", invocation{args: []string{"ingress", "logs", "--servers", "web1"}})
		if got.stdout != "" || !strings.Contains(got.stderr, "the server web1 has no ingress container") {
			t.Errorf("ingress logs: got %q and the standard error %q, want no line and the server", got.stdout, got.stderr)
		}
	})

	// A first deployment of a web service: the ingress is created from
	// the image that the tag of the line names, its digest is recorded,
	// and requests through the ingress reach the application.
	t.Run("first_deployment_of_a_web_service", func(t *testing.T) {
		// cosign on the operator machine does not confirm the signature of
		// the image: it is not used, and nothing is created (ING-002).
		refusing := cosignStandIn(t, 1)
		got := deploy(t, main, exit.Refused, exit.IngImageSignatureInvalid, invocation{
			args: []string{"deploy", "--version", "v1", "--yes"},
			env:  map[string]string{"PATH": refusing + string(os.PathListSeparator) + os.Getenv("PATH")},
		})
		if !strings.Contains(got.stderr, recorded) || !strings.Contains(got.stderr, "no matching signatures") {
			t.Errorf("standard error:\n%s\nwant the image %s and the answer of cosign", got.stderr, recorded)
		}
		if inspected := first.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--filter", "name=starshift-ingress"); strings.TrimSpace(inspected) != "" {
			t.Errorf("ingress container after the refusal: got %q, want none", inspected)
		}
		// cosign confirms the signature: the ingress is created from the
		// digest that it verified.
		confirming := cosignStandIn(t, 0)
		got = deploy(t, main, exit.Success, "", invocation{
			args: []string{"deploy", "--version", "v1", "--yes", "-v"},
			env:  map[string]string{"PATH": confirming + string(os.PathListSeparator) + os.Getenv("PATH")},
		})
		if want := "the ingress of web1 is created from the image " + recorded + "; its signature was verified by " + filepath.Join(confirming, "cosign"); !strings.Contains(got.stderr, want) {
			t.Errorf("standard error:\n%s\nwant %q", got.stderr, want)
		}
		if want := "verify --certificate-identity https://github.com/brmnl/starshift/.github/workflows/ingress-image.yml@refs/heads/main --certificate-oidc-issuer https://token.actions.githubusercontent.com -- " + recorded; !strings.Contains(cosignStarts(t, confirming), want) {
			t.Errorf("starts of cosign: got %q, want %q", cosignStarts(t, confirming), want)
		}
		if got := recordedImage(ctx, t, first); got != recorded {
			t.Errorf("recorded image: got %q, want the digest that the tag of the line named, %q", got, recorded)
		}
		status, release, err := project.request(ctx, client, 0, webHost)
		if err != nil || status != http.StatusOK || release != "v1" {
			t.Errorf("request for %s: got the status %d, the release %q and the error %v, want 200 from the version v1", webHost, status, release, err)
		}
		// A request for a host name that no route names never reaches a
		// service (ING-026).
		if status, release, err := project.request(ctx, client, 0, "unknown.test"); err != nil || status != http.StatusMisdirectedRequest || release != "" {
			t.Errorf("request for an unknown host name: got the status %d, the release %q and the error %v, want 421 from the ingress", status, release, err)
		}
		// The access log of the ingress holds one entry for the request
		// for the host name of the route, with the project, the
		// environment and the service, and none for the unknown host name
		// (TLS-028, TLS-029).
		var entries []map[string]any
		for attempt := 0; attempt < 50 && len(entries) == 0; attempt++ {
			stdout, stderr := first.ExecInput(ctx, t, "", "docker", "logs", "starshift-ingress")
			for _, line := range strings.Split(stdout+stderr, "\n") {
				var entry map[string]any
				if json.Unmarshal([]byte(strings.TrimSpace(line)), &entry) != nil {
					continue
				}
				if logger, _ := entry["logger"].(string); strings.HasPrefix(logger, "http.log.access") {
					entries = append(entries, entry)
				}
			}
			if len(entries) == 0 {
				time.Sleep(200 * time.Millisecond)
			}
		}
		var hosts []string
		for _, entry := range entries {
			request, _ := entry["request"].(map[string]any)
			host, _ := request["host"].(string)
			hosts = append(hosts, host)
			if host == webHost && (entry["project"] != "shop" || entry["environment"] != "default" || entry["service"] != "web" || request["headers"] != nil) {
				t.Errorf("access log entry of %s: got %v, want the project, the environment and the service, and no headers", webHost, entry)
			}
		}
		if !slices.Contains(hosts, webHost) || slices.Contains(hosts, "unknown.test") {
			t.Errorf("hosts of the access log: got %v, want %s and not unknown.test", hosts, webHost)
		}
		// The ingress container, as the engine of the server reports it.
		inspected := first.Docker(ctx, t, "container", "inspect", "--format",
			"{{.Config.Image}}|{{.Config.User}}|{{.HostConfig.ReadonlyRootfs}}|{{.HostConfig.CapDrop}}|{{.HostConfig.RestartPolicy.Name}}|{{index .HostConfig.Sysctls \"net.ipv4.tcp_migrate_req\"}}|{{index .Config.Labels \"dev.starshift.component\"}}|{{json .Config.Cmd}}", "starshift-ingress")
		if want := recorded + "|10001:10001|true|[ALL]|unless-stopped|1|ingress|[\"caddy\",\"run\",\"--config\",\"/etc/caddy/live.caddy\",\"--adapter\",\"caddyfile\"]"; strings.TrimSpace(inspected) != want {
			t.Errorf("ingress container:\n got %s\nwant %s", strings.TrimSpace(inspected), want)
		}
		// The container of web carries its upstream alias on the ingress
		// network, which the pointer file holds (NET-012).
		alias := pointerOf(ctx, t, first)
		aliases := first.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.service=web", "--format", "{{.Names}}")
		if !strings.HasPrefix(alias, "web-") || strings.TrimSpace(aliases) != "shop-default-"+alias {
			t.Errorf("pointer file of web: got %q, and the container of web is %q, want the upstream alias of that container", alias, strings.TrimSpace(aliases))
		}
	})

	// The administration endpoint of the ingress listens inside its
	// container alone: neither a container of an application nor a client
	// outside the server reaches it, and a request for a path of the
	// switch module on the public ports goes to the application like any
	// other, or is refused for a host name that no route names.
	t.Run("administration_endpoint_is_not_reached", func(t *testing.T) {
		app := strings.TrimSpace(first.Docker(ctx, t, "container", "ls", "--quiet", "--filter", "label=dev.starshift.service=web"))
		addresses := strings.Fields(first.Docker(ctx, t, "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", "starshift-ingress"))
		// The application shares one network with the ingress.
		shared := 0
		for _, address := range addresses {
			connect := func(port string) bool {
				_, connected := inNetworkOf(ctx, t, first, app, `timeout 3 bash -c "exec 3<>/dev/tcp/`+address+"/"+port+`"`)
				return connected
			}
			if connect("80") {
				shared++
			}
			if connect("2019") {
				t.Errorf("port 2019 of the ingress at %s from the container of web: got a connection, want none", address)
			}
		}
		if shared == 0 {
			t.Errorf("port 80 of the ingress at %q from the container of web: got no connection, want one, so that the check of port 2019 shows something", addresses)
		}
		dialer := net.Dialer{Timeout: 3 * time.Second}
		if connection, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(project.addresses[0], "2019")); err == nil {
			_ = connection.Close()
			t.Errorf("port 2019 of the server from outside: got a connection, want none")
		}
		secure := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			DisableKeepAlives: true,
			TLSClientConfig:   &tls.Config{ServerName: streamHost, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}, //nolint:gosec // The test has no trust store with the root of the internal certificate authority.
		}}
		for _, path := range []string{"/starshift/state", "/starshift/idle", "/starshift/load", "/config/"} {
			for _, target := range []struct {
				client             *http.Client
				scheme, port, host string
				fromTheApplication bool
			}{
				{client, "http", "80", webHost, true},
				{client, "http", "80", "localhost:2019", false},
				{secure, "https", "443", streamHost, true},
			} {
				request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.scheme+"://"+net.JoinHostPort(project.addresses[0], target.port)+path, nil)
				if err != nil {
					t.Fatalf("create a request: got error %v, want none", err)
				}
				request.Host = target.host
				response, err := target.client.Do(request)
				if err != nil {
					t.Errorf("request for %s on port %s of %s: got error %v, want an answer", path, target.port, target.host, err)
					continue
				}
				body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
				_ = response.Body.Close()
				fromTheApplication := response.Header.Get(releaseHeader) != ""
				if err != nil || fromTheApplication != target.fromTheApplication || strings.Contains(string(body), `"module"`) {
					t.Errorf("request for %s on port %s of %s: got the status %d from the application: %t, the body %q and the error %v, want it from the application: %t", path, target.port, target.host, response.StatusCode, fromTheApplication, body, err, target.fromTheApplication)
				}
			}
		}
	})

	// A redeployment under a steady stream of requests, with an event
	// stream of a second application that stays open: no request fails,
	// the stream is not closed, and nothing is reloaded.
	t.Run("redeployment_under_load", func(t *testing.T) {
		events := project.openStream(ctx, t, streamHost, true)
		defer events.cancel()
		// A request over HTTP for a host name with a certificate is
		// answered with a redirect to HTTPS (TLS-014).
		if status, location := project.redirect(ctx, t, streamHost); status != http.StatusPermanentRedirect || location != "https://"+streamHost+"/a?b=c" {
			t.Errorf("request over HTTP for %s: got the status %d and the location %q, want 308 to https://%s/a?b=c", streamHost, status, location, streamHost)
		}
		before := pointerOf(ctx, t, first)
		generation := first.Exec(ctx, t, "head", "-n", "1", "/var/lib/starshift/ingress/live.caddy")
		requests := project.startLoad(ctx)
		// The load runs for a moment before the deployment begins.
		time.Sleep(2 * time.Second)
		deploy(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v2", "--yes"}})
		time.Sleep(2 * time.Second)
		sent, failures, releases := requests.end()
		if len(failures) != 0 {
			t.Errorf("requests during the redeployment: got %d failed of %d, want none failed: %v", len(failures), sent, failures[:min(len(failures), 5)])
		}
		if releases["v1"] == 0 || releases["v2"] == 0 || sent < 100 {
			t.Errorf("requests during the redeployment: got %d requests with the versions %v, want requests that both versions answered", sent, releases)
		}
		t.Logf("requests during the redeployment: %d sent, none failed, answered by %v", sent, releases)
		if !events.open() || events.events.Load() == 0 {
			t.Errorf("event stream of the second application: got it closed with %v after %d events, want it open", events.err, events.events.Load())
		}
		if after := pointerOf(ctx, t, first); after == before {
			t.Errorf("pointer file of web: got %q before and after, want the upstream alias of the new container", after)
		}
		if got := first.Exec(ctx, t, "head", "-n", "1", "/var/lib/starshift/ingress/live.caddy"); got != generation {
			t.Errorf("live generation: got %q, want %q: a traffic switch writes no generation", got, generation)
		}
		if status, release, err := project.request(ctx, client, 0, webHost); err != nil || status != http.StatusOK || release != "v2" {
			t.Errorf("request after the redeployment: got the status %d, the release %q and the error %v, want 200 from the version v2", status, release, err)
		}
		if got := containersOf(ctx, t, first, "web"); len(got) != 1 {
			t.Errorf("containers of web: got %v, want the new container alone", got)
		}
	})

	// A new container that never becomes ready leaves the traffic on the
	// former one.
	t.Run("new_container_that_never_becomes_ready", func(t *testing.T) {
		slow := project.site(t, webShape{startup: "10m"})
		before := pointerOf(ctx, t, first)
		requests := project.startLoad(ctx)
		got := deploy(t, slow, exit.Failed, exit.RolloutNotReady, invocation{args: []string{"deploy", "--version", "v3", "--yes"}})
		sent, failures, releases := requests.end()
		if !strings.Contains(got.stderr, "the last result of the probe") {
			t.Errorf("standard error:\n%s\nwant the last result of the probe", got.stderr)
		}
		if len(failures) != 0 || releases["v3"] != 0 || releases["v2"] == 0 {
			t.Errorf("requests during the failed deployment: got %d failed of %d and the versions %v, want none failed and only the version v2", len(failures), sent, releases)
		}
		if after := pointerOf(ctx, t, first); after != before {
			t.Errorf("pointer file of web: got %q, want the former container %q", after, before)
		}
		if got := containersOf(ctx, t, first, "web"); len(got) != 1 {
			t.Errorf("containers of web: got %v, want the former container alone", got)
		}
	})

	// A signal after the pointer file was replaced: the service is past
	// the point at which its current container changed, so the run
	// completes it, and the next run finds nothing to do. An event
	// stream on the former container keeps the drain open, so that the
	// signal arrives while the run still works on the service.
	t.Run("signal_after_the_pointer_file_was_replaced", func(t *testing.T) {
		held := project.openStream(ctx, t, webHost, false)
		before := pointerOf(ctx, t, first)
		requests := project.startLoad(ctx)
		ready := make(chan struct{})
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			defer close(ready)
			// The event that is meant is the replacement of the pointer
			// file. The bound only guards against a hang.
			deadline := time.Now().Add(3 * time.Minute)
			for time.Now().Before(deadline) {
				out, err := exec.CommandContext(ctx, "docker", "container", "exec", "--", first.Name(), "cat", webPointer).Output() //nolint:gosec // The arguments are constants and the name of the test server.
				if err == nil && strings.TrimSpace(string(out)) != before {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		}()
		got := deploy(t, main, exit.Interrupted, exit.InterruptedSignal, invocation{
			args:    []string{"deploy", "--version", "v3", "--yes"},
			signals: &signalPlan{at: whenReady, send: []os.Signal{syscall.SIGINT}, ready: ready},
		})
		<-watched
		if !strings.Contains(got.stderr, "SIGINT received: stopping in an orderly way") {
			t.Errorf("standard error:\n%s\nwant the line of the signal", got.stderr)
		}
		after := pointerOf(ctx, t, first)
		if after == before {
			t.Fatalf("pointer file of web: got %q, want the new container", after)
		}
		// The run that completes: nothing is left to do for web.
		deploy(t, main, exit.Success, "", invocation{args: []string{"deploy", "--version", "v3", "--yes"}})
		sent, failures, _ := requests.end()
		if len(failures) != 0 {
			t.Errorf("requests around the signal: got %d failed of %d, want none failed: %v", len(failures), sent, failures[:min(len(failures), 5)])
		}
		held.cancel()
		if got := pointerOf(ctx, t, first); got != after {
			t.Errorf("pointer file of web after the second run: got %q, want %q", got, after)
		}
		if got := containersOf(ctx, t, first, "web"); len(got) != 1 {
			t.Errorf("containers of web: got %v, want the new container alone: the former one was drained and retired", got)
		}
		if status, release, err := project.request(ctx, client, 0, webHost); err != nil || status != http.StatusOK || release != "v3" {
			t.Errorf("request after the runs: got the status %d, the release %q and the error %v, want 200 from the version v3", status, release, err)
		}
	})

	// An existing ingress keeps its image when the tag of the line names a
	// newer one, and the final report shows the notice.
	t.Run("existing_ingress_keeps_its_image", func(t *testing.T) {
		newer := project.registry.Name() + "-ingress:newer"
		hostBuild(ctx, t, 20*time.Minute, "--quiet", "--label", "test=newer", "--tag", newer, "--", filepath.Join(packageDir, "..", "..", "caddy"))
		project.built = append(project.built, newer)
		moved := project.registry.PublishLocal(ctx, t, newer, "starshift-ingress", "line-1")
		if moved == project.ingressDigest {
			t.Fatalf("digest of the newer image: got the one of the first image, want another")
		}
		changed := project.site(t, webShape{note: "changed"})
		got := deploy(t, changed, exit.Success, "", invocation{args: []string{"deploy", "--version", "v3", "--yes"}})
		for _, want := range []string{"ing.image_update_available", moved, project.ingressDigest, "starshift ingress upgrade"} {
			if !strings.Contains(got.stderr+got.stdout, want) {
				t.Errorf("final report:\n%s%s\nwant %q in it", got.stdout, got.stderr, want)
			}
		}
		if got := recordedImage(ctx, t, first); got != recorded {
			t.Errorf("recorded image: got %q, want %q: a deployment never replaces the image of the ingress", got, recorded)
		}
		// server check shows the notice under the heading of the ingress,
		// and it is no problem of the server.
		checked := changed.run(invocation{args: []string{"server", "check", "--servers", "web1"}, clock: true}) //nolint:contextcheck // An invocation has a context of its own.
		if checked.class != exit.Success || !strings.Contains(checked.stdout, "Ingress") || !strings.Contains(checked.stdout, "ing.image_update_available") || !strings.Contains(checked.stdout, moved) {
			t.Errorf("server check: got the exit class %d and\n%s\n%s\nwant 0 and the notice %s with the digest %s under the heading of the ingress", checked.class, checked.stdout, checked.stderr, "ing.image_update_available", moved)
		}
		if image := strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.Image}}", "starshift-ingress")); image != recorded {
			t.Errorf("image of the ingress container: got %q, want %q", image, recorded)
		}
	})

	// An image without the switch module is refused before anything is
	// created.
	t.Run("image_without_the_switch_module", func(t *testing.T) {
		hostDocker(ctx, t, 10*time.Minute, "pull", "--quiet", officialCaddy)
		project.plainDigest = project.registry.PublishLocal(ctx, t, officialCaddy, "plain-caddy", "2.11.9")
		plain := project.site(t, webShape{servers: []string{"web2"}, more: "ingress:\n  image: " + project.registry.Address + "/plain-caddy@" + project.plainDigest + "\n"})
		got := deploy(t, plain, exit.Refused, exit.IngModuleMissing, invocation{args: []string{"deploy", "--version", "v1", "--yes"}})
		if !strings.Contains(got.stderr, "holds no switch module") {
			t.Errorf("standard error:\n%s\nwant the finding of an image without the switch module", got.stderr)
		}
		if containers := strings.TrimSpace(second.Docker(ctx, t, "container", "ls", "--all", "--format", "{{.Names}}")); containers != "" {
			t.Errorf("containers of web2: got %q, want none: nothing was created", containers)
		}
		if listed := strings.TrimSpace(second.Exec(ctx, t, "ls", "/var/lib/starshift")); strings.Contains(listed, "ingress") {
			t.Errorf("state directory of web2: got %q, want no configuration of an ingress", listed)
		}
	})

	// The main case with the built binary as a process: a first
	// deployment of the web service to a server without an ingress, whose
	// image the configuration fixes by its digest.
	t.Run("binary_as_a_process", func(t *testing.T) {
		dir := t.TempDir()
		binary := filepath.Join(dir, "starshift")
		build := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/brmnl/starshift/cmd/starshift") //nolint:gosec // The arguments are constants and a path of the temporary directory of the test.
		build.Dir = packageDir
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		folders := map[string]string{}
		for _, name := range []string{"home", "run", "state", "project/.starshift"} {
			folders[name] = filepath.Join(dir, name)
			if err := os.MkdirAll(folders[name], 0o700); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
		}
		fixed := project.configuration(webShape{servers: []string{"web2"}, more: "ingress:\n  image: " + recorded + "\n  timeouts: {read_header: 3s, idle: 2s, write_idle: 0s}\n  max_header_size: 4KiB\n"})
		for name, content := range map[string]string{"starshift.yaml": fixed, ".starshift/known_hosts": project.known} {
			if err := os.WriteFile(filepath.Join(dir, "project", name), []byte(content), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
		}
		runCtx, cancelRun := context.WithTimeout(ctx, 5*time.Minute)
		defer cancelRun()
		cmd := exec.CommandContext(runCtx, binary, "deploy", "--version", "v1", "--ssh-profile", "isolated", "--yes") //nolint:gosec // The program is the one that the test built, and the arguments are constants.
		cmd.Dir = filepath.Join(dir, "project")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + folders["home"], "XDG_RUNTIME_DIR=" + folders["run"], "XDG_STATE_HOME=" + folders["state"]}
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("starshift deploy as a process: got %v, want the exit status 0\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
		if got := recordedImage(ctx, t, second); got != recorded {
			t.Errorf("recorded image of web2: got %q, want the fixed image %q", got, recorded)
		}
		status, release, err := project.request(ctx, client, 1, webHost)
		if err != nil || status != http.StatusOK || release != "v1" {
			t.Errorf("request for %s through the ingress of web2: got the status %d, the release %q and the error %v, want 200 from the version v1", webHost, status, release, err)
		}
		if leftover := strings.TrimSpace(second.Docker(ctx, t, "container", "ls", "--all", "--filter", "name=starshift-ingress-helper", "--format", "{{.Names}}")); leftover != "" {
			t.Errorf("helper container of web2: got %q, want none left", leftover)
		}
		// The limits for clients are in effect: the ingress closes a
		// connection that is left without a request and one whose header
		// does not arrive, and refuses a header above the limit (TLS-024).
		if closed := project.closedAfter(ctx, t, 1, "GET /release HTTP/1.1\r\nHost: "+webHost+"\r\n\r\n"); closed < time.Second || closed > 10*time.Second {
			t.Errorf("connection without a further request: got it closed after %s, want about 2s", closed)
		}
		if closed := project.closedAfter(ctx, t, 1, "GET /release HTTP/1.1\r\nHost: "); closed < 2*time.Second || closed > 11*time.Second {
			t.Errorf("connection with an incomplete header: got it closed after %s, want about 3s", closed)
		}
		if answer := project.answerTo(ctx, t, 1, "GET /release HTTP/1.1\r\nHost: "+webHost+"\r\nX-Long: "+strings.Repeat("a", 32<<10)+"\r\n\r\n"); !strings.HasPrefix(answer, "HTTP/1.1 431 ") {
			t.Errorf("request with a header of 32 KiB: got the answer %.60q, want the status 431", answer)
		}
	})

	// The repair of a container that inherited a label, for a service with
	// a route.
	t.Run("inherited_labels", func(t *testing.T) { project.inheritedLabels(ctx, t) })

	// A second project on the first server, and what its services and the
	// access log show of each request.
	t.Run("second_project", func(t *testing.T) {
		project.secondProject(ctx, t, func(t *testing.T, s *site, version string) {
			t.Helper()
			deploy(t, s, exit.Success, "", invocation{args: []string{"deploy", "--version", version, "--yes"}})
		})
	})

	// The log of the ingress as the command "ingress logs" prints it.
	t.Run("ingress_logs", func(t *testing.T) {
		project.ingressLogs(ctx, t, func(t *testing.T, args ...string) result {
			t.Helper()
			return deploy(t, main, exit.Success, "", invocation{args: append([]string{"ingress", "logs", "--servers", "web1"}, args...)})
		})
	})

	// An ingress whose ports are not published on the server.
	t.Run("unpublished_ingress", func(t *testing.T) {
		project.unpublished(ctx, t, func(t *testing.T, s *site, version string) {
			t.Helper()
			deploy(t, s, exit.Success, "", invocation{args: []string{"deploy", "--version", version, "--yes"}})
		})
	})

	// A route with the TLS mode auto, the default: the ingress obtains a
	// certificate from the ACME test server, which validates a challenge
	// against the ingress while HTTP requests for the host name are
	// redirected, and the deployment waits for the certificate on the
	// server (TLS-003, TLS-005, TLS-015).
	t.Run("automatic_certificate", func(t *testing.T) {
		acme, issuer := project.startACME(ctx, t, first)
		// The ingress of an earlier version has no limits for clients in
		// its settings and in its configuration. The next change of the
		// configuration writes them, with a reload under load (TLS-024).
		const files = "/var/lib/starshift/ingress"
		generation := strings.Trim(strings.Fields(first.Exec(ctx, t, "head", "-n", "1", files+"/live.caddy"))[3], ";")
		first.Exec(ctx, t, "sed", "-i", `/^  "client_limits": {$/,/^  },$/d`, files+"/gen/"+generation+"/settings.json")
		first.Exec(ctx, t, "sed", "-i", `/^\t\ttimeouts {$/,/^\t\t}$/d; /^\t\tmax_header_size /d`, files+"/live.caddy", files+"/gen/"+generation+"/Caddyfile")
		if text := first.Exec(ctx, t, "cat", files+"/gen/"+generation+"/settings.json", files+"/live.caddy", files+"/gen/"+generation+"/Caddyfile"); strings.Contains(text, "client_limits") || strings.Contains(text, "read_header") || strings.Contains(text, "max_header_size") {
			t.Fatalf("files of the ingress of an earlier version: got %s, want no limits for clients", text)
		}
		first.Docker(ctx, t, "container", "exec", "starshift-ingress", "caddy", "reload", "--config", "/etc/caddy/gen/"+generation+"/Caddyfile", "--adapter", "caddyfile")
		requests := project.startLoad(ctx)
		secure := project.site(t, webShape{more: "  secure:\n    image: " + project.registry.Address + "/shop/app:stream\n    servers: [web1]\n    port: 8080\n" +
			"    stop_timeout: 2s\n    health:\n      path: /ready\n    routes:\n      - hosts: [" + autoHost + "]\n" +
			"  cache:\n    image: " + project.registry.Address + "/shop/app:stream\n    servers: [web1]\n    port: 8080\n    stop_timeout: 2s\n"})
		got := deploy(t, secure, exit.Success, "", invocation{args: []string{"deploy", "--version", "v2", "--yes", "-v"}, acme: acme, lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			// The name points to an address of an interface of the server,
			// which the inventory does not hold (TLS-006).
			if host == autoHost {
				return []netip.Addr{netip.MustParseAddr(project.addresses[0])}, nil
			}
			return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
		}})
		if strings.Contains(got.stderr, "tls.dns") || strings.Contains(got.stderr, "tls.challenge_ports") {
			t.Errorf("standard error:\n%s\nwant no finding about the host name: its record points to the server", got.stderr)
		}
		// A reload can close a new connection without an answer, which is
		// an open issue of Caddy (known issue 1, F-311 to F-314). Every
		// other failure, and more than a few of these, is one of the
		// change.
		sent, failures, _ := requests.end()
		closed := 0
		for _, failure := range failures {
			if strings.HasSuffix(failure, "EOF") || strings.HasSuffix(failure, "connection reset by peer") {
				closed++
			}
		}
		t.Logf("requests during the change of the limits: %d sent, %d closed without an answer", sent, closed)
		if closed != len(failures) || closed > 3 || sent < 50 {
			t.Errorf("requests during the change of the limits: got %d failed of %d, want at least 50, and at most 3 of them closed without an answer: %v", len(failures), sent, failures[:min(len(failures), 5)])
		}
		if text := first.Exec(ctx, t, "cat", files+"/live.caddy"); !strings.Contains(text, "\t\t\tread_body_idle 1m0s\n") || !strings.Contains(text, "\t\tmax_header_size 16384\n") {
			t.Errorf("live configuration after the change: got %s, want the default limits written", text)
		}
		if strings.Contains(got.stderr, "tls.certificate_pending") {
			t.Errorf("standard error:\n%s\nwant no pending certificate: the ACME test server issues one within the wait", got.stderr)
		}
		if !strings.Contains(got.stderr, "wait_certificate") {
			t.Errorf("standard error:\n%s\nwant the step wait_certificate", got.stderr)
		}
		// The certificate that the ingress serves for the host name is one
		// that the ACME test server issued for it: it verifies against the
		// root of its certificates.
		dialer := &tls.Dialer{Config: &tls.Config{ServerName: autoHost, RootCAs: issuer, MinVersion: tls.VersionTLS12}}
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(project.addresses[0], "443"))
		if err != nil {
			t.Fatalf("TLS handshake for %s: got %v, want a certificate that Pebble issued for the host name", autoHost, err)
		}
		certificates := conn.(*tls.Conn).ConnectionState().PeerCertificates
		_ = conn.Close()
		if len(certificates) == 0 || !strings.Contains(certificates[0].Issuer.CommonName, "Pebble") {
			t.Errorf("certificate of %s: got %+v, want one that Pebble issued", autoHost, certificates)
		}
		// HTTP requests for the host name are redirected (TLS-014), and the
		// challenge was answered all the same (TLS-015).
		if status, location := project.redirect(ctx, t, autoHost); status != http.StatusPermanentRedirect || location != "https://"+autoHost+"/a?b=c" {
			t.Errorf("request over HTTP for %s: got the status %d and the location %q, want 308", autoHost, status, location)
		}

		// The ingress container shares a network only with the containers
		// of services with a route: a process in it connects to the
		// container of web on its port, and not to the container of
		// cache, which has no route (NET-009).
		probe := func(address string) string {
			return first.Docker(ctx, t, "container", "exec", "starshift-ingress", "caddy", "starshift-probe", "--address", address, "--connect", "--timeout", "3s")
		}
		cache := strings.TrimSpace(first.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.service=cache", "--format", "{{.ID}}"))
		addresses := strings.Fields(first.Docker(ctx, t, "container", "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", cache))
		if len(addresses) == 0 {
			t.Fatalf("addresses of the container of cache: got none, want one")
		}
		for _, address := range addresses {
			if got := probe(net.JoinHostPort(address, "8080")); !strings.Contains(got, `"connected":false`) {
				t.Errorf("connection from the ingress container to cache at %s: got %s, want none", address, got)
			}
		}
		if got := probe(net.JoinHostPort(pointerOf(ctx, t, first), "8080")); !strings.Contains(got, `"connected":true`) {
			t.Errorf("connection from the ingress container to web: got %s, want one", got)
		}
	})

	// A service with a route that is stopped on purpose: its host name
	// answers 503 while its container is kept, and the other services
	// behind the ingress go on (SVC-052-2). A request in progress, here an
	// event stream, goes on while new requests are answered with 503, until
	// the drain timeout of the service, 20 seconds, has passed (SVC-052-7).
	t.Run("service_stopped_on_purpose", func(t *testing.T) {
		held := project.openStream(ctx, t, webHost, false)
		var refused, ended time.Time
		var open bool
		var events int64
		watched := make(chan struct{})
		go func() {
			defer close(watched)
			// The bound only guards against a hang.
			for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
				if status, _, err := project.request(ctx, client, 0, webHost); err == nil && status == http.StatusServiceUnavailable {
					refused, open, events = time.Now(), held.open(), held.events.Load()
					break
				}
			}
			select {
			case <-held.closed:
				ended = time.Now()
			case <-time.After(2 * time.Minute):
			}
		}()
		got := deploy(t, main, exit.Success, "", invocation{args: []string{"service", "stop", "web", "--servers", "web1"}})
		if !strings.Contains(got.stdout, "web1: service web, release ") || !strings.Contains(got.stdout, ": stopped\n") {
			t.Errorf("standard output: got %q, want the line of web1 with the result stopped", got.stdout)
		}
		<-watched
		if refused.IsZero() || ended.IsZero() {
			t.Fatalf("stop: got the first answer 503 at %v and the end of the event stream at %v, want both", refused, ended)
		}
		// The first answer 503 is seen shortly after the drain began, so
		// the lower limit leaves room below 20 seconds.
		if lasted := ended.Sub(refused); !open || lasted < 15*time.Second {
			t.Errorf("event stream: got it ended %s after the first answer 503 with %v, want the drain timeout of 20s", lasted, held.err)
		}
		if after := held.events.Load(); after <= events {
			t.Errorf("events of the stream during the drain: got %d, then %d, want more", events, after)
		}
		if status, release, err := project.request(ctx, client, 0, webHost); err != nil || status != http.StatusServiceUnavailable || release != "" {
			t.Errorf("request after the stop: got the status %d, the release %q and the error %v, want 503 from the ingress", status, release, err)
		}
		if states := strings.TrimSpace(first.Docker(ctx, t, "container", "ls", "--all", "--filter", "label=dev.starshift.project=shop", "--filter", "label=dev.starshift.service=web", "--format", "{{.State}}")); states != "exited" {
			t.Errorf("container of web: got the state %q, want it stopped and kept", states)
		}
		if again := deploy(t, main, exit.Success, "", invocation{args: []string{"service", "stop", "web", "--servers", "web1"}}); !strings.Contains(again.stdout, ": unchanged\n") {
			t.Errorf("standard output of the second stop: got %q, want unchanged", again.stdout)
		}
	})
}
