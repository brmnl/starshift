package cli

import (
	"github.com/spf13/cobra"

	"github.com/brmnl/starshift/internal/cli/static"
	"github.com/brmnl/starshift/internal/exit"
)

const commandCompletion = "completion"

func completionCommand() command {
	return command{
		name:     commandCompletion,
		group:    groupTool,
		purpose:  "Print a completion script for a shell",
		synopsis: "starshift completion bash|zsh|fish",
		description: "Writes the completion script of bash, zsh or fish to standard output. With\n" +
			"the script loaded, the shell completes commands and subcommands, the\n" +
			"options of the command being typed, the fixed values of options such as\n" +
			"text and json for --output, the names of environments, servers, services\n" +
			"and tasks of the configuration file, and file paths for options that take\n" +
			"a path. The configuration file is the one that --config on the command\n" +
			"line or STARSHIFT_CONFIG names, otherwise the one in the current\n" +
			"directory; a file that is missing or not valid gives no names. The script\n" +
			"asks starshift for the candidates of each word, which contacts nothing,\n" +
			"resolves no secret, runs no hook or alias, takes no lock and writes no\n" +
			"file. The command changes no server and asks for no confirmation. It\n" +
			"changes no start-up file of a shell: the examples show where to keep the\n" +
			"script.",
		maxArguments:   1,
		payload:        true,
		globalMeanings: map[string]string{optionOutput: "Accept text only: the result is the script itself, and there is no JSON form"},
		examples: []string{
			"starshift completion bash > ~/.local/share/bash-completion/completions/starshift",
			"starshift completion zsh > \"${fpath[1]}/_starshift\"",
			"starshift completion fish > ~/.config/fish/completions/starshift.fish",
		},
		classes: append([]classNote{
			{class: exit.Success, when: "The script was printed"},
			{class: exit.Usage, when: "The command line is not valid, or it names no shell or another shell"},
		}, signalClasses("the command")...),
		run: runCompletion,
	}
}

// runCompletion runs the command completion, whose work the package static
// does.
func runCompletion(a *app, _ *cobra.Command) error {
	return static.Completion(a.call())
}
