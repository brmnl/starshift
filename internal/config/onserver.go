package config

import "slices"

// keyServerEnvironment is the key of a service that holds its environment
// variables per server.
const keyServerEnvironment = "server_environment"

// OnServer returns the effective configuration as it applies to one
// server: step 7 of the order of evaluation. For every enabled service that
// runs on the server, the key environment holds the variables of the
// service with the matching server_environment entries merged in: first
// those of the groups of the server, then that of the server itself, which
// wins variable by variable. An entry of the result that such an entry
// supplied names the server or the group. Everything else is as in e, the
// key server_environment included, which stays as it is written.
//
// The environment of a service that does not run on the server is left as
// it is: no container of that service exists there. Two groups of one
// server never set a variable to different values, which the validation
// refuses, so the order of the groups decides nothing.
//
// It reports false for a name that is no server of the inventory. OnServer
// changes neither e nor its document.
func (e *Effective) OnServer(server string) (*Effective, bool) {
	place := slices.Index(e.Placement.Servers, server)
	if place < 0 || e.Document == nil {
		return nil, false
	}
	// The entries that apply, in their order of precedence, lowest first.
	var selectors []string
	for _, group := range e.Placement.Groups {
		if slices.Contains(group.Servers, place) {
			selectors = append(selectors, group.Name)
		}
	}
	selectors = append(selectors, server)

	applied := *e
	applied.Server = server
	services, found := e.Document.Entry(keyServices)
	if !found || services.Value.Kind != KindMap {
		return &applied, true
	}
	held := top(e.Document).member(services)
	changed := clone(services.Value)
	changed.Entries = slices.Clone(services.Value.Entries)
	for i, definition := range changed.Entries {
		runs := slices.ContainsFunc(e.Placement.Services, func(placed PlacedService) bool {
			return placed.Name == definition.Key && placed.Enabled && slices.Contains(placed.Servers, place)
		})
		if runs && definition.Value.Kind == KindMap {
			changed.Entries[i].Value = withServerEnvironment(held.member(definition), selectors)
		}
	}
	document := clone(e.Document)
	document.Entries = slices.Clone(e.Document.Entries)
	for i := range document.Entries {
		if document.Entries[i].Key == keyServices {
			document.Entries[i].Value = changed
		}
	}
	applied.Document = document
	return &applied, true
}

// withServerEnvironment returns the definition of a service with the
// variables of the server_environment entries of the selectors merged into
// its key environment, a later selector over an earlier one. It returns
// the definition itself when no entry applies. Each merged variable names
// its selector, and the environment and the alias through which the file
// holds it.
func withServerEnvironment(service value, selectors []string) *Node {
	definition := service.node
	perServer, found := definition.Entry(keyServerEnvironment)
	if !found || perServer.Value.Kind != KindMap {
		return definition
	}
	merged := &Node{Kind: KindMap}
	held, has := definition.Entry(keyEnvironment)
	if has && held.Value.Kind == KindMap {
		merged = clone(held.Value)
		merged.Entries = slices.Clone(held.Value.Entries)
	}
	applies := false
	for _, selector := range selectors {
		entry, found := perServer.Value.Entry(selector)
		if !found || entry.Value.Kind != KindMap {
			continue
		}
		for _, variable := range entry.Value.Entries {
			applies = true
			written := service.member(perServer).member(entry).member(variable)
			variable.Selector, variable.Environment = selector, written.environment
			variable.Merge, variable.Anchor = written.alias, written.anchor
			if at := slices.IndexFunc(merged.Entries, func(e Entry) bool { return e.Key == variable.Key }); at >= 0 {
				merged.Entries[at] = variable
			} else {
				merged.Entries = append(merged.Entries, variable)
			}
		}
	}
	if !applies {
		return definition
	}
	changed := clone(definition)
	changed.Entries = slices.Clone(definition.Entries)
	if at := slices.IndexFunc(changed.Entries, func(e Entry) bool { return e.Key == keyEnvironment }); at >= 0 {
		changed.Entries[at].Value = merged
	} else {
		changed.Entries = append(changed.Entries, Entry{Key: keyEnvironment, Value: merged})
	}
	return changed
}
