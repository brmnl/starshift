package config

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/size"
)

// formKind is the type of value that a form takes.
type formKind int

// The kinds of forms.
const (
	formString formKind = iota + 1
	formBoolean
	formInteger
	formDecimal
	formDuration
	formSize
	// formMap is a map: with the keys that the index lists below it, with
	// keys that are names, or with both.
	formMap
	// formList is a list.
	formList
	// formReference is a secret reference: a map with the one key secret.
	formReference
	// formAny is a value that is not validated: the content of an
	// extension key.
	formAny
	// formEither is one of several forms.
	formEither
)

// keySecret is the one key of a secret reference.
const keySecret = "secret"

// rule is a pattern that the text of a string or the name of a key follows.
type rule struct {
	// accepted states what the rule accepts, and ends a message.
	accepted string
	// accepts reports whether a text follows the rule.
	accepts func(text string) bool
	// known lists the texts that the rule accepts, when they are few. A
	// suggestion for a key that the rule does not accept is taken from it.
	known []string
	// why states what is wrong with a text that the rule does not accept.
	// It is nil for a rule whose description says enough. What it returns
	// may quote the text, so it is used only for a value that is written
	// in the file.
	why func(text string) string
}

// refusal states why a key that is known elsewhere, or known under another
// name, is not accepted in a map.
type refusal struct {
	code    string
	message string
	hint    string
}

// form states what a key takes: the type of its value and, where the
// owning requirement states them as a matter of structure, the allowed
// values, the range or the pattern. A form is built once and never changed.
type form struct {
	kind formKind
	// key is the row of the index that the form belongs to. It is nil for
	// a form inside another, such as that of the items of a list of
	// strings.
	key *key
	// words holds the allowed values of a string or of a boolean. It is
	// empty when every value of the type is allowed.
	words []string
	// rule is the pattern of a string or of a decimal number.
	rule *rule
	// low and high are the range of an integer, or of a size in bytes,
	// when ranged is true. A high of zero means that there is no upper end.
	low, high int64
	ranged    bool
	// span is the range of a duration.
	span span
	// wholeSeconds is true for a duration that takes whole seconds only.
	wholeSeconds bool
	// inQuotes is true for a string that is written in quotes or as a
	// block scalar and never as a plain scalar: a file mode (CFG-007).
	inQuotes bool
	// members holds the keys of a map that the index lists, in the order
	// of the index.
	members []member
	// named is the form of the values of a map under keys that are names,
	// and names the rule of those keys. A map without named takes the keys
	// of members only.
	named *form
	names *rule
	// extension is the form of the values of a map under extension keys,
	// whose names start with "x-". It is nil for a map that takes none.
	extension *form
	// refused holds the keys that a map does not take although they are
	// known, each with what the diagnostic says.
	refused map[string]refusal
	// element is the form of the items of a list, and of the name of a
	// secret reference.
	element *form
	// least and most are the range of the number of items of a list or of
	// entries of a map. A most of zero means that there is no upper end.
	least, most int
	// or holds the forms of which a value takes one. No two of them take a
	// map, and no two a list.
	or []*form
	// narrow returns the form that applies at a key path of the effective
	// configuration, or nil when the form applies as it is.
	narrow func(path []segment) *form
	// advice is the hint of a diagnostic about a value of another type.
	advice string
	// accepted states what the form takes, and ends a message.
	accepted string
}

// member is one key of a map that the index lists.
type member struct {
	name string
	form *form
}

// str returns the form of a string. Without a rule every string is taken.
func str(rules ...*rule) form {
	f := form{kind: formString}
	if len(rules) > 0 {
		f.rule = rules[0]
	}
	return f
}

// word returns the form of a string with a closed set of values.
func word(values ...string) form {
	return form{kind: formString, words: values}
}

// inQuotes returns the form of a string that is not accepted as a plain
// scalar. A file mode is one: without quotes, other readers of YAML take
// 0400 as a number, and not all of them as the same one, so that a file
// that passed through such a reader would state other permissions.
func inQuotes(f form) form {
	f.inQuotes = true
	return f
}

// boolean returns the form of a boolean.
func boolean() form {
	return form{kind: formBoolean}
}

// onlyFalse returns the form of a boolean that takes false only.
func onlyFalse() form {
	return form{kind: formBoolean, words: []string{"false"}}
}

// integer returns the form of an integer from low to high. A high of zero
// means that there is no upper end.
func integer(low, high int64) form {
	return form{kind: formInteger, low: low, high: high, ranged: true}
}

// decimal returns the form of a decimal number that follows a rule.
func decimal(r *rule) form {
	return form{kind: formDecimal, rule: r}
}

// period returns the form of a duration from low to high.
func period(low, high time.Duration) form {
	return form{kind: formDuration, span: span{min: low, max: high}}
}

// periodOrZero returns the form of a duration from low to high that also
// takes 0s, to which the definition of the key gives a meaning.
func periodOrZero(low, high time.Duration) form {
	return form{kind: formDuration, span: span{min: low, max: high, zero: true}}
}

// inWholeSeconds returns the form of a duration that takes whole seconds
// only.
func (f form) inWholeSeconds() form {
	f.wholeSeconds = true
	return f
}

// sized returns the form of a size from low to high bytes. A high of zero
// means that there is no upper end.
func sized(low, high int64) form {
	return form{kind: formSize, low: low, high: high, ranged: true}
}

// mapping returns the form of a map whose keys the index lists below the
// key.
func mapping() form {
	return form{kind: formMap}
}

// namedMap returns the form of a map whose keys are names that follow a
// rule and whose values the index lists below the key.
func namedMap(names *rule) form {
	return form{kind: formMap, names: names}
}

// mapOf returns the form of a map from names to values of one form. names
// is nil when every key is taken.
func mapOf(names *rule, value form) form {
	return form{kind: formMap, names: names, named: &value}
}

// mapWith returns the form of a map with the given keys, which the index
// does not list one by one.
func mapWith(members ...member) form {
	return form{kind: formMap, members: members}
}

// option returns one key of such a map.
func option(name string, f form) member {
	return member{name: name, form: &f}
}

// listed returns the form of a list whose items the index lists below the
// key.
func listed() form {
	return form{kind: formList}
}

// listOf returns the form of a list of items of one form.
func listOf(item form) form {
	return form{kind: formList, element: &item}
}

// count returns the form of a list or map with a number of items or
// entries from least to most. A most of zero means that there is no upper
// end.
func (f form) count(least, most int) form {
	f.least, f.most = least, most
	return f
}

// reference returns the form of a secret reference: { secret: <name> }.
func reference() form {
	name := str(secretNames())
	return form{kind: formReference, element: &name}
}

// anything returns the form of a value that is not validated.
func anything() form {
	return form{kind: formAny}
}

// either returns the form of a value that takes one of several forms.
func either(forms ...form) form {
	f := form{kind: formEither}
	for _, alternative := range forms {
		f.or = append(f.or, &alternative)
	}
	return f
}

// advised returns the form with the hint of a diagnostic about a value of
// another type.
func (f form) advised(advice string) form {
	f.advice = advice
	return f
}

// narrowed returns the form with a function that gives the form at a key
// path.
func (f form) narrowed(narrow func(path []segment) *form) form {
	f.narrow = narrow
	return f
}

// alternatives returns the forms of which a value takes one.
func (f *form) alternatives() []*form {
	if f.kind == formEither {
		return f.or
	}
	return []*form{f}
}

// alternative returns the form that takes a value of one of the given
// kinds, or nil when there is none.
func (f *form) alternative(kinds ...formKind) *form {
	for _, alternative := range f.alternatives() {
		for _, kind := range kinds {
			if alternative.kind == kind {
				return alternative
			}
		}
	}
	return nil
}

// member returns the form of a key of a map that the index lists.
func (f *form) member(name string) *form {
	for _, m := range f.members {
		if m.name == name {
			return m.form
		}
	}
	return nil
}

// takes reports whether a string is within the allowed values and the
// pattern of the form of a string.
func (f *form) takes(text string) bool {
	if len(f.words) > 0 && !slices.Contains(f.words, text) {
		return false
	}
	return f.rule == nil || f.rule.accepts(text)
}

// isScalar reports whether the form takes a scalar.
func (f *form) isScalar() bool {
	switch f.kind {
	case formString, formBoolean, formInteger, formDecimal, formDuration, formSize:
		return true
	case formMap, formList, formReference, formAny, formEither:
	}
	return false
}

// describe states what the form takes, to end a message.
func (f *form) describe() string {
	switch f.kind {
	case formString:
		switch {
		case len(f.words) > 0:
			return oneOf(f.words)
		case f.rule != nil:
			return f.rule.accepted
		}
		return typeString
	case formBoolean:
		if len(f.words) > 0 {
			return strings.Join(f.words, " or ")
		}
		return typeBoolean
	case formInteger:
		return describeRange(typeInteger, "an integer", strconv.FormatInt(f.low, 10), strconv.FormatInt(f.high, 10), f.ranged, f.high != 0)
	case formDecimal:
		if f.rule != nil {
			return f.rule.accepted
		}
		return typeDecimal
	case formDuration:
		described := "a duration from " + duration.Format(f.span.min) + " to " + duration.Format(f.span.max)
		if f.span.zero {
			described += ", or 0s"
		}
		if f.wholeSeconds {
			described += ", in whole seconds"
		}
		return described
	case formSize:
		return describeRange(typeSize, "a size", size.Format(f.low), size.Format(f.high), f.ranged && (f.low > 0 || f.high > 0), f.high != 0)
	case formMap:
		return typeMap + describeCount(f.least, f.most, "entry", "entries")
	case formList:
		return typeList + describeCount(f.least, f.most, "entry", "entries")
	case formReference:
		return "a secret reference of the form { secret: <name> }"
	case formAny:
		return "any value"
	case formEither:
		parts := make([]string, 0, len(f.or))
		for _, alternative := range f.or {
			parts = append(parts, alternative.describe())
		}
		return strings.Join(parts, ", or ")
	}
	return ""
}

// describeRange states a type with its range. unbounded is what is said
// without a range, and what names the type before the range.
func describeRange(unbounded, what, low, high string, ranged, hasHigh bool) string {
	switch {
	case !ranged:
		return unbounded
	case !hasHigh:
		return what + " of " + low + " or more"
	case low == high:
		return what + " of " + low
	}
	return what + " from " + low + " to " + high
}

// describeCount states the range of a number of items or entries, or
// nothing when there is no range.
func describeCount(least, most int, one, many string) string {
	plural := func(n int) string {
		if n == 1 {
			return one
		}
		return many
	}
	switch {
	case least == 0 && most == 0:
		return ""
	case most == 0:
		return " of at least " + strconv.Itoa(least) + " " + plural(least)
	case least == 0:
		return " of at most " + strconv.Itoa(most) + " " + plural(most)
	case least == most:
		return " of " + strconv.Itoa(most) + " " + plural(most)
	}
	return " of " + strconv.Itoa(least) + " to " + strconv.Itoa(most) + " " + many
}

// oneOf states a closed set of values. A word that a string field takes
// only in quotes is written in quotes.
func oneOf(words []string) string {
	written := make([]string, 0, len(words))
	for _, w := range words {
		if needsQuotes(w) {
			w = strconv.Quote(w)
		}
		written = append(written, w)
	}
	if len(written) == 1 {
		return written[0]
	}
	return "one of " + list(written)
}
