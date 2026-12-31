package model

import (
	"context"
	"slices"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
)

// image is one image of the model. Several references may name it.
type image struct {
	id         string
	definition Image
}

// AddImage puts an image into the image store of the server, under each
// of the given references, as an earlier pull left it.
func (s *Server) AddImage(definition Image, references ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img := &image{id: "sha256:" + s.newID("image"), definition: definition}
	for _, reference := range references {
		s.images[reference] = img
	}
}

// Publish puts an image into the registry of the model, under each of the
// given references, so that the server can pull it.
func (s *Server) Publish(definition Image, references ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img := &image{id: "sha256:" + s.newID("image"), definition: definition}
	for _, reference := range references {
		s.registry[reference] = img
	}
}

// ImagePull pulls an image by a reference that names a digest.
func (s *Server) ImagePull(ctx context.Context, reference string) error {
	const request = "ImagePull"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if !strings.Contains(reference, "@sha256:") {
		return &NotModelledError{Request: request, Case: "a reference without a digest"}
	}
	img, ok := s.registry[reference]
	if !ok {
		return &NotModelledError{Request: request, Case: "no registry of the model holds the image"}
	}
	// An image that is pulled by digest is stored under the reference
	// that was pulled (F-549, F-550).
	s.images[reference] = img
	return nil
}

// ImageInspect returns an image that the server holds.
func (s *Server) ImageInspect(ctx context.Context, reference string) (engine.Image, error) {
	const request = "ImageInspect"
	if err := s.enter(ctx, request); err != nil {
		return engine.Image{}, err
	}
	defer s.mu.Unlock()
	// An image that the server does not hold answers 404 (F-785).
	img, ok := s.images[reference]
	if !ok {
		return engine.Image{}, &engine.NoSuchImageError{Reference: reference}
	}
	inspected := engine.Image{ID: img.id, Volumes: slices.Clone(img.definition.Volumes)}
	for other, held := range s.images {
		if held == img {
			inspected.References = append(inspected.References, other)
		}
	}
	slices.Sort(inspected.References)
	return inspected, nil
}

// ImageRemove deletes an image by a reference, without force.
func (s *Server) ImageRemove(ctx context.Context, reference string) error {
	const request = "ImageRemove"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// The facts about the deletion cover the containerd image store only.
	if s.options.ClassicImageStore {
		return &NotModelledError{Request: request, Case: "the classic image store"}
	}
	// An image that the server does not hold answers 404 (F-785).
	img, ok := s.images[reference]
	if !ok {
		return &engine.NoSuchImageError{Reference: reference}
	}
	last := true
	for other, held := range s.images {
		if held == img && other != reference {
			last = false
		}
	}
	// While other references to the image exist, only the reference is
	// removed. The last reference of an image that no container uses
	// deletes the image (F-541).
	if last {
		for _, c := range s.containers {
			// The last reference of an image that a running or stopped
			// container uses answers 409 without force (F-542).
			if c.imageID == img.id {
				return &engine.ConflictError{
					Reason:  engine.ConflictInUse,
					Message: "conflict: unable to delete " + reference + " (must be forced) - container " + c.id + " is using its referenced image " + img.id,
				}
			}
		}
	}
	delete(s.images, reference)
	return nil
}
