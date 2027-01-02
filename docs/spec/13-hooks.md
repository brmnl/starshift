# 13. Hooks and aliases

This document defines hook entries, the commands that a project declares under `hooks` and that `starshift` runs at the hook points of [00-overview.md](00-overview.md), section 5: where and with what they run, timeouts, failures, completion, skipping, nested invocations and output. It also defines the command aliases under `aliases`. It leaves confirmation to [15-cli-and-output.md](15-cli-and-output.md) (CLI-014), the rules for all declared commands to [16-security.md](16-security.md) (SEC-011), secrets to [12-secrets.md](12-secrets.md) and task containers to [10-tasks-and-commands.md](10-tasks-and-commands.md).

## 1. Declaring hooks

### HKS-001 The `hooks` key
**Tier:** Core
The top-level key `hooks` shall be a mapping from a hook point name to a list of entries; every list is empty by default. The names are the nine hook points of [00-overview.md](00-overview.md), section 5. Any other key makes the configuration invalid (exit class 3), and the error lists the valid names. A hook point without entries does nothing and prints nothing. A list that an environment sets replaces the project-level list of that hook point as a whole ([01-configuration.md](01-configuration.md), CFG-026).

```yaml
hooks:
  post-build:
    - name: scan
      run: image-scanner --fail-on critical "$STARSHIFT_IMAGE"
      timeout: 15m
      required: true
  pre-switch:
    - name: migrate
      run: bin/migrate
      in: release
  on-failure:
    - run: .starshift/hooks/notify.sh failed
      secrets: [chat_webhook]
```

### HKS-002 Entries
**Tier:** Core
An entry shall be a string, which is a command and equal to a mapping that has only `run`, or a mapping with the keys below. An entry without `name` is identified in output and records as `<hook point>[<n>]`, where `<n>` is its position in the list counted from 1, for example `post-build[2]`. An unknown key, a value that is not allowed, a duplicate `name`, and a key that is not allowed for the hook point or for the value of `in` make the configuration invalid (exit class 3); the error names the hook point and the entry. `run` is opaque text: the substitution of [01-configuration.md](01-configuration.md) (CFG-017) is not applied to it, no part of it is checked as a path (CFG-038), and a program or script that it names and that does not exist fails the entry when it runs.

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `run` | string | required | A non-empty command string, which may have several lines. A path to a script is a command string |
| `name` | string | none | Matches `^[a-z][a-z0-9_-]*$`, at most 63 characters; unique among the entries of all hook points and of all `pre_update` lists; not a hook point name |
| `in` | string | `local` | `local`: the entry runs on the operator machine (HKS-005). `release`: it runs in a container of the new release (HKS-010); allowed only at `pre-switch` |
| `service` | string | The only application service | The application service that supplies the container; allowed only with `in: release` (HKS-010) |
| `timeout` | duration | `10m`; `60s` at `on-failure` and `finally` | `1s` to `24h`; `1s` to `5m` at `on-failure` and `finally` (HKS-009) |
| `secrets` | list of strings | empty | Names of defined secrets, without repetition (HKS-008) |
| `pass_environment` | list of strings | empty | Variable names, or prefixes followed by `*`; allowed only with `in: local` (HKS-006) |
| `required` | boolean | `false` | `true`: the entry cannot be skipped (HKS-020) |

### HKS-003 Only declared commands run
**Tier:** Core
`starshift` shall run a command of the project only when an entry under `hooks`, or another key that is defined to hold a command, declares it. It shall never search a folder for scripts and never run a file because of its name, its location or its permission bits. The folder `.starshift/` beside the configuration file is a convention for files such as hook scripts: a script in it runs only if the `run` of an entry names it.

### HKS-004 Hook points by command
**Tier:** Core
Each command shall run the hook points of the table, which names every command of [15-cli-and-output.md](15-cli-and-output.md) (CLI-042), and no others, at the moments and with the lock that [00-overview.md](00-overview.md), section 5, states. `pre-batch` and `post-batch` run once per batch, `pre-switch` once per release (HKS-015), every other hook point once per invocation. While an entry runs at a hook point that holds the lock, other operations on the same project and environment are refused on the locked servers ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009). The entries of `pre_update` of a stateful service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-015) have the form of HKS-002 with `in: local` only; `pre_update` is not a hook point and is invalid under `hooks`, and sections 2, 3 and 7 apply to its entries with the variables of HKS-007.
Why: a version that exists has passed `post-build` when it was built, and the `pre-switch` entries of a release that `rollback` deploys have run.

| Command | Hook points that run |
|---|---|
| `build` | `pre-build`, `post-build`, `on-failure`, `finally` |
| `deploy` that builds | All nine |
| `deploy --version` with an existing version | All except `pre-build` and `post-build` |
| `build` or `deploy` when every image of the version is already published ([03-build-and-images.md](03-build-and-images.md), IMG-027) | As above, without `pre-build` and `post-build` |
| `rollback` | `pre-deploy`, `pre-batch`, `post-batch`, `post-deploy`, `on-failure`, `finally` |
| `deploy` or `rollback` whose plan changes nothing on any targeted server ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-019) | As above, without `pre-deploy`, `pre-switch`, `pre-batch` and `post-batch`; `post-deploy` and `finally` run |
| `recover --resume` | Those of the command that the `kind` of the `pending` release record names ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-023). For the kind `deploy`: those of `deploy --version` for the release it continues; the record of HKS-015 decides which `pre-switch` entries still run. For the kind `rollback`: those of `rollback`, so that no `pre-switch` entry runs |
| `recover --abort` | Those of `rollback` |
| `recover` without `--resume` and `--abort` | None |
| `ingress upgrade` | `pre-batch`, `post-batch`, `on-failure`, `finally` (HKS-018) |
| `server setup --apply`, `lock freeze`, `lock unfreeze`, `lock evict`, `ingress setup`, `ingress remove`, `maintenance on`, `maintenance off`, `service start`, `service stop`, `service restart`, `service update`, `volume remove`, `remove`, `prune`: the other commands that change something on a server | `on-failure`, `finally` |
| `run`, `exec` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-029), `server exec`, `server shell`: they run a command of the operator | None |
| `server check`, `releases`, `lock status`, `audit`, `ingress status`, `ingress logs`, `status`, `logs`, `doctor`: they only read | None |
| `init`, `config validate`, `config render`, `config show`, `config schema`, `server trust`, `ingress hash-password`, `secrets check`, `version`, `completion`: they work on the operator machine only | None |
| Every mode of a command that only plans or previews: `--dry-run`, and `server setup` without `--apply` | None |

## 2. Execution

### HKS-005 Execution on the operator machine
**Tier:** Core
An entry with `in: local` shall run on the operator machine as the table states, in the same way on a workstation and in any CI system, with and without a terminal. It cannot ask a question. It runs with the privileges of the user who runs `starshift`, without confinement and without a question about it ([16-security.md](16-security.md), SEC-011). No entry runs on a server, except in a container with `in: release`; a local entry that has to act on a server uses a nested invocation (HKS-021) or its own tools.

| Aspect | Behaviour |
|---|---|
| Shell | `/bin/sh -c -- <run>`: the `run` string, unchanged, is the one operand after `--`, so that a string which begins with `-` is a command and never an option of the shell ([16-security.md](16-security.md), SEC-016); `starshift` adds no shell option |
| Working directory | The folder that contains the configuration file |
| Order | The entries of a hook point run one at a time in the order of the list; entries never run in parallel |
| Standard input | `/dev/null` |
| Terminal | None: a new session and a process group of its own |
| Environment | HKS-006 |
| Result | Exit status 0 is success; any other status, a failure to start and a timeout are failures |
| End | The entry has ended when its output is at its end of file and its shell has ended, as for a command substitution of a shell. A process that the entry leaves behind and that holds the output open keeps the entry running until its timeout; one that does not hold it is left running and is not ended |

### HKS-006 Environment of a local entry
**Tier:** Core
An entry with `in: local` shall receive only the variables of the sources below and nothing else of the environment of the `starshift` process; where two sources supply the same name, the later row wins. An element of `pass_environment` is a name matching `^[A-Za-z_][A-Za-z0-9_]*$`, or such a name followed by `*`, which selects every variable whose name begins with it. A bare `*` and a name beginning with `STARSHIFT_` make the configuration invalid (exit class 3). A prefix selection never selects a variable whose name begins with `STARSHIFT_`, also where the prefix covers such names, as `STAR*` does: an entry receives of these names only the variables of HKS-007, with the values that `starshift` sets. A variable that a defined secret names as its source `environment` ([12-secrets.md](12-secrets.md), SCT-002) shall not be supplied by rows 1 and 2: an element of `pass_environment` that names such a variable, or whose prefix selects it, makes the configuration invalid (exit class 3), and an entry receives the value only as a secret of its `secrets` list (HKS-008).

| Order | Source |
|---|---|
| 1 | Each of these, if set for the `starshift` process: `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_ALL`, `LC_CTYPE`, `TZ`, `TMPDIR`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR`, `CI` |
| 2 | The variables that `pass_environment` selects, each if set for the `starshift` process |
| 3 | The secrets that the entry names (HKS-008) |
| 4 | The variables of HKS-007 |

### HKS-007 Variables of every entry
**Tier:** Core
`starshift` shall set every variable of the table for every entry; a variable that has no value at the hook point is the empty string. "From" refers to the order of the hook points in [00-overview.md](00-overview.md), section 5. An entry cannot change a value for `starshift` or for a later entry, and `starshift` passes no value from one entry to another; an entry reads further details of the servers through a nested invocation (HKS-021).

| Variable | Value | Has a value |
|---|---|---|
| `STARSHIFT_HOOK` | Hook point name | Always |
| `STARSHIFT_HOOK_NAME` | The `name` of the entry, or its identifier such as `post-build[2]` | Always |
| `STARSHIFT_COMMAND` | The running command, for example `deploy`, `build`, `rollback` or `ingress upgrade` | Always |
| `STARSHIFT_OPERATION_ID` | The operation identifier, or the identifier of the invocation for a command that starts no operation | Always |
| `STARSHIFT_PROJECT`, `STARSHIFT_ENVIRONMENT` | Project name, environment name | Always |
| `STARSHIFT_CONFIG_FILE` | Absolute path of the configuration file | Always |
| `STARSHIFT_STARTED_AT` | Start of the invocation, in UTC, in the form of RFC 3339 | Always |
| `STARSHIFT_VERSION` | The version that is built or deployed | In a command that has a version |
| `STARSHIFT_SOURCE_DIR` | Absolute path of the directory that is built: the snapshot of the commit or, with a working-tree build, the folder of the configuration file ([03-build-and-images.md](03-build-and-images.md), IMG-011) | `pre-build` |
| `STARSHIFT_IMAGE` | A reference under which the entry can read the project image: at `post-build` the built image in the local image store of the operator machine, by its image ID ([03-build-and-images.md](03-build-and-images.md), IMG-024); after the publish phase `<repository>@sha256:<hex>` with the release digest | From `post-build` |
| `STARSHIFT_IMAGES` | The references of all images of the release in the same form, separated by spaces, the project image first | From `post-build` |
| `STARSHIFT_IMAGE_PLATFORMS` | The platforms of the image, separated by commas, for example `linux/amd64,linux/arm64`: those that the registry names where the command asked it, and otherwise those in which the targeted servers hold the image | From `post-build` |
| `STARSHIFT_IMAGE_DIGEST` | The release digest of the project image, `sha256:<hex>`; empty until the image is published | After the publish phase |
| `STARSHIFT_RELEASE` | Release identifier | From `pre-deploy` |
| `STARSHIFT_PREVIOUS_RELEASE`, `STARSHIFT_PREVIOUS_VERSION` | The current release before the operation and its version, when they are the same on all targeted servers; empty on a first deployment and when the servers differ | From `pre-deploy` |
| `STARSHIFT_SERVERS` | Names of the targeted servers, separated by commas | From `pre-deploy` |
| `STARSHIFT_SERVICES` | Names of the services the operation acts on, separated by commas. In `remove` they are the services of the objects that its impact plan deletes, and empty where it ended before it had a plan; in `prune` the value is empty | From `pre-deploy` |
| `STARSHIFT_BATCH_INDEX`, `STARSHIFT_BATCH_COUNT`, `STARSHIFT_BATCH_SERVERS`, `STARSHIFT_BATCH_ADDRESSES`, `STARSHIFT_BATCH_OUTCOME`, `STARSHIFT_BATCH_SUCCEEDED`, `STARSHIFT_BATCH_FAILED`, `STARSHIFT_BATCH_UNKNOWN` | HKS-017 | `pre-batch`, `post-batch`; `on-failure` and `finally` after a failure within a batch |
| `STARSHIFT_OUTCOME` | The `outcome` of the result of the command ([15-cli-and-output.md](15-cli-and-output.md), CLI-023) | `post-deploy` (`succeeded` or `unchanged`), `on-failure` (never one of these two), `finally` |
| `STARSHIFT_EXIT_CODE` | The exit code with which the command will end, as far as it is known when the entry runs (HKS-013) | `on-failure`, `finally` |
| `STARSHIFT_FAILED_PHASE` | The phase or hook point at which the command failed | `on-failure`; `finally` unless the outcome is `succeeded` or `unchanged` |
| `STARSHIFT_ERROR_MESSAGE` | The error message on one line, redacted, at most 1 KiB | `on-failure`; `finally` unless the outcome is `succeeded` or `unchanged` |
| `STARSHIFT_DURATION_SECONDS` | Whole seconds since the start of the invocation | `post-deploy`, `on-failure`, `finally` |
| `STARSHIFT_PREVIOUS_IMAGE_DIGEST` | The digest of the image of the running container of the stateful service, `sha256:<hex>` | Entries of `pre_update` only |

For an entry of `pre_update` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-015), `STARSHIFT_HOOK` is `pre_update`, `STARSHIFT_SERVICES` the stateful service, `STARSHIFT_SERVERS` its server and `STARSHIFT_IMAGE_DIGEST` the digest of the new image of the service; `STARSHIFT_IMAGE`, `STARSHIFT_IMAGES`, `STARSHIFT_IMAGE_PLATFORMS`, `STARSHIFT_RELEASE`, `STARSHIFT_PREVIOUS_RELEASE`, `STARSHIFT_PREVIOUS_VERSION` and the batch variables are empty.

### HKS-008 Secrets of an entry
**Tier:** Core
A local entry shall receive exactly the secrets of its `secrets` list, each as an environment variable with the name and the value of the secret, and no other secret, also none whose source is an environment variable of the `starshift` process. An entry with `in: release` shall receive the secrets of its base service in the forms that the service declares, also when its own list is empty, and those of its own list as environment variables. Secrets are resolved only for an entry that is going to run, at the time and with the errors of [12-secrets.md](12-secrets.md) (SCT-013, SCT-014). The plan of a deployment ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-013) shall name the secrets that each entry receives and, for an entry with `in: release`, which of them come from the service; it shows no value.

| Condition | Result |
|---|---|
| A name in `secrets` that is not a defined secret | Invalid configuration, exit class 3 |
| A secret with `format: binary` | Invalid configuration, exit class 3 |
| A value that cannot be an environment variable ([12-secrets.md](12-secrets.md), SCT-016) | `secret.not_deliverable`: the check is made before the entry runs, and the entry does not run |

### HKS-009 Timeouts
**Tier:** Core
Every entry shall be limited by its `timeout`; no entry runs without one. When the timeout of a local entry expires, `starshift` shall stop the entry as HKS-014 states and record it as `timed_out`, which is a failure. For an entry with `in: release` the timeout limits the run of the container, which is stopped as a task at its time limit ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-011).

### HKS-010 Entries that run in the new release
**Tier:** Core
An entry with `in: release` shall run its command once per release, in one new container on one server, after the prepare phase has completed on every targeted server and before the first container of an application service of the new release is started on any server. `starshift` waits for the container and continues only after exit status 0; several such entries run one after another in the order of the list, each in a container of its own. The container is a task container ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-020) with the properties of the table. `starshift` does not undo what an entry did: the previous release serves while and after the entry runs, changes to data remain when a later step fails and shall therefore be compatible with the previous release, and the message of a failed entry and the documentation shall say so.

| Aspect | Rule |
|---|---|
| Base service | `service`, by default the only application service. Without `service` in a project with several application services, and with a stateful service, the configuration is invalid (exit class 3) |
| Server | The first targeted server, in inventory order, on which the configuration places the base service, also when the run targets a subset of the servers. If no targeted server has it, the command is refused before it builds or changes anything (exit class 4) and names the entry, the base service and its servers |
| Image and definition | The image digest and the definition of the base service in the new release, with its environment, secrets and networks, as for a task of that service |
| Command | `/bin/sh` with the arguments `-c` and the `run` string, in place of the entrypoint and the command of the image and of the service. An image without `/bin/sh` cannot run such an entry |
| Added environment | The variables of HKS-007 and the secrets of the entry (HKS-008). Where a variable of HKS-007 has the name of a release metadata variable of [08-services.md](08-services.md) (SVC-007), the value of SVC-007 applies: `STARSHIFT_IMAGE_DIGEST` is the digest of the image of the container |
| Result | The exit status of the command, as for a local entry; `timeout` applies (HKS-009) |

## 3. Failure and completion

### HKS-011 A failing entry stops its hook point
**Tier:** Core
When an entry fails, the remaining entries of the same hook point shall not run and are recorded as `not_run`. This holds at every hook point, `on-failure` and `finally` included. An entry whose failure is to be ignored ends its command with `|| true`.

### HKS-012 Effect of a failure at each hook point
**Tier:** Core
A failing entry shall have the effect of the table, and at the hook points up to `post-batch` the command does not continue past the hook point; `starshift` rolls nothing back because an entry failed. The exit classes are the usual cases: where several conditions hold, for example when a stateful service was updated in the prepare phase before a `pre-switch` entry fails, or a server ended as `partial` or `unknown`, the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) decides. The error names the hook point, the entry, its exit status or `timed_out`, and its duration. The exit status of an entry is recorded and is never the exit code of `starshift`.

| Hook point | Effect of a failing entry | Exit class |
|---|---|---|
| `pre-build` | The build does not start | 1 |
| `post-build` | The image is not published, and nothing is deployed | 1 |
| `pre-deploy` | No running service has been touched; the lock is released | 1 |
| `pre-switch` | No container of an application service of the new release has been started and no traffic is switched; every server keeps serving the previous release; the failure is recorded (HKS-015) | 1; 5 when the outcome of an entry with `in: release` cannot be observed |
| `pre-batch` | The batch is not started, and no later batch; servers of earlier batches keep the new release | 1 when no service was made current, otherwise 5 |
| `post-batch` | No later batch is started; servers that were rolled out keep the new release. After a batch that itself failed, the failure of the entry is only a warning | 5 when a batch was not started; 6 after the last batch, when every targeted server runs the new release |
| `post-deploy` | The release stays live and stays recorded as `succeeded`. The `end` entry of the audit log, which is written before this hook point runs and before the locks are released, states the outcome on the server and not the failed entry; the JSON result and the operation log state the failed entry | 6 |
| `on-failure`, `finally` | A warning (HKS-013) | Unchanged |

### HKS-013 `on-failure` and `finally`
**Tier:** Core
`on-failure` and `finally` shall run after the outcome of the command has been determined and shall never change it: not the exit class, not the recorded state of the release and not the original error, which stays the first error in the report. A command whose outcome is `succeeded` or `unchanged` has succeeded: `post-deploy` runs after a deployment or rollback with either outcome, `on-failure` after every other outcome of a command of HKS-004 and never after `unchanged`, and `finally` last in both cases. The failure of an entry, a secret that cannot be resolved included, is a warning that names the entry. The result of the command is written after both hook points, because it holds their entries. When it cannot be written ([15-cli-and-output.md](15-cli-and-output.md), CLI-028), the entries have run with the outcome that the command had before, `finally` with `succeeded` or `unchanged` and the exit code 0 after a command that had succeeded until then, and `on-failure` does not run for this failure.
Why: these hook points notify and clean up on the operator machine; no step on which a deployment depends belongs there.

| Subject | Rule |
|---|---|
| Order | `on-failure` before `finally`. A failing `on-failure` entry does not prevent `finally`; a failure at `finally` does not cause `on-failure` |
| Neither runs | When the command ends in the validate phase with exit class 2 or 3; when a confirmation (CLI-014) was declined before the command began; when the `starshift` process is killed or the operator machine fails |
| No later run | Entries that an interruption prevented are not run by a later invocation |
| Limit of an entry | Its `timeout`: `60s` by default, at most `5m` |
| Limit of all entries of both hook points in one invocation | `5m`, counted from the moment the first of these hook points is about to run. It covers the resolution of their secrets ([12-secrets.md](12-secrets.md), SCT-013) and the start, the run and the termination of each entry |
| Within the limit | An entry, and a secret source read for one, gets its own timeout or what remains of the limit, whichever is shorter. A process that still runs one kill delay (HKS-014) before the end of the limit is sent SIGTERM, and at the end SIGKILL; such an entry is `timed_out`. Entries that have not started when the limit is used up are `not_run` |

### HKS-014 Stopping an entry, and signals
**Tier:** Core
`starshift` shall stop a local entry in one way, whatever the cause: it sends SIGTERM to the process group of the entry and, if the group still exists after the kill delay of `5s`, SIGKILL. When `starshift` receives SIGINT or SIGTERM while a local entry runs, it shall stop the entry in this way, record it as `cancelled` and run no further entry of that hook point. An entry that `starshift` stopped has the status of the cause, `timed_out` or `cancelled`, whatever its exit status: an entry that handles SIGTERM and ends with status 0 has not succeeded. After an interruption, whether or not an entry was running, `on-failure` and `finally` shall run with `STARSHIFT_OUTCOME=interrupted` under the rules of HKS-013, with `10s` for each entry and `30s` for all of them together, and the command then ends with exit code 130 or 143. The same limits apply after the limit of `--timeout` ended the work, which stops it as a first signal does ([15-cli-and-output.md](15-cli-and-output.md), CLI-009). A signal that arrives while an `on-failure` entry runs cancels that entry, and `finally` then runs within these limits. A second signal ends `starshift` at once: a running entry is killed and no further entry runs. What else a signal stops is stated in [15-cli-and-output.md](15-cli-and-output.md) (CLI-032, CLI-033). An entry with `in: release` is stopped as a task ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-013), and `starshift` reports it as stopped only when it has observed that the container stopped.

### HKS-015 Completion of `pre-switch` entries
**Tier:** Core
`starshift` shall record each `pre-switch` entry of a release in the gate ([00-overview.md](00-overview.md), section 3) on every targeted server, before the entry starts and when it ends, and shall not run again an entry that is recorded as completed for that release. The ordered list of the `pre-switch` declarations is part of the manifest of the release ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-001), so that it is the same in every run of the release; the record identifies an entry by its `name`, otherwise by its position in that list. A run, which is a `deploy` of the release or a `recover --resume` that continues a deployment (HKS-004), reads the record on its targeted servers before it changes anything and treats each entry, in the order of the list, as the first table states; a completion recorded on one of these servers counts on all of them. `starshift` shall never run an entry with an unknown outcome, and never take it as completed, without the answer of the operator; the second table states what follows from it. The record lasts as long as a server keeps a release record of the release ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-008), `rollback` runs no `pre-switch` entry, and the `pre_update` entries of one update of a stateful service are recorded in the same way on the server of the service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-015). The mechanism is in [design.md](../design/design.md), section 7.3.
Why: an entry such as a database migration must not run a second time unnoticed, and whether it completed cannot always be observed.

| Recorded for the entry | What a run of the same release does |
|---|---|
| Completed, with exit status 0 | It does not run the entry and reports it as `already_completed` |
| Failed, timed out or cancelled | It runs the entry. Entries shall therefore be safe to run more than once |
| Skipped with `--skip-hook` (HKS-019) | The entry has not completed: the entries after it ran in that run, and a run without the option runs it |
| Nothing | It runs the entry |
| Started, without an end, as an interrupted run leaves it; the container of the entry runs or has exited on a targeted server | It takes the exit status of the container: 0 counts as completed, another status as failed. It waits for a container that still runs, up to the `timeout` of the entry, and stops one that exceeds it, which counts as failed |
| Started, without an end; the entry ran on the operator machine, or its container is not found running or exited on a targeted server | The outcome is unknown |
| A record that cannot be read | The outcome of every entry is unknown ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005) |

| Subject | Rule for an entry with unknown outcome |
|---|---|
| Refused commands | `deploy`, `rollback`, `service update` and `remove` of the project and environment on that server, whatever the release: exit class 4. The message names the entry, where it ran, `recover --hooks completed` and `recover --hooks rerun`; `status` shows the entry ([14-operations.md](14-operations.md), OPR-002) |
| Answer of the operator | `recover --hooks completed` records the entry as completed. `recover --hooks rerun` records it as failed, so that the next deployment of the release runs it ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-024) |
| The run in which it arises | When the outcome of an entry with `in: release` cannot be observed, for example after a lost connection, the run does not start the entry again, starts no container of an application service of the new release and ends with exit class 5 |
| Runs on a subset of servers | The record exists only on the servers that a run targeted. A later run that targets only other servers may run the entries a second time. The plan of a run that targets a subset of the servers of the release shall warn of it and of records on other servers that it does not update ([00-overview.md](00-overview.md), section 6.5, limit 4) |

### HKS-016 Record of hook results
**Tier:** Core
`starshift` shall report the result of every entry of every hook point that the command reached, in the terminal output, in the JSON result and in the operation log ([15-cli-and-output.md](15-cli-and-output.md), CLI-023, CLI-025): the hook point, the identifier of the entry, where it ran (`local` or `release`), the status, the exit status where there is one, the start time and the duration. The state of the release is reported apart from the results of entries: a release that is live and whose `post-deploy` entry failed is shown as `succeeded`, the entry as `failed`.

| Status | Meaning |
|---|---|
| `succeeded` | Exit status 0 |
| `failed` | Another exit status, or the entry could not be started |
| `timed_out` | Terminated at its timeout, or at the time limit of its hook point (HKS-013); the result names the limit that applied |
| `cancelled` | Terminated because the work of the invocation was stopped: by a signal to `starshift`, or at the limit of `--timeout` ([15-cli-and-output.md](15-cli-and-output.md), CLI-009), which stops the work as a first signal does |
| `skipped` | Not run because of `--skip-hook` |
| `not_run` | Not run because an earlier entry failed, a time limit was reached or the work of the invocation was stopped |
| `already_completed` | Not run because the entry is recorded as completed for the release |
| `unknown` | The outcome of the entry could not be observed |

## 4. Batch hooks

### HKS-017 Batch hooks and their server lists
**Tier:** Release 1
`pre-batch` and `post-batch` shall run once for each batch of a rollout, with the servers of that batch in the variables below; [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-027) defines the batches. No server of a batch is changed before all `pre-batch` entries for that batch have succeeded. `post-batch` runs after every batch whose `pre-batch` entries succeeded, also when a server of the batch failed, and then finds every server of the batch in exactly one of the three lists, in inventory order. When a `pre-batch` entry fails, `post-batch` does not run for that batch, and `on-failure` and `finally` receive the batch variables of that batch. `starshift` does not know and does not undo what a batch entry did outside the servers, and the documentation shall say so.
Why: servers are taken out of an external load balancer before they are changed and put back afterwards, each according to its own outcome.

| Variable | Value |
|---|---|
| `STARSHIFT_BATCH_INDEX` | Number of the batch, counted from 1 |
| `STARSHIFT_BATCH_COUNT` | Number of batches of the rollout |
| `STARSHIFT_BATCH_SERVERS` | Names of the servers of the batch, separated by commas, in inventory order |
| `STARSHIFT_BATCH_ADDRESSES` | Addresses of the same servers as the inventory gives them, in the same order |
| `STARSHIFT_BATCH_OUTCOME` | At `post-batch`: `succeeded` when every server of the batch is in `STARSHIFT_BATCH_SUCCEEDED`, otherwise `failed`. Empty at `pre-batch` |
| `STARSHIFT_BATCH_SUCCEEDED` | At `post-batch`: the servers of the batch that run the new release with every service, separated by commas. Empty when there is none, and at `pre-batch` |
| `STARSHIFT_BATCH_FAILED` | At `post-batch`: the servers of the batch on which the rollout failed and which serve what they served before. Empty when there is none, and at `pre-batch` |
| `STARSHIFT_BATCH_UNKNOWN` | At `post-batch`: the servers of the batch of which neither is established: those with the outcome `partial` or `unknown`. Empty when there is none, and at `pre-batch` |

### HKS-018 Batch hooks of an ingress upgrade
**Tier:** Release 1
`ingress upgrade` shall run `pre-batch` before and `post-batch` after each batch of servers whose ingress it replaces ([06-ingress.md](06-ingress.md), ING-044), with the variables of HKS-017 and the effects of HKS-012. The variables of HKS-007 that describe a version, an image or a release are empty.

## 5. Skipping

### HKS-019 `--skip-hook`
**Tier:** Release 1
Every command that runs a hook point (HKS-004) shall accept the option `--skip-hook <name>`, which may be given several times and which the option table of each such command lists; a command that runs none rejects it as a usage error ([15-cli-and-output.md](15-cli-and-output.md), CLI-008). `<name>` is a hook point name, which selects all entries of that hook point, or the `name` of one entry under `hooks`; a `pre_update` entry cannot be skipped ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-015). A selected entry does not run in this invocation and its secrets are not resolved; it is reported as `skipped` on a line of its own in the terminal output, in the JSON result and in the operation log, the audit entry of the operation names it ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025), and a skipped `pre-switch` entry is recorded as skipped (HKS-015). No option skips all hooks at once, and a skip affects no check that `starshift` performs itself.

| `<name>` | Result |
|---|---|
| A hook point that the command does not run, or that has no entries | Accepted; nothing is skipped |
| Neither a hook point name nor the name of an entry under `hooks` | Usage error, exit class 2, before anything else happens |
| Selects an entry with `required: true` | Refused (HKS-020) |

### HKS-020 Required entries cannot be skipped
**Tier:** Release 1
An entry with `required: true` shall not be skipped. When `--skip-hook` selects such an entry, by its name or through its hook point, the command shall end with exit class 4 before it does anything else and shall name the entry; it does not skip the other selected entries and continue.

## 6. Nested invocations

### HKS-021 `starshift` invoked from a hook
**Tier:** Release 1
An invocation of `starshift` that finds `STARSHIFT_HOOK` and `STARSHIFT_OPERATION_ID` in its environment is a nested invocation and shall follow the table. These variables only ever cause a refusal: a nested invocation shares no lock with the outer operation, and no variable, option or file makes `starshift` treat a lock as held by itself or leave out a check, an entry or a `required` entry. A nested invocation loads the configuration and resolves the secrets it needs itself. An invocation that a secret command starts carries the same marks, with `STARSHIFT_HOOK=secret` ([12-secrets.md](12-secrets.md), SCT-005), and follows the same table.
Why: an `on-failure` or `finally` entry can call `run` or `exec` without being reached again.

| Nested command | Rule |
|---|---|
| A command that only reads, such as `status`, `logs`, `releases` or `config show` | Permitted at every hook point; it takes no lock |
| `run`, `exec` | Permitted at every hook point. They behave as outside a hook and run no hook point ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-029). `run` needs the lock to create its container and is refused with exit class 4 where the lock is held, also by the outer operation (TSK-009; [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-014) |
| Every other command | Refused with exit class 4 before it does anything; the message says that the command cannot be run from a hook |

## 7. Output

### HKS-022 Output of entries
**Tier:** Core
`starshift` shall make the run of every entry visible as the table states. The output of entries is the same on a terminal, without one and in CI, apart from the presentation rules of [15-cli-and-output.md](15-cli-and-output.md) (CLI-017, CLI-018).

| Subject | Rule |
|---|---|
| Start and end | One line before an entry runs, with the hook point, the identifier of the entry and where it runs; one line after it ends, with its status of HKS-016 and its duration: an entry that timed out or was cancelled is shown as `timed out` or `cancelled`, not as failed. The events of the operation log carry the same status ([15-cli-and-output.md](15-cli-and-output.md), CLI-025) |
| Relay | Standard output and standard error of the entry, line by line in the order of arrival, on standard error of `starshift`, each line with the identifier of the entry. The entry writes both to one channel, so that the order of its lines is kept; the relay therefore does not tell the two apart. A line longer than `64KiB` is relayed in parts of that length. Standard output of `starshift` stays reserved for the result |
| Default verbosity | The output of every entry is shown |
| Quiet verbosity | The output of an entry is shown only when the entry fails: at least its last 100 lines, with the error |
| Operation log | The output of every entry at every verbosity, within the size limit of a log file ([15-cli-and-output.md](15-cli-and-output.md), CLI-035): output beyond it is cut with a marker, and the last part of the output of each entry is kept |
| Encoding | Bytes that are not valid UTF-8 are replaced by the replacement character before display |
| `in: release` | The output of the container, under the same rules |

### HKS-023 Redaction of hook output
**Tier:** Core
All output of every entry, and `STARSHIFT_ERROR_MESSAGE`, shall pass through the filter for known secret values ([12-secrets.md](12-secrets.md), SCT-028, with the limits of SCT-029) before it is displayed, written to the operation log or included in an error. The filter covers every secret resolved in the invocation, not only those of the entry. The `run` string of an entry is displayed as written; a secret shall therefore not be written into it.

## 8. Recipes

### HKS-024 Documented and tested recipes
**Tier:** Release 1
The user documentation shall contain a recipe for each use of the table: a complete `hooks` fragment with the explanation needed to adapt it. Each recipe names the external tools that have to be present on the operator machine and the versions it was tested with, states that they run with the privileges of the user who runs `starshift`, and is exercised by automated tests, including the case in which the external tool reports a failure and the entry stops the command. `starshift` shall not download, install, bundle or update an external tool, and no recipe adds behaviour to `starshift` that is specific to one.

| Use | Hook point | Content |
|---|---|---|
| Tests and static checks | `pre-build` | Run the test suite of the project and fail the build on failure |
| Image scan | `post-build` | Scan the local image `$STARSHIFT_IMAGE` and fail on findings above a chosen severity |
| Software bill of materials | `post-build` | Produce a bill of materials for `$STARSHIFT_IMAGE` and store it at a path that the project chooses |
| Signing | `pre-deploy`, or a step of the user after `build` | Sign the published image `$STARSHIFT_IMAGE` by its digest, with the key supplied as a secret. The recipe states that signing needs a registry, that no hook point of `build` follows the publish phase, and how a signature policy treats an image that the same run built ([03-build-and-images.md](03-build-and-images.md), IMG-040) |
| Database migration | `pre-switch` with `in: release` | Run the migration command of the application, with the statement that migrations have to stay compatible with the previous release |
| Notification | `post-deploy` and `on-failure`, or `finally` | Send project, environment, version and outcome to a chat or incident service, with the address supplied as a secret |
| External load balancer | `pre-batch` and `post-batch` | Remove the servers of a batch from a load balancer and put them back according to the three lists, with an `on-failure` entry that restores them |

## 9. Aliases

### HKS-025 The `aliases` key
**Tier:** Release 1
The top-level key `aliases` shall be a mapping from an alias name to a string that holds the arguments of one `starshift` command line, without the program name; by default there is no alias. An alias expands only to a command of `starshift`: it cannot name another alias and cannot run a shell command. Aliases are read before the environment is selected ([01-configuration.md](01-configuration.md), CFG-030): an `aliases` key within an environment makes the configuration invalid (exit class 3), and a value is literal, without the substitution of CFG-017. The general help lists the aliases with their values when a configuration is found and can be read; a configuration that cannot be read does not make the help fail ([15-cli-and-output.md](15-cli-and-output.md), CLI-002).
Why: the configuration is text of the repository, and the excluded options exist so that the person who runs a command accepts what the repository asks for.

| Element | Rule |
|---|---|
| Alias name | Matches `^[a-z][a-z0-9-]*$`, at most 32 characters; not a command name and not `help` (HKS-027) |
| Value | A non-empty string whose first word is a command of `starshift`. It may contain sub-commands, arguments and options, the option that selects the environment included, and none of the options of the next row |
| Options that a value shall not contain | Every option that confirms, grants trust, states an outcome that `starshift` cannot observe, or skips a check: `--yes` and `-y`, the latter also in a group of short options such as `-qy`, `--accept-new`, `--fingerprint`, `--replace`, `--hooks`, and every option whose name begins with `--allow-` or `--skip-`. Such a value makes the configuration invalid (exit class 3); the error names the alias and the option. These options have effect only when typed on the command line ([15-cli-and-output.md](15-cli-and-output.md), CLI-005). Words after a `--` are not options of `starshift` and are not covered |

```yaml
aliases:
  console: exec web -- bin/console
  web-logs: logs --services web
```

### HKS-026 Expansion and arguments
**Tier:** Release 1
When the first word of the command line that is not a global option is an alias name, `starshift` shall replace that word, once, by the words of the alias value and interpret the result as if it had been typed, under every rule of the resulting command, confirmation (CLI-014) included. Options of an alias value are defaults: an option typed on the command line, before or after the alias name, replaces the same option of the value, with its value or its whole list, before the command line is checked. Before the expanded command does anything else, `starshift` shall write the expanded command line in full to standard error, at every verbosity and with secret values redacted; standard output is not affected.

| Subject | Rule |
|---|---|
| Words | The value is divided at spaces and tabs. Single and double quotes group characters into one word; a backslash outside single quotes makes the next character literal. An unbalanced quote makes the configuration invalid (exit class 3) |
| Nothing else is interpreted | No variable expansion, no command substitution, no file name patterns and no `~`; a `${VAR}` in a value stays as written |
| Global options before the alias name | Kept in place |
| Arguments after the alias name | Appended after the words of the value, unchanged and in order. After a value that holds `--` they all belong to the command that receives the arguments after `--`, also a word that looks like an option of `starshift`: such an option is typed before the alias name |
| Check for an option given twice ([15-cli-and-output.md](15-cli-and-output.md), CLI-001) | Applies to the typed options only |
| Repeated expansion | None: a word of the expansion is never expanded again |

### HKS-027 Names and validation of aliases
**Tier:** Release 1
An alias name shall not be equal to the name of a command of `starshift` or to the reserved word `help`; such an alias makes the configuration invalid (exit class 3), and the error names the alias. `config validate` and every command that loads the configuration shall check every alias: the name, the division into words, that the first word is a command, that the command and the options of the value exist, that the command accepts each of them and that an option that takes a value has one, and that the value contains no option that HKS-025 excludes; arguments that the user is expected to append, a missing subcommand among them, are not checked, the value of an option is checked when the expanded command runs, and the alias that is used is checked in the same way before the environment is selected (CFG-030). A first word that is neither a command nor an alias is a usage error (exit class 2), whose message lists the aliases when a configuration is found. Without a configuration file no alias exists, and the word is an unknown command.
