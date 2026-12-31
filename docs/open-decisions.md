# Open decisions

Questions that only the maintainer can answer. Work does not stop for them: where a question concerns behaviour, the code holds the reading stated here and the requirement stays `partial` in `internal/tools/speccheck/pending.txt`.

An entry is added when a question arises and removed when it is answered. The answer goes where it belongs: into the specification, a decision record in [decisions/](decisions/README.md) or a plan in [plans/](plans/README.md).

## How to answer

Each entry has a number, the options and a recommendation. An answer names the number and the option, for example "D-003: a".

Where the recommendation is the reading that the code already holds, a yes is enough. The answer "all as recommended" settles every entry at once.

## Start here

These entries are real choices and deserve attention first: D-013, D-014, D-038 to D-041, D-078, D-079, D-096 to D-102, D-114, D-117 to D-123, D-133 to D-135, D-137 to D-146, D-157 to D-161, D-163, D-165 to D-176, D-185 to D-193, D-200 to D-216, D-218 to D-233, D-244 to D-250, D-252 to D-266, D-274 to D-277, D-283, D-287, D-291 and D-293 to D-297. D-157 names two values that only the maintainer can give. D-186 fixes the form of a hash that release records will hold. D-200, D-201 and D-218 concern security. D-244 decides whether an interrupted release can be continued when its services need each other. D-274 and D-275 state what the `docker` program does when `doctor` asks it, against two sentences of OPR-023. D-283, D-287 and D-291 are the remaining decisions of proposal 0002 that are not answered: amendments of the specification wait for them. D-293 and D-294 are questions that the answers to the other remaining decisions met. D-295 to D-297 concern the client of the Engine API. D-300 to D-302 come from the passphrase of an SSH key that a secret supplies (HST-054). D-303 is a question that the run of the workflow on the hosted runners met. D-304 concerns the number of services that one server can hold. The entries under "Readings to confirm" need only a yes. [Proposal 0003](proposals/0003-traffic-switch-by-a-caddy-module.md), which carries out the answer to the former entry D-076, is accepted, and its remaining decisions R-1 to R-4 are answered and carried out in the documents. D-305 to D-307 are choices that these answers and the amendments met, and D-308 is a difference that the amendments left.

## Questions on the specification

| No. | Requirement | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|

## Questions on the project

| No. | Subject | Question | Options | Recommendation | Needed |
|---|---|---|---|---|---|

## Questions on security

They come from section 8 of [design/threat-model.md](design/threat-model.md), which describes each finding in full.

| No. | Finding | Question | Options | Recommendation | Needed |
|---|---|---|---|---|---|

## Differences found in the documents

They were found while the decision records were written. Each needs a correction of wording by the maintainer; none changes behaviour.

| No. | Difference |
|---|---|
| D-016 | The check for another writer to a volume: `spec/00-overview.md`, section 6.5, limit 10, and `spec/18-deferred-and-excluded.md` say it is made "within one project". DAT-028 and `design/design.md`, section 5.3, check containers of any project. The design, section 11, limit 11, has the precise form: under the lock of one project |
| D-017 | `spec/00-overview.md`, section 6.1, says that the ingress accepts new requests throughout. ING-035, limit 2, allows a request on a new connection to fail at a switch. Section 6.2 covers it, but 6.1 reads stronger than the limit. The amendments of proposal 0003 end the difference: a traffic switch reloads nothing, and limit 2 then concerns changes of the configuration only. The entry is removed when they are made |
| D-018 | The accepted limits are numbered differently in `spec/00-overview.md`, section 6.5 (13 items), and `design/design.md`, section 11 (11 items). Section 6 of the design writes "limit 7" for a subject that is limit 6 in the overview |
| D-019 | ING-002 names Caddy 2.11.9 as the tested version, while the acceptance test of ING-036 has not run yet. With the amendments of proposal 0003, ING-002 names no tested version: an image of the ingress is published only after the test has passed with it. The entry is removed when they are made |

## Further choices

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|

## Readings to confirm

The code holds each reading. A yes confirms it; another answer changes the code.

| No. | Requirement | Question | Reading in the code |
|---|---|---|---|

## Further differences found in the documents

| No. | Difference |
|---|---|
| D-072 | `design/design.md`, section 2, lists five options that are enforced on the command line; HST-012 marks eight. The same section lists `SSH_AUTH_SOCK` and `TERM` without the conditions of HST-013. The code follows the specification |
| D-073 | `design/assumptions.md` holds no fact for what the generated SSH configuration relies on: the quoting of arguments, the expansion of `%%` and `${NAME}`, the matching of `Host`, the value `none`, and the text of `ssh -V`. They were observed on OpenSSH 10.2 only and need entries and a check on 8.9 |
| D-074 | By DST-019 the test server is a Tier 2 server: its engine uses the `cgroupfs` driver and no AppArmor. The integration tests therefore see the Tier 2 warnings of `server check` |

## The traffic switch

The mechanism of the traffic switch, the former entry D-076, is answered: a module of the project in Caddy, in an image that the project publishes. [Proposal 0003](proposals/0003-traffic-switch-by-a-caddy-module.md) carries the answer out. It is accepted, and its amendments are made in the specification: the amendments that the entries D-017 and D-019 wait for are among them. The entries below are brought up to date; what R-3 a answered of D-078 and D-079 is stated in each.

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-077 | `design/ingress.md`, section 3; ING-009 | The design sent its requests to the administration endpoint at `http://localhost:2019`. In the official image this fails: `localhost` also resolves to the IPv6 loopback address, where nothing listens. With the address `127.0.0.1` it works. With the amendments of proposal 0003 the design names `127.0.0.1:2019` for the requests to the switch module, and the request for the list of upstreams is gone. ING-009 still names the listener as `localhost:2019` | a: ING-009 stays, because it names the listener and not the address of a request. b: ING-009 names `127.0.0.1:2019` as well | a | The design names `127.0.0.1`; ING-009 is unchanged |
| D-078 | ING-036, ING-035 | In the acceptance test, a reconnection of a WebSocket connection of the other application that fails at a change of the ingress configuration is an "other failure", which fails the test. It is also a request on a new connection at the moment of a change, which limit 2 of ING-035 leaves unprotected. For the traffic switch the question is answered by R-3 a of proposal 0003: a switch closes no such connection, and a connection that is closed during the switches fails the test (case ING-036-7). The question stays for the 20 changes of the configuration that the test makes after its switches | a: it counts with the requests that failed before their admission. b: it fails the test | a | b, as ING-036 is written |
| D-079 | ING-036 | "Clients do not retry." Common clients send a request again, without telling their caller, when the server provably did not process it: when HTTP/2 refuses it, or when a kept connection was closed before the request was read. Does such a request count as failed? For the traffic switch the question is answered by R-3 a of proposal 0003: no request may fail at a switch, of whatever kind, and a request that a common client would send again fails the test as any other (case ING-036-8). The question stays for the measured value at the changes of the configuration, which decides nothing about an image. More than half of the failed requests of the measurement of the reload are of this kind | a: counted separately in the measured value. b: counted with the others | a | b; the result lists them in a column of their own |

## Further readings to confirm

| No. | Subject | Readings in the code |
|---|---|---|
| D-084 | Files of the state directory (`design/design.md`, section 3) | `<seq>` in the name of a release record is not padded. An audit line carries no `format`. `scope` is the text `all` or a list of names. `error` is kept as written. State files are indented by two spaces, with the members in the order of the design and unknown members after them. In a file of format 1, a value outside a closed set makes the file unreadable |
| D-085 | Fixed scripts (HST-036, `design/locking.md`, section 5) | The constant command is `bash --noprofile --norc -s`, and the script and its values arrive on standard input. A step lock that is not obtained within `5s` changes nothing and is reported to the caller, which decides. A directory component that is missing is refused like one that is no directory. The mode of an existing directory is not corrected |
| D-086 | Errors of the state directory (STA-005, STA-012, SEC-018) | No code is defined for an unreadable state file, a lost lock or a refused path. They are typed errors until a command reports them; only `state.unsupported_format` is a code |

## Differences found in the documents, continued

| No. | Difference |
|---|---|
| D-091 | `design/design.md`, section 3.3, lists the fields of an audit line without `hooks`; STA-025 has it. The same section says that every JSON file carries `format`, and no list of the fields of the audit line has it |
| D-092 | `design/design.md`, section 3.2, says that every file except lock files, the audit log and the log tail of a task is changed after the check of `design/locking.md`, section 5. The holder file cannot be, and `VERSION` is written by `server setup` without a lock. Neither is in the list of exceptions |
| D-093 | `design/design.md`, section 3.4, names the repair of a service record as `deploy`, `rollback` or `recover`; STA-005 names `recover --resume` or `recover --abort` |
| D-095 | Facts to add or update in `design/assumptions.md`: F-401 does not record that the `sync` of one other implementation refuses an operand that is not valid UTF-8 and that its `mkdir -m` does not set the set-group-ID bit. F-630: in one run of the measurement, requests under the old configuration were not cut when the grace period expired. F-324 and F-631 were confirmed by the measurement |

## Choices from the work on configuration, connection and locks

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-100 | `design/locking.md`, section 4 | The rule "no changing request unless a heartbeat was answered at most `20s` ago" counts from the arrival of the answer. The lifetime of the session counts from the arrival of the heartbeat. With a slow answer a request is permitted up to about `39s` after the session last heard a heartbeat, which is after it may have ended | a: the rule counts from the time the answered heartbeat was sent. b: as written | a | b, as the table is written |
| D-102 | CFG-007, SCT-017, DAT-031 | The requirements say that a file mode is written in quotes. Is `mode: 0400` without quotes an error? | a: an error, as the text says. b: accepted | a | b |

## Readings to confirm, continued

| No. | Subject | Readings in the code |
|---|---|---|
| D-107 | Locks (STA-009 to STA-013, `design/locking.md`) | Every server is tried once, then all locks are released, and the error names every server that refused. The session creates the directory and the files of its lock; without `locks/` it refuses. A freeze file applies when its name exists. Only a held lock is tried again. An eviction file names an operation when its first 4096 bytes hold `"operation"` and the identifier in quotes. A lost server has its sessions ended at once. A held server-wide lock in a deployment is reported by the deployment as a failed traffic switch |

## Differences found in the documents, third part

| No. | Difference |
|---|---|
| D-112 | `design/locking.md`, section 3, says that no child keeps the descriptor of the lock file; the program that places the lock must inherit it for that one call. "A command waits up to `30s`" follows the wall clock of the server, because the shell of the minimum version has no other clock. The holder file is written "durably (section 3.2)", while section 3.2 requires a check that a session cannot make (widens D-092). HST-037 names neither the options of `flock` nor the utilities `mkdir`, `chmod`, `mv` and `rm` that the session needs (widens D-094) |
| D-113 | Facts to add to `design/assumptions.md`: the behaviour of the OpenSSH client that the shared connection relies on (connection sharing and its persistence, the control commands and their output, the length of the socket path, the connection of its own that a session client opens, the counting of sessions on the server, and the texts of failures). They were observed on OpenSSH 10.2 and need a check on 8.9 |

## Choices from the work over a real connection

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-114 | `internal/lock` | After a fixed script reports a lost connection, the lock of that server still counts as held until its next heartbeat fails, measured `9.8s`. No change can be sent in that time, but the state shown is wrong for that long | a: the server counts as lost at once. b: keep | a | b |
| D-115 | `design/locking.md`, section 3 | Over SSH a session cannot be killed "at once": it ends, and the shell on the server reads the end of its input, so the holder file ends empty. A killed local session leaves it stale. The design describes only the second | a: the design states both. b: keep | a | Both happen, each with its runner |
| D-116 | D-100, measured | On a path that stops passing data, the lock was free after `27.8s` to `28.0s`, and the operation knew of the loss after `27.8s` to `28.0s`: no margin between the two | It supports option a of D-100 | See D-100 | See D-100 |

## Choices from the work on host identity, the engine, the source rules and validation

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|

## Readings to confirm, fourth part

| No. | Subject | Readings in the code |
|---|---|---|

## Differences found in the documents, fourth part

| No. | Difference |
|---|---|
| D-129 | Facts to add to `design/assumptions.md` (widens D-113): ten behaviours of the OpenSSH client about host keys that the code relies on, among them the debug line of D-117, the silent refusal of an unknown key, the literal paths of `GlobalKnownHostsFile`, the lines that name the place of an accepted and of a differing key, and the form of hashed names. All were observed on version 10.2 only |
| D-130 | Facts that the model server lacks about Docker Engine: a wait for a container in the state `restarting`; the start of a container in a state other than `created`, `running` and `exited`; what the restart manager does at a limit of restarts; the removal of a network to which a container that has run is attached; a pull of an image that a registry does not hold, and a pull by a tag; the answers of the classic image store. The model answers each with "not modelled". The other cases of this entry are settled: the contract tests of `internal/engine/stream` observed them at both engine versions, the facts are F-740 to F-748 and F-780 to F-794, and the model gives these answers. A path that an image of the model does not script stays "not modelled", while the engine answers 404 for a path that does not exist (F-782, F-783) |

## Choices from the work on the audit log, the first commands, the inventory and secrets

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-134 | `design/locking.md`, section 6, item 5, against HST-038 | The wait for the audit lock is "at most `30s`", and the deadline of a fixed script is `30s`, so the wait can never end in time | a: the design states a wait of `25s`. b: keep | a | a |
| D-135 | STA-028, `design/locking.md`, invariant 8 | A reader of the audit log "takes no lock". Without one, a move of the full file between the opening of the two files hides entries | a: the reader takes the audit lock in shared mode for the moment in which it opens both files. b: no lock, and the gap is accepted | a | a |
| D-141 | CFG-028 against REL-022 | A disabled service that a release record still names: CFG-028 refuses the selection, REL-022 treats its containers as those of a service that is no longer defined | a: refused. b: treated as no longer defined, so that `remove` can clean up | b for `remove` and `status`, a for the others | a |

## Readings to confirm, fifth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-148 | Audit log (STA-025 to STA-027) | An append is flushed for the file and for the state directory, and a failed flush is an error. An entry above 4096 bytes loses the last name of its longest list until it fits, without a mark. `error` holds the error code, never a message. `exit_class` of `run` and `exec` is the exit status of the command, 0 to 255. `operator` and `account` are 1 to 128 bytes of visible characters without white space. "Had succeeded" includes the outcome `unchanged`. A reader takes the first `2MiB` of each file. Every command of `design/design.md`, section 6, has a kind; whether `server setup` and `lock evict` write entries is open. The scripts were run on Bash 5.3 only, not on Bash 4.0 |

## Differences found in the documents, fifth part

| No. | Difference |
|---|---|

## Choices from the work on the setup script, the procedures, the output of a run and the defaults

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-157 | `registry.transfer.image`, `ingress.acme.ca` | The specification says that each release fixes the image reference of the local registry and that the default of `ingress.acme.ca` is the production directory of Let's Encrypt. It states no value. `ingress.image` is no part of the question any more: with the amendments of proposal 0003 a release fixes no image of the ingress, and without the key the image is the newest of the supported line in the repository `ghcr.io/brmnl/starshift-ingress` (ING-002) | The maintainer names the reference of the image of the local registry, with its digest, and the address | | The two keys have no default. `ingress.image` has none either until the line is built in step 9 of [plan 0003](plans/0003-switch-module-and-ingress-image.md) |
| D-167 | `design/design.md`, section 3.1 | The name of a kept log tail holds the time. A leftover whose removal is never confirmed gets a new tail from every run that clears it, and with the limit of 20 tails it pushes out the others | a: the name holds the identifier of the container in place of the time. b: keep | a | b; a test documents it |
| D-168 | SVC-053, invariant 7 | Case SVC-053-2 keeps a service `stopped` when the new container of `service start` fails. The check of invariant 7 reports any creation while the record says `stopped` | The design states the order of the record write and the creation for `service start` | | `service start` is not built |
| D-175 | Reading of a state file | No fixed script read a file, although the state package says that files are read through them. A script `state-read` is part of issue #80 | Nothing to decide | | In work |
| D-176 | Parts of the procedures that are not built | The health check settings of a container, the files of a container (step 3 of the creation), `service start`, the repair of a missing record, and the orderly stop after a signal. The first is part of issue #79 | Nothing to decide | | Not built |

## Readings to confirm, sixth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-178 | Procedures of a service (`design/design.md`, sections 4 and 5; plan 0002) | The kept log tails of the second run are not compared with those of the run without an interruption: there may be more, never fewer, and each must belong to a service that the run knows. A failed write of the current container ends the procedure with no further change. The fallback of stop-first to the previous release applies only in the run that set the mark. An empty log gives no tail. A pull has no deadline of its own. A storage conflict inside a procedure has exit class 1; a failed retirement in a removal has exit class 5 |

## Differences found in the documents, sixth part

| No. | Difference |
|---|---|
| D-183 | Not tested for the setup script: arm64, an init system that starts and enables the service, the raising of rights by the account, a relayed socket, AppArmor, a firewall, and a real network file system. Not run for the audit scripts and the setup script: Bash 4.0 and GNU coreutils 8.24. [Proposal 0002](proposals/0002-platforms-distribution-and-testing.md) names the test of each. The host suite tests arm64, an init system that starts and enables the service, the raising of rights by the account, AppArmor and a firewall. The container suite tests Bash 4.0 and GNU coreutils 8.24, and a relayed socket can be arranged in one of its test servers. A real network file system is tried in the host suite: the kernels of the four hosted Ubuntu runners hold the modules `nfsd` and `nfs`, which were not loaded, and the images lack the programs of a server (F-813); whether the modules load was not tried. The same runners hold systemd as the init system, AppArmor in the active state, and nftables, iptables and ufw (F-806, F-807, F-812). The entry is removed when these tests exist ([plan 0002](plans/0002-implementation-and-tests.md), "Work packages of proposal 0002") |

## Choices from the work on `server trust`, the container definition and the identity checks

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-186 | REL-002 | The requirement names a canonical serialisation of a definition and does not define it. The code holds scheme 1: the JSON form in UTF-8 without white space; members ordered by the bytes of their names; only `"`, `\` and characters below U+0020 escaped; integers only; durations as texts such as `1m30s`; lists whose order decides nothing sorted. The hash is written `1:` and the SHA-256 digest in 64 lower-case hexadecimal characters. Once a release record holds such a hash, the form changes only with a new scheme | a: REL-002 states this form. b: another form, before the first release | a | a |
| D-187 | REL-002 against SVC-013 | The table of REL-002 leaves "the host name" out of the hash, as a value composed from the server name or the release identifier. By SVC-013 the host name is the service name or the key `hostname`, composed from neither | a: the host name is in the hash, so a changed `hostname` replaces the container, and the row is reworded. b: it stays out | a | a |
| D-188 | REL-002 | Keys that the table does not name: `working_dir`, `init` and `exceptions` are in the hash; `replacement`, `needs` and `port` are not. The hash covers the health settings as configured, not the check that follows from the image, so it needs no look at the image | a: confirm, and the table names them. b: other | a | a |
| D-190 | `restart: on-failure:<n>` | No fact states the field that carries the count, so the model server answers "not modelled", and such a service cannot run in the tests against the model | A fact is added | | Not modelled |

## Readings to confirm, seventh part

| No. | Subject | Readings in the code |
|---|---|---|
| D-195 | Container definition (SVC-004, SVC-017, SVC-018, SVC-036, DAT-021) | A duration of zero for a health setting is the same as no key. The start interval of `1s` applies only where the service sets none. `pids_limit: unlimited` is 0 in the request. `logging.driver: engine-default` gives no logging configuration in the request. A managed volume is named `<project>-<environment>-<name>`. Of an image reference only the digest after the last `@` is read. A command written as a string is split by the rules of the package; a quote that is not closed ends with the text. A command of white space only passes validation and is refused when the definition is built |

## Differences found in the documents, seventh part

| No. | Difference |
|---|---|
| D-199 | Facts to add to `design/assumptions.md` (widens D-129 and D-130): the output of `ssh -G` and the messages of the client when it loads a key, ten behaviours observed on OpenSSH 10.2 only, among them that the client writes no message for a passphrase that it cannot ask for; and for Docker Engine the create fields for the entry point, the command, the working directory and the user, the shell form of a health check, the processor limit, zero as "no limit" for the limit of processes, the read-only root file system, the process namespace, `ALL` for capabilities, the size of a `tmpfs` mount, and that an inspection merges the values of the image |

## Choices from the work on secrets, signals, hooks, the server run, the planner and `lock status`

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-218 | REL-004 | The times of a release record "come from the clock of the server". The writing script writes the content as it is given, and the code uses the clock of the operator machine | a: the script stamps the time on the server. b: the requirement names the clock of the operator machine | a | b |
| D-219 | `design/design.md`, section 3.1 | No document says who creates `releases/`, `services/` and `logs/` in the state directory | a: the first run creates them. b: `server setup` creates them | a | a |
| D-221 | REL-008, `design/design.md`, section 3.3 | Read literally, REL-008 keeps every failed record of the current release beyond the kept number. The design says "a record that a service record names" where REL-008 says "recorded for a service without a container" | a: every record of a release that a container label or a service record names is kept. b: other | a | a |
| D-222 | `design/design.md`, section 7.2, rule 5; IMG-043 | The retention of images cannot be built yet: the answer of the Engine for an image that the server does not hold is no fact, the rule needs the records of every project on the server, and the tag has no request | Facts are added and the design states the steps |  | Not built; the references that only deleted records name are returned |
| D-223 | REL-027, first rule | "A server that runs a service which another service needs comes no later than the first server that runs a service needing it." Read for every such server, two services on all servers, one needing the other, would be invalid with batches of one | a: one such server suffices, as the gate of SVC-032 needs, and the rule is reworded. b: every such server | a | a |
| D-224 | REL-027 | "A batch is never smaller than the largest group in the rollout" against "a group larger than a batch is a configuration error", for a batch size given as a percentage | The requirement says which applies |  | The error is checked on all targeted servers; for the servers in the rollout the size is raised to the largest group |
| D-225 | REL-013 | The plan shows `record` for every service that is stopped on purpose. The comparison on a server returns `unchanged` for one that is settled | a: the comparison states that a service is stopped on purpose. b: `unchanged` is correct | a | An interrupted stop is `record`; a settled stopped service is `unchanged` |
| D-226 | REL-013 | The plan uses the actions `held` and `unknown`, which the table of actions does not name, and `not_planned` for what a later milestone brings | a: the table gains `held` and `unknown`. b: other names | a | a |
| D-227 | REL-016 | The former definition for the fallback of stop-first carries the release of the record. The procedure uses it only when that release is the label of the retired container, so a container of an older release gets no fallback | a: the comparison returns that label. b: keep | a | b |
| D-228 | REL-003, second exception | Only the record of the current release is seen. A `succeeded` record of the release that lies below a newer `succeeded` record is not | a: confirm. b: the run lists more records | a | a |
| D-229 | REL-042 | The offline plan lists "the result of the validation"; the planner receives only a configuration that passed | a: the command adds the warnings of the validation. b: keep | a | Not built |
| D-230 | STA-016, `design/locking.md` | "Without taking a lock": the design states no way for a reader to test a lock, and its invariants do not mention readers | a: the reader takes the shared step lock, tries a shared lock on the lock file without waiting and closes it at once; the design states it. b: the reader reads the holder file only and cannot tell a stale holder | a | a |
| D-231 | `spec/00-overview.md`, section 9, against STA-016 | The overview lists `--server-wide` for the `lock` commands as a group. STA-016 gives `lock status` no such option | a: `lock status` always shows both locks and has no such option; the overview is corrected. b: the option selects the lock | a | a |
| D-232 | STA-016, CLI-029 | A server without a state directory, and the class of a command of which some servers could not be read | a: such a server is not read (`state.directory_missing`), and the command ends with exit class 1 while each error keeps its own class. b: "no lock" with exit class 0 | a | a |

## Readings to confirm, eighth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-237 | Run of a release on one server (REL-003 to REL-008, REL-017) | A `pending` record of the same release is taken over under its number when it is the newest record; otherwise it is closed as superseded. A superseded record keeps null results. A needed service that is declared later moves directly before the service that needs it. `partial` means that a service was made current in this run or that the failing error has class 5. The error in a failed record holds the phase, the service, the class, the code and one sentence of at most 512 bytes. A failed retention has class 6. The reading script writes a line before the content and one after it; a missing directory on the way counts as missing |
| D-238 | Planner (REL-001, REL-003, REL-013, REL-019 to REL-027, REL-042) | A deployment with a server that could not be observed gets no plan (`plan.not_observed`); a dry run gets a plan that marks the server and the release decision. An image without a resolved digest is shown as `image unresolved`. A disabled service that a record names is not removed, and a warning says so. A service that is not selected and that no record describes is left out of the run, with a warning. Only `--recreate`, `--servers` and `--services` change a plan today. The plan is the member `plan` of the document of the kind `operation`; no kind of its own is declared |

## Differences found in the documents, eighth part

| No. | Difference |
|---|---|
| D-241 | Plan 0002, "Packages", has no row for `internal/handoff`, `internal/stop` and `internal/subprocess`. HST-042 says that the report states that a script may continue to run on a server and that the private agent is ended; neither exists for `server trust`. REL-042 and REL-013 are worded for a planner that sees more than a server reports. The comment on `state.unsupported_format` in the list of codes says that the first command which reads the state directory reaches it; by DST-027 a reading command warns and never reports it |
| D-242 | Not built, each with the work that brings it: the exemption from the bound of `60s` for a service that is being completed and for the hooks after the operation, and the signal lines in the operation log (the deployment); `recover --abort` and the removal of a service that is no longer declared; the results of stateful services in a record; entries with `in: release`, the gate, `--skip-hook` and the effect of a failed entry on a deployment; the warning of DST-027; the effective account and `ssh.implicit_root` of HST-005; `identity.secret` |
| D-243 | Facts to add to `design/assumptions.md` (widens D-199): seven behaviours of `ssh -G` about the lists of known hosts files, observed on OpenSSH 10.2 only. The second half of this entry is done: the invocation names the two system-wide known hosts files, so a test names files of its own, and no test reads below `/etc/ssh` |

## Choices from the work on the run of a deployment, `doctor`, the run of a task and `releases`

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-244 | SVC-032, REL-027 against REL-037 | SVC-032 lets a service start only after one new container of every service it needs became ready "in the same operation", and REL-027 fixes the order in the validate phase. A continued release (REL-037) can find the needed service already at the release on the servers of the first batch, so that no new container of it is created. After a run that died at that point, the same command was refused | a: a needed service whose container already runs the release satisfies the gate, and SVC-032 says so. b: other | a | a |
| D-245 | `design/locking.md`, STA-009, STA-025 against REL-003 | The design and STA-009 show a release in the holder file of a lock. REL-003 decides the release under the lock, so it is not known when the holder file and the `start` entry of the audit log are written | a: the holder file and the `start` entry carry no release, the `end` entry carries it, and the documents say so. b: the holder file is written again when the release is known | a | a |
| D-246 | REL-032 against STA-025 | A connection that is lost in the lock phase gives exit class 4 (REL-032). A `start` entry that cannot be appended gives exit class 1 (STA-025). Neither says which applies when the loss hits the append | a: class 1, and the requirements name the case. b: class 4 | a | a |
| D-247 | STA-025 against REL-031 | STA-025 names "a warning" for an `end` entry that cannot be appended. REL-031 lists the closing of the audit entry and the release of a lock as later steps, whose failure is an error | a: after a success, an `end` entry or a release of a lock that fails is an error of exit class 6; after a failure it is a warning. b: a warning in both cases | a | a |
| D-248 | REL-013, CLI-014 | Without `--yes` the servers are read once before the lock is taken, because only the release records show whether the plan needs a confirmation. With `--yes` they are read under the lock only | a: confirm. b: other | a | a |
| D-249 | CLI-023 against REL-035 | The document of an operation holds the members `batch`, `before`, `detail`, `mixed` and `next`, which come from REL-035 and are not in the table of CLI-023. A service whose procedure ended on a lost server has the outcome `failed`, because the table has no other value | a: the table gains the members, and the outcome `unknown` for such a service. b: keep | a | The members are written; such a service is `failed` |
| D-252 | CLI-028 against OPR-023 | CLI-028 gives exit class 3 to a configuration file that cannot be found, and names `config validate` as the one checking command. OPR-023 gives `doctor` exit class 7 for a `blocking` finding, which an invalid configuration is, and says nothing about a missing file | a: class 7 for both, and CLI-028 names `doctor`. b: class 3 for a missing file | a | a |
| D-253 | OPR-023 against CLI-034 | OPR-023 says that `doctor` changes nothing on the operator machine "apart from its own log output". By CLI-034 a command that neither contacts a server nor builds writes no log file | a: no log file, and OPR-023 is corrected. b: `doctor` writes a log file | a | a |
| D-254 | DST-017, OPR-024 | DST-017 lists `/bin/sh` as a prerequisite of hook entries and secret commands on the operator machine. OPR-024 has no check for it | a: a check `local.shell` is added. b: keep | a | No such check |
| D-255 | OPR-023, OPR-025, OPR-026 | OPR-023, of the tier Core, names the options `--remote`, `--reachability` and `--snapshot`. Their behaviour is of the tier Release 1 | a: the options arrive with Release 1, and OPR-023 says so. b: they are accepted in Core | a | Not accepted yet |
| D-256 | OPR-023, CLI-031 | No code is named for the end of a checking command with a `blocking` finding | a: `findings.blocking`, exit class 7, which `server check` can share. b: another code | a | a |
| D-258 | `design/design.md`, sections 3.2 and 3.3 | The design says that a run writes the kept log tail of its own task container without the lock. Every fixed script that writes checks a lock, so no script can write that file | a: a fixed script that writes one file below `logs/` without the check of a lock. b: the tail is written under the lock | a; the text of a script changes, which needs an issue | The run takes a store that checks no lock; no fixed script provides one |
| D-263 | CLI-007 against REL-041 | The table of CLI-007 lists `releases` among the commands that accept a service name. The option table of REL-041 has no `--services` | a: CLI-007 is corrected, and `releases` has no such option. b: REL-041 gains `--services` | a | a: `--services` is refused with `usage.option_not_applicable` |
| D-264 | REL-006 | REL-006 does not say what the state of an environment is when some servers have a current release and others have none | a: `mixed`. b: other | a | a |
| D-265 | REL-041 | "Newest first" across servers: the sequence numbers of different servers do not compare | a: by the creation time of the newest record of a release, then by the identifier. b: other | a | a |
| D-266 | `design/design.md`, section 3.4, and the reading scripts | Through the scripts `state-read` and `state-list`, a state directory that is missing cannot be told from one that is a link. Only the script of `lock status` tells them apart, so `releases` runs it after that failure | a: the reading scripts answer the two cases apart, which changes the text of a script. b: keep | a | b |

## Readings to confirm, ninth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-267 | Run of a deployment across servers (REL-013, REL-031, REL-032, CLI-014, CLI-029) | A signal after which nothing was left undone gives the exit class of the outcomes; a signal that only made the retention be skipped gives 130. A server whose `pending` record was certainly not written is `not_started`, not `unknown`. A configuration error that is found when the plan is computed gives exit class 3 when nothing was changed. A confirmation that waits for its answer is ended neither by a signal nor by the limit of `--timeout` |
| D-268 | `doctor` (OPR-023, OPR-024) | `remediation` is null for a finding that passed or was skipped. The severity of `pass` and `skipped` is `info`. A problem of the severity `info` is a `pass` with the fact in `observed`. `ssh.client_missing` and `ssh.client_unsupported` are two findings. `doctor` acts on one environment, which is selected as for every command. `local.known_servers` counts only the project file and takes the lookup name from the inventory. `local.hook_files` looks only at local entries whose `run` is one word with a `/`. `local.secret_sources` also reports a file that the resolution would refuse. Conflicts of routes are recognised by `name.duplicate` at a path below `hosts`. `doctor` never starts Git, and it starts the `docker` program only for `local.docker_client` and `local.builder`, where the configuration builds an image or delivers one through the local registry. A signal ends `doctor` at once |
| D-270 | `releases` (REL-006, REL-041) | `--definition` without a release and `--limit` with one are accepted with no effect and a notice. A release argument that is no full identifier is `usage.invalid_value` before any server is contacted. The summary counts the selected servers. "Limited to services" means that no record of the release on the servers that were read has the scope `all`. A record of a later format is listed among the unreadable records, with a warning that names the minimum version. The services of a record are listed by name. The exit class is 1 when a server was not read or when the release is on no server that was read |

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

## Remaining decisions of proposal 0002

[Proposal 0002](proposals/0002-platforms-distribution-and-testing.md) is accepted. Of its remaining decisions, R-3, R-7 and R-11 are not answered and are entered here. The others are answered and carried out, and the proposal lists the answers. An amendment of the proposal that depends on one of the three is not made. The last column states what the documents hold until the answer.

| No. | Subject | Question | Options | Recommendation | Reading in the documents |
|---|---|---|---|---|---|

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
