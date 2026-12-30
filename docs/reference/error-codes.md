# Error codes

Every error that `starshift` reports carries a code of the form `<area>.<condition>` ([15-cli-and-output.md](../spec/15-cli-and-output.md), CLI-030, CLI-031). A code identifies one condition. It never changes its meaning and never moves to another exit class; new codes can be added in any release. A program decides by the exit class ([00-overview.md](../spec/00-overview.md), section 7) and may use the code for finer distinctions.

This list holds every code that this version of `starshift` can report, each with the exit class that the error leads to on its own. It is written from the declaration in `internal/exit/codes.go` and is not changed by hand: `go test ./internal/exit -update` writes it again, and a test fails when the two differ.

| Code | Exit class | Meaning | Typical next action |
|---|---|---|---|
| `config.invalid` | 3 | The configuration file cannot be found, is ambiguous or cannot be read, or the configuration is not valid | Correct the configuration and check it with `starshift config validate` |
| `config.unsupported_version` | 3 | The format version of the configuration is newer than the versions that this version of `starshift` reads | Use a version of `starshift` that reads the format version |
| `internal.unexpected` | 1 or 5 | An internal error occurred. The class is 1 when no server was changed before it | Run the command again. If the error persists, report it with the output of `starshift version` |
| `lock.change_in_progress` | 4 | A lock could not be taken, because a file change of an earlier operation was still in progress on a server after `60s` | Run the command again. If it is refused again, look on the server for the process that holds the step lock |
| `lock.frozen` | 4 | A freeze of the project and environment, or of the whole server, refuses every command that takes a lock | Remove the freeze with `starshift lock unfreeze` when its reason has ended |
| `lock.held` | 4 | Another operation holds the lock of the project and environment, or the server-wide lock, on a server | Run the command again when the operation has ended, or let it wait with `--lock-wait`; `starshift lock status` shows the holder |
| `lock.session_failed` | 4 | The session that takes a lock on a server could not be started or failed before it held the lock | Check the server with `starshift server check` |
| `runtime.directory` | 4 | The private directory of the invocation on the operator machine could not be created or used, or the folder of `starshift` that holds it grants access to the group or to others | Set the mode of the named folder to 0700, or make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to |
| `ssh.authentication` | 4 | A server accepted none of the identities that the OpenSSH client offered, or none could be offered. Only public key authentication is used | Make sure that the account exists on the server and accepts a key that the client can offer |
| `ssh.client_missing` | 4 | No `ssh` program was found through the absolute entries of `PATH` | Install the OpenSSH client, version 8.9 or later, or add its folder to `PATH` |
| `ssh.client_unsupported` | 4 | The `ssh` program is not the OpenSSH client, is older than version 8.9 or reports no version | Install the OpenSSH client, version 8.9 or later, and place its folder first in `PATH` |
| `ssh.closed_early` | 4 | On every attempt the other side closed the connection before the SSH identification exchange completed | Check the SSH service of the server and its limits for new connections, then run the command again |
| `ssh.connection_lost` | 4 or 5 | An established connection to a server ended. The class is 4 while nothing was changed on the server, and 5 afterwards | See what the server holds with `starshift status`; after a change that was in progress, complete it with `starshift recover` |
| `ssh.control_socket` | 4 | The control socket of the shared connection to a server could not be created in the runtime directory | Make sure that `XDG_RUNTIME_DIR` or the temporary directory of the system can be written to |
| `ssh.host_key_changed` | 4 | A server presented a host key that differs from every key recorded for it | Obtain the fingerprint of the new key through a trusted channel, then record the key with `starshift server trust --replace` |
| `ssh.host_key_revoked` | 4 | A server presented a host key that a trust source marks as revoked | Replace the host key of the server, or correct the line that revokes it |
| `ssh.host_key_unknown` | 4 | A server presented a host key that no trust source holds | Compare the fingerprint with a value obtained through a trusted channel, then record the key with `starshift server trust` |
| `ssh.name_temporary` | 4 | The resolution of the name of a server failed temporarily on every attempt | Check the name resolution of the operator machine, then run the command again |
| `ssh.name_unresolved` | 4 | The name of a server does not exist | Correct `host` of the server in the configuration |
| `ssh.refused` | 4 | A server refused the connection on every attempt | Check that the SSH service of the server runs and that `port` names its port |
| `ssh.session_limit` | 4 | A server refused a session of the shared connection, although `starshift` opens at most 8 at the same time | Set `MaxSessions` of the SSH service of the server to 8 or more |
| `ssh.shared_address` | 4 | Two servers that the command contacts have the same address, so their connection settings cannot be kept apart | Limit the command with `--servers` to one of the two servers |
| `ssh.timeout` | 4 | The connection to a server timed out on every attempt, or the authentication did not complete within its time limit | Check that the server can be reached, or give `--connect-timeout` a longer duration |
| `ssh.unclassified` | 4 | The OpenSSH client failed for a reason that `starshift` does not recognise | Read the text of the client in the error, and check the server with `starshift server check` |
| `ssh.unreachable` | 4 | No route leads to a server, or its address family is not available on the operator machine | Check the network of the operator machine and the address of the server |
| `state.unsupported_format` | 4 | The state directory of a server has a format that this version of `starshift` does not support | Run the command with the version of `starshift` that the message names, or a later one |
| `timeout.invocation` | 1 or 5 or 6 | The limit of `--timeout` for the work of the invocation was reached. The class follows from what was changed before | Run the command again with a longer `--timeout`, after `starshift status` where servers were changed |
| `trust.file` | 4 | The file `.starshift/known_hosts` of the project, its folder or its lock file cannot be read or written, or is not a regular file below the project root | Make sure that the folder `.starshift` of the project can be written to and that `known_hosts` and `trust.lock` in it are regular files |
| `trust.lock` | 4 | The lock on `.starshift/trust.lock` was not obtained within 30s, because another invocation was recording trust in the same project. Nothing was recorded | Run the command again when the other invocation has ended |
| `usage.conflicting_options` | 2 | Two options contradict each other, or an option that takes one value was given more than once with different values | Give one of the options, or give the option once |
| `usage.environment_required` | 2 | No environment is selected, and the configuration declares more than one environment or the environment `production` | Select an environment with `--environment`; the message lists the declared ones |
| `usage.invalid_environment_variable` | 2 | A recognised environment variable has a value that is not valid | Set the variable to a valid value, or unset it |
| `usage.invalid_value` | 2 | The value of an option is missing or not valid, a switch was given a value, or the command line holds an argument that the command does not take or that names nothing, such as a key path that does not exist | Correct the value as the help of the command states |
| `usage.option_not_applicable` | 2 | A global option was given to a command that does not accept it | Leave the option out; the help of the command lists the global options that apply |
| `usage.unknown_command` | 2 | The command line names no command, its first word is not a command, or a command that has subcommands is followed by none of them | Choose a command from the overview of `starshift --help`, or a subcommand from the help of its command |
| `usage.unknown_environment` | 2 | The environment that `--environment` names is not declared in the configuration | Name a declared environment; the message lists them |
| `usage.unknown_option` | 2 | The command line holds an option that the command does not have, or an option of a command before the name of the command | Choose an option from the help of the command |
