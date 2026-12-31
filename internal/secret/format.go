package secret

import (
	"bytes"
	"encoding/base64"
	"unicode/utf8"

	"github.com/brmnl/starshift/internal/exit"
)

// maxContent is the largest content that a source supplies: 1 MiB
// (SCT-003, SCT-004, SCT-007).
const maxContent = 1 << 20

// process turns the content that a source supplied into the value of a
// secret, as the format and the decoding of its definition state
// (SCT-006, SCT-007). The value is the content, a part of it or a new
// sequence of bytes; the content is not changed. A fault holds no byte of
// the content.
func process(definition Definition, content []byte) ([]byte, *fault) {
	var value []byte
	switch definition.Format {
	case FormatBinary:
		value = content
	case FormatJSON:
		selected, failed := selectField(definition, content)
		if failed != nil {
			return nil, failed
		}
		value = selected
	default:
		if !utf8.Valid(content) || bytes.IndexByte(content, 0) >= 0 {
			return nil, notText(definition, content)
		}
		value = content
		if definition.Kind != SourceEnvironment {
			value = withoutLineEnding(content)
		}
	}
	if definition.Base64 {
		// The standard alphabet with padding. A line break inside the
		// text is passed over, as the usual encoders write lines.
		decoded, err := base64.StdEncoding.AppendDecode(nil, value)
		if err != nil {
			return nil, &fault{
				code:   exit.SecretValueInvalid,
				reason: "the content of " + definition.origin() + " is not valid base64 in the standard alphabet with padding",
				cause:  "the secret has decode: base64, which is applied to the result of its format " + definition.Format.String(),
				next:   []exit.Action{{Action: "let the source supply base64 text, or remove decode from the secret"}},
			}
		}
		value = decoded
	}
	if len(value) == 0 {
		return nil, &fault{
			code:   exit.SecretEmpty,
			reason: definition.origin() + " gives a value of zero bytes",
			cause:  "a secret value has one byte or more after the processing of its format",
			next:   []exit.Action{{Action: "give the source of the secret a value"}},
		}
	}
	return value, nil
}

// notText returns the fault of a content that is no text.
func notText(definition Definition, content []byte) *fault {
	what := "is not valid UTF-8"
	if utf8.Valid(content) {
		what = "holds a NUL byte"
	}
	next := "let the source supply text"
	if definition.Kind != SourceEnvironment {
		next = "set format: binary for a value that is not text"
	}
	return &fault{
		code:   exit.SecretValueInvalid,
		reason: "the content of " + definition.origin() + " " + what,
		cause:  "the format text takes valid UTF-8 without a NUL byte",
		next:   []exit.Action{{Action: next}},
	}
}

// withoutLineEnding returns the content without exactly one trailing line
// ending: a line feed, or a carriage return and a line feed. A second
// line ending stays, and nothing else is removed.
func withoutLineEnding(content []byte) []byte {
	trimmed, found := bytes.CutSuffix(content, []byte{'\n'})
	if !found {
		return content
	}
	return bytes.TrimSuffix(trimmed, []byte{'\r'})
}

// selectField returns the JSON string that the field of a definition
// selects in a content of the format json, after JSON unescaping
// (SCT-007).
func selectField(definition Definition, content []byte) ([]byte, *fault) {
	if len(content) > maxContent {
		return nil, tooLarge(definition)
	}
	tokens, ok := parsePointer(definition.Field)
	if !ok {
		return nil, &fault{
			code:   exit.SecretFieldMissing,
			reason: "the field " + definition.Field + " is no JSON Pointer and selects nothing in the content of " + definition.origin(),
			cause:  "a JSON Pointer is empty or consists of reference tokens that each begin with /, in which ~ is followed by 0 or 1",
			next:   []exit.Action{{Action: "correct field of the secret"}},
		}
	}
	found, wrong := selectJSON(content, tokens)
	switch {
	case wrong != "":
		return nil, &fault{
			code:   exit.SecretValueInvalid,
			reason: "the content of " + definition.origin() + " " + wrong,
			cause:  "the format json takes one JSON document in UTF-8 in which no object repeats a key",
			next:   []exit.Action{{Action: "let the source supply one JSON document"}},
		}
	case found.kind == jsonNothing:
		return nil, &fault{
			code:   exit.SecretFieldMissing,
			reason: "the JSON Pointer " + definition.Field + " selects nothing in the content of " + definition.origin(),
			cause:  "the field of a secret with the format json selects one JSON string of the document",
			next:   []exit.Action{{Action: "correct field of the secret, or the content of its source"}},
		}
	case found.kind != jsonString:
		return nil, &fault{
			code:   exit.SecretFieldNotString,
			reason: "the JSON Pointer " + definition.Field + " selects " + found.kind.String() + " in the content of " + definition.origin() + ", not a string",
			cause:  "the field of a secret with the format json selects one JSON string of the document",
			next:   []exit.Action{{Action: "let field select a JSON string, or adapt the content inside the command of the secret"}},
		}
	}
	return found.text, nil
}
