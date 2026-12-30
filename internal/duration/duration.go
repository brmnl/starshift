// Package duration reads the durations that the command line and the
// configuration of starshift take: one or more pairs of a whole number and
// a unit, such as 30s or 1m30s.
package duration

import (
	"fmt"
	"math"
	"strconv"
	"time"
	"unicode/utf8"
)

// SyntaxError states why a text is not a duration.
type SyntaxError struct {
	// Value is the text that was read.
	Value string
	// Reason states what is wrong, with an example where one helps.
	Reason string
}

// Error returns the text and the reason.
func (e *SyntaxError) Error() string {
	return fmt.Sprintf("%q is not a duration: %s", e.Value, e.Reason)
}

// unit is one unit of a duration.
type unit struct {
	name   string
	length time.Duration
}

// units returns the units in descending order.
func units() []unit {
	return []unit{
		{name: "h", length: time.Hour},
		{name: "m", length: time.Minute},
		{name: "s", length: time.Second},
		{name: "ms", length: time.Millisecond},
	}
}

const unitNames = "h, m, s and ms"

// Parse reads a duration: one or more pairs of a non-negative decimal
// integer and a unit, without spaces, with the units in descending order
// and each at most once. The units are h, m, s and ms. Parse states no
// range: zero is a duration, and the caller decides whether it is accepted.
// An error is a *SyntaxError.
func Parse(s string) (time.Duration, error) {
	fail := func(reason string) (time.Duration, error) {
		return 0, &SyntaxError{Value: s, Reason: reason}
	}
	if s == "" {
		return fail("the value is empty")
	}
	all := units()
	var total time.Duration
	previous := -1
	for rest := s; rest != ""; {
		digits := leading(rest, isDigit)
		letters := leading(rest[digits:], isLetter)
		number, name := rest[:digits], rest[digits:digits+letters]
		rest = rest[digits+letters:]
		switch {
		case digits == 0 && letters > 0:
			return fail(fmt.Sprintf("%q has no number before it", name))
		case letters == 0 && rest != "":
			return fail(fmt.Sprintf("the character %s is not allowed; a duration holds whole numbers and the units %s, without spaces", firstCharacter(rest), unitNames))
		case letters == 0:
			return fail(missingUnit(s, number))
		}
		index := indexOf(all, name)
		switch {
		case index < 0:
			return fail(fmt.Sprintf("%q is not a unit; the units are %s", name, unitNames))
		case index == previous:
			return fail(fmt.Sprintf("the unit %q is given more than once", name))
		case index < previous:
			return fail(fmt.Sprintf("the units are not in descending order; the order is %s", unitNames))
		}
		previous = index
		part, ok := multiply(number, all[index].length)
		if !ok || part > math.MaxInt64-total {
			return fail("the duration is too long")
		}
		total += part
	}
	return total, nil
}

// missingUnit returns the reason for a number without a unit, with the
// text completed by a unit as an example where that gives a duration.
func missingUnit(s, number string) string {
	reason := fmt.Sprintf("the number %s has no unit", number)
	for _, name := range []string{"s", "ms"} {
		if _, err := Parse(s + name); err == nil {
			return reason + "; write " + s + name + ", for example"
		}
	}
	return reason
}

// multiply returns the number, written in decimal digits, times the length
// of a unit. It reports false when the result does not fit.
func multiply(number string, length time.Duration) (time.Duration, bool) {
	var n time.Duration
	for _, digit := range []byte(number) {
		d := time.Duration(digit - '0')
		if n > (math.MaxInt64-d)/10 {
			return 0, false
		}
		n = n*10 + d
	}
	if n > math.MaxInt64/length {
		return 0, false
	}
	return n * length, true
}

// leading returns the number of bytes at the start of s that match.
func leading(s string, match func(byte) bool) int {
	n := 0
	for n < len(s) && match(s[n]) {
		n++
	}
	return n
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func indexOf(all []unit, name string) int {
	for i, u := range all {
		if u.name == name {
			return i
		}
	}
	return -1
}

// firstCharacter returns the first character of s in quotes.
func firstCharacter(s string) string {
	_, size := utf8.DecodeRuneInString(s)
	return strconv.Quote(s[:size])
}
