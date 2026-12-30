package cli

import (
	"reflect"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const commandConfigShow = commandConfig + " show"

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
		classes: append([]classNote{
			{class: exit.Success, when: "The configuration was printed"},
			{class: exit.Usage, when: "The command line is not valid, no environment is selected where one is required, the environment is not declared, or the key path does not exist"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, or it is not valid"},
		}, signalClasses("the command")...),
		documents: []output.Declaration{{
			Schema:      static.SchemaConfigShow,
			Description: "The effective configuration of one environment, or the part of it at a key path.",
			Type:        reflect.TypeFor[static.ConfigShowDocument](),
		}},
		run: runConfigShow,
	}
}

// runConfigShow runs the command config show, whose work the package
// static does.
func runConfigShow(a *app, cmd *cobra.Command) error {
	return static.ConfigShow(cmd.Context(), a.call())
}
