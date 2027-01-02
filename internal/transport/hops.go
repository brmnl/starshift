package transport

import (
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/route"
)

const (
	// maxJumps is the number of jump servers on the way to one server.
	maxJumps = 4
	// aliasPrefix begins the name under which a jump server stands in the
	// generated file when another hop of the same route has its host. It
	// holds a character that no host of the configuration can hold.
	aliasPrefix = "jump+"
)

// Hop is one jump server on the way to a server, as the project
// configuration supplies it.
type Hop struct {
	// Host is the address, by the rules of Server.Host.
	Host string
	// User is the account. It is empty when the configuration names none.
	User string
	// Port is the SSH port. It is zero when the configuration names none.
	Port int
}

// hop is one SSH server on the way to a server of the configuration: one
// of its jump servers, or the server itself, which is the last hop.
type hop struct {
	server Server
	// index is the position on the route, from 0.
	index int
}

// hops returns the hops on the way to the server in route order, the
// server itself last.
func (s Server) hops() []hop {
	hops := make([]hop, 0, len(s.Jump)+1)
	for i := range len(s.Jump) + 1 {
		hops = append(hops, hop{server: s, index: i})
	}
	return hops
}

// own returns the server as the last hop of its route.
func (s Server) own() hop {
	return hop{server: s, index: len(s.Jump)}
}

// alone returns the hop as a server of its own, which is reached through
// the hops before it.
func (h hop) alone() Server {
	settings := h.settings()
	return Server{Name: h.server.Name, Host: settings.Host, User: settings.User, Port: settings.Port, IdentityFile: h.server.IdentityFile, Jump: h.server.Jump[:h.index]}
}

// jump reports whether the hop is a jump server.
func (h hop) jump() bool {
	return h.index < len(h.server.Jump)
}

// direct reports whether the hop is a server that is reached without a
// jump server.
func (h hop) direct() bool {
	return len(h.server.Jump) == 0
}

// settings returns the address, the account and the port of the hop.
func (h hop) settings() Hop {
	if h.jump() {
		return h.server.Jump[h.index]
	}
	return Hop{Host: h.server.Host, User: h.server.User, Port: h.server.Port}
}

// operand returns the name of the hop on a command line and in the
// generated file: the address as the configuration states it. OpenSSH
// selects a section of a configuration by this name alone, so a jump
// server whose host occurs again behind it has a name of its own there,
// and its section states the address (HST-011).
func (h hop) operand() string {
	host := h.settings().Host
	if !h.jump() {
		return host
	}
	for _, later := range h.server.hops()[h.index+1:] {
		if route.Host(later.settings().Host) == route.Host(host) {
			return fmt.Sprintf("%s%d", aliasPrefix, h.index+1)
		}
	}
	return host
}

// identifier returns the route identifier under which the host key of the
// hop is looked up, and the empty string for a hop that is reached
// directly, which is looked up by its address and its port (HST-024).
func (h hop) identifier() string {
	if h.index == 0 {
		return ""
	}
	parts := make([]route.Hop, 0, h.index+1)
	for _, part := range h.server.hops()[:h.index+1] {
		settings := part.settings()
		parts = append(parts, route.Hop{Host: settings.Host, Port: settings.Port})
	}
	return route.Identifier(parts)
}

// key returns the key of the configuration that names the hop.
func (h hop) key() string {
	if h.jump() {
		return "servers." + h.server.Name + ".jump"
	}
	return "servers." + h.server.Name + ".host"
}

// kind names what the hop is, for a message.
func (h hop) kind() string {
	if h.jump() {
		return "jump server"
	}
	return "server"
}

// name names the hop, for a message: a server by its name, and a jump
// server by its address and the server behind it.
func (h hop) name() string {
	if h.jump() {
		return fmt.Sprintf("jump server %s of the server %s", h.settings().Host, h.server.Name)
	}
	return "server " + h.server.Name
}

// position states where the hop stands on the route, for a message.
func (h hop) position() string {
	if h.direct() {
		return "reached directly"
	}
	return fmt.Sprintf("hop %d of %d", h.index+1, len(h.server.Jump)+1)
}

// label names the hop in the log of a retry: the name of the server for
// the server itself, and for a jump server its address and its position.
func (h hop) label() string {
	if h.jump() {
		return fmt.Sprintf("%s (%s)", h.settings().Host, h.position())
	}
	return h.server.Name
}

// at states where the hop is, for a message, with the address and the
// port of the connection when they are known.
func (h hop) at(host, port string) string {
	if host == "" || port == "" {
		return fmt.Sprintf("the %s, %s,", h.name(), h.position())
	}
	return fmt.Sprintf("the %s, %s at %s port %s,", h.name(), h.position(), host, port)
}

// validate checks the values of a jump server against their grammar and
// against what the profile requires. The position is the one on the
// route, from 1.
func (h hop) validate(profile Profile) error {
	settings, name := h.settings(), h.server.Name
	position := fmt.Sprintf("jump server %d: ", h.index+1)
	switch {
	case holdsPrivateKey(settings.Host), holdsPrivateKey(settings.User):
		return invalidValue(name, "jump", position+"the value holds the first line of a private key; a private key is never written into the configuration")
	case !validHost(settings.Host):
		return invalidValue(name, "jump", position+"the host is 1 to 253 characters from letters, digits, '.', '-', '_' and ':', and does not begin with '-'")
	case settings.User != "" && !validUser(settings.User):
		return invalidValue(name, "jump", position+"the user is 1 to 32 characters from letters, digits, '_', '.' and '-', and begins with a letter, a digit or '_'")
	case settings.User == "" && profile == ProfileIsolated:
		return invalidValue(name, "jump", position+"the isolated profile needs a user for every jump server, because no other configuration can supply the account")
	case settings.Port < 0 || settings.Port > maxPort:
		return invalidValue(name, "jump", position+"the port is a whole number from 1 to 65535")
	}
	return nil
}

// validateRoute checks the jump servers of a server.
//
// With the operator profile, no two hops of a route may have the same
// host. The sections of the SSH configuration of the operator are
// selected by the host name alone, so they cannot tell the two apart, and
// a name of its own for one of them would leave it without the settings
// that the operator wrote for that host.
func (s Server) validateRoute(profile Profile) error {
	if len(s.Jump) > maxJumps {
		return invalidValue(s.Name, "jump", fmt.Sprintf("a server is reached through at most %d jump servers", maxJumps))
	}
	hops := s.hops()
	for _, h := range hops[:len(s.Jump)] {
		if err := h.validate(profile); err != nil {
			return err
		}
	}
	if profile != ProfileOperator {
		return nil
	}
	for i, h := range hops {
		for _, later := range hops[i+1:] {
			if route.Host(h.settings().Host) != route.Host(later.settings().Host) {
				continue
			}
			key := "servers." + s.Name + ".jump"
			return &exit.StructuredError{
				Class:   exit.InvalidConfiguration,
				Code:    exit.ConfigInvalid,
				Message: fmt.Sprintf("two hops on the way to the server %s have the same host, which the %s profile does not support", s.Name, ProfileOperator),
				Scope:   exit.Scope{Server: s.Name},
				Cause: fmt.Sprintf("the %s and the %s on the route of %s have the host %s, and OpenSSH selects the settings of a host in the SSH configuration of the operator by the name alone",
					h.ordinal(), later.ordinal(), key, h.settings().Host),
				Observed: notStarted,
				Next: []exit.Action{
					{Action: "name one of the two hops by another host name or address"},
					{Action: fmt.Sprintf("or run the command with --ssh-profile %s, which does not read the SSH configuration of the operator", ProfileIsolated)},
				},
			}
		}
	}
	return nil
}

// ordinal names the hop by its position, for a message about the route.
func (h hop) ordinal() string {
	port := h.settings().Port
	if port == 0 {
		return fmt.Sprintf("%s (hop %d)", h.kind(), h.index+1)
	}
	return fmt.Sprintf("%s (hop %d, port %d)", h.kind(), h.index+1, port)
}

// proxyJump returns the value of the option ProxyJump of a hop: the names
// of the hops before it in route order, an IPv6 address in square
// brackets. The account and the port of each stand in its section.
func (h hop) proxyJump() string {
	names := make([]string, 0, h.index)
	for _, before := range h.server.hops()[:h.index] {
		name := before.operand()
		if strings.Contains(name, ":") {
			name = "[" + name + "]"
		}
		names = append(names, name)
	}
	return strings.Join(names, ",")
}
