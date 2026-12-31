package definition

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/brmnl/starshift/internal/engine"
)

// taskProject is the configuration of the tests of a task: the service
// web on two servers with settings of every group that a task takes
// over, the stateful service db, and tasks with and without settings of
// their own.
const taskProject = `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
  app-2: {host: 203.0.113.11}
secrets:
  db_password: {environment: SHOP_DB_PASSWORD}
  admin_token: {environment: SHOP_ADMIN_TOKEN}
services:
  web:
    servers: [app-2, app-1]
    entrypoint: ["/usr/bin/tini", "--"]
    command: ["bin/rails", "server"]
    working_dir: /app
    user: "1000:1000"
    hostname: shop-web
    labels: {com.example.team: shop}
    init: true
    environment:
      RAILS_ENV: production
      DATABASE_PASSWORD: {secret: db_password}
    server_environment:
      app-2: {REGION: north}
    health: {command: ["bin/healthy"], interval: 5s}
    restart: always
    stop_signal: SIGQUIT
    stop_timeout: 45s
    mem_limit: 512m
    cpus: "1.5"
    read_only: true
    tmpfs: ["/tmp"]
    cap_add: [NET_BIND_SERVICE]
    logging: {driver: json-file, options: {max-size: 10m}}
    network: {aliases: [shop], external: [metrics]}
    volumes:
      - uploads:/app/uploads
      - /srv/shop/config:/app/config:ro
  db:
    image: postgres@sha256:3333333333333333333333333333333333333333333333333333333333333333
    stateful: true
    servers: [app-1]
    volumes: ["pgdata:/var/lib/postgresql/data"]
tasks:
  migrate:
    service: web
    command: ["bin/rails", "db:migrate"]
  console:
    service: web
    server: app-2
    entrypoint: []
    command: bin/rails console
    timeout: 0s
    environment:
      RAILS_ENV: maintenance
      ADMIN_TOKEN: {secret: admin_token}
    volumes:
      - uploads:/app/uploads:ro
      - /srv/backups:/backups
  db-dump:
    service: db
    command: ["pg_dump", "shop"]
    timeout: 20m
    volumes: ["/srv/backups:/backups"]
`

// task returns the request for a task of taskProject, with the image and
// the release of the tests.
func (r resolved) task(name string) TaskRequest {
	return TaskRequest{
		Effective: r.effective,
		Inventory: r.inventory,
		Task:      name,
		Image:     Image{Reference: testImage},
		Release:   Release{ID: testRelease, Version: testVersion},
	}
}

// buildTask returns the definition of a task container.
func buildTask(tb testing.TB, request TaskRequest) Task {
	tb.Helper()
	task, err := BuildTask(request)
	if err != nil {
		tb.Fatalf("BuildTask(%q on %q): got error %v, want a definition", request.Task, request.Server, err)
	}
	return task
}

// renderedTask is what a golden file of a task holds: what a run is told
// about the task, the rendered definition with its hash, and the create
// request that follows from it.
type renderedTask struct {
	Task     string
	Service  string
	Server   string
	Timeout  string
	Hash     string
	BaseHash string
	Mounts   []TaskMount
	Secrets  []TaskSecret
	rendered
}

// renderTask returns what the golden file of a task holds.
func renderTask(task Task) renderedTask {
	return renderedTask{
		Task:     task.Name,
		Service:  task.Service,
		Server:   task.Server,
		Timeout:  Duration(task.Timeout).String(),
		Hash:     task.Hash,
		BaseHash: task.BaseHash,
		Mounts:   task.Mounts,
		Secrets:  task.Secrets,
		rendered: render(task.Container),
	}
}

// The generated definition of a task container against that of its base
// service: for a task without settings of its own, for a task that sets
// every key a task has, for an ad hoc command and for a task of a
// stateful service. The files of the base services lie beside them, so
// that every difference can be read.
//
// Spec: TSK-002, TSK-003
func TestBuildTask_Golden(t *testing.T) {
	loaded := resolve(t, taskProject)
	t.Run("base_service", func(t *testing.T) {
		golden(t, "task/base_service.golden.json", indented(t, render(loaded.build(t, "web", "app-1"))))
	})
	t.Run("stateful_base_service", func(t *testing.T) {
		golden(t, "task/stateful_base_service.golden.json", indented(t, render(loaded.build(t, "db", "app-1"))))
	})
	adHoc := loaded.task("")
	adHoc.Service, adHoc.Arguments = "web", []string{"sh", "-c", "echo $HOME; ls /tmp"}
	withOptions := loaded.task("migrate")
	withOptions.Arguments, withOptions.NoVolumes, withOptions.NoSecrets = []string{"VERSION=20260101"}, true, true
	tests := []struct {
		name    string
		request TaskRequest
	}{
		{name: "without_own_settings", request: loaded.task("migrate")},
		{name: "with_own_settings", request: loaded.task("console")},
		{name: "without_volumes_and_secrets", request: withOptions},
		{name: "ad_hoc_command", request: adHoc},
		{name: "of_a_stateful_service", request: loaded.task("db-dump")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			golden(t, "task/"+test.name+".golden.json", indented(t, renderTask(buildTask(t, test.request))))
		})
	}
}

// taskSpec returns the create request of a task whose environment refers
// to no secret.
func taskSpec(t *testing.T, task Task) engine.ContainerSpec {
	t.Helper()
	return spec(t, task.Container)
}

// A task takes over the settings of its base service and changes only
// what it states: its command, its environment variable by variable, and
// its entry point and volumes where it sets them. The service is left as
// it is.
//
// Spec: TSK-002
func TestBuildTask_TakesOverTheBaseService(t *testing.T) {
	loaded := resolve(t, taskProject)
	base := loaded.build(t, "web", "app-1")
	before := base.Definition.normal()
	request := loaded.task("migrate")
	request.NoSecrets = true
	task := buildTask(t, request)
	d := task.Definition

	if !reflect.DeepEqual(d.Command, []string{"bin/rails", "db:migrate"}) {
		t.Errorf("command: got %q, want that of the task", d.Command)
	}
	if !reflect.DeepEqual(d.Entrypoint, base.Definition.Entrypoint) {
		t.Errorf("entry point: got %q, want that of the base service, %q", d.Entrypoint, base.Definition.Entrypoint)
	}
	same := []struct {
		name      string
		got, want any
	}{
		{"working directory", d.WorkingDir, before.WorkingDir},
		{"user", d.User, before.User},
		{"labels", d.Labels, before.Labels},
		{"init", d.Init, before.Init},
		{"stop", d.Stop, before.Stop},
		{"resources", d.Resources, before.Resources},
		{"logging", d.Logging, before.Logging},
		{"capabilities dropped", d.Safety.CapDrop, before.Safety.CapDrop},
		{"capabilities added", d.Safety.CapAdd, before.Safety.CapAdd},
		{"no new privileges", d.Safety.NoNewPrivileges, before.Safety.NoNewPrivileges},
		{"read-only root file system", d.Safety.ReadOnly, before.Safety.ReadOnly},
		{"mounts", d.Mounts, before.Mounts},
		{"image digest", d.ImageDigest, before.ImageDigest},
	}
	for _, field := range same {
		if !reflect.DeepEqual(field.got, field.want) {
			t.Errorf("%s: got %+v, want that of the base service, %+v", field.name, field.got, field.want)
		}
	}
	// Case 1: the process of the task sees the variable of the service.
	s := taskSpec(t, task)
	if got, _ := value(s, "RAILS_ENV"); got != "production" {
		t.Errorf("RAILS_ENV of the task: got %q, want production, as the service sets it", got)
	}
	// The release metadata variables are set as for a service container.
	for name, want := range map[string]string{
		"STARSHIFT_PROJECT": "shop", "STARSHIFT_SERVICE": "web", "STARSHIFT_SERVER": "app-1",
		"STARSHIFT_IMAGE_DIGEST": testDigest, "STARSHIFT_RELEASE": testRelease, "STARSHIFT_VERSION": testVersion,
	} {
		if got, _ := value(s, name); got != want {
			t.Errorf("%s of the task: got %q, want %q", name, got, want)
		}
	}
	// Case 4: Docker does not start the container again. It has no
	// readiness check, and a health check of the image is switched off.
	if s.RestartPolicy != engine.RestartNo || s.RestartRetries != 0 {
		t.Errorf("restart policy: got %q with %d retries, want no", s.RestartPolicy, s.RestartRetries)
	}
	if want := (engine.HealthCheck{Disable: true}); !reflect.DeepEqual(s.HealthCheck, want) {
		t.Errorf("health check: got %+v, want %+v", s.HealthCheck, want)
	}
	if task.Readiness != (Readiness{}) || task.Mode != "" {
		t.Errorf("readiness and mode: got %+v and %q, want none", task.Readiness, task.Mode)
	}
	// The definition of the service is as it was.
	if after := loaded.build(t, "web", "app-1"); !reflect.DeepEqual(after.Definition, before) || after.Hash != base.Hash {
		t.Errorf("definition of the base service after BuildTask: got %+v, want it unchanged", after.Definition)
	}
	if task.BaseHash != base.Hash || task.Hash == base.Hash {
		t.Errorf("hashes: got %q for the task and %q for its base, want the base hash %q and another hash for the task", task.Hash, task.BaseHash, base.Hash)
	}
}

// A task with settings of its own: its variables replace those of the
// same name, its entry point and its volumes replace those of the base
// service, and the environment of the server applies.
//
// Spec: TSK-002, TSK-001
func TestBuildTask_OwnSettings(t *testing.T) {
	loaded := resolve(t, taskProject)
	task := buildTask(t, loaded.task("console"))
	d := task.Definition
	if task.Server != "app-2" || task.Timeout != 0 {
		t.Errorf("server and time limit: got %q and %s, want app-2 and no limit", task.Server, task.Timeout)
	}
	if d.Entrypoint == nil || len(d.Entrypoint) != 0 {
		t.Errorf("entry point: got %#v, want an empty list, which removes that of the image", d.Entrypoint)
	}
	if !reflect.DeepEqual(d.Command, []string{"bin/rails", "console"}) {
		t.Errorf("command: got %q, want the string of the task split into its arguments", d.Command)
	}
	wantEnvironment := []Variable{
		{Name: "ADMIN_TOKEN", Secret: "admin_token"},
		{Name: "DATABASE_PASSWORD", Secret: "db_password"},
		{Name: "RAILS_ENV", Value: "maintenance"},
		{Name: "REGION", Value: "north"},
	}
	if !reflect.DeepEqual(d.Environment, wantEnvironment) {
		t.Errorf("environment: got %+v, want %+v", d.Environment, wantEnvironment)
	}
	wantMounts := []Mount{
		{Type: MountVolume, Source: "shop-default-uploads", Target: "/app/uploads", ReadOnly: true},
		{Type: MountBind, Source: "/srv/backups", Target: "/backups"},
		{Type: MountTmpfs, Target: "/tmp"},
	}
	if !reflect.DeepEqual(d.Mounts, wantMounts) {
		t.Errorf("mounts: got %+v, want %+v", d.Mounts, wantMounts)
	}
	// The service keeps its own variable.
	web := spec(t, withoutSecrets(loaded.build(t, "web", "app-2")))
	if got, _ := value(web, "RAILS_ENV"); got != "production" {
		t.Errorf("RAILS_ENV of the service: got %q, want production", got)
	}
}

// withoutSecrets returns a container without the variables that a secret
// fills, so that its create request can be read in a test.
func withoutSecrets(c Container) Container {
	c.Definition.Environment = slices.DeleteFunc(slices.Clone(c.Definition.Environment), func(v Variable) bool { return v.Secret != "" })
	return c
}

// A task container publishes no port, is attached to the default network
// and to the external networks of its base service and to no ingress
// network, and carries no name of a service: no alias and no host name.
//
// Spec: TSK-002, NET-004, NET-011
func TestBuildTask_NetworksAndNames(t *testing.T) {
	loaded := resolve(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
services:
  web:
    port: 3000
    routes: [{hosts: [shop.example.com]}]
    publish: [{published: 8443, exposure: loopback}]
    assets: /app/public/assets
    network: {aliases: [shop], external: [metrics]}
tasks:
  migrate: {service: web, command: [bin/migrate]}
`)
	// The service itself has no definition yet: its routes are not built.
	var unsupported *UnsupportedError
	if _, err := Build(loaded.request("web", "app-1")); !errors.As(err, &unsupported) {
		t.Fatalf("Build of the base service: got %v, want an *UnsupportedError", err)
	}
	task := buildTask(t, loaded.task("migrate"))
	s := taskSpec(t, task)
	wantNetworks := []engine.Attachment{
		{Network: "shop-default-default", Aliases: []string{}, GatewayPriority: PriorityDefault},
		{Network: "metrics", Aliases: []string{}, GatewayPriority: PriorityOther},
	}
	if !reflect.DeepEqual(s.Networks, wantNetworks) {
		t.Errorf("networks: got %+v, want %+v", s.Networks, wantNetworks)
	}
	if len(s.Ports) != 0 {
		t.Errorf("published ports: got %+v, want none", s.Ports)
	}
	if s.Hostname != "" {
		t.Errorf("host name: got %q, want none, so that the Engine registers no name of the service", s.Hostname)
	}
	if len(s.Mounts) != 0 {
		t.Errorf("mounts: got %+v, want none: the asset volume is not taken over", s.Mounts)
	}
}

// A task never has more privileges than its base service: the exceptions
// of the service are not taken over, and a mount of the socket of the
// Docker Engine is left out.
//
// Spec: TSK-003
func TestBuildTask_Privileges(t *testing.T) {
	loaded := resolve(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
services:
  agent:
    user: "1000"
    privileged: true
    pid: host
    cap_add: [SYS_NICE]
    exceptions: [privileged, host_pid, docker_socket]
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
      - /run/docker.sock:/docker.sock:ro
      - data:/data
tasks:
  inspect: {service: agent, command: [bin/inspect]}
`)
	base := loaded.build(t, "agent", "app-1")
	if !base.Definition.Safety.Privileged || base.Definition.Safety.PID != "host" || len(base.Definition.Mounts) != 3 {
		t.Fatalf("base service: got %+v with %d mounts, want a privileged service in the process namespace of the server with three mounts", base.Definition.Safety, len(base.Definition.Mounts))
	}
	ad := loaded.task("")
	ad.Service, ad.Arguments = "agent", []string{"id"}
	for name, request := range map[string]TaskRequest{"task": loaded.task("inspect"), "ad_hoc_command": ad} {
		t.Run(name, func(t *testing.T) {
			task := buildTask(t, request)
			s := taskSpec(t, task)
			// Case 1: the task container is not privileged.
			if s.Security.Privileged || s.Security.PIDMode != "" {
				t.Errorf("security: got %+v, want neither privileged mode nor the process namespace of the server", s.Security)
			}
			if len(task.Definition.Safety.Exceptions) != 0 {
				t.Errorf("exceptions: got %q, want none", task.Definition.Safety.Exceptions)
			}
			// Case 5: it runs with the user and the capabilities of its
			// base service.
			if s.User != "1000" || !reflect.DeepEqual(s.Security.CapAdd, []string{"SYS_NICE"}) || !reflect.DeepEqual(s.Security.CapDrop, []string{"ALL"}) || !s.Security.NoNewPrivileges {
				t.Errorf("user and capabilities: got %q and %+v, want those of the base service", s.User, s.Security)
			}
			want := []engine.Mount{{Type: engine.MountVolume, Source: "shop-default-data", Target: "/data"}}
			if !reflect.DeepEqual(s.Mounts, want) {
				t.Errorf("mounts: got %+v, want %+v, without the socket of the Docker Engine", s.Mounts, want)
			}
		})
	}
}

// The volumes and secrets that a task names are explicit grants: they are
// marked where the base service does not have them. A task with volumes
// of its own does not mount those of its base service.
//
// Spec: TSK-003
func TestBuildTask_Grants(t *testing.T) {
	loaded := resolve(t, taskProject)
	// Case 5: the bind mount of the task is marked as granted, and a
	// volume that the base service mounts is not, also read-only.
	console := buildTask(t, loaded.task("console"))
	wantMounts := []TaskMount{
		{Mount: Mount{Type: MountVolume, Source: "shop-default-uploads", Target: "/app/uploads", ReadOnly: true}},
		{Mount: Mount{Type: MountBind, Source: "/srv/backups", Target: "/backups"}, Granted: true},
	}
	if !reflect.DeepEqual(console.Mounts, wantMounts) {
		t.Errorf("mounts of console: got %+v, want %+v", console.Mounts, wantMounts)
	}
	wantSecrets := []TaskSecret{{Name: "admin_token", Granted: true}, {Name: "db_password"}}
	if !reflect.DeepEqual(console.Secrets, wantSecrets) {
		t.Errorf("secrets of console: got %+v, want %+v", console.Secrets, wantSecrets)
	}
	// Case 4: a secret that neither the base service nor the task uses is
	// no part of the task.
	migrate := buildTask(t, loaded.task("migrate"))
	if want := []TaskSecret{{Name: "db_password"}}; !reflect.DeepEqual(migrate.Secrets, want) {
		t.Errorf("secrets of migrate: got %+v, want %+v", migrate.Secrets, want)
	}
	if secrets := migrate.Definition.Secrets(); !reflect.DeepEqual(secrets, []string{"db_password"}) {
		t.Errorf("secrets that the definition of migrate names: got %q, want db_password only", secrets)
	}
	// Case 2: the task of the stateful service does not mount its data
	// volume.
	dump := buildTask(t, loaded.task("db-dump"))
	if want := []TaskMount{{Mount: Mount{Type: MountBind, Source: "/srv/backups", Target: "/backups"}, Granted: true}}; !reflect.DeepEqual(dump.Mounts, want) {
		t.Errorf("mounts of db-dump: got %+v, want %+v", dump.Mounts, want)
	}
	if !dump.Stateful || dump.Release != "" || dump.Version != "" {
		t.Errorf("db-dump: got stateful %t with the release %q, want a stateful base service without a release", dump.Stateful, dump.Release)
	}
}

// The options of the command line: without volumes the container mounts
// no volume and no bind mount, and without secrets no variable is filled
// from a secret.
//
// Spec: TSK-003
func TestBuildTask_NoVolumesNoSecrets(t *testing.T) {
	loaded := resolve(t, taskProject)
	request := loaded.task("console")
	request.NoVolumes, request.NoSecrets = true, true
	task := buildTask(t, request)
	// Case 3: no variable filled from a secret.
	if len(task.Secrets) != 0 || len(task.Definition.Secrets()) != 0 {
		t.Errorf("secrets: got %+v, want none", task.Secrets)
	}
	s := taskSpec(t, task)
	if _, found := value(s, "DATABASE_PASSWORD"); found {
		t.Errorf("DATABASE_PASSWORD: got a variable, want none")
	}
	if got, _ := value(s, "RAILS_ENV"); got != "maintenance" {
		t.Errorf("RAILS_ENV: got %q, want maintenance", got)
	}
	// The file system in memory is a safety setting of the base service
	// and stays.
	if want := []engine.Mount{{Type: engine.MountTmpfs, Target: "/tmp"}}; !reflect.DeepEqual(s.Mounts, want) || len(task.Mounts) != 0 {
		t.Errorf("mounts: got %+v and %+v, want the file system in memory only", s.Mounts, task.Mounts)
	}
}

// The arguments of the command line reach the container as separate
// arguments: added to the command of a task, and as the command of an ad
// hoc command. Nothing interprets them.
//
// Spec: TSK-005
func TestBuildTask_Arguments(t *testing.T) {
	loaded := resolve(t, taskProject)
	// Case 1.
	request := loaded.task("migrate")
	request.Arguments = []string{"VERSION=20260101"}
	if got, want := buildTask(t, request).Definition.Command, []string{"bin/rails", "db:migrate", "VERSION=20260101"}; !reflect.DeepEqual(got, want) {
		t.Errorf("command of the task: got %q, want %q", got, want)
	}
	// Case 2.
	adHoc := loaded.task("")
	adHoc.Service, adHoc.Arguments = "web", []string{"sh", "-c", "echo $HOME; ls /tmp"}
	task := buildTask(t, adHoc)
	if got := task.Definition.Command; !reflect.DeepEqual(got, adHoc.Arguments) {
		t.Errorf("command of the ad hoc command: got %q, want %q", got, adHoc.Arguments)
	}
	if task.Name != AdHoc || task.Timeout != DefaultTaskTimeout || task.Service != "web" {
		t.Errorf("ad hoc command: got the task %q on %q with the limit %s, want %q on web with %s", task.Name, task.Service, task.Timeout, AdHoc, DefaultTaskTimeout)
	}
	// The entry point of an ad hoc command is that of the base service.
	if want := []string{"/usr/bin/tini", "--"}; !reflect.DeepEqual(task.Definition.Entrypoint, want) {
		t.Errorf("entry point of the ad hoc command: got %q, want %q", task.Definition.Entrypoint, want)
	}
	// Case 4: a service without a command.
	adHoc.Arguments = nil
	var input *InputError
	if _, err := BuildTask(adHoc); !errors.As(err, &input) || input.Field != "command" {
		t.Errorf("BuildTask without a command: got %v, want an *InputError for the command", err)
	}
}

// A task runs on one server: its own, otherwise the first server of its
// base service in the order of the inventory.
//
// Spec: TSK-006, TSK-001
func TestPlaceTask(t *testing.T) {
	loaded := resolve(t, taskProject)
	tests := []struct {
		name    string
		task    string
		service string
		want    TaskPlace
	}{
		{name: "task_without_a_server", task: "migrate", want: TaskPlace{
			Task: "migrate", Service: "web", Server: "app-1", Servers: []string{"app-1", "app-2"}, Timeout: 10 * time.Minute,
		}},
		{name: "task_with_a_server", task: "console", want: TaskPlace{
			Task: "console", Service: "web", Server: "app-2", Servers: []string{"app-1", "app-2"},
		}},
		{name: "task_of_a_stateful_service", task: "db-dump", want: TaskPlace{
			Task: "db-dump", Service: "db", Stateful: true, Server: "app-1", Servers: []string{"app-1"}, Timeout: 20 * time.Minute,
		}},
		{name: "ad_hoc_command", service: "web", want: TaskPlace{
			Task: AdHoc, Service: "web", Server: "app-1", Servers: []string{"app-1", "app-2"}, Timeout: DefaultTaskTimeout,
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := PlaceTask(loaded.effective, loaded.inventory, test.task, test.service)
			if err != nil {
				t.Fatalf("PlaceTask: got error %v, want a place", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("PlaceTask: got %+v, want %+v", got, test.want)
			}
		})
	}
	// Case 1 and 2 of TSK-006: the container is created for the default
	// server, or for the one that the command line selects.
	if task := buildTask(t, loaded.task("migrate")); task.Server != "app-1" {
		t.Errorf("server of migrate: got %q, want app-1", task.Server)
	}
	selected := loaded.task("migrate")
	selected.Server = "app-2"
	task := buildTask(t, selected)
	if got, _ := value(taskSpec(t, withoutTaskSecrets(task)), "REGION"); task.Server != "app-2" || got != "north" {
		t.Errorf("migrate on app-2: got the server %q and REGION %q, want app-2 with the environment of that server", task.Server, got)
	}
}

// withoutTaskSecrets returns a task without the variables that a secret
// fills.
func withoutTaskSecrets(task Task) Task {
	task.Container = withoutSecrets(task.Container)
	return task
}

// What a request names and the configuration does not hold is an input
// error, and a task that would receive secret files or provisioned files
// is refused while their part of the definition is not built.
func TestBuildTask_Errors(t *testing.T) {
	loaded := resolve(t, taskProject)
	withFiles := resolve(t, `version: 1
project: shop
servers:
  app-1: {host: 203.0.113.10}
secrets:
  api_key: {environment: KEY}
services:
  web:
    secrets: [api_key]
  api:
    files: [{content: hello, target: /etc/motd}]
  off:
    enabled: false
tasks:
  report: {service: web, command: [bin/report]}
  plain: {service: web, command: [bin/report], secrets: []}
  motd: {service: api, command: [cat, /etc/motd]}
`)
	adHoc := func(r resolved, service string) TaskRequest {
		request := r.task("")
		request.Service, request.Arguments = service, []string{"true"}
		return request
	}
	otherServer := loaded.task("db-dump")
	otherServer.Server = "app-2"
	noSecrets := withFiles.task("report")
	noSecrets.NoSecrets = true
	tests := []struct {
		name    string
		request TaskRequest
		// field is the field of the *InputError, or key the key of the
		// *UnsupportedError. Both empty means no error.
		field string
		key   string
		task  string
	}{
		{name: "unknown_task", request: loaded.task("migrat"), field: "task"},
		{name: "unknown_service", request: adHoc(loaded, "wbe"), field: "service"},
		{name: "disabled_service", request: adHoc(withFiles, "off"), field: "service"},
		{name: "server_without_the_base_service", request: otherServer, field: "server"},
		{name: "secret_files_of_the_base_service", request: withFiles.task("report"), key: "secrets", task: "report"},
		{name: "secret_files_of_the_base_service_for_an_ad_hoc_command", request: adHoc(withFiles, "web"), key: "secrets"},
		{name: "provisioned_files_of_the_base_service", request: withFiles.task("motd"), key: "files", task: "motd"},
		{name: "no_secrets_on_the_command_line", request: noSecrets},
		{name: "empty_list_of_secrets_of_the_task", request: withFiles.task("plain")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := BuildTask(test.request)
			var input *InputError
			var unsupported *UnsupportedError
			switch {
			case test.field != "":
				if !errors.As(err, &input) || input.Field != test.field {
					t.Errorf("BuildTask: got %v, want an *InputError for %s", err, test.field)
				}
			case test.key != "":
				if !errors.As(err, &unsupported) || unsupported.Key != test.key || unsupported.Task != test.task {
					t.Errorf("BuildTask: got %v, want an *UnsupportedError for the key %s and the task %q", err, test.key, test.task)
				}
			case err != nil:
				t.Errorf("BuildTask: got error %v, want a definition", err)
			}
		})
	}
	if _, err := PlaceTask(nil, loaded.inventory, "migrate", ""); !errors.As(err, new(*InputError)) {
		t.Errorf("PlaceTask without a configuration: got %v, want an *InputError", err)
	}
}
