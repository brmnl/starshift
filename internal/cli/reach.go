package cli

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/brmnl/starshift/internal/engine/stream"
	"github.com/brmnl/starshift/internal/inventory"
	operations "github.com/brmnl/starshift/internal/operation"
	runner "github.com/brmnl/starshift/internal/remote"
)

// reach is the way of an operation to the servers of an invocation: the
// operations.Reach of a command that changes servers. For a server of the
// inventory it gives the operation the Docker Engine of the server over
// the shared connection that the command opened, the runner of the fixed
// scripts on the same connection, the account and the state directory.
//
// It lies in this package because it joins what only a command holds: the
// connections of the invocation, which connect opened and the remote of
// the command closes, with the two packages that work over a connection.
// A command creates one reach after connect and closes it before it
// closes its connections.
//
// The account of a link is the account that the configuration names for
// the server. Where the configuration names none, the SSH configuration
// of the operator determines the account (HST-005), and the link states
// none.
type reach struct {
	contacts map[string]*contact
	// further opens the connection to a server of the inventory that the
	// command did not select, when the operation asks for it. It is nil
	// for a command whose operation needs no such server.
	further func(ctx context.Context, server inventory.Server) (*contact, error)

	mu      sync.Mutex
	links   map[string]operations.Link
	engines []*stream.Engine
	closed  bool
}

var _ operations.Reach = (*reach)(nil)

// newReach returns the reach of the servers that connect returned.
func newReach(contacts []*contact) *reach {
	r := &reach{contacts: map[string]*contact{}, links: map[string]operations.Link{}}
	for _, c := range contacts {
		r.contacts[c.server.Name] = c
	}
	return r
}

// Server returns the server as an operation reaches it. A server whose
// connection was not opened is an error: the structured error of its
// contact where it has one, which the operation reports as it is. It
// sends no request: the first request of the operation does. For a server
// that the command did not select it first opens the connection, where the
// command permits it.
func (r *reach) Server(ctx context.Context, server inventory.Server) (operations.Link, error) {
	if err := r.extend(ctx, server); err != nil {
		return operations.Link{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return operations.Link{}, fmt.Errorf("the connections to the server %s are closed", server.Name)
	}
	if link, known := r.links[server.Name]; known {
		return link, nil
	}
	c, selected := r.contacts[server.Name]
	switch {
	case !selected:
		return operations.Link{}, fmt.Errorf("the server %s is none of the servers that the command connected to", server.Name)
	case c.err != nil:
		return operations.Link{}, c.err
	case c.connection == nil:
		// The work of the invocation ended before the connection was
		// established. The operation reports that end itself.
		return operations.Link{}, fmt.Errorf("the connection to the server %s was not established", server.Name)
	}
	scripts, err := runner.New(c.connection)
	if err != nil {
		return operations.Link{}, err
	}
	docker, err := stream.New(stream.Over(c.connection))
	if err != nil {
		return operations.Link{}, fmt.Errorf("prepare the client of the Docker Engine of the server %s: %w", server.Name, err)
	}
	link := operations.Link{Engine: docker, Runner: scripts, Account: c.server.User, Forward: c.connection}
	r.links[server.Name] = link
	r.engines = append(r.engines, docker)
	return link, nil
}

// extend opens the connection to a server that the command did not select.
// The connections to several servers are opened at the same time, so the
// reach is not locked meanwhile.
func (r *reach) extend(ctx context.Context, server inventory.Server) error {
	r.mu.Lock()
	_, known := r.contacts[server.Name]
	needed := !known && !r.closed && r.further != nil
	r.mu.Unlock()
	if !needed {
		return nil
	}
	c, err := r.further(ctx, server)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.contacts[server.Name] = c
	return nil
}

// close ends the engine streams of every server. The command calls it
// when the operation has returned, before it closes its connections.
func (r *reach) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	var problems []error
	for _, docker := range r.engines {
		problems = append(problems, docker.Close())
	}
	r.engines = nil
	return errors.Join(problems...)
}
