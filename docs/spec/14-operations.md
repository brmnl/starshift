# 14. Operations

This document defines the commands that observe and clean up what `starshift` deployed: `status` with drift detection and the listings of containers and images, `logs`, `doctor`, `remove` and `prune`. It defines the model of findings and what a failure report contains. Conventions of all commands, output forms and confirmation are in [15-cli-and-output.md](15-cli-and-output.md); locks, interrupted runs and `recover` in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md); `ingress status` and ingress logs in [06-ingress.md](06-ingress.md); deletion of volumes in [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md).

## 1. Status

### OPR-001 Status command
**Tier:** Core
`starshift status` shall show what exists of the selected project and environment on every targeted server, as observed during the invocation (OPR-002 to OPR-004). It shall change nothing, take no lock, write no audit entry, run no hook, resolve no secret other than those that supply the SSH identities of the targeted servers ([12-secrets.md](12-secrets.md), SCT-012), keep no copy of server state on the operator machine, and complete while another operation holds the lock. The observation of one server shall be limited to `30s` after its connection is established; connections are established within the limit of [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-039, `--connect-parallel`). The configuration is read for the project, the environment, the inventory and the declared services, and is compared with the servers only for `pending change` (OPR-003); what a deployment would change is shown by `deploy --dry-run` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-043).

```
starshift status [--servers <selection>] [--services <selection>]
              [--watch [--interval <duration>]]
              [--containers [--all] [--release <id>]]
              [--images]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers of the environment | Limits the servers that are observed. |
| `--services` | Selection of services ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) | All services | Limits the services that are shown. |
| `--watch` | None | Off | Repeats the observation until interrupted (OPR-009). |
| `--interval` | Duration, `2s` or longer | `5s` | Time between observations with `--watch`. |
| `--containers` | None | Off | Lists containers in place of the status tables (OPR-014). |
| `--all` | None | Off | With `--containers`: includes every container, whatever its state. |
| `--release` | Release identifier | None | With `--containers`: limits the list to one release. |
| `--images` | None | Off | Lists images in place of the status tables (OPR-015). |

`--watch`, `--containers` and `--images` exclude each other. `--interval` without `--watch`, and `--all` or `--release` without `--containers`, are usage errors. A service that a record on a targeted server names and the configuration does not declare is shown, marked as not declared, and can be named with `--services` ([15-cli-and-output.md](15-cli-and-output.md), CLI-007).

The options `--watch`, `--interval` and `--images` are of the tier Release 1, as the behaviour that they select is (OPR-009, OPR-015). Before Release 1, `status` accepts none of them: each is a usage error as an unknown option ([15-cli-and-output.md](15-cli-and-output.md), CLI-008).

A run that ends with exit class 7 reports one error with the code `status.problems`, which names the problems; the problems themselves are part of the result. A value that could not be observed on a reachable server is reported as an error with the code `status.unobserved`, and a server that could not be reached with the error of its connection; the exit class of the command is 5 in both cases, whatever class such an error has on its own.

| Outcome | Exit class |
|---|---|
| Every targeted server was observed and no problem (OPR-004) was found | 0 |
| Every targeted server was observed and at least one problem was found | 7 |
| A targeted server, or a value on a reachable server, could not be observed | 5 |
| An option is invalid or names an unknown server or service | 2 |
| The configuration is invalid | 3 |

### OPR-002 State of a server
**Tier:** Core
For each targeted server, `status` shall report the members below; the names are those of the JSON form (OPR-008). An operation that holds the lock is not reported as an interrupted run, and a hook entry that it started is not reported with an unknown outcome. Resource figures such as processor load, memory use and free disk space are not part of `status`.

| Member | Values | Meaning |
|---|---|---|
| `name` | String | Server name from the inventory. |
| `reachability` | `reachable`, `unreachable` | Whether the server could be connected to and its Docker Engine queried. |
| `unreachable_reason` | String or `null` | The cause when the server is `unreachable`. |
| `observed_at` | Timestamp | Time on the operator machine at which the observation of this server ended. |
| `engine_version` | String or `unknown` | Version of the Docker Engine. |
| `release.current` | String, `null` or `unknown` | The current release of the server. `null`: no release has succeeded there. |
| `release.newest`, `release.newest_status` | String, `null` or `unknown`; `pending`, `succeeded`, `failed`, `null` or `unknown` | The newest release record and its status ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-006). |
| `lock.state` | `free`, `held`, `unknown` | State of the lock on this server. |
| `lock.operation`, `lock.command`, `lock.holder`, `lock.since` | Strings or `null` | Operation identifier, command, operator and start time of the holder ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-016). |
| `freeze.state` | `none`, `frozen`, `unknown` | Whether a freeze applies to the project and environment on this server. |
| `freeze.reason`, `freeze.since` | Strings or `null` | The recorded reason and time of the freeze. |
| `interrupted_run.state` | `none`, `present`, `unknown` | `present`: a `pending` release record exists and no operation holds the lock. |
| `interrupted_run.release`, `.operation`, `.command`, `.started_at` | Strings or `null` | Release, operation identifier, command and start time, from that record. |
| `hooks.state` | `none`, `outcome unknown`, `unknown` | Whether a hook entry of the project and environment has an unknown outcome ([13-hooks.md](13-hooks.md), HKS-015). |
| `hooks.entries` | List of `{name, release, service, where}` | Each such entry: its name, the release of a `pre-switch` entry or the stateful service of a `pre_update` entry, and where it ran (`operator machine` or a server name). |
| `ingress.state` | `running`, `not running`, `not installed`, `activation interrupted`, `unknown` | State of the ingress, as [06-ingress.md](06-ingress.md) (ING-040) defines it. |
| `ingress.image`, `ingress.version` | Strings, `null` or `unknown` | Image digest and Caddy version of the ingress container. `null` where the state is `not installed`. |
| `drift` | See OPR-012 | Drift that concerns the server and no single service. |
| `kept_log_tails` | List of `{service, time, file}` | The kept log tails of the project and environment on the server (OPR-028), newest first, each with its service, its time and its file. They are no problem. |
| `services` | List | One entry per service (OPR-003). |

### OPR-003 State of a service
**Tier:** Core
For each service on each targeted server, `status` shall report one state and the members below. `state` and `health` are separate values: a container shall never be reported as `ready` because it runs. A release that leaves a service unchanged leaves it in the container that an earlier release created; `release` then names that earlier release, which is neither a problem nor drift. The state of TLS certificates is part of `ingress status` ([06-ingress.md](06-ingress.md), ING-040).

| State | Meaning |
|---|---|
| `running` | The service is wanted running and its current container runs. |
| `stopped` | The service is stopped on purpose. Its kept container, where one exists, is its current container. |
| `down` | The service is wanted running; its current container exists and does not run. |
| `no container` | The service is wanted running, is not being replaced, and has no current container. |
| `being replaced` | The service is being replaced: it has no current container, and its routes answer 503. |
| `update interrupted` | A stateful service that is being replaced and whose record states that an update did not complete ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-004), whether or not the record holds a previous definition, while no operation holds the lock: an update was interrupted or has failed. A first creation that failed is `being replaced`. |
| `record missing` | Containers of the service exist and its record is missing or cannot be read ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005). |
| `not deployed` | The configuration declares the service; the server has neither a record nor a container of it. |
| `unknown` | The state could not be observed. |

Two cases that the table does not name are read as follows. A service whose record states its removal, which a removal that did not end leaves, is `not deployed`: the record is none of a service that is deployed, and the containers that are left of the service are leftovers. Containers that carry the label of a service without a record make the service `record missing` where the configuration declares the service; where it does not, no service is shown, and each such container is an `unexpected_container` (OPR-010). A record that exists and cannot be read makes its service `record missing` in both cases.

| Member | Values | Meaning |
|---|---|---|
| `name` | String | Service name. |
| `kind` | `application`, `stateful` | Kind of service. |
| `declared` | `true`, `false` | Whether the configuration declares the service. |
| `state` | See above | State of the service. |
| `stopped_since`, `stopped_by` | Strings or `null` | For a service stopped on purpose: the time and the operation identifier of the stop. |
| `release`, `version` | String, `null` or `unknown` | Release that created the current container, from its label, and the version of that release. Without a current container: the release that the record of the service names. `null` for a stateful service. |
| `image` | String, `null` or `unknown` | Image digest of the current container; for a stateful service the digest of its authorised definition. |
| `containers` | List | Every container of the service, each with `name`, `id`, `role` (OPR-014), `release`, `state` as the Docker Engine reports it, `health`, `started_at`, `exit_code` and `restart_count`. |
| `leftovers` | Number or `unknown` | Number of leftovers of the service. A container created by the operation that holds the lock is a successor and is not counted. |
| `health` | `starting`, `ready`, `running`, `unhealthy`, `exited`, `none`, `unknown` | Health state of the current container, as [08-services.md](08-services.md) (SVC-021) defines the states: `running` is a running container without a health check. `none`: the service has no current container. |
| `route.state` | `active`, `maintenance`, `unavailable`, `none`, `unknown` | `active`: the ingress forwards to the current container. `maintenance`: the routes are in maintenance mode. `unavailable`: the routes answer 503 because the service is stopped on purpose or has no current container. `none`: the service has no route. |
| `route.hosts` | List of strings | Host names of the routes of the service. |
| `change` | `none`, `pending change`, `unknown` or `null` | For a stateful service. `pending change`: the definition in the configuration differs from the authorised definition, which only an explicit update changes ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-009). `null` for an application service and for a service that is not declared. A declared stateful service without a record has no authorised definition and so the value `none`. |
| `drift` | See OPR-012 | Drift entries of the service. |

### OPR-004 Problems and what an interrupted run left
**Tier:** Core
`status` shall report each condition below as a problem with the next action shown. It reports what exists; it shall not state how far an interrupted run came. A held lock, a freeze, maintenance mode, a service stopped on purpose, a service that is `not deployed`, a `pending change`, a successor of the operation that holds the lock, and different releases on different servers are reported and are no problems.

| Kind | Condition | Next action named |
|---|---|---|
| `down` | A service in the state `down` | `starshift logs` for the service; `starshift service start <service>` |
| `no container` | A service in the state `no container` | `starshift service start <service>` |
| `being replaced` | A service in the state `being replaced` while no operation holds the lock | The interrupted command again, `starshift rollback` or `starshift recover` |
| `update interrupted` | A stateful service in the state `update interrupted` | `starshift service update <service>`, which continues the update, and, where the record holds a previous definition, `starshift service update <service> --previous`, which returns to it |
| `record missing` | A service in the state `record missing` | The file and the repair that [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) (STA-005) defines |
| `leftover` | A service with one or more leftovers | The interrupted command again, or `starshift recover`; the next command that handles the service removes them |
| `unhealthy` | A service whose current container is `unhealthy` | `starshift logs` for the service |
| `running while stopped` | A service stopped on purpose whose kept container runs | `starshift service stop <service>` |
| `drift` | A drift entry on a service or a server (OPR-012) | The `next` of the entry |
| `interrupted run` | A `pending` release record on a server on which no operation holds the lock | The command of that run again, or `starshift recover` |
| `outcome unknown` | A hook entry with unknown outcome on a server on which no operation holds the lock | `starshift recover --hooks completed` and `starshift recover --hooks rerun`, with the entry and where it ran |
| `ingress` | An ingress that is not `running` on a server that has a routed service | For `not running`: `starshift ingress setup`; otherwise the action that [06-ingress.md](06-ingress.md) (ING-040) defines for the state |
| `inherited label` | A container of the project and environment that carries a reserved label which does not apply to it and which comes from its image ([16-security.md](16-security.md), SEC-022) | The repair of the second table. It replaces the next action of `no container` for the same service |

The problem `inherited label` names the container, the label and the image. For a container that the record or the route of a service names as current, every reserved label that does not apply to a container of that service is inherited. For any other container, a reserved label is inherited where the image of the container carries the same label with the same value. `status` sees only the containers with the labels of the selected project and environment.

| Inherited label | Service | Repair |
|---|---|---|
| `dev.starshift.run` without `dev.starshift.task` | Application service | Build the image without the label; stop and remove the container with the Docker commands shown; `starshift deploy`. The service is down from the removal to the end of the deployment |
| `dev.starshift.run` and `dev.starshift.task` | Application service | Build the image without the labels; `starshift remove --services <service> --servers <server>`; `starshift deploy`. The service is down from the removal to the end of the deployment. For a service with a route, which this version does not remove, the Docker commands shown take the place of `remove` |
| Any other | Application service | Build the image without the label; `starshift deploy` |
| `dev.starshift.run` without `dev.starshift.task` | Stateful service | Build the image without the label; stop and remove the container with the Docker commands shown; `starshift remove --services <service> --servers <server>`, which deletes its record and keeps its volumes (DAT-039); `starshift deploy`, which mounts the same volumes. The service is down from the stop to the end of the deployment |
| Any other | Stateful service | Build the image without the label; `starshift remove --services <service> --servers <server>`, which keeps its volumes (DAT-039); `starshift deploy`, which mounts the same volumes. The service is down from the removal to the end of the deployment |

The table is for the current container of a service. Any other container is not needed by a service: its repair is to build the image without the label and to stop and remove the container with the Docker commands shown. Where the configuration does not place the service on the server, the repair is `starshift remove --services <service> --servers <server>`, after the Docker commands where the table names them, and no build and no deployment.

A repair shall lose no data of a stateful service. A container that exists already can hold data in an anonymous volume, where its image declares a volume path that no `volumes` entry covers: DAT-030 applies when a container is about to be created. `starshift remove` deletes such a volume with the container (DAT-029), and no later container mounts it. For such a container the repair of a stateful service therefore has two further steps. Before the other commands, the configuration of the service gets an entry for each such volume, with the generated name of the volume as its `source`, its path as its `target` and `external: true` (DAT-023); the text shows the entry, which covers the path as DAT-030 requires. The container is then stopped and removed with the Docker commands shown, whatever label it inherited, because they leave the volume on the server. Where the configuration does not place the service on the server, no entry is added, and the text names the volumes that stay. The volume that holds the secret files of a service ([12-secrets.md](12-secrets.md), SCT-020) is not named.

The ingress keeps the routes of a service whose container was removed by hand: they answer with the status 502 until the deployment has put a new container behind them, and the text says so.

The Docker commands are `docker container stop <container>` and then `docker container rm <container>`, with the name of the container. The stop gives the process the stop timeout that the container was created with ([08-services.md](08-services.md), SVC-026). For a container without one, the first command states the configured stop timeout of the service. The text names the server on which the commands are run, and states that they remove only the container and that its volumes stay. A name that does not have the form of a container name of Docker is not put into a command: the text then shows the identifier of the container.

### OPR-005 Unknown and unreachable state
**Tier:** Core
A value that could not be observed shall be reported as `unknown`: never empty, omitted, shown as a healthy value or taken from an earlier invocation. A failure to observe one server shall not prevent the observation of the others.

| Situation | Reported |
|---|---|
| A server cannot be reached | `reachability` is `unreachable`; `unreachable_reason` states the cause, for example a connection timeout with its duration, a refused login or a host key that does not match; every other value of the server is `unknown`; one entry is shown for each service that the configuration places there, with every value `unknown`. |
| A server is reachable and one source cannot be read, for example the ingress configuration | Only the values from that source are `unknown`; the reason is reported. |
| A release record cannot be read and is newer than the newest readable `succeeded` record | `release.current` is `unknown`; the record is named; an older release is not presented as the current one. The values of the services are still reported. |

### OPR-006 Releases across servers
**Tier:** Core
`status` shall summarise which release each targeted server runs: the state of the environment over the targeted servers, `uniform`, `mixed`, `none` or `unknown`, as [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-006) derives it from the current release of each server, and each release with the servers that run it. Release labels of containers and stateful services are not counted. `mixed` is no problem.
Why: a deployment limited to some servers produces `mixed`, and a service that a release left unchanged keeps an older container.

### OPR-007 Text form of the status
**Tier:** Core
With text output, `status` shall print to standard output, in this order: a heading with the project, the environment and the time of observation in UTC; the table of services; the table of servers; the summary of releases (OPR-006); one line per problem with the server, the service where applicable, the observed value and the next action; one line per drift entry; one line per kept log tail with its server, service, time and file. An unknown value is printed as the word `unknown`, a value that does not apply as `-`. The wording and layout are no stable interface; programs shall use the JSON form.

| Table | Rows | Columns |
|---|---|---|
| Services | One per server and service, in inventory order and then in configuration order | `SERVER`, `SERVICE`, `KIND`, `STATE`, `RELEASE`, `HEALTH`, `ROUTE`, `LEFTOVER`, `DRIFT` |
| Servers | One per server | `SERVER`, `REACHABLE`, `LOCK`, `INTERRUPTED`, `HOOKS`, `INGRESS` |

`RELEASE` shows, for a stateful service, the image digest shortened to 12 hexadecimal digits. `STATE` of a stateful service with a `pending change` shows both, for example `running, pending change`. `DRIFT` shows `none`, the number of entries or `unknown`. A service that is not declared has `(not declared)` after its name.

```
SERVER  SERVICE  KIND         STATE           RELEASE                   HEALTH   ROUTE        LEFTOVER  DRIFT
web-1   web      application  running         20261229-093012-8b1f4e7a  ready    active       1         none
web-1   db       stateful     running         sha256:5d0c41a79e2b       ready    -            0         none
web-2   web      application  being replaced  20261229-093012-8b1f4e7a  -        unavailable  0         none
web-3   web      application  unknown         unknown                   unknown  unknown      unknown   unknown
```

### OPR-008 JSON form of the status
**Tier:** Core
With `--output json`, `status` shall write one document with the schema identifier `status/v1` to standard output, with the common members of [15-cli-and-output.md](15-cli-and-output.md) (CLI-023) and the members below. Every member of the schema shall be present in every document. A value that can be unobserved is an enumeration that includes `unknown`, or a string or number that can be `unknown`; it is never a boolean. `declared` is a boolean, because it is read from the configuration.

| Member | Type | Meaning |
|---|---|---|
| `releases.state` | `uniform`, `mixed`, `none`, `unknown` | Summary of releases (OPR-006). |
| `releases.groups` | List of `{release, servers}` | Each release with the servers that run it. |
| `servers` | List | One entry per targeted server, with the members of OPR-002 and OPR-003. |
| `problems` | List of `{server, service, kind, observed, next}` | The problems of OPR-004, which determine exit class 7. |

### OPR-009 Watch mode and stale observations
**Tier:** Release 1
With `--watch`, `status` shall repeat the observation at the interval of `--interval` and redraw the text form after each, until it is interrupted or the limit of `--timeout` is reached. Nothing is installed or left running on a server. When a repeated observation of a server fails, its last successful observation stays on screen, marked `stale` with its age, for example `stale (45s)`; after 3 failed observations in a row its values are replaced by `unknown`. A value is marked `stale` only in watch mode.

| Situation | Exit class |
|---|---|
| `--watch` with `--output json`, or without a terminal on standard output; no server is contacted | 2 |
| Watching ends by an interrupt | 130 |
| Watching ends by `--timeout` | The class of the last observation |

## 2. Drift

### OPR-010 What drift detection compares
**Tier:** Core
`status` and `doctor --remote` shall detect drift by comparing, on each server, the records of the project and environment with what is observed, and report the kinds below. The comparison uses labels and records. It parses no name, compares no complete inspection output with a definition, and never compares a stateful service with a release record.

| Kind | Reported when |
|---|---|
| `container_missing` | A service is in the state `no container`: the container that its record names does not exist. |
| `container_not_running` | A service is in the state `down`. |
| `unexpected_container` | A container carries the labels of the project and environment, is no task container, and carries no service label or the label of a service that has no record on the server. |

| Not drift | Reported as |
|---|---|
| A leftover, and a successor of the operation that holds the lock | OPR-003, OPR-004 |
| The kept container of a service stopped on purpose; a task container | Their role (OPR-014) |
| A difference between the configuration and the record of a stateful service | `pending change` (OPR-003) |
| A current container that an earlier release than the current release of the server created | `release` of the service (OPR-003) |
| Containers of one service on different servers that carry different `dev.starshift.config-hash` labels | Nothing: the definition hash is computed per server ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-002) |

### OPR-011 Drift in runtime settings
**Tier:** Release 1
Drift detection shall also compare the following settings of each running current container with the definition it was created from, and report a difference with the kind `runtime_setting_changed`: the restart policy, the memory and processor limits, and the set of attached networks. No other setting is compared; defaults applied by the Docker daemon and settings inherited from the image are not compared.
Why: these settings can be changed with standard Docker commands without changing a label.

### OPR-012 How drift is reported
**Tier:** Core
Each drift entry shall contain the members below. The `drift` member of a service or server has a `state` of `none`, `present` or `unknown` and the list `entries`; the state is `unknown` when the comparison could not be made, for example because the server is unreachable or its records cannot be read. Drift on a targeted server leads to exit class 7 for `status` and to a `blocking` finding `server.drift` in `doctor --remote`.

| Member | Meaning |
|---|---|
| `kind` | One of the kinds of OPR-010 and OPR-011. |
| `object` | Name and identifier of the container. |
| `expected` | The recorded value. |
| `observed` | The observed value. |
| `next` | A next action, for example `starshift service start <service>`, a deployment, or the removal of an unexpected container with a standard Docker command. |

### OPR-013 Drift is not corrected
**Tier:** Core
`status` and `doctor` shall change nothing on a server when they detect drift, and no command shall correct drift as a side effect of detecting it. Drift is corrected by an explicit command such as `deploy`, `rollback` or `service start`, which apply their own rules, or by the user with standard Docker commands.

## 3. Containers and images

### OPR-014 Listing containers
**Tier:** Core
`starshift status --containers` shall list the containers on each targeted server that carry the `dev.starshift.project` and `dev.starshift.environment` labels of the project and environment. Without `--all` the list holds every running container, the current container of every service whatever its state, every successor and every leftover; with `--all` it holds every such container. `--servers`, `--services` and `--release` limit the list. With `--all`, containers whose name starts with `<project>-<environment>-` and that lack the labels are listed in a separate section headed "Not managed by `starshift`" and are never treated as belonging to the project.

| Column | JSON member | Content |
|---|---|---|
| `SERVER` | `server` | Server name. |
| `CONTAINER` | `name`, `id` | Container name; the JSON form also has the full identifier. |
| `SERVICE` | `service` | Service or task name from the label. |
| `RELEASE` | `release` | Release identifier from the label. |
| `ROLE` | `role` | See below. |
| `STATE` | `state` | Container state as the Docker Engine reports it, with the exit code of an exited container. |
| `HEALTH` | `health` | As in OPR-003. |
| `CREATED` | `created_at` | Creation time. |
| `IMAGE` | `image` | Image digest, shortened to 12 hexadecimal digits in the text form. |

| Role | Meaning |
|---|---|
| `current` | The current container of a service, also the kept container of a service stopped on purpose. |
| `successor` | A container of a service that the operation holding the lock created and that is not current. |
| `leftover` | A leftover. |
| `task` | A task container. |
| `unaccounted` | A container that is none of the above (`unexpected_container`, OPR-010). |

The JSON form has the schema identifier `containers/v1` and the member `containers`. Each entry has, beside the members of the table, the member `exit_code`: the exit code of a container that has exited, and `null` otherwise. The containers of the section "Not managed by `starshift`" are the member `unmanaged`, each with `server`, `name`, `id`, `state`, `created_at` and `image`, and never part of `containers`. The exit class is 0 when every targeted server was read, 5 when one could not be read, and 2 and 3 as in OPR-001.

### OPR-015 Listing images
**Tier:** Release 1
`starshift status --images` shall list, for each targeted server, the images that belong to the project and environment there: those whose digest a release record or the record of a stateful service of the project and environment names, and those that one of its containers uses. Images carry no label of a project ([16-security.md](16-security.md), SEC-023); the inventory of images is that of [03-build-and-images.md](03-build-and-images.md) (IMG-045). The output shall state that images can share layers and that the sum of the sizes is therefore an upper bound of the disk space in use.

| Column | JSON member | Content |
|---|---|---|
| `SERVER` | `server` | Server name. |
| `IMAGE` | `repository`, `digest` | Repository and digest, shortened to 12 hexadecimal digits in the text form. |
| `SERVICES` | `services` | Services that use the image. |
| `RELEASES` | `releases` | Releases that name the image. |
| `STATE` | `state` | `active`: named by the current release or by the record of a stateful service. `retained`: named by another release kept for rollback. `prunable`: neither. `missing`: a kept release names it and it is not present on the server. |
| `SIZE` | `size_bytes` | Size as the Docker Engine reports it. |
| `IN USE` | `containers` | Number of containers of any project that use the image. |

The JSON form has the schema identifier `images/v1` and the member `images`. The exit classes are those of OPR-014.

## 4. Logs

### OPR-016 Logs command and selection
**Tier:** Core
`starshift logs` shall print the output of containers of the project and environment, read through the log interface of the Docker Engine of each server. It shall change nothing on any server, take no lock, run no hook and resolve no secret other than those that supply the SSH identities of the targeted servers ([12-secrets.md](12-secrets.md), SCT-012); `starshift` keeps no log store of its own apart from kept log tails (OPR-028). Without `--release` it reads the running containers of each selected service on each selected server and, where none runs, the most recently created container of the service, such as the kept container of a service stopped on purpose. With `--release` it reads the containers of the selected services that carry that release label, whatever their state. Log lines go to standard output, notices and errors to standard error; lines from the servers that could be read are printed in every case. A task container is no container of a service for this command: its output is that of `run` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-010), and `logs` does not read it.

```
starshift logs [--services <selection>] [--servers <selection>] [--release <id>]
            [--since <time>] [--until <time>] [--tail <n>|all]
            [--follow] [--no-timestamps]
starshift logs <service> --kept [--servers <selection>]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--services` | Selection of services ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) | All services | Services whose containers are read. A service that is recorded on a selected server and no longer declared can be named; a notice says so. |
| `--servers` | Selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers of the environment | Servers that are read. |
| `--release` | Release identifier | None | Reads the containers of that release. |
| `--since`, `--until` | Timestamp or duration | None | Time range (OPR-017). |
| `--tail` | Whole number from 0, or `all` | `100`; `all` when `--since` is given | Line limit (OPR-017). |
| `--follow`, `-f` | None | Off | Follows the containers (OPR-019). |
| `--no-timestamps` | None | Off | Omits the timestamp of each line. |
| `--kept` | None; needs exactly one service name as argument | Off | Prints, for each selected server that has one, the newest kept log tail of that service (OPR-028) in place of container logs: a notice with the server, the time and the file, then the lines as they were stored, without redaction (OPR-021), each after its server and its service. It combines only with `--servers`; with another option of this table, or without the argument, it is a usage error. |

| Outcome | Exit class |
|---|---|
| Every selected server was read, also when the selected range holds no line | 0 |
| A selected server could not be reached, the Docker Engine refused a read for another reason than an unreadable log driver (OPR-020), no container matches the selection on any selected server, or, with `--kept`, no selected server has a kept log tail of the service | 1 |
| An option is invalid, names an unknown server, names a service that neither the configuration nor a record on a selected server knows, or exceeds the limit of OPR-019 | 2 |
| The configuration is invalid | 3 |

### OPR-017 Time range and line limits
**Tier:** Core
`--since` and `--until` shall each accept a timestamp in RFC 3339 form, for example `2026-12-29T10:00:00Z`, or a duration, for example `15m`, meaning that long before the start of the command. `--since` selects lines with a timestamp at or after the given time, `--until` lines with a timestamp before it; timestamps are those that the Docker Engine of each server recorded. `--tail <n>` limits the output to the last `n` lines of each container within the selected range, and `--tail all` removes the limit. A value that cannot be parsed, a `--since` later than `--until`, and `--until` together with `--follow` are usage errors with exit class 2, and no server is contacted.

### OPR-018 Attribution and ordering of log lines
**Tier:** Core
Every log line shall be attributed to its source: in the text form it starts with the server, the service and the release, followed by the timestamp of the Docker Engine in RFC 3339 form with nanoseconds and the line as the container wrote it. Where several selected containers of one service and release exist on one server, the container name replaces the service name. A container that carries no release label has `-` in the place of the release. Standard output and standard error of the container are merged in the text form. Without `--follow` the output is grouped by server in inventory order and then by service in configuration order, and the lines of one container keep the order in which the Docker Engine returns them; `starshift` does not sort lines by timestamp and states nothing about the order of lines from different containers or servers. A container without a line in the selected range produces a notice on standard error and no error.

```
web-1/web/20261229-093012-8b1f4e7a | 2026-12-29T10:15:02.184302117Z GET /health 200
```

### OPR-019 Following logs
**Tier:** Core
With `--follow`, `logs` shall first print the lines selected by `--tail` and `--since` and then new lines as they arrive at the operator machine, each with its attribution and timestamp, until the command is interrupted, the limit of `--timeout` is reached or every followed container has stopped. At most 4 containers per server and 32 in total are followed; a larger selection is refused with exit class 2 and a message that asks for a narrower selection. A container that starts after the command started is not added. When a followed container stops, or the connection to a server is lost, a notice on standard error says so, for a lost connection with the server and the time of the last line received, and the other streams continue; lines are never dropped without a notice.

| How following ends | Exit class |
|---|---|
| Every followed container stopped | 0 |
| The limit of `--timeout` was reached | 0 |
| Every remaining stream ended because its connection was lost | 1 |
| Interrupt | 130 or 143 |

### OPR-020 Limits of log retrieval
**Tier:** Core
`logs` returns only what the Docker Engine of a server still holds, and the command and its documentation shall state the limits below. `starshift` shall not work around them by reading files of the Docker daemon, by changing its configuration or by changing the log driver of a container.

| Limit | Effect |
|---|---|
| The log of a container exists as long as the container | For a removed container the message says that its log is not available. Of a container that failed, or was removed as a leftover, the kept log tail remains and is read with `--kept` (OPR-016, OPR-028). |
| The amount of history depends on the log driver and its rotation | With the default settings of [08-services.md](08-services.md) (SVC-034) the Docker Engine keeps a bounded amount per container and discards the oldest output first. |
| The log drivers `local`, `json-file` and `journald` can be read | Another driver can be read only where the Docker Engine keeps a local cache for it, which is bounded and can have gaps. |
| The Docker Engine reports that the log driver of a container cannot be read | A notice names the container and the driver; the other containers are read; the exit class does not change. |

### OPR-021 Handling of log content
**Tier:** Core
Log lines are output of the application and shall be treated as untrusted.

| Rule | Detail |
|---|---|
| Terminal on standard output | Control characters are replaced by a visible escaped form, except the tab character and escape sequences that only set text colour or style. |
| No terminal | Lines are passed on unchanged. |
| Long lines | A line longer than `64 KiB` is split at that length, and the continuation is marked. |
| Secrets | `logs` resolves no secret, cannot recognise a secret value and does not claim to remove sensitive data from application output; the documentation shall say so. |
| Local log files | Lines retrieved by `logs` are never written to the local log files of `starshift`. |

### OPR-022 JSON form of logs
**Tier:** Release 1
With `--output json`, `logs` shall write JSON lines to standard output: one object per line, as lines become available. Content that is not valid UTF-8 is written with the invalid bytes replaced by the Unicode replacement character. Before Release 1, `logs` does not accept `--output`: the option is a usage error as an option that does not apply ([15-cli-and-output.md](15-cli-and-output.md), CLI-008). Where `STARSHIFT_OUTPUT` selects JSON, the log lines are written in the text form, and an error of the command is written, beside standard error, as one document of the kind `error` ([15-cli-and-output.md](15-cli-and-output.md), CLI-023).

| `type` | Members | Meaning |
|---|---|---|
| `header` | `schema` (`logs/v1`), `tool_version`, `project`, `environment`, `selection` | First line. |
| `line` | `server`, `service`, `release`, `container`, `stream` (`stdout` or `stderr`), `time`, `line` | One log line. |
| `notice` | `server`, `container`, `code`, `message` | A limit or event: an unreadable log driver, a stopped container, a lost connection. |
| `end` | `exit_class` | Last line. |

## 5. Findings and diagnosis

### OPR-023 Findings and the `doctor` command
**Tier:** Core
The checks of `doctor`, of `server check` and of the preflight phase shall report in one form: each check has a result, and a finding has an identifier `<area>.<condition>`, lower case and stable, and a severity. Other documents define their checks in this form; a refusal without an identifier is a message, not a finding. A `blocking` finding ends the preflight phase with exit class 4 before anything on a targeted server changes, and ends a checking command with exit class 7; the `blocking` findings of all targeted servers are collected and reported together, and `warning` and `info` findings are shown while the operation continues. As the error of a command that changes servers, a `blocking` finding has its identifier as its error code, such as `docker.version`; the finding `state.directory` has the code of its narrower condition: `state.directory_missing`, `state.directory_unusable`, `state.other_engine`, `state.unsupported_format`, `state.record_unreadable` or `state.read_failed`.

| Result | Meaning |
|---|---|
| `pass` | The check found what it needs. It may carry facts, which have the severity `info`: a problem of the severity `info` is a `pass` with the fact in `observed`. |
| `warn`, `fail` | The check found a problem of the severity `warning`, or `blocking`. |
| `skipped` | A check it depends on did not pass; that check is named. |
| `unknown` | No result could be established; counted as a `blocking` finding. |

| Member of a finding | Values | Meaning |
|---|---|---|
| `id` | String | Identifier of the check, for example `ssh.client_missing`, `docker.version` or `local.config_valid`. |
| `result` | `pass`, `warn`, `fail`, `skipped`, `unknown` | Result of the check. |
| `severity` | `info`, `warning`, `blocking` | `info` for the results `pass` and `skipped`, `warning` for `warn`, `blocking` for `fail` and `unknown`. |
| `scope` | `server`, `service`, each a string or `null` | What the finding concerns. |
| `observed`, `expected` | Strings | What was found, and what the check needs. |
| `remediation` | String or `null` | What to do, with a concrete command where one exists. `null` where nothing is to be done: for every `skipped` finding, and for a `pass` unless the fact that it carries calls for an action. |

| Area of the identifier | Owning document |
|---|---|
| `local`, `server` | This document (OPR-024, OPR-025) |
| `name` | This document: `name.collision`, defined below |
| `ssh`, `docker`, `platform`, `state` | [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-044); `docker.insecure_registry` in [03-build-and-images.md](03-build-and-images.md) (IMG-004) |
| `ing` | [06-ingress.md](06-ingress.md) (ING-048) |
| `tls` | [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-032) |
| `net` | [11-networking.md](11-networking.md) (NET-041) |
| `secret` | [12-secrets.md](12-secrets.md) (SCT-002) |

`name.collision`, of the severity `blocking`, is the one finding for a name that is taken: a container, network or volume has a name that the command needs and does not carry the labels of the project and environment or, for a shared ingress object, the label `dev.starshift.component`. Every check that meets such an object shall report it under this identifier: the preflight phase, which ends with exit class 4, `server check` and `doctor --remote`; a collision that appears only when the object is created fails the service with the same finding. The finding names the object and, where the object carries the labels of another project and environment, that pair and the pair of the invocation. The object is never taken over, changed, relabelled, renamed or removed.

`starshift doctor` shall run a fixed set of checks and report each as a finding. It acts on one environment, which is selected as for every command ([01-configuration.md](01-configuration.md), CFG-024). It changes nothing on any server, and on the operator machine it writes only what an option names: the snapshot of `--snapshot` and, where it contacts servers, the file of `--log-file`. It never writes a log file to the directory of the local log files ([15-cli-and-output.md](15-cli-and-output.md), CLI-034). Without `--remote` and `--reachability` it contacts no server and no other network service, resolves no secret, runs no hook and no command from the configuration, and a signal ends it at once ([15-cli-and-output.md](15-cli-and-output.md), CLI-032); with either option it reads from the targeted servers, takes no lock, runs no hook and resolves no secret other than those that supply the SSH identities of the targeted servers ([12-secrets.md](12-secrets.md), SCT-012). The text form groups the findings into local checks and one group per server and ends with a count per result; the JSON form has the schema identifier `doctor/v1` and the member `findings`.

```
starshift doctor [--remote [--servers <selection>]] [--reachability] [--snapshot <path>]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--remote` | None | Off | Also runs the checks that need a server (OPR-025). |
| `--servers` | Selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers of the environment | With `--remote`: the servers to check. Without `--remote`: a usage error. |
| `--reachability` | None | Off | Also reads the port bindings of the targeted servers and tests from the operator machine whether published ports can be reached, also without `--remote` ([11-networking.md](11-networking.md), NET-038). |
| `--snapshot` | File path | None | Writes a diagnostic snapshot (OPR-026). |

The options `--remote`, `--reachability` and `--snapshot` are of the tier Release 1, as the behaviour that they select is (OPR-025, OPR-026; [11-networking.md](11-networking.md), NET-038), and `--servers` is accepted only with `--remote`. Before Release 1, `doctor` accepts none of them: each of the three is a usage error as an unknown option, and `--servers` as an option that does not apply ([15-cli-and-output.md](15-cli-and-output.md), CLI-008).

| Outcome | Exit class |
|---|---|
| No `blocking` finding | 0 |
| At least one `blocking` finding, an unreachable server included | 7 |
| The configuration file cannot be found or is ambiguous: `local.config_found` is a `blocking` finding, the checks that need the configuration are `skipped`, and the other checks still run | 7 |
| The configuration is invalid: `local.config_valid` is a `blocking` finding, and the checks that need no valid configuration still run | 7 |
| An option is invalid, or the selection of the environment gives none (CFG-024) | 2 |

A configuration that is missing or invalid is a finding of `doctor`, not the error of exit class 3 that it is for every other command: the command exists to report such a problem beside the state of the other prerequisites. A checking command that ends with exit class 7 reports one error with the code `findings.blocking`, which names the checks with a `blocking` finding; `doctor` and `server check` share the code.

### OPR-024 Checks that need no server
**Tier:** Core
`doctor` shall run these checks on every invocation and report one finding for each identifier, in the order of the table. A prerequisite is checked only for the operations that the configuration needs; one that is missing for an operation the configuration does not use is reported with the severity `info`. A check that needs the configuration is `skipped` where `local.config_found` or `local.config_valid` did not pass.

| Identifier | Checks that | Severity on failure |
|---|---|---|
| `local.config_found` | Exactly one configuration file is found at the expected or given path. | `blocking` |
| `local.config_valid` | The configuration parses, renders and validates, by the rules of `config validate` ([01-configuration.md](01-configuration.md), CFG-041); a failure is reported with file, line and column. | `blocking` |
| `local.config_references` | Every reference to a server, service, task, secret or volume names something declared. | `blocking` |
| `local.tool_version` | The running version of `starshift` satisfies `minimum_tool_version` ([01-configuration.md](01-configuration.md), CFG-012). | `blocking` |
| `local.route_conflicts` | No two routes of the configuration claim the same host name and path prefix. The conflicts are those that the validation reports for the host names of routes. | `blocking` |
| `local.hook_files` | Where the `run` of a hook entry that runs on the operator machine is one word that contains `/`, it names an existing, executable file. Other command text is not inspected. A missing file has the result `warn` in `doctor` only: validation checks no part of `run` as a path, and the entry fails when it is run ([13-hooks.md](13-hooks.md), HKS-002; [01-configuration.md](01-configuration.md), CFG-038). | `warning` |
| `local.secret_sources` | Every secret declaration is well formed; each `file` source exists, is readable and is a file that the resolution accepts, by its path, its kind, its permission bits and its size ([12-secrets.md](12-secrets.md), SCT-003); each `environment` source names a variable that is set. No value is read and no `command` source is run. | `warning` |
| `local.shell` | `/bin/sh` exists and is an executable file, where a hook entry runs on the operator machine or a secret has a `command` source ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-017). The file is looked at and never started. | `blocking` where needed, otherwise `info` |
| `ssh.client_missing`, `ssh.client_unsupported` | The OpenSSH client is installed and its version is supported ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-009). They are two findings: where the client is missing, `ssh.client_unsupported` is `skipped`. | `blocking` |
| `local.known_servers` | The file `.starshift/known_hosts` of the project records a host key for every server of the inventory, under the name by which the OpenSSH client looks the server up: its address, or `[address]:port` for a port other than 22. For a server behind jump servers it records a key for every hop, the hops behind the first one under their route identifiers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-024). The other trust sources are not counted ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-023). | `warning` |
| `local.docker_client` | Docker with Buildx is installed, where the configuration builds an image or delivers through the local registry. | `blocking` where needed, otherwise `info` |
| `local.builder` | A builder that the configuration names exists; a build for several platforms at once has the image store that [03-build-and-images.md](03-build-and-images.md) (IMG-019) requires, which a named builder does not replace. | `blocking` |
| `local.git` | Git is installed and the project is a Git working tree, where the source of a build or the version is taken from Git. Git is looked for and never started: a working tree is recognised by the entry `.git` in the project root or in a directory above it. | `blocking` where needed, otherwise `info` |
| `local.log_directory` | The directory for local log files can be written to. | `warning` |
| `local.environment_variables` | No variable with the prefix `STARSHIFT_` is set that `starshift` does not recognise. | `info` |

### OPR-025 Checks that need a server
**Tier:** Release 1
With `--remote`, `doctor` shall also run the checks below for each targeted server; every check only reads. Where `ssh.connection` or `ssh.host_key` fails, the other checks of that server are `skipped`; a failure on one server does not stop the checks of the others. Servers are checked at the same time, within the limits of [02-servers-and-ssh.md](02-servers-and-ssh.md) (HST-039).

| Identifier | Checks that | Severity on failure |
|---|---|---|
| Identifiers of the other areas (OPR-023) | The items of `server check` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044) and the findings of [06-ingress.md](06-ingress.md) (ING-048), [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-032) and [11-networking.md](11-networking.md) (NET-041). | As those documents define |
| `name.collision` | No object has a name that is taken (OPR-023). | `blocking` |
| `server.lock` | Reports a held lock or a freeze. | `info` |
| `server.interrupted_run` | Nothing is left of an interrupted run: no `pending` release record without a lock holder, no leftover, no service being replaced and no hook entry with unknown outcome. The remediation is the next action of OPR-004. | `blocking` |
| `server.disk_space` | The file systems that hold the Docker data and the state directory have free space. | `warning` below `2 GiB` or 10 per cent free; `blocking` below `500 MiB` |
| `server.clock` | The clock of the server differs from that of the operator machine by less than `60s`. | `warning` |
| `server.ingress_binary` | The Caddy program in the ingress container has not been changed since the container was created. | `blocking` |
| `server.drift` | No drift exists (OPR-010, OPR-011); one finding per drift entry. | `blocking` |
| `server.readiness` | No current container of a service is `unhealthy`. | `blocking` |
| `server.retained_images` | The image of every release kept for rollback is present on the server. | `warning` |
| `server.log_driver` | The log driver of every container of the project and environment can be read. | `warning` |

### OPR-026 Diagnostic snapshot
**Tier:** Release 1
`starshift doctor --snapshot <path>` shall write one gzip-compressed tar archive with file mode `0600` that holds what is needed to diagnose a problem without access to the servers. An existing file at the path is not overwritten: the command ends with exit class 2. After writing, `doctor` shall print the path, the list of files in the archive and a statement that it contains server names, addresses, host names of routes and configuration values and should be read before it is passed on. `starshift` never sends the snapshot anywhere, and writing it does not change the exit class that the findings determine.

| Content of the archive | Detail |
|---|---|
| `manifest.json` | Time, version of `starshift`, the command line and the list of files. |
| Findings | Those of this run, in the JSON form. |
| Rendered configuration | Every secret appears only as its reference; the value of every environment variable of a service, a task and a hook entry is replaced by a marker, so that only the names remain. |
| Versions | The JSON form of `starshift version`, and the versions of the OpenSSH client and of the local Docker client. |
| Local log files | Those of the 5 most recent operations for the project and environment, without the events that carry the output of a build, a hook or a container. |
| With `--remote`, per reachable targeted server | The status document, the lists of containers and images, the Docker Engine version and, for each container of the project and environment, the inspection fields below. |

Inspection data is built from a list of allowed fields; every other field is left out, also one that a later version of the Docker Engine adds.

| Allowed inspection fields |
|---|
| Identifier, name, creation time, image digest and platform |
| Labels in the `dev.starshift.` namespace |
| State: status, exit code, whether the container was ended for exceeding its memory limit, start time, end time, restart count |
| Health status as one word, and the number of failed checks in a row |
| Restart policy, resource limits, user and working directory |
| Names of the attached networks; published ports |
| Mounts: kind, name or source, destination and access |
| Names of the environment variables, without values |

The snapshot shall contain no resolved secret value, no value of an environment variable of a container or of the configuration, no output of a container, a health check, a hook or a build, no command or arguments of a container or of its health check, no label outside the `dev.starshift.` namespace, no private key and no registry credential.
Why: `doctor` resolves no secret, so redaction cannot recognise a secret value in what a server returns.

## 6. Failure reports

### OPR-027 Content of every error
**Tier:** Core
Every error that `starshift` reports shall state the four items below, in the fields and layout of the structured error of [15-cli-and-output.md](15-cli-and-output.md) (CLI-030). A next action shall never be the bypass of a check, of a confirmation or of the lock. Where the state of a server is not known, the first next action names `starshift status`; further ones may name the same command again or `starshift recover`, which observe the server before they change it. An internal error is reported in the same form with the code `internal.unexpected`, a statement of whether any server had been changed and a pointer to the local log file; a stack trace is written only to the local log file and, with `--verbose` given twice, to standard error.

| Item | Content |
|---|---|
| Cause | What went wrong, in one sentence, with the message of the underlying component where there is one. |
| Scope | The server, service, release, operation and lifecycle phase concerned, as far as each applies. |
| Observed state | What `starshift` saw at the time of the failure and, for an operation that changes servers, what is serving now. |
| Next action | At least one, with the exact command where one exists. |

### OPR-028 Output of a container that failed
**Tier:** Core
When a container that an operation started does not become ready within the readiness timeout, or exits before it is ready, the error shall include the items below, taken before the container is removed. The output is redacted as [12-secrets.md](12-secrets.md) (SCT-028) defines, and control characters are escaped as in OPR-021. With `--quiet` the output is left out of the terminal output; it is written to the local log file of the operation in every case. The same items are included when a task container of the operation ends with a non-zero exit status, except the output of a run with `--raw` or `--tty` ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-027, TSK-014), which is neither repeated in the error nor written to any log.

| Item | Content |
|---|---|
| State | Status, exit code, whether the container was ended for exceeding its memory limit and the configured limit, restart count, start time and end time. |
| Output | The last 200 lines of the output of the container, standard output and standard error merged: the kept log tail. The error names the file of the kept log tail on the server. In the JSON result it is the list `observed.container.output` of the structured error. |
| Readiness | The results of the most recent readiness checks that the Docker Engine still holds, at most 5, each with its time, its result and the start of its output. |
| Timing | The readiness timeout that applied and the time that had passed. |

A kept log tail shall be stored on the server before its container is removed, for a failed container and for a leftover alike, as a file of the state directory ([design.md](../design/design.md), section 3.3) that holds the lines as the container wrote them, without redaction. It can therefore hold a secret value that the container printed and is one of the places that [12-secrets.md](12-secrets.md) (SCT-023) lists. At most 20 are kept per project and environment on a server; older ones are deleted in the finalise phase of a deployment and by `prune` (OPR-036). Of the tails of one container only the newest counts and is kept, so that a container which cannot be removed, and of which every run keeps a tail, does not push out the tails of other containers. `status` lists them (OPR-002). The failure output of the command that kept a tail shows it with the secret values known to that run redacted; `starshift logs <service> --kept` prints the newest tail of a service as it was stored (OPR-016).

### OPR-029 Failures on several servers
**Tier:** Core
When an operation fails on more than one server, `starshift` shall report one error per server, each with its own scope and observed state, and not only the first failure. The final summary lists every targeted server with its outcome ([15-cli-and-output.md](15-cli-and-output.md), CLI-020).

## 7. Removal

### OPR-030 Remove command and scope
**Tier:** Core
`starshift remove` shall remove what `starshift` deployed for the selected project and environment, in one of the two scopes below. It shall delete no volume, shall remove a stateful service only when the command names it, and shall never delete an image in a registry, change another project or environment, or change anything on the operator machine apart from its own log output. It is refused with exit class 4 while a hook entry of the project and environment has an unknown outcome ([13-hooks.md](13-hooks.md), HKS-015). A name given with `--services` or `--stateful` can be that of a service that is no longer declared and that a record on a targeted server names; the plan marks it as "not in the configuration", and a name that neither knows is a usage error, reported after the servers have been read. The name of a service that is disabled for the environment and that such a record names is accepted in the same way, and the plan marks it as "disabled in the configuration" ([15-cli-and-output.md](15-cli-and-output.md), CLI-007).

```
starshift remove [--servers <selection>] [--services <selection>] [--stateful <names>]
              [--dry-run] [--yes] [--skip-hook <name>]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers of the environment | Servers on which to remove. |
| `--services` | Selection of services ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) | None | Selects the service scope. |
| `--stateful` | Names of stateful services, each written in full | None | In the project scope: stateful services to remove as well. With `--services`, and with the name of an application service: a usage error. |
| `--dry-run` | None | Off | Prints the impact plan and changes nothing (OPR-032). |
| `--yes` | None | Off | Answers the confirmation (OPR-033). |
| `--skip-hook` | Name of a hook point or of an entry | None | Skips entries of the `on-failure` and `finally` hook points, which `remove` runs ([13-hooks.md](13-hooks.md), HKS-004, HKS-019). |

| Scope | Selected | Removed on each selected server |
|---|---|---|
| Service | With `--services` | For each named service: its routes, its current container, also a kept one, its leftovers, its task containers and its record. A stateful service only when the selection contains its name; `all` and a pattern do not select one. Networks, images, release records and all other services stay. |
| Project | Without `--services` | The routes of every application service and of each stateful service named with `--stateful`, with their part of the ingress configuration; every container of every application service; every task container; each stateful service named with `--stateful`, with its record. The routes of a stateful service that is not named stay (OPR-034). Where no stateful service of the project and environment remains on the server, also the rest of its part of the ingress configuration, its default network and ingress network, the images that only its release records name (OPR-031), and its release records and all its other state in the state directory, last the directory of its state with the files of its lock, apart from the two lock files ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-006). |

| Outcome | Exit class |
|---|---|
| Everything in scope was removed, or there was nothing to remove | 0 |
| A step failed before anything was changed on any server | 1 |
| Invalid option or unknown name | 2 |
| Invalid configuration | 3 |
| Lock held, freeze, missing or declined confirmation, unreachable targeted server, a plan that grew after the confirmation, or a hook entry with unknown outcome | 4 |
| The removal was completed in part | 5 |
| The removal is complete on every targeted server, and a later step failed: the `end` entry of the audit log, the release of a lock, or writing the result | 6 |

### OPR-031 Objects that may be deleted
**Tier:** Core
`remove` and `prune` shall delete an object on a server only when it is in the scope of the command and meets the condition below. An object is deleted by the identifier observed on the server, never by name alone. An object whose name matches the naming scheme of the project and environment and that lacks the labels is not deleted and is listed as not managed by `starshift`; the user can remove it with standard Docker commands. The ownership rules are in [16-security.md](16-security.md) (SEC-023).

| Object | Deleted only when |
|---|---|
| Container | It carries the `dev.starshift.project` and `dev.starshift.environment` labels of the project and environment, and is the current container or a leftover of a service that has a record, or a task container with the labels `dev.starshift.task` and `dev.starshift.run`. A labelled container that is neither is listed as kept. |
| Network | It carries the labels, and no container outside the scope of the command is attached to it. |
| Image | A release record that the command deletes names its digest, no record that stays on the server names it, and no container of any project uses it. The deletion is never forced. |
| Volume that `starshift` manages, external volume | Never. An anonymous volume belongs to its container and is removed with it ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-029). |
| Shared ingress object | Never; only the ingress commands change them ([06-ingress.md](06-ingress.md), ING-047). |

On a server without the containerd image store `remove` deletes no image, as `prune` does not (OPR-036), and its plan lists each such image as kept with that reason.

### OPR-032 Impact plan
**Tier:** Core
Before it changes anything, `remove` shall compute an impact plan from the observed state of the targeted servers, without a lock, and print it; with `--dry-run` it then ends with exit class 0 without a question. A plan that deletes nothing on any targeted server ends the command in the same way, also without `--dry-run`: it asks no question, takes no lock and writes no audit entry. With `--output json` the plan is the member `plan` of the result document, with the lists `removed`, `kept` and `effect` per server. After the confirmation, `remove` takes the lock on every targeted server and computes the plan again before the first change, leftovers included; if the new plan would delete an object that the confirmed plan did not contain, it shall release the lock, change nothing, report the difference and end with exit class 4.

| Part, per server | Content |
|---|---|
| Removed | Every route, container, network, image and state entry that will be deleted. |
| Kept | Every object of the project and environment that will remain, each with the reason, for example "volume", "stateful service not named", "image in use by another project", "shared ingress" or "not managed by `starshift`". |
| Effect | The host names that will stop being served, and the services that will stop. |

### OPR-033 Confirmation of removal
**Tier:** Core
After printing the impact plan, `remove` shall ask for confirmation by the mechanism of [15-cli-and-output.md](15-cli-and-output.md) (CLI-014), with a question that names the project, the environment and the number of servers; `--yes` answers it. Without a confirmation, which includes any answer other than `y` or `yes` and a run without a terminal and without `--yes`, nothing is changed and the command ends with exit class 4.

### OPR-034 What removal keeps
**Tier:** Core
`remove` shall keep the objects below. For each kept object the plan and the final summary shall name the object and, where a command removes it, that command. Routes are removed by a change of the ingress configuration that leaves the routes of every other project and environment, and of every stateful service that stays, unchanged and serving; the ingress container is never stopped, removed or replaced. The one exception to both is the replacement of the ingress container that [06-ingress.md](06-ingress.md) (ING-018) requires after a change with unknown outcome, whether `remove` finds that state on a server or its own change ends in it; that replacement interrupts every project on the server (ING-044). When a removal in the project scope leaves a stateful service in place, the summary shall state that the project and environment are still present on that server.

| Kept | Removed by |
|---|---|
| Every volume that `starshift` manages, also of removed services, and every asset volume | `starshift volume remove` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-040) |
| Every external volume, also one that carries the labels of the project and environment | Nothing: no command deletes one |
| Every bind-mounted directory and its content | Nothing |
| Every stateful service that is not named, with its container, its record, its routes and their part of the ingress configuration, its networks, the release records and the other state of the project and environment | `starshift remove --stateful <name>` |
| The ingress container and the edge network, also when no project remains on the server | `starshift ingress remove`, named in the plan when no project or environment remains ([06-ingress.md](06-ingress.md), ING-046) |
| The volumes of the ingress | `starshift volume remove --ingress`, which is refused while the ingress container exists ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-043) |
| The audit log of the server | Nothing |
| The directory of the lock files of the project and environment, with its two empty lock files ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-006) | Nothing: no command deletes them |
| Everything of another project or environment | Nothing |
| Images in any registry | Nothing |

### OPR-035 Removal sequence and failure behaviour
**Tier:** Core
After the confirmation, `remove` shall take the lock on every targeted server; if one cannot be taken or a targeted server is unreachable, it changes nothing and ends with exit class 4, and the other servers can be removed from by naming them with `--servers`. Servers are processed one after another. On each, the routes in scope are withdrawn first; each container then gets the drain of a routed service ([06-ingress.md](06-ingress.md), ING-032), its stop signal and the stop timeout of its service ([08-services.md](08-services.md), SVC-026), and is removed; the records follow and, in the project scope, the networks, the images and the state, the state last. A container that `remove` has stopped shall not start again, also after a restart of the server. If a step fails on a server, `remove` stops, does not start the next server, reports per server what was removed and what remains, and ends with exit class 5, or 1 if nothing had been changed on any server; if a step fails after the removal is complete on every targeted server, it ends with exit class 6, and nothing is to be repeated; running the same command again observes what is left and completes the removal.

## 8. Pruning

### OPR-036 Prune command and what it deletes
**Tier:** Core
`starshift prune` shall delete, on the targeted servers, what the table lists, subject to OPR-031 and OPR-037. It shall create no container, change no route and never stop or remove a current container. It settles nothing of a service that is being replaced: it removes no container of that service and names the next action of OPR-004. It prints the list of objects per server (OPR-038) and asks for confirmation by the mechanism of [15-cli-and-output.md](15-cli-and-output.md) (CLI-014); after the confirmation it takes the lock on every targeted server, computes the list again and deletes only objects that were in the confirmed list. The number of releases kept for rollback is the configured value; no option of `prune` lowers it.

```
starshift prune [--servers <selection>] [--dry-run] [--yes] [--skip-hook <name>]
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--servers` | Selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers of the environment | Servers to prune. |
| `--dry-run` | None | Off | Prints what would be deleted and changes nothing (OPR-038). |
| `--yes` | None | Off | Answers the confirmation. |
| `--skip-hook` | Name of a hook point or of an entry | None | Skips entries of the `on-failure` and `finally` hook points, which `prune` runs ([13-hooks.md](13-hooks.md), HKS-004, HKS-019). |

| Deleted | Detail |
|---|---|
| Leftovers | Every leftover of a service that is not being replaced, also the containers of a service whose removal did not end. A leftover that runs gets its stop signal and stop timeout first. |
| Task containers | Every task container that has exited. |
| Release records | Every record beyond the retention limits of [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-008), and every record that cannot be read, which the list names as such. |
| Gates | The gate of a release whose last release record is deleted or gone ([13-hooks.md](13-hooks.md), HKS-015). One that cannot be read or holds an entry with an unknown outcome stays, and the list names `recover --hooks`. |
| Images | With each deleted release record, the images that only deleted records name ([03-build-and-images.md](03-build-and-images.md), IMG-044). An image that a container uses at that moment stays, and `starshift` does not delete it later: no list of pending removals exists. On a server without the containerd image store no image is deleted, and the output says so. |
| Kept log tails | Those beyond the limit of OPR-028. |

Rules for the list and for its deletion:

| Situation | `prune` |
|---|---|
| A deletable object that the confirmed list did not hold, found under the lock | Leaves it, also with `--yes`, and states in a warning how many there are. |
| An object of the confirmed list that is gone or no longer deletable | Leaves it out. |
| A list without an object on any targeted server | Ends with exit class 0 without a question, a lock or an audit entry, as `--dry-run` does. |
| The servers | One after another. A failed deletion does not keep the other objects or the other servers from being processed. A server that is lost receives no further request. |
| An object that could not be deleted | Keeps what depends on it: a container keeps the release record and the images of its release, and an image keeps the release records that name it. The same command finds them again. |
| An unreadable record of a service, or a release record of a later format that is older than the current release | Deletes nothing that the unreadable file could name: in the first case no readable release record and no image, in the second no image. |
| A container that the record or the pointer file of a service names as its current one | Leaves it, whatever labels it carries, and names the service. |
| An exited task container of a service that is being replaced, or on a server where a record of a service or the ingress does not show which containers are current | Leaves it. |
| A release record of a later format that is not older than the current release | Is refused with exit class 4. |
| A record of another project or environment that names an image, or that cannot be read | Keeps the image; in the second case every image. |
| An ingress whose state or pointer file does not show which container of a service is current | Deletes no container of the service and names `starshift recover`. |
| An object that it leaves for one of these reasons, or by a rule of OPR-037 that the user may not expect | Lists it with the reason and, where a command settles it, that command. Current containers, kept releases, volumes, networks and the ingress are not listed. |

| Outcome | Exit class |
|---|---|
| Everything listed was deleted, or there was nothing to delete | 0 |
| A deletion failed; the summary lists what was deleted and what was not | 1 |
| Invalid option or unknown server | 2 |
| Invalid configuration | 3 |
| Lock held, freeze, missing or declined confirmation, or unreachable targeted server | 4 |
| Everything listed was deleted, and a later step failed: the `end` entry of the audit log, the release of a lock, or writing the result | 6 |

### OPR-037 What prune protects
**Tier:** Core
`prune` shall never delete what the table lists.

| Protected | Detail |
|---|---|
| Current containers | In any state, also the kept container of a service stopped on purpose and the container of a stateful service. |
| A service that is being replaced | Every container of it. |
| Containers without a record | A labelled container whose service has no record (`record missing`, `unexpected_container`). |
| Task containers that run | Only exited ones are deleted. |
| Releases | The release records and images of the current release and of the releases kept for rollback, by default the 5 previous succeeded releases, and every `pending` record. |
| Images in use | An image that a container of any project uses. |
| Volumes | Every volume that `starshift` manages, asset volumes included, and every external volume; an anonymous volume is removed with a container that `prune` deletes. |
| Networks | All. |
| The ingress | Its container, image, configuration and volumes. The volumes are deleted only by `starshift volume remove --ingress` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-043). |
| The audit log | All of it. |
| Everything else | Anything of another project or environment, anything on the operator machine, the build cache included, and anything in a registry. |

### OPR-038 Preview and reclaimable space
**Tier:** Release 1
`starshift prune --dry-run` shall print, per server, every object that `prune` would delete, with its kind, name or digest, release and size, and the total of reclaimable space; it takes no lock, asks no question, changes nothing and ends with exit class 0. The space shall be presented as an upper bound, for example "up to 1.4 GiB", with the statement that images can share layers with images that remain; it is never presented as exact. The same list and figure are printed before the confirmation of a run without `--dry-run`. In the JSON form each server has the list `candidates` and the member `reclaimable_bytes_upper_bound`. After a run that deleted objects, the summary states the number of deleted objects per kind and per server, repeats the upper bound and claims no measured amount of freed space.

### OPR-039 No global prune and no low-level removal
**Tier:** Core
`starshift` shall never invoke a prune operation of the Docker Engine, for containers, images, networks, volumes, the build cache or the system as a whole; every deletion names one object by its identifier. `remove`, `prune`, `ingress remove` and `volume remove` are the only commands that delete deployed objects outside a deployment. No command deletes a single container, image, directory or record, cleans the build cache, or skips the lock, the plan, the confirmation or the rules of OPR-031; the one exception is `starshift run --remove <id>`, which removes the container of one finished task run ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-017). What these commands do not delete can be deleted by the user with standard Docker commands, by the names and labels of [00-overview.md](00-overview.md), section 4.
