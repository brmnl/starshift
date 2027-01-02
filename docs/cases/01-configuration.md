# Cases for 01. Configuration

Test cases for the requirements of [01-configuration.md](../spec/01-configuration.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| CFG-001-1 | CFG-001 | A directory holds `starshift.yaml`: `config validate` run there loads that file. |
| CFG-001-2 | CFG-001 | A directory without a candidate whose parent holds `starshift.yaml`: `status` ends with exit class 3, names the directory and the four candidate names, shows the file of the parent as a hint and contacts no server. |
| CFG-001-3 | CFG-001 | A directory without a candidate and no network connection: `version` ends with exit class 0, and `ingress hash-password` does not fail for lack of a configuration file and opens no connection. |
| CFG-001-4 | CFG-001 | A directory without a candidate, three levels below a directory that holds `starshift.yml`: the error has the code `config.not_found` and shows that file as a hint. A directory that holds only a directory named `starshift.yaml`: the name counts as the candidate, and the command ends with exit class 3 and `config.unreadable`. |
| CFG-002-1 | CFG-002 | No candidate in the current working directory: `config validate --config deploy/staging.yaml` loads that file, and the project root is `deploy/`. |
| CFG-002-2 | CFG-002 | `STARSHIFT_CONFIG=a.yaml` and `--config b.yaml`: `b.yaml` is loaded. |
| CFG-002-3 | CFG-002 | `--config missing.yaml` where the file does not exist: a command that needs the configuration ends with exit class 3 and names `missing.yaml`. |
| CFG-002-4 | CFG-002 | `STARSHIFT_CONFIG` set to the empty string: the candidate in the current working directory is used. |
| CFG-002-5 | CFG-002 | `--config app.yaml` where `app.yaml` is a symbolic link to `../shared/app.yaml`, or a named pipe: the file is not read, and the command ends with exit class 3 and `config.unreadable`. A link to a file in the same directory is read. |
| CFG-003-1 | CFG-003 | A directory holds `starshift.yaml` and `starshift.yaml.tmpl`: `deploy` ends with exit class 3, names both files, builds nothing and contacts no server. |
| CFG-003-2 | CFG-003 | A directory holds `starshift.yaml` and `starshift.yml`: `config validate` ends with exit class 3 and names both files. |
| CFG-003-3 | CFG-003 | The same directory: `config validate --config starshift.yml` loads `starshift.yml`. |
| CFG-004-1 | CFG-004 | A project without a `.starshift/` folder: `config validate` reports nothing about the folder. |
| CFG-004-2 | CFG-004 | A file `.starshift/starshift.yaml` and no candidate in the project root: `config validate` in the project root ends with exit class 3 because no candidate was found. |
| CFG-005-1 | CFG-005 | The key `project` on lines 2 and 9 of the top-level map: `config validate` ends with exit class 3 and names `project`, line 2 and line 9. |
| CFG-005-2 | CFG-005 | A file with the value `!!binary aGVsbG8=`: it is rejected with the line of the tag. |
| CFG-005-3 | CFG-005 | A file with two documents separated by `---`: it is rejected with the line at which the second document starts. |
| CFG-005-4 | CFG-005 | A file with a duplicate key on line 9 and an unknown key on line 20: both are reported in one run. A file with a second document and an unknown key: only the second document is reported. |
| CFG-006-1 | CFG-006 | A plain file of 2 MiB: the command ends with exit class 3 and names the limit of 1 MiB. |
| CFG-006-2 | CFG-006 | Ten anchors that each refer ten times to the previous one, so that expansion would exceed 100,000 values: the command ends within `1s` with exit class 3 and names the limit on values. |
| CFG-006-3 | CFG-006 | A key of the top-level map whose value is a list nested 32 levels deep, so that the innermost list is at level 33 with the top-level map as level 1: the file is rejected, and the message names the limit of 32 levels and the line. With one list less the file is within the limit. |
| CFG-006-4 | CFG-006 | A text of 1 MiB that holds more than 100,000 values without an alias: it is rejected with the limit on values, and parsing it needs at most `1s` of processor time. |
| CFG-007-1 | CFG-007 | A string field with the plain value `no`: an error at that line says to quote the value. |
| CFG-007-2 | CFG-007 | A boolean field with the value `yes`: an error says to use `true` or `false`. |
| CFG-007-3 | CFG-007 | An integer field with the value `0777`: an error says that a leading zero is not accepted and that octal forms are not supported. |
| CFG-007-4 | CFG-007 | A string field with the plain value `1.10`: `config show` gives the string `1.10`. |
| CFG-007-5 | CFG-007 | `web:` without a value under `services` in the base configuration: an error at that line suggests `web: {}`. |
| CFG-007-6 | CFG-007 | A boolean field with the value `"true"` in quotes and an integer field with `"5"`: both are accepted. A string field with the plain value `Null`: the error is that of a null value, not "quote this value". |
| CFG-007-7 | CFG-007 | `mode: 0400` without quotes on a secret of a service: an error at that line says to quote the value and shows `"0400"`. |
| CFG-008-1 | CFG-008 | A duration field with the value `30`: an error says that a unit is missing and gives `30s` as an example. |
| CFG-008-2 | CFG-008 | A duration field with the value `30s1m`: an error says that units must be in descending order. |
| CFG-008-3 | CFG-008 | A size field with the value `512m`: `config show` gives `512MiB`. |
| CFG-008-4 | CFG-008 | A duration field with the value `1m05s`: it is accepted as `1m5s`. A size field with the value `2048KiB`: `config show` gives `2MiB`. A size field with the value `1mib`: an error names the accepted units. |
| CFG-009-1 | CFG-009 | The example of CFG-009: `config show` gives `services.mailer.command` as `["bin/worker"]` and `services.mailer.environment` as `{QUEUE: mail}`. |
| CFG-009-2 | CFG-009 | A map with `<<: *missing` and no anchor `missing`: the file is rejected with the line of the alias. |
| CFG-009-3 | CFG-009 | An anchored map whose `interval` is `30`, and an alias to it on line 40: the error about `interval` names line 40 and the line of the anchor. |
| CFG-009-4 | CFG-009 | A map with the quoted key `"<<"`: nothing is merged, and the key is reported as an unknown key. An anchor name that is defined twice: an alias after the second definition has the value of the second. |
| CFG-010-1 | CFG-010 | A top-level key `x-defaults` holding an anchored map with arbitrary keys: validation reports nothing for it. |
| CFG-010-2 | CFG-010 | A key `x-note` inside `services.web`: an unknown-key error names `services.web.x-note`. |
| CFG-011-1 | CFG-011 | `version: 2` and a `starshift` that supports format version 1: `deploy`, like every command that needs the configuration, ends with exit class 3 and one message that names version 2, version 1 and the running version; nothing is built and no server is contacted. |
| CFG-011-2 | CFG-011 | A file without `version` and with the unknown key `servces`: `config validate` reports both problems in one run. |
| CFG-011-3 | CFG-011 | `version: "1"` in quotes is accepted. `version: 0` and an unknown key: both are reported in one run. |
| CFG-011-4 | CFG-011 | `version: 2` and `minimum_tool_version: "9.0"` with a running `starshift` 1.3.2: the single message is that of `minimum_tool_version`. |
| CFG-012-1 | CFG-012 | `minimum_tool_version: "1.4"` and a running `starshift` 1.3.2: `deploy` ends with exit class 3, names 1.4.0 and 1.3.2 and does nothing else. |
| CFG-012-2 | CFG-012 | `minimum_tool_version: "1.4"` and a running `starshift` 1.4.0: `config validate` reports nothing for the key. |
| CFG-012-3 | CFG-012 | `minimum_tool_version: latest`: an error says that the form `MAJOR.MINOR` or `MAJOR.MINOR.PATCH` is required. |
| CFG-012-4 | CFG-012 | `minimum_tool_version: "1.04"`: an error names the form, also in a development build, which otherwise warns that it cannot compare versions and continues. |
| CFG-013-1 | CFG-013 | A file that uses a deprecated key: `config validate` ends with exit class 0 and a warning that names the key, its line and its replacement. |
| CFG-013-2 | CFG-013 | A file valid for release 1.2, validated by release 1.9 with the same format version: it is valid, and `config show` gives the same effective value for every key that existed in release 1.2. |
| CFG-014-1 | CFG-014 | `project: My_App`: an error names the key, the line and the allowed characters. |
| CFG-014-2 | CFG-014 | `project: myapp` and the single environment `default`: the network that a deployment creates has a name starting with `myapp-default-`. |
| CFG-014-3 | CFG-014 | Project `a-b` with environment `c` is deployed on a server: `deploy` for project `a` with environment `b-c` on that server ends in the preflight phase with exit class 4 and the finding `name.collision`, which names the network `a-b-c-default` and both pairs; no object on the server was created, changed or removed. |
| CFG-014-4 | CFG-014 | `STARSHIFT_PROJECT=other` in the environment: every command uses the project name of the file. |
| CFG-015-1 | CFG-015 | A file with `version: 1`, `project: myapp`, one server and one service that sets no key: `config validate` ends with exit class 0. |
| CFG-015-2 | CFG-015 | That file: `config show` contains no route and no published port, and shows the readiness, drain and stop timeouts as `30s`. |
| CFG-015-3 | CFG-015 | A file without `servers`: `config validate` reports the missing key `servers`. |
| CFG-016-1 | CFG-016 | `LOG_LEVEL: ${LOG_LEVEL:-info}` and `LOG_LEVEL` not set: the effective value is `info`. |
| CFG-016-2 | CFG-016 | `PUBLIC_URL: "https://${APP_DOMAIN:?set APP_DOMAIN to the public host name}/"` under `services.web.environment` and `APP_DOMAIN` not set: validation ends with exit class 3, and the error names `APP_DOMAIN`, the file, the line, the key path and the message "set APP_DOMAIN to the public host name". |
| CFG-016-3 | CFG-016 | `REGION` set to the empty string and the value `${REGION-eu}`: the effective value is the empty string. |
| CFG-016-4 | CFG-016 | The value `echo $HOME`: the effective value is `echo $HOME`. |
| CFG-016-5 | CFG-016 | The values `$${HOME}` and `a$$b`: the effective values are `${HOME}` and `a$b`, and the variable `HOME` is not read. |
| CFG-016-6 | CFG-016 | The value `cost: 5$ per unit`: the effective value is unchanged. |
| CFG-017-1 | CFG-017 | `port: ${PORT}` in an integer field and `PORT=8080`: the effective value is the integer 8080. |
| CFG-017-2 | CFG-017 | The same field and `PORT=eighty`: validation ends with exit class 3, and the error names `PORT` and the key path and does not contain `eighty`. |
| CFG-017-3 | CFG-017 | A variable whose value is `a: b`, a line break and `c: d`, substituted into a string field: the effective value is one string that contains the line break, and no key is added. |
| CFG-017-4 | CFG-017 | `environments.production` holds `${PROD_TOKEN_URL}` and the variable is not set: `config show --environment staging` ends with exit class 0. |
| CFG-017-5 | CFG-017 | A hook entry `run: echo ${HOME} $$` and a secret with `command: printf '%s' "${TOKEN}"` while `TOKEN` is not set: `config validate` reports nothing for either value, and `config show` shows both strings unchanged. |
| CFG-017-6 | CFG-017 | `aliases: { tail: "logs --services ${SVC}" }` and `SVC=web`: `config show aliases` shows the value of `tail` as written, with `${SVC}` in it. |
| CFG-017-7 | CFG-017 | `project: ${NAME}`: an error says that variable substitution is not allowed in `project`. |
| CFG-017-8 | CFG-017 | `environments.staging.confirm: ${CONFIRM}` with `CONFIRM=true`: the value is not substituted, and an error says that the key takes `true` or `false`. A value `${}` under `aliases`: nothing is reported for it. |
| CFG-017-9 | CFG-017 | `NOTE: ${NOTE}` with a value of `NOTE` that is not valid UTF-8: validation ends with exit class 3, and the error names `NOTE` and the key path and not the value. |
| CFG-018-1 | CFG-018 | Two values that refer to the unset variables `A` and `B`: `config validate` reports both errors in one run, with their lines. |
| CFG-018-2 | CFG-018 | The value `${DB_PASSWORD}` in the `environment` map of a service: `config validate` warns, names `DB_PASSWORD` and recommends a secret, and the warning does not change the exit class. |
| CFG-019-1 | CFG-019 | A template with `REGION: {{ quote (env "REGION") }}` and a `range` over `split "," (envOr "FEATURES" "")` that writes `FEATURE_{{ upper $name }}: "1"`, with `REGION=eu` and `FEATURES=search,export`: `config render` prints `REGION: "eu"`, `FEATURE_SEARCH: "1"` and `FEATURE_EXPORT: "1"`. |
| CFG-019-2 | CFG-019 | A template whose rendered output has an unknown key: `config validate` reports the key exactly as for a plain file with that content. |
| CFG-019-3 | CFG-019 | A template file: `status` creates and changes no file in the project root. |
| CFG-020-1 | CFG-020 | `{{ env "REGION" }}` and `REGION` not set: a command that needs the configuration ends with exit class 3 and names `REGION` and the template line. |
| CFG-020-2 | CFG-020 | `{{ envOr "REGION" "eu" }}` and `REGION` not set: the output contains `eu`. |
| CFG-020-3 | CFG-020 | `{{ exec "id" }}`: the command ends with exit class 3 when the template is parsed, names the function `exec` and the line, and runs nothing. |
| CFG-020-4 | CFG-020 | `{{ quote (env "MOTTO") }}` and `MOTTO` holding `say "hi": now`: the output at that place is one double-quoted scalar with the inner quotes escaped. |
| CFG-020-5 | CFG-020 | `{{ printf "%p" (list) }}`, and `{{ env "DATA" }}` with a value of `DATA` that is not valid UTF-8: each ends with exit class 3 and names the verb or the variable. |
| CFG-021-1 | CFG-021 | A template that calls itself without end through `define` and `template`: rendering stops, and the command ends within `5s` with exit class 3 and names the limit that was reached. |
| CFG-021-2 | CFG-021 | A template that loops without end and writes no output: `config validate` ends with exit class 3 when `5s` of rendering have passed and names the limit on rendering time; no program was started. |
| CFG-021-3 | CFG-021 | A template whose output would be 3 MiB: the command ends with exit class 3 and names the limit of 1 MiB on rendered output. |
| CFG-021-4 | CFG-021 | A template and an unchanged environment: two runs of `config render` give identical output. |
| CFG-021-5 | CFG-021 | A template file in a project cloned from an untrusted source, with network access blocked and under process tracing: `config validate` starts no process and opens no file other than the template file and the files that CFG-036 names. |
| CFG-021-6 | CFG-021 | A template that calls itself inside 5,000 nested conditions, and a template with 60,000 nested conditions: the command ends with exit class 3 and names the limit of 10,000 levels; the program does not end through a full stack. |
| CFG-022-1 | CFG-022 | A template with an unclosed `{{ if }}` starting on line 12: `config validate` ends with exit class 3 and names the template file and a template line. |
| CFG-022-2 | CFG-022 | `{{ required (env "API_TOKEN") "" }}` on line 7 and `API_TOKEN=tok-9f3a71c2`: `config validate` ends with exit class 3 and names the template file and line 7, and neither standard error, nor the JSON result, nor the log of the invocation contains `tok-9f3a71c2`. |
| CFG-022-3 | CFG-022 | A rendered output with a duration without a unit on rendered line 30: the diagnostic has the form `starshift.yaml.tmpl (rendered):30:17`, names the key path and does not contain the value. |
| CFG-023-1 | CFG-023 | A file without `environments`: `config show` reports the selected environment as `default`. |
| CFG-023-2 | CFG-023 | `LOG_LEVEL: info` in the base, `LOG_LEVEL: debug` in the entry of `staging`, and an entry `production` without it: `config show --environment staging` gives `debug`, and `--environment production` gives `info`. |
| CFG-023-3 | CFG-023 | An environment named `Prod_1`: an error names the key and the allowed characters. |
| CFG-023-4 | CFG-023 | `environments` with the entry `staging:` without a value: an error at that line suggests `staging: {}`. |
| CFG-024-1 | CFG-024 | The environments `staging` and `production`: `deploy` without `--environment` ends with exit class 2, lists both names and contacts no server. |
| CFG-024-2 | CFG-024 | The single declared environment `staging`: `status` without `--environment` acts on `staging` and names it in its output. |
| CFG-024-3 | CFG-024 | The single declared environment `production`: `deploy` without `--environment` ends with exit class 2. |
| CFG-024-4 | CFG-024 | The environments `staging` and `production` and `STARSHIFT_ENVIRONMENT=staging`: `deploy` without the option ends with exit class 2 and lists both names; the variable has no effect. |
| CFG-025-1 | CFG-025 | `environments.production.confirm: true`, no terminal and no advance confirmation: `deploy --environment production` ends with exit class 4 before any server is changed. |
| CFG-025-2 | CFG-025 | `environments.staging` without `confirm`: `deploy --environment staging` asks for no confirmation because of this setting. |
| CFG-026-1 | CFG-026 | `command: ["bin/server"]` and `environment: {LOG_LEVEL: info, CACHE: "on"}` on `web` in the base, `command: ["bin/server", "--verbose"]` and `environment: {LOG_LEVEL: debug}` in the entry of `staging`: `config show --environment staging` gives `command` with the two entries of the override, and `environment` with `LOG_LEVEL: debug` and `CACHE: "on"`. |
| CFG-026-2 | CFG-026 | An environment entry with `project: other`: an error says that `project` cannot be set per environment. |
| CFG-026-3 | CFG-026 | A base with one server and a service that names it under `servers`, and an environment entry whose `servers` map declares a second server: with that environment selected, `config show servers` shows both servers. |
| CFG-027-1 | CFG-027 | `FEATURE_BETA: "1"` and `LOG_LEVEL: info` in the base, `FEATURE_BETA: null` in the entry of `production`: `config show --environment production` contains `LOG_LEVEL` and not `FEATURE_BETA`. |
| CFG-027-2 | CFG-027 | An environment entry with `services.wrker: null` where the base defines no service `wrker`: an error names `environments.<name>.services.wrker` and says that there is nothing to remove. |
| CFG-027-3 | CFG-027 | An environment entry with `servers: null` and no other server definition: validation of that environment reports the missing key `servers` and names the line of the removal. |
| CFG-027-4 | CFG-027 | An environment entry that sets `services.web.command: [bin/server, null]`: an error at the null says that there is nothing to remove at that place. |
| CFG-028-1 | CFG-028 | `demo` with `enabled: false` in the base and `enabled: true` in the entry of `staging`: `config show --environment production` gives `services.demo.enabled` as `false`, and `--environment staging` as `true`. |
| CFG-028-2 | CFG-028 | A task that refers to the service `demo`, disabled in the selected environment `production`: an error names the task and the disabled service. |
| CFG-028-3 | CFG-028 | An enabled service whose servers are all removed in the selected environment: an error says that the service has no server. |
| CFG-028-4 | CFG-028 | `demo` was deployed and is then disabled for the environment: `starshift status` shows its container as that of a disabled service, and `starshift remove --services demo` removes it. |
| CFG-029-1 | CFG-029 | A setting with a built-in default, a value in the base and another in the selected environment: `config show --provenance` shows the value of the environment with the environment entry as its origin. |
| CFG-029-2 | CFG-029 | A setting that also has a command-line option: a command run with the option uses its value for that invocation, and the file is not changed. |
| CFG-029-3 | CFG-029 | A project-level `image` in an environment entry and a service-level `image` in the base: with that environment selected, the service uses its service-level value. |
| CFG-030-1 | CFG-030 | The only environment is `production`, and `aliases: { ship: "deploy --environment production" }`: `starshift ship` finds the alias although no environment was selected and behaves as `deploy --environment production`. |
| CFG-030-2 | CFG-030 | A directory without a configuration file: `starshift console` ends with exit class 2 and names `console` as an unknown command. |
| CFG-030-3 | CFG-030 | A template file whose first line calls `env "REGION"` while `REGION` is not set: `starshift console` ends with exit class 3, names `REGION` and the template line and says that `console` is not a command. |
| CFG-030-4 | CFG-030 | A configuration with the alias `console` and an unknown key under `services`: `status` runs no bootstrap stage, and its own loading reports the unknown key. |
| CFG-030-5 | CFG-030 | A configuration file with a YAML syntax error, and a template file that calls `env "REGION"` while `REGION` is not set: in both cases `starshift --help` prints the built-in help without aliases to standard output, writes one line that names the reason to standard error and ends with exit class 0. |
| CFG-030-6 | CFG-030 | `starshift.yaml` and `other.yaml`, and the alias `plain: version` in `other.yaml` only: `starshift plain --config other.yaml` and `starshift --config other.yaml plain` find the alias. With `pass: "run web -- bin/task"` in `other.yaml` only, `starshift pass --config other.yaml` ends with exit class 2 and `usage.conflicting_options`. |
| CFG-031-1 | CFG-031 | A service with the keys `helth` and `comand`: both are reported in one run, with the suggestions `health` and `command`. |
| CFG-031-2 | CFG-031 | A structural error inside `environments.production`: `deploy --environment staging` ends with exit class 3 and builds nothing. |
| CFG-031-3 | CFG-031 | A Docker Compose file passed with `--config compose.yaml`: `config validate` ends with exit class 3, reports the unknown keys and the missing keys, and shows the hint to the migration guidance once. |
| CFG-031-4 | CFG-031 | A base without `servers` and the environments `staging` and `production`, each with its own `servers` map: `config validate` reports no missing key and ends with exit class 0. |
| CFG-031-5 | CFG-031 | The same base and a third environment `qa` without a server: `config validate` ends with exit class 3 and one error that reports the missing key `servers` and names `qa`, while static validation of `deploy --environment staging` passes. |
| CFG-032-1 | CFG-032 | A service that refers to a secret that is not declared: an error names the service, the secret and the line, and no secret source is read. |
| CFG-032-2 | CFG-032 | A service that names a server that the selected environment removes: an error names the service and the server. |
| CFG-032-3 | CFG-032 | A semantic error only in the effective configuration of `production`: static validation of `deploy --environment staging` passes. |
| CFG-033-1 | CFG-033 | A file whose only diagnostic is a warning, such as the reference `${DB_PASSWORD}` to a variable with a sensitive name: `deploy` prints the warning once and proceeds. |
| CFG-033-2 | CFG-033 | The same file: `config validate` ends with exit class 0, and `config validate --strict` with exit class 3. |
| CFG-034-1 | CFG-034 | An unknown key on line 14, a bad duration on line 22 and an undeclared secret reference on line 40: `config validate` reports all three in one run in that order, each with file, line, column and key path, and ends with exit class 3. |
| CFG-034-2 | CFG-034 | A YAML syntax error on line 8 and an unknown key on line 20: only the syntax error is reported, with line 8. |
| CFG-034-3 | CFG-034 | A file with 250 unknown keys: `config validate` with human-readable output prints 100 diagnostics and a line stating that 150 more exist. |
| CFG-034-4 | CFG-034 | The environments `staging` and `production`, and a value of the base that is invalid only together with the entry of `production`: `config validate` reports it once, with a message that ends with the name `production`. A value of the base that is invalid in both: it is reported once and names no environment. A value written in the entry of `staging`: its key path starts with `environments.staging`. |
| CFG-034-5 | CFG-034 | A file without `project`: the diagnostic stands at the position of the top-level map. A problem of the second item of a list: its key path ends in `[1]`. |
| CFG-035-1 | CFG-035 | An invalid configuration: `deploy` ends with exit class 3, opens no SSH connection, builds no image, reads no secret source and runs no hook. |
| CFG-035-2 | CFG-035 | A valid configuration naming a server that does not answer: `config validate` ends with exit class 0, and `deploy` reports the failure as a preflight failure. |
| CFG-036-1 | CFG-036 | Secrets with command sources and hooks at every hook point, under process tracing with network access blocked: `config validate` and `config show` end with exit class 0, start no process and attempt no connection. |
| CFG-036-2 | CFG-036 | An operator machine without Docker and without an SSH client: `config validate` on a valid file ends with exit class 0. |
| CFG-036-3 | CFG-036 | A secret whose source is an environment variable that is not set: `config show` ends with exit class 0 and shows the secret as a reference. |
| CFG-037-1 | CFG-037 | A readiness timeout left at its default and a new container that does not become ready: when the timeout expires during `deploy`, the message names the service, the server, the key of the readiness timeout, the value `30s` and that it is the default. |
| CFG-037-2 | CFG-037 | A timeout key with the value `-5s`: an error names the key and the line. |
| CFG-037-3 | CFG-037 | A valid configuration: `config show` shows the readiness timeout and the stop timeout of each service with values, and the drain timeout of each service with a route, which alone has one ([06-ingress.md](../spec/06-ingress.md), ING-032). |
| CFG-038-1 | CFG-038 | A configuration in `/srv/app/starshift.yaml` with a path key set to `deploy/files/app.conf`, run from `/tmp` with `--config /srv/app/starshift.yaml`: the path resolves to `/srv/app/deploy/files/app.conf`. |
| CFG-038-2 | CFG-038 | A path key set to `../shared/Dockerfile`: an error says that the path leaves the project root. |
| CFG-038-3 | CFG-038 | A path key set to `certs/site.pem`, where `certs` is a symbolic link to `/etc/ssl/private`: `config validate` ends with exit class 3, and the error says that the path leaves the project root through a symbolic link and gives the named and the resolved path. |
| CFG-038-4 | CFG-038 | A path key naming a file that does not exist: `config validate` warns, names the path and ends with exit class 0. |
| CFG-038-5 | CFG-038 | A service with a provisioned file whose source path does not exist: `deploy` ends with exit class 3 before a build starts and before a server is contacted, naming the key and the path, while `status` gives only the warning. |
| CFG-038-6 | CFG-038 | A hook entry `run: scripts/missing.sh --flag` where the script does not exist: `config validate` reports nothing about a path, and the missing script is reported when the entry runs. |
| CFG-038-7 | CFG-038 | A provisioned file whose `source` names an existing named pipe: `config validate` ends with exit class 3 and names the key and the path. |
| CFG-039-1 | CFG-039 | A container path written as `data/uploads`: an error says that the path must be absolute. |
| CFG-039-2 | CFG-039 | A container path written as `/data/../etc`: an error names the `..` component. |
| CFG-039-3 | CFG-039 | A top-level key `state_dir`: it is reported as an unknown key. |
| CFG-040-1 | CFG-040 | An empty directory named `My App`: `init` creates `starshift.yaml` with `project: my-app`, and the output states that the name came from the directory name. |
| CFG-040-2 | CFG-040 | A directory that holds `starshift.yml`: `init` ends with exit class 4, names `starshift.yml`, and creates or changes no file. |
| CFG-040-3 | CFG-040 | A directory with a `Dockerfile` and a `compose.yaml`: `init --address 192.0.2.10` creates a file with one server and one service `web` without a route, the output mentions the `Dockerfile` and the migration guidance, and `config validate` ends with exit class 0. |
| CFG-040-4 | CFG-040 | A directory named `123`: `init` without `--project` ends with exit class 2 and creates nothing. |
| CFG-040-5 | CFG-040 | `init --address 192.0.2.10 --address 192.0.2.11`: the file holds `server-1` and `server-2` in that order, the service `web` names both, and `config validate` ends with exit class 0. |
| CFG-040-6 | CFG-040 | `init --config app.yaml.tmpl`, `init --image app:1`, and an address that is none: each ends with exit class 2 and creates nothing. A target in a directory that does not exist ends with exit class 1. |
| CFG-040-7 | CFG-040 | A directory `shop` with a `Dockerfile`, and `init --config deploy/app.yaml` where `deploy` holds none: the project is named `shop`, and the output says that no `Dockerfile` was found. With a `Dockerfile` in `deploy` the output says that the image is built from the project. |
| CFG-040-8 | CFG-040, CLI-028 | `init` with a standard output on a full disk: the file is created, the command ends with exit class 1, and the error says that the file was created and that the command is not to be repeated. |
| CFG-041-1 | CFG-041 | A valid file with the environments `staging` and `production`: `config validate` without options validates both, names both in the success line and ends with exit class 0. |
| CFG-041-2 | CFG-041 | Only `production` refers to the unset variable `PROD_DOMAIN`: `config validate` ends with exit class 3 and a diagnostic that names `production`; with `--environment staging` it ends with exit class 0; with `--allow-unset` it ends with exit class 0 and a warning. |
| CFG-041-3 | CFG-041 | JSON output and a file with two errors: standard output holds one document of the kind `config-validate` with `valid: false` and two entries in `diagnostics`, and the exit class is 3. |
| CFG-041-4 | CFG-041 | JSON output and a YAML syntax error on line 8: standard output holds one document of the kind `config-validate` with `valid: false`, one diagnostic with line 8, `project` set to `null` and an empty `environments` list. |
| CFG-041-5 | CFG-041 | JSON output and a directory without a candidate: standard output holds one document of the kind `error`, and the exit class is 3. |
| CFG-041-6 | CFG-041 | JSON output and a directory that holds `starshift.yaml` and `starshift.yml`: standard output holds one document of the kind `error` that names both files, and the exit class is 3. |
| CFG-041-7 | CFG-041 | A valid file without `environments`: the line of success reads `environments: default`. |
| CFG-041-8 | CFG-041 | A file with an unknown key and `config validate --environment qa`, where `qa` is not declared: exit class 3 with the diagnostics of the file, not exit class 2. |
| CFG-041-9 | CFG-041 | `--allow-unset`, `URL: ${HOST:?set HOST}` with `HOST` not set, and `PORT: ${PORT:?set PORT}` with `PORT` set to the empty string: the first is a warning, the second stays an error; exit class 3. |
| CFG-041-10 | CFG-041 | JSON output and a valid file with one warning: the warning is in `diagnostics`, the common member `warnings` is empty, and the diagnostic is also on standard error. |
| CFG-042-1 | CFG-042 | A template file and all variables it reads: `config render` writes the rendered YAML to standard output and ends with exit class 0. |
| CFG-042-2 | CFG-042 | A plain file: the standard output of `config render` equals the file content byte for byte. |
| CFG-042-3 | CFG-042 | A template whose output contains an unknown key: `config render` prints the output and ends with exit class 0. |
| CFG-042-4 | CFG-042 | A template that calls `env "REGION"` while `REGION` is not set: `config render` writes nothing to standard output, names `REGION` and the template line on standard error and ends with exit class 3. |
| CFG-042-5 | CFG-042 | `config render --line-numbers` for a template whose rendered output has an error on line 31: the line with the number 31 is the one that the diagnostic of `config validate` names. |
| CFG-042-6 | CFG-042 | `config render --output json` ends with exit class 2 and names the option and the command; `config render --output text`, and `config render` with `STARSHIFT_OUTPUT=json`, print the text. |
| CFG-043-1 | CFG-043 | The minimal configuration of CFG-015: `config show` names the environment `default` and shows the service with its default timeouts and the restart policy `unless-stopped`. |
| CFG-043-2 | CFG-043 | The environments `staging` and `production`: `config show` without `--environment` ends with exit class 2 and lists both names. |
| CFG-043-3 | CFG-043 | A service `worker` with `environment: {QUEUES: default}` and `server_environment` entries `workers-eu: {REGION: eu}` and `worker-3: {QUEUES: "default,slow"}`, with `worker-3` in the group `workers-eu`: `config show services.worker.environment --servers worker-3` prints the map with `QUEUES: default,slow` and `REGION: eu`. |
| CFG-043-4 | CFG-043 | A secret declared with a command source: `config show` shows it by name with its source kind and does not run the command. |
| CFG-043-5 | CFG-043 | A service with one `files` entry with `content: hello` and one with `source: conf/app.conf`, under file access tracing: `config show` prints `hello` and the path `conf/app.conf`, does not open `conf/app.conf` and does not print its content. |
| CFG-043-6 | CFG-043 | `config show services.web.command[0]` prints the first item of the list after a comment line with the key path; `config show services.wbe` ends with exit class 2 and `usage.invalid_value`, and standard output is empty. |
| CFG-043-7 | CFG-043 | A service that sets no limit and no stop signal: the YAML output holds the comment lines `# mem_limit: unlimited` and `# cpus: unlimited` and one for `stop_signal` below the keys of the service, and the JSON document holds no such member. A server written as `web-1: 203.0.113.10` is shown as that string. |
| CFG-043-8 | CFG-043 | The inventory `web-1`, `web-2`: `config show --servers web-1` prints the configuration, `config show --servers all` ends with exit class 2 and lists the two servers, and no server is contacted. |
| CFG-043-9 | CFG-043 | A configuration without the key `ingress`: the output holds no `ingress`. A configuration with `hooks: {}`: the output holds a list for each of the nine hook points. |
| CFG-044-1 | CFG-044 | A value set in the base on line 9 and replaced by the entry of `staging` on line 19: `config show --environment staging --provenance` gives the origin `environment staging` with line 19. |
| CFG-044-2 | CFG-044 | A key that the file does not set: the same command shows it with the origin `default`. |
| CFG-044-3 | CFG-044 | A value written as `${REGION:-eu}`: the origin names the line of the reference and the variable `REGION`. |
| CFG-044-4 | CFG-044 | A value written as an alias on line 20, whose anchor is on line 5: the YAML comment names both lines, and the JSON origin has `line` 20 and `anchor_line` 5. An entry that a merge key brings has the line of the alias of the merge key and the line of the anchored map. |
| CFG-044-5 | CFG-044 | A setting that a command-line option supplied: its origin is that option, by its name, and holds no file and no line. The other keys of the same map keep their origins. |
| CFG-044-6 | CFG-044 | A template file whose first lines are produced by a loop: the origin names the line of the rendered output, and the name of the file is marked `(rendered)`. |
| CFG-044-7 | CFG-044 | A value that refers to the variable `REGION`, which is set: the origin names `REGION` in the YAML comment and in the JSON member `variables`, and neither holds the value of the variable. Where the variable has a sensitive name, the value itself is shown as `[redacted]` beside its origin. |
| CFG-044-8 | CFG-044 | `config show --servers web-1 --provenance` with a variable from the entry `web-1` of `server_environment`: its origin is `server_environment web-1` with its line, and names the environment where the entry of an environment holds it. |
| CFG-044-9 | CFG-044 | `config show --output json` without `--provenance`: the member `provenance` is `null`. With the option and a key path, the object holds the values of that part under their whole key paths. |
| CFG-045-1 | CFG-045 | A service with `environment: {API_TOKEN: abc123}`: `config show` prints `API_TOKEN: "[redacted]"` and does not contain `abc123`. |
| CFG-045-2 | CFG-045 | The value `postgres://app:s3cret@db.internal/app` under the name `DATABASE_URL`: `config show` prints `postgres://app:[redacted]@db.internal/app`. |
| CFG-045-3 | CFG-045 | An `environment` entry that refers to a secret by name: `config show` shows the name of the secret and no value. |
| CFG-045-4 | CFG-045 | `DSN=postgres-main`, a template that reads it with `envOr "DSN" ""`, and a rendered value built from it that is outside the allowed values of its key: the error names the key path, and no diagnostic of the invocation contains `postgres-main`. |
| CFG-045-5 | CFG-045 | `API_TOKEN=tok-9f3a71c2` and the key `environment.UPSTREAM_AUTH` of a service, written once as `${API_TOKEN}` in a plain file and once as `{{ quote (env "API_TOKEN") }}` in a template file: `config show` prints `[redacted]` for the value in both cases, and `config render` prints the value of the template file unchanged. |
| CFG-045-6 | CFG-045 | `REGION=eu-west` is read through `${REGION}` in one field, and another field holds the literal text `eu-west` with a value outside the allowed set: the diagnostic of the second field shows `[redacted]` in place of the text, and its key path is unchanged. |
| CFG-045-7 | CFG-045 | `API_TOKEN: ${TOKEN:?set TOKEN in the environment}` with `TOKEN` not set: the error shows the message "set TOKEN in the environment". |
| CFG-045-8 | CFG-045 | The values `postgres://app:pa/ss@db.internal/app` and `amqp://u:p?a#b@mq:5672/` under the names `DATABASE_URL` and `BROKER_URL`: `config show` prints `postgres://app:[redacted]@db.internal/app` and `amqp://u:[redacted]@mq:5672/`, and `https://example.com/users/@me` is printed unchanged. |
| CFG-045-9 | CFG-045 | A template file with `show: config show {{ env "API_TOKEN" }}` under `aliases`: `starshift --help` lists `show` with `[redacted]`, and `starshift show` writes `starshift config show [redacted]` to standard error. |
| CFG-046-1 | CFG-046 | No configuration file: `config schema` writes a JSON Schema document whose identifier is the address of CFG-046 for the format version 1 to standard output and ends with exit class 0. |
| CFG-046-2 | CFG-046 | Every configuration example of the specification, completed as the rule for examples states where it is a fragment: the release tests fail unless the schema and `config validate` accept each one. |
| CFG-046-3 | CFG-046 | A file with `port: ${PORT}` in an integer field: the schema accepts it. |
| CFG-046-4 | CFG-046 | The file that `init` created, opened in an editor that supports schema association by comment: the editor finds the schema through the first line of the file. |
| CFG-047-1 | CFG-047 | A file with the top-level key `networks` and a service with the key `replicas`, neither of which is in the index: `config validate` ends with exit class 3 and reports both as unknown keys. |
| CFG-047-2 | CFG-047 | A server written as a string, a hook entry written as a string, a secret entry written as a name and a volume written as `data:/var/lib/data`: each is accepted. A key `x-note` in an `environment` map is the name of a variable. |
| CFG-047-3 | CFG-047 | Every key of the index of the specification is a key of the validator with the same owner, and the tier that the validator holds for a key is that of its first owner, or `Release 1` where the index marks the key with it. |
