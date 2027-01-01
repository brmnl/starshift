// Package pruning computes the list of the command "prune"
// (docs/spec/14-operations.md, OPR-036, OPR-037 and OPR-039): from what
// the targeted servers were observed to hold, which objects the command
// deletes on each, and which it leaves and why. It performs no input and
// no output: the command observes the servers, and carries the list out.
//
// An object is listed for deletion only when the observation shows that
// the table of OPR-036 applies to it and that OPR-037 does not protect it.
// Where the observation leaves that open, the object stays.
package pruning

import (
	"cmp"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// Kind is the kind of an object of a list. The kinds form a closed
// enumeration.
type Kind string

// The kinds of an object.
const (
	KindContainer Kind = "container"
	KindImage     Kind = "image"
	KindRecord    Kind = "release_record"
	KindGate      Kind = "gate"
	KindTail      Kind = "log_tail"
	KindService   Kind = "service"
)

// Kinds returns every kind of an object.
func Kinds() []Kind {
	return []Kind{KindContainer, KindImage, KindRecord, KindGate, KindTail, KindService}
}

// The details that state what an object is.
const (
	detailLeftover   = "leftover"
	detailTask       = "task container that has exited"
	detailRecord     = "release record beyond retention"
	detailUnreadable = "release record that cannot be read"
	detailGate       = "state of the pre-switch entries of a release without a record"
	detailTail       = "kept log tail beyond the limit"
)

// Object is one object of a server.
type Object struct {
	// Kind is the kind of the object.
	Kind Kind
	// Name names the object: the name of a container or of a service, the
	// reference of an image, or the path of a file relative to the state
	// directory.
	Name string
	// ID is the identifier of a container as the server reported it, and
	// empty for every other object.
	ID string
	// Service is the service that the object belongs to, and Release the
	// release, or empty.
	Service string
	Release string
	// Detail states what the object is.
	Detail string
}

// key identifies an object: by its kind and its identifier, or by its
// name where it has no identifier.
func (o Object) key() string { return string(o.Kind) + " " + cmp.Or(o.ID, o.Name) }

// Kept is one object that the command leaves although it is no current
// container, no kept release and no volume: the list states the reason.
type Kept struct {
	Object
	Reason string
	// Next is the command that settles the reason, or empty.
	Next []string
}

// Observed is what one targeted server was observed to hold.
type Observed struct {
	// Server is the name of the server.
	Server string
	// Survey is the survey of the project and environment, History its
	// release records, Gates what it records of their pre-switch entries,
	// and Forwarding what the ingress holds for it.
	Survey     deploy.Survey
	History    deploy.History
	Gates      deploy.Gates
	Forwarding deploy.Forwarding
	// Containers holds every container of the server, of any project.
	Containers []engine.ContainerSummary
	// ImageStore states that the engine reports the containerd image
	// store.
	ImageStore bool
	// Elsewhere is what the other projects and environments of the server
	// name, and Absent the references of images that the server does not
	// hold. Both are needed only where a list without them names an image.
	Elsewhere deploy.Elsewhere
	Absent    map[string]bool
}

// Leftovers is the work of one service: its leftovers, which are cleared
// together.
type Leftovers struct {
	Service    string
	Containers []engine.ContainerSummary
	// Forwards states that the running ingress forwards to the service.
	Forwards bool
}

// Server is the list of one targeted server.
type Server struct {
	// Name is the name of the server.
	Name string
	// Candidates holds every object that the command deletes, in the
	// order in which it deletes them: containers first, and an image
	// before the release records that name it, so that an interrupted
	// command finds the image again by its record.
	Candidates []Object
	Kept       []Kept

	leftovers []Leftovers
	tasks     []engine.ContainerSummary
	// needs holds, by the key of a candidate, the keys of the candidates
	// without whose deletion it is not deleted: a release record needs
	// the containers of its release, an image the records that name it,
	// and a gate the records of its release.
	needs map[string][]string
}

// Empty reports whether the command deletes nothing on the server.
func (s Server) Empty() bool { return len(s.Candidates) == 0 }

// holds reports whether the list holds an object.
func (s Server) holds(kind Kind, id string) bool {
	return slices.ContainsFunc(s.Candidates, func(o Object) bool { return o.Kind == kind && cmp.Or(o.ID, o.Name) == id })
}

// Leftovers returns the leftovers that the command clears, by their
// services.
func (s Server) Leftovers() []Leftovers {
	var work []Leftovers
	for _, service := range s.leftovers {
		service.Containers = slices.DeleteFunc(slices.Clone(service.Containers), func(c engine.ContainerSummary) bool { return !s.holds(KindContainer, c.ID) })
		if len(service.Containers) > 0 {
			work = append(work, service)
		}
	}
	return work
}

// Tasks returns the task containers that the command removes.
func (s Server) Tasks() []engine.ContainerSummary {
	return slices.DeleteFunc(slices.Clone(s.tasks), func(c engine.ContainerSummary) bool { return !s.holds(KindContainer, c.ID) })
}

// Of returns the candidates of the given kinds, in their order.
func (s Server) Of(kinds ...Kind) []Object {
	return slices.DeleteFunc(slices.Clone(s.Candidates), func(o Object) bool { return !slices.Contains(kinds, o.Kind) })
}

// Without returns the list without the given objects and without every
// candidate that needs one of them: an object that is not deleted keeps
// what it names.
func (s Server) Without(objects ...Object) Server {
	out := map[string]bool{}
	for _, object := range objects {
		out[object.key()] = true
	}
	for grown := true; grown; {
		grown = false
		for _, candidate := range s.Candidates {
			key := candidate.key()
			if !out[key] && slices.ContainsFunc(s.needs[key], func(needed string) bool { return out[needed] }) {
				out[key], grown = true, true
			}
		}
	}
	s.Candidates = slices.DeleteFunc(slices.Clone(s.Candidates), func(o Object) bool { return out[o.key()] })
	return s
}

// Naming returns the release records of the list that name an image. They
// stay with an image whose deletion failed, so that the next command
// finds it again.
func (s Server) Naming(image Object) []Object {
	return slices.DeleteFunc(s.Of(KindRecord), func(o Object) bool { return !slices.Contains(s.needs[image.key()], o.key()) })
}

// List is the list of the command for all targeted servers.
type List struct {
	Project     string
	Environment string
	Servers     []Server
}

// Empty reports whether the command deletes nothing on any server.
func (l List) Empty() bool {
	return !slices.ContainsFunc(l.Servers, func(s Server) bool { return !s.Empty() })
}

// Server returns the list of a server.
func (l List) Server(name string) Server {
	for _, server := range l.Servers {
		if server.Name == name {
			return server
		}
	}
	return Server{Name: name}
}

// Confirmed returns what the command deletes after the confirmation: the
// part of the list under, which was computed under the locks, that the
// list shown holds as well. further is the number of objects that
// appeared since and stay.
func Confirmed(shown, under List) (confirmed List, further int) {
	confirmed = under
	confirmed.Servers = nil
	for _, server := range under.Servers {
		known := map[string]bool{}
		for _, object := range shown.Server(server.Name).Candidates {
			known[object.key()] = true
		}
		var appeared []Object
		for _, object := range server.Candidates {
			if !known[object.key()] {
				appeared = append(appeared, object)
			}
		}
		further += len(appeared)
		confirmed.Servers = append(confirmed.Servers, server.Without(appeared...))
	}
	return confirmed, further
}

// Compute returns the list of one server for what it was observed to
// hold.
func Compute(namespace state.Namespace, limits deploy.Retention, observed Observed) Server {
	c := computing{
		namespace: namespace, limits: limits, observed: observed,
		list: Server{Name: observed.Server, needs: map[string][]string{}},
		gone: map[string]bool{},
	}
	for _, service := range observed.Survey.Services {
		c.service(service)
	}
	c.tasks()
	for _, held := range observed.Survey.Unaccounted {
		c.keep(Object{Kind: KindContainer, Name: held.Name, ID: held.ID, Detail: "container with the labels of the project and environment"}, "it carries no label of a service")
	}
	c.records()
	return c.list
}

// computing is the computation of the list of one server.
type computing struct {
	namespace state.Namespace
	limits    deploy.Retention
	observed  Observed
	list      Server
	// gone holds the identifiers of the containers that are deleted.
	gone map[string]bool
}

func (c *computing) delete(o Object, needs ...string) {
	c.list.Candidates = append(c.list.Candidates, o)
	c.list.needs[o.key()] = needs
}

func (c *computing) keep(o Object, reason string, next ...string) {
	c.list.Kept = append(c.list.Kept, Kept{Object: o, Reason: reason, Next: next})
}

// service lists the leftovers of one service, or states why its
// containers stay.
func (c *computing) service(service deploy.Surveyed) {
	whole := Object{Kind: KindService, Name: service.Name, Service: service.Name, Detail: "every container of the service"}
	if !service.Recorded() {
		reason := "its service has no record"
		if service.Unreadable != nil {
			reason = "the record of its service cannot be read"
		}
		for _, held := range service.Containers {
			c.keep(Object{Kind: KindContainer, Name: held.Name, ID: held.ID, Service: service.Name, Release: held.Labels[deploy.LabelRelease], Detail: "container of " + service.Name}, reason)
		}
		return
	}
	standing := c.observed.Forwarding.Standing(c.namespace, service)
	switch {
	case standing.Replacing && service.Stateful:
		c.keep(whole, "the service is being replaced", "starshift service update "+service.Name)
		return
	case standing.Replacing:
		c.keep(whole, "the service is being replaced", c.interrupted()...)
		return
	case standing.Unknown != "":
		if len(service.Containers) > 1 || len(service.Leftovers()) > 0 {
			c.keep(whole, "which container is current is not known: "+standing.Unknown, "starshift recover")
		}
		return
	case len(standing.Leftovers) == 0:
		return
	}
	// A container that another service names as its current one stays,
	// whatever its labels say.
	leftovers := make([]engine.ContainerSummary, 0, len(standing.Leftovers))
	for _, held := range standing.Leftovers {
		if owner := c.currentOf(held); owner != "" && owner != service.Name {
			c.keep(Object{Kind: KindContainer, Name: held.Name, ID: held.ID, Service: service.Name, Release: held.Labels[deploy.LabelRelease], Detail: "container of " + service.Name}, "it is the current container of the service "+owner)
			continue
		}
		leftovers = append(leftovers, held)
		c.gone[held.ID] = true
		c.delete(Object{Kind: KindContainer, Name: held.Name, ID: held.ID, Service: service.Name, Release: held.Labels[deploy.LabelRelease], Detail: detailLeftover})
	}
	c.list.leftovers = append(c.list.leftovers, Leftovers{Service: service.Name, Containers: leftovers, Forwards: standing.Forwards})
}

// interrupted returns the commands that settle a service which an
// interrupted run left without a current container: that run again, whose
// kind the newest record states while it is pending, a rollback, and the
// recovery (OPR-004).
func (c *computing) interrupted() []string {
	again := "starshift deploy"
	if records := c.observed.History.Records; len(records) > 0 {
		newest := slices.MaxFunc(records, func(a, b state.Release) int { return cmp.Compare(a.Seq, b.Seq) })
		if newest.Status == state.StatusPending && newest.Kind == state.ReleaseRollback {
			again = "starshift rollback " + newest.Release
		}
	}
	return []string{again, "starshift rollback", "starshift recover"}
}

// tasks lists the task containers that have exited. A task container
// carries the labels of its task, of its run and of its base service
// (OPR-031). The labels do not make a container one that may be deleted:
// the current container of a service stays in any state, and so does a
// container of a service that is being replaced (OPR-037). Where a record
// or the ingress cannot tell which containers are current, none is
// deleted.
func (c *computing) tasks() {
	undecided := c.observed.Forwarding.Undecided(c.observed.Survey)
	replacing := map[string]bool{}
	for _, service := range c.observed.Survey.Services {
		replacing[service.Name] = c.observed.Forwarding.Standing(c.namespace, service).Replacing
	}
	for _, task := range c.observed.Survey.Tasks {
		service := task.Labels[deploy.LabelService]
		object := Object{Kind: KindContainer, Name: task.Name, ID: task.ID, Service: service, Release: task.Labels[deploy.LabelRelease], Detail: "task container"}
		_, named := task.Labels[deploy.LabelTask]
		owner := c.currentOf(task)
		switch {
		case owner != "":
			c.keep(object, "it is the current container of the service "+owner)
		case !named || !state.ValidName(service):
			c.keep(object, "it carries the label of a run and not the labels of a task and of a service")
		case task.State != engine.StateExited:
			c.keep(object, "it has not exited")
		case replacing[service]:
			c.keep(object, "the service "+service+" is being replaced")
		case undecided != "":
			c.keep(object, "which containers are current is not known: "+undecided)
		default:
			object.Detail = detailTask
			c.gone[task.ID] = true
			c.delete(object)
			c.list.tasks = append(c.list.tasks, task)
		}
	}
}

// currentOf returns the service whose current container a container is, or
// the empty string.
func (c *computing) currentOf(held engine.ContainerSummary) string {
	return c.observed.Forwarding.CurrentOf(c.namespace, c.observed.Survey, held)
}

// records lists the images, the release records and the log tails. The
// images come before the records that name them.
func (c *computing) records() {
	// The releases that a container which stays or the record of a service
	// names keep their records (design, section 3.3, release record, item
	// 4). needs holds the containers that are deleted, by their releases.
	named := map[string]bool{}
	needs := map[string][]string{}
	for _, held := range c.containers() {
		release := held.Labels[deploy.LabelRelease]
		switch {
		case release == "":
		case c.gone[held.ID]:
			needs[release] = append(needs[release], Object{Kind: KindContainer, ID: held.ID}.key())
		default:
			named[release] = true
		}
	}
	unreadable := ""
	for _, service := range c.observed.Survey.Services {
		if service.Record != nil {
			named[service.Record.Release] = true
		}
		if service.Unreadable != nil {
			unreadable = service.File
		}
	}
	beyond := deploy.BeyondRetention(c.observed.History.Records, named, c.limits)
	object := func(record state.Release) (Object, bool) {
		file, err := c.namespace.ReleaseFile(record.Seq, record.Release)
		return Object{Kind: KindRecord, Name: file, Release: record.Release, Detail: detailRecord}, err == nil
	}
	if unreadable != "" {
		// That record can name any release.
		for _, record := range beyond {
			if held, valid := object(record); valid {
				c.keep(held, "the record "+unreadable+" cannot be read, and it can name the release")
			}
		}
		beyond = nil
	}
	c.images(beyond, object)
	for _, record := range beyond {
		if held, valid := object(record); valid {
			c.delete(held, needs[record.Release]...)
		}
	}
	for _, file := range c.observed.History.Uncounted {
		held := Object{Kind: KindRecord, Name: file.File, Release: file.Release, Detail: detailUnreadable}
		switch file.Reason {
		case deploy.UncountedUnparsable, deploy.UncountedMismatch, deploy.UncountedTooLarge:
			c.delete(held)
		default:
			held.Detail = "entry of the directory of the release records"
			c.keep(held, file.Detail)
		}
	}
	c.gates(unreadable)
	for _, tail := range deploy.SurplusTails(c.observed.Survey.Tails) {
		c.delete(Object{Kind: KindTail, Name: tail.File, Service: tail.Service, Detail: detailTail})
	}
}

// gates lists the gate of every release that keeps no release record: it
// goes with the last one (docs/design/design.md, section 7.3, rule 6). A
// gate with an entry that was started and has no end, and one that cannot
// be read, stays: only the answer of the operator settles it. unreadable
// is a record of a service that cannot be read, or empty.
func (c *computing) gates(unreadable string) {
	// A record counts by the name of its file, also one that cannot be
	// read.
	deleted := map[string][]string{}
	stays := map[string]bool{}
	note := func(file, release string) {
		gate, err := c.namespace.ReleaseGateFile(release)
		switch {
		case err != nil:
		case c.list.holds(KindRecord, file):
			deleted[gate] = append(deleted[gate], Object{Kind: KindRecord, Name: file}.key())
		default:
			stays[gate] = true
		}
	}
	for _, record := range c.observed.History.Records {
		if file, err := c.namespace.ReleaseFile(record.Seq, record.Release); err == nil {
			note(file, record.Release)
		}
	}
	for _, file := range c.observed.History.Uncounted {
		note(file.File, file.Release)
	}
	for _, file := range c.observed.Gates.Files {
		if stays[file] {
			continue
		}
		gate, readable := c.observed.Gates.Read[file]
		object := Object{Kind: KindGate, Name: file, Release: gate.Subject, Detail: detailGate}
		started := slices.ContainsFunc(gate.Entries, func(entry state.GateEntry) bool { return entry.State == state.EntryStarted })
		settle := []string{"starshift recover --hooks completed", "starshift recover --hooks rerun"}
		switch {
		case !readable && !slices.Contains(c.observed.Gates.Unreadable, file):
			object.Detail = "entry of the directory of the gates"
			c.keep(object, "the name is not that of a gate")
		case !readable:
			c.keep(object, "it cannot be read, so the outcome of its entries is not known", settle...)
		case started:
			c.keep(object, "the outcome of an entry is not known", settle...)
		case unreadable != "":
			c.keep(object, "the record "+unreadable+" cannot be read, and it can name the release")
		default:
			c.delete(object, deleted[file]...)
		}
	}
}

// containers returns every container of the project and environment.
func (c *computing) containers() []engine.ContainerSummary {
	all := slices.Concat(c.observed.Survey.Tasks, c.observed.Survey.Unaccounted)
	for _, service := range c.observed.Survey.Services {
		for _, held := range service.Containers {
			all = append(all, held.ContainerSummary)
		}
	}
	return all
}

// digestOf returns the digest that an image reference names, or the empty
// string where it names none.
func digestOf(reference string) string {
	_, digest, _ := strings.Cut(reference, "@")
	return digest
}

// images lists the images that only records which are deleted name
// (docs/spec/03-build-and-images.md, IMG-043 and IMG-044).
func (c *computing) images(beyond []state.Release, object func(state.Release) (Object, bool)) {
	isBeyond := func(record state.Release) bool {
		return slices.ContainsFunc(beyond, func(other state.Release) bool { return other.Seq == record.Seq && other.Release == record.Release })
	}
	// kept holds the digests that a record which stays names.
	kept := map[string]bool{}
	for _, record := range c.observed.History.Records {
		if isBeyond(record) {
			continue
		}
		for _, service := range record.Services {
			kept[digestOf(service.Image)] = true
		}
	}
	for _, service := range c.observed.Survey.Services {
		for _, image := range service.Images() {
			kept[digestOf(image)] = true
		}
	}
	naming := map[string][]Object{}
	for _, record := range beyond {
		held, valid := object(record)
		if !valid {
			continue
		}
		for _, service := range record.Services {
			if digest := digestOf(service.Image); digest == "" || kept[digest] || c.observed.Absent[service.Image] {
				continue
			}
			if !slices.Contains(naming[service.Image], held) {
				naming[service.Image] = append(naming[service.Image], held)
			}
		}
	}
	references := make([]string, 0, len(naming))
	for reference := range naming {
		references = append(references, reference)
	}
	slices.Sort(references)
	for _, reference := range references {
		records := naming[reference]
		image := Object{Kind: KindImage, Name: reference, Release: records[len(records)-1].Release, Detail: "image that only deleted release records name"}
		if reason := c.used(digestOf(reference)); reason != "" {
			image.Detail = ""
			c.keep(image, reason)
			continue
		}
		var needs []string
		for _, record := range records {
			// A container of the release that stays keeps the record, and
			// with it the image.
			for _, held := range c.containers() {
				if c.gone[held.ID] && held.Labels[deploy.LabelRelease] == record.Release {
					needs = append(needs, Object{Kind: KindContainer, ID: held.ID}.key())
				}
			}
			needs = append(needs, record.key())
		}
		c.delete(image, needs...)
	}
}

// used returns why an image stays although only records that are deleted
// name it in the project and environment, or the empty string.
func (c *computing) used(digest string) string {
	if !c.observed.ImageStore {
		return "the engine does not report the containerd image store, and no image is deleted there"
	}
	var users []string
	for _, other := range c.observed.Containers {
		if !c.gone[other.ID] && digestOf(other.Image) == digest {
			users = append(users, other.Name)
		}
	}
	if len(users) > 0 {
		slices.Sort(users)
		return "image in use by the container " + strings.Join(users, ", ")
	}
	if owner := c.observed.Elsewhere.Images[digest]; owner != "" {
		return "a record of " + owner + " names it"
	}
	unreadable := slices.Clone(c.observed.Elsewhere.Unreadable)
	for _, file := range c.observed.History.Uncounted {
		if file.Reason == deploy.UncountedFormat {
			unreadable = append(unreadable, file.File)
		}
	}
	if len(unreadable) > 0 {
		return "the record " + unreadable[0] + " cannot be read, and it can name the image"
	}
	return ""
}
