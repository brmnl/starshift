package config

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/brmnl/starshift/internal/duration"
	"github.com/brmnl/starshift/internal/size"
)

// The typed readers of this file give a value the type that the definition
// of its key states, never the type that YAML would give it. Each reader
// returns the typed value, or reports an error and returns false. accepted
// states what the key requires and ends the message; with an empty accepted
// the message names the type only.
//
// A scalar that held a variable reference is one scalar of the type of its
// key whatever the substitution gave: it is never a null value, and a
// string field takes it as it is. When it does not fit the type, the
// message names the variables and not the value.
//
// No message quotes the value, apart from the reasons of durations and
// sizes that are written in the file and the fixed words that a string
// field does not take.

// What a message names as required when the caller states nothing.
const (
	typeString   = "a string"
	typeBoolean  = "true or false"
	typeInteger  = "an integer"
	typeDecimal  = "a decimal number such as 1.5"
	typeDuration = "a duration such as 30s or 1m30s"
	typeSize     = "a size such as 512MiB"
	typeMap      = "a map"
	typeList     = "a list"
)

// text reads a string. A quoted scalar and a block scalar are taken as they
// are, and so is a plain scalar, also one that looks like a number. A plain
// scalar that other readers of YAML take as a boolean is an error that
// says to quote the value. A plain null or "~" is a null value, as for a
// key of every other type.
func (r *report) text(v value, accepted string) (string, bool) {
	n := v.node
	switch {
	case n.Kind != KindScalar:
		r.wrongKind(v, orType(accepted, typeString))
		return "", false
	case n.Style != StylePlain || len(n.Variables) > 0:
		return n.Text, true
	case isNull(n):
		empty := `""`
		if n.Text != "" && !n.unquoted() {
			empty += " for an empty string, or " + strconv.Quote(n.Text) + " for that word"
		}
		r.noValue(v, orType(accepted, typeString), empty)
		return "", false
	case needsQuotes(n.Text):
		word, hint := n.Text, "write "+strconv.Quote(n.Text)
		if n.unquoted() {
			word, hint = "it", "the template function quote writes a value in quotes"
		}
		message := "quote this value: without quotes, " + word + " is not taken as a string"
		if accepted != "" {
			message += "; required is " + accepted
		}
		r.fault(codeValueType, v, message, hint)
		return "", false
	}
	return n.Text, true
}

// boolean reads a boolean: true or false, in lower case.
func (r *report) boolean(v value, accepted string) (bool, bool) {
	text, ok := r.scalar(v, orType(accepted, typeBoolean))
	if !ok {
		return false, false
	}
	switch text {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	r.mistyped(v, "boolean", "use true or false", accepted)
	return false, false
}

// integer reads an integer: decimal digits with an optional leading "-"
// and without leading zeros.
func (r *report) integer(v value, accepted string) (int64, bool) {
	text, ok := r.scalar(v, orType(accepted, typeInteger))
	if !ok {
		return 0, false
	}
	if fault := integerFault(text); fault != "" {
		r.mistyped(v, "integer", fault, accepted)
		return 0, false
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		r.mistyped(v, "integer", "the number is outside the range of integers", accepted)
		return 0, false
	}
	return number, true
}

// decimal reads a decimal number: an integer, optionally followed by "."
// and decimal digits. It returns the number as it is written, so that no
// digit is lost.
func (r *report) decimal(v value, accepted string) (string, bool) {
	text, ok := r.scalar(v, orType(accepted, typeDecimal))
	if !ok {
		return "", false
	}
	if fault := decimalFault(text); fault != "" {
		r.mistyped(v, "decimal number", fault, accepted)
		return "", false
	}
	return text, true
}

// span is the range of a duration key.
type span struct {
	min time.Duration
	max time.Duration
	// zero reports whether 0s is accepted as well, because the definition
	// of the key gives it a meaning.
	zero bool
}

// defaultSpan returns the range of a duration key that states none.
func defaultSpan() span {
	return span{min: time.Second, max: 24 * time.Hour}
}

// duration reads a duration within the range of its key.
func (r *report) duration(v value, limits span, accepted string) (time.Duration, bool) {
	text, ok := r.scalar(v, orType(accepted, typeDuration))
	if !ok {
		return 0, false
	}
	d, err := duration.Parse(text)
	if err != nil {
		fault := "a duration is one or more pairs of a whole number and one of the units h, m, s and ms, such as 30s or 1m30s"
		var syntax *duration.SyntaxError
		if errors.As(err, &syntax) && !v.node.unquoted() {
			fault = syntax.Reason
		}
		r.mistyped(v, "duration", fault, accepted)
		return 0, false
	}
	if d == 0 && limits.zero {
		return 0, true
	}
	if d < limits.min || d > limits.max {
		message := subject(v, "duration") + " is outside the range of its key; accepted is " +
			duration.Format(limits.min) + " to " + duration.Format(limits.max)
		if limits.zero {
			message += ", or 0s"
		}
		r.fault(codeValueInvalid, v, message, "")
		return 0, false
	}
	return d, true
}

// size reads a size and returns it in bytes.
func (r *report) size(v value, accepted string) (int64, bool) {
	text, ok := r.scalar(v, orType(accepted, typeSize))
	if !ok {
		return 0, false
	}
	bytes, err := size.Parse(text)
	if err != nil {
		fault := "a size is a whole number and one of the units B, KiB, MiB, GiB and TiB, such as 512MiB"
		var syntax *size.SyntaxError
		if errors.As(err, &syntax) && !v.node.unquoted() {
			fault = syntax.Reason
		}
		r.mistyped(v, "size", fault, accepted)
		return 0, false
	}
	return bytes, true
}

// members reads a map and returns the values of its entries in their
// order.
func (r *report) members(v value, accepted string) ([]value, bool) {
	accepted = orType(accepted, typeMap)
	switch {
	case v.node.Kind == KindMap:
		members := make([]value, 0, len(v.node.Entries))
		for _, e := range v.node.Entries {
			members = append(members, v.member(e))
		}
		return members, true
	case isNull(v.node):
		r.noValue(v, accepted, "{}")
	default:
		r.wrongKind(v, accepted)
	}
	return nil, false
}

// items reads a list and returns its items.
func (r *report) items(v value, accepted string) ([]value, bool) {
	accepted = orType(accepted, typeList)
	switch {
	case v.node.Kind == KindList:
		items := make([]value, 0, len(v.node.Items))
		for i := range v.node.Items {
			items = append(items, v.item(i))
		}
		return items, true
	case isNull(v.node):
		r.noValue(v, accepted, "[]")
	default:
		r.wrongKind(v, accepted)
	}
	return nil, false
}

// scalar returns the text of a scalar. A map, a list and a null value are
// errors.
func (r *report) scalar(v value, accepted string) (string, bool) {
	switch {
	case v.node.Kind != KindScalar:
		r.wrongKind(v, accepted)
	case isNull(v.node):
		r.noValue(v, accepted, "")
	default:
		return v.node.Text, true
	}
	return "", false
}

// wrongKind reports a map, a list or a scalar where the key requires
// another kind of value.
func (r *report) wrongKind(v value, accepted string) {
	kind := "a scalar"
	switch v.node.Kind {
	case KindMap:
		kind = "a map"
	case KindList:
		kind = "a list"
	case KindScalar:
	}
	r.fault(codeValueType, v, kind+" is not accepted; required is "+accepted, "")
}

// noValue reports a null value: a key without a value, "~" or "null".
// empty is what stands for an empty value of the required type, or an
// empty string when the type has none.
func (r *report) noValue(v value, accepted, empty string) {
	message, hint := "the key has no value", "remove the key"
	if v.inList() {
		message, hint = "the list entry has no value", "remove the entry"
	}
	switch {
	case empty == "":
		hint += ", or give it a value"
	case v.name() != "" && !strings.HasPrefix(empty, `"`):
		hint += ", or write " + strconv.Quote(v.name()+": "+empty)
	default:
		hint += ", or write " + empty
	}
	r.fault(codeValueType, v, message+"; required is "+accepted, hint)
}

// mistyped reports a scalar whose text is not of the type of its key.
// what names the type and fault states what is wrong with the text. For a
// scalar that held a variable reference the message names the variables.
func (r *report) mistyped(v value, what, fault, accepted string) {
	message := subject(v, "value") + " is no " + what + ": " + fault
	if accepted != "" {
		message += "; required is " + accepted
	}
	r.fault(codeValueType, v, message, "")
}

// subject names a scalar at the start of a message: "the value", or for a
// scalar that held a variable reference the value that the reference
// gives, with the names of the variables and without the value.
func subject(v value, what string) string {
	switch names := v.node.Variables; len(names) {
	case 0:
		return "the " + what
	case 1:
		return "the " + what + " that the reference to the variable " + names[0] + " gives"
	default:
		return "the " + what + " that the references to the variables " + list(names) + " give"
	}
}

// orType returns what the caller states as required, or the name of the
// type.
func orType(accepted, name string) string {
	if accepted == "" {
		return name
	}
	return accepted
}

// isNull reports whether a value is a null value: a key without a value,
// "~" or "null", written without quotes. What a substitution gave is never
// a null value.
func isNull(n *Node) bool {
	if n.Kind != KindScalar || n.Style != StylePlain || len(n.Variables) > 0 {
		return false
	}
	return n.Text == "" || n.Text == "~" || strings.EqualFold(n.Text, "null")
}

// needsQuotes reports whether a plain scalar is one of the words that a
// string field takes only in quotes: the words that YAML 1.1 reads as a
// boolean, in any letter case.
func needsQuotes(text string) bool {
	switch strings.ToLower(text) {
	case "true", "false", "yes", "no", "on", "off", "y", "n":
		return true
	}
	return false
}

// integerFault states why text is not an integer as a configuration writes
// it. It returns an empty string for an integer.
func integerFault(text string) string {
	digits := strings.TrimPrefix(text, "-")
	lower := strings.ToLower(digits)
	switch {
	case isNumber(digits):
		return ""
	case digits == "":
		return "the value holds no digit"
	case strings.HasPrefix(text, "+"):
		return "a leading + is not accepted"
	case strings.HasPrefix(lower, "0x"):
		return "hexadecimal forms are not supported"
	case strings.HasPrefix(lower, "0o"):
		return "octal forms are not supported"
	case strings.HasPrefix(lower, "0b"):
		return "binary forms are not supported"
	case consistsOf(digits, ""):
		return "a leading zero is not accepted, and octal forms are not supported"
	case consistsOf(digits, "_"):
		return "digit separators are not accepted"
	case consistsOf(digits, "."):
		return "fractions are not accepted"
	case consistsOf(lower, ".e+-"):
		return "exponents are not accepted"
	}
	return "an integer is written in decimal digits, with an optional leading -"
}

// decimalFault states why text is not a decimal number as a configuration
// writes it. It returns an empty string for a decimal number.
func decimalFault(text string) string {
	whole, fraction, hasFraction := strings.Cut(text, ".")
	if integerFault(whole) == "" && (!hasFraction || fraction != "" && consistsOf(fraction, "")) {
		return ""
	}
	lower := strings.ToLower(strings.TrimLeft(text, "+-"))
	switch {
	case lower == ".inf" || lower == ".nan" || lower == "inf" || lower == "nan":
		return "infinity and values that are no number are not accepted"
	case strings.HasPrefix(lower, "0x") || strings.HasPrefix(lower, "0o") || strings.HasPrefix(lower, "0b"):
		return "hexadecimal, octal and binary forms are not supported"
	case consistsOf(lower, "_.") && strings.Contains(lower, "_"):
		return "digit separators are not accepted"
	case consistsOf(lower, ".e+-") && strings.Contains(lower, "e"):
		return "exponents are not accepted"
	}
	return "a decimal number is an integer without leading zeros, optionally followed by . and decimal digits"
}

// consistsOf reports whether text holds at least one decimal digit and
// nothing but decimal digits and the characters of others.
func consistsOf(text, others string) bool {
	digits := 0
	for i := range len(text) {
		switch c := text[i]; {
		case c >= '0' && c <= '9':
			digits++
		case strings.IndexByte(others, c) < 0:
			return false
		}
	}
	return digits > 0
}

// isNumber reports whether text consists of decimal digits without a
// leading zero.
func isNumber(text string) bool {
	if text == "" || (len(text) > 1 && text[0] == '0') {
		return false
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}
