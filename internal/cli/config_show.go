package cli

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/config"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const commandConfigShow = commandConfig + " show"

// schemaConfigShow identifies the document of the command config show.
const schemaConfigShow output.Schema = "config-show/v1"

func configShowCommand() command {
	return command{
		name:     commandConfigShow,
		group:    groupConfiguration,
		purpose:  "Print the effective configuration",
		synopsis: "starshift config show [<key-path>] [--environment <name>] [--config <file>] [--output text|json]",
		description: "Prints the effective configuration of the selected environment as YAML:\n" +
			"the base configuration with the entry of the environment merged over it\n" +
			"and the variable references replaced. Comment lines before it state the\n" +
			"project, the environment and the configuration file. With <key-path>,\n" +
			"such as services.web or services.web.command[0], only that part is\n" +
			"printed. A secret is shown as a reference and is never resolved. A value\n" +
			"under a sensitive name, a value that holds a variable with a sensitive\n" +
			"name and the password of a URL are printed as [redacted]; no option\n" +
			"turns this off. The output is not guaranteed to be accepted as a\n" +
			"configuration file. The command changes no server and asks for no\n" +
			"confirmation. It contacts no server, resolves no secret, runs no hook\n" +
			"and writes no file.",
		maxArguments: 1,
		examples: []string{
			"starshift config show",
			"starshift config show services.web --environment staging",
			"starshift config show --environment production --output json",
		},
		classes: []classNote{
			{class: exit.Success, when: "The configuration was printed"},
			{class: exit.Usage, when: "The command line is not valid, no environment is selected where one is required, the environment is not declared, or the key path does not exist"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
		},
		documents: []output.Declaration{{
			Schema:      schemaConfigShow,
			Description: "The effective configuration of one environment, or the part of it at a key path.",
			Type:        reflect.TypeFor[configShowDocument](),
		}},
		run: runConfigShow,
	}
}

// configShowDocument is the JSON document of the command config show.
type configShowDocument struct {
	output.Document
	// File is the path of the configuration file as diagnostics show it.
	File     string `json:"file"`
	Template bool   `json:"template"`
	// Config is the effective configuration as a JSON object, or the part
	// of it at the key path that the command line names.
	Config shownJSON `json:"config"`
}

// environmentRequired returns the usage error of a command without
// --environment where the configuration requires a selection.
func environmentRequired(e *config.SelectionError, cmd *command) *exit.StructuredError {
	return &exit.StructuredError{
		Class:    exit.Usage,
		Code:     exit.UsageEnvironmentRequired,
		Message:  e.Message,
		Cause:    e.Cause,
		Observed: e.Observed,
		Next:     append([]exit.Action{{Action: e.Next}}, helpOf(cmd)...),
	}
}

// unknownKeyPath returns the usage error of a key path that names no part
// of the effective configuration.
func unknownKeyPath(path, environment string, cmd *command) *exit.StructuredError {
	return &exit.StructuredError{
		Class:   exit.Usage,
		Code:    exit.UsageInvalidValue,
		Message: fmt.Sprintf("%s is not a key path of the effective configuration", quote(path)),
		Cause: fmt.Sprintf("the effective configuration of the environment %s holds no value at that key path; "+
			"a key path is written like services.web.command[0]", environment),
		Observed: "the configuration was loaded and nothing was printed; no server was contacted and nothing was changed",
		Next: append([]exit.Action{{
			Action:  "print the whole effective configuration to see its key paths",
			Command: "starshift config show",
		}}, helpOf(cmd)...),
	}
}

// invalidConfiguration reports the diagnostics of a configuration that is
// not valid on standard error, and returns the error with which a command
// that needs a valid configuration ends. environment is the environment
// whose effective configuration was validated, or empty when the file
// gave none.
func (a *app) invalidConfiguration(source config.Source, diags config.Diagnostics, environment string, unsupportedVersion bool) error {
	// Standard error is the last place to report to: a failure to write
	// there cannot be reported anywhere.
	_ = writeDiagnostics(a.inv.Stderr, diags)
	var validated []string
	if environment != "" {
		validated = []string{environment}
	}
	return invalidFailure(source, diags, validated, unsupportedVersion, false)
}

// everyDiagnostic returns the diagnostics of a file that is not valid
// together with those of the environment that the command would act on,
// as far as the structure of the file is valid, so that one run reports
// every problem. It returns that environment as well. Where the file gives
// no such environment, the diagnostics are those of the file, and the
// environment is empty.
func (a *app) everyDiagnostic(invalid *config.InvalidError) (diags config.Diagnostics, environment string) {
	if invalid.Partial == nil {
		return invalid.Diagnostics, ""
	}
	environment, err := a.selectEnvironment(invalid.Partial)
	if err != nil {
		return invalid.Diagnostics, ""
	}
	reader := &variableReader{lookup: a.lookupEnv}
	var further *config.InvalidError
	if _, err := invalid.Partial.Resolve(environment, reader.get); !errors.As(err, &further) {
		return invalid.Diagnostics, ""
	}
	return reader.redact(mergeDiagnostics(invalid.Diagnostics, further.Diagnostics)), environment
}

// selectEnvironment returns the environment that a command acts on: the
// one that --environment names, or without the option the one that the
// configuration gives. An error is the usage error of a selection that
// gives none.
func (a *app) selectEnvironment(cfg *config.Config) (string, error) {
	name, given := a.selectedEnvironment()
	var environment string
	var err error
	if given {
		environment, err = namedEnvironment(cfg, name)
	} else {
		environment, err = cfg.Select("")
	}
	var selection *config.SelectionError
	switch {
	case errors.As(err, &selection) && given:
		return "", unknownEnvironment(selection, a.line.command)
	case errors.As(err, &selection):
		return "", environmentRequired(selection, a.line.command)
	}
	return environment, err
}

func runConfigShow(a *app, cmd *cobra.Command) error {
	cfg, err := a.loadConfiguration(cmd.Context())
	var source *config.SourceError
	var invalid *config.InvalidError
	switch {
	case errors.As(err, &source):
		return sourceFailure(source)
	case errors.As(err, &invalid):
		diags, validated := a.everyDiagnostic(invalid)
		return a.invalidConfiguration(invalid.Source, diags, validated, invalid.UnsupportedVersion())
	case err != nil:
		return err
	}
	environment, err := a.selectEnvironment(cfg)
	if err != nil {
		return err
	}

	reader := &variableReader{lookup: a.lookupEnv}
	effective, err := cfg.Resolve(environment, reader.get)
	switch {
	case errors.As(err, &invalid):
		diags := reader.redact(mergeDiagnostics(cfg.Warnings, invalid.Diagnostics))
		return a.invalidConfiguration(invalid.Source, diags, environment, invalid.UnsupportedVersion())
	case errors.As(err, &source):
		return sourceFailure(source)
	case err != nil:
		return fmt.Errorf("resolve the environment %s: %w", environment, err)
	}
	warnings := reader.redact(mergeDiagnostics(cfg.Warnings, effective.Warnings))

	shown := cfg.Display(effective)
	path := ""
	if len(a.line.arguments) > 0 {
		path = a.line.arguments[0]
		part, found := shown.Lookup(path)
		if !found || path == "" {
			return unknownKeyPath(path, environment, a.line.command)
		}
		shown = part
	}

	// The warnings of the configuration are printed once, on standard
	// error, which is the last place to report to.
	_ = writeDiagnostics(a.inv.Stderr, warnings)

	if a.form == outputJSON {
		doc := configShowDocument{
			Document: a.newDocument(schemaConfigShow, a.line.command, nil),
			File:     cfg.Source.Name,
			Template: cfg.Source.Template,
			Config:   shownJSON{value: shown},
		}
		doc.Project = output.Optional(cfg.Project)
		doc.Environment = output.Optional(environment)
		for _, d := range warnings {
			doc.Warnings = append(doc.Warnings, output.WarningEntry{
				Code:    output.WarningCode(d.Code),
				Message: d.String(),
				Scope:   output.ScopeOf(exit.Scope{}),
			})
		}
		return output.WriteDocument(a.inv.Stdout, doc)
	}

	p := &printer{w: a.inv.Stdout}
	p.printf("# Project: %s\n", yamlString(cfg.Project))
	p.printf("# Environment: %s\n", yamlString(environment))
	p.printf("# Configuration file: %s\n", yamlString(cfg.Source.Name))
	if path != "" {
		p.printf("# Key path: %s\n", yamlString(path))
	}
	writeYAML(p, shown)
	if p.err != nil {
		return fmt.Errorf("write the effective configuration: %w", p.err)
	}
	return nil
}
