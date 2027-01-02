package volumes

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// read returns what a configuration states about volumes.
func read(t *testing.T, text string) Configured {
	t.Helper()
	document, problems := config.Parse("starshift.yaml", []byte(text))
	if len(problems) > 0 {
		t.Fatalf("parse the configuration: got %v, want no diagnostic", problems)
	}
	return Read(document)
}

// shop returns the project shop in the environment production.
func shop(t *testing.T) state.Namespace {
	t.Helper()
	namespace, err := state.NewNamespace("shop", "production")
	if err != nil {
		t.Fatalf("NewNamespace: got %v, want no error", err)
	}
	return namespace
}

const configuration = `services:
  web:
    assets: {path: /app/public}
    volumes:
      - uploads:/uploads:ro
      - /srv/exports:/exports
  worker:
    volumes:
      - {source: uploads, target: /uploads}
      - {source: legacy, target: /legacy, external: true}
tasks:
  export:
    volumes: ["uploads:/uploads"]
`

// The configuration names each volume with what declares it, in the short
// and the long form, and the asset volume of a service. An external volume
// and a path are forbidden.
//
// Spec: DAT-040, DAT-041, DAT-042
func TestRead(t *testing.T) {
	c := read(t, configuration)
	for name, want := range map[string]string{
		"uploads":    "still declared in the configuration by the services web, worker and the task export",
		"web-assets": "still declared in the configuration by the service web",
		"pgdata":     "no longer declared in the configuration",
	} {
		volume := Volume{Services: c.services[name], Tasks: c.tasks[name]}
		if got := volume.declared(); got != want {
			t.Errorf("volume %s: got %q, want %q", name, got, want)
		}
	}
	var got []string
	for _, refusal := range c.Forbidden(shop(t), []string{"uploads", "legacy", "/srv/exports", "../data", "web-assets"}) {
		got = append(got, refusal.Name)
		if external := refusal.Reason == External; external != (refusal.Name == "legacy") {
			t.Errorf("refusal of %s: got the reason %d, want the one of its kind", refusal.Name, refusal.Reason)
		}
	}
	if want := []string{"legacy", "/srv/exports", "../data"}; !slices.Equal(got, want) {
		t.Errorf("forbidden names: got %q, want %q", got, want)
	}
}

// An external entry protects the volume that it names in Docker, also
// under the short name that stands for it, and only the volume of this
// project and environment. The refusal names the entry as written, and the
// list of the volumes that exist does not offer the volume.
//
// Case DAT-041-5.
//
// Spec: DAT-023, DAT-041
func TestForbidden_ExternalByItsDockerName(t *testing.T) {
	for _, part := range []string{"services", "tasks"} {
		c := read(t, part+`:
  db:
    volumes:
      - {source: shop-production-pgdata, target: /data, external: true}
      - {source: shop-staging-cache, target: /cache, external: true}
      - uploads:/uploads
`)
		got := c.Forbidden(shop(t), []string{"uploads", "pgdata", "cache", "shop-production-pgdata"})
		want := []Refusal{
			{Reason: External, Name: "pgdata", Declared: "shop-production-pgdata"},
			{Reason: External, Name: "shop-production-pgdata", Declared: "shop-production-pgdata"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: forbidden names: got %+v, want %+v", part, got, want)
		}
		labels := map[string]string{deploy.LabelProject: "shop", deploy.LabelEnvironment: "production"}
		_, refusals := Compute(shop(t), c, []string{"pgdatta"}, []Observed{{Server: "db1", Volumes: []engine.Volume{
			{Name: "shop-production-pgdata", Labels: labels}, {Name: "shop-production-uploads", Labels: labels},
		}}})
		if len(refusals) != 1 || !reflect.DeepEqual(refusals[0].Existing, []Existing{{Server: "db1", Names: []string{"uploads"}}}) {
			t.Errorf("%s: got the refusals %+v, want the volume uploads alone as existing", part, refusals)
		}
	}
}

// A size is never stated as more than the engine reported.
//
// Spec: DAT-042
func TestAmount(t *testing.T) {
	for bytes, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1<<20 - 1: "1023.9 KiB", 1610612736: "1.5 GiB", 1 << 50: "1024.0 TiB",
	} {
		if got := amount(bytes); got != want {
			t.Errorf("amount(%d): got %q, want %q", bytes, got, want)
		}
	}
}

// The plan states for a record that cannot be read that the command does
// not know what it names.
//
// Spec: DAT-042
func TestPlan_UnreadableRecord(t *testing.T) {
	plan := Plan{Project: "shop", Environment: "production", Servers: []Server{{Name: "web1", Volumes: []Volume{{Docker: "shop-production-pgdata", Unread: []string{"db"}}}}}}
	if got := strings.Join(plan.Lines(), "\n"); !strings.Contains(got, "the record of the stateful service db cannot be read, so it is not known whether db has its data in this volume") {
		t.Errorf("plan: got\n%s\nwant the record of db named", got)
	}
}
