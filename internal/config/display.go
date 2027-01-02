package config

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/size"
)

// Redacted stands for a value that output does not show.
const Redacted = "[redacted]"

// ScalarType is the type of a scalar as output writes it. The definition
// of the key gives it, never the way the value is written in the file.
type ScalarType int

// The types of scalars in output. A duration and a size are written as
// strings, such as "30s" and "512MiB".
const (
	TypeString ScalarType = iota + 1
	TypeBoolean
	TypeInteger
	TypeDecimal
)

// Shown is a value of an effective configuration as output shows it: with
// the type of its key, and without what the rules of redaction keep out of
// output.
type Shown struct {
	Kind Kind
	// Type is the type of a scalar.
	Type ScalarType
	// Text is the text of a scalar: true or false for a boolean, the
	// digits of a number as they are written, and the content of a string.
	// A size is written in the largest unit that gives a whole number.
	Text string
	// Entries holds the entries of a map in the order of the effective
	// configuration.
	Entries []ShownEntry
	// Items holds the items of a list.
	Items []Shown
	// InWords holds, for a map, the keys that it does not hold and whose
	// default is no value of the key, each with what applies, in the
	// order of the index. Output states them as comments.
	InWords []ShownDefault
	// Origin states where the value comes from. For a map that holds an
	// entry it concerns the map itself; its entries have their own.
	Origin Origin
}

// ShownDefault is a default that is no value of its key, in words.
type ShownDefault struct {
	Key   string
	Words string
}

// ShownEntry is one entry of a map of a Shown value.
type ShownEntry struct {
	Key   string
	Value Shown
}

// Display returns the effective configuration as the command config show
// shows it. Every scalar has the type that the definition of its key
// states, and the rules of redaction are applied:
//
//   - A scalar under a name that the user chose and that is sensitive,
//     such as a variable name in an environment map, is Redacted. A key
//     that the configuration format defines is never sensitive.
//   - A scalar that holds the value of a variable with a sensitive name is
//     Redacted, and so is one that holds the value of such a variable that
//     the template file read.
//   - The password in the user information part of a URL is replaced by
//     Redacted.
//
// A secret is shown as it is declared and referred to, by its name and the
// kind of its source: nothing resolves it. The rules concern display only,
// and no option turns them off.
//
// e is an effective configuration of c. Display changes neither, and it
// has no side effects.
func (c *Config) Display(e *Effective) Shown {
	index := c.index
	if index == nil {
		index = newSchema()
	}
	d := &displayer{inWords: defaultsInWords(), sensitive: c.sensitive, file: c.Source.shown()}
	return d.show(top(e.Document), index.top, false, Origin{})
}

// displayer turns an effective configuration into what output shows.
type displayer struct {
	// inWords holds the rows of the keys whose default is no value of the
	// key, by the key path.
	inWords map[string]builtin
	// sensitive holds the values of variables with a sensitive name that
	// the template file read.
	sensitive []string
	// file is the name of the configuration file in an origin.
	file string
}

// minRedacted is the smallest number of characters of a value that is
// looked for in other text. The removal of a shorter one would damage
// unrelated text.
const minRedacted = 4

// holdsOne reports whether a text holds one of the values, with or
// without the white space around it.
func holdsOne(text string, values []string) bool {
	return slices.ContainsFunc(values, func(value string) bool {
		value = strings.TrimSpace(value)
		return utf8.RuneCountInString(value) >= minRedacted && strings.Contains(text, value)
	})
}

// show returns a value as output shows it. f is the form of the key that
// holds the value, or nil where the index states none, and named is true
// for the value of a key that is a name chosen by the user. from is what
// the entries above the value state about its origin.
func (d *displayer) show(v value, f *form, named bool, from Origin) Shown {
	shown := d.content(v, f, named, from)
	shown.Origin = from.of(v, d.file)
	return shown
}

// content returns a value as output shows it, without its origin.
func (d *displayer) content(v value, f *form, named bool, from Origin) Shown {
	if f != nil && f.narrow != nil {
		if narrowed := f.narrow(v.effectivePath()); narrowed != nil {
			f = narrowed
		}
	}
	switch n := v.node; n.Kind {
	case KindMap:
		shown := Shown{Kind: KindMap, Entries: make([]ShownEntry, 0, len(n.Entries))}
		for _, e := range n.Entries {
			child, isName := memberForm(f, e.Key)
			shown.Entries = append(shown.Entries, ShownEntry{Key: e.Key, Value: d.show(v.member(e), child, isName, from.below(e))})
		}
		shown.InWords = d.defaultsOf(n, f)
		return shown
	case KindList:
		var element *form
		if list := alternativeOf(f, formList); list != nil {
			element = list.element
		}
		shown := Shown{Kind: KindList, Items: make([]Shown, 0, len(n.Items))}
		for i := range n.Items {
			shown.Items = append(shown.Items, d.show(v.item(i), element, false, from))
		}
		return shown
	default:
		if n.rendered && holdsOne(n.Text, d.sensitive) {
			return Shown{Kind: KindScalar, Type: TypeString, Text: Redacted}
		}
		return showScalar(v, f, named)
	}
}

// defaultsOf returns the defaults in words of the keys that a map of the
// form f does not hold.
func (d *displayer) defaultsOf(n *Node, f *form) []ShownDefault {
	m := alternativeOf(f, formMap)
	if m == nil {
		return nil
	}
	var defaults []ShownDefault
	for _, listed := range m.members {
		if listed.form == nil || listed.form.key == nil {
			continue
		}
		if _, held := n.Entry(listed.name); held {
			continue
		}
		row, stated := d.inWords[listed.form.key.path]
		if !stated {
			continue
		}
		if _, beside := n.Entry(row.beside); row.beside != "" && !beside {
			continue
		}
		defaults = append(defaults, ShownDefault{Key: listed.name, Words: row.words})
	}
	return defaults
}

// alternativeOf returns the form among those of f that takes a value of
// one of the kinds, or nil.
func alternativeOf(f *form, kinds ...formKind) *form {
	if f == nil {
		return nil
	}
	return f.alternative(kinds...)
}

// memberForm returns the form of the value of a key of a map, and whether
// the key is a name that the user chose and not a key that the index
// lists.
func memberForm(f *form, key string) (child *form, isName bool) {
	if m := alternativeOf(f, formMap); m != nil {
		if listed := m.member(key); listed != nil {
			return listed, false
		}
		if m.named != nil {
			return m.named, true
		}
	}
	// A secret reference is a map with the one key secret.
	if reference := alternativeOf(f, formReference); reference != nil && key == keySecret {
		return reference.element, false
	}
	return nil, false
}

// showScalar returns a scalar as output shows it.
func showScalar(v value, f *form, named bool) Shown {
	n := v.node
	shown := Shown{Kind: KindScalar, Type: TypeString, Text: n.Text}
	if named && isSensitive(v.name()) {
		shown.Text = Redacted
		return shown
	}
	for _, name := range n.Variables {
		if isSensitive(name) {
			shown.Text = Redacted
			return shown
		}
	}
	switch taken := scalarForm(v, f); {
	case taken == nil:
	case taken.kind == formBoolean:
		shown.Type = TypeBoolean
	case taken.kind == formInteger:
		shown.Type = TypeInteger
	case taken.kind == formDecimal:
		shown.Type = TypeDecimal
	case taken.kind == formSize:
		if bytes, err := size.Parse(n.Text); err == nil {
			shown.Text = size.Format(bytes)
		}
	}
	if shown.Type == TypeString {
		shown.Text = WithoutPasswords(shown.Text)
	}
	return shown
}

// scalarForm returns the form that takes a scalar as it is: the first of
// the forms of its key that reads it without a diagnostic. It returns nil
// when the key has no form for the scalar, and the scalar is then shown as
// a string.
func scalarForm(v value, f *form) *form {
	if f == nil {
		return nil
	}
	for _, alternative := range f.alternatives() {
		if !alternative.isScalar() {
			continue
		}
		trial := &report{}
		if trial.typed(v, alternative, ""); len(trial.diags) == 0 {
			return alternative
		}
	}
	return nil
}

// WithoutPasswords returns a text in which the password of every URL with
// a user information part is replaced by Redacted. A URL is a scheme,
// "://" and an authority; the user information part ends at the last "@"
// of the authority, and the password follows its first ":".
//
// A password that holds "/", "?" or "#" as it stands ends the authority
// early, so that the authority holds no "@". Such a text is no valid URL,
// and programs accept it all the same. Where the authority holds a ":"
// and an "@" follows later in the same word, everything from that ":" to
// the last "@" of the word is taken for the password. This also hides a
// harmless part of a URL with a port and an "@" in its path or query: a
// password that is shown is worse than a part of an address that is not.
// An authority that begins with "[" is an address in brackets and holds
// no user information.
func WithoutPasswords(text string) string {
	const (
		separator = "://"
		// endOfWord holds the characters that end a URL in a text, and
		// endOfAuthority those that end its authority as well.
		endOfWord      = " \t\r\n\"'<>"
		endOfAuthority = "/?#" + endOfWord
	)
	var out strings.Builder
	rest := text
	for {
		at := strings.Index(rest, separator)
		if at < 0 {
			break
		}
		out.WriteString(rest[:at+len(separator)])
		hasScheme := endsWithScheme(rest[:at])
		rest = rest[at+len(separator):]
		if !hasScheme {
			continue
		}
		authority := rest
		if end := strings.IndexAny(rest, endOfAuthority); end >= 0 {
			authority = rest[:end]
		}
		user := strings.LastIndexByte(authority, '@')
		if user < 0 && !strings.HasPrefix(authority, "[") && strings.Contains(authority, ":") {
			word := rest
			if end := strings.IndexAny(rest, endOfWord); end >= 0 {
				word = rest[:end]
			}
			user = strings.LastIndexByte(word, '@')
		}
		if user < 0 {
			continue
		}
		colon := strings.IndexByte(rest[:user], ':')
		if colon < 0 || colon+1 == user {
			continue
		}
		out.WriteString(rest[:colon+1] + Redacted)
		rest = rest[user:]
	}
	out.WriteString(rest)
	return out.String()
}

// endsWithScheme reports whether a text ends with the scheme of a URL: a
// letter followed by letters, digits, "+", "-" and ".".
func endsWithScheme(text string) bool {
	start := len(text)
	for start > 0 {
		c := text[start-1]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !letter && (c < '0' || c > '9') && c != '+' && c != '-' && c != '.' {
			break
		}
		start--
	}
	// The scheme starts at the first letter of the run.
	for start < len(text) {
		c := text[start]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			return true
		}
		start++
	}
	return false
}

// Lookup returns the part of the value at a key path, written as
// diagnostics write one: keys separated by ".", and the index of a list
// item in brackets, counted from 0, such as "services.web.command[1]". A
// key that holds a "." is found as it is written. The empty path names
// the value itself. Lookup reports false for a path that names no part.
func (s Shown) Lookup(path string) (Shown, bool) {
	if path == "" {
		return s, true
	}
	switch s.Kind {
	case KindMap:
		for _, e := range s.Entries {
			rest, found := strings.CutPrefix(path, e.Key)
			if !found {
				continue
			}
			if part, ok := e.Value.below(rest); ok {
				return part, true
			}
		}
	case KindList:
		if path[0] != '[' {
			break
		}
		end := strings.IndexByte(path, ']')
		if end < 0 || !isNumber(path[1:end]) {
			break
		}
		index, err := strconv.Atoi(path[1:end])
		if err != nil || index >= len(s.Items) {
			break
		}
		return s.Items[index].below(path[end+1:])
	case KindScalar:
	}
	return Shown{}, false
}

// below returns the part of the value that the rest of a key path names,
// after the key or the index of the value itself: nothing more, a "." and
// a further path, or the index of a list item.
func (s Shown) below(rest string) (Shown, bool) {
	switch {
	case rest == "":
		return s, true
	case rest[0] == '.' && len(rest) > 1 && s.Kind == KindMap:
		return s.Lookup(rest[1:])
	case rest[0] == '[' && s.Kind == KindList:
		return s.Lookup(rest)
	}
	return Shown{}, false
}
