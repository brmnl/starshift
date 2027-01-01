//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
	"github.com/brmnl/starshift/internal/testserver"
	"github.com/brmnl/starshift/internal/transport"
)

// statefulService returns the stateful service db of the project of the
// tests, as text that follows its other services: it writes a file to its
// managed volume when the volume has none, and receives the secret of the
// project. mode is the value of its variable MODE.
func (p *deployProject) statefulService(tag, mode string) string {
	return "  db:\n    stateful: true\n    servers: [web1]\n    image: " + p.registry.Address + "/shop/data:" + tag + "\n" +
		"    command: [/usr/bin/sh, -c, 'test -e /data/first || /usr/bin/cat /proc/sys/kernel/random/uuid > /data/first; exec /usr/bin/sleep 600']\n" +
		"    environment:\n      MODE: " + mode + "\n      PASSWORD: {secret: token}\n" +
		"    volumes: [\"pgdata:/data\"]\n    init: true\n    stop_timeout: 2s\n    health:\n      stable_period: 2s\n"
}

// A stateful service over its life in deployments against a test server:
// it is created before the application services, left as it is when the
// version, its definition and its tag change, created again from its
// record on its volume when its container is gone, and not failed by a
// registry that is stopped.
//
// Cases DAT-003-1, DAT-003-3, DAT-004-1, DAT-007-1, DAT-007-7, DAT-008-1,
// DAT-022-1, DAT-022-2, DAT-030-1, DAT-044-1 and REL-023-1; and those of
// mountedPaths.
//
// Spec: HKS-004, HKS-007
// Spec: REL-023, DAT-001, DAT-003, DAT-004, DAT-007, DAT-008, DAT-022, IMG-029, SCT-016, SCT-026
// Spec: DAT-024, DAT-025, DAT-027, DAT-028, DAT-030, DAT-044
func TestIntegrationStatefulService(t *testing.T) {
	ctx := context.Background()
	project := startShop(ctx, t)
	server, registry := project.servers[0], project.registry
	// A first creation takes the lock of every server of the inventory, so
	// that of web2 as well, which no service uses.
	server.SetUp(ctx, t)
	project.servers[1].SetUp(ctx, t)
	digestOne := registry.Publish(ctx, t, "shop/data", "17", "LABEL data=1")
	validators := schemaValidators(t)
	shape := deployShape{more: project.statefulService("17", "one")}
	s := project.site(t, shape)

	// deploy deploys a version and returns the entry of db in the
	// document of the command.
	deploy := func(t *testing.T, version string) (operations.StatefulEntry, result) {
		t.Helper()
		got := s.run(invocation{args: []string{"deploy", "--version", version, "--yes", "--output", "json"}, clock: true})
		if got.class != exit.Success {
			t.Fatalf("deploy of %s: got the exit class %d, want 0\nstandard output: %s\nstandard error: %s", version, got.class, got.stdout, got.stderr)
		}
		if strings.Contains(got.stdout+got.stderr, deployToken) {
			t.Errorf("streams of the run: got the value of the secret in them, want it nowhere")
		}
		var document operations.Document
		if err := json.Unmarshal([]byte(got.stdout), &document); err != nil {
			t.Fatalf("document of the command: got error %v, want JSON", err)
		}
		checkDocument(t, validators, got)
		if len(document.Servers) != 1 || len(document.Servers[0].Stateful) != 1 {
			t.Fatalf("document: got the servers %+v, want web1 with the service db", document.Servers)
		}
		return document.Servers[0].Stateful[0], got
	}
	inspect := func(t *testing.T, format string) string {
		t.Helper()
		return strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", format, "shop-default-db"))
	}
	// written returns the value that db wrote when its volume was new. It
	// differs for every volume, so an equal value means kept data.
	written := func(t *testing.T) string {
		t.Helper()
		content := strings.TrimSpace(server.Docker(ctx, t, "container", "exec", "shop-default-db", "/usr/bin/cat", "/data/first"))
		if content == "" {
			t.Fatal("/data/first in db: got an empty file, want the value that the service wrote")
		}
		return content
	}

	// An image with a volume path that no entry covers is refused before
	// anything is created (case DAT-030-1).
	registry.Publish(ctx, t, "shop/data", "uncovered", "VOLUME /data/inner")
	project.rewrite(t, s, deployShape{more: project.statefulService("uncovered", "one")})
	volumes := server.Docker(ctx, t, "volume", "ls", "--quiet")
	if got := s.run(invocation{args: []string{"deploy", "--version", "v1", "--yes", "--output", "json"}, clock: true}); got.class != exit.Refused || !strings.Contains(got.stdout, `"volume.path_not_covered"`) || !strings.Contains(got.stdout, "/data/inner") {
		t.Errorf("volume path that is not covered: got the class %d, want 4 with volume.path_not_covered and the path\nstandard output: %s\nstandard error: %s", got.class, got.stdout, got.stderr)
	}
	if left := server.Docker(ctx, t, "container", "ls", "--all", "--quiet", "--filter", "label=dev.starshift.project=shop"); strings.TrimSpace(left) != "" {
		t.Errorf("containers after the refusal: got %q, want none", left)
	}
	if after := server.Docker(ctx, t, "volume", "ls", "--quiet"); after != volumes {
		t.Errorf("volumes after the refusal: got %q, want %q", after, volumes)
	}
	// The first creation reaches web2, which the command does not select
	// and no service uses, through a jump server.
	inner := behindAJumpServer(ctx, t, project, s, shape, project.servers[1], "web2")
	entry, _ := deploy(t, "v1")
	if !strings.Contains(inner.Log(ctx, t), "Accepted publickey") {
		t.Error("first creation: got no connection to web2 through the jump server, want one")
	}
	project.rewrite(t, s, shape)
	if entry.Action != "create" || entry.Outcome == nil || *entry.Outcome != "done" {
		t.Errorf("first deployment: got %+v, want db created", entry)
	}
	created, data := inspect(t, "{{.Id}} {{.State.StartedAt}}"), written(t)
	if image := inspect(t, "{{.Config.Image}}"); image != registry.Address+"/shop/data@"+digestOne {
		t.Errorf("image of db: got %q, want the digest %s", image, digestOne)
	}
	if environment := inspect(t, "{{.Config.Env}}"); !strings.Contains(environment, "PASSWORD="+deployToken) {
		t.Errorf("environment of db: got no PASSWORD with the value of the secret, want it")
	}
	if labels := server.Docker(ctx, t, "volume", "inspect", "--format", "{{json .Labels}}", "shop-default-pgdata"); !strings.Contains(labels, `"dev.starshift.project":"shop"`) || !strings.Contains(labels, `"dev.starshift.environment":"default"`) {
		t.Errorf("labels of the volume: got %s, want those of the project and environment", labels)
	}
	// db was ready before the first container of an application service.
	web := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--filter", "label=dev.starshift.service=web", "--format", "{{.ID}}"))
	if db, app := inspect(t, "{{.State.StartedAt}}"), strings.TrimSpace(server.Docker(ctx, t, "container", "inspect", "--format", "{{.Created}}", web)); db >= app {
		t.Errorf("order: got db started at %s and web created at %s, want db first", db, app)
	}

	// The configuration places db on web2, and it exists on web1: nothing
	// is created (case DAT-044-1).
	project.rewrite(t, s, deployShape{more: strings.Replace(shape.more, "servers: [web1]", "servers: [web2]", 1)})
	if got := s.run(invocation{args: []string{"deploy", "--version", "v1", "--yes", "--output", "json"}, clock: true}); got.class != exit.Refused || !strings.Contains(got.stdout, `"service.on_another_server"`) || !strings.Contains(got.stdout, "exists on web1 and is not created on web2") {
		t.Errorf("db on another server: got the class %d, want 4 with service.on_another_server and both servers\nstandard output: %s\nstandard error: %s", got.class, got.stdout, got.stderr)
	}
	if left := shopObjects(ctx, t, project.servers[1]); strings.Contains(left, "json") || strings.Contains(left, "container:") || strings.Contains(left, "volume:") || strings.Contains(left, "network:") {
		t.Errorf("web2 after the refusal: got %q, want nothing of the project", left)
	}
	project.rewrite(t, s, shape)

	// The next version, with a changed definition and a tag that moved.
	registry.Publish(ctx, t, "shop/data", "17", "LABEL data=2")
	shape.more = project.statefulService("17", "two")
	project.rewrite(t, s, shape)
	entry, _ = deploy(t, "v2")
	if entry.Action != "none" || entry.Outcome != nil || !slices.Equal(entry.NotApplied, []string{"definition", "image"}) {
		t.Errorf("next version: got %+v, want db left as it is with both changes not applied", entry)
	}
	if got := inspect(t, "{{.Id}} {{.State.StartedAt}}"); got != created {
		t.Errorf("container of db: got %q, want %q untouched", got, created)
	}

	// The container is gone: it is created again from the record.
	server.Docker(ctx, t, "container", "rm", "--force", "shop-default-db")
	entry, _ = deploy(t, "v2")
	if entry.Action != "create_from_record" || entry.Outcome == nil || *entry.Outcome != "done" {
		t.Errorf("after the loss of the container: got %+v, want db created from its record", entry)
	}
	if image, mode := inspect(t, "{{.Config.Image}}"), inspect(t, "{{.Config.Env}}"); image != registry.Address+"/shop/data@"+digestOne || !strings.Contains(mode, "MODE=one") {
		t.Errorf("container of db: got the image %q, want the recorded digest and the recorded environment", image)
	}
	if got := written(t); got != data {
		t.Errorf("data of db: got %q, want %q of the kept volume", got, data)
	}

	// A tag that no registry holds does not fail a deployment of a
	// service that exists.
	shape.more = project.statefulService("gone", "one")
	project.rewrite(t, s, shape)
	entry, got := deploy(t, "v1")
	if entry.Action != "none" || !strings.Contains(got.stdout, "service.image_not_checked") {
		t.Errorf("tag that does not exist: got %+v, want db left as it is and the warning service.image_not_checked", entry)
	}

	// The mounted paths of the server are tested on the same test servers,
	// so that the essential integration tests stay short.
	mountedPaths(t, project, s)

	// A removal that does not name db leaves it, and one that names it
	// keeps its volume, which the next deployment mounts again (cases
	// DAT-039-1, DAT-039-2 and DAT-039-4). The entry of finally runs after
	// each and receives the services whose objects the command deleted
	// (case HKS-007-8 as far as remove concerns it).
	shape.more = project.statefulService("17", "one") + hookNotes
	project.rewrite(t, s, shape)
	for _, step := range []struct {
		args  []string
		want  string
		notes string
	}{
		{[]string{"remove", "--servers", "web1", "--yes"}, "shop-default-db", "finally remove succeeded 0 [] [] [web,worker] web1\n"},
		{[]string{"remove", "--servers", "web1", "--stateful", "db", "--yes"}, "", "finally remove succeeded 0 [] [] [db] web1\n"},
	} {
		if got := s.run(invocation{args: step.args, clock: true}); got.class != exit.Success || !strings.Contains(got.stdout, "volume shop-default-pgdata: volume; removed by starshift volume remove") {
			t.Fatalf("%s: got the class %d, want 0 and the volume listed as kept\nstandard output: %s\nstandard error: %s", strings.Join(step.args, " "), got.class, got.stdout, got.stderr)
		}
		if left := strings.TrimSpace(server.Docker(ctx, t, "container", "ls", "--all", "--filter", "label=dev.starshift.project=shop", "--format", "{{.Names}}")); left != step.want {
			t.Errorf("containers after %s: got %q, want %q", strings.Join(step.args, " "), left, step.want)
		}
		if notes := notesOf(t, s); notes != step.notes {
			t.Errorf("entries that ran for %s: got %q, want %q", strings.Join(step.args, " "), notes, step.notes)
		}
		if err := os.Remove(filepath.Join(s.project, "notes")); err != nil {
			t.Errorf("remove the notes: got error %v, want none", err)
		}
	}
	if left := shopObjects(ctx, t, server); strings.Contains(left, "json") || strings.Contains(left, "network:") {
		t.Errorf("after the removal of the project: got %q, want no state and no network", left)
	}
	entry, _ = deploy(t, "v1")
	if entry.Action != "create" || written(t) != data {
		t.Errorf("deployment after the removal: got %+v, want db created on the kept volume with its data", entry)
	}
}

// behindAJumpServer writes the configuration of a site in which one server
// of the project is reached through its own SSH service as the jump server
// and through a further service inside it, which it returns. The file of
// the known host keys keeps the key of that route.
func behindAJumpServer(ctx context.Context, t *testing.T, project *deployProject, s *site, shape deployShape, server *testserver.Server, name string) *testserver.SSHService {
	t.Helper()
	inner := server.StartSSHService(ctx, t, "127.0.0.2", 2402)
	keyType, encoded, _ := strings.Cut(inner.HostKey, " ")
	key, err := transport.ParseHostKey(keyType, encoded)
	if err != nil {
		t.Fatalf("host key of the inner SSH service: got error %v, want a key", err)
	}
	port := strconv.Itoa(server.Port)
	direct := "    host: " + server.Address + "\n    user: " + server.Account + "\n    port: " + port + "\n"
	behind := "    host: " + inner.Address + "\n    user: " + server.Account + "\n    port: " + strconv.Itoa(inner.Port) + "\n    jump: " + server.Account + "@" + server.Address + ":" + port + "\n"
	configuration := project.configuration(shape)
	if strings.Count(configuration, direct) != 1 {
		t.Fatalf("configuration: got %q, want the server %s once", configuration, name)
	}
	for file, content := range map[string]string{
		"starshift.yaml":         strings.Replace(configuration, direct, behind, 1),
		".starshift/known_hosts": project.known + knownHostsLine(server.Address+"_"+port+"__127.0.0.2_2402", key, name),
	} {
		if err := os.WriteFile(filepath.Join(s.project, file), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: got error %v, want none", file, err)
		}
	}
	return inner
}
