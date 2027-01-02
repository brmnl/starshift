package fault

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// Options state what the command of a run is, where an invariant allows
// one command what it forbids every other.
type Options struct {
	// StatefulUpdate states that the run is an explicit update of a
	// stateful service: "service update" or "deploy --update-stateful".
	// Only such a run changes an authorised definition (invariant 7).
	StatefulUpdate bool
	// ServiceStart states that the run is "service start". Only such a
	// run starts a service that is wanted stopped (invariant 7).
	ServiceStart bool
	// VolumeRemove states that the run is "volume remove". Only such a
	// run deletes a volume (invariant 8).
	VolumeRemove bool
	// Confirmed holds the Docker names of the volumes that the command
	// line of "volume remove" named and that were confirmed. With
	// VolumeRemove the run deletes no other volume (invariant 8).
	Confirmed []string
	// Release states that the run is a deployment or a rollback of a
	// release. Such a run changes a container or the record of a service
	// only while a release record of the project and environment is
	// pending (design, section 7.2, rule 2).
	Release bool
	// Task states that the run is "run": it runs a task or an ad hoc
	// command, or acts on an earlier run of one. Such a run changes no
	// release and no service (docs/spec/10-tasks-and-commands.md,
	// TSK-009).
	Task bool
}

// Monitor checks the invariants of docs/design/design.md, section 10, on
// one server for one run. It is written once for every kind of server: it
// sees the server through the engine interface and a reader of the state
// directory, and the run through the calls that an Injector passes to it.
//
// Checked while the run makes its requests:
//
//   - Invariant 2. The run starts only a container that it created. For
//     a service that had a leftover when the run began, the run makes no
//     other request before each such leftover is removed: it creates no
//     container for the service and sends no changing request to another
//     container of it.
//   - Invariant 3. No container receives a changing request while the
//     record of its service names it as the current container. The one
//     exception is a service that is wanted stopped, whose kept container
//     is stopped and stays current (design, section 5.6): it may receive
//     the policy update and the signals of a stop. For a replacement with
//     overlap this is invariant 3 as written; for the other procedures it
//     is the order of section 5, in which the write that takes the
//     container out comes first.
//   - Invariant 5. The current container of a service changes only by
//     the write of its record. In one run a record promotes at most one
//     container, which the run created, and the current container does
//     not change again afterwards.
//   - Invariant 7. The definition in the record of a stateful service
//     changes only in an explicit update. A container of a stateful
//     service is started only when it was created from the definition
//     that the record authorises. For a service that is wanted stopped no
//     container is created or started, and only "service start" sets it
//     to wanted running. Only an explicit update opens an update in a
//     record, and only an explicit update and "service start" close one
//     and create a container while one is open (design, section 5.4).
//   - Invariant 8. No volume is deleted by a request, except in "volume
//     remove".
//
// Checked on what the run left, by Check:
//
//   - Invariant 8. Every named volume that existed when the run began
//     still exists, and no anonymous volume is left without a container.
//   - Invariant 9. Every state file can be parsed: none is half written.
//     That a change is durable cannot be observed without a power
//     failure; the fixed scripts are tested for it in package script. A
//     kept log tail is plain text, so its name is what is checked: it
//     has the form of the layout, and a tail that the run added names a
//     service of its project and environment of which the run knows a
//     record or a container. The number of tails has no bound here: the
//     design removes the tails beyond its limit in the finalise phase of
//     a command, not in a procedure (design, sections 3.3 and 7.1).
//
// Invariant 1 is checked by the Injector, for the interruption LockLost.
//
// The rules of the release records are no invariants of that section. A
// breach of one has the number 0 and names its rule:
//
//   - A final record never changes (design, section 3.3, item 1).
//   - A project and environment has at most one pending record: a pending
//     record of another release is closed before a new one is written
//     (design, section 7.2, rule 2).
//   - A new record gets a sequence number above every number that a
//     record of its project and environment has or had
//     (docs/spec/04-deployment-and-releases.md, REL-005).
//   - No record is deleted that is pending, that cannot be read, or whose
//     release the label of a container or the record of a service without
//     a container names (design, section 3.3, item 4; REL-008).
//   - With Options.Release, the pending record is written before the
//     first change: a changing request for a container and a change of
//     the record of a service find a pending record of their project and
//     environment (design, section 7.2, rule 2; REL-005).
//
// The rules of the task containers are no invariants of that section
// either. A breach of one has the number 0, names its rule and is marked
// as a rule of the task containers:
//
//   - A task container is started once: a run sends at most one start
//     request for it, whatever the request is answered (design, section
//     9.1; TSK-019). That a later run does not start it is invariant 2: a
//     run starts only a container that it created.
//   - With Options.Task, the run creates only task containers, sends a
//     changing request only for a task container, creates and removes no
//     network, volume or image, and changes no file of the state
//     directory but a kept log tail (TSK-003, TSK-009).
//
// The current container of a service with a route is the one that its
// pointer file names, where the site record of the live ingress
// generation has an entry with an upstream for the service (design,
// section 4.2, rule 1): invariants 2, 3 and 5 are checked against it, and
// the change of live.caddy or of a pointer file is then the one write at
// which the current container changes.
//
// Not checked yet. Invariants 4 and 10, and the invariants of
// docs/design/ingress.md, section 11, are not checked: their checks go
// into Before, After and Check. Nor is invariant 6, because an entry on
// the operator machine makes no request to a server: the scenario of the
// pre-switch entries in internal/operation counts its runs. The
// invariants of docs/design/locking.md, section 10, belong to the tests
// of the locks.
type Monitor struct {
	server  string
	eng     engine.Engine
	files   Files
	options Options

	mu sync.Mutex
	// labels and images hold the labels and the image of every container
	// that existed when the run began or that the run created.
	labels map[string]map[string]string
	images map[string]string
	// created holds the containers that the run created.
	created map[string]bool
	// leftovers holds, by service, the leftovers that existed when the
	// run began and that it has not removed yet, and removedLate the
	// leftovers that a request of an earlier run removed meanwhile.
	leftovers   map[serviceKey]map[string]bool
	removedLate map[string]bool
	// records holds the records of the services as the last write left
	// them.
	records map[serviceKey]record
	// promoted holds the services for which the run made a container
	// current.
	promoted map[serviceKey]bool
	// volumes holds the named volumes, and orphans the anonymous volumes
	// without a container, that existed when the run began.
	volumes []string
	orphans map[string]bool
	// services holds every service of which the run knows a record or a
	// container, and tails the kept log tails that existed when the run
	// began.
	services map[serviceKey]bool
	tails    map[string]bool
	// releases holds the release records as the last write left them,
	// broken the files of those that cannot be read, and highest the
	// highest sequence number that a record of a project and environment
	// has or had.
	releases map[string]releaseRecord
	broken   map[string]bool
	highest  map[string]uint64
	// starts holds the number of start requests that the run sent for
	// each task container.
	starts     map[string]int
	violations []Violation
}

var (
	_ Observer     = (*Monitor)(nil)
	_ LateObserver = (*Monitor)(nil)
)

// NewMonitor observes a server before a run begins and returns the
// monitor of that run. The engine is the engine of the server itself, not
// the wrapper of an injector: an observation is no step of the run.
func NewMonitor(ctx context.Context, server string, eng engine.Engine, files Files, options Options) (*Monitor, error) {
	o, err := observe(ctx, eng, files)
	if err != nil {
		return nil, err
	}
	m := &Monitor{
		server:      server,
		eng:         eng,
		files:       files,
		options:     options,
		labels:      map[string]map[string]string{},
		images:      map[string]string{},
		created:     map[string]bool{},
		leftovers:   map[serviceKey]map[string]bool{},
		removedLate: map[string]bool{},
		records:     o.records,
		promoted:    map[serviceKey]bool{},
		orphans:     map[string]bool{},
		services:    map[serviceKey]bool{},
		tails:       map[string]bool{},
		releases:    o.releases,
		broken:      o.broken,
		highest:     o.highest,
		starts:      map[string]int{},
	}
	for _, c := range o.containers {
		m.labels[c.ID] = c.Labels
		m.images[c.ID] = c.Image
		m.know(c.Labels)
	}
	for key := range o.records {
		m.services[key] = true
	}
	for file := range o.tails {
		m.tails[file] = true
	}
	for _, c := range o.leftovers() {
		key, _ := keyOf(c.Labels)
		if m.leftovers[key] == nil {
			m.leftovers[key] = map[string]bool{}
		}
		m.leftovers[key][c.ID] = true
	}
	named, orphans, err := volumes(ctx, eng, o.containers)
	if err != nil {
		return nil, err
	}
	m.volumes = named
	for _, name := range orphans {
		m.orphans[name] = true
	}
	return m, nil
}

// volumes returns the names of the named volumes of a server, and of its
// anonymous volumes that no container mounts.
func volumes(ctx context.Context, eng engine.Engine, containers []engine.ContainerSummary) (named, orphans []string, err error) {
	all, err := eng.VolumeList(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("list the volumes: %w", err)
	}
	mounted := map[string]bool{}
	for _, c := range containers {
		for _, mount := range c.Mounts {
			if mount.Type == engine.MountVolume {
				mounted[mount.Source] = true
			}
		}
	}
	for _, v := range all {
		_, anonymous := v.Labels[labelAnonymous]
		switch {
		case !anonymous:
			named = append(named, v.Name)
		case !mounted[v.Name]:
			orphans = append(orphans, v.Name)
		}
	}
	return named, orphans, nil
}

// know notes the service that the labels of a container name, also for a
// task container: a task keeps a log tail under the name of its service.
// The caller holds the lock, or the monitor is not shared yet.
func (m *Monitor) know(labels map[string]string) {
	key := serviceKey{labels[labelProject], labels[labelEnvironment], labels[labelService]}
	if key.project != "" && key.environment != "" && key.service != "" {
		m.services[key] = true
	}
}

// Violations returns what the monitor found so far.
func (m *Monitor) Violations() []Violation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.violations)
}

// violate records a breach of an invariant at a call. The caller holds
// the lock.
func (m *Monitor) violate(invariant int, call Call, format string, arguments ...any) {
	m.violations = append(m.violations, Violation{
		Invariant: invariant,
		Server:    m.server,
		Boundary:  call.Number,
		Message:   fmt.Sprintf(format, arguments...),
	})
}

// The rules of the release records, as a Violation names them.
const (
	ruleFinal   = "a final record never changes; design, section 3.3, item 1"
	rulePending = "a pending record of another release is closed first; design, section 7.2, rule 2"
	ruleNumber  = "a sequence number is never reused; REL-005"
	ruleKept    = "retention never deletes such a record; design, section 3.3, item 4, and REL-008"
	ruleFirst   = "the pending record is written before the first change; design, section 7.2, rule 2"
)

// The rules of the task containers, as a Violation names them.
const (
	ruleStartedOnce = "a task container is started once; design, section 9.1, and TSK-019"
	ruleTaskOnly    = "a run of a task changes no release and no service; TSK-003 and TSK-009"
)

// breachTask records a breach of a rule of the task containers at a
// call. The caller holds the lock.
func (m *Monitor) breachTask(rule string, call Call, format string, arguments ...any) {
	m.violations = append(m.violations, Violation{
		Rule:     rule,
		Task:     true,
		Server:   m.server,
		Boundary: call.Number,
		Message:  fmt.Sprintf(format, arguments...),
	})
}

// breach records a breach of a rule of the release records at a call.
// The caller holds the lock.
func (m *Monitor) breach(rule string, call Call, format string, arguments ...any) {
	m.violations = append(m.violations, Violation{
		Rule:     rule,
		Server:   m.server,
		Boundary: call.Number,
		Message:  fmt.Sprintf(format, arguments...),
	})
}

// Before checks a request to the engine at the moment at which the run
// sends it, and a change of the record of a service before a fixed script
// makes it.
func (m *Monitor) Before(_ context.Context, call Call) {
	if call.Server != m.server {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if call.Interface != EngineRequest {
		parts := strings.Split(call.Path, "/")
		if call.Changes && len(parts) == 5 && (parts[3] == "services" || parts[3] == "stateful") {
			m.recorded(call, parts[1], parts[2])
		}
		// A run of a task keeps the log tail of its own container and
		// changes no other file of a project and environment. Its entries
		// in the audit log and the kept log tail that it writes without
		// the lock have scripts of their own, which write nothing else
		// (TSK-030, TSK-011): the rule concerns the scripts that change a
		// file of the state directory by its path.
		if tail := len(parts) == 5 && parts[0] == state.ProjectsDir && parts[3] == "logs"; m.options.Task && call.Changes && strings.HasPrefix(call.Op, statePrefix) && !tail {
			m.breachTask(ruleTaskOnly, call, "%s changes %s, which is no kept log tail", call.Op, call.Path)
		}
		return
	}
	m.taskOnly(call)
	switch call.Op {
	case "ContainerCreate":
		m.recorded(call, call.Labels[labelProject], call.Labels[labelEnvironment])
		if key, ok := keyOf(call.Labels); ok {
			m.clearedFirst(call, key)
			m.notStopped(call, key)
			// Invariant 7: a service with an open update is left as it is
			// by every command but an explicit update and "service start"
			// (design, section 5.4).
			if r := m.records[key]; r.stateful && r.updating && !m.options.StatefulUpdate && !m.options.ServiceStart {
				m.violate(7, call, "ContainerCreate for the stateful service %s while its update is open", key)
			}
		}
	case "ContainerStart":
		// Invariant 2: a run starts only its own container (rules R1 and
		// R3).
		if !m.created[call.Container] {
			m.violate(2, call, "the run starts the container %s, which it did not create", call.Container)
		}
		// A task container is started once, whatever became of the first
		// start request.
		if _, task := m.labels[call.Container][labelRun]; task {
			m.starts[call.Container]++
			if m.starts[call.Container] > 1 {
				m.breachTask(ruleStartedOnce, call, "the run sends start request %d for the task container %s", m.starts[call.Container], call.Container)
			}
		}
		m.container(call)
	case "ContainerKill", "ContainerUpdate", "ContainerRemove", "ContainerUpload", "NetworkConnect", "NetworkDisconnect":
		m.container(call)
	case "VolumeRemove":
		// Invariant 8: the volume removal request appears only in
		// "volume remove" (design, section 9.4).
		switch {
		case !m.options.VolumeRemove:
			m.violate(8, call, "the run deletes the volume %s", call.Volume)
		case !slices.Contains(m.options.Confirmed, call.Volume):
			m.violate(8, call, "the run deletes the volume %s, which was not named and confirmed", call.Volume)
		}
	}
}

// taskOnly checks, for a run of a task, a request to the engine that
// changes the server: it creates a task container, names a task
// container, or pulls an image. A container of which the monitor knows no
// labels is not judged: a request of an earlier run that was carried out
// late may have created it. The caller holds the lock.
func (m *Monitor) taskOnly(call Call) {
	if !m.options.Task || !call.Changes {
		return
	}
	switch {
	case call.Op == "ImagePull":
	case call.Op == "ContainerCreate":
		if _, task := call.Labels[labelRun]; !task {
			m.breachTask(ruleTaskOnly, call, "the run creates a container without the label %s", labelRun)
		}
	case call.Container != "":
		labels, known := m.labels[call.Container]
		if _, task := labels[labelRun]; known && !task {
			m.breachTask(ruleTaskOnly, call, "%s names the container %s, which is no task container", call.Op, call.Container)
		}
	default:
		m.breachTask(ruleTaskOnly, call, "the run sends %s", call.Op)
	}
}

// recorded checks, for a deployment or a rollback, that a change for a
// project and environment finds a pending release record of it. The
// caller holds the lock.
func (m *Monitor) recorded(call Call, project, environment string) {
	if !m.options.Release || project == "" || environment == "" {
		return
	}
	namespace := state.ProjectsDir + "/" + project + "/" + environment
	for _, r := range m.releases {
		if r.namespace == namespace && r.status == state.StatusPending {
			return
		}
	}
	m.breach(ruleFirst, call, "%s changes %s while no release record of it is pending", call.Op, namespace)
}

// container checks a changing request that names a container. The caller
// holds the lock.
func (m *Monitor) container(call Call) {
	labels, known := m.labels[call.Container]
	if known {
		m.recorded(call, labels[labelProject], labels[labelEnvironment])
	}
	key, ok := keyOf(labels)
	if !known || !ok {
		return
	}
	// A request for a leftover clears it, also when a late request has
	// removed it in the meantime and the run does not know that yet.
	if !m.leftovers[key][call.Container] && !m.removedLate[call.Container] {
		m.clearedFirst(call, key)
	}
	r := m.records[key]
	if call.Op == "ContainerStart" {
		m.notStopped(call, key)
		// Invariant 7: without an explicit update the container of a
		// stateful service is created only from the unchanged record.
		if r.stateful && (labels[labelHash] != r.hash || m.images[call.Container] != r.image) {
			m.violate(7, call, "the run starts a container of the stateful service %s that was not created from the definition of its record", key)
		}
	}
	// Invariant 3: the current container receives no changing request.
	// The kept container of a service that is stopped on purpose stays
	// current and receives the requests of a stop (design, section 5.6,
	// step 4).
	if r.current() != call.Container {
		return
	}
	stop := call.Op == "ContainerKill" || call.Op == "ContainerUpdate"
	if r.wanted != state.WantedStopped || !stop {
		m.violate(3, call, "%s names the container %s while the record of %s names it as the current container", call.Op, call.Container, key)
	}
}

// clearedFirst checks invariant 2 for a request that does something for a
// service other than to clear a leftover of it: every leftover that the
// service had when the run began is removed by then. The caller holds the
// lock.
func (m *Monitor) clearedFirst(call Call, key serviceKey) {
	if len(m.leftovers[key]) > 0 {
		m.violate(2, call, "%s for %s while %d of its leftovers are not removed", call.Op, key, len(m.leftovers[key]))
	}
}

// notStopped checks invariant 7 for a creation or a start: no container
// is created or started for a service that is wanted stopped. The caller
// holds the lock.
func (m *Monitor) notStopped(call Call, key serviceKey) {
	if m.records[key].wanted == state.WantedStopped {
		m.violate(7, call, "%s for %s, which is wanted stopped", call.Op, key)
	}
}

// After keeps what a call changed: the container that a creation
// answered, the leftover that a removal took away, and the record that a
// fixed script wrote or deleted.
func (m *Monitor) After(ctx context.Context, call Call) {
	if call.Server != m.server {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var missing *engine.NotFoundError
	switch {
	case call.Interface == FixedScript:
		// A script that reads changes no record.
		if call.Changes {
			m.recordChanged(ctx, call)
			m.releaseChanged(ctx, call)
			m.ingressChanged(ctx, call)
		}
	case call.Op == "ContainerCreate" && call.Err == nil:
		m.created[call.Created] = true
		m.labels[call.Created] = call.Labels
		m.images[call.Created] = call.Image
		m.know(call.Labels)
	case call.Op == "ContainerRemove" && (call.Err == nil || errors.As(call.Err, &missing)):
		// The answer 204 means that the container is gone, and 404
		// counts as removed (rule R2, step 3).
		if key, ok := keyOf(m.labels[call.Container]); ok {
			delete(m.leftovers[key], call.Container)
		}
	}
}

// CarriedOut keeps what a request of an earlier run did that the daemon
// carried out while this run was under way. A leftover that such a
// request removed does not exist any more, so the run has nothing to
// remove before it does something else for the service (invariant 2). A
// run that listed the leftover before may still send its requests for it,
// which clear nothing and are no other work for the service. Nothing else
// is kept: a container that such a request created or started is none
// that this run created.
func (m *Monitor) CarriedOut(_ context.Context, call Call) {
	if call.Server != m.server || call.Op != "ContainerRemove" {
		return
	}
	var missing *engine.NotFoundError
	if call.Err != nil && !errors.As(call.Err, &missing) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if key, ok := keyOf(m.labels[call.Container]); ok && m.leftovers[key][call.Container] {
		delete(m.leftovers[key], call.Container)
		m.removedLate[call.Container] = true
	}
}

// recordChanged reads the record of a service after a fixed script
// changed its file, and checks the change against invariants 5 and 7.
// The caller holds the lock.
func (m *Monitor) recordChanged(ctx context.Context, call Call) {
	// A record lies at projects/<project>/<environment>/services or
	// stateful/<service>.json.
	parts := strings.Split(call.Path, "/")
	if len(parts) != 5 || parts[0] != state.ProjectsDir || strings.HasSuffix(parts[4], ".hooks.json") {
		return
	}
	kind := state.KindService
	switch parts[3] {
	case "services":
	case "stateful":
		kind = state.KindStateful
	default:
		return
	}
	namespace, err := state.NewNamespace(parts[1], parts[2])
	if err != nil {
		return
	}
	key := serviceKey{parts[1], parts[2], strings.TrimSuffix(parts[4], ".json")}
	m.services[key] = true
	before, existed := m.records[key]
	var after record
	data, err := m.files.ReadFile(ctx, call.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		delete(m.records, key)
	case err != nil:
		m.violate(9, call, "the record %s cannot be read after its change: %v", call.Path, err)
		return
	default:
		read := observation{records: map[serviceKey]record{}}
		if err := read.readFile(namespace, kind, call.Path, parts[4], data); err != nil {
			m.violate(9, call, "%v", err)
			return
		}
		after = read.records[key]
		// What the ingress configuration states for the service is no
		// part of its record.
		after.routed, after.pointed = before.routed, before.pointed
		m.records[key] = after
	}

	// Invariant 5: the current container changes by this one write. A
	// successor is promoted at one point of the run, and it is the
	// container that the run created.
	if before.current() != after.current() {
		if m.promoted[key] {
			m.violate(5, call, "the current container of %s changes again after the run made a container current", key)
		}
		if after.current() != "" {
			m.promoted[key] = true
			if !m.created[after.current()] {
				m.violate(5, call, "the record of %s names the container %s, which the run did not create", key, after.current())
			}
		}
	}
	// Invariant 7: the authorised definition of a stateful service
	// changes only through an explicit update.
	if existed && before.stateful && after.stateful && before.hash != after.hash && !m.options.StatefulUpdate {
		m.violate(7, call, "the definition in the record of the stateful service %s changes without an explicit update", key)
	}
	// Invariant 7: an update is opened only by an explicit update, never by
	// a first creation, and an open update is closed only by an explicit
	// update and by "service start" (design, sections 3.3 and 5.4).
	switch {
	case after.stateful && after.updating && !before.updating && !m.options.StatefulUpdate:
		m.violate(7, call, "the record of the stateful service %s shows an open update that no explicit update has opened", key)
	case existed && before.stateful && after.stateful && before.updating && !after.updating && !m.options.StatefulUpdate && !m.options.ServiceStart:
		m.violate(7, call, "the open update of the stateful service %s is closed by a run that is neither an explicit update nor \"service start\"", key)
	}
	// Invariant 7: a service wanted stopped is started by nothing but
	// "service start", which alone writes running over stopped.
	if before.wanted == state.WantedStopped && after.wanted == state.WantedRunning && !m.options.ServiceStart {
		m.violate(7, call, "the record of %s changes from wanted stopped to wanted running", key)
	}
}

// releaseChanged reads a release record after a fixed script changed its
// file, and checks the change against the rules of the release records.
// The caller holds the lock.
func (m *Monitor) releaseChanged(ctx context.Context, call Call) {
	// A release record lies at
	// projects/<project>/<environment>/releases/<seq>-<release>.json.
	parts := strings.Split(call.Path, "/")
	if len(parts) != 5 || parts[0] != state.ProjectsDir || parts[3] != "releases" {
		return
	}
	namespace := strings.Join(parts[:3], "/")
	before, existed := m.releases[call.Path]
	data, err := m.files.ReadFile(ctx, call.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		m.releaseDeleted(ctx, call, parts[1], parts[2], before, existed)
		return
	case err != nil:
		m.violate(9, call, "the release record %s cannot be read after its change: %v", call.Path, err)
		return
	}
	seq, release, named := state.ParseReleaseFile(parts[4])
	decoded, err := state.DecodeRelease(call.Path, data)
	if err != nil || !named || seq != decoded.Seq || release != decoded.Release {
		m.violate(9, call, "the release record %s cannot be parsed after its change, or its name does not state its sequence number and its release", call.Path)
		delete(m.releases, call.Path)
		m.broken[call.Path] = true
		return
	}
	after := releaseRecord{namespace: namespace, seq: seq, release: release, status: decoded.Status, content: string(data)}
	switch {
	case existed && before.status != state.StatusPending && before.content != after.content:
		m.breach(ruleFinal, call, "the record %s had the status %s and was written with another content", call.Path, before.status)
	case !existed && !m.broken[call.Path] && seq <= m.highest[namespace]:
		m.breach(ruleNumber, call, "the new record %s has the sequence number %d, and %s has or had a record with the number %d", call.Path, seq, namespace, m.highest[namespace])
	}
	if after.status == state.StatusPending {
		for file, other := range m.releases {
			if file != call.Path && other.namespace == namespace && other.status == state.StatusPending {
				m.breach(rulePending, call, "the record %s is written as pending while %s is pending", call.Path, file)
			}
		}
	}
	delete(m.broken, call.Path)
	m.releases[call.Path] = after
	m.highest[namespace] = max(m.highest[namespace], seq)
}

// releaseDeleted checks the deletion of a release record. The caller
// holds the lock.
func (m *Monitor) releaseDeleted(ctx context.Context, call Call, project, environment string, before releaseRecord, existed bool) {
	if m.broken[call.Path] {
		delete(m.broken, call.Path)
		m.breach(ruleKept, call, "the record %s, which cannot be read, was deleted", call.Path)
		return
	}
	if !existed {
		return
	}
	delete(m.releases, call.Path)
	if before.status == state.StatusPending {
		m.breach(ruleKept, call, "the pending record %s was deleted", call.Path)
	}
	for key, r := range m.records {
		if key.project == project && key.environment == environment && !r.stateful && r.container == "" && r.release == before.release {
			m.breach(ruleKept, call, "the record %s was deleted while the record of %s, which has no container, names its release", call.Path, key)
		}
	}
	containers, err := m.eng.ContainerList(ctx, map[string]string{labelProject: project, labelEnvironment: environment})
	if err != nil {
		m.violate(9, call, "the containers cannot be listed after the deletion of %s: %v", call.Path, err)
		return
	}
	for _, c := range containers {
		if c.Labels[labelRelease] == before.release {
			m.breach(ruleKept, call, "the record %s was deleted while the label of the container %s names its release", call.Path, c.Name)
		}
	}
}

// Check examines what the run left on the server, after an interruption
// or at its end, and adds what it finds to the violations. It returns an
// error when the server cannot be observed.
func (m *Monitor) Check(ctx context.Context) error {
	o, err := observe(ctx, m.eng, m.files)
	if err != nil {
		return err
	}
	named, orphans, err := volumes(ctx, m.eng, o.containers)
	if err != nil {
		return err
	}
	version, err := m.files.ReadFile(ctx, state.VersionFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", state.VersionFile, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rest := Call{}
	// Invariant 9: no state file is half written.
	for _, problem := range o.unreadable {
		m.violate(9, rest, "%s", problem)
	}
	if err == nil {
		if _, err := state.DecodeVersion(state.VersionFile, version); err != nil {
			m.violate(9, rest, "%v", err)
		}
	}
	// At most one release record of a project and environment is pending.
	pending := map[string][]string{}
	for file, r := range o.releases {
		if r.status == state.StatusPending {
			pending[r.namespace] = append(pending[r.namespace], file)
		}
	}
	for namespace, records := range pending {
		if len(records) > 1 {
			slices.Sort(records)
			m.breach(rulePending, rest, "%s has %d pending records: %s", namespace, len(records), strings.Join(records, ", "))
		}
	}
	// Invariant 9: a kept log tail that the run added belongs to a service
	// of which the run knows a record or a container.
	for file, key := range o.tails {
		if !m.tails[file] && !m.services[key] {
			m.violate(9, rest, "the kept log tail %s names the service %s, of which the run knows no record and no container", file, key)
		}
	}
	// Invariant 8: a volume is deleted only by "volume remove", and an
	// anonymous volume belongs to its container: it goes with it.
	for _, name := range m.volumes {
		if !slices.Contains(named, name) && (!m.options.VolumeRemove || !slices.Contains(m.options.Confirmed, name)) {
			m.violate(8, rest, "the volume %s was deleted", name)
		}
	}
	for _, name := range orphans {
		if !m.orphans[name] {
			m.violate(8, rest, "the anonymous volume %s is left without its container", name)
		}
	}
	return nil
}
