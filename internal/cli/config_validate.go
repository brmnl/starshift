package cli

import (
	"fmt"
	"reflect"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const (
	commandConfigValidate = commandConfig + " validate"
	optionStrict          = "strict"
	optionAllowUnset      = "allow-unset"
)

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
		classes: append([]classNote{
			{class: exit.Success, when: "The configuration is valid"},
			{class: exit.Usage, when: "The command line is not valid, or the environment is not declared"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid; with --strict also when it has a warning"},
		}, signalClasses("the command")...),
		documents: []output.Declaration{{
			Schema:      static.SchemaConfigValidate,
			Description: "The result of the static validation of a configuration file, written for a valid file and for one that is not valid.",
			Type:        reflect.TypeFor[static.ConfigValidateDocument](),
		}},
		run: runConfigValidate,
	}
}

// runConfigValidate reads the options of config validate and runs the
// command, whose work the package static does.
func runConfigValidate(a *app, cmd *cobra.Command) error {
	strict, err := cmd.Flags().GetBool(optionStrict)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionStrict, err)
	}
	allowUnset, err := cmd.Flags().GetBool(optionAllowUnset)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionAllowUnset, err)
	}
	reported, err := static.ConfigValidate(cmd.Context(), a.call(), strict, allowUnset)
	if reported != nil {
		return &reportedError{err: reported}
	}
	return err
}
