package static

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
)

// yamlIndent is the number of spaces by which a nested map or list is
// indented.
const yamlIndent = 2

// writeYAML writes a value of an effective configuration as a YAML
// document in block style. A map without an entry is written as {}, and a
// list without an item as [].
func writeYAML(p *printer, v config.Shown) {
	switch {
	case v.Kind == config.KindScalar:
		p.printf("%s\n", yamlScalar(v))
	case isEmptyCollection(v):
		p.printf("%s\n", emptyCollection(v))
	default:
		writeYAMLBlock(p, v, 0, "")
	}
}

// writeYAMLBlock writes the lines of a map or a list that is not empty.
// Each line is indented by indent spaces, except the first, which follows
// lead when lead is not empty: the "- " of the list item that holds the
// value.
func writeYAMLBlock(p *printer, v config.Shown, indent int, lead string) {
	prefix := func(i int) string {
		if i == 0 && lead != "" {
			return ""
		}
		return strings.Repeat(" ", indent)
	}
	if v.Kind == config.KindMap {
		for i, e := range v.Entries {
			key := prefix(i) + yamlString(e.Key) + ":"
			switch {
			case e.Value.Kind == config.KindScalar:
				p.printf("%s %s\n", key, yamlScalar(e.Value))
			case isEmptyCollection(e.Value):
				p.printf("%s %s\n", key, emptyCollection(e.Value))
			default:
				p.printf("%s\n", key)
				writeYAMLBlock(p, e.Value, indent+yamlIndent, "")
			}
		}
		// A default that is no value of its key is stated in words, as a
		// comment below the keys of the map.
		for _, d := range v.InWords {
			p.printf("%s# %s: %s\n", strings.Repeat(" ", indent), d.Key, d.Words)
		}
		return
	}
	for i, item := range v.Items {
		dash := prefix(i) + "- "
		switch {
		case item.Kind == config.KindScalar:
			p.printf("%s%s\n", dash, yamlScalar(item))
		case isEmptyCollection(item):
			p.printf("%s%s\n", dash, emptyCollection(item))
		default:
			p.printf("%s", dash)
			writeYAMLBlock(p, item, indent+yamlIndent, dash)
		}
	}
}

// isEmptyCollection reports whether a value is a map without an entry or a
// list without an item.
func isEmptyCollection(v config.Shown) bool {
	return (v.Kind == config.KindMap && len(v.Entries) == 0) || (v.Kind == config.KindList && len(v.Items) == 0)
}

// emptyCollection returns the flow form of an empty map or list.
func emptyCollection(v config.Shown) string {
	if v.Kind == config.KindMap {
		return "{}"
	}
	return "[]"
}

// yamlScalar returns a scalar as YAML writes it, so that a reader gives it
// the type that it has: a boolean and a number as they are, and a string
// in double quotes wherever it would read as anything else without them.
func yamlScalar(v config.Shown) string {
	if isLiteral(v) {
		return v.Text
	}
	return yamlString(v.Text)
}

// isLiteral reports whether the text of a scalar is written as it is, in
// YAML and in JSON: true or false for a boolean, and for a number its
// digits in the form that both read as a number.
func isLiteral(v config.Shown) bool {
	switch v.Type {
	case config.TypeBoolean:
		return v.Text == "true" || v.Text == "false"
	case config.TypeInteger, config.TypeDecimal:
		return v.Text != "" && (v.Text[0] == '-' || v.Text[0] >= '0' && v.Text[0] <= '9') && json.Valid([]byte(v.Text))
	case config.TypeString:
	}
	return false
}

// yamlString returns a string as a YAML scalar: plain where a plain scalar
// reads as the same string, and in double quotes otherwise.
func yamlString(text string) string {
	if isPlainYAML(text) {
		return text
	}
	// The escapes of a quoted string of Go are escapes of a double-quoted
	// scalar of YAML.
	return strconv.Quote(text)
}

// isPlainYAML reports whether a string can be written as a plain scalar
// and be read as the same string. The rule is narrower than YAML: a text
// is plain when it starts with a letter, a digit, "/", "." or "_", holds
// only letters, digits, single spaces and the characters "_-./:,@+=",
// has no ":" before a space or at its end, is none of the words that read
// as a boolean or as null, and does not look like a number or a date.
func isPlainYAML(text string) bool {
	if text == "" || isReservedYAML(text) || looksLikeNumber(text) {
		return false
	}
	for i := range len(text) {
		c := text[i]
		alphanumeric := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		last := i == len(text)-1
		switch {
		case alphanumeric, c == '/', c == '.', c == '_':
		case i == 0:
			return false
		case c == ' ':
			if last || text[i+1] == ' ' {
				return false
			}
		case c == ':':
			if last || text[i+1] == ' ' {
				return false
			}
		case strings.IndexByte("-,@+=", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// isReservedYAML reports whether a plain scalar with the text reads as a
// boolean, as null or as a special number in one of the versions of YAML.
func isReservedYAML(text string) bool {
	switch strings.ToLower(text) {
	case "true", "false", "yes", "no", "on", "off", "y", "n", "null", ".inf", ".nan":
		return true
	}
	return false
}

// looksLikeNumber reports whether a plain scalar with the text could read
// as a number, a date or a time: it starts with a digit, or with "."
// before a digit, and holds no letter other than those of numbers in
// hexadecimal, octal, binary and exponent form and of timestamps.
func looksLikeNumber(text string) bool {
	startsLikeOne := text[0] >= '0' && text[0] <= '9' || (len(text) > 1 && text[0] == '.' && text[1] >= '0' && text[1] <= '9')
	if !startsLikeOne {
		return false
	}
	for i := range len(text) {
		c := text[i]
		if letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'; letter && strings.IndexByte("abcdefABCDEFxXoOtTzZ", c) < 0 {
			return false
		}
	}
	return true
}

// ShownJSON is a value of an effective configuration as a JSON document
// writes it: a map as an object with its members in the order of the
// configuration, a list as a list, and a scalar with the type of its key.
type ShownJSON struct {
	value config.Shown
}

// MarshalJSON writes the value.
func (s ShownJSON) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	if err := encodeShown(&b, s.value); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// encodeShown writes a value of an effective configuration as JSON.
func encodeShown(b *bytes.Buffer, v config.Shown) error {
	switch v.Kind {
	case config.KindMap:
		b.WriteByte('{')
		for i, e := range v.Entries {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeString(b, e.Key); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := encodeShown(b, e.Value); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case config.KindList:
		b.WriteByte('[')
		for i, item := range v.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeShown(b, item); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case config.KindScalar:
		if isLiteral(v) {
			b.WriteString(v.Text)
			return nil
		}
		return encodeString(b, v.Text)
	default:
		return fmt.Errorf("encode a value of the effective configuration: the kind %d is none", v.Kind)
	}
	return nil
}

// encodeString writes a string as JSON.
func encodeString(b *bytes.Buffer, text string) error {
	encoded, err := json.Marshal(text)
	if err != nil {
		return fmt.Errorf("encode a string of the effective configuration: %w", err)
	}
	b.Write(encoded)
	return nil
}
