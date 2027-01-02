package deploy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// Role is the role of a container of a project and environment
// (docs/spec/14-operations.md, OPR-014). The roles form a closed
// enumeration.
type Role string

// The roles of a container.
const (
	// RoleCurrent: the current container of a service, also the kept
	// container of a service that is stopped on purpose.
	RoleCurrent Role = "current"
	// RoleSuccessor: a container of a service that the operation which
	// holds the lock created and that is not current.
	RoleSuccessor Role = "successor"
	// RoleLeftover: a container of a service with a record that is
	// neither its current container nor a successor (design, section
	// 4.2).
	RoleLeftover Role = "leftover"
	// RoleTask: a task container.
	RoleTask Role = "task"
	// RoleUnaccounted: a container that is none of the above: it carries
	// no label of a service, or the label of a service without a record
	// that can be read.
	RoleUnaccounted Role = "unaccounted"
)

// Roles returns every role of a container.
func Roles() []Role {
	return []Role{RoleCurrent, RoleSuccessor, RoleLeftover, RoleTask, RoleUnaccounted}
}

// Held is one container of a project and environment with its role.
type Held struct {
	engine.ContainerSummary
	// Role is the role of the container.
	Role Role
}

// Surveyed is one service as a server holds it: its record and its
// containers.
type Surveyed struct {
	// Name is the name of the service.
	Name string
	// Stateful states that the record of the service is that of a
	// stateful service.
	Stateful bool
	// File is the path of the record, relative to the state directory, or
	// empty for a service without one.
	File string
	// Record is the record of an application service, and Definition the
	// record of a stateful service. Both are nil for a service without a
	// record, and for one whose record cannot be read.
	Record     *state.Service
	Definition *state.Stateful
	// Unreadable is the error of a record that exists and cannot be read,
	// or nil.
	Unreadable error
	// Containers holds every container that carries the label of the
	// service and is no task container, in the order of their creation.
	Containers []Held
}

// Recorded reports whether the service has a record that can be read.
func (s Surveyed) Recorded() bool {
	return s.Record != nil || s.Definition != nil
}

// Wanted returns the wanted state that the record of the service states,
// or the empty string for a service without a record that can be read.
func (s Surveyed) Wanted() string {
	switch {
	case s.Record != nil:
		return s.Record.Wanted
	case s.Definition != nil:
		return s.Definition.Wanted
	}
	return ""
}

// Replacing reports whether the record of the service carries the mark
// "being replaced, no current container" (design, section 4.2).
func (s Surveyed) Replacing() bool {
	switch {
	case s.Record != nil:
		return s.Record.Replacing
	case s.Definition != nil:
		return s.Definition.Replacing
	}
	return false
}

// Named returns the container that the record of the service names as
// its current container, or nil where it names none.
func (s Surveyed) Named() *state.Container {
	switch {
	case s.Record != nil:
		return s.Record.Container
	case s.Definition != nil:
		return s.Definition.Container
	}
	return nil
}

// Current returns the current container of the service: the container
// that its record names, when it exists (design, section 4.2).
func (s Surveyed) Current() (Held, bool) {
	for _, c := range s.Containers {
		if c.Role == RoleCurrent {
			return c, true
		}
	}
	return Held{}, false
}

// Leftovers returns the leftovers of the service.
func (s Surveyed) Leftovers() []Held {
	var leftovers []Held
	for _, c := range s.Containers {
		if c.Role == RoleLeftover {
			leftovers = append(leftovers, c)
		}
	}
	return leftovers
}

// ServiceState is the state of a service on a server
// (docs/spec/14-operations.md, OPR-003). The states form a closed
// enumeration, with the state of a service that could not be observed,
// which no observation returns.
type ServiceState string

const (
	// ServiceRunning is a service that is wanted running and whose
	// current container runs.
	ServiceRunning ServiceState = "running"
	// ServiceStopped is a service that is stopped on purpose.
	ServiceStopped ServiceState = "stopped"
	// ServiceDown is a service that is wanted running and whose current
	// container does not run.
	ServiceDown ServiceState = "down"
	// ServiceNoContainer is a service that is wanted running, is not being
	// replaced and has no current container.
	ServiceNoContainer ServiceState = "no container"
	// ServiceReplaced is a service that is being replaced.
	ServiceReplaced ServiceState = "being replaced"
	// ServiceInterrupted is a stateful service whose update did not
	// complete, while no operation holds the lock.
	ServiceInterrupted ServiceState = "update interrupted"
	// ServiceRecordMissing is a service whose record is missing or cannot
	// be read.
	ServiceRecordMissing ServiceState = "record missing"
	// ServiceNotDeployed is a service of which the server holds neither a
	// record nor a container.
	ServiceNotDeployed ServiceState = "not deployed"
)

// State returns the state of the service. free states that the lock of the
// project and environment was read and that no operation holds it.
func (s Surveyed) State(free bool) ServiceState {
	current, hasCurrent := s.Current()
	switch {
	case !s.Recorded() && (s.Unreadable != nil || len(s.Containers) > 0):
		return ServiceRecordMissing
	case !s.Recorded(), s.Wanted() == state.WantedRemoved:
		// A record of a removal that did not end is no record of a service
		// that is deployed; its containers are leftovers.
		return ServiceNotDeployed
	case s.Wanted() == state.WantedStopped:
		return ServiceStopped
	case !hasCurrent && s.Definition != nil && s.Definition.Updating && free:
		return ServiceInterrupted
	case s.Replacing():
		return ServiceReplaced
	case !hasCurrent:
		return ServiceNoContainer
	case current.State == engine.StateRunning || current.State == engine.StateRestarting:
		return ServiceRunning
	}
	return ServiceDown
}

// KeptTail is one kept log tail of a project and environment (design,
// section 3.3).
type KeptTail struct {
	// File is the path of the file, relative to the state directory.
	File string
	// Service is the service of the container, and Container the first
	// 12 characters of its identifier.
	Service   string
	Container string
	// Time is the time at which the tail was kept.
	Time time.Time
}

// Survey is what a server holds of a project and environment: the
// containers with its labels, each with its role, and the records of its
// services (design, section 4.1). It is the observation of the commands
// that show or remove what was deployed.
type Survey struct {
	// Services holds every service that has a record or a container with
	// its label, in the order of their names.
	Services []Surveyed
	// Tasks holds the task containers, and Unaccounted the containers
	// that carry the labels of the project and environment and neither
	// the label of a service nor that of a run, each in the order of
	// their creation.
	Tasks       []engine.ContainerSummary
	Unaccounted []engine.ContainerSummary
	// Tails holds the kept log tails, the newest first.
	Tails []KeptTail
}

// Service returns the service with the name, and false for a service of
// which the server holds neither a record nor a container.
func (s Survey) Service(name string) (Surveyed, bool) {
	for _, service := range s.Services {
		if service.Name == name {
			return service, true
		}
	}
	return Surveyed{}, false
}

// Survey observes what the server holds of a project and environment. It
// needs the engine, the reader and the clock of the server and nothing
// else, takes no lock and changes nothing. holder is the operation
// identifier of the holder of the lock of the project and environment, or
// empty while the lock is free: a container that this operation created
// and that is not current is its successor and no leftover.
//
// A record that cannot be parsed is returned with its error and is never
// left out (design, section 3.4). The error of Survey is that of the
// listing of the containers or of the reader: then nothing is known about
// the server.
func (s *Server) Survey(ctx context.Context, namespace state.Namespace, holder string) (Survey, error) {
	if s.Engine == nil || s.Reader == nil || s.Clock == nil {
		return Survey{}, &InputError{Field: "server", Problem: "the engine, the reader or the clock is missing"}
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	listed, err := s.Engine.ContainerList(requestCtx, map[string]string{
		LabelProject:     namespace.Project(),
		LabelEnvironment: namespace.Environment(),
	})
	cancel()
	if err != nil {
		return Survey{}, fmt.Errorf("list the containers of %s: %w", s.Name, err)
	}
	slices.SortStableFunc(listed, func(a, b engine.ContainerSummary) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.Name, b.Name))
	})
	byName := map[string]*Surveyed{}
	service := func(name string) *Surveyed {
		if found := byName[name]; found != nil {
			return found
		}
		byName[name] = &Surveyed{Name: name}
		return byName[name]
	}
	for _, kind := range []struct {
		directory string
		stateful  bool
	}{{namespace.ServicesDir(), false}, {namespace.StatefulDir(), true}} {
		names, err := s.Reader.ReadDir(ctx, kind.directory)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Survey{}, fmt.Errorf("list the records of the services of %s: %w", s.Name, err)
		}
		for _, file := range names {
			// A record has the name of its service. Another file is none:
			// the gate of the pre_update entries of a stateful service,
			// and the temporary file of a write.
			name, isRecord := strings.CutSuffix(file, ".json")
			if !isRecord || !state.ValidName(name) {
				continue
			}
			if err := s.readSurveyed(ctx, service(name), kind.directory+"/"+file, kind.stateful); err != nil {
				return Survey{}, err
			}
		}
	}
	var survey Survey
	for _, c := range listed {
		name, labelled := c.Labels[LabelService]
		switch _, task := c.Labels[LabelRun]; {
		case task:
			survey.Tasks = append(survey.Tasks, c)
		case !labelled || !state.ValidName(name):
			survey.Unaccounted = append(survey.Unaccounted, c)
		default:
			found := service(name)
			found.Containers = append(found.Containers, Held{ContainerSummary: c, Role: found.role(c, holder)})
		}
	}
	for _, found := range byName {
		survey.Services = append(survey.Services, *found)
	}
	slices.SortFunc(survey.Services, func(a, b Surveyed) int { return cmp.Compare(a.Name, b.Name) })

	tails, err := s.Reader.ReadDir(ctx, namespace.LogsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Survey{}, fmt.Errorf("list the kept log tails of %s: %w", s.Name, err)
	}
	for _, file := range tails {
		if at, name, container, ok := state.ParseLogFile(file); ok {
			survey.Tails = append(survey.Tails, KeptTail{File: namespace.LogsDir() + "/" + file, Service: name, Container: container, Time: at})
		}
	}
	slices.SortFunc(survey.Tails, func(a, b KeptTail) int {
		return cmp.Or(b.Time.Compare(a.Time), cmp.Compare(b.File, a.File))
	})
	return survey, nil
}

// SurveyService observes what the server holds of one service of a project
// and environment, as Survey does for all of them. It takes no lock and
// changes nothing. A service of which the server holds neither a record
// nor a container has the state "not deployed".
func (s *Server) SurveyService(ctx context.Context, target Target) (Surveyed, error) {
	if err := target.validate(); err != nil {
		return Surveyed{}, err
	}
	if s.Engine == nil || s.Reader == nil || s.Clock == nil {
		return Surveyed{}, &InputError{Field: "server", Problem: "the engine, the reader or the clock is missing"}
	}
	// The record is read before the containers. Where a deployment makes
	// another container current between the two reads, the container that
	// the record named still drains and is still in the list.
	found := Surveyed{Name: target.Name}
	application, err := target.Namespace.ServiceFile(target.Name)
	if err != nil {
		return Surveyed{}, err
	}
	stateful, err := target.Namespace.StatefulFile(target.Name)
	if err != nil {
		return Surveyed{}, err
	}
	if err := s.readSurveyed(ctx, &found, application, false); err != nil {
		return Surveyed{}, err
	}
	if err := s.readSurveyed(ctx, &found, stateful, true); err != nil {
		return Surveyed{}, err
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	listed, err := s.Engine.ContainerList(requestCtx, map[string]string{
		LabelProject:     target.Namespace.Project(),
		LabelEnvironment: target.Namespace.Environment(),
		LabelService:     target.Name,
	})
	if err != nil {
		return Surveyed{}, fmt.Errorf("list the containers of %s on %s: %w", target.Name, s.Name, err)
	}
	slices.SortStableFunc(listed, func(a, b engine.ContainerSummary) int {
		return cmp.Or(a.Created.Compare(b.Created), cmp.Compare(a.Name, b.Name))
	})
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; !task {
			found.Containers = append(found.Containers, Held{ContainerSummary: c, Role: found.role(c, "")})
		}
	}
	return found, nil
}

// readSurveyed reads the record of a service into found. A record that
// was deleted between the listing and its read is no record. A record of
// a stateful service replaces that of an application service of the same
// name: the kind of the service has changed (DAT-008).
func (s *Server) readSurveyed(ctx context.Context, found *Surveyed, file string, stateful bool) error {
	data, err := s.Reader.ReadFile(ctx, file)
	var large *script.TooLargeError
	var refused *script.RefusedError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.As(err, &large), errors.As(err, &refused) && refused.Reason == script.RefusedFile:
		*found = Surveyed{Name: found.Name, Stateful: stateful, File: file, Unreadable: err}
		return nil
	case err != nil:
		return fmt.Errorf("read the record %s of %s: %w", file, s.Name, err)
	}
	*found = Surveyed{Name: found.Name, Stateful: stateful, File: file}
	if stateful {
		record, err := state.DecodeStateful(file, data)
		switch {
		case err != nil:
			found.Unreadable = err
		case record.Service != found.Name:
			found.Unreadable = &state.UnreadableError{File: file, Kind: state.KindStateful, Reason: "the record names another service"}
		default:
			found.Definition = &record
		}
		return nil
	}
	record, err := state.DecodeService(file, data)
	switch {
	case err != nil:
		found.Unreadable = err
	case record.Service != found.Name:
		found.Unreadable = &state.UnreadableError{File: file, Kind: state.KindService, Reason: "the record names another service"}
	default:
		found.Record = &record
	}
	return nil
}

// role returns the role of a container that carries the label of the
// service.
func (s *Surveyed) role(c engine.ContainerSummary, holder string) Role {
	named := s.Named()
	switch {
	case !s.Recorded():
		return RoleUnaccounted
	case named != nil && named.ID == c.ID:
		return RoleCurrent
	case holder != "" && c.Labels[LabelOperation] == holder:
		return RoleSuccessor
	default:
		return RoleLeftover
	}
}
