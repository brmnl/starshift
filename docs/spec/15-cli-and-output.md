# 15. Command line and output

This document defines what all commands of `starshift` share: the syntax of the command line, global options, input variables, confirmation, output and its stability, the application and precedence of exit classes, errors, signals, timeouts, local log files, and the commands `completion` and `version`. It ends with the index of commands. Each command is defined in its owning document, exit classes and outcome names in [00-overview.md](00-overview.md), redaction in [12-secrets.md](12-secrets.md), compatibility in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md).

## 1. Command line

### CLI-001 Command line grammar
**Tier:** Core
The command line shall have the form `starshift [global options] <command> [<subcommand>] [options] [arguments] [-- <arguments passed on>]`, with the rules of the table.

| Element | Rule |
|---|---|
| Commands and subcommands | Lower-case words, those of CLI-042. Case sensitive; abbreviations are not accepted |
| Options | A long form with two hyphens; a value follows as `--name value` or `--name=value`; an option without a value is a switch. Case sensitive; abbreviations are not accepted |
| Short forms | Only `-h` (`--help`), `-v` (`--verbose`), `-q` (`--quiet`), `-y` (`--yes`), and those that a command defines for its own options |
| Option that takes a list | Values are separated by commas; the option can be repeated, and repetitions add to the list. An empty value and a repeated value stay in the list, and the rule of the list decides on them: in a selection an empty term is a usage error and a repeated term selects nothing further (CLI-007) |
| Option that takes one value | Given more than once with different values, it is a usage error (`usage.conflicting_options`). The values are compared as they are typed, not by their meaning: `--timeout 10m --timeout 10m` is accepted, and `--timeout 10m --timeout 600s` is a usage error. An option from the value of an alias is a default: the same option typed replaces it before this check ([13-hooks.md](13-hooks.md), HKS-026) |
| Global options | Accepted before and after the command name |
| `--` | Ends the options. Everything after it is passed on unchanged to the command that defines such arguments |

### CLI-002 Help
**Tier:** Core
`starshift --help` shall print an overview of all commands, and `--help` or `-h` after a command or subcommand the help of that command, to standard output with exit class 0 and with the content of the table. `--help` takes precedence over every other option and argument, and over an invalid value of a variable of CLI-010: after a word that is not a command it prints the overview, because the word is neither looked up as an alias nor reported. Help is text, whatever `--output` selects; help needs no configuration file and writes no file. The list of aliases is best effort: without a configuration file it is left out, and when the file cannot be read, rendered or parsed it is left out with one line on standard error that names the reason; neither changes the rest of the help or its exit class ([01-configuration.md](01-configuration.md), CFG-030). `starshift` without a command shall write a short usage text to standard error and end with exit class 2.

| Output | Content, in this order |
|---|---|
| Overview | The commands in groups, one line of purpose each: everyday commands (`init`, `deploy`, `rollback`, `status`, `logs`, `run`, `exec`); releases and recovery (`build`, `releases`, `recover`, `lock`, `audit`); services (`service`, `maintenance`, `volume`); servers and ingress (`server`, `ingress`); configuration and secrets (`config`, `secrets`); diagnosis and clean-up (`doctor`, `remove`, `prune`); the tool itself (`version`, `completion`). A command that has subcommands is listed with one line for each subcommand, such as `config validate` and `config show`. Then the aliases of a configuration file that is found, with their values ([13-hooks.md](13-hooks.md), HKS-025) |
| Help of a command that has subcommands, such as `starshift config --help` | One line of purpose; the synopsis; the subcommands, one line of purpose each |
| Help of a command | One line of purpose; the synopsis; a short description, including whether the command changes servers and whether it asks for confirmation; its options, each with value, default and meaning, and with the mark of CLI-005; the global options that apply; at least one example, and at least two for a command that changes servers, each a complete command line; the exit classes the command can end with, 130 and 143 among them. A default that is no fixed value is stated in words, as that of `--environment` is |

### CLI-003 Usage errors
**Tier:** Core
When the command line is not valid, `starshift` shall write to standard error what is wrong, the synopsis of the command concerned and the command line that prints its help, and shall end with exit class 2 before it loads the configuration or contacts a server. For an unknown command or option the message shall suggest the closest existing name when one differs by at most 2 characters. A command line without a command, and a command that has subcommands without one of them, has the code `usage.missing_command`; an argument that the command does not take has the code `usage.unexpected_argument`. When the command line and variables of CLI-010 are both invalid, each problem is reported as one error, the variables first in the order of CLI-010, and of the command line the first problem in the order in which it is typed. Two checks need more than the command line and are made later, as the table states.

| Check | Made | Result |
|---|---|---|
| A first word that is not a command | After the aliases of the configuration were read; only they are read for this ([01-configuration.md](01-configuration.md), CFG-030) | An alias is expanded ([13-hooks.md](13-hooks.md), HKS-026). A word that is no alias, and every such word when no configuration file is found, is a usage error (exit class 2). A file or an alias that cannot be read ends the command with exit class 3 |
| The names in `--servers` and `--services` | After the configuration was loaded (CLI-007) | An invalid configuration ends the command with exit class 3 before the names are checked |

### CLI-004 No hidden commands
**Tier:** Core
Every command, subcommand and option that `starshift` accepts shall appear in the help, and every environment variable that it reads in CLI-010. `starshift` shall have no command, option or variable that skips a check, a confirmation or the lock for repair purposes. The one exception to the first sentence is the request for completion candidates: a completion script (CLI-039) calls `starshift` with a first word that starts with two underscores, which no help lists and which is no command of CLI-042. Such a call produces candidates under the rules of CLI-040 and does nothing else, and a version without the command `completion` does not accept it.

### CLI-005 Options that count only when typed
**Tier:** Release 1
An option that confirms, grants trust, states an outcome that `starshift` cannot observe, or skips a check shall have an effect only when it is typed on the command line, and the help of its command shall mark it as such an option. These are the options that the value of an alias shall not contain, among them `--yes`, `--fingerprint` and `--hooks`; [13-hooks.md](13-hooks.md) (HKS-025) holds the list and states the refusal of such an alias. No environment variable stands in for one of them (CLI-012).
Why: a file of the project cannot give the approval that protects the operator from the content of that file.

## 2. Global options

### CLI-006 Global options
**Tier:** Core
The options of the table shall have one meaning for every command that accepts them. No global option selects the environment or the targets implicitly, and none skips a check, a hook, a confirmation or the lock: `--skip-hook` is therefore not a global option: the option table of each command that runs a hook point lists it ([13-hooks.md](13-hooks.md), HKS-019). A duration has the syntax of the configuration ([01-configuration.md](01-configuration.md), CFG-008), such as `30s`, `10m`, `1h` or `1m30s`; the range `1s` to `24h` of that requirement does not apply to an option, whose range the table states. A whole number is written in decimal digits without a sign; leading zeros are accepted and change nothing, so `08` is 8. An empty value of `--config`, `--log-file` or `--environment` is no error of the command line: the command that uses the value reports it, as a file that cannot be read or as an environment that is not declared. Options of a single command are defined in its owning document.

| Option | Value | Default | Effect | Accepted by |
|---|---|---|---|---|
| `--config` | File path | `STARSHIFT_CONFIG`, otherwise the file found in the current directory ([01-configuration.md](01-configuration.md), CFG-001, CFG-002) | Selects the configuration file. For `init` it names the file to create (CFG-040) | Commands that read the configuration; `init` |
| `--environment` | Environment name | As [01-configuration.md](01-configuration.md) (CFG-024) defines | Selects the environment. For `config validate` it limits the validation to that environment (CFG-041) | Commands that read the configuration |
| `--servers` | Selection (CLI-007) | All servers that the command targets | Limits the command to the selected servers | Commands that contact servers; `config show` |
| `--services` | Selection (CLI-007) | All services that the command targets | Limits the command to the selected services | Commands that act on or report services |
| `--output` | `text` or `json` | `STARSHIFT_OUTPUT`, otherwise `text` | Selects the form of the result (CLI-016, CLI-023) | Commands that produce a result document. Where standard output is a payload that the owning document defines, such as a completion script, a rendered configuration, or the output of `run` and `exec` with `--raw` or `--tty` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-027), `--output json` is rejected (CLI-008), `--output text` is accepted and changes nothing, and `STARSHIFT_OUTPUT` has no effect |
| `--verbose`, `-v` | None; can be given twice, and given more often it counts as twice | Off | More detail (CLI-021) | All commands |
| `--quiet`, `-q` | None | Off | Less output (CLI-021) | All commands |
| `--yes`, `-y` | None | Off | Answers confirmation questions with yes (CLI-014) | Commands that can ask for confirmation. Not `server trust`, whose question about a host key is no confirmation ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-029) |
| `--no-color` | None | Off | Turns colour off (CLI-022) | All commands |
| `--timeout` | Duration above zero, without an upper limit | None | Limit for the work of the invocation (CLI-009) | Commands that contact servers or build |
| `--connect-timeout` | Duration from `1s` to `5m` | `15s` | Limit for establishing the connection to each hop on the way to a server ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-038) | Commands that contact servers |
| `--ssh-profile` | `operator` or `isolated` | `STARSHIFT_SSH_PROFILE`, otherwise `operator` | Selects the SSH profile ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-010) | Commands that contact servers |
| `--connect-parallel` | Whole number from 1 to 64 | `8` | Number of connections established at the same time ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-039) | Commands that contact servers |
| `--lock-wait` | Duration above zero, without an upper limit | None: a held lock refuses at once | Tries again for a held lock until the duration has passed ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-010) | Commands that take a lock |
| `--log-file` | File path | None | Writes the operation log of the invocation to the file (CLI-034) | Commands that contact servers or build |
| `--help`, `-h` | None | Off | Prints help (CLI-002) | All commands |

### CLI-007 Selection of servers and services
**Tier:** Core
`--servers` and `--services` shall each take a selection with the syntax of [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-006, HST-007); the terms of `--services` are service names, `all`, patterns and exclusions, and services have no groups. Names are checked after the configuration was loaded, with the results of the table. The order of the terms has no effect: servers are processed in inventory order and services in configuration order, unless the owning document of the command states otherwise. A command that changes servers shall state in its first output line the environment, the servers and the services it acts on.

| Condition | Result |
|---|---|
| A term selects nothing that is declared | Usage error, exit class 2, `usage.unknown_target`; the message lists the declared names, and no server is contacted |
| The selection leaves nothing to act on, for example a service that runs on none of the selected servers | Usage error, exit class 2, `usage.empty_selection` |
| `remove`, `status`, `logs`, `volume remove`: a service name, written in full, that the configuration does not declare and that a release record or the record of a stateful service on a targeted server names | Accepted, after the targeted servers were read; the output or the plan states that the service is not in the configuration. For every command, `all` and patterns select the enabled services of the configuration only ([01-configuration.md](01-configuration.md), CFG-028); a disabled service and a service of the records are selected by a name written in full. A name that neither the configuration nor those records know is the usage error of the first row |
| The commands of the row above: the name, written in full, of a service that is disabled for the environment ([01-configuration.md](01-configuration.md), CFG-028) and that such a record names | Accepted in the same way; the output or the plan states that the service is disabled. Without such a record, and in every other command, the name is refused with exit class 4, `service.disabled` |
| `rollback`: a service name, written in full, that the configuration does not declare and that the release record to be deployed names | Accepted in the same way ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-038) |
| `audit`: any name | Accepted as a filter, declared or not ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-028) |

### CLI-008 Options that do not apply
**Tier:** Core
A global option given to a command that does not accept it (CLI-006), and options that contradict each other, shall be rejected with exit class 2 before the configuration is loaded and before a server is contacted. The message names the option and the command.

| Option | Rejected by |
|---|---|
| `--servers`, `--services` | Commands whose owning document does not accept them, such as `version`, `completion` and `config validate`. `build` accepts `--services` and `config show` accepts `--servers`, although neither contacts a server |
| `--yes` | Commands that change no server and never ask for confirmation |
| `--timeout`, `--log-file` | Commands that neither contact a server nor build |
| `--connect-timeout`, `--ssh-profile`, `--connect-parallel` | Commands that contact no server |
| `--output json` | Commands whose standard output is a payload; `--output text` is accepted there (CLI-006) |
| `--output json` together with an option that selects another form of the result, such as `version --short` | Every command that has such an option (`usage.conflicting_options`). JSON output that only `STARSHIFT_OUTPUT` selects is no contradiction: the typed option takes precedence (CLI-011) |
| `--skip-hook` | Commands that run no hook point ([13-hooks.md](13-hooks.md), HKS-004, HKS-019) |
| `--quiet` together with `--verbose` | Every command |

### CLI-009 Timeouts
**Tier:** Core
Every wait of `starshift` for a step of its own shall be bounded by a timeout that the document of the subject defines; when one expires, the error shall name the timeout, its value and the configuration key or option that sets it. `--timeout` limits the work of the whole invocation, not the life of the process: when the limit is reached, `starshift` stops as after a first signal and can last longer by the bound of CLI-032. The error then has the code `timeout.invocation` and names the phase and step in progress, and the exit class follows CLI-029. When the orderly stop that the limit began reaches its own bound, `starshift` ends as after a second signal (CLI-033) and keeps the code `timeout.invocation`: a server on which a change had begun and whose result was not received then counts as `unknown`, so by CLI-029 the exit class is 5 for a command that had begun to change a server, 5 for a command that reports state and could not observe a server, and 1 for every other command. A duration of zero is a usage error, and a negative duration cannot be written (CFG-008); the commands of the table give `--timeout` a meaning of their own.

| Command | Meaning of `--timeout` |
|---|---|
| `logs --follow`, `status --watch` | The intended end of the command ([14-operations.md](14-operations.md), OPR-019, OPR-009) |
| `run`, also with `--wait` | The time limit of the task; `0s` means no limit ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-011, TSK-016) |
| `server exec` | The limit of the command on the server; without the option, `server exec` and `server shell` have no deadline of `starshift` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-050, HST-038) |

## 3. Input variables

### CLI-010 Recognised environment variables
**Tier:** Core
`starshift` shall read the environment variables of the three tables, and no others, as inputs of its own; variables that a configuration refers to are defined in [01-configuration.md](01-configuration.md) (CFG-016), and the variables that `starshift` passes on to a hook entry, to a secret command and to the OpenSSH client in [13-hooks.md](13-hooks.md) (HKS-006), [12-secrets.md](12-secrets.md) (SCT-005) and [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-013). A variable that is set to the empty string counts as not set, and the values of `CI` and `TERM` are compared as they are written, so `CI=FALSE` selects plain line output and `TERM=DUMB` is not `dumb`. An invalid value of a variable of the first table is a usage error with exit class 2 and the code `usage.invalid_environment_variable`; the message names the variable, the rule that the value breaks and the values that the variable takes, and never repeats the value, which can be a credential that was put into the wrong variable (CLI-035). The value is checked at the start of every command, whether or not the command uses the setting and whether or not an option on the command line replaces it, so that a variable has the same effect on every command; only `--help` precedes the check (CLI-002). The table states what is checked at the start; what it does not name is checked by the command that uses the value. A variable with the prefix `STARSHIFT_` that is not listed has no effect, and `doctor` reports it ([14-operations.md](14-operations.md), OPR-024). The variables that `starshift` gives to hooks, tasks and containers ([13-hooks.md](13-hooks.md), HKS-007; [08-services.md](08-services.md), SVC-007) are outputs: setting one in the environment of `starshift` has no effect, apart from the two of the third table.

| Variable | Value | Effect |
|---|---|---|
| `STARSHIFT_CONFIG` | File path; checked when the configuration is loaded | Default of `--config` ([01-configuration.md](01-configuration.md), CFG-002) |
| `STARSHIFT_OUTPUT` | `text` or `json` | Default of `--output` |
| `STARSHIFT_LOG_FILES` | `on` or `off`; default `on` | `off` turns the local log files off (CLI-034) |
| `STARSHIFT_LOG_DIR` | Absolute directory path. At the start only the form is checked: a path that is not absolute is invalid. Whether the directory exists and is private is checked by the command that writes a log file (CLI-034) | Directory of the local log files (CLI-034) |
| `STARSHIFT_LOG_MAX_FILES` | Whole number from 1; default `100` | Number of local log files kept (CLI-037) |
| `STARSHIFT_LOG_MAX_AGE_DAYS` | Whole number from 1; default `30` | Age in days after which local log files are deleted (CLI-037) |
| `STARSHIFT_SSH_PROFILE` | `operator` or `isolated` | Default of `--ssh-profile` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-010) |
| `STARSHIFT_KNOWN_HOSTS` | Content of a known hosts file; checked when a command reads the trust sources | Trust source for host keys ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-028) |
| `STARSHIFT_SSH_LOG_LEVEL` | `ERROR`, `VERBOSE`, `DEBUG1`, `DEBUG2` or `DEBUG3` | Log level of the OpenSSH client. The value is checked in every version; its effect has the tier Release 1 ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-053) |
| `STARSHIFT_VERSION` | A version | Version to build, and version of a deployment that builds ([03-build-and-images.md](03-build-and-images.md), IMG-010). It is also given to hooks and containers |
| `NO_COLOR` | Any non-empty value | Turns colour off (CLI-022) |

| Conventional variable | Value | Effect |
|---|---|---|
| `CI` | Any value other than empty, `0` or `false` | Selects plain line output (CLI-018). It has no other effect |
| `TERM` | `dumb` | Selects plain line output and turns colour off. Every other value, and a variable that is not set or empty, changes nothing: on a terminal, live progress and colour are then used |
| `XDG_STATE_HOME` | Absolute directory path | Base directory of the local log files (CLI-034) |
| `XDG_RUNTIME_DIR` | Absolute directory path | Base directory of the runtime folder ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-011; [16-security.md](16-security.md), SEC-026) |
| `XDG_CACHE_HOME` | Absolute directory path | Base directory of the cache folder ([16-security.md](16-security.md), SEC-026) |
| `SSH_AUTH_SOCK` | Socket path | The SSH agent used for connections and for `build.ssh` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-010; [03-build-and-images.md](03-build-and-images.md), IMG-015) |
| `PATH`, `HOME` | As usual | Program lookup ([16-security.md](16-security.md), SEC-014) and default locations |
| `USER`, `LOGNAME` | As usual | Read by a command that connects, and given unchanged to the OpenSSH client ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-013) |
| `TMPDIR` | Absolute directory path | Base directory of the runtime folder where `XDG_RUNTIME_DIR` names no usable directory (HST-011; SEC-026; [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-016) |

| Variable that `starshift` gives to hooks | Value | Effect when it is set in the environment of `starshift` |
|---|---|---|
| `STARSHIFT_HOOK` together with `STARSHIFT_OPERATION_ID` | Any non-empty values | Marks the invocation as started from a hook, which only ever causes a refusal ([13-hooks.md](13-hooks.md), HKS-021). Neither is checked at the start, and neither has another effect |

### CLI-011 Precedence of settings
**Tier:** Core
For a setting that can be given in more than one place, `starshift` shall use the option on the command line, otherwise the environment variable, otherwise the built-in default. With `--verbose` it shall state, for each setting that an environment variable supplied, which variable it was: one line for each on standard error, written before the command runs and therefore also when the command then fails.

### CLI-012 What no environment variable can do
**Tier:** Core
No environment variable shall set a single configuration key; select the environment, a server or a service that a command acts on; answer a confirmation or stand in for an option of CLI-005; skip, weaken or answer in advance a check, a hook, a readiness wait or a verification; change the behaviour of the lock or let a command pass a held lock or a freeze; turn redaction off; or change what a command does on a server other than through a value that the configuration takes from the environment ([01-configuration.md](01-configuration.md), CFG-016).

## 4. Confirmation and operation without a terminal

### CLI-013 No question without a terminal
**Tier:** Core
`starshift` is interactive only when standard input and standard error are both terminals; `CI` and `--output json` do not change this. When it is not interactive, `starshift` shall never ask a question and never wait for input, and it never reads a pipe or a file as the answer to a question. `starshift` asks no question other than the confirmations that the owning documents of its commands define: a missing value is an error, not a question. Every question has an option that answers it in advance; a command that would have to ask while it is not interactive names that option and, unless its owning document states otherwise, ends with exit class 4.

### CLI-014 Confirmation
**Tier:** Core
A command that needs confirmation, as its owning document defines, shall behave as the first table states; when the selected environment sets `confirm: true` ([01-configuration.md](01-configuration.md), CFG-025), every command that changes servers needs it, so every such command accepts `--yes`. The confirmation is asked before a lock is taken, before a hook runs and before anything is changed. After the answer the command takes the lock and computes the impact again from what it then observes: unless its owning document states otherwise, an impact that holds anything to remove, stop, interrupt or delete that was not shown ends the command with exit class 4, with the difference printed and nothing changed, and with `--yes` the impact is computed under the lock, printed and carried out. `--yes` answers these confirmations and nothing else, as the second table states, and each confirmation is recorded with its answer in the operation log. The impact and the question are written at every verbosity level, also with `--quiet`.
Why: a lock is not held while `starshift` waits for a person. A confirmation is the acknowledgement of the person who runs the command, not an authorisation by a second person.

| Situation | Behaviour |
|---|---|
| Interactive, without `--yes` | Prints the impact: the project, the environment, the servers, what will be removed, stopped, interrupted or deleted, and what is kept. Asks on standard error and reads the answer from standard input. `y` or `yes`, in any letter case, confirms, unless the owning document demands a typed text, as for `volume remove` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-042, DAT-043); a typed text confirms only when it matches exactly, letter case included. Any other answer, an empty answer and the end of input decline |
| With `--yes` | Prints the impact and proceeds without a question |
| Not interactive, without `--yes` | Prints the impact and changes nothing; exit class 4, `confirmation.required`; the error names `--yes` |
| Declined | States that nothing was changed; exit class 4, `confirmation.declined` |

| `--yes` does not | Given by |
|---|---|
| Accept the host key of a server | `server trust` with its typed answer, `--fingerprint` or `--accept-new` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-029 to HST-031) |
| Stand for an argument that a command demands, such as the name of each volume to delete | The argument ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-040) |
| Stand for an option that an action needs, such as the update of a stateful service in a deployment | The option, here `--update-stateful` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-010) |

### CLI-015 Same behaviour on a workstation and in CI
**Tier:** Core
The same configuration and the same command line shall lead to the same lifecycle, the same checks, the same result and the same exit class on a workstation and on a CI runner; only the presentation of progress differs (CLI-017, CLI-018). All inputs come from the command line, the configuration, declared secret sources and the variables of CLI-010. `starshift` shall not detect a CI product and shall not change behaviour for one.

## 5. Output

### CLI-016 Standard output and standard error
**Tier:** Core
`starshift` shall write the result of a command to standard output and everything else to standard error, as the table states. With `--output json`, standard output holds exactly one JSON document followed by a line feed, and nothing else. The exceptions are `logs`, as [14-operations.md](14-operations.md) (OPR-022) defines; help, which is text (CLI-002); and a command line that cannot be read far enough to know the form, after which standard output is empty (CLI-023). A JSON document is never styled, and an error is written in both forms: as text on standard error and as an element of `errors` in the document (CLI-030). Text output is UTF-8, tables and status words use only ASCII characters, and `starshift` never starts a pager or an editor. When the reader closes standard output, a command that only reads ends without an error message, and a command that changes servers continues to its end; its result remains in the local log file.

| Stream | Content |
|---|---|
| Standard output | The result: the final summary of an operation, the table or document of a reading command, the log lines of `logs`, or the payload of a command that defines one |
| Standard error | Progress, notices, warnings, errors and confirmation questions |

### CLI-017 Progress on a terminal
**Tier:** Core
When standard error is a terminal, text output is selected and plain line output is not forced (CLI-018), `starshift` shall show live progress on standard error with the content of the table. Lines that change are redrawn in place; when a phase ends, its final state and duration remain as an ordinary line. Output of a build and of hooks is shown as it arrives, as ordinary lines above the lines that change, with its control characters shown in an escaped form.

| Shown | Content |
|---|---|
| Each lifecycle phase | Its state (`running`, `done`, `failed`, `skipped`) and its elapsed time |
| Work on servers | One line per server and service being worked on, with the current step and the time elapsed in that step |
| Work on several servers | The batch being processed and the number of servers finished out of the number targeted |
| A wait | What is waited for and the limit, for example "waiting for readiness, 12s of 30s" |

### CLI-018 Plain line output
**Tier:** Core
`starshift` shall use plain line output for progress when standard error is not a terminal, when `CI` is set to a value other than the empty string, `0` or `false`, when `TERM` is `dumb`, or with `--output json`. Every line is complete when written: nothing is redrawn, no control sequence is written and no colour is used. Each line starts with a UTC timestamp in RFC 3339 form with whole seconds, followed by the scope (the phase, and the server and service where applicable) and the message. This holds for every line that a command which reports progress writes to standard error, a notice, a warning and each line of an error included; a command that reports no progress, such as a static command, writes its notices, warnings and errors without a timestamp. The start and the end of each phase and of each step on each server are one line each, at the normal verbosity level, the end line with the duration, and a step that lasts longer than `30s` writes a further line at least every `30s` that states what it waits for and the elapsed time.
Why: a run that is working cannot be mistaken for one that hangs.

```
2026-12-29T10:16:39Z rollout web-1/web: waiting for readiness (30s elapsed, limit 1m)
```

### CLI-019 Honest progress
**Tier:** Core
Progress output shall report only what `starshift` knows: it shows no percentage, progress bar or remaining time that `starshift` estimated. Counts of real units, such as "2 of 5 servers", and amounts reported by the component that does the work, such as the bytes of an image transfer out of a known total, are allowed. Elapsed times are measured on the operator machine from the start of the phase or step. A step is shown as done only after its result was verified, and a step whose result is not known is shown as `unknown`.

### CLI-020 Final summary
**Tier:** Core
Every command that changes servers shall end with a summary on standard output that has the content of the table. Outcomes of servers and services have the names of [00-overview.md](00-overview.md), section 7; [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-034, REL-035) states when each arises.

| Part | Content |
|---|---|
| Header | The command, the project, the environment and, where applicable, the release and the version; the overall outcome in words and the total duration |
| Servers | One row per targeted server with its outcome, the release it now runs and the time spent on it |
| Stateful services | One line per stateful service that the command created or updated, with its server and its outcome, also when a later step failed |
| Messages | Each warning, and each error in the form of CLI-030 |
| Log file | The path of the local log file, always after a failure and otherwise with `--verbose` |

### CLI-021 Verbosity
**Tier:** Core
Output on standard error shall have the four levels of the table. Verbosity changes neither the result on standard output, nor the exit class, nor any confirmation, nor the content of the local log file (CLI-035); the one exception is the line of the final summary that names the local log file, which `--verbose` adds after a success (CLI-020). The result, warnings, errors, the impact and the question of a confirmation (CLI-014) and the lines about signals (CLI-032, CLI-033) are never suppressed.

| Level | Selected by | Standard error shows |
|---|---|---|
| Quiet | `--quiet` | Warnings and errors only; no progress |
| Normal | Default | Progress, notices, warnings and errors; output of builds and hooks |
| Verbose | `--verbose` | In addition: with live progress, every step on every server with its duration as an ordinary line, which plain line output writes at the normal level (CLI-018); and each command that `starshift` runs on the operator machine or on a server, with secret values redacted |
| Debug | `--verbose` given twice or more often | In addition: requests to the Docker Engine, diagnostics of the SSH connections, timing details and, after an internal error, a stack trace |

### CLI-022 Colour
**Tier:** Core
`starshift` shall use colour on a stream only when the stream is a terminal, `--no-color` is not given, `NO_COLOR` is unset or empty, and `TERM` is not `dumb`. No information shall be conveyed by colour alone: every state is also stated as a word. `--no-color` and `NO_COLOR` turn off colour only and leave live progress as it is; a JSON document and plain line output are never coloured, and in the text form of an error only the word `Error` is.

### CLI-023 JSON result document
**Tier:** Core
With `--output json`, a command shall write one JSON object to standard output when it ends, whatever its outcome, with the common members of the first table and under the conventions of the fourth; `exit_class` equals the exit status of the process. A command that changes servers writes a document of the kind `operation`, which also has the members of the third table, and the owning document of a command defines its further members. A command that ran far enough to construct its own document writes that document whatever the result, so `config validate` writes its validation result also for an invalid configuration ([01-configuration.md](01-configuration.md), CFG-041). A failure before that point writes a document of the kind `error` with the common members only, as the last table states.

| Common member | Type | Meaning |
|---|---|---|
| `schema` | String | Schema identifier (CLI-024) |
| `tool_version` | String | Version of `starshift` |
| `command` | String or `null` | The command, for example `deploy` or `lock status` |
| `project`, `environment` | String or `null` | Project and environment; `null` when no configuration was loaded |
| `operation` | String or `null` | Operation identifier, for commands that change servers |
| `started_at`, `finished_at` | Timestamp | Start and end, on the clock of the operator machine |
| `duration_ms` | Integer | Duration in milliseconds |
| `outcome` | Enumeration | See the second table. The schema of every kind lists all of these values |
| `exit_class` | Integer | The exit class the process ends with |
| `warnings` | List of `{code, message, scope}` | Warnings; `scope` has the five members of the scope of an error (CLI-030) |
| `errors` | List of structured errors | Errors (CLI-030); empty on success |
| `log_file` | String or `null` | Path of the local log file of the invocation |

| `outcome` | Exit class | Meaning beyond the class |
|---|---|---|
| `succeeded`, `unchanged` | 0 | |
| `failed` | 1 | |
| `usage_error` | 2 | |
| `invalid_configuration` | 3 | |
| `refused`, `declined` | 4 | `declined`: a confirmation was answered with no. `refused`: every other case |
| `partial`, `unknown` | 5 | `unknown`: the result could not be established; for `run` and `exec`, the outcome of the command in the container is not known |
| `live_with_failures` | 6 | The change is complete on every targeted server, and a later step failed: after `deploy` and `rollback` the release is live; after `remove`, `prune` and `server setup --apply`, which put no release live, what they were to remove or to set up is removed or set up |
| `problems_found` | 7 | |
| `interrupted` | 130 or 143 | |
| `exited` | The exit status of the command | Only `run` and `exec`: the command ran to its end, and the result holds its `exit_status` (CLI-028; [10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-010, TSK-021) |

| Member of `operation` | Type | Meaning |
|---|---|---|
| `release`, `version` | String or `null` | Release and version acted on, where applicable |
| `state_after` | `unchanged`, `changed`, `partial`, `unknown` | What is being served after the command, compared with before; also set after a signal. `unchanged`: no service was made current and none passed its point of no return. `changed`: every change of the plan was made. `partial`: some were made. `unknown`: it could not be established |
| `phases` | List of `{name, outcome, duration_ms}` | The lifecycle phases in the order they ran |
| `servers` | List of `{name, batch, outcome, release, before, detail, duration_ms, services, stateful}` | One entry per targeted server with its outcome; `services` lists `{name, outcome, duration_ms}`. `stateful` lists every stateful service of the server as `{name, action, outcome, left, not_applied}`: `action` is `create`, `create_from_record`, `stop`, `none` or `unknown`; `outcome` has the values of a service, or is `null` for a service that the command did not handle or left as it is; `left` is `true` where the service is left after an interrupted or failed update; `not_applied` names what differs from the record of the service, `definition` or `image` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-023). Both outcomes have the values of [00-overview.md](00-overview.md), section 7, and no others; a service that was being handled when its server was lost has the outcome `unknown`. `batch` is the number of the batch, or `null`. `release` is the current release of the server after the command and `before` the one before it: `null` where no release is current, and `unknown` where it is not known. `detail` holds, for a server that did not succeed, the service and the cause, or `null` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-035) |
| `mixed` | Boolean | `true` when the targeted servers do not all have the same current release after the command (REL-035) |
| `next` | List of `{action, command}` | The commands that settle a mixed state, with the server names filled in (REL-035); empty otherwise. `command` is a string or `null` |
| `plan` | Object or `null` | The plan, for commands and options that produce one |
| `runs` | List of `{run, server, task, service, image, outcome, exit_status, oom_killed, started, finished}` | For `run`, one entry per selected server ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-010); empty for every other command |
| `images` | List of `{repository, image_id, reference, media_type, platforms, built, published}` | For `build`, one entry per versioned image of the invocation ([03-build-and-images.md](03-build-and-images.md), IMG-022); a member that does not apply is null; empty for every other command |
| `hooks` | List of `{hook_point, entry, in, status, exit_status, limit, started, duration_ms}` | One entry per entry of each hook point that the command reached, in the order of their run ([13-hooks.md](13-hooks.md), HKS-016); `limit` names the time limit that ended an entry with the status `timed_out`. Empty for a command that ran no hook point |
| `exec` | Object or `null` | For `exec`, the run of its command as `{service, server, container, outcome, exit_status, started, finished}` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-021); `null` for every other command. `outcome` is `exited` or `unknown`, and `null` for a command that was not started; `exit_status` is `null` unless the command exited |

| Convention for all documents | Rule |
|---|---|
| Member names | Lower case with underscores; object keys are unique |
| Timestamps, durations, sizes | Strings in RFC 3339 form in UTC, with whole seconds in a result document and with milliseconds in the operation log (CLI-025); integers in milliseconds with the suffix `_ms`; integers in bytes with the suffix `_bytes` |
| Presence | Every member that a schema names is present in every document. A value that does not exist is `null`; a state that could not be observed is the string `unknown`. An object that is defined as open holds further members that depend on its content: `observed` of an error, whose further members depend on the code (CLI-030), and `data` of a `debug` event (CLI-025) |
| Layout | A document is written indented by two spaces. The layout is no interface: a program parses the document |
| Order of lists | Servers in inventory order, services in configuration order, events in order of occurrence |
| Secrets | No document contains a secret value |

| Failure before the document of the command can be constructed | Written |
|---|---|
| A usage error; a missing or invalid configuration, for every command other than `config validate`; for `config validate`, a configuration file that cannot be found, cannot be read or is ambiguous because more than one candidate exists ([01-configuration.md](01-configuration.md), CFG-001 to CFG-003, CFG-041) | A document of the kind `error` |
| An internal error before the document of the command exists | A document of the kind `error` with the outcome `failed` |
| Any of these, when the command line cannot be read far enough to know that `--output json` was given | The error as text on standard error; standard output is empty |

### CLI-024 Schema identifiers and their versioning
**Tier:** Core
Every JSON document and every JSON-lines stream shall carry a schema identifier of the form `<kind>/v<major>`, for example `status/v1`, with the kinds of the table. Within one major version members may be added, no member is removed or renamed or changes its type or meaning, and no value is added to an enumeration unless it is open; the open enumerations are error and warning codes, drift kinds, finding identifiers, and the step names and event types of the operation log. Every other change needs a new major version, after which `starshift` writes only the new one. A JSON Schema file for each kind and major version that the release can write shall be published with every release, in the form of the second table; a program that reads these documents ignores members it does not know, treats an unknown value of an open enumeration as unknown, and rejects a major version it does not know.

| Kind | Used by |
|---|---|
| `operation` | Commands that change servers, and `build` |
| `status`, `containers`, `images`, `doctor`, `logs` | `status`, `status --containers`, `status --images`, `doctor` and `logs` ([14-operations.md](14-operations.md), OPR-008, OPR-014, OPR-015, OPR-023, OPR-022) |
| `version` | `version` (CLI-041) |
| `error` | A failure before the document of a command can be constructed (CLI-023) |
| `runs` | `run --list` and `run --status` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-016) |
| `operation-log` | The operation log (CLI-025) |
| Any other | The kind that the owning document names. Where it names none: `operation` for a command that changes servers, and for a command that reads its command name with spaces replaced by hyphens |

| Aspect of a schema file | Rule |
|---|---|
| Dialect and name | JSON Schema, draft 2020-12, in the file `<kind>-v<major>.schema.json`, for example `status-v1.schema.json`. The file has no `$id`: the schema identifier of the documents names it |
| Kinds | One file for each kind that a command of the release writes. The file of a kind is published from the first release in which a command writes it, so the file of the operation log arrives with the first command that writes the log |
| Enumerations | A closed enumeration lists its values. An open enumeration is a string whose description says that it is open. `exit_class` and `class` are integers without listed values (CLI-028) |
| Further members | Every object, also a nested one, allows members that the schema does not name |

### CLI-025 Operation log
**Tier:** Core
`starshift` shall record an operation log in JSON-lines form, one JSON object per event, written as the events occur: to a local file for every invocation that changes servers or runs a build (CLI-034), and to the file that `--log-file` names for every invocation that contacts a server or runs a build. Every event has the members of the first table and one of the types of the second. The log contains no secret value, no log lines retrieved by `logs`, and no output of commands run with `exec`, `run`, `server exec` or `server shell`. The text of `message` and the `data` of `debug` events are no stable interface; every other member follows CLI-024.

| Member | Type | Meaning |
|---|---|---|
| `seq` | Integer | Position of the event among the written events, starting at 1 and increasing by 1. An event that is left out (CLI-035) takes no position |
| `time` | Timestamp | Time on the operator machine, with milliseconds |
| `type` | String | Event type |
| `level` | `debug`, `info`, `warn`, `error` | Level of the event |
| `operation` | String | Operation identifier; for commands that only read, an identifier of the invocation |
| `phase`, `server`, `service`, `release`, `step` | String or `null` | Scope of the event. Step names include `connect`, `take_lock`, `release_lock`, `check_server`, `pull_image`, `create_network`, `create_volume`, `create_container`, `copy_secrets`, `start_container`, `wait_ready`, `run_task`, `apply_route`, `remove_route`, `wait_certificate`, `drain`, `stop_container`, `remove_container`, `remove_image`, `write_record`, `run_hook` and, on the operator machine, `build_image`, whose output is the output of the build |
| `elapsed_ms` | Integer | Time since the start of the invocation |
| `message` | String | Text for a person |
| `data` | Object | Further members that depend on the type. The members that the second table names for a type are present in every event of the type, with `null` where one has no value |

| `type` | When | `data` |
|---|---|---|
| `log.header` | First line | `schema` (`operation-log/v1`), `tool_version`, `command`, `arguments` with secret values redacted, `alias` (the alias through which the command was reached, or `null`; `arguments` then holds the expanded command line), `project`, `environment`, `platform` |
| `operation.started` | After the targets are known | `servers`, `services`, `release`, `version` |
| `phase.started`, `phase.finished` | Around each lifecycle phase | `outcome`, `duration_ms` |
| `server.started`, `server.finished` | Around the work on each server | `outcome`, `duration_ms` |
| `service.started`, `service.finished` | Around the work on each service of a server; `service.finished` also for a stateful service that the command created or updated | `outcome`, `duration_ms` |
| `step.started`, `step.progress`, `step.finished` | Around each step on a server or on the operator machine. A step whose result was not received ends with a `step.progress` event with the outcome `unknown` (CLI-036) | `outcome`, `duration_ms`, `detail` |
| `step.output` | A line of output of a step, such as a build | `line` |
| `hook.started`, `hook.output`, `hook.finished` | Around each hook entry | `hook_point`, `entry`, `status`, `exit_code`, `duration_ms`, `line`. `status` is set in `hook.finished` and is the status of the entry in the words of [13-hooks.md](13-hooks.md) (HKS-016): `succeeded`, `failed`, `timed_out`, `cancelled` or `not_run` |
| `container.output` | Output captured from a failed container | `container`, `stream`, `line` |
| `confirmation` | A confirmation was needed | `question`, `answer` (`yes`, `no`, `preset`, `absent`) |
| `signal` | A signal was received | `signal`, `count` |
| `notice` | A notice was shown, such as the targets of the command or its plan; the text is the `message` | None |
| `warning` | A warning was raised | `code` |
| `error` | An error was raised | The structured error (CLI-030) |
| `debug` | Detail for diagnosis: a request to the Docker Engine, a command that was run and, in a second event, how it ended, a diagnostic of a connection | Not specified |
| `operation.finished` | Last line. Its `message` holds the final summary (CLI-020) | `outcome`, `exit_class`, `state_after`, `duration_ms`, `omitted_events` (CLI-035) |

### CLI-026 Redaction in all output
**Tier:** Core
The redaction that [12-secrets.md](12-secrets.md) (SCT-027 to SCT-030) defines shall apply to every form of output of `starshift`: terminal output at every verbosity, plain line output, JSON documents, the operation log, local log files and diagnostic snapshots. No option turns redaction off. The only output that does not pass through redaction is the payload of a command whose owning document defines a byte-preserving output ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-027), and the log lines retrieved by `logs` ([14-operations.md](14-operations.md), OPR-021); such output is never written to a log file.

### CLI-027 Stability of output
**Tier:** Release 1
Exit classes, error codes, JSON documents and the operation log shall be stable interfaces: within one major version of `starshift` no exit class changes its number or its meaning, no class is added and no condition moves from one class to another, and codes and documents change only as CLI-031 and CLI-024 allow. The wording and layout of text output, the wording of messages, the format of progress lines, the `message` member and the `debug` events of the operation log, the names of local log files and the timing of steps are no interface and can change in any release. [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-024, DST-025) defines the versioned interfaces, their compatibility and deprecation.

## 6. Exit classes and errors

### CLI-028 Application of the exit classes
**Tier:** Core
Every command shall end with one of the exit classes of [00-overview.md](00-overview.md), section 7, as its exit status and with no other value: 8 to 125 are reserved for future classes, and 126 and 127 are left to the shell. The table states where the classes begin and end, and CLI-029 which class wins where several apply; a warning never changes the class. The exit code of a hook, of a build and of every other program that `starshift` runs is recorded in the result and in the operation log and never becomes the exit status of `starshift`. The one exception is `run` and `exec` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-012, TSK-021): a command that ran to its end gives its own status, 0 to 255, and is told apart from an exit class by the final line on standard error and by the outcome `exited` with `exit_status` in the JSON document. A failure of `starshift` beside a command of `exec` that ended with status 0 gives class 1 in the place of that status: a standard input that could not be read to its end, an output of which a part is missing, or an `end` entry that could not be appended to the audit log (TSK-021).

| Class | Applies to |
|---|---|
| 0 | Also: nothing needed to change; a preview with `--dry-run` was produced; a check found no problem |
| 1 | An attempted step failed and nothing that is being served changed: a failed build or publication; a result that could not be written, as stated below the table; a failed `pre-build`, `post-build`, `pre-deploy` or `pre-switch` entry; a new container that did not become ready before any service was made current; a failed `prune`; an internal error before any server was changed |
| 2 | An unknown command or option, a missing or invalid value, an option that does not apply, contradicting options, an unknown or empty selection, an invalid value of a variable of CLI-010 |
| 3 | A configuration file that cannot be found, is ambiguous, cannot be parsed or rendered, fails validation, or has a format version that is not supported. An invalid configuration found by `config validate` is class 3, not 7. The one exception is `doctor`, which reports such a file as a `blocking` finding beside its other checks and ends with class 7 ([14-operations.md](14-operations.md), OPR-023) |
| 4 | A stop because a precondition is not met, before any change outside the operator machine was attempted. For a command that changes servers: every stop up to the end of the preflight phase that is not a usage error, an invalid configuration, or a failed build, publication or hook entry. Among them: a targeted server that cannot be reached, a failed server check, a missing program on the operator machine, a secret or a version that cannot be resolved, an image that a server cannot pull, and a plan that changed between confirmation and lock |
| 5, 6 | As CLI-029 determines |
| 7 | A command whose purpose is to check or to report state ran to its end and found a problem, as its owning document defines (CLI-029) |
| 130, 143 | 130 after SIGINT; 143 after SIGTERM or SIGHUP (CLI-032) |

A command that cannot write its result to standard output to the end, for example because the disk is full, shall not end with 0. If it had succeeded until then, it ends with class 6 when it changes servers and its change is complete on every targeted server, also when nothing needed to change, and with class 1 otherwise: a command that only reads, a preview with `--dry-run`, and a command that changes no server, such as `build` and `server trust`. If it had ended with another class, that class stays. The error has the code `output.not_written` and is written to standard error; it states what the command did, with the release and the servers where they apply, and for `build` what was published. `run` and `exec` end as [10-tasks-and-commands.md](10-tasks-and-commands.md) (TSK-012, TSK-021) states; a JSON document of `exec` that cannot be written follows the rules above, with class 1 when the command in the container had ended with status 0, and the error states that this command itself completed.

### CLI-029 Precedence of exit classes
**Tier:** Core
For a command that changes servers, `starshift` shall determine the exit class from the outcomes of all targeted servers and from what the command had changed when it stopped: the first row of the first table that applies gives the class. Rows 1 to 6 apply only when a step of the command failed, was refused or could not be observed, or when the command ended before its work was complete; a command that completed its work reaches row 7, whatever it changed, stopped or removed. These are the only precedence tables; a class that another document states for a single failure is the class of that failure on its own (`class` in CLI-030), and the class of the command follows from these tables alone. Classes 2, 3 and 4 arise before any server is changed and do not combine with the outcomes of servers, and a command that a signal ended has class 130 or 143 (CLI-032). `server exec` runs a command of the user, and its class follows from the order that [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-050) states. `deploy` and `rollback` use every row, other commands that change servers the rows that can occur for them, and a command that only reads the second table, in which the first column that applies gives the class.

| Order | Condition | Exit class |
|---|---|---|
| 1 | The outcome of a targeted server is `partial` or `unknown`; a container that was serving was taken down and no container serves the service in its place, although the wanted state of the service requires one; the outcome of a hook entry could not be observed in this run ([13-hooks.md](13-hooks.md), HKS-015); the command left targeted servers on different releases: it changed what some targeted servers serve and not what others serve; or a command that changes servers without changing what they serve, such as `server setup --apply` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-048), completed its changes on one or more targeted servers and failed on another or could not reach it | 5 |
| 2 | A stateful service was created or updated, and a later step failed before every targeted server served the new release. The summary lists the outcome of every stateful service | 5 |
| 3 | The change of the command is complete on every targeted server and a later step failed, or the limit of `--timeout` was reached during one. For a deployment or rollback every targeted server then serves the release, and the later steps are those of [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-031), such as the retirement of a former container, the `post-batch` entries of the last batch, the `post-deploy` entries or retention. For every command that changes servers they include the `end` entry of the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025), the release of a lock (STA-011) and writing the result (CLI-028) | 6 |
| 4 | A `post-batch` entry failed and batches have not been started | 5 |
| 5 | `service stop` recorded the service as stopped on purpose and could not change its routes: the container keeps serving, and running the command again completes the stop ([08-services.md](08-services.md), SVC-052) | 5 |
| 6 | The command failed or was refused, and nothing that is being served changed. This includes a stop-first replacement that failed and after which a container of the previous release serves again ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016), and a service that no container served before and none serves afterwards: a failed `service start` or `service restart` of a service that was not serving, or a failed first creation (SVC-050) | 1, or 4 for a refusal before any change |
| 7 | The command completed its work: every targeted server has the outcome `succeeded` or `unchanged`, or is in the state that the command was to bring about. This includes a deployment with nothing to change ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-019), a service that `service stop` stopped (SVC-052) and what `remove` removed ([14-operations.md](14-operations.md), OPR-035) | 0; 7 where the closing check of `server setup --apply` leaves a blocking finding (HST-048) |

| Command that only reads | 1. A targeted server cannot be observed or read | 2. Every targeted server was read and a problem was found |
|---|---|---|
| Reports state: `status`, `ingress status`, `recover` without an option ([14-operations.md](14-operations.md), OPR-001; [06-ingress.md](06-ingress.md), ING-040; [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-022) | 5 | 7: something interrupted, or another problem that the owning document names |
| Reports state: `status --containers`, `status --images`, `run --status`, `run --list` (OPR-014, OPR-015; [10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-016) | 5 | Does not arise |
| Prints records or log lines: `releases`, `audit`, `logs`, `ingress logs`, `lock status`, `run --logs`, `deploy --dry-run` | 1 | Does not arise |
| Reports pending steps: `server setup` without `--apply` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-045) | 4 | 7: a step is pending, or something is missing for which the command provides no step |
| Checks: `server check`, `doctor` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-043; OPR-023) | Does not arise: the server is reported as a finding | 7 on a blocking finding |

### CLI-030 Structured error
**Tier:** Core
Every error shall be one structured error with the fields of the table: in text output on standard error in the layout of the example, and in a JSON document as an element of `errors`, with the same content in both. With JSON output an error is written in both places, so that a person who watches standard error and a program that reads standard output both receive it. When several errors occur, each is reported; the end of the work by a signal or by the limit of `--timeout` is one error of the command and is not repeated for each server (CLI-032). [14-operations.md](14-operations.md) (OPR-027) defines what each error must say.

| Field | Type | Meaning |
|---|---|---|
| `class` | Integer | The exit class that this error leads to on its own |
| `code` | String | Stable identifier of the condition (CLI-031) |
| `message` | String | One sentence that summarises the error |
| `scope` | Object | `server`, `service`, `release`, `operation` and `phase`, each a string or `null` |
| `cause` | String | Why it happened, with the message of the underlying component where there is one |
| `observed` | Object | `summary`, a string that states what was observed and what is serving now, and further members that depend on the code |
| `next` | List | At least one next action, each with `action`, a sentence, and `command`, a command line or `null` |

```
Error: the new container of web did not become ready (rollout.not_ready)
  Scope:     server web-1, service web, release 20261229-101502-8b1f4e7a, phase rollout
  Cause:     the readiness check failed 6 times in 30s: GET /up returned 503
  Observed:  the new container was removed and its log tail kept; release 20261228-170233-0d4e5f6c is still serving
  Next:      fix the cause and deploy again
               starshift deploy
```

### CLI-031 Error codes
**Tier:** Core
An error code shall identify one condition and have the form `<area>.<condition>`, in lower case with underscores, for example `lock.held`; warning codes have the same form. A code never changes its meaning and never moves to another exit class, and new codes can be added in any release. This document defines the codes of the table and other documents those of their conditions; the complete list of error codes, each code with class, meaning and typical next action, shall be published with every release. The published list is the register of error codes: it holds every code that the release can report and no other, so a code that this specification names appears in it from the release that can report it, and a code that no document names is defined by its entry in the list. Where a requirement states an exit class and no code for a rare condition, the error has the code of the wider condition that the list names for it, such as `config.invalid` for an identity file that does not exist ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-020). The codes of the diagnostics of a configuration ([01-configuration.md](01-configuration.md), CFG-034) have the same form and the same stability. A program shall decide by the exit class and may use the code for finer distinctions.

| Code | Class | Condition |
|---|---|---|
| `usage.unknown_command`, `usage.unknown_option`, `usage.invalid_value` | 2 | The command line is not valid |
| `usage.missing_command`, `usage.unexpected_argument` | 2 | The command line names no command or no subcommand, or holds an argument that the command does not take (CLI-003) |
| `usage.option_not_applicable`, `usage.conflicting_options` | 2 | An option does not apply or contradicts another |
| `usage.unknown_target`, `usage.empty_selection` | 2 | A selection of servers or services names nothing valid |
| `usage.invalid_environment_variable` | 2 | A variable of CLI-010 has an invalid value |
| `usage.environment_required`, `usage.unknown_environment` | 2 | No environment is selected where one is required, or the selected environment is not declared ([01-configuration.md](01-configuration.md), CFG-024) |
| `config.not_found`, `config.ambiguous`, `config.unreadable` | 3 | No configuration file is found, more than one candidate exists, or the file exists and cannot be read ([01-configuration.md](01-configuration.md), CFG-001 to CFG-003) |
| `config.invalid` | 3 | The configuration is not valid |
| `config.unsupported_version` | 3 | The format version of the configuration is not supported ([01-configuration.md](01-configuration.md), CFG-011) |
| `confirmation.required` | 4 | A confirmation was needed and could not be asked for |
| `confirmation.declined` | 4 | A confirmation was declined |
| `service.disabled` | 4 | A command names as its target a service that is disabled in the selected environment ([01-configuration.md](01-configuration.md), CFG-028) |
| `log.directory_not_private` | 4 | A folder of the local log files grants access to the group or to others (CLI-034) |
| `state.unsupported_format` | 4 | The state directory of a server has a format that this version does not support ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-027) |
| `timeout.invocation` | 1, 5 or 6 | The limit of `--timeout` was reached; the class follows CLI-029 |
| `interrupted.signal` | 130 or 143 | A signal ended the command |
| `internal.unexpected` | 1 or 5 | An internal error |
| `output.not_written` | 1 or 6 | The result could not be written to standard output; the class follows CLI-028 |
| `log.truncated`, `log.output_cut` | Warning | A local log file reached its limit (CLI-035) |
| `log.not_written`, `log.not_deleted` | Warning | A local log file could not be written, or an old one could not be deleted (CLI-034, CLI-037) |
| `deprecated.<element>` | Warning | A deprecated command, option, variable or key was used ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-025) |

## 7. Signals

### CLI-032 First signal
**Tier:** Core
On the first SIGINT or SIGTERM, with SIGHUP treated as SIGTERM, `starshift` shall state on standard error that it is stopping and that a second signal ends it at once, and shall stop in an orderly way as the table states. A command that has nothing to stop, which is every static command and every command before it contacts a server or starts a build, ends at once on the first signal, with the exit class of the signal and without that line. The orderly stop is limited to `60s`, not counting a service that is being completed, with its readiness, drain and stop timeouts, and not counting the hook entries that run after the operation, within their limits ([13-hooks.md](13-hooks.md), HKS-013, HKS-014); at the limit `starshift` ends as after a second signal (CLI-033). The exit class is 130 for SIGINT and 143 for SIGTERM, and in a JSON document the outcome is `interrupted` and `state_after` states what is being served. The end of the work is reported as one error of the command with the code `interrupted.signal`, which names the servers whose work was ended and the servers on which none was started; the result of every server is reported as without a signal. A signal that arrives after the work of the command has finished does not change the exit class. A signal that arrives during the orderly stop that the limit of `--timeout` began (CLI-009) does not change the reason either: the command still reports `timeout.invocation`, and a further signal ends it at once (CLI-033).

| Subject | Behaviour |
|---|---|
| New work | No further phase, batch, server or service begins |
| Child processes on the operator machine | A build is stopped with SIGTERM and, after `10s`, with SIGKILL; a hook entry as [13-hooks.md](13-hooks.md) (HKS-014) states, and a secret command in the same way ([12-secrets.md](12-secrets.md), SCT-004) |
| Waits and transfers, such as an image transfer or a wait for readiness | Cancelled, except the waits of a service that is being completed |
| A new container that is not yet current | Removed, and its log tail is kept; the current container keeps serving. This does not apply to a service that is past its point of no return |
| A service whose new container is current, or that is past its point of no return | Completed, with its drain and the retirement of the former container. This row takes precedence over the two rows above: past the point of no return, the new container is created where it does not yet exist, awaited within what remains of its readiness timeout and made current. If it does not become ready, the service fails as without a signal ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016; [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-017) |
| A write to the state directory that is in progress | Finished |
| A change of a file of the project on the operator machine, such as the record of a host key ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-023) | Not begun once the stop has begun; a change that holds the lock of the file is finished |
| A confirmation that waits for its answer (CLI-014) | Ended: nothing was confirmed, and nothing is changed |
| Hook entries that run after the operation | `on-failure` and `finally` run, as [13-hooks.md](13-hooks.md) (HKS-013, HKS-014) defines |
| End | The final summary with the outcome of every targeted server (CLI-020), the last events of the operation log, the release of the locks and the closing of the connections |
| An interactive session | The keys that produce an interrupt are passed to the session ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-014, TSK-023; [02-servers-and-ssh.md](02-servers-and-ssh.md), HST-051) |

### CLI-033 Second signal
**Tier:** Core
On a second SIGINT, SIGTERM or SIGHUP during the orderly stop, `starshift` shall end at once: it waits for no step, no hook and no orderly closing of connections, it ends its child processes with SIGKILL, and it removes its runtime directory ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-011) without waiting. Before it ends, it shall write one line to standard error. For a command that changes servers the line states that the state on servers can be incomplete, names the operation identifier, and names `status`, `recover` and running the command again as next actions ([00-overview.md](00-overview.md), section 6.4); for a command that changes no server it says so and names running the command again. The exit class is 130 or 143, according to the first signal received, whichever signal the second is.

## 8. Local log files

### CLI-034 Location of local log files
**Tier:** Core
For every invocation that changes servers or runs a build, `starshift` shall write the operation log (CLI-025) to one new file on the operator machine, as the table states. Commands that only read from servers write no file unless `--log-file` is given, and commands that neither contact a server nor build never write one. When the directory cannot be created or a file cannot be written, `starshift` writes one warning to standard error and continues: this never fails a command and never changes its exit class. The warning has the code `log.not_written`. An existing folder of `starshift` that grants access to the group or to others, the directory that `STARSHIFT_LOG_DIR` names included, is not such a failure: the command is refused with exit class 4 and the code `log.directory_not_private` before it does anything else ([16-security.md](16-security.md), SEC-026).

| Aspect | Rule |
|---|---|
| Directory | `STARSHIFT_LOG_DIR` if set; otherwise `$XDG_STATE_HOME/starshift/logs`; otherwise `~/.local/state/starshift/logs`. A value of `XDG_STATE_HOME` that is not an absolute path is ignored |
| File name | `<start time in UTC>-<command>-<first 8 characters of the operation identifier>.jsonl`, for example `20261229T101502Z-deploy-5c1e9a0b.jsonl` |
| Permissions | The directory is created with mode `0700`, each file with mode `0600` |
| One file per invocation | A later invocation never appends to a file |
| `--log-file <path>` | The operation log is also written to the path, with mode `0600`. An existing file is replaced. The file is not subject to CLI-037 |
| `STARSHIFT_LOG_FILES=off` | No file is written in the directory; `--log-file` still works |

### CLI-035 Content and size of a local log file
**Tier:** Core
A local log file shall record the events of CLI-025 at the debug level, whatever verbosity was selected: among them the output of builds and hooks, each command that `starshift` ran on the operator machine or on a server, and every error in full. It shall not contain a secret value in any form that redaction recognises, log lines retrieved by `logs`, the output of commands run with `exec`, `run`, `server exec` or `server shell`, the output of a secret command, or values of environment variables of the operator machine other than the names of the variables of CLI-010 that were set. A file, also one written through `--log-file`, shall never grow beyond `50 MiB`, counted over the events of every level, and the table states what is left out. Where another document states that complete output is written to the local log file, that is subject to this limit.

| Part of the file | Rule |
|---|---|
| The first `41 MiB` | Every event is written as it occurs |
| At `41 MiB` | One event of the type `warning` with the code `log.truncated` is written, and the warning is shown to the operator once. From then on, `debug` events and the output of builds, hooks and containers are not written; the output of a container has no kept end |
| From `41 MiB` to `49 MiB` | Events of the other levels are written. For each hook entry and each build whose output was cut, when it ends: one event of the type `warning` with the code `log.output_cut`, which states the number of bytes left out in `omitted_bytes` and is not shown to the operator, followed by the last `64 KiB` of that output. All of these are written in order of occurrence while they fit. Where a kept end does not fit, only its `log.output_cut` event is written; an event that does not fit is left out |
| The last `1 MiB` | Reserved for the final status: the errors, the final summary and the `operation.finished` event. Errors that do not fit are left out. `operation.finished` is always written, as the last line, and states in `omitted_events` the number of events, other than `debug` events and output, that were left out |

### CLI-036 Events are written as they occur
**Tier:** Core
Every event of the operation log shall be written to the local log file when it occurs and not collected until the end: after a signal, a kill of the process or a crash, the file holds every event up to the last completed step, within the limit of CLI-035. A step whose result was not received shall be recorded as started and not as finished: where the process lives on, the step ends with one `step.progress` event with the outcome `unknown`, and no `step.finished` event follows.

### CLI-037 Retention of local log files
**Tier:** Core
At the start of every invocation that writes a local log file, `starshift` shall delete from its log directory the files that match its file name pattern and are older than `STARSHIFT_LOG_MAX_AGE_DAYS` days (default 30) or are not among the newest `STARSHIFT_LOG_MAX_FILES` files (default 100). The file of the invocation itself counts among the newest files, so with the default the directory holds at most 100 files when the invocation starts to write. The file of another invocation that still runs, which that invocation shows by a lock it holds on the file until its process ends, is never deleted and not counted, so the directory can hold more files than the limit meanwhile. The age of a file is the start time in its name, not a time of the file system. Files that do not match the pattern are not touched, and a failure to delete a file is reported once as a warning with the code `log.not_deleted` and does not fail the command.

### CLI-038 Log files stay local
**Tier:** Core
`starshift` shall never send a local log file anywhere, shall collect no usage data and shall contact no service of its own. Local log files are diagnostic data, separate from the audit log on each server ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025): deleting them changes nothing on any server. The first line of a file, the `log.header` event, is enough to identify the invocation; the export of events to a telemetry system is not part of Release 1 ([18-deferred-and-excluded.md](18-deferred-and-excluded.md), section 1).

## 9. Completion and version

### CLI-039 Shell completion
**Tier:** Release 1
`starshift completion <shell>` shall write a completion script for `bash`, `zsh` or `fish` to standard output; another name is a usage error with exit class 2. The command never changes a start-up file of a shell. With the script loaded, the shell shall complete what the table lists. The shell is named as it is typed, so `Bash` is another name (`usage.invalid_value`), and a command line without a shell is a usage error as well (`usage.missing_argument`).

| Completed | Source |
|---|---|
| Command and subcommand names | The commands of CLI-042. After a first word that is no command, such as an alias, nothing is completed: an alias is not expanded for completion |
| Option names | The options of the command being typed, including the global options that apply to it; before the command, the global options. An option that was typed and has no effect a second time is not offered again |
| Fixed values of options | For example `text` and `json` for `--output`, only `text` where standard output is a payload (CLI-006), the hook points for `--skip-hook`, `completed` and `rerun` for `--hooks`, and `all` for `--tail` |
| Names of environments, servers, services and tasks | The local configuration file: the one that `--config` on the command line being completed names, otherwise `STARSHIFT_CONFIG`, otherwise the file found in the current directory. Servers and services are those of the environment that `--environment` on that command line names, otherwise of the environment that the file gives without a selection (CFG-024), otherwise of every declared environment. A server name and a group name complete a term of `--servers`, an enabled service a term of `--services`, with `all` and after a comma, a plus sign or the hyphen of an exclusion; a stateful service completes `--update-stateful` and `--stateful`; a task or a service the argument of `run`, and a service the argument of `logs`, `exec` and the service commands |
| File paths | For options that take a path, and for the arguments after `--` |

### CLI-040 Completion has no side effects
**Tier:** Release 1
Producing a completion script or completion candidates shall contact no server, registry or other network service, name resolution included; resolve no secret; run no hook, alias or other command of the configuration; take or inspect no lock; and write no file, log files and caches included. To produce candidates, `starshift` may read the local configuration file and render it if it is a template; when the file is missing, cannot be read or is invalid, completion offers no names from it and prints nothing to standard error. Candidates should be produced within `200ms` for a configuration file of `1 MiB`. The rules of the table complete this requirement.

| Subject | Rule |
|---|---|
| Template file | Rendered for the names: its functions read only the environment variables that they name and run nothing ([01-configuration.md](01-configuration.md), CFG-020, CFG-021), so rendering has none of the effects above |
| Invalid file | A file that cannot be found, read or rendered, or that fails the checks of its structure, gives no names at all. An environment whose effective configuration is not valid gives no names of servers, services and tasks; the names of the environments still complete `--environment` |
| When the file is read | Only for a word that names something of the configuration: the names of commands, options and fixed values are produced without it |
| The request for candidates | No command (CLI-004): it checks no variable of CLI-010, reads of them only `STARSHIFT_CONFIG`, and writes nothing to standard error in any case. A result that cannot be written to standard output ends it with exit class 1 and no message |

### CLI-041 The `version` command
**Tier:** Core
`starshift version [--short] [--output text|json]` shall print the information of the table about the program itself and end with exit class 0; it reads no configuration, writes no file and does not look for newer versions. `--short` prints only the version number and a line feed; it takes precedence over `STARSHIFT_OUTPUT`, and together with `--output json` on the command line it is a usage error (CLI-008). `--output json` writes a document with the schema identifier `version/v1` and the members of the table. `version` should end within `50ms`.

| Line of the text form | Member | Content |
|---|---|---|
| Version | `version` | The version number of `starshift` |
| Revision | `revision` | The source revision the program was built from; `null`, and `not recorded` in the text form, for a build that recorded none |
| Built | `built_at` | The time of the commit that the program was built from, in UTC. No time of the build itself is embedded ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-007). `null`, and `not recorded` in the text form, for a build that recorded none |
| Platform | `platform` | Operating system and processor architecture of the program |
| Configuration format | `configuration_formats` | The configuration format versions that this version reads |
| State format | `state_formats` | The state format versions that this version reads and writes |
| Schemas | `schemas` | The schema identifiers of the JSON documents that this version writes |
| Docker Engine | `minimum_engine_version` | The minimum Docker Engine version supported on servers: 29.8.2 |
| Ingress | `ingress` | The repository of the ingress image, the lines that this version supports, and the minimum supported version of Caddy, as an object in the JSON document; `null`, and `not set` in the text form, in a version that names none |

## 10. Index of commands

### CLI-042 Commands and their owning documents
**Tier:** Core
`starshift` shall accept the commands of the table and no others; a name declared under `aliases` expands to one of them ([13-hooks.md](13-hooks.md), HKS-025), and `help` is no command (CLI-002). Each command is defined, with its synopsis, options, behaviour and exit classes, in the requirement that the table names.

| Command | Owning document and requirement |
|---|---|
| `init` | [01-configuration.md](01-configuration.md) (CFG-040) |
| `config validate`, `config render`, `config show`, `config schema` | [01-configuration.md](01-configuration.md) (CFG-041, CFG-042, CFG-043, CFG-046) |
| `server check`, `server setup`, `server trust` | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-043, HST-045, HST-029) |
| `server exec`, `server shell` | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-050, HST-051) |
| `build` | [03-build-and-images.md](03-build-and-images.md) (IMG-022) |
| `deploy` | [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-011) |
| `rollback` | [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-038) |
| `releases` | [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-041) |
| `recover` | [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-022 to STA-024) |
| `lock status`, `lock freeze`, `lock unfreeze`, `lock evict` | [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-016, STA-017, STA-018, STA-019) |
| `audit` | [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-028) |
| `ingress status`, `ingress setup`, `ingress upgrade`, `ingress logs`, `ingress remove` | [06-ingress.md](06-ingress.md) (ING-040, ING-041, ING-042, ING-045, ING-046) |
| `maintenance on`, `maintenance off` | [06-ingress.md](06-ingress.md) (ING-037, ING-038) |
| `ingress hash-password` | [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-020) |
| `service start`, `service stop`, `service restart` | [08-services.md](08-services.md) (SVC-053, SVC-052, SVC-054) |
| `service update` | [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-011) |
| `volume remove` | [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-040, DAT-043) |
| `run` | [10-tasks-and-commands.md](10-tasks-and-commands.md) (TSK-005) |
| `exec` | [10-tasks-and-commands.md](10-tasks-and-commands.md) (TSK-021) |
| `secrets check` | [12-secrets.md](12-secrets.md) (SCT-031) |
| `status` | [14-operations.md](14-operations.md) (OPR-001) |
| `logs` | [14-operations.md](14-operations.md) (OPR-016) |
| `doctor` | [14-operations.md](14-operations.md) (OPR-023) |
| `remove` | [14-operations.md](14-operations.md) (OPR-030) |
| `prune` | [14-operations.md](14-operations.md) (OPR-036) |
| `version`, `completion` | This document (CLI-041, CLI-039) |
