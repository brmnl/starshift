package deploy

import (
	"context"
	"errors"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/state"
)

// stepTag is the step that gives a delivered image its stable tag.
const stepTag = "tag_image"

// stablePrefix begins the repository of every stable tag. The top-level
// domain invalid is reserved, so no registry can serve such a repository
// (docs/spec/03-build-and-images.md, IMG-035).
const stablePrefix = "starshift.invalid/"

// StableRepository returns the repository of the stable tags of a
// delivered image on a server: starshift.invalid/<project>-<environment>/
// <image>, where image is the repository of the image without its
// registry address (IMG-035).
func StableRepository(namespace state.Namespace, image string) string {
	return stablePrefix + namespace.Project() + "-" + namespace.Environment() + "/" + image
}

// stableTags returns the stable tags among the references of an image.
// The inspection of an image lists the repository of each tag with the
// digest of the image as well (F-1114): such a reference is no tag and is
// left out.
func stableTags(image engine.Image) []string {
	var tags []string
	for _, reference := range image.References {
		if strings.HasPrefix(reference, stablePrefix) && !strings.Contains(reference, "@") {
			tags = append(tags, reference)
		}
	}
	return tags
}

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

// StableTag gives a delivered image its stable tag on the server, once
// (IMG-035): image is the image as the server holds it under reference,
// which names its release digest, and repository is its StableRepository.
// The tag is <repository>:<version>, or <repository>:sha256-<hex> where
// the tag of the version names another image already; a tag is never
// moved. An image that carries a tag of the repository keeps it, and
// nothing is sent. StableTag returns the tag that the image carries.
//
// An error is an *UnknownError when the lock or the server was lost, and
// otherwise an *exit.StructuredError with exit class 4: no service was
// touched.
func (s *Server) StableTag(ctx context.Context, image engine.Image, reference, repository, version string) (string, error) {
	for _, held := range image.References {
		if strings.HasPrefix(held, repository+":") {
			return held, nil
		}
	}
	_, digest, _ := strings.Cut(reference, "@")
	hex, valid := strings.CutPrefix(digest, "sha256:")
	if !valid || version == "" {
		return "", &InputError{Field: "reference", Problem: "the reference " + reference + " names no digest, or the version is missing"}
	}
	target := ""
	for _, candidate := range []string{repository + ":" + version, repository + ":sha256-" + hex} {
		holder, held, err := s.ImageHeld(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !held {
			target = candidate
			break
		}
		if holder.ID == image.ID {
			return candidate, nil
		}
	}
	if target == "" {
		return "", s.tagTaken(reference, repository+":sha256-"+hex)
	}
	if err := s.Lock.Check(context.WithoutCancel(ctx)); err != nil {
		return "", &UnknownError{Server: s.Name, Step: stepTag, Cause: err}
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	defer cancel()
	err := s.Engine.ImageTag(requestCtx, reference, target)
	var absent *engine.NoSuchImageError
	switch {
	case err == nil:
		return target, nil
	case lostServer(err):
		// A tag changes the image store and no service: the server is
		// lost before the rollout (REL-032).
		return "", &UnknownError{Server: s.Name, Step: stepTag, Cause: err}
	case errors.As(err, &absent):
		return "", &exit.StructuredError{
			Class:    exit.Refused,
			Code:     exit.ImagePullFailed,
			Message:  s.Name + " no longer holds the image " + reference + " that it pulled",
			Scope:    exit.Scope{Server: s.Name, Operation: s.Operation},
			Cause:    err.Error(),
			Observed: "no service was touched on any server",
			Next:     []exit.Action{{Action: "run the command again: the image is delivered once more"}},
		}
	default:
		return "", s.observation(err)
	}
}

// tagTaken is the refusal of a stable tag that names another image: a tag
// of the release digest that another party set by hand.
func (s *Server) tagTaken(reference, tag string) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.ImageDeliveryRefused,
		Message:  "the tag " + tag + " on " + s.Name + " names another image than " + reference,
		Scope:    exit.Scope{Server: s.Name, Operation: s.Operation},
		Cause:    "a stable tag is set once and never moved, and this tag names the release digest of the image",
		Observed: "the image was delivered and carries no stable tag; no service was touched on any server",
		Next:     []exit.Action{{Action: "remove the tag on the server with docker image rm " + tag + ", then run the command again"}},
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
