//go:build integration

package testserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/state"
	"github.com/brmnl/starshift/internal/testserver"
)

const (
	// settleTimeout bounds the wait for a daemon that loads its settings
	// again or starts again.
	settleTimeout = time.Minute

	// The settings file of the daemon of a test server, the file with its
	// process identifier, and the directory of the certificate authorities
	// of registries.
	settingsFile = "/etc/docker/daemon.json"
	daemonPID    = "/run/docker.pid"
	trustDir     = "/etc/docker/certs.d"

	// The security options of a daemon with its default settings, and the
	// option that user namespace remapping adds (F-950).
	optionSeccomp   = "name=seccomp,profile=builtin"
	optionCgroupNS  = "name=cgroupns"
	optionUserNS    = "name=userns"
	insecureAddress = "registry.example.com:5000"
	insecureRange   = "10.1.0.0/16"
)

// loopbackRanges returns the ranges that a daemon lists as insecure
// registries when its settings name none (F-951).
func loopbackRanges() []string { return []string{"127.0.0.0/8", "::1/128"} }

// names collects the names of the test servers and registries of a test,
// which start in subtests that run at the same time.
type names struct {
	mu   sync.Mutex
	list []string
}

func (n *names) add(name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.list = append(n.list, name)
}

func (n *names) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.list)
}

// machine runs one command of the docker program of the machine and
// returns its standard output. No shell is involved. input is the standard
// input of the command, or empty.
func machine(ctx context.Context, input string, arguments ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", arguments...) //nolint:gosec // The program has a fixed name, and the arguments are constants and names of test servers.
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		return "", errors.Join(err, errors.New(strings.TrimSpace(stderr.String())))
	}
	return stdout.String(), nil
}

// nothingLeft fails the test when an object with one of the names still
// exists on the Docker Engine of the machine. It is registered before the
// test servers are started and so runs after they were removed.
func nothingLeft(t *testing.T, started *names) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		for _, name := range started.all() {
			filter := "name=^" + name + "$"
			listings := map[string][]string{
				"container": {"container", "ls", "--all", "--filter", filter, "--format", "{{.Names}}"},
				"network":   {"network", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"volume":    {"volume", "ls", "--filter", filter, "--format", "{{.Name}}"},
				"image":     {"image", "ls", "--filter", "reference=" + name, "--format", "{{.Repository}}"},
			}
			for kind, arguments := range listings {
				found, err := machine(ctx, "", arguments...)
				if err != nil {
					t.Errorf("list the %ss named %s: got %v, want a listing", kind, name, err)
					continue
				}
				if strings.TrimSpace(found) != "" {
					t.Errorf("%s named %s: got %q after the test, want none left", kind, name, strings.TrimSpace(found))
				}
			}
		}
		if !t.Failed() {
			t.Logf("no container, network, volume or image of %q is left", started.all())
		}
	})
}

// registryConfig is what a daemon states about registries (F-951).
type registryConfig struct {
	InsecureRegistryCIDRs []string
	IndexConfigs          map[string]struct {
		Name   string
		Secure bool
	}
}

// insecure returns the registries that the daemon reaches without verified
// TLS, in their order as text.
func (c registryConfig) insecure() []string {
	var listed []string
	for _, index := range c.IndexConfigs {
		if !index.Secure {
			listed = append(listed, index.Name)
		}
	}
	slices.Sort(listed)
	return listed
}

// registriesOf returns what the daemon of a test server states about
// registries.
func registriesOf(ctx context.Context, t *testing.T, server *testserver.Server) registryConfig {
	t.Helper()
	var config registryConfig
	if err := json.Unmarshal([]byte(server.Docker(ctx, t, "info", "--format", "{{json .RegistryConfig}}")), &config); err != nil {
		t.Fatalf("decode the registry settings of the daemon: %v", err)
	}
	return config
}

// checkSetUp checks that SetUp leaves the file VERSION as step 7 of the
// setup script writes it for the engine of the server, and that the
// account of the tests reads it.
func checkSetUp(ctx context.Context, t *testing.T, server *testserver.Server, c *client) {
	t.Helper()
	// A second call writes the same file again.
	server.SetUp(ctx, t)
	server.SetUp(ctx, t)
	identity := strings.TrimSpace(server.Docker(ctx, t, "info", "--format", "{{.ID}}"))
	if identity == "" {
		t.Fatalf("got no identity of the engine, want one")
	}
	file := "/var/lib/starshift/" + state.VersionFile
	// The text of step 7 of the setup script.
	want := "{\n  \"format\": 1,\n  \"min_tool\": \"1.0\",\n  \"engine_id\": \"" + identity + "\"\n}\n"
	if got := server.Exec(ctx, t, "cat", "--", file); got != want {
		t.Errorf("content of the file VERSION: got %q, want %q", got, want)
	}
	if got := strings.TrimSpace(server.Exec(ctx, t, "stat", "--format", "%U %G %a", "--", file)); got != "root docker 660" {
		t.Errorf("owner, group and mode of the file VERSION: got %q, want %q", got, "root docker 660")
	}
	read := c.script(ctx, t, "cat /var/lib/starshift/VERSION\n")
	version, err := state.DecodeVersion(state.VersionFile, []byte(read))
	if err != nil || version.Format != state.Format || version.MinTool != state.MinTool || version.EngineID != identity {
		t.Errorf("file VERSION as the account reads it: got %+v and %v, want the format %d, the minimum version %s and the engine %s", version, err, state.Format, state.MinTool, identity)
	}
	if got := strings.TrimSpace(server.Exec(ctx, t, "stat", "--format", "%U %G %a", "--", "/var/lib/starshift/locks")); got != "root docker 2770" {
		t.Errorf("directory of the lock files after SetUp: got %q, want %q", got, "root docker 2770")
	}
}

// checkRegistry starts a registry for the server, and for a second test
// server with the engine at the version second when one is named, and
// checks what a test relies on: the engine of every server reaches and
// trusts the registry and pulls what Publish pushed, by digest and by tag,
// and no server lists the registry as insecure.
func checkRegistry(ctx context.Context, t *testing.T, started *names, c *client, server *testserver.Server, second string) {
	t.Helper()
	servers := []*testserver.Server{server}
	if second != "" {
		other := testserver.Start(ctx, t, second)
		started.add(other.Name())
		servers = append(servers, other)
	}
	began := time.Now()
	registry := testserver.StartRegistry(ctx, t, servers...)
	started.add(registry.Name())
	t.Logf("the registry for %d test servers started in %s", len(servers), time.Since(began).Round(time.Millisecond))
	if registry.Address != registry.Name()+":5000" || !strings.HasPrefix(registry.Name(), "starshift-test-") {
		t.Errorf("got the address %q and the name %q, want the name with the prefix of the fixture and the port 5000", registry.Address, registry.Name())
	}
	// The registry keeps its images in memory and has no volume.
	mounts, err := machine(ctx, "", "container", "inspect", "--format", "{{range .Mounts}}{{.Type}} {{end}}", "--", registry.Name())
	if err != nil || strings.TrimSpace(mounts) != "tmpfs" {
		t.Errorf("mounts of the container of the registry: got %q and %v, want one file system in memory", mounts, err)
	}

	repository := registry.Address + "/shop/web"
	before := server.Docker(ctx, t, "image", "ls", "--all", "--quiet", "--no-trunc")
	first := registry.Publish(ctx, t, "shop/web", "1")
	changed := registry.Publish(ctx, t, "shop/web", "2", "LABEL build=2", "HEALTHCHECK --start-period=5s CMD /usr/bin/true")
	digest := regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	if !digest.MatchString(first) || !digest.MatchString(changed) || first == changed {
		t.Fatalf("digests of two images with different instructions: got %q and %q, want two different digests", first, changed)
	}
	if after := server.Docker(ctx, t, "image", "ls", "--all", "--quiet", "--no-trunc"); after != before {
		t.Errorf("images of the engine after Publish: got %q, want %q as before", after, before)
	}

	for _, s := range servers {
		// By digest and by tag. A pull that fails ends the test.
		s.Docker(ctx, t, "image", "pull", "--quiet", "--", repository+"@"+first)
		s.Docker(ctx, t, "image", "pull", "--quiet", "--", repository+":2")
		// F-959: the engine lists the reference of an image that was
		// pulled by digest among its tags and among its digests.
		pinned := `["` + repository + "@" + first + `"]`
		if listed := strings.TrimSpace(s.Docker(ctx, t, "image", "inspect", "--format", "{{.Id}} {{json .RepoTags}} {{json .RepoDigests}}", "--", repository+"@"+first)); listed != first+" "+pinned+" "+pinned {
			t.Errorf("image pulled by its digest on %s: got %q, want the digest as its identifier and the reference as its one tag and its one digest", s.EngineVersion, listed)
		}
		inspected := s.Docker(ctx, t, "image", "inspect", "--format", `{{json .RepoDigests}} {{index .Config.Labels "build"}} {{json .Config.Healthcheck}}`, "--", repository+":2")
		// F-954: the health check of the instruction, with the one option
		// that it names.
		if want := `["` + repository + "@" + changed + `"] 2 {"Test":["CMD-SHELL","/usr/bin/true"],"StartPeriod":5000000000}`; strings.TrimSpace(inspected) != want {
			t.Errorf("image pulled by its tag on %s: got %q, want %q", s.EngineVersion, inspected, want)
		}
		// The image holds programs that run.
		if out := s.Docker(ctx, t, "container", "run", "--rm", "--env", "PUBLISHED=yes", "--", repository+"@"+first, "/usr/bin/env"); !strings.Contains(out, "PUBLISHED=yes\n") {
			t.Errorf("output of a container of the published image on %s: got %q, want the variable in it", s.EngineVersion, out)
		}
		// IMG-004: the registry is reached with verified TLS.
		config := registriesOf(ctx, t, s)
		if listed := config.insecure(); len(listed) != 0 || !slices.Equal(config.InsecureRegistryCIDRs, loopbackRanges()) {
			t.Errorf("insecure registries of the engine %s: got %q and the ranges %q, want none and the loopback ranges %q", s.EngineVersion, listed, config.InsecureRegistryCIDRs, loopbackRanges())
		}
	}

	// F-954: an image without a health check states none, and one whose
	// health check is switched off states the test NONE.
	registry.Publish(ctx, t, "shop/web", "3", "HEALTHCHECK NONE")
	server.Docker(ctx, t, "image", "pull", "--quiet", "--", repository+":3")
	for reference, want := range map[string]string{repository + "@" + first: "null", repository + ":3": `{"Test":["NONE"]}`} {
		if got := strings.TrimSpace(server.Docker(ctx, t, "image", "inspect", "--format", "{{json .Config.Healthcheck}}", "--", reference)); got != want {
			t.Errorf("health check of the image %s: got %s, want %s", reference, got, want)
		}
	}

	// An image index names the platform of its image, and the engine pulls
	// the image through it.
	index := registry.PublishIndex(ctx, t, "shop/web", "index", "1")
	if !digest.MatchString(index) || index == first {
		t.Fatalf("digest of the image index: got %q, want a digest other than %q of its image", index, first)
	}
	server.Docker(ctx, t, "image", "pull", "--quiet", "--", repository+"@"+index)
	if id := strings.TrimSpace(server.Docker(ctx, t, "image", "inspect", "--format", "{{.Id}}", "--", repository+"@"+index)); id != index {
		t.Errorf("identifier of the image that was pulled through the index: got %q, want the digest %q of the index", id, index)
	}
	status, content := c.request(ctx, t, http.MethodGet, "/distribution/"+repository+":index/json", "", "")
	if status != http.StatusOK || !strings.Contains(string(content), index) || !strings.Contains(string(content), `"os":"linux"`) {
		t.Errorf("what the engine states about the image index: got the status %d and %s, want its digest and its platform", status, content)
	}

	// F-957: the engine reads the directory of the certificate authority
	// for each request. Without it the registry is not trusted, and with
	// it again it is, without a restart in between.
	directory := trustDir + "/" + registry.Address
	const held = "/root/held-authority"
	server.Exec(ctx, t, "mv", "--", directory, held)
	status, content = c.request(ctx, t, http.MethodGet, "/distribution/"+repository+":1/json", "", "")
	if message := messageOf(t, content); status != http.StatusInternalServerError || !strings.HasSuffix(message, "tls: failed to verify certificate: x509: certificate signed by unknown authority") {
		t.Errorf("request to the registry without its certificate authority: got the status %d and %q, want 500 and a certificate that cannot be verified", status, message)
	}
	server.Exec(ctx, t, "mv", "--", held, directory)
	if status, content = c.request(ctx, t, http.MethodGet, "/distribution/"+repository+":1/json", "", ""); status != http.StatusOK || !strings.Contains(string(content), first) {
		t.Errorf("request to the registry with its certificate authority again: got the status %d and %s, want the digest %s", status, content, first)
	}
}

// settle waits until the daemon of a test server states what the condition
// accepts, and returns what it stated last.
func settle(ctx context.Context, t *testing.T, server *testserver.Server, format string, accepted func(output string) bool) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	for {
		output, err := machine(ctx, "", "container", "exec", "--", server.Name(), "docker", "info", "--format", format)
		if err == nil && accepted(output) {
			return output
		}
		select {
		case <-ctx.Done():
			t.Fatalf("daemon of the test server: got %q and %v within %s, want the settings loaded", output, err, settleTimeout)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// writeSettings writes the settings file of the daemon of a test server.
func writeSettings(ctx context.Context, t *testing.T, server *testserver.Server, settings string) {
	t.Helper()
	if _, err := machine(ctx, settings, "container", "exec", "--interactive", "--", server.Name(), "install", "--mode", "0644", "--", "/dev/stdin", settingsFile); err != nil {
		t.Fatalf("write the settings of the daemon: %v", err)
	}
}

// checkInsecure records how a daemon lists a registry and an address range
// of its setting insecure-registries (F-951). The daemon loads the setting
// without a restart. The two versions of the engine differ: 29.8.2 lists
// the loopback ranges beside the entries of the setting, and 29.10.2 lists
// them only while the setting is absent. The check leaves the setting
// empty; the daemon has its default settings again after its next start.
func checkInsecure(ctx context.Context, t *testing.T, server *testserver.Server) {
	t.Helper()
	const format = "{{json .RegistryConfig}}"
	reload := func(settings string, accepted func(config registryConfig) bool) registryConfig {
		writeSettings(ctx, t, server, settings)
		// The daemon reads its settings again on this signal.
		server.Exec(ctx, t, "kill", "-HUP", strings.TrimSpace(server.Exec(ctx, t, "cat", "--", daemonPID)))
		var config registryConfig
		settle(ctx, t, server, format, func(output string) bool {
			config = registryConfig{}
			return json.Unmarshal([]byte(output), &config) == nil && accepted(config)
		})
		return config
	}
	withEntries, withoutEntries := []string{insecureRange}, []string(nil)
	if server.EngineVersion == testserver.EngineMinimum {
		withEntries, withoutEntries = append(withEntries, loopbackRanges()...), loopbackRanges()
	}
	config := reload(`{"insecure-registries":["`+insecureAddress+`","`+insecureRange+`"]}`, func(config registryConfig) bool {
		return len(config.insecure()) != 0
	})
	if listed := config.insecure(); !slices.Equal(listed, []string{insecureAddress}) || !slices.Equal(config.InsecureRegistryCIDRs, withEntries) {
		t.Errorf("insecure registries with the setting: got %q and the ranges %q, want %q and %q", listed, config.InsecureRegistryCIDRs, []string{insecureAddress}, withEntries)
	}
	// Settings without the key change nothing on a reload, so the key is
	// written with an empty list.
	config = reload(`{"insecure-registries":[]}`, func(config registryConfig) bool { return len(config.insecure()) == 0 })
	if !slices.Equal(config.InsecureRegistryCIDRs, withoutEntries) {
		t.Errorf("insecure registries with the empty setting: got the ranges %q, want %q", config.InsecureRegistryCIDRs, withoutEntries)
	}
}

// checkRemapping records the security options that a daemon lists with
// its default settings and with user namespace remapping (F-950). The
// daemon takes that setting at its start only, so the test server is
// started again: its SSH server then answers on another port, and nothing
// after this check may log in.
func checkRemapping(ctx context.Context, t *testing.T, server *testserver.Server) {
	t.Helper()
	const format = "{{json .SecurityOptions}}"
	options := func(output string) []string {
		var listed []string
		if err := json.Unmarshal([]byte(output), &listed); err != nil {
			return nil
		}
		return listed
	}
	if got, want := options(server.Docker(ctx, t, "info", "--format", format)), []string{optionSeccomp, optionCgroupNS}; !slices.Equal(got, want) {
		t.Errorf("security options with the default settings: got %q, want %q", got, want)
	}
	if config := registriesOf(ctx, t, server); len(config.insecure()) != 0 {
		t.Fatalf("insecure registries before the restart: got %q, want none", config.insecure())
	}
	writeSettings(ctx, t, server, `{"userns-remap":"default"}`)
	if _, err := machine(ctx, "", "container", "restart", "--", server.Name()); err != nil {
		t.Fatalf("start the test server again: %v", err)
	}
	got := options(settle(ctx, t, server, format, func(output string) bool { return options(output) != nil }))
	if want := []string{optionSeccomp, optionUserNS, optionCgroupNS}; !slices.Equal(got, want) {
		t.Errorf("security options with user namespace remapping: got %q, want %q", got, want)
	}
	// A daemon that starts without the setting insecure-registries lists
	// the loopback ranges, at both versions.
	if config := registriesOf(ctx, t, server); !slices.Equal(config.InsecureRegistryCIDRs, loopbackRanges()) {
		t.Errorf("insecure registries of a daemon that started without the setting: got the ranges %q, want %q", config.InsecureRegistryCIDRs, loopbackRanges())
	}
}
