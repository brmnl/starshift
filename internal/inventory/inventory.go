package inventory

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
)

// ErrNotValid reports an effective configuration that does not hold what
// its validation guarantees. Resolve of the package config returns no such
// configuration.
var ErrNotValid = errors.New("inventory: the effective configuration is not valid")

// maxPort is the highest port.
const maxPort = 65535

// The words of a boolean.
const (
	wordTrue  = "true"
	wordFalse = "false"
)

// Server is one server of the inventory: the keys of its entry as the
// effective configuration holds them, each with its built-in default where
// the entry does not set it and the key has one.
type Server struct {
	// Name is the name of the server.
	Name string
	// Host is the address: a host name or an IP address without brackets.
	Host string
	// User is the account used to log in. It is empty when the entry names
	// none: starshift supplies no account by itself.
	User string
	// Port is the SSH port. It is zero when the entry names none: the port
	// is then 22 or, with the operator profile, the port that the SSH
	// configuration of the operator sets.
	Port int
	// Jump holds the jump servers through which the server is reached, in
	// the order they are traversed. It is empty for a server that is
	// reached directly.
	Jump []Hop
	// Groups holds the groups that the server lists, in the order of the
	// entry.
	Groups []string
	// Identity is the identity used to authenticate. The zero value means
	// that the entry names none.
	Identity Identity
	// Platform is the platform of the server: the key platform of the
	// entry, otherwise the single entry of the top-level build.platforms,
	// otherwise linux/amd64.
	Platform string
	// AllowUnmanagedFirewall is true for a server that is accepted when
	// its Docker Engine manages no firewall rules.
	AllowUnmanagedFirewall bool
}

// Route names the jump servers of the server in the order of its route, as
// a message states them. It is empty for a server that is reached
// directly.
func (s Server) Route() string {
	names := make([]string, 0, len(s.Jump))
	for _, jump := range s.Jump {
		name := jump.Host
		if jump.Port != 0 {
			if strings.Contains(name, ":") {
				name = "[" + name + "]"
			}
			name += ":" + strconv.Itoa(jump.Port)
		}
		if jump.User != "" {
			name = jump.User + "@" + name
		}
		names = append(names, name)
	}
	return strings.Join(names, ", then ")
}

// Hop is one jump server on the way to a server.
type Hop struct {
	// User is the account. It is empty when the jump server names none.
	User string
	// Host is the address, without the square brackets of an IPv6 address.
	Host string
	// Port is the SSH port. It is zero when the jump server names none.
	Port int
}

// Identity is the identity that is offered to a server and to its jump
// servers. Exactly one of File and Secret is set, unless the entry of the
// server names no identity.
type Identity struct {
	// File is the path of a private key file on the operator machine.
	File string
	// Secret is the name of a declared secret whose value is a private
	// key.
	Secret string
	// CertificateSecret is the name of a declared secret whose value is
	// the user certificate of that key. It is set only together with
	// Secret.
	CertificateSecret string
}

// IsZero reports whether the entry of the server names no identity.
func (i Identity) IsZero() bool {
	return i == Identity{}
}

// Group is a group of the inventory. A group exists when a server lists
// it.
type Group struct {
	Name string
	// Servers holds the names of the servers of the group in the order of
	// the inventory.
	Servers []string
}

// Service is a service of the configuration with its placement.
type Service struct {
	Name string
	// Enabled is false for a service that is disabled in the environment.
	// No command acts on such a service.
	Enabled bool
	// Stateful is true for a stateful service.
	Stateful bool
	// Servers holds the names of the servers on which the service is
	// placed, in the order of the inventory. An enabled service is placed
	// on one server or more.
	Servers []string
}

// Inventory is the inventory of one environment with the placement of its
// services. It is not changed after New returned it.
type Inventory struct {
	// Environment is the name of the environment.
	Environment string
	// Servers holds the servers in the order of the inventory, which is
	// the order of servers in output and in sequential processing.
	Servers []Server
	// Groups holds the groups in the order in which the inventory first
	// names them.
	Groups []Group
	// Services holds the services in the order of the configuration, the
	// disabled ones included.
	Services []Service

	// serverPlaces, groupPlaces and servicePlaces hold the place of each
	// server, group and service by its name.
	serverPlaces  map[string]int
	groupPlaces   map[string]int
	servicePlaces map[string]int
	// members holds the places of the servers of each group, and placed
	// those of each service, in the order of Groups and of Services.
	members [][]int
	placed  [][]int
}

// New returns the inventory of an effective configuration. The
// configuration is one that Resolve of the package config returned: it is
// valid, and its placement is the one that the validation resolved. An
// error wraps ErrNotValid; it is returned for a configuration that was
// built in another way and does not hold what the validation guarantees.
func New(effective *config.Effective) (*Inventory, error) {
	if effective == nil || effective.Document == nil {
		return nil, fmt.Errorf("%w: it has no document", ErrNotValid)
	}
	placement := effective.Placement
	inv := &Inventory{
		Environment:   effective.Environment,
		serverPlaces:  map[string]int{},
		groupPlaces:   map[string]int{},
		servicePlaces: map[string]int{},
	}

	entries := child(effective.Document, "servers")
	if entries == nil || len(entries.Entries) != len(placement.Servers) {
		return nil, fmt.Errorf("%w: the key servers does not hold the %d servers of the placement", ErrNotValid, len(placement.Servers))
	}
	for place, entry := range entries.Entries {
		if entry.Key != placement.Servers[place] {
			return nil, fmt.Errorf("%w: the server at place %d is %s in the document and %s in the placement", ErrNotValid, place, entry.Key, placement.Servers[place])
		}
		server, err := readServer(entry.Key, entry.Value)
		if err != nil {
			return nil, err
		}
		if server.Platform == "" {
			// An entry in the short form holds no keys, so the effective
			// configuration has no place for the default of its platform.
			platform, found := effective.Default("servers", server.Name, "platform")
			if !found || platform.Kind != config.KindScalar {
				return nil, fmt.Errorf("%w: the server %s states no platform, and the key has no default: build.platforms does not have exactly one entry",
					ErrNotValid, server.Name)
			}
			server.Platform = platform.Text
		}
		inv.serverPlaces[server.Name] = place
		inv.Servers = append(inv.Servers, server)
	}

	for place, group := range placement.Groups {
		names, err := inv.serverNames(group.Servers)
		if err != nil {
			return nil, fmt.Errorf("%w, in the group %s", err, group.Name)
		}
		inv.groupPlaces[group.Name] = place
		inv.Groups = append(inv.Groups, Group{Name: group.Name, Servers: names})
		inv.members = append(inv.members, group.Servers)
	}
	for place, service := range placement.Services {
		names, err := inv.serverNames(service.Servers)
		if err != nil {
			return nil, fmt.Errorf("%w, in the service %s", err, service.Name)
		}
		inv.servicePlaces[service.Name] = place
		inv.Services = append(inv.Services, Service{Name: service.Name, Enabled: service.Enabled, Stateful: service.Stateful, Servers: names})
		inv.placed = append(inv.placed, service.Servers)
	}
	return inv, nil
}

// Server returns the server with the given name.
func (inv *Inventory) Server(name string) (Server, bool) {
	place, found := inv.serverPlaces[name]
	if !found {
		return Server{}, false
	}
	return inv.Servers[place], true
}

// Group returns the group with the given name.
func (inv *Inventory) Group(name string) (Group, bool) {
	place, found := inv.groupPlaces[name]
	if !found {
		return Group{}, false
	}
	return inv.Groups[place], true
}

// Service returns the service with the given name, enabled or not.
func (inv *Inventory) Service(name string) (Service, bool) {
	place, found := inv.servicePlaces[name]
	if !found {
		return Service{}, false
	}
	return inv.Services[place], true
}

// serverNames returns the names of the servers at the given places.
func (inv *Inventory) serverNames(places []int) ([]string, error) {
	names := make([]string, 0, len(places))
	for _, place := range places {
		if place < 0 || place >= len(inv.Servers) {
			return nil, fmt.Errorf("%w: the placement names the place %d, and the inventory holds %d servers", ErrNotValid, place, len(inv.Servers))
		}
		names = append(names, inv.Servers[place].Name)
	}
	return names, nil
}

// child returns the value under a key of a map, or nil when n is no map
// or holds no such key.
func child(n *config.Node, key string) *config.Node {
	if n == nil || n.Kind != config.KindMap {
		return nil
	}
	if entry, found := n.Entry(key); found {
		return entry.Value
	}
	return nil
}

// readServer reads one entry of the key servers: a map with the keys of a
// server, or a string, the short form that holds the host only.
func readServer(name string, entry *config.Node) (Server, error) {
	server := Server{Name: name}
	invalid := func(key, rule string) (Server, error) {
		return Server{}, fmt.Errorf("%w: servers.%s.%s %s", ErrNotValid, name, key, rule)
	}
	if entry == nil {
		return invalid("host", "has no value")
	}
	if entry.Kind == config.KindScalar {
		server.Host = entry.Text
	}
	for _, e := range entry.Entries {
		value := e.Value
		switch e.Key {
		case "host", "user", "platform":
			if value.Kind != config.KindScalar {
				return invalid(e.Key, "is no string")
			}
			switch e.Key {
			case "host":
				server.Host = value.Text
			case "user":
				server.User = value.Text
			default:
				server.Platform = value.Text
			}
		case "port":
			port, ok := readPort(value.Text)
			if value.Kind != config.KindScalar || !ok {
				return invalid(e.Key, "is no port from 1 to 65535")
			}
			server.Port = port
		case "allow_unmanaged_firewall":
			if value.Kind != config.KindScalar || (value.Text != wordTrue && value.Text != wordFalse) {
				return invalid(e.Key, "is neither true nor false")
			}
			server.AllowUnmanagedFirewall = value.Text == wordTrue
		case "jump":
			texts, ok := scalars(value)
			if !ok {
				return invalid(e.Key, "is neither a string nor a list of strings")
			}
			for _, text := range texts {
				hop, ok := parseHop(text)
				if !ok {
					return invalid(e.Key, "holds a jump server that is not of the form [user@]host[:port]")
				}
				server.Jump = append(server.Jump, hop)
			}
		case "groups":
			groups, ok := scalars(value)
			if !ok || value.Kind != config.KindList {
				return invalid(e.Key, "is no list of strings")
			}
			// The default of the key is the empty list: no group.
			if len(groups) > 0 {
				server.Groups = groups
			}
		case "identity":
			identity, ok := readIdentity(value)
			if !ok {
				return invalid(e.Key, "is no map of strings")
			}
			server.Identity = identity
		}
	}
	if server.Host == "" {
		return invalid("host", "has no value")
	}
	return server, nil
}

// readIdentity reads the key identity of a server.
func readIdentity(n *config.Node) (Identity, bool) {
	var identity Identity
	if n.Kind != config.KindMap {
		return Identity{}, false
	}
	for _, part := range n.Entries {
		if part.Value.Kind != config.KindScalar {
			return Identity{}, false
		}
		switch part.Key {
		case "file":
			identity.File = part.Value.Text
		case "secret":
			identity.Secret = part.Value.Text
		case "certificate_secret":
			identity.CertificateSecret = part.Value.Text
		}
	}
	return identity, true
}

// scalars returns the texts of a scalar, as a list of one, or of a list of
// scalars. It reports false for every other value.
func scalars(n *config.Node) ([]string, bool) {
	switch n.Kind {
	case config.KindScalar:
		return []string{n.Text}, true
	case config.KindList:
		texts := make([]string, 0, len(n.Items))
		for _, item := range n.Items {
			if item.Kind != config.KindScalar {
				return nil, false
			}
			texts = append(texts, item.Text)
		}
		return texts, true
	default:
		return nil, false
	}
}

// readPort reads a port from 1 to 65535.
func readPort(text string) (int, bool) {
	port, err := strconv.Atoi(text)
	return port, err == nil && port >= 1 && port <= maxPort
}

// parseHop reads a jump server of the form [user@]host[:port], with an
// IPv6 address in square brackets.
func parseHop(text string) (Hop, bool) {
	var hop Hop
	rest := text
	if at := strings.IndexByte(rest, '@'); at >= 0 {
		hop.User, rest = rest[:at], rest[at+1:]
		if hop.User == "" {
			return Hop{}, false
		}
	}
	port, hasPort := "", false
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			return Hop{}, false
		}
		hop.Host = rest[1:end]
		if after := rest[end+1:]; after != "" {
			if after[0] != ':' {
				return Hop{}, false
			}
			port, hasPort = after[1:], true
		}
	} else {
		hop.Host, port, hasPort = strings.Cut(rest, ":")
	}
	if hop.Host == "" {
		return Hop{}, false
	}
	if hasPort {
		number, ok := readPort(port)
		if !ok {
			return Hop{}, false
		}
		hop.Port = number
	}
	return hop, true
}
