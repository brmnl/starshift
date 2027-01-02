// Package removal computes the impact plan of the command "remove"
// (docs/spec/14-operations.md, OPR-030 to OPR-034): from what the targeted
// servers were observed to hold, which objects the command deletes on
// each, which it keeps and why, and which services stop. It performs no
// input and no output: the command observes the servers, and carries the
// plan out.
//
// An object is deleted only when it is in the scope of the command and
// meets the condition of OPR-031. Every other object of the project and
// environment that the observation shows is listed as kept, with the
// reason and, where a command removes it, with that command.
package removal

import (
	"cmp"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// Kind is the kind of an object of a plan. The kinds form a closed
// enumeration.
type Kind string

// The kinds of an object. KindRoute is the kind of a route of a service:
// a plan of this version holds none, because the withdrawal of routes is
// refused before a plan is computed.
const (
	KindRoute     Kind = "route"
	KindContainer Kind = "container"
	KindNetwork   Kind = "network"
	KindImage     Kind = "image"
	KindState     Kind = "state"
	KindVolume    Kind = "volume"
	KindDirectory Kind = "directory"
	KindService   Kind = "service"
)

// Kinds returns every kind of an object.
func Kinds() []Kind {
	return []Kind{KindRoute, KindContainer, KindNetwork, KindImage, KindState, KindVolume, KindDirectory, KindService}
}

// Mark states what the configuration says of a service that the command
// line names and a record holds (docs/spec/15-cli-and-output.md, CLI-007).
type Mark string

// The marks of a service.
const (
	// MarkNone: the configuration declares the service and it is enabled.
	MarkNone Mark = ""
	// MarkNotDeclared: the configuration does not declare the service.
	MarkNotDeclared Mark = "not in the configuration"
	// MarkDisabled: the service is disabled for the environment.
	MarkDisabled Mark = "disabled in the configuration"
)

// The reasons for which an object is kept, as the plan states them.
const (
	ReasonVolume         = "volume"
	ReasonExternalVolume = "external volume"
	ReasonBind           = "bind-mounted directory"
	ReasonStateful       = "stateful service not named"
	ReasonNotManaged     = "not managed by starshift"
	ReasonNoRecord       = "no record names its service"
	ReasonUnreadable     = "the record of its service cannot be read"
	ReasonNoService      = "it carries no label of a service"
	ReasonNoTask         = "it carries the label of a run and not the labels of a task and of a service"
	ReasonImageInUse     = "image in use"
	ReasonImageNotNamed  = "no release record names it"
	ReasonImageStore     = "the engine does not report the containerd image store, and no image is deleted there"
	ReasonAudit          = "the audit log of a server is never deleted"
	ReasonLock           = "no command deletes the files of a lock"
	ReasonPresent        = "a stateful service of the project and environment remains"
)

// The commands that remove a kept object.
const (
	commandVolume   = "starshift volume remove"
	commandStateful = "starshift remove --stateful "
)

// Object is one object of a server in a plan.
type Object struct {
	// Kind is the kind of the object.
	Kind Kind
	// Name names the object: the name of a container, a network or a
	// volume, the reference of an image, the path of a file of the state
	// directory relative to it, the source of a bind mount, or the name
	// of a service.
	Name string
	// ID is the identifier of a container or a network as the server
	// reported it, and empty for every other object.
	ID string
	// Service is the service that a container or a record belongs to, or
	// empty.
	Service string
	// Detail states what the object is, such as "current container",
	// "leftover", "task container", "service record" or "release record".
	Detail string
}

// Kept is one object that a plan keeps.
type Kept struct {
	Object
	// Reason states why the object is kept.
	Reason string
	// RemovedBy is the command that removes the object, or empty where no
	// command does.
	RemovedBy string
}

// Selected is one service that the command line names.
type Selected struct {
	Name string
	Mark Mark
	// Named states that the command line gives the name itself, and not
	// by a pattern or by the word "all": only then the command removes a
	// stateful service (OPR-030).
	Named bool
}

// Request is what a plan is computed for.
type Request struct {
	// Namespace is the project and the environment.
	Namespace state.Namespace
	// ServiceScope selects the service scope: the command acts on
	// Services alone. Without it the command acts on the project and
	// environment as a whole.
	ServiceScope bool
	// Services holds the services that the command line names, in the
	// order in which the command removes them, and in the project scope
	// the stateful services that the command removes as well.
	Services []Selected
	// Order names services in the order in which the project scope
	// removes them. A service that it does not name is removed first.
	Order []string
	// Marks states the mark of a service that the configuration does not
	// declare as enabled, by its name, for the project scope.
	Marks map[string]Mark
	// External holds the Docker names of the volumes that the
	// configuration declares as external. No command deletes one, also
	// where it carries the labels of the project and environment.
	External []string
}

// Observed is what one targeted server was observed to hold.
type Observed struct {
	// Server is the name of the server.
	Server string
	// Survey is the survey of the project and environment.
	Survey deploy.Survey
	// History holds the release records.
	History deploy.History
	// Gates holds the files of the gates of releases, as paths relative
	// to the state directory.
	Gates []string
	// Containers holds every container of the server, of any project,
	// and Outside those of them that the command never removes, each as
	// an inspection shows it: a container without the labels of the
	// project and environment, and one that is not accounted for.
	Containers []engine.ContainerSummary
	Outside    []engine.Container
	// Networks holds the networks that carry the labels of the project
	// and environment, and Volumes every volume of the server.
	Networks []engine.Network
	Volumes  []engine.Volume
	// ImageStore states that the engine reports the containerd image
	// store (design, section 7.2, rule 5).
	ImageStore bool
	// Directory states that the directory of the state of the project and
	// environment exists.
	Directory bool
}

// Server is the plan of one targeted server.
type Server struct {
	// Name is the name of the server.
	Name string
	// Removed holds every object that the command deletes, in the order
	// in which it deletes them, and Kept every object of the project and
	// environment that remains.
	Removed []Object
	Kept    []Kept
	// Effect names the services that stop.
	Effect []string
	// Present states that the project and environment are still present
	// on the server after a removal in the project scope, because a
	// stateful service remains (OPR-034).
	Present bool

	// The steps of the removal, in their order.
	services  []string
	stateful  map[string]bool
	tasks     []engine.ContainerSummary
	networks  []engine.Network
	images    []string
	files     []string
	directory string
}

// Services returns the services that the command removes on the server,
// each by the procedure of the removal of a service, in their order.
func (s Server) Services() []string { return slices.Clone(s.services) }

// Stateful reports whether a service that the command removes on the
// server is a stateful service there.
func (s Server) Stateful(service string) bool { return s.stateful[service] }

// Tasks returns the task containers that the command clears.
func (s Server) Tasks() []engine.ContainerSummary { return slices.Clone(s.tasks) }

// Networks returns the networks that the command removes.
func (s Server) Networks() []engine.Network { return slices.Clone(s.networks) }

// Images returns the references of the images that the command deletes.
func (s Server) Images() []string { return slices.Clone(s.images) }

// Files returns the files of the state directory that the command
// deletes, in their order: the release records last, the oldest first.
func (s Server) Files() []string { return slices.Clone(s.files) }

// Directory returns the directory of the state of the project and
// environment that the command deletes last, with everything in it, or
// the empty string where it deletes none.
func (s Server) Directory() string { return s.directory }

// Empty reports whether the command deletes nothing on the server.
func (s Server) Empty() bool { return len(s.Removed) == 0 }

// Plan is the impact plan of a removal.
type Plan struct {
	// Project and Environment are those of the command.
	Project     string
	Environment string
	// ServiceScope states the scope, and Services the services that the
	// command line names: in the project scope the stateful services that
	// the command removes as well.
	ServiceScope bool
	Services     []Selected
	// Servers holds the plan of each targeted server, in the order given.
	Servers []Server
}

// Empty reports whether the command deletes nothing on any server.
func (p Plan) Empty() bool {
	return !slices.ContainsFunc(p.Servers, func(s Server) bool { return !s.Empty() })
}

// Server returns the plan of a server.
func (p Plan) Server(name string) (Server, bool) {
	for _, server := range p.Servers {
		if server.Name == name {
			return server, true
		}
	}
	return Server{}, false
}

// Compute returns the plan of a removal for what the servers were
// observed to hold.
func Compute(request Request, observed []Observed) Plan {
	plan := Plan{
		Project:      request.Namespace.Project(),
		Environment:  request.Namespace.Environment(),
		ServiceScope: request.ServiceScope,
		Services:     slices.Clone(request.Services),
	}
	for _, server := range observed {
		c := computing{request: request, observed: server, plan: Server{Name: server.Server, stateful: map[string]bool{}}, gone: map[string]bool{}}
		if request.ServiceScope {
			c.services()
		} else {
			c.project()
		}
		plan.Servers = append(plan.Servers, c.plan)
	}
	return plan
}

// computing is the computation of the plan of one server.
type computing struct {
	request  Request
	observed Observed
	plan     Server
	// gone holds the identifiers of the containers that the plan removes.
	gone map[string]bool
	// mounted holds the mounts of the containers that the plan removes.
	mounted []engine.Mount
}

func (c *computing) remove(o Object) { c.plan.Removed = append(c.plan.Removed, o) }

func (c *computing) keep(o Object, reason, removedBy string) {
	c.plan.Kept = append(c.plan.Kept, Kept{Object: o, Reason: reason, RemovedBy: removedBy})
}

// container returns a container as an object of the plan.
func container(held engine.ContainerSummary, service, detail string) Object {
	return Object{Kind: KindContainer, Name: held.Name, ID: held.ID, Service: service, Detail: detail}
}

// detailOf states what a container of a service is.
func detailOf(role deploy.Role, mark Mark) string {
	detail := "leftover"
	if role == deploy.RoleCurrent {
		detail = "current container"
	}
	if mark != MarkNone {
		detail += ", " + string(mark)
	}
	return detail
}

// services computes the plan of the service scope: for each named
// service its containers, its task containers and its record. Networks,
// images, release records and all other services stay (OPR-030).
func (c *computing) services() {
	for _, selected := range c.request.Services {
		service, found := c.observed.Survey.Service(selected.Name)
		if found {
			if service.Stateful && !selected.Named {
				c.keep(Object{Kind: KindService, Name: service.Name, Service: service.Name, Detail: "stateful service"}, ReasonStateful, commandStateful+service.Name)
			} else {
				c.service(service, selected.Mark, true)
			}
		}
		c.tasksOf(func(task engine.ContainerSummary) bool { return task.Labels[deploy.LabelService] == selected.Name })
	}
	c.volumes()
}

// project computes the plan of the project scope (OPR-030): every
// application service, each stateful service that the command line names
// and every task container, and, where no stateful service remains on the
// server, the networks, the images that only its
// release records name, and its state.
func (c *computing) project() {
	services := slices.Clone(c.observed.Survey.Services)
	place := func(name string) int { return slices.Index(c.request.Order, name) }
	slices.SortStableFunc(services, func(a, b deploy.Surveyed) int {
		return cmp.Or(cmp.Compare(place(a.Name), place(b.Name)), cmp.Compare(a.Name, b.Name))
	})
	for _, service := range services {
		named := slices.ContainsFunc(c.request.Services, func(selected Selected) bool { return selected.Name == service.Name })
		if service.Stateful && named && !service.Recorded() {
			// A record that cannot be read leaves the service as it is
			// (design, section 3.4), and with it the state around it.
			c.plan.Present = true
			c.service(service, c.request.Marks[service.Name], true)
			continue
		}
		if service.Stateful && !named {
			c.plan.Present = true
			c.keep(Object{Kind: KindService, Name: service.Name, Service: service.Name, Detail: "stateful service with its container, its record and its networks"},
				ReasonStateful, commandStateful+service.Name)
			continue
		}
		c.service(service, c.request.Marks[service.Name], false)
	}
	c.tasksOf(func(engine.ContainerSummary) bool { return true })
	for _, held := range c.observed.Survey.Unaccounted {
		c.keep(container(held, "", "container with the labels of the project and environment"), ReasonNoService, "")
	}
	prefix := c.request.Namespace.Project() + "-" + c.request.Namespace.Environment() + "-"
	for _, other := range c.observed.Containers {
		labels := other.Labels
		if strings.HasPrefix(other.Name, prefix) && (labels[deploy.LabelProject] != c.request.Namespace.Project() || labels[deploy.LabelEnvironment] != c.request.Namespace.Environment()) {
			c.keep(container(other, "", "container without the labels of the project and environment"), ReasonNotManaged, "")
		}
	}
	c.volumes()
	if c.plan.Present {
		c.keep(Object{Kind: KindState, Name: c.request.Namespace.Dir(), Detail: "release records, networks and the other state of the project and environment"}, ReasonPresent, "")
		return
	}
	c.networks()
	c.images()
	c.state()
}

// service plans the removal of one service: its current container and its
// leftovers are deleted where the service has a record, and the record
// with them (OPR-031). scoped states the service scope, in which the
// record of a service that cannot be read stays.
func (c *computing) service(service deploy.Surveyed, mark Mark, scoped bool) {
	if !service.Recorded() {
		reason := ReasonNoRecord
		if service.Unreadable != nil {
			reason = ReasonUnreadable
		}
		for _, held := range service.Containers {
			c.keep(container(held.ContainerSummary, service.Name, "container of "+service.Name), reason, "")
		}
		if scoped && service.File != "" {
			c.keep(Object{Kind: KindState, Name: service.File, Service: service.Name, Detail: "service record"}, "it cannot be read", "")
		}
		return
	}
	running := false
	for _, held := range service.Containers {
		c.remove(container(held.ContainerSummary, service.Name, detailOf(held.Role, mark)))
		c.gone[held.ID] = true
		c.mounted = append(c.mounted, held.Mounts...)
		running = running || held.State == engine.StateRunning || held.State == engine.StateRestarting
	}
	detail := "service record"
	if mark != MarkNone {
		detail += ", " + string(mark)
	}
	c.remove(Object{Kind: KindState, Name: service.File, Service: service.Name, Detail: detail})
	c.plan.services = append(c.plan.services, service.Name)
	c.plan.stateful[service.Name] = service.Stateful
	if running {
		c.plan.Effect = append(c.plan.Effect, service.Name)
	}
}

// tasksOf plans the task containers that selected accepts. A task
// container carries the labels of its task, of its run and of its base
// service (OPR-031).
func (c *computing) tasksOf(selected func(engine.ContainerSummary) bool) {
	for _, task := range c.observed.Survey.Tasks {
		if !selected(task) {
			continue
		}
		service := task.Labels[deploy.LabelService]
		if _, named := task.Labels[deploy.LabelTask]; !named || !state.ValidName(service) {
			c.keep(container(task, "", "container with the label of a run"), ReasonNoTask, "")
			continue
		}
		c.remove(container(task, service, "task container"))
		c.gone[task.ID] = true
		c.mounted = append(c.mounted, task.Mounts...)
		c.plan.tasks = append(c.plan.tasks, task)
	}
}

// anonymousLabel is the label that the engine sets on an anonymous
// volume, which belongs to its container and is removed with it.
const anonymousLabel = "com.docker.volume.anonymous"

// volumes lists what holds data and stays (OPR-034): every volume that
// carries the labels of the project and environment, and every other
// named volume and every bind mount of a container that the plan removes.
func (c *computing) volumes() {
	labels := map[string]map[string]string{}
	var managed []string
	for _, volume := range c.observed.Volumes {
		labels[volume.Name] = volume.Labels
		if volume.Labels[deploy.LabelProject] == c.request.Namespace.Project() && volume.Labels[deploy.LabelEnvironment] == c.request.Namespace.Environment() {
			managed = append(managed, volume.Name)
		}
	}
	slices.Sort(managed)
	for _, name := range managed {
		if slices.Contains(c.request.External, name) {
			c.keep(Object{Kind: KindVolume, Name: name}, ReasonExternalVolume, "")
			continue
		}
		c.keep(Object{Kind: KindVolume, Name: name}, ReasonVolume, commandVolume)
	}
	seen := map[string]bool{}
	for _, mount := range c.mounted {
		key := string(mount.Type) + ":" + mount.Source
		if mount.Source == "" || seen[key] {
			continue
		}
		seen[key] = true
		switch mount.Type {
		case engine.MountVolume:
			carried, listed := labels[mount.Source]
			_, anonymous := carried[anonymousLabel]
			if slices.Contains(managed, mount.Source) || anonymous || !listed {
				// A volume that the listing does not hold is gone or is
				// anonymous: it belongs to its container.
				continue
			}
			c.keep(Object{Kind: KindVolume, Name: mount.Source}, ReasonExternalVolume, "")
		case engine.MountBind:
			c.keep(Object{Kind: KindDirectory, Name: mount.Source}, ReasonBind, "")
		default:
		}
	}
}

// networks plans the networks of the project and environment: one is
// deleted unless a container that the command does not remove is
// attached to it (OPR-031).
func (c *computing) networks() {
	networks := slices.Clone(c.observed.Networks)
	slices.SortFunc(networks, func(a, b engine.Network) int { return cmp.Compare(a.Name, b.Name) })
	for _, network := range networks {
		var attached []string
		for _, other := range c.observed.Outside {
			if c.gone[other.ID] {
				continue
			}
			for _, attachment := range other.Networks {
				if attachment.NetworkID == network.ID || (attachment.NetworkID == "" && attachment.Network == network.Name) {
					attached = append(attached, other.Name)
					break
				}
			}
		}
		object := Object{Kind: KindNetwork, Name: network.Name, ID: network.ID}
		if len(attached) > 0 {
			slices.Sort(attached)
			c.keep(object, "the container "+strings.Join(attached, ", ")+" is attached to it", "")
			continue
		}
		c.remove(object)
		c.plan.networks = append(c.plan.networks, network)
	}
}

// digestOf returns the digest that an image reference names, or the
// empty string where it names none.
func digestOf(reference string) string {
	_, digest, named := strings.Cut(reference, "@")
	if !named {
		return ""
	}
	return digest
}

// images plans the images that the release records name: each is deleted
// by its digest reference unless a container that stays uses it
// (OPR-031). On a server without the containerd image store no image is
// deleted (design, section 7.2, rule 5). The image of a stateful service is
// named by the record of the service and by no release record, so it stays
// and is listed as kept.
func (c *computing) images() {
	var references []string
	for _, record := range c.observed.History.Records {
		for _, service := range record.Services {
			if digestOf(service.Image) != "" && !slices.Contains(references, service.Image) {
				references = append(references, service.Image)
			}
		}
	}
	slices.Sort(references)
	defer func() {
		for _, name := range c.plan.services {
			service, _ := c.observed.Survey.Service(name)
			if service.Definition == nil || slices.ContainsFunc(references, func(reference string) bool { return digestOf(reference) == digestOf(service.Definition.Current.Image) }) {
				continue
			}
			c.keep(Object{Kind: KindImage, Name: service.Definition.Current.Image}, ReasonImageNotNamed, "")
		}
	}()
	for _, reference := range references {
		object := Object{Kind: KindImage, Name: reference}
		if !c.observed.ImageStore {
			c.keep(object, ReasonImageStore, "")
			continue
		}
		var users []string
		for _, other := range c.observed.Containers {
			if !c.gone[other.ID] && digestOf(other.Image) == digestOf(reference) {
				users = append(users, other.Name)
			}
		}
		if len(users) > 0 {
			slices.Sort(users)
			c.keep(object, ReasonImageInUse+" by the container "+strings.Join(users, ", "), "")
			continue
		}
		c.remove(object)
		c.plan.images = append(c.plan.images, reference)
	}
}

// state plans the files of the state directory of the project and
// environment: the records of services that the procedures of the
// services do not delete, the gates, the kept log tails and the release
// records, the oldest first, and last the directory of the project and
// environment with everything that it still holds, the holder, eviction
// and freeze files of the lock among them (STA-006). The directory is
// deleted where it exists, and also where the plan deletes anything else,
// because the lock session creates it when it takes the lock. The
// directory of the lock files stays with the two lock files, and so does
// the audit log of the server (OPR-034).
func (c *computing) state() {
	file := func(name, service, detail string) {
		c.remove(Object{Kind: KindState, Name: name, Service: service, Detail: detail})
		c.plan.files = append(c.plan.files, name)
	}
	for _, service := range c.observed.Survey.Services {
		if !service.Recorded() && service.File != "" {
			file(service.File, service.Name, "service record that cannot be read")
		}
	}
	gates := slices.Clone(c.observed.Gates)
	slices.Sort(gates)
	for _, gate := range gates {
		file(gate, "", "gate of hook entries")
	}
	tails := slices.Clone(c.observed.Survey.Tails)
	slices.Reverse(tails)
	for _, tail := range tails {
		file(tail.File, tail.Service, "kept log tail")
	}
	var uncounted []string
	for _, other := range c.observed.History.Uncounted {
		uncounted = append(uncounted, other.File)
	}
	slices.Sort(uncounted)
	for _, name := range uncounted {
		file(name, "", "file in the directory of the release records that is no record that can be read")
	}
	records := slices.Clone(c.observed.History.Records)
	slices.SortFunc(records, func(a, b state.Release) int { return cmp.Compare(a.Seq, b.Seq) })
	for _, record := range records {
		name, err := c.request.Namespace.ReleaseFile(record.Seq, record.Release)
		if err != nil {
			continue
		}
		file(name, "", "release record")
	}
	if c.observed.Directory || len(c.plan.Removed) > 0 {
		c.remove(Object{Kind: KindDirectory, Name: c.request.Namespace.Dir(), Detail: "directory of the state of the project and environment, with everything in it, the holder, eviction and freeze files of the lock included"})
		c.plan.directory = c.request.Namespace.Dir()
	}
	c.keep(Object{Kind: KindDirectory, Name: c.request.Namespace.LockDir(), Detail: "directory of the lock files, with its two empty lock files"}, ReasonLock, "")
	c.keep(Object{Kind: KindState, Name: state.AuditFile, Detail: "audit log"}, ReasonAudit, "")
}

// key identifies an object of a plan: by its kind and its identifier, or
// by its name where it has no identifier.
func key(o Object) string {
	if o.ID != "" {
		return string(o.Kind) + " " + o.ID
	}
	return string(o.Kind) + " " + o.Name
}

// Grown returns, by the name of their server, the objects that a plan
// deletes and that the plan which was shown before did not contain
// (OPR-032). A plan that deletes less has not grown.
func Grown(shown, under Plan) map[string][]Object {
	grown := map[string][]Object{}
	for _, server := range under.Servers {
		confirmed := map[string]bool{}
		if before, found := shown.Server(server.Name); found {
			for _, object := range before.Removed {
				confirmed[key(object)] = true
			}
		}
		for _, object := range server.Removed {
			if !confirmed[key(object)] {
				grown[server.Name] = append(grown[server.Name], object)
			}
		}
	}
	return grown
}
