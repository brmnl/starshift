package deploy

import "strings"

// CycleError reports services that need each other, so that no order
// satisfies their dependencies. A configuration with such services is not
// valid (docs/spec/08-services.md, SVC-030), so a run never meets one that
// was validated.
type CycleError struct {
	// Services are the services of the cycle in the order in which each
	// needs the next; the last one is the first again.
	Services []string
}

// Error names the services of the cycle, each followed by the one that
// it needs.
func (e *CycleError) Error() string {
	return "deploy: the services need each other: " + strings.Join(e.Services, " -> ")
}

// Order returns the order in which the given services of one server are
// handled (docs/spec/08-services.md, SVC-031): each service after all the
// services that it needs, and services that the dependencies do not order
// in the order in which they are given, which is the order of the
// configuration file. A service keeps its place among the given ones, and
// the services that it needs and that are given after it are moved before
// it.
//
// needs holds, by the name of a service, the names of the services that
// it needs. A name that is not among the given services orders nothing:
// it is a service of another server, a service that the operation does
// not select, or a stateful service, none of which the rollout of the
// server handles. Services that need each other are a *CycleError.
func Order(services []string, needs map[string][]string) ([]string, error) {
	const (
		open = iota + 1
		placed
	)
	given := make(map[string]bool, len(services))
	for _, name := range services {
		given[name] = true
	}
	state := make(map[string]int, len(services))
	ordered := make([]string, 0, len(services))
	var path []string
	var place func(name string) error
	place = func(name string) error {
		switch state[name] {
		case placed:
			return nil
		case open:
			// The cycle begins where the path first holds the name.
			start := 0
			for i, on := range path {
				if on == name {
					start = i
					break
				}
			}
			return &CycleError{Services: append(append([]string(nil), path[start:]...), name)}
		}
		state[name] = open
		path = append(path, name)
		for _, needed := range needs[name] {
			if !given[needed] {
				continue
			}
			if err := place(needed); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		state[name] = placed
		ordered = append(ordered, name)
		return nil
	}
	for _, name := range services {
		if err := place(name); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
