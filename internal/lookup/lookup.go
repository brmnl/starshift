// Package lookup resolves host names on the operator machine, for the
// checks of the preflight phase that compare the host names of routes with
// the addresses of a server (docs/spec/07-tls-and-request-handling.md,
// TLS-006; docs/spec/16-security.md, SEC-020). It asks the resolver that
// the machine is configured with, sends nothing else to any network, and
// opens no connection to an address that it learns.
package lookup

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Limit is the longest wait for the resolution of one host name.
const Limit = 5 * time.Second

// ErrNoRecord states that a host name has neither an A nor an AAAA
// record.
var ErrNoRecord = errors.New("the name has neither an A nor an AAAA record")

// resolver looks up the addresses of a host name. A *net.Resolver is one.
type resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Addresses returns the addresses of the A and AAAA records of a host
// name, each once and in ascending order, as the resolver of this machine
// gives them. An IP address stands for itself. The name is complete: no
// search domain of the machine is appended to it. The wait ends after
// Limit.
//
// An error that wraps ErrNoRecord means that the name has no such record.
// Every other error means that the resolver gave no answer, and nothing is
// known about the name.
func Addresses(ctx context.Context, host string) ([]netip.Addr, error) {
	return addresses(ctx, net.DefaultResolver, host)
}

func addresses(ctx context.Context, asked resolver, host string) ([]netip.Addr, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{address.Unmap()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, Limit)
	defer cancel()
	found, err := asked.LookupNetIP(ctx, "ip", strings.TrimSuffix(host, ".")+".")
	var failed *net.DNSError
	switch {
	case errors.As(err, &failed) && failed.IsNotFound:
		return nil, ErrNoRecord
	case err != nil:
		return nil, err
	case len(found) == 0:
		return nil, ErrNoRecord
	}
	// The library returns an IPv4 address in the form of an IPv6 address.
	for i, address := range found {
		found[i] = address.Unmap()
	}
	slices.SortFunc(found, netip.Addr.Compare)
	return slices.Compact(found), nil
}
