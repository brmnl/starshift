# Commands and options

Every command of `starshift` with its options, its examples and its exit classes. The list is written from the definitions of the help output, so `starshift <command> --help` prints the same. [15-cli-and-output.md](../spec/15-cli-and-output.md) states the rules that hold for every command, [error-codes.md](error-codes.md) lists the error codes, and [configuration.md](configuration.md) the keys of the configuration.

```
starshift [global options] <command> [options] [arguments]
```

Every command accepts these global options. The tables of the commands list the further global options that a command accepts.

| Option | Meaning | Default |
|---|---|---|
| `--verbose, -v` | Show more detail; can be given twice | off |
| `--quiet, -q` | Show warnings and errors only | off |
| `--no-color` | Turn colour off | off |
| `--help, -h` | Print help | off |

## Everyday commands

### `init`

Create a starter configuration file.

```
starshift init [--project <name>] [--address <address>] [--image <repository>] [--config <file>] [--output text|json]
```

Creates a configuration file with the project name, one entry for each address and one service web, and writes nothing else. It derives the project name from the name of the current directory and looks whether the directory of the new file holds a Dockerfile; the output states where each value came from and what is left to fill in. It adds no route, no published port and no readiness check, so nothing becomes reachable. An existing configuration file is never overwritten. The command changes no server and asks for no confirmation. It contacts no server and runs nothing of the project.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--project <name>` | Set the project name | derived from the name of the current directory |
| `--address <address>` | Add a server with that address; may be repeated | none |
| `--image <repository>` | Set the repository of the image, without a tag | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Name the file to create; the name must not end in .tmpl | STARSHIFT_CONFIG, otherwise starshift.yaml |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift init
starshift init --address 192.0.2.10 --image registry.example.com/myapp
starshift init --project myapp --config deploy/app.yaml
```

| Exit class | When |
|---|---|
| 0 | The file was created |
| 1 | The file could not be written, or it was created and the result could not be written |
| 2 | The command line is not valid, or no project name results from the name of the current directory |
| 4 | A configuration file exists already; nothing was written |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `deploy`

Deploy a version.

```
starshift deploy [--version <version>] [--working-tree] [--allow-dirty] [--no-cache] [--pull] [--servers <selection>] [--services <selection>] [--recreate] [--yes] [--lock-wait <duration>] [--dry-run --offline] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Deploys one version of the project to the targeted servers of the selected environment. The command resolves the image of every service to its digest, through the Docker Engine of one targeted server, takes the lock of the project and environment on every targeted server, checks each server, observes what it holds and prints the plan: one action for each application service on each server. It then makes sure that every server holds every image, resolves the secrets, writes the release record, creates the network of the project where it is missing, and replaces the services in the batches of the plan. A service is replaced with overlap unless its replacement mode is stop-first: the new container is ready before the former one is retired, and a new container that does not become ready leaves the former one serving. Deploying a version that is deployed changes nothing and ends with exit class 0. Running the command again after an interruption continues the release from what the servers hold. A plan that removes a service needs a confirmation, which --yes gives.

With --version the command deploys an existing version and builds nothing. Without it the command builds the project image from a snapshot of the commit. It publishes the image under the version tag to its registry, where the version is not published yet, or, for a project without a registry, delivers it through a local registry on 127.0.0.1 of this machine, which each server reaches through its SSH connection. A stateful service that its server lacks is created before an application service is touched, and an existing one is left as it is. A service that needs a part which this version does not hold yet is refused before a server is changed, and the error names the part.

The entries of the hook points run on this machine; entries with in: release are refused in this version.

With --dry-run --offline the command prints the plan without contacting a server: the targeted servers, their order and batches, the services of each with their rendered definitions, and the hook points that would run.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--version <version>` | Deploy an existing version: nothing is built | the version is built |
| `--recreate` | Create a new release and replace every selected service, also where nothing changed | off |
| `--dry-run` | Print what would change and change nothing | off |
| `--offline` | Only with --dry-run: contact no server | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |
| `--skip-capacity-check` | Turn the refusals of the capacity check into warnings | off |
| `--update-stateful <service>` | Update that stateful service in this deployment; may be repeated | none |
| `--allow-major-version` | Permit a detected major-version change of a stateful service | off |
| `--allow-ipv6-route-hazard` | Lower the finding about the IPv6 default route from blocking to warning | off |
| `--working-tree` | Build from the directory on disk | off |
| `--allow-dirty` | Allow a working-tree build with uncommitted changes | off |
| `--no-cache` | Build without cached layers | off |
| `--pull` | Check for newer base images | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers |
| `--services <selection>` | Limit the command to the selected services | all application services |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift deploy --version 4f2a91c
starshift deploy --version 4f2a91c --servers web3,web4 --yes
starshift deploy --version 4f2a91c --dry-run --offline
starshift deploy --version 4f2a91c --environment production --output json
```

| Exit class | When |
|---|---|
| 0 | Every targeted server serves the release, or nothing needed to change; the offline plan was printed |
| 1 | A step failed, and what is being served is what was served before |
| 2 | The command line or a selection is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a held lock, a freeze, a missing confirmation, a server that cannot be reached or fails a check, an image that cannot be resolved or pulled, a secret that cannot be resolved, or a part that this version does not hold yet |
| 5 | Targeted servers were left on different releases, a service is left without a container, or a server or its lock was lost after the first change there |
| 6 | Every targeted server serves the release, and a later step failed, such as writing the result |
| 130 | SIGINT ended the deployment before its work was complete |
| 143 | SIGTERM or SIGHUP ended the deployment before its work was complete |

### `rollback`

Return to an earlier release.

```
starshift rollback [<release>] [--servers <selection>] [--services <selection>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Brings the targeted servers of the selected environment back to a release that succeeded on them earlier, from the release records on the servers: it builds nothing and takes no definition of a service from the configuration. Without \<release> the target is the previous release of the targeted servers, which must be one release; otherwise the command lists the previous release of every server and asks for an identifier. The target is resolved once, and the plan, the question and every proposal to run the rollback again name its identifier.

The command reaches and checks every targeted server, reads its records, looks up the images that they name and prints the plan: one action for each application service of the release on each server, and the checks that precede every change. It always asks before it takes the lock, which --yes answers; without --yes and without a terminal it changes nothing. Under the lock it computes the plan again, which must hold nothing that was not shown, pulls an image that a server does not hold, resolves the secrets that the recorded definitions name, and replaces the services as a deployment does, in the same batches. Each server that it changes gets a record of the kind rollback with the identifier of the restored release. A server on which everything matches and whose current release is the restored one is unchanged. Running the command again after an interruption completes the rollback.

A rollback restores the image and the stored definition of each application service. It restores no data, no database schema and no stateful service: an existing one is left as it is, and one that has a record and no container is created again from that record, unless --services limits the rollback.

The values of secrets are those that their sources return at the time of the rollback: a credential that was revoked at its source is not brought back. A secret that a record names is delivered only where the configuration gives it to the same service on the same server.

This version restores application services without a route. A release whose record holds a part which this version does not hold yet, and the removal of a service that the record does not hold, are refused before a server is changed, and the error names the part. The entries of the hook points run as in a deployment, without those of pre-switch.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--dry-run` | Print the checks and the plan, change nothing | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |
| `--skip-capacity-check` | Turn the refusals of the capacity check into warnings | off |
| `--allow-ipv6-route-hazard` | Lower the finding about the IPv6 default route from blocking to warning | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers |
| `--services <selection>` | Limit the command to the selected services | every application service that the record of the release holds |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift rollback
starshift rollback 20261229-143015-3f9a1c2b --yes
starshift rollback 20261229-143015-3f9a1c2b --servers web3,web4 --yes
starshift rollback 20261229-143015-3f9a1c2b --services web --output json
```

| Exit class | When |
|---|---|
| 0 | Every targeted server serves the restored release, or nothing needed to change |
| 1 | A step failed, and what is being served is what was served before |
| 2 | The command line or a selection is not valid, or the release identifier has not its form |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: the previous releases of the targeted servers are not one release, a check failed on a server, a held lock, a freeze, a missing confirmation, a server that cannot be reached, an image that cannot be pulled, a secret that cannot be resolved or that the configuration does not give to the service, or a part that this version does not hold yet |
| 5 | Targeted servers were left on different releases, a service is left without a container, or a server or its lock was lost after the first change there |
| 6 | Every targeted server serves the restored release, and a later step failed, such as writing the result |
| 130 | SIGINT ended the rollback before its work was complete |
| 143 | SIGTERM or SIGHUP ended the rollback before its work was complete |

### `status`

Show what the servers run.

```
starshift status [--servers <selection>] [--services <selection>] [--containers [--all] [--release <id>]] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Shows what exists of the project and environment on every targeted server, as the command observes it: for each server its current release, its lock, a freeze, a run that was interrupted, hook entries without a recorded outcome and whether it holds an ingress, and for each service its state, the release and the health of its current container, its containers and its leftovers. The state of a service and the health of its container are separate values: a container is never shown as ready because it runs. The command compares what the records state with what it observes and reports each difference as a problem with its next action: a service that is down or has no container, a service that is being replaced while no operation holds the lock, a record that is missing, a leftover, an unhealthy container, a container that no record names, and a run that was interrupted. A value that could not be observed is shown as unknown, never as a healthy value, and a server that cannot be reached is shown with the reason while the others are shown in full. With --containers the command lists the containers in place of the tables, each with its role: current, successor, leftover, task or unaccounted. The command changes no server and asks for no confirmation: it takes no lock, writes no audit entry, resolves no secret and works while another operation holds the lock. The observation of one server is limited to 30s. The text form is no stable interface; programs use --output json. This version does not read the ingress: the routes of a service with routes and the state of an ingress that exists are shown as unknown.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--containers` | List the containers in place of the status tables | off |
| `--all` | With --containers: include every container, whatever its state | off |
| `--release <release>` | With --containers: limit the list to one release | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--services <selection>` | Limit the command to the selected services | all services |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift status
starshift status --servers web --services web,worker
starshift status --environment production --output json
starshift status --containers --all
```

| Exit class | When |
|---|---|
| 0 | Every targeted server was observed, and no problem was found |
| 2 | The command line or a selection is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | The OpenSSH client is missing or too old, or the connections could not be prepared |
| 5 | A targeted server, or a value on a reachable server, could not be observed; the others are shown |
| 7 | Every targeted server was observed, and at least one problem was found |
| 130 | SIGINT ended the command before every targeted server was observed |
| 143 | SIGTERM or SIGHUP ended the command before every targeted server was observed |

### `logs`

Print the output of containers.

```
starshift logs [--services <selection>] [--servers <selection>] [--release <id>] [--since <time>] [--until <time>] [--tail <n>|all] [--follow] [--no-timestamps] [--environment <name>] [--config <file>] [--timeout <duration>]
       starshift logs <service> --kept [--servers <selection>]
```

Prints the output of containers of the project and environment, read through the log interface of the Docker Engine of each selected server. Without --release the command reads the running containers of each selected service and, where none runs, the container of the service that was created last, such as the kept container of a service that is stopped on purpose. Task containers are not read. Every line begins with its server, its service and its release, and with the timestamp of the Docker Engine. Without --follow the output is grouped by server and then by service; the command does not sort lines by their timestamps. Lines go to standard output, notices and errors to standard error. On a terminal, control characters are shown in an escaped form, except the tab character and sequences that only set colour or style; a line of more than 64 KiB is split. With --kept and the name of one service the command prints the newest kept log tail of that service on each selected server that has one, as it was stored. The command changes no server and asks for no confirmation: it takes no lock and resolves no secret. It cannot recognise a secret value and removes no sensitive data from the output of an application. It returns only what the Docker Engine still holds: the log of a container exists as long as the container, the amount of history depends on the log driver and its rotation, and the drivers local, json-file and journald can be read. A container whose log driver cannot be read is named in a notice, and the others are read. The lines are never written to the local log files of starshift.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--release <release>` | Read the containers of that release, whatever their state | none |
| `--since <time>` | Print lines from this time on: an RFC 3339 timestamp, or a duration before the start of the command | none |
| `--until <time>` | Print lines before this time: an RFC 3339 timestamp, or a duration before the start of the command | none |
| `--tail <n\|all>` | Print the last n lines of each container within the range | 100; all with --since |
| `--follow, -f` | Print new lines as they arrive, until interrupted | off |
| `--no-timestamps` | Omit the timestamp of each line | off |
| `--kept` | Print the newest kept log tail of the one service that the argument names | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--services <selection>` | Limit the command to the selected services | all services |
| `--timeout <duration>` | End the command after this time; with --follow this is no failure | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift logs --services web
starshift logs --services web --servers web1 --since 15m --tail 500
starshift logs --services web --follow
starshift logs web --kept
```

| Exit class | When |
|---|---|
| 0 | Every selected server was read, also when the range holds no line; following ended because every followed container stopped or the limit of --timeout was reached |
| 1 | A selected server could not be reached, the Docker Engine refused a read, no container matches the selection, no selected server has a kept log tail of the service, or the connections of all followed containers were lost; the lines that could be read are printed |
| 2 | The command line or a selection is not valid, or more containers are selected than are followed at the same time |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | The OpenSSH client is missing or too old, or the connections could not be prepared |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `run`

Run a task or a command in a new container.

```
starshift run <task> [--servers <selection>] [--release <id>] [--timeout <duration>] [--no-volumes] [--no-secrets] [--keep] [--allow-concurrent] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--log-file <file>] [--output text|json] [-- <argument>...]
       starshift run <service> [options] -- <command> [<argument>...]
```

Runs a named task of the configuration, or an ad hoc command, once in a new container that is based on a service: the first argument names a task or a service. For a task the arguments after -- are added to the end of its command, and for a service they are the command and its arguments. Each reaches the container as one argument, and no shell interprets them.

The container has the image that the base service runs on the server, at its exact digest, or that of the release that --release names, and the settings of the base service as the configuration on this machine states them: its environment, its secrets, its volumes, its user and its limits, without its routes, its published ports and its exceptions to the safety settings. Without --servers the command creates exactly one container on one server: the server of the task, otherwise the first server of the base service. With --servers it runs on the selected servers of the base service at the same time, and each line of output begins with the name of its server.

The command changes a server: it creates and starts a container. It prints the server, the image, the mounts and the names of the secrets before it does so, takes the lock only to create and start the container, and asks for no confirmation. It then shows the output of the command as it is produced, standard output on standard output and standard error on standard error, with the values of secrets replaced, and ends with the exit status of the command: the final line on standard error states the run identifier, the server and the outcome. A container is removed after the exit status 0, unless --keep is given, and kept after every other one. At the time limit and on the first interrupt or termination signal the task is stopped, its container removed and the last lines of its log kept. Stopping a task part-way can leave its work half done: a task that changes data should get a limit with a wide margin. Every invocation is a new run, and nothing starts a task a second time.

This version waits for every run. The forms that act on an earlier run, a detached and an interactive run, raw output, the variables for one command and the image of a version are refused before a server is contacted, and the error names the option.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--release <id>` | Use the image of this release | the release of the image that the base service runs |
| `--version <version>` | Use the image of this version | none |
| `--env <name=value>` | Set a variable for this run; may be repeated | none |
| `--env-from-secret <name=secret>` | Fill a variable from a declared secret; may be repeated | none |
| `--no-volumes` | Mount no volume and no bind mount | off |
| `--no-secrets` | Deliver no secret | off |
| `--interactive, -i` | Keep standard input open | off |
| `--tty, -t` | Allocate a terminal | off |
| `--raw` | Write the output byte for byte, without redaction | off |
| `--detach, -d` | Start the task and return | off |
| `--keep` | Keep the container after a successful run | off |
| `--allow-concurrent` | Start a named task although an earlier run of it is running | off |
| `--list` | List the task containers of the project and environment | off |
| `--status <id>` | Show the state of an earlier run | none |
| `--logs <id>` | Print the log of an earlier run | none |
| `--wait <id>` | Wait for an earlier run | none |
| `--cancel <id>` | Stop an earlier run and remove its container | none |
| `--remove <id>` | Remove the container of a finished run | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the server of the task, otherwise the first server of the base service |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the time of the task; 0s means no limit | that of the task, or 10m for an ad hoc command |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift run migrate
starshift run migrate --timeout 30m -- --step 3
starshift run web -- bin/console --version
starshift run web --servers web1,web2 --output json -- bin/check
```

| Exit class | When |
|---|---|
| 0 | The command of the task exited with the status 0; with several servers, every command did |
| 1 | The time limit expired, or the container could not be created or started; with several servers, a command exited with another status. A command that ran to its end on one server gives its own exit status, 0 to 255, in the place of an exit class |
| 2 | The command line is not valid: the first argument names neither a task nor a service, a service is named without a command, or a selected server does not run the base service |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before a container was created: the base service is not deployed on the server, the release is not kept there, a held lock, a freeze, a server that cannot be reached or fails a check, a secret that cannot be resolved, storage that is missing or in use, an earlier run of the task that is running, or a part that this version does not hold yet |
| 5 | The outcome of a run is not known: the connection or the lock was lost after the container may have been started |
| 130 | SIGINT ended the run: its task was cancelled |
| 143 | SIGTERM or SIGHUP ended the run: its task was cancelled |

### `exec`

Run a command in the running container of a service.

```
starshift exec <service> [--servers <selection>] [--interactive] [--user <user>] [--workdir <path>] [--timeout <duration>] [--environment <name>] [--config <file>] [--log-file <file>] [--output text|json] -- <command> [<argument>...]
```

Runs a command in the current container of an application service or of a stateful service, which has to be in the state running. The words after -- are the command and its arguments. Each reaches the container as one argument, and no shell interprets them: name one to use one, as in -- sh -c '\<command>'. To run a command in a new container, use run.

The command acts on one container on one server. For a service that runs on several servers, --servers has to select one of them.

It shows the output of the command as it is produced, standard output on standard output and standard error on standard error, and ends with the exit status of the command: the final line on standard error states the service, the server and the outcome. With --interactive the command reads the standard input of starshift until its end. The command resolves no secret, so the value of a secret that the output holds is not recognised and not replaced.

The command runs as the user of the container, or as the one that --user names, with the environment of the container and with no more privileges than the container has. It creates and starts no container and changes no release. It takes no lock: it works while a deployment runs and while a freeze is set. The audit log of the server records that the command was used, and not what was run.

Limits: the command is not the main process of the container. It ends when the container stops or is replaced by a deployment, which it does not delay. Its output is not part of the log of the container. It is not restarted, is not part of the release, and counts against the resource limits of the container. What it changes in the file system of the container is lost when the container is replaced, and what a person changes through it is drift, which is reported and not corrected. starshift cannot stop the command: after a signal, at the limit of --timeout and after a lost connection it may run on in the container, and nothing runs it again.

This version has no terminal, no raw output and no variables for one command: these options are refused before a server is contacted.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--interactive, -i` | Send standard input to the command until its end | off |
| `--tty, -t` | Allocate a terminal | off |
| `--raw` | Write the output byte for byte, without redaction | off |
| `--env <name=value>` | Set a variable for this command; may be repeated | none |
| `--env-from-secret <name=secret>` | Fill a variable from a declared secret; may be repeated | none |
| `--user <user>` | Run as this user of the container | the user of the container |
| `--workdir <path>` | Working directory in the container | that of the container |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the server of the service, where it runs on one |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift exec web -- cat /etc/os-release
starshift exec web --servers web2 -- sh -c 'ls -l /tmp'
starshift exec web --user root -- id
starshift exec db --interactive -- psql -U postgres shop < query.sql
```

| Exit class | When |
|---|---|
| 0 | The command exited with the status 0 |
| 1 | The command could not be started in the container, or it ended with the status 0 although the standard input of starshift could not be read to its end. Any other command that ran to its end gives its own exit status, 0 to 255, in the place of an exit class |
| 2 | The command line is not valid: no service or no command is named, the service is not defined, or not exactly one of its servers is selected |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before the command was started: the service is not in the state running on the server, or is disabled; the server cannot be reached or fails a check; or a part that this version does not hold yet |
| 5 | The outcome of the command is not known: the connection was lost, the limit of --timeout was reached, or the container was removed while the command ran |
| 130 | SIGINT ended the work on the command, which may run on in the container |
| 143 | SIGTERM or SIGHUP ended the work on the command, which may run on in the container |

## Releases and recovery

### `build`

Build and publish the versioned images.

```
starshift build [--services <selection>] [--version <version>] [--working-tree] [--allow-dirty] [--no-cache] [--pull] [--skip-hook <name>]... [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Builds the project image of the selected environment on this machine with Buildx, from a snapshot of the commit or, with --working-tree, from the directory on disk, and publishes it to its registry under the version tag. The version is --version, STARSHIFT_VERSION or the commit. The version tag is looked up first: a version that is already published is not built again, and a version tag that names another image is never moved. For a project without a registry the image is built and not published, and a later deployment builds it again. The command contacts no server. The output of the build is shown as it is produced; the result states the version and, for the image, its repository, its image ID, its reference with the release digest, its media type, its platforms, and whether it was built and published.

The entries of pre-build run before the build, and those of post-build on the built image before it is published: when one fails, nothing is published. Neither runs for a version that is already published. The entries of on-failure and finally run when the command has ended.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--version <version>` | The version of the build | STARSHIFT_VERSION, or the commit |
| `--working-tree` | Build from the directory on disk | off |
| `--allow-dirty` | Allow a working-tree build with uncommitted changes | off |
| `--no-cache` | Build without cached layers | off |
| `--pull` | Check for newer base images | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--services <selection>` | Limit the command to the selected services | all versioned images with building enabled |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift build
starshift build --version 1.4.0 --environment production
starshift build --working-tree --allow-dirty --output json
```

| Exit class | When |
|---|---|
| 0 | The image was published or was already published; without a registry it was built and checked |
| 1 | The build, the push or a hook entry failed, the registry could not be reached or rejected the credentials, the published image is not the built one, or the result could not be written |
| 2 | The command line, a selection or the version is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | A missing prerequisite, a refused source, a version tag that names another image, a published version with --no-cache or --pull, or a part that this version does not hold yet |
| 130 | SIGINT ended the build before it was published |
| 143 | SIGTERM or SIGHUP ended the build before it was published |

### `releases`

List releases.

```
starshift releases [<release>] [--definition] [--limit <number>] [--servers <selection>] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Lists the releases that the selected servers record for the project and environment. The output begins with the state of the environment: uniform when every server has the same current release, mixed when the current releases differ or only some servers have one, none when no server has one, and unknown when a server could not be read or its current release is not known. One line per release follows, newest first by the time of its newest record: the identifier, the version, the kind and the time of its newest record, the operator, and on how many servers the release is current, pending, failed or succeeded earlier. One line per server states its current release and marks a pending record as a run that is open or was interrupted. A record that cannot be read is not counted and is listed with its file; when it is newer than the newest succeeded record, the current release of its server is unknown. With \<release> the command shows that release in detail: for each server its records with sequence number, kind, status, reason and times, for each service the image, the definition hash, the replacement mode and the result, and the recorded state of each pre-switch entry. The current release is the release of the newest succeeded record: which containers run, and whether they match, is shown by status. The command reads all selected servers at the same time, takes no lock and changes nothing. A server that cannot be read is reported with its error, and the other servers are listed.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--definition` | With \<release>: also print the stored definitions of the services | off |
| `--limit <number>` | Set the number of releases to list, newest first | 20 |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the whole inventory |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift releases
starshift releases --servers web --environment production --limit 5
starshift releases 20261229-143015-3f9a1c2b
starshift releases 20261229-143015-3f9a1c2b --definition --output json
```

| Exit class | When |
|---|---|
| 0 | Every selected server was read, whatever its records state |
| 1 | One or more selected servers could not be read, \<release> is recorded on no selected server, or the limit of --timeout was reached; the others are listed |
| 2 | The command line or the selection of servers is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist |
| 4 | The OpenSSH client is missing or too old, or the connections could not be prepared |
| 130 | SIGINT ended the command before every selected server was read |
| 143 | SIGTERM or SIGHUP ended the command before every selected server was read |

### `recover`

State the outcome of hook entries that an interrupted run left.

```
starshift recover --hooks completed|rerun [--servers <selection>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

States the outcome of hook entries whose outcome is not known. The command changes records on servers. It starts no hook entry and no container, and it asks no question: the value of --hooks is the answer.

A pre-switch entry has an unknown outcome when it was started and its end was not recorded, for example because starshift was killed while the entry ran. deploy, rollback and remove are refused while there is one, because starshift never runs such an entry again by itself and never counts it as completed. Establish first what the entry did, then give the answer:

With the value completed the entry did its work: it is recorded as completed, and no deployment of the release runs it again. With the value rerun the entry did not do its work, or can run again: it is recorded as failed, and the next deployment of the release runs it.

The answer holds for every such entry on the targeted servers. An entry whose outcome is known keeps it. Where the record of a release cannot be read, the entries are not named. With --hooks completed no pre-switch entry of that release runs any more, also one that had not started before the interruption. Give --hooks rerun where this is not certain and the entries can run twice: every entry of the release then runs, except one that another targeted server records as completed.

The command takes the lock on every targeted server, or on none, and writes the audit log. Where the outcome of every entry is known it takes no lock, changes nothing and says so.

This version does not hold the report of interrupted runs, --resume and --abort: without --hooks the command is refused before a server is contacted. starshift status shows what an interrupted run left, and running the interrupted command again completes it.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--hooks <completed\|rerun>` | State the outcome of the hook entries whose outcome is not known | none |
| `--resume` | Continue an interrupted run; not with --abort | off |
| `--abort` | Return to the current release; not with --resume | off |
| `--skip-hook <hook point or entry>` | With --resume or --abort: skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift recover --hooks completed
starshift recover --hooks rerun --servers web1
starshift recover --hooks rerun --output json
```

| Exit class | When |
|---|---|
| 0 | The outcome of every hook entry on the targeted servers is known, because the answer was recorded or because it was known before |
| 1 | The audit log of a server could not be written, and nothing was changed |
| 2 | The command line or a selection is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a held lock, a freeze, a server that cannot be reached or fails a check, or a part that this version does not hold yet |
| 5 | The answer could not be recorded on a server, or the lock on it was lost |
| 6 | The outcome of every hook entry is recorded on every targeted server, and a later step failed, such as an audit entry or writing the result |
| 130 | SIGINT ended the command before the answer was recorded |
| 143 | SIGTERM or SIGHUP ended the command before the answer was recorded |

### `lock status`

Show the locks of servers.

```
starshift lock status [--servers <selection>] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Shows, for each selected server, the lock of the project and environment and the server-wide lock, under which the shared ingress of the server is changed. Each lock is free or held. Whether a lock is held is read from the lock itself, never from the record of its holder or from a time. For a held lock the command shows the holder: operation identifier, command, operator, account and start time. A deployment settles its release only after it has taken the lock, so a holder names a release only where its record states one. A record of a holder whose lock is free is shown as stale: its operation was killed, or the server was restarted. The command also shows an eviction that was requested for the holder, and a freeze of the project and environment or of the whole server with its operator, time and reason. The command changes no server and asks for no confirmation: it takes no lock, changes no file and works while a lock is held, whose holder keeps it. A server that cannot be read is reported with its error, and the other servers are shown.

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the whole inventory |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift lock status
starshift lock status --servers web --environment production
starshift lock status --ssh-profile isolated --output json
```

| Exit class | When |
|---|---|
| 0 | Every selected server was read, whatever the state of its locks |
| 1 | One or more selected servers could not be read, or the limit of --timeout was reached; the others are shown |
| 2 | The command line or the selection of servers is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist |
| 4 | The OpenSSH client is missing or too old, or the connections could not be prepared |
| 130 | SIGINT ended the command before every selected server was read |
| 143 | SIGTERM or SIGHUP ended the command before every selected server was read |

## Services

### `service stop`

Stop a service on purpose.

```
starshift service stop <service> [--servers <selection>] [--skip-hook <name>] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Stops one service on purpose on the targeted servers. On each server the command records the service as stopped before anything else changes. The routes of a service with routes then answer 503, and the requests in progress have the drain timeout of the service to end. After that the container gets its stop signal, and is killed when its stop timeout has passed.

The service stays stopped: no deployment, no rollback, no recover, no restart of the Docker daemon and no reboot starts it. The container is kept, so that starshift logs still shows its log. The command removes no image, no volume and no release record, and it changes no other service. When a service that the named service needs is not ready on a targeted server, the command says so in a warning and proceeds.

The command reaches and checks every targeted server and observes the service there. When the service was never deployed to one of them, or its record cannot be read, nothing is changed on any server. The command takes the lock on every targeted server, or on none, and processes the servers one after another. It starts no further server after one on which it failed. The same command run again observes what is left and completes the stop.

The result holds one line for each server with the service, the release that is recorded for it there, and the result. It is unchanged only when the service was already stopped completely.

This version stops application services. A stateful service and --skip-hook are refused before a server is contacted, and the error names the part.

The entries of the hook points on-failure and finally run after everything else, when the lock is released.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | every server on which the service is placed |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Confirm the command where the environment sets confirm: true | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift service stop worker
starshift service stop web --servers web2
starshift service stop web --environment staging --output json
```

| Exit class | When |
|---|---|
| 0 | The service is stopped on every targeted server, also where it was stopped before |
| 1 | The command failed on the first server, and what is being served there is what was served before |
| 2 | The command line is not valid, the service is not declared, or --servers selects no server on which it is placed |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a held lock, a freeze, a disabled service, a service that was never deployed to a targeted server, a record that is missing or cannot be read, an ingress that does not run, a server that cannot be reached or fails a check, a missing or declined confirmation, or a part that this version does not hold yet |
| 5 | The service is stopped on some servers and not on another, its routes could not be changed, or its container could not be stopped after its routes answered 503 |
| 6 | The service is stopped on every targeted server, and a later step failed, such as an audit entry or writing the result |
| 130 | SIGINT ended the command before its work was complete |
| 143 | SIGTERM or SIGHUP ended the command before its work was complete |

### `volume remove`

Delete volumes with their data.

```
starshift volume remove <volume>... [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
       starshift volume remove --ingress [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--environment <name>] [--config <file>]
```

Deletes the named volumes that starshift created for the project and the selected environment, with all data in them. It does nothing else, and no other command deletes a volume. The deletion cannot be undone, and starshift keeps no copy.

A volume is named as in the configuration, such as pgdata, also when the configuration no longer declares it, and the asset volume of a service as \<service>-assets. The full name that Docker shows is not taken, no option selects all volumes, and no pattern is matched. The command acts on every selected server that holds a named volume, by default on every server of the environment.

It refuses, and deletes nothing, when a name is that of an external volume or is a path, when no server holds a volume of the name, when a volume does not carry the labels of the project and environment, and when a container, running or stopped, references a volume. The message names the containers and what removes them.

The command reaches and checks every selected server and prints the plan: for each volume its server, the time of its creation, what declares it, and its size. With --dry-run it ends there. The confirmation is the text \<project>-\<environment>, which has to be typed; --yes gives it. The command then takes the lock on every server that holds a named volume, or on none, and makes every check again. A volume that was created again under the same name since the plan was shown is refused.

The volumes are deleted one after another. The first error ends the command on every server, and its message lists what was deleted, what was kept and what is not known, and the command that continues.

The entries of the hook points on-failure and finally run after everything else, when the lock is released. A dry run runs none. This version does not delete the volumes of the ingress and does not skip hook entries: --ingress and --skip-hook are refused before a server is contacted.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--ingress` | Delete the volumes of a removed ingress instead | off |
| `--dry-run` | Print the plan and delete nothing | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | every server of the environment that holds a named volume |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift volume remove pgdata --dry-run
starshift volume remove pgdata uploads --servers db1
starshift volume remove web-assets --yes --output json
```

| Exit class | When |
|---|---|
| 0 | Every named volume was deleted; the plan of a dry run was printed |
| 1 | The engine of a server refused the first deletion, or the audit log could not be written: nothing was deleted; or the plan of a dry run could not be written |
| 2 | No volume is named, a name is given together with --ingress, or a selection is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a name that matches no volume, an external volume, a path, a volume without the labels, a volume that a container references, a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached, or a part that this version does not hold yet |
| 5 | Some volumes were deleted and others were not, a server was lost, or the outcome of a deletion is not known |
| 6 | Every named volume was deleted, and a later step failed, such as an audit entry or writing the result |
| 130 | SIGINT ended the deletion before its work was complete |
| 143 | SIGTERM or SIGHUP ended the deletion before its work was complete |

## Servers and ingress

### `server check`

Check whether servers are ready for deployments.

```
starshift server check [--servers <selection>] [--strict] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Examines the selected servers and reports whether starshift can deploy to them. Each item is a finding with its identifier, its result, what was observed, what the check needs and what to do, under the headings Connection, Platform, Docker and State: the connection and the account, the host key, the sessions that the SSH service permits, what a session prints, the operating system and the architecture, the shell and the utilities of the fixed scripts, the Docker Engine with its version, its mode, its control groups, its security options and its identity, the package and the settings of the engine, the free space on the file system of the data directory of Docker, with a warning below 2 GiB, and the state directory with its owner, its group and its mode. The first line of a server shows the account, the address, the port and the SSH profile, and the last line says ready or not ready and counts the blocking findings and the warnings. A server that cannot be reached is reported as a finding, and the other servers are examined. The command changes nothing on a server, takes no lock and runs no hook. On the operator machine it writes one thing: the engine identity of a server that the project has no record of, in the file .starshift/engines. To count the sessions it opens 10 at once on the connection of a server. A state directory whose owner, group or mode differs from root, the group of the Docker socket and 2770 fails its item, also where the account can use it, and server setup provides the step that corrects it.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--strict` | Count every warning as blocking for the exit class | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the whole inventory |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift server check
starshift server check --servers web --strict
starshift server check --ssh-profile isolated --output json
```

| Exit class | When |
|---|---|
| 0 | No finding is blocking on any selected server |
| 1 | The limit of --timeout was reached |
| 2 | The command line or the selection of servers is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid, or the identity file of a selected server does not exist |
| 4 | The OpenSSH client is missing or too old, or the connections could not be prepared |
| 7 | A finding is blocking on a server, which includes a server that could not be reached and an item whose result could not be established; with --strict, also a warning |
| 130 | SIGINT ended the command before every selected server was examined |
| 143 | SIGTERM or SIGHUP ended the command before every selected server was examined |

### `server setup`

Show or run the steps that prepare servers.

```
starshift server setup [--servers <selection>] [--apply] [--yes] [--grant-docker-access] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Determines what the selected servers lack and provides the steps that supply it. Without --apply it changes nothing: for each server it connects, evaluates the items of server check and writes the pending steps to standard output as one POSIX shell script that a person can read and run as root on that server; every other message goes to standard error. With several servers the scripts follow one another in the order of the inventory; select one server to save its script. The steps: refresh the package lists and install ca-certificates and curl; store the key that signs the packages of Docker; write the package source of Docker; install Docker Engine and verify it; with --grant-docker-access, add the account to the group of the Docker socket, which grants access equivalent to root; create the state directory /var/lib/starshift, or give one that exists the owner root, the group of the Docker socket and the mode 2770, after the command has stated what it found; complete it for the engine of the server. Docker Engine is installed on Debian 13, Ubuntu 24.04 and Ubuntu 26.04 without an engine and without a conflicting package; an installed engine is never upgraded or replaced. With --apply the command runs the script of each server on that server as root, one server after another: directly when the account is root, otherwise through sudo -n. It never asks for, accepts, stores or sends a password for sudo: where sudo needs one, permits the account nothing or is not installed, nothing is changed on that server, and the error says which it is. It shows the scripts and asks for a confirmation before the first change; --yes answers it. After the script it opens a new connection, records the engine identity where the project has none and evaluates the items again. The script stops at the first step that fails, completed steps are not undone, and running the command again continues with the pending steps. The command takes no lock.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--apply` | Run the steps on the servers | off |
| `--grant-docker-access` | Include the step that adds the account to the group of the Docker socket | off |
| `--skip-hook <hook point or entry>` | With --apply: skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the whole inventory |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift server setup
starshift server setup --servers web1 > setup-web1.sh
starshift server setup --apply --yes
starshift server setup --servers web1 --apply --grant-docker-access
```

| Exit class | When |
|---|---|
| 0 | No step is pending on any selected server; with --apply, all steps ran or nothing was pending, and no finding is blocking afterwards |
| 1 | With --apply: a step failed on a server, which includes a refusal by the script, or the audit entry of the start could not be written; the limit of --timeout was reached; without --apply: the script could not be written |
| 2 | The command line or the selection of servers is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | A server could not be reached; with --apply, no step ran on any server: the confirmation was declined or could not be asked, the script cannot run as root, or a server lacks something for which the command provides no step |
| 5 | With --apply: the outcome on a server is not known, or the steps ran on one server and failed or did not start on another |
| 6 | With --apply: the setup is complete on every server, and a later step failed, such as an audit entry or writing the result |
| 7 | Without --apply: steps are pending, or something is missing for which the command provides no step; with --apply: all steps ran, and a finding is still blocking |
| 130 | SIGINT ended the command before every selected server was settled |
| 143 | SIGTERM or SIGHUP ended the command before every selected server was settled |

### `server trust`

Record the host keys of servers.

```
starshift server trust [--servers <selection>] [--fingerprint <fingerprint>]... [--accept-new] [--replace] [--environment <name>] [--config <file>] [--ssh-profile operator|isolated] [--output text|json]
```

Records the host keys of servers in the file .starshift/known_hosts of the project, after they were confirmed. For each selected server the command reads the host keys that the server offers, without authenticating and without sending a credential. A server that the file already trusts needs no confirmation and is reported as trusted. For every other server the command shows the name, the address, the port and the type and SHA-256 fingerprint of each offered key. A server behind jump servers is handled hop by hop in the order of its route: each jump server and then the server, and a hop is reached only when every hop before it is trusted. On those the client authenticates. The fingerprints are what the network presented: compare them with values obtained through a trusted channel. On a terminal the keys are recorded only on the typed answer yes. Without a terminal the command asks nothing and records keys only with --fingerprint or --accept-new. A host key that differs from every recorded key is refused unless --replace is given. The command changes no server: it changes only files in the folder .starshift of the project, which are meant to be committed. This version does not read the engine identity of a server: the first command that reaches the engine records it.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--fingerprint <fingerprint>` | Record the offered keys that have this SHA-256 fingerprint, obtained from a trusted source, and ask no question; can be repeated; not with --accept-new; counts only when typed on the command line | none |
| `--accept-new` | Record the keys of a server or a jump server that no trust source knows, without comparison; not with --fingerprint or --replace; counts only when typed on the command line | off |
| `--replace` | Permit recorded host keys to be replaced by the confirmed keys; counts only when typed on the command line | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the whole inventory |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift server trust
starshift server trust --servers web1 --fingerprint SHA256:wUG3LB6bLGIOiS7R4JdBBeEtTAKMUSy4qRgjaXLxXkc
starshift server trust --servers web --ssh-profile isolated --output json
starshift server trust --servers web1 --replace
```

| Exit class | When |
|---|---|
| 0 | The project file trusts every selected server |
| 1 | The limit of --timeout was reached, or the result could not be written; the error names the recorded host keys |
| 2 | The command line or the selection of servers is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | A confirmation was declined or could not be asked for, no fingerprint matched, a recorded key differs and --replace is absent, a server could not be reached, or the OpenSSH client is missing or too old |
| 130 | SIGINT ended the command before every selected server was settled |
| 143 | SIGTERM or SIGHUP ended the command before every selected server was settled |

### `ingress logs`

Print the log of the shared ingress.

```
starshift ingress logs [--tail <n>|all] [--since <time>] [--until <time>] [--follow] [--no-timestamps] [--servers <selection>] [--environment <name>] [--config <file>] [--timeout <duration>]
```

Prints the log of the ingress container of each selected server, read through the log interface of the Docker Engine: the messages of Caddy and the access log entries of every project on the server. Every line begins with the name of its server and the timestamp of the Docker Engine. Without --follow the output is grouped by server; the command does not sort lines by their timestamps. Lines go to standard output, notices and errors to standard error. On a terminal, control characters are shown in an escaped form, and a line of more than 64 KiB is split. The command changes no server and takes no lock. It returns only what the Docker Engine still holds: the log of a container exists as long as the container, and its oldest lines are discarded first. The lines are never written to the local log files of starshift. An access log entry can hold the address of a client and the path of a request.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--since <time>` | Print lines from this time on: an RFC 3339 timestamp, or a duration before the start of the command | none |
| `--until <time>` | Print lines before this time: an RFC 3339 timestamp, or a duration before the start of the command | none |
| `--tail <n\|all>` | Print the last n lines of each server within the range | 100; all with --since |
| `--follow, -f` | Print new lines as they arrive, until interrupted | off |
| `--no-timestamps` | Omit the timestamp of each line | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--timeout <duration>` | End the command after this time; with --follow this is no failure | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |

Examples:

```
starshift ingress logs
starshift ingress logs --servers web1 --since 15m
starshift ingress logs --follow
```

| Exit class | When |
|---|---|
| 0 | The log of every selected server was read, also when the range holds no line; following ended because every followed container stopped or the limit of --timeout was reached |
| 1 | A selected server could not be read, or the connections of all followed containers were lost; the lines that could be read are printed |
| 2 | The command line or a selection is not valid, or more servers are selected than are followed at the same time |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | A selected server has no ingress container, and every server was read; the OpenSSH client is missing or too old, or the connections could not be prepared |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

## Configuration and secrets

### `config validate`

Check the configuration file.

```
starshift config validate [--environment <name>] [--strict] [--allow-unset] [--config <file>] [--output text|json]
```

Runs the static validation of the configuration file and reports every error and warning with its file, line, column and key path, on standard error. Without --environment it checks the structure of the whole file and the effective configuration of every declared environment, or of default when none is declared; the environment production needs no selection. With --environment it checks the structure of the whole file and the effective configuration of that environment only. The command changes no server and asks for no confirmation. It contacts no server, resolves no secret, runs no hook and writes no file.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--strict` | Treat warnings as errors | off |
| `--allow-unset` | Report references to variables that are not set as warnings | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | every declared environment |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift config validate
starshift config validate --environment staging --strict
starshift config validate --config deploy/app.yaml --output json
```

| Exit class | When |
|---|---|
| 0 | The configuration is valid |
| 2 | The command line is not valid, or the environment is not declared |
| 3 | The configuration file cannot be found or read, or it is not valid; with --strict also when it has a warning |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `config show`

Print the effective configuration.

```
starshift config show [<key-path>] [--environment <name>] [--servers <selection>] [--provenance] [--config <file>] [--output text|json]
```

Prints the effective configuration of the selected environment as YAML: the base configuration with the entry of the environment merged over it and the variable references replaced. Comment lines before it state the project, the environment and the configuration file. With \<key-path>, such as services.web or services.web.command\[0], only that part is printed. With --servers, which selects exactly one server, the environment of each service on that server holds the variables of its server_environment entries. A default that is no value of its key, such as an unlimited memory, is stated in a comment. With --provenance a comment at the end of each line states where the value comes from: the file and the line, the entry of the environment, or the built-in default; in JSON the member provenance does. A secret is shown as a reference and is never resolved. A value under a sensitive name, a value that holds a variable with a sensitive name and the password of a URL are printed as \[redacted]; no option turns this off. The output is not guaranteed to be accepted as a configuration file. The command changes no server and asks for no confirmation. It contacts no server, resolves no secret, runs no hook and writes no file.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--provenance` | State the origin of every value | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | the configuration as it applies to every server |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift config show
starshift config show services.web --environment staging
starshift config show services.web.environment --servers web-1
starshift config show --environment staging --provenance
starshift config show --environment production --output json
```

| Exit class | When |
|---|---|
| 0 | The configuration was printed |
| 2 | The command line is not valid, no environment is selected where one is required, the environment is not declared, --servers does not select exactly one server, or the key path does not exist |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `config render`

Print the YAML text of the configuration.

```
starshift config render [--line-numbers] [--config <file>]
```

Prints the YAML text that starshift parses: the rendered output of a template file, whose name ends in .tmpl, or the content of a plain file. The text is printed unchanged: nothing is validated, no reference to a variable is replaced, and nothing is redacted, so a value that the template read from the environment is shown. With --line-numbers each line starts with its number, as the diagnostics about a template file count the lines. The command changes no server and asks for no confirmation. It contacts no server, resolves no secret, runs no hook and writes no file.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--line-numbers` | Prefix each line with its number in the rendered output | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--output <text\|json>` | Accept text only: the result is the text itself, and there is no JSON form | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift config render
starshift config render --line-numbers
starshift config render --config deploy/app.yaml.tmpl
```

| Exit class | When |
|---|---|
| 0 | The text was printed |
| 2 | The command line is not valid |
| 3 | The configuration file cannot be found or read, a limit is exceeded, or the template has an error; nothing is then written to standard output |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `config schema`

Print the JSON Schema of the configuration format.

```
starshift config schema [--format-version <n>]
```

Prints the JSON Schema of the configuration format, with which an editor completes and checks the keys of a configuration file. It holds every key with its description, type, default and allowed values. It covers the structure and the types only: whether a file is valid is decided by "starshift config validate". The schema applies to a plain file and to the output of "starshift config render", not to a template file. Every release publishes it at the address that the schema names, and a file that "starshift init" creates refers to this address. The command reads no configuration, contacts no server, resolves no secret, runs no hook and writes no file.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--format-version <n>` | Version of the configuration format whose schema is printed | the newest supported version |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--output <text\|json>` | Accept text only: the result is the schema itself, and there is no other form | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift config schema
starshift config schema --format-version 1
```

| Exit class | When |
|---|---|
| 0 | The schema was printed |
| 2 | The command line is not valid, or the version of the format is not supported |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

## Diagnosis and clean-up

### `doctor`

Diagnose the operator machine and the configuration.

```
starshift doctor [--environment <name>] [--config <file>] [--output text|json]
```

Runs a fixed set of checks on the operator machine and reports each as a finding with its identifier, its result, what was observed, what the check needs and what to do. The checks look at the configuration file and its validity, by the rules of config validate, at its references, at minimum_tool_version and at its routes; at the files that hook entries name and at the sources of the secrets; at the shell /bin/sh, which is needed only where a hook entry runs on the operator machine or a secret has a command source; at the OpenSSH client and its version; at the host keys that the project records for the servers; at Docker with Buildx, at the builder and at Git, which are needed only where the configuration builds an image; at the directory of the local log files; and at the environment variables with the prefix STARSHIFT_. A check that depends on one that did not pass is skipped and names it, and the check of the builder is skipped for a configuration that builds no image. The results are pass, warn, fail, skipped and unknown; a failed check and a check without a result are blocking findings. The output ends with a count per result. The command changes no server and asks for no confirmation. It contacts no server, resolves no secret, reads no value of a secret source, runs no hook and no command of the configuration, and writes no file. It starts two programs. The OpenSSH client prints its version. The docker program is started only where the configuration builds an image or delivers one through the local registry, with queries that only read: it states its version and that of Buildx, the Docker Engine with its image store, and the builders of Buildx. It asks the Docker Engine and the builders that the Docker configuration of the account names, also where one of them runs on another machine. Nothing is pulled, built, created or removed; Buildx notes the builder in use in its own folder, as on every use.

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift doctor
starshift doctor --environment production
starshift doctor --config deploy/app.yaml --output json
```

| Exit class | When |
|---|---|
| 0 | No finding is blocking |
| 2 | The command line is not valid, or the selection of the environment gives none |
| 7 | One or more findings are blocking, a configuration that cannot be found or is not valid included |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `remove`

Remove what was deployed.

```
starshift remove [--servers <selection>] [--services <selection>] [--stateful <names>] [--dry-run] [--yes] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Removes what starshift deployed for the project and the selected environment from the targeted servers. The command changes servers and asks for a confirmation, which --yes gives.

With --services it acts in the service scope: for each named service it removes the current container, also the kept container of a service that is stopped on purpose, the leftovers, the task containers and the record of the service. Networks, images, release records and all other services stay. A name can be that of a service which the configuration no longer declares, or has disabled, and which a record on a targeted server names; the plan marks it. The word all and a pattern select the enabled application services of the configuration. A stateful service is removed only when its name is given in full.

Without --services it acts on the project and environment as a whole: it removes every container of every application service and every task container. Where no stateful service remains on a server, it also removes the networks of the project and environment, the images that only its release records name, and its release records, its gates of hook entries and its kept log tails in the state directory, the release records last. A stateful service stays with its container, its record and the rest of the project and environment, and the result says so, unless --stateful names it: it is then removed with its container and its record. Its volumes stay in every case.

The command reaches and checks every targeted server, observes what each holds, and prints the impact plan: per server what is removed, what is kept and why, and which services stop. With --dry-run it ends there. After the confirmation it takes the lock on every targeted server, or on none, and computes the plan again: a plan that deletes an object which was not shown ends the command with nothing changed. It then processes the servers one after another. A running container gets its stop signal and the stop timeout of its service, and a container that the command has stopped never starts again. When a step fails, the command stops and does not start the next server; the same command again observes what is left and completes the removal.

The command never deletes a volume, a bind-mounted directory, the audit log of a server, an image in a registry, or anything of another project or environment. An object is deleted by the identifier that the server reported. A container, a network or a volume that has a name of the project and environment without its labels is listed as not managed by starshift and stays. An image that a container of any project uses stays, and no image is deleted on a server without the containerd image store. The directory of the state of the project and environment is deleted last, with the files of its lock; the two empty lock files stay, and no command deletes them.

This version removes services without a route. A service whose record names routes, and --skip-hook are refused before a server is changed, and the error names the part.

The entries of the hook points on-failure and finally run after everything else, when the lock is released. A dry run runs none.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--stateful <names>` | Also remove those stateful services; not with --services; may be repeated | none |
| `--dry-run` | Print the impact plan and change nothing | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--services <selection>` | Limit the command to the selected services | none: the project and environment as a whole |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift remove --dry-run
starshift remove --services worker --yes
starshift remove --stateful db --dry-run
starshift remove --servers web3 --environment staging --yes
starshift remove --dry-run --output json
```

| Exit class | When |
|---|---|
| 0 | Everything in scope was removed, or there was nothing to remove; the plan of a dry run was printed |
| 1 | A step failed before anything was changed on any server, or the plan of a dry run could not be written |
| 2 | The command line or a selection is not valid, or a name is known neither to the configuration nor to a record of a targeted server |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached or fails a check, a plan that grew after the confirmation, a hook entry with an unknown outcome, or a part that this version does not hold yet |
| 5 | The removal was completed in part: a step failed, or a server or its lock was lost, after the first change |
| 6 | The removal is complete on every targeted server, and a later step failed, such as an audit entry or writing the result |
| 130 | SIGINT ended the removal before its work was complete |
| 143 | SIGTERM or SIGHUP ended the removal before its work was complete |

### `prune`

Delete what is no longer needed.

```
starshift prune [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>] [--lock-wait <duration>] [--environment <name>] [--config <file>] [--timeout <duration>] [--log-file <file>] [--output text|json]
```

Deletes from the targeted servers what the project and the selected environment no longer need. The command changes servers and asks for a confirmation, which --yes gives. It creates no container, changes no route and stops nothing that is current.

It deletes the leftovers of services, which are containers that an interrupted run left and that are not current; the task containers that have exited; the release records beyond the retention limits of deploy.keep_releases, and those that cannot be read; the recorded state of the pre-switch entries of a release without a record, unless the outcome of an entry is not known; the images that only deleted release records name; and the kept log tails beyond the limit of 20. A running leftover gets its stop signal and its stop timeout first, after the requests that the ingress still forwards to it have ended or the drain timeout has passed. An anonymous volume is removed with its container.

It never deletes a current container, also one that is stopped on purpose, the releases kept for rollback with their images, a pending release record, a volume of starshift or an external volume, a network, the ingress, the audit log, or anything of another project or environment. It leaves, and lists with the reason, every container of a service that is being replaced, a container whose service has no record, a task container that has not exited, an image that a container or a record of any project uses, and whatever it cannot decide because a record or the state of the ingress cannot be read. On a server without the containerd image store it deletes no image.

The command reaches and checks every targeted server, observes what each holds, and prints the list. With --dry-run, and where nothing can be deleted, it ends there. After the confirmation it takes the lock on every targeted server, or on none, computes the list again, and deletes only what both lists hold. An object that appeared since is reported and stays. The servers are processed one after another. A deletion that fails does not keep the others from being made, and the summary states what was deleted and what was not. The same command again lists what is left.

The entries of the hook points on-failure and finally run after everything else, when the lock is released. A dry run runs none. This version does not skip entries: --skip-hook is refused before a server is contacted.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--dry-run` | Print what would be deleted and change nothing | off |
| `--skip-hook <hook point or entry>` | Skip those hook entries; may be repeated | none |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--config <file>` | Select the configuration file | STARSHIFT_CONFIG, otherwise the file found in the current directory |
| `--environment <name>` | Select the environment | the only environment of the configuration, unless it is named production |
| `--servers <selection>` | Limit the command to the selected servers | all servers of the environment |
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |
| `--yes, -y` | Answer confirmation questions with yes | off |
| `--timeout <duration>` | Limit the work of the invocation | none |
| `--connect-timeout <duration>` | Limit the time to establish a connection, from 1s to 5m | 15s |
| `--ssh-profile <operator\|isolated>` | Select the SSH profile | STARSHIFT_SSH_PROFILE, otherwise operator |
| `--connect-parallel <number>` | Set the number of connections established at the same time, from 1 to 64 | 8 |
| `--lock-wait <duration>` | Try again for a held lock until the duration has passed | none: a held lock refuses at once |
| `--log-file <file>` | Write the operation log of the invocation to the file | none |

Examples:

```
starshift prune --dry-run
starshift prune --servers web1,web2 --yes
starshift prune --dry-run --output json
```

| Exit class | When |
|---|---|
| 0 | Everything listed was deleted, or there was nothing to delete; the list of a dry run was printed |
| 1 | A deletion failed, or a server was lost while the command deleted; the summary lists what was deleted and what was not; or the list of a dry run could not be written |
| 2 | The command line or a selection is not valid |
| 3 | The configuration file cannot be found or read, or it is not valid |
| 4 | Refused before any change: a held lock, a freeze, a missing or declined confirmation, a server that cannot be reached or fails a check, or --skip-hook, which this version does not hold yet |
| 6 | Everything listed was deleted, and a later step failed, such as an audit entry or writing the result |
| 130 | SIGINT ended the clean-up before its work was complete |
| 143 | SIGTERM or SIGHUP ended the clean-up before its work was complete |

## The tool itself

### `version`

Print version information.

```
starshift version [--short] [--output text|json]
```

Prints the version of the program, the revision and commit time of its source, its platform, the formats and schemas that it supports, and the versions of the components on servers that it requires. The command changes no server and asks for no confirmation. It reads no configuration, writes no file and contacts nothing.

Options:

| Option | Meaning | Default |
|---|---|---|
| `--short` | Print only the version number | off |

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--output <text\|json>` | Select the form of the result | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift version
starshift version --short
starshift version --output json
```

| Exit class | When |
|---|---|
| 0 | The information was printed |
| 2 | The command line is not valid |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |

### `completion`

Print a completion script for a shell.

```
starshift completion bash|zsh|fish
```

Writes the completion script of bash, zsh or fish to standard output. With the script loaded, the shell completes commands and subcommands, the options of the command being typed, the fixed values of options such as text and json for --output, the names of environments, servers, services and tasks of the configuration file, and file paths for options that take a path. The configuration file is the one that --config on the command line or STARSHIFT_CONFIG names, otherwise the one in the current directory; a file that is missing or not valid gives no names. The script asks starshift for the candidates of each word, which contacts nothing, resolves no secret, runs no hook or alias, takes no lock and writes no file. The command changes no server and asks for no confirmation. It changes no start-up file of a shell: the examples show where to keep the script.

Global options:

| Option | Meaning | Default |
|---|---|---|
| `--output <text\|json>` | Accept text only: the result is the script itself, and there is no JSON form | STARSHIFT_OUTPUT, otherwise text |

Examples:

```
starshift completion bash > ~/.local/share/bash-completion/completions/starshift
starshift completion zsh > "${fpath[1]}/_starshift"
starshift completion fish > ~/.config/fish/completions/starshift.fish
```

| Exit class | When |
|---|---|
| 0 | The script was printed |
| 2 | The command line is not valid, or it names no shell or another shell |
| 130 | SIGINT ended the command |
| 143 | SIGTERM or SIGHUP ended the command |
