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
	// index states that the registry holds the image as an image index,
	// which names the platform of the image.
	index bool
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

// Publish puts an image into the registry of the model as a single image
// manifest, under each of the given references, so that the server can
// pull it. A reference that names a digest states the digest of the
// image.
func (s *Server) Publish(definition Image, references ...string) {
	s.publish(definition, false, references)
}

// PublishIndex puts an image into the registry of the model as an image
// index that names the platform of the image, as the registry holds an
// image for several platforms or with attestations.
func (s *Server) PublishIndex(definition Image, references ...string) {
	s.publish(definition, true, references)
}

func (s *Server) publish(definition Image, index bool, references []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img := &image{id: "sha256:" + s.newID("image"), definition: definition, index: index}
	for _, reference := range references {
		s.registry[reference] = img
	}
}

// RefuseRegistry makes the registry at an address one that refuses every
// connection of the server, as a registry that cannot be reached does.
func (s *Server) RefuseRegistry(address string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refused == nil {
		s.refused = map[string]bool{}
	}
	s.refused[address] = true
}

// registryOf returns the registry address of a reference: what stands
// before its first slash.
func registryOf(reference string) string {
	address, _, _ := strings.Cut(reference, "/")
	return address
}

// ImagePull pulls an image by a reference that names a digest.
func (s *Server) ImagePull(ctx context.Context, reference string, auth engine.RegistryAuth) error {
	const request = "ImagePull"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if !strings.Contains(reference, "@sha256:") {
		return &NotModelledError{Request: request, Case: "a reference without a digest"}
	}
	s.requests = append(s.requests, Request{Op: request, Reference: reference, Auth: auth})
	if address := registryOf(reference); s.refused[address] {
		// A registry that refuses the connection answers 500 (F-952).
		return &engine.ResponseError{Status: 500, Message: "failed to resolve reference \"" + reference + "\": failed to do request: dial tcp " + address + ": connect: connection refused"}
	}
	img, ok := s.registry[reference]
	if !ok {
		// A digest that the registry does not hold answers 404, before
		// the stream of the pull begins (F-952).
		return &engine.ResponseError{Status: 404, Message: "failed to resolve reference \"" + reference + "\": " + reference + ": not found"}
	}
	// An image that is pulled by digest is stored under the reference
	// that was pulled (F-549, F-550), and a second pull changes nothing
	// (F-952).
	s.images[reference] = img
	return nil
}

// ImageResolve asks the registry of the model which image a reference
// names. The digest of an image is the one of the reference with a digest
// under which the image was published.
func (s *Server) ImageResolve(ctx context.Context, reference string, auth engine.RegistryAuth) (engine.Descriptor, error) {
	const request = "ImageResolve"
	if err := s.enter(ctx, request); err != nil {
		return engine.Descriptor{}, err
	}
	defer s.mu.Unlock()
	s.requests = append(s.requests, Request{Op: request, Reference: reference, Auth: auth})
	if address := registryOf(reference); s.refused[address] {
		// A registry that refuses the connection answers 500 (F-953).
		return engine.Descriptor{}, &engine.ResponseError{Status: 500, Message: "Get \"https://" + address + "/v2/\": dial tcp " + address + ": connect: connection refused"}
	}
	img, ok := s.registry[reference]
	if !ok {
		// A tag, a digest and a repository that the registry does not
		// hold answer 404 with the same message (F-953).
		return engine.Descriptor{}, &engine.ResponseError{Status: 404, Message: "manifest unknown: manifest unknown"}
	}
	for other, held := range s.registry {
		if _, digest, named := strings.Cut(other, "@"); held == img && named {
			descriptor := engine.Descriptor{Digest: digest}
			// The answer lists platforms for an image index only: for a
			// single image manifest it lists none (F-953).
			if img.index {
				system, architecture := img.definition.platform()
				descriptor.Platforms = []string{system + "/" + architecture}
			}
			return descriptor, nil
		}
	}
	return engine.Descriptor{}, &NotModelledError{Request: request, Case: "an image that was published without a reference that names its digest"}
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
	inspected := engine.Image{ID: img.id, Volumes: slices.Clone(img.definition.Volumes), Labels: copyLabels(img.definition.Labels)}
	inspected.OS, inspected.Architecture = img.definition.platform()
	// An image declares a health check when its process scripts one. An
	// image whose health check is switched off declares none (F-954).
	if img.definition.Process.Health != "" {
		inspected.HealthCheck, inspected.StartPeriod = true, img.definition.StartPeriod
	}
	for other, held := range s.images {
		if held != img {
			continue
		}
		inspected.References = append(inspected.References, other)
		// The engine lists the repository of each tag with the digest of
		// the image as well (F-1114).
		if name, tagged := repositoryOfTag(other); tagged {
			inspected.References = append(inspected.References, name+"@"+img.id)
		}
	}
	slices.Sort(inspected.References)
	inspected.References = slices.Compact(inspected.References)
	return inspected, nil
}

// ImageTag gives an image that the server holds the further reference
// target, a repository with a tag.
func (s *Server) ImageTag(ctx context.Context, source, target string) error {
	const request = "ImageTag"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// The facts about the tag cover the containerd image store only.
	if s.options.ClassicImageStore {
		return &NotModelledError{Request: request, Case: "the classic image store"}
	}
	if !taggedName(target) {
		return &NotModelledError{Request: request, Case: "a target that is no repository with a tag"}
	}
	// An image that the server does not hold answers 404 (F-1115).
	img, ok := s.images[source]
	if !ok {
		return &engine.NoSuchImageError{Reference: source}
	}
	// The image keeps its references, and a tag that names another image
	// is moved to this one (F-1114).
	s.images[target] = img
	return nil
}

// taggedName reports whether a reference is a repository with a tag and
// without a digest.
func taggedName(reference string) bool {
	_, tagged := repositoryOfTag(reference)
	return tagged
}

// repositoryOfTag returns the repository of a reference that is a
// repository with a tag and without a digest: what stands before the
// colon after the last slash. It reports false for every other
// reference.
func repositoryOfTag(reference string) (string, bool) {
	if strings.Contains(reference, "@") {
		return "", false
	}
	slash := strings.LastIndex(reference, "/")
	colon := strings.LastIndex(reference, ":")
	if colon <= slash || colon == len(reference)-1 {
		return "", false
	}
	return reference[:colon], true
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
