package definition

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// rendered is what a golden file of a definition holds: the rendered
// definition with its hash, and the create request that follows from it.
type rendered struct {
	Service    string
	Server     string
	Mode       string
	Hash       string
	Readiness  Readiness
	Definition Definition
	// Spec is the create request without the name of the container and
	// the labels of the namespace dev.starshift., or nil with NoSpec.
	Spec   *engine.ContainerSpec
	NoSpec string
}

// render returns what the golden file of a definition holds.
func render(c Container) rendered {
	out := rendered{Service: c.Service, Server: c.Server, Mode: c.Mode, Hash: c.Hash, Readiness: c.Readiness, Definition: c.Definition}
	spec, err := c.Spec()
	if err != nil {
		out.NoSpec = err.Error()
		return out
	}
	out.Spec = &spec
	return out
}

// The generated definition of each kind of service and of each group of
// keys, against the stored expected definitions. Every field of a create
// request is explained by a key of the configuration or by a default of
// the specification: a file holds nothing else.
//
// Spec: SVC-003, SVC-038, SVC-042, SEC-027
func TestBuild_Golden(t *testing.T) {
	tests := []struct {
		name string
		// text is the configuration after its version and project.
		text    string
		service string
		server  string
		image   Image
	}{
		{name: "minimal", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app: {}
`},
		{name: "process", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    entrypoint: [/bin/wrapper, --verbose]
    command: "bin/worker --queue 'a b' \"c d\" e\\ f"
    working_dir: /app
    user: "1000:1000"
    init: true
    hostname: main-node
    labels:
      prometheus.scrape: "true"
      com.example.team: storefront
`},
		{name: "environment", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    environment:
      WEB_CONCURRENCY: 4
      PRICE_FORMAT: "$%.2f"
      EMPTY: ""
`},
		{name: "environment_with_a_secret", text: `
servers:
  app-1: {host: 203.0.113.10}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
services:
  app:
    environment:
      DATABASE_USER: shop
      DATABASE_PASSWORD: {secret: db_password}
`},
		{name: "server_environment", server: "worker-3", text: `
servers:
  worker-1: {host: 203.0.113.11, groups: [workers, workers-eu]}
  worker-3: {host: 203.0.113.13, groups: [workers, workers-eu]}
services:
  app:
    servers: [workers]
    environment:
      QUEUES: default
    server_environment:
      workers-eu: {REGION: eu}
      worker-3: {QUEUES: "default,slow"}
`},
		{name: "health_command", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    health:
      command: [pg_isready, -U, app]
`},
		{name: "health_command_in_a_shell", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    health:
      command: "curl -f http://localhost:8080/ping || exit 1"
      interval: 10s
      timeout: 2s
      retries: 5
      start_period: 90s
      start_interval: 2s
      readiness_timeout: 2m
`},
		{name: "health_of_the_image", image: Image{Reference: testImage, HealthCheck: true}, text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app: {}
`},
		{name: "health_of_the_image_turned_off", image: Image{Reference: testImage, HealthCheck: true}, text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    health: {disable: true, stable_period: 20s}
`},
		{name: "stop_and_restart", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    stop_signal: SIGQUIT
    stop_timeout: 2m
    restart: on-failure:3
    replacement: stop-first
deploy:
  readiness_timeout: 45s
`},
		{name: "resources_and_safety", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    mem_limit: 512MiB
    cpus: 1.5
    pids_limit: unlimited
    no_new_privileges: false
    cap_drop: []
    cap_add: [SETUID, CHOWN, SETGID]
    read_only: true
    tmpfs:
      - /tmp
      - {path: /app/tmp/pids, size: 1MiB}
`},
		{name: "exceptions", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    privileged: true
    pid: host
    exceptions: [privileged, host_pid, docker_socket]
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
`},
		{name: "logging", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    logging:
      driver: json-file
      options: {max-size: 50m, max-file: 3}
`},
		{name: "logging_of_the_engine", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    logging: {driver: engine-default}
`},
		{name: "storage_and_networks", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  app:
    volumes:
      - uploads:/app/public/uploads
      - /srv/certs/corporate:/etc/ssl/corporate:ro
      - {type: volume, source: legacy_reports, target: /reports, external: true, read_only: true}
      - {source: cache, target: /app/cache, shared: true}
    network:
      aliases: [storefront, shop-api]
      external: [monitoring]
`},
		{name: "stateful", service: "db", text: `
servers:
  app-1: {host: 203.0.113.10}
services:
  db:
    stateful: true
    image: postgres:17
`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			loaded := resolve(t, "version: 1\nproject: shop"+test.text)
			service, server := orDefault(test.service, "app"), orDefault(test.server, "app-1")
			request := loaded.request(service, server)
			if test.image.Reference != "" {
				request.Image = test.image
			}
			c, err := Build(request)
			if err != nil {
				t.Fatalf("Build: got error %v, want a definition", err)
			}
			golden(t, "definition/"+test.name+".golden.json", indented(t, render(c)))
		})
	}
}

// orDefault returns the text, or the fallback for an empty text.
func orDefault(text, fallback string) string {
	if text == "" {
		return fallback
	}
	return text
}

// spec returns the create request of a definition that refers to no
// secret.
func spec(t *testing.T, c Container) engine.ContainerSpec {
	t.Helper()
	s, err := c.Spec()
	if err != nil {
		t.Fatalf("Spec: got error %v, want a create request", err)
	}
	return s
}

// The definition of a container follows from the request alone: the same
// request gives the same definition, hash and create request, and Build
// changes nothing of the effective configuration.
//
// Spec: REL-002
func TestBuild_Deterministic(t *testing.T) {
	loaded := resolve(t, inventoryOfHash+serviceOfHash)
	before := indented(t, loaded.effective.Document)
	first := loaded.build(t, "web", "web2")
	second := loaded.build(t, "web", "web2")
	if !reflect.DeepEqual(first, second) {
		t.Errorf("two definitions of one request:\n got %+v\nwant %+v", second, first)
	}
	if after := indented(t, loaded.effective.Document); string(after) != string(before) {
		t.Errorf("effective configuration after Build: got a changed document, want it unchanged")
	}
	// The configuration loaded a second time gives the same hash.
	if again := resolve(t, inventoryOfHash+serviceOfHash).build(t, "web", "web2"); again.Hash != first.Hash {
		t.Errorf("hash of the configuration loaded again: got %s, want %s", again.Hash, first.Hash)
	}
	// A recorded definition gives the readiness check of the container
	// again, once the image is known.
	readiness, check := first.Definition.Check(Image{Reference: testImage})
	if readiness != first.Readiness || !reflect.DeepEqual(check, first.HealthCheck) {
		t.Errorf("readiness check of the recorded definition: got %+v and %+v, want %+v and %+v", readiness, check, first.Readiness, first.HealthCheck)
	}
}

// An empty definition runs the project image with the command of the
// image and the defaults of the specification.
//
// Spec: SVC-003
func TestBuild_EmptyDefinition(t *testing.T) {
	c := resolve(t, header+"services:\n  app: {}\n").build(t, "app", "app-1")
	s := spec(t, c)
	if s.Image != testImage || s.Entrypoint != nil || s.Command != nil || s.WorkingDir != "" || s.User != "" {
		t.Errorf("process of an empty definition: got image %q, entry point %v, command %v, working directory %q, user %q; want the image and nothing else",
			s.Image, s.Entrypoint, s.Command, s.WorkingDir, s.User)
	}
	if len(s.Ports) != 0 {
		t.Errorf("published ports: got %v, want none", s.Ports)
	}
	if c.Mode != state.ModeStartFirst {
		t.Errorf("replacement mode: got %q, want %q", c.Mode, state.ModeStartFirst)
	}
}

// Spec: SVC-004
func TestBuild_CommandAndEntrypoint(t *testing.T) {
	tests := []struct {
		name           string
		keys           string
		wantEntrypoint []string
		wantCommand    []string
	}{
		// SVC-004-1.
		{"list_as_written", "    command: [bin/worker, --queue, \"a b\"]\n", nil, []string{"bin/worker", "--queue", "a b"}},
		// SVC-004-2.
		{"string_is_split", "    command: \"bin/worker --queue 'a b'\"\n", nil, []string{"bin/worker", "--queue", "a b"}},
		// SVC-004-3: no shell interprets the operator.
		{"operator_is_an_argument", "    command: \"migrate && serve\"\n", nil, []string{"migrate", "&&", "serve"}},
		// SVC-004-4: the command of the image is not replaced by the
		// definition; the entry point is.
		{"entry_point_only", "    entrypoint: [/bin/wrapper]\n", []string{"/bin/wrapper"}, nil},
		{"entry_point_removed", "    entrypoint: []\n", []string{}, nil},
		{"entry_point_as_a_string", "    entrypoint: \"/bin/wrapper --flag\"\n    command: [serve]\n", []string{"/bin/wrapper", "--flag"}, []string{"serve"}},
		{"a_dollar_stays", "    command: [echo, \"$HOME\", \"${HOME}\"]\n", nil, []string{"echo", "$HOME", "${HOME}"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			text := header + "services:\n  app:\n" + test.keys
			// A literal dollar sign is written twice in a configuration.
			text = strings.ReplaceAll(text, "$", "$$")
			s := spec(t, resolve(t, text).build(t, "app", "app-1"))
			if !reflect.DeepEqual(s.Entrypoint, test.wantEntrypoint) {
				t.Errorf("entry point: got %#v, want %#v", s.Entrypoint, test.wantEntrypoint)
			}
			if !reflect.DeepEqual(s.Command, test.wantCommand) {
				t.Errorf("command: got %#v, want %#v", s.Command, test.wantCommand)
			}
		})
	}
}

// value returns the value of a variable of a create request, and whether
// the request holds the variable.
func value(s engine.ContainerSpec, name string) (string, bool) {
	for _, variable := range s.Environment {
		if variable.Name == name {
			return variable.Value, true
		}
	}
	return "", false
}

// A value reaches the container as data: a number is taken as written,
// and a dollar sign arrives unchanged. No variable is added that the
// configuration does not state, apart from the release metadata.
//
// Spec: SVC-005
func TestBuild_Environment(t *testing.T) {
	c := one(t, "    environment:\n      WEB_CONCURRENCY: 4\n      PRICE_FORMAT: \"$$%.2f\"\n      RATE: 1.10\n      EMPTY: \"\"\n")
	s := spec(t, c)
	for name, want := range map[string]string{"WEB_CONCURRENCY": "4", "PRICE_FORMAT": "$%.2f", "RATE": "1.10", "EMPTY": ""} {
		if got, set := value(s, name); !set || got != want {
			t.Errorf("%s: got %q (set: %t), want %q", name, got, set, want)
		}
	}
	// SVC-005-2: nothing of the server is passed on.
	for _, variable := range s.Environment {
		if !strings.HasPrefix(variable.Name, "STARSHIFT_") && !slices.Contains([]string{"WEB_CONCURRENCY", "PRICE_FORMAT", "RATE", "EMPTY"}, variable.Name) {
			t.Errorf("variable %s: got it in the create request, want only the variables of the configuration and the release metadata", variable.Name)
		}
	}
}

// The entry of a server wins over those of its groups, variable by
// variable, and a server outside a group does not get its values.
//
// Spec: SVC-006
func TestBuild_ServerEnvironment(t *testing.T) {
	loaded := resolve(t, `version: 1
project: shop
servers:
  worker-1: {host: 203.0.113.11, groups: [workers]}
  worker-2: {host: 203.0.113.12, groups: [workers, workers-eu]}
  worker-3: {host: 203.0.113.13, groups: [workers, workers-eu]}
services:
  worker:
    servers: [workers]
    environment: {QUEUES: default}
    server_environment:
      workers-eu: {REGION: eu}
      worker-3: {QUEUES: "default,slow"}
`)
	tests := []struct {
		server     string
		wantQueues string
		wantRegion string
		hasRegion  bool
	}{
		{"worker-1", "default", "", false},
		{"worker-2", "default", "eu", true},
		{"worker-3", "default,slow", "eu", true},
	}
	hashes := map[string]string{}
	for _, test := range tests {
		c := loaded.build(t, "worker", test.server)
		s := spec(t, c)
		if got, _ := value(s, "QUEUES"); got != test.wantQueues {
			t.Errorf("QUEUES on %s: got %q, want %q", test.server, got, test.wantQueues)
		}
		if got, set := value(s, "REGION"); got != test.wantRegion || set != test.hasRegion {
			t.Errorf("REGION on %s: got %q (set: %t), want %q (set: %t)", test.server, got, set, test.wantRegion, test.hasRegion)
		}
		hashes[test.server] = c.Hash
	}
	if hashes["worker-1"] == hashes["worker-2"] || hashes["worker-2"] == hashes["worker-3"] {
		t.Errorf("definition hashes of servers with different values: got %v, want three different hashes", hashes)
	}
}

// Spec: SVC-007, REL-007
func TestBuild_ReleaseMetadata(t *testing.T) {
	loaded := resolve(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
  app-2: {host: 203.0.113.11}
services:
  web: {servers: [app-1, app-2]}
  db: {servers: [app-1], stateful: true, image: "postgres:17"}
`)
	first, second := spec(t, loaded.build(t, "web", "app-1")), spec(t, loaded.build(t, "web", "app-2"))
	want := map[string]string{
		"STARSHIFT_PROJECT":      "shop",
		"STARSHIFT_ENVIRONMENT":  "default",
		"STARSHIFT_SERVICE":      "web",
		"STARSHIFT_SERVER":       "app-1",
		"STARSHIFT_IMAGE_DIGEST": testDigest,
		"STARSHIFT_RELEASE":      testRelease,
		"STARSHIFT_VERSION":      testVersion,
	}
	for name, wanted := range want {
		if got, set := value(first, name); !set || got != wanted {
			t.Errorf("%s on app-1: got %q (set: %t), want %q", name, got, set, wanted)
		}
	}
	// SVC-007-1: the release is equal on both servers, the server differs.
	if got, _ := value(second, "STARSHIFT_SERVER"); got != "app-2" {
		t.Errorf("STARSHIFT_SERVER on app-2: got %q, want app-2", got)
	}
	if a, _ := value(first, "STARSHIFT_RELEASE"); a != testRelease {
		t.Errorf("STARSHIFT_RELEASE: got %q, want %q", a, testRelease)
	}
	// SVC-007-3: a stateful service has no variable of a release.
	db := spec(t, loaded.build(t, "db", "app-1"))
	for _, name := range []string{"STARSHIFT_SERVICE", "STARSHIFT_IMAGE_DIGEST"} {
		if _, set := value(db, name); !set {
			t.Errorf("%s of a stateful service: got no variable, want one", name)
		}
	}
	for _, name := range []string{"STARSHIFT_RELEASE", "STARSHIFT_VERSION"} {
		if _, set := value(db, name); set {
			t.Errorf("%s of a stateful service: got a variable, want none", name)
		}
	}
}

// Spec: SVC-013, SVC-014
func TestBuild_HostnameAndLabels(t *testing.T) {
	plain := spec(t, one(t, ""))
	if plain.Hostname != "app" {
		t.Errorf("host name without the key: got %q, want the name of the service", plain.Hostname)
	}
	if len(plain.Labels) != 0 {
		t.Errorf("labels without the key: got %v, want none", plain.Labels)
	}
	set := spec(t, one(t, "    hostname: main-node\n    labels: {com.example.team: storefront, prometheus.scrape: \"true\"}\n"))
	if set.Hostname != "main-node" {
		t.Errorf("host name: got %q, want main-node", set.Hostname)
	}
	want := map[string]string{"com.example.team": "storefront", "prometheus.scrape": "true"}
	if !reflect.DeepEqual(set.Labels, want) {
		t.Errorf("labels: got %v, want %v", set.Labels, want)
	}
}

// The readiness check of a service without a route follows the first row
// of SVC-015 that applies, and the health check of its container follows
// from it.
//
// Spec: SVC-015, SVC-017, SVC-018, SVC-019, SVC-020
func TestBuild_Readiness(t *testing.T) {
	withCheck := Image{Reference: testImage, HealthCheck: true}
	withStart := Image{Reference: testImage, HealthCheck: true, StartPeriod: true}
	tests := []struct {
		name      string
		keys      string
		image     Image
		wantReady Readiness
		wantCheck engine.HealthCheck
	}{
		// SVC-015-2: no health key and no health check of the image.
		{
			"running_period", "",
			Image{Reference: testImage},
			Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 10 * time.Second},
			engine.HealthCheck{},
		},
		{
			"running_period_set", "    health: {stable_period: 5s, readiness_timeout: 2m}\n",
			Image{Reference: testImage},
			Readiness{Check: CheckRunning, Timeout: 2 * time.Minute, StablePeriod: 5 * time.Second},
			engine.HealthCheck{},
		},
		// SVC-017-1 and SVC-017-2: the declared command, 30s, 5s and 3
		// retries, and a start period of the readiness timeout.
		{
			"command", "    health: {command: [pg_isready, -U, app]}\n",
			Image{Reference: testImage},
			Readiness{Check: CheckCommand, Timeout: 30 * time.Second},
			engine.HealthCheck{
				Command: []string{"pg_isready", "-U", "app"}, Interval: 30 * time.Second, Timeout: 5 * time.Second,
				Retries: 3, StartPeriod: 30 * time.Second, StartInterval: time.Second,
			},
		},
		// SVC-017-3: a string is run by the shell of the image.
		{
			"command_as_a_string", "    health: {command: \"curl -f http://localhost:8080/ping || exit 1\"}\n",
			Image{Reference: testImage},
			Readiness{Check: CheckCommand, Timeout: 30 * time.Second},
			engine.HealthCheck{
				Command: []string{"curl -f http://localhost:8080/ping || exit 1"}, Shell: true, Interval: 30 * time.Second,
				Timeout: 5 * time.Second, Retries: 3, StartPeriod: 30 * time.Second, StartInterval: time.Second,
			},
		},
		{
			"command_wins_over_the_image", "    health: {command: [check], readiness_timeout: 1m}\n", withStart,
			Readiness{Check: CheckCommand, Timeout: time.Minute},
			engine.HealthCheck{
				Command: []string{"check"}, Interval: 30 * time.Second, Timeout: 5 * time.Second,
				Retries: 3, StartPeriod: time.Minute, StartInterval: time.Second,
			},
		},
		// SVC-018-1: the command and the interval of the image stay, and
		// the container gets a start period of the readiness timeout.
		{
			"image_without_a_start_period", "", withCheck,
			Readiness{Check: CheckImage, Timeout: 30 * time.Second},
			engine.HealthCheck{StartPeriod: 30 * time.Second, StartInterval: time.Second},
		},
		{
			"image_with_a_start_period", "", withStart,
			Readiness{Check: CheckImage, Timeout: 30 * time.Second},
			engine.HealthCheck{},
		},
		// SVC-018-2.
		{
			"image_with_a_start_period_of_the_service", "    health: {start_period: 90s}\n", withCheck,
			Readiness{Check: CheckImage, Timeout: 30 * time.Second},
			engine.HealthCheck{StartPeriod: 90 * time.Second},
		},
		{
			"image_with_values_of_the_service", "    health: {interval: 10s, timeout: 2s, retries: 5, start_interval: 3s}\n", withCheck,
			Readiness{Check: CheckImage, Timeout: 30 * time.Second},
			engine.HealthCheck{Interval: 10 * time.Second, Timeout: 2 * time.Second, Retries: 5, StartPeriod: 30 * time.Second, StartInterval: 3 * time.Second},
		},
		// SVC-018-3: the health check is turned off, and the running
		// period decides.
		{
			"image_turned_off", "    health: {disable: true}\n", withCheck,
			Readiness{Check: CheckRunning, Timeout: 30 * time.Second, StablePeriod: 10 * time.Second},
			engine.HealthCheck{Disable: true},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := resolve(t, header+"services:\n  app:\n    enabled: true\n"+test.keys).request("app", "app-1")
			request.Image = test.image
			c, err := Build(request)
			if err != nil {
				t.Fatalf("Build: got error %v, want a definition", err)
			}
			if c.Readiness != test.wantReady {
				t.Errorf("readiness: got %+v, want %+v", c.Readiness, test.wantReady)
			}
			if got := spec(t, c).HealthCheck; !reflect.DeepEqual(got, test.wantCheck) {
				t.Errorf("health check:\n got %+v\nwant %+v", got, test.wantCheck)
			}
		})
	}
}

// Spec: SVC-023, SVC-026, SVC-027, SVC-028
func TestBuild_StopRestartAndReplacement(t *testing.T) {
	defaults := one(t, "")
	s := spec(t, defaults)
	// SVC-028-1, REL-009-1.
	if s.RestartPolicy != engine.RestartUnlessStopped || s.RestartRetries != 0 {
		t.Errorf("restart policy without the key: got %q with %d retries, want unless-stopped", s.RestartPolicy, s.RestartRetries)
	}
	if s.StopSignal != "" || s.StopTimeout != 30*time.Second {
		t.Errorf("stop settings without the keys: got signal %q and timeout %v, want the signal of the image and 30s", s.StopSignal, s.StopTimeout)
	}
	if s.Init {
		t.Errorf("init without the key: got true, want false")
	}

	tests := []struct {
		name        string
		keys        string
		wantPolicy  engine.RestartPolicy
		wantRetries int
		wantSignal  string
		wantTimeout time.Duration
		wantMode    string
	}{
		// SVC-026-1.
		{"stop_timeout", "    stop_timeout: 2m\n", engine.RestartUnlessStopped, 0, "", 2 * time.Minute, state.ModeStartFirst},
		{"stop_signal", "    stop_signal: SIGQUIT\n", engine.RestartUnlessStopped, 0, "SIGQUIT", 30 * time.Second, state.ModeStartFirst},
		{"restart_no", "    restart: \"no\"\n", engine.RestartNo, 0, "", 30 * time.Second, state.ModeStartFirst},
		{"restart_always", "    restart: always\n", engine.RestartAlways, 0, "", 30 * time.Second, state.ModeStartFirst},
		{"restart_on_failure", "    restart: on-failure\n", engine.RestartOnFailure, 0, "", 30 * time.Second, state.ModeStartFirst},
		{"restart_on_failure_limited", "    restart: on-failure:3\n", engine.RestartOnFailure, 3, "", 30 * time.Second, state.ModeStartFirst},
		{"stop_first", "    replacement: stop-first\n", engine.RestartUnlessStopped, 0, "", 30 * time.Second, state.ModeStopFirst},
		{"stop_first_for_a_writable_volume", "    volumes: [data:/data]\n", engine.RestartUnlessStopped, 0, "", 30 * time.Second, state.ModeStopFirst},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := one(t, test.keys)
			s := spec(t, c)
			if s.RestartPolicy != test.wantPolicy || s.RestartRetries != test.wantRetries {
				t.Errorf("restart policy: got %q with %d retries, want %q with %d", s.RestartPolicy, s.RestartRetries, test.wantPolicy, test.wantRetries)
			}
			if s.StopSignal != test.wantSignal || s.StopTimeout != test.wantTimeout {
				t.Errorf("stop settings: got %q and %v, want %q and %v", s.StopSignal, s.StopTimeout, test.wantSignal, test.wantTimeout)
			}
			if c.Mode != test.wantMode {
				t.Errorf("replacement mode: got %q, want %q", c.Mode, test.wantMode)
			}
		})
	}
	t.Run("init", func(t *testing.T) {
		if !spec(t, one(t, "    init: true\n")).Init {
			t.Errorf("init: got false, want true")
		}
	})
	t.Run("stop_timeout_of_the_project", func(t *testing.T) {
		c := resolve(t, header+"services:\n  app: {}\ndeploy: {stop_timeout: 45s}\n").build(t, "app", "app-1")
		if got := spec(t, c).StopTimeout; got != 45*time.Second {
			t.Errorf("stop timeout: got %v, want 45s", got)
		}
	})
}

// Spec: SVC-034
func TestBuild_Logging(t *testing.T) {
	tests := []struct {
		name string
		keys string
		want engine.Logging
	}{
		// SVC-034-1.
		{"default", "", engine.Logging{Driver: "local", Options: map[string]string{"max-size": "20m", "max-file": "5", "compress": "true"}}},
		// SVC-035-1.
		{
			"limits", "    logging: {options: {max-size: 50m, max-file: 3}}\n",
			engine.Logging{Driver: "local", Options: map[string]string{"max-size": "50m", "max-file": "3", "compress": "true"}},
		},
		{
			"json_file", "    logging: {driver: json-file, options: {max-size: 10m}}\n",
			engine.Logging{Driver: "json-file", Options: map[string]string{"max-size": "10m", "max-file": "5"}},
		},
		{"journald", "    logging: {driver: journald, options: {tag: shop}}\n", engine.Logging{Driver: "journald", Options: map[string]string{"tag": "shop"}}},
		// SVC-035-4: starshift sets no logging configuration.
		{"engine_default", "    logging: {driver: engine-default}\n", engine.Logging{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := spec(t, one(t, test.keys)).Logging
			if got.Driver != test.want.Driver || len(got.Options) != len(test.want.Options) {
				t.Fatalf("logging: got %+v, want %+v", got, test.want)
			}
			for name, value := range test.want.Options {
				if got.Options[name] != value {
					t.Errorf("option %s: got %q, want %q", name, got.Options[name], value)
				}
			}
		})
	}
}

// Spec: SVC-036
func TestBuild_Resources(t *testing.T) {
	tests := []struct {
		name string
		keys string
		want engine.Resources
	}{
		// SVC-036-4: no limit of its own.
		{"unlimited", "", engine.Resources{PidsLimit: 4096}},
		// SVC-036-1.
		{"limits", "    mem_limit: 512MiB\n    cpus: 1.5\n", engine.Resources{Memory: 536870912, NanoCPUs: 1500000000, PidsLimit: 4096}},
		{"whole_processors", "    cpus: 8\n", engine.Resources{NanoCPUs: 8000000000, PidsLimit: 4096}},
		{"hundredths", "    cpus: 0.05\n", engine.Resources{NanoCPUs: 50000000, PidsLimit: 4096}},
		{"two_decimal_places", "    cpus: 2.50\n", engine.Resources{NanoCPUs: 2500000000, PidsLimit: 4096}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := spec(t, one(t, test.keys)).Resources; got != test.want {
				t.Errorf("resources: got %+v, want %+v", got, test.want)
			}
		})
	}
}

// The safety settings of each kind of service, and each key that changes
// one.
//
// Spec: SVC-038, SVC-039, SVC-041, SEC-027
func TestBuild_SafetySettings(t *testing.T) {
	application := engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{}}
	tests := []struct {
		name     string
		stateful bool
		keys     string
		want     engine.Security
		wantPids int64
		wantUser string
	}{
		// SVC-038-1: new privileges forbidden, 4,096 processes, all
		// capabilities dropped, a writable root file system, no
		// privileged mode and its own process namespace.
		{"application_service", false, "", application, 4096, ""},
		// SVC-038-2: the default capabilities of Docker.
		{"stateful_service", true, "", engine.Security{NoNewPrivileges: true, CapDrop: []string{}, CapAdd: []string{}}, 4096, ""},
		// SVC-038-3.
		{
			"no_limits", false, "    pids_limit: unlimited\n    no_new_privileges: false\n",
			engine.Security{CapDrop: []string{"ALL"}, CapAdd: []string{}},
			0, "",
		},
		{"process_limit", false, "    pids_limit: 100\n", application, 100, ""},
		// SVC-039-1: all dropped, exactly three added.
		{
			"capabilities_added", false, "    cap_add: [CHOWN, SETUID, SETGID]\n",
			engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN", "SETGID", "SETUID"}},
			4096, "",
		},
		// SVC-039-2: nothing dropped, nothing added.
		{"default_set_of_docker", false, "    cap_drop: []\n", engine.Security{NoNewPrivileges: true, CapDrop: []string{}, CapAdd: []string{}}, 4096, ""},
		{
			"single_capabilities_dropped", false, "    cap_drop: [NET_RAW, MKNOD]\n",
			engine.Security{NoNewPrivileges: true, CapDrop: []string{"MKNOD", "NET_RAW"}, CapAdd: []string{}},
			4096, "",
		},
		{
			"stateful_with_all_dropped", true, "    cap_drop: [ALL]\n    cap_add: [CHOWN]\n",
			engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{"CHOWN"}},
			4096, "",
		},
		// SVC-040-3 and SVC-040-1.
		{"read_only", false, "    read_only: true\n", engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{}, ReadOnly: true}, 4096, ""},
		// SVC-041-1: the user of the configuration; without the key the
		// user of the image.
		{"user", false, "    user: \"1000:1000\"\n", application, 4096, "1000:1000"},
		{"user_as_a_number", false, "    user: 1000\n", application, 4096, "1000"},
		// SVC-042-2: the process namespace of the server, not privileged.
		{
			"host_pid", false, "    pid: host\n    exceptions: [host_pid]\n",
			engine.Security{NoNewPrivileges: true, CapDrop: []string{"ALL"}, CapAdd: []string{}, PIDMode: engine.PIDModeHost},
			4096, "",
		},
		{
			"privileged", true, "    privileged: true\n    exceptions: [privileged]\n",
			engine.Security{NoNewPrivileges: true, CapDrop: []string{}, CapAdd: []string{}, Privileged: true},
			4096, "",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			keys := test.keys
			if test.stateful {
				keys = "    stateful: true\n    image: \"postgres:17\"\n" + keys
			}
			c := one(t, keys)
			s := spec(t, c)
			if !reflect.DeepEqual(s.Security, test.want) {
				t.Errorf("security settings:\n got %+v\nwant %+v", s.Security, test.want)
			}
			if s.Resources.PidsLimit != test.wantPids {
				t.Errorf("process limit: got %d, want %d", s.Resources.PidsLimit, test.wantPids)
			}
			if s.User != test.wantUser {
				t.Errorf("user: got %q, want %q", s.User, test.wantUser)
			}
			// No mount of the Docker socket without its exception.
			for _, mount := range s.Mounts {
				if strings.HasSuffix(mount.Source, "docker.sock") {
					t.Errorf("mounts: got a mount of the Docker socket, want none")
				}
			}
		})
	}
}

// A blocked setting without its named exception gives no definition: the
// validation of the configuration refuses it, for both kinds of service,
// and with the exception the definition holds the setting and the
// exception.
//
// Spec: SVC-042, SVC-043, SEC-027
func TestBuild_BlockedSettings(t *testing.T) {
	tests := []struct {
		name      string
		setting   string
		exception string
		holds     func(Definition) bool
	}{
		{"privileged", "    privileged: true\n", "privileged", func(d Definition) bool { return d.Safety.Privileged }},
		{"host_pid", "    pid: host\n", "host_pid", func(d Definition) bool { return d.Safety.PID == "host" }},
		{"docker_socket", "    volumes: [\"/var/run/docker.sock:/var/run/docker.sock\"]\n", "docker_socket", func(d Definition) bool {
			return slices.ContainsFunc(d.Mounts, func(m Mount) bool { return m.Type == MountBind && m.Source == "/var/run/docker.sock" })
		}},
		{"docker_socket_under_run", "    volumes: [\"/run/docker.sock:/var/run/docker.sock:ro\"]\n", "docker_socket", func(d Definition) bool {
			return slices.ContainsFunc(d.Mounts, func(m Mount) bool { return m.Type == MountBind && m.Source == "/run/docker.sock" })
		}},
	}
	kinds := map[string]string{"application": "", "stateful": "    stateful: true\n    image: \"postgres:17\"\n"}
	for _, test := range tests {
		for kind, keys := range kinds {
			t.Run(test.name+"_"+kind, func(t *testing.T) {
				text := header + "services:\n  app:\n" + keys + test.setting
				_, err := try(t, text)
				var invalid *config.InvalidError
				if !errors.As(err, &invalid) {
					t.Fatalf("the setting without its exception: got error %v, want an invalid configuration", err)
				}
				named := slices.ContainsFunc(invalid.Diagnostics, func(d config.Diagnostic) bool {
					return strings.Contains(d.Message, "app") && strings.Contains(d.Message, "exception "+test.exception)
				})
				if !named {
					t.Errorf("diagnostics: got %v, want one that names the service and the exception %s", invalid.Diagnostics, test.exception)
				}

				c := resolve(t, text+"    exceptions: ["+test.exception+"]\n").build(t, "app", "app-1")
				if !test.holds(c.Definition) {
					t.Errorf("the definition with the exception: got %+v, want the setting", c.Definition.Safety)
				}
				// SVC-043-3: the definition of the record holds the exception.
				if !slices.Equal(c.Definition.Safety.Exceptions, []string{test.exception}) {
					t.Errorf("exceptions of the definition: got %v, want [%s]", c.Definition.Safety.Exceptions, test.exception)
				}
			})
		}
	}
}

// Spec: NET-004, NET-011
func TestBuild_Networks(t *testing.T) {
	// NET-004 for a service without a route: the default network with the
	// gateway priority 100, on which the container carries the name of its
	// service, and no other network.
	plain := spec(t, one(t, ""))
	want := []engine.Attachment{{Network: "shop-default-default", Aliases: []string{"app"}, GatewayPriority: 100}}
	if !reflect.DeepEqual(plain.Networks, want) {
		t.Errorf("networks of a service without a route:\n got %+v\nwant %+v", plain.Networks, want)
	}
	// The name is the same for every release and on every server.
	loaded := resolve(t, "version: 1\nproject: shop\nservers:\n  a: {host: 203.0.113.10}\n  b: {host: 203.0.113.11}\nservices:\n  app: {servers: [a, b]}\n")
	if a, b := spec(t, loaded.build(t, "app", "a")), spec(t, loaded.build(t, "app", "b")); !reflect.DeepEqual(a.Networks, b.Networks) {
		t.Errorf("networks on two servers: got %+v and %+v, want the same", a.Networks, b.Networks)
	}

	// NET-023 and NET-024: further aliases on the default network only,
	// and the alias of the project, environment and service on an
	// external network, with the gateway priority 0.
	set := spec(t, one(t, "    network: {aliases: [storefront], external: [monitoring, backup]}\n"))
	want = []engine.Attachment{
		{Network: "shop-default-default", Aliases: []string{"app", "storefront"}, GatewayPriority: 100},
		{Network: "backup", Aliases: []string{"shop-default-app"}},
		{Network: "monitoring", Aliases: []string{"shop-default-app"}},
	}
	if !reflect.DeepEqual(set.Networks, want) {
		t.Errorf("networks with aliases and external networks:\n got %+v\nwant %+v", set.Networks, want)
	}
	for _, attachment := range set.Networks[1:] {
		if slices.Contains(attachment.Aliases, "app") || slices.Contains(attachment.Aliases, "storefront") {
			t.Errorf("aliases on the external network %s: got %v, want neither the service name nor an alias of the default network", attachment.Network, attachment.Aliases)
		}
	}
}

// Spec: DAT-021, SVC-040
func TestBuild_Mounts(t *testing.T) {
	c := one(t, `    volumes:
      - uploads:/app/public/uploads
      - /srv/certs/corporate:/etc/ssl/corporate:ro
      - {type: volume, source: legacy_reports, target: /reports, external: true}
      - {source: cache, target: /app/cache, shared: true, read_only: true}
      - {type: bind, source: /srv/data, target: /data}
    tmpfs:
      - /tmp
      - {path: /app/tmp/pids, size: 1MiB}
`)
	want := []Mount{
		{Type: MountVolume, Source: "shop-default-cache", Target: "/app/cache", ReadOnly: true, Shared: true},
		{Type: MountVolume, Source: "shop-default-uploads", Target: "/app/public/uploads"},
		{Type: MountTmpfs, Target: "/app/tmp/pids", Size: 1 << 20},
		{Type: MountBind, Source: "/srv/data", Target: "/data"},
		{Type: MountBind, Source: "/srv/certs/corporate", Target: "/etc/ssl/corporate", ReadOnly: true},
		{Type: MountVolume, Source: "legacy_reports", Target: "/reports", External: true},
		{Type: MountTmpfs, Target: "/tmp"},
	}
	if !reflect.DeepEqual(c.Definition.Mounts, want) {
		t.Errorf("mounts of the definition:\n got %+v\nwant %+v", c.Definition.Mounts, want)
	}
	s := spec(t, c)
	if len(s.Mounts) != len(want) {
		t.Fatalf("mounts of the create request: got %d, want %d", len(s.Mounts), len(want))
	}
	for i, mount := range want {
		got := s.Mounts[i]
		if string(got.Type) != mount.Type || got.Source != mount.Source || got.Target != mount.Target || got.ReadOnly != mount.ReadOnly || got.Size != mount.Size {
			t.Errorf("mount %d of the create request: got %+v, want that of %+v", i, got, mount)
		}
	}
}

// A key whose part of the definition is not built gives no definition,
// and a definition that refers to a secret gives no create request.
func TestBuild_Unsupported(t *testing.T) {
	tests := []struct {
		name string
		text string
		key  string
	}{
		{"a certificate of a public authority", header + "services:\n  app:\n    port: 3000\n    routes: [{hosts: [shop.example.com]}]\n", "routes[0].tls"},
		{"a supplied certificate", header + "secrets:\n  c: {environment: C}\n  k: {environment: K}\nservices:\n  app:\n    port: 3000\n    routes: [{hosts: [shop.example.com], tls: {mode: files, certificate: {secret: c}, key: {secret: k}}}]\n", "routes[0].tls"},
		{"an allow-list", header + "services:\n  app:\n    port: 3000\n    routes: [{hosts: [shop.example.com], tls: \"off\", allow_ips: [192.0.2.0/24]}]\n", "routes[0].allow_ips"},
		{"a limit of the body", header + "services:\n  app:\n    port: 3000\n    routes: [{hosts: [shop.example.com], tls: \"off\", max_body_size: 1MiB}]\n", "routes[0].max_body_size"},
		{"a stop-first replacement with a route", header + "services:\n  app:\n    port: 3000\n    replacement: stop-first\n    routes: [{hosts: [shop.example.com], tls: \"off\"}]\n", "routes"},
		{"secret files of a read-only root filesystem", header + "secrets:\n  api_key: {environment: KEY}\nservices:\n  app:\n    read_only: true\n    secrets: [api_key]\n", "secrets"},
		{"files", header + "services:\n  app:\n    files: [{content: hello, target: /etc/motd}]\n", "files"},
		{"assets", header + "services:\n  app:\n    assets: /app/public/assets\n", "assets"},
		{"publish", header + "services:\n  app:\n    publish: [{published: 5432, exposure: loopback}]\n", "publish"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Build(resolve(t, test.text).request("app", "app-1"))
			var refused *UnsupportedError
			if !errors.As(err, &refused) {
				t.Fatalf("Build: got error %v, want an *UnsupportedError", err)
			}
			if refused.Key != test.key || refused.Service != "app" || refused.Requirement == "" {
				t.Errorf("error: got %+v, want the service app, the key %s and a requirement", refused, test.key)
			}
		})
	}
	t.Run("empty_lists_are_no_use", func(t *testing.T) {
		one(t, "    secrets: []\n    files: []\n    publish: []\n")
	})
}

// The definition holds the reference to a secret and never a value, and
// the hash needs none.
//
// Spec: REL-002, SCT-016
func TestBuild_SecretReference(t *testing.T) {
	text := header + "secrets:\n  db_password: {environment: SHOP_DB_PASSWORD}\nservices:\n  app:\n    environment:\n      DATABASE_PASSWORD: {secret: db_password}\n"
	c := resolve(t, text).build(t, "app", "app-1")
	want := []Variable{{Name: "DATABASE_PASSWORD", Secret: "db_password"}}
	if !reflect.DeepEqual(c.Definition.Environment, want) {
		t.Errorf("environment of the definition: got %+v, want %+v", c.Definition.Environment, want)
	}
	if got := c.Definition.Secrets(); !slices.Equal(got, []string{"db_password"}) {
		t.Errorf("secrets of the definition: got %v, want [db_password]", got)
	}
	_, err := c.Spec()
	var refused *UnsupportedError
	if !errors.As(err, &refused) || refused.Key != "environment.DATABASE_PASSWORD" {
		t.Errorf("Spec: got error %v, want an *UnsupportedError for environment.DATABASE_PASSWORD", err)
	}
}

// The secrets of the list secrets are files of the definition: the name
// of each secret, its path in the container and its mode, in the order of
// the paths, and never a value. A name alone lies in /run/secrets with
// the mode 0400, and so does a target that is a file name. The hash
// covers them, and a definition without one has the hash that it had
// before files were part of a definition. A container with secret files
// gives no create request without their values.
//
// Spec: SCT-017, SCT-018, REL-002, SCT-010
func TestBuild_SecretFiles(t *testing.T) {
	const declared = header + "secrets:\n  api_key: {environment: KEY}\n  client_bundle: {file: ./bundle.p12, format: binary}\n  signing_key: {environment: SIGNING}\n"
	text := declared + "services:\n  app:\n    secrets:\n      - api_key\n      - source: client_bundle\n        target: client.p12\n      - source: signing_key\n        target: /etc/myapp/signing.pem\n        mode: \"0440\"\n"
	c := resolve(t, text).build(t, "app", "app-1")
	want := []SecretFile{
		{Secret: "signing_key", Target: "/etc/myapp/signing.pem", Mode: "0440"},
		{Secret: "api_key", Target: "/run/secrets/api_key", Mode: "0400"},
		{Secret: "client_bundle", Target: "/run/secrets/client.p12", Mode: "0400"},
	}
	if !reflect.DeepEqual(c.Definition.SecretFiles, want) {
		t.Errorf("secret files of the definition:\n got %+v\nwant %+v", c.Definition.SecretFiles, want)
	}
	if got := c.Definition.Secrets(); !slices.Equal(got, []string{"api_key", "client_bundle", "signing_key"}) {
		t.Errorf("secrets of the definition: got %v, want the three secrets of the files", got)
	}
	if got := c.Definition.Variables(); len(got) != 0 {
		t.Errorf("secrets of the environment: got %v, want none", got)
	}
	if got := want[0].Permissions(); got != 0o440 {
		t.Errorf("permissions of %s: got %o, want 440", want[0].Target, got)
	}
	encoded, err := c.Definition.Encode()
	if err != nil || !strings.Contains(string(encoded), `"secret_files":[{"secret":"signing_key","target":"/etc/myapp/signing.pem","mode":"0440"}`) {
		t.Errorf("JSON form: got %s with error %v, want the secret files in it", encoded, err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded.SecretFiles, want) || decoded.Hash() != c.Hash {
		t.Errorf("decoded JSON form: got %+v with error %v, want the secret files and the hash again", decoded.SecretFiles, err)
	}
	if _, err := c.Spec(); err == nil {
		t.Errorf("Spec: got no error, want an *UnsupportedError for a container whose files need values")
	}

	// Without secret files the JSON form and the canonical form have no
	// member of them, so the hash is that of scheme 1 as it was.
	plain := resolve(t, declared+"services:\n  app:\n    secrets: []\n").build(t, "app", "app-1")
	encoded, err = plain.Definition.Encode()
	if err != nil || strings.Contains(string(encoded)+string(plain.Definition.Canonical()), "secret_files") {
		t.Errorf("forms of a definition without secret files: got %s, want no member secret_files", encoded)
	}
	withFiles := plain.Definition
	withFiles.SecretFiles = []SecretFile{{Secret: "api_key", Target: "/run/secrets/api_key", Mode: "0400"}}
	if withFiles.Hash() == plain.Hash {
		t.Errorf("hash: got the same hash with and without a secret file, want the files covered by the hash")
	}
	withMode := withFiles
	withMode.SecretFiles = []SecretFile{{Secret: "api_key", Target: "/run/secrets/api_key", Mode: "0440"}}
	if withMode.Hash() == withFiles.Hash() {
		t.Errorf("hash: got the same hash for two modes of a file, want the mode covered by the hash")
	}
}

func TestBuild_InputErrors(t *testing.T) {
	loaded := resolve(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
  app-2: {host: 203.0.113.11}
services:
  web: {servers: [app-1]}
  off: {servers: [app-1], enabled: false}
  db: {servers: [app-1], stateful: true, image: "postgres:17"}
`)
	onServer, _ := loaded.effective.OnServer("app-1")
	tests := []struct {
		name   string
		change func(*Request)
		field  string
	}{
		{"no_configuration", func(r *Request) { r.Effective = nil }, "configuration"},
		{"no_inventory", func(r *Request) { r.Inventory = nil }, "configuration"},
		{"configuration_of_one_server", func(r *Request) { r.Effective = onServer }, "configuration"},
		{"inventory_of_another_environment", func(r *Request) {
			other := *r.Inventory
			other.Environment = "staging"
			r.Inventory = &other
		}, "configuration"},
		{"unknown_service", func(r *Request) { r.Service = "api" }, "service"},
		{"disabled_service", func(r *Request) { r.Service = "off" }, "service"},
		{"server_without_the_service", func(r *Request) { r.Server = "app-2" }, "server"},
		{"unknown_server", func(r *Request) { r.Server = "app-9" }, "server"},
		{"image_by_tag", func(r *Request) { r.Image.Reference = "registry.example.com/shop:1.4.0" }, "image"},
		{"image_with_a_short_digest", func(r *Request) { r.Image.Reference = "registry.example.com/shop@sha256:1111" }, "image"},
		{"release_without_its_form", func(r *Request) { r.Release.ID = "release-1" }, "release"},
		{"release_without_a_version", func(r *Request) { r.Release.Version = "" }, "release"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := loaded.request("web", "app-1")
			test.change(&request)
			_, err := Build(request)
			var input *InputError
			if !errors.As(err, &input) {
				t.Fatalf("Build: got error %v, want an *InputError", err)
			}
			if input.Field != test.field || input.Problem == "" {
				t.Errorf("error: got %+v, want the field %s and a problem", input, test.field)
			}
		})
	}
	t.Run("stateful_service_needs_no_release", func(t *testing.T) {
		request := loaded.request("db", "app-1")
		request.Release = Release{}
		c, err := Build(request)
		if err != nil {
			t.Fatalf("Build: got error %v, want a definition", err)
		}
		if c.Release != "" || c.Version != "" || !c.Stateful || c.Mode != state.ModeStopFirst {
			t.Errorf("container of a stateful service: got release %q, version %q, stateful %t, mode %q; want no release, stateful and stop-first",
				c.Release, c.Version, c.Stateful, c.Mode)
		}
	})
}

// A configuration that did not pass its validation gives an error that
// wraps ErrNotValid, and no definition.
func TestBuild_NotValid(t *testing.T) {
	loaded := resolve(t, header+"services:\n  app: {}\n")
	tests := []struct {
		name   string
		change func(service *config.Node)
	}{
		{"restart", func(service *config.Node) { put(service, "restart", scalar("sometimes")) }},
		{"limited_restart_of_another_policy", func(service *config.Node) { put(service, "restart", scalar("always:3")) }},
		{"stop_timeout", func(service *config.Node) { put(service, "stop_timeout", scalar("soon")) }},
		{"no_stop_timeout", func(service *config.Node) { put(service, "stop_timeout", &config.Node{Kind: config.KindList}) }},
		{"init", func(service *config.Node) { put(service, "init", scalar("yes")) }},
		{"cpus", func(service *config.Node) { put(service, "cpus", scalar("1.234")) }},
		{"mem_limit", func(service *config.Node) { put(service, "mem_limit", scalar("much")) }},
		{"pids_limit", func(service *config.Node) { put(service, "pids_limit", scalar("0")) }},
		{"pid", func(service *config.Node) { put(service, "pid", scalar("container")) }},
		{"replacement", func(service *config.Node) { put(service, "replacement", scalar("rolling")) }},
		{"command_without_an_argument", func(service *config.Node) { put(service, "command", scalar("   ")) }},
		{"command_as_an_empty_list", func(service *config.Node) { put(service, "command", &config.Node{Kind: config.KindList}) }},
		{"environment", func(service *config.Node) {
			put(service, "environment", &config.Node{Kind: config.KindMap, Entries: []config.Entry{{Key: "A", Value: &config.Node{Kind: config.KindList}}}})
		}},
		{"volume", func(service *config.Node) {
			put(service, "volumes", &config.Node{Kind: config.KindList, Items: []*config.Node{scalar("only-a-target")}})
		}},
		{"tmpfs", func(service *config.Node) {
			put(service, "tmpfs", &config.Node{Kind: config.KindList, Items: []*config.Node{{Kind: config.KindList}}})
		}},
		{"labels", func(service *config.Node) { put(service, "labels", scalar("none")) }},
		{"health", func(service *config.Node) { put(service, "health", scalar("none")) }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := loaded.request("app", "app-1")
			request.Effective = changed(t, loaded.effective, test.change)
			_, err := Build(request)
			if !errors.Is(err, ErrNotValid) {
				t.Errorf("Build: got error %v, want one that wraps ErrNotValid", err)
			}
			if err != nil && !strings.Contains(err.Error(), "services.app") {
				t.Errorf("error: got %q, want one that names the key path below services.app", err)
			}
		})
	}
	t.Run("no_project", func(t *testing.T) {
		request := loaded.request("app", "app-1")
		copied := *loaded.effective
		document := *loaded.effective.Document
		document.Entries = slices.DeleteFunc(slices.Clone(document.Entries), func(e config.Entry) bool { return e.Key == "project" })
		copied.Document = &document
		request.Effective = &copied
		if _, err := Build(request); !errors.Is(err, ErrNotValid) || !strings.Contains(err.Error(), "project has no value") {
			t.Errorf("Build: got error %v, want one that wraps ErrNotValid and names the project", err)
		}
	})
}

// scalar returns a scalar of a document.
func scalar(text string) *config.Node {
	return &config.Node{Kind: config.KindScalar, Text: text, Style: config.StylePlain}
}

// put sets a key of a map of a document that the test owns.
func put(holder *config.Node, key string, value *config.Node) {
	for i := range holder.Entries {
		if holder.Entries[i].Key == key {
			holder.Entries[i].Value = value
			return
		}
	}
	holder.Entries = append(holder.Entries, config.Entry{Key: key, Value: value})
}

// changed returns an effective configuration in which the definition of
// the service app is a copy that the test has changed. The configuration
// given is not changed.
func changed(t *testing.T, effective *config.Effective, change func(service *config.Node)) *config.Effective {
	t.Helper()
	copied := *effective
	document := *effective.Document
	document.Entries = slices.Clone(effective.Document.Entries)
	for i, entry := range document.Entries {
		if entry.Key != "services" {
			continue
		}
		services := *entry.Value
		services.Entries = slices.Clone(entry.Value.Entries)
		for j, definition := range services.Entries {
			if definition.Key != "app" {
				continue
			}
			service := *definition.Value
			service.Entries = slices.Clone(definition.Value.Entries)
			change(&service)
			services.Entries[j].Value = &service
		}
		document.Entries[i].Value = &services
	}
	copied.Document = &document
	return &copied
}
