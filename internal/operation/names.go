package operation

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"sync"

	"github.com/brmnl/starshift/internal/check"
	"github.com/brmnl/starshift/internal/ingress"
	"github.com/brmnl/starshift/internal/lookup"
	"github.com/brmnl/starshift/internal/script"
)

// This file holds the checks of the preflight phase on the host names of
// routes with the TLS mode auto (docs/spec/07-tls-and-request-handling.md,
// TLS-006). All of their findings are warnings.

// The numbers of questions that are open at the same time: to the
// resolver of this machine, and to the ingress of one server.
const (
	openLookups = 16
	openChecks  = 4
)

// bounded calls f once for each index below count, at most limit calls at
// the same time, and returns when all have returned.
func bounded(count, limit int, f func(index int)) {
	slots := make(chan struct{}, limit)
	var work sync.WaitGroup
	for index := range count {
		slots <- struct{}{}
		work.Go(func() {
			defer func() { <-slots }()
			f(index)
		})
	}
	work.Wait()
}

// resolution is what the resolver of this machine stated about a name.
type resolution struct {
	addresses []netip.Addr
	err       error
}

// resolveNames resolves names on this machine, each once.
func (d *deployment) resolveNames(ctx context.Context, names []string) map[string]resolution {
	ask := d.request.Ingress.Lookup
	if ask == nil {
		ask = lookup.Addresses
	}
	slices.Sort(names)
	names = slices.Compact(names)
	answers := make([]resolution, len(names))
	bounded(len(names), openLookups, func(index int) {
		answers[index].addresses, answers[index].err = ask(ctx, names[index])
	})
	resolved := make(map[string]resolution, len(names))
	for index, name := range names {
		resolved[name] = answers[index]
	}
	return resolved
}

// pendingHosts returns the host names of the mode auto of the run for
// which the ingress of a server holds no certificate yet: all of them on
// a server whose ingress the operation creates. A certificate check that
// the ingress did not answer counts as none held.
func (s *site) pendingHosts(ctx context.Context) ([]string, error) {
	hosts := s.edge.auto
	container := s.edge.observed.Container
	if len(hosts) == 0 || s.edge.create || container == nil {
		return hosts, nil
	}
	held, errs := make([]bool, len(hosts)), make([]error, len(hosts))
	bounded(len(hosts), openChecks, func(index int) {
		held[index], _, errs[index] = s.reached.Ingress.Certificate(ctx, container.ID, hosts[index])
	})
	var pending []string
	for index, host := range hosts {
		if errs[index] != nil && ingress.Stopped(errs[index]) {
			return nil, errs[index]
		}
		if errs[index] != nil || !held[index] {
			pending = append(pending, host)
		}
	}
	return pending, nil
}

// notPublic returns the setting by which an ingress does not publish the
// ports 80 and 443 on a public address, or an empty text (TLS-006).
func notPublic(publish bool, bind string, http, https int) string {
	switch {
	case !publish:
		return "ingress.publish is false"
	case bind == "loopback":
		return "ingress.bind is loopback"
	case http != 80:
		return "ingress.http_port is " + strconv.Itoa(http)
	case https != 443:
		return "ingress.https_port is " + strconv.Itoa(https)
	}
	return ""
}

// checkNames makes the checks of TLS-006 on the servers on which the run
// uses the ingress. It resolves the host names of the mode auto for which
// a server holds no certificate yet on this machine, and compares the
// records with the address of the server in the inventory and with the
// addresses of its interfaces. A loopback address of an interface counts
// as no address of the server, because every machine has it. An error is
// that of a server which was lost.
func (d *deployment) checkNames(ctx context.Context, sites []*site) ([]check.Finding, []error) {
	pending := make([][]string, len(sites))
	errs := each(sites, func(s *site) error {
		hosts, err := s.pendingHosts(ctx)
		pending[slices.Index(sites, s)] = hosts
		return err
	})
	var names []string
	for index, s := range sites {
		if len(pending[index]) > 0 {
			names = append(append(names, pending[index]...), s.server.Host)
		}
	}
	if len(names) == 0 || d.stopped(ctx) {
		return nil, errs
	}
	resolved := d.resolveNames(ctx, names)
	if d.stopped(ctx) {
		return nil, errs
	}

	found := make([][]check.Finding, len(sites))
	compared := each(sites, func(s *site) error {
		index := slices.Index(sites, s)
		if len(pending[index]) == 0 || errs[index] != nil {
			return errs[index]
		}
		interfaces, err := script.ReadAddresses(ctx, s.link.Runner)
		var failed *script.FailedError
		if err != nil && !errors.As(err, &failed) {
			return &ingress.UnknownError{Server: s.server.Name, Step: "read the addresses of the server", Cause: err}
		}
		addresses := slices.Clone(resolved[s.server.Host].addresses)
		for _, address := range interfaces {
			if !address.IsLoopback() {
				addresses = append(addresses, address)
			}
		}
		found[index] = s.namesOf(pending[index], resolved, addresses, err != nil)
		return nil
	})
	var all []check.Finding
	for _, findings := range found {
		all = append(all, findings...)
	}
	return all, compared
}

// errNoAddress is the cause of a comparison that could not be made because
// no address of the server is known.
var errNoAddress = errors.New("neither its address in the inventory nor those of its interfaces are known")

// namesOf returns the findings of the host names of one server.
func (s *site) namesOf(hosts []string, resolved map[string]resolution, addresses []netip.Addr, incomplete bool) []check.Finding {
	var found []check.Finding
	for _, host := range hosts {
		switch answer := resolved[host]; {
		case errors.Is(answer.err, lookup.ErrNoRecord):
			found = append(found, check.NoRecord(s.server.Name, host))
		case answer.err != nil:
			found = append(found, check.Unresolved(s.server.Name, host, answer.err))
		case len(addresses) == 0:
			found = append(found, check.Unresolved(s.server.Name, host, errNoAddress))
		default:
			if finding := check.Records(s.server.Name, host, answer.addresses, addresses, incomplete); finding != nil {
				found = append(found, *finding)
			}
		}
	}
	reason := ""
	if settings := s.edge.observed.Settings; !s.edge.create && settings != nil {
		reason = notPublic(settings.Publish, settings.Bind, settings.HTTPPort, settings.HTTPSPort)
	} else if s.edge.create {
		reason = notPublic(s.edge.config.Publish, s.edge.config.Bind, s.edge.config.HTTPPort, s.edge.config.HTTPSPort)
	}
	if reason != "" {
		found = append(found, check.ChallengePorts(s.server.Name, hosts, reason))
	}
	return found
}
