package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
)

const (
	commandConfigRender = commandConfig + " render"
	optionLineNumbers   = "line-numbers"
)

func configRenderCommand() command {
	return command{
		name:     commandConfigRender,
		group:    groupConfiguration,
		purpose:  "Print the YAML text of the configuration",
		synopsis: "starshift config render [--line-numbers] [--config <file>]",
		description: "Prints the YAML text that starshift parses: the rendered output of a\n" +
			"template file, whose name ends in .tmpl, or the content of a plain file.\n" +
			"The text is printed unchanged: nothing is validated, no reference to a\n" +
			"variable is replaced, and nothing is redacted, so a value that the\n" +
			"template read from the environment is shown. With --line-numbers each\n" +
			"line starts with its number, as the diagnostics about a template file\n" +
			"count the lines. The command changes no server and asks for no\n" +
			"confirmation. It contacts no server, resolves no secret, runs no hook\n" +
			"and writes no file.",
		options: []option{
			{name: optionLineNumbers, kind: kindSwitch, def: "off", meaning: "Prefix each line with its number in the rendered output"},
		},
		payload:        true,
		globalMeanings: map[string]string{optionOutput: "Accept text only: the result is the text itself, and there is no JSON form"},
		examples: []string{
			"starshift config render",
			"starshift config render --line-numbers",
			"starshift config render --config deploy/app.yaml.tmpl",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The text was printed"},
			{class: exit.Usage, when: "The command line is not valid"},
			{class: exit.InvalidConfiguration, when: "The configuration file cannot be found or read, a limit is exceeded, or the template has an error; nothing is then written to standard output"},
		}, signalClasses("the command")...),
		run: runConfigRender,
	}
}

// runConfigRender reads the option of config render and runs the command,
// whose work the package static does.
func runConfigRender(a *app, cmd *cobra.Command) error {
	lineNumbers, err := cmd.Flags().GetBool(optionLineNumbers)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionLineNumbers, err)
	}
	return static.ConfigRender(cmd.Context(), a.call(), lineNumbers)
}
