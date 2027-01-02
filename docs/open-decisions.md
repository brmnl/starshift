# Open decisions

Questions that only the maintainer can answer. Work does not stop for them: where a question concerns behaviour, the code holds the reading stated here and the requirement stays `partial` in `internal/tools/speccheck/pending.txt`.

An entry is added when a question arises and removed when it is answered. The answer goes where it belongs: into the specification, a decision record in [decisions/](decisions/README.md) or a plan in [plans/](plans/README.md).

## How to answer

Each entry has a number, the options and a recommendation. An answer names the number and the option, for example "D-293: a".

Where the recommendation is the reading that the code already holds, a yes is enough. An entry in a section of readings to confirm states a reading that the code or the documents hold: a yes confirms it, and another answer changes the code. An entry in a section of differences found in the documents names what a document lacks, or states otherwise than another document or the code, and changes no behaviour. The answer "all as recommended" settles every entry at once.

## Start here

These entries are real choices and deserve attention first: D-157, D-274 to D-277, D-293 to D-297, D-300 to D-307, D-334 to D-339, which resolve contradictions and gaps between the specification and the code, and D-340, which the answer on the local registry met. D-157 names two values that only the maintainer can give, D-305 decides what follows when the signature of the ingress image is not confirmed, and D-303 concerns remote access to a hosted runner. The entries in the sections of readings to confirm need only a yes, and the other entries record facts to add or work that is not built.

## Further differences found in the documents

| No. | Difference |
|---|---|
| D-073 | `design/assumptions.md` holds no fact for what the generated SSH configuration relies on: the quoting of arguments, the expansion of `%%` and `${NAME}`, the matching of `Host`, the value `none`, and the text of `ssh -V`. They were observed on OpenSSH 10.2 only and need entries and a check on 8.9 |
| D-074 | By DST-019 the test server is a Tier 2 server: its engine uses the `cgroupfs` driver and no AppArmor. The integration tests therefore see the Tier 2 warnings of `server check` |

## Differences found in the documents, continued

| No. | Difference |
|---|---|
| D-095 | Facts to add or update in `design/assumptions.md`: F-401 does not record that the `sync` of one other implementation refuses an operand that is not valid UTF-8 and that its `mkdir -m` does not set the set-group-ID bit. F-630: in one run of the measurement, requests under the old configuration were not cut when the grace period expired. F-324 and F-631 were confirmed by the measurement |

## Differences found in the documents, third part

| No. | Difference |
|---|---|
| D-113 | Facts to add to `design/assumptions.md`: the behaviour of the OpenSSH client that the shared connection relies on (connection sharing and its persistence, the control commands and their output, the length of the socket path, the connection of its own that a session client opens, the counting of sessions on the server, and the texts of failures). They were observed on OpenSSH 10.2 and need a check on 8.9 |

## Differences found in the documents, fourth part

| No. | Difference |
|---|---|
| D-129 | Facts to add to `design/assumptions.md` (widens D-113): ten behaviours of the OpenSSH client about host keys that the code relies on, among them the debug line from which the code reads the public keys that a server offers, the silent refusal of an unknown key, the literal paths of `GlobalKnownHostsFile`, the lines that name the place of an accepted and of a differing key, and the form of hashed names. All were observed on version 10.2 only |
| D-130 | Facts that the model server lacks about Docker Engine: a wait for a container in the state `restarting`; the start of a container in a state other than `created`, `running` and `exited`; what the restart manager does at a limit of restarts; the removal of a network to which a container that has run is attached; a pull of an image that a registry does not hold, and a pull by a tag; the answers of the classic image store. The model answers each with "not modelled". The other cases of this entry are settled: the contract tests of `internal/engine/stream` observed them at both engine versions, the facts are F-740 to F-748 and F-780 to F-794, and the model gives these answers. A path that an image of the model does not script stays "not modelled", while the engine answers 404 for a path that does not exist (F-782, F-783) |

## Choices from the work on the setup script, the procedures, the output of a run and the defaults

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-157 | `registry.transfer.image`, `ingress.acme.ca` | The specification says that each release fixes the image reference of the local registry and that the default of `ingress.acme.ca` is the production directory of Let's Encrypt. It states no value. `ingress.image` is no part of the question any more: with the amendments of proposal 0003 a release fixes no image of the ingress, and without the key the image is the newest of the supported line in the repository `ghcr.io/brmnl/starshift-ingress` (ING-002) | The maintainer names the reference of the image of the local registry, with its digest, and the address | | The two keys have no default. `ingress.image` has none either until the line is built in step 9 of [plan 0003](plans/0003-switch-module-and-ingress-image.md) |
| D-168 | SVC-053, invariant 7 | Case SVC-053-2 keeps a service `stopped` when the new container of `service start` fails. The check of invariant 7 reports any creation while the record says `stopped` | The design states the order of the record write and the creation for `service start` | | `service start` is not built |
| D-176 | Parts of the procedures that are not built | The health check settings of a container, the files of a container (step 3 of the creation), `service start`, the repair of a missing record, and the orderly stop after a signal. The first is part of issue #79 | Nothing to decide | | Not built |

## Differences found in the documents, sixth part

| No. | Difference |
|---|---|
| D-183 | Not tested for the setup script: arm64, an init system that starts and enables the service, the raising of rights by the account, a relayed socket, AppArmor, a firewall, and a real network file system. Not run for the audit scripts and the setup script: Bash 4.0 and GNU coreutils 8.24. [Proposal 0002](proposals/0002-platforms-distribution-and-testing.md) names the test of each. The host suite tests arm64, an init system that starts and enables the service, the raising of rights by the account, AppArmor and a firewall. The container suite tests Bash 4.0 and GNU coreutils 8.24, and a relayed socket can be arranged in one of its test servers. A real network file system is tried in the host suite: the kernels of the four hosted Ubuntu runners hold the modules `nfsd` and `nfs`, which were not loaded, and the images lack the programs of a server (F-813); whether the modules load was not tried. The same runners hold systemd as the init system, AppArmor in the active state, and nftables, iptables and ufw (F-806, F-807, F-812). The entry is removed when these tests exist ([plan 0002](plans/0002-implementation-and-tests.md), "Work packages of proposal 0002") |

## Choices from the work on `server trust`, the container definition and the identity checks

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-190 | `restart: on-failure:<n>` | No fact states the field that carries the count, so the model server answers "not modelled", and such a service cannot run in the tests against the model | A fact is added | | Not modelled |

## Differences found in the documents, seventh part

| No. | Difference |
|---|---|
| D-199 | Facts to add to `design/assumptions.md` (widens D-129 and D-130): the output of `ssh -G` and the messages of the client when it loads a key, ten behaviours observed on OpenSSH 10.2 only, among them that the client writes no message for a passphrase that it cannot ask for; and for Docker Engine the create fields for the entry point, the command, the working directory and the user, the shell form of a health check, the processor limit, zero as "no limit" for the limit of processes, the read-only root file system, the process namespace, `ALL` for capabilities, the size of a `tmpfs` mount, and that an inspection merges the values of the image |

## Choices from the work on secrets, signals, hooks, the server run, the planner and `lock status`

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-222 | `design/design.md`, section 7.2, rule 5; IMG-043 | The retention of images cannot be built yet: the answer of the Engine for an image that the server does not hold is no fact, the rule needs the records of every project on the server, and the tag has no request | Facts are added and the design states the steps |  | Not built; the references that only deleted records name are returned |

## Differences found in the documents, eighth part

| No. | Difference |
|---|---|
| D-241 | REL-042 and REL-013 are worded for a planner that sees more than a server reports |
| D-242 | Not built, each with the work that brings it: the exemption from the bound of `60s` for a service that is being completed, and the signal lines in the operation log (the deployment); `recover --abort` and the removal of a service that is no longer declared; the results of stateful services in a record; entries with `in: release`, the gate and `--skip-hook`; the warning of DST-027; the effective account and `ssh.implicit_root` of HST-005; `identity.secret` |
| D-243 | Facts to add to `design/assumptions.md` (widens D-199): seven behaviours of `ssh -G` about the lists of known hosts files, observed on OpenSSH 10.2 only. The second half of this entry is done: the invocation names the two system-wide known hosts files, so a test names files of its own, and no test reads below `/etc/ssh` |

## Differences found in the documents, ninth part

| No. | Difference |
|---|---|
| D-272 | Not built in the run of a deployment across servers: the creation of networks (NET-002), the pulls of the preflight phase (IMG-042) and the server checks. OPR-028 is not met: the error of a failed service carries neither the output of its container nor the results of its readiness check |
| D-273 | The engine interface lacks what the run of a task needs: a streaming request for the log with the two output streams apart; the finish time of a container and whether it was killed for lack of memory (`FinishedAt` and `OOMKilled`, F-121); and a request that reads a path of the server, so the existence of the source of a bind mount is not checked (DAT-027) |

## Choices from the work on the Docker checks of `doctor`

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-274 | OPR-023 | OPR-023 says that `doctor` changes nothing on the operator machine. `doctor` itself writes no file. The query of the builders, `docker buildx ls`, makes Buildx write below the configuration folder of Docker: on the first use it creates the folder `buildx` with `.lock`, `current`, `activity`, `defaults` and `instances`, and on every use it writes `buildx/current` again (observed with Buildx 0.30.1). `docker info` writes nothing | a: accepted, and OPR-023 names what the programs of Docker keep for themselves. b: `doctor` does not read the builders, and `local.builder` is worded for that | a | a |
| D-275 | OPR-023, IMG-016 | OPR-023 says that `doctor` contacts no server and no other network service. The `docker` program asks the Docker Engine and the builders that the Docker configuration of the account names. Where a context, `DOCKER_HOST` or a builder names another machine, the program contacts that machine | a: accepted, and OPR-023 says so. b: `doctor` asks only where the engine is reached through a socket of the operator machine, and reports the rest as not checked | a | a. `doctor` opens no connection itself |
| D-276 | SEC-014 to SEC-016, rule 1 of `CONTRIBUTING.md` | No requirement states the environment of the `docker` program on the operator machine | a: `PATH` with its absolute entries, `HOME`, and the variables that select the configuration of Docker, the engine and the builder: `DOCKER_CONFIG`, `DOCKER_CONTEXT`, `DOCKER_HOST`, `DOCKER_TLS`, `DOCKER_TLS_VERIFY`, `DOCKER_CERT_PATH`, `DOCKER_API_VERSION`, `BUILDX_BUILDER` and `BUILDX_CONFIG`. b: the whole environment of `starshift` | a, and the build adds what it needs, such as `SSH_AUTH_SOCK` for `build.ssh` | a |
| D-277 | OPR-023, OPR-024 | The table of OPR-023 gives `skipped` one meaning: a check that this one depends on did not pass. For a configuration that builds no image `local.builder` has nothing to check | a: `skipped`, with the reason in `observed`, and OPR-023 names the case. b: `pass` with the fact, as for `local.docker_client` and `local.git` | a | a. `local.docker_client` stays a `pass` with the fact where Docker is not needed (case OPR-024-1) |

## Readings to confirm, tenth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-278 | `local.docker_client` and `local.builder` (OPR-024, DST-017, IMG-016, IMG-017, IMG-019, IMG-046) | The `docker` program is started only where the configuration builds an image or delivers one through the local registry. Otherwise it is looked for and not started. A Docker Engine that does not answer is a `fail` of `local.docker_client`, because DST-017 needs an engine that the program reaches. The minimum version of Buildx, 0.31.0, also holds where the configuration only delivers through the local registry. A version of Buildx that cannot be compared is a `warn`. `local.builder` is skipped where `local.docker_client` failed or has no result. A named builder that does not exist, and a builder for which Buildx reports an error, is a `fail`. A builder that does not state a platform of the configuration, or that states none because it does not run, is a `warn`: IMG-017 fails such a build with exit class 1 only when a step runs a program of that platform. The image store is checked for a build for several platforms and not for attestations. Where no builder is named and Buildx marks none as selected, the result is `unknown`. A query has `30s` for its answer and may print `1 MiB`; beyond either the result is `unknown`, and the finding states the query and the reason |

## Differences found in the documents, tenth part

| No. | Difference |
|---|---|
| D-279 | Facts to add to `design/assumptions.md`: the form of the output of `docker info --format '{{json .}}'` (`ClientInfo.Version`, `ClientInfo.Plugins` with `Name`, `Version`, `Path` and `Err`, `ServerVersion`, `Driver`; for an engine that does not answer an empty `ServerVersion`, the reason on standard error and the exit status 1) and of `docker buildx ls --format '{{json .}}'` (one object for each builder and the same object again for each node, with `Name`, `Driver`, `Current`, `Err` and `Nodes` with `Name`, `Status` and `Platforms`). Both were observed with Docker 29.1.3 and Buildx 0.30.1 only, which is below the minimum of IMG-046, and only for the default builder of the driver `docker`. The members of a node that does not run and the member `Err` of a node were not observed. F-580 covers the image store |
| D-280 | The scope of rule 3 changed with the answer to D-042. These texts still word the rule as before: `design/threat-model.md`, C-9; decision record 0007, "Consequences"; proposal 0002, which lists D-042 as not touched |

## Choices from the answers to the remaining decisions of proposal 0002

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|
| D-293 | DST-019: the state of Debian 13 after the answer to R-1 | The host suite in a Debian 13 virtual machine runs before every release and reports without blocking. Option b of R-1 says that a release in which the job did not pass names Debian 13 as "verified in a container userspace". DST-019 gives a state only through the two suites of its second table, whose failure blocks a release, and the proposal has no wording for a job that reports. Which state has Debian 13 on amd64 in a release in which the job passed? | a: "verified on a host". The second table of DST-019 gains a row for the job, which establishes that state when it passes and never blocks a release. b: "verified in a container userspace" in every release, and the release notes give the result of the job | a | DST-019 is unchanged, so Debian 13 is named "verified in a container userspace" in every release. Plan 0002 holds the job as one that reports and does not block |
| D-294 | DST-020, DST-042: the distribution that is compatible with Enterprise Linux 10 | The answer to R-10 names the current release of Fedora and one distribution that is compatible with Enterprise Linux 10, tested in its official container image. Two such distributions have an official image for amd64 and arm64: AlmaLinux 10 and Rocky Linux 10 (F-778). Which one is named? | a: AlmaLinux 10. b: Rocky Linux 10. c: both | a: one distribution is asked for, and nothing found separates the two for this purpose | AlmaLinux 10, in DST-020 and in the cases DST-020-1 and DST-042-1 |

## Choices from the work on the client of the Engine API

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-295 | Engine streams and the sessions of a connection (HST-039; `design/design.md`, section 2) | Does the client keep an engine stream for a later request? A kept stream holds one of the eight sessions of the connection while it does nothing, and the lock sessions and the fixed scripts of the same invocation need sessions as well. Without a kept stream every request starts a session, which took about 0.1 s for each request against the test server | a: no stream is kept; a request gives its session back when it ends. b: one stream is kept for a short time, and one session less is free for scripts. c: as the library does by default, up to six streams for 30 seconds | a | a. The start of an exec keeps its stream until the output of the process has ended |
| D-296 | The account of a server in an operation (HST-005; `internal/operation`, `Link.Account`) | `Link.Account` is "the account as the server reports it", and the holder of a lock and the audit log name it. Nothing reports the account: no fixed script prints it, and the effective account of HST-005 is not resolved from the generated configuration yet | a: the effective account of HST-005, from `ssh -G`, when that is built. b: a fixed script that prints the account of the session. c: the account of the configuration | a | c: the reach of a command gives the account that the configuration names, and none where the configuration names none and the SSH configuration of the operator determines it |
| D-297 | The path status of a container (`ContainerStatPath`; F-744, F-783) | The engine answers the path status of a path that does not exist exactly as that of a container that does not exist: 404 without a message. The interface names only the container as an error of the request | a: the client inspects the container after such an answer; a container that does not exist is a `NotFoundError`, and a path that does not exist a `ResponseError` with the status 404. b: the interface gains an error for a path that does not exist. c: the client uses the request that also returns the content, whose answer has a message | a until a caller needs to tell a missing path apart, then b | a. The model server answers "not modelled" for a path that its image does not script |

## Readings to confirm, eleventh part

| No. | Subject | Readings in the code |
|---|---|---|
| D-298 | The client of the Engine API (`internal/engine/stream`; HST-032, HST-038, HST-041) | A request with an empty identifier is not sent and is a `NotFoundError`, a creation without an image a `NoSuchImageError`: no object has an empty identifier, and the library refuses such a request. A specification that the library has no form for, such as a published port outside 1 to 65535 or a text that is no image reference, is a `ResponseError` without a status whose message says that the request was not sent. An answer 404 is a `NotFoundError` only when its message names the object that the request named, in the form of a fact; every other answer 404 is a `ResponseError`. The reason of a conflict is read from the message, among the reasons that the request can meet. A failure that the engine reports in the progress of a pull, after the status 200, is a `ResponseError` without a status. A negotiation of the API version without an answer is a `NoAnswerError` of the request that needed it, and the next request negotiates again. The cause of a `NoAnswerError` is the reason for which the context ended, a `*transport.ConnectionLostError`, or a `*stream.RelayError` with the exit status and the error output of the relay command when it ended before it passed a byte. The archive of an upload is sent with the plain request, which lets a file replace a directory. The limits are choices of the project and no facts: 1 MiB for one frame of a multiplexed stream, 32 MiB for the log that `ContainerLogs` returns, 4096 bytes of the error output of the relay. A request for the log of a container with a terminal is refused as no stream of frames; starshift creates no such container |

## Differences found in the documents, eleventh part

| No. | Difference |
|---|---|
| D-299 | `internal/engine/errors.go` holds the reason `ConflictAlreadyStarted` with the fact F-664. No implementation returns it now: the engine does not refuse the second start of an exec that attaches, and the interface sends no other start. F-672 states the message of a kill request without the words that the engine puts before it (F-791). HST-032, row "Clean sessions", and the code `ssh.unexpected_output` are not built: output of a start-up file on an engine stream is a `NoAnswerError` whose cause is the error of the HTTP client, and the first 200 bytes are not kept. `engine.Info` gives the identifier, the version and the image store; the checks of HST-032 and HST-033 also need the host name, the kernel release, the control group version, the security options, rootless mode and the Swarm state of `GET /info`. The contract tests send no pull that succeeds: the tests have no registry, and a registry of the test behind a reverse forwarding needs the forwarding of the transport, which has no exported form yet. SEC-030 names a recorded list of accepted modules that the build checks; no such list exists, and the allow-list of the linter covers direct imports only. The table of open points of plan 0002 still counts F-448, as decision record 0022 notes |

## Choices from the passphrase of an SSH key from a secret

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|
| D-300 | CLI-004, HST-054 | The program that answers the question of `ssh-add` is `starshift` itself, started through a symbolic link in the runtime directory. CLI-004, "No hidden commands", speaks of commands, options and variables, and names no such way of starting the program | a: CLI-004 names the helper as the one way of starting `starshift` that the help does not show, and says what it does. b: CLI-004 stays as it is, because the helper is no command, option or variable. c: a release holds a second program for the helper | a | b: HST-054 states the helper and what it does, and CLI-004 is unchanged |
| D-301 | HST-054 | `ssh-add` adds a key that has no passphrase without a question (F-800). OpenSSH therefore never reports that `identity.passphrase_secret` was set for such a key; `starshift` sees only that no question came | a: the key is used, and nothing is said. b: the key is used, and a warning names the server and the key `identity.passphrase_secret`, because the operator expects a protected key. c: the connection fails with `ssh.identity_unusable` | b | a |
| D-302 | HST-054, HST-020 | The key `identity.passphrase_secret` is part of the closed set of keys and is validated, and HST-054 is not built. A server with `identity.file` and this key is contacted as without the key: the client asks on a terminal or fails with `ssh.identity_unusable`. A server with `identity.secret` is refused with `ssh.identity_secret_unsupported`, as before | a: until HST-054 is built, a server with `identity.passphrase_secret` is refused before it is contacted, with a code of its own or with a wider meaning of `ssh.identity_secret_unsupported`. b: the key is accepted and has no effect until then | a | b, in the code |

## Questions from the run of the workflow on the hosted runners

One run of the workflow `runner-probe` read the properties of the six runner labels on 31 December 2026 (F-805 to F-819; [plan 0002](plans/0002-implementation-and-tests.md), "What the hosted runners hold"). No fact of it contradicts a requirement or a case. One fact meets a rule of the plan.

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|
| D-303 | Plan 0002, "Use of the hosted runners": the SSH server that the host suite uses | The SSH server of the four hosted Ubuntu runners listens on port 22 of every address of the runner, not on the loopback addresses alone (F-810). The host suite adds an account with a key to that server, and the rules of the plan say that no job opens remote access to a runner. Whether port 22 of a runner can be reached from outside it was not read. Does the job limit the listener before it adds the account? | a: yes. The job limits the listener to the loopback addresses with a setting of `ssh.socket`, and the suite connects to the loopback address. b: no. The listener stays as the image has it; the account accepts only the key that the job creates, and both end with the runner. c: the suite starts a second server of its own on the loopback address and leaves the server of the image as it is | a: it keeps the rule of the plan and tests the server that the distribution ships | Work package 4 of plan 0002 holds option a. On `macos-26` port 22 also listens on every address (F-819); the question is asked for macOS when the further case of DST-020 is written |

## Choices from the work on the size of a state file

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-304 | `design/design.md`, section 3.5, item 8; REL-008 | A file of the state directory is read in pieces up to 16 MiB. The names of a directory are still listed in one run of a fixed script, up to 61,440 bytes. Retention lists `services/`, which holds one record for each service: the bound is met at about 890 services on one server with names of the greatest length of 63 characters, and at about 2,000 with names of 24 characters. Retention then fails after a deployment that succeeded (`retention.failed`). The bound of a release record is reached later, at about 2,240 services with 40 variables each | a: the script lists a directory in pieces, as a file is read. b: keep, and the design states the numbers | b until a project of that size is expected | b |

## Choices from the amendments of proposal 0003

Proposal 0003 is accepted and carried out in the specification, the cases and the design. Its remaining decisions are answered: R-1 a, R-2 a, R-3 a and R-4 b. The entries below are questions that the answers and the amendments met.

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|
| D-305 | ING-002, ING-042, ING-048 | The answer to R-4 is that `starshift` verifies the signature of the ingress image where `cosign` is installed on the operator machine, and states whether it was verified. The proposal gave no wording for it. Three points are not answered: what follows when `cosign` is installed and does not confirm the signature, also because it cannot reach the registry or the signing service; how long `cosign` may take; and what is stated for an image of an operator, which carries no signature of the project | a: the image is refused with a `blocking` finding, `ing.image_signature_invalid`, and nothing is created or replaced, whatever the reason; the limit is `60s`; an image of an operator is stated as not verified. b: as a, but a `cosign` that cannot reach the registry or the signing service counts as not verified, and the image is used. c: a signature that is not confirmed is a warning, and the image is used | a | a, in ING-002, with the cases ING-002-11 to ING-002-13 and ING-042-11 |
| D-306 | ING-002, OPR-023 | Proposal 0003 words the question for a newer image, when the registry does not answer within `10s`, as a check with the result `unknown` and the severity `info`. OPR-023 counts the result `unknown` as a `blocking` finding, which would end `ingress status` and `server check` with exit class 7 and stop a deployment in its preflight phase | a: OPR-023 lets a check state the severity of its result `unknown`, and ING-002 gains the sentence of the proposal. b: an unanswered question is no finding and has no result; the output states that it was not answered | a | b: ING-002 states the limit of `10s` and that an unanswered question fails nothing, and names no result. `ingress status` shows `unknown` for the digest that the tag names, as ING-040 states for a value that was not observed |
| D-307 | ING-030, ING-033; `design/ingress.md`, section 4.4 | A release can change the routes of a service and replace its container. The change of the routes is a change of the ingress configuration, and the traffic switch is not. Neither the proposal nor ING-030 states their order. ING-033 says that a rejected configuration leaves the old container serving and that the new one is removed | a: the change of the configuration first, then the switch. A rejected configuration leaves the old container current. Between the two, for about the time of one request to the module, the old container serves under the changed routes. b: the pointer file first, and one reload that loads the routes and the file together. The routes and the container then change at one moment; a rejected configuration needs the pointer file to be replaced back, which is a second durable write | a | a, in the design. No requirement states the order |

## Differences found in the documents, twelfth part

| No. | Difference |
|---|---|
| D-308 | The amendments of proposal 0003 leave three texts that read on the earlier mechanism, and the proposal lists none of them. DST-038 names, for the return to the previous release by hand, "the change of the ingress configuration and its validation and reload with the commands of Caddy": with the switch module such a return is the replacement of the pointer file of the service and the request to the module to read it, or a restart of the ingress container. Case ING-017-1 says of two traffic switches that "the later configuration contains the result of the earlier one": two switches change no configuration any more, and the case holds for two first deployments. Plan 0002 does not yet name ING-049 in milestone M6, nor a milestone for DST-043 and DST-044 |

## Readings to confirm from the work on configuration and the command line

| No. | Subject | Readings in the code |
|---|---|---|
| D-309 | CLI-031; `reference/error-codes.md` | The published list holds the error codes only. About 51 diagnostic codes of the configuration and 8 warning codes are in no published list, although CLI-031 speaks of a complete list. The list is the register of the error codes, and CLI-031 gives the diagnostic codes the same stability. Extending the list is separate work |
| D-310 | TSK-006, TSK-007: `run --servers` with a group | `all`, a group and a pattern select among the servers of the base service. Only a server named in full that lacks the service is an error |
| D-311 | SVC-019: `stable_period` with a readiness timeout of `1s` | The default of `stable_period` is then `1s`, which is not shorter than the timeout, so such a service cannot become ready. The static validation does not refuse it |
| D-312 | CFG-006 | The timing test of loading a configuration is not run on a slow machine. Case CFG-006-4, a file of 1 MiB with more than 100,000 values, is written as a case and has no test |
| D-313 | CFG-043 | A default that is stated in words appears as a comment in the YAML form of `config show` only. The JSON document holds values only |

## Readings to confirm from the work on servers and security

| No. | Subject | Readings in the code |
|---|---|---|
| D-314 | HKS-010: the health command | An entry with `in: release` and a string of `health.command` run in a container as `/bin/sh -c <text>`, without `--` before the text. This stays as it is: the answer on `--` named the commands on the operator machine only |
| D-315 | STA-025 | `server setup --apply` on a server without a state directory leaves an audit entry `end` without an entry `start`. This stays as it is |
| D-316 | CLI-034 | `server trust` and `lock status` accept no `--log-file` yet. They will accept it once the operation log is written for them; the specification is unchanged |
| D-317 | CLI-031 | The code `ssh.shared_address` was removed, although CLI-031 says that a code never changes. A removal before the first release is allowed, and `CHANGELOG.md` states it |
| D-318 | SCT-026 | The check that a server receives only the secrets that the configuration gives it is not built for a rollback, `recover`, `service start` and `service restart`. It is planned in `internal/planner` with milestone M7 |
| D-319 | HST-011 | The generated SSH configuration is named `ssh_config.<server name>`. The control socket has a name that is not derived from the server. This stays as it is |
| D-320 | SCT-028 | The JSON escapes `\u0008` and `\u000c`, which a Docker built with a Go before 1.22 writes, are not among the known encodings of a secret. They are not covered |
| D-322 | HST-039, HST-044 | The check `ssh.sessions` opens 10 sessions, above the working limit of 8. It requires 8 and warns below 10 |
| D-323 | F-851 | That the cancellation of a forwarding which does not exist reports success is unverified. It is settled in milestone M10 |
| D-324 | HST-037 | The version of util-linux from which `flock` has the option `-E` is not confirmed at the source. HST-037 names the option and no version |

## Readings to confirm from the work on deployments and records

| No. | Subject | Readings in the code |
|---|---|---|
| D-325 | CLI-009 | A pull of an image has no limit of its own: only `--timeout` and a signal end it. A limit on a pull without progress would be a new feature |
| D-326 | REL-004: a clock that cannot be read | When the clock of a server cannot be read (`server.clock_unreadable`), the command ends with exit class 4, before the audit entry `start`. The alternative is exit class 1 |
| D-327 | SVC-018 | `health.start_period: 0s` with a command check is sent to Docker as zero. Only SVC-018 states that `0s` is the same as leaving the key out |
| D-328 | STA-025 to STA-028 | A shortened audit entry carries no mark. This stays as it is |
| D-329 | STA-009 | `rollback <release>` knows its release before the lock is taken and could state it in the holder file. No command states one |
| D-330 | TSK-011 | A task run holds no lock and reads no clock of a server, so the name of its kept log tail carries the time of the operator machine. This stays as it is; `run` is not built |
| D-331 | OPR-024 | `local.shell` checks the path of the shell that `internal/hook` uses. `internal/secret` holds an equal constant of its own, and no test ties the two. This stays as it is, and a test should tie them |
| D-332 | OPR-023 | A finding whose result is `pass` can carry a remediation, where its fact calls for an action. OPR-023 states the same |
| D-333 | REL-003 | A release can be recorded a second time, with other content, below a newer record that succeeded. Every command takes the newest record |

## Contradictions and gaps from the work on servers, state and records

Each entry names what the specification states and what the code or another document does. The specification is the source of truth, so the recommendation is that the code or the other document follows it, unless the entry says otherwise.

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-334 | SCT-030, row "Core dumps" | SCT-030 says that `starshift` disables core dumps for its own process, and case SCT-030-5 tests that the limit of the size of a core file is 0. No code sets the limit | a: `starshift` sets the limit of the size of a core file of its own process to 0 when it starts, with the test of case SCT-030-5. b: SCT-030 drops the row | a | Not built |
| D-335 | STA-002 | By STA-002 a changing command that finds no state directory is refused with exit class 4, and the message names `starshift server setup`. When a lock session finds no state directory, the code reports `lock.session_failed` and names `starshift server check` | a: the code follows STA-002: the lock session reports `state.directory_missing` and names `starshift server setup`. b: STA-002 names the code and the command of the lock session | a | `lock.session_failed`, naming `starshift server check` |
| D-336 | SEC-018 | By SEC-018, where a component of a path inside the state directory that must be a directory is a symbolic link or no directory, `starshift` writes nothing and stops with exit class 4, naming the path. A path that is refused during a run is reported as `server.lost`, not as `state.directory_unusable` | a: the code follows SEC-018: such a refusal is `state.directory_unusable` with exit class 4 and names the path. b: SEC-018 names `server.lost` | a | `server.lost` |
| D-337 | `design/design.md`, section 3.4; the script that reads the audit log | The design says that the scripts which read state files and the script that reads the locks tell a state directory that does not exist from one that is refused, and that a server without a state directory is never read as one on which nothing is recorded. The script that reads the audit log cannot tell the two apart | a: the script that reads the audit log tells them apart in the same way, with `state.directory_missing` and `state.directory_unusable`. b: the design names the audit log as an exception | a | The two are not told apart |
| D-338 | `design/locking.md`, section 5; `design/design.md`, section 3.2 | Section 5 of the design of the locks lists three files that are changed without the check of every file change. The table of section 3.2 of the design lists six: the lock files, the holder file of a lock, `VERSION`, the eviction files, the audit log and the kept log tail of a run's own task container | a: section 5 refers to the table of section 3.2 and lists none itself, so that one document owns the list. b: section 5 lists all six | a | Not applicable: no code depends on the wording |

## Contradiction in the acceptance test of the traffic switch

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-339 | ING-036; [proposal 0003](proposals/0003-traffic-switch-by-a-caddy-module.md); [plan 0003](plans/0003-switch-module-and-ingress-image.md) | ING-036 counts in a part of its own only the failed requests during the changes of the configuration that the client library wrote more than once, whose later attempt got a complete and correct 2xx response and whose first attempt no application recorded. The column `repeated` of the harness `internal/ingress/switchtest` counts every failed request that the client library wrote more than once, during the switches as well | a: the harness follows ING-036 and counts in that column only the requests that ING-036 names. b: ING-036 also states the wider count as a measured value | a | The harness is unchanged |

## Question from the work on hook entries

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-524 | HKS-013; [spec/00-overview.md](spec/00-overview.md), section 7 | By HKS-013 the failure of an entry of `on-failure` or `finally` is a warning and never changes the exit class. A command that succeeded and whose `finally` entry failed therefore ends with exit class 0, although `starshift` detected a failure. After every other outcome the exit class is not 0 already, and `on-failure` does not run after a success, so the question concerns `finally` after the outcome `succeeded` or `unchanged` only | a: such a failure ends the command with exit class 6, and the error states that the command itself completed, so that nobody repeats it. The recorded state of the release stays as it is, and every exit class other than 0 stays. HKS-013, and CLI-029 where it lists the cases of class 6, are amended. A pipeline then reports a failed notification or clean-up as a failed step. b: as today, a warning and exit class 0 | a | b: a warning, and the exit class stays |

## Question from the answer on the local registry

The answer to the finding O-05 of [design/threat-model.md](design/threat-model.md) is carried out in IMG-033, SEC-002 and SEC-021: the local registry answers only requests with a random credential of the invocation. The form in which the registry is given the credential is a fact to establish in milestone M10.

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|
| D-340 | SEC-026, IMG-033 | SEC-026 says that the only file to which `starshift` writes a secret value on the operator machine is the temporary Docker configuration directory of an action on a registry with declared credentials. The push of `starshift` to the local registry is made through the `docker` program of the operator machine, which takes the credential of a registry from a Docker configuration, and the registry may need the credential, or a value derived from it, in a file of its own | a: SEC-026 names the temporary Docker configuration directory of the push to the local registry, and the file of the registry where the fact of M10 needs one, with the modes of its table. b: the credential reaches neither program through a file, and a fact of M10 is sought for that form | a | SEC-026 is unchanged; nothing is built |

## Contradiction between the pending certificate and the network connections

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-600 | TLS-005, SEC-020 | By TLS-005 the warning `tls.certificate_pending` gives the result of a TCP connection from the operator machine to ports 80 and 443 of each address that the host name resolves to. The table of SEC-020 has no row for such a connection. Its row for TLS-006 covers the resolution of the names only and states that no connection to a resolved address is opened for that purpose. An address that a record names can belong to a machine that has nothing to do with the project | a: SEC-020 gets a row for these connections: to ports 80 and 443, only after the wait ended with a pending certificate, with no byte sent. The same row can later hold the checks of `doctor --reachability` (NET-038), which open connections of this kind. b: TLS-005 gives the connections up, and the warning names the command for the reachability of the ports instead | a | The warning names the host name and quotes the issuance errors, and opens no connection |

## Question from the certificate check

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-344 | TLS-005, TLS-004 | The certificate check after an activation verifies the certificate of a host name of the mode auto against the root certificates of the ingress image. The key `ingress.acme.ca` of TLS-004 may name a private certificate authority, whose certificates lead to no such root, so the check would find no certificate and warn with `tls.certificate_pending` after every such activation. `ingress.acme.ca_root` names the root to trust when talking to the directory, which need not be the root of the certificates that the authority issues | a: where `ingress.acme.ca_root` is set, the check also trusts that file, and TLS-004 states that it names the root of the issued certificates as well. b: a further key names the root of the issued certificates. c: the check trusts the roots of the image only, and the warning stands for a private authority | a | TLS-004 is not built; the check trusts the roots of the image and, for a test, the root file of the hook `acme` |

## Questions from the connections through jump servers

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-590 | HST-011, HST-015 | With the operator profile, two hops of one route with the same host and different ports cannot both have their settings from the SSH configuration of the operator: OpenSSH selects a section by the host name alone. The isolated profile gives the first of them a generated name and supports the route | a: the operator profile refuses such a route with exit class 3 and names the two hops. b: it uses the generated name as well, and the sections of the operator for that host do not apply to the jump server, which the documentation states. c: as b, with a final pass over the included files (`Match final all`), which changes the order in which the settings of the operator take effect for every hop | a | a |
| D-591 | HST-015, SEC-014 | When an attempt to connect through jump servers is given up, the processes of the jump servers have to be ended. On Linux `starshift` finds them in `/proc`. On macOS they are found only with a further program, `/bin/ps`, and SEC-014 names the programs that `starshift` starts | a: add `/bin/ps` at its fixed path to SEC-014, for macOS only. b: start no further program; such a process ends by itself, at its own time limit or when the hop closes the connection, and one that asks for a passphrase stays until it is answered | a | b |
