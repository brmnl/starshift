package state

import (
	"bytes"
	"encoding/json"
)

// record is a JSON file of the state directory that carries a format.
type record interface {
	json.Unmarshaler
	// check reports the first field whose value the format does not allow.
	check() error
}

// decodeFile reads a JSON file of the state directory into target. It
// returns an UnsupportedFormatError for a format that is higher than this
// version supports, whatever else the file holds, and an UnreadableError
// for a file that cannot be parsed or that holds a value outside its
// format.
func decodeFile(kind Kind, file string, data []byte, target record) error {
	format, err := probeFormat(data)
	if err != nil {
		return &UnreadableError{File: file, Kind: kind, Reason: err.Error()}
	}
	if format > Format {
		return &UnsupportedFormatError{File: file, Kind: kind, Found: format}
	}
	if err := target.UnmarshalJSON(data); err != nil {
		return &UnreadableError{File: file, Kind: kind, Reason: describe(err).Error()}
	}
	if err := target.check(); err != nil {
		return &UnreadableError{File: file, Kind: kind, Reason: err.Error()}
	}
	return nil
}

// probeFormat returns the format that a JSON file states.
func probeFormat(data []byte) (int, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return 0, describe(err)
	}
	if members == nil {
		return 0, &contentError{text: "the value is not an object"}
	}
	member, present := members["format"]
	if !present {
		return 0, &contentError{text: "field format is missing"}
	}
	var format *int
	if err := json.Unmarshal(member, &format); err != nil || format == nil || *format < 1 {
		return 0, invalid("format")
	}
	return *format, nil
}

// encodeFile writes a record as the content of its file: indented JSON
// that ends with a line feed. It refuses a record that the decoder would
// refuse, so that no file is written that cannot be read again.
func encodeFile(source interface {
	json.Marshaler
	check() error
},
) ([]byte, error) {
	if err := source.check(); err != nil {
		return nil, err
	}
	compact, err := source.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// oneOf reports whether value is one of the allowed values.
func oneOf(value string, allowed ...string) bool {
	for _, a := range allowed {
		if value == a {
			return true
		}
	}
	return false
}
