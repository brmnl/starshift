# 09. Stateful services and storage

This document defines stateful services and their update, the keys `stateful`, `pre_update`, `volumes` and `files`, the commands `service update` and `volume remove`, and the protection of persistent data. It leaves the keys shared by all services and `service start`, `service stop` and `service restart` to [08-services.md](08-services.md), the deployment and its plan to [04-deployment-and-releases.md](04-deployment-and-releases.md), hook entries to [13-hooks.md](13-hooks.md), and `status`, `remove` and `prune` to [14-operations.md](14-operations.md).

## 1. Stateful services

### DAT-001 The `stateful` key
**Tier:** Core
A service shall be a stateful service when its definition contains `stateful: true`. It uses the keys of an application service, with the differences of the second table; `routes` and `publish` are allowed. Any other value of `stateful`, and each setting that the table calls invalid, makes the configuration invalid (exit class 3). A service whose data an older version of its software may be unable to read after a newer version has run should be stateful.
Why: a failed stop-first replacement of an application service creates a container of the previous release on the same data ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016); for a stateful service nothing returns automatically.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `stateful` | boolean | `false` | `true`, `false` | Marks a stateful service |

| Aspect | Stateful service |
|---|---|
| Servers | Exactly one (DAT-002) |
| Container | One name for every release ([00-overview.md](00-overview.md), section 4.1). With a route, each new container gets a new upstream alias on the ingress network, by which the ingress addresses it ([11-networking.md](11-networking.md), NET-012) |
| Image | Fixed by digest in the record of the service (DAT-003, DAT-004) |
| Deployment | Created where missing, otherwise left as it is (DAT-007, DAT-008) |
| Change | Only by an explicit update (DAT-010, DAT-011) |
| Replacement | Always stop-first, and the key `replacement` is not allowed ([08-services.md](08-services.md), SVC-024). Its routes answer 503 from the point of no return until the new container is current ([06-ingress.md](06-ingress.md), ING-027) |
| Writable mounts | One running container at a time, unless `shared` (DAT-028) |
| Volume paths of the image | Each is covered by a declared mount (DAT-030) |
| `needs` | Stateful services only, which also orders their creation and update ([08-services.md](08-services.md), SVC-030) |
| `pre_update` | Allowed only on a stateful service (DAT-015) |
| `assets` | Invalid |
| Capabilities | The default set of Docker ([08-services.md](08-services.md), SVC-039) |

```yaml
services:
  db:
    image: postgres:17.2
    stateful: true
    servers: [db1]
    volumes:
      - pgdata:/var/lib/postgresql/data
    pre_update:
      - ./scripts/backup-db.sh
```

### DAT-002 One server per stateful service
**Tier:** Core
A stateful service shall run on exactly one server; its data is in volumes on that server and is not replicated. `servers` may be omitted when the inventory of the environment holds one server; otherwise it shall resolve, directly or through a group, to exactly one server. A value that resolves to no server or to several makes the configuration invalid (exit class 3); the message names the service and the servers.

### DAT-003 Image fixed by digest
**Tier:** Core
When a stateful service is created or updated, its image reference shall be resolved to a digest, and its container is created from that digest until the next update. Every other operation, including a deployment, `service start`, `service restart` and a restart by Docker, shall use the recorded digest and never selects or pulls another image for the service; a recorded image that is not on the server is pulled by its digest. The image may be any image with a variant for the platform of the server, also one that `starshift` did not build or that lies in a private registry ([03-build-and-images.md](03-build-and-images.md), IMG-005, IMG-029).

| Image reference | Digest taken at creation or update |
|---|---|
| With a tag | The digest that the tag resolves to in the registry at that moment |
| With a digest | As written |
| The project image, or another versioned image ([03-build-and-images.md](03-build-and-images.md), IMG-006) | In a deployment, that of the version being deployed; in `service update`, that of the version named with `--version` (DAT-011) |

### DAT-004 Record of a stateful service
**Tier:** Core
Each stateful service shall have a record on its server, in the state directory ([design.md](../design/design.md), section 3.3). It holds the authorised definition, from which the container is created, and the previous definition: the last definition that an update replaced after its container had become ready. It also states whether an update of the service is open: one that has passed its point of no return and has not yet made a container current. This is recorded on its own and does not depend on whether a previous definition exists, so that a failed update is told apart from a failed first creation (DAT-007, DAT-018). It never holds a secret value. The record shall determine the definition and the digest of every creation of the container (DAT-007), what a pending change is (DAT-009) and what drift of the container is ([14-operations.md](14-operations.md), OPR-010); the entry of a stateful service in a release record is informational.

| Part of a definition | Content |
|---|---|
| Rendered definition | Sufficient to create the container without the configuration file. Each secret is present by name and form of delivery only |
| Definition hash | Equals the label `dev.starshift.config-hash` of the container |
| Image | `<repository>@sha256:<digest>` and the platform |
| Provisioned files | Target, mode and content of each |
| Routes | The route definitions of the service |
| Operation, operator, time | Who recorded it and when, in UTC |

| Event | Effect on the record |
|---|---|
| First creation (DAT-007) | Written from the configuration, before the container is created. No update is open, also after the creation has failed |
| Update (DAT-014) | At the point of no return the target becomes the authorised definition and the update is recorded as open, whether or not a previous definition exists; it stays open until a container of the service is current (DAT-018). The former one becomes the previous definition only if its container had become ready; a target that failed never becomes the previous definition, which is then kept. A failure before that point changes nothing. A return: DAT-019 |
| `remove` that names the service ([14-operations.md](14-operations.md), OPR-030) | Deleted |
| Every other command | Unchanged |

| Condition | Effect | Repair |
|---|---|---|
| The record cannot be read, or is missing while a container of the service exists | No command creates, replaces or removes the container. A command that would have to ends with exit class 4 and names the file ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005). `status` shows `record missing` | `service update <service>`, after its confirmation, records the configured definition and proceeds; the previous definition is lost |

### DAT-005 Projects that consist only of stateful services
**Tier:** Release 1
A project whose services are all stateful shall be valid, and needs no top-level `image` or `build` key when no service uses the project image. `deploy` for such a project skips the build, check and publish phases only when no service uses the project image or another versioned image; otherwise these phases run for that image as [03-build-and-images.md](03-build-and-images.md) (IMG-027, IMG-039) states. It creates missing stateful services, reports pending changes (DAT-009) and ends with exit class 0 when every stateful service runs and is ready. A service of another project reaches such a service over a network declared as external ([11-networking.md](11-networking.md), NET-024).

### DAT-006 Service commands on a stateful service
**Tier:** Release 1
`status`, `logs`, `exec`, `run`, `service start`, `service stop` and `service restart` shall accept the name of a stateful service. `service start` and `service restart` create its container from the authorised definition of the record, never from the configuration, after the checks of DAT-027, DAT-028 and DAT-030; the record and the volumes stay as they are. Values of `environment` are part of the record and change only by an update; a changed secret value reaches the service through `service restart` or `service update --recreate` ([12-secrets.md](12-secrets.md), SCT-025). The commands are defined in [08-services.md](08-services.md) (SVC-050 to SVC-054), the rule for service names that are not declared in [15-cli-and-output.md](15-cli-and-output.md) (CLI-007).

## 2. Stateful services during a deployment

### DAT-007 Creation of a missing stateful service
**Tier:** Core
When a stateful service that is wanted running has no container on its server, it shall be created as the first table states, without a confirmation; a deployment does so in the prepare phase, before any application service is replaced. A service whose record shows an open update (DAT-004) is the exception, whether or not the record holds a previous definition: only the commands of DAT-018 create its container. After a failed creation the message shall name `starshift service start <service>`, which creates the container again from the record, and `starshift service update <service>`, which applies the configuration, and shall state that the volumes may hold partly initialised data.

| Found on the server | Created by | Created from |
|---|---|---|
| No record | `deploy`, `service update` | The configuration: a first creation. The check of DAT-044 runs, missing managed volumes are created, and the record is written |
| A record | `deploy`, `rollback` and `recover` while no update is open; `service start` in either case | The authorised definition of the record, with its digest and files. The configuration is not applied; what differs stays a pending change. Every volume and bind mount source that the record names must exist |
| A record that cannot be read | No command | DAT-004 |

| Subject | Rule |
|---|---|
| Order | In the preflight phase the checks of DAT-027, DAT-028 and DAT-030, the pull of the image by digest and the resolution of the secrets; then the volumes, the container with its provisioned and secret files, its start, and the wait for readiness up to the readiness timeout ([08-services.md](08-services.md), SVC-020) |
| Plan of a deployment | Lists each stateful service that will be created and, as the result does, whether from the configuration or from its record, and for each of its volumes whether an existing volume is reused or a new, empty one is created. A creation with a new, empty managed volume carries a notice of its own (DAT-044) |
| Storage of a record that is lost for good | A `remove` that names the service ([14-operations.md](14-operations.md), OPR-030) deletes the record; the next deployment is a first creation |

| Failure | Result | Exit class |
|---|---|---|
| A check refuses, the image cannot be pulled, or a volume or bind mount source that the record names is missing | Nothing is created; the message names what is missing | 4 |
| The container cannot be created, a file cannot be placed (DAT-032, DAT-033), or the container exits during its start or does not become ready in time | The container is removed, and its kept log tail is named in the message. The record and the volumes stay. No application service is replaced | 1; in `service start` the class of [08-services.md](08-services.md) (SVC-053) |

### DAT-008 An existing stateful service is left as it is
**Tier:** Core
While a container of a stateful service exists, in whatever state, `deploy`, `rollback` and `recover` shall not stop, start, restart, replace or reconfigure it and shall not change its routes, whatever has changed in the configuration or in the registry. There are two exceptions: an update that was asked for as DAT-010 states, and the completion of a stop that is already recorded, by which the running container of a service that is stopped on purpose is stopped and kept ([08-services.md](08-services.md), SVC-051). A container that does not run is reported and not started, also where another service needs it ([08-services.md](08-services.md), SVC-033). A rollback never changes data. A deployment whose configuration adds `stateful: true` to a service that exists on a server as an application service, or removes it from one that exists as a stateful service, shall end in the preflight phase with exit class 4; the message states that the existing containers of the service must be removed first ([14-operations.md](14-operations.md), OPR-030).

### DAT-009 Reporting of pending changes
**Tier:** Release 1
In the preflight phase of every deployment, the record of each existing stateful service shall be compared with the configuration. Each difference is reported, in the output and in the JSON result, together with the command `starshift service update <service>`; nothing is done about it. The comparison of the image is advisory: it selects no image and never fails a deployment. `status` reports a difference as `pending change` ([14-operations.md](14-operations.md), OPR-003); a container that differs from its record is drift (OPR-010).

| Difference | Determined by | Reported as |
|---|---|---|
| Changed definition | The definition hash of the rendered definition differs from the recorded one. It covers the content of provisioned files and the names of secrets, not secret values | `definition changed`, with the keys that differ |
| Changed routes | The route definitions differ from the recorded ones | `routes changed` |
| Newer image | The digest that the tag resolves to now, or for a versioned image the digest of the version being deployed, differs from the recorded digest | `newer image available`, with both digests |
| Not running | The container exists and does not run | `stopped` |
| Image not checked | The registry could not be reached to resolve the tag | `image not checked`, a warning |

### DAT-010 Update of a stateful service as part of a deployment
**Tier:** Release 1
A deployment shall update a stateful service only when asked: by the option `--update-stateful`, or, in an interactive deployment without that option, by the answer yes to a question that is asked for each stateful service with a pending change and whose default is no. A deployment that is not interactive never asks, and `--yes` neither answers the question nor replaces the option. The exit class of the deployment follows from all its outcomes by the precedence of [15-cli-and-output.md](15-cli-and-output.md) (CLI-029); the classes of DAT-011 hold for `service update` alone. The other options of `deploy` are in [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-011).

| Option of `deploy` | Value | Default | Effect |
|---|---|---|---|
| `--update-stateful` | Name of a stateful service; may be repeated | None | Updates that service in this deployment. Another name is a usage error (exit class 2) |
| `--allow-major-version` | None | Off | Permits a detected major-version change (DAT-020); needed in addition to the option above or the answer |

| Subject | Rule |
|---|---|
| Question | Asked after the build and check phases, when the digest of every image is known, and before the lock phase. It shows the plan of DAT-012 with the digest that will be used |
| Changed state | The service is compared again under the lock. If it differs from the plan that was shown, it is not updated and the deployment ends with exit class 4 |
| Time and order | In the prepare phase, by DAT-014, before any application service is replaced; several updates one after another in the order of `needs` ([08-services.md](08-services.md), SVC-030), otherwise of the configuration |
| No pending change | Nothing is done; the service is reported as `up to date` |
| Failed update | The deployment stops and replaces no application service. The outcome of the service is that of DAT-016 or DAT-017 |
| Later failure | A stateful service that was updated stays updated, and the result lists the outcome of every stateful service. A failure before every targeted server serves the new release then gives exit class 5 |
| Unchanged | A deployment that creates a stateful service, or was asked to update one, is not `unchanged` |

## 3. Updating a stateful service

### DAT-011 The command `service update`
**Tier:** Release 1
`starshift service update <service>` shall apply the configured definition and image to one stateful service by a stop-first replacement (DAT-014), after the plan (DAT-012) and the confirmation (DAT-013). It builds nothing. The update is written to the audit log with the service, the server and the outcome ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025); the output and the JSON result give the digests and definition hashes before and after.

```
starshift service update <service> [--previous] [--version <version>] [--recreate]
                                [--allow-major-version] [--skip-hook <name>]
                                [--yes] [--dry-run]
```

| Argument or option | Value | Default | Effect |
|---|---|---|---|
| `<service>` | Name | Required | One stateful service |
| `--previous` | None | Off | The target is the previous definition of the record, not the configuration (DAT-019). Not together with `--version` |
| `--version` | A version | The recorded digest is kept | Only for a service with a versioned image: the target takes the image of this existing version, resolved as [03-build-and-images.md](03-build-and-images.md) (IMG-028) states. Required for a first creation of such a service |
| `--recreate` | None | Off | Replaces the container also when nothing differs, for example to apply a changed secret value |
| `--allow-major-version` | None | Off | Permits a detected major-version change (DAT-020) |
| `--skip-hook` | Name; may be repeated | None | Skips entries of `on-failure` and `finally`, the hook points of this command ([13-hooks.md](13-hooks.md), HKS-004, HKS-019); never a `pre_update` entry |
| `--yes` | None | Off | Confirms without a question |
| `--dry-run` | None | Off | Prints the plan, takes no lock and changes nothing |

| Found | Behaviour |
|---|---|
| Neither a container nor a record | First creation as DAT-007, without confirmation |
| Nothing differs, no update is open, no `--recreate` | `up to date`; nothing changes |
| Only the routes differ, and the service has a route both before and after the change | The routes are changed and recorded. The container is not replaced and no `pre_update` entry runs |
| The service gets its first route or loses its last | The update of DAT-014: a container is attached to the ingress network only at its creation ([11-networking.md](11-networking.md), NET-004) |
| The service is stopped on purpose | After the checks of DAT-014, step 1, the target is recorded as the authorised definition and the kept container is removed. No `pre_update` entry runs and no container is created. The result of the service is `stopped`; `service start` creates the container |
| A record and no container | The update is planned against the record and needs the confirmation |
| An update that was interrupted or has failed | Continued (DAT-018); never `up to date` |
| Anything else | The update of DAT-014 |

| Outcome | Exit class |
|---|---|
| Updated and ready; routes changed; definition recorded for a service that is stopped on purpose; first creation; `up to date`; `--dry-run` | 0 |
| A first creation, the trial or a `pre_update` entry failed; nothing that ran has changed | 1 |
| `<service>` is not defined (the message lists the stateful services) or is an application service (the message states that `deploy` replaces application services); `--version` where it is not allowed, or missing where it is required | 2 |
| Invalid configuration | 3 |
| A held lock, which `--lock-wait` retries ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009, STA-010); a missing confirmation; a refused check; an image that cannot be pulled or verified; a major-version change without the option; a state that differs from the plan shown; a hook entry with unknown outcome (DAT-015); `--previous` without a previous definition; a server that could not be reached before anything changed | 4 |
| A failure after the point of no return, or an unknown state of the server: the service has no container (DAT-017) | 5 |
| The new container is current and a later step failed | 6 |

### DAT-012 The update plan
**Tier:** Release 1
Before an update changes anything, a plan with the content of the table shall be printed; with JSON output it is part of the result document. A secret value never appears in it.

| Item | Content |
|---|---|
| Subject | The service, the server and the container name; with `--previous`, that the target is the previous definition |
| Image | The recorded and the new digest, or the statement that the image is unchanged |
| Definition | The keys that differ, each with its old and new value; a changed provisioned file by its target path; changed routes |
| Storage | Each volume and bind mount of the target, marked as kept, newly attached or no longer attached; for a newly attached managed volume, whether it exists or will be created empty |
| `pre_update` entries | Those that will run; or that none are declared; or that they are skipped because the service does not run; completed entries that are not repeated |
| Interruption | `This interrupts <service>: the running container is stopped before the new one starts`, with the stop timeout of the running container and the readiness timeout of the new one. For a service that is stopped on purpose, in its place: that the definition is recorded, no container is created, and `starshift service start <service>` creates it |
| No automatic return | That nothing returns to the previous definition when the update fails, and that `starshift service update <service> --previous` does so without changing data |
| Safety settings | Every exception to the default safety settings of the service ([08-services.md](08-services.md), SVC-043) |
| Version | A detected major-version change, or that the change could not be assessed (DAT-020) |
| Open update | An update of the service that was interrupted or has failed, with the state found |

### DAT-013 Confirmation of an update
**Tier:** Release 1
Every update shall need a confirmation, also one that stops nothing because the service is stopped on purpose or has no container; a first creation needs none. The question follows the plan, when the digest of the target image is known, and is asked before the lock is taken; its default answer is no. Any answer other than yes, and a run that is not interactive without `--yes`, ends the command with exit class 4 and changes nothing ([15-cli-and-output.md](15-cli-and-output.md), CLI-014). After the lock is taken the service is compared again: if its state or the digest of the target differs from the plan that was shown, the command ends with exit class 4 and states what changed.
Why: every update replaces the definition with which the data of the service was last used.

### DAT-014 Order of an update
**Tier:** Release 1
An update shall run the steps of the table in this order, so that everything that can fail without interrupting the service happens before the point of no return. The new container is created only after the old one is removed: two containers of the service never run at once, and no previous container is kept. No route points to the new container before it has passed its readiness check. An update never removes, empties or copies a volume. A successful update reports how long the service was unavailable, from step 4 to step 7.

| Step | What happens | The service |
|---|---|---|
| 1. Check | The checks of DAT-027, DAT-028 and DAT-030 run against the target. Its image is pulled by digest, after the checks of platform and signature that [03-build-and-images.md](03-build-and-images.md) (IMG-029, IMG-041) defines for the image set. The secrets are resolved. Managed volumes that the target newly attaches are created where missing | Runs |
| 2. Trial | A trial container ([00-overview.md](00-overview.md), section 3) is created from the target without its mounts; the destinations of its files are checked (DAT-033) and the files are placed. It is never started and is removed. It does not test the mounts | Runs |
| 3. Entries | The `pre_update` entries run (DAT-015) | Runs |
| 4. Point of no return | The record changes (DAT-004), and the routes of the service answer 503 | Is being replaced |
| 5. Old container | It is drained where it has a route ([06-ingress.md](06-ingress.md), ING-032), stopped with its stop signal and stop timeout, and removed with its log | Is being replaced |
| 6. New container | It is created from the target with its files, started, and waited for until it is ready ([08-services.md](08-services.md), SVC-020) | Is being replaced |
| 7. Current | The new container is current, and the routes of the target forward to it | Runs |

The engine procedure is in [design.md](../design/design.md), section 5.5.

### DAT-015 Entries before an update
**Tier:** Release 1
A stateful service may declare, under `pre_update`, commands that run before it is replaced by an update, for example to take a backup. They shall run as the second table states; each entry is recorded in the gate of the update ([00-overview.md](00-overview.md), section 3), so that a completed entry is not repeated and an entry with unknown outcome is settled only by the operator.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `pre_update` | List of hook entries | Empty | Entries in the form of [13-hooks.md](13-hooks.md) (HKS-002). An entry with `in: release`, and the key on an application service, are invalid (exit class 3) | Run on the operator machine before the service is replaced by an update |

| Subject | Rule |
|---|---|
| When | In order, after the trial and before the point of no return, while the lock is held; only while the current container of the service runs. The plan says when they are skipped |
| How | As every hook entry with `in: local` ([13-hooks.md](13-hooks.md), HKS-004 to HKS-009): with its time limit and only the secrets it names. It may call the commands of `starshift` that HKS-021 permits; `exec` takes no lock and can be used |
| Variables | Those that [13-hooks.md](13-hooks.md) (HKS-007) states for an entry of `pre_update`; `STARSHIFT_COMMAND` is `service update` or `deploy` |
| Failure | When an entry fails or exceeds its time limit, the entries after it do not run and the update ends with nothing changed (DAT-016, exit class 1) |
| Completed entry | Not run again when the update towards the same definition and image is run again. A failed entry runs again |
| Unknown outcome | An entry that was started and whose outcome cannot be observed is never run automatically. `service update`, `deploy`, `rollback` and `remove` are then refused with exit class 4; the message names the entry, where it ran, and `recover --hooks completed`, which counts it as completed, and `recover --hooks rerun`, which lets it run again ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-024) |
| Skipping | No option skips the entries; `--skip-hook` does not select them |
| Backups | `starshift` creates, verifies and stores no backup. The exit status 0 of an entry is the only evidence it uses |

### DAT-016 Failure before the point of no return
**Tier:** Release 1
If an update fails in steps 1 to 3 of DAT-014, the running container, its routes and the record shall be unchanged, and the trial container is removed. The command ends with exit class 4 when a check refused the update or the image could not be pulled, and otherwise with exit class 1; the message names the step that failed and the reason. A managed volume that was created for the update is kept.

### DAT-017 Failure after the point of no return
**Tier:** Release 1
If, after the point of no return, the removal of the old container cannot be confirmed, or the new container cannot be created, exits during its start or does not become ready, the update shall end with exit class 5 and leave the state of the first table. No other definition is tried, and nothing returns to the previous definition automatically. The message shall print that state, name the kept log tail of the failed container and the three commands of the second table, and warn that the new version may have changed the data in the named volumes, that the previous version may be unable to read it, and that a backup may have to be restored. `status` shows the service as `update interrupted` ([14-operations.md](14-operations.md), OPR-003).
Why: the new version may already have changed the data.

| Object | State after the failure |
|---|---|
| Container | None. A failed new container is removed and its log tail kept |
| Record | The target is the authorised definition; the previous definition is the last one whose container became ready |
| Routes | Answer 503 |
| Volumes | Untouched by `starshift` |

| Command | Effect |
|---|---|
| `starshift service start <service>` | Creates the container again from the authorised definition, unchanged |
| `starshift service update <service>` | Continues with the configuration, which may have been corrected |
| `starshift service update <service> --previous` | Returns to the previous definition (DAT-019) |

### DAT-018 An update that did not complete
**Tier:** Release 1
An update that was interrupted or has failed shall be completed only by `service update <service>`, `service update <service> --previous` or `service start <service>`. It is recognised by the open update of the record (DAT-004), also when the record holds no previous definition, as after a failed update that followed a failed first creation. `deploy`, `rollback` and `recover` leave such a service as it is, report its state and name the first two commands; the run does not fail for it, services that need it are held back ([08-services.md](08-services.md), SVC-033), and the other services proceed. Continuing needs the confirmation of DAT-013, and its plan shows the state found. A corrected configuration becomes the new target; the definition of the failed update never becomes the previous one, so that `--previous` still returns to the last definition whose container became ready.

| The update ended | `service update <service>`, run again |
|---|---|
| Before the point of no return | The running container is untouched. A trial container or other leftover is removed and the update starts anew; completed `pre_update` entries are not repeated for the same target |
| After the point of no return, before a new container was current | Every container of the service is removed. The container is created from the target; no `pre_update` entry runs |
| After the new container was current | A leftover is removed; the result is `up to date` |

### DAT-019 Return to the previous definition
**Tier:** Release 1
`starshift service update <service> --previous` shall apply the previous definition of the record by the update of DAT-014, with its plan, its confirmation, its checks and its `pre_update` entries; after a return from a definition whose container had become ready, that definition is the previous one. After a return from a failed target, the authorised definition is the one that runs again, and the previous definition is what it was before the failed attempt: both are only ever definitions whose container became ready. A command that is repeated or continued leads to the target of the first. The command is refused with exit class 4 when the record holds no previous definition or when a volume or bind mount source of that definition is missing. It changes no data: the plan and the result shall warn that the newer version may have changed the data and that the version returned to may be unable to read it.

### DAT-020 Major-version changes
**Tier:** Release 1
`starshift` shall flag the change of major version that it can detect, and shall convert no data. Detection is an aid: the absence of the flag does not state that an update is safe.

| Case | Behaviour |
|---|---|
| The repository is unchanged, the old and the new reference both carry a tag that starts with a decimal number, and the numbers differ, for example `postgres:16.6` to `postgres:17.2` | The plan states both numbers and that no data is converted between versions. The update ends with exit class 4 unless `--allow-major-version` is given: on `service update`, or on `deploy` in addition to the request of DAT-010 |
| The comparison is not possible: a reference by digest, a tag without a leading number, or a changed repository | The plan states that the version change could not be assessed. The update is not refused for that |

## 4. Volumes

### DAT-021 The `volumes` key
**Tier:** Core
A service or task may declare storage with `volumes`: a list in which each entry is a named volume or a bind mount, written as a string `SOURCE:TARGET` or `SOURCE:TARGET:ACCESS`, or as a map with the keys of the first table. In the string form a `SOURCE` that starts with `/` is a bind mount of that path on the server and any other `SOURCE` the name of a managed volume; `ACCESS` is `rw`, the default, or `ro`. The same managed volume name in several services of a project is one volume per server. A volume that a task names is a grant to that task ([10-tasks-and-commands.md](10-tasks-and-commands.md), TSK-003). Each condition of the second table shall make the configuration invalid (exit class 3); the message names the service and the entry.

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `type` | string | `volume`, or `bind` when `source` starts with `/` | `volume`, `bind` |
| `source` | string | Required | Managed volume: 1 to 40 characters from lower-case letters, digits, `-` and `_`, starting with a letter or digit. External volume: a Docker volume name. Bind mount: an absolute path on the server |
| `target` | string | Required | An absolute, normalised path in the container, other than `/` |
| `read_only` | boolean | `false` | `true`, `false` |
| `external` | boolean | `false` | `true`, `false`; only with `type: volume` |
| `shared` | boolean | `false` | `true`, `false` |

| Invalid |
|---|
| An entry with a target only, which would create an anonymous volume |
| A relative `source`, such as `./data` |
| An unknown key, an unknown `type`, or a third field other than `ro` and `rw` in the string form |
| Two entries of one service with the same `target`, or a `target` equal to that of a provisioned file or secret file of the same service |
| `external: true` on a bind mount |
| A bind mount whose `source` is a protected path of the server, lies inside one or contains one ([16-security.md](16-security.md), SEC-018); `/var` and `/var/lib` contain the data directory of Docker and the state directory |
| A bind mount of the Docker socket without the exception of [08-services.md](08-services.md) (SVC-042) |
| Two entries of the project that name the same managed or external volume with different values of `external` or `shared` |
| A managed volume named `<service>-assets` for a service that sets `assets` |

```yaml
volumes:
  - uploads:/app/public/uploads
  - /srv/certs/corporate:/etc/ssl/corporate:ro
  - type: volume
    source: legacy_reports
    target: /app/reports
    external: true
    read_only: true
```

### DAT-022 Managed volumes
**Tier:** Core
A volume entry without `external: true` shall be a managed volume: `starshift` creates it with the properties of the table, and only `volume remove` deletes it.

| Property | Rule |
|---|---|
| Name and labels | Those of a volume declared by a service ([00-overview.md](00-overview.md), sections 4.1 and 4.4) |
| Driver | The `local` driver of Docker without driver options. Storage that needs another driver or options is created outside `starshift` and declared with `external: true` |
| Creation | When missing, by the operation that first creates a container that mounts it: a deployment in its prepare phase, or an update. `run` and `exec` never create a volume |
| Servers | Each server has its own volume of the name. Data is never copied or synchronised between servers |
| No longer declared | The volume is kept on the server |
| Content | Its ownership and permissions are never changed. A new, empty volume takes its first content and ownership from the path of the image at which it is mounted |

### DAT-023 External volumes
**Tier:** Core
A volume entry with `external: true` shall name a Docker volume that exists independently of `starshift`: its Docker name is the `source` as written, without a prefix. `starshift` never creates, labels, changes or deletes it. It shall exist on every server on which a service that mounts it runs (DAT-027).

### DAT-024 Bind mounts
**Tier:** Core
A bind mount shall make a directory or file of the server available in the container, writable unless `read_only: true` or `:ro` is set. The `source` shall exist on the server before the operation (DAT-027): a missing path fails, and neither `starshift` nor Docker creates a directory in its place. `starshift` never changes the ownership or permissions of the source and never deletes it or its content. The documentation shall state that named volumes are preferred for data that the service itself produces, and that a bind mount on a file system that is mounted late during the start of the server can present an empty directory to a container.

### DAT-025 Read-only mounts
**Tier:** Core
An entry with `read_only: true`, or with `:ro` in the string form, shall be mounted so that the container cannot write to it. A read-only mount does not restrict how a service is replaced and is never the subject of the check of DAT-028. A task may mount read-only a volume that its base service mounts writable.

### DAT-026 The `shared` attribute
**Tier:** Core
`shared: true` shall declare that several containers may have the volume or bind mount mounted writable at the same time; without it a writable mount is exclusive to one running container. A volume or bind mount that two or more services mount writable on the same server shall be `shared`, and a writable mount that is not `shared` shall not be combined with `replacement: overlap` ([08-services.md](08-services.md), SVC-024); either makes the configuration invalid (exit class 3), and the message names the services. Bind mount sources that are equal, or of which one contains the other, count as the same storage. The documentation shall state that `shared: true` is a statement about the application, which `starshift` cannot verify, that the old and the new release then use the data together during a deployment, and that the data volume of a database should not be `shared`.

| Mount of an application service | Replacement by a deployment |
|---|---|
| Writable and `shared: true` | Overlapping: the old and the new container write to the same data until the old one is retired |
| Writable and not `shared` | Stop-first. The plan states that the service is unavailable during the replacement and carries the notice for a stop-first service with a writable volume ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-013) |
| Read-only | No effect |

### DAT-027 Checks of existence and labels
**Tier:** Core
In the preflight phase of a deployment, in step 1 of an update and before `run` creates a container, the checks of the table shall run on each server concerned. When one fails, the command ends with exit class 4, creates no container, volume or network and touches no running container.

| Check | The message names |
|---|---|
| Every external volume of the services on the server exists | The volume and the server |
| Every bind mount source exists | The path and the server |
| A volume that has the name of a managed volume, and a container that has the name of a stateful service, carries the labels of this project and environment; otherwise it is never used, changed or removed: the finding `name.collision` ([14-operations.md](14-operations.md), OPR-025) | The object, the project and environment whose labels it carries, and for a volume without labels that it can be declared with `external: true` |
| For `run` only: every managed volume that the task mounts exists | The volume |

### DAT-028 Check of exclusive use
**Tier:** Core
Before a container that mounts a volume or bind mount writable and not `shared` is created, it shall be verified that no other container on the server, of any project or of none, that is running, paused or restarting has the same volume, or a bind mount of the same or an overlapping source, mounted writable. The container that the operation replaces is not counted. Bind mount sources are compared after their symbolic links were resolved on the server; two sources overlap when one contains the other. A source that is a symbolic link to a single file, or that the account on the server cannot see or cannot resolve because a directory is closed to it, is compared as it is written, and a warning names it. This holds for the sources of the other containers as well: one warning for the service or the task names these containers and their paths. The check before the creation does not repeat a warning. The check applies to application services, to stateful services in every command that creates their container, and to task containers, including a hook entry with `in: release`.

| Moment | A conflict |
|---|---|
| The preflight phase of a deployment; before `run`, `service update`, `service start` or `service restart` changes anything | Ends the command with exit class 4. The message names the volume or path and the container that uses it, and for a task that the task can mount the volume read-only or leave it out |
| Again immediately before the service is created or passes its point of no return | Refuses the service with nothing changed for it; it has failed |

The check covers the containers that exist when it runs. It gives no protection against a container that is started outside `starshift` afterwards, and it does not exclude two projects that declare the same external volume and are deployed at the same moment ([00-overview.md](00-overview.md), section 6.5, limit 10). The documentation shall state both.

### DAT-029 Anonymous volumes
**Tier:** Core
`starshift` shall offer no anonymous volume as storage. Where the image of an application service or task declares a volume path that no `volumes` entry covers (DAT-030), Docker creates an anonymous volume with the container; it belongs to that container and is removed with it, and the plan of a deployment shall warn, for each such path, that data written there is deleted with every replacement. What an image declares is read from the server, so the warning is given in the preflight phase once the server holds the image, and before anything is changed; a plan that is shown before the lock is taken does not hold it. The anonymous volumes that `starshift` attaches for provisioned files (DAT-037) and for secret files ([12-secrets.md](12-secrets.md), SCT-020) are removed with their container as well.

### DAT-030 Volume paths of the image of a stateful service
**Tier:** Release 1
A stateful service shall be refused, with exit class 4 and before anything changes, whenever an image that is about to become its image declares a volume path that no `volumes` entry of the definition covers: at its creation, at its update, at a return with `--previous`, and in `service start` and `service restart`, also for a service that is stopped on purpose. A path is covered only by an entry whose `target` equals it after normalisation; a mount at a parent directory or at a subdirectory does not cover it. The paths are read from the image at the digest that will be used, and the message names the image and each uncovered path. No option turns the check off. What an image declares is read from the server, so the check runs in the preflight phase once every targeted server holds its images, and one run names every service, server and path that it refuses; a plan that is shown before the lock is taken does not hold the result. The entries are those of the definition from which the container will be created, also where that is the record. A file system in memory (`tmpfs`) is no entry of `volumes` and covers no path. A service that is left as it is, because its container runs, is not checked, and its uncovered paths are not reported.
Why: an uncovered path would get an anonymous volume, which is removed with the container.

## 5. Provisioned files

### DAT-031 The `files` key
**Tier:** Release 1
A service or task may declare, under `files`, files that `starshift` places in its container: a list of maps with the keys of the table. A `source` file shall be copied byte for byte and is never executed or processed as a template; a `content` value is a configuration value, to which the substitution of [01-configuration.md](01-configuration.md) (CFG-017) applies and nothing else. A provisioned file shall hold no secret, because its content appears in release records and in the record of a stateful service, and a `content` value also in `config show`; a file with secret content is a secret file ([12-secrets.md](12-secrets.md), SCT-018). `config show` prints each `content` value and, for a `source` entry, its path; it does not read the `source` file ([01-configuration.md](01-configuration.md), CFG-036).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `source` | string | None | Path of a regular file, relative to the folder of the configuration file. Exactly one of `source` and `content` is required |
| `content` | string | None | The text of the file |
| `target` | string | Required | An absolute, normalised path of the file in the container |
| `mode` | string | `"0444"` | Three or four octal digits, as a quoted string |

```yaml
files:
  - source: config/postgresql.conf
    target: /etc/postgresql/postgresql.conf
  - content: |
      max_connections = ${PG_MAX_CONNECTIONS}
    target: /etc/postgresql/conf.d/tuning.conf
    mode: "0440"
```

### DAT-032 Placement before the start
**Tier:** Release 1
Provisioned files shall be placed in the file system of the container after it is created and before it is started, in the way secret files are delivered ([12-secrets.md](12-secrets.md), SCT-018). They are read on the operator machine once per operation. No provisioned file is written to a directory of the server for use by a container, and none is bind-mounted; outside containers only the records of DAT-038 hold the content. The process of the container never sees a partly written file; each container has its own copy, which survives restarts and is removed with the container. If a file cannot be placed, also because its `target` is a directory in the image, the container is not started and is removed. The outcome is that of a container that cannot be created: for an application service as [04-deployment-and-releases.md](04-deployment-and-releases.md) (REL-030, and REL-016 for a stop-first replacement) states, for the creation of a stateful service as DAT-007 states, and for its update as DAT-016 states when the placement fails in the trial and as DAT-017 states when it fails in the new container.

### DAT-033 Check of the destination
**Tier:** Release 1
Before the first provisioned file is copied into a created container, each destination shall be checked in that container, without running a program of the image. A violation fails the creation of the container as a failed placement does (DAT-032); the message names the service, the `target`, and the symbolic link with the path it points to or the mount that contains the destination. In an update the check fails in the trial, so that the running container is untouched (DAT-016). Secret files are checked in the same way ([12-secrets.md](12-secrets.md), SCT-019); the mechanism is in [design.md](../design/design.md), section 4.3, rule R3.
Why: Docker follows symbolic links when a file is copied into a container, so a link in the image could lead into a volume that a running container uses; validation cannot know what the image contains.

| Rule | Detail |
|---|---|
| No symbolic link | No component of the `target` path, the last included, is a symbolic link in the file system of the container |
| Not inside a mount | The destination lies in no volume, bind mount, `tmpfs` path, asset directory or volume path of the image. The volume of DAT-037 is the one exception |

### DAT-034 Mode and ownership of provisioned files
**Tier:** Release 1
A provisioned file shall have its declared `mode`, by default `0444`, and belong to the user and group that the container runs as: those of the service where it sets a user ([08-services.md](08-services.md), SVC-041), otherwise those of the image. Parent directories of `target` that the image does not have are created with mode `0755`; directories of the image are not changed. No key sets another user or group for a file.

### DAT-035 Validation of provisioned files
**Tier:** Release 1
Each condition of the table shall make the configuration invalid (exit class 3), with a message that names the service and the entry. Validation examines the kind, the real path and the size of each `source` file that exists, reads the content of none, executes none and contacts no server ([01-configuration.md](01-configuration.md), CFG-036); the content is read by a command that creates a container of the service from the configuration. A `source` that does not exist is a warning in the static stage ([01-configuration.md](01-configuration.md), CFG-038) and makes the configuration invalid only for a command that reads the file, which is every command that creates a container of the service from the configuration; that command ends in its validate phase. A command that creates containers from records needs no `source` file: `rollback`, `recover`, `service start`, `service restart`, `service update --previous` and the creation of a stateful service from its record.

| Invalid |
|---|
| A `source` that is absolute, or that exists and is not a regular file |
| A `source` whose real path, after symbolic links are resolved, lies outside the folder of the configuration file |
| A file larger than `256 KiB`, or files of one service that together exceed `1 MiB` |
| A `content` value that is not valid UTF-8 |
| A `target` that is not absolute, ends with `/`, or contains a `.` or `..` segment |
| Two entries of one service with the same `target` |
| A `target` equal to, or inside, the target of a volume or bind mount of the same service |
| A `target` inside `/run/secrets` |
| A `mode` that is not three or four octal digits in a quoted string |
| Both `source` and `content`, or neither |
| For a service with a read-only root file system: a `target` directly in `/` (DAT-037) |

### DAT-036 Changed files
**Tier:** Release 1
The content, target and mode of every provisioned file shall be part of the rendered definition of its service and of its definition hash ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-002). A changed file of an application service takes effect with the next deployment, which treats the service as changed also when its image is the same. A changed file of a stateful service is a pending change (DAT-009) and takes effect only with an update. A file in a running container is never changed.

### DAT-037 Provisioned files and a read-only root file system
**Tier:** Release 1
For a service whose root file system is read-only ([08-services.md](08-services.md), SVC-040), `starshift` shall attach an anonymous volume to the directory of each provisioned file, place the files in it and remove it with the container. The volume is created without the content of the image at that path, so that the directory holds only the provisioned files; the plan names each such directory. Before the files are placed, each such directory is checked in the created container as the image provides it: if the image has any entry in it, the creation is refused as in DAT-033, and the message names the directory and states that the provisioned files of such a service need a directory of their own. A directory that the image does not have, or has empty, passes.
Why: the volume would hide the files that the image has in that directory.

### DAT-038 Provisioned files in releases and rollbacks
**Tier:** Release 1
The content of the provisioned files of a release shall be part of its release record ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-004), so that a rollback places the files of that release without the source of the project at that version. The content of the files of a stateful service is kept in its own record (DAT-004), from which its container is created again. These records are the only copies outside containers, and the limits of DAT-035 bound their size. Secret files are not kept in records ([12-secrets.md](12-secrets.md), SCT-026).

## 6. Protection of data

### DAT-039 Only `volume remove` deletes a volume
**Tier:** Core
No command other than `volume remove` shall delete a volume that holds data of a service, and no command deletes or empties a bind mount source. `remove` keeps every managed volume, external volume and bind mount source and lists them in its plan as kept, and it removes a stateful service only when the command names it ([14-operations.md](14-operations.md), OPR-030, OPR-034). `starshift` never runs a prune operation of Docker. The documentation shall state what the prune commands of Docker do to volumes: named volumes are kept unless all volumes are selected explicitly, and anonymous volumes and stopped containers are removed.

| Storage | Deleted by |
|---|---|
| Managed volumes (DAT-022), asset volumes ([08-services.md](08-services.md), SVC-046) and the volumes of the ingress ([06-ingress.md](06-ingress.md), ING-006) | `volume remove` only. The files in an asset volume follow the retention of SVC-048 |
| External volumes (DAT-023) and bind mount sources (DAT-024) | No command, `volume remove` included |
| Anonymous volumes (DAT-029) | Every command that removes their container, together with it |

### DAT-040 The command `volume remove`
**Tier:** Release 1
`starshift volume remove <volume>...` shall delete the named volumes that `starshift` created for the project and environment, and do nothing else; `starshift volume remove --ingress` deletes the volumes of a removed ingress (DAT-043). Every volume is named by an argument: no option selects all volumes, and no pattern is matched. The command takes the lock on every server concerned, checks every named volume on each of them before it deletes anything (DAT-041), deletes nothing when one check refuses, and writes the deletion of each volume to the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025).

The steps are:

1. A name that DAT-041 refuses by the configuration alone is refused before a server is contacted.
2. Every targeted server is reached and read without a lock: with `--servers` the selected servers, otherwise every server of the environment. One that cannot be reached refuses the command. A volume belongs to the project and environment when it has the name that `starshift` gives it and carries both labels; a full Docker name is not the name of a volume here. A name has to match on at least one server; one that matches on none refuses the whole command.
3. The plan is shown and confirmed (DAT-042). `--dry-run` ends here: it asks nothing, takes no lock, writes no audit entry and runs no hook entry.
4. The lock is taken on every server that holds a named volume, on all of them or on none. A server that holds none is not locked, gets no audit entry and is reported as unchanged.
5. Everything is checked again under the lock. A volume whose labels are not those of the plan, `dev.starshift.operation` included, is another volume that was created under the same name, and refuses the command, as does a container that has appeared. A volume that is gone by then is reported as gone. A named volume that has appeared on a further server was not confirmed: it is reported and stays.
6. Only then the start entry of the audit log is appended. It names the volumes to be deleted on that server by their Docker names, and the end entry those that were deleted. A refused command leaves no entry.
7. The volumes are deleted one after another, server by server. A deletion cannot be undone, so the first error ends the work: nothing further is deleted on this server or on another.

After an error the message shall list for each server what was deleted, what was kept and what is not known, and the command that continues, with the names that are left. Running it completes the deletion.

```
starshift volume remove <volume>... [--servers <selection>] [--skip-hook <name>] [--yes] [--dry-run]
starshift volume remove --ingress [--servers <selection>] [--skip-hook <name>] [--yes] [--dry-run]
```

| Argument or option | Value | Default | Effect |
|---|---|---|---|
| `<volume>...` | One or more names | Required without `--ingress` | A managed volume by its name in the configuration, for example `pgdata`, also when it carries the labels of the project and environment and is no longer declared. The asset volume of a service as `<service>-assets`, also for a service that exists only in the recorded state of the server. The plan says of each volume that the configuration no longer declares |
| `--servers` | A selection ([02-servers-and-ssh.md](02-servers-and-ssh.md), HST-006) | Every server of the environment on which a named volume exists | Limits the command to the selected servers |
| `--ingress` | None | Off | Deletes the two volumes of the ingress instead (DAT-043) |
| `--skip-hook` | Name; may be repeated | None | Skips entries of `on-failure` and `finally`, the hook points of this command ([13-hooks.md](13-hooks.md), HKS-004, HKS-019) |
| `--yes` | None | Off | Confirms without a question; needed in a run that is not interactive |
| `--dry-run` | None | Off | Prints the plan and deletes nothing |

| Outcome | Exit class |
|---|---|
| Every named volume was deleted; `--dry-run` | 0 |
| Neither a volume name nor `--ingress`, or both | 2 |
| A name that matches no volume that `starshift` created for the project and environment on any server concerned; the message lists the volumes that exist | 4 |
| A refusal of DAT-041 or DAT-043, those under the lock included, a held lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-009), a missing confirmation, or a server that could not be reached or was lost before the start entry of the audit log | 4 |
| Nothing was deleted after a start entry was written or attempted: the start entry failed, a server became unreachable before a deletion was requested on any server, or the engine refused the first deletion, also because a container had appeared since the checks | 1 |
| Some volumes were deleted and others were not; a server became unreachable after a deletion was requested; the outcome of a deletion is unknown | 5 |

When the outcome of a deletion is unknown, the message shall warn against creating a volume of that name before the command was run again and answered: a deletion that is carried out late deletes a volume created meanwhile under the same name that no container uses ([00-overview.md](00-overview.md), section 6.5, limit 8).

### DAT-041 What `volume remove` refuses
**Tier:** Release 1
`volume remove` shall refuse each case of the table with exit class 4 and without deleting anything. A name that matches without the labels is never sufficient for a deletion.

An entry with `external: true` protects its volume under both names: the command refuses the `source` as written, and a name whose Docker name `<project>-<environment>-<name>` is the `source` of such an entry of a service or a task. This holds also when the volume carries the labels of the project and environment, as it does when a managed entry was changed to an external one. The list of existing volumes in the error for an unknown name leaves such a volume out.

| Case | The message states |
|---|---|
| The name, or the Docker name that it stands for, is that of an entry with `external: true` | External volumes are never deleted by `starshift`, and the entry as written |
| The name is a bind mount path | Bind mount sources are never deleted by `starshift` |
| The volume does not carry the complete labels of this project and environment | The volume was not created by `starshift` for this project and environment |
| A container, running or stopped, references the volume | The containers, and the command that removes them ([14-operations.md](14-operations.md), OPR-030) |

### DAT-042 Plan and confirmation of a deletion
**Tier:** Release 1
Before it deletes anything, `volume remove` shall print a plan with one line per volume and server: the Docker name of the volume, the server, the time the volume was created, the services and tasks of the configuration that declare it, and its size where Docker reports one. The time of creation is that of the label `dev.starshift.created` ([00-overview.md](00-overview.md), section 4.4); for a volume without the label the plan states "creation time not recorded", and never a time that Docker shows. A size that Docker does not report in time is stated as not reported and does not fail the command. Where the record of a stateful service on the server names the volume, the plan states beside it that the data of this service is lost. The plan states that the deletion cannot be undone and that `starshift` keeps no copy. In an interactive run the text `<project>-<environment>` must be typed; in a run that is not interactive `--yes` is required; anything else, the answer `yes` included, ends the command with exit class 4 and deletes nothing ([15-cli-and-output.md](15-cli-and-output.md), CLI-014). The question is asked before the lock is taken, and the checks of DAT-041 run again under the lock.

### DAT-043 Deleting the volumes of the ingress
**Tier:** Release 1
`starshift volume remove --ingress` shall delete the two volumes of the ingress ([00-overview.md](00-overview.md), section 4.1) on each selected server, by default every server of the environment; beyond that inventory it does not depend on the project and environment of the configuration. It refuses each case of the first table with exit class 4 and without deleting anything on any server. The exit classes are those of DAT-040.

| Case on a selected server | The message names |
|---|---|
| The ingress container exists, running or stopped | `starshift ingress remove`, the command to run first ([06-ingress.md](06-ingress.md), ING-046) |
| Another container references one of the two volumes | The container |
| One of the two volumes does not carry the label `dev.starshift.component` with the value `ingress`; a matching name is never sufficient | The volume |

| Subject | Rule |
|---|---|
| Lock and audit log | The server-wide lock ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-013) is taken on every selected server and the checks are repeated under it. The deletion of each volume is written to the audit log |
| Server without either volume | Reported as unchanged |
| Plan | The form of DAT-042. It states, as does the confirmation, that all certificates and private keys, the account keys of the certificate authority and the internal certificate authority of each server are destroyed, and that certificates are requested again when an ingress is set up there later |
| Confirmation | Asked before a lock is taken. In an interactive run the text `starshift-ingress` is typed; in a run that is not interactive `--yes` is required. Anything else ends the command with exit class 4 and deletes nothing |

## 7. One instance and the limits of responsibility

### DAT-044 One instance of a stateful service
**Tier:** Release 1
A stateful service shall not be created on a server while its container or its record exists on another server of the inventory, and `starshift` never moves, copies, replicates or synchronises a volume. Before a first creation (DAT-007), `deploy` and `service update` take the lock on every server of the inventory of the environment ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-008), also when `--servers` limits the operation, and look on each for a container and a record of the service. A server that left the inventory is not checked ([00-overview.md](00-overview.md), section 6.5, limit 5), which is why the plan marks a creation with a new, empty managed volume. The documentation shall describe the two procedures of the second table. The locks of the servers that the command does not target are taken together with those that it does, all or none, and are given up when the service is created; nothing is changed on such a server, and its audit log gets no entry. Each must pass the checks of a targeted server, except that of the registries, so a server of the inventory that was not set up refuses a first creation. A command that creates no stateful service for the first time neither contacts nor locks a further server.

| Found | Result |
|---|---|
| A container or a record of the service on another server, also a record that cannot be read or that states an unfinished removal | Exit class 4; the message names both servers and refers to the documented procedure |
| A server that cannot be reached or searched, or whose lock is held | Exit class 4; the message names the server. The service is never created on a check that could not be made |
| The service was there when the command read the server and is gone under its lock | Exit class 4, because the locks of the other servers are missing; running the command again takes them |
| Neither | The first creation proceeds; the plan states for each volume whether it exists on the server or is created empty |

| Procedure | Content |
|---|---|
| Moving a stateful service | Stop the service; back up its data with its own tools; restore the data into a volume on the new server; declare that volume, as external when it was created by hand; change the server of the service; remove the service from the former server with `remove`, which removes its container and record and keeps its volume; deploy; verify the data; only then delete the former volume with `volume remove` |
| A former server that is lost for good | It is removed from the inventory, after which `starshift` no longer sees it, and it must not be brought back with the service running |

### DAT-045 Limits of responsibility for data
**Tier:** Release 1
The documentation shall state the limits of the table.

| Subject | Limit |
|---|---|
| Backups | `starshift` creates, verifies and restores none. They are made with the tools of the service, for example from a `pre_update` entry or a task |
| Availability | `starshift` does not replicate data, does not fail over a stateful service and provides no availability during an update |
| Conversion | `starshift` converts no data between versions of a service. A change of major version follows the procedure of the vendor of the service; one documented pattern is a second stateful service with its own volume, filled by a task, to which a deployment switches the application |
| Rollback | A rollback of the application changes no data and no database schema |
| Encryption | Volumes, the data of containers and release records are stored unencrypted on the server |
| Loss of a server | A volume lives on one server. The loss of that server is the loss of the volume unless a backup exists elsewhere |
