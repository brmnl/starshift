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
//     to wanted running.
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
// Not checked yet. Invariants 4 and 10, and the invariants of
// docs/design/ingress.md, section 11, need the site record of the live
// ingress generation and come with milestone M6: their checks go into
// Before, After and Check, and the rule for the current container into
// record.current. Invariant 6 comes with the gate of hook entries in
// milestone M9. The invariants of docs/design/locking.md, section 10,
// belong to the tests of the locks.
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
	// run began and that it has not removed yet.
	leftovers map[serviceKey]map[string]bool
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
	services   map[serviceKey]bool
	tails      map[string]bool
	violations []Violation
}

var _ Observer = (*Monitor)(nil)

// NewMonitor observes a server before a run begins and returns the
// monitor of that run. The engine is the engine of the server itself, not
// the wrapper of an injector: an observation is no step of the run.
func NewMonitor(ctx context.Context, server string, eng engine.Engine, files Files, options Options) (*Monitor, error) {
	o, err := observe(ctx, eng, files)
	if err != nil {
		return nil, err
	}
	m := &Monitor{
		server:    server,
		eng:       eng,
		files:     files,
		options:   options,
		labels:    map[string]map[string]string{},
		images:    map[string]string{},
		created:   map[string]bool{},
		leftovers: map[serviceKey]map[string]bool{},
		records:   o.records,
		promoted:  map[serviceKey]bool{},
		orphans:   map[string]bool{},
		services:  map[serviceKey]bool{},
		tails:     map[string]bool{},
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

// Before checks a request to the engine at the moment at which the run
// sends it.
func (m *Monitor) Before(_ context.Context, call Call) {
	if call.Server != m.server || call.Interface != EngineRequest {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch call.Op {
	case "ContainerCreate":
		if key, ok := keyOf(call.Labels); ok {
			m.clearedFirst(call, key)
			m.notStopped(call, key)
		}
	case "ContainerStart":
		// Invariant 2: a run starts only its own container (rules R1 and
		// R3).
		if !m.created[call.Container] {
			m.violate(2, call, "the run starts the container %s, which it did not create", call.Container)
		}
		m.container(call)
	case "ContainerKill", "ContainerUpdate", "ContainerRemove", "ContainerUpload", "NetworkConnect", "NetworkDisconnect":
		m.container(call)
	case "VolumeRemove":
		// Invariant 8: the volume removal request appears only in
		// "volume remove" (design, section 9.4).
		if !m.options.VolumeRemove {
			m.violate(8, call, "the run deletes the volume %s", call.Volume)
		}
	}
}

// container checks a changing request that names a container. The caller
// holds the lock.
func (m *Monitor) container(call Call) {
	labels, known := m.labels[call.Container]
	key, ok := keyOf(labels)
	if !known || !ok {
		return
	}
	if !m.leftovers[key][call.Container] {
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
		m.recordChanged(ctx, call)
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
	// Invariant 7: a service wanted stopped is started by nothing but
	// "service start", which alone writes running over stopped.
	if before.wanted == state.WantedStopped && after.wanted == state.WantedRunning && !m.options.ServiceStart {
		m.violate(7, call, "the record of %s changes from wanted stopped to wanted running", key)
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
	// Invariant 9: a kept log tail that the run added belongs to a service
	// of which the run knows a record or a container.
	for file, key := range o.tails {
		if !m.tails[file] && !m.services[key] {
			m.violate(9, rest, "the kept log tail %s names the service %s, of which the run knows no record and no container", file, key)
		}
	}
	// Invariant 8: a volume is deleted only by "volume remove", and an
	// anonymous volume belongs to its container: it goes with it.
	if !m.options.VolumeRemove {
		for _, name := range m.volumes {
			if !slices.Contains(named, name) {
				m.violate(8, rest, "the volume %s was deleted", name)
			}
		}
	}
	for _, name := range orphans {
		if !m.orphans[name] {
			m.violate(8, rest, "the anonymous volume %s is left without its container", name)
		}
	}
	return nil
}
