package config

import (
	"slices"
	"strings"
)

// schema is the index of keys as a tree of forms: what the top-level map
// takes, and below it what each key takes.
type schema struct {
	// keys holds the rows of the index.
	keys []key
	// top is the form of the top-level map of a file.
	top *form
	// paths holds the key path of the index for every form that has one:
	// that of a row, and that of a map or list which its keys imply. A
	// key that has the form of another key shares the forms below it, so
	// such a form has the path below the other key.
	paths map[*form]string
	// faults states what is wrong with the index itself, such as a key
	// below a key that takes no map. It is empty, which a test checks.
	faults []string
}

// The parts of a key path of the index that stand for more than one key.
const (
	// itemSuffix ends the path of the items of a list.
	itemSuffix = "[]"
	// placeholderStart starts a part that stands for a name, such as
	// <name>.
	placeholderStart = "<"
	placeholderEnd   = ">"
)

// assembly builds a schema from the rows of the index.
type assembly struct {
	schema *schema
	rows   map[string]*key
	forms  map[string]*form
	// alike holds the paths of the keys with the form of another key whose
	// form is complete.
	alike map[string]bool
}

// newSchema builds the tree of forms from the index. Every key path gets a
// form: that of its row, or for a map or list without a row the form that
// its keys imply.
func newSchema() *schema {
	s := &schema{keys: index(), top: &form{kind: formMap}}
	a := &assembly{
		schema: s,
		rows:   make(map[string]*key, len(s.keys)),
		forms:  map[string]*form{topLevel: s.top},
		alike:  map[string]bool{},
	}
	for i := range s.keys {
		k := &s.keys[i]
		if _, twice := a.rows[k.path]; twice {
			a.fault(k.path, "the key is listed twice")
		}
		if k.implied == (k.owner != "") || k.implied == (k.tier != 0) {
			a.fault(k.path, "a key has an owner and a tier, or it is implied")
		}
		a.rows[k.path] = k
	}
	for i := range s.keys {
		a.place(s.keys[i].path)
	}
	for i := range s.keys {
		a.like(&s.keys[i])
	}
	for i := range s.keys {
		a.refusals(&s.keys[i])
	}
	describe(s.top, map[*form]bool{})
	s.paths = make(map[*form]string, len(a.forms))
	for path, f := range a.forms {
		s.paths[f] = path
	}
	return s
}

// fault notes what is wrong with a row of the index.
func (a *assembly) fault(path, problem string) {
	a.schema.faults = append(a.schema.faults, path+": "+problem)
}

// split returns the path of the map or list that holds a key, and the last
// part of the path of the key.
func split(path string) (holder, last string) {
	if rest, isItem := strings.CutSuffix(path, itemSuffix); isItem {
		return rest, itemSuffix
	}
	dot := strings.LastIndexByte(path, '.')
	if dot < 0 {
		return topLevel, path
	}
	return path[:dot], path[dot+1:]
}

// place returns the form of a key path. It builds the form at the first
// call, and before it the form of the map or list that holds the key.
func (a *assembly) place(path string) *form {
	if f, placed := a.forms[path]; placed {
		return f
	}
	holderPath, last := split(path)
	holder := a.place(holderPath)

	f := &form{}
	if row := a.rows[path]; row != nil {
		*f = row.is
		if row.like != "" {
			// The form of the other key replaces this one when every
			// key is placed.
			f.kind = formMap
		}
		f.key = row
	}
	a.forms[path] = f

	switch {
	case last == itemSuffix:
		if list := a.holding(holderPath, holder, formList); list != nil {
			list.element = f
		}
	case strings.HasPrefix(last, extensionPrefix+placeholderStart):
		if m := a.holding(holderPath, holder, formMap); m != nil {
			m.extension = f
		}
	case strings.HasPrefix(last, placeholderStart):
		if m := a.holding(holderPath, holder, formMap); m != nil {
			m.named = f
		}
	default:
		if m := a.holding(holderPath, holder, formMap); m != nil {
			m.members = append(m.members, member{name: last, form: f})
		}
	}
	return f
}

// holding returns the part of a form that holds keys or items: its map or
// its list. A form without a row is a map or a list as its first key
// implies.
func (a *assembly) holding(path string, holder *form, kind formKind) *form {
	if holder.kind == 0 {
		holder.kind = kind
	}
	part := holder.alternative(kind)
	if part == nil {
		a.fault(path, "the key holds keys or items and takes neither a map nor a list for them")
	}
	return part
}

// like gives a key the form of another key, without the keys that it does
// not take and with the keys that the index lists below it.
func (a *assembly) like(k *key) {
	if k.like == "" || a.alike[k.path] {
		return
	}
	a.alike[k.path] = true
	if other := a.rows[k.like]; other != nil {
		a.like(other)
	}
	source, found := a.forms[k.like]
	if !found {
		a.fault(k.path, "the key has the form of "+k.like+", which is no key")
		return
	}
	target := a.forms[k.path]
	own := target.members

	copied := *source
	copied.key = k
	if copied.kind == formEither {
		copied.or = slices.Clone(source.or)
	}
	m := source.alternative(formMap)
	if m == nil && (len(own) > 0 || len(k.except) > 0) {
		a.fault(k.path, "the key has keys of its own or leaves keys out, and the form of "+k.like+" takes no map")
	}
	if m != nil && (len(own) > 0 || len(k.except) > 0 || k.like == topLevel) {
		kept := *m
		kept.members = nil
		kept.refused = map[string]refusal{}
		kept.extension = nil
		for _, entry := range m.members {
			switch {
			case k.like == topLevel && notPerEnvironment(entry.name) != "":
			case slices.Contains(k.except, entry.name):
				kept.refused[entry.name] = refusal{code: codeKeyNotPermitted, message: "the key is not permitted here: " + k.whyNot}
			default:
				kept.members = append(kept.members, entry)
			}
		}
		kept.members = append(kept.members, own...)
		if copied.kind == formEither {
			copied.or[slices.Index(source.or, m)] = &kept
		} else {
			kept.key = k
			copied = kept
		}
	}
	*target = copied
}

// refusals notes the keys that a map does not take although a user may
// expect them: the keys of another map, and the keys that are known under
// another name.
func (a *assembly) refusals(k *key) {
	if k.notHere == "" && len(k.renamed) == 0 {
		return
	}
	m := a.forms[k.path].alternative(formMap)
	if m == nil {
		a.fault(k.path, "the key refuses keys and takes no map")
		return
	}
	refused := m.refused
	if refused == nil {
		refused = map[string]refusal{}
	}
	for name, hint := range k.renamed {
		refused[name] = refusal{code: codeKeyUnknown, message: unknownKey, hint: hint}
	}
	if k.notHere != "" {
		other := a.forms[k.notHere]
		if other == nil || other.alternative(formMap) == nil {
			a.fault(k.path, "the keys of "+k.notHere+" are refused, which is no map")
			return
		}
		for _, entry := range other.alternative(formMap).members {
			if m.member(entry.name) == nil {
				refused[entry.name] = refusal{code: codeKeyNotPermitted, message: "the key is not permitted here: " + k.whyNotHere}
			}
		}
	}
	m.refused = refused
}

// describe states for every form below f what it takes.
func describe(f *form, done map[*form]bool) {
	if f == nil || done[f] {
		return
	}
	done[f] = true
	f.accepted = f.describe()
	for _, entry := range f.members {
		describe(entry.form, done)
	}
	for _, alternative := range f.or {
		describe(alternative, done)
	}
	describe(f.named, done)
	describe(f.element, done)
	describe(f.extension, done)
}

// requires states what the form takes, to end a message.
func (f *form) requires() string {
	if f.accepted != "" {
		return f.accepted
	}
	return f.describe()
}

// memberNames returns the keys of a map that the index lists.
func (f *form) memberNames() []string {
	names := make([]string, 0, len(f.members))
	for _, entry := range f.members {
		names = append(names, entry.name)
	}
	return names
}
