package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/inventory"
)

// A server that the command did not select is connected to when the
// operation asks for it, once, and the error of its contact is returned as
// it is.
//
// Spec: DAT-044
func TestReach_FurtherServer(t *testing.T) {
	ctx := context.Background()
	refused := &exit.StructuredError{Class: exit.Refused, Code: exit.SSHIdentitySecretUnsupported, Message: "the server web2 has an identity from a secret"}
	r := newReach(nil)
	var asked []string
	r.further = func(_ context.Context, server inventory.Server) (*contact, error) {
		asked = append(asked, server.Name)
		return &contact{server: server, err: refused}, nil
	}
	for range 2 {
		var structured *exit.StructuredError
		if _, err := r.Server(ctx, inventory.Server{Name: "web2"}); !errors.As(err, &structured) || structured != refused {
			t.Errorf("Server: got error %v, want the error of the contact", err)
		}
	}
	if len(asked) != 1 {
		t.Errorf("connections: got %q, want one to web2", asked)
	}
	if err := r.close(); err != nil {
		t.Errorf("close: got error %v, want none", err)
	}
	if _, err := r.Server(ctx, inventory.Server{Name: "web3"}); err == nil || len(asked) != 1 {
		t.Errorf("Server after close: got error %v and the connections %q, want an error and no further one", err, asked)
	}
}

// A server that the command did not connect to has no link: the error of
// its contact is returned as it is, and nothing is sent.
func TestReach_ServerWithoutAConnection(t *testing.T) {
	ctx := context.Background()
	refused := &exit.StructuredError{Class: exit.Refused, Code: exit.SSHRefused, Message: "the server web2 refused the connection"}
	r := newReach([]*contact{
		{server: inventory.Server{Name: "web2"}, err: refused},
		{server: inventory.Server{Name: "web3"}, stopped: true},
	})
	_, err := r.Server(ctx, inventory.Server{Name: "web2"})
	var structured *exit.StructuredError
	if !errors.As(err, &structured) || structured != refused {
		t.Errorf("Server of a refused server: got error %v, want the error of its contact", err)
	}
	if _, err := r.Server(ctx, inventory.Server{Name: "web3"}); err == nil || errors.As(err, &structured) {
		t.Errorf("Server of a server whose connection was not established: got error %v, want an error that is no structured error", err)
	}
	if _, err := r.Server(ctx, inventory.Server{Name: "web9"}); err == nil {
		t.Errorf("Server of a server that was not selected: got no error, want one")
	}
	if err := r.close(); err != nil {
		t.Errorf("close: got error %v, want none", err)
	}
	if _, err := r.Server(ctx, inventory.Server{Name: "web2"}); err == nil || errors.As(err, &structured) {
		t.Errorf("Server after close: got error %v, want the error of a closed reach", err)
	}
}
