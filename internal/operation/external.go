package operation

import (
	"context"
	"maps"
	"slices"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/definition"
	"github.com/brmnl/starshift/internal/deploy"
	"github.com/brmnl/starshift/internal/output"
)

// externalNetworks checks, in the preflight phase and before a question is
// asked, the external networks of every container that the run creates on a
// server (docs/spec/11-networking.md, NET-024). A container names the networks
// of the definition that it is created from, also where that is a record. The
// networks of the servers were listed before, so no server is asked.
func (d *deployment) externalNetworks() bool {
	var findings []check.Finding
	for _, s := range d.sites {
		for _, member := range d.created(s) {
			var names []string
			for _, network := range member.Container.Definition.Networks {
				names = append(names, network.Name)
			}
			findings = append(findings, check.ExternalNetworks(s.server.Name, member.Name, d.external(names), s.held)...)
		}
		stateful := d.createdStateful(s)
		for _, name := range slices.Sorted(maps.Keys(stateful)) {
			findings = append(findings, check.ExternalNetworks(s.server.Name, name, d.external(stateful[name].Networks), s.held)...)
		}
	}
	return d.findings(findings, output.PhasePreflight)
}

// external returns the names that are no network of the project and
// environment itself.
func (d *deployment) external(names []string) []string {
	own := []string{deploy.DefaultNetwork(d.namespace), definition.IngressNetwork(d.namespace.Project(), d.namespace.Environment())}
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(own, name) })
}

// externalNetworks checks the external networks that a task container takes
// over from its base service, on every server and before the run changes
// anything (NET-004, NET-024). A server is asked for its networks only where
// the task has one.
func (t *tasking) externalNetworks(ctx context.Context, rendered []definition.Task) bool {
	d := t.d
	found := make([][]check.Finding, len(d.sites))
	errs := each(d.sites, func(s *site) error {
		index := slices.Index(d.sites, s)
		var names []string
		for _, network := range rendered[index].Definition.Networks {
			names = append(names, network.Name)
		}
		if names = d.external(names); len(names) == 0 {
			return nil
		}
		held, err := s.reached.Networks(ctx, d.namespace, s.observed.Facts.IPv6)
		found[index] = check.ExternalNetworks(s.server.Name, t.place.Service, names, held.Listed)
		return err
	})
	if !d.answered(ctx, errs) {
		return false
	}
	return d.findings(slices.Concat(found...), output.PhasePreflight)
}
