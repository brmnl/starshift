//go:build hostsuite

package hostsuite

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// project is a project folder on the machine of the tests, with the folders
// of an account of its own, in which the built binary runs as a process.
type project struct {
	server *server
	// account is the account with which starshift reaches the server.
	account string
	folders string
}

// newProject creates the folders and writes a configuration that names no
// image of the ingress.
func newProject(t *testing.T, s *server, account string) *project {
	t.Helper()
	p := &project{server: s, account: account, folders: t.TempDir()}
	for _, name := range []string{"home", "run", "state", "project"} {
		if err := os.Mkdir(filepath.Join(p.folders, name), 0o700); err != nil {
			t.Fatalf("folders of the project: %v", err)
		}
	}
	p.configure(t, "")
	return p
}

// configure writes the configuration: the one server and the service web
// with a route over HTTP. ingress is the reference of the image of the
// ingress with its digest, or empty. The ingress binds the address of the
// server alone: a hosted runner offers no service to others, and a process
// of the runner can hold port 443 of another loopback address (F-3007).
func (p *project) configure(t *testing.T, ingress string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("version: 1\nproject: shop\nregistry:\n  server: " + registryAddress + "\nimage: shop/app\n")
	b.WriteString("ingress:\n  bind: [\"" + p.server.address + "\"]\n")
	if ingress != "" {
		b.WriteString("  image: " + ingress + "\n")
	}
	b.WriteString("servers:\n  web1:\n    host: \"" + p.server.address + "\"\n    user: " + p.account + "\n    port: " + strconv.Itoa(p.server.port) +
		"\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + filepath.Join(p.server.dir, "identity") + "\n")
	b.WriteString("services:\n  web:\n    port: 8080\n    stop_timeout: 2s\n    health:\n      path: /ready\n      readiness_timeout: 30s\n" +
		"    routes:\n      - hosts: [" + webHost + "]\n        tls: \"off\"\n")
	if err := os.WriteFile(filepath.Join(p.folders, "project", "starshift.yaml"), []byte(b.String()), 0o600); err != nil {
		t.Fatalf("configuration of the project: %v", err)
	}
}

// starshift runs the binary and returns its streams. The test ends when
// the exit class is not the wanted one.
func (p *project) starshift(ctx context.Context, t *testing.T, wantClass int, args ...string) (stdout, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var out, diagnostics strings.Builder
	process := exec.CommandContext(ctx, filepath.Join(p.server.dir, "starshift"), append(args, "--ssh-profile", "isolated")...) //nolint:gosec // The program is the binary that was built for the suite.
	process.Dir = filepath.Join(p.folders, "project")
	process.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + filepath.Join(p.folders, "home"),
		"XDG_RUNTIME_DIR=" + filepath.Join(p.folders, "run"),
		"XDG_STATE_HOME=" + filepath.Join(p.folders, "state"),
	}
	process.Stdout, process.Stderr = &out, &diagnostics
	start := time.Now()
	err := process.Run()
	class := process.ProcessState.ExitCode()
	t.Logf("$ starshift %s\nexit class %d after %s\n--- standard output ---\n%s--- standard error ---\n%s", strings.Join(args, " "), class, time.Since(start).Round(time.Millisecond), out.String(), diagnostics.String())
	if class != wantClass {
		t.Fatalf("starshift %s: got the exit class %d and error %v, want %d", strings.Join(args, " "), class, err, wantClass)
	}
	return out.String(), diagnostics.String()
}

// trust records the host key of the server in the project.
func (p *project) trust(ctx context.Context, t *testing.T) {
	t.Helper()
	p.starshift(ctx, t, 0, "server", "trust", "--fingerprint", p.server.fingerprint(t))
}

// item returns the result of an item of the text that "server check"
// prints, and the lines that belong to it.
func item(text, id string) (result, details string) {
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != id {
			continue
		}
		end := index + 1
		for end < len(lines) && strings.HasPrefix(lines[end], "        ") {
			end++
		}
		return fields[0], strings.Join(lines[index+1:end], "\n")
	}
	return "", ""
}
