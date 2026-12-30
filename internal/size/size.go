// Package size reads and writes the sizes that the configuration of
// starshift takes: a whole number and a unit, such as 512MiB.
package size

import (
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"
)

// SyntaxError states why a text is not a size.
type SyntaxError struct {
	// Value is the text that was read.
	Value string
	// Reason states what is wrong, with an example where one helps.
	Reason string
}

// Error returns the text and the reason.
func (e *SyntaxError) Error() string {
	return fmt.Sprintf("%q is not a size: %s", e.Value, e.Reason)
}

// The lengths of the units in bytes.
const (
	kibibyte int64 = 1 << 10
	mebibyte int64 = 1 << 20
	gibibyte int64 = 1 << 30
	tebibyte int64 = 1 << 40
)

// unit is one unit of a size.
type unit struct {
	name   string
	length int64
}

// units returns the units that output shows, in ascending order.
func units() []unit {
	return []unit{
		{name: "B", length: 1},
		{name: "KiB", length: kibibyte},
		{name: "MiB", length: mebibyte},
		{name: "GiB", length: gibibyte},
		{name: "TiB", length: tebibyte},
	}
}

// shortUnits returns the units that are accepted on input besides those
// that output shows.
func shortUnits() []unit {
	return []unit{
		{name: "b", length: 1},
		{name: "k", length: kibibyte},
		{name: "kb", length: kibibyte},
		{name: "m", length: mebibyte},
		{name: "mb", length: mebibyte},
		{name: "g", length: gibibyte},
		{name: "gb", length: gibibyte},
	}
}

const unitNames = "B, KiB, MiB, GiB and TiB, and in short b, k, kb, m, mb, g and gb"

// Parse reads a size: a non-negative decimal integer followed by a unit,
// without spaces. The units are B, KiB, MiB, GiB and TiB, which stand for
// one byte and for the first four powers of 1,024 bytes. The short units b,
// k, kb, m, mb, g and gb are accepted as B, KiB, MiB and GiB. A unit is
// written exactly as stated here.
//
// Parse returns the size in bytes. It states no range: zero is a size, and
// the caller decides whether it is accepted. An error is a *SyntaxError.
func Parse(s string) (int64, error) {
	fail := func(reason string) (int64, error) {
		return 0, &SyntaxError{Value: s, Reason: reason}
	}
	if s == "" {
		return fail("the value is empty")
	}
	digits := leading(s, isDigit)
	letters := leading(s[digits:], isLetter)
	number, name, rest := s[:digits], s[digits:digits+letters], s[digits+letters:]
	switch {
	case rest != "":
		return fail(fmt.Sprintf("the character %s is not allowed; a size is a whole number and one of the units %s, without spaces",
			firstCharacter(rest), unitNames))
	case digits == 0:
		return fail(fmt.Sprintf("%q has no number before it", name))
	case letters == 0:
		return fail(fmt.Sprintf("the number %s has no unit; write %sMiB, for example", number, number))
	}
	length, known := lengthOf(name)
	if !known {
		return fail(fmt.Sprintf("%q is not a unit; the units are %s", name, unitNames))
	}
	bytes, ok := multiply(number, length)
	if !ok {
		return fail("the size is too large")
	}
	return bytes, nil
}

// Format writes a size in bytes as output shows it: a whole number and the
// largest of the units B, KiB, MiB, GiB and TiB that gives one, such as
// 512MiB or 1536KiB. The result of Format is read by Parse as the same
// size. A size below zero is none that Parse reads; it is written in bytes
// with its sign.
func Format(bytes int64) string {
	all := units()
	chosen := all[0]
	if bytes > 0 {
		for _, u := range all[1:] {
			if bytes%u.length != 0 {
				break
			}
			chosen = u
		}
	}
	return strconv.FormatInt(bytes/chosen.length, 10) + chosen.name
}

// lengthOf returns the length of the unit with the given name.
func lengthOf(name string) (int64, bool) {
	for _, u := range append(units(), shortUnits()...) {
		if u.name == name {
			return u.length, true
		}
	}
	return 0, false
}

// multiply returns the number, written in decimal digits, times the length
// of a unit. It reports false when the result does not fit.
func multiply(number string, length int64) (int64, bool) {
	var n int64
	for _, digit := range []byte(number) {
		d := int64(digit - '0')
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

// firstCharacter returns the first character of s in quotes.
func firstCharacter(s string) string {
	_, size := utf8.DecodeRuneInString(s)
	return strconv.Quote(s[:size])
}
