# 10. Tasks and commands: test cases

Test cases for the requirements of [../spec/10-tasks-and-commands.md](../spec/10-tasks-and-commands.md).

| Case | Requirement | Case in one sentence |
|---|---|---|
| TSK-001-1 | TSK-001 | Tasks `migrate` and `console` based on `web` and `db-dump` based on `db`, with `timeout: 20m`, `timeout: 0s` and a `volumes` list: `config validate` ends with exit class 0. |
| TSK-001-2 | TSK-001 | A task with `service: wbe`, which is not defined: `config validate` ends with exit class 3 and names the task and the unknown service. |
| TSK-001-3 | TSK-001 | A task with the key `routes`, `schedule` or `cron`: `config validate` ends with exit class 3 and names the key. |
| TSK-001-4 | TSK-001 | A task without `command`: `config validate` ends with exit class 3. |
| TSK-001-5 | TSK-001 | A task named `web` in a project with a service `web`: `config validate` ends with exit class 3 and names the task. |
| TSK-002-1 | TSK-002 | Service `web` with `RAILS_ENV=production` and a task `migrate` based on it: the process of the task sees `RAILS_ENV=production`. |
| TSK-002-2 | TSK-002 | A task with `environment: { RAILS_ENV: maintenance }`: its process sees `RAILS_ENV=maintenance`, and the service `web` is unchanged. |
| TSK-002-3 | TSK-002 | A base service with a `publish` list and a route: the task container publishes no port, has no route and is not attached to the ingress network. |
| TSK-002-4 | TSK-002 | A task container that exits with a non-zero status: Docker does not start it again. |
| TSK-003-1 | TSK-003 | A base service that declares the exception for privileged mode: the task container is not privileged. |
| TSK-003-2 | TSK-003 | Stateful service `db` running with `pgdata` mounted writable, task `db-dump` with `volumes: ["/srv/backups:/backups"]`: the task container does not mount `pgdata`, and the run is not refused by the check of exclusive use. |
| TSK-003-3 | TSK-003 | `run web --no-secrets -- env` for a service with two secret files: the container holds no file under `/run/secrets` and no variable filled from a secret. |
| TSK-003-4 | TSK-003 | Secrets `a` and `b`, of which the base service uses only `a`: `b` is not resolved and is not present in the task container. |
| TSK-003-5 | TSK-003 | `run db-dump`, whose base service `db` has no mount of `/srv/backups`: the summary printed before creation lists the bind mount `/srv/backups` with its access, marked as granted by the task, and the container runs with the user and the capabilities of `db`. |
| TSK-004-1 | TSK-004 | `run migrate` for project `shop`, environment `production`, base service `web`: the container name is `shop-production-web-task-` followed by 12 hexadecimal characters, `dev.starshift.task` is `migrate` and `dev.starshift.run` equals those 12 characters. |
| TSK-004-2 | TSK-004 | The `starshift` process is killed and the SSH connection closed while a task runs: the container keeps running to completion. |
| TSK-004-3 | TSK-004 | A kept task container inspected an hour after it exited: its exit status is readable. |
| TSK-004-4 | TSK-004 | A run of a task whose base service sets `hostname: web`: the host name inside the task container is not `web`, and no container of the service loses that name. |
| TSK-005-1 | TSK-005 | Task `migrate` with `command: ["bin/rails", "db:migrate"]` and `run migrate -- VERSION=20260101`: the container runs `bin/rails db:migrate VERSION=20260101`. |
| TSK-005-2 | TSK-005 | `run web -- sh -c 'echo $HOME; ls /tmp'`: the container receives the three arguments `sh`, `-c` and `echo $HOME; ls /tmp` unchanged, and `$HOME` is expanded inside the container. |
| TSK-005-3 | TSK-005 | Tasks `migrate` and `console`, `run migrat`: exit class 2, and the message lists `migrate` and `console`. |
| TSK-005-4 | TSK-005 | Service `web`, no task of that name, `run web` without `--` and a command: exit class 2. |
| TSK-006-1 | TSK-006 | A base service on `app1`, `app2` and `app3`, `run migrate`: one container is created, on `app1`, and none on `app2` or `app3`. |
| TSK-006-2 | TSK-006 | The same service, `run migrate --servers app2`: the only container is on `app2`. |
| TSK-006-3 | TSK-006 | `app1` cannot be reached, `run migrate`: no container is created on any server, and the command ends with exit class 4. |
| TSK-006-4 | TSK-006 | The same service and a server `db1` on which it does not run: `run migrate --servers app2,db1` ends with exit class 2 and `usage.unknown_target`, names `db1` and the servers `app1`, `app2` and `app3`, and creates no container, also not on `app2`. |
| TSK-007-1 | TSK-007 | A base service on `app1` and `app2`, `run web --servers all -- bin/clear-cache`: one container runs on each server, the output lines carry the prefixes `app1` and `app2`, and the result shows two outcomes. |
| TSK-007-2 | TSK-007 | The same run with exit status 0 on `app1` and 3 on `app2`: the result names both statuses, and the exit class is 1. |
| TSK-007-3 | TSK-007 | `run web --servers all --raw -- cat /etc/hostname`: exit class 2. |
| TSK-007-4 | TSK-007 | A base service on `app1` and `app2`, `app2` cannot be reached, and `run web --servers all -- bin/clear-cache`: no container is created on `app1` either, and the command ends with exit class 4. |
| TSK-008-1 | TSK-008 | The current container of `web` on the server belongs to release R7 and has the digest D7: `run migrate` creates a container with the image D7. |
| TSK-008-2 | TSK-008 | Kept releases R5, R6 and R7, `run web --release R5 -- bin/report`: the container image is the digest of `web` in R5. |
| TSK-008-3 | TSK-008 | `--release R1`, which is no longer kept on the server: exit class 4, and the message lists the kept releases. |
| TSK-008-4 | TSK-008 | A server to which the project was never deployed, `run migrate`: exit class 4. |
| TSK-008-5 | TSK-008 | The state of `web` on the server is `record missing`, and an older release R6 is kept: `run migrate` creates no container, does not use the image of R6, names the file and ends with exit class 4. |
| TSK-008-6 | TSK-008 | A deployment of release Q made `web` current and then failed on `worker`, so that the newest `succeeded` record is P: `run migrate`, based on `web`, uses the digest of `web` in Q. |
| TSK-008-7 | TSK-008 | `run db --release R5 -- true` for the stateful service `db`: exit class 2. |
| TSK-008-8 | TSK-008 | A task whose image is not on the server, and a registry that refuses the pull: `run` ends with exit class 4, no container of the run exists afterwards, and the message names the image and the server. |
| TSK-009-1 | TSK-009 | A deployment of the same project and environment is in progress, `run migrate`: exit class 4, and no container is created. |
| TSK-009-2 | TSK-009 | A task that runs for an hour, `deploy` started ten minutes after it: the deployment is not refused because of the task. |
| TSK-009-3 | TSK-009 | The source of a secret of the task fails, `run migrate`: no container is created. |
| TSK-009-4 | TSK-009 | `run web -- no-such-binary`: the container is removed, the message contains the error that Docker reported, and the exit class is 1. |
| TSK-009-5 | TSK-009 | A secret file with the target `/etc/app/token` and an image in which `/etc/app` is a symbolic link to the mounted directory `/data`: nothing is written below `/data`, the container is removed, the message names `/etc/app` and its link target, and the exit class is 1. |
| TSK-009-6 | TSK-009 | A task with a time limit of `5m`, started before a deployment that holds the lock for `20m`: at the limit the task container is stopped and removed although the lock is held, and no other container is changed. |
| TSK-009-7 | TSK-009 | A `pre-deploy` entry that calls `starshift run migrate` during `deploy`, which holds the lock: the inner command ends with exit class 4, creates no container, and its message names an entry with `in: release`. |
| TSK-009-9 | TSK-009 | A `post-deploy` entry that calls `starshift run web -- sh -c 'exit 3'` after a deployment released the lock: the task container is created and the inner command ends with exit status 3. |
| TSK-009-8 | TSK-009 | A freeze is set while a detached task runs: `run migrate` ends with exit class 4, and `run --cancel <id>` stops and removes the running task. |
| TSK-009-10 | TSK-009 | The lock of the server is lost after the start of the task container was answered and before `run` released the lock: `run` ends with exit class 5 and the outcome `unknown`, prints the run identifier with `run --status`, `run --wait` and `run --cancel`, and the container still runs after its time limit has passed. |
| TSK-010-1 | TSK-010 | A task that prints `one` to standard output and `two` to standard error, with standard output of `run` redirected to a file: the file holds exactly the line `one`. |
| TSK-010-2 | TSK-010 | A task that prints the value of a secret it received: the value is replaced in the output as redaction defines. |
| TSK-010-3 | TSK-010 | A task that the kernel kills for exceeding its memory limit: the final line contains `killed: out of memory`. |
| TSK-010-4 | TSK-010 | `run web --timeout 5s -- sleep 60` with JSON output: the entry of the server in `runs` has `outcome` `timed_out` and `exit_status` `null`. |
| TSK-010-5 | TSK-010 | `run web -- no-such-binary` with JSON output: the entry in `runs` has `outcome` `failed_to_start`. |
| TSK-010-6 | TSK-010 | `run web` for a service with `logging.driver: engine-default` and an engine with the default driver `none`: exit class 4 with `task.output_unreadable`, no container is created, and the message names the server, `logging.driver` and the default driver of the engine. |
| TSK-010-7 | TSK-010 | The same on `app1` and `app2`, of which only the engine of `app2` has the driver `none`: no container is created on either, and the message names `app2` alone. |
| TSK-010-8 | TSK-010 | `app1` with a driver that can be read and `app2` with the default driver `gelf` and `cache-disabled=true`: exit class 4, the task ran on neither server, the message names `app2`, and both containers were removed without a start. Without `cache-disabled` the task runs on both and its output is shown. |
| TSK-010-9 | TSK-010 | An engine with the default driver `none` and a service with the driver `local`, `json-file` or `journald`: the task runs. |
| TSK-011-1 | TSK-011 | `run web --timeout 5s -- sleep 60`: after 5 seconds the container receives its stop signal, the final line says `timed out`, the container no longer exists, the message names the file that holds the last 200 lines of its log, and the exit class is 1. |
| TSK-011-2 | TSK-011 | Task `console` with `timeout: 0s` that runs for two hours: `starshift` does not stop it. |
| TSK-011-3 | TSK-011 | `run -it web -- sh` without `--timeout`, a session of 30 minutes: `starshift` does not stop it. |
| TSK-011-4 | TSK-011 | `run web --timeout 5s -- sleep 60` while a deployment of the same project and environment holds the lock on the server: the run ends as `timed out`, the message names the file of the kept log tail, and the file holds the last lines of the log. |
| TSK-012-1 | TSK-012 | `run web -- sh -c 'exit 3'`: the exit status is 3, and the final line says `exited with status 3`. |
| TSK-012-2 | TSK-012 | `run migrate` with a migration that succeeds: the exit status is 0. |
| TSK-012-3 | TSK-012 | `run web -- sh -c 'exit 5'` with JSON output: `outcome` is `exited` and `exit_status` is 5. |
| TSK-012-4 | TSK-012 | A run whose connection is lost and not restored, with JSON output: exit class 5, `outcome` is `unknown`, and `exit_status` is `null`. |
| TSK-012-5 | TSK-012 | `run web -- sh -c 'echo lost'` with a standard output on a full disk: the task runs to its end, and the exit class is 1. A warning and the error `exec.output_incomplete` state the reason, and the error says that the command completed with status 0. With JSON output the entry of `runs` has the outcome `exited` and `exit_status` 0. |
| TSK-012-6 | TSK-012 | The same for a command that exits with status 3: the exit status is 3, the warning is shown, and no error is reported. |
| TSK-012-7 | TSK-012 | The connection is lost before the `end` entry of a command that exited with status 0 is appended: exit class 1 with `audit.command_end_failed`, whose next action does not ask to run the command again. |
| TSK-012-8 | TSK-012 | A run on `app1` and `app2` whose commands exit with status 0, and the followed log of `app1` ends early: exit class 1, the error names `app1`, and the outcome of `app2` is `succeeded`. |
| TSK-013-1 | TSK-013 | `run web -- sleep 600` receives SIGINT: the container is stopped and removed, the final line says `cancelled`, and the exit status is 130. |
| TSK-013-2 | TSK-013 | The same run with a lost connection receives SIGINT: the final line says `outcome unknown` and names `run --status <id>`. |
| TSK-014-1 | TSK-014 | `run -it console` on a terminal: the operator can type into the console of the application, and the local terminal is in its normal state after the console exits. |
| TSK-014-2 | TSK-014 | `run -t web -- sh` with standard input redirected from a file: exit class 2. |
| TSK-014-3 | TSK-014 | `echo 'select 1' \| starshift run -i db --no-volumes -- psql -h db -U postgres`: the query is read from standard input, and the result is printed. |
| TSK-014-4 | TSK-014 | `run -it web -- sh`, in which the operator prints a marker string and ends the shell with `exit 3`: the exit status is 3, and no log file, diagnostic or result of `starshift` holds the marker. |
| TSK-015-1 | TSK-015 | `run -d web -- bin/reindex`: standard output holds one line of 12 hexadecimal characters, the exit class is 0, and the container is running on the server. |
| TSK-015-2 | TSK-015 | `run --wait <id>` for that run, whose task exits with status 2: the command ends with exit status 2. |
| TSK-016-1 | TSK-016 | `run --status <id>` for a detached run that is still running: the state is `running`, and the exit class is 0. |
| TSK-016-2 | TSK-016 | `run --status <id>` for a run whose container exited with status 1 while no `starshift` process waited: the state is `exited`, the exit status 1 is shown, and the exit class is 0. |
| TSK-016-3 | TSK-016 | `run --cancel <id>` for a running detached task: the container is stopped and removed, the exit class is 0, and `run --status <id>` afterwards shows `not found`. |
| TSK-016-4 | TSK-016 | `run --status <id>` for a run on a server that cannot be reached: the state is `unknown`, and the exit class is 5. |
| TSK-016-5 | TSK-016 | `run --remove <id>` for a running task: the container is not removed, and the exit class is 4. |
| TSK-016-6 | TSK-016 | `run --list --output json` with a running run of the task `migrate` and an exited ad hoc run with status 1: `runs` has two entries; the first has `state` `running`, `outcome` `null`, `exit_status` `null` and `finished` `null`, the second `task` `null`, `state` `exited`, `outcome` `exited` and `exit_status` 1. |
| TSK-016-7 | TSK-016 | `run --status <id> --output json` for an identifier that no container on `app1` carries: the entry of `app1` has `state` `not found`, and `outcome`, `exit_status`, `started`, `finished`, `service`, `release` and `image` are `null`; the exit class is 5. |
| TSK-016-8 | TSK-016 | `run --status <id> --output json` for a run whose container was created and never started: the entry has `state` `created`, and `outcome`, `exit_status`, `started` and `finished` are `null`; the exit class is 0, and the container is still not started afterwards. |
| TSK-016-9 | TSK-016 | `run --cancel <id>` for that container: it is removed without having been started, the report names the state `created` and does not say that the command never ran, the exit class is 0, and `run --status <id>` afterwards shows `not found`. |
| TSK-016-10 | TSK-016 | `run --wait <id>` for a container in the state `created`: the container is not started, the exit class is 4, and the message names `--cancel` and `--remove`. |
| TSK-016-11 | TSK-016 | `run --remove <id>` and `run --logs <id> --follow` for a container in the state `created`: the first removes it without starting it, the second prints nothing and ends; each ends with exit class 0. |
| TSK-017-1 | TSK-017 | `run migrate` that exits with 0: afterwards no container of that run exists on the server. |
| TSK-017-2 | TSK-017 | `run migrate` that exits with 1: the container exists, and `run --logs <id>` prints its output. |
| TSK-017-3 | TSK-017 | 25 finished task containers on a server, then a further `run` there: the 5 oldest are removed and 20 remain. |
| TSK-017-4 | TSK-017 | A task container that mounted the managed volume `uploads` is removed: the volume and its data are unchanged. |
| TSK-017-5 | TSK-017 | A server that keeps 20 exited task containers, of which the one that was started first ran for an hour and finished last: the next `run` removes the container that finished first, and the one that was started first is kept. |
| TSK-017-6 | TSK-017 | `run web -- sh -c 'echo lost'` with a standard output on a full disk: the container of the run exists afterwards, and the error `exec.output_incomplete` names it with the command `docker container logs <name>`. |
| TSK-017-7 | TSK-017 | A `run` that was killed between the creation of its container and the start, then a further `run` on the server: the container in the state `created` is removed without a start, and the command of the first run never ran. |
| TSK-018-1 | TSK-018 | `run migrate` and a network failure longer than the reconnection limit: exit class 5, the final line says `outcome unknown`, the run identifier is printed, and the task container still runs on the server. |
| TSK-018-2 | TSK-018 | That task then exits with 0, and `run --status <id>` runs after the network is back: the state is `exited` with status 0. |
| TSK-018-3 | TSK-018 | A connection that is restored within the limit, after which the task exits with 0: `run` ends with exit status 0, and the task ran once. |
| TSK-018-4 | TSK-018 | The `starshift` process is killed after the task container was created and before it was started: `run --list` shows the run with the state `created`, and no later command of `starshift` starts that container. |
| TSK-018-5 | TSK-018 | The connection is lost after the start request was sent, and after it is restored the container is in the state `created`: `run` ends with exit class 5 and `outcome unknown`, and the container exists and was not started by `starshift`. |
| TSK-018-6 | TSK-018 | `run migrate` whose `starshift` process is killed after the task exited with 0, then `run migrate` again: a second container with another run identifier is created and the task runs a second time, and `run --status <first id>` shows the first run as `exited` with status 0. |
| TSK-019-1 | TSK-019 | A run of `migrate` lost its connection and its container still runs, `run migrate` is started again: exit class 4, the message names the earlier run identifier, and no container is created. |
| TSK-019-2 | TSK-019 | The same situation with `run migrate --allow-concurrent`: a second container is created. |
| TSK-019-3 | TSK-019 | A task that fails with a transient error: exactly one container of that run was created. |
| TSK-020-1 | TSK-020 | A `pre-switch` entry with `in: release` and `service: web`, in a deployment of a release whose digest for `web` is D8: the entry runs in a container named as a task container, with the image D8 and the label `dev.starshift.task=-`, and the container exists after the entry ended with status 0. |
| TSK-020-2 | TSK-020 | An entry with `in: release` whose base service has a writable volume that only one container may use, while the current container of that service runs: `deploy` ends in the preflight phase with exit class 4 and names the entry, the volume and the running container. |
| TSK-021-1 | TSK-021 | `exec web -- cat /etc/os-release` for a running service `web`: the content of the file in the container is printed, and the exit status is 0. |
| TSK-021-2 | TSK-021 | `exec web -- sh -c 'exit 7'`: the exit status is 7. |
| TSK-021-3 | TSK-021 | `exec web -- true` for a service `web` that is stopped on purpose: exit class 4, and no container is created or started. |
| TSK-021-4 | TSK-021 | Services `web` and `db`, `exec wbe -- true`: exit class 2, and the message lists `web` and `db`. |
| TSK-021-5 | TSK-021 | `exec web --release R6 -- true`: exit class 2, because `exec` has no option `--release`. |
| TSK-021-6 | TSK-021 | `exec web -- bin/long-report` with JSON output and a connection that is lost and not restored: `outcome` is `unknown`, and `exit_status` is present with the value `null`. |
| TSK-021-7 | TSK-021 | `exec web -- sh -c 'echo lost; echo went-on >&2'` with a standard output on a full disk: the command runs to its end, and the exit class is 1. A warning and the error `exec.output_incomplete` state the reason, and the error says that the command completed with status 0. |
| TSK-021-8 | TSK-021 | The same for a command that exits with status 7: the exit status is 7, the warning is shown, and no error is reported. |
| TSK-021-9 | TSK-021 | The stream of the output ends early, and the command exits with status 0: exit class 1 with `exec.output_incomplete`; with JSON output, `exit_class` is 1 and the member `exec` has the outcome `exited` with `exit_status` 0. |
| TSK-021-10 | TSK-021 | The standard error cannot be written, and the outcome of the command is not known: exit class 5 with the error of the outcome, and the warning is shown. |
| TSK-021-11 | TSK-021 | The input is cut off, a part of the output is missing and the `end` entry cannot be appended, for a command that exits with status 0: exit class 1 with three errors. |
| TSK-022-1 | TSK-022 | A service on `app1` and `app2`, `exec web -- hostname`: exit class 2, and the message lists `app1` and `app2`. |
| TSK-022-2 | TSK-022 | The same service, `exec web --servers app2 -- hostname`: the command runs in the container on `app2` only. |
| TSK-022-3 | TSK-022 | Stateful service `db` on one server, `exec db -- pg_isready`: it runs in the container `<project>-<environment>-db`. |
| TSK-022-4 | TSK-022 | The current release R7 changed only `worker`, so that `web` runs in the container that R6 created: `exec web -- true` runs in that container and ends with exit status 0. |
| TSK-023-1 | TSK-023 | `exec -it web -- sh` on a terminal, ended by typing `exit`: the exit status is 0, the local terminal is restored, and the `web` container still runs with the same start time. |
| TSK-023-2 | TSK-023 | `exec -i db -- psql -U postgres shop < query.sql`: the queries are read from the file, and the results are printed. |
| TSK-023-3 | TSK-023 | `exec -i db -- cat` with a standard input whose read fails after its first line: the command receives that line and exits with status 0. Exit class 1, and a warning and an error say that it received only a part of the input. With JSON output, `outcome` is `failed`, `exit_class` is 1, and the member `exec` has the outcome `exited` with `exit_status` 0. |
| TSK-023-4 | TSK-023 | The same input for a command that exits with status 7: the exit status is 7, the warning is shown, and no error is reported. |
| TSK-023-5 | TSK-023 | The same input for a command whose outcome is not known, because the connection was lost: exit class 5 with the error of the outcome, and the warning is shown. |
| TSK-024-1 | TSK-024 | A container that runs as user `app`, `exec web -- id -un`: the output is `app`. |
| TSK-024-2 | TSK-024 | The same container, `exec web --user root -- id -un`: the output is `root`. |
| TSK-024-3 | TSK-024 | A command started with `exec`, then `logs --services web`: the output of that command is not in it. |
| TSK-025-1 | TSK-025 | A deployment is in progress, `exec web -- true` against the container that still serves: exit status 0. |
| TSK-025-2 | TSK-025 | A long command started with `exec web`, then a deployment that replaces the `web` container: the deployment is not delayed beyond the drain and stop timeouts, and the command ends when its container stops. |
| TSK-025-3 | TSK-025 | A freeze is set for the project and environment, `exec web -- true`: exit status 0. |
| TSK-026-1 | TSK-026 | `exec web -- bin/long-report` and a connection that is lost and not restored: exit class 5, and the message says that the command may still be running. |
| TSK-027-1 | TSK-027 | A file of 1 MiB of random bytes in the container, `exec web --raw -- cat /data/blob > blob`: the local file `blob` has the same SHA-256 digest as the file in the container. |
| TSK-027-2 | TSK-027 | `exec db --raw -- pg_dump -U postgres shop > shop.sql`: `shop.sql` holds only the output of `pg_dump`, and the messages of `starshift` appeared on standard error. |
| TSK-027-3 | TSK-027 | A command that prints the value of a secret, run with `--raw`: the value appears unchanged on standard output, and the notice about missing redaction was printed on standard error. |
| TSK-027-4 | TSK-027 | `exec web --raw -t -- sh`: exit class 2. |
| TSK-027-5 | TSK-027 | `exec db --raw -- sh -c 'echo marker; exit 1'`: the exit status is 1, and no log file, audit entry, diagnostic or result of `starshift` holds `marker`. |
| TSK-027-6 | TSK-027 | `run web --raw --timeout 5s -- sh -c 'echo marker; sleep 60'`: the container is removed at the limit, and no log tail of it is kept on the server. |
| TSK-028-1 | TSK-028 | `exec web --env DEBUG=1 -- printenv DEBUG` prints `1`; a second `exec web -- printenv DEBUG` prints nothing and ends with exit status 1. |
| TSK-028-2 | TSK-028 | Declared secret `admin_token`, `run web --env-from-secret TOKEN=admin_token -- bin/admin-task`: the task sees `TOKEN` with the value of the secret, and the value appears neither in the output of `starshift` nor in the audit log. |
| TSK-028-3 | TSK-028 | `--env-from-secret TOKEN=nosuch`: exit class 2, and the message lists the declared secrets by name. |
| TSK-029-1 | TSK-029 | A configuration with `on-failure` and `finally` entries, `run web -- sh -c 'exit 3'` and `exec web -- sh -c 'exit 3'`: no hook entry runs, and each command ends with exit status 3. |
| TSK-030-1 | TSK-030 | `run migrate` that exits with 0, then `audit`: it shows the run with the task `migrate`, the server, the run identifier and the exit status 0. |
| TSK-030-2 | TSK-030 | `exec web --env-from-secret TOKEN=admin_token -- bin/admin-task`, then `audit`: the entry holds neither `TOKEN` nor the value nor the command text. |
| TSK-030-3 | TSK-030 | `run migrate` while an earlier run of `migrate` runs on the server: the run is refused with exit class 4, and the audit log holds its `start` entry and an `end` entry with the outcome `failed_to_start` and the error code `task.already_running`. |
| TSK-031-1 | TSK-031 | The published documentation: every statement of the guidance on migrations is present, and the worked example covers three releases. |
| TSK-031-2 | TSK-031 | The worked example carried out against a test project, each of the three releases deployed under continuous requests and the second rolled back once: no request fails because of the database schema. |
| TSK-032-1 | TSK-032 | A configuration with tasks and no invocation of `starshift`, a server observed for 24 hours: no task container is created. |
