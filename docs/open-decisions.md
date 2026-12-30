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
