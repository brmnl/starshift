package check

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/script"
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

// NetworkKind is a kind of network that starshift creates
// (docs/spec/11-networking.md, NET-001).
type NetworkKind int

// The kinds of network: the default network and the ingress network of a
// project and environment, and the edge network of the ingress.
const (
	DefaultNetwork NetworkKind = iota
	IngressNetwork
	EdgeNetwork
)

// expected states what a network of the kind is.
func (k NetworkKind) expected() string {
	const subnets = "one /24 IPv4 subnet and, on a server with IPv6, one /64 IPv6 subnet"
	if k == IngressNetwork {
		return "an internal bridge network without a stated gateway mode, with " + subnets
	}
	return "a bridge network that is not internal, with the gateway mode nat for both address families, " + subnets
}

// remedy states how a network of the kind is created anew.
func (k NetworkKind) remedy() string {
	if k == EdgeNetwork {
		return "remove the ingress with starshift ingress remove and deploy again, so that the network is created anew; a network is never changed"
	}
	return "remove what uses the network with starshift remove and deploy again, so that the network is created anew; a network is never changed"
}

// Network compares a network of starshift, which carries the labels of
// its owner, with the options that docs/spec/11-networking.md, NET-001,
// states for its kind (NET-003). ipv6 states that the server has IPv6. A
// network is never created again or changed: the remedy is to remove what
// uses it and to create it anew.
//
// It returns no finding for a network that has its options.
func Network(server string, kind NetworkKind, network engine.Network, ipv6 bool) []Finding {
	expected, remedy := kind.expected(), kind.remedy()
	var findings []Finding

	var modes []string
	for _, family := range [][2]string{{"IPv4", network.GatewayModeIPv4}, {"IPv6", network.GatewayModeIPv6}} {
		if mode := family[1]; mode != "" && mode != engine.GatewayNAT {
			modes = append(modes, mode+" for "+family[0])
		}
	}
	if kind == IngressNetwork && !network.Internal {
		findings = append(findings, fail(NetIngressNotInternal, server,
			"the ingress network "+network.Name+" on "+server+" is not internal", expected, remedy))
	}
	if kind != IngressNetwork && len(modes) > 0 {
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
	if kind != IngressNetwork && network.Internal {
		differs = append(differs, "the network is internal")
	}
	switch stated := network.GatewayModeIPv4 != "" || network.GatewayModeIPv6 != ""; {
	case kind == IngressNetwork && stated:
		differs = append(differs, "it states a gateway mode")
	case kind != IngressNetwork && (network.GatewayModeIPv4 == "" || network.GatewayModeIPv6 == ""):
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

// OptionAllowRouteHazard is the option that lowers the finding of
// RouteHazard to a warning, as the command line writes it.
const OptionAllowRouteHazard = "--allow-ipv6-route-hazard"

// RouteHazard returns the finding of an IPv6 default route that comes
// from a router advertisement on an interface whose setting accept_ra is
// 1 (docs/spec/11-networking.md, NET-036), or nil where no interface has
// one. Docker Engine switches IPv6 forwarding on for a network with IPv6,
// and the kernel then removes such a route and takes no other.
//
// creates states that the operation creates a network on the server. The
// finding then blocks when the loss of the route can cut the server off:
// it has no IPv4 default route, or the connection reached it over IPv6 or
// over a family that is not known. allowed states that the option
// OptionAllowRouteHazard was given, which makes it a warning that names
// the option.
func RouteHazard(server string, routes script.Routes, creates, allowed bool) *Finding {
	var at, names []string
	for _, route := range routes.Advertised {
		if route.AcceptRA != "1" {
			continue
		}
		at = append(at, "the interface "+route.Interface+" (accept_ra is 1, forwarding is "+route.Forwarding+")")
		names = append(names, route.Interface)
	}
	if len(at) == 0 {
		return nil
	}
	remedy := "set accept_ra to 2 for " + strings.Join(names, " and ") + " on the server, or configure the IPv6 default route statically; starshift changes neither"
	observed := "the IPv6 default route of " + server + " comes from a router advertisement on " + strings.Join(at, " and ") +
		", and is lost when Docker Engine switches IPv6 forwarding on for a network with IPv6"
	reason := ""
	switch {
	case !routes.IPv4:
		reason = "the server has no IPv4 default route"
	case routes.Family == script.FamilyIPv6:
		reason = "the SSH connection reaches the server over IPv6"
	case routes.Family != script.FamilyIPv4:
		reason = "the server does not state over which address family the SSH connection reaches it"
	}
	const expected = "an IPv6 default route that stays when IPv6 forwarding is on"
	if creates && reason != "" && !allowed {
		f := fail(NetIPv6RouteHazard, server, observed+"; the command would create a network, and "+reason, expected,
			remedy+". The option "+OptionAllowRouteHazard+" lowers this finding to a warning for one invocation")
		return &f
	}
	if creates && reason != "" {
		observed += "; " + reason + ", and the option " + OptionAllowRouteHazard + " lowers this finding to a warning"
	}
	f := warn(NetIPv6RouteHazard, server, observed+". To keep the route, "+remedy, expected, remedy)
	return &f
}
