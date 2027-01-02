package cli

import (
	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
)

const (
	commandConfigSchema = commandConfig + " schema"
	optionFormatVersion = "format-version"
)

func configSchemaCommand() command {
	return command{
		name:     commandConfigSchema,
		group:    groupConfiguration,
		purpose:  "Print the JSON Schema of the configuration format",
		synopsis: "starshift config schema [--format-version <n>]",
		description: "Prints the JSON Schema of the configuration format, with which an editor\n" +
			"completes and checks the keys of a configuration file. It holds every\n" +
			"key with its description, type, default and allowed values. It covers\n" +
			"the structure and the types only: whether a file is valid is decided by\n" +
			"\"starshift config validate\". The schema applies to a plain file and to\n" +
			"the output of \"starshift config render\", not to a template file. Every\n" +
			"release publishes it at the address that the schema names, and a file\n" +
			"that \"starshift init\" creates refers to this address. The command reads\n" +
			"no configuration, contacts no server, resolves no secret, runs no hook\n" +
			"and writes no file.",
		options: []option{
			{name: optionFormatVersion, kind: kindValue, value: "n", def: "the newest supported version", meaning: "Version of the configuration format whose schema is printed"},
		},
		payload:        true,
		globalMeanings: map[string]string{optionOutput: "Accept text only: the result is the schema itself, and there is no other form"},
		examples: []string{
			"starshift config schema",
			"starshift config schema --format-version 1",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The schema was printed"},
			{class: exit.Usage, when: "The command line is not valid, or the version of the format is not supported"},
		}, signalClasses("the command")...),
		run: runConfigSchema,
	}
}

// runConfigSchema reads the option of config schema and runs the command,
// whose work the package static does.
func runConfigSchema(a *app, _ *cobra.Command) error {
	versions := static.FormatVersions()
	version := versions[len(versions)-1]
	if values := a.line.given[optionFormatVersion]; len(values) > 0 {
		version = values[0]
	}
	return static.ConfigSchema(a.call(), version)
}
