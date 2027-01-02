package static

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/output"
)

// yamlIndent is the number of spaces by which a nested map or list is
// indented.
const yamlIndent = 2

// yamlWriter writes a value of an effective configuration as YAML.
type yamlWriter struct {
	*printer
	// origins adds the origin of each value as a comment at the end of its
	// line (CFG-044).
	origins bool
}

// writeYAML writes a value of an effective configuration as a YAML
// document in block style. A map without an entry is written as {}, and a
// list without an item as [].
func writeYAML(p *printer, v config.Shown) { (&yamlWriter{printer: p}).document(v) }

// document writes a value as a whole document.
func (w *yamlWriter) document(v config.Shown) {
	if text, one := oneLine(v); one {
		w.printf("%s%s\n", text, w.origin(v))
		return
	}
	w.block(v, 0, "")
}

// oneLine returns a value that one line holds: a scalar or an empty map or
// list.
func oneLine(v config.Shown) (string, bool) {
	switch {
	case v.Kind == config.KindScalar:
		return yamlScalar(v), true
	case isEmptyCollection(v):
		return emptyCollection(v), true
	}
	return "", false
}

// origin returns the comment that ends the line of a value. A map that
// holds an entry has none: each of its values has its own.
func (w *yamlWriter) origin(v config.Shown) string {
	if !w.origins || v.Kind == config.KindMap && len(v.Entries) > 0 {
		return ""
	}
	return " # " + v.Origin.String()
}

// block writes the lines of a map or a list that is not empty. Each line
// is indented by indent spaces, except the first, which follows lead when
// lead is not empty: the "- " of the list item that holds the value.
func (w *yamlWriter) block(v config.Shown, indent int, lead string) {
	prefix := func(i int) string {
		if i == 0 && lead != "" {
			return ""
		}
		return strings.Repeat(" ", indent)
	}
	if v.Kind == config.KindMap {
		for i, e := range v.Entries {
			key := prefix(i) + yamlString(e.Key) + ":"
			if text, one := oneLine(e.Value); one {
				w.printf("%s %s%s\n", key, text, w.origin(e.Value))
				continue
			}
			w.printf("%s%s\n", key, w.origin(e.Value))
			w.block(e.Value, indent+yamlIndent, "")
		}
		// A default that is no value of its key is stated in words, as a
		// comment below the keys of the map.
		for _, d := range v.InWords {
			w.printf("%s# %s: %s\n", strings.Repeat(" ", indent), d.Key, d.Words)
		}
		return
	}
	for i, item := range v.Items {
		dash := prefix(i) + "- "
		if text, one := oneLine(item); one {
			w.printf("%s%s%s\n", dash, text, w.origin(item))
			continue
		}
		w.printf("%s", dash)
		w.block(item, indent+yamlIndent, dash)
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

// ProvenanceJSON holds the origins of the values of an effective
// configuration as a JSON document writes them (CFG-044): an object with
// one member for each scalar, each list and each empty map, in the order of
// the configuration. The name of a member is the key path of the value, as a
// diagnostic writes one.
type ProvenanceJSON struct {
	value config.Shown
	// path is the key path of value in the effective configuration.
	path string
	// asked states that the origins were asked for. Without it the value is
	// null.
	asked bool
}

// originEntry is the origin of one value in a JSON document.
type originEntry struct {
	Kind        config.OriginKind `json:"kind"`
	File        *string           `json:"file"`
	Line        *int              `json:"line"`
	AnchorLine  *int              `json:"anchor_line"`
	Environment *string           `json:"environment"`
	Selector    *string           `json:"selector"`
	Variables   []string          `json:"variables"`
	Option      *string           `json:"option"`
}

// MarshalJSON writes the origins.
func (o ProvenanceJSON) MarshalJSON() ([]byte, error) {
	if !o.asked {
		return []byte("null"), nil
	}
	var b bytes.Buffer
	b.WriteByte('{')
	if err := encodeOrigins(&b, o.value, o.path); err != nil {
		return nil, err
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// encodeOrigins writes the members of a value at a key path and of
// everything below it.
func encodeOrigins(b *bytes.Buffer, v config.Shown, path string) error {
	if v.Kind != config.KindMap || len(v.Entries) == 0 {
		if err := encodeOrigin(b, v.Origin, path); err != nil {
			return err
		}
	}
	for _, e := range v.Entries {
		below := e.Key
		if path != "" {
			below = path + "." + e.Key
		}
		if err := encodeOrigins(b, e.Value, below); err != nil {
			return err
		}
	}
	for i, item := range v.Items {
		if err := encodeOrigins(b, item, path+"["+strconv.Itoa(i)+"]"); err != nil {
			return err
		}
	}
	return nil
}

// encodeOrigin writes one member.
func encodeOrigin(b *bytes.Buffer, origin config.Origin, path string) error {
	number := func(line int) *int {
		if line == 0 {
			return nil
		}
		return &line
	}
	entry, err := json.Marshal(originEntry{
		Kind: origin.Kind, File: output.Optional(origin.File), Line: number(origin.Line), AnchorLine: number(origin.Anchor),
		Environment: output.Optional(origin.Environment), Selector: output.Optional(origin.Selector),
		Variables: append([]string{}, origin.Variables...), Option: output.Optional(origin.Option),
	})
	if err != nil {
		return fmt.Errorf("encode an origin of the effective configuration: %w", err)
	}
	if b.Len() > 1 {
		b.WriteByte(',')
	}
	if err := encodeString(b, path); err != nil {
		return err
	}
	b.WriteByte(':')
	b.Write(entry)
	return nil
}
