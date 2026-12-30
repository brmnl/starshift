package config

import "slices"

// Placement states what the validation of an effective configuration
// resolved about its inventory: the servers, the groups with their
// servers, and for each service the servers on which it runs. A later
// stage reads it and resolves no reference to a server or group a second
// time.
//
// A server is named by its place: its index in Servers, which is its
// place in the order of the inventory. Every list of places is in
// ascending order and holds no place twice.
type Placement struct {
	// Servers holds the names of the servers in the order of the
	// inventory.
	Servers []string
	// Groups holds the groups in the order in which the inventory first
	// names them. A group exists when a server lists it.
	Groups []PlacedGroup
	// Services holds the services in the order of the configuration, the
	// disabled ones included.
	Services []PlacedService
}

// PlacedGroup is a group of the inventory with its servers.
type PlacedGroup struct {
	Name string
	// Servers holds the places of the servers that list the group.
	Servers []int
}

// PlacedService is a service with the servers on which it runs.
type PlacedService struct {
	Name string
	// Enabled is false for a service that is disabled in the environment.
	Enabled bool
	// Stateful is true for a stateful service.
	Stateful bool
	// Servers holds the places of the servers on which the service runs:
	// those that its key servers names, a group standing for all its
	// servers, or the one server of the inventory when the key is absent.
	// An enabled service runs on one server or more. A disabled service is
	// not checked for its placement: Servers is empty when its placement
	// names something that the inventory does not hold.
	Servers []int
}

// resolved returns what the rules resolved about the inventory and the
// services. It is called for a configuration without an error.
func (s *semantics) resolved() Placement {
	placement := Placement{Servers: slices.Clone(s.servers)}
	for _, name := range s.groupNames {
		placement.Groups = append(placement.Groups, PlacedGroup{Name: name, Servers: slices.Collect(s.groups[name].all())})
	}
	for _, svc := range s.services {
		placement.Services = append(placement.Services, PlacedService{
			Name:     svc.name,
			Enabled:  svc.enabled,
			Stateful: svc.stateful,
			Servers:  slices.Collect(svc.placed.all()),
		})
	}
	return placement
}
