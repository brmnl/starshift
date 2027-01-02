package cli

import (
	"reflect"

	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
	"github.com/brmnl/starshift/internal/output"
)

const (
	commandInit   = "init"
	optionProject = "project"
	optionAddress = "address"
	optionImage   = "image"
)

func initCommand() command {
	return command{
		name:     commandInit,
		group:    groupEveryday,
		purpose:  "Create a starter configuration file",
		synopsis: "starshift init [--project <name>] [--address <address>] [--image <repository>] [--config <file>] [--output text|json]",
		description: "Creates a configuration file with the project name, one entry for each\n" +
			"address and one service web, and writes nothing else. It derives the\n" +
			"project name from the name of the current directory and looks whether\n" +
			"the directory of the new file holds a Dockerfile; the output states\n" +
			"where each value came from and what is left to fill in. It adds no\n" +
			"route, no published port and no readiness check, so nothing becomes\n" +
			"reachable. An existing configuration file is never overwritten. The\n" +
			"command changes no server and asks for no confirmation. It contacts no\n" +
			"server and runs nothing of the project.",
		options: []option{
			{name: optionProject, kind: kindValue, value: "name", def: "derived from the name of the current directory", meaning: "Set the project name"},
			{name: optionAddress, kind: kindList, value: "address", def: "none", meaning: "Add a server with that address; may be repeated"},
			{name: optionImage, kind: kindValue, value: "repository", def: "none", meaning: "Set the repository of the image, without a tag"},
		},
		globalDefaults: map[string]string{optionConfig: "STARSHIFT_CONFIG, otherwise starshift.yaml"},
		globalMeanings: map[string]string{optionConfig: "Name the file to create; the name must not end in .tmpl"},
		examples: []string{
			"starshift init",
			"starshift init --address 192.0.2.10 --image registry.example.com/myapp",
			"starshift init --project myapp --config deploy/app.yaml",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The file was created"},
			{class: exit.Failed, when: "The file could not be written, or it was created and the result could not be written"},
			{class: exit.Usage, when: "The command line is not valid, or no project name results from the name of the current directory"},
			{class: exit.Refused, when: "A configuration file exists already; nothing was written"},
		}, signalClasses("the command")...),
		documents: []output.Declaration{{
			Schema:      static.SchemaInit,
			Description: "The configuration file that the command init created, with the source of each value.",
			Type:        reflect.TypeFor[static.InitDocument](),
		}},
		run: runInit,
	}
}

// runInit reads the options of init and runs the command, whose work the
// package static does.
func runInit(a *app, cmd *cobra.Command) error {
	given := func(name string) *string {
		if values := a.line.given[name]; len(values) > 0 {
			return &values[0]
		}
		return nil
	}
	created, err := static.Init(cmd.Context(), a.call(), static.InitOptions{
		Project:   given(optionProject),
		Addresses: a.line.list(optionAddress),
		Image:     given(optionImage),
	})
	if created != "" {
		a.stands(standing{
			observed: "the configuration file " + created + " was created, and nothing else was changed",
			next: []exit.Action{{
				Action:  "correct the cause, for example a full disk; the file is complete and the command is not to be repeated. Check the file",
				Command: output.CommandLine([]string{"starshift", "config", "validate", "--config", created}),
			}},
		})
	}
	return err
}
