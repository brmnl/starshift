# 10. Tasks and commands

This document defines tasks: the `tasks` key, the command `run`, which runs a named task or an ad hoc command in a new container, and the command `exec`, which runs a command in the current container of a service. Hook entries, including those that run in a task container, are defined in [13-hooks.md](13-hooks.md); names, labels and exit classes in [00-overview.md](00-overview.md); the conventions of all commands in [15-cli-and-output.md](15-cli-and-output.md).

## 1. Tasks

### TSK-001 The `tasks` key
**Tier:** Core
The top-level key `tasks` shall define named tasks, each based on one service, its base service, with a command of its own. A condition of the second table makes the configuration invalid (exit class 3); the message names the task and the key.

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `service` | string | required | A service of the project: the base service |
| `command` | list of strings, or string | required | As `command` of a service ([08-services.md](08-services.md), SVC-004) |
| `entrypoint` | list of strings, or string | that of the base service | As `entrypoint` of a service |
| `environment` | map | empty | As `environment` of a service (SVC-005); added to the entries of the base service, replacing those of the same name |
| `secrets` | list | that of the base service | As `secrets` of a service ([12-secrets.md](12-secrets.md), SCT-017); replaces the list of the base service |
| `volumes`, `files` | list | that of the base service | As these keys of a service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-021 and DAT-031); each replaces the list of the base service |
| `server` | string | the first server of the base service in inventory order | One server on which the base service runs |
| `timeout` | duration | `10m` | `1s` to `24h`, or `0s` for no time limit |

| Invalid |
|---|
| A task name that breaks the rules for service names ([08-services.md](08-services.md), SVC-002), or that is the name of a service |
| A missing `service` or `command` |
| A `service` that is not defined or is disabled in the selected environment ([01-configuration.md](01-configuration.md), CFG-028) |
| A `server` on which the base service does not run |
| A `timeout` outside the allowed range |
| Any other key, for example `image`, `build`, `servers`, `routes`, `publish`, `health`, `stateful`, `assets` or `pre_update` |

### TSK-002 What a task takes over from its base service
**Tier:** Core
A task container shall be created from the settings of the base service, changed only as the task and the options of `run` state. The release metadata variables of a service container ([08-services.md](08-services.md), SVC-007) are set in the same way.

| Setting | In a task container |
|---|---|
| Image | That of the base service (TSK-008) |
| `entrypoint` | That of the base service, unless the task sets it |
| `command` | That of the task; never that of the base service |
| `environment`, including variables filled from secrets | Those of the base service, then of the task, then of the command line (TSK-028) |
| `secrets`, `volumes`, `files` | Those of the base service, unless the task sets the key |
| User, working directory, resource limits, log settings, stop signal, stop timeout | Those of the base service |
| Safety settings | Those of the base service, limited as in TSK-003 |
| Networks | Those of a task container ([11-networking.md](11-networking.md), NET-004); never an ingress network |
| Readiness check | None; a health check of the image is switched off |
| Restart policy | `no` |
| `routes`, `publish`, `assets`, the name of the service on the network | Not taken over |

### TSK-003 Privileges and grants
**Tier:** Core
A task shall never have more privileges than its base service: it runs with the user, the capabilities and the security options of the base service, or with fewer. Volumes and secrets that the task or the command line names are explicit grants: they may go beyond those of the base service and are validated like those of a service. A grant, in the summary before a run, is a mount or a secret that the base service does not have. Before `run` creates a container it shall print the server, the image digest, the mounts with their access and the names of the secrets, never a value, and mark each mount and secret that the base service does not have as granted by the task or the command line.

| Subject | Rule |
|---|---|
| Privileges | The exceptions a service may declare ([08-services.md](08-services.md), SVC-042: privileged mode, the process namespace of the server, a mount of the Docker socket) are not taken over: the task runs without them, a bind mount of the Docker socket is left out, and no key or option grants them |
| Mounts | `volumes` of the task replaces the list of the base service; `--no-volumes` empties it. The temporary file systems of the base service ([08-services.md](08-services.md), SVC-040) are no volumes and stay, also with `--no-volumes`. An entry may mount read-only what the base service mounts writable. The checks of existence and of exclusive use ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-027 and DAT-028) apply. `run` creates no volume and no network |
| Secrets | `secrets` of the task replaces the list of secret files; `--no-secrets` removes every secret file and every variable filled from a secret. The secrets are resolved on the operator machine when the task is started; no other secret of the project is resolved or reaches the container |

### TSK-004 Task containers
**Tier:** Core
Every run shall be one container per server, with the name, the run identifier and the labels `dev.starshift.task` and `dev.starshift.run` of [00-overview.md](00-overview.md) (sections 4.1, 4.3 and 4.4). The run identifier is chosen at random on the operator machine; a run on several servers uses the same one on each. The container is started once, does not depend on the SSH connection or the `starshift` process, and is removed only as TSK-017 states, which removes it after a run that was waited for ended with the exit status 0: until then its state, exit status and log stay readable. `starshift` sets no host name for a task container, so Docker gives it one of its own, and the host name of the base service ([08-services.md](08-services.md), SVC-013) stays that of the service alone. Its output goes to the container log with the log settings of the base service.

## 2. The command `run`

### TSK-005 Forms and options of `run`
**Tier:** Core
`run` shall start a named task, or an ad hoc command in a new container based on a service: its first argument names a task or a service. For a task, the arguments after `--` are added to the end of its `command`; for a service, they are the command and its arguments. They reach the container as separate arguments, and no shell on the operator machine or on the server interprets them.

```
starshift run <task> [options] [-- <argument>...]
starshift run <service> [options] -- <command> [<argument>...]
starshift run --list | --status <id> | --logs <id> | --wait <id> | --cancel <id> | --remove <id>
```

| Option | Default | Effect |
|---|---|---|
| `--servers <selection>` | TSK-006 | Servers to run on ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006); more than one is a fan-out (TSK-007) |
| `--release <id>` | TSK-008 | Use the image of this release |
| `--version <version>` | none | Use the image of this version (TSK-008) |
| `--timeout <duration>` | that of the task, or `10m` for an ad hoc command | Time limit (TSK-011) |
| `--env <name>=<value>` | none | Variable for this run (TSK-028); may be repeated |
| `--env-from-secret <name>=<secret>` | none | Variable filled from a declared secret (TSK-028); may be repeated |
| `--no-volumes` | off | Mount no volume and no bind mount |
| `--no-secrets` | off | Deliver no secret |
| `-i`, `--interactive` | off | Keep standard input open (TSK-014) |
| `-t`, `--tty` | off | Allocate a terminal (TSK-014) |
| `--raw` | off | Byte-preserving output (TSK-027) |
| `-d`, `--detach` | off | Start the task and return (TSK-015) |
| `--keep` | off | Keep the container after a successful run (TSK-017) |
| `--allow-concurrent` | off | Start a named task although an earlier run of it is running (TSK-019) |

| Usage error (exit class 2) |
|---|
| A first argument that names neither a task nor a service; the message lists the defined tasks and services |
| A service name without a command after `--` |
| `--release` together with `--version` |

### TSK-006 One server by default
**Tier:** Core
Without `--servers`, `run` shall create exactly one container on exactly one server, however many servers the base service runs on: the `server` of the task, otherwise the first server of the base service in inventory order. The chosen server is printed before the container is created. This requirement takes precedence over the general rule for a command that acts on services ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006): the selection of `run` is resolved against the servers of the base service, so `all`, a group and a pattern select among them, and a server named in full on which the base service does not run is a usage error (exit class 2, `usage.unknown_target`) that names the server and the servers of the base service, before a container is created on any server. If the chosen server cannot be reached, the command ends with exit class 4 and uses no other server.

### TSK-007 Explicit fan-out
**Tier:** Release 1
`run` shall run on more than one server only when `--servers` resolves to more than one; `--servers all` selects every server of the base service. The task starts on the selected servers at the same time with one run identifier, and a failure on one server does not stop it on the others. What refuses the run before the lock is taken, on any selected server, refuses it on every one of them, and no container is created: a server that cannot be reached or fails a check, an image that cannot be determined, a secret that cannot be resolved, and a lock that is held (TSK-009). From the creation of the containers on, the servers are independent of each other. Each line of output is prefixed with the name of its server, and the result lists the outcome per server. `--interactive`, `--tty` and `--raw` with more than one server are usage errors (exit class 2).

### TSK-008 The image of a task
**Tier:** Core
A task shall run the image of its base service at an exact digest, never by tag alone. The digest is printed before the container is created and is part of the result. An image that is not on the server is pulled by digest as in a deployment ([03-build-and-images.md](03-build-and-images.md), IMG-042).
Why: after a deployment that failed part-way, a task runs the image that serves, which need not be that of the current release ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-007).

| Case | Image |
|---|---|
| Application service, no option | The digest of its current container on the chosen server; while it has none, the digest of the service in the release recorded for it there |
| `--release <id>` | The digest of the service in that release, whose record shall be kept on the server ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-008) |
| `--version <version>` | The digest of that version, resolved as for `deploy --version` ([03-build-and-images.md](03-build-and-images.md), IMG-028) |
| Stateful service | The digest in its record on the chosen server ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-004), which is that of its container; the tag is not resolved again |

| Condition | Result |
|---|---|
| The base service is `not deployed` on the chosen server ([14-operations.md](14-operations.md), OPR-003), and `--version` is not given | Exit class 4; the message says so |
| The state of the base service there is `record missing`, and neither `--release` nor `--version` is given | Exit class 4; the message names the file, and no older release is used |
| `--release <id>` names a release that is not kept on the server | Exit class 4; the message lists the kept releases |
| The stateful base service has no container | Exit class 4 |
| The image cannot be pulled, also when the pull is made as part of the creation of the container | Exit class 4: nothing was started, so this is a precondition that is not met, and not the failed creation of TSK-009 or the failed service of [03-build-and-images.md](03-build-and-images.md) (IMG-042) |
| `--release` or `--version` with a stateful base service | Usage error, exit class 2 |

### TSK-009 Preconditions and the lock
**Tier:** Core
`run` shall check everything it can before it creates a container, and shall need the lock only to create and start it: a running task refuses no other operation, and a run changes no release and no service. The settings come from the configuration on the operator machine, only the digest from the server; where the definition of the base service differs from the deployed one, a warning says that the task uses the local definition. Stopping and removing the container of a run needs no lock: the time limit, a signal, the removal after a successful end, `--wait`, `--cancel` and `--remove` act only on the container with the run identifier in `dev.starshift.run`, also while another operation holds the lock or a freeze is set.

| Condition | Result |
|---|---|
| A check of existence or of exclusive use for a volume fails | No container; exit class 4 |
| The output of the task cannot be read on a selected server (TSK-010) | No task is started; exit class 4 |
| A secret cannot be resolved | No container; exit class 4 ([12-secrets.md](12-secrets.md), SCT-013) |
| The lock is held by another operation, or a freeze is set | Exit class 4 ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009); `--lock-wait` applies (STA-010) |
| `run` is called from a hook entry at a hook point where the outer command holds the lock (`pre-deploy`, `pre-switch`, `pre-batch`, `post-batch`) | Exit class 4 ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-014); the message names an entry with `in: release` as the way to run a command in a container at that point |
| `run` is called from a hook entry at a hook point where no lock is held (`pre-build`, `post-build`, `post-deploy`, `on-failure`, `finally`) | It takes the lock like any other `run` |
| Creating or starting the container fails for another reason than its image (TSK-008), for example because the command is not in the image | The container is removed; exit class 1; the message contains the error of Docker |
| The lock is lost after the start of the container was answered and before `run` released the lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-012) | `starshift` does nothing more on that server: it neither waits for the task nor ends it at its time limit. The container keeps running, the outcome is `unknown` with exit class 5, and the message names the run identifier and the commands of TSK-018 |
| The destination of a provisioned file ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-033) or of a secret file ([12-secrets.md](12-secrets.md), SCT-019) is refused | Nothing is written; the container is removed; exit class 1; the message names the path and the link |

### TSK-010 Output and result of a run
**Tier:** Core
While it waits, `run` shall show the output of the task as it is produced: standard output on standard output, standard error on standard error, each line redacted ([12-secrets.md](12-secrets.md), SCT-028) unless `--raw` is given. Messages of `starshift`, including the summary of TSK-003 and the final line, go to standard error. The final line holds the run identifier, the server, the duration and the outcome; a task has the outcomes of the table and no others. The log can be read again with `run --logs <id>` and `logs` ([14-operations.md](14-operations.md), OPR-016) while the container exists.

| Outcome | Final line | When |
|---|---|---|
| `exited` | `exited with status N`; `killed: out of memory` for a command that exceeded its memory limit and was killed | The command ended |
| `timed_out` | `timed out` | The time limit expired (TSK-011) |
| `cancelled` | `cancelled` | A signal or `run --cancel` ended the task (TSK-013, TSK-016) |
| `failed_to_start` | The error (TSK-009) | The container could not be created or started |
| `unknown` | `outcome unknown` | The outcome could not be read (TSK-018) |

With JSON output, the output of the task goes to standard error and standard output holds only the result document ([15-cli-and-output.md](15-cli-and-output.md), CLI-023). Its member `runs` has one entry per server with `run`, `server`, `task`, `service`, `image`, `outcome`, `exit_status`, `oom_killed`, `started` and `finished`, with the values of TSK-016; a member whose value does not apply is `null`, never absent: `task` for an ad hoc command, `exit_status` unless the outcome is `exited`, `finished` while the task runs, and `outcome` for a run that was refused before a container was created. The document is of the kind `operation` ([15-cli-and-output.md](15-cli-and-output.md), CLI-024): a run changes no release and no service, so `release`, `version` and `plan` are `null`, `state_after` is `unchanged`, and `servers` holds one entry per selected server with the outcome `succeeded` where the command exited with the status 0 and nothing that TSK-012 names was missing, `not_started` where the run was refused before its task was started, `unknown` where the outcome is unknown, and `failed` otherwise.

`run` shall refuse a run whose output it could not read, with exit class 4: no task is started on any selected server, and no container is created where the setting is known before. What counts is the logging driver of the service ([08-services.md](08-services.md), SVC-035) and, with `engine-default`, the default driver of the engine of the server. The message names every such server and the two settings that can be changed: `logging.driver` of the service, and on the server the default driver of the engine or `cache-disabled`. A run with `--detach` shows no output and is not refused.

| Driver | Output |
|---|---|
| `local`, `json-file`, `journald` | Read |
| `none` | Refused before a container is created |
| Any other default driver of an engine | Read through the cache that the engine keeps by default. Whether the settings of the engine switch that cache off (`cache-disabled=true`) is stated only by a container, from its creation on, and not by the engine ([assumptions.md](../design/assumptions.md), F-2006 and F-2007) |

Where the log is read through the cache on a selected server, `run` creates the containers on all selected servers, reads the setting from them under the locks, and starts the first task only when every one can be read. If one cannot, or its setting cannot be read, all of them are removed without a start and the run is refused.

### TSK-011 Time limit of a run
**Tier:** Core
A task that is waited for shall be stopped when its time limit expires. The limit counts from the start of the container and is `--timeout`, otherwise the `timeout` of the task, otherwise `10m`; `0s` means no limit, and a run with `--interactive` or `--tty` has none unless `--timeout` is given. At the limit the container receives its stop signal, is killed if it has not exited after its stop timeout, and is removed; the last 200 lines of its log are kept as for a failed container ([14-operations.md](14-operations.md), OPR-028), also while another operation holds the lock of the project and environment on the server, except for a run with `--raw` or `--tty`. The outcome is `timed_out` and the exit class 1. Only a waiting `starshift` process enforces the limit: a detached run, or one whose `starshift` process has ended, is not stopped until `run --wait <id>` waits for it.

The documentation shall state that stopping a task part-way can leave its work half done, and that a task that changes data should get a limit with a wide margin.

### TSK-012 Exit status of `run`
**Tier:** Core
When a task that is waited for on one server ends, `run` shall end with the exit status of its command, unchanged. That status can equal the number of an exit class; the final line and `outcome` of the result state which case occurred ([15-cli-and-output.md](15-cli-and-output.md), CLI-028). A command that a signal ended has the status that Docker reports, 128 plus the number of the signal.

| Outcome | Exit status of `run` |
|---|---|
| The command exited | Its exit status, 0 to 255 |
| The time limit expired; the container could not be created or started | Exit class 1 |
| Usage error; invalid configuration | Exit class 2; exit class 3 |
| Refused before a container was created, or because its output could not be read (TSK-010) | Exit class 4 |
| The outcome is unknown (TSK-018) | Exit class 5 |
| `starshift` was interrupted by a signal (TSK-013) | 130 or 143 |
| The command exited with status 0, and a part of its output is missing or the `end` entry of the audit log could not be appended | Exit class 1 |
| Several servers: every command exited with 0 | 0 |
| Several servers: a command exited with another status or timed out, or a part of its output or its `end` entry is missing | Exit class 1 |
| Several servers: an outcome is unknown | Exit class 5 |
| `--detach`: the container was started on every selected server | 0 |

Where several of these rows apply to a run on several servers, an unknown outcome gives exit class 5, otherwise an interruption by a signal gives 130 or 143, otherwise the exit class is 1. A run that was refused on every server before its task was started ends with exit class 4.

When a part of the output is missing, as TSK-021 defines it for `exec`, or the `end` entry of the audit log could not be appended ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025), a warning says so, whatever the exit status is. A log that the server cannot give after the start of the task counts as an output that is missing. A command that exited with status 0 then gives exit class 1 with one error for each of the two, which names the server and states that the command itself completed; its entry of `runs` keeps the outcome `exited` with `exit_status` 0. `starshift` waits for the end of the task all the same.

### TSK-013 Cancellation by a signal
**Tier:** Core
On SIGINT or SIGTERM while it waits for a task without a terminal, `run` shall cancel the task: the container is stopped and removed and its log tail kept as at the time limit (TSK-011), the outcome is `cancelled`, and the exit status is 130 or 143. If the stop cannot be confirmed, the outcome is `unknown`, the message names `run --status <id>`, and `starshift` does not say that the task was stopped. A signal that arrives before the container was started gives the outcome `cancelled` as well, and a container that was created is removed without having run. A signal that arrives when the command has just ended changes nothing of its outcome, which is `exited` with its status. A second signal ends `starshift` at once; the state of the container is then reported as not known. With `--tty`, key presses, the interrupt key included, go to the process in the container and cancel nothing.

### TSK-014 Interactive runs
**Tier:** Core
`run` shall support an interactive session in a new container, on exactly one server; `--detach` with it is a usage error (exit class 2). When the session ends, TSK-012 and TSK-017 apply; when the connection is lost, the container keeps running and TSK-018 applies. The session opens no forwarding of an agent or a port ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-016).

| Option | Rule |
|---|---|
| `--interactive` | Standard input stays open and is forwarded to the command until end of input |
| `--tty` | A terminal is allocated in the container. Standard input and standard output of `starshift` shall be terminals, otherwise usage error (exit class 2). `starshift` sets the size of the remote terminal from the local one, follows changes of size, and restores the local terminal at the end, also after an error or a signal |
| Output with `--tty` | A terminal stream: not split into lines, not prefixed, not redacted. It is written to no log of `starshift` and is part of no diagnostic or result, also when the command fails. One line on standard error says so before the session starts |

### TSK-015 Detached runs
**Tier:** Release 1
With `--detach`, `run` shall start the task, print the run identifier as one line on standard output and the server and container name on standard error, and return with exit class 0 when the container was started. The container is that of any other run. The start says nothing about the result: a step that depends on it shall use `run --wait <id>`, and no time limit applies while no `starshift` process waits. `--detach` with `--interactive`, `--tty` or `--raw` is a usage error (exit class 2). Such a run shows no output of the task, so the rule of TSK-012 on missing output does not apply to it; it applies to `run --wait <id>`.

### TSK-016 Earlier runs
**Tier:** Release 1
`run` shall give access to earlier runs by their run identifier. These forms find the container by its labels on the servers of the environment, or on those that `--servers` selects, need nothing stored on the operator machine and take no lock. The states are `created`, `running`, `exited`, `not found` and `unknown`. `created` means that the container exists and was never started, as an interrupted `run` can leave it (TSK-018); `unknown` means that the server could not be reached. `starshift` reports no state it did not observe and starts no container that it finds in the state `created` (TSK-019). An `<id>` that matches no container on any reachable server is `not found`, with the list of the servers asked.

| Form | Behaviour | Exit |
|---|---|---|
| `--list` | Lists the task containers of the project and environment on every reachable server: run identifier, task, base service, server, state, exit status, start and finish time, release | 0; 5 when a server could not be reached |
| `--status <id>` | The same for one run, with the image digest and whether the container was killed for lack of memory | 0 when the state was read on every server of the run; 5 when the container was not found or a server could not be reached |
| `--logs <id>` | Prints the log of the run; with `--follow` until the task exits. For a container in the state `created` it prints nothing and ends, also with `--follow` | 0; 1 when the container was not found, a server could not be reached or a part of the log is missing, as in TSK-012 |
| `--wait <id>` | Follows the output from now on and waits for the exit; `--timeout` sets a time limit that counts from now. A container in the state `created` is neither started nor waited for: the command is refused, and the message names `--cancel` and `--remove` | As TSK-012; 4 for the state `created` |
| `--cancel <id>` | Stops a running task and removes its container, as in TSK-013. A task that has exited is reported with its status, and its container is kept. A container in the state `created` is removed without being started; the report says that it was removed in that state and does not say that the command never ran, because a start request that was still pending may have taken effect before the removal | 0 when the container is confirmed as removed or had exited; 5 otherwise |
| `--remove <id>` | Removes the container of a finished run or one in the state `created`, without starting it; a running task is refused | 0; 4 when the task is running |

With JSON output, `--list` and `--status` write a document with the schema identifier `runs/v1` ([15-cli-and-output.md](15-cli-and-output.md), CLI-024) and the member `runs`: one entry per container found, and for `--status` one entry per server asked. A member whose value does not apply is `null`.

| Member | Value |
|---|---|
| `run` | Run identifier |
| `task` | Task name; `null` for an ad hoc command and for a hook entry |
| `service` | Base service; `null` when the state is `not found` or `unknown` |
| `server` | Server name |
| `state` | `created`, `running`, `exited`, `not found` or `unknown` |
| `outcome` | `exited` for the state `exited`, `unknown` for the state `unknown`, otherwise `null` (TSK-010) |
| `exit_status`, `oom_killed` | Exit status of the command, and whether it was killed for exceeding its memory limit; `null` unless the state is `exited` |
| `started`, `finished` | Timestamps; `finished` is `null` while the task runs, both are `null` when the state is `created`, `not found` or `unknown` |
| `release`, `image` | Release identifier and image digest of the container; `null` when the state is `not found` or `unknown` |

### TSK-017 Removal and retention of task containers
**Tier:** Core
Task containers shall be removed in a bounded and predictable way, and never before the outcome of a command that ended could be read. On each server the 20 most recently finished task containers of a project and environment are kept; older ones are removed at the start of each `run` there and in the finalise phase of each deployment, a running one never. Kept containers are also removed by `run --remove <id>`, `prune` and `remove` ([14-operations.md](14-operations.md), OPR-036 and OPR-030). Removing a task container removes its anonymous volumes and no other volume ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-029). An exited container is evidence; the durable record of a run is its audit entry (TSK-030).

| Run | After it ends |
|---|---|
| Waited for, exit status 0, also where `run --wait <id>` waited for an earlier run | Removed, unless `--keep` is given |
| Waited for, exit status 0, and a part of its output is missing (TSK-012) | Kept, so that the output can still be read on the server; the error names the container |
| Waited for, another exit status, or killed for lack of memory | Kept |
| Timed out or cancelled | Removed; the last 200 lines of its log are kept (TSK-011, TSK-013) |
| Detached, or outcome unknown | Kept |
| Interrupted between the creation of its container and the start, which leaves the container in the state `created` | Kept until the next `run` on that server or the finalise phase of the next deployment removes it, under the lock and without a start |
| Hook entry with `in: release` that ran to its end | Kept (TSK-020) |

### TSK-018 Lost connection and unknown outcome
**Tier:** Core
When the connection is lost while `run` waits, the outcome shall be unknown until `starshift` has read it from the container: `starshift` reports no success or failure it did not observe and never starts the command again. The container keeps running. `starshift` restores the connection ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-041) and then waits for a running container or takes the exit status of an exited one; a container that it finds in the state `created` is not started. If the connection is not restored, the container is not found or it is in the state `created`, the command ends with exit class 5 and prints the run identifier and the commands `run --status <id>`, `run --wait <id>` and `run --cancel <id>`.

| Situation | Rule |
|---|---|
| The container is not found | It is `not found`, never failed and never succeeded |
| The server restarted while the task ran | The task is not started again, by Docker or by `starshift`, and is reported with the state and exit status that Docker recorded |
| `starshift` was killed during `run` | The task may have run once and may still run, or its container may be left in the state `created`; TSK-016 finds it |
| The connection was lost after the start request was sent and before its answer was read, and the container is then found in the state `created` | The outcome is `unknown`, never `failed_to_start`; the container is kept and is neither started nor removed by that invocation |
| The request that creates the container was sent, and no answer to it was read | The outcome is `unknown`, with exit class 5: the container may exist in the state `created`, and that invocation neither creates another nor starts one |

`starshift` does not promise that a task runs exactly once. Each invocation of `run` with a task or an ad hoc command is a new run with a new run identifier, which the rule for running a command again does not cover ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-021): after an interrupted run or an unknown outcome, the earlier run is observed or waited for by its run identifier (TSK-016) before the task is started anew.

### TSK-019 No repeated start
**Tier:** Core
`starshift` shall never start a task a second time by itself, whatever the cause of a failure. `run <task>` shall be refused with exit class 4 while an earlier run of that task is running on the chosen server, which is a container of the task in the state running, restarting or paused; the message names its run identifier and `--wait`, `--cancel` and `--allow-concurrent`. `--allow-concurrent` skips the check, which does not apply to ad hoc commands.

## 3. Hook entries in a task container

### TSK-020 The container of a hook entry with `in: release`
**Tier:** Core
A hook entry with `in: release` shall run in a task container: named and labelled as in TSK-004, with `dev.starshift.task` set to `-`, and created on one server from the image digest and the definition of its base service in the release being deployed, under TSK-002 and TSK-003. It is never detached, is kept after it ran to its end, whatever its exit status, and is stopped at the time limit of the entry as in TSK-011. The checks of existence and of exclusive use for its volumes run in the preflight phase; a failed check refuses the deployment with exit class 4 before anything on a server changes. [13-hooks.md](13-hooks.md) defines the rest: base service, server, command, secrets and time limit (HKS-008 to HKS-010), the record of completion and an unknown outcome (HKS-015).

## 4. The command `exec`

### TSK-021 Forms and options of `exec`
**Tier:** Core
`exec` shall run a command in the current container of an application service or stateful service, which shall be running. It creates and starts no container and changes no release, definition or label. The words after `--` reach the container as separate arguments, and no shell on the operator machine or on the server interprets them. Output follows TSK-010, the outcome is `exited` or `unknown`, with `exit_status` `null` for `unknown`, and `exec` ends with the exit status of the command. Three failures of `starshift` itself take the place of the status 0: it could not read the standard input to its end (TSK-023), a part of the output is missing, or the `end` entry of the audit log could not be appended ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025). `exec` then ends with exit class 1 and reports one error for each of them. The result document has the outcome `failed`, the errors and `exit_class` 1, its server the outcome `failed`, and its member `exec` the outcome `exited` with `exit_status` 0, so that both can be read.

```
starshift exec <service> [options] -- <command> [<argument>...]
```

| Option | Default | Effect |
|---|---|---|
| `--servers <selection>` | TSK-022 | The server whose container is used |
| `-i`, `--interactive` | off | Keep standard input open (TSK-023) |
| `-t`, `--tty` | off | Allocate a terminal (TSK-023) |
| `--raw` | off | Byte-preserving output (TSK-027) |
| `--env <name>=<value>` | none | Variable for this command (TSK-028); may be repeated |
| `--env-from-secret <name>=<secret>` | none | Variable filled from a declared secret (TSK-028); may be repeated |
| `--user <user>` | the user of the container | Run as this user of the container (TSK-024) |
| `--workdir <path>` | that of the container | Working directory in the container |

| Outcome | Exit status |
|---|---|
| The command exited | Its exit status |
| The command exited with status 0, and `starshift` could not read the standard input to its end (TSK-023) | Exit class 1 |
| The command exited with status 0, and a part of its output is missing | Exit class 1 |
| The command exited with status 0, and the `end` entry of the audit log could not be appended | Exit class 1 |
| The command could not be started in the container | Exit class 1 |
| Usage error, including an unknown service name, for which the message lists the defined services; invalid configuration | Exit class 2; exit class 3 |
| The service is not in the state `running` on the server ([14-operations.md](14-operations.md), OPR-003), as when it is stopped on purpose | Exit class 4; the message names the state |
| The outcome is unknown (TSK-026) | Exit class 5 |

A part of the output is missing when `starshift` could not write it on the operator machine, as on a full disk or a pipe that was closed, or when the stream from the server ended before its end. This holds for standard output and for standard error, also with `--raw`. `starshift` follows the command to its end all the same, and a stream that takes nothing ends no command. In each of the three cases a warning states what is missing, whatever the exit status is; another exit status than 0 stays that of the command, and an unknown outcome stays exit class 5. The errors state that the command itself completed and exited with status 0, and none of them asks to run it again without a look at what it did.

### TSK-022 One explicit target
**Tier:** Core
`exec` shall act on exactly one container on exactly one server; no form runs on several servers. When the service runs on more than one server, `--servers` is required and shall resolve to one; otherwise the command ends with exit class 2 and lists the servers. The target is always the current container of the service ([00-overview.md](00-overview.md), section 3), whichever release created it ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-007); during a deployment that is the container that serves. No option selects another container, and task containers are never targets.

### TSK-023 Interactive terminal
**Tier:** Core
`exec --tty` shall give an interactive terminal in the running container, under the rules of TSK-014 for `--tty` and its output. `--interactive` without `--tty` forwards standard input until end of input; when it cannot be read to its end, a warning says that the command received only a part of it; a command that ended with status 0 then gives exit class 1 with an error, another exit status stays that of the command, and an unknown outcome stays exit class 5 (TSK-021). Ending the session ends the command that was started and nothing else: the container and its main process keep running.

### TSK-024 Privileges and limits of `exec`
**Tier:** Core
`exec` shall give a command no more privileges than the container has: the command runs as the user of the container, or as the user of the container that `--user` names, `root` included, and never with Docker's privileged option for commands, for which no option exists. It has the environment of the container and the variables of TSK-028. The documentation shall state the limits of the table.

| Limit |
|---|
| The command is not the main process of the container; it ends when the container stops or is replaced by a deployment |
| Its output is not part of the container log |
| It is not restarted, is not part of the release, and counts against the resource limits of the container |
| Its changes to the file system of the container are lost when the container is replaced |
| `starshift` cannot stop it once the connection is lost (TSK-026) |
| What a person changes through `exec` is drift, which is reported and not corrected ([14-operations.md](14-operations.md), OPR-013) |

### TSK-025 `exec` and other operations
**Tier:** Core
`exec` shall take no lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-008): it works while another operation holds the lock and while a freeze is set. It does not delay a deployment: when a deployment or an update stops or removes its container, the command ends with it. `exec` may be called from a hook entry at every hook point and from a `pre_update` entry; [13-hooks.md](13-hooks.md) states which commands a hook entry may call (HKS-021).

### TSK-026 Lost connection during `exec`
**Tier:** Core
When the connection is lost while a command started with `exec` runs, `starshift` shall restore it ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-041) and read the state of the command. If the state cannot be read, the command ends with exit class 5, and the message says that the command may still be running in the container and ends at the latest when the container stops. `starshift` shall not run the command again.

## 5. Rules for `run` and `exec`

### TSK-027 Raw output
**Tier:** Release 1
With `--raw`, `run` and `exec` shall write the standard output of the command to their own standard output byte for byte: no prefix, no line splitting, no added newline, no colour, no redaction. Everything `starshift` prints goes to standard error, as does the standard error of the command, redacted as usual; before the command starts, one line there says that the output is not redacted and may hold sensitive data. The raw output is written to no log of `starshift` and to no audit entry, and is part of no result and no diagnostic, also when the command fails; metadata about the command is recorded, redacted. `--raw` needs exactly one target and is a usage error (exit class 2) with `--tty`, `--detach`, more than one server or JSON output.
Why: byte preservation and redaction exclude each other; what happens to the output afterwards is the responsibility of the caller.

### TSK-028 Environment for one command
**Tier:** Release 1
`run` and `exec` shall accept environment variables for one command only. Such a variable replaces one of the same name from the service or the task; nothing is written to the configuration, a release record or a service, so later commands and the running service do not see it. `<name>` shall match `[A-Za-z_][A-Za-z0-9_]*`; a malformed option is a usage error (exit class 2), as is a `<secret>` that is not declared, for which the message lists the declared secrets by name. For `run` the variables are part of the task container and readable in its metadata on the server while it exists; for `exec` they exist only in the environment of the command.

| Option | Value | Exposure |
|---|---|---|
| `--env <name>=<value>` | A literal value that is not a secret | Visible in the process list and the shell history of the operator machine; the documentation shall say so and direct sensitive values to `--env-from-secret` |
| `--env-from-secret <name>=<secret>` | The value of a secret declared under the top-level key `secrets`, resolved on the operator machine when the command is started and delivered as [12-secrets.md](12-secrets.md) (SCT-016) states. The base service need not use it: naming it is the grant (TSK-003) | Never printed; redacted in output. The audit entry holds no value, no name of the variable and no name of the secret |

### TSK-029 No hook point
**Tier:** Core
`run` and `exec` shall run no hook point, `on-failure` and `finally` included ([13-hooks.md](13-hooks.md), HKS-004), and take no part in the gate. They end with the exit status of the command they ran (TSK-012, TSK-021), whatever the key `hooks` holds.
Why: a hook entry can call them without starting itself again.

### TSK-030 Audit entries
**Tier:** Core
Every `run` that creates a container and every `exec` shall append the audit entries of [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-025), with the task name, or `-` for an ad hoc command, the run identifier of a run, and the exit status where `starshift` observed it. No entry holds command text, an argument or output. A run that has taken the lock and is refused under it, before its task was started, has both entries as well: its `end` entry states the outcome `failed_to_start` and the error code of the refusal.

## 6. Documentation

### TSK-031 Guidance on database migrations
**Tier:** Release 1
The documentation shall contain guidance on database migrations that run as a hook entry with `in: release`, with the statements below and one worked example of adding, back-filling and later removing a column across three releases.

| Statement |
|---|
| The previous and the new release use the same database side by side; the migration is applied while the previous release serves |
| A migration leaves the database usable by the previous release: first an addition that both releases tolerate, such as a nullable column or a new table; in a later release the removal of what is no longer used |
| A change that the previous release cannot tolerate, such as dropping or renaming a column it reads, ships one release after the code that stopped using it |
| A rollback deploys the previous release again. It reverses no migration and changes no data, so a destructive migration limits how far back a rollback can go |
| A migration that fails or is stopped can leave changes behind; `starshift` does not undo them |
| A migration can run more than once, after a failure and after an outcome that could not be read, and should be safe to run again |
| The migration runs once per release, on one server, while the lock is held: a long one delays the deployment and refuses other operations meanwhile. Its time limit should have a wide margin, because stopping it part-way is worse than waiting |
| A migration that takes long or needs a maintenance window can be run apart from a deployment with `run` |
| `starshift` does not inspect a migration and cannot tell whether it is compatible with the previous release |

### TSK-032 No scheduled or recurring work
**Tier:** Release 1
`starshift` shall not schedule, queue or repeat tasks, and shall install nothing on a server that could start one: a task container is created only by an invocation of `starshift`. The documentation shall state this and describe the alternatives: a scheduler outside `starshift`, such as a CI system or a timer on the operator machine, that calls `run <task>`; and an application service that contains its own scheduler and runs as a single container on one server.
