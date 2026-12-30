package static

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

// SchemaConfigValidate identifies the document of the command config
// validate.
const SchemaConfigValidate output.Schema = "config-validate/v1"

// DiagnosticSeverity is the severity of a diagnostic in a document: error
// or warning. The severities form a closed enumeration.
type DiagnosticSeverity string

// The severities of a diagnostic in a document.
const (
	severityError   DiagnosticSeverity = "error"
	severityWarning DiagnosticSeverity = "warning"
)

// DiagnosticSeverities returns every severity of a diagnostic.
func DiagnosticSeverities() []DiagnosticSeverity {
	return []DiagnosticSeverity{severityError, severityWarning}
}

// DiagnosticCode is the stable identifier of the rule that a diagnostic
// reports. The codes form an open enumeration: codes are added in any
// release.
type DiagnosticCode string

// diagnosticEntry is one diagnostic of the static validation as a document
// writes it. The line format on standard error holds the same content.
type diagnosticEntry struct {
	Severity DiagnosticSeverity `json:"severity"`
	Code     DiagnosticCode     `json:"code"`
	// File is the path of the configuration file, relative to the current
	// working directory.
	File string `json:"file"`
	// Line and Column are null for a diagnostic without a position.
	Line   *int `json:"line"`
	Column *int `json:"column"`
	// Path is the key path, or null for a diagnostic that concerns no key.
	Path *string `json:"path"`
	// Environment names the environment whose entry holds the value, or is
	// null for a value of the base configuration.
	Environment *string `json:"environment"`
	Message     string  `json:"message"`
	Hint        *string `json:"hint"`
}

// ConfigValidateDocument is the JSON document of the command config
// validate.
type ConfigValidateDocument struct {
	output.Document
	Valid bool `json:"valid"`
	// File is the path of the configuration file as diagnostics show it.
	File     string `json:"file"`
	Template bool   `json:"template"`
	// Environments holds the names of the environments whose effective
	// configuration was validated. It is empty when the file could not be
	// read as a configuration, because no environment is validated then.
	Environments []string          `json:"environments"`
	Diagnostics  []diagnosticEntry `json:"diagnostics"`
}

// entriesOf returns diagnostics as a document writes them.
func entriesOf(diags config.Diagnostics) []diagnosticEntry {
	entries := make([]diagnosticEntry, 0, len(diags))
	for _, d := range diags {
		entry := diagnosticEntry{
			Severity:    severityWarning,
			Code:        DiagnosticCode(d.Code),
			File:        d.File,
			Path:        output.Optional(d.Path),
			Environment: output.Optional(d.Environment),
			Message:     d.Message,
			Hint:        output.Optional(d.Hint),
		}
		if d.Severity == config.SeverityError {
			entry.Severity = severityError
		}
		if d.Line > 0 {
			entry.Line = &d.Line
		}
		if d.Line > 0 && d.Column > 0 {
			entry.Column = &d.Column
		}
		entries = append(entries, entry)
	}
	return entries
}

// validation is the result of the static validation of one file.
type validation struct {
	source config.Source
	// project is the project name. It is empty when it could not be
	// determined.
	project string
	// environments holds the names of the validated environments. For a
	// file that is not valid they were validated as far as the structure
	// of the file is valid.
	environments []string
	diags        config.Diagnostics
	// unsupportedVersion states that the file has a format version that
	// this version of starshift does not read.
	unsupportedVersion bool
	strict             bool
}

// ConfigValidate runs the command config validate: the static validation
// of the configuration file. With strict, a warning counts as an error,
// and with allowUnset a reference to a variable that is not set is a
// warning.
//
// For a file that is not valid, the command reports the error itself, on
// standard error and with JSON output in its document, and returns it as
// reported. Every other failure is returned as err, for the command line
// to report.
func ConfigValidate(ctx context.Context, c *Call, strict, allowUnset bool) (reported *exit.StructuredError, err error) {
	// A file that is not valid is validated as far as its structure is
	// valid, so that one run reports every problem.
	v := validation{strict: strict}
	var ofFile config.Diagnostics
	cfg, err := c.loadConfiguration(ctx)
	var source *config.SourceError
	var invalid *config.InvalidError
	switch {
	case errors.As(err, &source):
		// The validation could not start.
		return nil, sourceFailure(source)
	case errors.As(err, &invalid):
		v.source, v.unsupportedVersion = invalid.Source, invalid.UnsupportedVersion()
		ofFile = invalid.Diagnostics
		cfg = invalid.Partial
	case err != nil:
		return nil, err
	default:
		v.source = cfg.Source
		ofFile = cfg.Warnings
	}

	reader := &variableReader{lookup: c.LookupEnv}
	var ofEnvironments []config.Diagnostics
	if cfg != nil {
		v.project = cfg.Project
		environments, err := c.environmentsToValidate(cfg, invalid != nil)
		if err != nil {
			return nil, err
		}
		for _, environment := range environments {
			diags, err := cfg.Diagnose(environment, reader.get, allowUnset)
			if errors.As(err, &source) {
				return nil, sourceFailure(source)
			}
			if err != nil {
				return nil, fmt.Errorf("validate the environment %s: %w", environment, err)
			}
			ofEnvironments = append(ofEnvironments, diags)
		}
		v.environments = environments
	}
	v.diags = reader.redact(combineDiagnostics(ofFile, v.environments, ofEnvironments))
	return c.endValidation(v)
}

// environmentsToValidate returns the environments whose effective
// configuration the command validates: the one that --environment names,
// and without the option every declared environment, or default when none
// is declared. production needs no selection here. An environment that is
// named and not declared is a usage error; for a file that is not valid
// the name is not checked, and no environment is validated.
func (c *Call) environmentsToValidate(cfg *config.Config, fileIsNotValid bool) ([]string, error) {
	if !c.EnvironmentGiven {
		if len(cfg.Environments) == 0 {
			return []string{config.DefaultEnvironment}, nil
		}
		return cfg.Environments, nil
	}
	selected, err := namedEnvironment(cfg, c.Environment)
	var selection *config.SelectionError
	switch {
	case errors.As(err, &selection) && fileIsNotValid:
		return nil, nil
	case errors.As(err, &selection):
		return nil, c.unknownEnvironment(selection)
	case err != nil:
		return nil, err
	}
	return []string{selected}, nil
}

// endValidation reports the result of a validation that ran: the
// diagnostics on standard error and, on standard output, the line of a
// valid file or the document of the command. For a file that is not valid
// it reports the error as well and returns it as reported.
func (c *Call) endValidation(v validation) (reported *exit.StructuredError, err error) {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(c.Stderr, v.diags)

	errs, warnings := countDiagnostics(v.diags)
	var failure []*exit.StructuredError
	if errs > 0 || (v.strict && warnings > 0) {
		failure = []*exit.StructuredError{invalidFailure(v.source, v.diags, v.environments, v.unsupportedVersion, v.strict)}
		c.WriteErrors(failure)
	}

	var written error
	if c.JSON {
		doc := ConfigValidateDocument{
			Document:     c.Document(SchemaConfigValidate, failure),
			Valid:        len(failure) == 0,
			File:         v.source.Name,
			Template:     v.source.Template,
			Environments: append([]string{}, v.environments...),
			Diagnostics:  entriesOf(v.diags),
		}
		doc.Project = output.Optional(v.project)
		if len(v.environments) == 1 {
			doc.Environment = output.Optional(v.environments[0])
		}
		written = output.WriteDocument(c.Stdout, doc)
	} else if len(failure) == 0 {
		_, written = fmt.Fprintf(c.Stdout, "Configuration valid: %s (project %s; environments: %s)\n",
			v.source.Name, v.project, strings.Join(v.environments, ", "))
	}
	if len(failure) > 0 {
		// The exit class of the error stands, whether or not the document
		// could be written.
		return failure[0], nil
	}
	if written != nil {
		return nil, fmt.Errorf("write the result of the validation: %w", written)
	}
	return nil, nil
}
