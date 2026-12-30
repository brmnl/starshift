package inventory

import "github.com/brmnl/starshift/internal/exit"

// SelectServers returns the servers that the values of --servers select,
// in the order of the inventory whatever the order of the terms. Without
// a value it returns the whole inventory, which is what a command that
// acts on servers alone targets without the option. A command that acts
// on services calls Scope.
//
// An error is a *exit.StructuredError of the exit class 2:
//
//   - usage.invalid_value for a term that is empty or malformed, with the
//     place of the fault;
//   - usage.unknown_target for a name that is neither a server nor a
//     group, and for a pattern that matches no server, with the names
//     that exist;
//   - usage.empty_selection for a selection that holds only exclusions,
//     for operands joined with "+" that share no server, and for
//     exclusions that leave no server.
//
// An exclusion is resolved by the same rules as every other term.
func (inv *Inventory) SelectServers(values []string) ([]Server, error) {
	set, _, fault := inv.serverSet(values)
	if fault != nil {
		return nil, fault
	}
	return inv.serversAt(set), nil
}

// OneServer returns the server of a command that acts on exactly one
// server. The option may be omitted when the inventory holds one server.
// Besides the errors of SelectServers, a selection of several servers and
// an omitted option for an inventory of several are errors of the exit
// class 2 with the code usage.invalid_value; the first lists the selected
// servers.
func (inv *Inventory) OneServer(values []string) (Server, error) {
	set, given, fault := inv.serverSet(values)
	if fault != nil {
		return Server{}, fault
	}
	servers := inv.serversAt(set)
	switch {
	case len(servers) == 1:
		return servers[0], nil
	case !given:
		return Server{}, inv.needsOne()
	default:
		return Server{}, inv.notOne(set)
	}
}

// ExplicitServers returns the servers of a command that acts on several
// servers only when the option names them. The option may be omitted when
// the inventory holds one server. Besides the errors of SelectServers, an
// omitted option for an inventory of several servers is an error of the
// exit class 2 with the code usage.invalid_value, which names
// "--servers all".
func (inv *Inventory) ExplicitServers(values []string) ([]Server, error) {
	set, given, fault := inv.serverSet(values)
	if fault != nil {
		return nil, fault
	}
	if !given && len(inv.Servers) > 1 {
		return nil, inv.needsSelection()
	}
	return inv.serversAt(set), nil
}

// serverSet evaluates the values of --servers. It returns the selected
// servers as one entry for each server of the inventory, and whether the
// option was given. Without a value every server is selected.
func (inv *Inventory) serverSet(values []string) (set []bool, given bool, fault *exit.StructuredError) {
	terms, fault := parse(ofServers(), values)
	if fault != nil {
		return nil, false, fault
	}
	if len(terms) == 0 {
		set = make([]bool, len(inv.Servers))
		for place := range set {
			set[place] = true
		}
		return set, false, nil
	}
	set, fault = inv.serverUniverse().evaluate(terms)
	return set, true, fault
}

// serverUniverse returns what a selection of servers is evaluated
// against: the servers, and the groups by which a name selects several.
func (inv *Inventory) serverUniverse() universe {
	items := make([]string, len(inv.Servers))
	for place, server := range inv.Servers {
		items[place] = server.Name
	}
	return universe{
		of:     ofServers(),
		items:  items,
		wide:   len(items),
		places: inv.serverPlaces,
		group: func(name string) ([]int, bool) {
			place, found := inv.groupPlaces[name]
			if !found {
				return nil, false
			}
			return inv.members[place], true
		},
		unknown:  inv.unknownServer,
		declared: inv.declaredServers,
	}
}

// serversAt returns the servers of a set in the order of the inventory.
func (inv *Inventory) serversAt(set []bool) []Server {
	var servers []Server
	for place, holds := range set {
		if holds {
			servers = append(servers, inv.Servers[place])
		}
	}
	return servers
}

// Shown is a server as a command shows it before it acts: with the
// account that it uses there.
type Shown struct {
	// Server is the name of the server.
	Server string
	// Host is the address of the server.
	Host string
	// Account is the effective account where it was resolved, otherwise
	// the account that the configuration names. It is empty when neither
	// is known: the SSH configuration then determines the account.
	Account string
}

// Show returns the servers that a command will act on, each with its
// account, in the order given. accounts holds the effective account of
// each server by its name, as it was resolved before the first
// connection. A command that contacts no server passes nil: the account
// of the configuration is then shown, or the statement that the SSH
// configuration determines it.
func Show(servers []Server, accounts map[string]string) []Shown {
	shown := make([]Shown, len(servers))
	for i, server := range servers {
		account := accounts[server.Name]
		if account == "" {
			account = server.User
		}
		shown[i] = Shown{Server: server.Name, Host: server.Host, Account: account}
	}
	return shown
}

// String returns the server as one entry of a list, such as
// "web1 (deploy@203.0.113.10)". For a server without an account it states
// that the SSH configuration determines the account, which is what the
// operator profile does; with the isolated profile a command that contacts
// such a server stops before it connects.
func (s Shown) String() string {
	if s.Account == "" {
		return s.Server + " (" + s.Host + ", account from the SSH configuration)"
	}
	return s.Server + " (" + s.Account + "@" + s.Host + ")"
}
