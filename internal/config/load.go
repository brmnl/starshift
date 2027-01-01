package config

import (
	"context"
	"errors"
	"fmt"

	"github.com/brmnl/starshift/internal/version"
)

// Options states what a command knows before it loads the configuration.
type Options struct {
	// Dir is the current working directory. An empty Dir is that of the
	// process.
	Dir string
	// Path is the path given with --config or STARSHIFT_CONFIG. With an
	// empty Path the file is looked for in Dir.
	Path string
	// ToolVersion is the version of the running starshift, without a
	// leading "v". An empty ToolVersion is the version of the build.
	ToolVersion string
	// LookupEnv returns the value of an environment variable and whether
	// it is set, as os.LookupEnv does. Loading calls it for the variables
	// that a template file looks up, and for no others. A nil LookupEnv
	// sets no variable.
	LookupEnv func(name string) (value string, set bool)
}

// Config is a configuration that was loaded without an error.
type Config struct {
	// Source is the file that the configuration was read from.
	Source Source
	// Version is the format version of the file.
	Version int
	// Project is the project name.
	Project string
	// Document is the top-level map of the file after the expansion of
	// aliases and merge keys, without the extension keys. It holds the
	// base configuration and, under the key environments, the entry of
	// every environment. Resolve gives the effective configuration of one
	// environment.
	Document *Node
	// Environments holds the names of the declared environments in the
	// order of the file. It is empty for a configuration that declares
	// none; such a configuration has the one environment
	// DefaultEnvironment.
	Environments []string
	// Warnings holds the warnings in the order of the file. A command
	// prints them once, on standard error.
	Warnings Diagnostics

	// index is the index of keys that the structure of the file was
	// checked against. Resolve checks the substituted values against it.
	index *schema
	// partial is true for the configuration of a file that is not valid,
	// which an *InvalidError carries.
	partial bool
	// sensitive holds the values of variables with a sensitive name that
	// the template file read. Display shows none of them.
	sensitive []string
}

// Load finds, reads and checks the configuration file. It returns the
// configuration, or one of two errors, for each of which a command ends
// with the exit class 3:
//
//   - a *SourceError when the file cannot be found or read;
//   - an *InvalidError with every diagnostic when the file was read and is
//     not valid.
//
// Loading has no side effects: Load starts no program, opens no network
// connection, resolves no host name and no secret, and writes no file. It
// reads the candidate names in Dir and in its parent directories, and the
// configuration file. A template file is rendered in memory.
//
// The message of a diagnostic about the template can hold the value of a
// variable that the template read: the caller, which gives the values,
// removes them (CFG-045).
func Load(ctx context.Context, opts Options) (*Config, error) {
	text, err := content(ctx, opts)
	if err != nil {
		return nil, err
	}
	tool := opts.ToolVersion
	if tool == "" {
		tool = version.Current().Version
	}
	cfg, err := decode(text.Source, text.Data, tool)
	var invalid *InvalidError
	switch {
	case cfg != nil:
		cfg.sensitive = text.sensitive
	case errors.As(err, &invalid) && invalid.Partial != nil:
		invalid.Partial.sensitive = text.sensitive
	}
	return cfg, err
}

// Text is the YAML text of a configuration.
type Text struct {
	// Source is the file that the text comes from.
	Source Source
	// Data is the content of a plain file, or the rendered output of a
	// template file.
	Data []byte

	sensitive []string
}

// Render finds and reads the configuration file as Load does and returns
// the text that Load parses: nothing of it is checked but the limit on its
// size. An error is that of Load.
func Render(ctx context.Context, opts Options) (*Text, error) {
	return content(ctx, opts)
}

// content finds and reads the configuration file, and renders it when it
// is a template file. An error is that of Load.
func content(ctx context.Context, opts Options) (*Text, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := Locate(opts.Dir, opts.Path)
	if err != nil {
		return nil, err
	}
	data, tooLarge, err := read(source)
	if err != nil {
		return nil, err
	}
	if tooLarge != nil {
		return nil, &InvalidError{Source: source, Diagnostics: Diagnostics{*tooLarge}}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !source.Template {
		return &Text{Source: source, Data: data}, nil
	}
	rendered, sensitive, problem, err := render(ctx, source.Name, string(data), opts.LookupEnv, renderTime)
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return nil, &InvalidError{Source: source, Diagnostics: Diagnostics{*problem}}
	}
	return &Text{Source: source, Data: []byte(rendered), sensitive: sensitive}, nil
}

// decode checks the text of a configuration file. It runs the steps 2 to 4
// of the order of evaluation; Resolve runs those that follow.
func decode(source Source, data []byte, tool string) (*Config, error) {
	// Step 2. The text is parsed within the accepted subset and the
	// limits, aliases and merge keys are expanded, and the extension keys
	// are left out.
	root, diags := parse(source.shown(), data, source.Template)
	if root == nil {
		return nil, &InvalidError{Source: source, Diagnostics: diags}
	}
	document := withoutExtensions(root)
	cfg := &Config{Source: source, Version: FormatVersion, Document: document}
	r := &report{file: source.shown()}
	h := &header{report: r, root: top(document), tool: tool}

	// Step 3. An unmet minimum tool version and an unsupported format
	// version are each reported alone: a file for another version of
	// starshift is not judged by the rules of this one.
	if alone := h.minimumToolVersion(); alone != nil {
		return nil, &InvalidError{Source: source, Diagnostics: Diagnostics{*alone}}
	}
	formatVersion, alone := h.formatVersion()
	if alone != nil {
		return nil, &InvalidError{Source: source, Diagnostics: Diagnostics{*alone}}
	}
	cfg.Version = formatVersion

	// Step 4. The structure of the whole file is checked, the entry of
	// every environment included: the project name, the declaration of
	// the environments, and every key and value against the index of
	// keys. The extension keys take part, so that the index accepts them
	// at the top level and nowhere else. A scalar that the substitution
	// changes is checked in step 6, in the selected environment only.
	cfg.Project = h.project()
	cfg.Environments = r.environments(h.root)
	cfg.index = newSchema()
	(&structure{report: r, schema: cfg.index}).file(top(root))

	diags = append(diags, r.diags...)
	diags.sortByPosition()
	if diags.HasErrors() {
		// The values that are not valid are marked, so the rest of the
		// file can still be validated.
		cfg.partial = true
		return nil, &InvalidError{Source: source, Diagnostics: diags, Partial: cfg}
	}
	cfg.Warnings = diags
	return cfg, nil
}

// SourceKind states why a configuration file could not be loaded.
type SourceKind int

// The kinds of a SourceError. The zero value is SourceUnreadable.
const (
	// SourceUnreadable is a file that exists and cannot be read: a
	// directory, a file that is not regular, a file that leads out of its
	// directory, or a file that the account may not read.
	SourceUnreadable SourceKind = iota
	// SourceNotFound is a directory without a candidate, or a path that
	// names no file.
	SourceNotFound
	// SourceAmbiguous is a directory that holds more than one candidate.
	SourceAmbiguous
)

// SourceError reports a configuration file that cannot be found, is
// ambiguous or cannot be read. Its fields are those of the error that a
// command reports for it, with the exit class 3 and the code that its
// kind states: config.not_found, config.ambiguous or config.unreadable.
type SourceError struct {
	// Kind states which of the three conditions it is.
	Kind SourceKind
	// Message is one sentence that summarises the error.
	Message string
	// Cause states why it happened.
	Cause string
	// Observed states what was found and what was done.
	Observed string
	// Next is the next action.
	Next string
}

// Error returns the message.
func (e *SourceError) Error() string {
	return e.Message
}

// InvalidError reports a configuration file that was read and is not
// valid. A command reports it with the exit class 3, and with the code
// config.unsupported_version when UnsupportedVersion reports true and
// config.invalid otherwise.
type InvalidError struct {
	// Source is the file concerned.
	Source Source
	// Diagnostics holds every error and warning in the order of the file.
	Diagnostics Diagnostics
	// Partial is the configuration as far as its structure is valid. It
	// is set by Load when the text was read as a document of a supported
	// format version, and nil otherwise. No command acts on it. A command
	// that validates reports every problem of a file in one run: it
	// passes each environment of Partial to Resolve, whose error then
	// holds the further diagnostics of that environment, for the parts
	// whose structure is valid.
	Partial *Config
}

// Error returns the first error of the file and the number of the others.
func (e *InvalidError) Error() string {
	first, more := e.firstError()
	switch more {
	case 0:
		return first.String()
	case 1:
		return first.String() + " (and 1 more error)"
	default:
		return fmt.Sprintf("%s (and %d more errors)", first.String(), more)
	}
}

// UnsupportedVersion reports whether the file is not valid because its
// format version is newer than the versions that this starshift supports.
func (e *InvalidError) UnsupportedVersion() bool {
	first, _ := e.firstError()
	return first.Code == codeUnsupportedVersion
}

// firstError returns the first diagnostic of the severity error and the
// number of further ones.
func (e *InvalidError) firstError() (first Diagnostic, more int) {
	found := false
	for _, d := range e.Diagnostics {
		if d.Severity != SeverityError {
			continue
		}
		if found {
			more++
			continue
		}
		first, found = d, true
	}
	if !found {
		first = Diagnostic{Severity: SeverityError, Code: codeNotValid, File: e.Source.Name, Message: "the configuration is not valid"}
	}
	return first, more
}
