package secret

import (
	"fmt"
	"time"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/duration"
)

// SourceKind is the kind of source that a secret names (SCT-001).
type SourceKind int

// The kinds of sources.
const (
	// SourceCommand is the standard output of a declared command
	// (SCT-004).
	SourceCommand SourceKind = iota + 1
	// SourceEnvironment is an environment variable of the starshift
	// process (SCT-002).
	SourceEnvironment
	// SourceFile is a file on the operator machine (SCT-003).
	SourceFile
)

// String returns the name of the kind as the configuration writes it.
func (k SourceKind) String() string {
	switch k {
	case SourceCommand:
		return "command"
	case SourceEnvironment:
		return "environment"
	case SourceFile:
		return "file"
	}
	return "unknown"
}

// Format states how the content of a source becomes the value (SCT-006).
type Format int

// The formats. The zero Format is FormatText, the default of the key.
const (
	// FormatText is valid UTF-8 without a NUL byte.
	FormatText Format = iota
	// FormatBinary is the exact content.
	FormatBinary
	// FormatJSON is one JSON document from which a field is selected
	// (SCT-007).
	FormatJSON
)

// String returns the name of the format as the configuration writes it.
func (f Format) String() string {
	switch f {
	case FormatText:
		return "text"
	case FormatBinary:
		return "binary"
	case FormatJSON:
		return "json"
	}
	return "unknown"
}

// DefaultTimeout is the timeout of a secret command that states none
// (SCT-001).
const DefaultTimeout = 30 * time.Second

// Definition is the definition of one secret: its name and its source,
// as the effective configuration of the operator machine states them
// (SCT-001, SCT-015). It holds no value.
type Definition struct {
	// Name is the name of the secret.
	Name string
	// Kind is the kind of the source.
	Kind SourceKind
	// Source names the source as the configuration writes it: the
	// command string, the name of the environment variable or the path
	// of the file.
	Source string
	// Format is the format of the content.
	Format Format
	// Field is the JSON Pointer that selects the value, with FormatJSON.
	Field string
	// Base64 states that the result of the format is decoded as base64.
	Base64 bool
	// Timeout is the timeout of a command. Zero means DefaultTimeout.
	Timeout time.Duration
	// PassEnvironment holds the selections of the variables that a
	// command receives in addition: a name, or the start of a name
	// followed by "*" (SCT-005).
	PassEnvironment []string
}

// The keys of a secret definition.
const (
	keySecrets         = "secrets"
	keyCommand         = "command"
	keyEnvironment     = "environment"
	keyFile            = "file"
	keyFormat          = "format"
	keyField           = "field"
	keyDecode          = "decode"
	keyTimeout         = "timeout"
	keyPassEnvironment = "pass_environment"
)

// Definitions returns the definitions of the secrets of an effective
// configuration, in the order of the configuration. The configuration is
// the one that config.Resolve returned for the selected environment, so a
// definition of the environment has replaced the one of the project as a
// whole (SCT-001).
//
// It reads the configuration only: no variable is examined, no file is
// looked at and no command runs. An error means that the document is not
// one that the validation accepted.
func Definitions(effective *config.Effective) ([]Definition, error) {
	if effective == nil || effective.Document == nil {
		return nil, nil
	}
	secrets, found := effective.Document.Entry(keySecrets)
	if !found {
		return nil, nil
	}
	if secrets.Value == nil || secrets.Value.Kind != config.KindMap {
		return nil, fmt.Errorf("the key %s of the effective configuration is no map", keySecrets)
	}
	definitions := make([]Definition, 0, len(secrets.Value.Entries))
	for _, entry := range secrets.Value.Entries {
		definition, err := definitionOf(entry.Key, entry.Value)
		if err != nil {
			return nil, err
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

// definitionOf reads the definition of one secret from its map.
func definitionOf(name string, node *config.Node) (Definition, error) {
	if node == nil || node.Kind != config.KindMap {
		return Definition{}, fmt.Errorf("the definition of the secret %s is no map", name)
	}
	definition := Definition{Name: name}
	sources := 0
	for _, entry := range node.Entries {
		value := entry.Value
		if value == nil {
			return Definition{}, fmt.Errorf("the key %s of the secret %s has no value", entry.Key, name)
		}
		if entry.Key == keyPassEnvironment {
			if value.Kind != config.KindList {
				return Definition{}, fmt.Errorf("the key %s of the secret %s is no list", entry.Key, name)
			}
			for _, item := range value.Items {
				if item == nil || item.Kind != config.KindScalar {
					return Definition{}, fmt.Errorf("the key %s of the secret %s holds an element that is no string", entry.Key, name)
				}
				definition.PassEnvironment = append(definition.PassEnvironment, item.Text)
			}
			continue
		}
		if value.Kind != config.KindScalar {
			return Definition{}, fmt.Errorf("the key %s of the secret %s is no scalar", entry.Key, name)
		}
		switch entry.Key {
		case keyCommand:
			definition.Kind, definition.Source = SourceCommand, value.Text
			sources++
		case keyEnvironment:
			definition.Kind, definition.Source = SourceEnvironment, value.Text
			sources++
		case keyFile:
			definition.Kind, definition.Source = SourceFile, value.Text
			sources++
		case keyFormat:
			format, ok := formatOf(value.Text)
			if !ok {
				return Definition{}, fmt.Errorf("the key %s of the secret %s names no format", entry.Key, name)
			}
			definition.Format = format
		case keyField:
			definition.Field = value.Text
		case keyDecode:
			if value.Text != "base64" {
				return Definition{}, fmt.Errorf("the key %s of the secret %s names no encoding", entry.Key, name)
			}
			definition.Base64 = true
		case keyTimeout:
			timeout, err := duration.Parse(value.Text)
			if err != nil {
				return Definition{}, fmt.Errorf("the key %s of the secret %s: %w", entry.Key, name, err)
			}
			definition.Timeout = timeout
		default:
			return Definition{}, fmt.Errorf("the secret %s has the unknown key %s", name, entry.Key)
		}
	}
	if sources != 1 {
		return Definition{}, fmt.Errorf("the secret %s names %d sources; required is exactly one", name, sources)
	}
	return definition, nil
}

// formatOf returns the format that a word of the configuration names.
func formatOf(word string) (Format, bool) {
	for _, format := range []Format{FormatText, FormatBinary, FormatJSON} {
		if format.String() == word {
			return format, true
		}
	}
	return 0, false
}
