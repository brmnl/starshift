package stream

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// noPlatform is the operating system and the architecture that an image
// index states for an entry that is no image, such as an attestation
// (F-953).
const noPlatform = "unknown"

// registryAuth is the JSON form of the credentials of a registry in the
// header of a request (F-258).
type registryAuth struct {
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	ServerAddress string `json:"serveraddress,omitempty"`
}

// encodeAuth returns the credentials as the header of a request carries
// them: the JSON form in the URL-safe base64 alphabet. Without
// credentials it returns the empty text, and the request has no such
// header. The values of the secrets leave their type here: the header of
// the request is their consumer, and the server stores nothing of it
// (docs/spec/12-secrets.md, SCT-022).
func encodeAuth(auth engine.RegistryAuth) (string, error) {
	if auth.IsZero() {
		return "", nil
	}
	header := registryAuth{ServerAddress: auth.Registry}
	if auth.Username != nil {
		header.Username = string(auth.Username.Reveal())
	}
	if auth.Password != nil {
		header.Password = string(auth.Password.Reveal())
	}
	encoded, err := json.Marshal(header) //nolint:gosec // The header of the request is the one place that carries the credentials to the engine (F-912); the text is never logged.
	if err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(encoded), nil
}

// ImagePull pulls an image by a reference. The engine answers when the
// pull begins and reports its progress, and its failure, as a stream of
// messages; the request ends when that stream has ended. A failure that
// the engine reports in the stream has no status of its own and is a
// ResponseError without one. A digest or a repository that the registry
// does not hold is answered before the stream begins, with the status 404
// and a message that names no image of the server, and a registry that
// cannot be reached with the status 500: each is a ResponseError with its
// status (F-952).
func (e *Engine) ImagePull(ctx context.Context, reference string, auth engine.RegistryAuth) error {
	if reference == "" {
		return missing(objectImage, reference)
	}
	header, err := encodeAuth(auth)
	if err != nil {
		return unsendable("the credentials of the registry cannot be written")
	}
	ctx, c, err := e.begin(ctx, "ImagePull")
	if err != nil {
		return err
	}
	defer c.end()
	progress, err := e.client.ImagePull(ctx, reference, client.ImagePullOptions{RegistryAuth: header})
	if err != nil {
		if !c.sent() && ctx.Err() == nil {
			// The library refused the reference before it opened a
			// stream.
			return unsendable("the reference of the image is not valid")
		}
		return c.fail(ctx, err, expectation{missing: []subject{{objectImage, reference}}})
	}
	for message, err := range progress.JSONMessages(ctx) {
		if err != nil {
			return c.noAnswer(ctx, err)
		}
		if message.Error != nil {
			return &engine.ResponseError{Message: message.Error.Message}
		}
	}
	return nil
}

// ImageResolve asks the registry of a reference for the image that the
// reference names. The daemon of the server contacts the registry, and
// nothing is pulled.
func (e *Engine) ImageResolve(ctx context.Context, reference string, auth engine.RegistryAuth) (engine.Descriptor, error) {
	if reference == "" {
		return engine.Descriptor{}, missing(objectImage, reference)
	}
	header, err := encodeAuth(auth)
	if err != nil {
		return engine.Descriptor{}, unsendable("the credentials of the registry cannot be written")
	}
	ctx, c, err := e.begin(ctx, "ImageResolve")
	if err != nil {
		return engine.Descriptor{}, err
	}
	defer c.end()
	result, err := e.client.DistributionInspect(ctx, reference, client.DistributionInspectOptions{EncodedRegistryAuth: header})
	if err != nil {
		if !c.sent() && ctx.Err() == nil {
			return engine.Descriptor{}, unsendable("the reference of the image is not valid")
		}
		// The engine answers a reference that the registry does not hold
		// with the status 404 and a registry that cannot be reached with
		// the status 500, never as an image that the server lacks: the
		// answer is a ResponseError with that status (F-953).
		return engine.Descriptor{}, c.fail(ctx, err)
	}
	descriptor := engine.Descriptor{Digest: result.Descriptor.Digest.String()}
	// The engine lists platforms for an image index only, and none for a
	// single image manifest. It lists every entry of an index: an
	// attestation has the platform unknown/unknown and is left out
	// (F-953).
	for _, platform := range result.Platforms {
		if platform.OS == "" || platform.Architecture == "" || (platform.OS == noPlatform && platform.Architecture == noPlatform) {
			continue
		}
		descriptor.Platforms = append(descriptor.Platforms, platform.OS+"/"+platform.Architecture)
	}
	slices.Sort(descriptor.Platforms)
	descriptor.Platforms = slices.Compact(descriptor.Platforms)
	return descriptor, nil
}

// ImageInspect returns an image that the server holds. Its references are
// the tags and the digests under which the engine holds it, in their
// order as text.
func (e *Engine) ImageInspect(ctx context.Context, reference string) (engine.Image, error) {
	if reference == "" {
		return engine.Image{}, missing(objectImage, reference)
	}
	ctx, c, err := e.begin(ctx, "ImageInspect")
	if err != nil {
		return engine.Image{}, err
	}
	defer c.end()
	result, err := e.client.ImageInspect(ctx, reference)
	if err != nil {
		return engine.Image{}, c.fail(ctx, err, expectation{missing: []subject{{objectImage, reference}}})
	}
	inspected := engine.Image{ID: result.ID, OS: result.Os, Architecture: result.Architecture}
	inspected.References = append(inspected.References, result.RepoTags...)
	inspected.References = append(inspected.References, result.RepoDigests...)
	slices.Sort(inspected.References)
	// The engine lists the reference of an image that was pulled by digest
	// among the tags and among the digests (F-959): it is returned once.
	inspected.References = slices.Compact(inspected.References)
	if result.Config != nil {
		for path := range result.Config.Volumes {
			inspected.Volumes = append(inspected.Volumes, path)
		}
		slices.Sort(inspected.Volumes)
		inspected.Labels = maps.Clone(result.Config.Labels)
		// A health check whose test is NONE switches the check off
		// (F-954).
		if check := result.Config.Healthcheck; check != nil && len(check.Test) > 0 && check.Test[0] != healthNone {
			inspected.HealthCheck = true
			inspected.StartPeriod = check.StartPeriod > 0
		}
	}
	return inspected, nil
}

// ImageTag gives an image that the server holds a further reference. The
// library refuses a target that is no repository with a tag, or that
// names a digest, before it sends the request.
func (e *Engine) ImageTag(ctx context.Context, source, target string) error {
	if source == "" {
		return missing(objectImage, source)
	}
	ctx, c, err := e.begin(ctx, "ImageTag")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.ImageTag(ctx, client.ImageTagOptions{Source: source, Target: target}); err != nil {
		if !c.sent() && ctx.Err() == nil {
			return unsendable("the reference of the image or the tag is not valid")
		}
		// An image that the server does not hold answers 404 with the
		// message of F-785 (F-1115).
		return c.fail(ctx, err, expectation{missing: []subject{{objectImage, source}}})
	}
	return nil
}

// ImageRemove deletes an image by a reference, without force.
func (e *Engine) ImageRemove(ctx context.Context, reference string) error {
	if reference == "" {
		return missing(objectImage, reference)
	}
	ctx, c, err := e.begin(ctx, "ImageRemove")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.ImageRemove(ctx, reference, client.ImageRemoveOptions{PruneChildren: true}); err != nil {
		return c.fail(ctx, err, expectation{
			missing:   []subject{{objectImage, reference}},
			conflicts: []engine.ConflictReason{engine.ConflictInUse},
		})
	}
	return nil
}
