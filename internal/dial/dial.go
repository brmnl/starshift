// Package dial opens TCP connections from the operator machine to the
// addresses of a host name, for the warning about a certificate that is
// still pending (docs/spec/07-tls-and-request-handling.md, TLS-005;
// docs/spec/16-security.md, SEC-020). A connection is closed as soon as it
// is open: the package sends no byte and reads none. It uses no proxy and
// resolves no name.
package dial

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// Limit is the longest wait for one connection.
const Limit = 5 * time.Second

// The reasons for which a connection was not opened, where the error of
// Open wraps one of them.
var (
	// ErrNoAnswer states that the address did not answer within Limit.
	ErrNoAnswer = errors.New("no answer within " + Limit.String())
	// ErrRefused states that the address refused the connection.
	ErrRefused = errors.New("refused")
)

// Open opens a TCP connection to an address and a port, closes it and
// returns nil. Otherwise it returns ErrNoAnswer, ErrRefused or the error
// of this machine, such as the one for a network that has no route.
func Open(ctx context.Context, to netip.AddrPort) error {
	return open(ctx, to, Limit)
}

func open(ctx context.Context, to netip.AddrPort, limit time.Duration) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	connection, err := (&net.Dialer{}).DialContext(limited, "tcp", to.String())
	var failed *net.OpError
	var system syscall.Errno
	switch {
	case err == nil:
		// The result is that the connection was opened.
		_ = connection.Close()
		return nil
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case errors.Is(err, syscall.ECONNREFUSED):
		return ErrRefused
	case limited.Err() != nil, errors.As(err, &failed) && failed.Timeout():
		return ErrNoAnswer
	case errors.As(err, &system):
		return system
	}
	return err
}
