# 14. Operations: test cases

Test cases for the requirements of [14-operations.md](../spec/14-operations.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| OPR-001-1 | OPR-001 | A project on `web-1` and `web-2` with every service running and ready: `status` prints one row per server and service, lists no problem, changes nothing on either server and ends with exit class 0. |
| OPR-001-2 | OPR-001 | A deployment holds the lock on `web-1`: `status` from another operator machine completes without waiting, shows the lock as `held` with the operation identifier of the holder and does not fail because of the lock. |
| OPR-001-3 | OPR-001 | `status --interval 10s` without `--watch`: no server is contacted and the exit class is 2. |
| OPR-001-4 | OPR-001 | A service `legacy` that the configuration no longer declares and whose container runs on `web-1` under a record: `status --services legacy` shows it, marked as not declared, and does not end with exit class 2. |
| OPR-001-5 | OPR-001 | An inventory of 40 servers: at no moment are more than 8 connections being established, and all 40 servers are observed. |
| OPR-001-6 | OPR-001 | `web-1` takes its SSH identity from `identity.secret`, and the service `web` uses the secret `db_password`: `status` resolves the identity secret, observes `web-1`, makes no request for `db_password` and ends with exit class 0. |
| OPR-001-7 | OPR-001 | `status --watch`, and `status --images`, before Release 1: each is a usage error as an unknown option, no server is contacted, and the exit class is 2. |
| OPR-002-1 | OPR-002 | A server frozen with `lock freeze` and no other condition: `status` shows `freeze.state` `frozen` with the recorded reason and ends with exit class 0. |
| OPR-002-2 | OPR-002 | A deployment that holds the lock on `web-1` has written its `pending` release record and started a `pre-switch` entry: `status` shows `interrupted_run.state` `none` and `hooks.state` `none` for `web-1`. |
| OPR-002-3 | OPR-002 | A deployment failed on `web-1` yesterday and its failed `web` container was removed: `status` lists one kept log tail for `web-1` with the service `web`, its time and its file, reports no problem because of it and, with no other condition, ends with exit class 0. |
| OPR-003-1 | OPR-003 | A service whose container runs and whose readiness check currently fails: `state` is `running`, `health` is `unhealthy` and the exit class is 7. |
| OPR-003-2 | OPR-003 | A worker service without a health check and without a route: `health` is `running`, never `ready`, `route.state` is `none`, and neither is a problem. |
| OPR-003-3 | OPR-003 | A service in maintenance mode and no other condition: `route.state` is `maintenance` and the exit class is 0. |
| OPR-003-4 | OPR-003 | A service added to the configuration and not yet deployed: `state` is `not deployed` and, with no other condition, the exit class is 0. |
| OPR-003-5 | OPR-003 | The current release Q changed only `worker`, so that `web` runs in the container that release P created: `release.current` of the server is Q, `release` of `web` is P, `state` is `running`, no drift entry is reported for `web` and, with no other condition, the exit class is 0. |
| OPR-003-6 | OPR-003 | A stateful service `db` was updated to a new image with `service update` after the last deployment: `status` shows `image` as the digest of the update and `change` as `none`, and neither `status` nor `doctor --remote` reports drift for `db`. |
| OPR-003-7 | OPR-003 | A running container of the stateful service `db` whose record was deleted by hand: `state` is `record missing` and the exit class is 7. |
| OPR-003-8 | OPR-003 | A service stopped with `service stop`: `state` is `stopped`, its kept container is listed with the role `current` and the Docker state `exited`, `route.state` of a routed service is `unavailable`, and no problem is reported. |
| OPR-003-9 | OPR-003 | The configuration names a new image tag for the running stateful service `db` and no update was run: `change` is `pending change`, the text form shows `running, pending change`, and the exit class is 0. |
| OPR-003-10 | OPR-003 | The first creation of the stateful service `db` failed, and `service update db` then failed because its new container did not become ready, so that the record of `db` holds no previous definition: `state` is `update interrupted` and not `being replaced`, and the exit class is 7. |
| OPR-003-11 | OPR-003 | A removal of `web` died after it wrote the record of the removal, and the former container of `web` still runs: `state` is `not deployed`, the container has the role `leftover`, and the problem `leftover` is reported with exit class 7. |
| OPR-003-12 | OPR-003 | The configuration declares the stateful service `db`, which was never deployed: `state` is `not deployed`, `change` is `none`, and the exit class is 0. |
| OPR-004-1 | OPR-004 | The current container of `web` has exited on `web-1`: `state` is `down`, the container is listed with the Docker state `exited`, the problem `down` names `starshift logs` and `starshift service start web`, and the exit class is 7. |
| OPR-004-2 | OPR-004 | A deployment of release Q was killed on `web-1` and nothing holds the lock: `interrupted_run.state` is `present` with the release Q, its operation identifier and command, no member states how far the run came, the problem names the same command again and `starshift recover`, and the exit class is 7. |
| OPR-004-3 | OPR-004 | A deployment died after it started the new container of `web` and before the traffic switch: `web` is `running` in its former container, `leftovers` is 1, the new container has the role `leftover`, and the problem `leftover` is reported with exit class 7. |
| OPR-004-4 | OPR-004 | A deployment died after the point of no return of the stop-first service `worker`: `state` is `being replaced`, and the problem names the interrupted command, `starshift rollback` and `starshift recover`. |
| OPR-004-5 | OPR-004 | `service update db` died after the old container of the stateful service `db` was removed: `state` is `update interrupted`, the routes of `db` show `unavailable`, and the problem names `starshift service update db` and `starshift service update db --previous`. |
| OPR-004-6 | OPR-004 | A deployment to `web-1` and `web-2` ended with exit class 5 because the outcome of the `pre-switch` entry `migrate` on `web-1` could not be read: `hooks.state` is `outcome unknown` on both servers with the entry, its release and `web-1` as the place it ran, the problem names `starshift recover --hooks completed` and `starshift recover --hooks rerun`, and the exit class is 7. |
| OPR-004-7 | OPR-004 | The ingress container of a server with a routed service was stopped by hand: `ingress.state` is `not running`, the problem names `starshift ingress setup`, and the exit class is 7. |
| OPR-004-8 | OPR-004 | A deployment that holds the lock is replacing the stop-first service `worker`: `status` shows `being replaced` and, with no other condition, reports no problem and ends with exit class 0. |
| OPR-004-9 | OPR-004 | The stateful service `db` is `update interrupted` and its record holds no previous definition: the problem names `starshift service update db` and does not name `starshift service update db --previous`. |
| OPR-005-1 | OPR-005 | Three targeted servers of which `web-3` does not answer: `web-1` and `web-2` are reported in full, every value of `web-3` is `unknown`, the reason is stated and the exit class is 5. |
| OPR-005-2 | OPR-005 | A server that was observed as healthy one minute ago is now unreachable: `status` shows nothing from the earlier invocation for it. |
| OPR-005-3 | OPR-005 | A reachable server on which the ingress configuration cannot be read: the state and health of each service are reported, `route.state` of each routed service is `unknown`, the reason is stated and the exit class is 5. |
| OPR-005-4 | OPR-005 | The newest release record of a server is damaged and its newest readable `succeeded` record names release P: `release.current` is `unknown`, P is not shown as the current release, the damaged record is named, the states of the services are still reported and the exit class is 5. |
| OPR-006-1 | OPR-006 | A deployment succeeded on `web-1` and failed before the traffic switch on `web-2`: the summary state is `mixed` and names the release of each server. |
| OPR-006-2 | OPR-006 | One targeted server is unreachable: the summary state is `unknown` and the releases of the reachable servers are still listed. |
| OPR-006-3 | OPR-006 | Two servers with the current release Q, on both of which `web` runs in a container that release P created: the summary state is `uniform` and names Q. |
| OPR-007-1 | OPR-007 | Two servers with two services each, text output: the table of services has four rows, ordered by the position of the server in the inventory and then by the position of the service in the configuration. |
| OPR-007-2 | OPR-007 | An unreachable server, text output: the cells of that server contain the word `unknown` and none is empty. |
| OPR-008-1 | OPR-008 | An unreachable server, `status --output json`: standard output holds one valid JSON document in which the server has `"reachability": "unreachable"` and every enumeration below it is `"unknown"`, and the exit class is 5. |
| OPR-008-2 | OPR-008 | A service without a route, `status --output json`: the member `route` is present with `"state": "none"`. |
| OPR-009-1 | OPR-009 | `status --watch` on a terminal and a server that stops answering: after the next failed observation the rows of that server keep their last values and are marked `stale` with their age. |
| OPR-009-2 | OPR-009 | The same server still does not answer after 3 observations: its rows show `unknown`. |
| OPR-009-3 | OPR-009 | `status --watch` with standard output redirected to a file: no server is contacted and the exit class is 2. |
| OPR-010-1 | OPR-010 | The current container of `web` was removed with `docker rm -f`: `state` is `no container`, a `container_missing` entry names the service and the expected container, and the exit class is 7. |
| OPR-010-2 | OPR-010 | A container was started by hand with the labels of the project and environment and the service label `scratch`, which has no record: an `unexpected_container` entry names that container. |
| OPR-010-3 | OPR-010 | A deployment that holds the lock has started a new container of `web` and not yet switched traffic: the new container has the role `successor` and is reported neither as drift nor as a leftover. |
| OPR-010-4 | OPR-010 | A new container of `web` left by a run that died: it is reported as a leftover and no drift entry names it. |
| OPR-010-5 | OPR-010 | A service with a `server_environment` value for `web-2` only, deployed to `web-1` and `web-2`: the two containers carry different `dev.starshift.config-hash` labels and no drift is reported. |
| OPR-011-1 | OPR-011 | The memory limit of a running current container was changed with `docker update`: a `runtime_setting_changed` entry names the setting, the recorded value and the observed value. |
| OPR-011-2 | OPR-011 | A running current container was connected by hand to an additional network: a `runtime_setting_changed` entry names that network. |
| OPR-012-1 | OPR-012 | A `container_not_running` entry, `status --output json`: the entry has `expected` `running`, `observed` `exited` and a non-empty `next`. |
| OPR-012-2 | OPR-012 | A reachable server whose records cannot be read: `drift.state` is `unknown` for the server and its services, and the exit class is 5. |
| OPR-013-1 | OPR-013 | A current container that has exited: `status` run twice reports the same drift entry both times, and the container is still exited afterwards. |
| OPR-013-2 | OPR-013 | An unexpected container: after `doctor --remote` the container still exists. |
| OPR-014-1 | OPR-014 | A server with the running current container of `web` and two exited task containers: `status --containers` lists one container, with the role `current`. |
| OPR-014-2 | OPR-014 | The same server: `status --containers --all` lists three containers, two of them with the role `task`. |
| OPR-014-3 | OPR-014 | A container `myapp-production-web-test` created by hand without labels: `status --containers --all` for project `myapp` and environment `production` shows it only in the section "Not managed by `starshift`". |
| OPR-014-4 | OPR-014 | `status --containers --all --release 20261229-093012-8b1f4e7a`: only containers that carry that release label are listed. |
| OPR-014-5 | OPR-014 | A stopped leftover of `web`: `status --containers` without `--all` lists it with the role `leftover`. |
| OPR-014-6 | OPR-014 | A container `myapp-production-web-test` created by hand without labels, `status --containers --all --output json`: the container is an entry of the member `unmanaged` and none of the member `containers`. |
| OPR-015-1 | OPR-015 | A server with the current release and two earlier releases kept for rollback, each with its own image: `status --images` lists three images, one `active` and two `retained`. |
| OPR-015-2 | OPR-015 | The image of a kept release was deleted from the server with a standard Docker command: it is listed with the state `missing`. |
| OPR-015-3 | OPR-015 | An image on the server that only containers of another project use: `status --images` does not list it. |
| OPR-016-1 | OPR-016 | `web` runs on `web-1` and `web-2`: `logs --services web` prints the last 100 lines of each of the two containers and ends with exit class 0. |
| OPR-016-2 | OPR-016 | The only container of `web` exited 5 minutes ago: `logs --services web` prints its last 100 lines. |
| OPR-016-3 | OPR-016 | `logs --release <id>` for a release of which no container exists on any selected server, for example because they were removed: the message says that the logs of removed containers are not available, and the exit class is 1. |
| OPR-016-4 | OPR-016 | Two selected servers of which one is unreachable: the lines of the reachable server are printed, the unreachable server is named on standard error, and the exit class is 1. |
| OPR-016-5 | OPR-016 | A service `legacy` that the configuration no longer declares and whose container exists on `web-1` under a record: `logs --services legacy` prints its lines, and a notice says that the service is not in the configuration. |
| OPR-016-6 | OPR-016 | `worker` was stopped with `service stop` an hour ago: `logs --services worker` prints the last 100 lines of its kept container. |
| OPR-016-7 | OPR-016 | Two kept log tails of `web` exist on `web-1`: `logs web --kept` prints a notice with `web-1`, the time and the file of the newer one, then its lines as they were stored, and ends with exit class 0. |
| OPR-016-8 | OPR-016 | `logs web --kept --follow`, and `logs --kept` without a service name: no server is contacted and the exit class is 2. |
| OPR-016-9 | OPR-016 | No selected server has a kept log tail of `worker`: `logs worker --kept` says so and ends with exit class 1. |
| OPR-016-10 | OPR-016 | `web-1` takes its SSH identity from `identity.secret`, and the service `web` uses the secret `db_password`: `logs --services web` resolves the identity secret, prints the lines of `web` and makes no request for `db_password`. |
| OPR-016-11 | OPR-016 | `web` runs on `web-1`, and an exited task container of a run based on `web` exists there: `logs --services web` prints the lines of the container of `web` and none of the task container. |
| OPR-017-1 | OPR-017 | A container wrote 500 lines in the last 10 minutes: `logs --since 10m` prints all 500. |
| OPR-017-2 | OPR-017 | The same container: `logs --since 10m --tail 20` prints the last 20 lines. |
| OPR-017-3 | OPR-017 | `logs --since 2026-12-29T10:00:00Z --until 2026-12-29T09:00:00Z`: no server is contacted and the exit class is 2. |
| OPR-017-4 | OPR-017 | `logs --tail 0 --follow`: no earlier line is printed, only lines written after the start. |
| OPR-018-1 | OPR-018 | Two servers that each run `web`: with `logs --services web` all lines of `web-1` precede all lines of `web-2`, and each line starts with its server, service and release. |
| OPR-018-2 | OPR-018 | `logs --no-timestamps`: each line still starts with server, service and release and holds no timestamp. |
| OPR-018-3 | OPR-018 | A container without output in the last minute: `logs --since 1m` names it in a notice on standard error and ends with exit class 0. |
| OPR-019-1 | OPR-019 | `logs --follow --services web` with `web` on two servers: the lines of both containers appear as they arrive, each with its server, service, release and timestamp. |
| OPR-019-2 | OPR-019 | A selection of 6 containers on one server: `logs --follow` follows nothing, the message names the limit of 4 containers per server, and the exit class is 2. |
| OPR-019-3 | OPR-019 | A followed container is replaced by a deployment: when the old container stops, a notice says so, and the new container is not followed. |
| OPR-019-4 | OPR-019 | `logs --follow --timeout 5m`: after 5 minutes the command ends with exit class 0. |
| OPR-020-1 | OPR-020 | One container whose log driver cannot be read and a second with the `local` driver: the lines of the second are printed, a notice names the first container and its driver, and the exit class is 0. |
| OPR-020-2 | OPR-020 | Any invocation of `logs`: afterwards the configuration of the Docker daemon and the log settings of every container are unchanged. |
| OPR-021-1 | OPR-021 | A log line with an escape sequence that clears the screen, printed to a terminal: the sequence is shown in escaped form and the screen is not cleared. |
| OPR-021-2 | OPR-021 | The same line written to a pipe: its bytes are passed on unchanged. |
| OPR-021-3 | OPR-021 | After `logs` has run, the local log directory of `starshift` contains none of the retrieved lines. |
| OPR-022-1 | OPR-022 | Two containers with 3 lines each: `logs --output json` writes 8 lines, each a valid JSON object: one `header`, six `line` and one `end`. |
| OPR-022-2 | OPR-022 | A container writes to its standard error: its lines have `"stream": "stderr"`. |
| OPR-023-1 | OPR-023 | A valid configuration and an operator machine with every prerequisite, without a network connection: `doctor` reports every local check with the result `pass` and ends with exit class 0. |
| OPR-023-2 | OPR-023 | An operator machine without the OpenSSH client: the finding `ssh.client_missing` has the result `fail`, states what was looked for and how to install it, and the exit class is 7. |
| OPR-023-3 | OPR-023 | `doctor --servers web-1` without `--remote`: the exit class is 2. |
| OPR-023-4 | OPR-023 | A configuration with a syntax error: `local.config_valid` fails with file, line and column, the checks that depend on the configuration are `skipped` and name it, the check of the OpenSSH client still runs, and the exit class is 7. |
| OPR-023-5 | OPR-023 | A container with the name that the new container of `web` needs exists on `web-1` without the labels of the project and environment: `deploy` ends in the preflight phase with exit class 4 and the finding `name.collision`, which names the container, and the container is unchanged. |
| OPR-023-6 | OPR-023 | A container named `starshift-ingress` without the label `dev.starshift.component` exists on a server that needs an ingress: the deployment reports `name.collision` of the severity `blocking` for it, and no finding with another identifier, and does not touch it. |
| OPR-023-7 | OPR-023 | `web-1` takes its SSH identity from `identity.secret`, and the service `web` uses the secret `db_password`: `doctor` without an option resolves no secret, and `doctor --remote` resolves the identity secret, runs the checks on `web-1` and makes no request for `db_password`. |
| OPR-023-8 | OPR-023 | A project folder without a configuration file: `local.config_found` has the result `fail`, the checks that need the configuration are `skipped` and name it, the check of the OpenSSH client still runs, and the command ends with exit class 7 and the error code `findings.blocking`, not with exit class 3. |
| OPR-023-9 | OPR-023 | A configuration that declares two environments, and `doctor` without `--environment` and without a default: the exit class is 2, and no check runs. |
| OPR-023-10 | OPR-023 | A valid configuration and an operator machine with every prerequisite: after `doctor`, no file below the project folder, the home directory and the directory of the local log files was created or changed. |
| OPR-023-11 | OPR-023 | The JSON form of a run in which one check passes without a fact and another is `skipped`: both findings have the severity `info` and the `remediation` `null`. |
| OPR-024-1 | OPR-024 | A configuration that deploys an image built elsewhere from a registry, on an operator machine without Docker: `local.docker_client` is reported with the severity `info` and the exit class is 0. |
| OPR-024-2 | OPR-024 | A configuration that builds an image, on an operator machine without Docker: `local.docker_client` has the result `fail` with the severity `blocking` and the exit class is 7. |
| OPR-024-3 | OPR-024 | A secret with a `command` source: `doctor` does not execute the command. |
| OPR-024-4 | OPR-024 | A hook entry whose `run` is `.starshift/hooks/notify.sh`, a file that does not exist: `local.hook_files` has the result `warn`, names the path and states that the entry fails when it is run; `config validate` reports nothing for it. |
| OPR-024-5 | OPR-024 | A configuration that builds an image from the checked-out commit, on an operator machine without Git: `local.git` has the result `fail` with the severity `blocking`, also where the version is always given explicitly. |
| OPR-024-6 | OPR-024 | The variable `STARSHIFT_OUPUT` is set: `local.environment_variables` has the result `pass` and the severity `info`, names the variable in `observed`, and the exit class is 0. |
| OPR-024-7 | OPR-024 | The host key of `web-1` is recorded in the known hosts file of the account and not in `.starshift/known_hosts`: `local.known_servers` has the result `warn`, names `web-1` and `starshift server trust`, and the exit class is 0. |
| OPR-024-8 | OPR-024 | A configuration that builds an image, on an operator machine with Git: `doctor` does not start Git. |
| OPR-024-9 | OPR-024 | An operator machine without the OpenSSH client: `ssh.client_missing` has the result `fail`, and `ssh.client_unsupported` is a finding of its own with the result `skipped`. |
| OPR-024-10 | OPR-024 | A configuration with a `post-deploy` entry that runs on the operator machine, on an operator machine without `/bin/sh`: `local.shell` has the result `fail` with the severity `blocking`, names the path and the entry count, and the exit class is 7. |
| OPR-024-11 | OPR-024 | A configuration without a hook entry and without a secret with a `command` source, on an operator machine without `/bin/sh`: `local.shell` has the result `pass` with the severity `info`, and the exit class is 0. |
| OPR-024-12 | OPR-024 | A configuration with two hook entries that run on the operator machine, one entry with `in: release` and one secret with a `command` source, on an operator machine with `/bin/sh`: `local.shell` has the result `pass` and counts 2 hook entries and 1 secret command, and the shell is not started. |
| OPR-025-1 | OPR-025 | A server on which another program listens on port 80: `doctor --remote` reports `ing.port_in_use` as failed for that server, with the port and the process where the server reveals it, and ends with exit class 7. |
| OPR-025-2 | OPR-025 | A server with `1 GiB` free on the file system of the Docker data: `server.disk_space` has the result `warn`, states the observed free space and, with no other finding, the exit class is 0. |
| OPR-025-3 | OPR-025 | Two servers of which `web-2` refuses the login: all checks of `web-1` are reported, `ssh.connection` fails for `web-2`, the other checks of `web-2` are `skipped`, and the exit class is 7. |
| OPR-025-4 | OPR-025 | A route for `example.com` whose only address record points to another machine: `tls.dns_mismatch` has the result `warn` and shows the resolved addresses and the addresses of the server. |
| OPR-025-5 | OPR-025 | A network with the name of the default network of the project and environment was created by hand without labels: `name.collision` has the result `fail` with the severity `blocking`, names the network, and the exit class is 7. |
| OPR-025-6 | OPR-025 | Any server: after `doctor --remote` no container, network, volume, file or lock on it has been created, changed or removed. |
| OPR-025-7 | OPR-025 | A server with a leftover of `web` left by a run that died: `server.interrupted_run` has the result `fail` with the severity `blocking`, its remediation names the interrupted command and `starshift recover`, and the exit class is 7. |
| OPR-026-1 | OPR-026 | A service with the environment variable `DATABASE_URL` and the secret `api_key`: the archive of `doctor --remote --snapshot diag.tar.gz` contains neither value, and its configuration shows `api_key` as a reference. |
| OPR-026-2 | OPR-026 | A container whose health check prints `canary-health-7f3a` on every run: the value appears nowhere in the archive, and the health status of the container is present as one word. |
| OPR-026-3 | OPR-026 | A service with the literal environment variable `API_TOKEN: canary-env-91c2`: the value appears neither in the rendered configuration nor in the inspection data of the archive, and the name `API_TOKEN` appears in both. |
| OPR-026-4 | OPR-026 | The local log file of an earlier deployment holds the hook output `canary-hook-55d0`, which no secret declaration covers: the value appears nowhere in the archive of `doctor --snapshot diag.tar.gz`. |
| OPR-026-5 | OPR-026 | An existing file `diag.tar.gz`: `doctor --snapshot diag.tar.gz` leaves it unchanged and ends with exit class 2. |
| OPR-026-6 | OPR-026 | `doctor --snapshot diag.tar.gz` without `--remote`: no server is contacted and the archive holds only data from the operator machine. |
| OPR-027-1 | OPR-027 | Another operation holds the lock: the error of `deploy` names the server, the identifier and start time of the holder, states that nothing was changed, names `starshift lock status` as a next action, and the exit class is 4. |
| OPR-027-2 | OPR-027 | A registry refuses the credentials during the pull in the preflight phase: the error of `deploy` names the server, the image reference, the phase `preflight` and the message of the Docker Engine, and states that no running service was touched. |
| OPR-027-3 | OPR-027 | The connection is lost during a traffic switch, so that the result is not known: the first next action of the error names `starshift status`, and no next action bypasses a check or the lock. |
| OPR-028-1 | OPR-028 | The new `web` container of a release ends with exit code 1 after printing "missing DATABASE_URL": the error of `deploy` shows the exit code 1, that line, the server and the service, states that the previous release still serves and names the file of the kept log tail on the server; the failed container no longer exists; the exit class is 1. |
| OPR-028-2 | OPR-028 | A new container runs and its readiness check fails until the timeout of `30s`: the error shows the last readiness check results, the timeout and the last 200 lines of the output of the container. |
| OPR-028-3 | OPR-028 | The output of a failed container contains the value of a secret that the deployment resolved: the printed error shows the redaction marker in its place. |
| OPR-028-4 | OPR-028 | A container was ended for exceeding its memory limit: the error says so and names the configured memory limit. |
| OPR-028-5 | OPR-028 | `run --raw` of a task that prints `canary-raw-31b7` to its standard output and ends with exit status 3: the error reports the state of the container, and the value appears neither in the error nor in the local log file. |
| OPR-028-6 | OPR-028 | A server holds 20 kept log tails of the project and environment and a deployment fails there once more and later succeeds: after the finalise phase of the successful deployment 20 kept log tails exist, and the oldest is gone. |
| OPR-028-7 | OPR-028 | The output of a failed container holds the value of a resolved secret: the error shows the redaction marker, the file of the kept log tail on the server holds the line as the container wrote it, and `logs web --kept` prints it as stored. |
| OPR-028-8 | OPR-028 | A leftover that cannot be removed got a kept log tail from each of 25 failed deployments, after two other containers had failed: after the finalise phase of the next successful deployment the newest tail of the leftover and the tails of the two other containers exist, and the 24 older tails of the leftover are gone. |
| OPR-029-1 | OPR-029 | In the preflight phase `web-2` has an unsupported Docker Engine version and `web-3` is unreachable: `deploy` reports two errors, one for each server, changes nothing on any server and ends with exit class 4. |
| OPR-029-2 | OPR-029 | `prune` fails on one of three servers: the summary shows the outcome of each of the three servers and one error for the failed server. |
| OPR-030-1 | OPR-030 | A project with the application services `web` and `worker` and no stateful service on `web-1`: after `remove --yes` the routes, containers, networks, images and state of the project and environment are gone from `web-1`, and the exit class is 0. |
| OPR-030-2 | OPR-030 | The same project: after `remove --services worker --yes` the containers of `worker` are gone, `web` still serves, and the networks, images and release records are unchanged. |
| OPR-030-3 | OPR-030 | A server on which the project was never deployed: `remove --yes` states that there is nothing to remove and ends with exit class 0. |
| OPR-030-4 | OPR-030 | A second project on the same server: after `remove --yes` for the first project every container, network, volume, route and record of the second is unchanged. |
| OPR-030-5 | OPR-030 | A stateful service `db` that was deleted from the configuration and whose container runs on `web-1` under its record: the plan of `remove --stateful db --dry-run` lists the container of `db` under "Removed", marked as not in the configuration, and its volumes under "Kept", and the exit class is 0. |
| OPR-030-6 | OPR-030 | `remove --services nosuch --yes` for a name that neither the configuration nor a targeted server knows: nothing is removed and the exit class is 2. |
| OPR-030-7 | OPR-030 | The `pre-switch` entry `migrate` has an unknown outcome on `web-1`: `remove --yes` changes nothing on any server, names the entry and `starshift recover --hooks completed` and `starshift recover --hooks rerun`, and ends with exit class 4. |
| OPR-030-8 | OPR-030 | A project with `web` and the stateful service `db`: after `remove --services all --yes` the containers of `web` are gone and `db` still runs with its record. |
| OPR-030-9 | OPR-030 | A `finally` entry `notify` is configured: `remove --yes --skip-hook notify` removes what is in scope, does not run `notify` and reports it as `skipped`. |
| OPR-030-10 | OPR-030 | A project with the routed application service `web` and the stateful service `db` with a route for `db.example.com` on `web-1`: after `remove --yes` the routes and containers of `web` are gone, and `db.example.com` is still served by the container of `db`. |
| OPR-031-1 | OPR-031 | A container `myapp-production-web-debug` created by hand without labels: after `remove --yes` for `myapp` and `production` it still exists, and the output lists it as not managed by `starshift`. |
| OPR-031-2 | OPR-031 | An image that the project uses and that a running container of another project uses too: after `remove --yes` the image still exists, and the plan lists it as kept because it is in use. |
| OPR-031-3 | OPR-031 | A network of the project and environment to which a container of another project was attached by hand: `remove --yes` keeps the network, and the plan names the attached container. |
| OPR-032-1 | OPR-032 | A project with a routed service for `example.com` and a declared volume `uploads`: the plan of `remove --dry-run` lists the route and the containers under "Removed", the volume `myapp-production-uploads` under "Kept" with the reason "volume" and `example.com` under "Effect"; nothing has changed and the exit class is 0. |
| OPR-032-2 | OPR-032 | Between the confirmation and the lock a deployment by another user completes and adds containers: `remove` computes the plan again under the lock, removes nothing, lists the additional objects and ends with exit class 4. |
| OPR-032-3 | OPR-032 | `remove --output json --dry-run`: standard output holds one JSON document whose member `plan` lists the objects per server. |
| OPR-032-4 | OPR-032 | Between the confirmation and the lock a deployment dies and leaves a leftover of `web` that the confirmed plan did not contain: `remove` removes nothing, the leftover still exists, the difference is reported and the exit class is 4. |
| OPR-033-1 | OPR-033 | A CI job without a terminal: `remove` without `--yes` prints the plan, removes nothing, names `--yes` in its error and ends with exit class 4. |
| OPR-033-2 | OPR-033 | On a terminal `remove` asks and the answer is `n`: nothing is removed and the exit class is 4. |
| OPR-033-3 | OPR-033 | On a terminal `remove --yes`: the plan is printed and the removal proceeds without a question. |
| OPR-034-1 | OPR-034 | A project with the application service `web` and the stateful service `db` with the volume `pgdata`: after `remove --yes` `web` is removed, `db` still runs, its record, the release records, the default network and the volume `myapp-production-pgdata` exist, and the summary says that the project and environment are still present. |
| OPR-034-2 | OPR-034 | The same project: after `remove --stateful db --yes` `web` and `db` are removed, the volume `myapp-production-pgdata` still exists, and the summary names `starshift volume remove`. |
| OPR-034-3 | OPR-034 | A service with an asset volume: after `remove --yes` the asset volume still exists and is listed under "Kept". |
| OPR-034-4 | OPR-034 | A service whose container has an anonymous volume, the managed volume `uploads` and the external volume `shared-media`: after `remove --yes` the anonymous volume is gone with the container, and `myapp-production-uploads` and `shared-media` exist with their data. |
| OPR-034-5 | OPR-034 | Two projects with routes on one server: during and after `remove --yes` for the first, the routes of the second answer requests, and the ingress container has not been restarted. |
| OPR-034-6 | OPR-034 | The only project on a server, without stateful services: after `remove --yes` the ingress container, the edge network and the volumes of the ingress still exist, and the summary names `starshift ingress remove` for the ingress and `starshift volume remove --ingress` for its volumes. |
| OPR-034-7 | OPR-034 | A project with the application service `web` and the stateful service `db` with a route for `db.example.com`: the plan of `remove --dry-run` lists the route of `db` under "Kept" with the reason "stateful service not named", and "Effect" does not list `db.example.com`. |
| OPR-034-8 | OPR-034 | Two projects with routes on one server whose ingress is in the state `activation interrupted`: `remove --yes` for the first replaces the ingress container before it withdraws a route, and the routes of the second answer again after the interruption of the replacement. |
| OPR-035-1 | OPR-035 | Three targeted servers of which `web-3` is unreachable: `remove --yes` removes nothing on any server and ends with exit class 4. |
| OPR-035-2 | OPR-035 | The same servers: `remove --servers web-1,web-2 --yes` removes the project and environment from `web-1` and `web-2`. |
| OPR-035-3 | OPR-035 | A removal on two servers in which removing a network fails on `web-1` after its containers were removed: `web-2` is untouched, the summary shows `web-1` as removed in part with the remaining objects, and the exit class is 5. |
| OPR-035-4 | OPR-035 | That partial state, after the cause is fixed: `remove --yes` removes the remaining objects and ends with exit class 0. |
| OPR-035-5 | OPR-035 | While a removal in the project scope deletes the state of the project and environment on `web-1`, `deploy` for the same project and environment reaches the lock phase there: `deploy` ends with exit class 4 and names the removal as the holder, and at no moment do both hold the lock. |
| OPR-035-6 | OPR-035 | A removal was interrupted after it stopped a container whose configured restart policy is `always` and before it removed it: after a restart of the server that container does not run. |
| OPR-036-1 | OPR-036 | A server with records of 8 earlier succeeded releases and `deploy.keep_releases` at 5: `prune --yes` deletes the records and the unused images of the 3 oldest, and those of the 5 newest remain. |
| OPR-036-2 | OPR-036 | Nothing can be deleted: `prune --yes` says so and ends with exit class 0. |
| OPR-036-3 | OPR-036 | A CI job without a terminal: `prune` without `--yes` prints the list, deletes nothing and ends with exit class 4. |
| OPR-036-4 | OPR-036 | A run died and left a running new container of `web`, whose former container is still current: `prune --yes` lists the leftover, removes it after its stop timeout at the latest, leaves the current container and the routes unchanged and ends with exit class 0. |
| OPR-036-5 | OPR-036 | A run died after the point of no return of the stop-first service `worker`, whose old container still runs: `prune --yes` removes no container of `worker`, creates none, names the interrupted command, `starshift rollback` and `starshift recover`, and still deletes what else is listed. |
| OPR-036-6 | OPR-036 | A release record beyond retention names an image that a container of another project uses: `prune --yes` deletes the record and keeps the image; after that container is gone, a second `prune --yes` does not list the image. |
| OPR-036-7 | OPR-036 | A server without the containerd image store and 3 release records beyond retention: `prune --yes` deletes the records, deletes no image and says so. |
| OPR-036-8 | OPR-036 | A release record that cannot be read: `prune` lists it as unreadable and deletes the file only after the confirmation. |
| OPR-036-9 | OPR-036 | A `finally` entry `notify` is configured: `prune --yes` runs it after the deletions, and `prune --dry-run` does not run it. |
| OPR-037-1 | OPR-037 | The current release and 5 earlier succeeded releases: after `prune --yes` the images and records of all 6 exist, and `rollback` to each of the 5 earlier releases remains possible. |
| OPR-037-2 | OPR-037 | The kept container of a stateful service stopped on purpose: after `prune --yes` it still exists. |
| OPR-037-3 | OPR-037 | An old image of the project that a container of another project uses: after `prune --yes` the image still exists. |
| OPR-037-4 | OPR-037 | An unused volume of the project and environment: after `prune --yes` it still exists. |
| OPR-037-5 | OPR-037 | A server from which the ingress container was removed with `ingress remove`: after `prune --yes` both volumes of the ingress still exist, and `volume remove --ingress` then deletes them. |
| OPR-038-1 | OPR-038 | Two prunable images of `400 MiB` and `600 MiB` that share layers of `300 MiB` with a kept image: `prune --dry-run` lists both and states a reclaimable space of up to `1000 MiB`, marked as an upper bound. |
| OPR-038-2 | OPR-038 | After `prune --dry-run` every container, image and record on the server is unchanged, and the exit class is 0. |
| OPR-038-3 | OPR-038 | `prune --output json --dry-run`: each server entry has `candidates` and `reclaimable_bytes_upper_bound`. |
| OPR-039-1 | OPR-039 | A server with stopped containers and unused images of a second project and of programs unrelated to `starshift`: after `prune --yes` for the first project every one of them still exists. |
| OPR-039-2 | OPR-039 | A server with unused anonymous volumes that belong to no container the command deletes: after `prune --yes` or `remove --yes` those volumes still exist. |
| OPR-039-3 | OPR-039 | The help of every command: it holds no command that removes a single image or directory and none for the build cache, and the only form that removes a single container is `starshift run --remove <id>`. |
