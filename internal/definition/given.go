package definition

import (
	"slices"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/inventory"
)

// Given returns the names of the secrets that the configuration gives to
// a service on a server, in ascending order and each once: those that its
// environment refers to as it applies to that server, which holds the
// entries of server_environment for it, and the sources of its secrets
// list (docs/spec/12-secrets.md, SCT-010 and SCT-026). It returns none
// for a service that the configuration does not declare, that is
// disabled in the environment or that is not placed on the server: the
// configuration gives such a service no secret there.
//
// A definition that a release record holds names its secrets, and a
// record is data of a server. A command delivers a secret that a record
// names only where this function returns its name for the same service
// on the same server.
func Given(effective *config.Effective, inv *inventory.Inventory, service, server string) []string {
	if effective == nil || effective.Document == nil || inv == nil {
		return nil
	}
	placed, found := inv.Service(service)
	if !found || !placed.Enabled || !slices.Contains(placed.Servers, server) {
		return nil
	}
	applied, ok := effective.OnServer(server)
	if !ok {
		return nil
	}
	held := child(child(applied.Document, "services"), service)
	if held == nil || held.Kind != config.KindMap {
		return nil
	}
	var names []string
	if environment := child(held, "environment"); environment != nil && environment.Kind == config.KindMap {
		for _, entry := range environment.Entries {
			if name := textOf(child(entry.Value, "secret")); name != "" {
				names = append(names, name)
			}
		}
	}
	if list := child(held, "secrets"); list != nil && list.Kind == config.KindList {
		for _, item := range list.Items {
			// An entry is the name of a secret, or a map whose key source
			// names it (SCT-017).
			name := textOf(item)
			if name == "" {
				name = textOf(child(item, "source"))
			}
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return set(names)
}

// textOf returns the text of a scalar of the configuration, or the empty
// text for every other value.
func textOf(n *config.Node) string {
	if n == nil || n.Kind != config.KindScalar {
		return ""
	}
	return n.Text
}
