// Package route forms the names under which the host keys of servers
// behind jump servers are recorded. The configuration is validated against
// these names and the connections use them, so both take them from here.
// The package performs no input or output.
package route

import (
	"net/netip"
	"strconv"
	"strings"
)

const (
	// defaultPort is the port of a hop that names none.
	defaultPort = 22

	// portSeparator stands between the host and the port of a hop, and
	// hopSeparator between two hops.
	portSeparator = "_"
	hopSeparator  = "__"
)

// Hop is one SSH server on the way to a server: where it is reached.
type Hop struct {
	// Host is a host name or an IP address without brackets.
	Host string
	// Port is the SSH port. It is zero when none is set.
	Port int
}

// Identifier returns the route identifier of the last of the hops, which
// is reached through the hops before it
// (docs/spec/02-servers-and-ssh.md, HST-024). Each hop is written as
// "<host>_<port>", with the host in lower case, an IP address in its
// canonical text form and the port always; the parts are joined with
// "__", and every character other than a lower-case letter, a digit, '.',
// '-' and '_' is replaced by '-'.
//
// Different routes can give the same identifier. The configuration that
// holds two such routes is not valid.
func Identifier(hops []Hop) string {
	parts := make([]string, 0, len(hops))
	for _, hop := range hops {
		port := hop.Port
		if port == 0 {
			port = defaultPort
		}
		parts = append(parts, Host(hop.Host)+portSeparator+strconv.Itoa(port))
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, strings.Join(parts, hopSeparator))
}

// Host returns a host in the form in which two hosts are compared: an IP
// address in its canonical text form, and a host name in lower case.
func Host(host string) string {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.Unmap().String()
	}
	return strings.ToLower(host)
}
