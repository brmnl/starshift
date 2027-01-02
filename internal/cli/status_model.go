package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
	"github.com/brmnl/starshift/internal/lock"
	"github.com/brmnl/starshift/internal/output"
	"github.com/brmnl/starshift/internal/state"
)

// The document of the command status
// (docs/spec/14-operations.md, OPR-002, OPR-003, OPR-008). Every member
// is present in every document. A value that can be unobserved is an
// enumeration that includes unknown, or a string or a number that can be
// the word unknown; it is never a boolean.

// reachability states whether a server could be connected to and its
// Docker Engine asked. The values form a closed enumeration.
type reachability string

const (
	serverReachable   reachability = "reachable"
	serverUnreachable reachability = "unreachable"
)

func reachabilities() []reachability { return []reachability{serverReachable, serverUnreachable} }

// observedState is a state of a server that status reports in one word:
// of its lock, its freeze, its interrupted run, its hook entries, its
// ingress and of drift. The values of each member form a closed
// enumeration; together they are the values of this type.
type observedState string

const (
	lockIsFree         observedState = "free"
	lockIsHeld         observedState = "held"
	stateNone          observedState = "none"
	stateFrozen        observedState = "frozen"
	statePresent       observedState = "present"
	hooksUnknown       observedState = "outcome unknown"
	ingressAbsent      observedState = "not installed"
	ingressRunning     observedState = "running"
	ingressStopped     observedState = "not running"
	ingressInterrupted observedState = "activation interrupted"
	stateUnknown       observedState = output.Unknown
)

func observedStates() []observedState {
	return []observedState{
		lockIsFree, lockIsHeld, stateNone, stateFrozen, statePresent, hooksUnknown,
		ingressAbsent, ingressRunning, ingressStopped, ingressInterrupted, stateUnknown,
	}
}

// serviceState is the state of a service on a server (OPR-003). The
// states form a closed enumeration.
type serviceState string

const (
	serviceRunning       serviceState = "running"
	serviceStopped       serviceState = "stopped"
	serviceDown          serviceState = "down"
	serviceNoContainer   serviceState = "no container"
	serviceReplaced      serviceState = "being replaced"
	serviceInterrupted   serviceState = "update interrupted"
	serviceRecordMissing serviceState = "record missing"
	serviceNotDeployed   serviceState = "not deployed"
	serviceUnknown       serviceState = output.Unknown
)

func serviceStates() []serviceState {
	return []serviceState{
		serviceRunning, serviceStopped, serviceDown, serviceNoContainer, serviceReplaced,
		serviceInterrupted, serviceRecordMissing, serviceNotDeployed, serviceUnknown,
	}
}

// serviceKind is the kind of a service. The kinds form a closed
// enumeration.
type serviceKind string

const (
	kindApplication serviceKind = "application"
	kindStateful    serviceKind = "stateful"
)

func serviceKinds() []serviceKind { return []serviceKind{kindApplication, kindStateful} }

// healthState is the health state of a container
// (docs/spec/08-services.md, SVC-021), none for a service without a
// current container, and unknown. The states form a closed enumeration.
type healthState string

const (
	healthStarting  healthState = "starting"
	healthReady     healthState = "ready"
	healthRunning   healthState = "running"
	healthUnhealthy healthState = "unhealthy"
	healthExited    healthState = "exited"
	healthNone      healthState = "none"
	healthUnknown   healthState = output.Unknown
)

func healthStates() []healthState {
	return []healthState{healthStarting, healthReady, healthRunning, healthUnhealthy, healthExited, healthNone, healthUnknown}
}

// routeState is the state of the routes of a service. The states form a
// closed enumeration.
type routeState string

const (
	routeActive      routeState = "active"
	routeMaintenance routeState = "maintenance"
	routeUnavailable routeState = "unavailable"
	routeNone        routeState = "none"
	routeUnknown     routeState = output.Unknown
)

func routeStates() []routeState {
	return []routeState{routeActive, routeMaintenance, routeUnavailable, routeNone, routeUnknown}
}

// problemKind is the kind of a problem (OPR-004), and driftKind the kind
// of a drift entry (OPR-010). Each forms an open enumeration: kinds are
// added with the tiers of the specification.
type (
	problemKind string
	driftKind   string
)

const (
	problemDown           problemKind = "down"
	problemNoContainer    problemKind = "no container"
	problemReplaced       problemKind = "being replaced"
	problemInterrupted    problemKind = "update interrupted"
	problemRecordMissing  problemKind = "record missing"
	problemLeftover       problemKind = "leftover"
	problemUnhealthy      problemKind = "unhealthy"
	problemRunningStopped problemKind = "running while stopped"
	problemDrift          problemKind = "drift"
	problemInterruptedRun problemKind = "interrupted run"
	problemOutcomeUnknown problemKind = "outcome unknown"
	problemInheritedLabel problemKind = "inherited label"

	driftContainerMissing    driftKind = "container_missing"
	driftContainerNotRunning driftKind = "container_not_running"
	driftUnexpectedContainer driftKind = "unexpected_container"
)

// count is a number that status reports, or the word unknown for a
// number that could not be observed.
type count struct {
	known  bool
	number int
}

func countOf(number int) count { return count{known: true, number: number} }

// MarshalJSON writes the number, or the word unknown.
func (c count) MarshalJSON() ([]byte, error) {
	if !c.known {
		return json.Marshal(output.Unknown)
	}
	return json.Marshal(c.number)
}

// String returns the number, or the word unknown.
func (c count) String() string {
	if !c.known {
		return output.Unknown
	}
	return strconv.Itoa(c.number)
}

// statusDrift is the member drift of a service or a server (OPR-012).
type statusDrift struct {
	State   observedState `json:"state"`
	Entries []driftEntry  `json:"entries"`
}

// driftEntry is one drift entry.
type driftEntry struct {
	Kind     driftKind `json:"kind"`
	Object   string    `json:"object"`
	Expected string    `json:"expected"`
	Observed string    `json:"observed"`
	Next     string    `json:"next"`
}

// statusContainer is one container of a service.
type statusContainer struct {
	Name         string            `json:"name"`
	ID           string            `json:"id"`
	Role         deploy.Role       `json:"role"`
	Release      *string           `json:"release"`
	State        string            `json:"state"`
	Health       healthState       `json:"health"`
	StartedAt    *output.Timestamp `json:"started_at"`
	ExitCode     count             `json:"exit_code"`
	RestartCount count             `json:"restart_count"`
}

// statusRoute is the member route of a service.
type statusRoute struct {
	State routeState `json:"state"`
	Hosts []string   `json:"hosts"`
}

// statusService is one service on one server (OPR-003).
type statusService struct {
	Name         string            `json:"name"`
	Kind         serviceKind       `json:"kind"`
	Declared     bool              `json:"declared"`
	State        serviceState      `json:"state"`
	StoppedSince *string           `json:"stopped_since"`
	StoppedBy    *string           `json:"stopped_by"`
	Release      *string           `json:"release"`
	Version      *string           `json:"version"`
	Image        *string           `json:"image"`
	Containers   []statusContainer `json:"containers"`
	Leftovers    count             `json:"leftovers"`
	Health       healthState       `json:"health"`
	Route        statusRoute       `json:"route"`
	Change       *string           `json:"change"`
	Drift        statusDrift       `json:"drift"`
}

// The members of a server that are objects (OPR-002).
type (
	statusRelease struct {
		Current      *string `json:"current"`
		Newest       *string `json:"newest"`
		NewestStatus *string `json:"newest_status"`
	}
	statusLock struct {
		State     observedState `json:"state"`
		Operation *string       `json:"operation"`
		Command   *string       `json:"command"`
		Holder    *string       `json:"holder"`
		Since     *string       `json:"since"`
	}
	statusFreeze struct {
		State  observedState `json:"state"`
		Reason *string       `json:"reason"`
		Since  *string       `json:"since"`
	}
	statusInterrupted struct {
		State     observedState `json:"state"`
		Release   *string       `json:"release"`
		Operation *string       `json:"operation"`
		Command   *string       `json:"command"`
		StartedAt *string       `json:"started_at"`
	}
	statusHookEntry struct {
		Name    string  `json:"name"`
		Release *string `json:"release"`
		Service *string `json:"service"`
		Where   string  `json:"where"`
	}
	statusHooks struct {
		State   observedState     `json:"state"`
		Entries []statusHookEntry `json:"entries"`
	}
	statusIngress struct {
		State   observedState `json:"state"`
		Image   *string       `json:"image"`
		Version *string       `json:"version"`
	}
	statusTail struct {
		Service string           `json:"service"`
		Time    output.Timestamp `json:"time"`
		File    string           `json:"file"`
	}
)

// statusServer is one targeted server (OPR-002).
type statusServer struct {
	Name              string            `json:"name"`
	Reachability      reachability      `json:"reachability"`
	UnreachableReason *string           `json:"unreachable_reason"`
	ObservedAt        output.Timestamp  `json:"observed_at"`
	EngineVersion     string            `json:"engine_version"`
	Release           statusRelease     `json:"release"`
	Lock              statusLock        `json:"lock"`
	Freeze            statusFreeze      `json:"freeze"`
	InterruptedRun    statusInterrupted `json:"interrupted_run"`
	Hooks             statusHooks       `json:"hooks"`
	Ingress           statusIngress     `json:"ingress"`
	Drift             statusDrift       `json:"drift"`
	KeptLogTails      []statusTail      `json:"kept_log_tails"`
	Services          []statusService   `json:"services"`
}

// statusGroup is one release with the servers that run it (OPR-006).
type statusGroup struct {
	Release string   `json:"release"`
	Servers []string `json:"servers"`
}

// statusReleases is the summary of releases across the targeted servers.
type statusReleases struct {
	State  state.EnvironmentState `json:"state"`
	Groups []statusGroup          `json:"groups"`
}

// statusProblem is one problem (OPR-004).
type statusProblem struct {
	Server   string      `json:"server"`
	Service  *string     `json:"service"`
	Kind     problemKind `json:"kind"`
	Observed string      `json:"observed"`
	Next     string      `json:"next"`
}

// statusDocument is the JSON document of the command status.
type statusDocument struct {
	output.Document
	Releases statusReleases  `json:"releases"`
	Servers  []statusServer  `json:"servers"`
	Problems []statusProblem `json:"problems"`
}

// serverSight is what status observed of one targeted server.
type serverSight struct {
	*watched
	// at is the time on the operator machine at which the observation of
	// the server ended.
	at time.Time
	// reachable states that the server was connected to and its engine
	// answered; reason states why not otherwise.
	reachable bool
	reason    string
	info      engine.Info
	// The sources of a reachable server. The error of each is nil when it
	// was read.
	project, serverWide lock.Status
	lockErr             error
	history             deploy.History
	derived             state.ServerReleases
	historyErr          error
	survey              deploy.Survey
	surveyErr           error
	// inspected holds the inspection of each container of the survey that
	// answered, by its identifier.
	inspected map[string]engine.Container
	// labelled holds the containers that inherited reserved labels from
	// their image.
	labelled    []deploy.Inherited
	labelledErr error
	open        []openEntry
	gatesErr    error
	ingress     []engine.ContainerSummary
	ingressOK   bool
	// others holds every container of the server, for the list of the
	// containers that are not managed (OPR-014), where it was asked for.
	others []engine.ContainerSummary
	// cut states that the end of the work ended the observation.
	cut bool
}

// lockFree reports whether the lock of the project and environment was
// read and no operation holds it.
func (s *serverSight) lockFree() bool { return s.lockErr == nil && !s.project.Held }

// statusView derives what status reports from what it observed.
type statusView struct {
	project     string
	environment string
	inventory   *inventory.Inventory
	shown       shownServices
	// unobserved collects the errors of the values that could not be
	// observed on a reachable server (OPR-005).
	unobserved []*exit.StructuredError
	// returnable names, as "server/service", each stateful service whose
	// update did not complete and whose record holds a previous
	// definition, to which the service can return.
	returnable []string
	// document is the effective configuration, and labelled holds the
	// problems of inherited labels of each server.
	document *config.Node
	labelled map[string][]inheritedProblem
}

// text returns a pointer to the text, for a member that is a string or
// null.
func text(value string) *string { return &value }

// unknownText is the word unknown as a member that is a string or null.
func unknownText() *string { return text(output.Unknown) }

// placed returns the enabled services that the configuration places on a
// server, in the order of the configuration.
func (v *statusView) placed(server string) []inventory.Service {
	var services []inventory.Service
	for _, service := range v.inventory.Services {
		if service.Enabled && slices.Contains(service.Servers, server) {
			services = append(services, service)
		}
	}
	return services
}

// declared returns the service of the configuration with the name.
func (v *statusView) declared(name string) (inventory.Service, bool) {
	for _, service := range v.inventory.Services {
		if service.Name == name {
			return service, true
		}
	}
	return inventory.Service{}, false
}

// unknownService returns the entry of a service of which nothing was
// observed: every value is unknown.
func unknownService(service inventory.Service) statusService {
	kind := kindApplication
	var change *string
	if service.Stateful {
		kind, change = kindStateful, unknownText()
	}
	return statusService{
		Name: service.Name, Kind: kind, Declared: true, State: serviceUnknown,
		Release: unknownText(), Version: unknownText(), Image: unknownText(),
		Containers: []statusContainer{}, Health: healthUnknown,
		Route: statusRoute{State: routeUnknown, Hosts: []string{}}, Change: change,
		Drift: statusDrift{State: stateUnknown, Entries: []driftEntry{}},
	}
}

// unknownServer returns the entry of a server of which only the name and
// the reachability are known.
func (v *statusView) unknownServer(s *serverSight) statusServer {
	entry := statusServer{
		Name: s.server.Name, Reachability: serverReachable, ObservedAt: output.TimestampOf(s.at), EngineVersion: output.Unknown,
		Release:        statusRelease{Current: unknownText(), Newest: unknownText(), NewestStatus: unknownText()},
		Lock:           statusLock{State: stateUnknown},
		Freeze:         statusFreeze{State: stateUnknown},
		InterruptedRun: statusInterrupted{State: stateUnknown},
		Hooks:          statusHooks{State: stateUnknown, Entries: []statusHookEntry{}},
		Ingress:        statusIngress{State: stateUnknown, Image: unknownText(), Version: unknownText()},
		Drift:          statusDrift{State: stateUnknown, Entries: []driftEntry{}},
		KeptLogTails:   []statusTail{},
		Services:       []statusService{},
	}
	for _, service := range v.placed(s.server.Name) {
		if v.shown.holds(service.Name) {
			entry.Services = append(entry.Services, unknownService(service))
		}
	}
	return entry
}

// server returns the entry of a targeted server.
func (v *statusView) server(s *serverSight) statusServer {
	entry := v.unknownServer(s)
	if !s.reachable {
		entry.Reachability, entry.UnreachableReason = serverUnreachable, text(s.reason)
		return entry
	}
	name := s.server.Name
	entry.EngineVersion = s.info.Version
	if entry.EngineVersion == "" {
		entry.EngineVersion = output.Unknown
	}
	if s.lockErr != nil {
		v.miss(unobserved(name, "the locks", s.lockErr))
	} else {
		entry.Lock, entry.Freeze = lockOf(s.project), freezeOf(s.project, s.serverWide)
	}
	if s.historyErr != nil {
		v.miss(unobserved(name, "the release records", s.historyErr))
	} else {
		entry.Release = v.release(s)
	}
	if s.historyErr == nil && s.lockErr == nil {
		entry.InterruptedRun = interruptedOf(s)
	}
	switch {
	case s.gatesErr != nil:
		v.miss(unobserved(name, "the record of the hook entries", s.gatesErr))
	case s.lockErr == nil:
		entry.Hooks = hooksOf(s)
	}
	entry.Ingress = v.ingress(s)
	if s.surveyErr != nil {
		v.miss(unobserved(name, "the containers and the records of the services", s.surveyErr))
		return entry
	}
	if s.labelledErr != nil {
		v.miss(unobserved(name, "the labels of the images of its containers", s.labelledErr))
	}
	if v.labelled == nil {
		v.labelled = map[string][]inheritedProblem{}
	}
	v.labelled[name] = v.inherited(s)
	entry.Drift = statusDrift{State: stateNone, Entries: []driftEntry{}}
	entry.Services = []statusService{}
	for _, tail := range s.survey.Tails {
		if v.shown.holds(tail.Service) {
			entry.KeptLogTails = append(entry.KeptLogTails, statusTail{Service: tail.Service, Time: output.TimestampOf(tail.Time), File: state.Dir + "/" + tail.File})
		}
	}
	listed := map[string]bool{}
	for _, service := range v.placed(name) {
		listed[service.Name] = true
		if v.shown.holds(service.Name) {
			entry.Services = append(entry.Services, v.service(s, service.Name))
		}
	}
	// A service that the server holds and that the configuration does not
	// place there is shown after the others, in the order of the names.
	for _, held := range s.survey.Services {
		_, known := v.declared(held.Name)
		switch {
		case listed[held.Name]:
		case held.File == "" && !known:
			// Containers with the label of a service that has no record
			// and that the configuration does not declare belong to no
			// service: each is an unexpected container (OPR-010).
			for _, c := range held.Containers {
				entry.Drift.Entries = append(entry.Drift.Entries, unexpected(c.ContainerSummary))
			}
		case v.shown.holds(held.Name):
			entry.Services = append(entry.Services, v.service(s, held.Name))
		}
	}
	for _, c := range s.survey.Unaccounted {
		entry.Drift.Entries = append(entry.Drift.Entries, unexpected(c))
	}
	if len(entry.Drift.Entries) > 0 {
		entry.Drift.State = statePresent
	}
	return entry
}

// miss notes a value that could not be observed.
func (v *statusView) miss(err *exit.StructuredError) {
	v.unobserved = append(v.unobserved, err)
}

// unexpected returns the drift entry of a container that belongs to no
// service with a record.
func unexpected(c engine.ContainerSummary) driftEntry {
	return driftEntry{
		Kind:     driftUnexpectedContainer,
		Object:   objectOf(c.Name, c.ID),
		Expected: "no container with the labels of the project and environment besides those of its services and tasks",
		Observed: "a container in the state " + string(c.State) + " that no record names",
		Next:     "remove the container with a standard Docker command, docker rm, where it is not needed",
	}
}

// objectOf names a container by its name and its identifier.
func objectOf(name, id string) string {
	return lock.Shown(name) + " (" + shortID(id) + ")"
}

// shortID returns the first 12 characters of an identifier.
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// lockOf returns the lock of the project and environment as status
// reports it.
func lockOf(status lock.Status) statusLock {
	if !status.Held {
		return statusLock{State: lockIsFree}
	}
	entry := statusLock{State: lockIsHeld}
	if holder := status.Holder; holder != nil {
		entry.Operation, entry.Command, entry.Holder = output.Optional(holder.Operation), output.Optional(holder.Kind), output.Optional(holder.Operator)
		if !holder.Started.IsZero() {
			entry.Since = text(holder.Started.UTC().Format(time.RFC3339))
		}
	}
	return entry
}

// freezeOf returns whether a freeze applies to the project and
// environment on the server: its own freeze, or that of the whole server.
func freezeOf(project, serverWide lock.Status) statusFreeze {
	freeze := project.Freeze
	if freeze == nil {
		freeze = serverWide.Freeze
	}
	if freeze == nil {
		return statusFreeze{State: stateNone}
	}
	return statusFreeze{State: stateFrozen, Reason: output.Optional(freeze.Reason), Since: output.Optional(freeze.Time)}
}

// newestUnreadable returns the file of a release record that cannot be
// read and that is newer than every record that can, or the empty string.
func newestUnreadable(history deploy.History) string {
	var newest uint64
	if len(history.Records) > 0 {
		newest = history.Records[0].Seq
	}
	for _, file := range history.Uncounted {
		if file.Reason != deploy.UncountedName && file.Seq > newest {
			return file.File
		}
	}
	return ""
}

// release returns the releases of a server whose records were read. A
// record that cannot be read and is newer than the newest succeeded
// record makes the current release unknown, and it is named (OPR-005).
func (v *statusView) release(s *serverSight) statusRelease {
	var entry statusRelease
	switch {
	case s.derived.CurrentUnknown:
		entry.Current = unknownText()
		// The record that hides the current release is the newest one
		// that cannot be read: it lies above the newest succeeded record.
		file := ""
		for _, uncounted := range s.history.Uncounted {
			if file == "" && uncounted.Reason != deploy.UncountedName {
				file = uncounted.File
			}
		}
		v.miss(&exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.StatusUnobserved,
			Message:  fmt.Sprintf("the current release of the server %s is not known", s.server.Name),
			Scope:    exit.Scope{Server: s.server.Name},
			Cause:    fmt.Sprintf("the release record %s cannot be read and is newer than the newest succeeded record that can; an older release is not taken in its place", state.Dir+"/"+file),
			Observed: "the current release is shown as unknown, and the services are shown as they were observed; no server was changed",
			Next: []exit.Action{
				{Action: "deploy again, which writes a new record", Command: "starshift deploy"},
				{Action: "list the records of the server", Command: "starshift releases --servers " + s.server.Name},
			},
		})
	case s.derived.Current != "":
		entry.Current = text(s.derived.Current)
	}
	switch {
	case newestUnreadable(s.history) != "":
		entry.Newest, entry.NewestStatus = unknownText(), unknownText()
	case len(s.history.Records) > 0:
		entry.Newest, entry.NewestStatus = text(s.history.Records[0].Release), text(s.history.Records[0].Status)
	}
	return entry
}

// interruptedOf returns the interrupted run of a server: a pending
// release record while no operation holds the lock.
func interruptedOf(s *serverSight) statusInterrupted {
	if s.project.Held || len(s.history.Records) == 0 || s.history.Records[0].Status != state.StatusPending {
		return statusInterrupted{State: stateNone}
	}
	record := s.history.Records[0]
	return statusInterrupted{
		State: statePresent, Release: text(record.Release), Operation: output.Optional(record.Operation),
		Command: output.Optional(record.Kind), StartedAt: text(record.Created.UTC().Format(time.RFC3339)),
	}
}

// hooksOf returns the hook entries with an unknown outcome. An entry of
// the operation that holds the lock is none.
func hooksOf(s *serverSight) statusHooks {
	hooks := statusHooks{State: stateNone, Entries: []statusHookEntry{}}
	if s.project.Held {
		return hooks
	}
	for _, entry := range s.open {
		hooks.State = hooksUnknown
		where, name := entry.where, entry.name
		if where == "" {
			where = output.Unknown
		}
		if name == "" {
			name = output.Unknown
		}
		hooks.Entries = append(hooks.Entries, statusHookEntry{Name: lock.Shown(name), Release: output.Optional(entry.release), Service: output.Optional(entry.service), Where: lock.Shown(where)})
	}
	return hooks
}

// ingress returns the state of the ingress of a server. This version
// reads only whether a server holds an ingress container: the state of an
// ingress that exists is that of docs/spec/06-ingress.md, ING-040, which
// the ingress commands read.
func (v *statusView) ingress(s *serverSight) statusIngress {
	switch {
	case !s.ingressOK:
		return statusIngress{State: stateUnknown, Image: unknownText(), Version: unknownText()}
	case len(s.ingress) == 0:
		return statusIngress{State: ingressAbsent}
	}
	v.miss(&exit.StructuredError{
		Class:    exit.Partial,
		Code:     exit.StatusUnobserved,
		Message:  fmt.Sprintf("the state of the ingress of the server %s was not read", s.server.Name),
		Scope:    exit.Scope{Server: s.server.Name},
		Cause:    "the server holds an ingress container, and this version of starshift does not read the ingress configuration and its activation",
		Observed: "the state of the ingress and of the routes is shown as unknown; no server was changed",
		Next:     []exit.Action{{Action: "use a later version of starshift, whose ingress commands read the ingress"}},
	})
	return statusIngress{State: stateUnknown, Image: text(digestOf(s.ingress[0].Image)), Version: unknownText()}
}

// digestOf returns the digest of a reference that names one, and the
// reference otherwise.
func digestOf(reference string) string {
	if _, digest, found := strings.Cut(reference, "@"); found {
		return digest
	}
	return reference
}

// healthOf returns the health state of a container that was inspected.
func healthOf(c engine.Container) healthState {
	switch {
	case c.State != engine.StateRunning:
		return healthExited
	case c.Health == engine.HealthHealthy:
		return healthReady
	case c.Health == engine.HealthUnhealthy:
		return healthUnhealthy
	case c.Health == engine.HealthStarting:
		return healthStarting
	default:
		return healthRunning
	}
}

// container returns one container of a service as status reports it.
func (s *serverSight) container(held deploy.Held) statusContainer {
	entry := statusContainer{
		Name: lock.Shown(held.Name), ID: held.ID, Role: held.Role, Release: output.Optional(held.Labels[deploy.LabelRelease]),
		State: string(held.State), Health: healthUnknown,
	}
	if inspected, found := s.inspected[held.ID]; found {
		entry.State, entry.Health = string(inspected.State), healthOf(inspected)
		entry.StartedAt = output.OptionalTimestamp(inspected.StartedAt)
		entry.ExitCode, entry.RestartCount = countOf(inspected.ExitCode), countOf(inspected.RestartCount)
	}
	return entry
}

// routed reports whether a stored list of routes holds a route.
func routed(routes json.RawMessage) bool {
	trimmed := bytes.TrimSpace(routes)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("[]"))
}

// routes reports whether a record of the server states routes for the
// service: the newest release record that holds it, or the authorised
// definition of a stateful service.
func (s *serverSight) routes(held deploy.Surveyed) bool {
	if held.Definition != nil {
		return routed(held.Definition.Current.Routes)
	}
	for _, record := range s.history.Records {
		if service, found := record.Services[held.Name]; found {
			return routed(service.Routes)
		}
	}
	return false
}

// version returns the version of a release from the records of the
// server: null where no record of the release is left, and unknown where
// the records were not read.
func (s *serverSight) version(release string) *string {
	if s.historyErr != nil {
		return unknownText()
	}
	for _, record := range s.history.Records {
		if record.Release == release {
			return output.Optional(record.Version)
		}
	}
	return nil
}

// service returns the entry of a service on a reachable server whose
// containers and records were read.
func (v *statusView) service(s *serverSight, name string) statusService {
	configured, declared := v.declared(name)
	held, _ := s.survey.Service(name)
	entry := statusService{
		Name: name, Kind: kindApplication, Declared: declared, Containers: []statusContainer{}, Health: healthNone,
		Route: statusRoute{State: routeNone, Hosts: []string{}},
		Drift: statusDrift{State: stateNone, Entries: []driftEntry{}},
	}
	if held.Stateful || (held.File == "" && configured.Stateful) {
		entry.Kind = kindStateful
	}
	leftovers := 0
	for _, c := range held.Containers {
		entry.Containers = append(entry.Containers, s.container(c))
		if c.Role == deploy.RoleLeftover {
			leftovers++
		}
	}
	entry.Leftovers = countOf(leftovers)
	current, hasCurrent := held.Current()
	named := held.Named()
	switch {
	case !held.Recorded() && (held.Unreadable != nil || len(held.Containers) > 0):
		entry.State = serviceRecordMissing
	case !held.Recorded(), held.Wanted() == state.WantedRemoved:
		// A record of a removal that did not end is no record of a
		// service that is deployed; its containers are leftovers.
		entry.State = serviceNotDeployed
	case held.Wanted() == state.WantedStopped:
		entry.State = serviceStopped
		if held.Record != nil {
			entry.StoppedSince, entry.StoppedBy = text(held.Record.Time.UTC().Format(time.RFC3339)), output.Optional(held.Record.Operation)
		}
	case !hasCurrent && held.Definition != nil && held.Definition.Updating && s.lockFree():
		entry.State = serviceInterrupted
		if held.Definition.Previous != nil {
			v.returnable = append(v.returnable, s.server.Name+"/"+name)
		}
	case held.Replacing():
		entry.State = serviceReplaced
	case !hasCurrent:
		entry.State = serviceNoContainer
		if named != nil {
			missing := driftEntry{
				Kind: driftContainerMissing, Object: objectOf(named.Name, named.ID), Expected: "the container that the record of the service names",
				Observed: "no such container", Next: "starshift service start " + name,
			}
			if _, found := s.inheritedCurrent(name); found {
				missing.Observed, missing.Next = "a container with a label that it inherited from its image", seeInherited
			}
			entry.Drift.Entries = append(entry.Drift.Entries, missing)
		}
	case current.State == engine.StateRunning || current.State == engine.StateRestarting:
		entry.State = serviceRunning
	default:
		entry.State = serviceDown
		entry.Drift.Entries = append(entry.Drift.Entries, driftEntry{
			Kind: driftContainerNotRunning, Object: objectOf(current.Name, current.ID), Expected: string(engine.StateRunning),
			Observed: string(current.State), Next: "starshift service start " + name,
		})
	}
	if len(entry.Drift.Entries) > 0 {
		entry.Drift.State = statePresent
	}
	switch {
	case hasCurrent:
		entry.Health = healthUnknown
		if inspected, found := s.inspected[current.ID]; found {
			entry.Health = healthOf(inspected)
		}
		entry.Image = text(digestOf(current.Image))
		if release := current.Labels[deploy.LabelRelease]; release != "" && entry.Kind == kindApplication {
			entry.Release, entry.Version = text(release), s.version(release)
		}
	case held.Record != nil && held.Record.Release != "":
		entry.Release, entry.Version = text(held.Record.Release), s.version(held.Record.Release)
	}
	if held.Definition != nil {
		entry.Image = text(digestOf(held.Definition.Current.Image))
	}
	if entry.Kind == kindStateful && declared && held.Definition == nil {
		// A stateful service without an authorised definition has nothing
		// that the configuration could differ from.
		entry.Change = text("none")
	}
	if entry.Kind == kindStateful && declared && held.Definition != nil {
		// The definition of a stateful service in the configuration is
		// compared with its authorised definition by the part that
		// updates stateful services, which this version does not hold.
		entry.Change = unknownText()
		v.miss(&exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.StatusUnobserved,
			Message:  fmt.Sprintf("whether the stateful service %s on %s has a pending change was not established", name, s.server.Name),
			Scope:    exit.Scope{Server: s.server.Name, Service: name},
			Cause:    "this version of starshift does not compare the definition of a stateful service with its authorised definition",
			Observed: "the member change of the service is shown as unknown; no server was changed",
			Next:     []exit.Action{{Action: "use a later version of starshift"}},
		})
	}
	if s.routes(held) {
		entry.Route.State = routeUnknown
		v.miss(&exit.StructuredError{
			Class:    exit.Partial,
			Code:     exit.StatusUnobserved,
			Message:  fmt.Sprintf("the state of the routes of %s on %s was not read", name, s.server.Name),
			Scope:    exit.Scope{Server: s.server.Name, Service: name},
			Cause:    "a record of the server states routes for the service, and this version of starshift does not read the ingress configuration",
			Observed: "the state of the routes is shown as unknown; no server was changed",
			Next:     []exit.Action{{Action: "use a later version of starshift, whose ingress commands read the ingress"}},
		})
	}
	return entry
}

// problems returns the problems of the servers (OPR-004), in the order of
// the servers and of their services.
func (v *statusView) problems(servers []statusServer) []statusProblem {
	problems := []statusProblem{}
	for _, server := range servers {
		add := func(service string, kind problemKind, observed, next string) {
			problems = append(problems, statusProblem{Server: server.Name, Service: output.Optional(service), Kind: kind, Observed: observed, Next: next})
		}
		again := "run the interrupted command again, or starshift recover"
		free := server.Lock.State != lockIsHeld
		for _, service := range server.Services {
			name := service.Name
			switch service.State {
			case serviceDown:
				add(name, problemDown, "the current container does not run", "starshift logs --services "+name+"; starshift service start "+name)
			case serviceNoContainer:
				next := "starshift service start " + name
				if slices.ContainsFunc(v.labelled[server.Name], func(p inheritedProblem) bool { return p.current && p.service == name }) {
					next = seeInherited
				}
				add(name, problemNoContainer, "the service has no current container", next)
			case serviceReplaced:
				if free {
					add(name, problemReplaced, "the service is being replaced and no operation holds the lock", "run the interrupted command again, starshift rollback or starshift recover")
				}
			case serviceInterrupted:
				next := "starshift service update " + name + ", which continues the update"
				if slices.Contains(v.returnable, server.Name+"/"+name) {
					next += ", and starshift service update " + name + " --previous, which returns to the previous definition"
				}
				add(name, problemInterrupted, "an update of the service did not complete", next)
			case serviceRecordMissing:
				add(name, problemRecordMissing, "containers of the service exist and its record is missing or cannot be read",
					"deploy again and confirm the interruption, which writes the record new: starshift deploy")
			default:
			}
			if service.Leftovers.known && service.Leftovers.number > 0 {
				add(name, problemLeftover, counted(service.Leftovers.number, "leftover"), again+"; the next command that handles the service removes them")
			}
			if service.Health == healthUnhealthy {
				add(name, problemUnhealthy, "the health check of the current container reports unhealthy", "starshift logs --services "+name)
			}
			if service.State == serviceStopped {
				for _, c := range service.Containers {
					if c.Role == deploy.RoleCurrent && (c.State == string(engine.StateRunning) || c.State == string(engine.StateRestarting)) {
						add(name, problemRunningStopped, "the kept container of the service that is stopped on purpose runs", "starshift service stop "+name)
					}
				}
			}
			for _, entry := range service.Drift.Entries {
				add(name, problemDrift, string(entry.Kind)+": "+entry.Object+": expected "+entry.Expected+", observed "+entry.Observed, entry.Next)
			}
		}
		for _, label := range v.labelled[server.Name] {
			add(label.service, problemInheritedLabel, label.observed, label.next)
		}
		for _, entry := range server.Drift.Entries {
			add("", problemDrift, string(entry.Kind)+": "+entry.Object+": "+entry.Observed, entry.Next)
		}
		if run := server.InterruptedRun; run.State == statePresent {
			command := "the command"
			if run.Command != nil {
				command = "starshift " + *run.Command
			}
			add("", problemInterruptedRun, "a pending record of the release "+*run.Release+" and no operation that holds the lock", "run "+command+" again, or starshift recover")
		}
		for _, entry := range server.Hooks.Entries {
			subject := ""
			switch {
			case entry.Release != nil:
				subject = " of the release " + *entry.Release
			case entry.Service != nil:
				subject = " of the stateful service " + *entry.Service
			}
			where := entry.Where
			if where == state.WhereOperator {
				where = "the operator machine"
			}
			add("", problemOutcomeUnknown, "the hook entry "+entry.Name+subject+", which ran on "+where+", has no recorded outcome",
				"starshift recover --hooks completed, or starshift recover --hooks rerun")
		}
	}
	return problems
}

// releasesOf returns the summary of releases across the servers
// (OPR-006): the state of the environment from the current release of
// each server, and each release with the servers that run it.
func releasesOf(sights []*serverSight) statusReleases {
	summary := statusReleases{Groups: []statusGroup{}}
	var derived []state.ServerReleases
	unread := 0
	for _, s := range sights {
		if !s.reachable || s.historyErr != nil {
			unread++
			continue
		}
		derived = append(derived, s.derived)
		if s.derived.CurrentUnknown || s.derived.Current == "" {
			continue
		}
		at := slices.IndexFunc(summary.Groups, func(g statusGroup) bool { return g.Release == s.derived.Current })
		if at < 0 {
			summary.Groups = append(summary.Groups, statusGroup{Release: s.derived.Current})
			at = len(summary.Groups) - 1
		}
		summary.Groups[at].Servers = append(summary.Groups[at].Servers, s.server.Name)
	}
	summary.State = state.DeriveEnvironment(derived, unread)
	return summary
}
