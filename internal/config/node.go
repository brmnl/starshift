package config

import "strings"

// Kind is the kind of a value of the document.
type Kind int

// The kinds of values.
const (
	KindScalar Kind = iota + 1
	KindMap
	KindList
)

// Style is the way a scalar is written. The type of a value follows from
// the definition of its key; the style matters only where that definition
// says so.
type Style int

// The styles of scalars.
const (
	// StylePlain is a scalar without quotes.
	StylePlain Style = iota + 1
	// StyleQuoted is a scalar in single or double quotes.
	StyleQuoted
	// StyleBlock is a literal or folded block scalar.
	StyleBlock
)

// Position is a place in the configuration file, counted from 1. The zero
// value means that there is no position.
type Position struct {
	Line   int
	Column int
}

// Node is a value of the document after the expansion of aliases and merge
// keys. Values that stand for the same anchor share their content, so a
// node is never changed after loading.
type Node struct {
	Kind Kind
	// Pos is the place of the value. For a value that an alias stands for,
	// it is the place of the alias.
	Pos Position
	// Anchor is the place of the anchored value that an alias stands for.
	// It is zero for a value that is written in place. The content below
	// such a node has the positions of the anchored value.
	Anchor Position
	// Text is the content of a scalar, exactly as written and without its
	// quotes.
	Text string
	// Style is the style of a scalar.
	Style Style
	// Variables holds the names of the variables that a scalar of an
	// effective configuration refers to, each once. Text is then the result
	// of the substitution, and it is one scalar of the type of its key
	// whatever it holds: it is never a null value. Variables is empty for a
	// scalar without a reference.
	Variables []string
	// Entries holds the entries of a map: those written in the map in
	// their order, followed by those that a merge key brought.
	Entries []Entry
	// Items holds the items of a list.
	Items []*Node

	// substituted is true for a scalar of an effective configuration whose
	// text the substitution changed: it held a variable reference or a
	// "$$". Such a scalar is checked against the type of its key after the
	// substitution.
	substituted bool
	// rendered is true for a value of the output of a template. A
	// diagnostic never quotes its text, which can hold what the template
	// read from an environment variable (CFG-022).
	rendered bool
	// invalid is true for a value that is not of the form of its key. The
	// error was reported, and the rules about the relationships of the
	// effective configuration leave the value out.
	invalid bool

	// size is the number of values of the node and its content. height is
	// the number of levels of maps and lists that the node spans.
	size   int
	height int
}

// unquoted reports whether no diagnostic quotes the text of a scalar: it
// holds the value of a variable, or it is output of a template.
func (n *Node) unquoted() bool {
	return len(n.Variables) > 0 || n.rendered
}

// Entry is one entry of a map.
type Entry struct {
	// Key is the key, taken as a string exactly as written.
	Key    string
	KeyPos Position
	Value  *Node
	// Merge is the place of the alias of the merge key that brought the
	// entry, and Anchor the place of the anchored map that this alias
	// refers to. Both are zero for an entry that is written in the map. In
	// an effective configuration they also name the alias through which
	// the map that held the entry was reached.
	Merge  Position
	Anchor Position
	// Environment names the environment whose entry supplied the entry of
	// an effective configuration: the entry and everything below it is
	// written under environments.<name>. It is empty for an entry of the
	// base configuration and in the document of a file.
	Environment string
	// Selector names the server or the group whose server_environment
	// entry supplied the entry, in the configuration as it applies to one
	// server. It is empty everywhere else. Environment, Merge and Anchor of
	// such an entry are those of the place where server_environment holds
	// it.
	Selector string
	// Default is true for an entry of an effective configuration that the
	// built-in default of its key supplied. No file holds such an entry:
	// its key and its value have no position, and so has everything below
	// it, except a value that the default takes over from another key.
	Default bool
	// Variable names the recognised environment variable, and Option the
	// command-line option, that supplied the entry of an effective
	// configuration. Both are empty for every other entry.
	Variable string
	Option   string
}

// supplied reports whether the entry is no entry of the file: a built-in
// default, a recognised environment variable or a command-line option
// supplied it. No diagnostic points at such an entry.
func (e Entry) supplied() bool {
	return e.Default || e.Variable != "" || e.Option != ""
}

// Entry returns the entry of a map with the given key.
func (n *Node) Entry(key string) (Entry, bool) {
	for _, e := range n.Entries {
		if e.Key == key {
			return e, true
		}
	}
	return Entry{}, false
}

// add appends an entry to a map.
func (n *Node) add(e Entry) {
	n.Entries = append(n.Entries, e)
	n.grow(e.Value)
}

// grow accounts for a value that became part of the content of n.
func (n *Node) grow(child *Node) {
	n.size += child.size
	if child.height+1 > n.height {
		n.height = child.height + 1
	}
}

// extensionPrefix starts the name of an extension key. Such a key is
// accepted at the top level and is no part of the configuration.
const extensionPrefix = "x-"

// withoutExtensions returns the top-level map without its extension keys.
// Their content was checked like every other part of the document, and the
// values that their anchors name stay where aliases refer to them.
func withoutExtensions(root *Node) *Node {
	return without(root, func(key string) bool { return strings.HasPrefix(key, extensionPrefix) })
}

// without returns a map without the entries whose keys are dropped. The map
// itself is returned when it holds no such entry.
func without(n *Node, dropped func(key string) bool) *Node {
	kept := &Node{Kind: KindMap, Pos: n.Pos, Anchor: n.Anchor, size: 1, height: 1}
	for _, e := range n.Entries {
		if !dropped(e.Key) {
			kept.add(e)
		}
	}
	if len(kept.Entries) == len(n.Entries) {
		return n
	}
	return kept
}
