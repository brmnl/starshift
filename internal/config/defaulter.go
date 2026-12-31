package config

import (
	"slices"
	"strings"
)

// defaulter knows the built-in default of every key at every place of one
// configuration, by the table of builtins. It fills the defaults into the
// effective configuration, which is step 8 of the order of evaluation, and
// it answers what a key has in effect: the value of the configuration
// where the key has a valid one, and otherwise its default.
//
// A default is computed from the values that the file gives and from the
// table, never from a default that was filled in before, so the result
// does not depend on the order in which the keys are filled. A default
// that is the same everywhere is one value, which every place shares: a
// value of a document is never changed.
type defaulter struct {
	schema *schema
	// rows holds the rows of the table by their key path, and shared the
	// value of each row whose default is the same everywhere.
	rows   map[string]*builtin
	shared map[string]*Node
	// project is the project name, which is the default of image.
	project string
	// top is the top-level map of the configuration: before step 8 the
	// one that the substitution gave, and afterwards the effective
	// configuration.
	top value

	// What the defaults ask of the configuration as a whole is noted once
	// by survey, so that the default of a key does not walk the
	// configuration again and the work stays in proportion to its size.

	// services holds the services by their names, each with what the
	// defaults of its keys depend on, and inventory the entries of the
	// servers.
	services  map[string]*serviceFacts
	inventory map[string]value
	// applications holds the names of the application services that are
	// enabled, in the order of the configuration.
	applications []string
	// hostSettings holds, for a host name in lower case and a setting of
	// the host name, the value of the first route of an enabled service
	// that sets it.
	hostSettings map[settingOfName]value
	// servers holds the names of the servers in the order of the
	// inventory, and first the place of the first server that a name of a
	// server or of a group stands for.
	servers []string
	first   map[string]int

	// interned holds, while step 8 runs, the maps that it added through
	// the keys below them, by their form and the values of their keys.
	// Two such maps with the same values are one map, which the places
	// share: the services of a configuration mostly have the same defaults.
	interned map[*form]map[[internedKeys]*Node]*Node
}

// internedKeys is the largest number of keys of a map that step 8 shares
// between places.
const internedKeys = 16

// serviceFacts states what the defaults of the keys of one service depend
// on.
type serviceFacts struct {
	v value
	// routed is true for a service with a route, command for one that
	// declares health.command, and stateful for a stateful service.
	routed, command, stateful bool
}

// settingOfName names a setting of a host name: the host name in lower
// case and the key of a route.
type settingOfName struct {
	host string
	key  string
}

// settingsOfHost returns the keys of a route that are settings of the host
// name and have a default (TLS-002).
func settingsOfHost() []string {
	return []string{"tls", "redirect_to_https", "access_log"}
}

// newDefaulter returns the defaults of one configuration.
func newDefaulter(index *schema, project string, top value) *defaulter {
	table := builtins()
	d := &defaulter{schema: index, rows: make(map[string]*builtin, len(table)), shared: map[string]*Node{}, project: project}
	for i := range table {
		row := &table[i]
		d.rows[row.path] = row
		switch {
		case row.text != "":
			node := scalarOf(row.text)
			if row.inQuotes {
				node.Style = StyleQuoted
			}
			d.shared[row.path] = node
		case row.empty != 0:
			d.shared[row.path] = &Node{Kind: row.empty}
		}
	}
	d.survey(top)
	return d
}

// survey makes top the configuration that the defaults are computed for,
// and notes what they ask of it as a whole: the services, the routes that
// set a setting of a host name, and the servers with their groups. It
// reads what the file holds, which the steps 8 and 9 do not change.
func (d *defaulter) survey(top value) {
	d.top = top
	d.services = map[string]*serviceFacts{}
	d.applications = nil
	d.hostSettings = map[settingOfName]value{}
	d.inventory = map[string]value{}
	d.servers = nil
	d.first = map[string]int{}

	services, _ := top.child(keyServices)
	for _, service := range services.children() {
		health, _ := service.child("health")
		facts := &serviceFacts{v: service, command: health.has(keyCommand), stateful: d.word(service, "stateful") == wordTrue}
		d.services[service.name()] = facts
		routes, _ := service.child("routes")
		entries := routes.elements()
		facts.routed = slices.ContainsFunc(entries, value.isMap)
		if d.word(service, "enabled") == wordFalse {
			continue
		}
		if !facts.stateful {
			d.applications = append(d.applications, service.name())
		}
		for _, route := range entries {
			for _, key := range settingsOfHost() {
				set, found := route.child(key)
				if !found {
					continue
				}
				for _, host := range hostNamesOf(route) {
					if _, earlier := d.hostSettings[settingOfName{host: host, key: key}]; !earlier {
						d.hostSettings[settingOfName{host: host, key: key}] = set
					}
				}
			}
		}
	}

	inventory, _ := top.child(keyServers)
	servers := inventory.children()
	for place, server := range servers {
		d.inventory[server.name()] = server
		d.servers = append(d.servers, server.name())
		d.first[server.name()] = place
	}
	// A name that is both a server and a group is refused by the
	// validation; it stands for the server here.
	for place, server := range servers {
		groups, _ := server.child("groups")
		for _, group := range groups.elements() {
			text, ok := group.word()
			if _, known := d.first[text]; ok && !known {
				d.first[text] = place
			}
		}
	}
}

// hostNamesOf returns the host names of a route in lower case.
func hostNamesOf(route value) []string {
	hosts, _ := route.child("hosts")
	words := hosts.words()
	names := make([]string, 0, len(words))
	for _, host := range words {
		text, _ := host.word()
		names = append(names, strings.ToLower(text))
	}
	return names
}

// filled returns the configuration with the built-in default of every key
// that has no value: step 8 of the order of evaluation.
func (d *defaulter) filled() *Node {
	d.interned = map[*form]map[[internedKeys]*Node]*Node{}
	document := d.fill(d.top, d.schema.top)
	d.interned = nil
	return document
}

// intern returns a map that step 8 added through the keys below it, or the
// map with the same values that it added at another place before. f is the
// form of the key of the map.
func (d *defaulter) intern(f *form, added *Node) *Node {
	m := f.alternative(formMap)
	if d.interned == nil || m == nil || len(m.members) > internedKeys {
		return added
	}
	// The entries stand in the order of the keys of the form, so the
	// values by the places of their keys state the whole map.
	var values [internedKeys]*Node
	at := 0
	for i, listed := range m.members {
		if at < len(added.Entries) && added.Entries[at].Key == listed.name {
			values[i] = added.Entries[at].Value
			at++
		}
	}
	if at != len(added.Entries) {
		return added
	}
	same := d.interned[f]
	if same == nil {
		same = map[[internedKeys]*Node]*Node{}
		d.interned[f] = same
	}
	if earlier, found := same[values]; found {
		return earlier
	}
	same[values] = added
	return added
}

// fill returns a value with the built-in default of every key below it
// that has no value. f is the form of the key that holds the value. A key
// that the file holds keeps its value, also one that is not valid: its
// error was reported. Nothing is changed in place: a map that gains an
// entry is copied, and everything else is shared with the value given.
func (d *defaulter) fill(v value, f *form) *Node {
	n := v.node
	if f == nil || n == nil || n.invalid {
		return n
	}
	switch n.Kind {
	case KindMap:
		return d.fillMap(v, f)
	case KindList:
		list := f.alternative(formList)
		if list == nil || list.element == nil {
			return n
		}
		filled := n
		for i, written := range n.Items {
			// Only a map or a list holds keys that can have a default.
			if written.Kind == KindScalar {
				continue
			}
			item := d.fill(v.item(i), list.element)
			if item == written {
				continue
			}
			if filled == n {
				filled = clone(n)
				filled.Items = slices.Clone(n.Items)
			}
			filled.Items[i] = item
		}
		return filled
	case KindScalar:
	}
	return n
}

// fillMap fills the defaults into a map: below the values that it holds,
// and for every key that it lacks and that has a default at this place.
// The added entries follow the written ones in the order of the index, and
// each is marked as a default.
func (d *defaulter) fillMap(v value, f *form) *Node {
	n := v.node
	m := f.alternative(formMap)
	if m == nil {
		return n
	}
	// below holds the values of the entries that gained a default below
	// them, by the place of the entry.
	var below map[int]*Node
	for i, e := range n.Entries {
		if e.Value.Kind == KindScalar {
			continue
		}
		member, _ := memberForm(f, e.Key)
		if filled := d.fill(v.member(e), member); filled != e.Value {
			if below == nil {
				below = map[int]*Node{}
			}
			below[i] = filled
		}
	}
	var added []Entry
	add := func(key string) {
		if _, held := n.Entry(key); held {
			return
		}
		if supplied := d.defaultOf(v, f, key); supplied != nil {
			if added == nil {
				added = make([]Entry, 0, len(m.members))
			}
			added = append(added, Entry{Key: key, Value: supplied, Default: true})
		}
	}
	for _, listed := range m.members {
		add(listed.name)
	}
	// A map whose names are a closed set has every name: each hook point
	// has its list.
	if m.named != nil && m.names != nil {
		for _, name := range m.names.known {
			add(name)
		}
	}
	if below == nil && added == nil {
		return n
	}
	filled := clone(n)
	filled.Entries = make([]Entry, len(n.Entries), len(n.Entries)+len(added))
	copy(filled.Entries, n.Entries)
	for i, value := range below {
		filled.Entries[i].Value = value
	}
	filled.Entries = append(filled.Entries, added...)
	return filled
}

// defaultOf returns the built-in default of a key of the map holder, with
// the defaults of the keys below it, or nil where the key has none.
// holderForm is the form of holder, which need not hold the key and need
// not be a map: for an entry that is written in its short form, the keys
// that it does not hold have their defaults all the same.
func (d *defaulter) defaultOf(holder value, holderForm *form, key string) *Node {
	f, _ := memberForm(holderForm, key)
	if f == nil {
		return nil
	}
	var supplied *Node
	// through is true for a map that exists through the keys below it.
	through := false
	path, listed := d.schema.paths[f]
	row := d.rows[path]
	switch {
	case !listed:
		if of := d.rows[d.schema.paths[holderForm]]; of != nil && of.option != nil {
			supplied = of.option(d, holder, key)
		}
	case row == nil || row.below:
		if f.alternative(formMap) != nil {
			supplied, through = &Node{Kind: KindMap}, true
		}
	case row.value != nil:
		supplied = row.value(d, holder)
	default:
		supplied = d.shared[path]
	}
	// Only a map, and a list that holds something, has keys below it that
	// can have a default of their own.
	if supplied == nil || supplied.Kind == KindScalar || (supplied.Kind == KindList && len(supplied.Items) == 0) {
		return supplied
	}
	supplied = d.fill(holder.member(Entry{Key: key, Value: supplied}), f)
	switch {
	case !through:
	case len(supplied.Entries) == 0:
		return nil
	default:
		supplied = d.intern(f, supplied)
	}
	return supplied
}

// formAt returns the form of the value at a key path of the effective
// configuration, or nil where the index has none.
func (d *defaulter) formAt(path []segment) *form {
	f := d.schema.top
	for _, s := range path {
		switch {
		case f == nil:
			return nil
		case s.isIndex:
			list := f.alternative(formList)
			if list == nil {
				return nil
			}
			f = list.element
		default:
			f, _ = memberForm(f, s.key)
		}
	}
	return f
}

// value returns what a key of a map has in the effective configuration:
// the value of the configuration where the key has one that is of its
// form, and otherwise the built-in default of the key at this place. It
// reports false for a key that has neither.
func (d *defaulter) value(holder value, key string) (value, bool) {
	if held, found := holder.effective(key); found {
		return held, true
	}
	if holder.node == nil {
		return value{}, false
	}
	supplied := d.defaultOf(holder, d.formAt(holder.effectivePath()), key)
	if supplied == nil {
		return value{}, false
	}
	return holder.member(Entry{Key: key, Value: supplied, Default: true}), true
}

// word returns the scalar that a key of a map has in the effective
// configuration, or an empty string where it has none. A scalar of the
// configuration that is no value, because its reference was not replaced,
// counts like a value that is not valid: the default stands in.
func (d *defaulter) word(holder value, key string) string {
	if held, found := holder.effective(key); found {
		if text, ok := held.word(); ok {
			return text
		}
		if held.node.Kind != KindScalar {
			return ""
		}
	}
	if holder.node == nil {
		return ""
	}
	if supplied := d.defaultOf(holder, d.formAt(holder.effectivePath()), key); supplied != nil && supplied.Kind == KindScalar {
		return supplied.Text
	}
	return ""
}

// below returns the value under a key of a map. Where the map holds no
// valid value there, the result is a map without entries that stands at
// the key, so that the defaults of its keys can be asked for.
func (d *defaulter) below(holder value, key string) value {
	// The services and the servers are found by their names, so that a
	// configuration with many of them is not walked for each.
	var held value
	found := false
	switch root, isRoot := rootKey(holder); {
	case isRoot && root == keyServices:
		if facts := d.services[key]; facts != nil {
			held, found = facts.v, true
		}
	case isRoot && root == keyServers:
		held, found = d.inventory[key]
	default:
		held, found = holder.effective(key)
	}
	if found {
		return held
	}
	return holder.member(Entry{Key: key, Value: &Node{Kind: KindMap}})
}

// rootKey returns the key of a value that stands directly in the top-level
// map of the effective configuration.
func rootKey(v value) (string, bool) {
	at := v.path
	if v.environment != "" {
		// The path of such a value starts with environments.<name>.
		if at == nil || at.parent == nil || at.parent.parent == nil || at.parent.parent.parent != nil {
			return "", false
		}
	} else if at == nil || at.parent != nil {
		return "", false
	}
	return at.key, !at.isIndex
}

// hold returns the map at a key path of the configuration, given as its
// keys, as below returns it for each of them.
func (d *defaulter) hold(keys ...string) value {
	at := d.top
	for _, key := range keys {
		at = d.below(at, key)
	}
	return at
}

// scalar returns the scalar at a key path of the effective configuration,
// given as its keys, or an empty string where there is none.
func (d *defaulter) scalar(keys ...string) string {
	last := len(keys) - 1
	return d.word(d.hold(keys[:last]...), keys[last])
}

// factsOf returns what is noted about the service in which a value stands:
// the service itself, or the one that holds the value. It returns nil for
// a value that stands in no service.
func (d *defaulter) factsOf(v value) *serviceFacts {
	// The path of the value is walked from its end. The name of the
	// service is the second step of the effective path, which follows
	// environments.<name> for a value of the entry of an environment.
	depth := 0
	for at := v.path; at != nil; at = at.parent {
		depth++
	}
	skipped := 0
	if v.environment != "" && depth >= 2 {
		skipped = 2
	}
	if depth-skipped < 2 {
		return nil
	}
	at := v.path
	for range depth - skipped - 2 {
		at = at.parent
	}
	if at.isIndex || at.parent.isIndex || at.parent.key != keyServices {
		return nil
	}
	return d.services[at.key]
}

// serviceOf returns the service in which a value stands.
func (d *defaulter) serviceOf(v value) (value, bool) {
	facts := d.factsOf(v)
	if facts == nil {
		return value{}, false
	}
	return facts.v, true
}
