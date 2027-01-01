# 15. Command line and output: test cases

Test cases for the requirements of [../spec/15-cli-and-output.md](../spec/15-cli-and-output.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| CLI-001-1 | CLI-001 | `starshift --environment staging status` and `starshift status --environment staging` behave identically. |
| CLI-001-2 | CLI-001 | `starshift stat` is not treated as `status`: the error names the unknown command and the exit class is 2. |
| CLI-001-3 | CLI-001 | `--services web --services worker` selects `web` and `worker`, as `--services web,worker` does. |
| CLI-001-4 | CLI-001 | `--output text --output json` on any command: exit class 2. |
| CLI-001-5 | CLI-001 | `--timeout 10m --timeout 600s` on a command that accepts the option: exit class 2 with `usage.conflicting_options`, because the values are compared as typed; `--timeout 10m --timeout 10m` is accepted. |
| CLI-001-6 | CLI-001 | `--servers web,,db1`: the empty value stays in the list, and the check of the selection reports the second term as empty; exit class 2. `--servers web,web` selects the servers of `web` once and is no error. |
| CLI-002-1 | CLI-002 | In a directory without a configuration file and without a network connection, `starshift deploy --help` prints the help of `deploy` with at least two examples to standard output; exit class 0. |
| CLI-002-2 | CLI-002 | `starshift remove --yes --help` prints only the help, and nothing is removed. |
| CLI-002-3 | CLI-002 | `starshift` without arguments: the usage text is on standard error, standard output is empty, exit class 2. |
| CLI-002-4 | CLI-002 | With a configuration file that has a syntax error, or a template with an unset variable, `starshift --help` prints the overview without aliases and one line on standard error that names the reason; exit class 0. |
| CLI-002-5 | CLI-002 | `starshift frobnicate --help`, where `frobnicate` is no command: the overview is printed to standard output; exit class 0. |
| CLI-002-6 | CLI-002 | `starshift config --help` lists the subcommands of `config`, one line each, and the overview lists `config validate` and `config show` as two lines. |
| CLI-002-7 | CLI-002 | `STARSHIFT_OUTPUT=xml`: `starshift --help` and `starshift version --help` print the help; exit class 0. |
| CLI-003-1 | CLI-003 | `starshift deplyo`: the message says that `deplyo` is unknown and suggests `deploy`; exit class 2. |
| CLI-003-2 | CLI-003 | `starshift logs --tial 50`: the message suggests `--tail` and shows the synopsis of `logs`; exit class 2. |
| CLI-003-3 | CLI-003 | `starshift logs --tail` without a value: the message names the missing value; exit class 2. |
| CLI-003-4 | CLI-003 | In a directory without a configuration file, `starshift ship`: the message says that `ship` is not a command; exit class 2. |
| CLI-003-5 | CLI-003 | With a configuration file that has a syntax error, `starshift ship` ends with exit class 3, and `starshift version` does not read the file and ends with exit class 0. |
| CLI-003-6 | CLI-003 | `starshift` without arguments and `starshift config` without a subcommand: the error has the code `usage.missing_command`; `starshift version extra`: the code `usage.unexpected_argument`; exit class 2 each. |
| CLI-003-7 | CLI-003 | `STARSHIFT_OUTPUT=xml`, `STARSHIFT_LOG_FILES=maybe` and `starshift versoin`: three errors are reported, the two variables first in the order of CLI-010; exit class 2. |
| CLI-004-1 | CLI-004 | The commands and options in the complete help output of every command equal the set that the program accepts, apart from the request for completion candidates of a version that has the command `completion`. |
| CLI-004-2 | CLI-004 | A version without the command `completion`: a command line whose first word starts with two underscores, such as `starshift __complete version`, is an unknown command; exit class 2. |
| CLI-005-1 | CLI-005 | With the alias `wipe: "volume remove uploads"` and no terminal, `starshift wipe` ends with exit class 4 and `confirmation.required`; `starshift wipe --yes` is confirmed by the typed option. |
| CLI-005-2 | CLI-005 | The help of `server trust` and of `recover` marks `--fingerprint` and `--hooks` as options that count only when typed; a configuration with the alias `settle: "recover --hooks completed"` is invalid (exit class 3), and the message names the alias and the option. |
| CLI-006-1 | CLI-006 | With the environments `staging` and `production`, `starshift status --environment staging --output json` describes `staging`, and standard output holds one JSON document. |
| CLI-006-2 | CLI-006 | `starshift config validate --config deploy/app.yaml` validates the file `deploy/app.yaml`. |
| CLI-006-3 | CLI-006 | `--timeout 1m30s` and `--timeout 100h` are accepted on a command that takes the option; `--timeout 0s` and `--lock-wait 0s` are usage errors with exit class 2. |
| CLI-006-4 | CLI-006 | `--connect-parallel 08` is accepted as 8, and `--connect-parallel +8` and `--connect-parallel 0x8` are usage errors. |
| CLI-006-5 | CLI-006 | `-vvv` on any command selects the debug level, as `-vv` does. |
| CLI-006-6 | CLI-006 | `config show --config ""` ends with exit class 3 and says that the path is empty; `config show --environment ""` ends with exit class 2 and `usage.unknown_environment`. |
| CLI-007-1 | CLI-007 | Inventory `web-1`, `web-2`: `starshift status --servers web-9` lists `web-1` and `web-2`, contacts no server and ends with exit class 2. |
| CLI-007-2 | CLI-007 | `worker` runs only on `web-2`: `starshift logs --servers web-1 --services worker` says that the selection is empty; exit class 2. |
| CLI-007-3 | CLI-007 | `starshift status --servers web-2,web-1` lists `web-1` before `web-2`, as in the inventory. |
| CLI-007-4 | CLI-007 | `db` was deleted from the configuration and a record on `web-1` still names it: `starshift remove --services db --dry-run` lists `db` as not in the configuration, exit class 0; `starshift remove --services nosuch --dry-run` ends with exit class 2. |
| CLI-007-5 | CLI-007 | `worker` was deleted from the configuration and the release record to be deployed names it: `rollback` with `--services worker` is accepted, and its plan states that `worker` is not in the configuration. |
| CLI-007-6 | CLI-007 | A configuration with the services `web` and `db`: `starshift logs --services dbb` lists `web` and `db` and ends with exit class 2. |
| CLI-007-7 | CLI-007 | `demo` is disabled for the environment and a release record on `web-1` names it: `starshift remove --services demo` is accepted and its plan marks `demo` as disabled in the configuration, and `starshift deploy --services demo` ends with exit class 4, `service.disabled`. |
| CLI-008-1 | CLI-008 | `starshift version --servers web-1`: the message says that `--servers` does not apply to `version`; exit class 2. |
| CLI-008-2 | CLI-008 | `starshift status --yes`: no server is contacted; exit class 2. |
| CLI-008-3 | CLI-008 | `starshift deploy --quiet --verbose`: nothing is built or deployed; exit class 2. |
| CLI-008-4 | CLI-008 | `starshift status --skip-hook notify` ends with exit class 2 and contacts no server; `starshift ingress upgrade --skip-hook pre-batch` accepts the option. |
| CLI-008-5 | CLI-008 | `starshift version --short --output json`: exit class 2 with `usage.conflicting_options`. With `STARSHIFT_OUTPUT=json` and no `--output`, `starshift version --short` prints the version number and a line feed; exit class 0. |
| CLI-009-1 | CLI-009 | `starshift deploy --timeout 10m` with a build that still runs after 10 minutes: the build is stopped, no server was changed, the error has the code `timeout.invocation` and names the phase `build`; exit class 1. |
| CLI-009-2 | CLI-009 | A server does not answer: `starshift status --connect-timeout 5s` reports it as unreachable after about 5 seconds, with the reason "connection timed out after 5s". |
| CLI-009-3 | CLI-009 | A readiness timeout of `30s` expires: the error names the readiness timeout, its value `30s` and the key that sets it. |
| CLI-009-4 | CLI-009 | `starshift deploy --timeout 10m`, every targeted server serves the new release and a `post-deploy` entry still runs after 10 minutes: the entry is stopped, the error has the code `timeout.invocation`, the summary states that the release is live; exit class 6. |
| CLI-009-5 | CLI-009 | `starshift deploy --timeout 10m` to `web-1` and `web-2` with `drain_timeout: 5m`, the limit reached just after the new container of `web` on `web-1` was made current: the drain and the retirement on `web-1` complete, so the process ends later than 10 minutes; `web-2` is `not_started`; exit class 5. |
| CLI-010-1 | CLI-010 | `STARSHIFT_OUTPUT=json`: `starshift status` writes a JSON document to standard output. |
| CLI-010-2 | CLI-010 | `STARSHIFT_OUTPUT=xml`: `starshift status` contacts no server, names `STARSHIFT_OUTPUT` and ends with exit class 2. |
| CLI-010-3 | CLI-010 | `STARSHIFT_LOG_FILES=off`: `starshift deploy` writes no local log file. |
| CLI-010-4 | CLI-010 | `STARSHIFT_HOOK` and `STARSHIFT_OPERATION_ID` set by hand in a shell: `starshift prune --yes` is refused with exit class 4 and deletes nothing; `starshift status` works as usual. |
| CLI-010-5 | CLI-010 | `STARSHIFT_OUTPUT=` set to the empty string: `starshift status` prints text, as without the variable; `STARSHIFT_CONFIG=` set to the empty string: the candidate in the current directory is used. |
| CLI-010-6 | CLI-010 | `STARSHIFT_OUTPUT=xml`: `starshift version --output text` and `starshift config validate` both end with exit class 2 and name the variable, although neither uses its value. |
| CLI-010-7 | CLI-010 | `STARSHIFT_LOG_DIR=logs`, a relative path: every command ends with exit class 2 and names the variable. `STARSHIFT_LOG_DIR=/nonexistent/logs`: `starshift version` ends with exit class 0. |
| CLI-010-8 | CLI-010 | `CI=FALSE` on a terminal selects plain line output, and `TERM=DUMB` selects nothing. With `TERM` not set, a terminal shows live progress and colour. |
| CLI-010-9 | CLI-010 | `STARSHIFT_OUTPUT=made-up-credential-7Qx2`: `starshift version` ends with exit class 2, names `STARSHIFT_OUTPUT` and the values `text` and `json`, and neither standard error nor the JSON document of `--output json` holds any part of the value. |
| CLI-011-1 | CLI-011 | `STARSHIFT_OUTPUT=json`: `starshift status --output text` prints text. |
| CLI-011-2 | CLI-011 | `STARSHIFT_OUTPUT=json`: `starshift status --verbose` states on standard error that the output form was taken from `STARSHIFT_OUTPUT`. |
| CLI-011-3 | CLI-011 | `STARSHIFT_CONFIG=missing.yaml`: `starshift config validate --verbose` states that the configuration file was taken from `STARSHIFT_CONFIG` before it reports that the file does not exist. |
| CLI-012-1 | CLI-012 | Environments `staging` and `production`, `STARSHIFT_ENVIRONMENT=production`: `starshift deploy` without `--environment` ignores the variable, and the environment is selected by the rules of the configuration alone. |
| CLI-012-2 | CLI-012 | `STARSHIFT_YES=1` and no terminal: `starshift remove` removes nothing; exit class 4. |
| CLI-013-1 | CLI-013 | In a CI job whose standard input is not a terminal, every command ends without waiting for input. |
| CLI-013-2 | CLI-013 | `yes \| starshift remove`: the piped input is not read, nothing is removed; exit class 4. |
| CLI-013-3 | CLI-013 | A deployment without a terminal that needs no confirmation runs to its end without a question. |
| CLI-013-4 | CLI-013 | Standard input is `/dev/null` and standard error a file: a command that reaches a point where it would ask on a terminal ends with exit class 4 without waiting, and the file names the option that answers the question. |
| CLI-014-1 | CLI-014 | On a terminal, `starshift prune` asks its question and the answer `YES` lets the command proceed. |
| CLI-014-2 | CLI-014 | On a terminal, `starshift remove` prints its impact and the question is answered with the return key alone: a line states that nothing was changed, every container still runs; exit class 4, `confirmation.declined`. |
| CLI-014-3 | CLI-014 | No terminal and no `--yes`: `starshift remove` prints the impact, changes nothing and names `--yes`; exit class 4, `confirmation.required`. |
| CLI-014-4 | CLI-014 | `starshift remove --yes` while another operation holds the lock: the lock is respected; exit class 4. |
| CLI-014-5 | CLI-014 | While `starshift remove` waits for the answer, another operation for the same project and environment starts on another machine and takes the lock. |
| CLI-014-6 | CLI-014 | In a CI job without a terminal, `starshift remove --yes` prints the impact, asks nothing and removes. |
| CLI-014-7 | CLI-014 | `starshift volume remove --yes` without a volume name: exit class 2, and no volume is deleted. |
| CLI-014-8 | CLI-014 | `starshift remove` showed an impact with `web` and `worker` and waits; another operation deploys a new service `cron`; the answer `y` is given: `starshift` reports that `cron` was not part of the confirmed impact, removes nothing and ends with exit class 4. |
| CLI-015-1 | CLI-015 | `starshift deploy --version 3f9a2c1` from a terminal and from a CI job, with the same state of the servers: both runs go through the same phases and end with the same exit class. |
| CLI-016-1 | CLI-016 | `starshift deploy > result.txt` on a terminal: progress is visible on the terminal, and `result.txt` holds only the final summary. |
| CLI-016-2 | CLI-016 | `starshift status --output json 2>/dev/null`: standard output parses as one JSON document. |
| CLI-016-3 | CLI-016 | `starshift status \| head -n 1`: when the reader closes the pipe, `starshift` ends without writing an error. |
| CLI-016-4 | CLI-016 | `starshift version --output json --servers web-1`: the error is on standard error as text, and standard output holds one document of the kind `error` with the same error. |
| CLI-017-1 | CLI-017 | A deployment to two servers on a terminal, in the rollout phase: one line for each service being replaced shows the server, the service, the current step and the time elapsed in that step. |
| CLI-017-2 | CLI-017 | While later phases run, the line of a finished phase still shows its final state and duration. |
| CLI-018-1 | CLI-018 | `starshift deploy 2> deploy.log`: `deploy.log` contains no control sequence, and every line starts with a timestamp. |
| CLI-018-2 | CLI-018 | On a terminal with `CI=true`, `starshift deploy` uses plain line output. |
| CLI-018-3 | CLI-018 | A build that runs for 2 minutes without output: with plain line output, at least 3 lines about the build are written in that time. |
| CLI-018-4 | CLI-018 | Plain line output without `--verbose`: the end of each step on each server is one line with its duration, and no line holds a colour sequence. |
| CLI-018-5 | CLI-018 | A deployment with plain line output that ends with a warning and an error: every line of both starts with a timestamp. A usage error of `starshift version` has none. |
| CLI-019-1 | CLI-019 | The progress output of a deployment, captured in any state, contains no percentage of the whole deployment and no estimated time of completion. |
| CLI-019-2 | CLI-019 | A rollout over 5 servers of which 2 are finished shows "2 of 5 servers". |
| CLI-019-3 | CLI-019 | The connection is lost while a container is being stopped: the step is shown as `unknown`, not as done. |
| CLI-020-1 | CLI-020 | A deployment to three servers that fails on the second: the summary has three rows with the outcomes `succeeded`, `failed` and `not_started`, each with the release the server runs. |
| CLI-020-2 | CLI-020 | A deployment in which every server already runs the release: every row shows `unchanged`; exit class 0. |
| CLI-020-3 | CLI-020 | After a failed command, the summary contains the path of the local log file. |
| CLI-021-1 | CLI-021 | `starshift deploy --quiet` that succeeds without warnings: standard error is empty, standard output holds the final summary; exit class 0. |
| CLI-021-2 | CLI-021 | `starshift deploy --quiet` that fails: the error is on standard error with cause, scope, observed state and next action. |
| CLI-021-3 | CLI-021 | `starshift deploy -v` shows each command run on a server, and no secret value appears in it. |
| CLI-021-4 | CLI-021 | The same deployment run with `--quiet` and with `-v -v`: both local log files record the same types of event at the same level of detail. |
| CLI-021-5 | CLI-021 | A deployment that succeeds: the final summary names the local log file with `--verbose` and not without it; nothing else on standard output differs. |
| CLI-021-6 | CLI-021 | On a terminal, `starshift remove --quiet` prints the impact and asks its question. |
| CLI-022-1 | CLI-022 | `--no-color`, or `NO_COLOR=1`, on a terminal: the output of `starshift status` contains no colour sequence. |
| CLI-022-2 | CLI-022 | `starshift status` with output redirected to a file: the file contains no colour sequence. |
| CLI-022-3 | CLI-022 | A failed phase shown on a terminal with colour carries the word `failed` in addition to the colour. |
| CLI-022-4 | CLI-022 | `--no-color` on a terminal: live progress is shown without colour. An error on a terminal with colour: only the word `Error` is coloured. |
| CLI-023-1 | CLI-023 | `starshift deploy --output json` fails in the rollout phase while the previous release still serves: one JSON document with `"outcome": "failed"`, `"exit_class": 1`, `"state_after": "unchanged"` and one entry in `errors`; the process ends with exit class 1. |
| CLI-023-2 | CLI-023 | `starshift status --output json --servers web-9` with an unknown server: a document with `"schema": "error/v1"`, `"outcome": "usage_error"` and `"exit_class": 2`. |
| CLI-023-3 | CLI-023 | A configuration with two errors: `starshift config validate --output json` writes its validation result with `valid: false` and two diagnostics, not a document of the kind `error`, exit class 3; `starshift deploy --output json` writes a document with `"schema": "error/v1"` and `"outcome": "invalid_configuration"`. |
| CLI-023-4 | CLI-023 | A deployment replaced `web` on `web-1` and lost the connection to `web-2` during the traffic switch: the service `web` of `web-1` has the outcome `done`, the server `web-2` the outcome `unknown`, `state_after` and the outcome of the command are `unknown`; exit class 5. |
| CLI-023-5 | CLI-023 | A service has a secret: no JSON document of any command contains the value. |
| CLI-023-6 | CLI-023 | In every JSON document of `starshift`, `exit_class` equals the exit status of the process. |
| CLI-023-7 | CLI-023 | Two candidate configuration files in the current directory: `starshift config validate --output json` writes a document with `"schema": "error/v1"`, `"outcome": "invalid_configuration"` and `"exit_class": 3`, not a validation result. |
| CLI-023-8 | CLI-023 | The connection to `web-2` is lost while its service `web` is replaced: in the JSON document the service `web` of `web-2` has the outcome `unknown`, not `failed`, and the entry of `web-1` holds `batch`, `before` and `detail`. |
| CLI-024-1 | CLI-024 | Every JSON document that `starshift` can write is valid against the published JSON Schema file of its `schema` value. |
| CLI-024-2 | CLI-024 | From the second release on, the release pipeline compares each schema file of the source tree with the file of the same name at the tag of the previous release of the same major version: every member of the older file exists in the newer one with the same type, and no value was added to a closed enumeration; otherwise the pipeline fails. |
| CLI-024-3 | CLI-024 | `starshift run --list --output json` writes a document whose `schema` is `runs/v1`. |
| CLI-024-4 | CLI-024 | Every schema file is named `<kind>-v<major>.schema.json`, declares draft 2020-12, has no `$id` and accepts a document of its kind with a member that the schema does not name, at the top level and in a nested object. |
| CLI-025-1 | CLI-025 | `starshift deploy --log-file deploy.jsonl`: every line is a valid JSON object, the first has the type `log.header` with `"schema": "operation-log/v1"`, the last the type `operation.finished`, and `seq` increases by 1 from 1. |
| CLI-025-2 | CLI-025 | A deployment that delivers a secret to a service: the value is found neither in the operation log nor in the local log file; the name of the secret is. |
| CLI-025-3 | CLI-025 | A deployment with a build, a notice and one service: the log holds each line of the build as a `step.output` event with `line`, the notice as a `notice` event, and the outcome of the service as a `service.finished` event with `outcome` and `duration_ms`; none of them has the type `debug`. |
| CLI-026-1 | CLI-026 | A hook prints the value of a secret it was given, and the deployment runs with `-v -v`: the terminal output and the local log file show the redaction marker in place of the value. |
| CLI-026-2 | CLI-026 | The help of every command contains no option that turns redaction off. |
| CLI-027-1 | CLI-027 | A script that uses only commands, options, exit classes and JSON members keeps working without change after an upgrade of `starshift` within one major version. |
| CLI-028-1 | CLI-028 | A build that fails to compile: `starshift deploy` changes no server; exit class 1. |
| CLI-028-2 | CLI-028 | Another operation holds the lock: `starshift deploy` changes nothing; exit class 4. |
| CLI-028-3 | CLI-028 | Every server serves the new release and a `post-deploy` entry exits with code 3: exit class 6, the summary states that the release is live, and the code 3 is recorded in the result. |
| CLI-028-4 | CLI-028 | A configuration with an unknown key: `starshift deploy` builds nothing; exit class 3. |
| CLI-028-5 | CLI-028 | `starshift exec web -- sh -c 'exit 4'`: the exit status is 4, the final line says that the command exited with status 4, and no error of class 4 is reported. |
| CLI-028-6 | CLI-028 | A deployment with a failing `pre-build` entry: nothing is built, no server is changed; exit class 1. |
| CLI-028-7 | CLI-028 | `starshift version`, `starshift config show` and the help with standard output on a full disk, with text and with JSON output: exit class 1, and standard error holds one error with the code `output.not_written` and its cause. |
| CLI-028-8 | CLI-028 | `starshift deploy --output json > result.json` on a full disk, and every targeted server serves the new release, or nothing needed to change: exit class 6, and the error names the release and the servers and says that the command is not to be repeated. |
| CLI-028-9 | CLI-028 | `starshift remove --yes` and `starshift prune --yes` complete their work and cannot write the result: exit class 6; with `--dry-run`: exit class 1, and the error says that no server was changed. |
| CLI-028-10 | CLI-028 | `starshift build` publishes an image and cannot write its result: exit class 1, and the error names the published reference. |
| CLI-028-11 | CLI-028 | A deployment ends with exit class 5 and cannot write its result: the exit class stays 5, and standard error also holds the error `output.not_written`. |
| CLI-028-12 | CLI-028 | `run` and `exec` with `--output json` whose command exits with status 0 cannot write its document: exit class 1 with the code `output.not_written`, and the error says that the command itself completed. With status 7 the exit status stays 7, and standard error also holds the error. |
| CLI-029-1 | CLI-029 | A deployment to `web-1`, `web-2`, `web-3` succeeds on `web-1` and fails on `web-2` before a service was made current: outcomes `succeeded`, `failed`, `not_started`; exit class 5. |
| CLI-029-2 | CLI-029 | A deployment to two servers fails on the first before a service was made current: outcomes `failed` and `not_started`, both servers serve the previous release; exit class 1. |
| CLI-029-3 | CLI-029 | A deployment succeeds on `web-1`; on `web-2` the service `web` was made current and the service `worker` then fails: outcomes `succeeded` and `partial`; exit class 5. |
| CLI-029-4 | CLI-029 | A deployment in two batches: every server of both batches serves the new release and a `post-batch` entry of the second batch fails: exit class 6. |
| CLI-029-5 | CLI-029 | A deployment in two batches: a `post-batch` entry of the first batch fails: the second batch is not started, the servers of the first batch serve the new release and those of the second the previous one; exit class 5. |
| CLI-029-6 | CLI-029 | `starshift deploy --update-stateful db`: the update of `db` completes and a `pre-switch` entry then fails: every application service serves the previous release, the summary lists `db` as updated; exit class 5, not 1. |
| CLI-029-7 | CLI-029 | `starshift deploy --update-stateful db`: the update of `db` completes, every application service is made current on every server, and a `post-deploy` entry fails: exit class 6, not 5. |
| CLI-029-8 | CLI-029 | Every service is current on every targeted server, and the removal of the former container of `web` on `web-2` is not confirmed: the container is reported; exit class 6. |
| CLI-029-9 | CLI-029 | `starshift deploy --update-stateful db,cache`: the update of `db` completes and a `pre_update` entry of `cache` fails: the command ends with exit class 5, whatever class the error of `cache` carries on its own. |
| CLI-029-10 | CLI-029 | A stop-first replacement of `worker` fails and a container of the previous release serves again; nothing else changed: exit class 1. |
| CLI-029-11 | CLI-029 | The connection is lost while a `pre-switch` entry with `in: release` runs, and its outcome cannot be observed: no container of the new release is started; exit class 5. |
| CLI-029-12 | CLI-029 | `starshift status` observes every targeted server and finds an interrupted run on one: exit class 7; with a second server that cannot be reached: exit class 5. |
| CLI-029-13 | CLI-029 | A targeted server cannot be reached: `starshift recover` without an option ends with exit class 5; `starshift releases`, `starshift audit` and `starshift lock status` end with exit class 1. |
| CLI-029-14 | CLI-029 | A targeted server cannot be reached: `starshift server check` reports it as a finding, not as an error of the command; exit class 7. |
| CLI-029-15 | CLI-029 | `starshift service restart worker` of a stop-first service: the serving container is taken down and the new container fails, so that no container serves `worker`: exit class 5. |
| CLI-029-16 | CLI-029 | `starshift service start worker` of a service that is stopped on purpose: the new container fails; no container served before and none serves afterwards: exit class 1. |
| CLI-029-17 | CLI-029 | `starshift service stop web` records the stop and cannot change the routes: the container keeps serving, exit class 5; `starshift service stop web` run again completes the stop with exit class 0. |
| CLI-029-18 | CLI-029 | `starshift deploy` to `web-1` and `web-2` with nothing to change on either: both have the outcome `unchanged`; exit class 0, not 1. With `web-1` `unchanged` and `web-2` brought to the release: outcomes `unchanged` and `succeeded`; exit class 0, not 5. |
| CLI-029-19 | CLI-029 | `starshift service stop web` stops the serving container of `web` on every targeted server: no container serves `web`, which is the wanted state; exit class 0, not 5. |
| CLI-029-20 | CLI-029 | `starshift remove --yes` removes every container of the project and environment on every targeted server and no step fails: nothing is served afterwards; exit class 0. |
| CLI-029-21 | CLI-029 | `starshift server setup --apply --yes` for `web-1` and `web-2`: all steps run on `web-1` and `web-2` cannot be reached: exit class 5, not 4. With nothing pending on `web-1` and `web-2` not reachable, no server was changed: exit class 4. |
| CLI-029-22 | CLI-029 | `starshift server setup --apply --yes` runs all steps on every selected server, and the closing check of one server has a blocking finding: exit class 7. |
| CLI-029-23 | CLI-029 | `server setup` without `--apply` for two servers, one with a pending step and one that cannot be reached: exit class 4. With both reached and a step pending on one: exit class 7. |
| CLI-030-1 | CLI-030 | Every error of every command has a non-empty `code`, `cause` and `observed.summary`, and at least one entry in `next`. |
| CLI-030-2 | CLI-030 | The same failure with text output and with `--output json`: code, scope, cause, observed state and next actions are the same. |
| CLI-030-3 | CLI-030 | A failed build, an error that concerns no single server: in JSON, `scope.server` is `null` and `scope.phase` is `build`. |
| CLI-031-1 | CLI-031 | From the second release on, the release pipeline compares the published list of error codes of the source tree with the list at the tag of the previous release of the same major version: every code of the older list is in the newer one with the same classes; otherwise the pipeline fails. |
| CLI-031-2 | CLI-031 | Every error that the program can create has a code of the published list, and the list holds no code that no part of the program reports. |
| CLI-032-1 | CLI-032 | SIGINT during the build phase of a deployment: the build process is stopped, no server was changed, the summary says so; exit class 130. |
| CLI-032-2 | CLI-032 | SIGINT while a deployment waits for the new container of `web` on `web-1` to become ready: the wait ends, the new container is removed and its log tail kept, the previous release still serves, `web-1` has the outcome `failed`, the lock is released; exit class 130. |
| CLI-032-3 | CLI-032 | SIGTERM just after the new container of `web` on `web-1` was made current, with `web-2` still to come: the replacement on `web-1` is completed and recorded, `web-2` is not started, the summary shows `web-1` on the new release and `web-2` on the previous one, `state_after` is `partial`; exit class 143. |
| CLI-032-4 | CLI-032 | SIGINT after a command printed its final summary and before the process ends: the exit class is that of the summary. |
| CLI-032-5 | CLI-032 | SIGINT during a stop-first replacement of `worker` on `web-1`, after the former container was removed and while the new container waits for readiness with `20s` of its readiness timeout left: the wait is not cancelled and the new container is not removed; it becomes ready within the `20s` and is made current, no further service or server begins, the summary shows `worker` on the new release; exit class 130. |
| CLI-032-6 | CLI-032 | The same signal, and the new container of `worker` does not become ready within the rest of its readiness timeout: the service fails as without a signal, a container of the previous release is created and serves; exit class 130. |
| CLI-032-7 | CLI-032 | SIGINT while `starshift config show` or `starshift version` writes its result: the command ends at once with exit class 130, and standard error holds no line about stopping. |
| CLI-032-8 | CLI-032 | SIGINT while `server trust` reads the host keys of five servers: one error with the code `interrupted.signal` names the servers whose work was ended and those that were not started, and the report still holds one result for every server. |
| CLI-032-9 | CLI-032 | SIGINT while `deploy` waits for the answer to the confirmation of its plan: the question ends, no lock is taken, nothing is changed; exit class 130. |
| CLI-033-1 | CLI-033 | A deployment that is stopping after a first SIGINT and waits for a hook receives a second SIGINT: the process ends within `2s`, the hook process is killed, one line on standard error names the operation identifier, `status` and `recover`; exit class 130. |
| CLI-033-2 | CLI-033 | A command that is stopping after a first SIGINT receives SIGHUP: it ends at once with exit class 130, the class of the first signal, and its runtime directory is removed. |
| CLI-033-3 | CLI-033 | A command that changes no server, such as `releases`, receives a second SIGINT while it stops: the one line on standard error says that the command changes no server and names running it again, and it names neither `status` nor `recover`. |
| CLI-033-4 | CLI-033 | A command that finishes its orderly stop while the line of the second signal, or of the limit of the orderly stop, is still being written to a slow standard error: nothing of the command is written after that, and the line is complete. |
| CLI-034-1 | CLI-034 | `XDG_STATE_HOME` unset: `starshift deploy` creates a file named after the start time, `deploy` and the operation identifier in `~/.local/state/starshift/logs`, with mode `0600`. |
| CLI-034-2 | CLI-034 | `XDG_STATE_HOME=/data/state`: the file of `starshift deploy` is in `/data/state/starshift/logs`. |
| CLI-034-3 | CLI-034 | A log directory that cannot be written to: `starshift deploy` prints one warning and runs to its end; the exit class is that of the deployment. |
| CLI-034-4 | CLI-034 | `starshift status` without `--log-file` adds no file to the log directory. |
| CLI-034-5 | CLI-034 | A log directory `~/.local/state/starshift/logs` with mode `0755`: `starshift deploy` builds and deploys nothing, and the message names the folder and the mode `0700`; exit class 4. |
| CLI-035-1 | CLI-035 | `starshift deploy --quiet`: the local log file contains `debug` events and the output of the build. |
| CLI-035-2 | CLI-035 | `starshift exec --log-file` with a command that prints the content of a file of a container: the content is not in the log file. |
| CLI-035-3 | CLI-035 | A `pre-deploy` entry prints `200 MiB` of text and then the line `done`: the local log file is not larger than `50 MiB` and holds one `log.truncated` event, one `log.output_cut` event with the number of bytes left out, the last `64 KiB` of the output with the line `done`, and `operation.finished` as its last line. |
| CLI-035-4 | CLI-035 | A secret command fails and writes a token to its standard error: the token is not in the local log file; the name of the secret and the exit status of the command are. |
| CLI-035-5 | CLI-035 | 1,000 hook entries print `1 MiB` each: the local log file is not larger than `50 MiB`, and its last line is `operation.finished` with `omitted_events` greater than 0. |
| CLI-036-1 | CLI-036 | The process of a deployment is killed with SIGKILL during the rollout: every complete line of the local log file is a valid JSON object, the events of every phase before the rollout are present, and the step in progress has a `step.started` event without a `step.finished` event. |
| CLI-036-2 | CLI-036 | The connection is lost while a container is being stopped, and the process lives on: the log holds the `step.started` event of the step and a `step.progress` event with the outcome `unknown`, and no `step.finished` event for it. |
| CLI-037-1 | CLI-037 | A log directory with 100 log files and `STARSHIFT_LOG_MAX_FILES` unset: `starshift deploy` deletes the oldest file, and the directory holds 100 files after the run. |
| CLI-037-2 | CLI-037 | A log file that is 45 days old is deleted by the next `starshift deploy`. |
| CLI-037-3 | CLI-037 | A file `notes.txt` in the log directory is unchanged after `starshift deploy`. |
| CLI-037-4 | CLI-037 | `STARSHIFT_LOG_MAX_FILES=1` and a deployment that has run for an hour: a second invocation that writes a log file starts and ends; the log file of the deployment still exists, the deployment keeps writing to it, and its final summary names a file that exists. |
| CLI-037-5 | CLI-037 | The log file of an invocation that was killed with SIGKILL is subject to retention like any other file at the next invocation. |
| CLI-038-1 | CLI-038 | After a failed deployment, the file that the summary names exists, and its first line has the type `log.header` with the version of `starshift`, the command and the platform. |
| CLI-039-1 | CLI-039 | With the Bash script loaded, completing `starshift dep` offers `deploy`. |
| CLI-039-2 | CLI-039 | A configuration with the services `web` and `worker`: completing `starshift logs --services ` offers `web` and `worker`. |
| CLI-039-3 | CLI-039 | `starshift completion powershell`: exit class 2. |
| CLI-039-4 | CLI-039 | A configuration with the alias `ship` and two environments whose servers differ: completing `starshift ship ` offers nothing; `starshift deploy --servers ` offers the servers of both environments and `all`; with `--environment staging` before it, those of `staging` only. |
| CLI-039-5 | CLI-039 | `starshift completion --output ` offers `text` alone, and `starshift status --output=j` offers `json`. |
| CLI-040-1 | CLI-040 | A secret whose source is a command that creates a marker file: after completion candidates were produced for any command line, the marker file does not exist. |
| CLI-040-2 | CLI-040 | Without a network connection, completing `starshift deploy --servers ` offers the server names of the inventory. |
| CLI-040-3 | CLI-040 | A configuration file with a syntax error: completing `starshift logs --services ` offers no candidate and prints nothing. |
| CLI-040-4 | CLI-040 | An empty local log directory is still empty after completion has run 10 times. |
| CLI-040-5 | CLI-040 | A template file whose server name comes from a variable: completing `starshift status --servers ` offers the rendered name. A template whose variable is not set offers nothing and prints nothing. |
| CLI-040-6 | CLI-040 | `STARSHIFT_OUTPUT=xml`: completing `starshift lock status --servers web` offers the servers, prints nothing to standard error and ends with exit class 0. |
| CLI-041-1 | CLI-041 | In a directory without a configuration file and without a network connection, `starshift version` prints all lines; exit class 0. |
| CLI-041-2 | CLI-041 | `starshift version --short`: standard output holds the version number and a line feed, and nothing else. |
| CLI-041-3 | CLI-041 | `starshift version --output json` lists `status/v1` in `schemas`. |
| CLI-041-4 | CLI-041 | `starshift version` states `29.8.2` as the minimum Docker Engine version, in the text form and in `minimum_engine_version`. |
| CLI-041-5 | CLI-041 | `starshift version --output json` names the repository `ghcr.io/brmnl/starshift-ingress` and the line 1 in `ingress`, and no digest. |
| CLI-041-6 | CLI-041 | A release binary: `built_at` is the time of the commit of its tag. A build that recorded no revision: `revision` and `built_at` are `null`, and the text form says `not recorded`. |
| CLI-042-1 | CLI-042 | Every command of the index prints its help with exit class 0, and `starshift plan` is an unknown command with exit class 2. |
