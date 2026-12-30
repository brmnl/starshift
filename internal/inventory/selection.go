package inventory

import (
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/exit"
)

// The words of a selection.
const (
	// wordAll selects every item.
	wordAll = "all"
	// The characters of a term besides those of a name.
	exclusionMark = '-'
	operandMark   = '+'
	anySequence   = '*'
	anyCharacter  = '?'
)

// target states what a selection selects, for the wording of its errors.
type target struct {
	// option is the option that takes the selection, as it is typed.
	option string
	// one and many name what the option selects.
	one, many string
	// groups is true where a name can be that of a group.
	groups bool
}

// The two targets of a selection.
func ofServers() target {
	return target{option: "--servers", one: "server", many: "servers", groups: true}
}

func ofServices() target {
	return target{option: "--services", one: "service", many: "services"}
}

// term is one term of a selection: a name, the word all or a pattern, or
// several of them joined with "+", and all of it after "-" for an
// exclusion.
type term struct {
	// number is the place of the term in the selection, counted from 1
	// over every use of the option.
	number int
	// text is the term as it was typed.
	text      string
	exclusion bool
	// operands holds the parts that "+" joins. A term without "+" has one.
	operands []string
}

// parse separates the values of an option at their commas and reads each
// term. No value gives no term: the option was not given. The first term
// that is empty or malformed is an error that states its place.
func parse(of target, values []string) ([]term, *exit.StructuredError) {
	var terms []term
	number := 0
	for _, value := range values {
		for text := range strings.SplitSeq(value, ",") {
			number++
			operands, exclusion, fault := readTerm(text)
			if fault != "" {
				return nil, of.malformed(number, fault)
			}
			terms = append(terms, term{number: number, text: text, exclusion: exclusion, operands: operands})
		}
	}
	return terms, nil
}

// readTerm reads one term. It returns the operands and whether the term
// is an exclusion, or the fault of a term that is empty or malformed, as
// the words that follow "term <number>" in a message. A fault quotes the
// term only when every character of it is one that a term can hold.
func readTerm(text string) (operands []string, exclusion bool, fault string) {
	if text == "" {
		return nil, false, " is empty"
	}
	position := 0
	for _, character := range text {
		position++
		if !inTerm(character) {
			return nil, false, fmt.Sprintf(" holds at character %d a character that no name and no pattern holds", position)
		}
	}
	rest := text
	if rest[0] == exclusionMark {
		exclusion = true
		rest = rest[1:]
		if rest == "" {
			return nil, false, ", " + text + ", names nothing to exclude after the -"
		}
	}
	operands = strings.Split(rest, string(operandMark))
	// Every character is one byte here, so a length is a position.
	position = len(text) - len(rest) + 1
	for _, operand := range operands {
		switch {
		case operand == "":
			return nil, false, fmt.Sprintf(", %s, has no operand at character %d", text, position)
		case operand[0] == exclusionMark:
			return nil, false, fmt.Sprintf(", %s, has at character %d a - that begins no name; the - of an exclusion stands once, before the whole term", text, position)
		}
		position += len(operand) + 1
	}
	return operands, exclusion, ""
}

// inTerm reports whether a term can hold the character: the characters of
// a name, those of a pattern, and the marks of an operand and of an
// exclusion.
func inTerm(character rune) bool {
	switch {
	case character >= 'a' && character <= 'z', character >= '0' && character <= '9':
		return true
	case character == exclusionMark, character == operandMark, character == anySequence, character == anyCharacter:
		return true
	}
	return false
}

// isPattern reports whether an operand is a pattern.
func isPattern(operand string) bool {
	return strings.ContainsRune(operand, anySequence) || strings.ContainsRune(operand, anyCharacter)
}

// matches reports whether a name matches a pattern as a whole: "*" stands
// for any sequence of characters, also an empty one, and "?" for one
// character. The time is bounded by the product of the two lengths.
func matches(pattern, name string) bool {
	p, n := 0, 0
	// star is the place of the last "*" of the pattern that was passed,
	// and resume the place of the name from which it is tried again.
	star, resume := -1, 0
	for n < len(name) {
		switch {
		case p < len(pattern) && pattern[p] == anySequence:
			star, resume = p, n
			p++
		case p < len(pattern) && (pattern[p] == anyCharacter || pattern[p] == name[n]):
			p++
			n++
		case star >= 0:
			resume++
			p, n = star+1, resume
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == anySequence {
		p++
	}
	return p == len(pattern)
}

// universe is what a selection is evaluated against: the items that it
// can select, in the order of the result.
type universe struct {
	of target
	// items holds the names of the items.
	items []string
	// wide is the number of items, from the first one on, that the word
	// all and a pattern select. The items after them are selected by their
	// names only.
	wide int
	// places holds the place of each item by its name.
	places map[string]int
	// group returns the places of the items of a group. It is nil where
	// the items have no groups.
	group func(name string) ([]int, bool)
	// unknown returns the error for a name that is no item and no group.
	unknown func(name string) *exit.StructuredError
	// declared names the items for an error, such as "the inventory holds
	// the servers a and b and no group".
	declared func() string
}

// evaluate returns the items that the terms select: every item that a
// term other than an exclusion selects, without the items of any
// exclusion. The result has one entry for each item and holds one item or
// more. An exclusion is resolved by the rules of every other term.
func (u universe) evaluate(terms []term) ([]bool, *exit.StructuredError) {
	selected := make([]bool, len(u.items))
	excluded := make([]bool, len(u.items))
	inclusions := 0
	for _, t := range terms {
		set, fault := u.term(t)
		if fault != nil {
			return nil, fault
		}
		into := selected
		if t.exclusion {
			into = excluded
		} else {
			inclusions++
		}
		for place, holds := range set {
			into[place] = into[place] || holds
		}
	}
	if inclusions == 0 {
		return nil, u.of.onlyExclusions(terms)
	}
	remaining := 0
	for place := range selected {
		selected[place] = selected[place] && !excluded[place]
		if selected[place] {
			remaining++
		}
	}
	if remaining == 0 {
		return nil, u.of.nothingRemains(terms)
	}
	return selected, nil
}

// term returns the items of one term: those that every operand selects.
func (u universe) term(t term) ([]bool, *exit.StructuredError) {
	var set []bool
	for n, operand := range t.operands {
		of, fault := u.operand(operand)
		if fault != nil {
			return nil, fault
		}
		if n == 0 {
			set = of
			continue
		}
		for place := range set {
			set[place] = set[place] && of[place]
		}
	}
	for _, holds := range set {
		if holds {
			return set, nil
		}
	}
	return nil, u.of.emptyTerm(t)
}

// operand returns the items of one operand: all, a pattern or a name.
func (u universe) operand(operand string) ([]bool, *exit.StructuredError) {
	set := make([]bool, len(u.items))
	switch {
	case operand == wordAll:
		for place := range u.wide {
			set[place] = true
		}
	case isPattern(operand):
		matched := false
		for place := range u.wide {
			if matches(operand, u.items[place]) {
				set[place], matched = true, true
			}
		}
		if !matched {
			return nil, u.of.noMatch(operand, u.declared())
		}
	default:
		if place, found := u.places[operand]; found {
			set[place] = true
			return set, nil
		}
		var members []int
		found := false
		if u.group != nil {
			members, found = u.group(operand)
		}
		if !found {
			return nil, u.unknown(operand)
		}
		for _, place := range members {
			set[place] = true
		}
	}
	return set, nil
}

// named returns the names that the terms write in full, each once, in the
// order typed: those of every term, or without those of the exclusions.
func named(terms []term, exclusions bool) []string {
	var names []string
	seen := map[string]bool{}
	for _, t := range terms {
		if t.exclusion && !exclusions {
			continue
		}
		for _, operand := range t.operands {
			if operand != wordAll && !isPattern(operand) && !seen[operand] {
				seen[operand] = true
				names = append(names, operand)
			}
		}
	}
	return names
}

// written returns the selection as one value of the option.
func written(terms []term) string {
	texts := make([]string, len(terms))
	for i, t := range terms {
		texts[i] = t.text
	}
	return strings.Join(texts, ",")
}
