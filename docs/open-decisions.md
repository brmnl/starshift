# Open decisions

Questions that only the maintainer can answer. Work does not stop for them: where a question concerns behaviour, the code holds the reading stated here and the requirement stays `partial` in `internal/tools/speccheck/pending.txt`.

An entry is added when a question arises and removed when it is answered. The answer goes where it belongs: into the specification, a decision record in [decisions/](decisions/README.md) or a plan in [plans/](plans/README.md).

## How to answer

Each entry has a number, the options and a recommendation. An answer names the number and the option, for example "D-003: a".

Where the recommendation is the reading that the code already holds, a yes is enough. The answer "all as recommended" settles every entry at once.

## Start here

These entries are real choices and deserve attention first: D-076, then D-008, D-010 to D-014, D-037 to D-043, D-078 and D-079. The entries under "Readings to confirm" need only a yes.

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
| D-076 | ING-030 to ING-036; step 6 of [plan 0001](plans/0001-first-release.md) | The measurement of task S1 shows that the reload of the ingress configuration does not meet the goal: with `20ms` of latency about 10 of 310 requests per second fail at each switch before they reach an upstream, and a WebSocket client that reconnects at once is sometimes reset ([known-issues.md](known-issues.md), entry 1). Which mechanism does the traffic switch use? | a: another mechanism, chosen from the measurements of task S2 (#48). b: the reload stays, the limit is stated, and the description of the repository no longer names deployment without downtime. c: the reload stays until the ingress software changes its behaviour | a, decided when task S2 has numbers | No ingress code exists yet. Needed before milestone M6 |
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
