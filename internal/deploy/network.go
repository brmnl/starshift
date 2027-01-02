package deploy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/state"
)

// The steps of the run of a server that belong to no service.
const (
	stepNetwork = "create_network"
	stepImage   = "check_image"
)

// The sizes of the subnets of a network that starshift creates
// (docs/spec/11-networking.md, NET-001).
const (
	networkPrefixIPv4 = 24
	networkPrefixIPv6 = 64
)

// DefaultNetwork returns the name of the default network of a project and
// environment on a server (docs/spec/00-overview.md, section 4.1).
func DefaultNetwork(namespace state.Namespace) string {
	return namespace.Project() + "-" + namespace.Environment() + "-default"
}

// defaultNetwork returns what the default network of a project and
// environment is created from: a network of the driver bridge that is not
// internal, with a /24 IPv4 subnet from the address pools of the engine,
// the gateway mode nat requested for both address families and, on a
// server with IPv6, a /64 IPv6 subnet (NET-001, NET-026).
func (s *Server) defaultNetwork(namespace state.Namespace, ipv6 bool) engine.NetworkSpec {
	spec := engine.NetworkSpec{
		Name:        DefaultNetwork(namespace),
		IPv4Prefix:  networkPrefixIPv4,
		GatewayMode: engine.GatewayNAT,
	}
	if ipv6 {
		spec.IPv6Prefix = networkPrefixIPv6
	}
	// The definition hash of a network is the hash of what it is created
	// from (docs/spec/00-overview.md, section 4.4).
	text := "bridge|internal=false|ipv4=/" + strconv.Itoa(spec.IPv4Prefix) + "|ipv6=/" + strconv.Itoa(spec.IPv6Prefix) + "|gateway=" + spec.GatewayMode
	sum := sha256.Sum256([]byte(text))
	spec.Labels = map[string]string{
		LabelProject:     namespace.Project(),
		LabelEnvironment: namespace.Environment(),
		LabelOperation:   s.Operation,
		LabelHash:        "1:" + hex.EncodeToString(sum[:]),
	}
	return spec
}

// Networks is what a server holds of the networks of a project and
// environment.
type Networks struct {
	// Default is the default network of the project and environment, or
	// nil when the server holds none. A deployment creates it in its
	// prepare phase (NET-002).
	Default *engine.Network
	// Listed holds every network of the server, for the comparison with the
	// external networks of a service (NET-024).
	Listed []engine.Network
	// Findings holds what the comparison of the default network, of the
	// ingress network of the project and environment and of the edge
	// network with their options gave (NET-003), and the finding
	// name.collision for an object that has the name of the default
	// network without the labels of the project and environment (NET-002).
	// Such an object is never used, changed or removed.
	Findings []check.Finding
}

// Networks observes the networks of a project and environment on the
// server and compares them with the options that starshift creates them
// with. ipv6 states that the server has IPv6. It changes nothing.
//
// An error is an *UnknownError when the server did not answer, and an
// *exit.StructuredError for an answer of the engine that is an error.
func (s *Server) Networks(ctx context.Context, namespace state.Namespace, ipv6 bool) (Networks, error) {
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	listed, err := s.Engine.NetworkList(requestCtx, nil)
	cancel()
	switch {
	case err == nil:
	case lostServer(err):
		return Networks{}, &UnknownError{Server: s.Name, Step: stepObserve, Cause: err}
	default:
		return Networks{}, s.observation(err)
	}
	found := Networks{Listed: listed}
	name := DefaultNetwork(namespace)
	for _, network := range listed {
		owned := check.Owned(network.Labels, namespace.Project(), namespace.Environment())
		switch {
		case network.Name == ingress.EdgeNetwork && network.Labels[ingress.LabelComponent] == ingress.ComponentIngress:
			found.Findings = append(found.Findings, check.Network(s.Name, check.EdgeNetwork, network, ipv6)...)
			continue
		case network.Name == ingress.NetworkName(namespace) && owned:
			found.Findings = append(found.Findings, check.Network(s.Name, check.IngressNetwork, network, ipv6)...)
			continue
		case network.Name != name:
			continue
		}
		if !owned {
			found.Findings = append(found.Findings, check.Collision(s.Name, "network", name, network.Labels, namespace.Project(), namespace.Environment()))
			continue
		}
		held := network
		found.Default = &held
		found.Findings = append(found.Findings, check.Network(s.Name, check.DefaultNetwork, network, ipv6)...)
	}
	return found, nil
}

// observation returns the error of a request that observes the server
// and that the engine answered with an error, before anything changed.
func (s *Server) observation(err error) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Refused,
		Code:     exit.EngineRequestFailed,
		Message:  "Docker Engine on " + s.Name + " answered a request that observes the server with an error",
		Scope:    exit.Scope{Server: s.Name, Operation: s.Operation},
		Cause:    err.Error(),
		Observed: "nothing was changed on the server",
		Next: []exit.Action{
			{Action: "check the server", Command: "starshift server check --servers " + s.Name},
			{Action: "then run the command again"},
		},
	}
}

// CreateNetworks creates the default network of a project and environment
// on the server where it is missing, in the prepare phase of the first
// deployment that needs it, and leaves a network that exists unchanged
// (NET-002). ipv6 states that the server has IPv6. It returns the names
// of the networks that it created.
//
// A network that another request created in the meantime under the name
// is used when it carries the labels of the project and environment: the
// creation that a lost answer left is such a network (F-677). An error is
// an *UnknownError when the lock or the server was lost, and an
// *exit.StructuredError with exit class 1 when the creation failed:
// nothing that is being served changed.
func (s *Server) CreateNetworks(ctx context.Context, namespace state.Namespace, ipv6 bool) ([]string, error) {
	ctx = context.WithoutCancel(ctx)
	observed, err := s.Networks(ctx, namespace, ipv6)
	if err != nil {
		return nil, err
	}
	if blocking := check.Blockers(observed.Findings); len(blocking) > 0 {
		refusal := blocking[0].Refusal()
		refusal.Class, refusal.Scope.Operation = exit.Failed, s.Operation
		return nil, refusal
	}
	if observed.Default != nil {
		return nil, nil
	}
	spec := s.defaultNetwork(namespace, ipv6)
	if err := s.Lock.Check(ctx); err != nil {
		return nil, &UnknownError{Server: s.Name, Step: stepNetwork, Cause: err}
	}
	requestCtx, cancel := s.Clock.WithTimeout(ctx, requestTimeout)
	_, err = s.Engine.NetworkCreate(requestCtx, spec)
	cancel()
	var conflict *engine.ConflictError
	switch {
	case err == nil:
		return []string{spec.Name}, nil
	case lostServer(err):
		// The network may exist: the next run finds it by its labels.
		return nil, &UnknownError{Server: s.Name, Step: stepNetwork, Changed: true, Cause: err}
	case errors.As(err, &conflict) && conflict.Reason == engine.ConflictNameInUse:
		// Another request created the name since the listing. A network
		// with the labels of the project and environment is the wanted
		// one; any other holder is a collision.
		again, err := s.Networks(ctx, namespace, ipv6)
		if err != nil {
			return nil, err
		}
		if again.Default != nil && len(check.Blockers(again.Findings)) == 0 {
			return nil, nil
		}
	}
	return nil, &exit.StructuredError{
		Class:    exit.Failed,
		Code:     exit.NetworkCreateFailed,
		Message:  "the network " + spec.Name + " could not be created on " + s.Name,
		Scope:    exit.Scope{Server: s.Name, Operation: s.Operation},
		Cause:    err.Error(),
		Observed: "no service was touched on the server; what is being served did not change",
		Next: []exit.Action{
			{Action: "correct the cause, such as exhausted address pools of the Docker Engine of the server"},
			{Action: "then deploy again: networks that exist are used again", Command: "starshift deploy"},
		},
	}
}
