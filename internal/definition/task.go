package definition

import (
	"slices"
	"strconv"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/inventory"
)

// AdHoc is the task name of an ad hoc command: the value of the label
// dev.starshift.task of its container (docs/spec/00-overview.md, section
// 4.4).
const AdHoc = "-"

// DefaultTaskTimeout is the time limit of an ad hoc command, which has no
// key timeout (docs/spec/10-tasks-and-commands.md, TSK-011).
const DefaultTaskTimeout = 10 * time.Minute

// TaskPlace states what a run of a task is based on and where it runs,
// before a server is asked for anything.
type TaskPlace struct {
	// Task is the name of the task, or AdHoc for an ad hoc command.
	Task string
	// Service is the base service, and Stateful is true for a stateful
	// one.
	Service  string
	Stateful bool
	// Server is the server on which the task runs when the command line
	// selects none: the server of the task, otherwise the first server of
	// the base service in the order of the inventory (TSK-006).
	Server string
	// Servers holds the servers of the base service in the order of the
	// inventory. A task runs on one of them only.
	Servers []string
	// Timeout is the time limit of the task: its key timeout, or
	// DefaultTaskTimeout for an ad hoc command. Zero means no limit
	// (TSK-011).
	Timeout time.Duration
}

// PlaceTask returns the base service, the default server and the time
// limit of a task of the configuration, or of an ad hoc command based on
// a service when task is empty. service is read for an ad hoc command
// only.
//
// An error is an *InputError for a task or a service that the
// configuration does not hold or that is disabled, and otherwise an error
// that wraps ErrNotValid.
func PlaceTask(effective *config.Effective, inv *inventory.Inventory, task, service string) (TaskPlace, error) {
	if effective == nil || effective.Document == nil || inv == nil {
		return TaskPlace{}, &InputError{Field: "configuration", Problem: "the effective configuration or the inventory is missing"}
	}
	place := TaskPlace{Task: AdHoc, Service: service, Timeout: DefaultTaskTimeout}
	server := ""
	if task != "" {
		holder := child(child(effective.Document, "tasks"), task)
		if holder == nil || holder.Kind != config.KindMap {
			return TaskPlace{}, &InputError{Field: "task", Problem: "the configuration holds no task " + strconv.Quote(task)}
		}
		r := &reader{path: "tasks." + task}
		place.Task = task
		place.Service = r.required(holder, "service")
		place.Timeout = time.Duration(r.period(holder, "timeout", true))
		server = r.word(holder, "server")
		if r.err != nil {
			return TaskPlace{}, r.err
		}
	}
	placed, found := inv.Service(place.Service)
	switch {
	case !found:
		return TaskPlace{}, &InputError{Field: "service", Problem: "the configuration holds no service " + strconv.Quote(place.Service)}
	case !placed.Enabled:
		return TaskPlace{}, &InputError{Field: "service", Problem: "the service " + place.Service + " is disabled in the environment " + inv.Environment}
	case len(placed.Servers) == 0:
		return TaskPlace{}, &InputError{Field: "service", Problem: "the service " + place.Service + " is placed on no server"}
	}
	place.Stateful = placed.Stateful
	place.Servers = slices.Clone(placed.Servers)
	place.Server = placed.Servers[0]
	if server != "" {
		place.Server = server
	}
	return place, nil
}

// TaskRequest names the task container whose definition BuildTask
// returns.
type TaskRequest struct {
	// Effective is the effective configuration of the environment, and
	// Inventory its inventory, as for Build.
	Effective *config.Effective
	Inventory *inventory.Inventory
	// Task is the name of a task of the configuration. It is empty for an
	// ad hoc command, whose base service Service names. For a named task
	// Service is not read: its base service is the one that the task
	// states.
	Task    string
	Service string
	// Server is the server on which the container is created. Empty means
	// the server of TaskPlace.
	Server string
	// Arguments are the arguments of the command line after "--"
	// (TSK-005): for a named task they are added to the end of its
	// command, and for an ad hoc command they are the command and its
	// arguments. Each reaches the container as one argument.
	Arguments []string
	// NoVolumes mounts no volume and no bind mount, and NoSecrets
	// delivers no secret: no secret file and no variable that a secret
	// fills (TSK-003).
	NoVolumes bool
	NoSecrets bool
	// Image is the image that the base service runs on the server, and
	// Release the release of that image there (TSK-008). A stateful
	// service belongs to no release.
	Image   Image
	Release Release
}

// TaskMount is one volume or bind mount of a task container, as the
// summary before the creation lists it (TSK-003).
type TaskMount struct {
	Mount
	// Granted is true for storage that the base service does not mount:
	// the task or the command line grants it.
	Granted bool
}

// TaskSecret is one secret that a task container receives.
type TaskSecret struct {
	// Name is the name of the secret.
	Name string
	// Granted is true for a secret that the base service does not use.
	Granted bool
}

// Task is the complete definition of the container of one run of a task
// on one server.
type Task struct {
	// Container is the definition of the task container. Its Service is
	// the base service, and its release is the release that the image
	// belongs to on the server. Mode and Readiness are empty: a task
	// container is never replaced and has no readiness check.
	Container
	// Name is the name of the task, or AdHoc.
	Name string
	// Timeout is the time limit of the task, as TaskPlace states it.
	Timeout time.Duration
	// BaseHash is the definition hash of the container of the base
	// service as the configuration renders it for the server and the
	// image. Where it differs from the hash of the container that runs
	// there, the task uses the local definition and not the deployed one
	// (TSK-009). The keys of a service whose part of the definition is not
	// built yet are no part of it.
	BaseHash string
	// Mounts are the volumes and bind mounts of the container, and
	// Secrets the secrets that its environment refers to, each in the
	// order of the definition.
	Mounts  []TaskMount
	Secrets []TaskSecret
}

// The mounts of the socket of the Docker Engine, which no task receives
// (TSK-003; docs/spec/08-services.md, SVC-042).
func dockerSockets() []string {
	return []string{"/var/run/docker.sock", "/run/docker.sock"}
}

// BuildTask returns the complete definition of the container of one run
// of a task, or of an ad hoc command, on one server. The container is
// that of the base service, which Build renders, changed only as
// docs/spec/10-tasks-and-commands.md, TSK-002 and TSK-003, state:
//
//   - The command is that of the task with the arguments of the command
//     line, never that of the base service. The entry point is that of
//     the base service, unless the task sets one.
//   - The environment is that of the base service on the server, then
//     that of the task, which wins variable by variable.
//   - The volumes and bind mounts are those of the task where it sets the
//     key, and otherwise those of the base service. The file systems in
//     memory of the base service stay: they belong to its safety settings
//     (SVC-040). A bind mount of the socket of the Docker Engine is left
//     out.
//   - The user, the working directory, the resource limits, the log
//     settings, the stop signal, the stop timeout, the init process and
//     the labels of the user are those of the base service.
//   - The safety settings are those of the base service without its
//     exceptions: the container is not privileged and has its own process
//     namespace.
//   - The container is attached to the default network and to the
//     external networks of the base service, and carries no alias: a task
//     has no service name (docs/spec/11-networking.md, NET-004 and
//     NET-011). It has no host name of its own either, because the Engine
//     registers a host name on every network.
//   - It has no readiness check, a health check of the image is switched
//     off, and its restart policy is "no".
//
// Routes, published ports and assets are not taken over, so a base
// service that uses these keys has a task. An error is an *InputError for
// a request that names something the configuration does not hold, an
// *UnsupportedError for a task that would receive secret files or
// provisioned files, whose part of the definition is not built yet, and
// otherwise an error that wraps ErrNotValid.
func BuildTask(request TaskRequest) (Task, error) {
	place, err := PlaceTask(request.Effective, request.Inventory, request.Task, request.Service)
	if err != nil {
		return Task{}, err
	}
	server := request.Server
	if server == "" {
		server = place.Server
	}
	base, err := build(Request{
		Effective: request.Effective,
		Inventory: request.Inventory,
		Service:   place.Service,
		Server:    server,
		Image:     request.Image,
		Release:   request.Release,
	}, true)
	if err != nil {
		return Task{}, err
	}
	// build has applied the server already, so this succeeds.
	applied, _ := request.Effective.OnServer(server)

	// The holder of the keys that a task may set itself: the task, or the
	// base service for an ad hoc command.
	d := base.Definition
	d.Environment = slices.Clone(d.Environment)
	holder := child(child(applied.Document, "services"), place.Service)
	r := &reader{path: "services." + place.Service}
	unsupportedBy := ""
	if request.Task == "" {
		if len(request.Arguments) == 0 {
			return Task{}, &InputError{Field: "command", Problem: "an ad hoc command names a command after the service"}
		}
		d.Command = slices.Clone(request.Arguments)
	} else {
		holder = child(child(applied.Document, "tasks"), request.Task)
		r = &reader{path: "tasks." + request.Task}
		unsupportedBy = request.Task
		d.Entrypoint = r.command(holder, "entrypoint", true)
		d.Command = append(r.command(holder, "command", false), request.Arguments...)
		for _, variable := range r.environment(holder) {
			if at := slices.IndexFunc(d.Environment, func(v Variable) bool { return v.Name == variable.Name }); at >= 0 {
				d.Environment[at] = variable
			} else {
				d.Environment = append(d.Environment, variable)
			}
		}
	}
	for _, key := range append(unsupported(), taskSecrets()) {
		taken := key[0] == "files" || (key[0] == keySecrets && !request.NoSecrets)
		if held := child(holder, key[0]); taken && held != nil && len(held.Items) > 0 {
			return Task{}, &UnsupportedError{Service: place.Service, Task: unsupportedBy, Key: key[0], Requirement: key[1]}
		}
	}
	// A task takes over none of the secret files of its base service
	// (TSK-002): it receives those of its own list, which are not built
	// yet.
	d.SecretFiles = nil
	if request.NoSecrets {
		d.Environment = slices.DeleteFunc(d.Environment, func(v Variable) bool { return v.Secret != "" })
	}

	// The storage of the base service, by which a grant is told, and its
	// file systems in memory, which stay.
	var storage, mounts []Mount
	for _, mount := range base.Definition.Mounts {
		if mount.Type == MountTmpfs {
			mounts = append(mounts, mount)
		} else {
			storage = append(storage, mount)
		}
	}
	if !request.NoVolumes {
		names := names{project: base.Project, environment: base.Environment, service: place.Service}
		for _, mount := range r.mounts(holder, names) {
			socket := mount.Type == MountBind && slices.Contains(dockerSockets(), mount.Source)
			if mount.Type != MountTmpfs && !socket {
				mounts = append(mounts, mount)
			}
		}
	}
	if r.err != nil {
		return Task{}, r.err
	}
	d.Mounts = mounts

	d.Hostname = ""
	d.Health = Health{Disable: true}
	d.Restart = Restart{Policy: string(engine.RestartNo)}
	d.Safety.Privileged = false
	d.Safety.PID = ""
	d.Safety.Exceptions = nil
	networks := make([]Network, 0, len(d.Networks))
	for _, network := range d.Networks {
		network.Aliases = nil
		networks = append(networks, network)
	}
	d.Networks = networks
	d = d.normal()

	task := Task{Container: base, Name: place.Task, Timeout: place.Timeout, BaseHash: base.Hash}
	task.Definition = d
	task.Hash = d.Hash()
	task.Mode = ""
	task.Readiness = Readiness{}
	task.HealthCheck = engine.HealthCheck{Disable: true}
	for _, mount := range d.Mounts {
		if mount.Type == MountTmpfs {
			continue
		}
		held := slices.ContainsFunc(storage, func(m Mount) bool { return m.Type == mount.Type && m.Source == mount.Source })
		task.Mounts = append(task.Mounts, TaskMount{Mount: mount, Granted: !held})
	}
	used := base.Definition.Secrets()
	for _, name := range d.Secrets() {
		task.Secrets = append(task.Secrets, TaskSecret{Name: name, Granted: !slices.Contains(used, name)})
	}
	return task, nil
}
