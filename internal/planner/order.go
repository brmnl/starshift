package planner

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/duration"
)

// ordered returns the order in which the given services of one server
// are handled (docs/spec/08-services.md, SVC-031): each service after all
// the services that it needs, and services that the dependencies do not
// order in the order in which they are given, which is the order of the
// configuration file. A name that is not among the given services orders
// nothing. It is the order that the run of a server computes for the
// same input. Services that need each other have no order: the second
// result names them, each followed by the one that it needs.
func ordered(services []string, needs map[string][]string) (order, cycle []string) {
	const (
		open = iota + 1
		placed
	)
	state := make(map[string]int, len(services))
	var path []string
	var place func(name string) bool
	place = func(name string) bool {
		switch state[name] {
		case placed:
			return true
		case open:
			cycle = append(slices.Clone(path[slices.Index(path, name):]), name)
			return false
		}
		state[name] = open
		path = append(path, name)
		for _, needed := range needs[name] {
			if slices.Contains(services, needed) && !place(needed) {
				return false
			}
		}
		path = path[:len(path)-1]
		state[name] = placed
		order = append(order, name)
		return true
	}
	for _, name := range services {
		if !place(name) {
			return nil, cycle
		}
	}
	return order, nil
}

// staged returns the services of an order in stages for a server whose
// services are replaced at the same time (REL-018): a stage holds the
// services without a dependency path between them, and each service is in
// the stage after the last service that it needs.
func staged(order []string, needs map[string][]string) [][]string {
	stage := map[string]int{}
	var stages [][]string
	for _, name := range order {
		at := 0
		for _, needed := range needs[name] {
			if after, held := stage[needed]; held && after+1 > at {
				at = after + 1
			}
		}
		stage[name] = at
		if at == len(stages) {
			stages = append(stages, nil)
		}
		stages[at] = append(stages[at], name)
	}
	return stages
}

// pace is how the servers of a rollout are processed: the keys
// batch_size, batch_pause and parallel_services under deploy (REL-010).
type pace struct {
	// configured is the batch size as the configuration states it: an
	// integer or a percentage.
	configured string
	pause      time.Duration
	parallel   bool
}

// paceOf reads the keys of a rollout from the effective configuration,
// which holds the default of each.
func paceOf(document *config.Node) (pace, error) {
	keys := child(document, "deploy")
	p := pace{configured: text(keys, "batch_size"), parallel: text(keys, "parallel_services") == "true"}
	if _, err := p.size(1); err != nil {
		return pace{}, err
	}
	pause, err := duration.Parse(text(keys, "batch_pause"))
	if err != nil {
		return pace{}, &InputError{Field: "deploy.batch_pause", Problem: err.Error()}
	}
	p.pause = pause
	return p, nil
}

// size returns the number of servers of a batch for a rollout of the
// given number of servers (REL-010). A percentage is taken of the servers
// in the rollout, rounded down, and is at least 1. An integer above the
// number of servers means one batch.
func (p pace) size(servers int) (int, error) {
	invalid := &InputError{Field: "deploy.batch_size", Problem: "is neither an integer of 1 or more nor a percentage from 1% to 100%"}
	if share, found := strings.CutSuffix(p.configured, "%"); found {
		percent, err := strconv.Atoi(share)
		if err != nil || percent < 1 || percent > 100 {
			return 0, invalid
		}
		return max(servers*percent/100, 1), nil
	}
	number, err := strconv.Atoi(p.configured)
	if err != nil || number < 1 {
		return 0, invalid
	}
	return max(min(number, servers), 1), nil
}

// work is what a rollout replaces: the servers in the order of the
// inventory, the services that it replaces on each server in the order in
// which they are handled there, and the services that each service needs.
type work struct {
	servers  []string
	services map[string][]string
	needs    map[string][]string
	// ready holds the services of which a container of the release runs
	// on a server already: a run that continues a release finds them so.
	// Such a container has passed its readiness check, so a service that
	// needs the service does not wait for a further one.
	ready map[string]bool
}

// replaced returns the services that the rollout replaces on one server
// or more.
func (w work) replaced() map[string]bool {
	all := map[string]bool{}
	for _, server := range w.servers {
		for _, service := range w.services[server] {
			all[service] = true
		}
	}
	return all
}

// units returns the servers of a rollout in their order (REL-027), as
// units that a batch never splits: one server, or a group of servers that
// each run a service which another one of the group needs.
//
// A server that runs a service which another service needs comes no later
// than the first server that runs a service needing it, and the order of
// the inventory decides where the dependencies leave the order open. So
// the servers are taken in the order of the inventory. A server whose
// services find each service that they need on the server itself or on a
// server before it is the next one. Otherwise the servers that it needs
// come first: the next one is the first server among them that is such a
// one. Where there is none, the servers need each other, and the next
// unit is a group: the smallest set among them whose servers find what
// they need among themselves and before them.
func (w work) units() [][]string {
	replaced := w.replaced()
	remaining := slices.Clone(w.servers)
	before := map[string]bool{}
	// missing returns the services that the servers of a set need and
	// find neither among themselves nor before them.
	missing := func(set []string) []string {
		within := map[string]bool{}
		for _, server := range set {
			for _, service := range w.services[server] {
				within[service] = true
			}
		}
		var names []string
		for _, server := range set {
			for _, service := range w.services[server] {
				for _, needed := range w.needs[service] {
					if replaced[needed] && !within[needed] && !before[needed] {
						names = append(names, needed)
					}
				}
			}
		}
		return names
	}
	free := func(server string) bool { return len(missing([]string{server})) == 0 }
	// closed returns a set that holds a server and, for each service that
	// the set misses, a remaining server that runs it: the first one that
	// needs nothing itself, and otherwise the first one. The servers of
	// the set stand in the order of the inventory.
	closed := func(start string) []string {
		set := []string{start}
		for {
			needed := missing(set)
			if len(needed) == 0 {
				break
			}
			runs := func(server string) bool {
				return !slices.Contains(set, server) && slices.Contains(w.services[server], needed[0])
			}
			at := slices.IndexFunc(remaining, func(server string) bool { return runs(server) && free(server) })
			if at < 0 {
				at = slices.IndexFunc(remaining, runs)
			}
			set = append(set, remaining[at])
		}
		var inOrder []string
		for _, server := range remaining {
			if slices.Contains(set, server) {
				inOrder = append(inOrder, server)
			}
		}
		return inOrder
	}
	var units [][]string
	for len(remaining) > 0 {
		unit := closed(remaining[0])
		if len(unit) > 1 {
			if at := slices.IndexFunc(unit, free); at >= 0 {
				unit = []string{unit[at]}
			} else {
				for _, server := range slices.Clone(unit) {
					if set := closed(server); len(set) < len(unit) {
						unit = set
					}
				}
			}
		}
		units = append(units, unit)
		for _, server := range unit {
			for _, service := range w.services[server] {
				before[service] = true
			}
			remaining = slices.DeleteFunc(remaining, func(name string) bool { return name == server })
		}
	}
	return units
}

// batches forms the batches of a rollout from its units (REL-027):
// consecutive servers form a batch of the given size, and a batch is
// closed early when the next group does not fit.
func batches(units [][]string, size int) [][]string {
	var all [][]string
	var batch []string
	for _, unit := range units {
		if len(batch) > 0 && len(batch)+len(unit) > size {
			all = append(all, batch)
			batch = nil
		}
		batch = append(batch, unit...)
	}
	if len(batch) > 0 {
		all = append(all, batch)
	}
	return all
}

// stuck runs the batches of a rollout as the gate on the first container
// of a needed service lets them run (docs/spec/08-services.md, SVC-032):
// a service starts only after one new container of every service that it
// needs and that the rollout replaces is ready on some server. A
// container of the release that runs on a server already is such a
// container. It returns the services that never start, with their
// servers, or nothing when every batch runs to its end. With parallel
// services the services of one server wait only for the services that
// they need; otherwise each waits for the service before it on its
// server.
func (w work) stuck(batches [][]string, parallel bool) (services, servers []string) {
	replaced := w.replaced()
	ready := map[string]bool{}
	for service := range w.ready {
		ready[service] = true
	}
	for _, batch := range batches {
		pending := map[string][]string{}
		for _, server := range batch {
			pending[server] = slices.Clone(w.services[server])
		}
		for progress := true; progress; {
			progress = false
			for _, server := range batch {
				var waiting []string
				for _, service := range pending[server] {
					starts := !slices.ContainsFunc(w.needs[service], func(needed string) bool { return replaced[needed] && !ready[needed] })
					// One after another, a service waits for the one before
					// it on its server.
					if !parallel && len(waiting) > 0 {
						starts = false
					}
					if !starts {
						waiting = append(waiting, service)
						continue
					}
					ready[service], progress = true, true
				}
				pending[server] = waiting
			}
		}
		for _, server := range batch {
			if len(pending[server]) == 0 {
				continue
			}
			servers = append(servers, server)
			for _, service := range pending[server] {
				if !slices.Contains(services, service) {
					services = append(services, service)
				}
			}
		}
		if len(services) > 0 {
			return services, servers
		}
	}
	return nil, nil
}
