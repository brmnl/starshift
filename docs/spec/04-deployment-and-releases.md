# 04. Deployment and releases

This document defines releases and their records as a user reads them, the keys under `deploy`, the commands `deploy`, `rollback` and `releases`, the plan, the rollout in batches, the replacement modes as observed, and what a failure leaves. Phases, hook points, outcomes and exit classes are named in [00-overview.md](00-overview.md). Locks, interrupted runs and `recover` are in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md). The mechanism is in [design.md](../design/design.md).

| Term | Meaning |
|---|---|
| Targeted server | A server of the selected environment on which the command acts: all servers, or those named with `--servers`. |
| Selected service | An application service that the command may change: all application services, or those named with `--services`. |
| New container, former container | The container that the running operation created for a service, and the current container that it replaces. |

## 1. Releases and release records

### REL-001 Content and identity of a release
**Tier:** Core
A release shall consist of a version, the image digest of every application service, the rendered definition of every application service without secret values, and the route definitions of the project and environment. Its manifest hash, written `sha256:` and 64 lower-case hexadecimal characters, shall be the SHA-256 digest of a canonical serialisation of the parts in the table, so that it is the same on every server. The release identifier ([00-overview.md](00-overview.md), section 4.3) shall be created once and kept on every server, by a continuation and by a rollback. If a new identifier equals one that exists on a targeted server, `starshift` shall wait one second and create it again. The canonical serialisation of the manifest is one JSON object, encoded by the rules that REL-002 states for scheme 1, with the members `project`, `environment`, `version`, `routes`, `services` and `pre_switch`. Each element of `services` is an object with the members `name`, `image_digest`, `definition`, which is the rendered definition of the service as the configuration states it for every server, and `server_environment`, which is the map of that key as the configuration writes it; a value of the configuration that is no part of a rendered definition is written as a string, an object or a list.
Why: the manifest hash identifies the release; whether a container matches it is determined per server (REL-002).

| Part of the manifest hash | Not part of it |
|---|---|
| Project name, environment name, version | The servers, the inventory and the placement of services |
| Route definitions | Stateful services |
| For every application service, in name order: its name, its image digest and its rendered definition as the configuration states it (content as in REL-002), with the whole map `server_environment` unresolved | Secret values |
| The entries of the hook point `pre-switch`, in the order of their list, each as the configuration states it, so that the list of a release is fixed ([13-hooks.md](13-hooks.md), HKS-015) | The entries of every other hook point |

### REL-002 Definition hash and matching
**Tier:** Core
Every application service of a release shall have a definition hash on each server on which it is placed. `starshift` computes it from the effective definition on that server, with the values of `server_environment` for that server resolved, and never from the output of Docker inspection; it is the value of the label `dev.starshift.config-hash`. It is written `<n>:<hex>`: `<n>` is the version of the hashing scheme, starting at `1`, and `<hex>` a SHA-256 digest in 64 lower-case hexadecimal characters. A container matches a release when its definition hash and its image digest are those of the release for that service on that server. Hashes of different scheme versions shall not be compared as they are. A hash of an earlier scheme version is computed again, from the recorded definition, with the current scheme, so that a new version of `starshift` alone never makes a container count as changed. A hash of a later scheme version than `starshift` knows is reported as "rendered by another version of `starshift`", and a deployment treats that service as changed. The digest is taken over the canonical serialisation of the definition, which the second table states for scheme 1; once a release record holds a hash of a scheme, that scheme never changes, and another form is a new scheme version. The hash needs no look at the image: it covers the settings of the readiness check as the configuration states them, not the check that follows from the image ([08-services.md](08-services.md), SVC-015). The documentation and the tests shall contain test vectors for both hashes: a definition in canonical serialisation with its manifest hash, its definition hash for each of two servers that receive different values from `server_environment`, and both hashes after a server has changed its group.

| Included in the definition hash | Excluded |
|---|---|
| The image digest | Secret values |
| `command`, `entrypoint` and `working_dir` | The release identifier and the version |
| Names and values of environment variables that are not secrets, as in effect on the server | The operation identifier |
| The names of the secrets that the service references and how each is delivered | The release metadata variables ([08-services.md](08-services.md), SVC-007) |
| Volumes, provisioned files (by content digest) and networks, among them the ingress network, which a service has while it has a route ([11-networking.md](11-networking.md), NET-004) | Route definitions otherwise: they belong to the ingress configuration |
| Published ports, the settings of the readiness check, the restart policy, stop settings, `init`, resource limits, safety settings with the named exceptions (`exceptions`, [08-services.md](08-services.md), SVC-042), log settings and user labels | The name of the server, and values composed from it or from the release identifier, such as the container name |
| The host name: the service name, or the value of `hostname` ([08-services.md](08-services.md), SVC-013) | `replacement`, `needs` and `port`: they state how a service is replaced, ordered and reached, and no setting of its container |

| Canonical serialisation, scheme 1 | Rule |
|---|---|
| Form | The JSON form of the rendered definition, in UTF-8, without white space outside strings |
| Objects | The members stand in the ascending order of the bytes of their names |
| Strings | In double quotes. `"` and `\` have a `\` before them, a character below U+0020 is written `\u00` and two lower-case hexadecimal digits, and every other character is written as it is |
| Numbers | Integers only, in decimal digits, with a minus sign before a negative one |
| Durations | Strings in the form of the configuration, such as `"1m30s"` |
| Lists | A list whose order decides nothing is sorted: environment variables by name, networks with the default network first and then by name, mounts by target, and capabilities, exceptions and network aliases by their bytes, each entry once. A list or map without content is written empty; `null` stands only where the image decides, as for a command that the configuration does not set |
| Other values | `true`, `false` and `null` |
| Hash | `1:` and the SHA-256 digest of this text in 64 lower-case hexadecimal characters |

### REL-003 New release or continuation
**Tier:** Core
In the preflight phase, under the lock, `deploy` shall read the newest release record of every targeted server, whatever its status. If one or more of these records carry the manifest hash of the run, the run shall continue the release that they name, under its existing identifier; if they name several releases, the one whose identifier is greatest in lexical order. Otherwise it shall create a new release. The table states the exceptions. A new release has no completed `pre-switch` entries, so they run ([13-hooks.md](13-hooks.md), HKS-015).
Why: a closed record never changes, so a release that succeeded on a server is not recorded there a second time with other content.

| Case | Result |
|---|---|
| `--recreate` is given | A new release. Exception: the newest record of a targeted server is a `pending` or `failed` record of the same manifest, of a release that was created with `--recreate`. That release is continued, whether `--recreate` is given again or not (REL-020) |
| A targeted server holds a `succeeded` record of the release to continue, and the run would record another image, definition hash or route for a service there, for example after a run limited with `--services` or after a server changed its group. Only the record of the current release of a server is compared: a `succeeded` record of the release that lies below a newer `succeeded` record is not read, the release is recorded there again, and every command takes the newest record of a release (REL-006, REL-038) | A new release |

### REL-004 Content of a release record
**Tier:** Core
Every deployment and rollback shall leave on each server that it changes one release record, which describes that operation for one release on that server and holds the content of the table. A record shall suffice to create every container of the release again without the configuration file, apart from secret values. For a service outside the scope of the operation it shall describe the container that keeps running. A record shall never contain a secret value or a digest of one, a registry credential, output of a container or of a hook, or a container identifier. The times of a record shall be times of the clock of its server, whatever the clock of the operator machine shows: `starshift` reads the clock of each targeted server before its first change there, and an operation that cannot read it ends with exit class 4 and the code `server.clock_unreadable`, having changed nothing. File layout and format: [design.md](../design/design.md), sections 3.1 and 3.3.

| Content | Values |
|---|---|
| Release identifier, manifest hash, version | REL-001 |
| Sequence number | REL-005 |
| Kind | `deploy` or `rollback` |
| Status, with the reason of a `failed` record | REL-006 |
| Previous release | The current release of the server when the record was created, or none |
| Scope | `all`, or the list of selected services |
| For each application service placed on the server | Image by digest and platform; definition hash; rendered definition, which names each secret and how it is delivered; provisioned files; asset file list ([08-services.md](08-services.md), SVC-047); routes; replacement mode; result: `done`, `failed`, `not_started` or `stopped` |
| For each stateful service placed on the server | What the operation did with it, and the result. For information only: the authorised definition is the record of the stateful service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-004) |
| Operation identifier, operator, version of `starshift` | As declared by the operator machine |
| Times of creation and of closing | Clock of the server, UTC, RFC 3339, in whole seconds |
| Error, in a `failed` record | Phase, service where applicable, exit class and error code of the failure ([15-cli-and-output.md](15-cli-and-output.md), CLI-031), and its message: one redacted sentence of at most 512 bytes |

### REL-005 Life of a release record
**Tier:** Core
A record shall be written with the status `pending` before the first change on its server and closed once, as `succeeded` or `failed`. A closed record shall never change; it is deleted only by retention (REL-008), by `prune` and by `remove` ([14-operations.md](14-operations.md), OPR-036 and OPR-030), and it stays valid after every container of its release has been removed. Each record gets the next sequence number of its project and environment on that server, from 1, never reused; the order of releases on a server is the order of these numbers, never that of identifiers or times. A run that finds a `pending` record of its own release as the newest record of the server continues under that record and its sequence number; every other `pending` record that a run finds is closed as `failed` with the reason `superseded`, with the results of its services as the interrupted run left them, which can be none. Records exist per server only, and no pointer to a current release is stored.

### REL-006 Status of a record and derived states
**Tier:** Core
A record shall have one of the three statuses of the first table. Every other state shall be derived when a command runs, as the second table states, and never stored: no image tag, label or container name is the source of one, and that an image was built or published is not recorded on servers. A record that cannot be read is not counted and is reported with its file name; retention never deletes it (REL-008), and `prune` deletes it ([14-operations.md](14-operations.md), OPR-036). While the current release of a targeted server is `unknown`, `rollback` without a release identifier shall end with exit class 4 and name the record; `deploy` is not refused, and its `succeeded` record makes the current release known again.

| Status | Meaning |
|---|---|
| `pending` | A run for this release is open on this server, or was interrupted |
| `succeeded` | Every selected service on this server was brought to the release. A service with the result `stopped` counts as brought to it |
| `failed` | The run closed without that. The reason is `error`; `not_started` when the run ended before it handled a service of the server; `superseded` when a later run found the record `pending` and did not continue under it (REL-005); `aborted` when `recover --abort` closed it |

| Derived state | Derivation |
|---|---|
| Current release of a server | The release of the newest `succeeded` record. `unknown` when a newer record cannot be read: an older release is never taken in its place |
| Previous release of a server | The release of the newest `succeeded` record below the current one that names another release. `unknown` when the current release is |
| State of an environment | `uniform`: every server that was read has the same current release. `mixed`: they differ, which includes that some servers have a current release and others have none. `none`: no server has one. `unknown`: a server cannot be read, or its current release is `unknown`. Only current releases are compared, never the releases that created containers (REL-007) |

### REL-007 Release of a container
**Tier:** Core
The label `dev.starshift.release` and the variables `STARSHIFT_RELEASE` and `STARSHIFT_VERSION` of a container ([08-services.md](08-services.md), SVC-007) shall name the release that created it, for the whole life of the container; `starshift` shall never rename or relabel a container. The release of the current container of a service can therefore differ from the current release of its server: it is older for a service that later releases left unchanged or did not select, and newer for a service that a run made current before it failed. No command shall expect the current container of a service to carry the current release of the server; `status` shows the release of each current container beside the current release of the server ([14-operations.md](14-operations.md), OPR-003).

### REL-008 Retention of release records
**Tier:** Core
In the finalise phase of a deployment or rollback, on each server whose record was closed as `succeeded`, `starshift` shall delete release records so that those of the table remain. A release counts once, however often it was deployed. Retention shall never delete a record that cannot be read, and its failure does not undo the deployment (REL-031). Images and asset files that no kept record names are removed as [03-build-and-images.md](03-build-and-images.md) (IMG-044) and [08-services.md](08-services.md) (SVC-048) state.

| Kept |
|---|
| The newest `succeeded` record of the current release |
| The newest `succeeded` record of each of the `deploy.keep_releases` releases that were current most recently before it |
| For each of these releases whose newest `succeeded` record is limited to services: also its newest `succeeded` record with the scope `all`, the source of a rollback (REL-038) |
| The 5 newest `failed` records, for diagnosis |
| Every `pending` record |
| Every record, whatever its status, of a release that the label `dev.starshift.release` of a container on the server names, or that the record of a service on the server names |

## 2. Keys under `deploy`

### REL-009 Timeouts and number of kept releases
**Tier:** Core
The top-level key `deploy` shall accept the keys of the table. The three timeouts are project-wide defaults; a value on a service takes precedence: `health.readiness_timeout` and `stop_timeout` ([08-services.md](08-services.md), SVC-020 and SVC-026) and `drain_timeout` ([06-ingress.md](06-ingress.md), ING-032). An unknown key under `deploy`, a value of the wrong type or a value outside the allowed range shall make the configuration invalid: validation names the key and the allowed values, and the command ends with exit class 3.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `readiness_timeout` | duration | `30s` | `1s` to `1h` | Longest wait for a new container to become ready |
| `drain_timeout` | duration | `30s` | `0s` to `1h` | Longest wait, after the traffic switch, for requests in progress on the former container. `0s` stops it without waiting |
| `stop_timeout` | duration | `30s` | `1s` to `1h`, in whole seconds | Time between the stop signal and a forced kill. It is set on the container at its creation, so that a manual stop and a shutdown of the server behave in the same way |
| `keep_releases` | integer | `5` | 1 to 100 | Number of previous succeeded releases kept per server for rollback |

### REL-010 Batch size, pause and parallel services
**Tier:** Release 1
The key `deploy` shall also accept the keys of the table; invalid values are handled as in REL-009.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `batch_size` | integer, or string with a percentage | `100%` | An integer of 1 or more, or `1%` to `100%` | Number of servers rolled out at the same time. A percentage is taken of the servers in the rollout, rounded down, and is at least 1. An integer above the number of servers in the rollout means one batch |
| `batch_pause` | duration | `0s` | `0s` to `24h` | Pause between two batches; none after the last |
| `parallel_services` | boolean | `false` | `true`, `false` | Replace the services of one server at the same time instead of one after another (REL-018) |

## 3. The `deploy` command

### REL-011 `deploy` and its options
**Tier:** Core
`starshift deploy [<options>]` shall deploy one version of the project to the targeted servers of the selected environment. It takes no positional argument and accepts the options of the first table, which is complete apart from the other global options of [15-cli-and-output.md](15-cli-and-output.md) (CLI-006). The conditions of the second table are usage errors: the command ends with exit class 2 and contacts no server. A version given to `--version` that cannot be resolved to an image digest for every selected service ([03-build-and-images.md](03-build-and-images.md), IMG-028) shall end the command with exit class 4 before a lock is taken.

| Option | Value | Default | Effect |
|---|---|---|---|
| `--version` | A version | The version is built | Deploy an existing version: the build, check and publish phases are skipped ([03-build-and-images.md](03-build-and-images.md), IMG-027) |
| `--servers` | A selection of servers ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | All servers | REL-025 |
| `--services` | A selection of application services ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) | All application services | REL-026 |
| `--recreate` | none | off | Create a new release and replace every selected service, also where nothing changed (REL-020) |
| `--dry-run` | none | off | Print what would change and change nothing (REL-043) |
| `--offline` | none | off | Only with `--dry-run`: contact no server (REL-042) |
| `--yes` | none | off | Give the confirmation of the plan (REL-013). It does not answer the question about a stateful service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-010) |
| `--lock-wait` | A duration | No waiting | Retry a held lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-010) |
| `--skip-hook` | A hook point or the name of an entry; may be repeated | none | Skip those hook entries ([13-hooks.md](13-hooks.md), HKS-019) |
| `--skip-capacity-check` | none | off | Turn the refusals of the capacity check into warnings ([08-services.md](08-services.md), SVC-037) |
| `--update-stateful` | The name of a stateful service; may be repeated | none | Update that stateful service in this deployment ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-010) |
| `--allow-major-version` | none | off | Permit a detected major-version change of a stateful service ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-020) |
| `--allow-ipv6-route-hazard` | none | off | Lower the finding about the IPv6 default route from blocking to warning ([11-networking.md](11-networking.md), NET-036) |
| `--working-tree` | none | off | Build from the directory on disk ([03-build-and-images.md](03-build-and-images.md), IMG-012) |
| `--allow-dirty` | none | off | Allow a working-tree build with uncommitted changes ([03-build-and-images.md](03-build-and-images.md), IMG-012) |
| `--no-cache` | none | off | Build without cached layers ([03-build-and-images.md](03-build-and-images.md), IMG-020) |
| `--pull` | none | off | Check for newer base images ([03-build-and-images.md](03-build-and-images.md), IMG-020) |

| Usage error |
|---|
| A name given to `--servers` or `--services` that does not exist in the selected environment |
| A stateful service given to `--services` |
| `--offline` without `--dry-run` |
| `--working-tree`, `--allow-dirty`, `--no-cache` or `--pull` together with `--version` |

### REL-012 Phases of a deployment
**Tier:** Core
`deploy` shall run the phases of [00-overview.md](00-overview.md), section 5, in their order, start no phase before the one before it has succeeded, and name each phase in its progress output. The secrets that the rollout needs shall be resolved once, in the preflight phase, so that a secret that cannot be resolved is found before a service is touched ([12-secrets.md](12-secrets.md), SCT-013). A server on which the plan holds no change (REL-019) takes no part in the prepare and rollout phases and gets no record. Two questions can precede the lock phase, both asked without a lock: the confirmation of the plan, after the validate phase (REL-013), and the question about the update of a stateful service, after the check phase, when the digest of the new image is known ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-010).

### REL-013 The plan and its confirmation
**Tier:** Core
In the preflight phase, under the lock, `deploy` shall compute the plan from the configuration and from what it observes on each targeted server at that moment, never from a plan computed earlier, and shall print it before the `pre-deploy` hooks run. The plan states one action of the first table for every application service placed on a targeted server, and everything else that the operation will do there, as the second table lists. A plan with a `remove` action needs confirmation ([15-cli-and-output.md](15-cli-and-output.md), CLI-014): without `--yes`, `starshift` reads the targeted servers after the validate phase, without a lock, because only what the servers hold shows whether the plan needs a confirmation, prints the plan and asks; a missing or declined confirmation ends the command with exit class 4 before a lock is taken. With `--yes` the servers are read under the lock only. If the plan computed under the lock holds a `remove` action that was not confirmed, the command shall end with exit class 4 with nothing changed. A deployment has no plan while a targeted server could not be observed: it ends with exit class 4 and the code `plan.not_observed`, names the server and the cause, and changes nothing; what a dry run shows then is stated in REL-043.

| Action | Condition |
|---|---|
| `create` | The service has no current container on the server |
| `replace` | The current container does not match the release (REL-002), or it does not run while the service is wanted running, or the service is to be recreated (REL-020) |
| `routes` | The current container runs and matches the release and only the routes of the service differ: no container is replaced (REL-021) |
| `record` | The service is stopped on purpose: no container is created and no readiness check is made, and the kept container is removed only when the definition of the service changed. The result is `stopped`. A run that finds the kept container running completes the stop ([08-services.md](08-services.md), SVC-051). A service that is stopped on purpose is never shown as `unchanged`, also where it has reached the stopped state and the run changes nothing for it (REL-019): the reason of the action says which applies |
| `unchanged` | The current container runs and matches the release, and the routes of the service are those of the release |
| `remove` | The service has a container on the server and is no longer declared, or no longer placed there (REL-022) |
| `not_selected` | `--services` was given and does not name the service |
| `held` | The service is selected and is held back, because a service that it needs is left as it is and is not ready (REL-017, REL-023): its container is not touched, the plan names the service because of which it is held, and its result is `not_started` |
| `unknown` | The plan cannot state what will change, because the server was not read: every service of an offline plan (REL-042) and of a server that a dry run could not observe (REL-043) |

| The plan also states | Detail |
|---|---|
| Stateful services | Those that are created, created again from their record or updated because it was asked for; those whose configuration differs from their record and is not applied; those left as they are after an interrupted update (REL-023). A creation with new, empty volumes is marked |
| Routes | The changes to the routes of the project and environment, from the routes of the release and the routes that the server holds ([06-ingress.md](06-ingress.md), ING-023) |
| Records | Each server on which only the record of the release is written (REL-019) |
| Order | The order of the servers and the batches (REL-027), and of the services on each server ([08-services.md](08-services.md), SVC-031) |
| Accounts | The effective account on each server ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-005) |
| Hook entries | The entries of the hook points that run ([13-hooks.md](13-hooks.md), HKS-004), with the effective secrets of each, by name and never by value (HKS-008). For each `pre-switch` entry its recorded state for the release, `completed`, `failed`, `unknown` or `not_run`, over all targeted servers, and whether it runs (HKS-015) |
| Interruptions | Each service that is replaced stop-first, and why; the notice for one that mounts a volume for writing ([08-services.md](08-services.md), SVC-024); each service without a route that runs twice during its replacement (REL-015) |
| Safety | The exceptions to the default safety settings ([08-services.md](08-services.md), SVC-043) |
| Warnings | An application service whose image declares a volume path that no volume covers ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-029). A run that targets a subset of the servers of the release: its `pre-switch` entries may run a second time ([13-hooks.md](13-hooks.md), HKS-015) |

### REL-014 Overlapping replacement of a service with a route
**Tier:** Core
An application service with a route that is replaced with overlap shall be observed in the steps of the table. Until the traffic switch has succeeded, the former container shall stay untouched and receive all requests. Both containers run from step 1 to step 4, and the server needs the capacity for both ([08-services.md](08-services.md), SVC-037). The guarantee and its limits are in [00-overview.md](00-overview.md), sections 6.1 and 6.2; the sequence of requests is in [design.md](../design/design.md), section 5.1.

| Step | Observed |
|---|---|
| 1 | The new container is created from the release, with its secrets, provisioned files and asset folder in place before it starts, and is started |
| 2 | It passes its readiness check within the readiness timeout ([08-services.md](08-services.md), SVC-020) |
| 3 | The traffic switch makes it the target of the routes of the service ([06-ingress.md](06-ingress.md), ING-030); it is now the current container |
| 4 | Requests in progress on the former container may finish, up to the drain timeout. The former container is then stopped with its stop timeout and removed |

### REL-015 Overlapping replacement of a service without a route
**Tier:** Core
An application service without a route shall be replaced with overlap unless it is replaced stop-first: steps 1, 2 and 4 of REL-014 without a traffic switch and without a drain, and the new container becomes current when it is ready. Two containers of the service run from the start of the new one until the former one has stopped; the plan and the documentation shall say so and shall name `replacement: stop-first` for a service that must never run twice. If the new container does not become ready, the former container shall not be stopped. The sequence of requests is in [design.md](../design/design.md), section 5.2.

### REL-016 Stop-first replacement
**Tier:** Core
A service that is replaced stop-first ([08-services.md](08-services.md), SVC-023 and SVC-024) shall be observed in the steps of the table: two containers of the service never run at the same time, the service is interrupted from step 2 to step 5, and the plan shall say so. If the new container does not become ready and the former container was of another release, `starshift` shall create a container in the same way from the definition that the newest release record of the server holds for the service: this is the definition and the image of the former container, also where an earlier release than that of the record had created it, and the new container carries the release of that record (REL-007). The service has failed in either case, with exit class 1 where that container serves. Where that definition names a secret that the configuration no longer gives to the service on that server ([12-secrets.md](12-secrets.md), SCT-026), the plan shall state before the confirmation, for each such service and server, that a failed replacement does not start the former definition again, naming the secret; the deployment goes ahead, and when the new container fails no container of that definition is created and the message states why. If no container becomes ready, or a removal is not confirmed, the service stays being replaced, without a container, and the message names `service start`, `rollback` and `recover`: exit class 5 when the former container was serving and nothing serves the service afterwards, and exit class 1 when nothing was serving before ([15-cli-and-output.md](15-cli-and-output.md), CLI-029; [08-services.md](08-services.md), SVC-050). The sequence of requests is in [design.md](../design/design.md), section 5.3.

| Step | Observed |
|---|---|
| 1 | The service is refused, with nothing changed, while a container other than its current one mounts one of its volumes or bind mount sources for writing ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-028) |
| 2 | Point of no return: the service is being replaced. With a route, its routes answer 503 and requests in progress may finish, up to the drain timeout |
| 3 | The former container is stopped with its stop timeout and removed |
| 4 | The new container is created and started as in REL-014, step 1, and passes its readiness check |
| 5 | It becomes the current container; with a route, the routes forward to it |

### REL-017 Services of one server, one after another
**Tier:** Core
By default the selected services of one server shall be replaced one after another, in the order of [08-services.md](08-services.md) (SVC-031): the replacement of a service is complete before that of the next begins. When the replacement of a service fails, no further service shall be handled on that server; the later services keep their containers and get the result `not_started`. A service that is held back because a service it needs is not ready ([08-services.md](08-services.md), SVC-033) gets the result `not_started` as well, and the services that do not need it proceed; the server is then `failed` or `partial` (REL-034). The servers of one batch are processed at the same time and independently of each other.

### REL-018 Parallel replacement of the services of one server
**Tier:** Release 1
With `deploy.parallel_services: true`, the selected services of one server shall be replaced at the same time, each by its own replacement (REL-014 to REL-016); a service still starts only after the services it needs ([08-services.md](08-services.md), SVC-031). When one replacement fails, those in progress on that server run to their end and no further one is started there.

### REL-019 Unchanged services and servers
**Tier:** Core
A service with the action `unchanged` shall not be touched: its container is not stopped, restarted or replaced. A server shall be `unchanged` only when all conditions of the table hold; it gets no record. When every targeted server is `unchanged`, `deploy` shall print that nothing needed to change and end with exit class 0; of the hook points only `post-deploy` and `finally` run, with the outcome `unchanged` ([13-hooks.md](13-hooks.md), HKS-004). A server on which no service has to be replaced and no route of the release has to change, but whose current release is not the release of the run, or on which a stop is unfinished or a leftover exists, is not `unchanged`: `starshift` shall complete the stop ([08-services.md](08-services.md), SVC-051), remove leftovers, verify every selected service as the second table states, close the record as `succeeded` and report the server as `succeeded`; a failed verification is handled as REL-030.

| Condition for an `unchanged` server |
|---|
| Every selected service is `unchanged`, or is stopped on purpose with an unchanged definition and has reached the stopped state, and nothing is to be removed. The stopped state is reached when the routes of the service answer 503 and its kept container, where one exists, does not run ([08-services.md](08-services.md), SVC-052) |
| The routes are unchanged |
| No stateful service is to be created or, because it was asked for, updated |
| The release of the run is the current release of the server |
| No leftover exists on the server |

| Selected service | Verified before the record is closed |
|---|---|
| Wanted running | Its current container matches the release and is ready, and its routes point to that container |
| Stopped on purpose | Its kept container, where one exists, matches the release and does not run, and its routes answer 503. No container is required and no readiness check is made; the result is `stopped` |

### REL-020 Deploying the same version again
**Tier:** Core
Deploying a version that is already deployed shall be allowed; no separate command exists for it. Without `--recreate` the run brings every targeted server to the release and leaves matching services alone. With `--recreate` it creates a new release of the same version and replaces every selected service by its usual replacement: this is how changed secret values reach containers, because they do not change the definition hash ([12-secrets.md](12-secrets.md), SCT-025). A release created with `--recreate` keeps that intent: when it is continued (REL-003), a selected service is `unchanged` on a server only if its current container was created for that release, so that servers that were done are not replaced a second time.

### REL-021 Deploying a change of the configuration
**Tier:** Core
A change of the configuration without a change of the source shall be deployed with `deploy --version <version>`, without a build; it creates a new release, because the manifest hash differs. A changed definition replaces the service on the servers on which the change is in effect and leaves other services alone. A change that concerns routes only is applied to the ingress in the rollout phase, at the place of the traffic switch, without replacing a container; a change that gives a service its first route or takes its last one replaces the service (REL-002). A release without routes withdraws the routes that the server still holds and frees their host names ([06-ingress.md](06-ingress.md), ING-023).

### REL-022 Services that are no longer declared
**Tier:** Release 1
An application service with the action `remove` shall be removed from a server after every other selected service there is complete: its routes are withdrawn, requests in progress drain up to the drain timeout, and its container is stopped with its stop timeout and removed. The removal needs confirmation (REL-013). A deployment shall delete no managed and no external volume; an anonymous volume is removed with its container ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-039 and DAT-029). A stateful service that is no longer declared shall never be removed by a deployment: the result names it and the command that removes it, `starshift remove <service>` ([14-operations.md](14-operations.md), OPR-030). An application service that is disabled for the environment ([01-configuration.md](01-configuration.md), CFG-028) and that a record of the server still names is not removed by a deployment or a rollback either: its container is left as it is, and the plan warns and names `starshift remove --services <service>`.

### REL-023 Stateful services in a deployment
**Tier:** Core
A deployment shall treat a stateful service as [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) (DAT-007 to DAT-010) states and as the table summarises; what it creates or updates, it creates or updates in the prepare phase, before any application service is touched. A stateful service that cannot be created or does not become ready ends the deployment before any application service is touched. A service that is left as it is does not fail the deployment. Plan and result shall list every stateful service that was created, updated, not applied or left as it is.

| Found on the server | The deployment |
|---|---|
| A container, in whatever state | Leaves it as it is. A difference between configuration and record is listed as changed and not applied, with `service update <service>`; an update happens only when it was asked for (`--update-stateful`, or the answer to the question) |
| No container and no record | Creates the service from the configuration |
| No container, and a record without an open update | Creates the container again from the record, never from the configuration |
| An interrupted or failed update | Leaves the service as it is, reports its state and names `service update <service>` and `service update <service> --previous`. Services that need it are held back (REL-017); the others proceed |

### REL-024 First deployment on a server
**Tier:** Core
`deploy` shall be the command for the first deployment on a server as for every later one: on a server that passes the server checks and holds nothing of the project and environment, it creates everything that the release needs there, and every service has the action `create`. `deploy` shall not install Docker Engine and shall not create the state directory: where one is missing, it ends in the preflight phase with exit class 4 and names `server setup` ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-045). After a failed first deployment no release is current on the server, and running the deployment again is safe.

### REL-025 Limiting a deployment to servers
**Tier:** Core
With `--servers`, the phases from lock to finalise shall act on the named servers only: other servers are neither contacted nor changed and need not be reachable. One exception: before a stateful service is created for the first time, every server of the inventory is read, and one that cannot be reached refuses the creation with exit class 4 ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-044). Without `--servers`, every server of the environment is targeted and must be reachable: an unreachable server ends the run in the lock phase with exit class 4, and the message names the server and `--servers`. The result of a limited run shall state that servers outside the selection were not changed, and its plan shall warn that `pre-switch` entries that completed in a run on other servers only may run again ([13-hooks.md](13-hooks.md), HKS-015; the server of an entry with `in: release` under a selection is stated in HKS-010).

### REL-026 Limiting a deployment to services
**Tier:** Release 1
With `--services`, only the named application services shall be created or replaced. Every other service keeps its container and its routes and has the action `not_selected`, and services that are no longer declared are not removed (REL-022). A service that `--services` does not name and that no record of a server describes has no container there that a record could describe: it is left out of the run on that server, and the plan warns. The record of such a run has the scope of the selected services (REL-004), and `releases` marks the release as limited to services on the servers concerned.

## 4. Batches of servers

### REL-027 Rollout in batches
**Tier:** Release 1
In the rollout phase the targeted servers on which the plan holds a change shall be processed in batches; `unchanged` servers belong to no batch. The order of the servers and the batches follows the first table; it shall be computed in the validate phase and shown in every form of the plan. A combination of placement, dependencies and batch size that no order satisfies, because a group of servers that need each other is larger than a batch or because services on servers of one batch would wait for each other, is a configuration error: exit class 3, naming the services, the servers and the batch size ([08-services.md](08-services.md), SVC-032). The batch size of this check is that of a rollout of all targeted servers (REL-010), so that the result does not depend on which servers have a change. Each batch runs the steps of the second table; the lock is held on all targeted servers from the lock phase to the finalise phase, not per batch.

| Rule of the order | Detail |
|---|---|
| Dependencies first | For every service that another service needs, one server that runs it comes no later than the first server that runs a service needing it: in an earlier batch or in the same one. One such server is enough, as for the gate of [08-services.md](08-services.md) (SVC-032); further servers that run the needed service can follow later, so that two services which both run on every server are rolled out one server at a time |
| Inventory order breaks ties | Where the dependencies leave the order of two servers open, the one that comes first in the inventory comes first |
| Batches | Consecutive servers in this order form a batch of `deploy.batch_size` (REL-010) |
| Groups | Servers that each run a service which the other needs are placed in one batch. A group is never split: a batch is closed early when the next group does not fit, and a batch is never smaller than the largest group in the rollout. Where only some of the targeted servers have a change, a batch size given as a percentage can come out smaller than a group of the rollout: the batches then hold as many servers as that group, and this is no error |

| Step | For each batch |
|---|---|
| 1 | The `pre-batch` hooks run with the servers of the batch ([13-hooks.md](13-hooks.md), HKS-017) |
| 2 | All servers of the batch are rolled out at the same time |
| 3 | When every server of the batch has been processed, the `post-batch` hooks run, also when a server failed, and receive the outcome of every server of the batch |
| 4 | If a further batch follows, `starshift` waits for `deploy.batch_pause` |

### REL-028 A failure stops the rollout after its batch
**Tier:** Release 1
When a server of a batch fails, or a `pre-batch` or `post-batch` entry fails, `starshift` shall let the other servers of that batch run to their end, run the `post-batch` hooks of the batch if its `pre-batch` hooks succeeded, and start no later batch. The records of the servers of later batches are closed as `failed` with the reason `not_started`, and their services are not touched. Servers that succeeded stay on the new release: no option continues with later batches after a failure, and only `rollback` returns servers to the previous release. The effect and the exit class of a failing batch entry are stated in [13-hooks.md](13-hooks.md) (HKS-012).

## 5. Failures and results

### REL-029 Refusals and failures before the rollout
**Tier:** Core
A refusal or failure before the first replacement of the rollout shall end the command as the table states, with the locks released and a report that names the phase, the cause and, where applicable, the server and the service. It shall leave every running service untouched, with one exception: an update of a stateful service that was asked for happens in the prepare phase, is never reverted, and is listed in the result with its outcome. From the prepare phase on, the record is closed as `failed` on every server where it was opened; objects that were created and can be used again stay. The exit class is that of the failure on its own: by the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) the command ends with 5 once a stateful service was created or updated in the run.

| Phase | Condition | The message names | Exit class |
|---|---|---|---|
| validate | A usage error (REL-011) | The option | 2 |
| validate | An invalid configuration. This includes a combination of placement, dependencies and batch size that no order satisfies (REL-027), also where it is found only when the plan is computed under the lock: nothing was changed then | Every finding | 3 |
| Before the lock | A confirmation is missing or declined; the version cannot be resolved | `--yes`; the version | 4 |
| build, check, publish | The build fails, a `pre-build` or `post-build` entry fails, or the publication fails. After a failure in build or check nothing is published. The targeted servers may have been read for the plan (REL-013); none is changed | The step or the entry | 1 |
| lock | A server cannot be reached, or its connection is lost in the lock or preflight phase (REL-032) | The server and `--servers` | 4 |
| lock | The lock is held, or a freeze applies ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009) | The holder, or who set the freeze, when and why | 4 |
| preflight | A server is not set up, runs a Docker Engine older than the minimum, or fails another check with a blocking finding, such as the capacity check or a host name in use by another project | The finding and its remedy; `server setup` where it applies | 4 |
| preflight | A record that the run needs is missing or cannot be read, and the confirmation that repairs it was not given ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005) | The file and its repair | 4 |
| preflight | A `pre-switch` entry has an unknown outcome ([13-hooks.md](13-hooks.md), HKS-015) | The entry, where it ran, `recover --hooks completed` and `recover --hooks rerun` | 4 |
| preflight | An image cannot be pulled, or a secret cannot be resolved. Images already pulled stay on the servers | The image and the server, or the secret | 4 |
| preflight | The plan holds a removal that was not confirmed, or a stateful service differs from the confirmed plan of its update | The service | 4 |
| preflight | A needed service that the run does not change is not ready ([08-services.md](08-services.md), SVC-033) | The service and the services that need it | 4 |
| preflight | An object has a needed name without the labels of the project and environment: the finding `name.collision` ([14-operations.md](14-operations.md), OPR-023) | The object | 4 |
| preflight | A needed stateful service has an open update (REL-023). No refusal: the services that need it are held back with the result `not_started`, and the others proceed | The service, its state and both `service update` commands | 1 when no service was made current, otherwise 5 |
| preflight | The ingress is needed, is installed and does not run (`ing.not_running`, [06-ingress.md](06-ingress.md), ING-001) | `ingress setup` | 4 |
| preflight | A stateful service is to be created for the first time, and another server of the inventory holds its container or record, or cannot be read ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-044) | The servers | 4 |
| preflight | A `pre-deploy` entry fails | The entry | 1 |
| prepare | A network, the ingress or a stateful service cannot be brought to the required state | The object and the server | 1; 5 when the update of a stateful service had passed its point of no return |
| rollout | A `pre-switch` entry fails. No container of an application service of the new release has been started | The entry | 1 |
| rollout | The outcome of a `pre-switch` entry cannot be observed. The next run is refused as in the row above for an unknown outcome | The entry and where it ran | 5 |

### REL-030 Failure while a service is replaced
**Tier:** Core
When a new container cannot be created or started, exits, is restarted by Docker Engine or does not pass its readiness check within the readiness timeout, `starshift` shall leave the current container and the routes untouched, remove the new container and keep its log tail, and handle no further service on that server (REL-017). The report is that of [08-services.md](08-services.md) (SVC-020) and [14-operations.md](14-operations.md) (OPR-028): it names the server, the service and the cause, and shows the kept log tail. A traffic switch that is rejected leaves the ingress with its previous configuration ([06-ingress.md](06-ingress.md), ING-033) and is handled in the same way; a stop-first replacement fails as REL-016 states. A step that fails after a service was made current is not undone, and `starshift` shall never revert services that were made current. Where a selected service of the server did not reach the release, `starshift` shall close the record of the server as `failed`, with the result of each service. A failed retirement of a former container after its service was made current is no failure of the replacement: the service has the result `done`, the remaining services of the server are handled, the record is closed as `succeeded` where every selected service reached the release, and the failure is reported as REL-031 states.

### REL-031 Failure after the release is live
**Tier:** Core
The failure of a later step, which is a step of the table, shall change neither the result of a service nor the outcome or the record of a server: it is reported apart from the outcomes of the servers, with the step that failed, and nothing is reverted. When every targeted server runs the release, every server in the rollout is recorded as `succeeded`, and a later step fails, the command shall end with exit class 6 and report that the release is live; where a targeted server did not reach the release, the exit class follows from the outcomes of the servers ([15-cli-and-output.md](15-cli-and-output.md), CLI-029). The limit of `--timeout` (CLI-009) reached during a later step counts as its failure. A failure to remove an image or an asset file is a warning and does not change the exit class.

| Later step |
|---|
| The retirement of a former container after its service was made current (REL-014, step 4, and REL-015): its stop or its removal fails or is not confirmed. The container is a leftover, which the next run removes first |
| The `post-batch` hooks of the last batch |
| Retention of release records |
| Closing the audit entry, or releasing a lock. Only after a command that had succeeded is the failure of one of them an error with exit class 6; after a command that did not succeed it is a warning and changes no exit class ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-011, STA-025) |
| The `post-deploy` hooks |
| Writing the result to standard output ([15-cli-and-output.md](15-cli-and-output.md), CLI-028) |

### REL-032 Lost connection or lost lock
**Tier:** Core
When the connection to a server or the lock on it is lost, `starshift` shall make no further change on that server, with the effect of the table ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-012). Servers that are still reachable are closed as after a failure: those of the same batch run to their end, and no later batch starts. The report names the server and states that running the command again, `rollback` or `recover` settles it; no waiting time follows.

| When it is lost | Effect | Exit class |
|---|---|---|
| While `starshift` connects, or in the lock or preflight phase | Nothing on that server was changed; the locks on the other servers are released | 4. One exception: a connection that is lost while the `start` entry of the audit log is appended gives exit class 1, as every `start` entry that cannot be appended ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025) |
| From the prepare phase on, before the `pending` record of the server is written, so that certainly nothing was written there | The outcome of the server is `not_started`, and it has no record of the run | 4 while no server was changed, otherwise by the outcomes of the servers (REL-034) |
| From the prepare phase on, in every other case | The outcome of the server is `unknown`, and a `pending` record stays as it is | 5 |

### REL-033 Interruption by a signal
**Tier:** Core
On the first interrupt or termination signal, `deploy` and `rollback` shall stop as [15-cli-and-output.md](15-cli-and-output.md) (CLI-032) states: no further service or batch begins, a new container that is not yet current is removed, and a service whose new container is current, or that is past its point of no return, is completed, so that the signal leaves no service being replaced. Every server is then closed as after a failure, and the command ends with exit class 130 or 143 after the `on-failure` and `finally` hooks ([13-hooks.md](13-hooks.md), HKS-014). A signal that leaves no step undone changes nothing: the command ends with the exit class of its result. A signal because of which only the retention of release records (REL-008) did not begin leaves the release live on every server, and the command ends with exit class 130 or 143, because its work was not completed. A confirmation that waits for its answer is ended by the first signal and by the limit of `--timeout`: nothing was confirmed, no lock was taken and nothing was changed, and the command ends with exit class 130 or 143 after a signal, and with the error `timeout.invocation` at the limit ([15-cli-and-output.md](15-cli-and-output.md), CLI-009, CLI-032). After a second signal, `pending` records stay on the servers as an interrupted run ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-020).

### REL-034 Outcomes and exit class
**Tier:** Core
`deploy` and `rollback` shall give every targeted server one outcome of [00-overview.md](00-overview.md), section 7, as the table states, and shall end with the exit class that the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029) gives for these outcomes and for what the command had changed. Only application services that the run itself made current with its release make a server `partial`: a service that an earlier run of the release had made current does not, so a continued run that fails before it makes a service current leaves the server `failed`, and what served before the run serves. Stateful services are reported apart (REL-035).

| Outcome of a server | Arises when | Record on the server |
|---|---|---|
| `succeeded` | Every selected service was brought to the release, also where the retirement of a former container failed afterwards (REL-031) | `succeeded` |
| `unchanged` | The plan held no change (REL-019) | None is written |
| `failed` | A service failed, or was held back, before any service was made current with the release; what served before serves | `failed`, reason `error` |
| `partial` | A service failed, or was held back, after one or more services were made current with the release, or a service whose container was serving is left being replaced (REL-016) | `failed`, reason `error` |
| `not_started` | The run ended before it handled a service of the server | `failed`, reason `not_started`; none where the run ended before the `pending` record of the server was written |
| `unknown` | The connection or the lock was lost when the `pending` record of the server was being written or after it (REL-032) | Stays `pending`, where it was written |

### REL-035 Result per server and report of a mixed state
**Tier:** Core
At the end of every deployment and rollback that reached the lock phase, the summary ([15-cli-and-output.md](15-cli-and-output.md), CLI-020) shall hold one line per targeted server with the columns of the table, and one line for every stateful service that the operation created, created again from its record or was asked to update, with its server and its outcome. When the targeted servers do not all have the same current release afterwards, the report shall state that the environment is `mixed` and print two commands with the server names filled in: the `deploy` command that continues the release on the servers that did not reach it (REL-037), and the `rollback` command, with the release identifier, that returns the succeeded servers to the release they had before (REL-038). The JSON result holds the same information ([15-cli-and-output.md](15-cli-and-output.md), CLI-023); the mixed state is not stored and is shown again by `releases` and `status`.

| Column | Content |
|---|---|
| Server | Name of the server |
| Batch | Number of the batch, or none |
| Outcome | REL-034 |
| Current release | The current release of the server after the operation, or `unknown` |
| Before | The current release of the server before the operation |
| Detail | For `failed` and `partial`: the service and the cause. For `partial`: which services run which release |
| Duration | Time spent on the server |

### REL-036 Reporting of durations
**Tier:** Core
At the end of `deploy` and `rollback`, `starshift` shall print the total elapsed time and the elapsed time of each phase that ran; the JSON result holds the same values and the time per server. The total elapsed time in whole seconds is given to the `post-deploy`, `on-failure` and `finally` hooks ([13-hooks.md](13-hooks.md), HKS-007).

## 6. Running again and rolling back

### REL-037 Running a deployment again
**Tier:** Core
A release that reached only some servers, or only some services of a server, whether the run failed or was interrupted, shall be completed by running `deploy` again with the same version and the same configuration, optionally limited with `--servers`. The run continues the release (REL-003), removes the leftovers of the earlier run before it handles a service, replaces only the services that do not match, and closes the record as `succeeded` on a server where everything matches already (REL-019). An interrupted run refuses no command ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-020); `pre-switch` entries that are recorded as completed do not run again ([13-hooks.md](13-hooks.md), HKS-015). After a build, the version to pass to `--version` is the one that the failed deployment printed.

```
starshift deploy --version <version> --servers web3,web4
```

### REL-038 The `rollback` command
**Tier:** Core
`starshift rollback [<release>] [<options>]` shall bring the targeted servers back to a release that succeeded on them earlier, from the release records on the servers: it builds nothing and needs neither the source nor the configuration of that time. It is a deployment whose input is a stored record, with the phases from lock to finalise, the same batches, replacements, failure behaviour and exit classes, and the hook points of [13-hooks.md](13-hooks.md) (HKS-004), without `pre-switch`. It writes a new record of the kind `rollback` with the identifier of the restored release on each server that it changes. The second table states the further rules.

| Argument or option | Value | Default | Effect |
|---|---|---|---|
| `<release>` | A release identifier | The previous release of each targeted server | The release to return to |
| `--servers` | A selection of servers | All servers | Limit the rollback to these servers |
| `--services` | A selection of application services | All | Limit the rollback to these services. A name that the configuration no longer declares and that the record to be restored holds is accepted ([15-cli-and-output.md](15-cli-and-output.md), CLI-007) |
| `--dry-run` | none | off | Print the checks and the plan, change nothing (REL-043) |
| `--yes` | none | off | Give the confirmation |
| `--lock-wait` | A duration | No waiting | As for `deploy` |
| `--skip-capacity-check`, `--allow-ipv6-route-hazard`, `--skip-hook` | As for `deploy` | As for `deploy` | As for `deploy` (REL-011) |

| Subject | Rule |
|---|---|
| Source record | On each server a rollback restores what the newest `succeeded` record of the release with the scope `all` holds. Where the release only ever ran for selected services there, `rollback` without `--services` is refused with exit class 4 and names the services that its records cover; with `--services` it restores the named services from the newest `succeeded` record whose scope holds them. The one exception is `recover --abort`: it restores, for every service, what the newest `succeeded` record of the current release holds, also where that record is limited to services ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-023) |
| Without `<release>` | The previous releases of the targeted servers must be one release. If they differ, or the current release of a targeted server is `unknown` (REL-006), the command ends with exit class 4 before anything changes, lists the previous release of every server and asks for a release identifier |
| Resolved target | The target is resolved once and stated, with its identifier, in the plan and in the confirmation. Wherever `starshift` proposes to run the rollback again, it prints `rollback <release>` with that identifier. Only this form has the same effect however often it runs: without an identifier the target is relative to the current release |
| Confirmation | A rollback always prints its plan and asks, before the lock is taken, from what it reads on the targeted servers. Without `--yes` and without a terminal it ends with exit class 4. The plan is computed again under the lock; if it then holds a change that was not shown, or the records name another image, the command ends with exit class 4 with nothing changed |
| Nothing to change | A service whose current container runs and matches the record is `unchanged`; a current container that matches and does not run is replaced, as in a deployment (REL-013). A server on which everything matches and whose current release is the restored one is `unchanged`; when this holds for every targeted server, the command ends with exit class 0. A server on which everything matches and whose current release is another gets a record of the kind `rollback` without a change to a container |

### REL-039 Checks before a rollback changes anything
**Tier:** Core
Before a rollback changes anything on any server, with the lock held on all targeted servers, `starshift` shall verify the conditions of the table on every targeted server. If one fails anywhere, the rollback shall end with exit class 4 before any service on any server is touched, and the report lists every failed check with its server. The plan states the result of every check on every targeted server: `passed`, `failed`, `not made` where this version makes no such check, or `pending` for a check that is completed in the preflight phase after the plan was shown, which are the pull of an image that a server does not hold and the resolution of the secrets.

| Check |
|---|
| The source record of the release (REL-038) exists and has a format that this version of `starshift` reads |
| Every image of the record is present with the recorded digest and platform, or can be pulled by digest; missing images are pulled in the preflight phase ([03-build-and-images.md](03-build-and-images.md), IMG-042) |
| Every secret that the recorded definitions name is declared in the current configuration and can be resolved ([12-secrets.md](12-secrets.md), SCT-026) |
| The server passes the server checks, and no hook entry has an unknown outcome ([13-hooks.md](13-hooks.md), HKS-015) |
| The host names of the recorded routes are not in use by another project or environment on the server ([06-ingress.md](06-ingress.md), ING-025) |

### REL-040 What a rollback restores
**Tier:** Core
A rollback shall restore, on each targeted server, what the record holds for the selected services, and nothing else, as the table states. The plan that is printed before the confirmation shall state that data and stateful services are not rolled back.

| Restored from the record | Never restored or changed |
|---|---|
| The image of each application service, by digest | Data in volumes, databases and external systems, and database schemas; changes made by `pre-switch` entries of later releases |
| The rendered definition of each application service: command, environment variables that are not secrets, limits, readiness check and every other setting | Stateful services: an existing one is left as it is, and `service update <service> --previous` returns one to its previous definition ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-019) |
| The set of application services on the server: a recorded service that does not run is created, and a running service that the record does not hold is removed | Secret values: the values that the sources return at the time of the rollback are used |
| The routes of the project and environment as recorded | The inventory and the placement of services on other servers |
| | The ingress container, its image and its server-level settings |
| | Asset files, other than as a deployment handles them ([08-services.md](08-services.md), SVC-046) |
| | Hooks: they are taken from the current configuration |

### REL-041 The `releases` command
**Tier:** Core
`starshift releases [<release>] [<options>]` shall list the releases recorded on the targeted servers of the selected environment; it reads all of them at the same time, takes no lock and changes nothing. Without `<release>` the output begins with the state of the environment (REL-006) and holds the content of the second table. Which containers run and whether they match is reported by `status` ([14-operations.md](14-operations.md), OPR-001). The command lists whole releases and accepts no `--services`. The exit classes are those of the third table.

| Argument or option | Value | Default | Effect |
|---|---|---|---|
| `<release>` | A release identifier, written in full ([00-overview.md](00-overview.md), section 4.3) | none | Show one release in detail: per server its records with sequence number, kind, status, reason and times; per service, in the order of the service names, the image digest, the definition hash, the replacement mode and the result; and the recorded state of each `pre-switch` entry of the release. A value that has not the form of a release identifier, an abbreviated identifier included, is a usage error with exit class 2 and `usage.invalid_value`, before any server is contacted |
| `--definition` | none | off | With `<release>`: also print the stored definitions of the services. Without `<release>` it has no effect, which a notice states |
| `--servers` | A selection of servers | All servers | Read these servers only |
| `--limit` | A whole number of 1 or more | 20 | Number of releases to list, newest first. With `<release>` it has no effect, which a notice states |

| Part of the list | Content |
|---|---|
| One line per release | Release identifier, version, kind and time of its newest record, operator, and a summary per status, for example "current on 3 of 3 servers", "current on 1 of 3, failed on 2", "succeeded earlier" or "limited to services". The second number of the summary is the number of selected servers, those that could not be read included. "Limited to services" states that no record of the release on the servers that were read covers all services |
| Order of the releases | Newest first, by the time at which the newest record of each release was created (REL-004), because the sequence numbers of different servers do not compare. Releases with the same time are ordered by their identifiers, the later identifier first |
| One line per server | Its current release; a `pending` record is marked as a run that is open or was interrupted |
| Unreadable records | Each with its file name; the current release of the server is `unknown` where REL-006 says so. A record of a later format than the running version supports is listed among them, with a warning that names the minimum version of `starshift` that reads it, where the server states one ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-027) |

| Outcome | Exit class |
|---|---|
| All targeted servers were read | 0 |
| A targeted server could not be read, whatever the exit class of its error on its own; the others are listed and that server is shown as `unknown` | 1 |
| `<release>` is recorded on no targeted server that was read: `release.not_recorded` | 1 |

## 7. Plans without a deployment

### REL-042 The offline plan
**Tier:** Core
`starshift deploy --dry-run --offline` shall print a plan without contacting a server or a registry, without building, without resolving a secret, without running a hook and without taking a lock. It holds the content of the first table, shall state that it cannot show what will change, because no server was read, and shows image digests that are not known without a registry as unresolved.

| Content of the offline plan |
|---|
| The result of the validation: every warning of the static validation of the configuration ([01-configuration.md](01-configuration.md), CFG-041), as `config validate` reports it. An error of the validation ends the command with exit class 3, and no plan is printed |
| The targeted servers, their order and the batches (REL-027) |
| Per server the services with their rendered definitions, their order and the replacement mode of each |
| The hook points that would run |
| The exceptions to the default safety settings |

| Outcome | Exit class |
|---|---|
| The plan was printed | 0 |
| Usage error | 2 |
| Invalid configuration | 3 |

### REL-043 The observed dry run
**Tier:** Release 1
`starshift deploy --dry-run` shall read the targeted servers and print the plan that a deployment would compute at that moment (REL-013), with the further content of the first table. It shall take no lock, build nothing, run no hook and change nothing on a server or a registry. It resolves the secrets that supply the SSH identities of the targeted servers and, with `--version`, the registry credentials for resolving the version, and no other secret ([12-secrets.md](12-secrets.md), SCT-012). With `--version` the image digests are resolved by reading; without it the image is shown as "to be built" and the services that use it as `replace`. `starshift rollback --dry-run` shall do the same for a rollback, with the checks of REL-039 as far as reading allows. Plans are not saved, and no later command relies on a dry run.

| Reported for every targeted server |
|---|
| The findings of the server checks |
| Whether the lock is held, and by whom; whether a freeze applies |
| What an interrupted run left there ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-020) |
| The recorded state of the `pre-switch` entries, and whether they would run |
| Whether the release would be new or a continuation (REL-003) |
| The containers, routes and records that a deployment would remove |

| Outcome | Exit class |
|---|---|
| The plan was printed, whatever it holds | 0 |
| A targeted server cannot be read. The plan is printed for the other servers; it marks that server as not observed, with the cause, shows each of its services with the action `unknown`, and states that the decision on the release (REL-003) is not known | 1 |
| Usage error | 2 |
| Invalid configuration | 3 |
