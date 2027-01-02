// Package jsonschema writes and checks the JSON Schema files of the JSON
// documents of starshift. It is a development tool: the tests of the
// repository use it, and the program does not.
//
// Generate derives the schema of a document from its Go type, and a
// Validator checks a document against a schema file. Generate writes only
// the keywords that these schemas need: type, enum, format, properties,
// required, additionalProperties and items, with title and description. A
// Validator knows in addition those of the schema of the configuration
// format, which internal/config generates, and refuses every other one. A
// schema without the keyword properties states nothing about the members
// of an object.
package jsonschema

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Dialect names the version of JSON Schema that the schema files are
// written in.
const Dialect = "https://json-schema.org/draft/2020-12/schema"

// Directory is the folder of the published schema files, seen from the
// root of the repository.
const Directory = "docs/reference/schemas"

// Names of the JSON types.
const (
	typeNull    = "null"
	typeBoolean = "boolean"
	typeInteger = "integer"
	typeNumber  = "number"
	typeString  = "string"
	typeArray   = "array"
	typeObject  = "object"
)

// formatDateTime is the format of a timestamp in RFC 3339 form.
const formatDateTime = "date-time"

// FileName returns the name of the schema file of a schema identifier of
// the form <kind>/v<major>: "operation-log/v1" is published as
// "operation-log-v1.schema.json".
func FileName(identifier string) (string, error) {
	form := regexp.MustCompile(`^([a-z][a-z0-9]*(?:-[a-z0-9]+)*)/v([1-9][0-9]*)$`)
	parts := form.FindStringSubmatch(identifier)
	if parts == nil {
		return "", fmt.Errorf("schema identifier %q: not of the form <kind>/v<major>", identifier)
	}
	return parts[1] + "-v" + parts[2] + ".schema.json", nil
}

// Schema is one JSON Schema with the keywords that the documents of
// starshift need. A schema of the type object requires every property and
// allows further members: a document holds every member of its schema, and
// a member can be added within a major version.
type Schema struct {
	// Dialect is the value of "$schema". Only the schema of a whole
	// document has one.
	Dialect     string
	Title       string
	Description string
	// Types holds the names of the JSON types that a value may have.
	Types []string
	// Format is the format of a string, or empty.
	Format string
	// Enum holds the values of a closed enumeration of strings.
	Enum []string
	// Properties holds the members of an object in the order of their
	// declaration.
	Properties []Property
	// Items is the schema of every element of a list.
	Items *Schema
}

// Property is one member of an object.
type Property struct {
	Name   string
	Schema *Schema
}

// Closed returns the schema of a closed enumeration of strings: no value
// is added within a major version.
func Closed(values ...string) *Schema {
	return &Schema{
		Description: "Closed enumeration: no value is added within a major version.",
		Types:       []string{typeString},
		Enum:        values,
	}
}

// Open returns the schema of an open enumeration of strings, which states
// no values: the subject names what the values are.
func Open(subject string) *Schema {
	return &Schema{
		Description: "Open enumeration of " + subject + ": values are added within a major version, and a reader treats a value that it does not know as unknown.",
		Types:       []string{typeString},
	}
}

// DateTime returns the schema of a timestamp: a string in RFC 3339 form.
func DateTime() *Schema {
	return &Schema{
		Description: "Timestamp in RFC 3339 form in UTC.",
		Types:       []string{typeString},
		Format:      formatDateTime,
	}
}

// Any returns the schema of a value whose form the schema does not state:
// a value of any type, and for an object any members. The description
// states what the value is.
func Any(description string) *Schema {
	return &Schema{Description: description}
}

// Property returns the schema of the member with the name. It reports
// false for a name that the schema does not declare.
func (s *Schema) Property(name string) (*Schema, bool) {
	for _, property := range s.Properties {
		if property.Name == name {
			return property.Schema, true
		}
	}
	return nil, false
}

// isObject reports whether a value of the schema may be an object.
func (s *Schema) isObject() bool {
	return slices.Contains(s.Types, typeObject)
}

// MarshalJSON writes the schema with its keywords in a fixed order and the
// properties in the order of their declaration.
func (s *Schema) MarshalJSON() ([]byte, error) {
	var w objectWriter
	if s.Dialect != "" {
		w.member("$schema", s.Dialect)
	}
	if s.Title != "" {
		w.member("title", s.Title)
	}
	if s.Description != "" {
		w.member("description", s.Description)
	}
	switch len(s.Types) {
	case 0:
	case 1:
		w.member("type", s.Types[0])
	default:
		w.member("type", s.Types)
	}
	if s.Format != "" {
		w.member("format", s.Format)
	}
	if len(s.Enum) > 0 {
		w.member("enum", s.Enum)
	}
	if s.isObject() {
		var properties objectWriter
		required := make([]string, 0, len(s.Properties))
		for _, property := range s.Properties {
			properties.member(property.Name, property.Schema)
			required = append(required, property.Name)
		}
		encoded, err := properties.object()
		if err != nil {
			return nil, err
		}
		w.member("properties", json.RawMessage(encoded))
		if len(required) > 0 {
			w.member("required", required)
		}
		w.member("additionalProperties", true)
	}
	if s.Items != nil {
		w.member("items", s.Items)
	}
	return w.object()
}

// objectWriter writes the members of one JSON object in the order given
// and keeps the first error.
type objectWriter struct {
	b   bytes.Buffer
	err error
}

// member writes one member.
func (w *objectWriter) member(name string, value any) {
	if w.err != nil {
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		w.err = fmt.Errorf("encode %s: %w", name, err)
		return
	}
	if w.b.Len() > 0 {
		w.b.WriteByte(',')
	}
	fmt.Fprintf(&w.b, "%q:%s", name, encoded)
}

// object returns the object with the members written.
func (w *objectWriter) object() ([]byte, error) {
	if w.err != nil {
		return nil, w.err
	}
	return slices.Concat([]byte{'{'}, w.b.Bytes(), []byte{'}'}), nil
}

// Encode returns the schema as the text of a schema file: indented, with a
// line feed at the end.
func (s *Schema) Encode() ([]byte, error) {
	encoded, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the schema: %w", err)
	}
	return append(encoded, '\n'), nil
}

// Generate returns the schema of the JSON form of a Go type, as the
// package encoding/json writes it. The types of named hold the schema of
// each type that has a rule of its own, such as an enumeration or a
// timestamp.
//
// The type must follow the conventions of the documents, and Generate
// fails where it does not: every member of a struct has a name in its
// "json" tag, in lower case with underscores and without an option; no
// name occurs twice in one object; a pointer stands for a value that can
// be null; and the form of every type is known from the type alone, so no
// map, no interface and no type that encodes itself is used.
func Generate(t reflect.Type, named map[reflect.Type]*Schema) (*Schema, error) {
	return generate(t, named, t.String())
}

// generate returns the schema of one type. The path names the place of
// the type in the document, for the text of an error.
func generate(t reflect.Type, named map[reflect.Type]*Schema, path string) (*Schema, error) {
	if rule, ok := named[t]; ok {
		return rule.clone(), nil
	}
	if t.Kind() == reflect.Pointer {
		inner, err := generate(t.Elem(), named, path)
		if err != nil {
			return nil, err
		}
		if len(inner.Enum) > 0 || slices.Contains(inner.Types, typeNull) {
			return nil, fmt.Errorf("%s: a pointer to an enumeration or to a value that can be null is not supported", path)
		}
		if len(inner.Types) > 0 {
			// A schema without a type allows every value, and so null.
			inner.Types = append(inner.Types, typeNull)
		}
		return inner, nil
	}
	if encodesItself(t) {
		return nil, fmt.Errorf("%s: the type %s encodes itself, so its form is not known from the type; state its schema among the named types", path, t)
	}
	switch t.Kind() {
	case reflect.String:
		return &Schema{Types: []string{typeString}}, nil
	case reflect.Bool:
		return &Schema{Types: []string{typeBoolean}}, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return &Schema{Types: []string{typeInteger}}, nil
	case reflect.Float32, reflect.Float64:
		return &Schema{Types: []string{typeNumber}}, nil
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return nil, fmt.Errorf("%s: a list of bytes is written as one string and is not supported", path)
		}
		items, err := generate(t.Elem(), named, path+"[]")
		if err != nil {
			return nil, err
		}
		return &Schema{Types: []string{typeArray}, Items: items}, nil
	case reflect.Struct:
		object := &Schema{Types: []string{typeObject}}
		if err := addMembers(object, t, named, path); err != nil {
			return nil, err
		}
		return object, nil
	default:
		return nil, fmt.Errorf("%s: the form of the type %s is not known from the type", path, t)
	}
}

// addMembers adds the members of a struct to the schema of an object. The
// members of an embedded struct are members of the object itself.
func addMembers(object *Schema, t reflect.Type, named map[reflect.Type]*Schema, path string) error {
	memberName := regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)
	for i := range t.NumField() {
		field := t.Field(i)
		tag, tagged := field.Tag.Lookup("json")
		if field.Anonymous && !tagged {
			if field.Type.Kind() != reflect.Struct {
				return fmt.Errorf("%s: the embedded field %s is no struct", path, field.Name)
			}
			if err := addMembers(object, field.Type, named, path); err != nil {
				return err
			}
			continue
		}
		if !field.IsExported() || tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		place := path + "." + field.Name
		switch {
		case name == "":
			return fmt.Errorf("%s: the field has no member name in a json tag", place)
		case options != "":
			return fmt.Errorf("%s: the json tag has the option %q; every member is present in every document, written as its type states", place, options)
		case !memberName.MatchString(name):
			return fmt.Errorf("%s: the member name %q is not in lower case with underscores", place, name)
		}
		if _, exists := object.Property(name); exists {
			return fmt.Errorf("%s: the member name %q occurs twice in one object", place, name)
		}
		member, err := generate(field.Type, named, path+"."+name)
		if err != nil {
			return err
		}
		object.Properties = append(object.Properties, Property{Name: name, Schema: member})
	}
	return nil
}

// encodesItself reports whether the type, or a pointer to it, writes its
// own JSON form.
func encodesItself(t reflect.Type) bool {
	for _, encoder := range []reflect.Type{
		reflect.TypeFor[json.Marshaler](),
		reflect.TypeFor[encoding.TextMarshaler](),
	} {
		if t.Implements(encoder) || reflect.PointerTo(t).Implements(encoder) {
			return true
		}
	}
	return false
}

// clone returns a copy of the schema that shares nothing with it.
func (s *Schema) clone() *Schema {
	c := *s
	c.Types = slices.Clone(s.Types)
	c.Enum = slices.Clone(s.Enum)
	c.Properties = make([]Property, 0, len(s.Properties))
	for _, property := range s.Properties {
		c.Properties = append(c.Properties, Property{Name: property.Name, Schema: property.Schema.clone()})
	}
	if s.Items != nil {
		c.Items = s.Items.clone()
	}
	return &c
}
