package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	rendered "github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/script"
	"github.com/brmnl/starshift/internal/state"
)

// The procedure of a stateful service in a deployment, a rollback and a
// recovery (docs/design/design.md, section 5.4;
// docs/spec/09-stateful-services-and-storage.md, DAT-007 and DAT-008).
//
// Such a command creates the container of a stateful service where it is
// missing and otherwise leaves the service as it is, whatever the
// configuration says now: the authorised definition is the record of the
// service, and only an explicit update changes it (design, invariant 7).
// The update of section 5.5 belongs to "service update" and to "deploy
// --update-stateful" and is not built: nothing in this file changes the
// definition of a record that exists, and a service whose record shows an
// open update is left untouched.

// The actions of the procedure of a stateful service, beside ActionCreate
// and ActionStop.
const (
	// ActionNone means that the service is left as it is.
	ActionNone Action = "none"
	// ActionCreateFromRecord means that the container of the service is
	// created again from the authorised definition of its record, never
	// from the configuration.
	ActionCreateFromRecord Action = "create_from_record"
)

// StatefulState is what a stateful service was found as on its server.
// The values follow the states of docs/spec/14-operations.md, OPR-003.
type StatefulState string

// The states of a stateful service.
const (
	// StatefulNotDeployed: the server has neither a record nor a container
	// of the service.
	StatefulNotDeployed StatefulState = "not_deployed"
	// StatefulNoContainer: the service is wanted running, has a record
	// without an open update and has no current container: a first
	// creation that failed before, or a container that was lost.
	StatefulNoContainer StatefulState = "no_container"
	// StatefulRunning: the service is wanted running, and its current
	// container runs.
	StatefulRunning StatefulState = "running"
	// StatefulDown: the service is wanted running, and its current
	// container exists and does not run. It is reported and not started.
	StatefulDown StatefulState = "down"
	// StatefulStopped: the service is stopped on purpose.
	StatefulStopped StatefulState = "stopped"
	// StatefulUpdateInterrupted: the record shows an open update, which
	// only "service update" and "service start" continue.
	StatefulUpdateInterrupted StatefulState = "update_interrupted"
	// StatefulRecordMissing: containers of the service exist, and its
	// record is missing or cannot be read. No command creates, replaces or
	// removes the container.
	StatefulRecordMissing StatefulState = "record_missing"
	// StatefulRemoval: the record states that the service is removed,
	// which only an interrupted removal leaves. OPR-003 names no such
	// state.
	StatefulRemoval StatefulState = "removal_interrupted"
)

// The differences between the configuration and the record of a stateful
// service, as a comparison names them.
const (
	// DiffersDefinition: the rendered definition differs from the
	// recorded one in something other than the image.
	DiffersDefinition = "definition"
	// DiffersImage: the digest of the image differs from the recorded
	// one.
	DiffersImage = "image"
)

// stepVolume is the step that creates a managed volume, as an error names
// it.
const stepVolume = "create_volume"

// phasePrepare is the phase in which the stateful services of a server
// are handled, as an error and a record name it.
const phasePrepare = "prepare"

// StatefulService is the wanted state of one stateful service on its
// server, as the configuration states it. A procedure uses it for a first
// creation and for the comparison with the record; every container is
// created from the record. With RecordOnly the record alone counts, as in a
// rollback.
type StatefulService struct {
	Target
	// Container is the complete definition of the container of the
	// service on the server. It names no release.
	Container rendered.Container
	// RecordOnly states that the service is handled from its record alone,
	// and that Container is empty: what the configuration states is not
	// compared, and a service without a record is left as it is, because a
	// rollback never makes a first creation
	// (docs/spec/09-stateful-services-and-storage.md, DAT-007).
	RecordOnly bool
	// Platform is the platform of the image on the server, for example
	// linux/amd64.
	Platform string
	// Files and Routes are the provisioned files and the routes of the
	// service as its record holds them, each a JSON value. Empty means an
	// empty list.
	Files  json.RawMessage
	Routes json.RawMessage
	// Operator is the identity that the operator machine declares. The
	// record names it for a definition that the run records.
	Operator string
	// Secrets returns the values of the secrets that the definition of
	// the container names, which is that of the record where the service
	// has one (docs/spec/12-secrets.md, SCT-026). Nil leaves every secret
	// unresolved: that serves a comparison, and no container is created
	// from a definition with an unresolved secret.
	Secrets rendered.Secrets
	// Declared returns what an image declares on the server, by its
	// reference with the digest: the readiness check of a service without
	// a command check follows from it (docs/spec/08-services.md, SVC-015).
	// Nil stands for images that declare no health check.
	Declared func(reference string) rendered.Image
}

// VolumeUse states what a creation does with one volume of a definition.
type VolumeUse struct {
	// Name is the name of the volume on the server.
	Name string
	// External is true for a volume that starshift does not manage.
	External bool
	// Exists states that the volume exists and is reused. A managed
	// volume that does not exist is created new and empty.
	Exists bool
}

// StatefulComparison is what a stateful service on a server is, compared
// with the configuration: what DeployStateful would do for it.
type StatefulComparison struct {
	// Action is ActionCreate for a first creation from the configuration,
	// ActionCreateFromRecord, ActionStop for a recorded stop that is
	// completed, and ActionNone otherwise.
	Action Action
	// State is what the service was found as.
	State StatefulState
	// Left states that the service has an open update and is left as it
	// is: the services that need it are held back (design, section 7.2,
	// rule 6).
	Left bool
	// Differs names the differences between the configuration and the
	// record, which are not applied: DiffersDefinition and DiffersImage.
	Differs []string
	// Volumes holds, for a creation, the volumes of the definition that
	// the container is created from.
	Volumes []VolumeUse
	// Unseen holds, for a creation, the sources of bind mounts of which
	// the account on the server cannot see whether they exist or where
	// they lead.
	Unseen []Unseen
	// Uncompared holds, for a creation, the sources of other containers
	// that the check of exclusive use compared as they are written.
	Uncompared []Uncompared
	// Targets holds, for a creation, the paths in the container at which
	// the definition mounts a volume or a path of the server, whether the
	// definition is that of the configuration or of the record. A file
	// system in memory keeps no data and is not among them (DAT-030).
	Targets []string
	// Networks holds, for a creation, the networks of the definition that
	// the container is created from, also where that is the record.
	Networks []string
	// Leftovers is the number of leftovers of the service that the
	// procedure removes first.
	Leftovers int
	// Image is the reference of the image, with its digest, that the
	// container of the service runs or is created from: that of the
	// record, and for a first creation that of the configuration. It is
	// empty where the record is missing beside a container or cannot be
	// read.
	Image string
	// Secrets names, for a creation, the secrets that the definition of
	// the container names.
	Secrets []string
	// Current is the current container of the service, or nil.
	Current *state.Container
}

// Settled reports whether a run would change nothing for the service.
func (c StatefulComparison) Settled() bool {
	return c.Action == ActionNone && c.Leftovers == 0
}

// StatefulOutcome is what DeployStateful did for a stateful service. It
// is filled as far as the procedure came, also when the procedure returns
// an error.
type StatefulOutcome struct {
	Outcome
	// State is what the service was found as, before anything changed.
	State StatefulState
	// Left states that the service has an open update and was left as it
	// is.
	Left bool
	// Differs names the differences between the configuration and the
	// record, which were not applied.
	Differs []string
	// Volumes holds, for a creation, the volumes of the definition as
	// they were found: a managed volume that did not exist was created.
	Volumes []VolumeUse
}

// validate checks the wanted state of a stateful service for the server.
func (s StatefulService) validate(server *Server) error {
	if err := s.Target.validate(); err != nil {
		return err
	}
	c := s.Container
	field := "stateful service " + s.Name
	if s.RecordOnly {
		return nil
	}
	switch {
	case !c.Stateful:
		return &InputError{Field: field, Problem: "the definition is that of an application service"}
	case c.Service != s.Name || c.Project != s.Namespace.Project() || c.Environment != s.Namespace.Environment():
		return &InputError{Field: field, Problem: "the definition belongs to another service, project or environment"}
	case c.Server != server.Name:
		return &InputError{Field: field, Problem: "the definition is that of another server"}
	case c.Release != "" || c.Version != "":
		return &InputError{Field: field, Problem: "the definition names a release, and a stateful service belongs to none"}
	}
	if digest, named := rendered.Digest(c.Image); !named || digest != c.Definition.ImageDigest {
		return &InputError{Field: field, Problem: "the image reference does not name the digest of the definition"}
	}
	for _, raw := range []json.RawMessage{s.Files, s.Routes} {
		if len(raw) > 0 && !json.Valid(raw) {
			return &InputError{Field: field, Problem: "a value for the record is no JSON value"}
		}
	}
	return DefinitionWith(c, nil).complete(field)
}

// authorised returns the definition of the configuration as a record
// holds it.
func (s StatefulService) authorised(operation string, at time.Time) (state.Definition, error) {
	encoded, err := s.Container.Definition.Encode()
	if err != nil {
		return state.Definition{}, &InputError{Field: "stateful service " + s.Name, Problem: err.Error()}
	}
	or := func(value json.RawMessage) json.RawMessage {
		if len(value) == 0 {
			return json.RawMessage("[]")
		}
		return value
	}
	return state.Definition{
		Image:          s.Container.Image,
		Platform:       s.Platform,
		DefinitionHash: s.Container.Hash,
		Definition:     encoded,
		Files:          or(s.Files),
		Routes:         or(s.Routes),
		Operation:      operation,
		Operator:       s.Operator,
		Time:           at,
	}, nil
}

// statefulName returns the name of the container of a stateful service:
// project, environment and service, the same for every creation (design,
// rule R3, step 1).
func statefulName(target Target) string {
	return strings.Join([]string{target.Namespace.Project(), target.Namespace.Environment(), target.Name}, "-")
}

// statefulObservation is what a procedure observes of a stateful service:
// its record and its containers.
type statefulObservation struct {
	// file is the path of the record of the service.
	file string
	// record is the record, or nil when the service has none or when it
	// cannot be read.
	record *state.Stateful
	// unreadable is the error of a record that cannot be read, or nil.
	unreadable error
	// application is the file of the record of an application service of
	// the same name, where the service has no record of a stateful service
	// and has that one: its kind has changed. It is empty otherwise.
	application string
	// current is the container that the record names, when it exists.
	current *engine.ContainerSummary
	// others are the containers of the service that are not its current
	// container. A task container is none.
	others []engine.ContainerSummary
}

// HoldsStateful reports whether the server holds a stateful service
// already: a record of it, or a container without a readable record. An
// operation that does not update such a service creates nothing from the
// image of the configuration, so a reference that cannot be resolved does
// not end the operation (docs/spec/03-build-and-images.md, IMG-029).
// image is the reference of the image that the record holds, with its
// digest, or empty without a readable record. It changes nothing and
// needs no lock.
func (s *Server) HoldsStateful(ctx context.Context, target Target) (image string, holds bool, err error) {
	if err := target.validate(); err != nil {
		return "", false, err
	}
	r := &run{server: s, target: target}
	obs, err := r.observeStateful(ctx)
	if err != nil {
		return "", false, err
	}
	if obs.record != nil {
		return obs.record.Current.Image, true, nil
	}
	return "", obs.current != nil, nil
}

// FirstCreation reports whether a deployment would create a stateful
// service on the server for the first time, from the configuration: the
// server holds neither a record nor a container of it. It changes nothing
// and needs no lock.
func (s *Server) FirstCreation(ctx context.Context, target Target) (bool, error) {
	if err := target.validate(); err != nil {
		return false, err
	}
	r := &run{server: s, target: target}
	obs, err := r.observeStateful(ctx)
	if err != nil {
		return false, err
	}
	decision, err := obs.decide(target, s.Name)
	return err == nil && obs.application == "" && decision.action == ActionCreate, err
}

// Instance is what a server holds of a stateful service.
type Instance struct {
	// Containers holds the names of the containers of the service, in
	// whatever state they are. A task container is none.
	Containers []string
	// Record states that the server holds a record of the service, also
	// one that cannot be read or that states an unfinished removal.
	Record bool
}

// Found reports whether the server holds a container or a record of the
// service.
func (i Instance) Found() bool { return i.Record || len(i.Containers) > 0 }

// InstanceOf returns what the server holds of a stateful service
// (docs/spec/09-stateful-services-and-storage.md, DAT-044). It changes
// nothing. The answer stays true only while the caller holds the lock of
// the server. An error means that the server could not be searched.
func (s *Server) InstanceOf(ctx context.Context, target Target) (Instance, error) {
	if err := target.validate(); err != nil {
		return Instance{}, err
	}
	r := &run{server: s, target: target}
	obs, err := r.observeStateful(ctx)
	if err != nil {
		return Instance{}, err
	}
	found := Instance{Record: obs.record != nil || obs.unreadable != nil}
	if obs.current != nil {
		found.Containers = append(found.Containers, obs.current.Name)
	}
	for _, other := range obs.others {
		found.Containers = append(found.Containers, other.Name)
	}
	slices.Sort(found.Containers)
	return found, nil
}

// observeStateful lists the containers of the service and reads its
// record. It changes nothing.
func (r *run) observeStateful(ctx context.Context) (*statefulObservation, error) {
	file, err := r.target.Namespace.StatefulFile(r.target.Name)
	if err != nil {
		return nil, &InputError{Field: "service", Problem: err.Error()}
	}
	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return nil, r.unknown(stepObserve, err)
	default:
		return nil, r.notObserved(exit.Refused, err)
	}
	obs := &statefulObservation{file: file}
	data, err := r.server.Reader.ReadFile(ctx, file)
	var large *script.TooLargeError
	switch {
	case err == nil:
		record, err := state.DecodeStateful(file, data)
		var unsupported *state.UnsupportedFormatError
		switch {
		case errors.As(err, &unsupported):
			// A record of a later format refuses every changing command.
			return nil, err
		case err != nil:
			obs.unreadable = err
		case record.Service != r.target.Name:
			obs.unreadable = &state.UnreadableError{File: file, Kind: state.KindStateful, Reason: "the record names another service"}
		default:
			obs.record = &record
		}
	case errors.Is(err, fs.ErrNotExist):
		// A service without a record of a stateful service may exist on
		// the server as an application service (DAT-008).
		application, err := r.target.Namespace.ServiceFile(r.target.Name)
		if err != nil {
			return nil, &InputError{Field: "service", Problem: err.Error()}
		}
		_, err = r.server.Reader.ReadFile(ctx, application)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err == nil, errors.As(err, &large):
			obs.application = application
		default:
			return nil, r.unknown(stepObserve, err)
		}
	case errors.As(err, &large):
		// A record above the size that is read was written by nothing of
		// this version.
		obs.unreadable = &state.UnreadableError{File: file, Kind: state.KindStateful, Reason: "the record is larger than a record that is read"}
	default:
		return nil, r.unknown(stepObserve, err)
	}
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; task {
			continue
		}
		if obs.record != nil && obs.record.Container != nil && obs.record.Container.ID == c.ID {
			obs.current = &c
			continue
		}
		obs.others = append(obs.others, c)
	}
	if obs.current != nil {
		r.out.Current = obs.record.Container
	}
	return obs, nil
}

// statefulDecision is what the procedure does for a stateful service that
// it has observed.
type statefulDecision struct {
	action Action
	state  StatefulState
	// left states that the service has an open update.
	left bool
	// clears states that the procedure removes the leftovers of the
	// service. A service that no command may change keeps every
	// container.
	clears bool
}

// decide returns what a deployment, a rollback and a recovery do for a
// stateful service (design, section 5.4; DAT-007 and DAT-008). The error
// is that of a record which cannot be read while no container of the
// service exists: the command would have to create one and may not
// (DAT-004).
func (obs *statefulObservation) decide(target Target, server string) (statefulDecision, error) {
	record := obs.record
	switch {
	case obs.unreadable != nil && len(obs.others) == 0:
		return statefulDecision{}, fmt.Errorf("the record of %s on %s: %w", target.Name, server, obs.unreadable)
	case record == nil && len(obs.others) > 0:
		return statefulDecision{action: ActionNone, state: StatefulRecordMissing}, nil
	case record == nil:
		return statefulDecision{action: ActionCreate, state: StatefulNotDeployed}, nil
	case record.Updating:
		// An update was interrupted or has failed, whether or not the
		// record holds a previous definition. The service is left as it
		// is, with every container that the update left.
		return statefulDecision{action: ActionNone, state: StatefulUpdateInterrupted, left: true}, nil
	case record.Wanted == state.WantedRemoved:
		return statefulDecision{action: ActionNone, state: StatefulRemoval}, nil
	case record.Wanted == state.WantedStopped:
		// Nothing is created for a service that is stopped on purpose. A
		// kept container that runs was left by an interrupted stop, which
		// is completed (DAT-008).
		if obs.current != nil && runs(obs.current.State) {
			return statefulDecision{action: ActionStop, state: StatefulStopped, clears: true}, nil
		}
		return statefulDecision{action: ActionNone, state: StatefulStopped, clears: true}, nil
	case obs.current == nil:
		return statefulDecision{action: ActionCreateFromRecord, state: StatefulNoContainer, clears: true}, nil
	case obs.current.State != engine.StateRunning:
		// A container that does not run is reported and not started.
		return statefulDecision{action: ActionNone, state: StatefulDown, clears: true}, nil
	default:
		return statefulDecision{action: ActionNone, state: StatefulRunning, clears: true}, nil
	}
}

// decideFor returns the decision for a service as the caller wants it: one
// that is handled from its record alone has no first creation.
func (obs *statefulObservation) decideFor(service StatefulService, server string) (statefulDecision, error) {
	decision, err := obs.decide(service.Target, server)
	if service.RecordOnly && decision.action == ActionCreate {
		decision.action = ActionNone
	}
	return decision, err
}

// differences names what differs between the configuration and the
// authorised definition of a record, and nothing for a service that is
// handled from its record alone. A hash of an earlier scheme is not
// compared as it is: the hash of the recorded definition in the scheme of
// this version stands in (docs/spec/04-deployment-and-releases.md,
// REL-002).
func differences(service StatefulService, current state.Definition) []string {
	if service.RecordOnly {
		return nil
	}
	var differs []string
	wanted := service.Container.Definition
	if !sameImage(current.Image, service.Container.Image) {
		differs = append(differs, DiffersImage)
	}
	held, err := rendered.Decode(current.Definition)
	if err != nil {
		// Nothing is known about the recorded definition beyond its hash.
		if current.DefinitionHash != service.Container.Hash && !slices.Contains(differs, DiffersImage) {
			differs = append(differs, DiffersDefinition)
		}
		return differs
	}
	// The digest of the image is a part of the definition. With the wanted
	// digest in its place, the recorded definition differs only where
	// something else does.
	held.ImageDigest = wanted.ImageDigest
	if held.Hash() != wanted.Hash() {
		differs = append(differs, DiffersDefinition)
	}
	slices.Sort(differs)
	return differs
}

// recorded returns what a container is created from, for a definition of
// the record of the service. The container follows from the record alone
// (DAT-004). Two things are not recorded and come from the caller: the
// values of the secrets that the definition names, and what the image of
// the recorded digest declares, from which the readiness check follows.
func (r *run) recorded(file string, current state.Definition, service StatefulService) (Definition, error) {
	unusable := func(reason string) error {
		return fmt.Errorf("the record of %s on %s: %w", r.target.Name, r.server.Name,
			&state.UnreadableError{File: file, Kind: state.KindStateful, Reason: reason})
	}
	held, err := rendered.Decode(current.Definition)
	if err != nil {
		return Definition{}, unusable("its authorised definition cannot be read")
	}
	if digest, named := rendered.Digest(current.Image); !named || digest != held.ImageDigest {
		return Definition{}, unusable("its image does not name the digest of its authorised definition")
	}
	c := rendered.Container{
		Project:     r.target.Namespace.Project(),
		Environment: r.target.Namespace.Environment(),
		Service:     r.target.Name,
		Server:      r.server.Name,
		Stateful:    true,
		Image:       current.Image,
		Mode:        state.ModeStopFirst,
		Definition:  held,
		Hash:        current.DefinitionHash,
	}
	image := rendered.Image{Reference: current.Image}
	if service.Declared != nil {
		image = service.Declared(current.Image)
	}
	c.Readiness, c.HealthCheck = held.Check(image)
	definition := DefinitionWith(c, service.Secrets)
	if err := definition.complete("record"); err != nil {
		return Definition{}, unusable("its authorised definition is not complete")
	}
	return definition, nil
}

// begun starts a run for a stateful service after the checks of what the
// caller gave.
func (s *Server) begun(service StatefulService) (*run, error) {
	r, err := s.begin(service.Target, "")
	if err != nil {
		return nil, err
	}
	if err := service.validate(s); err != nil {
		return nil, err
	}
	return r, nil
}

// CompareStateful observes a stateful service and returns what
// DeployStateful would do for it. It changes nothing. A command computes
// its plan from it, under the lock, and makes with it the checks of the
// preflight phase for a service that will be created (DAT-027, DAT-028).
//
// The error is an *exit.StructuredError of the class refused for a check
// that refuses the creation: a volume that is missing, a name that an
// object without the labels of the project and environment holds, another
// container that writes to storage of the service, and a service that
// exists on the server as an application service (DAT-008). It is the
// error of a record that cannot be read while the service has no
// container, and an *UnknownError when the server could not be observed.
func (s *Server) CompareStateful(ctx context.Context, service StatefulService) (StatefulComparison, error) {
	r, err := s.begun(service)
	if err != nil {
		return StatefulComparison{}, err
	}
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	obs, err := r.observeStateful(ctx)
	if err != nil {
		return StatefulComparison{}, err
	}
	if obs.application != "" && !service.RecordOnly {
		return StatefulComparison{}, r.kindChanged(obs.application, exit.Refused)
	}
	decision, err := obs.decideFor(service, s.Name)
	if err != nil {
		return StatefulComparison{}, err
	}
	c := StatefulComparison{Action: decision.action, State: decision.state, Left: decision.left, Current: r.out.Current}
	if decision.clears {
		c.Leftovers = len(obs.others)
	}
	if obs.record != nil {
		c.Differs, c.Image = differences(service, obs.record.Current), obs.record.Current.Image
	}
	if decision.action != ActionCreate && decision.action != ActionCreateFromRecord {
		return c, nil
	}
	refused := func(err error) error {
		var failed *failure
		if errors.As(err, &failed) {
			return r.refusal(failed)
		}
		var reported *exit.StructuredError
		if errors.As(err, &reported) {
			// Nothing was attempted: the check refuses before any change.
			refusal := *reported
			refusal.Class, refusal.Observed = exit.Refused, "nothing was changed"
			return &refusal
		}
		return err
	}
	// A comparison needs no value of a secret: every one that the
	// definition names is named as unresolved.
	service.Secrets = nil
	definition, _, err := r.source(obs, service)
	if err != nil {
		return c, refused(err)
	}
	c.Image, c.Secrets = definition.Image, definition.Unresolved
	for _, mount := range definition.Mounts {
		if mount.Source != "" && (mount.Type == engine.MountVolume || mount.Type == engine.MountBind) {
			c.Targets = append(c.Targets, mount.Target)
		}
	}
	for _, attachment := range definition.Networks {
		c.Networks = append(c.Networks, attachment.Network)
	}
	if err := r.nameFree(ctx); err != nil {
		return c, refused(err)
	}
	c.Volumes, _, err = r.volumesOf(ctx, definition, decision.action == ActionCreate)
	if err != nil {
		return c, refused(err)
	}
	if c.Unseen, err = r.sourcesOf(ctx, definition.Mounts); err != nil {
		return c, refused(err)
	}
	// The leftovers of the service do not count: the procedure removes
	// them before it makes the check.
	leftovers := make([]string, 0, len(obs.others))
	for _, leftover := range obs.others {
		leftovers = append(leftovers, leftover.ID)
	}
	if c.Uncompared, err = r.exclusive(ctx, &observation{}, definition, leftovers...); err != nil {
		return c, refused(err)
	}
	return c, nil
}

// source returns the definition that the container of a creation is
// created from: the authorised definition of the record, and for a first
// creation the definition of the configuration, which becomes that of the
// record and is returned as first.
func (r *run) source(obs *statefulObservation, service StatefulService) (definition Definition, first *state.Definition, err error) {
	if obs.record != nil {
		definition, err = r.recorded(obs.file, obs.record.Current, service)
		return definition, nil, err
	}
	current, err := service.authorised(r.server.Operation, r.server.now())
	if err != nil {
		return Definition{}, nil, err
	}
	if err := r.fits(current); err != nil {
		return Definition{}, nil, err
	}
	definition, err = r.recorded(obs.file, current, service)
	return definition, &current, err
}

// fits checks that the record of a first creation can be read again in
// every form that the procedure gives it: a file of the state directory
// is read up to script.MaxFile bytes. The largest form names the
// container.
func (r *run) fits(current state.Definition) error {
	largest := state.Stateful{
		Format:    state.Format,
		Service:   r.target.Name,
		Wanted:    state.WantedRunning,
		Current:   current,
		Container: &state.Container{ID: strings.Repeat("0", 64), Name: statefulName(r.target)},
	}
	content, err := largest.Encode()
	if err != nil {
		return &InputError{Field: "record", Problem: err.Error()}
	}
	if len(content) <= script.MaxFile {
		return nil
	}
	return &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.StateRecordTooLarge,
		Message:  "the record of the stateful service " + r.target.Name + " would be larger than a record that can be read again",
		Scope:    r.scope(),
		Cause:    fmt.Sprintf("the record can take %d bytes, and a file of the state directory is read up to %d bytes", len(content), script.MaxFile),
		Observed: "the record was not written, and no container was created",
		Next: []exit.Action{
			{Action: "reduce the definition of the service, then deploy again", Command: "starshift deploy"},
		},
	}
}

// kindChanged returns the error of a service that is declared as stateful
// and exists on the server as an application service: the existing
// containers of the service must be removed first (DAT-008).
func (r *run) kindChanged(file string, class exit.Class) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    class,
		Code:     exit.ServiceKindChanged,
		Message:  "the service " + r.target.Name + " exists on " + r.server.Name + " as an application service and is declared as a stateful service now",
		Scope:    r.scope(),
		Cause:    fmt.Sprintf("the server holds the record %q of an application service of that name", file),
		Observed: "nothing was changed for the service",
		Next: []exit.Action{
			{Action: "remove the existing containers of the service first, then deploy again", Command: "starshift remove --services " + r.target.Name},
		},
	}
}

// nameFree checks that no object without the labels of the service holds
// the name of its container (DAT-027). A container with the labels is a
// leftover, which the procedure clears.
func (r *run) nameFree(ctx context.Context) error {
	listed, err := r.list(ctx, nil)
	switch {
	case err == nil:
	case lostServer(err):
		return r.unknown(stepObserve, err)
	default:
		return r.notObserved(exit.Failed, err)
	}
	name := statefulName(r.target)
	for _, c := range listed {
		if c.Name != name {
			continue
		}
		own := true
		for label, value := range r.target.selection() {
			own = own && c.Labels[label] == value
		}
		if _, task := c.Labels[LabelRun]; own && !task {
			continue
		}
		return &failure{
			kind: failedCollision,
			text: fmt.Sprintf("the container %q exists and %s; it is never used, changed or removed", name, r.owner(c.Labels)),
			note: "no container was created",
		}
	}
	return nil
}

// owner states whose labels an object carries that holds a needed name,
// beside the project and environment whose labels it would need (DAT-027).
func (r *run) owner(labels map[string]string) string {
	needed := fmt.Sprintf("the project %q and the environment %q", r.target.Namespace.Project(), r.target.Namespace.Environment())
	project, environment := labels[LabelProject], labels[LabelEnvironment]
	if project == "" && environment == "" {
		return "carries no labels of starshift, where it would need those of " + needed
	}
	return fmt.Sprintf("carries the labels of the project %q and the environment %q, not those of the service in %s", project, environment, needed)
}

// volumesOf checks the volumes of a definition before a container is
// created from it (design, section 5.4, step 2; DAT-022, DAT-023 and
// DAT-027). An external volume must exist. A managed volume that exists
// must carry the labels of the project and environment; one that is
// missing is created by a first creation and fails every other one,
// because a record names only volumes that existed. It returns what the
// creation does with each volume, and the managed volumes to create.
//
// The sources of the bind mounts are checked apart, by sourcesOf.
func (r *run) volumesOf(ctx context.Context, definition Definition, first bool) (uses []VolumeUse, missing []string, err error) {
	var volumes []Mount
	for _, mount := range definition.Mounts {
		if mount.Type == engine.MountVolume && mount.Source != "" {
			volumes = append(volumes, mount)
		}
	}
	if len(volumes) == 0 {
		return nil, nil, nil
	}
	requestCtx, cancel := r.deadline(ctx)
	listed, err := r.server.Engine.VolumeList(requestCtx, nil)
	cancel()
	switch {
	case err == nil:
	case lostServer(err):
		return nil, nil, r.unknown(stepObserve, err)
	default:
		return nil, nil, r.notObserved(exit.Failed, err)
	}
	found := map[string]engine.Volume{}
	for _, volume := range listed {
		found[volume.Name] = volume
	}
	seen := map[string]bool{}
	for _, mount := range volumes {
		if seen[mount.Source] {
			continue
		}
		seen[mount.Source] = true
		volume, exists := found[mount.Source]
		use := VolumeUse{Name: mount.Source, External: mount.External, Exists: exists}
		switch {
		case !exists && mount.External:
			return nil, nil, &failure{
				kind: failedVolume,
				text: fmt.Sprintf("the external volume %q does not exist on %s", mount.Source, r.server.Name),
				note: "no container was created",
			}
		case !exists && !first:
			return nil, nil, &failure{
				kind: failedVolume,
				text: fmt.Sprintf("the volume %q, which the record of the service names, does not exist on %s", mount.Source, r.server.Name),
				note: "no container and no volume was created",
			}
		case !exists:
			missing = append(missing, mount.Source)
		case !mount.External && !r.owns(volume.Labels):
			return nil, nil, r.foreign(volume)
		}
		uses = append(uses, use)
	}
	return uses, missing, nil
}

// owns reports whether labels are those of the project and environment of
// the run.
func (r *run) owns(labels map[string]string) bool {
	return labels[LabelProject] == r.target.Namespace.Project() && labels[LabelEnvironment] == r.target.Namespace.Environment()
}

// foreign returns the failure of a volume that has the name of a managed
// volume and not the labels of the project and environment (DAT-027).
func (r *run) foreign(volume engine.Volume) *failure {
	text := fmt.Sprintf("the volume %q exists and %s; it is never used, changed or removed", volume.Name, r.owner(volume.Labels))
	if volume.Labels[LabelProject] == "" && volume.Labels[LabelEnvironment] == "" {
		text += "; a volume that was created outside starshift can be declared with external: true"
	}
	return &failure{kind: failedCollision, text: text, note: "no container was created"}
}

// provide creates the managed volumes that a first creation found
// missing, each with the labels of the project and environment. Under the
// name of a volume that was created meanwhile the engine returns that
// volume with its own labels (F-667), so the labels of the answer are
// checked.
func (r *run) provide(ctx context.Context, missing []string) error {
	for _, name := range missing {
		if err := r.allowed(ctx, stepVolume); err != nil {
			return err
		}
		requestCtx, cancel := r.deadline(ctx)
		volume, err := r.server.Engine.VolumeCreate(requestCtx, engine.VolumeSpec{Name: name, Labels: map[string]string{
			LabelProject:     r.target.Namespace.Project(),
			LabelEnvironment: r.target.Namespace.Environment(),
			LabelOperation:   r.server.Operation,
			LabelHash:        volumeHash(name),
			LabelCreated:     r.server.now().UTC().Format(time.RFC3339),
		}})
		cancel()
		switch {
		case err == nil:
		case lostServer(err):
			return r.unknown(stepVolume, err)
		default:
			return &failure{kind: failedCreate, text: fmt.Sprintf("the volume %q could not be created: %v", name, err), note: "no container was created"}
		}
		if !r.owns(volume.Labels) {
			return r.foreign(volume)
		}
	}
	return nil
}

// refusal returns the error of a check that refuses the creation of a
// stateful service in the preflight phase, before anything changed.
func (r *run) refusal(f *failure) *exit.StructuredError {
	refused := r.statefulFailed(f, exit.Refused)
	refused.Observed = "nothing was changed"
	return refused
}

// statefulFailed returns the error of a stateful service whose creation
// has failed or was refused. After a failed creation the message names the
// two commands that create the container, and states that the volumes may
// hold partly initialised data (DAT-007).
func (r *run) statefulFailed(f *failure, class exit.Class) *exit.StructuredError {
	name := r.target.Name
	switch f.kind {
	case failedSource:
		return r.sourceMissing(f, class, f.note+"; nothing that serves was changed")
	case failedVolume:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.VolumeMissing,
			Message:  "a volume that " + name + " mounts does not exist on " + r.server.Name,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: f.note + "; nothing that serves was changed",
			Next: []exit.Action{
				{Action: "create or restore the volume on the server, or correct the configuration, then deploy again", Command: "starshift deploy"},
			},
		}
	case failedCollision:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.NameCollision,
			Message:  "a name that the stateful service " + name + " needs is in use",
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: f.note + "; nothing that serves was changed",
			Next:     []exit.Action{{Action: "remove or rename the named object on the server, or declare a volume of that name as external, then run the command again"}},
		}
	case failedRemoval:
		return r.failed(f, class, "nothing else was done for the service", removeFirst())
	case failedHalted:
		// The work of the invocation ended. The service is as it was, or
		// its new container was removed before it was current.
		stopped := r.failed(f, class, f.note+"; nothing that serves was changed",
			[]exit.Action{{Action: "deploy again: the run creates the container of the service", Command: "starshift deploy"}})
		stopped.Scope.Phase = phasePrepare
		return stopped
	}
	next := []exit.Action{}
	if len(r.out.KeptLogs) > 0 {
		next = append(next, exit.Action{Action: "read the kept log tail of the removed container", Command: "starshift logs " + name + " --kept"})
	}
	next = append(next,
		exit.Action{Action: "create the container again from the record of the service", Command: "starshift service start " + name},
		exit.Action{Action: "or apply the configuration to the service", Command: "starshift service update " + name},
	)
	observed := f.note + "; the service has no container, its record and its volumes stay, and the volumes may hold partly initialised data"
	return r.failed(f, class, observed, next)
}

// DeployStateful does for a stateful service what a deployment, a
// rollback and a recovery do for it (design, section 5.4; DAT-007 and
// DAT-008), and starts at the observation in every run (section 5.7):
//
//   - A service that has neither a record nor a container is created from
//     the configuration: its managed volumes are created where they are
//     missing, its record is written with the mark before its container is
//     created, and the container that became ready is made current by one
//     write of the record.
//   - A service that is wanted running, has a record without an open
//     update and has no current container is created again from the
//     authorised definition of its record, never from the configuration.
//   - A service whose current container exists, in whatever state, is left
//     as it is: its container receives no request, and its record is not
//     written. What differs in the configuration is named and not applied.
//   - A service that is stopped on purpose gets no container. Where its
//     kept container still runs after an interrupted stop, the stop is
//     completed.
//   - A service whose record shows an open update is left as it is, with
//     every container that the update left. No part of an update is
//     carried out: section 5.5 belongs to "service update" and to "deploy
//     --update-stateful".
//
// The procedure removes no volume (design, invariant 8).
//
// When the work of the invocation ends with ctx, by a signal or by the
// limit of --timeout, nothing is begun for the service any more, and what
// was begun is completed (design, section 7.2, rule 4). A creation is
// past its point of no return once the record of the service carries the
// mark: it is completed, so that the end of the work leaves no service
// being replaced. The new container of a service whose record carries no
// mark, because its container was lost, is removed where it is not yet
// current.
//
// The error is nil for a service that is as the command may leave it. It
// is an *exit.StructuredError of the class failed for a creation that
// failed or that a check refused; the service then has no container, and
// its record and its volumes stay. It is an *UnknownError when the
// procedure stopped because the server or the lock was lost, and the error
// of a record that cannot be read while the service has no container.
func (s *Server) DeployStateful(ctx context.Context, service StatefulService) (StatefulOutcome, error) {
	r, err := s.begun(service)
	if err != nil {
		return StatefulOutcome{}, err
	}
	var out StatefulOutcome
	done := func(err error) (StatefulOutcome, error) {
		out.Outcome = r.out
		return out, err
	}
	// fail ends the procedure for a service that has failed. A procedure
	// that must stop has no result.
	fail := func(err error) (StatefulOutcome, error) {
		var stopped *UnknownError
		if errors.As(err, &stopped) {
			return done(err)
		}
		r.out.Result = state.ResultFailed
		var failed *failure
		if errors.As(err, &failed) {
			return done(r.statefulFailed(failed, exit.Failed))
		}
		return done(err)
	}
	// What the procedure has begun is completed whatever becomes of ctx.
	work := context.WithoutCancel(ctx)
	// Step 1: observe and clear.
	obs, err := r.observeStateful(work)
	if err != nil {
		return done(err)
	}
	if obs.application != "" && !service.RecordOnly {
		return fail(r.kindChanged(obs.application, exit.Failed))
	}
	decision, err := obs.decideFor(service, s.Name)
	if err != nil {
		return done(err)
	}
	r.out.Action, out.State, out.Left = decision.action, decision.state, decision.left
	if obs.record != nil {
		out.Differs = differences(service, obs.record.Current)
	}
	if !decision.clears && decision.action == ActionNone {
		// No command may change the service: it keeps every container.
		r.out.Result = state.ResultDone
		return done(nil)
	}
	for _, leftover := range obs.others {
		if _, err := r.clear(work, subjectOf(leftover)); err != nil {
			return fail(err)
		}
		r.out.Cleared++
	}
	if decision.action == ActionNone {
		r.out.Result = state.ResultDone
		if decision.state == StatefulStopped {
			r.out.Result = state.ResultStopped
		}
		return done(nil)
	}
	// ended returns the failure of a service for which nothing is begun
	// any more, because the work of the invocation has ended.
	ended := func() error {
		reason := halted(ctx)
		if reason == nil {
			return nil
		}
		return &failure{kind: failedHalted, reason: reason, text: reason.Error(), note: "nothing was changed for the service"}
	}
	if decision.action == ActionStop {
		if err := ended(); err != nil {
			return fail(err)
		}
		// The stop that the record states is completed: steps 3 and 4 of
		// section 5.6 for a service without a route. The container is
		// kept.
		if _, err := r.halt(work, subjectOf(*obs.current)); err != nil {
			return fail(err)
		}
		r.out.Result = state.ResultStopped
		return done(nil)
	}

	// Step 2: the checks, before anything is created.
	definition, first, err := r.source(obs, service)
	if err != nil {
		return fail(err)
	}
	if len(definition.Unresolved) > 0 {
		// The values are resolved in the preflight phase for what the
		// comparison found. Without them nothing is created, and no record
		// is written.
		return fail(unresolved(definition))
	}
	if err := r.nameFree(work); err != nil {
		return fail(err)
	}
	uses, missing, err := r.volumesOf(work, definition, decision.action == ActionCreate)
	if err != nil {
		return fail(err)
	}
	out.Volumes = uses
	if _, err := r.sourcesOf(work, definition.Mounts); err != nil {
		return fail(err)
	}
	if _, err := r.exclusive(work, &observation{}, definition); err != nil {
		return fail(err)
	}
	// The work may have ended while the checks were made: nothing is
	// created then.
	if err := ended(); err != nil {
		return fail(err)
	}
	if err := r.provide(work, missing); err != nil {
		return fail(err)
	}
	// Step 3: without a record, it is written from the configuration, with
	// the mark and without a container.
	if first != nil {
		if err := r.record(work, obs, *first); err != nil {
			return fail(err)
		}
	}
	// Step 4: create from the authorised definition. On a failure the
	// record stays as it is. A creation under the mark is past its point
	// of no return and is completed whatever becomes of ctx; any other one
	// ends with it.
	creation := ctx
	if obs.record.Replacing {
		creation = work
	}
	container, err := r.createNamed(creation, definition, statefulName(r.target), "")
	if err != nil {
		return fail(err)
	}
	// Step 5: make current. The current container changes by this write.
	promoted := *obs.record
	promoted.Container, promoted.Replacing = &state.Container{ID: container.id, Name: container.name}, false
	if err := r.writeStateful(work, obs, promoted); err != nil {
		return done(err)
	}
	r.out.Result = state.ResultDone
	return done(nil)
}

// record writes the first record of a stateful service: the definition of
// the configuration as the authorised one, no previous definition, no open
// update, no container and the mark (design, section 5.4, step 3). The
// directory of the records of stateful services is created where it is
// missing.
func (r *run) record(ctx context.Context, obs *statefulObservation, current state.Definition) error {
	if err := r.change(r.server.Directory.MakeDir(ctx, r.target.Namespace.StatefulDir())); err != nil {
		return r.unknown(stepRecord, err)
	}
	return r.writeStateful(ctx, obs, state.Stateful{
		Format:    state.Format,
		Service:   r.target.Name,
		Wanted:    state.WantedRunning,
		Current:   current,
		Replacing: true,
	})
}

// writeStateful writes the record of a stateful service durably. It is
// the one write that changes the current container of a stateful service
// without a route (design, sections 4.2 and 3.2). When the write is not
// confirmed, the procedure stops: whether the record changed is not known
// then.
func (r *run) writeStateful(ctx context.Context, obs *statefulObservation, record state.Stateful) error {
	content, err := record.Encode()
	if err != nil {
		return &InputError{Field: "record", Problem: err.Error()}
	}
	done := r.step(stepRecord, 0)
	if err := r.change(r.server.Directory.WriteFile(ctx, obs.file, content)); err != nil {
		stopped := r.unknown(stepRecord, err)
		done(stopped)
		return stopped
	}
	done(nil)
	obs.record = &record
	r.out.Current = record.Container
	return nil
}

// RemoveStateful removes a stateful service from the server (design,
// section 5.6; docs/spec/09-stateful-services-and-storage.md, DAT-039), as
// Remove does for an application service: the record is written with
// wanted removed and without a container, the former current container is
// retired, and the record is deleted. An update that is open ends with the
// service. The command calls it only for a service that its command line
// names (docs/spec/14-operations.md, OPR-030).
//
// The procedure removes no volume: what an anonymous volume holds belongs
// to its container and goes with it, and every other volume and every
// source of a bind mount stays. A service whose record cannot be read, or
// is missing beside a container, is refused with nothing changed (design,
// section 3.4). A service without a record and without a container is
// removed already.
func (s *Server) RemoveStateful(ctx context.Context, target Target) (Outcome, error) {
	r, err := s.begin(target, "")
	if err != nil {
		return Outcome{}, err
	}
	// What the procedure has begun is completed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	// Step 1: observe and clear.
	obs, err := r.observeStateful(ctx)
	switch {
	case err != nil:
		return r.out, err
	case obs.unreadable != nil:
		return r.out, fmt.Errorf("the record of %s on %s: %w", target.Name, s.Name, obs.unreadable)
	case obs.record == nil && len(obs.others) > 0:
		return r.out, &MissingRecordError{Server: s.Name, Service: target.Name, File: obs.file, Containers: len(obs.others)}
	case obs.record == nil:
		r.out.Action, r.out.Result = ActionUnchanged, state.ResultDone
		return r.out, nil
	}
	r.out.Action = ActionRemove
	for _, leftover := range obs.others {
		if _, err := r.clear(ctx, subjectOf(leftover)); err != nil {
			var notRemoved *failure
			if !errors.As(err, &notRemoved) {
				return r.out, err
			}
			r.out.Result = state.ResultFailed
			return r.out, r.failed(notRemoved, exit.Failed, "nothing else was done for the service", removeFirst())
		}
		r.out.Cleared++
	}
	// Step 2: the record, without a container in the same write.
	former := obs.current
	if record := *obs.record; record.Wanted != state.WantedRemoved || record.Container != nil || record.Replacing || record.Updating {
		record.Wanted = state.WantedRemoved
		record.Container, record.Replacing = nil, false
		record.Updating, record.Earlier, record.Returning = false, nil, nil
		if err := r.writeStateful(ctx, obs, record); err != nil {
			return r.out, err
		}
	}
	// Step 4: retire the former current container.
	if former != nil {
		if err := r.retire(ctx, subjectOf(*former)); err != nil {
			var notRemoved *failure
			if !errors.As(err, &notRemoved) {
				return r.out, err
			}
			r.out.Result = state.ResultFailed
			observed := fmt.Sprintf("the service is recorded as removed; its container %q may still run", former.Name)
			return r.out, r.failed(notRemoved, exit.Partial, observed, removeFirst())
		}
	}
	// Step 5: delete the record.
	if err := r.change(s.Directory.RemoveFile(ctx, obs.file)); err != nil {
		return r.out, r.unknown(stepRecord, err)
	}
	r.out.Result = state.ResultDone
	return r.out, nil
}
