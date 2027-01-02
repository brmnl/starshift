//go:build integration

package cli

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// The values of the secrets of the test of secret files. None is a
// credential.
const (
	fileKey   = "api-key-of-the-integration-test-7b1c2d"
	fileToken = "file-token-of-the-integration-test\nwith a second line\n" //nolint:gosec // The value is an example of a test, and no credential.
)

// fileBundle is a binary value with NUL bytes and bytes that are no UTF-8.
const fileBundle = "bundle\x00of\xffthe\x00test-\x01\x80\x01\x80\x01\x80\x01\x80\x01\x80\x01\x80\x01\x80\x01\x80"

// secretFilesConfiguration returns a configuration with the service web,
// which runs the image of a version and receives three secrets as files
// and one in its environment.
func secretFilesConfiguration(p *deployProject) string {
	server := p.servers[0]
	return "version: 1\nproject: shop\nregistry:\n  server: " + p.registry.Address + "\nimage: shop/app\nservers:\n" +
		"  web1:\n    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(server.Port) + "\n    platform: linux/" + runtime.GOARCH + "\n    identity:\n      file: " + server.IdentityFile + "\n" +
		"secrets:\n  token: {environment: SHOP_TOKEN}\n  api_key: {environment: SHOP_API_KEY}\n  file_token: {environment: SHOP_FILE_TOKEN}\n  client_bundle: {file: ./bundle.p12, format: binary}\n" +
		"services:\n  web:\n    servers: [web1]\n    command: [/usr/bin/sleep, \"600\"]\n    environment:\n      TOKEN: {secret: token}\n" +
		"    secrets:\n      - api_key\n      - source: client_bundle\n        target: client.p12\n      - source: file_token\n        target: /etc/myapp/token.txt\n        mode: \"0440\"\n" +
		"    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n      readiness_timeout: 30s\n"
}

// copiedOut returns the entries of the archive that the engine of a test
// server gives for a path of a container, by name: the mode, the owner
// and the content of each.
func copiedOut(ctx context.Context, t *testing.T, p *deployProject, id, path string) map[string]entryOut {
	t.Helper()
	archive := p.servers[0].Docker(ctx, t, "container", "cp", "--", id+":"+path, "-")
	found := map[string]entryOut{}
	r := tar.NewReader(strings.NewReader(archive))
	for {
		header, err := r.Next()
		if errors.Is(err, io.EOF) {
			return found
		}
		if err != nil {
			t.Fatalf("read the archive of %s: got error %v, want none", path, err)
		}
		content, err := io.ReadAll(r)
		if err != nil {
			t.Fatalf("read the archive of %s: got error %v, want none", path, err)
		}
		found[strings.TrimSuffix(header.Name, "/")] = entryOut{mode: header.Mode & 0o7777, uid: header.Uid, gid: header.Gid, content: string(content)}
	}
}

// entryOut is one entry of an archive that a container gave.
type entryOut struct {
	mode     int64
	uid, gid int
	content  string
}

// The secrets of the list secrets of a service are files in its
// container before the container starts: with the exact bytes of the
// value, the mode of the entry and the user of the image, which the
// container runs as, and the group 0 of a user number without an account.
// A created /run/secrets belongs to that user with the mode 0500, and the
// other created directory to root with the mode 0755. The files stay
// through a restart of the container. No value is in the streams, the
// local log files or the state directory of the server. An image that
// declares a volume at /run/secrets fails the replacement: the new
// container is removed and the former one keeps running.
//
// Cases SCT-002-1, SCT-003-2, SCT-017-1, SCT-018-1 and SCT-018-2 with a
// user number, SCT-019-2, SCT-021-1 with a restart of the container in
// place of a reboot, and SCT-023-1 for the state directory.
//
// Spec: SCT-002, SCT-003, SCT-017, SCT-018, SCT-019, SCT-021, SCT-023, SCT-027
func TestIntegrationSecretFiles(t *testing.T) {
	ctx := context.Background()
	project := startShop(ctx, t)
	first := project.servers[0]
	first.SetUp(ctx, t)
	// The image runs as a user number without an account: its group is 0
	// (F-1203).
	project.registry.Publish(ctx, t, "shop/app", "v5", "USER 1000")
	project.registry.Publish(ctx, t, "shop/app", "v6", "USER 1000", "VOLUME /run/secrets")

	s := newSite(t, map[string]string{"starshift.yaml": secretFilesConfiguration(project), ".starshift/known_hosts": project.known}, nil)
	if err := os.WriteFile(filepath.Join(s.project, "bundle.p12"), []byte(fileBundle), 0o600); err != nil {
		t.Fatalf("write the file of the secret: got error %v, want none", err)
	}
	s.env["PATH"] = os.Getenv("PATH")
	s.env["STARSHIFT_SSH_PROFILE"] = "isolated"
	s.env["SHOP_TOKEN"] = deployToken
	s.env["SHOP_API_KEY"] = fileKey
	s.env["SHOP_FILE_TOKEN"] = fileToken
	values := []string{deployToken, fileKey, "file-token-of-the-integration-test", fileBundle}
	hidden := func(t *testing.T, where, text string) {
		t.Helper()
		for _, value := range values {
			if strings.Contains(text, value) {
				t.Errorf("%s: got the value of a secret in it, want it nowhere", where)
			}
		}
	}
	deploy := func(t *testing.T, version string, wantClass exit.Class, wantCode exit.Code) result {
		t.Helper()
		got := s.run(invocation{args: []string{"deploy", "--version", version, "--yes"}, clock: true})
		if got.class != wantClass || codeOf(got.err) != string(wantCode) {
			t.Errorf("deploy: got the exit class %d and the code %q, want %d and %q\nstandard output: %s\nstandard error: %s", got.class, codeOf(got.err), wantClass, wantCode, got.stdout, got.stderr)
		}
		hidden(t, "streams of the run", got.stdout+got.stderr)
		return got
	}

	var webID string
	t.Run("files_in_the_container", func(t *testing.T) {
		got := deploy(t, "v5", exit.Success, "")
		if !strings.Contains(got.stderr, "copy_secrets") {
			t.Errorf("progress: got no step copy_secrets in\n%s", got.stderr)
		}
		web := containersOf(ctx, t, first, "web")
		if len(web) != 1 || !strings.Contains(web[0], "|running|") {
			t.Fatalf("containers of web: got %v, want one that runs", web)
		}
		webID = strings.SplitN(web[0], "|", 2)[0]
		// The container runs as the user of the image (F-1203).
		if user := strings.TrimSpace(first.Docker(ctx, t, "container", "inspect", "--format", "{{.Config.User}}", webID)); user != "1000" {
			t.Errorf("user of the container: got %q, want the user 1000 of the image", user)
		}
		run := copiedOut(ctx, t, project, webID, "/run/secrets")
		want := map[string]entryOut{
			"secrets":            {mode: 0o500, uid: 1000, gid: 0},
			"secrets/api_key":    {mode: 0o400, uid: 1000, gid: 0, content: fileKey},
			"secrets/client.p12": {mode: 0o400, uid: 1000, gid: 0, content: fileBundle},
		}
		for name, wanted := range want {
			if got, found := run[name]; !found || got != wanted {
				t.Errorf("%s in the container: got %o %d:%d with %d bytes (found: %t), want %o %d:%d with the %d bytes of the value", name, got.mode, got.uid, got.gid, len(got.content), found, wanted.mode, wanted.uid, wanted.gid, len(wanted.content))
			}
		}
		etc := copiedOut(ctx, t, project, webID, "/etc/myapp")
		if got := etc["myapp"]; got.mode != 0o755 || got.uid != 0 || got.gid != 0 {
			t.Errorf("/etc/myapp in the container: got %o %d:%d, want 755 and root", got.mode, got.uid, got.gid)
		}
		// The text secret of a variable keeps its line feeds: only a file
		// source loses its last one (SCT-006).
		if got := etc["myapp/token.txt"]; got.mode != 0o440 || got.uid != 1000 || got.gid != 0 || got.content != fileToken {
			t.Errorf("/etc/myapp/token.txt in the container: got %o %d:%d with %d bytes, want 440, 1000:0 and the value byte for byte", got.mode, got.uid, got.gid, len(got.content))
		}
		// The process of the container reads its file.
		if read := first.Docker(ctx, t, "container", "exec", "--", webID, "/usr/bin/cat", "/run/secrets/api_key"); read != fileKey {
			t.Errorf("file that the process reads: got %d bytes, want the value", len(read))
		}
		if logs := logsOf(t, s); logs == "" {
			t.Errorf("local log file: got none, want one")
		} else {
			hidden(t, "local log files", logs)
		}
		for _, value := range []string{deployToken, fileKey} {
			if files := first.Exec(ctx, t, "find", state.Dir, "-type", "f", "-exec", "grep", "-l", "--", value, "{}", ";"); strings.TrimSpace(files) != "" {
				t.Errorf("state directory of the server: got the value of a secret in %q, want it in no file", files)
			}
		}
		// The record names the files and their form, and no value.
		records := first.Exec(ctx, t, "find", state.Dir, "-type", "f", "-name", "*.json", "-path", "*releases*", "-exec", "cat", "{}", ";")
		if !strings.Contains(records, "secret_files") || !strings.Contains(records, "/etc/myapp/token.txt") {
			t.Errorf("release records: got no secret files with their targets in them")
		}
	})

	t.Run("restart_of_the_container", func(t *testing.T) {
		if webID == "" {
			t.Skip("the first deployment did not create the container")
		}
		first.Docker(ctx, t, "container", "restart", "--time", "2", "--", webID)
		if read := first.Docker(ctx, t, "container", "exec", "--", webID, "/usr/bin/cat", "/run/secrets/client.p12"); !bytes.Equal([]byte(read), []byte(fileBundle)) {
			t.Errorf("file after a restart: got %d bytes, want the value", len(read))
		}
	})

	t.Run("volume_at_the_destination", func(t *testing.T) {
		got := deploy(t, "v6", exit.Failed, exit.RolloutCreateFailed)
		for _, want := range []string{"api_key", "/run/secrets/api_key", "web", "the volume at /run/secrets"} {
			if !strings.Contains(got.stderr, want) {
				t.Errorf("error: got no %q in\n%s", want, got.stderr)
			}
		}
		web := containersOf(ctx, t, first, "web")
		if len(web) != 1 || !strings.HasPrefix(web[0], webID+"|running|") {
			t.Errorf("containers of web: got %v, want the former container alone, running", web)
		}
	})
}
