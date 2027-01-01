package deploy

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/script/scripttest"
	"github.com/brmnl/starshift/internal/state"
)

// The version of the release of the tests.
const renderedVersion = "4f2c9a7d1e8b3c6a5d0f9e2b7c4a1d8e3f6b0c52"

// renderedWorker is the configuration of the service of the tests on the server
// of the tests, with a key of every group that a container is created
// with.
const renderedWorker = `version: 1
project: shop
environments:
  production: {}
servers:
  jobs1: {host: 203.0.113.10, groups: [jobs]}
services:
  worker:
    entrypoint: [/bin/wrapper]
    command: "bin/worker --queue 'a b'"
    working_dir: /app
    user: "1000:1000"
    hostname: queue
    init: true
    environment:
      QUEUES: default
      PRICE_FORMAT: "$$%.2f"
    server_environment:
      jobs: {REGION: eu}
    labels: {com.example.team: storefront}
    stop_signal: SIGQUIT
    stop_timeout: 2m
    restart: always
    mem_limit: 512MiB
    cpus: 1.5
    cap_add: [CHOWN]
    read_only: true
    tmpfs: [{path: /tmp, size: 1MiB}]
    volumes:
      - {source: uploads, target: /uploads, shared: true}
      - /srv/certs:/etc/ssl/corporate:ro
    network:
      aliases: [jobs]
`

// render returns the complete definition of the container of the service
// of the tests on the server of the tests, from a configuration that is
// written to a directory of the test.
func render(t *testing.T, text string, image rendered.Image) rendered.Container {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "starshift.yaml"), []byte(text), 0o600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	cfg, err := config.Load(t.Context(), config.Options{Dir: dir, ToolVersion: "1.0.0"})
	if err != nil {
		t.Fatalf("Load: got error %v, want a configuration", err)
	}
	effective, err := cfg.Resolve(environment, nil)
	if err != nil {
		t.Fatalf("Resolve: got error %v, want an effective configuration", err)
	}
	inv, err := inventory.New(effective)
	if err != nil {
		t.Fatalf("inventory.New: got error %v, want an inventory", err)
	}
	c, err := rendered.Build(rendered.Request{
		Effective: effective,
		Inventory: inv,
		Service:   serviceName,
		Server:    serverName,
		Image:     image,
		Release:   rendered.Release{ID: newRelease, Version: renderedVersion},
	})
	if err != nil {
		t.Fatalf("Build: got error %v, want a definition", err)
	}
	return c
}

// The create request of a container holds every setting of the
// definition, the release metadata variables, and the labels of the
// namespace dev.starshift., each with a value. Nothing else is in it.
//
// Spec: SVC-003, SVC-005, SVC-007, SVC-014, SEC-022, REL-007
func TestDefinitionOf_Spec(t *testing.T) {
	c := render(t, renderedWorker, rendered.Image{Reference: newImage, HealthCheck: true})
	d, err := DefinitionOf(c)
	if err != nil {
		t.Fatalf("DefinitionOf: got error %v, want a definition", err)
	}
	target := Target{Namespace: namespace(t), Name: serviceName}
	if err := (Service{Target: target, Mode: Mode(c.Mode), Definition: d}).validate(); err != nil {
		t.Errorf("validate: got %v, want a definition that the procedures accept", err)
	}
	const name = "shop-production-worker-20261229-143015-3f9a1c2b-k7q2"
	want := engine.ContainerSpec{
		Name:       name,
		Image:      newImage,
		Entrypoint: []string{"/bin/wrapper"},
		Command:    []string{"bin/worker", "--queue", "a b"},
		WorkingDir: "/app",
		Environment: []engine.Variable{
			{Name: "STARSHIFT_PROJECT", Value: project},
			{Name: "STARSHIFT_ENVIRONMENT", Value: environment},
			{Name: "STARSHIFT_SERVICE", Value: serviceName},
			{Name: "STARSHIFT_SERVER", Value: serverName},
			{Name: "STARSHIFT_IMAGE_DIGEST", Value: "sha256:2222222222222222222222222222222222222222222222222222222222222222"},
			{Name: "STARSHIFT_RELEASE", Value: newRelease},
			{Name: "STARSHIFT_VERSION", Value: renderedVersion},
			{Name: "PRICE_FORMAT", Value: "$%.2f"},
			{Name: "QUEUES", Value: "default"},
			{Name: "REGION", Value: "eu"},
		},
		User:     "1000:1000",
		Hostname: "queue",
		Labels: map[string]string{
			"com.example.team": "storefront",
			LabelProject:       project,
			LabelEnvironment:   environment,
			LabelService:       serviceName,
			LabelRelease:       newRelease,
			LabelHash:          c.Hash,
			LabelOperation:     operationOf(7),
		},
		Init: true,
		// The health check of the image, with a start period of the
		// readiness timeout (SVC-018).
		HealthCheck:   engine.HealthCheck{StartPeriod: 30 * time.Second, StartInterval: time.Second},
		RestartPolicy: engine.RestartAlways,
		StopSignal:    "SIGQUIT",
		StopTimeout:   2 * time.Minute,
		Resources:     engine.Resources{Memory: 512 << 20, NanoCPUs: 1_500_000_000, PidsLimit: 4096},
		Security:      engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"}, ReadOnly: true},
		Logging:       engine.Logging{Driver: "local", Options: map[string]string{"max-size": "20m", "max-file": "5", "compress": "true"}},
		Networks:      []engine.Attachment{{Network: "shop-production-default", Aliases: []string{"jobs", serviceName}, GatewayPriority: 100}},
		Mounts: []engine.Mount{
			{Type: engine.MountBind, Source: "/srv/certs", Target: "/etc/ssl/corporate", ReadOnly: true},
			{Type: engine.MountTmpfs, Target: "/tmp", Size: 1 << 20},
			{Type: engine.MountVolume, Source: "shop-production-uploads", Target: "/uploads"},
		},
	}
	got := d.spec(target, name, operationOf(7))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("create request:\n got %+v\nwant %+v", got, want)
	}
	// SEC-022: no label of the reserved namespace without a value, and
	// none that does not apply to the container of a service.
	for label, value := range got.Labels {
		if value == "" {
			t.Errorf("label %s: got an empty value, want a label that does not apply to be absent", label)
		}
	}
	if _, set := got.Labels[LabelRun]; set {
		t.Errorf("label %s: got one on the container of a service, want none", LabelRun)
	}

	if !reflect.DeepEqual(d.Readiness, Readiness{Check: CheckHealth, Timeout: 30 * time.Second}) {
		t.Errorf("readiness: got %+v, want the health check with the timeout 30s", d.Readiness)
	}
	shared := map[string]bool{}
	for _, mount := range d.Mounts {
		shared[mount.Target] = mount.Shared
	}
	if !reflect.DeepEqual(shared, map[string]bool{"/etc/ssl/corporate": false, "/tmp": false, "/uploads": true}) {
		t.Errorf("shared mounts: got %v, want the volume at /uploads only", shared)
	}
	if c.Mode != state.ModeStartFirst {
		t.Errorf("replacement mode: got %q, want %q for a service whose only writable volume is shared", c.Mode, state.ModeStartFirst)
	}

	// A change of the create request does not reach the definition.
	got.Environment[0].Value = "changed"
	got.Security.CapAdd[0] = "changed"
	got.Logging.Options["max-size"] = "changed"
	got.Entrypoint[0] = "changed"
	again := d.spec(target, name, operationOf(7))
	if again.Environment[0].Value != project || again.Security.CapAdd[0] != "CHOWN" || again.Logging.Options["max-size"] != "20m" || again.Entrypoint[0] != "/bin/wrapper" {
		t.Errorf("create request after a change of an earlier one: got %+v, want the values of the definition", again)
	}
}

// Spec: SVC-015
func TestDefinitionOf_Readiness(t *testing.T) {
	const plain = "version: 1\nproject: shop\nenvironments:\n  production: {}\nservers:\n  jobs1: {host: 203.0.113.10}\nservices:\n  worker:\n"
	tests := []struct {
		name  string
		keys  string
		image rendered.Image
		want  Readiness
	}{
		{"command", "    health: {command: [bin/check]}\n", rendered.Image{Reference: newImage}, Readiness{Check: CheckHealth, Timeout: 30 * time.Second}},
		{"image", "    stop_timeout: 30s\n", rendered.Image{Reference: newImage, HealthCheck: true}, Readiness{Check: CheckHealth, Timeout: 30 * time.Second}},
		{
			"running_period", "    health: {stable_period: 5s, readiness_timeout: 1m}\n",
			rendered.Image{Reference: plainImage},
			Readiness{Check: CheckRunning, Timeout: time.Minute, StablePeriod: 5 * time.Second},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := DefinitionOf(render(t, plain+tt.keys, tt.image))
			if err != nil {
				t.Fatalf("DefinitionOf: got error %v, want a definition", err)
			}
			if !reflect.DeepEqual(d.Readiness, tt.want) {
				t.Errorf("readiness: got %+v, want %+v", d.Readiness, tt.want)
			}
		})
	}
}

// The container of a stateful service belongs to no release: its
// definition names none, its create request holds no label and no variable
// of one, and the procedures of an application service do not accept it.
// A volume that is declared as external is known as such.
//
// Spec: DAT-001, DAT-023, SVC-007, SEC-022
func TestDefinitionOf_Stateful(t *testing.T) {
	const text = "version: 1\nproject: shop\nenvironments:\n  production: {}\nservers:\n  jobs1: {host: 203.0.113.10}\n" +
		"services:\n  worker:\n    stateful: true\n    image: \"postgres:17\"\n    volumes:\n" +
		"      - pgdata:/var/lib/postgresql/data\n      - {source: archive, target: /archive, external: true}\n"
	c := render(t, text, rendered.Image{Reference: newImage})
	d, err := DefinitionOf(c)
	if err != nil {
		t.Fatalf("DefinitionOf: got error %v, want a definition", err)
	}
	if d.Release != "" || d.Hash != c.Hash || d.Image != newImage {
		t.Errorf("definition: got the release %q, the hash %q and the image %q, want no release, the hash %q and the image %q", d.Release, d.Hash, d.Image, c.Hash, newImage)
	}
	if err := d.complete("definition"); err != nil {
		t.Errorf("complete: got %v, want a definition that a procedure of a stateful service accepts", err)
	}
	var refused *InputError
	if err := d.validate("definition"); !errors.As(err, &refused) {
		t.Errorf("validate: got %v, want an InputError: the definition names no release", err)
	}
	want := []Mount{
		{Mount: engine.Mount{Type: engine.MountVolume, Source: "archive", Target: "/archive"}, External: true},
		{Mount: engine.Mount{Type: engine.MountVolume, Source: "shop-production-pgdata", Target: "/var/lib/postgresql/data"}},
	}
	if !reflect.DeepEqual(d.Mounts, want) {
		t.Errorf("mounts: got %+v, want %+v", d.Mounts, want)
	}
	spec := d.spec(Target{Namespace: namespace(t), Name: serviceName}, "shop-production-worker", operationOf(1))
	if _, labelled := spec.Labels[LabelRelease]; labelled {
		t.Errorf("labels: got %v, want none of a release", spec.Labels)
	}
	for _, label := range []string{LabelProject, LabelEnvironment, LabelService, LabelHash, LabelOperation} {
		if spec.Labels[label] == "" {
			t.Errorf("label %s: got no value, want one", label)
		}
	}
	var names []string
	for _, variable := range spec.Environment {
		names = append(names, variable.Name)
	}
	if want := []string{"STARSHIFT_PROJECT", "STARSHIFT_ENVIRONMENT", "STARSHIFT_SERVICE", "STARSHIFT_SERVER", "STARSHIFT_IMAGE_DIGEST"}; !slices.Equal(names, want) {
		t.Errorf("environment: got the variables %v, want %v: none of a release", names, want)
	}
}

// What the procedures cannot create yet gives no definition.
func TestDefinitionOf_Refused(t *testing.T) {
	const inventory = "version: 1\nproject: shop\nenvironments:\n  production: {}\nservers:\n  jobs1: {host: 203.0.113.10}\n"
	t.Run("secret_in_the_environment", func(t *testing.T) {
		text := inventory + "secrets:\n  token: {environment: SHOP_TOKEN}\nservices:\n  worker:\n    environment:\n      API_TOKEN: {secret: token}\n"
		_, err := DefinitionOf(render(t, text, rendered.Image{Reference: newImage}))
		var refused *rendered.UnsupportedError
		if !errors.As(err, &refused) || refused.Key != "environment.API_TOKEN" {
			t.Errorf("DefinitionOf: got error %v, want an UnsupportedError for environment.API_TOKEN", err)
		}
	})
}

// A deployment creates the container of the definition that follows from
// the configuration: an inspection of the new container shows every
// setting of it, and the container matches the definition by its hash and
// its image.
//
// Spec: SVC-003, SVC-004, SVC-005, SVC-007, SVC-013, SVC-026, SVC-028, SVC-034, SVC-036, SVC-038, SVC-039, SVC-041, NET-004, NET-011, REL-002
func TestDeploy_CreatesTheContainerOfTheDefinition(t *testing.T) {
	scripttest.Require(t)
	t.Parallel()
	w := newWorld(t)
	if _, err := w.server.NetworkCreate(t.Context(), engine.NetworkSpec{Name: "shop-production-default"}); err != nil {
		t.Fatalf("NetworkCreate: got %v, want no error", err)
	}
	if _, err := w.server.VolumeCreate(t.Context(), engine.VolumeSpec{Name: "shop-production-uploads"}); err != nil {
		t.Fatalf("VolumeCreate: got %v, want no error", err)
	}
	c := render(t, renderedWorker, rendered.Image{Reference: newImage, HealthCheck: true})
	d, err := DefinitionOf(c)
	if err != nil {
		t.Fatalf("DefinitionOf: got error %v, want a definition", err)
	}
	out, err := w.direct(1).Deploy(t.Context(), Service{Target: w.target(), Mode: Mode(c.Mode), Definition: d})
	if err != nil {
		t.Fatalf("Deploy: got %v, want no error", err)
	}
	if out.Action != ActionCreate || out.Result != state.ResultDone || out.Current == nil {
		t.Fatalf("outcome: got %+v, want the first container, created and current", out)
	}
	current := w.inspect(out.Current.ID)
	if !suffixPattern(newRelease).MatchString(current.Name) {
		t.Errorf("name: got %q, want project, environment, service, release and a suffix", current.Name)
	}
	if current.State != engine.StateRunning || current.Health != engine.HealthHealthy {
		t.Errorf("new container: got the state %q and the health %q, want a running container that is healthy", current.State, current.Health)
	}

	want := d.spec(w.target(), current.Name, operationOf(1))
	checks := []struct {
		name      string
		got, want any
	}{
		{"image", current.Image, want.Image},
		{"entry point", current.Entrypoint, want.Entrypoint},
		{"command", current.Command, want.Command},
		{"working directory", current.WorkingDir, want.WorkingDir},
		{"environment", current.Environment, want.Environment},
		{"user", current.User, want.User},
		{"host name", current.Hostname, want.Hostname},
		{"labels", current.Labels, want.Labels},
		{"init", current.Init, want.Init},
		{"health check", current.HealthCheck, want.HealthCheck},
		{"restart policy", current.RestartPolicy, want.RestartPolicy},
		{"stop signal", current.StopSignal, want.StopSignal},
		{"stop timeout", current.StopTimeout, want.StopTimeout},
		{"resources", current.Resources, want.Resources},
		{"security settings", current.Security, want.Security},
		{"logging", current.Logging, want.Logging},
	}
	for _, check := range checks {
		if !reflect.DeepEqual(check.got, check.want) {
			t.Errorf("%s of the new container:\n got %+v\nwant %+v", check.name, check.got, check.want)
		}
	}
	if len(current.Networks) != 1 || current.Networks[0].Network != "shop-production-default" ||
		!slices.Equal(current.Networks[0].Aliases, []string{"jobs", serviceName}) || current.Networks[0].GatewayPriority != 100 {
		t.Errorf("networks of the new container: got %+v, want the default network with the service name, the alias and the priority 100", current.Networks)
	}
	// The image of the tests declares a volume path, which adds an
	// anonymous volume to the mounts of the definition.
	for _, mount := range want.Mounts {
		if !slices.Contains(current.Mounts, mount) {
			t.Errorf("mounts of the new container: got %+v, want the mount %+v among them", current.Mounts, mount)
		}
	}
	if len(current.Ports) != 0 {
		t.Errorf("published ports: got %+v, want none", current.Ports)
	}

	// The container matches the definition, and a second run changes
	// nothing.
	if got := c.Compare(current, nil); !got.Matches() {
		t.Errorf("comparison of the new container with its definition: got %+v, want a match", got)
	}
	again, err := w.direct(2).Deploy(t.Context(), Service{Target: w.target(), Mode: Mode(c.Mode), Definition: d})
	if err != nil || again.Action != ActionUnchanged || again.Changed {
		t.Errorf("second run: got %+v and error %v, want no change", again, err)
	}
	// A changed value of the configuration gives another hash, and the
	// container no longer matches.
	other := render(t, renderedWorker+"    pids_limit: 100\n", rendered.Image{Reference: newImage, HealthCheck: true})
	if got := other.Compare(current, nil); got.Matches() || !got.DefinitionDiffers || got.ImageDiffers {
		t.Errorf("comparison with a changed definition: got %+v, want a definition that differs and the same image", got)
	}
}
