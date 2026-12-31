package deploy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// TaskBaseRequest names the base service of a task on a server.
type TaskBaseRequest struct {
	// Target names the project and environment and the base service.
	Target
	// Stateful is true for a stateful base service.
	Stateful bool
	// Release names the release whose image the task uses, as the option
	// --release gives it. Empty means the image that the base service
	// runs on the server. It does not apply to a stateful base service.
	Release string
}

// TaskBase is what a server states about the base service of a task: the
// image that a task of it runs, and the release of that image
// (docs/spec/10-tasks-and-commands.md, TSK-008). Everything else of a
// task container comes from the configuration on the operator machine
// (TSK-009).
type TaskBase struct {
	// Image is the reference of the image, which names a digest.
	Image string
	// Release is the release that the image belongs to on the server, and
	// Version its version. Both are empty for a stateful base service,
	// which belongs to no release.
	Release string
	Version string
	// Hash is the definition hash of the container of the base service
	// that runs the image there, or of its definition in the record. Where
	// it differs from the hash that the configuration renders, the task
	// uses the local definition and not the deployed one (TSK-009).
	Hash string
	// Container is the current container of the base service, or nil when
	// it has none.
	Container *state.Container
}

// TaskBase reads which image the base service of a task runs on the
// server. It changes nothing and needs no lock.
//
//   - An application service gives the image of its current container,
//     which need not be that of the current release of the server; while
//     it has none, the image of the service in the release recorded for
//     it.
//   - With a named release it gives the image of the service in the
//     record of that release, which must be kept on the server.
//   - A stateful service gives the image of its record, which is that of
//     its container.
//
// The error is an *exit.StructuredError of the class 4 for a base service
// that is not deployed on the server, and for an image that cannot be
// determined: the named release is not kept, the record of the release
// cannot be read, or the stateful base service has no container. It is a
// *MissingRecordError for a service that has containers and no record: no
// older release is used in its place. It is an *UnknownError when the
// server could not be observed, and the error of the signal or of the
// limit when the work of the invocation had ended before.
func (s *Server) TaskBase(ctx context.Context, request TaskBaseRequest) (TaskBase, error) {
	if err := request.validate(); err != nil {
		return TaskBase{}, err
	}
	switch {
	case s.Engine == nil || s.Reader == nil || s.Clock == nil:
		return TaskBase{}, &InputError{Field: "server", Problem: "the engine, the reader or the clock is missing"}
	case request.Release != "" && !state.ValidRelease(request.Release):
		return TaskBase{}, &InputError{Field: "release", Problem: "the release identifier has not its form"}
	case request.Release != "" && request.Stateful:
		return TaskBase{}, &InputError{Field: "release", Problem: "a stateful base service belongs to no release"}
	}
	r := &run{server: s, target: request.Target, release: request.Release}
	base, err := r.taskBase(ctx, request)
	// A read that ended with the work of the invocation is no lost
	// connection: nothing was changed, and nothing further is begun.
	if reason := halted(ctx); err != nil && reason != nil {
		return TaskBase{}, r.taskHalted("a task based on "+request.Name, reason, "nothing was changed on the server, and no container was created")
	}
	return base, err
}

// taskBase makes the reads of TaskBase.
func (r *run) taskBase(ctx context.Context, request TaskBaseRequest) (TaskBase, error) {
	if request.Stateful {
		return r.statefulBase(ctx)
	}
	obs, err := r.observe(ctx)
	if err != nil {
		return TaskBase{}, err
	}
	if obs.record == nil || obs.record.Wanted == state.WantedRemoved {
		return TaskBase{}, r.notDeployed()
	}
	var base TaskBase
	release := request.Release
	switch {
	case release != "":
	case obs.current != nil:
		base.Image, base.Hash = obs.current.Image, obs.current.Labels[LabelHash]
		base.Container = obs.record.Container
		release = obs.current.Labels[LabelRelease]
	default:
		release = obs.record.Release
	}
	record, kept, err := r.recordOf(ctx, release)
	switch {
	case err != nil:
		return TaskBase{}, err
	case record == nil:
		cause := fmt.Sprintf("the server keeps no record of the release %q that can be read and that holds the service", release)
		return TaskBase{}, r.imageUnknown(cause, kept)
	}
	base.Release, base.Version = release, record.Version
	if base.Image == "" {
		service := record.Services[request.Name]
		base.Image, base.Hash = service.Image, service.DefinitionHash
	}
	if base.Image == "" {
		return TaskBase{}, r.imageUnknown(fmt.Sprintf("the record of the release %q states no image for the service", release), kept)
	}
	return base, nil
}

// recordOf returns the newest record of a release that can be read and
// that holds the service, or nil when the server keeps none, and the
// releases of which it keeps a record, the newest first.
func (r *run) recordOf(ctx context.Context, release string) (*state.Release, []string, error) {
	names, err := r.server.Reader.ReadDir(ctx, r.target.Namespace.ReleasesDir())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, nil
	case err != nil:
		return nil, nil, r.unknown(stepObserve, err)
	}
	files := recordFiles(r.target.Namespace, names)
	var kept []string
	for _, f := range files {
		if !slices.Contains(kept, f.release) {
			kept = append(kept, f.release)
		}
	}
	for _, f := range files {
		if f.release != release {
			continue
		}
		record, err := r.server.readRecord(ctx, f)
		var unsupported *state.UnsupportedFormatError
		switch {
		case errors.Is(err, errGone), errors.Is(err, errNotCounted), errors.As(err, &unsupported):
			continue
		case err != nil:
			return nil, kept, r.unknown(stepObserve, err)
		}
		if _, holds := record.Services[r.target.Name]; holds {
			return &record, kept, nil
		}
	}
	return nil, kept, nil
}

// statefulBase reads the image of a stateful base service: that of its
// record, which is the image of its container. A service without a
// container has no task.
func (r *run) statefulBase(ctx context.Context) (TaskBase, error) {
	file, err := r.target.Namespace.StatefulFile(r.target.Name)
	if err != nil {
		return TaskBase{}, &InputError{Field: "service", Problem: err.Error()}
	}
	listed, err := r.list(ctx, r.target.selection())
	switch {
	case err == nil:
	case lostServer(err):
		return TaskBase{}, r.unknown(stepObserve, err)
	default:
		return TaskBase{}, r.notObserved(exit.Refused, err)
	}
	containers := 0
	for _, c := range listed {
		if _, task := c.Labels[LabelRun]; !task {
			containers++
		}
	}
	data, err := r.server.Reader.ReadFile(ctx, file)
	switch {
	case err == nil:
	case !errors.Is(err, fs.ErrNotExist):
		return TaskBase{}, r.unknown(stepObserve, err)
	case containers > 0:
		return TaskBase{}, &MissingRecordError{Server: r.server.Name, Service: r.target.Name, File: file, Containers: containers}
	default:
		return TaskBase{}, r.notDeployed()
	}
	record, err := state.DecodeStateful(file, data)
	if err != nil {
		return TaskBase{}, fmt.Errorf("the record of %s on %s: %w", r.target.Name, r.server.Name, err)
	}
	exists := record.Container != nil && slices.ContainsFunc(listed, func(c engine.ContainerSummary) bool { return c.ID == record.Container.ID })
	if !exists {
		return TaskBase{}, r.imageUnknown("the stateful base service has no container on the server", nil)
	}
	return TaskBase{Image: record.Current.Image, Hash: record.Current.DefinitionHash, Container: record.Container}, nil
}

// imageUnknown returns the refusal for a task whose image cannot be
// determined on the server. kept holds the releases of which the server
// keeps a record.
func (r *run) imageUnknown(cause string, kept []string) *exit.StructuredError {
	next := []exit.Action{{Action: "deploy the base service, then run the task again", Command: "starshift deploy"}}
	if len(kept) > 0 {
		next = append(next, exit.Action{Action: "or name a release of which the server keeps a record: " + strings.Join(kept, ", ")})
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.TaskImageUnknown,
		Message:  "the image for a task based on " + r.target.Name + " cannot be determined on " + r.server.Name,
		Scope:    r.scope(),
		Cause:    cause,
		Observed: "no container was created, and no older release is used in its place",
		Next:     next,
	}
}
