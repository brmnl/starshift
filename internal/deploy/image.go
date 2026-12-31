package deploy

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
)

// ImageHeld looks an image up in the engine of the server by its
// reference, which names a digest (docs/spec/03-build-and-images.md,
// IMG-042, step 1). It reports false for an image that the server does
// not hold. The registry of the image is not contacted.
//
// An error is an *UnknownError when the server did not answer, and an
// *exit.StructuredError for an answer of the engine that is an error.
func (s *Server) ImageHeld(ctx context.Context, reference string) (engine.Image, bool, error) {
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	image, err := s.Engine.ImageInspect(requestCtx, reference)
	cancel()
	var absent *engine.NoSuchImageError
	switch {
	case err == nil:
		return image, true, nil
	case errors.As(err, &absent):
		return engine.Image{}, false, nil
	case lostServer(err):
		return engine.Image{}, false, &UnknownError{Server: s.Name, Step: stepImage, Cause: err}
	default:
		return engine.Image{}, false, s.observation(err)
	}
}

// PullImage pulls an image by its reference, which names a digest, with
// the credentials that the configuration declares for its registry
// (IMG-042, step 2; IMG-031). The pull is a transfer: it has no deadline
// of its own and is cancelled when the work of the invocation ends with
// ctx. Layers that were downloaded stay, and a repeated pull continues
// from them.
//
// An error is an *UnknownError when the lock or the server was lost, the
// cause of ctx when the work of the invocation ended, and otherwise an
// *exit.StructuredError with exit class 4 and the code image.pull_failed,
// which names the image and the cause that the engine gives: no service
// was touched.
func (s *Server) PullImage(ctx context.Context, reference string) error {
	if err := s.Lock.Check(context.WithoutCancel(ctx)); err != nil {
		return &UnknownError{Server: s.Name, Step: stepPull, Cause: err}
	}
	err := s.Engine.ImagePull(ctx, reference, s.auth(reference))
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case lostServer(err):
		return &UnknownError{Server: s.Name, Step: stepPull, Cause: err}
	}
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImagePullFailed,
		Message:  s.Name + " does not hold the image " + reference + " and could not pull it",
		Scope:    exit.Scope{Server: s.Name, Operation: s.Operation},
		Cause:    err.Error(),
		Observed: "no service was touched on any server; layers that were downloaded stay on the server",
		Next: []exit.Action{
			{Action: "check that the registry holds the image and that the server reaches the registry with the declared credentials"},
			{Action: "then run the command again: a repeated pull continues from what was downloaded"},
		},
	}
}

// PlatformOf returns the platform of an image as a server holds it, in
// the form of the declared platform of a server: <operating system>/
// <architecture>. It is empty for an image that states neither.
func PlatformOf(image engine.Image) string {
	if image.OS == "" && image.Architecture == "" {
		return ""
	}
	return image.OS + "/" + image.Architecture
}
