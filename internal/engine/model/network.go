package model

import (
	"cmp"
	"context"
	"slices"

	"github.com/brmnl/starshift/internal/engine"
)

// network is one network of the model.
type network struct {
	id       string
	name     string
	seq      int
	labels   map[string]string
	internal bool
}

// findNetwork returns the network with an identifier or, for the networks
// of a container that is created, with a name.
func (s *Server) findNetwork(nameOrID string) (*network, bool) {
	if n, ok := s.networks[nameOrID]; ok {
		return n, true
	}
	for _, n := range s.networks {
		if n.name == nameOrID {
			return n, true
		}
	}
	return nil, false
}

// NetworkCreate creates a network.
func (s *Server) NetworkCreate(ctx context.Context, spec engine.NetworkSpec) (string, error) {
	if err := s.enter(ctx, "NetworkCreate"); err != nil {
		return "", err
	}
	defer s.mu.Unlock()
	// An empty name is refused (F-725) with the status 400 (F-787).
	if spec.Name == "" {
		return "", &engine.ResponseError{Status: 400, Message: "invalid name: name is empty"}
	}
	// The name of an existing network answers 409 (F-677).
	if _, exists := s.findNetwork(spec.Name); exists {
		return "", &engine.ConflictError{Reason: engine.ConflictNameInUse, Message: "network with name " + spec.Name + " already exists"}
	}
	n := &network{id: s.newID("network"), name: spec.Name, seq: s.seq, labels: copyLabels(spec.Labels), internal: spec.Internal}
	s.networks[n.id] = n
	return n.id, nil
}

// NetworkList returns the networks that carry the labels, in the order of
// their creation.
func (s *Server) NetworkList(ctx context.Context, labels map[string]string) ([]engine.Network, error) {
	if err := s.enter(ctx, "NetworkList"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	var found []*network
	for _, n := range s.networks {
		if matches(n.labels, labels) {
			found = append(found, n)
		}
	}
	slices.SortFunc(found, func(a, b *network) int { return cmp.Compare(a.seq, b.seq) })
	networks := make([]engine.Network, 0, len(found))
	for _, n := range found {
		networks = append(networks, engine.Network{ID: n.id, Name: n.name, Labels: copyLabels(n.labels), Internal: n.internal})
	}
	return networks, nil
}

// NetworkConnect attaches a container to a network.
func (s *Server) NetworkConnect(ctx context.Context, networkID, containerID string) error {
	const request = "NetworkConnect"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// The container is looked up first: an unknown container answers 404
	// whether or not the network exists (F-746).
	c, ok := s.lookup(containerID)
	if !ok {
		return missing(containerID)
	}
	n, ok := s.networks[networkID]
	if !ok {
		// An unknown network answers 404 when the container runs (F-747).
		if c.state == engine.StateRunning {
			return &engine.NotFoundError{Kind: engine.KindNetwork, ID: networkID}
		}
		// When the container does not run, the answer is 200 and the
		// container keeps an entry under the identifier that the request
		// gave (F-748). Its start then fails (F-780).
		if _, noted := c.absent[networkID]; !noted {
			c.absent[networkID] = engine.Attachment{}
		}
		return nil
	}
	if _, attached := c.networks[n.id]; attached {
		// A container that runs and is attached already answers 403 and
		// keeps its settings; for a stopped container the answer is 200
		// with no change (F-679).
		if c.state == engine.StateRunning {
			return &engine.ResponseError{Status: 403, Message: "endpoint with name " + c.name + " already exists in network " + n.name}
		}
		return nil
	}
	// A container can be attached to a further network after its
	// creation (F-175). The request gives no alias.
	c.networks[n.id] = engine.Attachment{}
	return nil
}

// NetworkDisconnect detaches a container from a network.
func (s *Server) NetworkDisconnect(ctx context.Context, networkID, containerID string) error {
	if err := s.enter(ctx, "NetworkDisconnect"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown network or container answers 404; a container that is
	// not attached answers 500 (F-680). The container is looked up first
	// (F-788).
	c, ok := s.lookup(containerID)
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindContainer, ID: containerID}
	}
	n, ok := s.networks[networkID]
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindNetwork, ID: networkID}
	}
	if _, attached := c.networks[n.id]; !attached {
		return &engine.ResponseError{Status: 500, Message: "container " + c.id + " is not connected to network " + n.name}
	}
	delete(c.networks, n.id)
	return nil
}

// NetworkRemove removes a network.
func (s *Server) NetworkRemove(ctx context.Context, id string) error {
	const request = "NetworkRemove"
	if err := s.enter(ctx, request); err != nil {
		return err
	}
	defer s.mu.Unlock()
	// An unknown network answers 404 (F-678).
	n, ok := s.networks[id]
	if !ok {
		return &engine.NotFoundError{Kind: engine.KindNetwork, ID: id}
	}
	var stopped []*container
	for _, c := range s.containers {
		if _, attached := c.networks[n.id]; !attached {
			continue
		}
		// A network with active endpoints answers 403 (F-678).
		if c.state == engine.StateRunning {
			return &engine.ResponseError{Status: 403, Message: "error while removing network: network " + n.name + " has active endpoints"}
		}
		// The facts cover a container that was never started. One that
		// has run and one that restarts are not modelled.
		if c.state != engine.StateCreated {
			return &NotModelledError{Request: request, Case: "a container in the state " + string(c.state) + " is attached to the network"}
		}
		stopped = append(stopped, c)
	}
	// A network to which only containers that were never started are
	// attached is removed. Each of them keeps its entry under the name of
	// the network, and its start then fails (F-789, F-780).
	for _, c := range stopped {
		c.absent[n.name] = c.networks[n.id]
		delete(c.networks, n.id)
	}
	delete(s.networks, n.id)
	return nil
}
