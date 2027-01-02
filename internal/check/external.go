package check

import (
	"github.com/brmnl/starshift/internal/engine"
)

// labelComponent is the label of the objects of the shared ingress
// (docs/spec/00-overview.md, section 4.4), and componentIngress its value
// for the edge network.
const (
	labelComponent   = "dev.starshift.component"
	componentIngress = "ingress"
)

// driverBridge and scopeLocal are the driver and the scope of a network that
// a container of starshift can join.
const (
	driverBridge = "bridge"
	scopeLocal   = "local"
)

// ExternalNetworks returns a finding for each external network of a service
// or a task that its container cannot be attached to
// (docs/spec/11-networking.md, NET-024): one that the server does not hold,
// one that is no local network of the driver bridge, and the edge network or the ingress network
// of any project. names are the external networks, and listed are all the
// networks of the server. An external network is never created, changed or
// removed.
func ExternalNetworks(server, service string, names []string, listed []engine.Network) []Finding {
	var findings []Finding
	for _, name := range names {
		if finding := externalNetwork(server, name, listed); finding != nil {
			finding.Service = service
			findings = append(findings, *finding)
		}
	}
	return findings
}

// externalNetwork returns the finding of one external network, or nil.
func externalNetwork(server, name string, listed []engine.Network) *Finding {
	const expected = "every network under network.external exists on each server of the service, is a local network of the driver bridge and is no network of the shared ingress"
	held := false
	for _, network := range listed {
		if network.Name != name {
			continue
		}
		held = true
		switch {
		case ofIngress(network):
			f := fail(NetExternalReserved, server,
				"the external network "+name+" on "+server+" belongs to the shared ingress, "+owner(network), expected,
				"remove "+name+" from network.external; a service receives requests from the ingress through its routes")
			return &f
		case network.Driver != driverBridge || network.Scope != scopeLocal:
			f := fail(NetExternalUnsupported, server,
				"the external network "+name+" on "+server+" has the driver "+network.Driver+" and the scope "+network.Scope, expected,
				"name a local network with the driver bridge under network.external, or remove the entry "+name)
			return &f
		}
	}
	if held {
		return nil
	}
	f := fail(NetExternalMissing, server,
		"the external network "+name+" does not exist on "+server, expected,
		"create the network "+name+" on "+server+", for example with docker network create "+name+", or remove the entry from network.external; starshift creates no external network")
	return &f
}

// ofIngress reports whether a network is the edge network or the ingress
// network of a project and environment.
func ofIngress(network engine.Network) bool {
	project, environment := network.Labels[labelProject], network.Labels[labelEnvironment]
	return network.Labels[labelComponent] == componentIngress ||
		project != "" && environment != "" && network.Name == project+"-"+environment+"-ingress"
}

// owner names what a network of the shared ingress is.
func owner(network engine.Network) string {
	if project, environment := network.Labels[labelProject], network.Labels[labelEnvironment]; project != "" && environment != "" {
		return "as the ingress network of the project " + project + ", environment " + environment
	}
	return "as its edge network"
}
