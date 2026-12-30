package config

import (
	"iter"
	"math/bits"
)

// serverSet is a set of servers of the inventory, by their places in it.
// A set takes one bit for each server, so that the placements of many
// services on many servers stay small, and that two sets are compared
// without a look at each server.
type serverSet []uint64

// newServerSet returns an empty set for an inventory of n servers.
func newServerSet(n int) serverSet {
	return make(serverSet, (n+63)/64)
}

// add puts the server at a place of the inventory into the set.
func (set serverSet) add(place int) {
	set[place/64] |= 1 << (place % 64)
}

// has reports whether the set holds the server at a place.
func (set serverSet) has(place int) bool {
	return place/64 < len(set) && set[place/64]&(1<<(place%64)) != 0
}

// join puts every server of another set into the set.
func (set serverSet) join(other serverSet) {
	for i := range min(len(set), len(other)) {
		set[i] |= other[i]
	}
}

// count returns the number of servers of the set.
func (set serverSet) count() int {
	n := 0
	for _, word := range set {
		n += bits.OnesCount64(word)
	}
	return n
}

// meets reports whether two sets share a server.
func (set serverSet) meets(other serverSet) bool {
	for i := range min(len(set), len(other)) {
		if set[i]&other[i] != 0 {
			return true
		}
	}
	return false
}

// all returns the places of the servers of the set in the order of the
// inventory.
func (set serverSet) all() iter.Seq[int] {
	return func(yield func(int) bool) {
		for i, word := range set {
			for word != 0 {
				place := i*64 + bits.TrailingZeros64(word)
				if !yield(place) {
					return
				}
				word &= word - 1
			}
		}
	}
}
