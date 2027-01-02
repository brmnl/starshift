//go:build integration

package switchtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/testserver"
)

// imageConfig is what the Docker Engine reports of an image.
type imageConfig struct {
	Architecture string `json:"Architecture"`
	Os           string `json:"Os"`
	Size         int64  `json:"Size"`
	Config       struct {
		User       string            `json:"User"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
		WorkingDir string            `json:"WorkingDir"`
		Env        []string          `json:"Env"`
		Labels     map[string]string `json:"Labels"`
		Exposed    map[string]any    `json:"ExposedPorts"`
	} `json:"Config"`
}

// TestIngressImage checks the image of the ingress that envImage names: what
// the image states of itself, the modules of its program, the programs that
// starshift runs in the ingress container, and its start under the safety
// settings of the ingress container, with a route of the switch module. It
// runs when the variable names an image.
//
// Spec: DST-043, ING-003
func TestIngressImage(t *testing.T) {
	image := os.Getenv(envImage)
	if image == "" {
		t.Skipf("the check runs on request: set %s to an image that \"make ingress-image\" built", envImage)
	}
	ctx := t.Context()

	out, err := docker(ctx, commandTimeout, "image", "inspect", "--format", "{{json .}}", "--", image)
	if err != nil {
		t.Fatalf("inspect the image: %v", err)
	}
	var config imageConfig
	if err := json.Unmarshal([]byte(out), &config); err != nil {
		t.Fatalf("description of the image: %v", err)
	}
	t.Logf("image %s: %s/%s, size %.1f MB as the Docker Engine reports it", image, config.Os, config.Architecture, float64(config.Size)/1e6)

	t.Run("statements_of_the_image", func(t *testing.T) {
		// The official image names no user, no entry point and this
		// command; starshift names the user and the configuration file.
		if config.Config.User != "" || len(config.Config.Entrypoint) != 0 {
			t.Errorf("user %q and entry point %q: want none, as in the official image", config.Config.User, config.Config.Entrypoint)
		}
		if got, want := strings.Join(config.Config.Cmd, " "), "caddy run --config /etc/caddy/Caddyfile --adapter caddyfile"; got != want {
			t.Errorf("command: got %q, want %q", got, want)
		}
		if got := config.Config.WorkingDir; got != "/srv" {
			t.Errorf("working directory: got %q, want %q", got, "/srv")
		}
		for _, variable := range []string{"XDG_CONFIG_HOME=/config", "XDG_DATA_HOME=/data"} {
			if !strings.Contains(" "+strings.Join(config.Config.Env, " ")+" ", " "+variable+" ") {
				t.Errorf("environment: got %q, want %s", config.Config.Env, variable)
			}
		}
		for _, port := range []string{"80/tcp", "443/tcp", "443/udp", "2019/tcp"} {
			if _, found := config.Config.Exposed[port]; !found {
				t.Errorf("exposed ports: got %v, want %s among them", config.Config.Exposed, port)
			}
		}
		for _, label := range []string{"title", "description", "source", "licenses", "version", "created"} {
			if config.Config.Labels["org.opencontainers.image."+label] == "" {
				t.Errorf("label org.opencontainers.image.%s: got none, want a value", label)
			}
		}
	})

	t.Run("modules_of_the_program", func(t *testing.T) {
		version, err := docker(ctx, commandTimeout, "run", "--rm", "--network", "none", "--", image, "caddy", "version")
		if err != nil || !strings.HasPrefix(version, "v2.") {
			t.Errorf("caddy version: got %q and error %v, want a version of Caddy 2", version, err)
		}
		modules, err := docker(ctx, commandTimeout, "run", "--rm", "--network", "none", "--", image, "caddy", "list-modules")
		if err != nil {
			t.Fatalf("caddy list-modules: %v", err)
		}
		for _, module := range []string{"http.handlers.starshift", "admin.api.starshift", "http.handlers.reverse_proxy"} {
			if !strings.Contains(modules, module+"\n") {
				t.Errorf("modules of the program: got no %s, want it", module)
			}
		}
		// The switch module is the only addition to the distribution.
		if !strings.Contains(modules, "Non-standard modules: 2") {
			t.Errorf("modules of the program: want the two modules of the switch module as the only ones outside the distribution:\n%s", modules[max(0, len(modules)-200):])
		}
		t.Logf("caddy version: %s", strings.TrimSpace(version))
	})

	// The container runs under the safety settings of ING-008, with the
	// mounts of ING-006, on a network of its own that has no way out.
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	name := namePrefix + "image-" + hex.EncodeToString(suffix)
	directory := t.TempDir()
	files := map[string]string{
		"live.caddy": "# starshift generation 1; operation image check\n{\n\tpersist_config off\n\tskip_install_trust\n\torder starshift before reverse_proxy\n\tstarshift {\n\t\tline 1\n\t}\n}\n" +
			"http://shop.test:80 {\n\tstarshift shop-production web\n\treverse_proxy {starshift.upstream}:8080\n}\n" +
			"https://shop.test:443 {\n\ttls internal\n\trespond \"bound\"\n}\n",
		"upstreams/shop-production/web": "web-r1-k3x9\n",
	}
	for file, content := range files {
		path := filepath.Join(directory, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // The user of the container reads the directory.
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil { //nolint:gosec // The user of the container reads the file.
			t.Fatal(err)
		}
	}
	if err := os.Chmod(directory, 0o755); err != nil { //nolint:gosec // The user of the container reads the directory.
		t.Fatal(err)
	}
	if _, err := testserver.Create(ctx, t, commandTimeout, "network create", "--internal", "--label", componentLabel, "--", name); err != nil {
		t.Fatalf("create the network: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.WithoutCancel(ctx)
		if t.Failed() {
			t.Logf("log of the container:\n%s", logTail(ctx, name))
		}
		if _, err := docker(ctx, commandTimeout, "rm", "--force", "--volumes", "--", name); err != nil {
			t.Errorf("remove the container: %v", err)
		}
		if _, err := docker(ctx, commandTimeout, "network", "rm", "--", name); err != nil {
			t.Errorf("remove the network: %v", err)
		}
	})
	_, err = testserver.Create(ctx, t, commandTimeout, "run", "--detach",
		"--name", name,
		"--label", componentLabel,
		"--network", name,
		"--restart", "no",
		"--user", "10001:10001",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only",
		"--pids-limit", "4096",
		"--sysctl", "net.ipv4.ip_unprivileged_port_start=0",
		"--tmpfs", "/tmp",
		"--mount", "type=volume,target=/data",
		"--mount", "type=volume,target=/config",
		"--mount", "type=bind,source="+directory+",target="+configDir+",readonly",
		"--", image,
		"caddy", "run", "--config", configDir+"/live.caddy", "--adapter", "caddyfile")
	if err != nil {
		t.Fatalf("start the container under the safety settings: %v", err)
	}
	exec := func(args ...string) (string, error) {
		return docker(ctx, commandTimeout, append([]string{"exec", "--", name}, args...)...)
	}
	var state string
	for deadline := time.Now().Add(startTimeout); ; {
		if state, err = exec("wget", "-q", "-O", "-", "-T", "5", "http://"+adminAddress+"/starshift/state"); err == nil {
			break
		}
		if time.Now().After(deadline) || !sleep(ctx, 200*time.Millisecond) {
			t.Fatalf("the switch module did not answer within %s: %v", startTimeout, err)
		}
	}

	t.Run("start_under_the_safety_settings", func(t *testing.T) {
		var answer struct {
			Module struct {
				Line int `json:"line"`
			} `json:"module"`
			Directory string `json:"directory"`
			Services  []struct {
				App     string        `json:"app"`
				Service string        `json:"service"`
				Current *moduleTarget `json:"current"`
			} `json:"services"`
		}
		if err := json.Unmarshal([]byte(state), &answer); err != nil {
			t.Fatalf("state of the module: %v in %s", err, state)
		}
		if answer.Module.Line != moduleLine || answer.Directory != configDir+"/"+pointerDir || len(answer.Services) != 1 ||
			answer.Services[0].Current == nil || answer.Services[0].Current.Upstream != "web-r1-k3x9" {
			t.Errorf("state of the module: got %s, want line %d and the service with the target of its pointer file", state, moduleLine)
		}
		if id, err := exec("id", "-u"); err != nil || strings.TrimSpace(id) != "10001" {
			t.Errorf("user of the container: got %q and error %v, want 10001", id, err)
		}
		// Port 443 is bound, with a certificate that Caddy issued into the
		// data volume, and no other port of the test is. Port 80 is bound
		// and forwards through the switch module to a container that does
		// not exist, which the reverse proxy answers with status 502.
		if _, err := exec("nc", "-z", "-w", "5", "127.0.0.1", "443"); err != nil {
			t.Errorf("connection to port 443: %v", err)
		}
		if _, err := exec("nc", "-z", "-w", "5", "127.0.0.1", "8443"); err == nil {
			t.Errorf("connection to port 8443: got one, want none, because nothing listens there")
		}
		if _, err := exec("wget", "-q", "-O", "-", "-T", "10", "--header", "Host: shop.test", "http://127.0.0.1:80/"); err == nil || !strings.Contains(err.Error(), "502") {
			t.Errorf("request on port 80: got error %v, want status 502 of the reverse proxy", err)
		}
		// The root file system cannot be written.
		if _, err := exec("touch", "/usr/bin/probe"); err == nil {
			t.Errorf("write to the root file system: got no error, want one")
		}
	})

	t.Run("programs_that_starshift_runs", func(t *testing.T) {
		// ING-003: cmp, a sync that accepts file operands, a wget that can
		// make an HTTP request, and rm. The request of wget was made above.
		if _, err := exec("cmp", configDir+"/live.caddy", configDir+"/live.caddy"); err != nil {
			t.Errorf("cmp: %v", err)
		}
		if _, err := exec("touch", "/tmp/probe"); err != nil {
			t.Errorf("touch: %v", err)
		}
		if _, err := exec("sync", "/tmp/probe"); err != nil {
			t.Errorf("sync with a file operand: %v", err)
		}
		if _, err := exec("rm", "/tmp/probe"); err != nil {
			t.Errorf("rm: %v", err)
		}
		// The image holds no tool that the official image does not hold.
		for _, program := range []string{"go", "git", "gcc", "xcaddy"} {
			if out, err := exec("which", program); err == nil {
				t.Errorf("program %s: got %q, want it absent", program, strings.TrimSpace(out))
			}
		}
	})

	t.Run("certificate_authorities", func(t *testing.T) {
		// The base image holds the bundle of the certificate authorities,
		// which Caddy reads for the connections that it opens; no package
		// is installed on it (DST-043, F-1260).
		out, err := exec("grep", "-c", "BEGIN CERTIFICATE", "/etc/ssl/certs/ca-certificates.crt")
		if count := strings.TrimSpace(out); err != nil || count == "0" {
			t.Errorf("bundle of certificate authorities: got %q certificates and error %v, want the bundle of the base image", count, err)
		}
	})
}
