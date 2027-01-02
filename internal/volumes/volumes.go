// Package volumes computes the plan of the command "volume remove"
// (docs/spec/09-stateful-services-and-storage.md, DAT-040 to DAT-042):
// from the names of the command line, the configuration and what the
// targeted servers were observed to hold, which volumes the command
// deletes on each server, and what it refuses. It performs no input and
// no output: the command observes the servers, and carries the plan out.
//
// A volume is in a plan only when its name was given, when it has the name
// that starshift gives such a volume, and when it carries the labels of
// the project and environment. Nothing else is ever deleted.
package volumes

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// State is what became of a volume of a plan. The states form a closed
// enumeration.
type State string

// The states of a volume.
const (
	// StatePlanned: a dry run listed the volume and deleted nothing.
	StatePlanned State = "planned"
	// StateDeleted: the command deleted the volume.
	StateDeleted State = "deleted"
	// StateKept: the volume was not deleted.
	StateKept State = "kept"
	// StateUnknown: the deletion was requested, and its outcome is not
	// known.
	StateUnknown State = "unknown"
	// StateGone: the volume no longer existed when the lock was held.
	StateGone State = "gone"
)

// States returns every state of a volume.
func States() []State {
	return []State{StatePlanned, StateDeleted, StateKept, StateUnknown, StateGone}
}

// Volume is one volume of a plan on one server.
type Volume struct {
	// Name is the name that the command line gives, and Docker the name
	// of the volume on the server.
	Name   string
	Docker string
	// Labels holds the labels that the volume carried. With them the
	// command tells it from another volume of the name.
	Labels map[string]string
	// Created is the time of its creation, or the zero time where the
	// volume does not record one.
	Created time.Time
	// Size is the number of bytes that it holds, and Sized states that
	// the engine reported it.
	Size  int64
	Sized bool
	// Services and Tasks name the services and the tasks of the
	// configuration that declare the volume.
	Services []string
	Tasks    []string
	// Recorded names the stateful services whose record on the server
	// names the volume, and Unread those whose record cannot be read.
	Recorded []string
	Unread   []string
}

// Server is the part of a plan on one server, its volumes in the order of
// the names of the command line.
type Server struct {
	Name    string
	Volumes []Volume
}

// Plan is what the command deletes.
type Plan struct {
	Project     string
	Environment string
	// Names holds the names of the command line, each once.
	Names []string
	// Servers holds every server that was observed, in the order of the
	// inventory. A server without a named volume has none.
	Servers []Server
}

// Server returns the part of the plan on a server.
func (p Plan) Server(name string) Server {
	for _, server := range p.Servers {
		if server.Name == name {
			return server
		}
	}
	return Server{Name: name}
}

// Holders returns the names of the servers on which the plan has a
// volume.
func (p Plan) Holders() []string {
	var holders []string
	for _, server := range p.Servers {
		if len(server.Volumes) > 0 {
			holders = append(holders, server.Name)
		}
	}
	return holders
}

// Reason is why the command refuses.
type Reason int

// The reasons of a refusal: the cases of DAT-041, a name that matches no
// volume (DAT-040), and a volume that is not the one of the confirmed plan
// any more.
const (
	External Reason = iota + 1
	BindMount
	Foreign
	InUse
	Missing
	Changed
)

// Container is a container that references a volume.
type Container struct {
	ID   string
	Name string
	// Own states that it belongs to the project and environment of the
	// command. Service, Task and State are then known.
	Own     bool
	Service string
	Task    bool
	State   engine.State
	// Project and Environment are those of its labels, or empty.
	Project     string
	Environment string
	// Removable states that the command "remove" knows its service: the
	// configuration declares it, or a record on the server names it.
	Removable bool
}

// Refusal is one reason for which the command deletes nothing.
type Refusal struct {
	Reason Reason
	// Name is the name of the command line, Server the server and Docker
	// the name of the volume there. Server and Docker are empty for a
	// refusal that concerns no single server.
	Name   string
	Server string
	Docker string
	// Containers holds the containers that reference the volume.
	Containers []Container
	// Declared holds, for an external volume, the source of its entry as
	// the configuration writes it.
	Declared string
	// Existing holds, for a name that matches nothing, the names of the
	// volumes of the project and environment by their server.
	Existing []Existing
}

// Existing names the volumes of the project and environment on a server.
type Existing struct {
	Server string
	Names  []string
}

// Configured is what the configuration states about volumes.
type Configured struct {
	services map[string][]string
	tasks    map[string][]string
	external map[string]bool
	binds    map[string]bool
	declared []string
}

// Read returns what an effective configuration states about volumes.
func Read(document *config.Node) Configured {
	c := Configured{services: map[string][]string{}, tasks: map[string][]string{}, external: map[string]bool{}, binds: map[string]bool{}}
	for _, part := range []struct {
		key  string
		into map[string][]string
	}{{"services", c.services}, {"tasks", c.tasks}} {
		for _, holder := range entries(child(document, part.key)) {
			if part.key == "services" {
				c.declared = append(c.declared, holder.Key)
				if assets := child(holder.Value, "assets"); assets != nil && assets.Kind == config.KindMap {
					note(part.into, holder.Key+"-assets", holder.Key)
				}
			}
			volumes := child(holder.Value, "volumes")
			if volumes == nil {
				continue
			}
			for _, entry := range volumes.Items {
				source, external := sourceOf(entry)
				switch {
				case source == "":
				case strings.HasPrefix(source, "/"):
					c.binds[source] = true
				case external:
					c.external[source] = true
				default:
					note(part.into, source, holder.Key)
				}
			}
		}
	}
	return c
}

// note adds a name to the list of a key, once.
func note(into map[string][]string, key, name string) {
	if !slices.Contains(into[key], name) {
		into[key] = append(into[key], name)
	}
}

// child returns the value of a key of a map, or nil.
func child(node *config.Node, key string) *config.Node {
	if node == nil || node.Kind != config.KindMap {
		return nil
	}
	entry, found := node.Entry(key)
	if !found {
		return nil
	}
	return entry.Value
}

// entries returns the entries of a map.
func entries(node *config.Node) []config.Entry {
	if node == nil || node.Kind != config.KindMap {
		return nil
	}
	return node.Entries
}

// sourceOf returns the source of a volume entry, and whether the entry
// declares an external volume.
func sourceOf(entry *config.Node) (source string, external bool) {
	if entry == nil {
		return "", false
	}
	switch entry.Kind {
	case config.KindScalar:
		source, _, _ = strings.Cut(entry.Text, ":")
	case config.KindMap:
		if value := child(entry, "source"); value != nil {
			source = value.Text
		}
		if value := child(entry, "external"); value != nil {
			external = value.Text == "true"
		}
	default:
	}
	return source, external
}

// Externals returns the sources of the entries that declare an external
// volume. Each is the name of the volume in Docker (DAT-023).
func (c Configured) Externals() []string {
	return slices.Sorted(maps.Keys(c.external))
}

// protecting returns the source of the entry that protects the volume
// with a name as external: one with the name itself, or one with the name
// that the volume has in Docker. An entry that was managed and is now
// declared as external has the second form, and its volume still carries
// the labels of the project and environment.
func (c Configured) protecting(namespace state.Namespace, name string) (source string, external bool) {
	for _, source := range []string{name, prefix(namespace) + name} {
		if c.external[source] {
			return source, true
		}
	}
	return "", false
}

// Forbidden returns the refusals that the command line and the
// configuration decide alone: the name of an external volume, also where
// its entry gives the Docker name that the name stands for, and a path
// (DAT-041). No server is needed for them.
func (c Configured) Forbidden(namespace state.Namespace, names []string) []Refusal {
	var refusals []Refusal
	for _, name := range names {
		source, external := c.protecting(namespace, name)
		switch {
		case c.binds[name], strings.Contains(name, "/"):
			refusals = append(refusals, Refusal{Reason: BindMount, Name: name})
		case external:
			refusals = append(refusals, Refusal{Reason: External, Name: name, Declared: source})
		}
	}
	return refusals
}

// Observed is what one server was observed to hold.
type Observed struct {
	Server string
	// Volumes holds every volume of the server, and Containers every
	// container of it in every state.
	Volumes    []engine.Volume
	Containers []engine.ContainerSummary
	// Survey is what the server holds of the project and environment.
	Survey deploy.Survey
	// Sizes holds the sizes that the engine reported, by the name of the
	// volume.
	Sizes map[string]int64
}

// volume returns the volume with a name.
func (o Observed) volume(name string) (engine.Volume, bool) {
	at := slices.IndexFunc(o.Volumes, func(v engine.Volume) bool { return v.Name == name })
	if at < 0 {
		return engine.Volume{}, false
	}
	return o.Volumes[at], true
}

// prefix begins the name of every managed volume and every asset volume
// of a project and environment (docs/spec/00-overview.md, section 4.1).
func prefix(namespace state.Namespace) string {
	return namespace.Project() + "-" + namespace.Environment() + "-"
}

// owned reports whether labels are those of the project and environment.
func owned(namespace state.Namespace, labels map[string]string) bool {
	return labels[deploy.LabelProject] == namespace.Project() && labels[deploy.LabelEnvironment] == namespace.Environment()
}

// Compute returns the plan for the names, and every reason to refuse it.
// A plan with a refusal is not carried out.
func Compute(namespace state.Namespace, configured Configured, names []string, observed []Observed) (Plan, []Refusal) {
	plan := Plan{Project: namespace.Project(), Environment: namespace.Environment(), Names: names}
	var refusals []Refusal
	matched := map[string]bool{}
	for _, server := range observed {
		part := Server{Name: server.Server}
		for _, name := range names {
			docker := prefix(namespace) + name
			held, exists := server.volume(docker)
			if !exists {
				continue
			}
			matched[name] = true
			if !owned(namespace, held.Labels) {
				refusals = append(refusals, Refusal{Reason: Foreign, Name: name, Server: server.Server, Docker: docker})
				continue
			}
			if containers := configured.referencing(namespace, server, docker); len(containers) > 0 {
				refusals = append(refusals, Refusal{Reason: InUse, Name: name, Server: server.Server, Docker: docker, Containers: containers})
			}
			part.Volumes = append(part.Volumes, configured.describe(server, name, held))
		}
		plan.Servers = append(plan.Servers, part)
	}
	for _, name := range names {
		if !matched[name] {
			refusals = append(refusals, Refusal{Reason: Missing, Name: name, Existing: configured.existing(namespace, observed)})
		}
	}
	return plan, refusals
}

// describe returns a volume as the plan shows it.
func (c Configured) describe(server Observed, name string, held engine.Volume) Volume {
	volume := Volume{
		Name: name, Docker: held.Name, Labels: maps.Clone(held.Labels), Created: deploy.VolumeCreated(held.Labels),
		Services: slices.Clone(c.services[name]), Tasks: slices.Clone(c.tasks[name]),
	}
	volume.Size, volume.Sized = server.Sizes[held.Name]
	for _, service := range server.Survey.Services {
		if !service.Stateful {
			continue
		}
		named, read := names(service.Definition, held.Name)
		switch {
		case !read:
			volume.Unread = append(volume.Unread, service.Name)
		case named:
			volume.Recorded = append(volume.Recorded, service.Name)
		}
	}
	return volume
}

// names reports whether a definition in the record of a stateful service
// mounts the volume, the earlier definitions included: an update or a
// rollback of the service needs it. read is false when the record or a
// definition of it cannot be read.
func names(record *state.Stateful, volume string) (named, read bool) {
	if record == nil {
		return false, false
	}
	read = true
	for _, kept := range []*state.Definition{&record.Current, record.Previous, record.Earlier} {
		if kept == nil {
			continue
		}
		decoded, err := definition.Decode(kept.Definition)
		if err != nil {
			read = false
			continue
		}
		named = named || slices.ContainsFunc(decoded.Mounts, func(mount definition.Mount) bool {
			return mount.Type == definition.MountVolume && mount.Source == volume
		})
	}
	return named, read || named
}

// referencing returns every container of the server that references a
// volume, in every state and of every project.
func (c Configured) referencing(namespace state.Namespace, server Observed, volume string) []Container {
	var found []Container
	for _, held := range server.Containers {
		if !slices.ContainsFunc(held.Mounts, func(mount engine.Mount) bool {
			return mount.Type == engine.MountVolume && mount.Source == volume
		}) {
			continue
		}
		container := Container{
			ID: held.ID, Name: held.Name, State: held.State,
			Project: held.Labels[deploy.LabelProject], Environment: held.Labels[deploy.LabelEnvironment],
		}
		if owned(namespace, held.Labels) {
			container.Own, container.Service = true, held.Labels[deploy.LabelService]
			_, container.Task = held.Labels[deploy.LabelRun]
			service, known := server.Survey.Service(container.Service)
			container.Removable = slices.Contains(c.declared, container.Service) || known && service.File != ""
		}
		found = append(found, container)
	}
	return found
}

// existing names the volumes of the project and environment, as the
// command line names them. A volume that the configuration protects as
// external is left out, because the command refuses its name.
func (c Configured) existing(namespace state.Namespace, observed []Observed) []Existing {
	var found []Existing
	for _, server := range observed {
		part := Existing{Server: server.Server}
		for _, volume := range server.Volumes {
			if name, named := strings.CutPrefix(volume.Name, prefix(namespace)); named && owned(namespace, volume.Labels) {
				if _, external := c.protecting(namespace, name); !external {
					part.Names = append(part.Names, name)
				}
			}
		}
		slices.Sort(part.Names)
		found = append(found, part)
	}
	return found
}

// Confirmed compares a confirmed plan with what its servers hold under
// their locks. It returns the part of the plan that is still to be
// deleted, the volumes that no longer exist, and every reason to refuse:
// a volume of the same name with other labels is another volume, which
// was not confirmed, and a container can have appeared. appeared holds
// the named volumes that exist now and that the plan does not hold; they
// stay.
func Confirmed(namespace state.Namespace, configured Configured, plan Plan, observed []Observed) (confirmed Plan, gone, appeared map[string][]Volume, refusals []Refusal) {
	confirmed = plan
	confirmed.Servers = nil
	gone, appeared = map[string][]Volume{}, map[string][]Volume{}
	for _, server := range observed {
		planned := plan.Server(server.Server)
		part := Server{Name: server.Server}
		for _, volume := range planned.Volumes {
			held, exists := server.volume(volume.Docker)
			if !exists {
				gone[server.Server] = append(gone[server.Server], volume)
				continue
			}
			part.Volumes = append(part.Volumes, volume)
			if !maps.Equal(held.Labels, volume.Labels) {
				refusals = append(refusals, Refusal{Reason: Changed, Name: volume.Name, Server: server.Server, Docker: volume.Docker})
				continue
			}
			if containers := configured.referencing(namespace, server, volume.Docker); len(containers) > 0 {
				refusals = append(refusals, Refusal{Reason: InUse, Name: volume.Name, Server: server.Server, Docker: volume.Docker, Containers: containers})
			}
		}
		for _, name := range plan.Names {
			if slices.ContainsFunc(planned.Volumes, func(v Volume) bool { return v.Name == name }) {
				continue
			}
			if held, exists := server.volume(prefix(namespace) + name); exists {
				appeared[server.Server] = append(appeared[server.Server], Volume{Name: name, Docker: held.Name})
			}
		}
		confirmed.Servers = append(confirmed.Servers, part)
	}
	return confirmed, gone, appeared, refusals
}
