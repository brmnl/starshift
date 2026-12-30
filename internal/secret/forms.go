package secret

import (
	"bytes"
	"encoding/base64"
	"unicode/utf8"
)

// MinLength is the length in bytes below which a value, or a line of a
// value, is not filtered: replacing a very short value would damage
// unrelated output (SCT-028).
const MinLength = 6

// formsOf returns the forms of a value that a filter replaces, as SCT-028
// lists them, and reports whether a part of the value is too short to be
// filtered: the value itself, or a line of it.
//
// The forms are the value, its base64 encodings in the standard and the
// URL-safe alphabet, each with and without padding, its percent-encoded
// form, its form as an escaped JSON string, and each line of a value that
// spans several lines. A value shorter than MinLength has no form at all,
// and a line shorter than MinLength is no form. An empty line is no line.
// The encodings are those of the whole value, not of its lines. A form
// can occur twice in the result, and a form can share the bytes of the
// value.
func formsOf(value []byte) (forms [][]byte, short bool) {
	if len(value) < MinLength {
		return nil, len(value) > 0
	}
	forms = [][]byte{value}
	for _, encoding := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		forms = append(forms, encoding.AppendEncode(nil, value))
	}
	forms = append(forms, percentEncode(value))
	if utf8.Valid(value) {
		forms = append(forms, jsonEscape(value))
	}
	lines := bytes.Split(value, []byte{'\n'})
	if len(lines) == 1 {
		return forms, false
	}
	for _, line := range lines {
		// A line that ends with a carriage return and a line feed is
		// printed by many programs without either.
		line = bytes.TrimSuffix(line, []byte{'\r'})
		switch {
		case len(line) == 0:
		case len(line) < MinLength:
			short = true
		default:
			forms = append(forms, line)
		}
	}
	return forms, short
}

// percentEncode returns the percent-encoded form of a value as RFC 3986
// defines it: an unreserved character stands for itself, and every other
// byte is a percent sign and two upper-case hexadecimal digits.
func percentEncode(value []byte) []byte {
	const digits = "0123456789ABCDEF"
	encoded := make([]byte, 0, len(value))
	for _, b := range value {
		if unreserved(b) {
			encoded = append(encoded, b)
			continue
		}
		encoded = append(encoded, '%', digits[b>>4], digits[b&0x0f])
	}
	return encoded
}

// unreserved reports whether a byte is an unreserved character of
// RFC 3986, section 2.3.
func unreserved(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	case b == '-', b == '.', b == '_', b == '~':
		return true
	}
	return false
}

// jsonEscape returns a value of valid UTF-8 as the content of a JSON
// string, without the quotation marks around it, with the escapes that
// RFC 8259 requires and no others: the quotation mark, the reverse
// solidus and the control characters below U+0020, the last in their
// short form where one exists and otherwise as \u00 and two lower-case
// hexadecimal digits.
func jsonEscape(value []byte) []byte {
	const digits = "0123456789abcdef"
	escaped := make([]byte, 0, len(value))
	for _, b := range value {
		switch b {
		case '"', '\\':
			escaped = append(escaped, '\\', b)
		case '\b':
			escaped = append(escaped, '\\', 'b')
		case '\f':
			escaped = append(escaped, '\\', 'f')
		case '\n':
			escaped = append(escaped, '\\', 'n')
		case '\r':
			escaped = append(escaped, '\\', 'r')
		case '\t':
			escaped = append(escaped, '\\', 't')
		default:
			if b < 0x20 {
				escaped = append(escaped, '\\', 'u', '0', '0', digits[b>>4], digits[b&0x0f])
				continue
			}
			escaped = append(escaped, b)
		}
	}
	return escaped
}
