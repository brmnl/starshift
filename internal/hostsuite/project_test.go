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

// The ports of the server on which the ingress of the suite listens.
const (
	httpPort  = "18080"
	httpsPort = "18443"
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
	p := emptyProject(t, s, account)
	p.configure(t, "")
	return p
}

// emptyProject creates the folders of a project without a configuration.
func emptyProject(t *testing.T, s *server, account string) *project {
	t.Helper()
	p := &project{server: s, account: account, folders: t.TempDir()}
	for _, name := range []string{"home", "run", "state", "project"} {
		if err := os.Mkdir(filepath.Join(p.folders, name), 0o700); err != nil {
			t.Fatalf("folders of the project: %v", err)
		}
	}
	return p
}

// sibling creates a further project on the same server, which trusts the
// host key and knows the engine as p does. services is the text of the
// configuration that follows the inventory.
func (p *project) sibling(t *testing.T, name, services string) *project {
	t.Helper()
	other := emptyProject(t, p.server, p.account)
	if err := os.CopyFS(filepath.Join(other.folders, "project", ".starshift"), os.DirFS(filepath.Join(p.folders, "project", ".starshift"))); err != nil {
		t.Fatalf("trust of the project %s: %v", name, err)
	}
	other.declare(t, name, services)
	return other
}

// declare writes the configuration of a sibling.
func (p *project) declare(t *testing.T, name, services string) {
	t.Helper()
	p.file(t, "starshift.yaml", p.head(name)+p.inventory()+services)
}

// file writes a file of the project.
func (p *project) file(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.folders, "project", name), []byte(content), 0o600); err != nil {
		t.Fatalf("file %s of the project: %v", name, err)
	}
}

// head is the beginning of a configuration.
func (p *project) head(name string) string {
	return "version: 1\nproject: " + name + "\nregistry:\n  server: " + registryAddress + "\nimage: shop/app\n"
}

// inventory is the part of a configuration that names the one server.
func (p *project) inventory() string {
	return "servers:\n  web1:\n    host: \"" + p.server.address + "\"\n    user: " + p.account + "\n    port: " + strconv.Itoa(p.server.port) +
		"\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + filepath.Join(p.server.dir, "identity") + "\n"
}

// configure writes the configuration: the one server and the service web
// with a route over HTTP. ingress is the reference of the image of the
// ingress with its digest, or empty. The ingress publishes its ports on
// every address of the server, which is the default. The ports are not 80
// and 443, because a process of a hosted runner can hold port 443 of a
// loopback address, and the engine then cannot publish that port on every
// address (F-3007). confineUplink keeps others away from them.
func (p *project) configure(t *testing.T, ingress string) {
	t.Helper()
	var b strings.Builder
	b.WriteString(p.head("shop"))
	b.WriteString("ingress:\n  bind: public\n  http_port: " + httpPort + "\n  https_port: " + httpsPort + "\n")
	if ingress != "" {
		b.WriteString("  image: " + ingress + "\n")
	}
	b.WriteString(p.inventory())
	b.WriteString("services:\n  web:\n    port: 8080\n    stop_timeout: 2s\n    health:\n      path: /ready\n      readiness_timeout: 30s\n" +
		"    routes:\n      - hosts: [" + webHost + "]\n        tls: \"off\"\n")
	p.file(t, "starshift.yaml", b.String())
}

// command returns the command that runs the binary with arguments. A
// folder in first stands before the entries of PATH.
func (p *project) command(ctx context.Context, first string, args ...string) *exec.Cmd {
	path := os.Getenv("PATH")
	if first != "" {
		path = first + string(os.PathListSeparator) + path
	}
	process := exec.CommandContext(ctx, filepath.Join(p.server.dir, "starshift"), append(args, "--ssh-profile", "isolated")...) //nolint:gosec // The program is the binary that was built for the suite.
	process.Dir = filepath.Join(p.folders, "project")
	process.Env = []string{
		"PATH=" + path,
		"HOME=" + filepath.Join(p.folders, "home"),
		"XDG_RUNTIME_DIR=" + filepath.Join(p.folders, "run"),
		"XDG_STATE_HOME=" + filepath.Join(p.folders, "state"),
	}
	return process
}

// starshift runs the binary and returns its streams. The test ends when
// the exit class is not the wanted one.
func (p *project) starshift(ctx context.Context, t *testing.T, wantClass int, args ...string) (stdout, stderr string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var out, diagnostics strings.Builder
	process := p.command(ctx, "", args...)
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
