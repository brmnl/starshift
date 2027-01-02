package stream

import (
	"context"
	"net/netip"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/brmnl/starshift/internal/engine"
)

// The options of the driver bridge that state the gateway mode of a
// network for each address family (F-559).
const (
	optionGatewayModeIPv4 = "com.docker.network.bridge.gateway_mode_ipv4"
	optionGatewayModeIPv6 = "com.docker.network.bridge.gateway_mode_ipv6"
	driverBridge          = "bridge"
)

// networkOptions returns the request that creates a network of a
// specification: a network of the driver bridge. A subnet is asked for by
// its size alone, as the unspecified address with the length of the
// prefix, which the engine fills from its address pools (F-171, F-955).
func networkOptions(spec engine.NetworkSpec) client.NetworkCreateOptions {
	options := client.NetworkCreateOptions{Driver: driverBridge, Labels: spec.Labels, Internal: spec.Internal}
	var pools []network.IPAMConfig
	if spec.IPv4Prefix > 0 {
		pools = append(pools, network.IPAMConfig{Subnet: netip.PrefixFrom(netip.IPv4Unspecified(), spec.IPv4Prefix)})
	}
	if spec.IPv6Prefix > 0 {
		enabled := true
		options.EnableIPv6 = &enabled
		pools = append(pools, network.IPAMConfig{Subnet: netip.PrefixFrom(netip.IPv6Unspecified(), spec.IPv6Prefix)})
	}
	if len(pools) > 0 {
		options.IPAM = &network.IPAM{Config: pools}
	}
	if spec.GatewayMode != "" {
		options.Options = map[string]string{optionGatewayModeIPv4: spec.GatewayMode, optionGatewayModeIPv6: spec.GatewayMode}
	}
	return options
}

// NetworkCreate creates a network and returns its identifier.
func (e *Engine) NetworkCreate(ctx context.Context, spec engine.NetworkSpec) (string, error) {
	ctx, c, err := e.begin(ctx, "NetworkCreate")
	if err != nil {
		return "", err
	}
	defer c.end()
	result, err := e.client.NetworkCreate(ctx, spec.Name, networkOptions(spec))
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
		listed := engine.Network{
			ID:              item.ID,
			Name:            item.Name,
			Labels:          item.Labels,
			Internal:        item.Internal,
			Driver:          item.Driver,
			Scope:           item.Scope,
			IPv6:            item.EnableIPv6,
			GatewayModeIPv4: item.Options[optionGatewayModeIPv4],
			GatewayModeIPv6: item.Options[optionGatewayModeIPv6],
		}
		for _, pool := range item.IPAM.Config {
			if pool.Subnet.IsValid() {
				listed.Subnets = append(listed.Subnets, pool.Subnet.String())
			}
		}
		networks = append(networks, listed)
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
