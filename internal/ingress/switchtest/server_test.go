//go:build integration

package switchtest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

const (
	// caddyImage is the official image of Caddy 2.11.9, the tested version
	// of ING-002: the digest of the image index that the tag 2.11.9 named
	// at Docker Hub on 30 December 2026.
	caddyImage = "caddy@sha256:ba5419d52b77fc3e52d78418342ed27f009d9d36dbae790d12a5dfbbde1b4ab7"

	// namePrefix starts the name of every container and network of the
	// harness.
	namePrefix = "starshift-switchtest-"
	// componentLabel marks every container and network of the harness.
	componentLabel = "dev.starshift.component=switchtest"

	// hostA and hostB are the host names of the two applications.
	hostA = "a.switchtest.test"
	hostB = "b.switchtest.test"

	// configDir is the path of the ingress configuration in the container.
	configDir = "/etc/caddy"
	// adminAddress is the admin endpoint of Caddy inside the container.
	adminAddress = "127.0.0.1:2019"
	// keptGenerations is the number of generations kept below the live one.
	keptGenerations = 5

	commandTimeout = 30 * time.Second
	pullTimeout    = 5 * time.Minute
	// reloadTimeout is the time a reload may take (step A8 of the design).
	reloadTimeout = 60 * time.Second
	// startTimeout is the time in which a new ingress container must
	// accept the reload of its own generation (step C4 of the design).
	startTimeout = 30 * time.Second
	// serverCPUs are the processors of the host that the containers of
	// the server may use: the server of the arrangement has 2 cores.
	serverCPUs = "0,1"
)

// dockerCommand returns a command of the Docker command line client that
// ends with the context. The client gets the variables that select the
// daemon and nothing else of the environment.
func dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // The arguments are fixed texts, names that the harness generated and identifiers that Docker returned.
	cmd.Env = []string{}
	for _, name := range []string{"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "XDG_RUNTIME_DIR"} {
		if value, found := os.LookupEnv(name); found {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	return cmd
}

// docker runs the Docker command line client and returns its standard
// output.
func docker(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := dockerCommand(ctx, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// logTail returns the last lines that a container wrote, for the report of
// a failure.
func logTail(ctx context.Context, container string) string {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	output, err := dockerCommand(ctx, "logs", "--tail", "10", "--", container).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("%s(the log could not be read: %v)", output, err)
	}
	return string(output)
}

// server stands for the server of the arrangement: a Docker network with
// the ingress container, which serves the generations of a directory as
// docs/design/ingress.md, section 2, lays them out, and the application
// containers.
type server struct {
	// name is the name of the network and of the ingress container, and
	// the start of the name of every application container.
	name string
	// dir is the directory of the host that the ingress container mounts
	// read-only at configDir, and config the same directory, opened for
	// the files that the harness writes into it.
	dir    string
	config *os.Root
	// roots trusts the certificate of the ingress and nothing else.
	roots *x509.CertPool
	// program is the directory of the host that holds the program of the
	// applications, and records the directory in which each application
	// writes the file of the requests it received.
	program string
	records string
	// ingress is the identifier of the ingress container, and address the
	// address on the network to which the clients connect, in the address
	// family of the run: that of the ingress container or, where the
	// mechanism has one, of the second instance.
	ingress string
	address netip.Addr
	// generation is the number of the live generation.
	generation int

	// mechanism is the way in which the upstream of a route is changed.
	mechanism mechanism
	// sites holds the sites that the ingress serves.
	sites []site
	// dials holds, for the mechanism byAdmin, the configuration path of
	// the dial address of each site, by host name.
	dials map[string]string
	// front is the identifier of the container of the second instance,
	// where the mechanism has one.
	front string
	// image is the image of the ingress container: the official one, or
	// with the mechanism byModule the image with the switch module.
	image string
	// replaced holds, for the mechanism byModule, the identity of the
	// target that the last load of each site replaced, by the name of the
	// site.
	replaced map[string]string
	// create creates an object on the Docker Engine, with the label by
	// which a later test process removes it when this one is killed.
	create func(ctx context.Context, timeout time.Duration, command string, args ...string) (string, error)
}

// startServer creates the network and the ingress container, which serves
// generation 1 without a site, and builds the program of the applications.
// Where the mechanism has a second instance, it is started as well.
// Everything it creates is removed when the test ends.
func startServer(ctx context.Context, t *testing.T, ipv6 bool, m mechanism) *server {
	t.Helper()
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("random name: %v", err)
	}
	s := &server{
		name: namePrefix + hex.EncodeToString(suffix), dir: t.TempDir(), program: t.TempDir(), records: t.TempDir(),
		mechanism: m, dials: map[string]string{}, image: caddyImage, replaced: map[string]string{},
		create: func(ctx context.Context, timeout time.Duration, command string, args ...string) (string, error) {
			return testserver.Create(ctx, t, timeout, command, args...)
		},
	}

	var err error
	if s.config, err = os.OpenRoot(s.dir); err != nil {
		t.Fatalf("configuration directory: %v", err)
	}
	t.Cleanup(func() {
		if err := s.config.Close(); err != nil {
			t.Errorf("configuration directory: %v", err)
		}
	})
	if err := buildApp(ctx, s.program); err != nil {
		t.Fatalf("build the application: %v", err)
	}
	if s.roots, err = writeCertificate(s.config); err != nil {
		t.Fatalf("certificate: %v", err)
	}
	if err := s.config.MkdirAll(filepath.Join(pointerDir, moduleApp), 0o750); err != nil {
		t.Fatalf("directory of the upstream files: %v", err)
	}
	if err := s.write(1, nil, m.options()...); err != nil {
		t.Fatalf("generation 1: %v", err)
	}
	if err := s.promote(1); err != nil {
		t.Fatalf("live.caddy: %v", err)
	}

	if _, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{.Id}}", "--", caddyImage); err != nil {
		if _, err := docker(ctx, pullTimeout, "pull", "--quiet", "--", caddyImage); err != nil {
			t.Fatalf("pull the Caddy image: %v", err)
		}
	}

	if m == byModule {
		if s.image, err = ingressImage(ctx); err != nil {
			t.Fatalf("image of the ingress: %v", err)
		}
	}

	create := []string{"--label", componentLabel}
	if ipv6 {
		create = append(create, "--ipv6")
	}
	if _, err := s.create(ctx, commandTimeout, "network create", append(create, "--", s.name)...); err != nil {
		t.Fatalf("create the network: %v", err)
	}
	t.Cleanup(func() {
		// The context of the test has ended when the cleanup runs.
		if _, err := docker(context.WithoutCancel(ctx), commandTimeout, "network", "rm", "--", s.name); err != nil {
			t.Errorf("remove the network: %v", err)
		}
	})

	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		if t.Failed() {
			t.Logf("log of the ingress container:\n%s", logTail(ctx, s.name))
		}
		// By name, so that a container whose identifier was not returned
		// is removed as well. The anonymous volumes of the image go with it.
		if _, err := docker(ctx, commandTimeout, "rm", "--force", "--volumes", "--", s.name); err != nil {
			t.Errorf("remove the ingress container: %v", err)
		}
	})
	id, err := s.create(ctx, commandTimeout, "run", "--detach",
		"--name", s.name,
		"--label", componentLabel,
		"--network", s.name,
		"--cpuset-cpus", serverCPUs,
		"--restart", "no",
		"--mount", "type=bind,source="+s.dir+",target="+configDir+",readonly",
		"--", s.image,
		"caddy", "run", "--config", configDir+"/live.caddy", "--adapter", "caddyfile")
	if err != nil {
		t.Fatalf("start the ingress container: %v", err)
	}
	s.ingress = strings.TrimSpace(id)

	deadline := time.Now().Add(startTimeout)
	for {
		err := s.reload(ctx, 1)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the ingress did not accept its generation within %s: %v", startTimeout, err)
		}
		if !sleep(ctx, 200*time.Millisecond) {
			t.Fatalf("interrupted while the ingress started: %v", context.Cause(ctx))
		}
	}
	entry := s.ingress
	if m.relayed() {
		s.startFront(ctx, t)
		entry = s.front
	}
	if err := s.inspect(ctx, entry, ipv6); err != nil {
		t.Fatalf("address for the clients: %v", err)
	}
	return s
}

// buildApp builds the program of the applications for the containers of
// the local Docker daemon, without cgo, so that it needs no library of the
// image it runs in.
func buildApp(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-tags", "integration", "-trimpath", "-o", filepath.Join(dir, "app"), "./app") //nolint:gosec // The arguments are fixed, except a directory that the test created.
	cmd.Env = []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + runtime.GOARCH}
	for _, name := range []string{"PATH", "HOME", "XDG_CACHE_HOME", "TMPDIR", "GOCACHE", "GOMODCACHE", "GOPATH", "GOROOT", "GOFLAGS", "GOPROXY", "GOTOOLCHAIN"} {
		if value, found := os.LookupEnv(name); found {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// startApp starts an application in a container of its own. Its upstream
// alias on the network is its release identifier. The application is not
// ready for the given time after its start.
func (s *server) startApp(ctx context.Context, release string, startup time.Duration) error {
	_, err := s.create(ctx, commandTimeout, "run", "--detach",
		"--name", s.name+"-"+release,
		"--label", componentLabel,
		"--network", s.name,
		"--network-alias", release,
		"--cpuset-cpus", serverCPUs,
		"--restart", "no",
		// The user of the test, so that the test can read and delete the
		// file of the requests.
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--mount", "type=bind,source="+s.program+",target=/harness,readonly",
		"--mount", "type=bind,source="+s.records+",target=/records",
		"--", caddyImage,
		"/harness/app", "-release", release, "-record", "/records/"+release,
		"-slow-shortest", slowShortest.String(), "-slow-longest", slowLongest.String(), "-startup", startup.String())
	return err
}

// stopApp ends an application at once by removing its container with
// force: requests in progress and open connections are cut.
func (s *server) stopApp(ctx context.Context, release string) error {
	_, err := docker(ctx, commandTimeout, "rm", "--force", "--volumes", "--", s.name+"-"+release)
	return err
}

// inspect reads the address of a container on the network of the harness.
// The clients connect to it.
func (s *server) inspect(ctx context.Context, container string, ipv6 bool) error {
	out, err := docker(ctx, commandTimeout, "inspect", "--format", "{{json .NetworkSettings.Networks}}", "--", container)
	if err != nil {
		return err
	}
	var networks map[string]struct{ IPAddress, GlobalIPv6Address string }
	if err := json.Unmarshal([]byte(out), &networks); err != nil {
		return fmt.Errorf("networks of the container: %w", err)
	}
	text := networks[s.name].IPAddress
	if ipv6 {
		text = networks[s.name].GlobalIPv6Address
	}
	s.address, err = netip.ParseAddr(text)
	if err != nil {
		return fmt.Errorf("address of the container %q: %w", text, err)
	}
	return nil
}

// site is one site of a generation: a host name and the address of its
// upstream.
type site struct {
	name     string
	host     string
	upstream string
	// fromFile gives the site the form of the mechanism byFile, whatever
	// the mechanism of the run: Caddy reads the upstream address from the
	// file of the site for each request.
	fromFile bool
}

// write writes generation n with the given sites and options of the
// global section. It follows the outline of docs/design/ingress.md,
// section 2; siteText gives the text of each site.
func (s *server) write(n int, sites []site, options ...string) error {
	dir := filepath.Join("gen", strconv.Itoa(n))
	if err := s.config.MkdirAll(filepath.Join(dir, "sites"), 0o750); err != nil {
		return err
	}
	var global strings.Builder
	for _, option := range append([]string{"persist_config off"}, options...) {
		global.WriteString("\t" + option + "\n")
	}
	main := fmt.Sprintf("# starshift generation %d; operation switchtest; manual changes are overwritten\n{\n%s}\nimport %s/gen/%d/sites/*.caddy\n",
		n, global.String(), configDir, n)
	if err := s.config.WriteFile(filepath.Join(dir, "Caddyfile"), []byte(main), 0o600); err != nil {
		return err
	}
	for _, entry := range sites {
		if err := s.config.WriteFile(filepath.Join(dir, "sites", entry.name+"-switchtest.caddy"), []byte(s.siteText(n, entry)), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// mainFile returns the path of the main file of generation n in the
// container.
func mainFile(n int) string {
	return fmt.Sprintf("%s/gen/%d/Caddyfile", configDir, n)
}

// adapt checks generation n with "caddy adapt" by exec (step A6).
func (s *server) adapt(ctx context.Context, n int) error {
	_, err := docker(ctx, commandTimeout, "exec", "--", s.ingress,
		"caddy", "adapt", "--config", mainFile(n), "--adapter", "caddyfile")
	return err
}

// reload loads generation n with the reload request of the design, by exec
// (step A8). It returns when the command has ended.
func (s *server) reload(ctx context.Context, n int) error {
	_, err := docker(ctx, reloadTimeout, "exec", "--", s.ingress,
		"caddy", "reload", "--config", mainFile(n), "--adapter", "caddyfile")
	return err
}

// promote makes generation n the live one: live.caddy becomes a copy of
// its main file (step A9), and the generations that are no longer kept are
// deleted (step A10). The harness does not flush the files, because it
// measures no restart.
func (s *server) promote(n int) error {
	content, err := s.config.ReadFile(filepath.Join("gen", strconv.Itoa(n), "Caddyfile"))
	if err != nil {
		return err
	}
	if err := s.config.WriteFile("live.caddy.new", content, 0o600); err != nil {
		return err
	}
	if err := s.config.Rename("live.caddy.new", "live.caddy"); err != nil {
		return err
	}
	s.generation = n
	if obsolete := n - keptGenerations - 1; obsolete > 0 {
		return s.config.RemoveAll(filepath.Join("gen", strconv.Itoa(obsolete)))
	}
	return nil
}

// activate makes the given sites the configuration of the ingress, in the
// order of the activation of the design: write, adapt, reload, record. It
// returns the reported time of the switch. The method change calls it for
// the mechanism of the run.
func (s *server) activate(ctx context.Context, sites []site, options ...string) (time.Time, error) {
	n := s.generation + 1
	if err := s.write(n, sites, options...); err != nil {
		return time.Time{}, err
	}
	if err := s.adapt(ctx, n); err != nil {
		return time.Time{}, err
	}
	if err := s.reload(ctx, n); err != nil {
		return time.Time{}, err
	}
	reported := time.Now()
	return reported, s.promote(n)
}

// probe requests the readiness path of an application from inside the
// ingress container (ING-031).
func (s *server) probe(ctx context.Context, upstream string) error {
	_, err := docker(ctx, commandTimeout, "exec", "--", s.ingress,
		"wget", "-q", "-O", "/dev/null", "-T", "5", "http://"+upstream+readyPath)
	return err
}

// inFlight returns the number of requests in flight for each upstream
// address, as the admin endpoint of Caddy reports it (section 8 of the
// design). The endpoint is addressed as 127.0.0.1: with the name localhost
// the wget of the image is refused the connection.
func (s *server) inFlight(ctx context.Context) (map[string]int, error) {
	out, err := docker(ctx, commandTimeout, "exec", "--", s.ingress,
		"wget", "-q", "-O", "-", "-T", "5", "http://"+adminAddress+"/reverse_proxy/upstreams")
	if err != nil {
		return nil, err
	}
	var upstreams []struct {
		Address     string `json:"address"`
		NumRequests int    `json:"num_requests"`
	}
	if err := json.Unmarshal([]byte(out), &upstreams); err != nil {
		return nil, fmt.Errorf("list of upstreams: %w", err)
	}
	counts := make(map[string]int, len(upstreams))
	for _, u := range upstreams {
		counts[u.Address] += u.NumRequests
	}
	return counts, nil
}

// drain waits until the ingress reports no request in flight for the
// address in two readings one second apart, or until the timeout. It
// returns the number of requests still in flight. With the mechanism
// byModule the switch module is asked instead for the container that the
// last switch of the site with the given name replaced, and its first
// answer that no request is left ends the drain (ING-032).
func (s *server) drain(ctx context.Context, name, upstream string, timeout time.Duration) (int, error) {
	if s.mechanism == byModule {
		return s.awaitIdle(ctx, name, timeout)
	}
	deadline := time.Now().Add(timeout)
	zeros, left := 0, 0
	for {
		counts, err := s.inFlight(ctx)
		switch {
		case err != nil:
			// A list that cannot be read lasts the full timeout.
			zeros = 0
		case counts[upstream] == 0:
			zeros++
			left = 0
		default:
			zeros = 0
			left = counts[upstream]
		}
		if zeros == 2 || !time.Now().Before(deadline) {
			return left, nil
		}
		if !sleep(ctx, time.Second) {
			return left, context.Cause(ctx)
		}
	}
}

// writeCertificate writes a self-signed certificate for the two host names
// and its key into the directory tls of the configuration. It returns a
// pool that trusts this certificate and nothing else.
func writeCertificate(config *os.Root) (*x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "starshift switchtest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(7 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{hostA, hostB},
	}
	encoded, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	certificate, err := x509.ParseCertificate(encoded)
	if err != nil {
		return nil, err
	}
	encodedKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := config.Mkdir("tls", 0o750); err != nil {
		return nil, err
	}
	files := map[string]*pem.Block{
		"cert.pem": {Type: "CERTIFICATE", Bytes: encoded},
		"key.pem":  {Type: "PRIVATE KEY", Bytes: encodedKey},
	}
	for name, block := range files {
		if err := config.WriteFile(filepath.Join("tls", name), pem.EncodeToMemory(block), 0o600); err != nil {
			return nil, err
		}
	}
	pool := x509.NewCertPool()
	pool.AddCert(certificate)
	return pool, nil
}
