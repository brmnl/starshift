# 08. Services

This document defines the service keys that no other document owns (process, environment, placement, readiness, replacement mode, stop, restart policy, dependencies, logging, resources, safety settings, assets) and the commands `service start`, `service stop` and `service restart`. Concepts, names and labels are in [00-overview.md](00-overview.md), the sequence of a replacement and the plan in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-013 to REL-016), routes in [06-ingress.md](06-ingress.md) (ING-020), stateful services and storage in [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md).

A routed service is a service with at least one entry under `routes`.

## 1. Services and their keys

### SVC-001 Services and their kinds
**Tier:** Core
`services` shall be a map from service name to service definition; each entry defines one long-running container on every server on which the service is placed. A service is an application service unless it sets `stateful: true`; there is no other kind and no primary service, and the keys of this document apply to both kinds unless a requirement states otherwise. Each service has its own container, placement and settings and is replaced independently of the others; a configuration whose services are all stateful is valid. In steady state one container of a service runs per server, and no key sets a number of replicas.

### SVC-002 Service names
**Tier:** Core
A service name shall have 1 to 32 characters, consist of lower-case letters, digits and hyphens, start with a letter and end with a letter or a digit; the name `all` is reserved. Any other name makes the configuration invalid (exit class 3). A changed name is a different service: the service under the new name is created, the service under the old name is treated as one that is no longer in the configuration ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-022), the plan shows both, and volumes of the old name are neither renamed, reused nor deleted.

### SVC-003 Keys of a service
**Tier:** Core
A service definition shall accept only the keys of this table; any other key makes the configuration invalid (exit class 3), and the message names the key and the service. Every setting that reaches the Docker Engine for a service container shall come from one of these keys and be validated: no key, option, environment variable or file passes options to Docker unchecked, for application services and stateful services alike. A definition may be empty: it runs the project image with the command of the image on the server of SVC-009, with no route, no published port and the defaults of this document.

| Key | Defined in |
|---|---|
| `enabled` | [01-configuration.md](01-configuration.md), CFG-028 |
| `image`, `build` | [03-build-and-images.md](03-build-and-images.md), IMG-005, IMG-006 |
| `command`, `entrypoint`, `working_dir` | SVC-004 |
| `environment` | SVC-005; secret references in [12-secrets.md](12-secrets.md), SCT-016 |
| `server_environment` | SVC-006 |
| `secrets` | [12-secrets.md](12-secrets.md), SCT-017 |
| `port` | SVC-008 |
| `servers` | SVC-009 |
| `hostname` | SVC-013 |
| `labels` | SVC-014 |
| `routes` | [06-ingress.md](06-ingress.md), ING-020; [07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-001 |
| `health` | SVC-015 to SVC-020 |
| `needs` | SVC-030 |
| `replacement` | SVC-023, SVC-024 |
| `stop_signal`, `stop_timeout` | SVC-026 |
| `drain_timeout` | [06-ingress.md](06-ingress.md), ING-032 |
| `init` | SVC-027 |
| `restart` | SVC-028 |
| `logging` | SVC-034, SVC-035 |
| `mem_limit`, `cpus` | SVC-036 |
| `no_new_privileges`, `pids_limit` | SVC-038 |
| `cap_drop`, `cap_add` | SVC-039 |
| `read_only`, `tmpfs` | SVC-040 |
| `user` | SVC-041 |
| `privileged`, `pid`, `exceptions` | SVC-042 |
| `assets` | SVC-045 |
| `stateful`, `pre_update`, `volumes`, `files` | [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-001, DAT-015, DAT-021, DAT-031 |
| `publish`, `network` | [11-networking.md](11-networking.md), NET-017, NET-023, NET-024 |

For these unknown keys the message names the key to use:

| Rejected key | The message names |
|---|---|
| `stop_grace_period` | `stop_timeout` |
| `healthcheck` | `health` |
| `depends_on` | `needs` |
| `mem_reservation`, `deploy` | `mem_limit` and `cpus` |
| `security_opt` | The keys of section 9 |

### SVC-004 Command, entry point and working directory
**Tier:** Core
A service shall run the command and entry point of its image unless the configuration replaces them. A list is passed as written, one argument per element. A string is split into arguments at white space, where single quotes, double quotes and the backslash keep white space inside one argument; no shell runs, and no variable, wildcard or operator is interpreted. A string that holds no argument, such as an empty one or one of white space only, and a string with a quote that is never closed make the configuration invalid (exit class 3); the message says to write the command as a list. Substitution of `${VAR}` ([01-configuration.md](01-configuration.md), CFG-017) happens on the operator machine before a string is split, and `config show` displays the split result.

| Key | Type | Default | Rules |
|---|---|---|---|
| `command` | list of strings, or string | The command of the image | Replaces the command of the image |
| `entrypoint` | list of strings, or string | The entry point of the image | Replaces the entry point of the image; an empty list removes it. When it is set, the command of the image is not used, and `command` supplies arguments |
| `working_dir` | string | The working directory of the image | Absolute path inside the container |

| Value | Result |
|---|---|
| A string with an unquoted `\|`, `&`, `;`, `<`, `>`, `$(` or backquote | Validation warning: no shell interprets the value |
| An empty string, an empty `command` list, a list element that is not a string, a `working_dir` that is not absolute | Invalid (exit class 3) |

### SVC-005 Environment variables
**Tier:** Core
`environment` shall be a map from variable name to value; each entry sets one environment variable in every container of the service. Values reach the container as data: nothing is expanded on the server, a `$` arrives unchanged, and no variable of the environment of the server is passed on. Precedence, lowest first: the image, the variables of SVC-007, `environment`, `server_environment` entries for groups, the `server_environment` entry for the server. Plain values are not secret: they are stored in the release record and readable by everyone who can inspect the container; their redaction by name in displays is defined in [01-configuration.md](01-configuration.md) (CFG-045).

| Item | Rule |
|---|---|
| Name | Matches `[A-Za-z_][A-Za-z0-9_]*`, otherwise invalid (exit class 3); a name that starts with `STARSHIFT_` is reserved (SVC-007) |
| Plain value | A string as [01-configuration.md](01-configuration.md) (CFG-007) defines for string fields. A plain scalar that looks like a number, such as `4` or `1.10`, is taken as written. An empty string sets the empty value |
| Secret value | A map with the key `secret` ([12-secrets.md](12-secrets.md), SCT-016) |
| Any other value | Invalid (exit class 3): a word that a string field rejects (`true`, `false`, `yes`, `no`, `on`, `off`, `y`, `n`, `null`, `~`), a null, a list, any other map. For a rejected word the message asks for the value to be quoted |

### SVC-006 Environment variables per server
**Tier:** Release 1
`server_environment` shall be a map whose keys are names of servers or groups of the inventory and whose values are maps of the form of `environment`; an entry applies to the containers of the service on that server, or on every server of that group. There is no further inheritance, and the order of entries never determines a value. The map as written is part of the manifest hash of the release; the values in effect on a server are part of the definition hash there, so a changed entry or group membership replaces the container only on servers whose effective values change ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-001 and REL-002, defines both hashes).

| Case | Result |
|---|---|
| A key that is neither a server nor a group of the inventory | Invalid (exit class 3) |
| An entry for a server and entries for groups that contain it | The server entry wins, variable by variable |
| Two group entries that apply to one server set one variable to different values | Invalid (exit class 3); the message names the variable, the server and both groups |
| An entry that applies to no server on which the service is placed | Validation warning |

### SVC-007 Release metadata variables
**Tier:** Core
`starshift` shall set these environment variables in every service container it creates. A configuration that sets a variable whose name starts with `STARSHIFT_`, in `environment` or `server_environment`, is invalid (exit class 3); a variable of that prefix set by the image is overridden.

| Variable | Value | Set for |
|---|---|---|
| `STARSHIFT_PROJECT` | Project name | All services |
| `STARSHIFT_ENVIRONMENT` | Environment name | All services |
| `STARSHIFT_SERVICE` | Service name | All services |
| `STARSHIFT_SERVER` | Name of the server in the inventory | All services |
| `STARSHIFT_IMAGE_DIGEST` | Digest of the image the container was created from | All services |
| `STARSHIFT_RELEASE` | Release identifier | Application services |
| `STARSHIFT_VERSION` | Version of the release | Application services |

### SVC-008 Port of a service
**Tier:** Core
`port` shall name the TCP port on which the service listens inside the container; routes and the HTTP probe use it. A routed service without `port` makes the configuration invalid (exit class 3): the port is never inferred from the image. The service must listen on an address that other containers can reach, not only on the loopback address of its container. `port` publishes nothing on the server ([11-networking.md](11-networking.md), NET-016).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `port` | integer | none | 1 to 65535; any other value is invalid (exit class 3) |

## 2. Placement

### SVC-009 Placement on servers
**Tier:** Core
`servers` of a service shall list the servers on which the service runs: each entry names a server or a group of the inventory ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-001, HST-003), a group stands for all its servers, and a server named more than once counts once. `starshift` never chooses a server by itself and never moves a service when a server fails or runs out of capacity. A service may be placed on servers on which no other service of the project runs.

| Case | Result |
|---|---|
| `servers` omitted, and the inventory of the selected environment has exactly one server | The service runs on that server |
| `servers` omitted, and the inventory has more than one server | Invalid (exit class 3); the message states that the service does not say where it runs |
| An entry that is neither a server nor a group | Invalid (exit class 3) |
| A stateful service | Exactly one server ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-002) |
| A server is removed from the placement | The container there is treated as that of a service no longer in the configuration ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-022) |

### SVC-010 A service without a server
**Tier:** Core
An enabled service whose placement resolves to no server in the selected environment (an empty `servers` list, a group without a server there, an inventory without servers) shall make the configuration invalid (exit class 3); the message names the service and the environment. A service that is disabled for the environment ([01-configuration.md](01-configuration.md), CFG-028) is not checked for placement, not deployed and not part of the order of services. Limiting one operation with `--servers` is no change of placement: a service without a container on the targeted servers is left out without an error.

### SVC-011 Several projects and environments on one server
**Tier:** Core
Any number of projects, and of environments of one project, shall share a server without affecting each other's containers, networks, volumes, routes, releases or locks. `starshift` shall act only on objects whose labels match the project and environment of the operation, never on a name alone. An object under a needed name without these labels, or with those of another project and environment (project `a-b` with environment `c` composes the same names as project `a` with environment `b-c`), is not used, changed or removed: the command ends in the preflight phase with exit class 4 and the finding `name.collision` ([14-operations.md](14-operations.md), OPR-023), which names the object and both pairs. A changed project or environment name is another namespace, whose objects keep running until they are removed under the old names ([14-operations.md](14-operations.md), OPR-030).
Why: the collision is refused, not resolved, so that names stay readable. The Docker Engine, the ingress, the kernel, memory, processors and disk space remain shared between projects ([16-security.md](16-security.md), SEC-004).

## 3. Names, host names and labels

### SVC-012 Length of names
**Tier:** Core
`starshift` shall impose no limit on the length of a container name and none on the combination of the project, environment and service names: each of the three has at most 32 characters ([01-configuration.md](01-configuration.md), CFG-014 and CFG-023; SVC-002), so the container name of an application service, as [00-overview.md](00-overview.md), section 4.1, composes it with the release identifier and the suffix, has at most 128 characters, and that of a stateful service at most 98. The limit of 63 characters applies to what is resolved as a name on a Docker network, never to a container name: the service name, by which other containers reach a service ([11-networking.md](11-networking.md), NET-011), the upstream alias, by which the ingress reaches a container with a route ([11-networking.md](11-networking.md), NET-012), and the host name (SVC-013). The limit on service names keeps all three within it.

### SVC-013 Container host names
**Tier:** Core
Every service container shall have the name of its service as its host name, unless `hostname` sets another. Containers of one service therefore have the same host name: on every server on which the service is placed, and on one server while two of them run, as in an overlapping replacement and in `service restart` with overlap. What tells containers apart is in the variables of SVC-007.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `hostname` | string | The service name | 1 to 63 characters: lower-case letters, digits and hyphens, starting and ending with a letter or a digit; otherwise invalid (exit class 3) |

### SVC-014 Labels
**Tier:** Core
Every service container shall carry the labels of [00-overview.md](00-overview.md), section 4.4, each set explicitly at creation: a label of the `dev.starshift.` namespace carried by the image is overridden. `labels` adds labels of the user. A changed label takes effect when the container is next replaced, for a stateful service by an update ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011).
Why: labels identify objects and are no permission; everyone who can use the Docker Engine can set any label.

| Key | Type | Default | Rules |
|---|---|---|---|
| `labels` | map of string to string | empty | A key has 1 to 255 characters. A key that starts with `dev.starshift.` is invalid (exit class 3) |

## 4. Readiness

A new container becomes current only after it has passed its readiness check, which `health` configures.

### SVC-015 Choice of the readiness check
**Tier:** Core
`starshift` shall choose the readiness check of a service by the first row of this table that applies, use the same check in deployments, rollbacks, `service start`, `service restart` and the update of a stateful service, and name the chosen check in the plan. No probe of TCP or UDP ports can be configured: a service without routes that needs one declares a `health.command` that performs it.

| Service | Readiness check |
|---|---|
| Routed | The HTTP probe (SVC-016), the connection check of [06-ingress.md](06-ingress.md) (ING-031) for every port that a route uses and, if `health.command` is declared, the command check (SVC-017). The health check of the image is not part of it; Docker still runs it, and `status` shows its result |
| Not routed, `health.command` declared | The command check (SVC-017) |
| Not routed, no `health.command`, the image declares a health check, `health.disable` is not `true` | The health check of the image (SVC-018) |
| Otherwise | The running-period check (SVC-019) |

| Key under `health` | Valid only for | Elsewhere |
|---|---|---|
| `path`, `port`, `method`, `headers`, `status`, `passes` | A routed service | Invalid (exit class 3) |
| `stable_period` | A service that is not routed and declares no `health.command` | Invalid (exit class 3) |

### SVC-016 HTTP probe for routed services
**Tier:** Core
For a routed service `starshift` shall determine readiness with unencrypted HTTP requests to `health.path` on `health.port` of the new container, sent from the ingress container over the ingress network of the project and environment ([06-ingress.md](06-ingress.md), ING-031). The `Host` header is the first host name of the first route unless `health.headers` sets it. A probe passes when a response arrives within `health.timeout` with a status in `health.status`; redirects are not followed, so a response that is a redirect passes or fails by its own status, and the body is ignored; a refused connection, a timeout or another status fails the probe and resets the count of passes. The service is ready when `health.passes` consecutive probes passed within the readiness timeout (SVC-020); until then no route points to the new container, and afterwards no probe is sent.

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `health.path` | string | `/` | Path with an optional query; starts with `/`; at most 1024 characters; no white space or control characters |
| `health.port` | integer | `port` of the service | 1 to 65535 |
| `health.method` | string | `GET` | `GET`, `HEAD` |
| `health.headers` | map of string to string | empty | Request headers without control characters; plain values only, a secret reference is invalid |
| `health.status` | integer, string, or list of these | `"200-399"` | A status code, a range `"<low>-<high>"`, or a list of both; codes from 100 to 599 |
| `health.passes` | integer | `1` | 1 to 10: consecutive passing probes required |
| `health.interval` | duration | `1s` | `100ms` to `60s`: from the end of one probe to the start of the next |
| `health.timeout` | duration | `5s` | `100ms` to `60s`: time allowed for one probe |

An invalid value makes the configuration invalid (exit class 3).

### SVC-017 Command check
**Tier:** Core
`health.command` shall be written into the container at creation as its Docker health check, so that Docker keeps running it after the operation and standard Docker commands show its result; the service is ready when Docker first reports the health status `healthy`. The command runs with the user, environment and file system of the container, and exit code 0 means healthy. For a routed service `health.interval` and `health.timeout` belong to the HTTP probe, and the command check runs with `30s` and `5s`.

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `health.command` | list of strings, or string | none | A list is run directly; a string by the shell of the image (`/bin/sh -c`), which the image must contain |
| `health.interval` | duration | `30s` | `1s` to `10m`: between checks after the start period |
| `health.timeout` | duration | `5s` | `1s` to `60s`: for one run of the command |
| `health.retries` | integer | `3` | 1 to 20: consecutive failures after which Docker reports `unhealthy` |
| `health.start_period` | duration | The readiness timeout of the service | `0s` to `1h`: failures in this period do not count |
| `health.start_interval` | duration | `1s` | `1s` to `60s`: between checks in the start period |

### SVC-018 The health check of the image
**Tier:** Core
Where SVC-015 selects the health check of the image, `starshift` shall leave its command unchanged and treat the service as ready when Docker first reports `healthy`. `health.interval`, `health.timeout`, `health.retries`, `health.start_period` and `health.start_interval` replace the value of the image when set. If the check of the image has no start period and `health.start_period` is not set or is `0s`, the container gets a start period equal to its readiness timeout, and a start interval of `1s` unless `health.start_interval` sets one.
Why: a check that first runs after its ordinary interval could not report `healthy` within the default readiness timeout.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `health.disable` | boolean | `false` | `true` turns the health check of the image off in the container; readiness follows the next row of SVC-015. Invalid together with `health.command` (exit class 3) |

### SVC-019 Running-period check
**Tier:** Core
A service without another readiness check shall be ready when, for `health.stable_period` after its start, its container was running, Docker did not restart it and its start time did not change. A container that exits in that period fails the check, also when its restart policy starts it again. The plan marks such a service as "no readiness check declared".

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `health.stable_period` | duration | `10s`, or half of the readiness timeout of the service where that is shorter, and never less than `1s` | `1s` to `10m`, and shorter than the readiness timeout of the service; otherwise invalid (exit class 3) |

### SVC-020 Readiness timeout and failure
**Tier:** Core
Every readiness check shall be bounded by the readiness timeout of the service, counted from the start of the new container. The check has failed when, before the service is ready, the container exits with any code, Docker restarts it, or the timeout expires; the health status `unhealthy` alone is reported and is no failure. On a failure `starshift` shall direct no traffic to the new container, leave the current container untouched (for a stop-first replacement see SVC-023), remove the new container after keeping its log tail, and end the operation as failed, with the outcome that [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-030) defines. The report names the service, the server and the condition that occurred, shows the items of [14-operations.md](14-operations.md) (OPR-028), among them the state of the container, the last results of the probe or health check and the kept log tail, its last 200 lines, and adds the hint of SVC-044 where it applies.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `health.readiness_timeout` | duration | `deploy.readiness_timeout`, which is `30s` unless set | `1s` to `1h` |

### SVC-021 Health states of a container
**Tier:** Core
`starshift` shall describe a service container by one of these states in progress output, in failure reports and, beside the state of the service, in `status` ([14-operations.md](14-operations.md), OPR-003). `unhealthy` and `exited` are different facts and are never reported as one.

| State | Meaning |
|---|---|
| `starting` | Running; its readiness check has not passed, and no failure condition of SVC-020 has occurred |
| `ready` | Running, and its readiness check has passed; outside a readiness check: Docker reports `healthy` |
| `running` | Running without a Docker health check; its readiness was checked only when it was started |
| `unhealthy` | Running, and its Docker health check reports `unhealthy`; shown with the output of the last check |
| `exited` | Not running; shown with the exit code and the time of exit |

### SVC-022 No action because of health
**Tier:** Core
`starshift` shall never stop, restart or replace a container because it is `unhealthy`, and it performs no check and takes no action between commands. A service that is `unhealthy` keeps running and keeps its routes until a person or a deployment changes it.

## 5. Replacement and stop

### SVC-023 Replacement mode
**Tier:** Core
`replacement` shall select how the container of an application service is replaced; [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-014 to REL-016) defines both sequences and their outcomes. The plan states for each service that is replaced stop-first that the replacement interrupts it, and why. `replacement` on a stateful service is invalid (exit class 3): a stateful service is always replaced stop-first, and only by an explicit update ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011).
Why: `starshift` cannot tell whether a program tolerates two running copies, such as two releases that take jobs from one queue.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `replacement` | string | `overlap` | `overlap`, `stop-first` |

| Value | What a user observes |
|---|---|
| `overlap` | The new container is ready before the old one is retired. A service without routes has two running containers from the readiness of the new one until the old one has stopped |
| `stop-first` | The old container is retired before the new one is started, so two containers of the service do not run on one server, within the limits of section 6.5 of [00-overview.md](00-overview.md). The service is interrupted there, its routes answer 503, and section 6.1 there does not apply. If the new container fails and the old container was of another release, a container of that release is created; the service has failed in either case, with exit class 1 where that container serves and 5 where no container becomes ready ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016) |

After a failed stop-first replacement the container of the previous release runs on whatever the new container has written. A service whose data an older version may be unable to read afterwards shall be declared `stateful: true`.

### SVC-024 Services that cannot be replaced with overlap
**Tier:** Core
`starshift` shall determine in the validate phase, from the configuration alone, which services cannot be replaced with overlap. Where a condition forces stop-first and `replacement` is not set, stop-first is used without an error; the plan and `config show` state the effective replacement and the condition, and the error for an explicit `overlap` names the service and the condition. For a stop-first application service that mounts a volume or bind mount for writing, the plan prints a notice with the two statements that close SVC-023. The plan warning for an image that declares a volume path which no volume covers is defined in [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-029).

| Condition | Effective replacement | `replacement: overlap` written explicitly |
|---|---|---|
| The service has a `publish` list ([11-networking.md](11-networking.md), NET-021) | `stop-first` | Invalid (exit class 3) |
| The service mounts a volume for writing that is not declared as shared between containers ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-026) | `stop-first` | Invalid (exit class 3) |
| The service is stateful | Stop-first, by explicit update only | The key is not allowed |
| None of these: no volume or only read-only volumes, routed or not | As configured; `overlap` by default | Valid |

### SVC-025 Containers that have run are not started again
**Tier:** Core
`starshift` shall start every container once and never start a container that has run. A container that `starshift` has stopped, whether it is being retired or is the kept container of a service stopped on purpose, shall not run again: not through its restart policy, whatever `restart` says, and not after a restart of the Docker daemon or a reboot of the server. A retired container is removed in the same operation, and a new container that failed is removed at once (SVC-020). The mechanism is in [design.md](../design/design.md), section 4.3.

### SVC-026 Stop signal and stop timeout
**Tier:** Core
`starshift` shall write the stop signal and the stop timeout into each container at creation, so that every stop behaves the same, whether `starshift`, a person using Docker or the shutdown of the server causes it: the process receives the stop signal and is ended forcibly if it has not exited when the stop timeout expires. For a routed service the drain comes first ([06-ingress.md](06-ingress.md), ING-032); a service without routes has no drain, so its old container receives the stop signal as soon as the new one is ready, and the operation waits for it. A `stop_timeout` above `5m` produces a validation warning that states the longest time a deployment may wait for the service per server.

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `stop_signal` | string | The stop signal that the image declares, otherwise `SIGTERM` | A signal name such as `SIGTERM`, `SIGINT` or `SIGQUIT`. `SIGKILL` and `SIGSTOP` are invalid (exit class 3) |
| `stop_timeout` | duration | `deploy.stop_timeout`, which is `30s` unless set | `1s` to `1h`, in whole seconds: the time the process gets to exit after the stop signal |

During the shutdown of a server, its service manager can cut this time short; `starshift` does not change that setting.

### SVC-027 Init process and the hint for an ignored stop signal
**Tier:** Core
`init: true` shall start the container with the init process of Docker as its first process, which forwards signals to the service process and collects ended child processes. When a container had not exited at the end of its stop timeout and was ended forcibly, `starshift` shall print a hint with the service name: the process did not react to the stop signal; the usual causes are a command started through a shell that does not forward signals and a process without a handler for the signal; the keys to look at are `init`, `stop_signal` and `stop_timeout`.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `init` | boolean | `false` | `true` runs the init process of Docker in the container |

## 6. Restart behaviour

### SVC-028 Restart policy
**Tier:** Core
Every service container shall be created with a Docker restart policy, so that Docker restarts it after a crash and starts it after a reboot without `starshift`, which does not watch containers. The default applies to application services and stateful services; tasks never restart ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-002). After a reboot Docker starts containers in no defined order and `needs` has no effect, so a service must tolerate that a service it needs starts later. A start after a reboot needs a Docker service that starts when the server boots, which `server check` reports as the item `docker.start_at_boot` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-044).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `restart` | string | `unless-stopped` | `"no"`, `always`, `unless-stopped`, `on-failure`, `on-failure:<n>` with `<n>` from 1 to 100. Any other value is invalid (exit class 3); for a boolean the message asks for the string `"no"` or another of these values |

### SVC-029 Behaviour of each restart policy
**Tier:** Core
The documentation and the output of `starshift` shall describe the restart policies as in this table. The plan shall show a notice for a service with `on-failure`, that it may not return after a reboot if its process exits with code 0 when it is stopped, and for a service with `no`, that it does not return after a crash or a reboot. The last column concerns a person who stops a container with Docker; a container that `starshift` stopped stays stopped under every policy (SVC-025).

| Policy | After the process exits | After a restart of the Docker daemon or a reboot | After a stop with Docker directly |
|---|---|---|---|
| `no` | Not restarted | Not started | Stays stopped |
| `on-failure`, `on-failure:<n>` | Restarted when the exit code is not 0, at most `<n>` times in a row; not after exit code 0 | Started when its last exit code was not 0 | Stays stopped until the daemon restarts; then as in the column before |
| `always` | Restarted | Started | Stays stopped until the daemon restarts or the server reboots; then started |
| `unless-stopped` | Restarted | Started | Stays stopped, also after a restart of the daemon and a reboot |

When the Docker daemon stops, it stops all containers unless the Docker configuration of the server keeps them running; `starshift` never changes that configuration.

## 7. Dependencies and order

### SVC-030 Declaring dependencies
**Tier:** Core
`needs` shall list the services that must be ready before a deployment or rollback starts or replaces the service; the service commands are the exception and only warn (SVC-050). It is a list of names without conditions or options: it orders replacements and adds checks, never causes another service to be started, stopped, restarted or updated, and has no effect when Docker starts containers after a reboot. Among stateful services it orders their creation and their requested updates in the prepare phase.

| Key | Type | Default | Rules |
|---|---|---|---|
| `needs` | list of service names | empty | Each entry names another service of the project that is enabled in the selected environment |

| Rejected in the validate phase (exit class 3) | The message |
|---|---|
| An entry that names no service of the project; a task is not a service | Lists the names of the services |
| An entry that names the service itself | Names the service |
| A cycle | Prints it as a path, for example `web -> worker -> web` |
| An entry that names a service that is disabled in the selected environment | Names both services |
| A stateful service that needs an application service | Names both services, and states that stateful services are created before application services |

### SVC-031 Order of services on a server
**Tier:** Core
On one server `starshift` shall replace application services one after another, each after all services it needs; services that the dependencies do not order follow the order of the configuration file. A service keeps its place in that order, and a service that it needs and that is declared after it is moved directly before it. A service is replaced only after every application service it needs on that server has passed its readiness check in the same operation; when a check fails, no service that needs the failed one, directly or through others, is replaced, and their containers keep running. The order is computed in the validate phase and shown in the plan. With `deploy.parallel_services: true` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-018) only services without a dependency path between them are replaced at the same time; a needed service outside the selection of an operation is not replaced but checked (SVC-033).

### SVC-032 Gate on the first container of a needed service
**Tier:** Release 1
Across servers `starshift` shall not start the new container of a service on any server before one new container of every application service it needs has passed its readiness check on some server in the same operation. Once that first container is ready, the dependent service proceeds while the needed one is still replaced elsewhere; if that container fails, the dependent services are started on no server, and the output states that they were held back and why. A container of the release that already runs on a server has passed its readiness check and counts as that first container: a run that continues a release ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-037) and finds the needed service at the release, so that it creates no new container of it, is not refused and starts the services that need it. The order of servers and batches that follows is defined in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-027). A combination of placement, dependencies, order of services on each server and batch size in which the gate cannot be met, because no order of servers satisfies it or services on different servers would wait for each other, is invalid (exit class 3); the message names the services and the servers.
Why: a broken release is found on one container before the services that depend on it are touched.

### SVC-033 Needed services that are not replaced
**Tier:** Release 1
A needed service that the operation does not replace (a stateful service, an application service outside the operation, a service stopped on purpose) shall be checked by a deployment and a rollback, and never started, restarted or updated because of the check; `service start` and `service restart` make no such check and are not refused (SVC-050). It passes when its container runs in the state `ready`, or `running` without a Docker health check (SVC-021); `starshift` waits for this at most for the readiness timeout of the needed service, and a service on a server that cannot be reached counts as not ready. A refusal in the preflight phase names the needed service, the server, its state, the services that need it and, where it applies, `service start`.

| Needed service | Checked | When the check fails |
|---|---|---|
| Unchanged: the operation neither creates nor updates it | In the preflight phase | Refused with exit class 4 before anything changes; this includes a service that is stopped on purpose, has no container or is not ready |
| Created by the operation, or a stateful service whose update was asked for with `--update-stateful` | When the creation or update has run; its own readiness check is the check | The failure of that creation or update ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-007, DAT-010) |
| Both rows above | Again, immediately before the first service that needs it is started | The services that need it are not replaced, and the operation fails: exit class 1 when nothing that is being served has changed, otherwise by the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) |
| A stateful service whose update was interrupted or has failed, which the operation leaves as it is ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-018) | In the preflight phase | No refusal: the services that need it are held back with the result `not_started` and reported, and the other services proceed ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-017, REL-029) |

## 8. Logging

### SVC-034 Bounded local logs by default
**Tier:** Core
`starshift` shall create every service container with an explicit logging configuration, so that the size of its log is bounded whatever the Docker configuration of the server says: with the defaults at most 100 MiB before compression. The configuration belongs to the container; a change takes effect when the container is next replaced, and `starshift` never changes the Docker configuration of the server.

| Setting | Default |
|---|---|
| Logging driver | `local` |
| `max-size` | `20m` (20 MiB per file) |
| `max-file` | `5` |
| `compress` | `true` |

### SVC-035 Logging overrides
**Tier:** Release 1
`logging` shall let a service select another supported driver or other limits. The keys under `logging.options` are the option names of the Docker logging driver, with hyphens. A driver outside the table, an option not listed for the driver or an invalid value makes the configuration invalid (exit class 3); for an unknown driver the message lists the supported ones and states that drivers which send logs to other systems are not offered. `logs` ([14-operations.md](14-operations.md), OPR-016, OPR-020) reads the log through Docker with `local`, `json-file` and `journald`; with `engine-default` this depends on the driver of the server, and a driver whose log cannot be read is reported as a limitation. A kept log tail is taken with `local` and `json-file`; with another driver it can be missing, and the report says so ([14-operations.md](14-operations.md), OPR-028).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `logging.driver` | string | `local` | `local`, `json-file`, `journald`, `engine-default` |
| `logging.options` | map of string to string or integer | By driver | By driver |

| Driver | Options | Rules |
|---|---|---|
| `local` | `max-size`, `max-file`, `compress` | An option that is not set keeps the default of SVC-034 |
| `json-file` | `max-size`, `max-file`, `compress` | `max-size` is required; `max-file` defaults to `5` |
| `journald` | `tag` | Retention is that of the journal of the server |
| `engine-default` | none | `starshift` sets no logging configuration, the default of the Docker Engine of the server applies, and the plan states that `starshift` does not bound the log size of this service |

`max-size` is a positive integer followed by `k`, `m` or `g`, in multiples of 1024 bytes, at least `1m`, passed to Docker as written. `max-file` is an integer from 1 to 100.

## 9. Resources and safety settings

### SVC-036 Resource limits
**Tier:** Core
A service may limit the memory and the processor time of its container; `starshift` imposes no limit of its own, and the plan and `config show` state `unlimited` for a limit that is not set. Where `starshift` reports the state of a container that the kernel ended because it exceeded `mem_limit`, it shall report "ended for lack of memory" with the limit. In the preflight phase a `cpus` value above the number of processors of a targeted server is refused with exit class 4, and the message names the server and its number of processors. An invalid value makes the configuration invalid (exit class 3); a changed limit takes effect when the container is next replaced.

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `mem_limit` | size | no limit | A size ([01-configuration.md](01-configuration.md), CFG-008) of at least `6MiB`: the container cannot use more memory. On a server with swap space, Docker lets it use swap of the same amount |
| `cpus` | decimal number | no limit | Greater than 0, at most two decimal places; `1.5` allows the time of one and a half processors |

### SVC-037 Capacity check before an overlapping replacement
**Tier:** Release 1
In the preflight phase, before any container is created, `starshift` shall check on every targeted server whether there is room for the two containers of each application service that is replaced with overlap, and for the images. Services replaced one after another are checked each by itself, services replaced at the same time by their sum; a stop-first service is not checked. The checks are estimates: `--skip-capacity-check` of `deploy` and `rollback` turns the refusals of this requirement into warnings.

| Check | Compared | When it fails |
|---|---|---|
| Memory, service with `mem_limit` | The limit with the memory that the server reports as available | Refused with exit class 4; the message names the server, the service, the amount needed and available, and the remedies: free memory, lower the limit, or declare `replacement: stop-first` |
| Memory, service without `mem_limit` | The memory that the running container of the service uses with the memory available | Warning that names the service and both amounts; the operation continues |
| Disk space | The free space of the file system that holds the data of Docker with the size of the image content the server does not yet have, plus `1 GiB` | Refused with exit class 4, before an image is pulled; the message names the server, the space needed and the space free |

| Option | Value | Default | Effect |
|---|---|---|---|
| `--skip-capacity-check` | none | off | The refusals above are printed as warnings and the operation proceeds |

### SVC-038 Safety settings and their defaults
**Tier:** Core
`starshift` shall create every service container with the safety settings of this table, each changeable per service by the key shown. Stateful services use the same keys; only their default for capabilities differs, because the entry points of common database images start as root, hand their data files to another user and then change user.

| Setting | Default | How to change it |
|---|---|---|
| No new privileges: processes cannot gain privileges through set-user-ID programs or file capabilities, so `su` and `sudo` do not work | on | `no_new_privileges: false` |
| Process limit: the largest number of processes and threads in the container | 4,096 | `pids_limit` |
| Capabilities | Application service: all dropped. Stateful service: the default set of Docker | `cap_drop`, `cap_add` (SVC-039) |
| Read-only root file system | off | `read_only: true` (SVC-040) |
| User | The user of the image | `user` (SVC-041) |
| Privileged mode, the process namespace of the server, a mount of the Docker socket | blocked | A named exception (SVC-042) |
| System call filter and mandatory access control: the default seccomp profile of Docker and the default AppArmor or SELinux profile of the server | on | Cannot be changed, except by privileged mode |

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `no_new_privileges` | boolean | `true` | `true`, `false` |
| `pids_limit` | integer, or the string `unlimited` | `4096` | 1 to 4194304, or `unlimited` |

### SVC-039 Capabilities
**Tier:** Core
`cap_drop` and `cap_add` shall control the Linux capabilities of a service container; names are written in upper case without the prefix `CAP_`. `cap_drop: []` gives the default set of Docker, and `cap_drop: [ALL]` with `cap_add: [CHOWN, SETUID, SETGID]` gives exactly those three. Any other name makes the configuration invalid (exit class 3); the message lists the permitted set and states that further capabilities are available only through privileged mode with its exception.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `cap_drop` | list of strings | `[ALL]` for an application service, `[]` for a stateful service | `ALL`, or names of the default set of Docker |
| `cap_add` | list of strings | `[]` | Names of the permitted set |

| Set | Names |
|---|---|
| Default set of Docker | `AUDIT_WRITE`, `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `FSETID`, `KILL`, `MKNOD`, `NET_BIND_SERVICE`, `NET_RAW`, `SETFCAP`, `SETGID`, `SETPCAP`, `SETUID`, `SYS_CHROOT` |
| Permitted set for `cap_add` | The default set, `SYS_NICE` and `IPC_LOCK` |

An image that starts as root and then changes user, or hands files to another user, usually needs `CHOWN`, `SETUID` and `SETGID`, sometimes `DAC_OVERRIDE` and `FOWNER`. A process that does not run as root needs no capability to listen on a port below 1024 inside a container.

### SVC-040 Read-only root file system and temporary file systems
**Tier:** Release 1
With `read_only: true` the container of a service shall be able to write only to its volumes and its `tmpfs` paths, which are kept in memory; `tmpfs` may be used without `read_only`. Secrets and provisioned files reach such a container as [12-secrets.md](12-secrets.md) (SCT-020) and [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-037) define. A `tmpfs` path that is `/`, is not absolute, or equals or lies inside the target of a volume, of a provisioned file or of `assets` makes the configuration invalid (exit class 3).

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `read_only` | boolean | `false` | `true` mounts the root file system of the container read-only |
| `tmpfs` | list | empty | Each entry is an absolute path, or a map with `path` and an optional `size` ([01-configuration.md](01-configuration.md), CFG-008). The path is a file system in memory, whose content is lost when the container stops and counts towards `mem_limit`. Without `size` the default of the kernel applies, half of the memory of the server |

### SVC-041 User of the container process
**Tier:** Core
A service shall run as the user that its image declares unless `user` replaces it; `starshift` never chooses a user by itself. In the preflight phase `starshift` shall read the user of each image and show the notice "runs as root" in the plan for a service that runs as root because the image declares no user, or root, and `user` is not set. For an application service with all capabilities dropped the notice adds that an image which starts as root and changes user needs the capabilities named in SVC-039; the notice does not stop the operation.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `user` | string, or integer | The user of the image | `<user>` or `<user>:<group>`, each part a numeric identifier or a name that exists in the image. White space, more than one colon or an empty part is invalid (exit class 3) |

### SVC-042 Blocked settings and named exceptions
**Tier:** Release 1
Privileged mode, the process namespace of the server and mounts of the Docker socket shall be blocked: a service can use one only if it both sets it and declares the matching exception in its `exceptions` list. Each exception applies to one service; there is none at the level of the project. A setting for which no key exists cannot be used ([18-deferred-and-excluded.md](18-deferred-and-excluded.md), section 1).
Why: a container with one of these settings can take control of the server; the safety settings of SVC-038 protect the server only for services without exceptions.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `exceptions` | list of strings | empty | `privileged`, `host_pid`, `docker_socket` |
| `privileged` | boolean | `false` | `true`, `false` |
| `pid` | string | none | `host` |

| Blocked setting | How the service sets it | Exception |
|---|---|---|
| Privileged mode | `privileged: true` | `privileged` |
| Process namespace of the server | `pid: host` | `host_pid` |
| Mount of the Docker socket | A mount of the socket of the Docker Engine ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-021) | `docker_socket` |

| Case | Result |
|---|---|
| A blocked setting without its exception | Invalid (exit class 3); the message names the service, the setting, the exception that would permit it, and what the setting gives the container |
| An unknown name in `exceptions` | Invalid (exit class 3); the message lists the three names |
| An exception that permits nothing the service sets | Validation warning |

### SVC-043 Visibility of safety settings
**Tier:** Core
`config show` and the plan shall contain, per service, a section "Safety exceptions" that lists every declared exception and every setting of SVC-038 that is weaker than its default: `no_new_privileges: false`, a `pids_limit` above 4,096 or `unlimited`, a `cap_drop` other than `[ALL]` on an application service, and every entry of `cap_add`. A service without such entries is shown as "default safety settings". When a deployment would add an exception or weaken a setting compared with the current release of a server, the plan marks the line as a change. The release record, and for a stateful service its record, holds these settings as part of the definition.

### SVC-044 Failure hint for safety settings
**Tier:** Core
When a new container exits during its readiness check, the report of SVC-020 shall name the safety settings in force for the container that are stricter than the defaults of Docker, and how to change each. When, in addition, all capabilities are dropped and the kept log tail contains `Operation not permitted` or `Permission denied`, the report shall state that an image which starts as root and changes user, or hands files to another user, needs capabilities, and shall show `cap_add: [CHOWN, SETUID, SETGID]` and, for the default set of Docker, `cap_drop: []`. The hint is advice: `starshift` shall not change a safety setting by itself and shall not try again with weaker settings.

## 10. Assets

Pages of one release refer to static files whose names contain a fingerprint of their content, and around a deployment a browser may ask one release for a file of another. Assets keep the files of recent releases available to every container of the service.

### SVC-045 Configuration of assets
**Tier:** Release 1
`assets` of an application service shall name the directory in the image whose files are kept across releases. In the preflight phase, when the image is on a server, `starshift` shall check that the path exists in the image and is a directory; otherwise the operation is refused with exit class 4 before anything changes, and the message names the service and the path. Files in the directory are expected to have names that change with their content.

| Key | Type | Default | Allowed values and meaning |
|---|---|---|---|
| `assets` | string, or map | none | A string is the short form of `assets.path` |
| `assets.path` | string | required | Absolute path of a directory in the image of the service; not `/`; no `.` or `..` segments |
| `assets.keep_releases` | integer | `2`, or `deploy.keep_releases` where that is lower | 0 up to `deploy.keep_releases`: the number of previous releases whose files are kept besides those of the release of the current container |

| Rejected in the validate phase (exit class 3) |
|---|
| `assets` on a stateful service |
| A path that is not absolute, is `/`, or has a `.` or `..` segment |
| A path that equals, contains or lies inside the target of a volume, a provisioned file or a `tmpfs` path of the service |
| A `keep_releases` outside its range |

### SVC-046 The asset volume and how files reach it
**Tier:** Release 1
For each service with `assets`, each server on which it is placed shall hold one asset volume ([00-overview.md](00-overview.md), section 4.1), which only `starshift` writes. Assets are kept per release: each retained release (SVC-048) has a directory of its own in the volume, named by its release identifier, and every container of the service mounts the directory of its own release read-only at `assets.path`. In the prepare phase of every deployment and rollback the directories are filled as in the table, on every targeted server on which the service is placed, and completely before the first container of the release is started on any server. No existing file shall ever be overwritten, replaced or changed: a relative path that a directory holds is skipped whatever its content, and a file appears under its name only when it is complete.

| Order | What is added |
|---|---|
| 1 | The directory of the release being deployed is created where missing and receives the regular files and directories of the asset directory of its image, with relative paths and permission bits. Symbolic links and special files are not copied and are listed in a warning |
| 2 | That directory receives, for every relative path it does not hold, the files of the retained releases as they stand before the operation, from the newest to the oldest |
| 3 | The directory of each retained release receives every file of the release being deployed whose relative path it does not hold |

A container therefore sees at `assets.path` all files of its own release, unchanged, and the files of the other retained releases under paths that its own release does not use. Further rules:

| Case | Result |
|---|---|
| Two releases hold one relative path with different content | Each directory keeps the content of its own release. A notice names the file and states that its name does not change with its content; the outcome is not changed |
| The image has no shell and no file utilities | No difference: the copy runs no program of the image |
| A program must write into its asset directory | It cannot use `assets` |
| Servers | Each has its own volume, filled from the variant of the image for its platform; nothing is shared between servers |
| `assets` is added to a running service | The running container has no volume; files of earlier releases are available from the following deployment |
| `assets` is removed from a service | New containers no longer mount the volume, which is kept; only `volume remove` deletes it ([14-operations.md](14-operations.md), OPR-034; [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-040) |

### SVC-047 Asset file list in the release record
**Tier:** Release 1
For each service with `assets`, the release record on each server shall hold the asset file list of the release: the relative path, the size in bytes and the SHA-256 digest of every regular file of the asset directory of the image. The list is computed when the files are copied, from the variant of the image for the platform of the server, so servers of one platform hold the same list and servers of different platforms may differ. It describes the files of the release itself, not the files its directory received from other releases, and is the only basis of SVC-048.

### SVC-048 Retention of assets
**Tier:** Release 1
After a successful deployment or rollback, in the finalise phase, `starshift` shall delete from the asset volume on each targeted server every directory of a release that is not retained and, in the directories of the retained releases, every file that matches no entry, by relative path and digest, of the asset file list of a retained release; temporary files and empty directories go as well. The retained releases of a service on a server are the release of its current container, or of its record while it has none, and, among the releases whose records the server keeps, the `assets.keep_releases` whose containers of the service were current most recently before it. A release counts once; a release whose container never became current is not retained, and its directory stays until the next successful deployment unless the release is deployed again and becomes current. A directory that a container of the service on that server mounts shall never be deleted, and files are only added before the finalise phase and only deleted in it.
Why: a service that several releases left unchanged still serves from the directory of the release that created its container.

### SVC-049 Failures of asset handling
**Tier:** Release 1
Failures shall be handled as in this table, and `starshift` shall never delete asset files on incomplete information. An interrupted preparation is completed by running the command again: a file that is present under its name is complete and is skipped.

| Failure | Behaviour | Outcome |
|---|---|---|
| The asset path is missing in the image or is no directory | Refused in the preflight phase | Exit class 4 |
| The asset volume exists without matching labels | Refused in the preflight phase (SVC-011) | Exit class 4 |
| Copying fails on a server, for example because the disk is full | No container of the release is started on any server. Files already added stay: they are complete and replaced nothing, and they are deleted by SVC-048 or completed when the release is deployed again | The deployment fails: exit class 1 when nothing else was changed, otherwise by the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) |
| The connection to a server is lost while files are copied | The outcome of that server is `unknown` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-032) | Exit class 5 |
| A new container fails its readiness check after the preparation | SVC-020; the directory of the failed release and the files added to other directories stay until SVC-048 deletes them | As SVC-020 |
| Deleting fails in the finalise phase | The release stays `succeeded`; a warning names the server and the service; the next successful deployment applies the rule again | Not changed |
| The asset file list of a retained release cannot be read | No file is deleted on that server; a warning names the server and the list | Not changed |

## 11. Service commands

### SVC-050 Common rules of the service commands
**Tier:** Release 1
`service stop`, `service start` and `service restart` shall act on one named service, of either kind, without building and without applying the configuration: a container is created only from the definition recorded on the server, which for an application service is that of the release recorded for it there, the last one that changed it, and for a stateful service the authorised definition of its record. Only secret values are resolved anew ([12-secrets.md](12-secrets.md), SCT-026); neither the source nor local files of the project are needed. Each command takes the lock on every targeted server and is written to the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-008, STA-025), processes the servers one after another in inventory order, stops at the first server on which it fails, and prints per server one line with the server, the service, the release and the result. It never starts, stops or restarts another service. If a service that the named service needs is not ready, the command prints a warning that names it and proceeds: the checks of SVC-033 do not apply to these commands. An interrupted command is run again and continues from what it observes ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-021). The exit class follows the table and, over several servers, the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029).

```text
starshift service stop <service> [--servers <selection>] [--skip-hook <name>] [--yes]
starshift service start <service> [--servers <selection>] [--skip-hook <name>] [--yes]
starshift service restart <service> [--servers <selection>] [--skip-hook <name>] [--yes]
```

| Argument or option | Value | Default | Effect |
|---|---|---|---|
| `<service>` | Name of one service of the configuration | required | The service to act on |
| `--servers` | A selection ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | Every server on which the service is placed | Limits the command to the selected servers |
| `--skip-hook` | Name of a hook point or of an entry | none | Skips entries of `on-failure` and `finally`, the hook points these commands run ([13-hooks.md](13-hooks.md), HKS-004, HKS-019) |
| `--yes` | None | Off | Answers the confirmation that `confirm: true` of the environment demands ([15-cli-and-output.md](15-cli-and-output.md), CLI-014). Without that setting these commands ask for none. The impact names, per server, the service that stops or is interrupted, and what is kept |

| Rule | Meaning |
|---|---|
| Check before the first change | The service is observed on every targeted server before the first one is changed: one server that refuses the command refuses it on all of them, and the message names the server |
| Never deployed | A service without a record on the server, and one whose record states its removal |
| Needed service that is not ready | The command looks once, and does not wait, at the targeted servers on which the needed service is placed. It connects to no other server for it |
| Command that an error suggests | It repeats `--servers`, `--environment` and `--config` with the values that the command line gave, quoted where a shell needs it, so that a copied command acts on nothing that the command line did not name. What was not given is not added. Another command that an error of these commands suggests repeats `--environment` and `--config` |
| Result | One line per server. The JSON document is of the kind `operation` ([15-cli-and-output.md](15-cli-and-output.md), CLI-024), and the entry of the service states the release recorded for it on the server |

| Outcome | Exit class |
|---|---|
| Every targeted server reached the intended state, including servers that were already in it | 0 |
| The command failed on the first server, and what is being served there is what was served before | 1 |
| `<service>` is no service of the configuration, or `--servers` selects no server on which the service is placed; the message lists the valid names ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) | 2 |
| The configuration is invalid | 3 |
| The lock is held or frozen ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009); the service is disabled for the environment ([01-configuration.md](01-configuration.md), CFG-028); the service was never deployed to a targeted server (the message names `deploy`); a record that the command needs is missing or unreadable ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005); a secret of the record cannot be resolved ([12-secrets.md](12-secrets.md), SCT-026); the ingress of a routed service does not run (`ing.not_running`, [06-ingress.md](06-ingress.md), ING-001); a targeted server could not be reached before anything changed | 4 |
| Some servers reached the intended state and another did not; `service restart` took down the serving container of a stop-first or stateful service and no container serves in its place, where for an application service the message names `service start`, `rollback` and `recover`; `service stop` could not change the routes, or could not stop the container after they answered 503 (SVC-052) | 5 |
| The change is complete on every targeted server, and a later step failed, such as the `end` entry of the audit log. The error says what was done and what is left | 6 |

### SVC-051 Services stopped on purpose
**Tier:** Release 1
A service stopped with `service stop` shall stay stopped on purpose on the servers concerned until `service start` or its removal: nothing else starts it, neither a deployment, a rollback or `recover` nor a restart of the Docker daemon or a reboot of the server. Its kept container is never started; it is removed, and its log with it, by `service start`, by a deployment, rollback or `service update` that changes the definition of the service, and by the removal of the service.

| While a service is stopped on purpose | Behaviour |
|---|---|
| `status` | Shows the state `stopped`, with the time and the operation of the stop, and not `down`; a kept container that runs is the problem `running while stopped` ([14-operations.md](14-operations.md), OPR-003, OPR-004) |
| Its routes | Answer 503 ([06-ingress.md](06-ingress.md), ING-024) |
| A deployment or rollback | Creates no container for it and makes no readiness check. The plan shows the action `record`, the result is `stopped`, and the outcome of the operation is not changed by it ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-013). The kept container stays when the definition is unchanged; otherwise it is removed, and `service start` creates the container of the new release |
| A deployment, rollback, `recover` or `service stop` that finds its container running, after an interrupted stop or a start with Docker directly | Completes the stop as SVC-052 defines, for a stateful service as well ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-008) |
| The update of a stateful service | Changes its record and removes the kept container; nothing is created or started ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-011) |
| A deployment or rollback that replaces a service which needs it | Refused in the preflight phase (SVC-033); a service command for such a service only warns (SVC-050) |
| `service restart` | Refused (SVC-054) |

### SVC-052 `service stop`
**Tier:** Release 1
`service stop <service>` shall, on each targeted server, record the service as stopped on purpose before anything else changes, then make the routes of a routed service answer 503 and drain the container ([06-ingress.md](06-ingress.md), ING-024, ING-032), and then stop the container by its stop signal and stop timeout (SVC-026), ending it forcibly if it still runs. The container is kept, so that its log stays readable with `logs` ([14-operations.md](14-operations.md), OPR-016) until one of the events of SVC-051 removes it; the command removes no image, volume or release record. Success is reported for a server only when the stopped state is reached there.

| Case | Result |
|---|---|
| The service is already recorded as stopped on that server | The command compares what it observes with the stopped state (routes answer 503, container not running) and performs what is missing. The line for the server says `unchanged` only when everything already held |
| A request is still in progress when the routes answer 503 | It has the `drain_timeout` of the service to end ([06-ingress.md](06-ingress.md), ING-032). The value is that of the configuration, because no record holds it |
| The routes answer 503 and the container cannot be stopped | The command ends with exit class 5, and the message names the container. The service stays recorded as stopped on purpose, and `service stop` run again completes the stop |
| The routes cannot be changed | The container keeps running and serving, and the command ends with exit class 5. The service stays recorded as stopped on purpose, `status` shows `running while stopped`, `service stop` run again completes the stop, and `service start` returns the service to running |

### SVC-053 `service start`
**Tier:** Release 1
`service start <service>` shall bring the service to the running state on each targeted server with a new container of its recorded definition (SVC-050), never by starting a container that exists. For a service stopped on purpose it always creates a new container, also when the kept container is found running; the new container passes its readiness check before the routes of a routed service point to it, and the service is then no longer stopped on purpose. With overlap the kept container is removed after the new one is current; a stop-first or stateful service has its kept container removed before the new one is created.

| Found on the server | Result |
|---|---|
| The service is not stopped on purpose, and its container runs with the recorded definition | Left as it is; `unchanged` |
| The service is not stopped on purpose, and its container does not run or does not exist | A new container is created, as for a stopped service |
| A stateful service whose update was interrupted or has failed | A container is created from the authorised definition of its record ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-018) |
| The new container fails (SVC-020), and the service was stopped on purpose | The new container is removed and its log tail kept and shown. The service stays `stopped` and its routes keep answering 503; with overlap the kept container is still there, for a stop-first or stateful service it is gone. Exit class 1 |
| The new container fails, and the service was not stopped on purpose | The new container is removed and its log tail kept and shown. Nothing was serving before and nothing serves after: exit class 1 ([15-cli-and-output.md](15-cli-and-output.md), CLI-029). With overlap the former container is untouched; a stop-first or stateful service has no container, the record and volumes of a stateful service are as they were, and the routes answer 503 |

### SVC-054 `service restart`
**Tier:** Release 1
`service restart <service>` shall replace the container of the service on each targeted server by a new container of the same recorded definition (SVC-050), in the replacement mode of the service and whether or not the container runs. A service with overlap is not interrupted; a stop-first or stateful service is interrupted on each server while it is processed, and the volumes of a stateful service stay ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-006). The former container is removed and its log is lost; changed secret values are in effect in the new container ([12-secrets.md](12-secrets.md), SCT-025). A restart does not apply changes of the configuration, which reach an application service through a deployment and a stateful service through `service update`.

| Case | Result |
|---|---|
| The service is stopped on purpose on a targeted server | Refused with exit class 4; the message names `service start` |
| A stateful service whose image declares a volume path that no declared volume or bind mount covers | Refused with exit class 4, naming the path ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-030); `service start` is refused in the same way |
| The new container fails (SVC-020), service with overlap | It is removed and its log tail kept and shown; the former container keeps serving untouched; the remaining servers are not processed. Exit class 1, or 5 after an earlier server was changed (SVC-050) |
| The new container fails, stop-first or stateful service | It is removed and its log tail kept and shown; the service has no container on that server, and its routes answer 503; the remaining servers are not processed. Exit class 5 when the former container was serving, and 1 when it did not run |
