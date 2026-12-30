package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// unknown holds the members of a JSON object that this version does not
// know. They are written again with the object, so that no field of a
// record is ever dropped.
type unknown map[string]json.RawMessage

// decodeObject reads a JSON object into the exported fields of the struct
// that target points to. A member is matched to a field by the exact name
// of its json tag; every other member goes to rest. A member that is
// missing leaves its field as it is. The value null is accepted only for
// a field that can hold it.
func decodeObject(data []byte, target any, rest *unknown) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return describe(err)
	}
	if members == nil {
		return &contentError{text: "the value is not an object"}
	}
	value := reflect.ValueOf(target).Elem()
	for i := range value.NumField() {
		name, ok := memberName(value.Type().Field(i))
		if !ok {
			continue
		}
		member, present := members[name]
		if !present {
			continue
		}
		if isNull(member) && !nullable(value.Field(i).Kind()) {
			return &contentError{text: "field " + name + " is null"}
		}
		if err := json.Unmarshal(member, value.Field(i).Addr().Interface()); err != nil {
			return &contentError{text: "field " + name + ": " + describe(err).Error()}
		}
		delete(members, name)
	}
	if len(members) == 0 {
		members = nil
	}
	*rest = members
	return nil
}

// isNull reports whether a JSON value is null.
func isNull(value json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(value), []byte("null"))
}

// nullable reports whether a field of the kind can hold the value null.
func nullable(kind reflect.Kind) bool {
	return kind == reflect.Pointer || kind == reflect.Slice || kind == reflect.Map
}

// encodeObject writes the struct source as a JSON object: its fields in
// their order, then the members of rest in the order of their names.
func encodeObject(source any, rest unknown) ([]byte, error) {
	known, err := marshal(source)
	if err != nil {
		return nil, err
	}
	if len(rest) == 0 {
		return known, nil
	}
	names := make([]string, 0, len(rest))
	for name := range rest {
		names = append(names, name)
	}
	slices.Sort(names)

	var out bytes.Buffer
	out.Write(bytes.TrimSuffix(known, []byte("}")))
	for _, name := range names {
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		key, err := marshal(name)
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(rest[name])
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// marshal encodes a value as JSON without the escaping for HTML, so that
// a text is stored as a person reads it.
func marshal(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// memberName returns the name of the JSON member of a struct field. It
// reports false for a field that is not part of the JSON object.
func memberName(field reflect.StructField) (string, bool) {
	if !field.IsExported() {
		return "", false
	}
	name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	if name == "" || name == "-" {
		return "", false
	}
	return name, true
}

// contentError states what is wrong with the content of a file. Its text
// quotes none of the content: a value of a file is never copied into a
// message.
type contentError struct {
	text string
}

func (e *contentError) Error() string { return e.text }

// describe turns an error of the JSON decoder into a contentError.
func describe(err error) error {
	var content *contentError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &content):
		return content
	case errors.As(err, &syntax):
		return &contentError{text: fmt.Sprintf("the text is not valid JSON at byte %d", syntax.Offset)}
	default:
		return &contentError{text: "a value does not have the type or the form of its field"}
	}
}

// invalid returns the error for a field that holds a value outside the
// values of its format.
func invalid(field string) error {
	return &contentError{text: "field " + field + " has a value that the format does not allow"}
}
