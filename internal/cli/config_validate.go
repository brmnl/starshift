package cli

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const (
	commandConfigValidate = commandConfig + " validate"
	optionStrict          = "strict"
	optionAllowUnset      = "allow-unset"
)

// schemaConfigValidate identifies the document of the command config
// validate.
const schemaConfigValidate output.Schema = "config-validate/v1"

func configValidateCommand() command {
	return command{
		name:     commandConfigValidate,
		group:    groupConfiguration,
		purpose:  "Check the configuration file",
		synopsis: "starshift config validate [--environment <name>] [--strict] [--allow-unset] [--config <file>] [--output text|json]",
		description: "Runs the static validation of the configuration file and reports every\n" +
			"error and warning with its file, line, column and key path, on standard\n" +
			"error. Without --environment it checks the structure of the whole file\n" +
			"and the effective configuration of every declared environment, or of\n" +
			"default when none is declared; the environment production needs no\n" +
			"selection. With --environment it checks the structure of the whole file\n" +
			"and the effective configuration of that environment only. The command\n" +
			"changes no server and asks for no confirmation. It contacts no server,\n" +
			"resolves no secret, runs no hook and writes no file.",
		options: []option{
			{name: optionStrict, kind: kindSwitch, def: "off", meaning: "Treat warnings as errors"},
			{name: optionAllowUnset, kind: kindSwitch, def: "off", meaning: "Report references to variables that are not set as warnings"},
		},
		globalDefaults: map[string]string{optionEnvironment: "every declared environment"},
		examples: []string{
			"starshift config validate",
			"starshift config validate --environment staging --strict",
			"starshift config validate --config deploy/app.yaml --output json",
		},
		classes: []classNote{
			{class: exit.Success, when: "The configuration is valid"},
			{class: exit.Usage, when: "The command line is not valid, or the environment is not declared"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid; with --strict also when it has a warning"},
		},
		documents: []output.Declaration{{
			Schema:      schemaConfigValidate,
			Description: "The result of the static validation of a configuration file, written for a valid file and for one that is not valid.",
			Type:        reflect.TypeFor[configValidateDocument](),
		}},
		run: runConfigValidate,
	}
}

// diagnosticSeverity is the severity of a diagnostic in a document: error
// or warning. The severities form a closed enumeration.
type diagnosticSeverity string

// The severities of a diagnostic in a document.
const (
	severityError   diagnosticSeverity = "error"
	severityWarning diagnosticSeverity = "warning"
)

// diagnosticSeverities returns every severity of a diagnostic.
func diagnosticSeverities() []diagnosticSeverity {
	return []diagnosticSeverity{severityError, severityWarning}
}

// diagnosticCode is the stable identifier of the rule that a diagnostic
// reports. The codes form an open enumeration: codes are added in any
// release.
type diagnosticCode string

// diagnosticEntry is one diagnostic of the static validation as a document
// writes it. The line format on standard error holds the same content.
type diagnosticEntry struct {
	Severity diagnosticSeverity `json:"severity"`
	Code     diagnosticCode     `json:"code"`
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

// configValidateDocument is the JSON document of the command config
// validate.
type configValidateDocument struct {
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
			Code:        diagnosticCode(d.Code),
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

func runConfigValidate(a *app, cmd *cobra.Command) error {
	strict, err := cmd.Flags().GetBool(optionStrict)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionStrict, err)
	}
	allowUnset, err := cmd.Flags().GetBool(optionAllowUnset)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionAllowUnset, err)
	}

	// A file that is not valid is validated as far as its structure is
	// valid, so that one run reports every problem.
	v := validation{strict: strict}
	var ofFile config.Diagnostics
	cfg, err := a.loadConfiguration(cmd.Context())
	var source *config.SourceError
	var invalid *config.InvalidError
	switch {
	case errors.As(err, &source):
		// The validation could not start.
		return sourceFailure(source)
	case errors.As(err, &invalid):
		v.source, v.unsupportedVersion = invalid.Source, invalid.UnsupportedVersion()
		ofFile = invalid.Diagnostics
		cfg = invalid.Partial
	case err != nil:
		return err
	default:
		v.source = cfg.Source
		ofFile = cfg.Warnings
	}

	reader := &variableReader{lookup: a.lookupEnv}
	var ofEnvironments []config.Diagnostics
	if cfg != nil {
		v.project = cfg.Project
		environments, err := a.environmentsToValidate(cfg, invalid != nil)
		if err != nil {
			return err
		}
		for _, environment := range environments {
			diags, err := cfg.Diagnose(environment, reader.get, allowUnset)
			if errors.As(err, &source) {
				return sourceFailure(source)
			}
			if err != nil {
				return fmt.Errorf("validate the environment %s: %w", environment, err)
			}
			ofEnvironments = append(ofEnvironments, diags)
		}
		v.environments = environments
	}
	v.diags = reader.redact(combineDiagnostics(ofFile, v.environments, ofEnvironments))
	return a.endValidation(v)
}

// environmentsToValidate returns the environments whose effective
// configuration the command validates: the one that --environment names,
// and without the option every declared environment, or default when none
// is declared. production needs no selection here. An environment that is
// named and not declared is a usage error; for a file that is not valid
// the name is not checked, and no environment is validated.
func (a *app) environmentsToValidate(cfg *config.Config, fileIsNotValid bool) ([]string, error) {
	name, given := a.selectedEnvironment()
	if !given {
		if len(cfg.Environments) == 0 {
			return []string{config.DefaultEnvironment}, nil
		}
		return cfg.Environments, nil
	}
	selected, err := namedEnvironment(cfg, name)
	var selection *config.SelectionError
	switch {
	case errors.As(err, &selection) && fileIsNotValid:
		return nil, nil
	case errors.As(err, &selection):
		return nil, unknownEnvironment(selection, a.line.command)
	case err != nil:
		return nil, err
	}
	return []string{selected}, nil
}

// endValidation reports the result of a validation that ran: the
// diagnostics on standard error and, on standard output, the line of a
// valid file or the document of the command. For a file that is not valid
// it reports the error as well and returns it.
func (a *app) endValidation(v validation) error {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(a.inv.Stderr, v.diags)

	errs, warnings := countDiagnostics(v.diags)
	var failure []*exit.StructuredError
	if errs > 0 || (v.strict && warnings > 0) {
		failure = []*exit.StructuredError{invalidFailure(v.source, v.diags, v.environments, v.unsupportedVersion, v.strict)}
		_ = writeErrors(a.inv.Stderr, failure, a.line.synopsis(), a.settings.Color(output.Stderr))
	}

	var written error
	if a.form == outputJSON {
		doc := configValidateDocument{
			Document:     a.newDocument(schemaConfigValidate, a.line.command, failure),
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
		written = output.WriteDocument(a.inv.Stdout, doc)
	} else if len(failure) == 0 {
		_, written = fmt.Fprintf(a.inv.Stdout, "Configuration valid: %s (project %s; environments: %s)\n",
			v.source.Name, v.project, strings.Join(v.environments, ", "))
	}
	if len(failure) > 0 {
		// The exit class of the error stands, whether or not the document
		// could be written.
		return &reportedError{err: failure[0]}
	}
	if written != nil {
		return fmt.Errorf("write the result of the validation: %w", written)
	}
	return nil
}
