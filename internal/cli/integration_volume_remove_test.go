//go:build integration

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/exit"
	operations "github.com/brmnl/starshift/internal/operation"
)

// The command volume remove against a test server with a stateful service:
// every refusal of DAT-041, the plan with the creation time and the size
// that the engine reports, and the deletion after the service was removed
// as the refusal says, with its audit entries. The external volume stays.
//
// Cases DAT-040-1, DAT-040-2, DAT-041-1, DAT-041-2, DAT-041-3, DAT-042-3
// and DAT-042-4.
//
// Spec: DAT-039, DAT-040, DAT-041, DAT-042, STA-025, CLI-014
func TestIntegrationVolumeRemove(t *testing.T) {
	ctx := context.Background()
	project := startShop(ctx, t)
	server := project.servers[0]
	for _, each := range project.servers {
		each.SetUp(ctx, t)
	}
	project.registry.Publish(ctx, t, "shop/data", "17", "LABEL data=1")
	server.Docker(ctx, t, "volume", "create", "archive")
	server.Docker(ctx, t, "volume", "create", "shop-default-scratch")
	validators := schemaValidators(t)
	db := strings.Replace(project.statefulService("17", "one"), `volumes: ["pgdata:/data"]`, `volumes: ["pgdata:/data", {source: archive, target: /archive, external: true}]`, 1)
	// The image has no program date, and the volume is to hold something.
	db = strings.Replace(db, "date +%s%N", "/usr/bin/cat /proc/sys/kernel/random/uuid", 1)
	s := project.site(t, deployShape{more: db})
	invoke := func(t *testing.T, class exit.Class, code exit.Code, args ...string) result {
		t.Helper()
		in := invocation{args: args, clock: true}
		got := s.run(in)
		t.Logf("%s", s.transcript(in, got))
		if got.class != class || codeOf(got.err) != string(code) {
			t.Fatalf("%q: got the class %d and the code %q, want %d and %q\n%s%s", args, got.class, codeOf(got.err), class, code, got.stdout, got.stderr)
		}
		return got
	}
	volumes := func() string {
		return server.Docker(ctx, t, "volume", "ls", "--format", "{{.Name}} {{.Labels}}")
	}
	before := time.Now().Add(-time.Hour)
	invoke(t, exit.Success, "", "deploy", "--version", "v1", "--yes")
	held := volumes()

	refused := []struct {
		name string
		code exit.Code
		want string
	}{
		{"pgdata", "volume.in_use", "shop-default-db (of the service db, running)"},
		{"scratch", "volume.foreign", "was not created by starshift for this project and environment"},
		{"archive", "volume.external", "external volumes are never deleted by starshift"},
		{"/srv/data", "volume.bind_mount", "bind mount sources are never deleted by starshift"},
		{"pgdatta", "volume.not_found", "web1: pgdata"},
		{"shop-default-pgdata", "volume.not_found", "no such volume: shop-default-pgdata"},
	}
	for _, r := range refused {
		for _, mode := range []string{"--yes", "--dry-run"} {
			if got := invoke(t, exit.Refused, r.code, "volume", "remove", r.name, mode); !strings.Contains(got.stderr, r.want) {
				t.Errorf("%s: got no %q in\n%s", r.name, r.want, got.stderr)
			}
		}
	}
	server.Docker(ctx, t, "container", "stop", "shop-default-db")
	// The command that the refusal names removes the container.
	if got := invoke(t, exit.Refused, "volume.in_use", "volume", "remove", "pgdata", "--yes"); !strings.Contains(got.stderr, "exited") || !strings.Contains(got.stderr, "starshift remove --services db --servers web1") {
		t.Errorf("stopped container: got\n%s\nwant its state and the command that removes it", got.stderr)
	}
	if after := volumes(); after != held {
		t.Errorf("volumes after the refusals: got %q, want %q", after, held)
	}
	invoke(t, exit.Success, "", "remove", "--services", "db", "--servers", "web1", "--yes")

	plan := invoke(t, exit.Success, "", "volume", "remove", "pgdata", "--dry-run", "--output", "json")
	checkDocument(t, validators, plan)
	var document operations.VolumeRemoveDocument
	if err := json.Unmarshal([]byte(plan.stdout), &document); err != nil {
		t.Fatalf("document: got error %v, want JSON", err)
	}
	if len(document.Servers) != 2 || document.Servers[0].Volumes == nil || len(*document.Servers[0].Volumes) != 1 {
		t.Fatalf("document: got the servers %+v, want the volume on web1", document.Servers)
	}
	volume := (*document.Servers[0].Volumes)[0]
	if volume.Name != "shop-default-pgdata" || volume.State != "planned" || volume.SizeBytes == nil || *volume.SizeBytes == 0 || volume.Created == nil {
		t.Errorf("volume of the plan: got %+v, want its name, its size and its creation time", volume)
	} else if created, err := time.Parse(time.RFC3339, *volume.Created); err != nil || created.Before(before) || created.After(time.Now().Add(time.Hour)) {
		t.Errorf("creation time: got %q, want the time of the deployment", *volume.Created)
	}
	invoke(t, exit.Refused, exit.ConfirmationRequired, "volume", "remove", "pgdata")
	if after := volumes(); after != held {
		t.Errorf("volumes before the deletion: got %q, want %q", after, held)
	}

	if got := invoke(t, exit.Success, "", "volume", "remove", "pgdata", "--yes"); !strings.Contains(got.stdout, "shop-default-pgdata: deleted") {
		t.Errorf("standard output: got %q, want the volume deleted", got.stdout)
	}
	if after := volumes(); strings.Contains(after, "pgdata") || !strings.Contains(after, "archive") || !strings.Contains(after, "shop-default-scratch") {
		t.Errorf("volumes after the deletion: got %q, want all but pgdata", after)
	}
	log := server.Exec(ctx, t, "grep", `"kind":"volume remove"`, "/var/lib/starshift/audit.jsonl")
	if lines := strings.Split(strings.TrimSpace(log), "\n"); len(lines) != 2 || strings.Count(log, "shop-default-pgdata") != 2 {
		t.Errorf("audit log of web1: got\n%s\nwant a start and an end entry that name the volume", log)
	}
	invoke(t, exit.Refused, "volume.not_found", "volume", "remove", "pgdata", "--yes")
}
