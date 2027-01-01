package fault

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/engine"
	"github.com/brmnl/starshift/internal/state"
)

// The files of the ingress configuration that decide the current
// container of a service with a route (docs/design/design.md, section
// 4.2, rule 1; docs/design/ingress.md, section 2). The pointer files lie
// below one directory of the ingress configuration.
const (
	upstreamsDir = state.IngressDir + "/upstreams"
	liveHeading  = "# starshift generation "
)

// routed returns, for every service that the site records of the live
// ingress generation hold an entry for, the identifier of its current
// container: the container that carries the upstream alias which the
// pointer file of the service holds, or the empty text where the entry
// has no upstream or no container carries it. The upstream alias of a container is its
// name without the project and the environment (rule R3, step 1).
//
// A server without an ingress, and a file that cannot be read as what it
// is, name no such service: the record of a service then decides, as for
// a service without a route.
func routed(ctx context.Context, files Files, containers []engine.ContainerSummary) (map[serviceKey]string, error) {
	current := map[serviceKey]string{}
	live, err := files.ReadFile(ctx, state.LiveFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return current, nil
	case err != nil:
		return nil, err
	}
	first, _, _ := strings.Cut(string(live), "\n")
	digits, _, _ := strings.Cut(strings.TrimPrefix(first, liveHeading), ";")
	// A file that names no generation names no service with a route.
	if digits == "" || strings.Trim(digits, "0123456789") != "" || len(digits) > 18 || !strings.HasPrefix(first, liveHeading) {
		return current, nil
	}
	number, err := strconv.ParseUint(digits, 10, 63)
	if err != nil {
		return nil, err
	}
	if number == 0 {
		return current, nil
	}
	sites := state.Generation(number).SitesDir()
	names, err := readDir(ctx, files, sites)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := files.ReadFile(ctx, sites+"/"+name)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		var site struct {
			Project     string `json:"project"`
			Environment string `json:"environment"`
			Services    map[string]struct {
				Upstream json.RawMessage `json:"upstream"`
			} `json:"services"`
		}
		if json.Unmarshal(data, &site) != nil {
			continue
		}
		for service, entry := range site.Services {
			// An entry without an upstream states that the service has
			// no current container (design, section 4.2, item 1).
			key := serviceKey{site.Project, site.Environment, service}
			current[key] = ""
			if text := strings.TrimSpace(string(entry.Upstream)); text == "" || text == "null" {
				continue
			}
			pointer, err := files.ReadFile(ctx, upstreamsDir+"/"+site.Project+"-"+site.Environment+"/"+service)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				return nil, err
			}
			alias, whole := strings.CutSuffix(string(pointer), "\n")
			if !whole || alias == "" {
				continue
			}
			for _, c := range containers {
				if owner, ok := keyOf(c.Labels); ok && owner == key && c.Name == site.Project+"-"+site.Environment+"-"+alias {
					current[key] = c.ID
				}
			}
		}
	}
	return current, nil
}

// mark applies the rule of the services with a route to the records of an
// observation: the record of such a service states its current container
// by the pointer file.
func mark(records map[serviceKey]record, current map[serviceKey]string) {
	for key, r := range records {
		id, has := current[key]
		r.routed, r.pointed = has, id
		records[key] = r
	}
	for key, id := range current {
		if _, known := records[key]; !known {
			records[key] = record{routed: true, pointed: id}
		}
	}
}

// ingressChanged reads the current container of every service with a
// route after a fixed script changed a file that decides it: live.caddy,
// with which an entry gains or loses its upstream, or a pointer file. It
// checks the change against invariant 5: the current container of a
// service changes once in a run, to a container that the run created.
// The caller holds the lock.
func (m *Monitor) ingressChanged(ctx context.Context, call Call) {
	if call.Path != state.LiveFile && !strings.HasPrefix(call.Path, upstreamsDir+"/") {
		return
	}
	containers, err := m.eng.ContainerList(ctx, nil)
	if err != nil {
		m.violate(9, call, "the containers cannot be listed after the change of %s: %v", call.Path, err)
		return
	}
	current, err := routed(ctx, m.files, containers)
	if err != nil {
		m.violate(9, call, "the ingress configuration cannot be read after the change of %s: %v", call.Path, err)
		return
	}
	before := map[serviceKey]string{}
	for key, r := range m.records {
		before[key] = r.current()
	}
	mark(m.records, current)
	for key, r := range m.records {
		after := r.current()
		if before[key] == after {
			continue
		}
		m.services[key] = true
		if m.promoted[key] {
			m.violate(5, call, "the current container of %s changes again after the run made a container current", key)
		}
		if after != "" {
			m.promoted[key] = true
			if !m.created[after] {
				m.violate(5, call, "the pointer file of %s names the container %s, which the run did not create", key, after)
			}
		}
	}
}
