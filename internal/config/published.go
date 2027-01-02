package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The published schema (CFG-046) is a JSON Schema for editors. It is built
// from the forms that the validator uses, the table of built-in defaults
// and the table of descriptions, and no second list of the keys exists.
//
// The validator has the authority, and the schema accepts every file that
// the validator accepts. So it states what JSON Schema can state exactly:
// the closed sets of keys, the types, the short forms, the allowed values,
// the ranges of integers and the numbers of entries. What a rule accepts
// that is written as a function stands in the description, and so do a
// range of a duration and a condition on another key. A key that is
// required is listed as required only where no environment can supply it.

// dialect names the version of JSON Schema that the schema is written in.
const dialect = "https://json-schema.org/draft/2020-12/schema"

// The patterns of the published schema. Each accepts a text that holds a
// variable reference, whose value is not known in the file.
const (
	patternReference = `\$\{`
	patternInteger   = `^-?[0-9]+$|` + patternReference
	patternDecimal   = `^-?[0-9]+(\.[0-9]+)?$|` + patternReference
	patternDuration  = `^([0-9]+h)?([0-9]+m)?([0-9]+s)?([0-9]+ms)?$|` + patternReference
	patternSize      = `^[0-9]+(B|KiB|MiB|GiB|TiB|b|k|kb|m|mb|g|gb)$|` + patternReference
	patternExtension = "^" + extensionPrefix
)

// prefixDefault starts the sentence that states the default of a key.
const prefixDefault = "Default: "

// PublishedVersions returns the versions of the configuration format whose
// schema this version of starshift prints, the newest one last.
func PublishedVersions() []int {
	return []int{FormatVersion}
}

// PublishedSchema returns the published schema of a version of the
// configuration format: a JSON Schema document that ends with a line feed.
// It reports false for a version that is not supported.
func PublishedSchema(version int) (document []byte, supported bool, err error) {
	if version != FormatVersion {
		return nil, false, nil
	}
	document, err = encode(newPublisher().document())
	if err != nil {
		return nil, true, fmt.Errorf("the schema of the configuration format: %w", err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, document, "", "  "); err != nil {
		return nil, true, fmt.Errorf("the schema of the configuration format: %w", err)
	}
	return append(indented.Bytes(), '\n'), true, nil
}

// object is a JSON object whose members keep their order.
type object []entry

// entry is one member of an object.
type entry struct {
	name  string
	value any
}

// MarshalJSON writes the members in their order.
func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		name, err := encode(e.name)
		if err != nil {
			return nil, err
		}
		value, err := encode(e.value)
		if err != nil {
			return nil, err
		}
		b.Write(name)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// encode returns the JSON form of a value with the characters <, > and &
// as they are.
func encode(value any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("encode as JSON: %w", err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

// publisher builds the published schema.
type publisher struct {
	schema   *schema
	meanings map[string]meaning
	builtins map[string]builtin
}

// newPublisher returns a publisher with the forms, the descriptions and the
// built-in defaults of every key.
func newPublisher() *publisher {
	p := &publisher{schema: newSchema(), meanings: map[string]meaning{}, builtins: map[string]builtin{}}
	for _, m := range meanings() {
		p.meanings[m.path] = m
	}
	for _, b := range builtins() {
		p.builtins[b.path] = b
	}
	return p
}

// document returns the schema of a whole file.
func (p *publisher) document() object {
	top := object{
		{"$schema", dialect},
		{"$id", SchemaURL},
		{"title", "Configuration of starshift, format version " + strconv.Itoa(FormatVersion)},
		{"description", "The keys of a configuration file of starshift, for a plain file and for the rendered output of a template file. " +
			"The command starshift config validate decides whether a file is valid; the schema covers the structure and the types only."},
	}
	return append(top, p.mapOf(p.schema.top, false, keyVersion, keyProject)...)
}

// value returns the schema of a value of a form. In the entry of an
// environment a null value removes the key, so removable values are null
// as well.
func (p *publisher) value(f *form, removable bool) object {
	described := object{{"description", p.description(f)}}
	if preset, fixed := p.preset(f); fixed {
		described = append(described, entry{"default", preset})
	}
	if f.kind == formAny {
		return described
	}
	var shapes []object
	for _, alternative := range f.alternatives() {
		shapes = append(shapes, p.shapes(alternative, removable)...)
	}
	if removable {
		shapes = append(shapes, object{{"type", "null"}})
	}
	if len(shapes) == 1 {
		return append(described, shapes[0]...)
	}
	return append(described, entry{"anyOf", shapes})
}

// shapes returns the schemas of the ways in which a value of one form is
// written. Quotes change nothing for a value that is no string, so each
// scalar is written as a string as well.
func (p *publisher) shapes(f *form, removable bool) []object {
	switch f.kind {
	case formString:
		words := f.words
		if f.rule != nil && len(f.rule.known) > 0 {
			words = f.rule.known
		}
		if len(words) > 0 {
			return []object{{{"enum", words}}, {{"type", "string"}, {"pattern", patternReference}}}
		}
		return []object{{{"type", []string{"string", "number"}}}}
	case formBoolean:
		values := []any{}
		for _, word := range []string{wordTrue, wordFalse} {
			if len(f.words) == 0 || f.takes(word) {
				values = append(values, word == wordTrue, word)
			}
		}
		return []object{{{"enum", values}}, {{"type", "string"}, {"pattern", patternReference}}}
	case formInteger:
		number := object{{"type", "integer"}}
		if f.ranged {
			number = append(number, entry{"minimum", f.low})
		}
		if f.ranged && f.high != 0 {
			number = append(number, entry{"maximum", f.high})
		}
		return []object{number, {{"type", "string"}, {"pattern", patternInteger}}}
	case formDecimal:
		return []object{{{"type", "number"}}, {{"type", "string"}, {"pattern", patternDecimal}}}
	case formDuration:
		return []object{{{"type", "string"}, {"pattern", patternDuration}}}
	case formSize:
		return []object{{{"type", "string"}, {"pattern", patternSize}}}
	case formMap:
		return []object{p.mapOf(f, removable)}
	case formList:
		list := object{{"type", "array"}}
		if f.element != nil {
			list = append(list, entry{"items", p.value(f.element, removable)})
		}
		return []object{counted(list, f, "minItems", "maxItems")}
	case formReference:
		return []object{{
			{"type", "object"},
			{"properties", object{{keySecret, p.value(f.element, removable)}}},
			{"required", []string{keySecret}},
			{"additionalProperties", false},
		}}
	case formAny, formEither:
	}
	return nil
}

// mapOf returns the schema of a map: its keys, the form of the values
// under names, and the extension keys.
func (p *publisher) mapOf(f *form, removable bool, required ...string) object {
	m := object{{"type", "object"}}
	if len(f.members) > 0 {
		keys := object{}
		for _, key := range f.members {
			keys = append(keys, entry{key.name, p.value(key.form, removable)})
		}
		m = append(m, entry{"properties", keys})
	}
	if f.extension != nil {
		m = append(m, entry{"patternProperties", object{{patternExtension, p.value(f.extension, false)}}})
	}
	if len(required) > 0 {
		m = append(m, entry{"required", required})
	}
	switch {
	case f.named == nil:
		m = append(m, entry{"additionalProperties", false})
	case p.schema.paths[f.named] == "environments.<name>":
		// The entry itself is a map and never null, while every value in
		// it can be.
		one := object{{"description", p.description(f.named)}}
		m = append(m, entry{"additionalProperties", append(one, p.mapOf(f.named, true)...)})
	default:
		m = append(m, entry{"additionalProperties", p.value(f.named, removable)})
	}
	if f.names != nil && len(f.names.known) > 0 {
		m = append(m, entry{"propertyNames", object{{"enum", f.names.known}}})
	}
	return counted(m, f, "minProperties", "maxProperties")
}

// counted adds the range of the number of entries of a list or map.
func counted(o object, f *form, least, most string) object {
	if f.least > 0 {
		o = append(o, entry{least, f.least})
	}
	if f.most > 0 {
		o = append(o, entry{most, f.most})
	}
	return o
}

// description returns the text of a key: what it is for, what its value
// has to be where the schema does not say it, and what applies without it.
// A value without a key of its own, such as an item of a list of strings,
// is described by what its form accepts.
func (p *publisher) description(f *form) string {
	path, isKey := p.schema.paths[f]
	if !isKey {
		return sentence(f.requires())
	}
	m := p.meanings[path]
	parts := []string{m.text}
	if accepted := accepts(f); accepted != "" {
		parts = append(parts, "Accepted: "+strings.TrimSuffix(accepted, ".")+".")
	}
	if names := f.alternative(formMap); names != nil && names.names != nil {
		parts = append(parts, "Each key is "+names.names.accepted+".")
	}
	if absent := p.absent(f, path); absent != "" {
		parts = append(parts, absent)
	}
	return strings.Join(parts, " ")
}

// absent returns what applies without a key as a sentence. It is empty for
// an item of a list and an entry of a map: each exists where the file writes
// it, so nothing is to be said about a default.
func (p *publisher) absent(f *form, path string) string {
	unset := p.meanings[path].unset
	switch b := p.builtins[path]; {
	case unset == unsetNothing && (strings.HasSuffix(path, itemSuffix) || strings.HasSuffix(path, placeholderEnd)):
		return ""
	case unset != "":
		return unset
	case b.empty != 0:
		return prefixDefault + "empty."
	default:
		return prefixDefault + quotedWord(f, b.text) + "."
	}
}

// accepts returns what a key accepts, or an empty string where the schema
// states it as a type without a condition.
func accepts(f *form) string {
	switch {
	case (f.kind == formMap || f.kind == formList) && f.least == 0 && f.most == 0,
		f.kind == formString && len(f.words) == 0 && f.rule == nil,
		f.kind == formAny:
		return ""
	}
	return f.requires()
}

// sentence returns a text as a sentence of its own.
func sentence(text string) string {
	return strings.ToUpper(text[:1]) + strings.TrimSuffix(text[1:], ".") + "."
}

// quotedWord returns the text of a default as the file writes it: a string
// that the file takes only in quotes stands in quotes, and so does a full
// stop, which would be lost in the sentence.
func quotedWord(f *form, text string) string {
	if text == "." || f.inQuotes || f.alternative(formString) != nil && f.alternative(formBoolean) == nil && needsQuotes(text) {
		return strconv.Quote(text)
	}
	return text
}

// preset returns the built-in default of a key as a JSON value, and
// whether the key has one that is the same everywhere.
func (p *publisher) preset(f *form) (value any, fixed bool) {
	path, isKey := p.schema.paths[f]
	if !isKey {
		return nil, false
	}
	b := p.builtins[path]
	switch {
	case b.empty == KindMap:
		return object{}, true
	case b.empty == KindList:
		return []string{}, true
	case b.text == "":
		return nil, false
	}
	if f.alternative(formBoolean) != nil && (b.text == wordTrue || b.text == wordFalse) {
		return b.text == wordTrue, true
	}
	if f.alternative(formInteger, formDecimal) != nil && decimalFault(b.text) == "" {
		return json.Number(b.text), true
	}
	return b.text, true
}
