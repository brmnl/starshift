# 00. Overview

This document defines what all other documents share: principles, concepts, names, labels, the lifecycle of a deployment, guarantees and limits, exit classes, and the lists of configuration keys and commands with their owning documents. It contains no requirements. Where it summarises a rule of another document, the requirement named beside the summary is the rule.

## 1. Purpose and principles

StarShift (`starshift`) is a command-line tool that builds container images, or takes images built elsewhere, and deploys them to one or more Linux servers over SSH. The servers need Docker Engine and an SSH server. HTTP and HTTPS traffic reaches services through one shared Caddy container per server, from an image that the project publishes: Caddy with one module of the project, the switch module.

`starshift` reaches a server only over SSH. It drives Docker through the Docker Engine API carried over that connection and uses fixed shell scripts for everything else.

Principles, in order of precedence:

1. **Simplicity.** A small configuration file and a small set of commands cover the common cases. Defaults are safe and visible.
2. **Maintainability.** Docker Engine, BuildKit, OpenSSH and Caddy do the work. `starshift` orchestrates them and adds no proxy, scheduler or control plane of its own.
3. **Security.** Defaults are secure. Reading or validating a configuration never executes a command from it. Security claims are limited to what can be tested.
4. **Reliability and recoverability.** A failed deployment leaves the previous release serving. Every changing command observes the server and continues from what it finds, so running it again after an interruption completes it.

Further commitments:

- No agent, daemon or helper program is installed on servers. Without `starshift`, everything it deployed keeps running and can be managed with standard Docker and Caddy commands.
- IPv4 and IPv6 are both supported, including servers reachable over IPv6 only.
- The same configuration and commands work from a workstation and from any CI system; no vendor-specific service is required.

## 2. How to read the specification

| Document | Content |
|---|---|
| [00-overview.md](00-overview.md) | This document |
| [01-configuration.md](01-configuration.md) | Configuration file, environments, validation; index of all keys |
| [02-servers-and-ssh.md](02-servers-and-ssh.md) | Inventory, selection of servers, SSH, host keys, server checks and setup |
| [03-build-and-images.md](03-build-and-images.md) | Versions; building, checking, publishing and delivering images |
| [04-deployment-and-releases.md](04-deployment-and-releases.md) | Releases, the plan, deployment, rollback, batches, outcomes |
| [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md) | Locks, interrupted runs, the audit log |
| [06-ingress.md](06-ingress.md) | Shared ingress, routing, traffic switch, maintenance mode |
| [07-tls-and-request-handling.md](07-tls-and-request-handling.md) | TLS, redirects, headers, authentication, limits and logs of the ingress |
| [08-services.md](08-services.md) | Service definition, readiness, resources, hardening, service commands |
| [09-stateful-services-and-storage.md](09-stateful-services-and-storage.md) | Stateful services, volumes, provisioned files, protection of data |
| [10-tasks-and-commands.md](10-tasks-and-commands.md) | Tasks, `run`, `exec` |
| [11-networking.md](11-networking.md) | Networks, names between services, published ports, address families |
| [12-secrets.md](12-secrets.md) | Secret sources, resolution, delivery, redaction |
| [13-hooks.md](13-hooks.md) | Hook entries and aliases |
| [14-operations.md](14-operations.md) | Status, logs, diagnosis, drift, removal, pruning; the model of findings |
| [15-cli-and-output.md](15-cli-and-output.md) | Conventions of all commands, output, precedence of exit classes; index of commands |
| [16-security.md](16-security.md) | Trust boundaries, privileges, what is and is not protected |
| [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) | Release artefacts, supported platforms and versions, compatibility |
| [18-deferred-and-excluded.md](18-deferred-and-excluded.md) | What is not part of Release 1; it has no requirements |

**Scope.** A document states what a user can observe, each rule once, in its owning document; other documents link to the requirement. How the engine achieves it is in `docs/design/`: [design.md](../design/design.md), [locking.md](../design/locking.md), [ingress.md](../design/ingress.md), the threat model and the security design in [threat-model.md](../design/threat-model.md), and the facts about external components in [assumptions.md](../design/assumptions.md).

**Requirements** have this form; a table directly below belongs to the requirement:

```
### ING-012 Short title
**Tier:** Core
One to four sentences with "shall", stating observable behaviour.
Why: one line, only where the reason is not obvious.
```

"Shall" states a mandatory requirement, "should" a recommendation, "may" a permitted option. Key, command and option names are normative; values in examples are not. Durations carry units (`30s`), sizes binary units (`20 MiB`).

**Tiers.** `Core`: needed for the first usable version. `Release 1`: part of Release 1, built after the core. What is outside Release 1 is listed in [18-deferred-and-excluded.md](18-deferred-and-excluded.md) and is no requirement.

**Identifiers.** A three-letter prefix and a three-digit number, from 001 in document order. The prefix names the document, so the tables of this overview give an identifier without a link.

| Prefix | Document | Prefix | Document | Prefix | Document |
|---|---|---|---|---|---|
| `CFG` | 01 | `TLS` | 07 | `HKS` | 13 |
| `HST` | 02 | `SVC` | 08 | `OPR` | 14 |
| `IMG` | 03 | `DAT` | 09 | `CLI` | 15 |
| `REL` | 04 | `TSK` | 10 | `SEC` | 16 |
| `STA` | 05 | `NET` | 11 | `DST` | 17 |
| `ING` | 06 | `SCT` | 12 | | |

**Test cases** are in `docs/cases/`, one file for each document that has requirements, under the same file name. A case carries the identifier of its requirement and a number, for example `ING-012-1`.

**Names.** The product is StarShift. Its command is `starshift`, which is also part of the names of the configuration file (`starshift.yaml`) and of the state directory (`/var/lib/starshift`). The prefix of its environment variables is `STARSHIFT_`. Its label namespace is `dev.starshift`.

## 3. Concepts

| Term | Meaning | Rule |
|---|---|---|
| Operator machine | The workstation or CI runner on which `starshift` runs. | DST-020 |
| Server | A Linux host of the inventory, reached over SSH, on which services run as containers. | HST-001 |
| Local registry | A temporary registry container on the operator machine, from which servers pull the images of a project that has no registry. | IMG-032, IMG-033 |
| Ingress | One Caddy container per server, shared by all projects, that terminates HTTP and HTTPS and forwards requests to services. | ING-001 |
| Project | One configuration file and what it describes. | CFG-014 |
| Environment | A named variant of a project, such as `staging`; without declared environments there is one, `default`. Project and environment together are the namespace of everything `starshift` creates. | CFG-023 |
| Service | A long-running container defined in the configuration, one per server on which it is placed. | SVC-001 |
| Application service | A service that a deployment replaces when its definition or image changed. The default kind. | SVC-001 |
| Stateful service | A service marked `stateful: true`, such as a database, on one server. A deployment creates it where missing and otherwise leaves it as it is. | DAT-001, DAT-002 |
| Record of a stateful service | Its authorised definition, from which its container is created, and the previous definition that the last update replaced. Only an explicit update changes it. | DAT-004 |
| Task | A container that runs a command to completion, such as a database migration. | TSK-001, TSK-004 |
| Route | A rule that directs requests for host names, and optionally path prefixes, to a port of a service. | ING-020 |
| Version | The identifier of a build of the source, by default the full Git commit identifier. | IMG-010 |
| Release | A version, the image digest and rendered definition of every application service, and the routes: one immutable, deployable unit. Deploying the same content again continues it under the same release identifier. | REL-001, REL-003 |
| Release record | What one deployment or rollback of a release did on one server, with the definitions it used and its status: `pending` from before the first change there, then `succeeded` or `failed`, which are final. | REL-004 to REL-006 |
| Current release | The release of the newest `succeeded` record on a server. | REL-006 |
| Operation | One invocation of `starshift` that changes state on servers. | STA-007 |
| Overlapping replacement | The new container is ready before the old one is retired: `replacement: overlap`, the default. The design calls it start-first. | SVC-023, REL-014, REL-015 |
| Stop-first replacement | The old container is retired before the new one is started, where two cannot run side by side: `replacement: stop-first`. | SVC-023, SVC-024, REL-016 |
| Batch | The servers that a deployment rolls out at the same time: `deploy.batch_size` servers, by default all. | REL-010, REL-027 |
| Traffic switch | The act that makes a new container the target of the routes of its service: the pointer file of the service is replaced, and the ingress is asked to load it. It is no change of the ingress configuration, and nothing is reloaded. | ING-030 |
| Switch module | The module of the project in the ingress. It admits every request to the current container of its service and counts the request until it has ended. | ING-049 |
| Admission | The moment at which the ingress chooses the container for a request. The request is served by that container alone. | ING-049 |
| Pointer file | A file on the server that holds the upstream alias of the current container of one service with a route, and nothing else. | ING-014 |
| Line | The series of images of the ingress whose switch module speaks one interface to `starshift`. A build of `starshift` states the lines that it supports. | ING-002 |
| Drain | The time, up to the drain timeout, in which a container taken out of the routes finishes its open requests. | ING-032 |
| Current container | The one container of a service on a server that counts: with a route, the container that the pointer file of the service names, to which the ingress admits requests; otherwise the container recorded for the service. A replacement changes it at one durable point. It need not run. `status` shows it with the role `current`. | OPR-014; [design.md](../design/design.md), 4.2 |
| Leftover | A container of a service that is neither current nor the successor the running command created, such as the new container of a run that died. It is never routed to or started, and the next command that handles the service removes it first. | STA-020, OPR-014 |
| Being replaced | A service past the point of no return of a stop-first replacement or stateful update, before a new container is current. Its routes answer 503. | OPR-003, ING-024 |
| Stopped on purpose | After `service stop`: the container is stopped and kept, so that its log stays readable, and stays current. Only `service start` starts the service again. | SVC-051 |
| Trial container | A container that a stateful update creates without the mounts of the service, never starts, and removes: a check that the new definition can be created. | DAT-014 |
| Kept log tail | The last 200 lines of the log of a container that failed or was removed as a leftover, stored on the server and named in the message. | OPR-028 |
| Interrupted run | A changing command that ended before it was complete. It shows as a `pending` release record without a lock holder, a leftover, a service being replaced, or a hook entry with unknown outcome. | STA-020 |
| Hook | A command of the user that `starshift` runs at a hook point. A hook point holds a list of hook entries. | HKS-001, HKS-002 |
| Gate | The record on the servers of each `pre-switch` entry of a release and each `pre_update` entry of a stateful update: started, completed, failed or skipped. A completed entry is not run again. A started entry whose outcome cannot be observed has an unknown outcome and is never run automatically. | HKS-015, STA-024 |
| Secret | A named sensitive value, resolved on the operator machine from a declared source when needed. | SCT-001, SCT-011 |
| State directory | `/var/lib/starshift` on each server: all that `starshift` remembers outside Docker (release records, records of services, gates, kept log tails, the audit log, the ingress configuration with the pointer files, lock files). It holds no secret value that `starshift` resolved; a kept log tail holds what the container printed ([12-secrets.md](12-secrets.md), SCT-023). | STA-001 |
| Lock | The mutual exclusion that prevents two operations from changing the same project and environment on a server at once. "The lock" without qualification means this lock. A held lock refuses a command at once and names the holder. | STA-008, STA-009 |
| Server-wide lock | The mutual exclusion for changes to the shared ingress of a server. | STA-013 |
| Freeze | A mark on the lock, or on a whole server, that refuses every command that takes a lock until it is lifted. It stops nothing that runs. | STA-017 |
| Drift | A difference between the records of `starshift` and what it observes, made outside `starshift`. It is reported, never corrected automatically. | OPR-010, OPR-013 |
| Finding | The result of a check, with an identifier, a result and a severity. | OPR-023 |

## 4. Naming and labels

Names are predictable, so that a person finds everything with standard tools. `starshift` finds its objects by label and never parses a name.

### 4.1 On a server

| Object | Name | Rule |
|---|---|---|
| Container of an application service | `<project>-<environment>-<service>-<release>-<suffix>`; no length limit | SVC-012 |
| Container of a stateful service | `<project>-<environment>-<service>` | DAT-007 |
| Trial container | `<project>-<environment>-<service>.next` | DAT-014 |
| Task container, also of a hook entry with `in: release` | `<project>-<environment>-<service>-task-<run>` | TSK-004, TSK-020 |
| Upstream alias of a container with a route, on its ingress network: the only name by which the ingress addresses a container | Application service: `<service>-<release>-<suffix>`. Stateful service: `<service>-<suffix>`. At most 63 characters | NET-012 |
| Names by which other containers reach a service | `<service>` and the entries of `network.aliases` on the default network; `<project>-<environment>-<service>` on an external network | NET-011, NET-023, NET-024 |
| Host name of a service container | `<service>`, unless `hostname` sets another | SVC-013 |
| Default network of a project and environment | `<project>-<environment>-default` | NET-001 |
| Ingress network of a project and environment | `<project>-<environment>-ingress` | NET-001 |
| Volume declared by a service | `<project>-<environment>-<volume>` | DAT-022 |
| Asset volume of a service | `<project>-<environment>-<service>-assets` | SVC-046 |
| Ingress container | `starshift-ingress` | ING-001 |
| Helper container of the ingress, short-lived | `starshift-ingress-helper` | ING-001 |
| Volumes of the ingress | `starshift-ingress-data`, `starshift-ingress-config` | ING-006 |
| Image of the ingress | `ghcr.io/brmnl/starshift-ingress`, run by the digest that the server records; a tag `line-<n>` names the newest image of a line | ING-002, DST-043 |
| Pointer file of a service with a route | `upstreams/<project>-<environment>/<service>` below `/var/lib/starshift/ingress`; layout in [ingress.md](../design/ingress.md), section 2 | ING-014 |
| Edge network of the ingress | `starshift-edge` | NET-001 |
| State directory | `/var/lib/starshift`; layout in [design.md](../design/design.md), section 3.1 | STA-001 |
| Image pulled from the local registry | `127.0.0.1:<port>/<image>@sha256:<digest>`, with the stable tag `starshift.invalid/<project>-<environment>/<image>:<version>`, or with `:sha256-<hex>` in place of `:<version>` where that tag already names another image (IMG-035); `<port>` is `registry.transfer.port` | IMG-032, IMG-035 |

No name of a project, environment or service contains a dot, and each has at most 32 characters.

### 4.2 On the operator machine

| Object | Name | Rule |
|---|---|---|
| Configuration file | `starshift.yaml` or `starshift.yml` in the project root, or the same with `.tmpl` for a template | CFG-001 |
| Folder of `starshift` in the project root | `.starshift/`, with `known_hosts`, its lock file `trust.lock`, and `engines` | CFG-004 |
| Container of the local registry | `starshift-transfer-<operation>` | IMG-033 |
| Environment variables read or given by `starshift` | `STARSHIFT_<NAME>` | CLI-010, HKS-007, SVC-007 |

### 4.3 Identifiers

| Identifier | Form | Rule |
|---|---|---|
| Release identifier, `<release>` | `YYYYMMDD-HHMMSS-<8 hexadecimal characters of the manifest hash>`, in UTC, for example `20261229-143015-3f9a1c2b` | REL-001 |
| Suffix, `<suffix>` | 4 lower-case letters and digits, new for every container created | NET-012 |
| Operation identifier, `<operation>` | 32 lower-case hexadecimal characters | STA-007 |
| Run identifier of a task, `<run>` | 12 lower-case hexadecimal characters | TSK-004 |
| Finding identifier | `<area>.<condition>`, lower case, for example `name.collision` | OPR-023 |

### 4.4 Labels

Every container, network and volume that `starshift` creates for a project and environment carries:

| Label | Value |
|---|---|
| `dev.starshift.project` | Project name |
| `dev.starshift.environment` | Environment name |
| `dev.starshift.service` | Service name, where applicable |
| `dev.starshift.release` | Identifier of the release that created the object, where applicable (REL-007) |
| `dev.starshift.config-hash` | The definition hash of the container: the hash of the rendered definition it was created from (REL-002). On a network or volume, the hash of its definition; for a managed volume this is its Docker name, the driver `local` and no driver options (DAT-022) |
| `dev.starshift.operation` | Identifier of the operation that created the object |
| `dev.starshift.task` | Task containers only: the task name, or `-` for an ad hoc command and for a hook entry with `in: release` |
| `dev.starshift.run` | Task containers only: the run identifier |
| `dev.starshift.created` | Managed volumes and asset volumes only: the time at which `starshift` created the volume, by the clock of the server, in RFC 3339 and UTC. Docker itself records no such time: the one that it shows for a volume changes with the directory of the volume |

The labels of a volume cannot be changed after its creation. A volume that was created without `dev.starshift.created`, for example by an earlier version, therefore never gets it, and its absence is no difference to the configuration and no finding of any command. The same holds for `dev.starshift.config-hash` of a volume: no command compares it, and a volume without it, or with another hash, belongs to the project and environment when it carries the labels of both.

A label that does not apply to an object is absent from it and is never set with an empty value (SEC-022).

The shared ingress objects belong to no project. They carry `dev.starshift.component`, `dev.starshift.config-hash` and `dev.starshift.operation`, and no project or environment label. `dev.starshift.component` is `ingress` on the ingress container, the edge network and the volumes of the ingress (ING-008), and `ingress-helper` on the helper container.

Labels in the `dev.starshift.` namespace are reserved; a configuration that sets one is invalid (SVC-014). An object that has a needed name without the labels is never taken over: the finding is `name.collision` (OPR-023).

## 5. The lifecycle of a deployment

`deploy` runs these phases in order (REL-012). Other documents refer to them by these names.

| Phase | What happens |
|---|---|
| **validate** | The configuration is loaded, rendered if it is a template, and validated (CFG-035). Nothing outside the operator machine is contacted. |
| **build** | The image is built into the local image store of the operator machine (IMG-023). |
| **check** | The `post-build` hooks check the local image. If one fails, nothing is published (IMG-024). |
| **publish** | The image is pushed to the registry with its version tag; an existing tag is never moved (IMG-025). A project without a registry pushes to the local registry, which then accepts no further push (IMG-033). |
| **lock** | The lock is taken on every targeted server (STA-009). |
| **preflight** | Servers are observed and checked, the plan is computed (REL-013), every targeted server pulls the images by digest (IMG-042), and the secrets are resolved (SCT-013). No running service has been touched. |
| **prepare** | The `pending` release record is written on each server before the first change there (REL-005). Networks are created where missing (NET-002), the ingress on a server that needs one and has none (ING-012), and missing stateful services (DAT-007); stateful services named with `--update-stateful` are updated (DAT-010); asset files are copied (SVC-046). |
| **rollout** | The `pre-switch` hooks run before the first container of an application service of the new release is started on any server; each entry is recorded in the gate, so that a completed entry is not repeated (HKS-015). Servers are then rolled out in batches of `deploy.batch_size`, formed in an order that respects the dependencies between services. The servers of one batch are processed at the same time; `deploy.batch_pause` is the pause between batches (REL-027). On each server the services are replaced one after another (REL-017), or at the same time with `deploy.parallel_services: true` (REL-018); the release is then recorded as `succeeded` there. |
| **finalise** | Release records (REL-008), images (IMG-044), asset files (SVC-048), kept log tails (OPR-028) and task containers (TSK-017) beyond the retention limits are removed, and the lock is released. |

`deploy --version` with an existing version skips build, check and publish (IMG-028). `rollback` deploys a release that succeeded earlier from its record: it runs the phases from lock to finalise and no `pre-switch` entry (REL-038). When a service fails on a server, no further service is handled there, the other servers of the batch run to their end, and no later batch starts (REL-028, REL-030).

Hook points, in the order they can occur:

| Hook point | When | Lock held |
|---|---|---|
| `pre-build` | After validation, before the build | No |
| `post-build` | After the build, before the image is published | No |
| `pre-deploy` | After preflight, before anything on a server changes | Yes |
| `pre-switch` | After `pre-deploy`, before the first container of an application service of the new release is started on any server; once per release | Yes |
| `pre-batch` | Before each batch of servers | Yes |
| `post-batch` | After each batch of servers, also when a server of the batch failed | Yes |
| `post-deploy` | After finalise, when the outcome is `succeeded` or `unchanged` | No |
| `on-failure` | After finalise, after every other outcome | No |
| `finally` | Last of all, whatever the outcome | No |

Hook point names use hyphens. `pre_update`, a key of a stateful service, holds entries of the same form and is not a hook point (DAT-015). HKS-004 states which command runs which hook point: `on-failure` and `finally` run for every command that starts an operation, except `run` and `exec`, which run none; `recover --resume` runs the hook points of the deployment it continues, and `recover --abort` those of a rollback.

## 6. Guarantees and limits

### 6.1 Replacement of a routed HTTP service

When an application service with a route is replaced with overlap (REL-014, ING-030 to ING-033):

- a route points only to a container that has passed its readiness check;
- requests in progress on the old container may finish, up to the drain timeout;
- every request is served entirely by the old release or entirely by the new one;
- the ingress listens throughout and accepts new requests; only a change of the ingress configuration, which a traffic switch is not, can fail a request that the ingress accepted and has not yet admitted to a container (section 6.2; ING-035, limit 2);
- if the new container does not become ready, the old container keeps serving untouched, and the new container is removed and its log tail kept.

The guarantee covers a request from the moment at which the ingress admits it to a container (ING-049). A traffic switch reloads nothing, so every request is admitted to the old or to the new container.

### 6.2 What the guarantee does not cover

- Requests and long-lived connections still open on the old container when the drain timeout expires: they are cut.
- A request that the ingress accepted and has not yet admitted to a container when the ingress configuration is changed, for example by an added route or by maintenance mode: it can fail (ING-035). A traffic switch is no such change.
- WebSocket connections through the ingress of the server, of any project: every change of the ingress configuration closes them after `ingress.stream_close_delay`, by default at once, and clients reconnect (ING-034). A traffic switch closes none; the WebSocket connections of the replaced service end with its old container.
- Services that publish a fixed port, stateful services and every service replaced stop-first: their routes answer 503 until the new container is current (REL-016, ING-024).
- Traffic between services that does not pass through the ingress (NET-014).
- Replacement of the ingress container: nothing listens from the stop of the old container until the new one listens (ING-044).
- Failure of a server, lack of capacity to run two containers side by side, and a release that fails after it has passed its readiness check.

ING-035 states the limits that concern the ingress, and ING-036 the test that every published image of the ingress passes: no request fails at a traffic switch in it.

### 6.3 What is never done automatically

`starshift` does not:

- update or restart a stateful service during an ordinary deployment, or continue an interrupted or failed update of one (DAT-008, DAT-018);
- delete a volume other than through `volume remove`, or delete an external volume at all (DAT-039);
- change data or database schemas, or revert data on rollback (DAT-045, REL-040);
- start a service that was stopped on purpose (SVC-051), or start any container a second time (SVC-025);
- run a hook entry whose outcome is unknown (HKS-015);
- revert services already made current when a later service fails (REL-030);
- repair an ingress that does not run during a project operation (ING-001), or repair an unreadable state file silently (STA-005);
- replace the image of an ingress because a newer one exists (ING-002, ING-042);
- move an existing image tag (IMG-025), or create or manage a builder (IMG-016);
- change firewall rules (NET-033) or the configuration of the Docker daemon (HST-049), or correct drift (OPR-013).

### 6.4 After an interrupted run

Nothing records how far a run came, and an interrupted run refuses no command (STA-020). Running the same command again completes the run (STA-021); `rollback <release>` leads to an earlier release in the same way. `status` and `recover` report what was left (OPR-004, STA-022). `recover --resume` continues towards the `pending` release as `deploy` would, and `recover --abort` returns to the current release as `rollback` would; each runs the hook points of the command it stands for, and never a `pre-switch` entry that is recorded as completed (STA-023).

| The run ended | Left on the server | What to do |
|---|---|---|
| Before the current container of a service changed | The current container, untouched and serving; perhaps a leftover | Run the command again, or `recover` |
| After the current container changed | The new container, serving; perhaps the former one as a leftover | Run the command again; it removes the leftover |
| After a point of no return, before a new container was current | A service that is being replaced | Run the command again, `rollback` or `recover`; for a stateful service only `service update <service>`, `service update <service> --previous` or `service start` (DAT-018) |
| While a `pre-switch` or `pre_update` entry ran | Perhaps an entry with unknown outcome, which refuses `deploy`, `rollback`, `service update` and `remove` | `recover --hooks completed` or `recover --hooks rerun` (STA-024) |
| During `run` | A task that may have run once and may still run | `run --status`, `run --wait`, `run --cancel` (TSK-018) |

Every other changing command is run again and observes what is left.

After `starshift` is killed or the connection is lost, the lock is normally free within about `35s`; this is not guaranteed, and no waiting time follows (STA-011). A missing or unreadable record refuses the commands that need it; the message names the file and the repair (STA-005). On the first interrupt or termination signal no further service or batch begins and the service in hand is brought to a defined end; a second signal ends the process (CLI-032, CLI-033).

### 6.5 Accepted limits

1. A run that died after a traffic switch leaves the former container to the next run, which drains and retires it; it runs until then (ING-035).
2. A new container that a run started before it died runs until the next run removes it; a service without a route has two instances for that time (STA-020).
3. After a change of the ingress configuration with unknown outcome, which a traffic switch never is, the next command that uses the ingress of that server replaces the ingress container, also when the change had completed: requests to all projects there are refused for some seconds, and open requests are cut (ING-018).
4. The gate is recorded only on the servers a run targets: a later run that targets only other servers may run `pre-switch` entries a second time, and its plan warns (HKS-015).
5. A second instance of a stateful service is looked for only on the servers of the inventory, all of which must be reachable for its first creation; a server that left the inventory is not checked (DAT-044).
6. The locks bind invocations of `starshift` only, and `exec`, `server exec` and `server shell` take no lock: what is changed through them or outside `starshift` is drift (STA-015, STA-008).
7. Processes started by `exec`, and tasks whose `run` lost its connection, keep running on the server (TSK-026, TSK-018).
8. The deletion of an interrupted `volume remove`, which ends with exit class 5, can be carried out late; it then deletes a volume created meanwhile under the same name that no container uses (DAT-040).
9. An acknowledged change is not durable across a power failure of the server: afterwards a removed container can exist again or a new one be missing, and `status` shows it until a run corrects it.
10. The check for another writer to a volume looks at the containers of every project on the server, and it is made under the lock of one project: two projects that declare the same external volume and are deployed at the same moment are not excluded from each other (DAT-028).
11. `prune` and retention delete images only on a server with the containerd image store (IMG-044, OPR-036).
12. An image for several platforms at once, or with an attestation, needs the containerd image store on the operator machine (IMG-019).
13. Delivery through the local registry needs remote forwarding on the SSH server, a Docker Engine on both sides that accepts a registry on `127.0.0.1`, and a connection that lasts for the whole pull; during the pull the forwarded port is open to every local user of the server (IMG-034, IMG-036, IMG-039).

The numbers of this list are permanent, and a reference to one of them names this section. The design keeps a list of its own, with numbers of its own, for the limits that follow from its mechanisms ([design.md](../design/design.md), section 11); that list names for each of its limits the number here.

## 7. Exit classes

| Code | Class |
|---|---|
| 0 | Success, including "nothing needed to change" |
| 1 | Failed; what is being served afterwards is what was served before |
| 2 | Usage error |
| 3 | Invalid configuration, including a configuration file that cannot be found |
| 4 | Refused before any change outside the operator machine was attempted, because a precondition is not met: for example a held lock, a freeze, a missing confirmation, an unreachable server or a hook entry with unknown outcome |
| 5 | Partial or unknown state: targeted servers were left on different releases, a service is left without a container, a server or its lock was lost after the first change there, or a stateful service was changed and a later step failed. `status` shows the details |
| 6 | The change is complete on every targeted server, and a later step failed |
| 7 | A command whose purpose is to check or to report state ran to its end and found a problem |
| 130, 143 | Interrupted by a signal: 130 after SIGINT, 143 after SIGTERM or SIGHUP |

`run` and `exec` end with the exit status of the command they ran when that command ran to its end (TSK-012, TSK-021). CLI-028 states where each class applies, and CLI-029 which class wins where several apply.

Outcome names, the same in every output; "not known" is always `unknown`:

| Outcome of a server (REL-034) | Meaning |
|---|---|
| `succeeded` | Every selected service was brought to the release |
| `unchanged` | The plan held no change |
| `failed` | A service failed before any service was made current with the release; what served before serves |
| `partial` | A service failed after one or more services were made current with the release, or a service is left being replaced |
| `not_started` | The run ended before it handled a service of the server |
| `unknown` | The connection or the lock was lost after the first change |

| Outcome of a service (REL-004) | Meaning |
|---|---|
| `done` | The action of the plan was carried out |
| `failed` | The action failed |
| `not_started` | The run ended before the service was handled |
| `stopped` | The service is stopped on purpose; no container was created |
| `unknown` | The connection or the lock was lost while the service was handled. Only the output of a command states it; a release record holds no such result |

A task has the outcomes `exited`, `timed_out`, `cancelled`, `failed_to_start` and `unknown` (TSK-010). The states and roles that `status` shows are defined in OPR-002, OPR-003 and OPR-014.

## 8. Configuration at a glance

The configuration is one YAML file. Key names use lower case with underscores; hook point names and the option names of Docker logging drivers are the stated exceptions. CFG-047 is the index of all keys.

| Top-level key | Content | Owner |
|---|---|---|
| `version` | Version of the configuration format | [01](01-configuration.md), CFG-011 |
| `minimum_tool_version` | Lowest version of `starshift` that may read the file | [01](01-configuration.md), CFG-012 |
| `project` | Project name | [01](01-configuration.md), CFG-014 |
| `image` | Repository of the project image | [03](03-build-and-images.md), IMG-001 |
| `registry` | Registry address and credentials; `registry.transfer` for the local registry; `registry.verify` for signatures | [03](03-build-and-images.md), IMG-002, IMG-003, IMG-032, IMG-040 |
| `build` | Build settings | [03](03-build-and-images.md), IMG-012 to IMG-021 |
| `servers` | Inventory | [02](02-servers-and-ssh.md), HST-001, HST-002, HST-020 |
| `secrets` | Secret sources | [12](12-secrets.md), SCT-001 |
| `services` | Services | [08](08-services.md), SVC-001, SVC-003, and the table below |
| `tasks` | Named tasks | [10](10-tasks-and-commands.md), TSK-001 |
| `hooks` | Hook entries per hook point | [13](13-hooks.md), HKS-001, HKS-002 |
| `aliases` | Command aliases | [13](13-hooks.md), HKS-025 |
| `ingress` | Settings of the shared ingress. `ingress.image` fixes its image; without the key the image follows the supported line | [06](06-ingress.md), ING-002, ING-010, ING-013; `acme`, `trusted_proxies`, `timeouts`, `max_header_size`, `access_log`, `log_max_size`, `log_max_files`, `metrics`: [07](07-tls-and-request-handling.md), TLS-004 to TLS-031 |
| `deploy` | Rollout settings and shared timeouts | [04](04-deployment-and-releases.md), REL-009, REL-010 |
| `environments` | Overrides per environment | [01](01-configuration.md), CFG-023, CFG-025, CFG-026 |
| `x-<name>` | Extension keys, accepted and ignored | [01](01-configuration.md), CFG-010 |

Keys of a service, each with one meaning everywhere:

| Key | Meaning | Owner |
|---|---|---|
| `enabled` | Whether the service is part of the selected environment | [01](01-configuration.md), CFG-028 |
| `image`, `build` | Image of the service, if it differs from the project image | [03](03-build-and-images.md), IMG-005, IMG-006 |
| `command`, `entrypoint`, `working_dir` | Process to run | [08](08-services.md), SVC-004 |
| `environment`, `server_environment` | Environment variables, and those that differ per server | [08](08-services.md), SVC-005, SVC-006 |
| `secrets` | Secrets delivered as files | [12](12-secrets.md), SCT-017 |
| `port` | Port the service listens on inside the container | [08](08-services.md), SVC-008 |
| `servers` | Servers the service runs on | [08](08-services.md), SVC-009 |
| `hostname`, `labels` | Host name and labels of the container | [08](08-services.md), SVC-013, SVC-014 |
| `routes` | Routes from the ingress to the service | [06](06-ingress.md), ING-020; TLS, access and request handling of a route: [07](07-tls-and-request-handling.md), TLS-001 to TLS-029 |
| `health` | Readiness check, including `health.readiness_timeout` | [08](08-services.md), SVC-016 to SVC-020 |
| `replacement` | Replacement mode: `overlap` (default) or `stop-first` | [08](08-services.md), SVC-023; the sequences: [04](04-deployment-and-releases.md), REL-014 to REL-016 |
| `stop_signal`, `stop_timeout` | How the container is stopped | [08](08-services.md), SVC-026 |
| `drain_timeout` | Drain timeout of a routed service | [06](06-ingress.md), ING-032 |
| `init`, `restart` | Init process; restart policy | [08](08-services.md), SVC-027, SVC-028 |
| `needs` | Services this service depends on | [08](08-services.md), SVC-030 |
| `logging` | Log driver and its options | [08](08-services.md), SVC-035 |
| `mem_limit`, `cpus` | Resource limits | [08](08-services.md), SVC-036 |
| `no_new_privileges`, `pids_limit`, `cap_drop`, `cap_add`, `read_only`, `tmpfs`, `user`, `exceptions`, `privileged`, `pid` | Safety settings | [08](08-services.md), SVC-038 to SVC-042 |
| `assets` | Asset folder kept across releases | [08](08-services.md), SVC-045 |
| `stateful` | Marks a stateful service | [09](09-stateful-services-and-storage.md), DAT-001 |
| `pre_update` | Entries run before a stateful service is updated | [09](09-stateful-services-and-storage.md), DAT-015 |
| `volumes`, `files` | Storage and provisioned files | [09](09-stateful-services-and-storage.md), DAT-021, DAT-031 |
| `publish`, `network` | Published ports; aliases and external networks | [11](11-networking.md), NET-017, NET-023, NET-024 |

Shared defaults. A value on a service takes precedence over the project-wide value under `deploy`.

| Setting | Default | Rule |
|---|---|---|
| Readiness timeout | `30s`; project-wide `deploy.readiness_timeout`, per service `health.readiness_timeout` | REL-009, SVC-020 |
| Drain timeout | `30s`; project-wide `deploy.drain_timeout`, per service `drain_timeout` | REL-009, ING-032 |
| Stop timeout | `30s`; project-wide `deploy.stop_timeout`, per service `stop_timeout` | REL-009, SVC-026 |
| Releases kept for rollback | 5 previous succeeded releases (`deploy.keep_releases`) | REL-008, REL-009 |
| Batch size | `100%`: all servers at the same time (`deploy.batch_size`, an integer or a percentage) | REL-010 |
| Pause between batches | `0s` (`deploy.batch_pause`) | REL-010 |
| Services on one server | One after another (`deploy.parallel_services: false`) | REL-010 |
| Replacement mode | `overlap` (`replacement`) | SVC-023 |
| Lock wait | None: a held lock refuses at once; `--lock-wait <duration>` retries | STA-010 |
| Restart policy of services | `unless-stopped` | SVC-028 |
| Restart policy of tasks | `no`: a task never restarts | TSK-002 |

## 9. Commands at a glance

Command names are normative. [15-cli-and-output.md](15-cli-and-output.md) defines the syntax, the global options and the output of all commands (CLI-001, CLI-006); CLI-042 is their index. Servers and services are selected only with `--servers` and `--services` (HST-006, CLI-007); a command that acts on exactly one service takes its name as an argument. There is no plan command.

| Command | Purpose | Owner |
|---|---|---|
| `init` | Create a starter configuration | [01](01-configuration.md), CFG-040 |
| `config validate`, `config render`, `config show`, `config schema` | Check, render and display the configuration; print the schema of the format | [01](01-configuration.md), CFG-041, CFG-042, CFG-043, CFG-046 |
| `server check`, `server setup`, `server trust` | Check a server; show the steps that prepare it and, with `--apply`, run them; record its host key | [02](02-servers-and-ssh.md), HST-043, HST-045, HST-029 |
| `server exec`, `server shell` | Run a command or open a shell on a server | [02](02-servers-and-ssh.md), HST-050, HST-051 |
| `build` | Build, check and publish an image | [03](03-build-and-images.md), IMG-022 |
| `deploy` | Deploy a version, building it first unless `--version` names an existing one. `--dry-run` shows the plan against the observed servers, `--dry-run --offline` without contacting one | [04](04-deployment-and-releases.md), REL-011 |
| `rollback` | Return to a release that succeeded earlier | [04](04-deployment-and-releases.md), REL-038 |
| `releases` | List releases | [04](04-deployment-and-releases.md), REL-041 |
| `recover` | Report what an interrupted run left; continue it (`--resume`), return to the current release (`--abort`), settle hook entries with unknown outcome (`--hooks completed`, `--hooks rerun`) | [05](05-state-locking-and-recovery.md), STA-022 to STA-024 |
| `lock status`, `lock freeze`, `lock unfreeze`, `lock evict` | Show the locks; set and lift a freeze; make a holder give up a lock. `lock status` always shows both locks of a server; for the other three, `--server-wide` selects the server-wide lock | [05](05-state-locking-and-recovery.md), STA-016, STA-017, STA-018, STA-019 |
| `audit` | Show the audit log | [05](05-state-locking-and-recovery.md), STA-028 |
| `ingress status`, `ingress setup`, `ingress upgrade`, `ingress logs`, `ingress remove` | Inspect the shared ingress; create or repair it and apply its settings; replace its image; read its log; remove an unused ingress, keeping its volumes | [06](06-ingress.md), ING-040, ING-041, ING-042, ING-045, ING-046 |
| `maintenance on`, `maintenance off` | Make the routes of a service answer 503 with a message, and end that | [06](06-ingress.md), ING-037, ING-038 |
| `ingress hash-password` | Produce a password hash for basic authentication, on the operator machine | [07](07-tls-and-request-handling.md), TLS-020 |
| `service start`, `service stop`, `service restart` | Bring a service to running with a new container; stop a service and keep its container; replace the container by a new one of the same definition | [08](08-services.md), SVC-053, SVC-052, SVC-054 |
| `service update` | Apply the configured definition to a stateful service; `--previous` returns to the previous definition | [09](09-stateful-services-and-storage.md), DAT-011 |
| `volume remove` | Delete named volumes that `starshift` created for the project and environment or, with `--ingress`, the volumes of a removed ingress. The only command that deletes a volume | [09](09-stateful-services-and-storage.md), DAT-040, DAT-043 |
| `run` | Run a named task, or a command in a new container of a service | [10](10-tasks-and-commands.md), TSK-005 |
| `exec` | Run a command in the current container of a service | [10](10-tasks-and-commands.md), TSK-021 |
| `secrets check` | Check that secrets can be resolved, without printing them; `--show-command-output` shows on a terminal the error output of a secret command that failed | [12](12-secrets.md), SCT-031 |
| `status` | Show the state of a project and environment | [14](14-operations.md), OPR-001 |
| `logs` | Show container logs | [14](14-operations.md), OPR-016 |
| `doctor` | Diagnose the operator machine, the configuration and the servers | [14](14-operations.md), OPR-023 |
| `remove` | Remove what was deployed, keeping every volume; a stateful service only when named | [14](14-operations.md), OPR-030 |
| `prune` | Delete what is no longer needed | [14](14-operations.md), OPR-036 |
| `version`, `completion` | Version information; completion scripts for Bash, Zsh and Fish | [15](15-cli-and-output.md), CLI-041, CLI-039 |

A name declared under `aliases` expands to one command line of `starshift` (HKS-025); `help` is no command (CLI-002).

The static commands `init`, `config validate`, `config render`, `config show`, `config schema`, `ingress hash-password`, `version` and `completion`, and the help of every command, never contact a server, never resolve a secret and never run a hook (SEC-010).

## 10. Requirements of the environment

| Where | Requirement | Rule |
|---|---|---|
| Operator machine | Linux on amd64 or arm64, or macOS on arm64 from the major version that the hosted runner `macos-latest` of GitHub runs | DST-020 |
| Operator machine | OpenSSH client 8.9 or later, for every command that contacts a server | HST-009, DST-017 |
| Operator machine | Docker with Buildx, only for building images and for delivery through the local registry | DST-017, IMG-046 |
| Operator machine | Git, only where the source or the version is taken from Git | DST-017, IMG-010 |
| Operator machine | cosign, optional: where it is installed, the signature of the image of the ingress is verified before an ingress is created or upgraded | ING-002 |
| Server | Linux on amd64 or arm64, with an SSH server that permits 8 sessions per connection | DST-019, HST-037 |
| Server | Docker Engine 29.8.2 or later, from any package source, not in rootless mode; an older engine is refused | HST-033, DST-021 |
| Server | Bash 4.0 or later, `flock` of util-linux, `sync` of GNU coreutils 8.24 or later or of the core utilities that a Tier 1 distribution ships in their place | HST-037 |
| Server | The state directory on a local file system | STA-002 |
| Server | Where a service has a route: access of the Docker daemon to `ghcr.io`, the registry of the image of the ingress, unless the configuration fixes an image from another registry | ING-002, ING-003, DST-043 |
| Server | The account is a member of the group of the Docker socket, which gives it root-level privileges on the server | HST-005, SEC-005 |

`server setup` prepares the state directory and, on a Tier 1 distribution without Docker Engine, installs the engine from Docker's package repository (HST-045, HST-047); `server check` verifies a server (HST-043, HST-044). DST-017 lists the prerequisites of each operation, and DST-019 to DST-021 the supported platforms and versions.
