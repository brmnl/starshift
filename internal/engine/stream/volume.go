package stream

import (
	"context"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// VolumeCreate creates a volume, or returns the volume that has the name.
func (e *Engine) VolumeCreate(ctx context.Context, spec engine.VolumeSpec) (engine.Volume, error) {
	ctx, c, err := e.begin(ctx, "VolumeCreate")
	if err != nil {
		return engine.Volume{}, err
	}
	defer c.end()
	result, err := e.client.VolumeCreate(ctx, client.VolumeCreateOptions{Name: spec.Name, Labels: spec.Labels})
	if err != nil {
		return engine.Volume{}, c.fail(ctx, err)
	}
	return engine.Volume{Name: result.Volume.Name, Labels: result.Volume.Labels}, nil
}

// VolumeInspect returns one volume.
func (e *Engine) VolumeInspect(ctx context.Context, name string) (engine.Volume, error) {
	if name == "" {
		return engine.Volume{}, missing(objectVolume, name)
	}
	ctx, c, err := e.begin(ctx, "VolumeInspect")
	if err != nil {
		return engine.Volume{}, err
	}
	defer c.end()
	result, err := e.client.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	if err != nil {
		return engine.Volume{}, c.fail(ctx, err, expectation{missing: []subject{{objectVolume, name}}})
	}
	return engine.Volume{Name: result.Volume.Name, Labels: result.Volume.Labels}, nil
}

// VolumeList returns the volumes that carry the labels.
func (e *Engine) VolumeList(ctx context.Context, labels map[string]string) ([]engine.Volume, error) {
	ctx, c, err := e.begin(ctx, "VolumeList")
	if err != nil {
		return nil, err
	}
	defer c.end()
	result, err := e.client.VolumeList(ctx, client.VolumeListOptions{Filters: labelFilters(labels)})
	if err != nil {
		return nil, c.fail(ctx, err)
	}
	volumes := make([]engine.Volume, 0, len(result.Items))
	for _, item := range result.Items {
		volumes = append(volumes, engine.Volume{Name: item.Name, Labels: item.Labels})
	}
	return volumes, nil
}

// VolumeSizes returns the size of every volume for which the engine
// reports one. The engine states -1 for a volume without a size.
func (e *Engine) VolumeSizes(ctx context.Context) (map[string]int64, error) {
	ctx, c, err := e.begin(ctx, "VolumeSizes")
	if err != nil {
		return nil, err
	}
	defer c.end()
	result, err := e.client.DiskUsage(ctx, client.DiskUsageOptions{Volumes: true, Verbose: true})
	if err != nil {
		return nil, c.fail(ctx, err)
	}
	sizes := make(map[string]int64, len(result.Volumes.Items))
	for _, item := range result.Volumes.Items {
		if item.UsageData != nil && item.UsageData.Size >= 0 {
			sizes[item.Name] = item.UsageData.Size
		}
	}
	return sizes, nil
}

// VolumeRemove deletes a volume by its name, without force.
func (e *Engine) VolumeRemove(ctx context.Context, name string) error {
	if name == "" {
		return missing(objectVolume, name)
	}
	ctx, c, err := e.begin(ctx, "VolumeRemove")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.VolumeRemove(ctx, name, client.VolumeRemoveOptions{}); err != nil {
		return c.fail(ctx, err, expectation{
			missing:   []subject{{objectVolume, name}},
			conflicts: []engine.ConflictReason{engine.ConflictInUse},
		})
	}
	return nil
}
