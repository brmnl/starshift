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
	commandVersion = "version"
	optionShort    = "short"
)

func versionCommand() command {
	return command{
		name:     commandVersion,
		group:    groupTool,
		purpose:  "Print version information",
		synopsis: "starshift version [--short] [--output text|json]",
		description: "Prints the version of the program, the revision and commit time of its\n" +
			"source, its platform, the formats and schemas that it supports, and the\n" +
			"versions of the components on servers that it requires. The command\n" +
			"changes no server and asks for no confirmation. It reads no configuration,\n" +
			"writes no file and contacts nothing.",
		options: []option{
			{name: optionShort, kind: kindSwitch, def: "off", meaning: "Print only the version number"},
		},
		examples: []string{"starshift version", "starshift version --short", "starshift version --output json"},
		classes: append([]classNote{
			{class: exit.Success, when: "The information was printed"},
			{class: exit.Usage, when: "The command line is not valid"},
		}, signalClasses("the command")...),
		documents: []output.Declaration{{
			Schema:      static.SchemaVersion,
			Description: "What the command version reports about the program itself.",
			Type:        reflect.TypeFor[static.VersionDocument](),
		}},
		run: runVersion,
	}
}

// runVersion reads the options of version and runs the command, whose
// work the package static does.
func runVersion(a *app, cmd *cobra.Command) error {
	short, err := cmd.Flags().GetBool(optionShort)
	if err != nil {
		return fmt.Errorf("read the option --%s: %w", optionShort, err)
	}
	// The typed --short takes precedence over JSON output that only the
	// environment variable selects. With a typed --output json the two
	// contradict each other.
	if _, typed := a.typedOutput(); short && typed && a.form == outputJSON {
		return conflictingOptions(a.line.command, "--short and --output json contradict each other",
			"--short prints the version number alone, and --output json prints one JSON document")
	}
	return static.Version(a.call(), short, schemas())
}
