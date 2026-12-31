package stream

import (
	"context"

	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// NetworkCreate creates a network and returns its identifier.
func (e *Engine) NetworkCreate(ctx context.Context, spec engine.NetworkSpec) (string, error) {
	ctx, c, err := e.begin(ctx, "NetworkCreate")
	if err != nil {
		return "", err
	}
	defer c.end()
	result, err := e.client.NetworkCreate(ctx, spec.Name, client.NetworkCreateOptions{Labels: spec.Labels, Internal: spec.Internal})
	if err != nil {
		return "", c.fail(ctx, err, expectation{conflicts: []engine.ConflictReason{engine.ConflictNameInUse}})
	}
	return result.ID, nil
}

// NetworkList returns the networks that carry the labels.
func (e *Engine) NetworkList(ctx context.Context, labels map[string]string) ([]engine.Network, error) {
	ctx, c, err := e.begin(ctx, "NetworkList")
	if err != nil {
		return nil, err
	}
	defer c.end()
	result, err := e.client.NetworkList(ctx, client.NetworkListOptions{Filters: labelFilters(labels)})
	if err != nil {
		return nil, c.fail(ctx, err)
	}
	networks := make([]engine.Network, 0, len(result.Items))
	for _, item := range result.Items {
		networks = append(networks, engine.Network{ID: item.ID, Name: item.Name, Labels: item.Labels, Internal: item.Internal})
	}
	return networks, nil
}

// NetworkConnect attaches a container to a network. The request states no
// settings of the endpoint.
func (e *Engine) NetworkConnect(ctx context.Context, network, container string) error {
	if container == "" {
		return missing(objectContainer, container)
	}
	if network == "" {
		return missing(objectNetwork, network)
	}
	ctx, c, err := e.begin(ctx, "NetworkConnect")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.NetworkConnect(ctx, network, client.NetworkConnectOptions{Container: container}); err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectContainer, container}, {objectNetwork, network}}})
	}
	return nil
}

// NetworkDisconnect detaches a container from a network, without force.
func (e *Engine) NetworkDisconnect(ctx context.Context, network, container string) error {
	if network == "" {
		return missing(objectNetwork, network)
	}
	if container == "" {
		return missing(objectContainer, container)
	}
	ctx, c, err := e.begin(ctx, "NetworkDisconnect")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.NetworkDisconnect(ctx, network, client.NetworkDisconnectOptions{Container: container}); err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectNetwork, network}, {objectContainer, container}}})
	}
	return nil
}

// NetworkRemove removes a network.
func (e *Engine) NetworkRemove(ctx context.Context, id string) error {
	if id == "" {
		return missing(objectNetwork, id)
	}
	ctx, c, err := e.begin(ctx, "NetworkRemove")
	if err != nil {
		return err
	}
	defer c.end()
	if _, err := e.client.NetworkRemove(ctx, id, client.NetworkRemoveOptions{}); err != nil {
		return c.fail(ctx, err, expectation{missing: []subject{{objectNetwork, id}}})
	}
	return nil
}
