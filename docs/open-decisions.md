# Open decisions

Questions that only the maintainer can answer. Work does not stop for them: where a question concerns behaviour, the code holds the reading stated here and the requirement stays `partial` in `internal/tools/speccheck/pending.txt`.

An entry is added when a question arises and removed when it is answered. The answer goes where it belongs: into the specification, a decision record in [decisions/](decisions/README.md) or a plan in [plans/](plans/README.md).

## How to answer

Each entry has a number, the options and a recommendation. An answer names the number and the option, for example "D-003: a".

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
