# 05. State, locking and recovery

This document states what a user observes of the state that `starshift` keeps on a server, of the locks, of interrupted runs and of the audit log, and defines `lock status`, `lock freeze`, `lock unfreeze`, `lock evict`, `recover` and `audit`. Release records are in [04-deployment-and-releases.md](04-deployment-and-releases.md), hook entries and the gate in [13-hooks.md](13-hooks.md), `status` and `remove` in [14-operations.md](14-operations.md). The mechanism is in [design.md](../design/design.md) and [locking.md](../design/locking.md).

## 1. State on the server

### STA-001 State directory
**Tier:** Core
Everything that `starshift` remembers about a server outside Docker shall be in the state directory of that server, as text files that a person with access can read with standard tools such as `ls`, `cat` and `lslocks`. Nothing is kept on the operator machine in its place, so every operator sees the same state, and commands that only read shall change no file in it. No file in it shall hold a secret value, a digest of one or a registry credential; the one exception is a kept log tail, which holds the output of its container as written ([14-operations.md](14-operations.md), OPR-028, with the number that is kept in OPR-036). The layout is in [design.md](../design/design.md), section 3.1.

### STA-002 Conditions of the state directory
**Tier:** Core
The state directory shall be a directory, not a symbolic link, on a local file system; ext4, XFS and Btrfs are supported. Only `server setup` creates it ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-047), and `server check` verifies its conditions with the item `state.directory` (HST-044). Every other changing command shall be refused before any change in these cases:

| Condition | Message names | Exit class |
|---|---|---|
| The state directory is missing, or `server setup` has not completed it | `starshift server setup` | 4 |
| It is on a network file system or a file system in user space | The file system | 4 |
| Its owner, group or mode differs from STA-003 | The expected and the found values | 4 |
| It was set up for another Docker Engine than the one that answers | `starshift server setup`, which repairs it after a confirmation (HST-047) | 4 |
| Its format is not supported by this version of `starshift` ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-027) | The required version of `starshift` | 4 |

Why: the locks are kernel file locks, which behave differently on other file systems.

### STA-003 Access rights
**Tier:** Core
The state directory and everything in it shall have the access rights below, whatever the file mode mask of the account that writes, and never the sticky bit, so that a file written by one account can be replaced by another account of the group. Access is thereby given to exactly the accounts that can use Docker on the server, and nothing outside the ingress configuration grants a permission to others. The state depends on the home directory of no account, and operators with different accounts share one state.

| Object | User | Group | Mode |
|---|---|---|---|
| State directory | `root` | Group of the Docker socket | `2770` |
| Directories below it | The account that created them | The same, inherited | `2770` |
| Files | The account that created them | The same, inherited | `0660` |
| The ingress configuration: `ingress/` and everything below it ([design.md](../design/design.md), section 3.1) | The account that created them | The same, inherited | Directories `2775`, files `0664`: readable by the ingress container, writable by no other account |

### STA-004 Format of the state
**Tier:** Core
The state directory and each of its JSON files shall carry a format number; Release 1 defines format `1` and has no conversion command. Which changes keep the format, among them a field that a reader does not know, and how a version of `starshift` treats a format that it does not support are stated in [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-024, DST-027).

### STA-005 Missing and unreadable files
**Tier:** Core
A file of the state directory that is missing where it is needed, or that cannot be parsed, shall never be repaired silently: a command that needs it is refused with exit class 4, and the message names the file and its repair. The error has the code `state.record_unreadable` for a record that cannot be parsed and `state.record_missing` for the record of a service that is missing while containers of the service exist. The table covers the subject of this document; release records are in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-006), records of stateful services in [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-004), the ingress configuration in [06-ingress.md](06-ingress.md) (ING-019).

| File | Effect | Repair |
|---|---|---|
| Record of the holder of a lock | None on whether the lock is held; an operation that holds it has lost it (STA-012) | Written new by the next operation that takes the lock |
| Freeze | Counts as set | `lock unfreeze` |
| Request for an eviction | Ignored | Removed by the next `lock evict` |
| Gate | Every entry counts as started with unknown outcome ([13-hooks.md](13-hooks.md), HKS-015) | `recover --hooks completed` or `recover --hooks rerun` (STA-024) |
| Record of an application service, also missing while containers of the service exist | `status` shows `record missing`; a run that handles the service is refused | `deploy`, `rollback`, `recover --resume` or `recover --abort`, after a confirmation that states that the service is interrupted |
| Line of the audit log | Skipped when shown | None needed |

### STA-006 State after `remove`
**Tier:** Core
`remove` of a whole project and environment ([14-operations.md](14-operations.md), OPR-030) shall delete from the state directory of a server, while it still holds the lock of the project and environment, the directory of that project and environment with everything in it, the holder, eviction and freeze files of its lock included, so that the release of the lock writes no holder file and the next command that takes the lock writes a new one. Only the directory of its lock files stays, with the two empty lock files, which no command ever deletes, renames or replaces, together with the directory of the project, which its other environments share, and its lines in the audit log; a removal that ends before the directory is deleted leaves it, and the next `remove` deletes it. While a stateful service remains because the command did not name it, the state of the project and environment shall stay, with the record of that service, and the output says so (OPR-034).
Why: a command that starts during a removal meets the same lock.

## 2. The locks

### STA-007 Operation identifier
**Tier:** Core
Every invocation of `starshift` that changes state on a server shall create one operation identifier on the operator machine, the same for all servers: 32 lower-case hexadecimal characters that encode 16 random bytes ([00-overview.md](00-overview.md), section 4.3). The command prints it, and it names the operation as the holder of a lock, in the audit log, in the release records it writes and in the label `dev.starshift.operation` of every object it creates.

### STA-008 Scope of the lock
**Tier:** Core
A command that creates, replaces, starts, stops or removes containers, networks or volumes of a project and environment, changes its routes or writes its records shall hold the lock on every server it targets, from before its first change until after its last; the first creation of a stateful service takes it on every server of the inventory ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-044). Commands that only read, among them `status`, `releases`, `logs`, `audit`, `lock status`, `recover` without an option and every dry run, and `exec`, `server exec` and `server shell` shall take no lock and work while one is held. `run` holds the lock only while it creates and starts its container; ending or removing a task container by its own run needs none ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-009). The lock of one project and environment blocks no other; [design.md](../design/design.md), section 6, lists the locks of every command.

### STA-009 A lock that cannot be taken
**Tier:** Core
An operation shall take the lock on all targeted servers, in the order of the inventory and without waiting, before it changes anything on any of them. If it cannot take one, it shall still try every other targeted server once, then release those it took and end before any change; the message names every server that refused, each with its condition:

| Condition | Message names | Exit class |
|---|---|---|
| The lock is held on a targeted server | For each such server the holder: operation identifier, command, operator and start time, and the release only where the holder knew it before it took the lock. A deployment, a rollback and `recover` settle their release only under the lock, from the release records of the servers ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-003, REL-038), so their holders name none | 4 |
| A freeze applies (STA-017) | Who set the freeze, when and why | 4 |
| A targeted server cannot be reached | The server | 4 |
| A file change of an earlier operation is still in progress on a server after `60s` | The server and the cause | 4 |

Why: no attempt waits while another lock is held, so operations with overlapping sets of servers cannot block each other.

### STA-010 `--lock-wait`
**Tier:** Core
Every command that takes a lock shall accept `--lock-wait <duration>`; without it a held lock refuses at once. With it, an operation that finds a lock held shall release the locks it took, wait 1 to 5 seconds, chosen at random, and try the complete set of servers again, until all locks are taken or the duration has passed, which ends the command with exit class 4. While it waits, it shows the holder once and the remaining time at intervals. It waits for a held lock only: a freeze, a server that cannot be reached and a file change that is still in progress (STA-009) end the command at once, also when another server refused with a held lock.

### STA-011 Release of the lock
**Tier:** Core
An operation shall release its locks when it ends, whatever its outcome; a failure while releasing is reported and does not replace the original error; after an operation whose change is complete on every targeted server it gives exit class 6 ([15-cli-and-output.md](15-cli-and-output.md), CLI-029). A lock has no time limit while its operation runs. After `starshift` is killed or the connection is lost, the lock is normally free within about `35s`, which is not guaranteed, and a restart of the server frees every lock. A free lock needs no command to clear it and no waiting time follows: the next command observes the server and continues (STA-020).

### STA-012 Loss of a lock
**Tier:** Core
An operation that loses a lock on a server, for example through an eviction, a lost connection or a suspended operator machine, shall make no further change on that server, shall report the server as `unknown`, and ends with exit class 5, or 4 when it had changed nothing, with the code `lock.lost`. A request that Docker Engine or the ingress had already received is not held back; what it leaves is found by the next run (STA-020).

### STA-013 Server-wide lock
**Tier:** Core
Changes of the shared ingress of a server, by whatever project, shall take place one after another under the server-wide lock ([06-ingress.md](06-ingress.md), ING-017). A project operation takes it after the lock, holds it for one change of the ingress configuration only, and never while it waits for readiness, a drain or a person; `ingress setup`, `ingress upgrade`, `ingress remove` and `volume remove --ingress` hold it for their whole work on a server. A command waits up to `30s` for it. If it is still held, the step fails with the ingress unchanged and the message names the operation that holds it: a command that takes only this lock ends with exit class 4, and in a deployment or rollback the traffic switch has failed (ING-033).

### STA-014 Invocations from hooks
**Tier:** Core
An invocation of `starshift` from a hook shall have its own operation identifier, and no environment variable, file or option lets it share or bypass a lock of the operation that runs the hook. `run`, the one changing command that a hook may start ([13-hooks.md](13-hooks.md), HKS-021), is therefore refused with exit class 4 at a hook point where the outer operation holds the lock ([00-overview.md](00-overview.md), section 5) and names that operation as the holder; `--lock-wait` waits in vain. At a hook point where no lock is held it takes the lock in the normal way. The container of an entry with `in: release` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-020) is created by the operation that runs the hook point, under the lock that it holds, and takes no lock of its own.

### STA-015 Limits of the locks
**Tier:** Core
The locks shall bind invocations of `starshift` only, and the documentation shall state that:

- a person or program that uses Docker or the ingress on the server directly is not held back, and what it changes is drift;
- every account with access to the state directory can read and change its files;
- the lock of one server says nothing about another server: an environment is protected because an operation takes the locks of all its servers first.

## 3. Lock commands

### STA-016 `lock status`
**Tier:** Core
`starshift lock status` shall show the locks of every targeted server without taking a lock and without changing anything; it accepts `--servers`, and, because it asks no question and takes no lock, neither `--yes` nor `--lock-wait`. Whether a lock is held is determined from the lock itself, never from the record of its holder or from a time. A server counts as not read when it cannot be reached, when it has no state directory (`state.directory_missing`, which names `starshift server setup`; such a server is not reported as `free`), when its state directory or a lock file is not what it must be (`state.directory_unusable`), and when a lock was being taken or given up there for longer than `5s` (`lock.status_busy`).

| Shown per server | Content |
|---|---|
| Lock of the project and environment | `free` or `held`; if held, the holder: operation identifier, command, operator, account and start time, and the release where the record of the holder states one (STA-009) |
| Server-wide lock | The same |
| Stale holder | The record of a holder whose lock is free, after a killed process or a restart of the server, marked as stale |
| Unreadable record | A record of a holder that cannot be read or that names no operation is shown as unreadable; whether the lock is held still follows from the lock itself |
| Requested eviction | For either lock, while `lock evict` waits for the holder: a request is shown only while the lock is held and the request names the operation that holds it |
| Freeze | Of the project and environment and of the whole server: operator, time and reason |

| Outcome | Exit class |
|---|---|
| Every targeted server was read, whatever the state of its locks | 0 |
| One or more targeted servers could not be read; the others are shown, and each server that was not read is reported with its own error, which keeps its code and its exit class | 1 |

### STA-017 `lock freeze`
**Tier:** Release 1
`starshift lock freeze --reason <text>` shall set a freeze for the project and environment on the targeted servers or, with `--server-wide`, for every lock of each targeted server. While a freeze applies, every command that takes a lock, other than the `lock` commands, shall end with exit class 4 before any change and show who set the freeze, when and why; no option overrides it. A freeze stops nothing that runs, leaves commands that take no lock unaffected, and lasts across restarts of the server until `lock unfreeze`; setting it again replaces the reason. The command takes the lock, or the server-wide lock, to set the freeze, so a held lock refuses it unless `--lock-wait` is given.

| Option | Value | Default | Effect |
|---|---|---|---|
| `--reason` | Text of at most 500 characters | None; required | Reason, shown to everyone who is refused |
| `--servers` | Selection ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers | Freeze these servers only |
| `--server-wide` | None | Off | Freeze the targeted servers for all projects and environments and for the shared ingress |
| `--lock-wait` | Duration | None | STA-010 |
| `--skip-hook` | Name; may be repeated | None | Skips entries of `on-failure` and `finally`, the hook points of this command ([13-hooks.md](13-hooks.md), HKS-004, HKS-019) |

| Outcome | Exit class |
|---|---|
| The freeze is set on every targeted server | 0 |
| `--reason` is missing or too long | 2 |
| The lock is held, or a server could not be reached | 4 |
| The freeze was set on some servers and not on others | 5 |

### STA-018 `lock unfreeze`
**Tier:** Release 1
`starshift lock unfreeze` shall remove the freeze of the project and environment on the targeted servers or, with `--server-wide`, the freeze of the whole server. It takes the same lock as `lock freeze` and accepts `--servers`, `--server-wide`, `--lock-wait` and `--skip-hook`, each as for `lock freeze` (STA-017). On a server without a freeze it changes nothing, says so and succeeds.

| Outcome | Exit class |
|---|---|
| The freeze is removed, or none was set | 0 |
| A server could not be reached, or the lock is held | 4 |

### STA-019 `lock evict`
**Tier:** Release 1
`starshift lock evict` shall make a running operation give up the lock on the targeted servers or, with `--server-wide`, the server-wide lock; it is the only way to take a lock from a live holder and is meant for an operation that hangs. It shows the holder (operation identifier, command, operator, account and start time), asks for confirmation, asks the holder to end and waits up to `15s`. The request needs access to the state directory and no right over the account of the holder: a holder of the same account that has not ended after `15s` is ended by a signal, and for a holder of another account the command prints the process identifier, the account and the administrative command that ends it. The command changes no container, route or record, changes nothing where the lock is free and says so, and names the next step: running the evicted command again, or `recover`; the evicted operation ends as STA-012 states.

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | All servers | Evict on these servers only |
| `--server-wide` | None | Off | Evict the holder of the server-wide lock |
| `--yes` | None | Off | Give the confirmation ([15-cli-and-output.md](15-cli-and-output.md), CLI-014) |
| `--skip-hook` | Name; may be repeated | None | Skips entries of `on-failure` and `finally`, the hook points of this command ([13-hooks.md](13-hooks.md), HKS-004, HKS-019) |

| Outcome | Exit class |
|---|---|
| The lock is free on every targeted server, after the eviction or because it was not held | 0 |
| A holder of the same account could not be ended | 1 |
| Confirmation missing or declined, or a server could not be reached | 4 |
| A holder of another account did not end within `15s` | 4 |

## 4. Interrupted runs and recovery

### STA-020 Interrupted runs
**Tier:** Core
A changing command that is killed, loses its connection or a lock, or meets a restart of the server leaves an interrupted run. Nothing records how far it came and nothing has to be repaired by hand: an interrupted run shall refuse no command, and no command waits for a time to pass. Only two things that it can leave refuse commands, each with exit class 4: a hook entry with unknown outcome (STA-024) and a missing or unreadable record (STA-005). `status` ([14-operations.md](14-operations.md), OPR-002 to OPR-004) and `recover` shall report an interrupted run with these states; [00-overview.md](00-overview.md), section 6.4, states what each point of interruption leaves.

| State | Shown for | Meaning |
|---|---|---|
| `interrupted run`, with the release | A server | A `pending` release record whose operation holds no lock |
| `leftover`, with a count | A service | Containers that the next command which handles the service removes first |
| `being replaced`, `no container` | A service | No current container: past a point of no return, or wanted running |
| `update interrupted` | A stateful service | An update that only `service update` continues or returns ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-018) |
| `outcome unknown` | A hook entry | STA-024 |

### STA-021 Running a command again
**Tier:** Core
Every changing command that brings a server to a wanted state shall be safe to run again after it succeeded, failed or was interrupted: it determines what to do from the configuration and from what it observes on the server at that moment, completes what is missing and duplicates nothing. An object that exists as wanted is used as it is, an object to be removed that is gone counts as removed, and a run that finds nothing to change ends with exit class 0 and says so. No container is started a second time, and a hook entry or a task whose outcome is unknown is never run again automatically. For `rollback` this holds in the form `rollback <release>`, which `starshift` prints whenever it proposes a retry ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-038). A command that runs a command of the operator is not covered: every invocation of `run <task>` is a new run with a new run identifier and repeats the effects of the task, whatever became of an earlier run. A run whose result was not received is observed or waited for by its run identifier, with `run --status <id>` or `run --wait <id>` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-016 and TSK-018), which start nothing.

### STA-022 `recover`
**Tier:** Core
`starshift recover` without `--resume`, `--abort` or `--hooks` shall report what interrupted runs left on the targeted servers (STA-020), take no lock, run no hook point and change nothing. For each server it shows the interrupted release with its command, operator and start time, each affected service with its state, each hook entry with unknown outcome and where it ran, and what `--resume` and `--abort` would do there. A run whose operation still holds its lock is reported as running and no option acts on it. `--resume` together with `--abort`, and a value of `--hooks` other than `completed` or `rerun`, are usage errors with exit class 2.

| Option | Value | Default | Effect |
|---|---|---|---|
| `--resume` | None | Off | Continue towards the `pending` release (STA-023) |
| `--abort` | None | Off | Return to the current release (STA-023) |
| `--hooks` | `completed` or `rerun` | None | State the outcome of hook entries with unknown outcome (STA-024); alone, or with `--resume` or `--abort` |
| `--skip-hook` | A hook point or the name of an entry; may be repeated | None | With `--resume` or `--abort`: skip those hook entries ([13-hooks.md](13-hooks.md), HKS-019) |
| `--servers` | Selection | All servers | Report or act on these servers only |
| `--yes` | None | Off | Give the confirmations of STA-023 |
| `--lock-wait` | Duration | None | STA-010 |

| Outcome without `--resume`, `--abort` and `--hooks` | Exit class |
|---|---|
| Nothing interrupted on any targeted server | 0 |
| A targeted server could not be read: it is reported as `unknown`, the others as usual | 5 |
| Something interrupted was found and reported, an interrupted or failed update of a stateful service included | 7 |

### STA-023 `recover --resume` and `recover --abort`
**Tier:** Core
With `--resume` or `--abort`, `recover` shall take the lock on every targeted server on which something is interrupted and act there as the table states, by the procedures of `deploy` and `rollback` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-037 and REL-038). `--resume` follows the kind of the `pending` record (REL-004): an interrupted deployment is continued as a deployment, with its hook points, and an interrupted rollback as a rollback, with the hook points of a rollback and without `pre-switch`. `--abort` runs the hook points of a rollback ([13-hooks.md](13-hooks.md), HKS-004), and a `pre-switch` entry that is recorded as completed is not run again (HKS-015). The command resolves secrets from the current configuration where it creates a container and changes no server on which nothing is interrupted: the output names `deploy` as the way to complete the release on servers that the interrupted run had not reached. `--abort` reverts no data and no effect of a hook, and the output says so when a `pre-switch` entry of the release had started. A confirmation ([15-cli-and-output.md](15-cli-and-output.md), CLI-014) is asked before a missing or unreadable record of a service is written new (STA-005), and before `--abort` where no release has succeeded: its plan then states that no release exists to return to and lists what will be removed.

| Found on a server | `--resume` | `--abort` |
|---|---|---|
| An interrupted deployment or rollback: a `pending` release record | Continues it from its record by the procedure of its kind: a record of the kind `deploy` as `deploy` of that release would, a record of the kind `rollback` as `rollback <release>` with the release of the record would | Returns every service to the current release, as `rollback` would, and records the `pending` release as `failed` with the reason `aborted`. The source is the newest `succeeded` record of the current release on the server, also when its scope is limited: what that record holds for every application service of the server is restored, the services outside its scope included (REL-004), and the command is not refused. This is the one exception to the source rule of REL-038. Without a current release, every application service of the record is removed, after the confirmation |
| No such record; an application service with a leftover, being replaced, or wanted running without a current container | Removes the leftovers and brings the service to what its record states | The same |
| A stateful service without a container | Creates it from its record. An interrupted or failed update is not continued: it is reported with `service update <service>` and `service update <service> --previous` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-018) | The same |
| A hook entry with unknown outcome | Refused without `--hooks` (STA-024) | The same |

| Outcome with `--resume`, `--abort` or `--hooks` | Exit class |
|---|---|
| Everything interrupted on the targeted servers is completed, returned or settled, or nothing was interrupted | 0 |
| Refused before any change: a held lock, a freeze, an unreachable server, a hook entry with unknown outcome without `--hooks`, a missing confirmation | 4 |
| A step failed after the first change | 1, 5 or 6, as the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) determines for the deployment or rollback that the command stands for |

### STA-024 `recover --hooks`
**Tier:** Core
A `pre-switch` or `pre_update` entry that was started and whose outcome cannot be observed has an unknown outcome ([13-hooks.md](13-hooks.md), HKS-015), and the commands that it refuses and `recover` name the entry, where it ran and both values of `--hooks`. `recover --hooks completed` shall record every such entry on the targeted servers as completed, so that it is not run again for that release or update; `recover --hooks rerun` shall record it as failed, so that the next run of the release, or the next `service update`, runs it again; the output states which of the two follows. Given alone, the option settles the outcome and does nothing else: it takes the lock on the targeted servers, asks no question, because its value is the answer, and takes no lock where the outcome of every entry is known. The answer for a run of an entry on one server holds for the same run on the others. A gate that cannot be read does not name its entries, so `completed` records for its release as a whole that every `pre-switch` entry is completed: no `pre-switch` entry of that release runs any more, also one that had not started before the interruption, whatever the configuration names at the time of the answer. `rerun` is the answer where this is not certain and the entries can run twice: every entry of the release then runs, except one that another targeted server records as completed. It has no effect on an entry whose outcome can be observed, which the output says; with `--resume` or `--abort` the entries are settled first, and the exit classes are those of STA-023.

## 5. The audit log

### STA-025 Audit entries
**Tier:** Core
Every operation shall append two entries to the audit log of each server it targets: `start` when it has taken the lock and before its first change, and `end` when it ends on that server. `exec`, `run`, `server exec` and `server shell` append the same two entries whether or not they take a lock ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-030; [02-servers-and-ssh.md](02-servers-and-ssh.md), HST-050), and so do the two other commands that change a server without a lock of their own: `lock evict` (STA-019), with the kind `lock evict`, and `server setup --apply` (HST-048), with the kind `server setup`, which appends each entry on a server whose state directory exists at that moment, so that a first setup leaves an `end` entry without a `start` entry; commands that only read append none, and an operation that is killed leaves a `start` entry without an `end` entry. An entry is one line with one JSON object and shall hold no secret value, no command text, no argument of a command, no environment value and no output; an entry that would be longer than 4096 bytes, its line ending included, is shortened: the last name of its longest list is dropped until the entry fits, and nothing in the entry marks the shortening. If the `start` entry cannot be appended, also because the connection to the server was lost at that moment ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-032), the operation ends with exit class 1 before it changes anything, except `server exec` and `server shell`, which run with a warning (HST-050); if the `end` entry cannot be appended, an operation whose change is complete on every targeted server, such as a deployment, a rollback or a removal, also one that found nothing to change, ends with exit class 6, and after an operation that did not succeed a warning is reported. `exec` or `run` whose command had ended with status 0 then ends with exit class 1, and its error states that the command itself completed ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-012, TSK-021). For `server exec` and `server shell`, which end with the status of a command of the user, the failure is a warning.

| Field | Content |
|---|---|
| `time` | Time on the clock of the server, UTC, RFC 3339 |
| `event` | `start` or `end` |
| `operation` | Operation identifier |
| `kind` | The command, for example `deploy`, `rollback`, `recover`, `lock freeze` |
| `project`, `environment` | Names; absent for an operation on the server as a whole |
| `release` | Release identifier, where one applies. A `start` entry holds it only where the operation knew its release before it took the lock: a deployment, a rollback and `recover` settle theirs only under the lock (STA-009), so only their `end` entries hold it |
| `servers`, `services` | Targeted servers and selected services of the operation |
| `account` | Account on the server, as the server reports it: 1 to 128 bytes of visible characters without white space |
| `operator` | Identity declared by the operator machine, by default the local user name and the name of the machine, written `<user>@<machine>`: 1 to 128 bytes of visible characters without white space |
| `tool_version` | Version of `starshift` |
| `outcome` | In `end` entries: `succeeded`, `unchanged`, `failed`, `partial`, `not_started` or `unknown`. For `run`: the outcome of the task ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-010), or `started` for a detached run |
| `exit_class`, `duration_ms`, `error` | In `end` entries: exit class, duration on this server and, after a failure, the error code ([15-cli-and-output.md](15-cli-and-output.md), CLI-031), never a message. For `run` and `exec`, which end with the exit status of their command ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-012, TSK-021), `exit_class` holds that status, 0 to 255 |
| `task`, `run` | For `run`: the task name, or `-` for an ad hoc command, and the run identifier |
| `exit_status` | In `end` entries of `run` and `exec`: exit status of the command, where it was observed |
| `skipped_hooks` | In `end` entries: names of hook entries skipped with `--skip-hook` ([13-hooks.md](13-hooks.md), HKS-019) |
| `volumes` | For `volume remove`: names of the volumes |
| `hooks` | For `recover`: the value given with `--hooks` |

### STA-026 Size of the audit log
**Tier:** Core
The audit log of a server shall be the file `audit.jsonl` in the state directory and one earlier generation, `audit.jsonl.1`: when `audit.jsonl` is larger than 1 MiB, the next entry starts a new file and the previous file replaces the earlier generation. Both together never exceed about 2 MiB, and the bound is not configurable. Entries of operations that write at the same moment shall be complete lines in the current file, and none is lost when the file changes. An entry counts as appended only when it is durable on the server: an append that cannot be made durable has failed (STA-025). Keeping entries longer is the task of an external system that collects the files.

### STA-027 Limits of the audit log
**Tier:** Core
The documentation and `starshift audit --help` shall state these limits, and `starshift` shall claim no tamper resistance for the audit log:

- every account with access to the state directory can change or delete it: it is a record for operators, not evidence against them;
- it records operations of `starshift` only, not what is done with Docker commands on the server;
- `operator` is declared by the operator machine and is not verified; `account` is the account that the SSH server authenticated;
- times come from the clock of each server, so entries of different servers can be ordered only as exactly as those clocks agree;
- its size is bounded, and older entries are lost unless they are collected elsewhere.

### STA-028 `audit`
**Tier:** Release 1
`starshift audit` shall show the audit entries of the selected project and environment from both audit files of every targeted server, filtered and merged on the operator machine, without taking a lock or changing anything. The two files of a server are read as they are at one moment, so that a change of file at that moment (STA-026) neither hides an entry nor shows one twice; of a file that was made larger than 2 MiB by other means, the first 2 MiB are read. The `start` and `end` entries of one operation on one server are one line: start time, server, shortened operation identifier, command, release, operator and account, outcome and duration; an operation without an `end` entry is shown as `running` while it holds its lock and as `interrupted` otherwise. Lines are ordered by time, newest first, and the output states that times come from the clocks of the servers. The machine-readable output holds the entries unchanged, with the server added ([15-cli-and-output.md](15-cli-and-output.md), CLI-023).

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection | All servers | Read these servers only |
| `--limit` | Number of operations | 50 | Show this many operations, newest first |
| `--since`, `--until` | A duration before now (`2h`, `168h`) or an RFC 3339 time, in the forms of `logs` ([14-operations.md](14-operations.md), OPR-017) | None | Limit by time |
| `--operation` | Operation identifier, or a unique prefix of at least 8 characters | None | One operation |
| `--release` | Release identifier | None | Operations on one release |
| `--kind` | Command | None | Operations of one command |
| `--services` | Selection | None | Operations that selected one or more of these services; a name is matched as written in the entries, whether the configuration declares it or not |
| `--all-projects` | None | Off | Include all projects and environments on the targeted servers, and operations on the server as a whole |

| Outcome | Exit class |
|---|---|
| All targeted servers were read | 0 |
| One or more targeted servers could not be read; the entries of the others are shown | 1 |
| Invalid option value | 2 |
