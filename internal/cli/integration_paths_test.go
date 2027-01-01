//go:build integration

package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
)

// mountedPaths deploys and removes an application service that mounts two
// paths of the server, one of them read-only. The project was deployed
// before, and its test servers and its site are those of the test that
// calls it.
//
// Cases DAT-024-1, DAT-024-2, DAT-025-1 and DAT-028-4.
func mountedPaths(t *testing.T, project *deployProject, s *site) {
	t.Helper()
	ctx := context.Background()
	server := project.servers[0]
	const service = "  files:\n    image: REGISTRY/shop/tool:1\n    servers: [web1]\n" +
		"    command: [/usr/bin/sh, -c, 'echo written > /data/from-container; exec /usr/bin/sleep 600']\n" +
		"    volumes: [\"/srv/files/current:/data\", \"/srv/files/certs:/certs:ro\"]\n" +
		"    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n"
	project.rewrite(t, s, deployShape{more: project.statefulService("17", "one") + strings.ReplaceAll(service, "REGISTRY", project.registry.Address)})
	deploy := func() result {
		return s.run(invocation{args: []string{"deploy", "--version", "v1", "--yes", "--output", "json"}, clock: true})
	}
	run := func(command string) string {
		t.Helper()
		return strings.TrimSpace(server.Exec(ctx, t, "sh", "-c", command))
	}

	got := deploy()
	if got.class != exit.Refused || !strings.Contains(got.stdout, `"mount.source_missing"`) || !strings.Contains(got.stdout, "/srv/files/") {
		t.Errorf("paths that do not exist: got the class %d and %s, want 4 with mount.source_missing and the path", got.class, got.stdout)
	}
	if left := run("ls -d /srv/files 2>/dev/null || echo none"); left != "none" {
		t.Errorf("paths after the refusal: got %q, want none created", left)
	}

	// The path that the service writes to is a symbolic link to one that
	// another container writes to.
	run("mkdir -p /srv/files/data /srv/files/certs && ln -s data /srv/files/current && echo kept > /srv/files/data/file")
	t.Run("link_to_a_path_in_use", func(t *testing.T) {
		byHand(ctx, t, server, "container", "run", "--detach", "--name", "writer", "--mount", "type=bind,source=/srv/files/data,target=/data",
			project.registry.Address+"/shop/tool:1", "/usr/bin/sleep", "600")
		if got := deploy(); got.class != exit.Refused || !strings.Contains(got.stdout, `"mount.in_use"`) || !strings.Contains(got.stdout, "writer") {
			t.Errorf("path in use: got the class %d and %s, want 4 with mount.in_use and the container", got.class, got.stdout)
		}
	})

	// The directory is closed to the account on the server now: where the
	// link leads cannot be resolved, which is a warning and no refusal.
	run("chmod 750 /srv/files/data")
	before := run("stat -c '%u %g %a' /srv/files/data")
	if got := deploy(); got.class != exit.Success || !strings.Contains(got.stdout, `"mount.source_not_checked"`) {
		t.Fatalf("deploy: got the class %d, want 0 with the warning mount.source_not_checked\nstandard output: %s\nstandard error: %s", got.class, got.stdout, got.stderr)
	}
	container := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.service=files", "--format", "{{.ID}}"))
	if refused := server.Docker(ctx, t, "container", "exec", container, "/usr/bin/sh", "-c", "(echo new > /certs/new) 2>&1 || true"); !strings.Contains(refused, "Read-only file system") {
		t.Errorf("write to the read-only mount: got %q, want a read-only file system", refused)
	}
	if got := s.run(invocation{args: []string{"remove", "--servers", "web1", "--services", "files", "--yes"}, clock: true}); got.class != exit.Success {
		t.Errorf("remove: got the class %d, want 0\nstandard error: %s", got.class, got.stderr)
	}
	if after := run("stat -c '%u %g %a' /srv/files/data"); after != before {
		t.Errorf("owner and mode of the path: got %q, want %q", after, before)
	}
	if content := run("cat /srv/files/data/file /srv/files/data/from-container"); content != "kept\nwritten" {
		t.Errorf("content of the path after the removal: got %q, want the file of before and that of the container", content)
	}
}
