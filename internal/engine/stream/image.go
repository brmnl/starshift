package stream

import (
	"context"
	"slices"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// ImagePull pulls an image by a reference. The engine answers when the
// pull begins and reports its progress, and its failure, as a stream of
// messages; the request ends when that stream has ended. A failure that
// the engine reports in the stream has no status of its own and is a
// ResponseError without one.
func (e *Engine) ImagePull(ctx context.Context, reference string) error {
	if reference == "" {
		return missing(objectImage, reference)
	}
	ctx, c, err := e.begin(ctx, "ImagePull")
	if err != nil {
		return err
	}
	defer c.end()
	progress, err := e.client.ImagePull(ctx, reference, client.ImagePullOptions{})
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
	inspected := engine.Image{ID: result.ID}
	inspected.References = append(inspected.References, result.RepoTags...)
	inspected.References = append(inspected.References, result.RepoDigests...)
	slices.Sort(inspected.References)
	if result.Config != nil {
		for path := range result.Config.Volumes {
			inspected.Volumes = append(inspected.Volumes, path)
		}
		slices.Sort(inspected.Volumes)
	}
	return inspected, nil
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
