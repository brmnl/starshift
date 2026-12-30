# Error codes

Every error that `starshift` reports carries a code of the form `<area>.<condition>` ([15-cli-and-output.md](../spec/15-cli-and-output.md), CLI-030, CLI-031). A code identifies one condition. It never changes its meaning and never moves to another exit class; new codes can be added in any release. A program decides by the exit class ([00-overview.md](../spec/00-overview.md), section 7) and may use the code for finer distinctions.

This list holds every code that this version of `starshift` can report, each with the exit class that the error leads to on its own. It is written from the declaration in `internal/exit/codes.go` and is not changed by hand: `go test ./internal/exit -update` writes it again, and a test fails when the two differ.

| Code | Exit class | Meaning | Typical next action |
|---|---|---|---|
| `config.invalid` | 3 | The configuration is not valid | Correct the configuration and check it with `starshift config validate` |
| `internal.unexpected` | 1 or 5 | An internal error occurred. The class is 1 when no server was changed before it | Run the command again. If the error persists, report it with the output of `starshift version` |
| `runtime.directory` | 4 | The private directory of the invocation on the operator machine could not be created or used, or the folder of `starshift` that holds it grants access to the group or to others | Set the mode of the named folder to 0700, or make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to |
| `ssh.client_missing` | 4 | No `ssh` program was found through the absolute entries of `PATH` | Install the OpenSSH client, version 8.9 or later, or add its folder to `PATH` |
| `ssh.client_unsupported` | 4 | The `ssh` program is not the OpenSSH client, is older than version 8.9 or reports no version | Install the OpenSSH client, version 8.9 or later, and place its folder first in `PATH` |
| `ssh.shared_address` | 4 | Two servers that the command contacts have the same address, so their connection settings cannot be kept apart | Limit the command with `--servers` to one of the two servers |
| `state.unsupported_format` | 4 | The state directory of a server has a format that this version of `starshift` does not support | Run the command with the version of `starshift` that the message names, or a later one |
| `usage.conflicting_options` | 2 | Two options contradict each other, or an option that takes one value was given more than once with different values | Give one of the options, or give the option once |
| `usage.invalid_environment_variable` | 2 | A recognised environment variable has a value that is not valid | Set the variable to a valid value, or unset it |
| `usage.invalid_value` | 2 | The value of an option is missing or not valid, a switch was given a value, or the command line holds an argument that the command does not take | Correct the value as the help of the command states |
| `usage.option_not_applicable` | 2 | A global option was given to a command that does not accept it | Leave the option out; the help of the command lists the global options that apply |
| `usage.unknown_command` | 2 | The command line names no command, or its first word is not a command | Choose a command from the overview of `starshift --help` |
| `usage.unknown_option` | 2 | The command line holds an option that the command does not have, or an option of a command before the name of the command | Choose an option from the help of the command |
