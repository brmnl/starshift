package jsonschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"
)

// Decode reads a text as exactly one JSON value. An object becomes a map,
// a list a slice and a number a json.Number. It fails for a text that is
// not valid JSON, that holds more than one value, or that holds an object
// with a member name that occurs twice.
func Decode(data []byte) (any, error) {
	// The text is one valid value from here on, so the reading below meets
	// no error of syntax and no second value.
	if !json.Valid(data) {
		return nil, errors.New("the text is not one valid JSON value")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decodeValue(decoder, "$")
}

// decodeValue reads the next value. The path names its place.
func decodeValue(decoder *json.Decoder, path string) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return token, nil
	}
	if delimiter == '[' {
		list := []any{}
		for decoder.More() {
			element, err := decodeValue(decoder, fmt.Sprintf("%s[%d]", path, len(list)))
			if err != nil {
				return nil, err
			}
			list = append(list, element)
		}
		_, err := decoder.Token()
		return list, err
	}
	object := map[string]any{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		name, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("%s: got %v, want a member name", path, token)
		}
		if _, exists := object[name]; exists {
			return nil, fmt.Errorf("%s: the member name %q occurs twice", path, name)
		}
		member, err := decodeValue(decoder, path+"."+name)
		if err != nil {
			return nil, err
		}
		object[name] = member
	}
	_, err = decoder.Token()
	return object, err
}

// Validator checks documents against one schema.
type Validator struct {
	root *rule
}

// rule is the schema of one value.
type rule struct {
	// types holds the allowed JSON types. Without one, every type is
	// allowed.
	types  []string
	format string
	// enum holds the allowed values when hasEnum is true.
	enum       []any
	hasEnum    bool
	properties map[string]*rule
	required   []string
	// additional states that an object may hold members that the schema
	// does not declare.
	additional bool
	items      *rule
}

// NewValidator reads a schema. It fails for a keyword that this package
// does not know, so that no rule of a schema file is skipped silently.
func NewValidator(schema []byte) (*Validator, error) {
	decoded, err := Decode(schema)
	if err != nil {
		return nil, fmt.Errorf("read the schema: %w", err)
	}
	root, err := newRule(decoded, "$", true)
	if err != nil {
		return nil, fmt.Errorf("read the schema: %w", err)
	}
	return &Validator{root: root}, nil
}

// newRule reads the schema of one value. The path names its place in the
// schema file.
func newRule(decoded any, path string, isRoot bool) (*rule, error) {
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: got %s, want a schema as an object", path, describe(decoded))
	}
	r := &rule{additional: true}
	for _, keyword := range slices.Sorted(maps.Keys(object)) {
		value := object[keyword]
		place := path + "." + keyword
		var err error
		switch keyword {
		case "$schema":
			if dialect, isText := value.(string); !isRoot || !isText || dialect != Dialect {
				err = fmt.Errorf("%s: want %q, once, in the schema of the whole document", place, Dialect)
			}
		case "title", "description":
			_, err = text(value, place)
		case "type":
			r.types, err = typeNames(value, place)
		case "format":
			r.format, err = text(value, place)
			if err == nil && r.format != formatDateTime {
				err = fmt.Errorf("%s: the format %q is not supported", place, r.format)
			}
		case "enum":
			r.enum, err = scalars(value, place)
			r.hasEnum = true
		case "properties":
			r.properties, err = properties(value, place)
		case "required":
			r.required, err = texts(value, place)
		case "additionalProperties":
			allowed, isBoolean := value.(bool)
			if !isBoolean {
				err = fmt.Errorf("%s: got %s, want true or false", place, describe(value))
			}
			r.additional = allowed
		case "items":
			r.items, err = newRule(value, place, false)
		default:
			err = fmt.Errorf("%s: the keyword is not supported", place)
		}
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

// properties reads the schemas of the members of an object.
func properties(value any, path string) (map[string]*rule, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: got %s, want an object of schemas", path, describe(value))
	}
	rules := map[string]*rule{}
	for _, name := range slices.Sorted(maps.Keys(object)) {
		r, err := newRule(object[name], path+"."+name, false)
		if err != nil {
			return nil, err
		}
		rules[name] = r
	}
	return rules, nil
}

// typeNames reads the value of the keyword type: one name or a list.
func typeNames(value any, path string) ([]string, error) {
	names := []string{}
	if name, ok := value.(string); ok {
		names = append(names, name)
	} else {
		var err error
		if names, err = texts(value, path); err != nil || len(names) == 0 {
			return nil, fmt.Errorf("%s: got %s, want the name of a type or a list of names", path, describe(value))
		}
	}
	known := []string{typeNull, typeBoolean, typeInteger, typeNumber, typeString, typeArray, typeObject}
	for _, name := range names {
		if !slices.Contains(known, name) {
			return nil, fmt.Errorf("%s: %q is no JSON type", path, name)
		}
	}
	return names, nil
}

// text reads a string.
func text(value any, path string) (string, error) {
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s: got %s, want a string", path, describe(value))
	}
	return s, nil
}

// texts reads a list of strings.
func texts(value any, path string) ([]string, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: got %s, want a list of strings", path, describe(value))
	}
	all := make([]string, 0, len(list))
	for _, element := range list {
		s, err := text(element, path)
		if err != nil {
			return nil, err
		}
		all = append(all, s)
	}
	return all, nil
}

// scalars reads a list of values that are no objects and no lists.
func scalars(value any, path string) ([]any, error) {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf("%s: got %s, want a list of one or more values", path, describe(value))
	}
	for _, element := range list {
		switch element.(type) {
		case map[string]any, []any:
			return nil, fmt.Errorf("%s: got %s as a value, want a string, a number, true, false or null", path, describe(element))
		}
	}
	return list, nil
}

// Validate checks one document, given as the text that was written. It
// returns the problems found, each with the place of the value, and none
// for a valid document. A text that is not exactly one JSON value, or that
// holds a member name twice in one object, is one problem.
func (v *Validator) Validate(document []byte) []string {
	return v.validate(document, false)
}

// ValidateClosed checks as Validate does and reports in addition every
// member that the schema does not declare. A schema allows such members
// for readers of a later minor version; a document that the program writes
// today holds none. An object whose schema has no keyword properties is
// the exception: the schema states nothing about its members, so none of
// them is reported.
func (v *Validator) ValidateClosed(document []byte) []string {
	return v.validate(document, true)
}

func (v *Validator) validate(document []byte, closed bool) []string {
	decoded, err := Decode(document)
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	v.root.check(decoded, "$", closed, &problems)
	return problems
}

// check checks one value against the rule and adds the problems found.
func (r *rule) check(value any, path string, closed bool, problems *[]string) {
	report := func(format string, args ...any) {
		*problems = append(*problems, path+": "+fmt.Sprintf(format, args...))
	}
	if len(r.types) > 0 && !slices.ContainsFunc(r.types, func(name string) bool { return hasType(value, name) }) {
		report("got %s, want %s", describe(value), strings.Join(r.types, " or "))
		return
	}
	if r.hasEnum && !slices.Contains(r.enum, value) {
		report("got %v, want one of %v", value, r.enum)
	}
	if s, ok := value.(string); ok && r.format == formatDateTime {
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			report("got %q, want a timestamp in RFC 3339 form", s)
		}
	}
	switch v := value.(type) {
	case map[string]any:
		for _, name := range r.required {
			if _, present := v[name]; !present {
				report("got no member %q, want it", name)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(v)) {
			member, declared := r.properties[name]
			switch {
			case declared:
				member.check(v[name], path+"."+name, closed, problems)
			case closed && r.properties != nil || !r.additional:
				report("got the member %q, which the schema does not declare", name)
			}
		}
	case []any:
		if r.items == nil {
			return
		}
		for i, element := range v {
			r.items.check(element, fmt.Sprintf("%s[%d]", path, i), closed, problems)
		}
	}
}

// hasType reports whether a decoded value has the JSON type of the name.
func hasType(value any, name string) bool {
	switch v := value.(type) {
	case nil:
		return name == typeNull
	case bool:
		return name == typeBoolean
	case string:
		return name == typeString
	case json.Number:
		return name == typeNumber || name == typeInteger && isInteger(v)
	case []any:
		return name == typeArray
	case map[string]any:
		return name == typeObject
	default:
		return false
	}
}

// isInteger reports whether a number has no fractional part.
func isInteger(number json.Number) bool {
	value, ok := new(big.Rat).SetString(number.String())
	return ok && value.IsInt()
}

// describe names the JSON type of a decoded value for the text of a
// problem.
func describe(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return "a boolean"
	case string:
		return "a string"
	case json.Number:
		if isInteger(v) {
			return "an integer"
		}
		return "a number"
	case []any:
		return "a list"
	case map[string]any:
		return "an object"
	default:
		return fmt.Sprintf("a value of the type %T", value)
	}
}
