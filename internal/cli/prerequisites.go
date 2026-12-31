package cli

import (
	"context"
	"errors"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/transport"
)

// operation states which parts of an operation a command runs. Each part
// needs programs on the operator machine, and only the parts of the
// operation that is being run are checked
// (docs/spec/17-distribution-and-compatibility.md, DST-017 and DST-018).
type operation struct {
	// servers states that the command contacts a server, which needs the
	// OpenSSH client.
	servers bool
}

// prerequisites is what the check of the prerequisites of an operation
// found on the operator machine.
type prerequisites struct {
	// client is the OpenSSH client of an operation that contacts a
	// server.
	client transport.Client
}

// neededForServers states the part of an operation that needs the
// OpenSSH client.
const neededForServers = "the command contacts servers, which needs the OpenSSH client"

// checkPrerequisites checks the prerequisites of the operation that a
// command runs, and of no other. A command calls it after its
// configuration was validated and before it contacts a server, and has
// changed nothing by then.
//
// It returns one declared error for each prerequisite that is missing or
// too old, each with the exit class 4: ssh.client_missing and
// ssh.client_unsupported for the OpenSSH client. Each names the program,
// the version found if any, the version needed and the part of the
// operation that needs the program. The error that is returned beside
// them is none of a prerequisite: the caller ended the check.
//
// The version of a program is read by the package that starts the
// program, and by no other code: the transport for the OpenSSH client.
func checkPrerequisites(ctx context.Context, environment transport.Environment, op operation) (prerequisites, []*exit.StructuredError, error) {
	var found prerequisites
	var missing []*exit.StructuredError
	if op.servers {
		client, err := transport.FindClient(ctx, environment)
		var declared *exit.StructuredError
		switch {
		case err == nil:
			found.client = client
		case errors.As(err, &declared):
			needed := *declared
			needed.Cause += "; " + neededForServers
			missing = append(missing, &needed)
		default:
			return prerequisites{}, nil, err
		}
	}
	return found, missing, nil
}
