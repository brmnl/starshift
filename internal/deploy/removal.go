package deploy

import (
	"context"
	"errors"
	"fmt"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// The steps of the removal of what a project and environment holds on a
// server beside its services (design, section 9.2): the task containers,
// and in the project scope the networks, the images, the files of the
// state directory and, last, its directory. The command "remove" calls them under its lock, after
// Remove has removed every service in scope.
//
// Each step asks the lock before its changing request. An error is an
// *UnknownError when the step stopped and no further change is made on
// the server, because the lock or the connection was lost; every other
// error states a step that the server refused, after which the command
// stops there as well.

// The steps of the removal, as an *UnknownError names them.
const (
	stepRemoveNetwork = "remove_network"
	stepRemoveImage   = "remove_image"
	stepRemoveState   = "remove_state"
)

// change asks the lock before a changing request of a step that belongs
// to no service.
func (s *Server) change(ctx context.Context, step string) error {
	if s.Engine == nil || s.Lock == nil || s.Directory == nil || s.Clock == nil {
		return &InputError{Field: "server", Problem: "the engine, the lock, the directory or the clock is missing"}
	}
	if err := s.Lock.Check(ctx); err != nil {
		return &UnknownError{Server: s.Name, Step: step, Cause: err}
	}
	return nil
}

// ClearTask removes a task container of a project and environment: a
// container that runs is kept from being started again, gets its stop
// signal and its stop timeout, and the container is then removed with
// force and with its anonymous volumes, after the last lines of its log
// were kept (design, rules R2 and R4). c is a container of a listing of
// the same run, and carries the label of its base service.
func (s *Server) ClearTask(ctx context.Context, namespace state.Namespace, c engine.ContainerSummary) (Outcome, error) {
	r, err := s.begin(Target{Namespace: namespace, Name: c.Labels[LabelService]}, "")
	if err != nil {
		return Outcome{}, err
	}
	// What the step has begun is completed whatever becomes of ctx.
	ctx = context.WithoutCancel(ctx)
	r.out.Action = ActionRemove
	task := subjectOf(c)
	if task.mayRun {
		// With the restart policy "no" the daemon never starts the
		// container again, also after a restart of the server (F-535).
		var stopped *UnknownError
		if err := r.disableRestart(ctx, task); errors.As(err, &stopped) {
			return r.out, err
		}
	}
	_, err = r.clear(ctx, task)
	var notRemoved *failure
	switch {
	case err == nil:
		r.out.Cleared++
		r.out.Result = state.ResultDone
		return r.out, nil
	case errors.As(err, &notRemoved):
		r.out.Result = state.ResultFailed
		return r.out, r.failed(notRemoved, exit.Partial, fmt.Sprintf("the task container %q may still exist", c.Name), removeFirst())
	default:
		return r.out, err
	}
}

// RemoveNetwork removes a network by the identifier that a listing of the
// same run returned. A network that does not exist counts as removed
// (F-678). A network that the engine refuses to remove, because an
// endpoint is attached to it, stays, and the error says so.
func (s *Server) RemoveNetwork(ctx context.Context, network engine.Network) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepRemoveNetwork); err != nil {
		return err
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	err := s.Engine.NetworkRemove(requestCtx, network.ID)
	var missing *engine.NotFoundError
	switch {
	case err == nil, errors.As(err, &missing):
		return nil
	case lostServer(err):
		return &UnknownError{Server: s.Name, Step: stepRemoveNetwork, Changed: true, Cause: err}
	default:
		return fmt.Errorf("the network %q was not removed: %w", network.Name, err)
	}
}

// RemoveImage deletes an image by a reference that names its digest,
// without force (design, section 7.2, rule 5). It reports whether the
// reference is gone: an image that the server does not hold counts as
// deleted, and an image that a container uses stays, which is no error
// (F-542).
//
// The stable tags of a delivered image go with it
// (docs/spec/03-build-and-images.md, IMG-035 and IMG-043): they are
// removed before the reference, because the removal of a reference while
// other references exist deletes only that reference (F-541), and an
// image under a stable tag alone would be found by no later command. The
// caller removes only an image that no release record on the server
// names, so no project needs such a tag any longer.
func (s *Server) RemoveImage(ctx context.Context, reference string) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepRemoveImage); err != nil {
		return false, err
	}
	image, held, err := s.ImageHeld(ctx, reference)
	var lost *UnknownError
	switch {
	case errors.As(err, &lost):
		lost.Step = stepRemoveImage
		return false, lost
	case err != nil:
		return false, fmt.Errorf("the image %s was not deleted: %w", reference, err)
	case !held:
		return true, nil
	}
	for _, tag := range append(stableTags(image), reference) {
		gone, err := s.removeReference(ctx, tag)
		if err != nil || !gone {
			return gone, err
		}
	}
	return true, nil
}

// removeReference removes one reference of an image without force.
func (s *Server) removeReference(ctx context.Context, reference string) (bool, error) {
	if err := s.change(ctx, stepRemoveImage); err != nil {
		return false, err
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	err := s.Engine.ImageRemove(requestCtx, reference)
	var missing *engine.NoSuchImageError
	var conflict *engine.ConflictError
	switch {
	case err == nil, errors.As(err, &missing):
		return true, nil
	case errors.As(err, &conflict):
		return false, nil
	case lostServer(err):
		return false, &UnknownError{Server: s.Name, Step: stepRemoveImage, Changed: true, Cause: err}
	default:
		return false, fmt.Errorf("the image %s was not deleted: %w", reference, err)
	}
}

// RemoveState deletes one file of the state directory of the project and
// environment, durably. A file that is missing counts as deleted. When
// the deletion is not confirmed, the step stops: whether the file exists
// is not known then.
func (s *Server) RemoveState(ctx context.Context, file string) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepRemoveState); err != nil {
		return err
	}
	if err := s.Directory.RemoveFile(ctx, file); err != nil {
		return &UnknownError{Server: s.Name, Step: stepRemoveState, Changed: !nothingChanged(err), Cause: err}
	}
	return nil
}

// RemoveStateDirectory deletes the directory of the state of the project
// and environment with everything in it, the holder, eviction and freeze
// files of its lock among them, durably (design, section 9.2). It is the
// last step of a removal of the project and environment: the lock files
// below locks stay, and the end of the lock session writes no holder file
// afterwards. A directory that is missing counts as deleted. When the
// deletion is not confirmed, the step stops: what the directory still
// holds is not known then, and the next removal finds it.
func (s *Server) RemoveStateDirectory(ctx context.Context, namespace state.Namespace) error {
	ctx = context.WithoutCancel(ctx)
	if err := s.change(ctx, stepRemoveState); err != nil {
		return err
	}
	if err := s.Directory.RemoveDirectory(ctx, namespace.Dir()); err != nil {
		return &UnknownError{Server: s.Name, Step: stepRemoveState, Changed: !nothingChanged(err), Cause: err}
	}
	return nil
}
