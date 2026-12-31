# 0002. Implementation and tests

## Goal

This plan states how the Core tier of the specification is built and tested: the order of the work, the test levels, how fault-injection tests interrupt an operation at every step boundary, and the milestones and issues. It is step 2 of [plan 0001](0001-first-release.md) and guides its step 5.

Not part of this plan: the threat model and the security design (step 3 of plan 0001), the decision records for the decisions that the design already contains (step 4), and the detailed order of the Release 1 tier, which is added to this plan when the Core tier nears its end.

## Rules of the order

1. **Every milestone ends with something that runs end to end.** A milestone is complete when its requirements have left the list `internal/tools/speccheck/pending.txt` or are marked `partial` for a stated reason.
2. **Risk comes first.** What depends on the behaviour of an external component is tried as soon as its prerequisites exist. The measurement of the traffic switch is therefore a task of its own, before the ingress is built (see "Early measurement of the traffic switch").
3. **Facts before code.** A requirement that relies on a fact with an open point in [docs/design/assumptions.md](../design/assumptions.md) is implemented after the point is settled (see "Open points of the assumptions").
4. **The planner stays pure.** What a run will do is computed from the configuration and the observed state without input or output, so that it is tested with tables and no server.
5. **A requirement is assigned to the milestone that completes it.** Parts of it may exist earlier; it stays `partial` in the list until then.

## Packages

The packages below are the intended structure. Each carries one of the project rules of [CONTRIBUTING.md](../../CONTRIBUTING.md); a package that needs a new dependency needs a decision record first.

| Package | Content | Rule it carries |
|---|---|---|
| `internal/cli` | Grammar of the command line, help, commands | A command ends through the error type that carries the exit class |
| `internal/cli/static` | The work of the commands that contact no server: `version`, `config validate`, `config show`, and the loading of the configuration | It imports no package that contacts a server |
| `internal/exit`, `internal/version` | Exit classes, the structured error and the declaration of the error codes; build information | |
| `internal/duration` | The durations of the command line and of the configuration (CFG-008) | |
| `internal/output` | Progress, plain line output, JSON documents, the operation log, local log files | Results to standard output, diagnostics to standard error |
| `internal/config` | Loading, substitution, environments, validation, the index of keys | Loading has no side effects |
| `internal/inventory` | The typed inventory of an environment and the selection of servers and services | No input or output |
| `internal/definition` | From the effective configuration of a service to the definition of its container, and the definition hash | No input or output |
| `internal/secret` | The secret value type, sources, resolution, and the filter for known values in output | Secrets are a distinct type that redacts itself |
| `internal/subprocess` | The start and the end of a declared command in a process group of its own, shared by secret commands and hook entries | |
| `internal/stop` | The reason of an early end of an invocation and its child processes | |
| `internal/transport` | The OpenSSH client: generated configuration, the shared connection, sessions, host keys | No value in a shell command line |
| `internal/script` | The fixed scripts sent to servers | One of the three places that use a shell |
| `internal/remote` | The fixed scripts and the lock sessions over a shared connection | The remote command is the constant of `internal/script` |
| `internal/engine` | The one interface to Docker Engine on a server, and its implementation over the engine stream | Docker Engine on a server is reached through this interface only |
| `internal/localdocker` | The `docker` program on the operator machine: the queries of `doctor`, and later the build and the local registry | The one package that starts the `docker` program on the operator machine |
| `internal/state` | The files of the state directory and their formats | Every state file is replaced durably |
| `internal/lock` | Lock sessions, heartbeats, the check of every file change | |
| `internal/audit` | The audit log of a server: its entries, the append and the reader | No entry holds a secret, a command, an argument or output |
| `internal/check` | The checks of a server that a command makes before it uses it, as findings: the engine, its identity, the fixed scripts, the state directory, insecure registries, the networks of a project | A check is a function of what was read; the two functions that ask a server reach it through the engine interface and the fixed scripts |
| `internal/planner` | From configuration and observed state to the plan | No input or output |
| `internal/handoff` | The conversions between the planner and the packages that act | It decides nothing |
| `internal/deploy` | The procedures of [docs/design/design.md](../design/design.md), section 5, and the run of section 7 | |
| `internal/ingress` | The operations of the traffic switch behind one internal interface ([docs/design/ingress.md](../design/ingress.md), section 4) | The mechanism can be replaced without changing its callers |
| `internal/build` | Version, build, check, publish, delivery through the local registry | |
| `internal/hook` | Hook entries and the gate | One of the three places that use a shell |
| `internal/rules` | Tests that enforce the rules of this table on the source code of the module | |
| `internal/testserver` | The test server of the integration tests | Used by tests only |

Dependencies that the facts F-446 to F-456 of the assumptions prepare, each with the milestone that needs it first: a terminal library (M1), a YAML library (M2), the Go client of the Moby project (M3), a parser of image references (M5). The client of the Moby project is two modules, the client and the types of the API ([decision 0022](../decisions/0022-moby-client-for-the-engine-api.md)). With cobra these are six of at most eight direct runtime dependencies, of which five are in use. Each is asked for and recorded before it is added.

## Test levels

| Level | What it tests | Against | Runs |
|---|---|---|---|
| 1. Unit | Pure code: the planner, parsers, formats, the grammar of the command line. Every parser has a fuzz test | Nothing external | `make check`; fuzzing nightly |
| 2. Engine tests | The procedures, the locks and the run of a command, including every fault-injection scenario | A model server (below) | `make check` |
| 3. Contract tests | That the model server answers as the real components do, request by request | Docker Engine, the OpenSSH server and Caddy in containers, and the model server | `make integration` |
| 4. Integration | Commands end to end: `server setup`, `deploy`, `rollback`, `status`, with real connections, images and certificates from a test authority | A test server in a container: an SSH server and Docker Engine at the minimum and at the newest supported version | `make integration`; the job `integration` of CI on every pull request, with the essential set (`make integration-essential`), on amd64 |
| 5. Acceptance | The Tier 1 platforms of DST-019 and DST-020, with dual-stack servers and servers reachable over IPv6 only; the acceptance test of the traffic switch (ING-036) | The container suite and the host suite of DST-019: test servers in containers with the userspace of each Tier 1 distribution, and the hosted runner itself as an Ubuntu host (see "Acceptance suite on the Tier 1 platforms") | Before each release; once a week, without publishing |

**The model server.** Level 2 runs against an implementation of the engine interface and of the transport that keeps containers, networks, volumes and images in memory and the state directory in a temporary directory. The fixed scripts run unchanged, with the real `bash`, `flock` and `sync`. Each behaviour of the model that the design relies on names its fact `F-nnn`. Level 3 keeps the model honest: the same sequence of requests is sent to the model and to the real component, and the answers are compared.

**The test server.** The hosted runners of GitHub carry Docker Engine 28.0.4 on Ubuntu 24.04 and 29.4.2 on Ubuntu 26.04 (F-764, F-809), both below the minimum version of HST-033, so the server of level 4 is a container image of the project with an SSH server, Bash, `flock`, GNU coreutils and its own Docker Engine. IPv6 is tested on networks inside that container.

**Security properties and fuzz targets.** The properties of SEC-027 and the fuzz targets of SEC-032 are tests of the milestone that builds the code concerned, at the level that [design/threat-model.md](../design/threat-model.md), section 7, states for each. The fuzz targets belong to these packages: the configuration loader and the normalisation of paths to `internal/config`, the parser of image references to `internal/config`, which validates the references of a configuration, the transfer of values to the fixed scripts to `internal/script`, and the generation of the ingress configuration to `internal/ingress`. M12 checks that each row of the two tables has its test.

## Fault injection

The design claims that a command which is run again after any interruption converges ([docs/design/design.md](../design/design.md), sections 5.7 and 8). The tests check this claim at every point at which an interruption can make a difference.

**Step boundaries.** Everything that a run changes or reads on a server passes one of three interfaces: a request to Docker Engine, a fixed script, a request to the ingress container. Each call through them is one step boundary. A wrapper around these interfaces numbers the boundaries of a run in order. No other code path reaches a server, which a test of the package imports enforces.

**Interruptions.** At a boundary `k` the wrapper applies one of these:

| Interruption | Before the request is sent | After it is sent, before it is answered |
|---|---|---|
| The process dies | Nothing after `k` reaches the server | The request is carried out; nothing after `k` reaches the server |
| The connection is lost | The request and every later one fail | The request is carried out or not, both are tested; every later one fails |
| The request is carried out late | Not applicable | Only for the requests that the design names as indeterminate or as running to completion ([docs/design/design.md](../design/design.md), section 2, item 7): the request takes effect after the next run has begun |
| The lock is lost | The heartbeat fails; no further changing request may be sent | The same |
| A signal arrives | The orderly stop of CLI-032 begins | The same; a second signal follows at a later boundary |

A dead process cannot be told from a cut connection by the server, so the death of the process is modelled inside the test and no test hook exists in the program (CLI-004). On one server the two interruptions are therefore the same; they differ only across several servers. The loss of the lock before a request is applied after the step boundary before it, so that the request itself is the first that must not be sent. The start of a lock session is no step boundary. The tests at level 2 run against a model of the engine that follows the facts of [docs/design/assumptions.md](../design/assumptions.md): where no fact states the behaviour of the engine, the model answers "not modelled", and a test that meets this answer fails, so that no test passes on a behaviour that nobody established.

**The test of one scenario.** A scenario is a command and a starting state, for example "deploy a changed service with a route over a running release".

1. The command runs without interruption. The number of boundaries `N` and the final state are recorded.
2. For every boundary `k` from 1 to `N` and every interruption that applies: the starting state is set up again, the command runs and is interrupted at `k`.
3. The invariants are checked on what is left (below).
4. Where the process survived, its exit class and the outcome of each server are compared with CLI-029 and REL-034.
5. The same command runs again without interruption. Its final state must equal the final state of step 1, apart from identifiers that are new by design: no leftover, no mark, every record final, the same current containers by definition hash and image. Where the interruption was a request that is carried out late, the request may take effect after this run has listed the containers, and the design gives the leftover to the run after ([docs/design/design.md](../design/design.md), section 2, item 7, and limit 6): the test then allows one third run, for late requests only, counts these runs, and compares the state after it. One difference from step 1 is then expected: a server on which the third run cleared a leftover holds one further `succeeded` record of the release (REL-019, case 9). The kept log tails are not compared: the second run can keep more tails than the run without an interruption, never fewer, and each belongs to a service that the run knows.
6. For the procedures that offer them, `rollback` and `recover --abort` run in place of step 5 and must reach the previous release.

A second interruption during step 5 is tested for pairs of boundaries in the nightly run, not on every pull request.

**Invariants checked after every interruption.** They are those of [docs/design/design.md](../design/design.md), section 10, [docs/design/locking.md](../design/locking.md), section 10, and [docs/design/ingress.md](../design/ingress.md), section 11, written once as checks on a server and used at levels 2 and 4. Among them: a route points only to a container that has passed its readiness check; the current container of a service that is replaced with overlap has received no changing request before a ready successor is current; every change of the current container is one durable write; no state file is half written; a hook entry that is recorded as completed is not run again.

**Scenarios.** At least: each procedure of section 5 of the design (5.1 to 5.6) from each starting state of its table 5.7; an activation and a replacement of the ingress container ([docs/design/ingress.md](../design/ingress.md), sections 4.2, 4.3 and 5); the first creation of the ingress; the acquisition and the loss of a lock; the gate of hook entries; `run`; `remove`; `prune`; retention; `server setup`.

**At level 4** a sample of the scenarios runs against the test server. The connection is cut by closing the client, and the death of the process by cutting the connection and sending nothing more. This shows that the real components leave what the model leaves.

## Early measurement of the traffic switch

Step 6 of plan 0001 is a gate: if requests fail at a traffic switch before they reach an upstream in a number that is not close to zero, the traffic switch needs another mechanism ([docs/known-issues.md](../known-issues.md), entry 1). Learning this after the ingress is built would be late.

The measurement is therefore task S1, done alongside M2. It needs no engine: a test at level 4 starts Caddy with two upstream containers, changes the upstream by the reload of [docs/design/ingress.md](../design/ingress.md), section 3, under the load of ING-036, and counts the failed requests by the kinds of that requirement. It uses fewer switches than the 100 of the acceptance test. Its harness, with the load generator and the negative controls, becomes the acceptance test of ING-036 in M6.

The result is recorded in this plan and in the known issues. If the number is not close to zero, the mechanism is decided before M6 starts, with a decision record.

## Milestones

M0, the project setup, is complete. Each milestone below lists the Core requirements that it completes. The lists hold each of the 508 Core requirements once. M5 is the largest milestone, because the first deployment needs most of the engine; its issues cut it into parts that are reviewed on their own.

| Milestone | Result | Core requirements |
|---|---|---|
| M1 | Command line and output frame | 14 |
| M2 | Configuration | 38 |
| M3 | Servers and SSH | 50 |
| M4 | State, locks and server preparation | 27 |
| M5 | Deployment of an existing version, services without a route | 122 |
| M6 | Ingress, traffic switch and TLS | 69 |
| M7 | Secrets | 30 |
| M8 | Stateful services, volumes and tasks | 43 |
| M9 | Hooks | 21 |
| M10 | Build and delivery | 31 |
| M11 | Operations | 31 |
| M12 | Security checks, distribution and the complete Core tier | 32 |

### M1. Command line and output frame

The grammar, the global options, the environment variables, the structured error and the JSON documents are complete for every command that exists, and `internal/output` holds verbosity, colour and the schema identifiers.

Requirements: CLI-001, CLI-004, CLI-006, CLI-008, CLI-010 to CLI-012, CLI-015, CLI-016, CLI-021, CLI-022, CLI-024, CLI-030, CLI-031.

### M2. Configuration

`config validate` and `config show` work on every key of the index, with located diagnostics. A configuration is loaded, substituted, merged with its environment and validated without any side effect. The loader has its fuzz test.

Requirements: CFG-001 to CFG-012, CFG-014 to CFG-018, CFG-023, CFG-024, CFG-026 to CFG-029, CFG-031 to CFG-039, CFG-041, CFG-043, CFG-045, CFG-047, SEC-010, SEC-013.

### M3. Servers and SSH

`starshift` connects to the servers of the inventory through the system OpenSSH client with the generated configuration and the enforced options, verifies host keys, and reaches Docker Engine over the engine stream. `server trust` records a host key. The test server and the contract tests exist.

Requirements: HST-001 to HST-014, HST-016 to HST-020, HST-022, HST-023, HST-025, HST-026, HST-028 to HST-033, HST-036 to HST-042, HST-052, CLI-007, CLI-009, SEC-005, SEC-006, SEC-008, SEC-014 to SEC-018, SEC-020, SEC-026, DST-016.

### M4. State, locks and server preparation

`server setup` prints its script and `server check` reports its findings. The state directory, its formats and its durable changes exist. The locks are taken, held, lost and released as [docs/design/locking.md](../design/locking.md) states, and `lock status` shows them. The fault-injection wrapper and the model server exist, with the scenarios of the locks.

Requirements: STA-001 to STA-005, STA-007 to STA-013, STA-015, STA-016, STA-025 to STA-027, HST-034, HST-035, HST-043 to HST-047, HST-049, SEC-025, DST-027.

### M5. Deployment of an existing version, services without a route

`deploy --version` brings an image that a registry holds to the servers, for application services without a route: the plan and its confirmation, release records, both replacement modes, readiness by command, by the health check of the image and by a running period, retention, `rollback`, `releases` and `recover`. Progress, the final summary, the operation log, local log files and signals are complete. The fault-injection scenarios of sections 5.2, 5.3 and 5.6 of the design pass.

Requirements: REL-001 to REL-009, REL-013, REL-015, REL-017, REL-019 to REL-021, REL-024, REL-025, REL-029 to REL-042, SVC-001 to SVC-005, SVC-007 to SVC-015, SVC-017 to SVC-023, SVC-025 to SVC-031, SVC-034, SVC-036, SVC-038, SVC-039, SVC-041, SVC-043, SVC-044, NET-001 to NET-004, NET-007, NET-008, NET-010, NET-011, NET-013 to NET-016, NET-025, NET-039, NET-040, IMG-001, IMG-002, IMG-004, IMG-005, IMG-007 to IMG-009, IMG-028, IMG-029, IMG-042 to IMG-044, STA-020 to STA-023, OPR-027 to OPR-029, CLI-013, CLI-014, CLI-017 to CLI-020, CLI-023, CLI-025, CLI-028, CLI-029, CLI-032 to CLI-038, SEC-009, SEC-022 to SEC-024, DST-028.

### M6. Ingress, traffic switch and TLS

The shared ingress is created and changed only by activations. Services with a route are replaced with overlap through the traffic switch, with the readiness probe from inside the ingress container and the drain. The traffic switch, the drain and the image of the ingress are built as [plan 0003](0003-switch-module-and-ingress-image.md) states, once [proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) is accepted. Automatic certificates work against a test authority. `ingress status`, `ingress setup` and `ingress logs` exist. The fault-injection scenarios of the activation and of section 5.1 of the design pass, and the acceptance test of ING-036 exists and has run.

Requirements: ING-001, ING-002, ING-004 to ING-012, ING-014 to ING-026, ING-029 to ING-036, ING-040, ING-041, ING-045, ING-047, ING-048, TLS-001 to TLS-003, TLS-005 to TLS-007, TLS-013 to TLS-016, TLS-024, TLS-025, TLS-028 to TLS-030, TLS-032, REL-014, SVC-016, NET-005, NET-006, NET-009, NET-012, NET-026 to NET-030, NET-032, NET-033, NET-036, CLI-041, SEC-019.

### M7. Secrets

Secrets are resolved on the operator machine from their sources and delivered as environment variables and files. Redaction applies to every form of output. Registries that need credentials work.

Requirements: SCT-001 to SCT-006, SCT-009 to SCT-019, SCT-021 to SCT-023, SCT-025 to SCT-030, SCT-032, IMG-030, IMG-031, CLI-026.

Before the first secret is delivered, the check of SCT-026 is built: a secret that a record names is resolved for a server only where the local configuration gives it to the same service on that server. The checks of a rollback hold the first half today, a secret that is not declared (`rollback.secret_not_declared`), and deliver nothing; the comparison with the service and the server is added to them and to `recover`, `service start` and `service restart` in this milestone, with the cases SCT-026-4 to SCT-026-6.

### M8. Stateful services, volumes and tasks

A deployment creates a missing stateful service and leaves an existing one as it is. Volumes and bind mounts are checked and attached, and no command but `volume remove` deletes one. `run` and `exec` work. The fault-injection scenarios of section 5.4 of the design and of `run` pass.

Requirements: DAT-001 to DAT-004, DAT-007, DAT-008, DAT-021 to DAT-029, DAT-039, TSK-001 to TSK-006, TSK-008 to TSK-014, TSK-017 to TSK-019, TSK-021 to TSK-026, TSK-029, TSK-030, REL-016, REL-023, SVC-024.

### M9. Hooks

Hook entries run at the hook points of a deployment and a rollback, on the operator machine or in a container of the new release, and the gate records their completion. `recover --hooks` settles an unknown outcome. The fault-injection scenarios of the gate pass.

Requirements: HKS-001 to HKS-003, HKS-005 to HKS-016, HKS-022, HKS-023, TSK-020, STA-014, STA-024, SEC-011.

### M10. Build and delivery

`build` and `deploy` build the image from a snapshot of the commit, check it, publish it and never move a version tag. A project without a registry delivers its images through the local registry. Missing prerequisites are reported.

Requirements: IMG-010 to IMG-014, IMG-016 to IMG-019, IMG-022 to IMG-027, IMG-032 to IMG-039, IMG-046, IMG-047, REL-011, REL-012, HKS-004, SEC-021, DST-017, DST-018.

Two points of the local registry are settled first: a test against the pinned image confirms the read-only mode that the configuration file sets (F-607), and the credential of the invocation that IMG-033 requires for every request to the registry is built, with the fact on the form in which the registry is given it.

### M11. Operations

`status` shows every state of [docs/design/design.md](../design/design.md), section 12, item 7, with drift. `logs`, `doctor`, `remove` and `prune` work. The fault-injection scenarios of `remove` and `prune` pass.

Requirements: OPR-001 to OPR-008, OPR-010, OPR-012 to OPR-014, OPR-016 to OPR-021, OPR-023, OPR-024, OPR-030 to OPR-037, OPR-039, STA-006, NET-041.

### M12. Security checks, distribution and the complete Core tier

Every property of SEC-027 and every fuzz target of SEC-032 has its test. The release workflow builds the archives, the checksums and the signature of DST-002 to DST-004. The quick start, the troubleshooting guide and the release notes exist. The container suite and the host suite of DST-019 have run.

Requirements: SEC-001 to SEC-004, SEC-027 to SEC-032, DST-001 to DST-004, DST-008 to DST-011, DST-015, DST-019 to DST-021, DST-023, DST-024, DST-033 to DST-035, DST-038, DST-040, CLI-002, CLI-003, CLI-042.

### After the Core tier

The Release 1 tier follows in an order that this plan states when M11 begins. Its larger parts are: updates of stateful services and the service commands; batches and parallel services; templates, aliases and `init`; published ports and external networks; maintenance mode, `ingress upgrade` and `ingress remove`; supplied certificates and access control of routes; provisioned files and assets; jump servers; packages, the software bill of materials, build provenance and the reproducible-build check; the remaining documentation.

## Work packages of proposal 0002

[Proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) is accepted. Its work is added here as packages. Each becomes one or more issues when it is taken up. The packages on the port and on the tests go with the milestones whose code they test; the release workflow and the packages go with M12 and the Release 1 tier. Where a part of a package depends on a remaining decision of the proposal, the package names the open decision, and that part waits for the answer.

- [ ] 1. **Port to macOS.** The build for `darwin/arm64` in the checks of a pull request; the folders, which are those of Linux (DST-016), `TMPDIR` and the name of the control socket (HST-011, HST-017); process groups and signals; the tests that need Bash 4 and `flock` marked as Linux-only; the native job on the runner `xcode-27`, which is the gate for macOS, and the same job on the runner `macos-26`, which reports without blocking for as long as GitHub offers that label (F-760, F-762); a probe for an SSH server on its loopback address. The job records the output of `ssh -V`, the form of `TMPDIR` and what `/bin/sh` is; one run has read them on both runners (F-816, F-817). Go is not on the `PATH` of a step on these runners, so the job provides it (F-815). A server listens on port 22 of `macos-26`; for `xcode-27` this is not established, and no login was tried (F-819). The job confirms the command of step 3 of DST-008 for macOS, which that run did not show (F-818); the table of DST-008 is amended after that.
- [ ] 2. **Test server.** Images with the userspace of Ubuntu 24.04 and Ubuntu 26.04; an image with Bash 4.0 and GNU coreutils 8.24; several servers in one test; IPv4, IPv6-only and dual-stack networks; a local registry; a local ACME server. The helper `internal/testserver` is the base; no library for containers is added (R-3 of the proposal).
- [ ] 3. **Container suite.** The scenarios of DST-019 on that base, with every fixed script on the userspace of Ubuntu 26.04 (case HST-037-6) and a relayed socket in one of the test servers (open decision D-183). The ten cases that name a reboot of a server run here with a stop and start of the test server.
- [ ] 4. **Host suite.** Removal of the Docker Engine of the image, an account and an SSH server, `server setup --apply`, systemd, the restart of the daemon, AppArmor, a firewall, the state directory, `server check`, the quick start (DST-035), and a trial of a real network file system (open decision D-183). The ten cases that name a reboot of a server run here with a restart of the Docker service. The suite records what it finds on the runner: the SSH server, the state of AppArmor, the firewall tools and the output of `sync --version`. One run has read these on the four runners ("What the hosted runners hold"): each holds an SSH server that listens, systemd as the init system, AppArmor in the active state and the firewall tools, so the job installs none of them. It adds the account and its key and sets what the suite needs in the configuration of the server, which that run did not read. Until open decision D-303 is answered, the job limits the listener of the SSH server to the loopback addresses before it adds the account.
- [ ] 5. **Debian 13 host.** A probe for KVM on the amd64 runner, then the job that runs the host suite in a virtual machine. The first part of the probe is done: `/dev/kvm` exists on both amd64 runners and belongs to `root` and the group `kvm`, of which the account of a step is no member, and it does not exist on the arm64 runners (F-808). The start of a virtual machine with KVM is still to be tried. The job runs before every release and reports: its failure blocks no release, and a defect of `starshift` that it shows blocks a release as every defect on a Tier 1 platform does. Whenever it runs, it reboots the virtual machine for the ten cases that name a reboot of a server. Which state Debian 13 on amd64 has in a release in which the job passed is open decision D-293.
- [ ] 6. **Traffic switch.** The full test of ING-036 on both architectures and both address families, with HTTP/3.
- [ ] 7. **Workflow of a pull request.** The integration job with the essential set on amd64 (done: the job `integration` of `ci.yml`, which the job `required` does not need yet); cross-compilation for the three platforms; the coverage figure in the summary of the job, without a threshold and without an outside service.
- [ ] 8. **Scheduled workflow.** The interruption matrices behind the flag `-full`, pairs of interruptions, and case STA-026-3; the integration tests of the setup script in `internal/script`, which the job of a pull request leaves out. The complete matrix of the gate also runs once a week, without publishing.
- [ ] 9. **Release workflow**, as a change of its own that is asked for first ([AGENTS.md](../../AGENTS.md), "Boundaries"): the build of the three binaries, the archives, the `.deb` and `.rpm` packages, the checksums, the signature, the bill of materials, the provenance, the reproducible-build check, a draft release that is published after the gate, the definition for the Arch User Repository, and the Homebrew formula, which the workflow writes from a template of the repository into the tap repository `brmnl/homebrew-tap` (DST-041, F-779). Candidates for the tools: GoReleaser in its open-source edition, with nFPM and Syft (F-461, F-462, F-772), cosign (F-463, F-464) and the attestation action of GitHub (F-468). Each tool and its version is checked at its source and pinned when the workflow is written. The macOS binary is cross-compiled on a Linux runner (F-428), and the Go linker signs it ad hoc (F-767). The macOS runner tests the binary and builds nothing that is published.
- [ ] 10. **Package tests and tests of the release artefacts.** Installation, upgrade and removal of each package in containers of its family, in jobs on the hosted runners. The `.rpm` packages are tested in the official container images of the current release of Fedora and of AlmaLinux 10, on amd64 and arm64 (F-777, F-778; the choice between the two distributions that are compatible with Enterprise Linux 10 is open decision D-294). The Homebrew formula is tested on the macOS runner (cases DST-041-1 to DST-041-3). Checksums, the signature, the provenance, the bill of materials and the documented verification steps, on the artefacts that will be published, on Linux and on macOS.
- [ ] 11. **Documentation.** Installation on each platform, with the statement of DST-008 on Gatekeeper for macOS; the page on WSL2; the compatibility matrix, which gives every Tier 1 platform one of the three states of verification, "verified on a host", "verified in a container userspace" or "not verified" (DST-019, DST-020, DST-022); the form of the release notes, which give the same states (DST-040).

## Issues

- One issue per unit of work that can be reviewed on its own. An issue names its requirements, its test level and, where it applies, its fault-injection scenarios.
- Each milestone of this plan is a milestone on GitHub. The issues of M1 and M2 and task S1 are written first; the issues of a later milestone are written when the milestone before it is under way, because its cut depends on what the earlier work showed.
- An issue is closed by the pull request that removes its requirements from the list or marks them `partial` with the reason.

First issues:

| Milestone | Issue |
|---|---|
| M1 | #3 Command line grammar and global options |
| M1 | #4 Output: verbosity, colour and terminal detection |
| M1 | #5 JSON documents: common members, schema identifiers and schema files |
| M1 | #6 Structured errors and the published list of error codes |
| M1 | #7 Environment variables: recognition, validation and precedence |
| S1, with M2 | #8 Measurement of the traffic switch |
| M2 | #9 YAML library, accepted subset and limits |
| M2 | #10 File discovery, format version, project name |
| M2 | #11 Typing, durations and sizes, anchors, extension keys |
| M2 | #12 Variable substitution |
| M2 | #13 Environments, merge rules and precedence |
| M2 | #14 Structural validation and the closed set of keys |
| M2 | #15 Semantic validation and located diagnostics |
| M2 | #16 Commands `config validate` and `config show` |
| M2 | #17 Fuzz test of the configuration loader |

## Open points

### Open points of the assumptions

The section "Open points" of [docs/design/assumptions.md](../design/assumptions.md) holds 101 points. Each is settled in the milestone that first relies on its fact, by the test or the reading that the point names; the status of the fact is then updated and the point removed.

| Area of the open points | Milestone | Exceptions |
|---|---|---|
| OpenSSH (12) | M3 | F-052 and the macOS part of F-053 wait for the port to macOS (work package 1 of proposal 0002). The forwarding points F-501 to F-508 are settled in M10 |
| Docker Engine and its API (22) | M5 | The archive uploads F-069, F-073, F-079 and F-082 in M7; F-106 in M3; `DOCKER_AUTH_CONFIG` in M7 |
| Docker networking and firewall (11) | M5 | The IPv6 points F-199, F-565, F-566 and F-568 and the published ports F-552 to F-557 in M6; rootless Docker (F-199, F-200) is excluded and is settled by the refusal of HST-033 |
| BuildKit, Buildx and image formats (11) | M10 | |
| Registries (12) | M10 | The pull path F-596 and the messages F-602 and F-603 in M5 |
| Caddy (11) | M6 | F-311 to F-314 and F-630 by task S1 |
| ACME and certificates (3) | M6 | |
| Linux (11) | M4 | The apt points F-641 to F-646 and the key F-419 with `server setup`, on every Tier 1 distribution (HST-047); F-702 in M6 |
| Go and release tooling (8) | M12 | F-448 in M3 |

### Acceptance suite on the Tier 1 platforms

The suite runs as [proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) states, on the free standard hosted runners of GitHub (F-760, F-761). No machine is rented, no self-hosted runner is registered and no outside account is used. Level 5 is the two suites of DST-019, with the tests of the operator machine of DST-020:

- **Container suite.** The test server of level 4, widened: several independent servers, each a privileged container with an SSH server and a Docker Engine of its own; the userspace of each Tier 1 distribution; the minimum and the newest supported version of Docker Engine and of the ingress image; IPv4, IPv6-only and dual-stack networks; a local registry and a local ACME server, for which Pebble is the candidate (F-371). It runs on `ubuntu-24.04` and `ubuntu-24.04-arm`.
- **Host suite.** The runner itself is the server: a virtual machine with Ubuntu on which the job has administrative rights (F-760), reached over SSH on its loopback address. The job first removes the Docker Engine that the image carries (F-764), and `server setup` installs the engine. It runs on `ubuntu-24.04`, `ubuntu-26.04`, `ubuntu-24.04-arm` and `ubuntu-26.04-arm`. The suite changes the machine that it runs on. Locally it runs only in a disposable virtual machine, and it refuses to start unless a variable says that the machine is disposable.
- **Debian 13.** GitHub offers no hosted runner with Debian. Its userspace is tested in the container suite. A further job starts a virtual machine with KVM on an amd64 runner, from the cloud image that Debian publishes, and runs the host suite in it. Nested virtualisation is possible on the runners and not officially supported (F-763), so this job runs before every release and reports, and its failure blocks no release. A defect of `starshift` that it shows blocks a release as every defect on a Tier 1 platform does. Which state Debian 13 on amd64 has in a release in which the job passed is open decision D-293.
- **Operator machine.** The tests of DST-020 run natively on the four Ubuntu runners and on the macOS runner, and in containers with the userspace of Debian 13, of the current release of Fedora, of AlmaLinux 10 and of Arch Linux (F-771, F-777, F-778). The macOS runner has no Docker and no nested virtualisation (F-763, F-765), and no test on it connects to anything outside its runner. The tests that run the fixed scripts of servers need Bash 4 and `flock` and stay Linux-only. The gate for macOS is the runner `xcode-27`, which runs macOS 27 (F-762). The same tests run on the runner `macos-26` and report without blocking, for as long as GitHub offers that label.
- **Cases that name a reboot.** A hosted runner cannot be rebooted. The ten cases that name a reboot of a server (SVC-025-1, SVC-025-3, SVC-025-5, SVC-025-6, SVC-028-2, SVC-029-3, DAT-007-5, DAT-017-3, SCT-021-1 and SCT-025-2) run in every release with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite. A real reboot runs in the virtual machine of the Debian 13 job whenever that job runs. Apart from that job, a reboot of a host is named "not verified".

The release workflow builds the artefacts once, runs the gate on them and publishes only when every job of the gate has passed. No manual test is part of the gate. The complete matrix of the gate also runs once a week, without publishing, so that a defect on macOS, on Ubuntu 26.04 or in the host suite is found before a release is due. The layers, the occasions on which each runs, the matrices and the list of what the hosted runners cannot test are in proposal 0002, "Test architecture". What cannot be tested is named "not verified" in the compatibility matrix and in the release notes (DST-019, DST-022, DST-040) and is replaced by no manual duty.

The facts that proposal 0002 lists as not established are settled by the first runs of these jobs, or before them by a workflow that is started by hand and prints the properties of the hosted runners. That workflow is `.github/workflows/runner-probe.yml`. It ran once, on 31 December 2026, and the next section holds what it showed and what it left open. The further case of DST-020 on an SSH server on the loopback address of the macOS runner is written when it is known whether such a server can be used on the runner `xcode-27`, which is the gate (F-819).

### What the hosted runners hold

One run of the workflow `runner-probe` read the six runner labels on 31 December 2026, in one job on each: https://github.com/brmnl/starshift/actions/runs/52971928189. The facts are F-480 and F-805 to F-819 of the assumptions, which name the image versions. Each value was read once and can change with any update of an image, so every suite still records what it finds. The workflow only reads and prints and raises no rights; what needs the rights of root is in the list of what the run did not show.

**The four Ubuntu runners.** A value without a note on the architecture holds for amd64 and arm64.

| Subject | `ubuntu-24.04`, `ubuntu-24.04-arm` | `ubuntu-26.04`, `ubuntu-26.04-arm` | Fact | What follows for the suites |
|---|---|---|---|---|
| System | Ubuntu 24.04.5 LTS, kernel `7.0.0-1020-azure` | Ubuntu 26.04.1 LTS, kernel `7.0.0-1024-azure` | F-805 | Every host test runs on a kernel 7.0 of the cloud provider. A job has 4 processors, 15.6 GiB of memory and 85 GiB or more of free storage. The two amd64 jobs ran on processors of two vendors, so a time that is measured in one job is not comparable with another (open decision D-291) |
| Environment of a step | `XDG_RUNTIME_DIR=/run/user/1001`; `TMPDIR` not set; 65,536 open files | The same | F-805 | The native tests of the operator machine find the runtime directory under `XDG_RUNTIME_DIR` unless a test sets the variables itself, as the cases of HST-011 and DST-016 do |
| Init system | systemd 255, process 1 | systemd 259, process 1 | F-806 | The host suite tests the Docker service under systemd on all four runners. `systemctl is-system-running` reports `starting` on amd64 and `degraded` on arm64, with the failed unit `mnt.mount`: no step can wait for the state `running` |
| AppArmor | Enabled in the kernel, `apparmor.service` active, `aa-enabled`, `aa-status`, `aa-exec` and `apparmor_parser` installed | The same | F-807 | The AppArmor cases of the host suite can run on all four runners. No runner is a host without AppArmor (open decision D-165) |
| KVM | amd64: `/dev/kvm` of `root` and the group `kvm`, mode `0660`; the account is no member. arm64: no `/dev/kvm` | The same | F-808 | The Debian 13 job can reach KVM on an amd64 runner only after it has given itself access to the device, with the rights of root or with the rule that F-763 names. On arm64 no KVM exists: a virtual machine there would run in emulation, no job is planned for it, and the host level of Debian on arm64 stays "not verified" |
| Docker | Engine 28.0.4, containerd 2.4.2 (amd64) and 2.4.3 (arm64), runc 1.5.3, Buildx 0.39.1, storage driver `overlay2` (classic image store) | Engine 29.4.2, containerd 2.4.3, runc 1.5.3, Buildx 0.39.1, storage driver `overlayfs` (containerd image store) | F-809 | Both engines are below the minimum of HST-033, so the host suite removes the packages and `server setup` installs the engine, as planned. Buildx and Compose are present although their packages are not installed. The engine of the image uses cgroup version 2, the systemd cgroup driver and AppArmor. For the native tests of the operator machine: Buildx is above the minimum of IMG-046; the Ubuntu 24.04 runners have the classic image store, on which a build for more than one platform or with an attestation is refused (IMG-019), and the Ubuntu 26.04 runners have the containerd image store |
| SSH server | `openssh-server` 9.6p1, started through `ssh.socket`, port 22 on `0.0.0.0` and `[::]` | `openssh-server` 10.2p1, the same | F-810 | The host suite installs and starts no server. It adds an account and a key. The configuration was not read, so the job compares it with what the suite needs, such as the 8 sessions of HST-037, and sets what differs. The listener on every address is open decision D-303 |
| OpenSSH client | 9.6p1 | 10.2p1 | F-810 | Both are above the minimum of HST-009. These are the versions that the platforms ship (DST-021) |
| Shell and utilities | Bash 5.2.21; GNU coreutils 9.4; `flock` of util-linux 2.39.3 | Bash 5.3.9; `sync` and `date` of uutils 0.10.0; `mv` of GNU coreutils 9.7; `flock` of util-linux 2.41.3 | F-811 | On the Ubuntu 26.04 runners the fixed scripts meet both implementations of the core utilities at once, on a host. The compatibility matrix (DST-022) names both for Ubuntu 26.04 |
| Firewall tools | nftables 1.0.9, iptables 1.8.10 with the backend `nf_tables`, ufw 0.36.2; no firewalld | nftables 1.1.6, iptables 1.8.11 with the backend `nf_tables`, ufw 0.36.2; no firewalld | F-812 | The firewall test installs nothing for nftables, iptables or ufw. Whether ufw is active was not read |
| IPv6 | `::1` on the loopback interface; no global address; no default route | The same | F-480 | IPv6 is not switched off in the kernel, which the IPv6 networks inside the runner need. Nothing reaches the public IPv6 internet, which stays "not verified" |
| Kernel modules | `sch_netem`, `nfsd` and `nfs` exist and are not loaded; `tc` installed; `exportfs` and `rpc.nfsd` not found | The same | F-813 | Added latency in the kernel and a real network file system (open decision D-183) are possible as far as the kernel goes. The job loads the modules and installs the programs of the server. Whether the modules load was not tried |

**The two macOS runners.**

| Subject | `macos-26` | `xcode-27` | Fact | What follows for the tests |
|---|---|---|---|---|
| System | macOS 26.7.3, arm64 | macOS 27.0.1, arm64 | F-814 | As F-762 states. 3 processors, 7 GiB of memory, 10,240 open files and 1,333 processes for a step |
| OpenSSH client | 10.5p1 | 10.3p1 | F-816 | Both pass the check of HST-009, so case HST-009-4 can run on both. The gate has the older client of the two |
| Bash and `/bin/sh` | Bash 3.2.57; `/bin/sh` is a file of its own that reports Bash 3.2.57 | The same | F-816 | The tests that need Bash 4 stay Linux-only. `/bin/sh` exists for the case of SEC-014 |
| `TMPDIR` | A directory below `/var/folders`, 49 bytes | The same form, 49 bytes | F-817 | The case of DST-016 on `TMPDIR` runs with the value that the system sets. The absolute path of the control socket would have 102 bytes there, so the short name of HST-017 is what keeps the path inside the limit of the system. Case HST-017-4 needs a directory of 90 bytes, which the test creates |
| Container runtime | None: no `docker`, `colima`, `podman` or `limactl` | The same | F-815 | Case DST-020-6 runs as written. Deployment, build and delivery through the local registry stay verified on Linux only |
| Go and Homebrew | `go` not on the `PATH`; the tool cache holds 1.25.14, 1.26.12 and 1.27.5; Homebrew 7.0.21 | The same | F-815 | The native job provides Go. The cases of DST-041 find Homebrew installed |
| Checksum tools | `/sbin/sha256sum`; the first `shasum` on the `PATH` is that of Homebrew, 6.04, and knows `--ignore-missing` | The same | F-818 | Step 3 of DST-008 is not confirmed for macOS: the options of `sha256sum` were not read. A test of what a Mac without Homebrew offers calls the tools of the system by their full paths |
| `cosign` and `flock` | Not found | Not found | F-815 | The job provides cosign for the verification of DST-008. The tests that need `flock` stay Linux-only |
| Gatekeeper | `spctl --status`: assessments enabled | The same | F-814 | The cases on the quarantine attribute (DST-008, DST-041-3) run with Gatekeeper switched on |
| SSH server | The service `com.openssh.sshd` is enabled; port 22 listens on every address | The service is enabled; no listening TCP socket was printed | F-819 | On `macos-26` a server listens without a step that starts it. For `xcode-27` this is not established. No login was tried on either |

**What the run did not show.** Each point names a command that shows it. Those with `sudo` are outside what the workflow does today, because it raises no rights; they belong to the first run of the job named.

| Not shown | Needed by | Command |
|---|---|---|
| Whether root may open `/dev/kvm` on an amd64 runner, and whether an emulator is installed | Debian 13 job | `sudo sh -c 'exec 3<>/dev/kvm && echo opened'` ; `command -v qemu-system-x86_64 qemu-img` |
| The configuration of the SSH server of the Ubuntu images: authentication methods, `MaxSessions`, the files in `sshd_config.d` | Host suite | `sudo sshd -T` ; `ls -l /etc/ssh/sshd_config.d` |
| The loaded AppArmor profiles | Host suite | `sudo aa-status` |
| Whether ufw is active, and the loaded rules | Host suite | `sudo ufw status verbose` ; `sudo nft list ruleset` |
| Whether the modules for network emulation and for a network file system load | Host suite; the full test of ING-036 | `sudo modprobe sch_netem` ; `sudo modprobe nfsd` ; `grep -w nfsd /proc/filesystems` |
| Whether the directory that `XDG_RUNTIME_DIR` names exists on the Ubuntu runners | Native tests of the operator machine | `ls -l -d "$XDG_RUNTIME_DIR"` |
| Whether a server accepts connections on port 22 of `xcode-27` | The further case of DST-020 | `nc -z -G 5 127.0.0.1 22; echo "exit status $?"` ; `netstat -a -n -p tcp` |
| Whether `sha256sum` of macOS accepts `--check --ignore-missing`, and what `/usr/bin/shasum` is | Step 3 of DST-008 for macOS | `/sbin/sha256sum --help` ; `/usr/bin/shasum --version` ; `/usr/bin/shasum --help` |
| Whether Go 1.27.5 of the tool cache runs on macOS 27 | The gate on `xcode-27` | `find /Users/runner/hostedtoolcache/go/1.27.5 -maxdepth 3 -type f -name go -exec {} version \;` |
| IPv6 addresses of the macOS runners | Nothing planned; F-480 names Linux only | `ifconfig -a inet6` |

### Use of the hosted runners

The terms of GitHub for Actions allow hosted runners for the production, testing, deployment and publication of the project of the repository, and restrict excessive usage in public repositories (F-773). The gate of a release has about 50 jobs and stays inside the limits of the free plan (F-761). The workflows keep to these rules:

- A job only builds and tests this repository.
- A load test addresses only containers inside its own runner, never another machine.
- A job connects to nothing outside its runner, except to download what the build and the tests need (Go modules, the pinned tools, container images, the vulnerability database) and to send its results to GitHub and to the Scorecard service. No job opens an SSH connection to, or probes, a machine outside its runner. The host suite reaches its server over SSH on the loopback address of its own runner.
- Workflows of pull requests from outside the project run only after approval, so that no one else decides what the runners do.
- No job offers a service, opens remote access to a runner or runs longer than its work needs; every job has a time limit.
- Long jobs run on a schedule and before a release, and can be started on request: the complete interruption matrices and long cases such as STA-026-3 on a schedule, the full acceptance test of ING-036 and the suites of DST-019 before a release. The complete matrix of the gate also runs once a week, without publishing, which adds about the runner time of one release each week.

## Decisions

| Subject | Decision |
|---|---|
| Core requirements that also cover a Release 1 feature, such as CLI-002 and CLI-003 with aliases | They stay `partial` until Release 1. The Core tier is complete when every remaining entry of the list is `partial` and names the Release 1 feature it waits for |
| The full acceptance test of ING-036, about 75 minutes for each of four combinations | It runs before every release, in the weekly run of the complete matrix and on request (ING-002). A short form of a few minutes runs in CI for changes to the ingress |
| A published version at the end of the Core tier | None. The first published version follows the Release 1 tier |
| Rented machines for the acceptance suite | None; see "Acceptance suite on the Tier 1 platforms" |
| How the acceptance suite runs without rented machines (was open decision D-008) | As the container suite and the host suite of DST-019 on the hosted runners ([proposal 0002](../proposals/0002-platforms-distribution-and-testing.md)). No test by hand is part of a release |
| Integration tests on every pull request (was open decision D-037) | Yes: the essential set, on amd64 (work package 7 of proposal 0002) |
| Case STA-026-3, which takes about two hours (was open decision D-136) | It runs in the scheduled run, and its reduced form on every pull request |
| The host suite in a Debian 13 virtual machine (was open decision D-281) | It runs before every release and reports. It never blocks a release |
| A Developer ID signature and notarisation of the macOS binary (was open decision D-282) | Not in Release 1. Decided after the first release, from what users report |
| The runner label for macOS (was open decision D-284) | `xcode-27`, which runs macOS 27, is the gate. `macos-26` also runs and reports without blocking |
| The Homebrew package (was open decision D-285) | A formula, written by the release workflow from a template, in the tap repository `brmnl/homebrew-tap` (DST-041) |
| The folders on macOS (was open decision D-286) | The same folders as on Linux (DST-016) |
| The cases that name a reboot of a server (was open decision D-288) | In every release a restart of the Docker service in the host suite and a stop and start of the test server in the container suite; a real reboot in the Debian 13 virtual machine whenever that job runs |
| The complete matrix on a schedule (was open decision D-289) | Once a week, without publishing |
| The distributions of the `.rpm` packages (was open decision D-290) | The current release of Fedora and one distribution that is compatible with Enterprise Linux 10, each tested in its official container image on the hosted runners. Arch Linux on arm64 is Tier 2 |
| A probe of the hosted runners (was open decision D-292) | Yes: a workflow that is started by hand and prints their properties |
| HST-037 and the core utilities of Ubuntu 26.04 (was open decision D-164) | The requirement names both implementations, and every fixed script is tested on Ubuntu 26.04 (case HST-037-6) |
| Dependencies | `go.yaml.in/yaml/v4` and `golang.org/x/term` are approved, each with its decision record (0002 and 0003) |
| The warnings of the validation in the offline plan (was open decision D-229) | The command `deploy` adds every warning of the static validation to the plan of `deploy --dry-run --offline` (REL-042). The planner receives a configuration that passed and adds none |
| A disabled service of which a server still holds a container (was open decision D-141) | The commands that accept a service which is no longer declared accept its name where a record names it (CFG-028, CLI-007). The selection of the inventory states such a name as disabled, and `remove`, `status`, `logs` and `volume remove` mark it so when they are built |
| Way of working | Several streams run at the same time, each on its own branch with its own pull request. Until the first release, a pull request of the project's own work is merged when all its checks pass |
| A library for containers in the tests (was open decision D-283) | None. The helper `internal/testserver` stays (R-3 of proposal 0002) |
| The tier lines of the requirements of distribution (was open decision D-287) | Unchanged: DST-001 to DST-004 and DST-008 to DST-011 are `Core` and belong to milestone M12 (R-7 of proposal 0002) |
| The start time of DST-001 on shared runners (was open decision D-291) | The median of 20 consecutive starts on the hosted runner of each platform, after one start that is not counted (R-11 of proposal 0002) |
| The bound of `1s` for parsing a configuration (were open decisions D-040, D-161 and D-233) | A bound of processor time on the platforms of the operator machine, which the tests measure. One YAML reader reads the text: no scan before it and no deadline, so that the same text is accepted or rejected on every machine. The computation of the effective configuration is not part of the bound (CFG-006) |
| The tests of `internal/operation`, about a minute under the race detector (was open decision D-250) | Accepted for now: the full set runs on every change. Most of the time is the start of the shell of the fixed scripts for each scenario |
| Cases that need a trace of processes or of file access, such as CFG-021-5, CFG-036-1, CFG-043-5, DAT-035-10, SEC-010-1 and SEC-010-3 (was part of open decision D-155) | They are cases of the trace test of SEC-027, which starts the built program under a tracer on Linux. A test inside the process cannot give them, so their requirements stay `partial` until that test exists; the structural check of the imports of the static commands runs on every change |
| The four static rules that need knowledge from outside the configuration file (was open decision D-122) | The command that has the knowledge makes the check after loading: a command that connects for the identity file and the account, a command that builds for the build context, every command that loads the configuration for the aliases. The loader stays without side effects (CFG-036) |
| The requests that the fault-injection wrapper delivers late (was open decision D-120) | Those of the table of [docs/design/design.md](../design/design.md), section 2, item 7, which has rows for an archive upload and for the removal of a volume. The wrapper delivers these two late as well (F-830, F-831). The procedures that send them are the activation of the ingress and `volume remove` |
| The harness of the acceptance test of the traffic switch (was open decision D-083) | Its settings are variables named `STARSHIFT_SWITCHTEST_*`, which only the test reads. The arrangement that the harness holds is stated in ING-036 |
| Questions that the work meets | They do not stop the work. The nearest reading is implemented, the requirement stays `partial`, and the question is entered in [docs/open-decisions.md](../open-decisions.md) |

## Progress and decisions

**30 December 2026.** The plan was written. Nothing of it is implemented yet.

**30 December 2026.** The twelve milestones exist on GitHub, with the issues of M1 and M2 and of task S1 (#3 to #17).

**30 December 2026.** The decisions above were taken. The first streams started: the measurement of the traffic switch (#8), the grammar, the error codes and the environment variables of M1 (#3, #6, #7), the YAML library and file discovery of M2 (#9, #10), the threat model, and the decision records for the decisions of the design.

**30 December 2026.** Issue #9. The configuration file is read with `go.yaml.in/yaml/v4` ([decision 0002](../decisions/0002-yaml-library.md)). The default limits of its loader were read in its source and are recorded in F-450; the project enforces its own limits and relies on none of them. `internal/config` parses a text within the subset of CFG-005 and the limits of CFG-006. It also expands aliases and merge keys, because the limit on values counts the expanded document. CFG-005, CFG-006, CFG-009, CFG-033 and CFG-034 are marked `partial`: their cases name commands that issue #16 adds, and typing, the diagnostics about values from anchors and the output formats belong to later issues. The open point on F-450 now concerns the time that the library needs for a text of 1 MiB, which is at the bound of CFG-006 for one shape of input. It is settled with the other points of its area.

**30 December 2026.** Issue #10. `internal/config` finds the configuration file (CFG-001 to CFG-003), states the project root (CFG-004) and checks `minimum_tool_version`, `version` and `project` (CFG-011, CFG-012, CFG-014). `Load` returns a configuration, or one of two errors for which a command ends with exit class 3: one for a file that cannot be found or read, and one with every diagnostic for a file that is not valid. The structured errors with the codes `config.invalid` and `config.unsupported_version` are created by the first command that loads the configuration (issue #16), because an error code is declared when a command can report it. The loader has its fuzz tests. A template file is found and not rendered: loading one ends with exit class 3 until Release 1. CFG-001 to CFG-004, CFG-011, CFG-012, CFG-014, CFG-015 and CFG-036 are marked `partial`. They wait for the commands of issue #16, for the precedence of `--config` over `STARSHIFT_CONFIG` in the command line, for the string typing of CFG-007 (issue #11), for the refusal of a variable reference in the three keys (issue #12), and for the required keys `servers` and `services` and the visible defaults (issues #13 to #16).

**30 December 2026.** Task S1 is done (#8). The harness `internal/ingress/switchtest` replaced application A by the reload of the design under the load of ING-036 without HTTP/3, with Caddy 2.11.9 on one amd64 machine and `20ms` of latency added in the client, in three runs of 10 switches. No request that was passed to an upstream failed. 98, 106 and 95 requests failed before they reached an upstream, about 10 for each switch at 310 requests per second and in all three kinds of load, and in two of the runs reconnections of WebSocket connections of application B failed. Without added latency the count was 11. More than half of the failed requests were of a kind that a common client sends again without telling its caller. The number is not close to zero. Task S2 (#48) measures other mechanisms, and the mechanism is decided with a decision record before M6 starts (open decision D-076). Milestone M1 has no open issue.

**30 December 2026.** Task S2 is done (#48). The harness of task S1 measured other mechanisms for the traffic switch, in the short form with `20ms` of latency. The reload lost 86, 90 and 91 requests before an upstream in 10 switches. A change of one address through the administration endpoint is a reload of the whole configuration and lost 97, 96 and 93. A shutdown delay is not applied on a reload, and a grace period changes nothing: 83, 89 and 93. A second instance in front of the ingress lost none only when it also sends POST requests again with buffered bodies. The name resolution of Docker cannot move an alias without disconnecting the container. An upstream address that Caddy reads from a file for each request lost none of 240,429 requests in five runs and closed no WebSocket connection, because a switch is the rename of that file and nothing is reloaded. [Proposal 0001](../proposals/0001-traffic-switch-by-upstream-file.md) makes it the mechanism of the traffic switch; it waits for the maintainer (open decision D-076). The facts are F-732 to F-739.

**30 December 2026.** Milestone M2 has its loader complete up to semantic validation (#15); the commands (#16) and the fuzz test (#17) remain. Of M3, the shared connection, the trust sources and the host key checks are done (#23, #24); `server trust` (#25), the inventory (#26), the Engine API over the engine stream (#27) and the identity checks (#66) remain. Of M4, the formats, the fixed scripts and the locks are done (#30 to #32). The engine interface, the model server and the fault-injection wrapper exist (#36): a small procedure in the test code passes 59 interrupted runs, and four wrong variants of it are each found. The package `internal/rules` enforces nine project rules on the source code (#28). The first issue of M5 is the procedures on one server (#64), and the secret value type of M7 is brought forward (#65), because the rule on secrets needs it. The questions that this work met are open decisions D-117 to D-132.

**31 December 2026.** Three commands exist beside `version`: `config validate` and `config show` (#16, with the built-in defaults of #73), `server trust` (#25, #86) and `lock status` (#33). Milestone M2 has no open issue. Of M3, the inventory (#26) and the identity checks (#66) are done; the Engine API over the engine stream (#27) and the contract tests (#29) wait for open decision D-010. Of M4, the audit log (#34) and the setup script (part of #35) are done; `server check` and `server setup` need the Engine API. Of M5, these parts exist and pass their scenarios against the model server: the procedures of a service without a route (#64), the definition of a container and its hash (#79), the run of a release on one server with the scripts that read state files (#80), the planner (#95), the output of a run (#72) and signals (#87); the run of a deployment across servers (#98) and `releases` (#102) are in work. Brought forward because they are independent of servers: the secret value type, the filter and the sources of secrets of M7 (#65, #84), and the hook entries on the operator machine of M9 (#92). The package table above names the packages that this work added. The open decisions stand at D-243; those that block further work are D-010, D-037, D-076 and D-157.

**31 December 2026.** Open decision D-010 is answered: the Go client of the Moby project gets a decision record of its own, [decision 0022](../decisions/0022-moby-client-for-the-engine-api.md), which holds the reason for the dependency and the plan for replacing it. The record is proposed and waits for the approval of the maintainer, and the Engine API over the engine stream (#27) and the contract tests (#29) wait with it.

**31 December 2026.** [Proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) is accepted. The specification and the cases are amended: macOS on arm64 is a platform of the operator machine, a release holds `.rpm` packages (DST-042), DST-014 is withdrawn, and the acceptance level is the container suite and the host suite of DST-019 on the hosted runners, with three states of verification for every Tier 1 platform. Open decisions D-008, D-037 and D-136 are answered by the proposal and are recorded under "Decisions"; D-164 and D-183 stay and name their tests. The amendments that depend on a remaining decision of the proposal are not made: these decisions are open decisions D-281 to D-292. The work packages of the proposal are added under "Work packages of proposal 0002"; none is begun. The facts of the proposal are F-760 to F-774.

**31 December 2026.** Work package 7 of proposal 0002, its first part. The job `integration` of `ci.yml` runs `make integration-essential` on the runner `ubuntu-24.04` for every pull request and for every push to the main branch, with the race detector. The essential set is the integration tests of every package except `internal/script`: today `internal/cli`, `internal/remote`, `internal/testserver`, `internal/transport` and the tests of the harness in `internal/ingress/switchtest`. The measurement of the traffic switch stays on request and does not run in the job. On a development machine with 4 processors and other load, with the build caches of Go and Docker filled, the essential set took 108 s to 115 s in three runs; a build of its test programs with an empty build cache took 122 s. The suite of the setup script in `internal/script` took 385 s alone, installs packages from the repositories of three distributions in every run and is left out; it belongs to the scheduled workflow (work package 8). The job has read-only permissions and uses no secret. The job `required` does not need it yet: `integration` is added to its needed jobs when it has passed in three consecutive runs of a pull request and on the main branch. The first runs show what no local run can: whether the test server starts on Docker Engine 28.0.4 of the runner (F-764), whether the tests pass with the OpenSSH client 9.6p1 of its image, and how long the job takes with empty caches.

**31 December 2026.** The cost of the upstream file for each request is measured, which was the first open point of [proposal 0001](../proposals/0001-traffic-switch-by-upstream-file.md). The harness `internal/ingress/switchtest` gained the test `TestUpstreamFileCost`: one trivial application behind Caddy 2.11.9 and two routes that differ only in how the upstream is named, loaded in turn in pairs of runs of 30 seconds, with TLS, without added latency and without a switch. It ran on one amd64 machine with 4 cores (Intel N95, Linux 7.0, Docker Engine 29.1.3) that did other work at the same time; the load average was between 0.5 and 26. The route that reads its upstream from a file used more processor time in the ingress container for each request: 97 ± 29 microseconds at 100 requests per second and 55 ± 8 at 1,000 over HTTP/1.1 with kept connections, and 118 ± 62 and 34 ± 10 over HTTP/2 (mean and 95 % interval over 8 to 15 counted pairs). That is 6 to 14 % of the processor time of the ingress for a request to a trivial upstream. The median latency rose by about 0.1 ms at 100 requests per second in the pairs during which the machine was otherwise calm; over all counted pairs the rise is 0.04 to 0.1 ms and is not resolved from zero, and no difference in the 95th and the 99th percentile was resolved. The highest rate that the machine held steadily beside its other work was 1,000 requests per second. At 2,000 over HTTP/1.1, 9 of 12 pairs had a run that sent more than 1 % of its requests late, and the difference in processor time over all 12 pairs was 36 ± 9 microseconds. Of the 75 pairs at 100 and 1,000 requests per second, 43 are counted: a pair was left out and measured again when other work on the machine changed between its two runs or a run did not hold its rate, by a rule that does not look at the measured values. For each request the ingress opens, reads and closes the file with nine system calls and keeps nothing between requests (F-775); the measured numbers are F-776. A read in a loop without a pause takes 5 to 8 microseconds on the same machine, so the cost was not predictable from the source. The proposal waits for the maintainer (open decision D-076).

**31 December 2026.** Nine of the remaining decisions of [proposal 0002](../proposals/0002-platforms-distribution-and-testing.md) and open decision D-164 are answered, and the answers are recorded under "Decisions". The amendments that waited for them are made: the Homebrew formula is requirement DST-041, with its row in DST-010 and its mention in DST-008; DST-008 and the list of deferred subjects state that the macOS binary is not notarised; DST-016 states that the folders are the same on Linux and on macOS; DST-020 and DST-042 name the current release of Fedora and AlmaLinux 10 (F-777, F-778), and Arch Linux on arm64 is Tier 2; the ten cases that name a reboot of a server say what runs in its place on the hosted runners. The specification has 685 requirements. No answer adds a test by hand: everything named here runs in a job on the hosted runners. The work packages 1, 3, 4, 5, 8, 9, 10 and 11 and the section "Acceptance suite on the Tier 1 platforms" follow the answers. R-3, R-7 and R-11 of the proposal are not answered and stay open decisions D-283, D-287 and D-291. Two questions that the answers met are open decisions D-293, on the state of Debian 13 in a release in which its job passed, and D-294, on the distribution that is compatible with Enterprise Linux 10. The facts are F-777 to F-779. No work package is begun by this change.

**31 December 2026.** The confirmation of declared commands is withdrawn: SEC-012 and the global option `--trust` are removed from the specification with their cases, SEC-011 states that no question precedes a declared command or the reading of a source of a secret and what the documentation says about it, and limit 4 of SEC-003 and the threat model name the trust of the user in the repository as the control. This answers open decisions D-011 and D-012; no milestone of this plan held SEC-012.

**31 December 2026.** Issue #27, with the first half of issue #29. [Decision 0022](../decisions/0022-moby-client-for-the-engine-api.md) is accepted, and the two modules are added with its three conditions: the OpenTelemetry modules at the fixed version, the status of an error answer through the response hook, and a bounded reader of the project for the multiplexed stream. The package `internal/engine/stream` implements the 27 requests of `engine.Engine` over engine streams: every request opens one session of the shared connection with the relay command of HST-032 and closes it before its method returns, so no stream holds a session between two requests; the start of an exec keeps its stream until the output of the process has ended. The API version is negotiated once for an engine. Every error is one of the five types of `internal/engine`. `internal/cli` holds the reach of an operation, which gives `internal/operation` the engine and the script runner of a server over one connection; no command uses it yet. The contract tests (`TestContract`, build tag `integration`) send one table of situations to Docker Engine 29.8.2 and 29.10.2 on the test server and to the model server, with the same expectation. They found these differences, and the model follows the engine now: the start of a container that runs or has exited, a creation that names a network or a volume which does not exist, the removal of a network with a container that was never started, the order of the lookups of a disconnection, the identifier of a network before the first start, the status of six refusals, the answers for a volume and an image that do not exist, and the second start of an exec, which the engine does not refuse (F-664, corrected). The facts are F-780 to F-794. Not covered by the contract tests: a pull that succeeds, which needs a registry that the tests do not have. HST-032 is marked `partial`: its cases name commands that later issues add. The questions of this work are open decisions D-295 to D-299; D-130 is brought up to date.

**31 December 2026.** The passphrase of an SSH key can come from a secret: the key `identity.passphrase_secret` and requirement HST-054 (Release 1) are in the specification with their cases, the facts F-795 to F-804 and threat T-56, and the configuration loader accepts and validates the key, which no connection uses yet. Open decisions D-043 and D-162 are answered as recommended, which changes no behaviour, and D-300 to D-302 are entered.

**31 December 2026.** The workflow that prints the properties of the hosted runners ran once, on the labels `ubuntu-24.04`, `ubuntu-26.04`, `ubuntu-24.04-arm`, `ubuntu-26.04-arm`, `macos-26` and `xcode-27`. What it printed is recorded as facts F-805 to F-819, and F-480 is no longer unverified. The section "What the hosted runners hold" states what follows for the suites and what the run did not show. In short: the four Ubuntu runners hold systemd as the init system, AppArmor in the active state, an SSH server that listens on port 22 of every address, and nftables, iptables and ufw, so the host suite installs none of them; `/dev/kvm` exists on the amd64 runners, where only root and the group `kvm` may open it, and not on the arm64 runners; the Ubuntu 26.04 runners hold the `sync` of uutils beside the `mv` of GNU coreutils; the macOS runners hold the OpenSSH clients 10.5p1 and 10.3p1, a `TMPDIR` of 49 bytes, no container runtime and no `go` on the `PATH`. Whether an SSH server can be used on `xcode-27` and whether step 3 of DST-008 works on macOS are still open. The work packages 1, 4 and 5 name what is settled. One question that the run met is open decision D-303, on the listener of the SSH server of the Ubuntu runners; open decisions D-097, D-165, D-183 and D-291 name the facts that concern them. No work package is begun by this change, and no code and no workflow is changed.

**31 December 2026.** Open decision D-076 is answered: the traffic switch is made by a module of the project in Caddy, in an image of the ingress that the project publishes by a pipeline of its own. [Proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) replaces proposal 0001 and waits for acceptance, and [plan 0003](0003-switch-module-and-ingress-image.md) holds the steps of the work, none of which is begun.

**31 December 2026.** Open decision D-217 is answered: the limit on the size of a release record is removed before the first release. The script that reads a file of the state directory returns one piece of at most 61,440 bytes with the size and the SHA-256 digest of the whole file, and `starshift` puts a file of up to 16 MiB together from its pieces and verifies it ([design.md](../design/design.md), section 3.5). The bound of 65,536 bytes on the output of one script run is unchanged, and the script has one form: no earlier build left another one on a server. The measurements behind the bound: a service that declares only a command takes 2,086 bytes of a release record and each variable of its environment about 135 bytes, so the former limit was met at 29 such services, or at 8 services with 40 variables each. 500 services with 40 variables each take 3.5 MiB, the bound is reached at about 2,240 of them, and decoding a record at the bound allocated 70 MiB. On the test server, over the loopback address, a read took about 20 ms for a file of one piece, 0.25 s for 700,001 bytes, 1.7 s for 4 MiB and 8.6 s for 16 MiB. On one development machine one run of the reading script took 17 ms where the former script took 7 ms, because it starts four utilities in the place of one. The writing side had no such limit: a file is written in one run, and the test server took a file of 16 MiB and one byte. A deployment of 20 services with 40 variables each, its listing and its rollback run through the fixed scripts in `internal/operation`, and `releases` lists a record of several hundred kilobytes on the test server. The reading script was run on Debian 13, Ubuntu 24.04 and Ubuntu 26.04 (F-913, F-914), which is a part of case HST-037-6. The listing of a directory keeps its bound of 61,440 bytes of names, which retention meets at about 890 services with the longest names: open decision D-304. No requirement of the specification named the limit, so none changed, and `state.record_too_large` stays among the codes that the specification does not name (D-240).

**31 December 2026.** Proposal 0003 is accepted, and its amendments are made in the specification, the cases and the design: the traffic switch is made by the switch module (ING-030, ING-049), and the project publishes the image of the ingress by a pipeline of its own (DST-043, DST-044). The three new Core requirements are entered in `internal/tools/speccheck/pending.txt`, and the work is in [plan 0003](0003-switch-module-and-ingress-image.md), whose step 1 is done.

**31 December 2026.** The open decisions on the configuration, the command line, the output, the error codes, the signals and the log files are answered, and each is carried out. The specification of the configuration and of the command line states the readings that the code held, and the cases follow. What changed in behaviour: a configuration file that cannot be loaded has the codes `config.not_found`, `config.ambiguous` and `config.unreadable`, and a command line without a command or with a surplus argument has `usage.missing_command` and `usage.unexpected_argument`; a typed `--short` takes precedence over JSON output that only the variable selects; a command that has nothing to stop writes no line about stopping, and the line after a second signal of a command that changes no server says so; `config show` accepts `--servers` for one server and states a default that is no value of its key in a comment; the defaults of `health.stable_period` and of `assets.keep_releases` follow the keys that bound them; the operation log has the event types `step.output`, `notice`, `service.started` and `service.finished`. The bound of `1s` for parsing is one of processor time (CFG-006). The answers that concern tests and documents are recorded under "Decisions". R-3, R-7 and R-11 of proposal 0002 are answered. The facts are F-830 and F-831. Not done by this change: the published list of codes holds the error codes and does not yet hold the codes of warnings and of configuration diagnostics, and the wording of REL-013 and REL-042 on what the planner sees is left to the work on deployments.

**31 December 2026.** The list of open decisions is tidied after the answers of the day: the sections without an entry are removed, D-175 is settled by the script `state-read`, and the questions that the work met are entered as D-309 to D-340. The answers to the findings O-03 and O-05 of the threat model are carried out in the specification (ING-013, SEC-002 to SEC-004, SEC-021, IMG-033), and `config validate` refuses operator-defined Caddyfile text whose braces do not balance; the credential of the local registry is not built.

**31 December 2026.** Steps 2 and 3 of [plan 0003](0003-switch-module-and-ingress-image.md) are done: the switch module of ING-049 is in the second Go module `caddy/`, with its tests, and `make check` covers both modules. The image of the ingress is built in CI without publishing, and the mechanism `module` of the switch harness runs against it: in 100 switches 1,386,761 requests were sent and none failed (F-939), and the vulnerability check of the second module accepts eight findings in modules that Caddy v2.11.9 requires, by a dated list that the maintainer approved as an exception until the first release (F-940).

**31 December 2026.** The command `deploy` exists for an existing version (`deploy --version`), for application services without a route whose image a registry holds, on one or several servers. `internal/cli` holds the command: it fixes the image set from the configuration, opens the presentation with the local log file, connects, and runs `operation.Deploy` through the reach of the invocation; `deploy --dry-run --offline` prints the plan without a server. `internal/operation` gained what the first deployment needs: the engine of every server is asked first (HST-034), the server is checked before its lock is taken (HST-032, HST-033, HST-037, STA-002, IMG-004), the engine of one server resolves the references of the images to digests before the lock phase and the manifest hash is computed (IMG-028, REL-001), the networks of the project are compared in the preflight phase and the default network is created after the pending record (NET-001 to NET-003), every server looks its images up and pulls what is absent, with the credentials of the registry (IMG-031, IMG-042), and the secrets of the containers are resolved once and reach the containers in their environment (SCT-013, SCT-016). The checks are functions of the new package `internal/check`, which `server check` will share, with one fixed script that reads the facts of a server without starting a program. The engine interface has 28 requests: the lookup of a reference in its registry was added, and a pull carries credentials. The record of engine identities, `.starshift/engines`, is written by the rules of the project file of the host keys. The test server has a registry with a certificate of a test authority, and the contract tests hold a pull that succeeds, the lookup of a reference and the new members of the answers against Docker Engine 29.8.2 and 29.10.2 and the model server; the facts are F-950 to F-959. The matrix of interruptions has a scenario of a first deployment that pulls its image and creates its network, with the answer of each of the two requests lost and the process dead after each. The integration test of the command runs a first deployment, the same version again, a changed definition and image, a container that never becomes ready, a held lock, a signal during the rollout with the run that completes the release, a reference that the registry does not hold, two servers in one invocation, and the built binary as a process. Not built by this change, and refused before a server is changed (`deploy.not_built`, `plan.not_built`): the build of a version and so a deployment without `--version`, the delivery through the local registry, a service with a `build` key, routes, secret files, provisioned files, assets, published ports, stateful services in a deployment, hook entries with `--skip-hook`, the removal of a service that is no longer declared, the keys `registry.additional`, `registry.pull` and `registry.verify`, and the dry run that reads the servers. Not built and not refused: the check that the engine is Docker Engine and no other engine with a compatible API, the comparison of the owner, the group and the exact mode of the state directory, the capacity check, the check of needed services that a run does not replace, the retention of images, and of the output of a failed container the state, the readiness checks and the timing (the kept log tail is shown). The requirements that gained tests are marked `partial` in the list.

**31 December 2026.** The commands `server check` and `server setup` exist. `server check` evaluates the items of HST-044 for each selected server and reports them as findings under the headings Connection, Platform, Docker and State, as text and as the document `server-check/v1`; `server setup` prints the pending steps of HST-047 as one script and, with `--apply`, runs it as `root` after a confirmation, opens a new connection, records the engine identity and evaluates the items again. The checks are shared with `deploy` through `internal/check`: the engine is checked for being Docker Engine by the component that it lists for itself (F-960), and `check.Items`, `check.Examine` and `check.SetupFacts` hold what the two commands add. `internal/script` gained the survey of a server, which reads the platform, the packages and what the setup script would find present, and the probe of a session, with which the sessions that a server permits are counted over ten sessions at once. The engine interface returns the product and the settings of the daemon with its system information; it still has 28 requests. The test server can be started so that the key of the test logs in as `root` (`testserver.StartAdministered`); it holds no program that raises rights. The integration tests run `server check` and `server setup` against a server that is not set up, the printed script as an administrator runs it, a server with `MaxSessions 9`, and the way of a fresh server to its first deployment with the built binary: `server trust`, `server setup --apply`, `server check`, `deploy`. The facts are F-960 to F-967. Not established by `server check`, because the fixed scripts start no utility that reports them (HST-037): the free space of a server (`platform.resources`), and the owner, the group and the exact mode of the state directory (`state.directory`, STA-003). Not built: the type and the fingerprint of the identity in `ssh.authentication`, the items of NET-041 and ING-048, hook entries of `server setup --apply` (refused with `setup.not_built`), and its local log file. Not tested against a real program: the run of the setup script through `sudo -n`, which the unit tests cover with the stand-in for the OpenSSH client and the host suite is to cover on a server.
