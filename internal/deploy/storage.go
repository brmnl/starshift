package deploy

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
)

// mountsStorage reports whether a definition mounts a volume or a path of
// the server.
func (d Definition) mountsStorage() bool {
	for _, mount := range d.Mounts {
		if (mount.Type == engine.MountVolume || mount.Type == engine.MountBind) && mount.Source != "" {
			return true
		}
	}
	return false
}

// CheckStorage makes the checks of the storage of an application service
// whose container a run is going to create, in the preflight phase
// (docs/spec/09-stateful-services-and-storage.md, DAT-027 and DAT-028).
// It changes nothing. Every external volume must exist, a volume that has
// the name of a managed one must carry the labels of the project and
// environment, and no other container may have storage mounted for writing
// that the service mounts for writing without sharing it. The current
// container of the service and its leftovers do not count: the run
// replaces or removes them.
//
// It returns the names of the managed volumes that the server lacks.
// ProvideVolumes creates them in the prepare phase: the engine itself
// would create a missing volume with the container, without labels and
// also for a mistyped name (F-794).
//
// The source of a bind mount is not looked up, and its symbolic links are
// not resolved.
//
// The error of a check that fails is an *exit.StructuredError of the class
// refused, and that of a server that could not be observed an
// *UnknownError.
func (s *Server) CheckStorage(ctx context.Context, service Service) ([]string, error) {
	if err := service.validate(); err != nil {
		return nil, err
	}
	if !service.Definition.mountsStorage() {
		return nil, nil
	}
	r, err := s.begin(service.Target, service.Definition.Release)
	if err != nil {
		return nil, err
	}
	// A read that was sent is not cut off when the work of the invocation
	// ends: its own deadline bounds it.
	ctx = context.WithoutCancel(ctx)
	obs, err := r.observe(ctx)
	if err != nil {
		return nil, err
	}
	_, missing, err := r.volumesOf(ctx, service.Definition, true)
	if err != nil {
		return nil, r.storageFailed(err, exit.Refused)
	}
	var keep []string
	if obs.current != nil {
		keep = append(keep, obs.current.ID)
	}
	for _, leftover := range obs.leftovers {
		keep = append(keep, leftover.ID)
	}
	if err := r.exclusive(ctx, obs, service.Definition, keep...); err != nil {
		return nil, r.storageFailed(err, exit.Refused)
	}
	return missing, nil
}

// ProvideVolumes creates the managed volumes of an application service
// that the server lacks, with the labels of the project and environment,
// in the prepare phase and before a container mounts them (DAT-022). The
// checks of the volumes are made again first. A volume that exists is left
// as it is.
//
// The error is an *exit.StructuredError of the class failed when a check
// fails or the engine refuses a volume, and an *UnknownError when the
// outcome of a request is not known.
func (s *Server) ProvideVolumes(ctx context.Context, service Service) error {
	if err := service.validate(); err != nil {
		return err
	}
	r, err := s.begin(service.Target, service.Definition.Release)
	if err != nil {
		return err
	}
	// A request that was sent is completed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	_, missing, err := r.volumesOf(ctx, service.Definition, true)
	if err != nil {
		return r.storageFailed(err, exit.Failed)
	}
	if err := r.provide(ctx, missing); err != nil {
		return r.storageFailed(err, exit.Failed)
	}
	return nil
}

// storageFailed returns the error of a check or a creation of the storage
// of an application service, before a container of the service was
// touched. With the class refused nothing was changed on the server.
func (r *run) storageFailed(err error, class exit.Class) error {
	observed := "no service was touched"
	if class == exit.Refused {
		observed = "nothing was changed"
	}
	var reported *exit.StructuredError
	if errors.As(err, &reported) {
		failed := *reported
		failed.Class, failed.Observed = class, observed
		return &failed
	}
	var f *failure
	if !errors.As(err, &f) {
		return err
	}
	switch f.kind {
	case failedVolume:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.VolumeMissing,
			Message:  "a volume that " + r.target.Name + " mounts does not exist on " + r.server.Name,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     []exit.Action{{Action: "create or restore the volume on the server, or correct the configuration, then deploy again", Command: "starshift deploy"}},
		}
	case failedCollision:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.NameCollision,
			Message:  "the name of a volume that " + r.target.Name + " needs is in use on " + r.server.Name,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     []exit.Action{{Action: "declare the volume as external, or give the volume of the service another name, then deploy again", Command: "starshift deploy"}},
		}
	default:
		return &exit.StructuredError{
			Class:    class,
			Code:     exit.VolumeCreateFailed,
			Message:  "a volume of " + r.target.Name + " could not be created on " + r.server.Name,
			Scope:    r.scope(),
			Cause:    f.text,
			Observed: observed,
			Next:     []exit.Action{{Action: "correct the cause on the server, then deploy again", Command: "starshift deploy"}},
		}
	}
}
