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

// LargeValue is the length in bytes above which only the value itself,
// its base64 encoding in the standard alphabet and its lines are known
// (SCT-028). The memory that the filter needs grows with the bytes of all
// forms together, and every form of a value of 1 MiB takes hundreds of
// megabytes in every invocation that resolves it. The length is the limit
// of a value that is delivered as an environment variable (SCT-016): a
// larger value reaches its consumer as a file.
const LargeValue = 64 * 1024

// The texts that frame a block of a key or certificate file, as RFC 7468
// writes them: "-----BEGIN <label>-----" and "-----END <label>-----".
const (
	armourBegin = "-----BEGIN "
	armourEnd   = "-----END "
	armourClose = "-----"
)

// formsOf returns the forms of a value that a filter replaces, as SCT-028
// lists them, and reports whether a part of the value is too short to be
// filtered and the warning of SCT-028 is due: the value itself, or a line
// of it.
//
// The forms are the value, its base64 encodings in the standard and the
// URL-safe alphabet, each with and without padding, its percent-encoded
// forms, its forms as an escaped JSON string, with the backspace and the
// form feed also in their long form, and each line of a value
// that spans several lines. Of a value above LargeValue they are the
// value, its base64 encoding in the standard alphabet, with and without
// padding, and its lines. A value shorter than MinLength has no form at
// all. The encodings are those of the whole value, not of its lines. A
// form can occur twice in the result, and a form can share the bytes of
// the value.
func formsOf(value []byte) (forms [][]byte, short bool) {
	if len(value) < MinLength {
		return nil, len(value) > 0
	}
	forms = [][]byte{value}
	encodings := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding}
	large := len(value) > LargeValue
	if !large {
		encodings = append(encodings, base64.URLEncoding, base64.RawURLEncoding)
	}
	for _, encoding := range encodings {
		forms = append(forms, encoding.AppendEncode(nil, value))
	}
	if !large {
		forms = append(forms,
			percentForm(value, upperDigits, false), percentForm(value, lowerDigits, false),
			percentForm(value, upperDigits, true), percentForm(value, lowerDigits, true),
		)
		if utf8.Valid(value) {
			forms = append(forms, jsonForm(value, false), jsonForm(value, true))
			// An encoder of Go before 1.22 writes a backspace and a form
			// feed as \u0008 and \u000c, and so does a Docker that was built
			// with it (F-1201).
			if bytes.ContainsAny(value, "\b\f") {
				forms = append(forms, jsonEncode(value, false, true), jsonEncode(value, true, true))
			}
		}
	}
	lines, short := linesOf(value)
	return append(forms, lines...), short
}

// linesOf returns the lines of a value of several lines that are forms,
// each without its line ending, and reports whether a line is too short
// to be filtered and the warning is due. A value of one line has no line
// that is a form of its own.
//
// An empty line is no line. A line that frames a block of a key or
// certificate file is not secret and is no form: it stands in every such
// file, and replacing it would damage unrelated output. A line shorter
// than MinLength is no form. It causes the warning, unless it is the last
// line of the value or the last line of such a block: there it is the
// short rest of an encoded body, which most key files have.
func linesOf(value []byte) (lines [][]byte, short bool) {
	parts := bytes.Split(value, []byte{'\n'})
	if len(parts) == 1 {
		return nil, false
	}
	for i := range parts {
		// A line that ends with a carriage return and a line feed is
		// printed by many programs without either.
		parts[i] = bytes.TrimSuffix(parts[i], []byte{'\r'})
	}
	for i, line := range parts {
		switch {
		case len(line) == 0, armour(line, armourBegin), armour(line, armourEnd):
		case len(line) >= MinLength:
			lines = append(lines, line)
		case !lastOfBody(parts[i+1:]):
			short = true
		}
	}
	return lines, short
}

// armour reports whether a line frames a block of a key or certificate
// file: it begins with the given text and ends with five hyphens.
func armour(line []byte, begin string) bool {
	return len(line) >= len(begin)+len(armourClose) &&
		bytes.HasPrefix(line, []byte(begin)) && bytes.HasSuffix(line, []byte(armourClose))
}

// lastOfBody reports whether a line ends an encoded body, given the lines
// after it: no line with content follows, or the next one ends a block.
func lastOfBody(following [][]byte) bool {
	for _, line := range following {
		if len(line) > 0 {
			return armour(line, armourEnd)
		}
	}
	return true
}

// The hexadecimal digits of a percent-encoded byte.
const (
	upperDigits = "0123456789ABCDEF"
	lowerDigits = "0123456789abcdef"
)

// percentEncode returns the percent-encoded form of a value as RFC 3986
// defines it: an unreserved character stands for itself, and every other
// byte is a percent sign and two upper-case hexadecimal digits.
func percentEncode(value []byte) []byte {
	return percentForm(value, upperDigits, false)
}

// percentForm returns a percent-encoded form of a value: an unreserved
// character of RFC 3986 stands for itself, and every other byte is a
// percent sign and two hexadecimal digits of the given set. With plus
// set, a space is a plus sign, as in the encoding of form data.
func percentForm(value []byte, digits string, plus bool) []byte {
	encoded := make([]byte, 0, len(value))
	for _, b := range value {
		switch {
		case unreserved(b):
			encoded = append(encoded, b)
		case plus && b == ' ':
			encoded = append(encoded, '+')
		default:
			encoded = append(encoded, '%', digits[b>>4], digits[b&0x0f])
		}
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
	return jsonForm(value, false)
}

// jsonForm returns a value of valid UTF-8 as the content of a JSON
// string, as jsonEscape states it. With html set, the characters '<',
// '>' and '&' and the line separators U+2028 and U+2029 are escaped as
// well, as \u and four lower-case hexadecimal digits: this is the form in
// which the encoder of the Go standard library writes a string, and so
// the form of the JSON output of Docker.
func jsonForm(value []byte, html bool) []byte {
	return jsonEncode(value, html, false)
}

// jsonEncode returns a value of valid UTF-8 as the content of a JSON
// string, as jsonForm states it. With long set, a backspace and a form
// feed are written as \u0008 and \u000c in the place of \b and \f, as
// the encoder of Go before 1.22 writes them (F-1201).
func jsonEncode(value []byte, html, long bool) []byte {
	// The line separators in UTF-8: E2 80 A8 and E2 80 A9.
	const separator = "\xe2\x80"
	escaped := make([]byte, 0, len(value))
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch b {
		case '"', '\\':
			escaped = append(escaped, '\\', b)
		case '\b':
			if long {
				escaped = append(escaped, '\\', 'u', '0', '0', '0', '8')
			} else {
				escaped = append(escaped, '\\', 'b')
			}
		case '\f':
			if long {
				escaped = append(escaped, '\\', 'u', '0', '0', '0', 'c')
			} else {
				escaped = append(escaped, '\\', 'f')
			}
		case '\n':
			escaped = append(escaped, '\\', 'n')
		case '\r':
			escaped = append(escaped, '\\', 'r')
		case '\t':
			escaped = append(escaped, '\\', 't')
		default:
			switch {
			case b < 0x20, html && (b == '<' || b == '>' || b == '&'):
				escaped = append(escaped, '\\', 'u', '0', '0', lowerDigits[b>>4], lowerDigits[b&0x0f])
			case html && i+2 < len(value) && string(value[i:i+2]) == separator && (value[i+2] == 0xa8 || value[i+2] == 0xa9):
				escaped = append(escaped, '\\', 'u', '2', '0', '2', lowerDigits[value[i+2]&0x0f])
				i += 2
			default:
				escaped = append(escaped, b)
			}
		}
	}
	return escaped
}
