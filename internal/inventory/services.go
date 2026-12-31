package inventory

import (
	"slices"

	"github.com/brmnl/starshift/internal/exit"
)

// ServiceSelection is the result of a selection of services.
type ServiceSelection struct {
	// Services holds the selected services that the configuration
	// declares, in the order of the configuration whatever the order of
	// the terms. Each is enabled.
	Services []Service
	// Named holds the names of Services that the selection writes in full
	// in a term that is no exclusion, in the order of the configuration.
	// A command that acts on a stateful service only when it is named
	// reads it.
	Named []string
	// Undeclared holds the selected names that the configuration does not
	// declare and that a record names, in the order of the records given.
	// The output or the plan of the command states that such a service is
	// not in the configuration.
	Undeclared []string
	// Disabled holds the selected names of services that are disabled in
	// the environment and that a record names, in the order of the
	// configuration. Only a command that accepts a service which is no
	// longer declared selects one: a container of such a service keeps
	// running until it is removed, and the output or the plan of the
	// command states that the service is disabled
	// (docs/spec/01-configuration.md, CFG-028).
	Disabled []string
}

// SelectServices returns the services that the values of --services
// select. Without a value it returns every enabled service. The terms are
// names of services, the word all, patterns and exclusions; services have
// no groups. The word all and a pattern select the enabled services of
// the configuration and nothing else.
//
// recorded holds the names of the services that the records of the
// targeted servers name, for a command that accepts a service that the
// configuration no longer declares; every other command passes nil. A
// name that is written in full, is not declared and is recorded is
// selected and returned in Undeclared. A name that is written in full,
// is disabled in the environment and is recorded is selected and
// returned in Disabled. RecordedServices tells such a command, before it
// reads a server, whether it needs the records.
//
// An error is a *exit.StructuredError. The errors of the exit class 2
// are those of SelectServers, with usage.unknown_target for a name that
// neither the configuration nor the records know. A selection that
// selects a service that is disabled in the environment is refused with
// the exit class 4 and the code service.disabled, unless the records
// given name the service; the exclusion of such a service is accepted
// and removes nothing.
func (inv *Inventory) SelectServices(values, recorded []string) (ServiceSelection, error) {
	terms, fault := parse(ofServices(), values)
	if fault != nil {
		return ServiceSelection{}, fault
	}
	var selection ServiceSelection
	if len(terms) == 0 {
		for _, service := range inv.Services {
			if service.Enabled {
				selection.Services = append(selection.Services, service)
			}
		}
		return selection, nil
	}
	u, origin := inv.serviceUniverse(recorded)
	set, fault := u.evaluate(terms)
	if fault != nil {
		return ServiceSelection{}, fault
	}
	full := named(terms, false)
	for place, holds := range set {
		if !holds {
			continue
		}
		if place >= len(origin) {
			selection.Undeclared = append(selection.Undeclared, u.items[place])
			continue
		}
		service := inv.Services[origin[place]]
		if !service.Enabled {
			// Only a name that is written in full selects a disabled
			// service. Where a record names it, something of it can
			// still be on a server.
			if !slices.Contains(recorded, service.Name) {
				return ServiceSelection{}, inv.disabled(service.Name, recorded != nil)
			}
			selection.Disabled = append(selection.Disabled, service.Name)
			continue
		}
		selection.Services = append(selection.Services, service)
		if slices.Contains(full, service.Name) {
			selection.Named = append(selection.Named, service.Name)
		}
	}
	return selection, nil
}

// RecordedServices returns the names that the values of --services write
// in full and that only a record can make selectable, each once, in the
// order typed: a name that the configuration does not declare, and the
// name of a service that is disabled in the environment. A command that
// accepts a service that only a record names calls it first: for a
// selection without such a name it evaluates the selection before it
// contacts a server, and otherwise it reads the targeted servers and
// passes the names of their records to SelectServices. An error is that
// of a term that is empty or malformed.
func (inv *Inventory) RecordedServices(values []string) ([]string, error) {
	terms, fault := parse(ofServices(), values)
	if fault != nil {
		return nil, fault
	}
	var names []string
	for _, name := range named(terms, true) {
		if place, declared := inv.servicePlaces[name]; !declared || !inv.Services[place].Enabled {
			names = append(names, name)
		}
	}
	return names, nil
}

// serviceUniverse returns what a selection of services is evaluated
// against, and for each declared item its place in Services. The items
// are the enabled services, then the disabled ones, then the recorded
// names that the configuration does not declare. The word all and a
// pattern select the enabled services only.
func (inv *Inventory) serviceUniverse(recorded []string) (universe, []int) {
	u := universe{
		of:       ofServices(),
		places:   map[string]int{},
		unknown:  func(name string) *exit.StructuredError { return inv.unknownService(name, recorded != nil) },
		declared: inv.declaredServices,
	}
	var origin []int
	for _, enabled := range []bool{true, false} {
		for place, service := range inv.Services {
			if service.Enabled == enabled {
				u.places[service.Name] = len(u.items)
				u.items = append(u.items, service.Name)
				origin = append(origin, place)
			}
		}
		if enabled {
			u.wide = len(u.items)
		}
	}
	for _, name := range recorded {
		if _, known := u.places[name]; !known {
			u.places[name] = len(u.items)
			u.items = append(u.items, name)
		}
	}
	return u, origin
}

// Scope is what a command that acts on services acts on.
type Scope struct {
	// Servers holds the servers that are both selected and used by the
	// services, in the order of the inventory.
	Servers []Server
	// Services holds the services that are placed on one or more of
	// Servers, in the order of the configuration, each with the servers
	// of the scope on which it is placed. A service that is placed on
	// none of the selected servers is left out.
	Services []Service
}

// Scope returns the servers and the services of a command that acts on
// services, from the values of --servers and of --services. Without
// --services the services are every enabled service, and without
// --servers the servers are those on which the services are placed.
//
// The errors are those of SelectServers and of SelectServices. A command
// that is limited to servers on which none of the selected services is
// placed is an error of the exit class 2 with the code
// usage.empty_selection, which names the selected servers and the servers
// that the services use.
func (inv *Inventory) Scope(serverValues, serviceValues []string) (Scope, error) {
	set, given, fault := inv.serverSet(serverValues)
	if fault != nil {
		return Scope{}, fault
	}
	selection, err := inv.SelectServices(serviceValues, nil)
	if err != nil {
		return Scope{}, err
	}
	if fault := inv.limit(set, given, selection.Services); fault != nil {
		return Scope{}, fault
	}
	return inv.scopeAt(set, selection.Services), nil
}

// ScopeOf returns the servers and the services of a command that acts on
// the given services, from the values of --servers. The services are
// those of a ServiceSelection, or of the argument of a command that acts
// on one service. For a list without a service the scope holds the
// selected servers and no service. The errors are those of Scope.
func (inv *Inventory) ScopeOf(serverValues []string, services []Service) (Scope, error) {
	set, given, fault := inv.serverSet(serverValues)
	if fault != nil {
		return Scope{}, fault
	}
	if len(services) == 0 {
		return Scope{Servers: inv.serversAt(set)}, nil
	}
	if fault := inv.limit(set, given, services); fault != nil {
		return Scope{}, fault
	}
	return inv.scopeAt(set, services), nil
}

// limit reduces the set of selected servers to those that the services
// use. It reports a set that is left without a server.
func (inv *Inventory) limit(set []bool, given bool, services []Service) *exit.StructuredError {
	used := make([]bool, len(set))
	for _, service := range services {
		for _, name := range service.Servers {
			if place, found := inv.serverPlaces[name]; found {
				used[place] = true
			}
		}
	}
	selected := slices.Clone(set)
	remaining := 0
	for place := range set {
		set[place] = set[place] && used[place]
		if set[place] {
			remaining++
		}
	}
	switch {
	case remaining > 0:
		return nil
	case given:
		return inv.nonePlaced(selected, services, used)
	default:
		return inv.unplaced(services)
	}
}

// scopeAt returns the scope of a set of servers and of services: each
// service with its servers of the set, without the services that have
// none there.
func (inv *Inventory) scopeAt(set []bool, services []Service) Scope {
	scope := Scope{Servers: inv.serversAt(set)}
	for _, service := range services {
		var within []string
		for _, name := range service.Servers {
			if place, found := inv.serverPlaces[name]; found && set[place] {
				within = append(within, name)
			}
		}
		if len(within) > 0 {
			service.Servers = within
			scope.Services = append(scope.Services, service)
		}
	}
	return scope
}
