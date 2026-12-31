// Package secret holds the type of secret values, the sources of secrets
// and their resolution on the operator machine, the set of the secret
// values that one invocation knows, and the filter that replaces them in
// relayed output.
//
// A Value never shows what it holds. Every way of the standard library to
// format, log or serialise a Value gives the text Redacted, and the bytes
// leave through the method Reveal only, at the place that delivers the
// secret to its consumer (docs/spec/12-secrets.md, SCT-027).
//
// A Set holds the forms of the values that an invocation resolved, and a
// Filter replaces every such form in a stream of output that comes from
// another program (SCT-028). The limits of the filter are those of SCT-029.
//
// A Resolver resolves the secrets of an invocation from the sources that
// the configuration of the operator machine declares: an environment
// variable, a file, or the standard output of a declared command
// (SCT-002 to SCT-004). Definitions reads the declarations from the
// effective configuration. A secret is resolved only when a call names
// it, and at most once in an invocation (SCT-011); its value is held in
// memory only and is added to the Set before it can be obtained. A
// failure is an error of SCT-014 that names the secret and its source and
// holds nothing of what was read.
//
// The package is one of the three places that use a shell: a secret
// command is text for /bin/sh, passed as the configuration writes it,
// with the environment of SCT-005 and nothing else of the environment of
// starshift. The package reads the environment through the functions of
// its caller only. It writes nothing: no log, no output and no file.
package secret

import (
	"bytes"
	"crypto/subtle"
	"encoding"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/brmnl/starshift/internal/config"
)

// Redacted is the fixed text that stands in for a secret value (SCT-027).
// It is the text of the package config, which cannot import this package
// and shows the same text for a value under a sensitive name (CFG-045):
// the text has one definition.
const Redacted = config.Redacted

// Value is a secret value: a sequence of bytes that is never shown. The
// zero Value holds no secret.
//
// A Value is passed on as a Value. It has no conversion to a text, the
// operator == does not compile for it, and it renders as Redacted in
// every formatted, logged and serialised form, the zero Value included.
// No Value is read from a serialised form: the type has no method that
// decodes, and a decoder finds no field to fill.
type Value struct {
	// content returns the bytes, which are never changed. It is nil for
	// the zero Value.
	//
	// The bytes lie behind a function and in no field. Code that prints
	// a struct by reflection meets the address of a function there and
	// has no way to the bytes: the package fmt prints by reflection a
	// field that is not exported and an operand of a verb that it
	// rejects, and it follows a pointer in both cases. A function also
	// makes the type incomparable, so that Equal is the one comparison:
	// reflect.DeepEqual finds two values equal only when both are zero.
	content func() []byte
}

// The interfaces through which the standard library formats, logs and
// serialises a value. The YAML library calls MarshalYAML by its name.
var (
	_ fmt.Formatter          = Value{}
	_ fmt.Stringer           = Value{}
	_ fmt.GoStringer         = Value{}
	_ json.Marshaler         = Value{}
	_ encoding.TextMarshaler = Value{}
	_ slog.LogValuer         = Value{}
)

// New returns the Value that holds a copy of content. Empty content gives
// the zero Value: a secret of zero bytes does not exist (SCT-006).
func New(content []byte) Value {
	if len(content) == 0 {
		return Value{}
	}
	held := bytes.Clone(content)
	return Value{content: func() []byte { return held }}
}

// Reveal returns a copy of the bytes of the secret, and nil for the zero
// Value. It is the one way out of a Value: only the code that delivers a
// secret to its consumer calls it, and the result goes into no text, log,
// error, serialised form or argument list (SCT-030).
func (v Value) Reveal() []byte {
	return bytes.Clone(v.bytes())
}

// IsZero reports whether the Value holds no secret.
func (v Value) IsZero() bool {
	return v.content == nil
}

// Equal reports whether two values hold the same bytes. The time it takes
// depends on the lengths of the values and not on their content.
func (v Value) Equal(other Value) bool {
	return subtle.ConstantTimeCompare(v.bytes(), other.bytes()) == 1
}

// bytes returns the bytes of the secret without a copy. The caller does
// not change them.
func (v Value) bytes() []byte {
	if v.content == nil {
		return nil
	}
	return v.content()
}

// Format writes Redacted for every verb and every flag of the package
// fmt, so that no verb reaches the bytes.
func (v Value) Format(state fmt.State, _ rune) {
	// Format cannot return an error. The state of the package fmt is a
	// buffer in memory, and a write to it does not fail.
	_, _ = state.Write([]byte(Redacted))
}

// String returns Redacted.
func (v Value) String() string {
	return Redacted
}

// GoString returns Redacted.
func (v Value) GoString() string {
	return Redacted
}

// MarshalJSON returns Redacted as a JSON string.
func (v Value) MarshalJSON() ([]byte, error) {
	return []byte(`"` + Redacted + `"`), nil
}

// MarshalText returns Redacted.
func (v Value) MarshalText() ([]byte, error) {
	return []byte(Redacted), nil
}

// MarshalYAML returns Redacted as the value that a YAML encoder writes.
func (v Value) MarshalYAML() (any, error) {
	return Redacted, nil
}

// LogValue returns Redacted as the value that the package log/slog
// records.
func (v Value) LogValue() slog.Value {
	return slog.StringValue(Redacted)
}
