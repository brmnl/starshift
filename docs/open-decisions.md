# Open decisions

Questions that only the maintainer can answer. Work does not stop for them: where a question concerns behaviour, the code holds the reading stated here and the requirement stays `partial` in `internal/tools/speccheck/pending.txt`.

An entry is added when a question arises and removed when it is answered. The answer goes where it belongs: into the specification, a decision record in [decisions/](decisions/README.md) or a plan in [plans/](plans/README.md).

## How to answer

Each entry has a number, the options and a recommendation. An answer names the number and the option, for example "D-003: a".

Where the recommendation is the reading that the code already holds, a yes is enough. The answer "all as recommended" settles every entry at once.

## Start here

These entries are real choices and deserve attention first: D-076, then D-008, D-010 to D-014, D-037 to D-043, D-078, D-079, D-096 to D-102, D-114 and D-117 to D-123. The entries under "Readings to confirm" need only a yes.

## Questions on the specification

| No. | Requirement | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-001 | CLI-041, DST-007 | CLI-041 names `built_at` the build time. DST-007 states that no build time is embedded and that the commit time is reported. Which text changes? | a: CLI-041 says "commit time". b: DST-007 allows a build time | a | The commit time; `null` when the build recorded none |
| D-002 | CLI-041, CLI-016 | Is `--short` together with JSON output an error? | a: a usage error. b: JSON output wins and `--short` is ignored. c: `--short` wins | a | a, also when `STARSHIFT_OUTPUT` selects JSON |
| D-003 | CLI-002, CLI-003, CLI-031 | Which error code has a command line without a command, and which an argument that a command does not take? CLI-031 names none | a: two new codes in CLI-031, `usage.missing_command` and `usage.unexpected_argument`. b: the existing codes `usage.unknown_command` and `usage.invalid_value` | a | b, until the codes exist |
| D-004 | CLI-002 | Does `--help` after a word that is no command print the overview, or is it a usage error? | a: the overview. b: a usage error | a | a |
| D-005 | CLI-010 | Is an invalid value of `STARSHIFT_OUTPUT` an error when `--output` is given on the command line? | a: an error. b: ignored, because the option takes precedence | a | a |
| D-006 | CLI-016, CLI-030 | With JSON output, is an error also written as text to standard error? | a: to both. b: only into the JSON document | a | a |
| D-007 | CLI-004, CLI-039 | The completion scripts of cobra request candidates through a hidden command. CLI-004 allows no hidden command | a: CLI-004 names this one command as the exception. b: completion scripts written for the project, without a hidden command | a | The hidden command cannot be reached. Needed before CLI-039, which is Release 1 |
| D-021 | CLI-006, CFG-008 | CLI-006 calls a duration "a whole number with a unit". CFG-008 allows several pairs, such as `1m30s`. Which holds for options? | a: the syntax of CFG-008. b: one number and one unit | a | a: `--timeout 1m30s` is accepted |
| D-022 | CLI-006, CLI-009, STA-010 | Do `--timeout` and `--lock-wait` have a range, and is `--lock-wait 0s` valid? | a: any duration above zero, no upper limit. b: the range `1s` to `24h` of CFG-008 | a | a; `--lock-wait 0s` is a usage error |
| D-023 | CLI-001 | An option that takes one value is given twice with "different values". Are values compared as typed or by meaning? | a: as typed. b: by meaning, so that `10m` equals `600s` | a | a: `--timeout 10m --timeout 600s` is a usage error |
| D-024 | CLI-006, CFG-008 | How is a whole number written? | a: decimal digits without a sign; leading zeros are accepted. b: leading zeros are refused | a | a |
| D-025 | CLI-001, HST-007 | What does the command line do with an empty or a repeated value of a list, such as `web,,db1`? | a: both stay in the list, and the check of the selection reports them. b: a usage error at once | a | a |
| D-026 | CLI-006 | Is an empty value of `--config`, `--log-file` or `--environment` a usage error, or left to the command? | a: left to the command. b: a usage error | a | a |
| D-027 | CLI-010 | Is an invalid value of a variable an error for a command that does not use the setting? This widens D-005 | a: an error for every command, except with `--help`. b: only for a command that uses it | a | a |
| D-028 | CLI-010, CLI-030 | With several invalid variables, or one and an invalid command line, is each reported? | a: each, the variables first. b: only the first | a | a |
| D-029 | CLI-010 | What makes `STARSHIFT_LOG_DIR` invalid at the start? | a: a path that is not absolute; its existence is not checked. b: also a directory that does not exist | a | a. `STARSHIFT_CONFIG` and `STARSHIFT_KNOWN_HOSTS` are checked when they are used |
| D-030 | CLI-010, CLI-035 | May the error for an invalid variable show its value? CLI-035 keeps such values out of log files | a: the message quotes the value. b: it names the variable only | b | a |
| D-031 | CLI-011 | When is the note of `--verbose` on the source of a setting written? | a: on standard error before the command runs, also when the command then fails. b: with the result | a | a |
| D-032 | CLI-031 | Does the published list of error codes hold every code of the specification, or those that the build can report? | a: those that the build can report. b: every code of the specification | a | a |
| D-033 | CLI-006, CLI-008 | CLI-006 says that payload commands do not accept `--output`. CLI-008 rejects only `--output json`. Is `--output text` accepted there? | a: both values are rejected. b: `--output text` is accepted | b | Not decided; no such command exists yet |

## Questions on the project

| No. | Subject | Question | Options | Recommendation | Needed |
|---|---|---|---|---|---|
| D-008 | Acceptance suite (DST-019, ING-036) | The suite needs installations of each Tier 1 distribution on amd64 and arm64, with dual-stack and IPv6-only servers. No machines are rented. How does it run? | a: virtual machines on the hosted runners of GitHub, which is possible and not officially supported. b: containers of the distributions on the hosted runners, with a change of DST-019 that says so. c: by hand on machines of the maintainer before a release | Try a with a small probe; otherwise b | Before milestone M6 |
| D-009 | `.gitignore` | The file starts with three comment lines of the template it came from. Remove them? | a: remove. b: keep | a | Any time |

## Questions on security

They come from section 8 of [design/threat-model.md](design/threat-model.md), which describes each finding in full.

| No. | Finding | Question | Options | Recommendation | Needed |
|---|---|---|---|---|---|
| D-010 | SEC-030 asks for a recorded reason and a plan for replacing each dependency. For the Go client of the Moby project the documents give neither; record [0007](decisions/0007-the-engine-api-over-ssh-and-fixed-scripts.md) only states the choice | Which record covers this dependency? | a: a record of its own, written with issue #27 and put to the maintainer before the module is added. b: record 0007 counts | a | Before issue #27 |
| D-011 | O-06: the acceptance of declared commands (SEC-012) is Release 1, while HKS-005 and SCT-004, both Core, let a declared command run only after it | What holds in the Core tier? | a: SEC-012 becomes Core. b: in the Core tier a declared command runs only with `--trust` on the command line, and nothing is stored. c: declared commands run without acceptance until Release 1 | a | Before milestone M7 |
| D-012 | O-01: a configuration can read any environment variable and, through the secret source `file`, any private file of the user, without an acceptance. The value reaches a container | Is this a limit or does it need an acceptance? | a: the acceptance of SEC-012 also covers the secret sources `environment` and `file`. b: it is stated as a limit in SEC-003 | a | Before milestone M7 |
| D-013 | O-04: a record that was changed on one server names secrets, and at `rollback`, `recover`, `service start` and `service restart` the only check is that each name is declared. Such a record can obtain a secret that the configuration gives to other services or servers | Which check applies? | a: a secret is delivered only if the local configuration assigns it to that service on that server. b: it is stated as a limit in SEC-003 | a | Before milestone M5 |
| D-014 | O-02: the repository carries the host key records and the engine identities. A change of `servers` together with these files directs a deployment and its secrets to another machine, without a confirmation | Is a confirmation needed? | a: no; it is stated as a limit, because the repository is trusted for its inventory. b: a confirmation when the address or the trust record of a server differs from the last operation | a | Before milestone M3 ends |
| D-015 | O-03, O-05 and O-07 to O-11 of the threat model, and its nine statements that differ (C-1 to C-9) | Each needs a small change to a requirement, a design section or a plan | One session over section 8 of the threat model | Go through them in one session | Before the milestone that each concerns |

## Differences found in the documents

They were found while the decision records were written. Each needs a correction of wording by the maintainer; none changes behaviour.

| No. | Difference |
|---|---|
| D-016 | The check for another writer to a volume: `spec/00-overview.md`, section 6.5, limit 10, and `spec/18-deferred-and-excluded.md` say it is made "within one project". DAT-028 and `design/design.md`, section 5.3, check containers of any project. The design, section 11, limit 11, has the precise form: under the lock of one project |
| D-017 | `spec/00-overview.md`, section 6.1, says that the ingress accepts new requests throughout. ING-035, limit 2, allows a request on a new connection to fail at a switch. Section 6.2 covers it, but 6.1 reads stronger than the limit |
| D-018 | The accepted limits are numbered differently in `spec/00-overview.md`, section 6.5 (13 items), and `design/design.md`, section 11 (11 items). Section 6 of the design writes "limit 7" for a subject that is limit 6 in the overview |
| D-019 | ING-002 names Caddy 2.11.9 as the tested version, while the acceptance test of ING-036 has not run yet |
| D-020 | `spec/00-overview.md`, section 2, and the table "How work is organised" of `CONTRIBUTING.md` list the design documents without the threat model |
| D-034 | CLI-010 lists `STARSHIFT_SSH_LOG_LEVEL` in a Core requirement, while its owner HST-053 is Release 1 |
| D-035 | CLI-010 says that the variables of its two tables are read "and no others", and its own text gives `STARSHIFT_HOOK` with `STARSHIFT_OPERATION_ID` an effect. Neither is in a table |
| D-036 | CLI-009 names "a duration of zero or less" a usage error. Under CFG-008 a duration below zero cannot be written |

## Further choices

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-037 | CI workflow | Shall the integration tests run on every pull request? They start the test server as a privileged container on the hosted runner, download its base image and packages, and address only containers inside the runner. The change is ready on the branch `ci/integration-job` and is not merged, because a change of a CI workflow is asked for first | a: yes. b: no; the integration tests run only on development machines | a | Not merged |
| D-038 | HST-011, HST-004, HST-024 | Two servers with the same `host` and different ports cannot be told apart in one generated configuration file of the SSH client, because a section is selected by host name only. HST-004 accepts such an inventory | a: one generated file for each server. b: the command line of each connection carries port, user and identity. c: such an inventory is invalid | a | Such a set of servers is refused, with the code `ssh.shared_address` |
| D-039 | CFG-001 to CFG-003, CLI-031 | Which error code has a configuration file that cannot be found, is ambiguous or cannot be read? CLI-031 has only `config.invalid`, "the configuration is not valid" | a: new codes `config.not_found` and `config.ambiguous` in CLI-031. b: `config.invalid` for all | a | b is intended; no command loads the configuration yet |
| D-040 | CFG-006 | The bound of `1s` for loading cannot be guaranteed for every text of 1 MiB: the YAML library reads the whole text before a limit on the number of values can apply. One adversarial text took 0.8 s to 1.2 s on a development machine | a: the bound stays, and it is measured on the supported platforms before the first release. b: a scan before the library rejects such texts early. c: a deadline ends the loading | b | No deadline; texts within the limits load in about 0.2 s |
| D-041 | CLI-031, CFG-034, SEC-026 | The work needed codes that the specification does not name: `ssh.shared_address`, `runtime.directory`, and the codes of configuration diagnostics (`yaml.*`, `limit.*`, `key.missing`, `value.type`, `value.invalid`, `tool.too_old`, `tool.development_build`) | a: they stand, and the published list holds them. b: the names are reviewed in one session | a | a |
| D-042 | Rule 3 of `CONTRIBUTING.md` | "All Docker access goes through one interface" has no exception. The test server starts the `docker` program as a fixture, and the build and the local registry use Docker on the operator machine (IMG-016, IMG-033) | a: the rule names its scope: Docker Engine on servers. Fixtures of tests and the build on the operator machine are named as the other places. b: everything goes through `internal/engine` | a | The test server starts `docker` directly |
| D-043 | HST-013, HST-010, HST-020 | When a server has `identity.file`, is the SSH agent of the operator also passed to the client? | a: no agent with `identity.file`. b: the agent is passed whenever one exists | a | Not decided; needed with issue #23 |

## Readings to confirm

The code holds each reading. A yes confirms it; another answer changes the code.

| No. | Requirement | Question | Reading in the code |
|---|---|---|---|
| D-044 | CLI-006, CLI-021 | `--verbose` given more than twice | The debug level, as for twice |
| D-045 | CLI-018, case CLI-018-1 | Do notices, warnings and errors carry a timestamp in plain line output? The requirement speaks of progress, the case of every line | None yet; decided with the progress output of M5 |
| D-046 | CLI-021, CLI-014 | Are a confirmation question and the printed impact shown with `--quiet`? | A question is shown at every level; the impact is not decided |
| D-047 | CLI-017, CLI-018, CLI-022 | `TERM` unset or empty on a terminal | Live progress and colour are used |
| D-048 | CLI-010, CLI-018, CLI-022 | Letter case of the values of `CI` and `TERM` | Compared as written: `CI=FALSE` selects plain lines, `TERM=DUMB` is not `dumb` |
| D-049 | CLI-022 | Colour with `--output json` | A JSON document is never styled; `--no-color` turns off colour only, not live progress |
| D-050 | CFG-005, CFG-034 | Is a problem outside the YAML subset reported alone or with the others? | With the others where the document stays usable (duplicate key, explicit tag, invalid merge key); alone for encoding, syntax, a second document and every limit |
| D-051 | CFG-006 | What counts as a level and as a value | The top-level map is level 1; a key is no value |
| D-052 | CFG-009 | Merge keys and anchors | Merged entries stand after the written ones; an alias refers to the latest anchor of its name; a quoted `"<<"` is no merge key |
| D-053 | CFG-034 | How a diagnostic names a list item and a file | `key[index]` from 0; the file relative to the working directory, also with `..` |
| D-054 | CFG-001, CFG-003 | The hint for a file in a parent directory, and what counts as a candidate | The nearest parent directory with a candidate, at any distance; a candidate name counts also when it is a directory or a dangling link |
| D-055 | CFG-002, CFG-038 | A configuration file that is a link to a file outside its directory, or no regular file | Not read |
| D-056 | CFG-007, CFG-011 | `version: "1"` in quotes; a format version below 1 | Accepted; an error, and validation continues |
| D-057 | CFG-011, CFG-012, CFG-029 | Which message when the tool is too old and the format version is newer too | That of `minimum_tool_version`, which is checked first |
| D-058 | CFG-012 | `1.04`, and an invalid form in a development build | Not accepted; an error also in a development build |
| D-059 | CFG-011, CFG-014 | Position of the diagnostic for a missing required key | That of the top-level map |
| D-060 | CFG-007 | A plain `null`, `Null`, `NULL` or `~` for a string key. The requirement lists it under two rows with two suggestions | A null value, for the keys checked so far |
| D-061 | HST-009 | `ssh -V` cannot be started or does not answer | `ssh.client_unsupported`, after `10s` |
| D-062 | HST-013, SEC-014 | The `PATH` that the SSH client receives | Its absolute entries only |
| D-063 | HST-012, HST-038 | `--connect-timeout 1500ms`, while OpenSSH takes whole seconds | Rounded up |
| D-064 | HST-020 | A path of an identity file that contains `${`, invalid UTF-8 or a control character | Invalid, because OpenSSH would expand `${NAME}` |
| D-065 | HST-011, HST-020 | The identity settings in the generated file | With `identity.file`: that file and `IdentitiesOnly yes`. Isolated profile without one: `IdentityFile none` |
| D-066 | HST-011 | Which files the operator profile includes | `/etc/ssh/ssh_config` always; `~/.ssh/config` of the home directory of the account when it exists |
| D-067 | HST-012, HST-017 | The connection sharing options in the generated file | Off in the file; the shared connection sets them on its command line |
| D-068 | HST-010 | The isolated profile without `user` | `config.invalid`, exit class 3 |
| D-069 | SEC-026 | When `XDG_RUNTIME_DIR` is usable, and when a runtime directory is stale | Usable: absolute, a directory, owned by the user, private; otherwise the temporary directory. Stale: its lock is free |
| D-070 | HST-014, CFG-034 | Errors of the SSH configuration | They name the key and the rule and never repeat the value |

## Further differences found in the documents

| No. | Difference |
|---|---|
| D-071 | Case CFG-006-3, "a list nested 33 levels deep", does not say whether the top-level map counts as a level |
| D-072 | `design/design.md`, section 2, lists five options that are enforced on the command line; HST-012 marks eight. The same section lists `SSH_AUTH_SOCK` and `TERM` without the conditions of HST-013. The code follows the specification |
| D-073 | `design/assumptions.md` holds no fact for what the generated SSH configuration relies on: the quoting of arguments, the expansion of `%%` and `${NAME}`, the matching of `Host`, the value `none`, and the text of `ssh -V`. They were observed on OpenSSH 10.2 only and need entries and a check on 8.9 |
| D-074 | By DST-019 the test server is a Tier 2 server: its engine uses the `cgroupfs` driver and no AppArmor. The integration tests therefore see the Tier 2 warnings of `server check` |
| D-075 | `CONTRIBUTING.md` says that `make check` runs everything CI runs except the integration tests. CI also runs the checks of the workflow files and the dependency review |

## The traffic switch

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-076 | ING-030 to ING-036; step 6 of [plan 0001](plans/0001-first-release.md) | The reload of the ingress configuration lets about 9 of 310 requests per second fail at each switch before they reach an upstream, and closes every WebSocket connection on the server. Task S2 measured five other mechanisms. One of them lost none of 240,429 requests in 50 switches and closed no WebSocket connection: the ingress reads the upstream of a route from a file for each request, and a switch is the rename of that file. [Proposal 0001](proposals/0001-traffic-switch-by-upstream-file.md) describes it, with what changes for a user and in the specification | a: accept proposal 0001; the wording of the requirements is then written and put to the maintainer. b: the reload stays, the limit is stated, and the description of the repository no longer names deployment without downtime. c: a second ingress instance in front, which reached none only with POST requests sent again | a | No ingress code exists yet. Needed before milestone M6 |
| D-077 | `design/ingress.md`, sections 3 and 8 | The design reads the list of upstreams with a request to `http://localhost:2019`. In the official image this fails: `localhost` also resolves to the IPv6 loopback address, where nothing listens. With the address `127.0.0.1` it works | a: the design names `127.0.0.1`. b: keep | a | The measurement uses `127.0.0.1` |
| D-078 | ING-036, ING-035 | In the acceptance test, a reconnection of a WebSocket connection of the other application that fails at a switch is an "other failure", which fails the test. It is also a request on a new connection at the moment of a change, which limit 2 of ING-035 leaves unprotected | a: it counts with the requests that failed before an upstream. b: it fails the test | a | b, as the requirement is written |
| D-079 | ING-036 | "Clients do not retry." Common clients send a request again, without telling their caller, when the server provably did not process it: when HTTP/2 refuses it, or when a kept connection was closed before the request was read. Does such a request count as failed? More than half of the failed requests of the measurement are of this kind | a: counted separately; the judgement "close to zero" looks at the others. b: failed | a | b; the result lists them in a column of their own |

## Further readings to confirm

| No. | Subject | Readings in the code |
|---|---|---|
| D-080 | JSON Schema files (CLI-024) | Draft 2020-12; file name `<kind>-v<major>.schema.json` under `docs/reference/schemas/`; no `$id`. A closed enumeration is listed; an open one is a string that is described as open. Every object allows further members, also a nested one |
| D-081 | JSON documents (CLI-023, CLI-030, CLI-041) | `outcome` has all its values in every kind. `exit_class` and `class` are integers without listed values. The scope of a warning has the five members of the scope of an error. `ingress` is `null` or an object whose members are not named yet. Timestamps have whole seconds. A document is indented by two spaces. An internal error before the document of a command exists gives the kind `error` with the outcome `failed` |
| D-082 | Text errors (CLI-022) | Only the word `Error` is coloured |
| D-083 | Arrangement of the acceptance test (ING-036) | "16 connections kept open": a request that finds none idle opens a further one. The latency of `20ms` is added from the client to the ingress. The share of POST requests and of slow responses applies to application B too. The reported time of a switch is the return of the reload command. The variables of the test are named `STARSHIFT_SWITCHTEST_*` |
| D-084 | Files of the state directory (`design/design.md`, section 3) | `<seq>` in the name of a release record is not padded. An audit line carries no `format`. `scope` is the text `all` or a list of names. `error` is kept as written. State files are indented by two spaces, with the members in the order of the design and unknown members after them. In a file of format 1, a value outside a closed set makes the file unreadable |
| D-085 | Fixed scripts (HST-036, `design/locking.md`, section 5) | The constant command is `bash --noprofile --norc -s`, and the script and its values arrive on standard input. A step lock that is not obtained within `5s` changes nothing and is reported to the caller, which decides. A directory component that is missing is refused like one that is no directory. The mode of an existing directory is not corrected |
| D-086 | Errors of the state directory (STA-005, STA-012, SEC-018) | No code is defined for an unreadable state file, a lost lock or a refused path. They are typed errors until a command reports them; only `state.unsupported_format` is a code |

## Differences found in the documents, continued

| No. | Difference |
|---|---|
| D-087 | CLI-024, a Core requirement, asks for a schema file of each kind with every release. The table of artefacts of DST-002 lists only the configuration schema, in Release 1, while DST-003 expects a checksum line for every schema file |
| D-088 | CLI-023 says that every member of a schema is present in every document. CLI-030 gives `observed` further members that depend on the code |
| D-089 | CLI-016 names `logs` as the only exception to "exactly one JSON document". CLI-023 leaves standard output empty when `--output json` cannot be read, and help with `--output json` prints the help text |
| D-090 | The cases CLI-024-2 and CLI-031-1 compare two releases, which no test of one source tree can do |
| D-091 | `design/design.md`, section 3.3, lists the fields of an audit line without `hooks`; STA-025 has it. The same section says that every JSON file carries `format`, and no list of the fields of the audit line has it |
| D-092 | `design/design.md`, section 3.2, says that every file except lock files, the audit log and the log tail of a task is changed after the check of `design/locking.md`, section 5. The holder file cannot be, and `VERSION` is written by `server setup` without a lock. Neither is in the list of exceptions |
| D-093 | `design/design.md`, section 3.4, names the repair of a service record as `deploy`, `rollback` or `recover`; STA-005 names `recover --resume` or `recover --abort` |
| D-094 | HST-037 names `flock` without a version or an option, while the check of every file change relies on its option `-E`. It names "core file utilities", while the scripts also need `head` and `wc` |
| D-095 | Facts to add or update in `design/assumptions.md`: F-401 does not record that the `sync` of one other implementation refuses an operand that is not valid UTF-8 and that its `mkdir -m` does not set the set-group-ID bit. F-630: in one run of the measurement, requests under the old configuration were not cut when the grace period expired. F-324 and F-631 were confirmed by the measurement |

## Choices from the work on configuration, connection and locks

| No. | Subject | Question | Options | Recommendation | Reading in the code |
|---|---|---|---|---|---|
| D-096 | CFG-024, CLI-031 | Which error code has "no environment selected" and "environment not declared"? None is named | a: new codes `usage.environment_required` and `usage.unknown_environment`. b: `usage.invalid_value` | a | No code yet; the command of issue #16 needs one |
| D-097 | HST-017, F-053 | The requirement limits the path of the control socket to 100 bytes. OpenSSH accepts 90 on Linux, as measured, and fails only after authentication | a: the requirement and the fact name the measured limit. b: keep | a | The client runs in the runtime directory and gets the socket by a short relative name, so the limit is not reached |
| D-098 | HST-012 | The command line of a session carries options that the table does not list: four that take away every trust source, a connect timeout of `1s`, and a log level. The reason: a session client that cannot use the shared connection opens a connection of its own, and no option prevents that. With these options that connection ends before authentication | a: HST-012 lists them. b: they are removed, and the fallback connection is accepted | a | a |
| D-099 | HST-039, `design/design.md`, section 2 | A session whose client ended while its remote command still runs keeps its place among the sessions that the SSH server permits, until the command ends. With 8 of 10 places used, two abandoned commands leave no place | a: `server check` asks for a higher limit of sessions on the server, as a warning. b: accept, and state it as a limit | a | Not handled; a refused session is reported as `ssh.session_limit` |
| D-100 | `design/locking.md`, section 4 | The rule "no changing request unless a heartbeat was answered at most `20s` ago" counts from the arrival of the answer. The lifetime of the session counts from the arrival of the heartbeat. With a slow answer a request is permitted up to about `39s` after the session last heard a heartbeat, which is after it may have ended | a: the rule counts from the time the answered heartbeat was sent. b: as written | a | b, as the table is written |
| D-101 | CFG-047 | The index does not list the short form of `servers.<name>` and of the items of `hooks.<hook point>`, `secrets`, `volumes` and `tmpfs`, although it says that a map with a form of its own is listed. And five keys count as Core through their first owner while their rule is Release 1: `servers.<name>.jump`, `ingress.health_host`, `routes[].snippets`, `tasks.<name>.files`, `secrets.<name>.field` | a: the index lists the short forms and states the tier of each key. b: keep | a | The short forms are accepted; the tier follows the first owner |
| D-102 | CFG-007, SCT-017, DAT-031 | The requirements say that a file mode is written in quotes. Is `mode: 0400` without quotes an error? | a: an error, as the text says. b: accepted | a | b |

## Readings to confirm, continued

| No. | Subject | Readings in the code |
|---|---|---|
| D-103 | Typing, sizes and substitution (CFG-007 to CFG-009, CFG-016 to CFG-018) | Quoting does not matter for a type that is no string: `"true"` and `"5"` are accepted. Size units are exactly those of the table. Output shows a size in the largest unit that gives a whole number. A diagnostic about an anchored value stands at the alias and names the alias, the anchor and the value line. A malformed reference is an error only where substitution applies. Any `${` in `project`, `version` and `minimum_tool_version` is an error, also `$${`. A substituted value is one scalar of the type of its key, never a null or a removal. The warning for a sensitive name is given once for each value and variable |
| D-104 | Environments (CFG-023 to CFG-029, CFG-034) | `environments.<name>` without a value is an error. A null below a value that the entry sets as a whole is an error. The path of a diagnostic is as written, and the environment is named only for a value written in the entry. A value with `$$` or `${` is checked after substitution, on the selected environment only. `confirm` is not substituted |
| D-105 | Structure of keys (CFG-031, CFG-038, CFG-039 and the owners of keys) | The closest key has an edit distance of at most 2. The hint on another configuration format is given for `name`, `networks`, `volumes` and `configs` in a file without `project`. A name that starts with `x-` in a map of names is a name. Only `identity.file` and `secrets.<name>.file` permit an absolute path. A normalised path has no empty, `.` or `..` component and no trailing `/`. The range of `health.interval` and `health.timeout` is the union of the two owners. A signal name is `SIG` and upper-case letters, digits, `+` or `-`, without `SIGKILL` and `SIGSTOP`. The expressions of `registry.verify` are not compiled. A diagnostic quotes only parts of values that are written in the file |
| D-106 | SSH connection (HST-017, HST-038 to HST-042, CLI-009) | The shared connection ends within `60s` of its last client. An expired limit of authentication is `ssh.timeout` and is not retried. "The transport connection is established" is the TCP connection. A loss is noticed at once through a session in use, otherwise at the next check after `15s`. The transport reports `timeout.invocation` with class 1 and names the option, its value and the server |
| D-107 | Locks (STA-009 to STA-013, `design/locking.md`) | Every server is tried once, then all locks are released, and the error names every server that refused. The session creates the directory and the files of its lock; without `locks/` it refuses. A freeze file applies when its name exists. Only a held lock is tried again. An eviction file names an operation when its first 4096 bytes hold `"operation"` and the identifier in quotes. A lost server has its sessions ended at once. A held server-wide lock in a deployment is reported by the deployment as a failed traffic switch |
| D-108 | Further codes that the specification does not name (widens D-041) | `ssh.authentication`, `ssh.closed_early`, `ssh.connection_lost`, `ssh.control_socket`, `ssh.host_key_changed`, `ssh.host_key_revoked`, `ssh.host_key_unknown`, `ssh.name_temporary`, `ssh.name_unresolved`, `ssh.refused`, `ssh.session_limit`, `ssh.timeout`, `ssh.unclassified`, `ssh.unreachable`; `lock.frozen`, `lock.change_in_progress`, `lock.session_failed`; diagnostics `key.unknown`, `key.invalid`, `key.not_permitted`, `key.nothing_to_remove`, `variable.unset`, `variable.required`, `variable.malformed`, `variable.not_allowed`, `variable.sensitive` |

## Differences found in the documents, third part

| No. | Difference |
|---|---|
| D-109 | The line format of CFG-034 has no place for the environment, while case CFG-041-2 expects a diagnostic that names it. CFG-016 shows the message of `${VAR:?message}`, while CFG-045 forbids quoting a scalar under a sensitive name. A mistyped removal in an environment that is not selected is silent for every command except `config validate` (CFG-027, CFG-032) |
| D-110 | `health.interval` and `health.timeout` have two owners with two ranges (SVC-016, SVC-017). The type or the syntax is not fully stated for `services.<name>.servers`, `routes[].snippets`, `stop_signal`, the expressions of `registry.verify`, `build.target`, `build.builder`, `ingress.acme.email` and `tmpfs[].size` |
| D-111 | The row of HST-040 "closed before the SSH identification exchange completed" cannot be told from the messages of the client alone; it needs its debug lines. The control command that cancels a forwarding reports success also when nothing was cancelled (HST-016) |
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
| D-117 | HST-029, HST-009, SEC-014 | How are the public keys read that a server offers? The documents state only how the fingerprint is read (F-498). The code reads the key from a debug line of the OpenSSH client, with a `KnownHostsCommand` that names a program which does not exist, so that nothing is started. It accepts the key only when its fingerprint equals the one that the client reports. No document of OpenSSH describes that line, and it was observed on version 10.2 only | a: keep, with a fact and a test on every supported version of the client. b: `server trust` may start `ssh-keyscan`, which changes SEC-014 and applies no client configuration (F-500). c: `server trust` records a key only for a fingerprint that the operator gives | a, checked on the oldest supported client before the first release | a |
| D-118 | HST-023, SEC-026 | The modes of `.starshift/`, of `known_hosts` and of `trust.lock` in the project are not stated | a: `0755` and `0644` before the umask; an existing file keeps its mode. b: `0700` and `0600` | a: the file holds public keys and is committed | a |
| D-119 | Plan 0002, "Fault injection", step 5 | The second run must leave no leftover. A creation that is carried out late, after the second run listed the containers, leaves one, which the design gives to the run after (`design/design.md`, section 2, item 7, and limit 6) | a: the plan allows a third run after a late request. b: keep | a | a: the helper allows a third run for late requests only and counts it |
| D-120 | `design/design.md`, section 2, item 7 | The table of requests that can be carried out late has no row for an archive upload and for the removal of a volume, while `design/ingress.md`, section 6, speaks of a late upload and limit 9 of a late deletion of a volume | a: the table gains the two rows. b: keep | a | b: the wrapper follows the table and never delivers these two late |
| D-121 | CFG-031, CFG-034, D-104 | Case CFG-031-5 expects the error for a missing `servers` to name the environment. By the reading of D-104 a diagnostic names the environment only for a value written in its entry, and a missing key has no such place | a: the command names the environment that it validates, once, in its output. b: every diagnostic of an environment names it | a | a at the level of the loader |
| D-122 | HST-005, HST-020, IMG-013, HKS-025, HKS-027 against CFG-036 | Five static rules need knowledge that the loader does not have: the home directory (a missing identity file), Git (a build context outside the work tree), the list of commands (aliases), the profile of the connection (`user` required). CFG-036 says that loading needs none of them | a: the command that has the knowledge makes the check (`config validate`, `deploy`). b: the loader is given the knowledge | a | Not built |
| D-123 | SEC-027, first row, and case SEC-027-1 | The structural check that the code of a static command cannot reach code that starts a program can be made for the configuration loader only, as long as every command lives in one package | a: the static commands move to a package of their own, with a check of its imports. b: keep; the check covers the loader | a | b |

## Readings to confirm, fourth part

| No. | Subject | Readings in the code |
|---|---|---|
| D-124 | Host identity (HST-012, HST-023, HST-025, HST-026, HST-028, HST-029, HST-052) | The trust sources of the tool are passed as `GlobalKnownHostsFile`. The isolated profile adds `UserKnownHostsFile=none`. The operator profile keeps the files of the operator and appends the two system-wide files, so a `GlobalKnownHostsFile` of the operator's own configuration is not honoured. `NoHostAuthenticationForLocalhost=no` is on every command line that can open a connection. A record is an unmarked line with one name in clear text; a replacement removes only such lines, so a hashed or pattern line with an old key stays. A project file that is reached through a link out of the project, or that is larger than `8MiB`, is refused. A line of `STARSHIFT_KNOWN_HOSTS` that cannot be parsed is the usage error `usage.invalid_environment_variable`, which names the number of the line and does not quote the value. The hop, the values of the connection and the profile are in the sentence of the cause. "Each recorded key" is every unmarked line that matches the lookup name in the project file, in the variable and in the files of the operator that the client names. Adding keys for a host that the file knows by other keys writes nothing; the command decides |
| D-125 | Engine interface and fault injection (`design/design.md`, sections 2 and 4; plan 0002) | The interface has 27 requests. Stop, restart, rename and pause are never sent. A container and a network are named by identifier, a volume by name, an image by reference. "The lock is lost before a request" is applied after the step boundary before it. The death of the process and the loss of the connection are the same on one server. The start of a lock session is no step boundary. Where no fact states the behaviour of the Engine, the model server answers "not modelled", and a test that meets this answer fails |
| D-126 | Semantic validation (CFG-032, CFG-034, CFG-038 and the owners of keys) | A file with structural errors is validated further, so that one run reports both kinds. The kind of an existing secret file is checked; a missing secret file gives no warning. `build.dockerfile` is relative to the context and must stay inside the project root. A path such as `deploy/../conf/app.conf` is accepted, because it stays inside by its form. A disabled service is not checked for placement. `in: release` without `service` is an error unless the project has exactly one enabled application service. Only `disable: true` conflicts with a health command. The warning above `5m` is given for the stop timeout of a service only. `tls: false`, `"off"` and `{mode: off}` are equal. Ingress ports are compared only when the key `ingress` exists. Only enabled services are compared for host names, ports and writers of a volume. A task can never mount the Docker socket. A jump hop without a port counts as port 22 |
| D-127 | Further codes that the specification does not name (widens D-108) | `trust.file` and `trust.lock` (exit class 4). Codes of semantic diagnostics: `key.conflict`, `reference.undefined`, `reference.disabled`, `name.duplicate`, `name.reserved`, `service.no_server`, `service.cycle`, `path.outside_root`, `path.kind`, `path.missing`, `path.unchecked`. Codes of warnings: `command.shell_syntax`, `build.argument_name`, `build.provenance_arguments`, `registry.loopback`, `service.long_stop_timeout`, `server_environment.no_effect`, `exception.unused`, `tls.many_servers` |

## Differences found in the documents, fourth part

| No. | Difference |
|---|---|
| D-128 | F-495 does not hold when the client has no known hosts file of the user: it prints only `Host key verification failed.`. F-496 reads as if the line `Offending` named the key that differs; it can name a correct key of another type. HST-023 says "the system-wide file", while OpenSSH reads two by default. Cases HST-010-3 and HST-023-2 as tests against the test server would read the real files of the account that runs the tests, because the client takes the home directory from the account database and not from `HOME`; they need an account of their own or a container |
| D-129 | Facts to add to `design/assumptions.md` (widens D-113): ten behaviours of the OpenSSH client about host keys that the code relies on, among them the debug line of D-117, the silent refusal of an unknown key, the literal paths of `GlobalKnownHostsFile`, the lines that name the place of an accepted and of a differing key, and the form of hashed names. All were observed on version 10.2 only |
| D-130 | Facts that the model server lacks about Docker Engine: the answer for a container that does not exist to inspect, update, wait, logs, the path status, an upload and a network connection; the start of a container that is not in the state `created`; a wait for a container in the state `restarting`; a creation that names a network or a named volume that does not exist; inspect and removal of a volume or an image that does not exist; and the status codes of the refusals of F-075, F-539, F-558, F-718, F-722 and F-725 |
| D-131 | Case CFG-026-3 looks only at the merged servers; its configuration is invalid in that environment by SVC-009, because a service without `servers` meets two servers. The row of CFG-038 for keys with their own rule for a missing file does not say whether the kind of the file is still checked. The statement that one run reports structural and semantic problems together (case CFG-034-1) is made by the case only, not by a requirement |
| D-132 | Rule 2 of `CONTRIBUTING.md` names three places that use a shell. The package `internal/remote` held a copy of the constant remote command of the fixed scripts; the constant moves to `internal/script`. `AGENTS.md`, "Rules that tools do not enforce", and the open point O-10 of the threat model are outdated in part, because the tests of `internal/rules` now enforce nine rules on the source code, and `CONTRIBUTING.md` does not point to that package. Plan 0002, "Packages", has no row for `internal/remote` and `internal/rules`. The function of `internal/transport` that returns the arguments of a connection without trust sources is no longer called and is removed with the command `server trust` |
