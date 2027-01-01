package check

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
)

// The labels by which the owner of an object is known
// (docs/spec/00-overview.md, section 4.4).
const (
	labelProject     = "dev.starshift.project"
	labelEnvironment = "dev.starshift.environment"
)

// Collision returns the finding of an object that holds a name which a
// command needs and that does not carry the labels of the project and
// environment (docs/spec/14-operations.md, OPR-023, name.collision). kind
// names the kind of the object, such as "network". Where the object
// carries the labels of another project and environment, the finding
// names that pair and the pair of the invocation. The object is never
// taken over, changed or removed.
func Collision(server, kind, name string, labels map[string]string, project, environment string) Finding {
	observed := "the " + kind + " " + name + " on " + server + " carries no labels of starshift"
	if owner, other := labels[labelProject], labels[labelEnvironment]; owner != "" || other != "" {
		observed = "the " + kind + " " + name + " on " + server + " belongs to the project " + owner + ", environment " + other +
			", and the command needs the name for the project " + project + ", environment " + environment
	}
	return fail(NameCollision, server, observed,
		"the name "+name+" is free, or held by an object with the labels of the project "+project+", environment "+environment,
		"remove or rename the "+kind+" "+name+" on the server, or choose project and environment names that do not join to the same name; the object is never taken over")
}

// Owned reports whether labels are those of the project and environment.
func Owned(labels map[string]string, project, environment string) bool {
	return labels[labelProject] == project && labels[labelEnvironment] == environment
}

// DefaultNetwork compares the default network of a project and
// environment, which carries its labels, with the options that
// docs/spec/11-networking.md, NET-001, states for it (NET-003). ipv6
// states that the server has IPv6. A network is never created again or
// changed: the remedy is to remove what uses it and to create it anew.
//
// It returns no finding for a network that has its options.
func DefaultNetwork(server string, network engine.Network, ipv6 bool) []Finding {
	const expected = "a bridge network that is not internal, with one /24 IPv4 subnet, the gateway mode nat for both address families and, on a server with IPv6, one /64 IPv6 subnet"
	remedy := "remove what uses the network with starshift remove and deploy again, so that the network is created anew; a network is never changed"
	var findings []Finding

	var modes []string
	for _, family := range [][2]string{{"IPv4", network.GatewayModeIPv4}, {"IPv6", network.GatewayModeIPv6}} {
		if mode := family[1]; mode != "" && mode != engine.GatewayNAT {
			modes = append(modes, mode+" for "+family[0])
		}
	}
	if len(modes) > 0 {
		findings = append(findings, fail(NetGatewayMode, server,
			"the network "+network.Name+" on "+server+" has the gateway mode "+strings.Join(modes, " and ")+", and nat is needed", expected, remedy))
	}
	if ipv6 && !network.IPv6 {
		findings = append(findings, Finding{
			ID: NetIPv6Mismatch, Result: Warn, Server: server,
			Observed:    "the network " + network.Name + " on " + server + " has no IPv6, and the server has IPv6",
			Expected:    expected,
			Remediation: remedy,
		})
	}
	var differs []string
	if network.Driver != "" && network.Driver != "bridge" {
		differs = append(differs, "the driver is "+network.Driver)
	}
	if network.Internal {
		differs = append(differs, "the network is internal")
	}
	if network.GatewayModeIPv4 == "" || network.GatewayModeIPv6 == "" {
		differs = append(differs, "it states no gateway mode for an address family, so that the default of the daemon applies")
	}
	if len(network.Subnets) > 0 && !hasPrefix(network.Subnets, false, 24) {
		differs = append(differs, "its IPv4 subnet is no /24")
	}
	if network.IPv6 && !hasPrefix(network.Subnets, true, 64) {
		differs = append(differs, "its IPv6 subnet is no /64")
	}
	if len(differs) > 0 {
		findings = append(findings, Finding{
			ID: NetOptionsDiffer, Result: Warn, Server: server,
			Observed:    "the network " + network.Name + " on " + server + " differs from the options of starshift: " + strings.Join(differs, "; "),
			Expected:    expected,
			Remediation: remedy,
		})
	}
	return findings
}

// hasPrefix reports whether the subnets hold one of the address family
// with the given length of its prefix.
func hasPrefix(subnets []string, six bool, bits int) bool {
	for _, subnet := range subnets {
		prefix, err := netip.ParsePrefix(subnet)
		if err == nil && prefix.Addr().Is6() == six && prefix.Bits() == bits {
			return true
		}
	}
	return false
}

// Firewall returns the finding of the firewall backend that the engine of
// a server reports (docs/spec/11-networking.md, NET-032), or nil for the
// backend iptables, which is supported. The backend nftables is a
// warning, and so is a report that names no backend or one that is not
// known: isolation and port publishing cannot be relied on then. The
// operation continues in both cases. starshift changes no backend and no
// rule (NET-033).
func Firewall(server string, info engine.Info) *Finding {
	switch backend := info.FirewallBackend; backend {
	case "iptables":
		return nil
	case "nftables":
		f := warn(NetFirewallExperimental, server,
			"the engine of "+server+" manages its firewall rules with the backend nftables, on which the separation of the networks and the confinement of published ports are not verified",
			"the backend iptables", "no action is needed; starshift changes no firewall backend")
		return &f
	default:
		observed := "the engine of " + server + " reports no firewall backend"
		if backend != "" {
			observed = "the engine of " + server + " reports the firewall backend " + strconv.Quote(backend) + ", which starshift does not know"
		}
		f := warn(NetFirewallNone, server,
			observed+": the backend could not be determined, and the separation of the networks and the confinement of published ports cannot be relied on",
			"the backend iptables",
			"check the firewall management of Docker Engine on the server; starshift changes no firewall rule, and where whoever operates the server supplies the rules, the server entry states it with allow_unmanaged_firewall: true")
		return &f
	}
}

// NoIPv6 returns the fact that a server has no IPv6, so that its networks
// are created with IPv4 only (docs/spec/11-networking.md, NET-027). The
// operation continues.
func NoIPv6(server string) Finding {
	return Finding{
		ID: NetIPv6KernelDisabled, Result: Pass, Server: server,
		Observed: "the kernel of " + server + " provides no IPv6: networks are created with IPv4 only",
		Expected: "no requirement",
	}
}
