package secret

import "bytes"

// matcher finds every occurrence of every known form in a stream, one
// byte at a time and with one number as its state. It is the automaton of
// Aho and Corasick: a tree of the forms, in which each node stands for a
// beginning of a form, and for each node the longest proper end of its
// text that is a beginning of a form as well.
//
// A node is a number. The root is 0, and the nodes are numbered level by
// level, so that the children of a node have consecutive numbers. A
// matcher is not changed after it is built.
type matcher struct {
	// root holds the child of the root for each byte, and 0 for none.
	root [256]int
	// pairs holds one bit for every two bytes in a row: it is set when a
	// form begins with them. The first byte counts 256, the second 1.
	pairs [1 << 16 / 64]uint64
	// first holds the number of the first child of each node. The
	// children of node n are first[n] to first[n+1]-1, ordered by their
	// bytes.
	first []int
	// label holds the byte that leads from its parent to each node.
	label []byte
	// fail holds, for each node, the node of the longest proper end of
	// its text that is a beginning of a form.
	fail []int
	// depth holds the length of the text of each node.
	depth []int
	// match holds, for each node, the length of the longest form that
	// its text ends with, and 0 for none.
	match []int
}

// newMatcher builds the matcher of the forms, which are sorted, differ
// from each other and have two bytes or more each.
func newMatcher(forms [][]byte) *matcher {
	// A form brings one node for each byte after the beginning that it
	// shares with the form before it.
	nodes := 1
	for i, form := range forms {
		nodes += len(form)
		if i > 0 {
			nodes -= shared(forms[i-1], form)
		}
	}
	m := &matcher{
		first: make([]int, 0, nodes+1),
		label: make([]byte, 1, nodes),
		fail:  make([]int, 1, nodes),
		depth: make([]int, 1, nodes),
		match: make([]int, 1, nodes),
	}
	// group holds the forms that share the text of a node: forms[lo:hi].
	type group struct{ lo, hi int }
	level, next := []group{{0, len(forms)}}, []group(nil)
	for parent, depth := 0, 0; len(level) > 0; depth++ {
		next = next[:0]
		for _, g := range level {
			m.first = append(m.first, len(m.label))
			lo := g.lo
			if lo < g.hi && len(forms[lo]) == depth {
				// The form that ends at the node sorts first.
				lo++
			}
			for lo < g.hi {
				b := forms[lo][depth]
				hi := lo + 1
				for hi < g.hi && forms[hi][depth] == b {
					hi++
				}
				m.add(parent, b, len(forms[lo]) == depth+1)
				next = append(next, group{lo, hi})
				lo = hi
			}
			parent++
		}
		level, next = next, level
	}
	m.first = append(m.first, len(m.label))
	return m
}

// shared returns the length of the beginning that two forms share.
func shared(a, b []byte) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// add appends the child of a node for a byte. Every node of a lower
// number has its children already.
func (m *matcher) add(parent int, b byte, ends bool) {
	node := len(m.label)
	fail := 0
	if parent == 0 {
		m.root[b] = node
	} else {
		fail = m.step(m.fail[parent], b)
	}
	depth := m.depth[parent] + 1
	if depth == 2 {
		pair := uint(m.label[parent])<<8 | uint(b)
		m.pairs[pair>>6] |= 1 << (pair & 63)
	}
	match := m.match[fail]
	if ends {
		match = depth
	}
	m.label = append(m.label, b)
	m.fail = append(m.fail, fail)
	m.depth = append(m.depth, depth)
	m.match = append(m.match, match)
}

// empty reports whether the matcher knows no form.
func (m *matcher) empty() bool {
	return len(m.label) == 1
}

// begins reports whether a form begins with the two bytes.
func (m *matcher) begins(a, b byte) bool {
	pair := uint(a)<<8 | uint(b)
	return m.pairs[pair>>6]&(1<<(pair&63)) != 0
}

// step returns the node after a byte: the node of the longest end of the
// stream that is a beginning of a form.
func (m *matcher) step(node int, b byte) int {
	for {
		if next := m.child(node, b); next != 0 {
			return next
		}
		if node == 0 {
			return 0
		}
		node = m.fail[node]
	}
}

// child returns the child of a node for a byte, and 0 for none.
func (m *matcher) child(node int, b byte) int {
	if node == 0 {
		return m.root[b]
	}
	lo, hi := m.first[node], m.first[node+1]
	if hi-lo == 1 {
		// Most nodes lie inside one form and have one child.
		if m.label[lo] == b {
			return lo
		}
		return 0
	}
	if i := bytes.IndexByte(m.label[lo:hi], b); i >= 0 {
		return lo + i
	}
	return 0
}
