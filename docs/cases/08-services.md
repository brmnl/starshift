# 08. Services: test cases

The test cases of [08-services.md](../spec/08-services.md), one row per case.

| Case | Requirement | Case in one sentence |
|---|---|---|
| SVC-001-1 | SVC-001 | Services `web` (with a route), `worker` (with a `command`, no route) and `db` (`stateful: true`): `config validate` ends with exit class 0. |
| SVC-001-2 | SVC-001 | A configuration whose only service is `db` with `stateful: true`: `config validate` ends with exit class 0. |
| SVC-001-3 | SVC-001 | A service with `replicas: 2`: `config validate` ends with exit class 3 and names the unknown key `replicas`. |
| SVC-001-4 | SVC-001 | A deployed service placed on one server, no operation in progress: exactly one container there carries the label `dev.starshift.service` with that name. |
| SVC-002-1 | SVC-002 | A service named `Web_1`: `config validate` ends with exit class 3 and states the naming rule. |
| SVC-002-2 | SVC-002 | A deployed service `jobs` renamed to `worker`: the plan lists `worker` as a service to create and `jobs` as a service no longer in the configuration. |
| SVC-002-3 | SVC-002 | The same rename of a service with `assets`: after the deployment the volume `<project>-<environment>-worker-assets` exists, and `<project>-<environment>-jobs-assets` still exists with unchanged content. |
| SVC-003-1 | SVC-003 | Project `shop` with an `image`, environment `production`, one server and `services: { app: {} }`: `deploy` ends with exit class 0, and one container named `shop-production-app-<release>-<suffix>` runs the project image with the command of the image. |
| SVC-003-2 | SVC-003 | A service with the key `runtime_options`, or `options: { cap-add: SYS_ADMIN }`: `config validate` ends with exit class 3 and names the key and the service. |
| SVC-003-3 | SVC-003 | A service with the key `stop_grace_period`: `config validate` ends with exit class 3 and the message names `stop_timeout`. |
| SVC-003-4 | SVC-003 | The create requests sent to the Docker Engine for the configurations of these cases: every field is explained by a key of the configuration or a default of the specification. |
| SVC-004-1 | SVC-004 | `command: [bin/worker, --queue, "a b"]`: the command of the container has exactly three arguments, the third is `a b`. |
| SVC-004-2 | SVC-004 | `command: "bin/worker --queue 'a b'"`: `config show` displays the three arguments `bin/worker`, `--queue` and `a b`. |
| SVC-004-3 | SVC-004 | `command: "migrate && serve"`: `config validate` ends with exit class 0 and warns that no shell interprets `&&`. |
| SVC-004-4 | SVC-004 | An image with the command `serve` and a service that sets only `entrypoint: [/bin/wrapper]`: the container runs `/bin/wrapper` without arguments. |
| SVC-004-5 | SVC-004 | `command: "   "`, a string of spaces only: `config validate` ends with exit class 3 and says to write the command as a list. |
| SVC-004-6 | SVC-004 | `command: sh -c 'echo hello`, with a quote that is never closed: `config validate` ends with exit class 3 and names the quote. |
| SVC-005-1 | SVC-005 | `environment` with `WEB_CONCURRENCY: 4` and `PRICE_FORMAT: "$%.2f"`: the container has `WEB_CONCURRENCY=4` and `PRICE_FORMAT=$%.2f`. |
| SVC-005-2 | SVC-005 | A server whose login environment defines `REGION=eu`, and a service that does not set `REGION`: the container has no variable `REGION`. |
| SVC-005-3 | SVC-005 | `environment: { DEBUG: true }`: `config validate` ends with exit class 3 and asks for the value to be quoted. |
| SVC-005-4 | SVC-005 | `environment: { "1ST": x }`: `config validate` ends with exit class 3 and names the variable. |
| SVC-006-1 | SVC-006 | `worker` on the group `workers` with `QUEUES: default`, `server_environment` with `workers-eu: { REGION: eu }` and `worker-3: { QUEUES: "default,slow" }`, `worker-3` in `workers-eu`: the container on `worker-3` has `REGION=eu` and `QUEUES=default,slow`, the others of `workers-eu` have `REGION=eu` and `QUEUES=default`. |
| SVC-006-2 | SVC-006 | A `server_environment` key `workers-us` that is not in the inventory: `config validate` ends with exit class 3 and names `workers-us`. |
| SVC-006-3 | SVC-006 | Two groups that contain `worker-1`, with entries that set `REGION` to `eu` and to `us`: `config validate` ends with exit class 3 and names `REGION`, `worker-1` and both groups. |
| SVC-006-4 | SVC-006 | After a deployment only the value of `QUEUES` for `worker-3` is changed: in the next plan the manifest hash differs, the definition hash of `worker` differs from the label `dev.starshift.config-hash` of its container on `worker-3` only, and only that container is replaced. |
| SVC-007-1 | SVC-007 | A release deployed to `app-1` and `app-2`: in both containers of `web` `STARSHIFT_SERVICE` is `web` and `STARSHIFT_RELEASE` is equal and equals the label `dev.starshift.release`, and `STARSHIFT_SERVER` is `app-1` in one and `app-2` in the other. |
| SVC-007-2 | SVC-007 | `environment: { STARSHIFT_RELEASE: custom }`: `config validate` ends with exit class 3 and states that the prefix is reserved. |
| SVC-007-3 | SVC-007 | The container of a stateful service has `STARSHIFT_SERVICE` and `STARSHIFT_IMAGE_DIGEST` and no `STARSHIFT_RELEASE`. |
| SVC-008-1 | SVC-008 | A service with a route and no `port`: `config validate` ends with exit class 3 and names the service and the missing key. |
| SVC-008-2 | SVC-008 | `port: 70000`: `config validate` ends with exit class 3. |
| SVC-008-3 | SVC-008 | A deployed service with `port: 3000` and no `publish` list: no port is bound on the server. |
| SVC-009-1 | SVC-009 | Servers `app-1` and `app-2` in the group `web`, server `jobs-1`; `web` with `servers: [web]`, `worker` with `servers: [jobs-1]`: after a deployment `web` runs on `app-1` and `app-2`, `worker` on `jobs-1`, and no container of `worker` exists on `app-1` or `app-2`. |
| SVC-009-2 | SVC-009 | An inventory with one server and a service without `servers`: the service runs on that server. |
| SVC-009-3 | SVC-009 | An inventory with two servers and a service without `servers`: `config validate` ends with exit class 3 and names the service. |
| SVC-009-4 | SVC-009 | `servers: [web, app-1]` where `app-1` is in the group `web`: one container of the service runs on `app-1`. |
| SVC-010-1 | SVC-010 | `servers: [workers]` and an environment `staging` in which the group `workers` has no server: `config validate` for `staging` ends with exit class 3 and names the service and `staging`. |
| SVC-010-2 | SVC-010 | The same service disabled for `staging`: `config validate` ends with exit class 0, and a deployment to `staging` creates no container for it. |
| SVC-010-3 | SVC-010 | `servers: []`: `config validate` ends with exit class 3. |
| SVC-011-1 | SVC-011 | Projects `shop` (environments `staging` and `production`) and `blog` on one server, each with a service `web`: three containers exist whose names start with `shop-staging-web-`, `shop-production-web-` and `blog-default-web-`, and each answers only for its own routes. |
| SVC-011-2 | SVC-011 | On that server `shop` in `staging` is removed: the containers, networks and volumes of the other two namespaces are unchanged and keep serving. |
| SVC-011-3 | SVC-011 | A container `shop-production-db` created by hand without labels, and a deployment of `shop` in `production` that would create a stateful service `db`: exit class 4, finding `name.collision`, the container is named and nothing changes. |
| SVC-011-4 | SVC-011 | The `project` of a deployed project is changed from `shop` to `store`: `deploy` creates new objects under `store-`, and the containers under `shop-` keep running and are not listed as belonging to `store`. |
| SVC-011-5 | SVC-011 | Project `a`, environment `b-c` is deployed with the network `a-b-c-default`; `deploy` for project `a-b`, environment `c` on that server: exit class 4 in the preflight phase, finding `name.collision`, the message names the network and both pairs, and nothing has changed. |
| SVC-011-6 | SVC-011 | A deployed service named `web-task`: `status` lists its container under the service `web-task`, taken from its labels. |
| SVC-012-1 | SVC-012 | A project, an environment and an application service with names of 32 characters each: `config validate` ends with exit class 0, the deployed container has a name of 128 characters, and other services reach it under its service name. |
| SVC-012-2 | SVC-012 | The same three names, and a route on the service: the deployment ends with exit class 0, and a request through the ingress is answered by the new container. |
| SVC-013-1 | SVC-013 | `worker` deployed to `jobs-1` and `jobs-2`: both containers print the host name `worker`, and `STARSHIFT_SERVER` tells them apart. |
| SVC-013-2 | SVC-013 | An overlapping replacement of `worker` on `jobs-1`, or `service restart worker`: while both containers run, both have the host name `worker`. |
| SVC-013-3 | SVC-013 | A stateful service `queue` on `data-1` is updated to a new image: the host name of the new container is `queue`, as before. |
| SVC-013-4 | SVC-013 | `hostname: Main_Node`: `config validate` ends with exit class 3. |
| SVC-014-1 | SVC-014 | `labels` with `com.example.team: storefront` and `prometheus.scrape: "true"`: the container carries both and the six labels of the `dev.starshift.` namespace with the values of this project, environment, service, release, definition and operation. |
| SVC-014-2 | SVC-014 | `labels: { dev.starshift.release: custom }`: `config validate` ends with exit class 3 and states that the namespace is reserved. |
| SVC-014-3 | SVC-014 | An image that carries the label `dev.starshift.project=other`, deployed as a service of project `shop`: the label `dev.starshift.project` of the container is `shop`. |
| SVC-015-1 | SVC-015 | A routed service whose image declares a health check with an interval of `30s`, and a new container that answers the HTTP probe after `3s`: the service is ready after about `3s`. |
| SVC-015-2 | SVC-015 | A service without routes and without `health`, whose image declares no health check: the plan names the running-period check with a period of `10s`. |
| SVC-015-3 | SVC-015 | A service without routes with `health: { path: /up }`: `config validate` ends with exit class 3 and states that `path` applies to routed services only. |
| SVC-016-1 | SVC-016 | `health.path: /up`, and a new container that answers `/up` with 503 for `4s` and then with 200: the routes point to it only after the first 200, and the deployment ends with exit class 0. |
| SVC-016-2 | SVC-016 | A routed service with the route host name `shop.example.com` and no `health.headers`: the probe carries `Host: shop.example.com`. |
| SVC-016-3 | SVC-016 | A new container that answers the probe with a redirect to another path, default `health.status`: the probe passes and the redirect is not followed. |
| SVC-016-4 | SVC-016 | `health.status: 200` and a new container that always answers 204: at the readiness timeout the check has failed, the old container serves all requests, and the deployment ends with exit class 1. |
| SVC-016-5 | SVC-016 | `health.passes: 3` and a new container that answers 200, 500, 200, 200, 200: the service is ready after the fifth probe. |
| SVC-016-6 | SVC-016 | `health.path: up`: `config validate` ends with exit class 3. |
| SVC-017-1 | SVC-017 | `health.command: [pg_isready, -U, app]`, first successful `6s` after the start: the service is ready after about `6s`. |
| SVC-017-2 | SVC-017 | The same container inspected with Docker after the deployment: it shows the declared command, an interval of `30s`, a timeout of `5s` and 3 retries. |
| SVC-017-3 | SVC-017 | `health.command: "curl -f http://localhost:8080/ping \|\| exit 1"`: the check of the container is run through the shell of the image. |
| SVC-018-1 | SVC-018 | A service without routes and without `health`, whose image declares the health check `redis-cli ping` without timing values: the container has that command, a start period of `30s`, a start interval of `1s` and the interval of the image. |
| SVC-018-2 | SVC-018 | The same service with `health: { start_period: 90s }`: the command is unchanged and the start period is `90s`. |
| SVC-018-3 | SVC-018 | The same service with `health: { disable: true }`: the container has no health check, and the running-period check determines readiness. |
| SVC-018-4 | SVC-018 | An image whose health check has no start period, and `health.start_interval: 5s`: the container gets a start period equal to its readiness timeout and the start interval `5s`. |
| SVC-019-1 | SVC-019 | A worker without `health` whose process exits `3s` after each start, restart policy `unless-stopped`: the readiness check fails, the old container keeps running, and the deployment ends with exit class 1. |
| SVC-019-2 | SVC-019 | A worker without `health` whose process keeps running: it is ready `10s` after its start. |
| SVC-019-3 | SVC-019 | `health: { stable_period: 45s }` with the default readiness timeout: `config validate` ends with exit class 3 and states that the period must be shorter than the readiness timeout. |
| SVC-019-4 | SVC-019 | A worker without `health.stable_period` and with `health: { readiness_timeout: 5s }`: `config validate` ends with exit class 0, and `config show` gives the period as `2s500ms`, half of the timeout. With `deploy.readiness_timeout: 12s` the period is `6s`, and with the default timeout it is `10s`. |
| SVC-020-1 | SVC-020 | A routed service whose new container never answers the probe: `30s` after its start the check fails, the report names the service, the server and the expired timeout and shows the last probe result, the old container serves all requests, and the deployment ends with exit class 1. |
| SVC-020-2 | SVC-020 | `health.readiness_timeout: 2m` and a new container that is ready after `70s`: the deployment succeeds. |
| SVC-020-3 | SVC-020 | A new container that exits with code 1 after `2s`: the check fails at once, without waiting for the timeout, and the report contains exit code 1 and the kept log tail. |
| SVC-020-4 | SVC-020 | After a failed readiness check of a container that wrote 500 log lines: the container no longer exists on the server, and the report shows its last 200 lines and names the file in which they are kept. |
| SVC-021-1 | SVC-021 | A deployed service whose command check begins to fail: when Docker reports `unhealthy`, `status` shows the container as `unhealthy` and running, with the output of the last check. |
| SVC-021-2 | SVC-021 | A deployed service whose process exited with code 137, restart policy `"no"`: `status` shows its container as `exited` with exit code 137. |
| SVC-021-3 | SVC-021 | A deployed worker without any health check: `status` shows its container as `running`. |
| SVC-022-1 | SVC-022 | A deployed routed service whose command check has reported `unhealthy` for `1h`: the start time of the container is unchanged and its restart count is 0. |
| SVC-022-2 | SVC-022 | For the same service `status` reports the state and changes nothing on the server. |
| SVC-023-1 | SVC-023 | A scheduler with `replacement: stop-first` on release 1, release 2 deployed: the container of release 1 has exited before the container of release 2 is started, and the plan listed the service as replaced with an interruption. |
| SVC-023-2 | SVC-023 | The same service, and a release 2 whose container exits during its readiness check: the container of release 2 is removed and its log tail kept, a new container of release 1 is created and serves, the service is reported as failed with the time it was interrupted, and the deployment ends with exit class 1. |
| SVC-023-3 | SVC-023 | A routed service with `replacement: stop-first`, and a request that arrives after the old container stopped and before the new one is ready: the ingress answers 503, and no request reaches the new container before its readiness check has passed. |
| SVC-023-4 | SVC-023 | A stateful service with `replacement: stop-first`: `config validate` ends with exit class 3. |
| SVC-024-1 | SVC-024 | A routed service with a `publish` list and no `replacement`: `config show` shows the effective replacement `stop-first` with the published port as the reason. |
| SVC-024-2 | SVC-024 | A service with a `publish` list and `replacement: overlap`: `config validate` ends with exit class 3 and names the service and the published port. |
| SVC-024-3 | SVC-024 | An application service that mounts a volume for writing which is not declared as shared: in a deployment the old container is stopped before the new one starts, and the plan stated the interruption and the notice that names `stateful: true`. |
| SVC-024-4 | SVC-024 | A service that mounts one volume read-only: it is replaced with overlap. |
| SVC-025-1 | SVC-025 | `restart: always`, a release whose new container fails its readiness check, and a reboot of the server after the failed deployment: no container of the new release exists, and the old container runs; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-025-2 | SVC-025 | After a successful overlapping replacement no container of the old release of that service exists on the server. |
| SVC-025-3 | SVC-025 | `restart: always`, an overlapping replacement in which `starshift` is ended after the old container stopped and before it was removed, then a reboot: the old container does not run, and the new container runs; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-025-4 | SVC-025 | `restart: always` with `replacement: stop-first`, and a restart of the Docker daemon while the new container waits for its readiness check: no container of the old release runs afterwards, and at no time did two containers of the service run. |
| SVC-025-5 | SVC-025 | The same service after a failed stop-first replacement, then a reboot: the container of the previous release that the replacement created has the restart policy `always` and runs, and no container of the failed release exists; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-025-6 | SVC-025 | A service with `restart: always`, or with the default policy, stopped with `service stop`, then a reboot: its container still does not run, all other services run, and after `service start` the new container has the configured policy; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-026-1 | SVC-026 | `stop_timeout: 2m`: Docker shows a stop timeout of `120s` for the container. |
| SVC-026-2 | SVC-026 | `stop_signal: SIGQUIT`, `stop_timeout: 2m`, and a worker that finishes its job `40s` after `SIGQUIT`: in a deployment the old container exits by itself after `40s` with its own exit code, and the deployment waits for it. |
| SVC-026-3 | SVC-026 | A deployed service with `stop_timeout: 45s` whose process ignores the stop signal, and a person who runs `docker stop` without options: the process is ended forcibly after `45s`. |
| SVC-026-4 | SVC-026 | `stop_signal: SIGKILL`: `config validate` ends with exit class 3. |
| SVC-027-1 | SVC-027 | An old container whose process ignores `SIGTERM`, `stop_timeout: 10s`: in a deployment it is ended forcibly after `10s`, the deployment succeeds, and the output contains the hint with the service name. |
| SVC-027-2 | SVC-027 | `init: true`: the first process of the container is the init process of Docker, and the service process is its child. |
| SVC-028-1 | SVC-028 | A deployed service without `restart`: the restart policy of its container is `unless-stopped`. |
| SVC-028-2 | SVC-028 | A deployed service with the default policy, and a reboot of the server: the container runs again without any command of `starshift`, and the ingress and a routed service answer requests again; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-028-3 | SVC-028 | A deployed service with the default policy whose process is ended from outside: after `10s` Docker has started the container again, and its restart count has increased. |
| SVC-028-4 | SVC-028 | `restart: false`: `config validate` ends with exit class 3, and the message names `"no"`. |
| SVC-028-5 | SVC-028 | `restart: on-failure:0`: `config validate` ends with exit class 3. |
| SVC-029-1 | SVC-029 | Four services that differ only in their restart policy, each with a process that exits with code 1: after `1m` the containers with `always`, `unless-stopped` and `on-failure` were restarted, and the one with `"no"` is `exited`. |
| SVC-029-2 | SVC-029 | `restart: on-failure:3` and a process that exits with code 1 on every start: after three restarts the container stays `exited`. |
| SVC-029-3 | SVC-029 | `restart: always`, a container that a person stopped with `docker stop`, then a reboot: the container runs; on the hosted runners every release runs the case with a restart of the Docker service in the host suite and with a stop and start of the test server in the container suite in place of the reboot (DST-019), and the virtual machine of the Debian 13 job is rebooted whenever that job runs. |
| SVC-030-1 | SVC-030 | `web` with `needs: [cache]` and no service `cache`: `config validate` ends with exit class 3, names `cache` and lists the existing services. |
| SVC-030-2 | SVC-030 | `web` needs `worker` and `worker` needs `web`: `config validate` ends with exit class 3 and prints `web -> worker -> web`. |
| SVC-030-3 | SVC-030 | `web` with `needs: [search]`, and `search` disabled in `staging`: `config validate` for `staging` ends with exit class 3 and names both services. |
| SVC-030-4 | SVC-030 | A stateful service `db` with `needs: [web]`, where `web` is an application service: `config validate` ends with exit class 3 and names both services. |
| SVC-031-1 | SVC-031 | Services `worker`, `web` and `api` declared in that order, `worker` needs `web`: the plan shows the order `web`, `worker`, `api` on a server that runs all three. |
| SVC-031-2 | SVC-031 | The same services, and a release whose `web` container fails its readiness check: no new container of `worker` was created, the old containers of `web` and `worker` run, and the command ends with exit class 1. |
| SVC-031-3 | SVC-031 | `web` and `worker` on one server: in a deployment the new container of the first service in the order is ready, and its old container has stopped, before the new container of the second is created. |
| SVC-031-4 | SVC-031 | Services declared in the order `a`, `worker`, `web`, `b`, and `worker` needs `web`: the order on a server that runs all four is `a`, `web`, `worker`, `b`. |
| SVC-032-1 | SVC-032 | `web` on `app-1` and `app-2`, `worker` on `jobs-1`, `worker` needs `web`: the new container of `worker` is started only after one new container of `web` is ready. |
| SVC-032-2 | SVC-032 | Batches of one server, `a` on `s1` needs `b` on `s2`, `c` on `s2` needs `d` on `s1`: `config validate` ends with exit class 3 and names the four services and the two servers. |
| SVC-032-3 | SVC-032 | `web` on `app-1` and `app-2`, `worker` on `jobs-1` needs `web`, and a release whose `web` container fails its readiness check on the first server: no new container of `worker` exists on `jobs-1`, the old one runs, and the output states that `worker` was held back because `web` did not become ready. |
| SVC-032-4 | SVC-032 | Services declared in the order `a`, `c`, `b`, `d`; `a` and `d` on `s1`, `c` and `b` on `s2`; `a` needs `b`, `c` needs `d`; both servers in one batch: `config validate` ends with exit class 3 and names the services and the servers. |
| SVC-032-5 | SVC-032 | `web` on `app-1` and `app-2`, `worker` on `jobs-1` needs `web`; a run died after `web` was made current on `app-1`, and the same deployment runs again: the release is continued, `web` on `app-1` is `unchanged`, and the new container of `worker` is started. |
| SVC-033-1 | SVC-033 | `web` needs the stateful service `db`, which runs and is ready: after a deployment the container of `db` has the same start time and image as before, and `web` is replaced. |
| SVC-033-2 | SVC-033 | The same services, `db` stopped with `service stop db`: `deploy` ends with exit class 4 in the preflight phase, names `db`, `web` and `service start`, and no container was created or stopped. |
| SVC-033-3 | SVC-033 | The same services, and a `db` container that runs and reports `unhealthy` throughout: `deploy` ends with exit class 4 in the preflight phase, `db` is not restarted, no container was created, and the old `web` container keeps serving. |
| SVC-033-4 | SVC-033 | The same services, `db` ready in the preflight phase and exited before `web` is reached, nothing else changed: `web` is not replaced, `db` is not started, the old `web` container keeps serving, and the deployment ends with exit class 1. |
| SVC-033-5 | SVC-033 | The same services, `db` reports `unhealthy`, and `deploy --update-stateful db` with an update that makes `db` ready: the preflight phase does not refuse because of `db`, `db` is checked after its update, and `web` is replaced. |
| SVC-033-6 | SVC-033 | `web` needs the stateful service `db`, whose update was interrupted, and `api` needs nothing: `deploy` is not refused, `web` is held back with the result `not_started` and reported with the state of `db`, `db` is left as it is, and `api` is replaced. |
| SVC-034-1 | SVC-034 | A server whose Docker configuration sets no log rotation, and a service without `logging`: the container has the driver `local` with `max-size` `20m` and `max-file` `5`. |
| SVC-034-2 | SVC-034 | That container writes 1 GiB of log output: its log files occupy no more than 100 MiB. |
| SVC-035-1 | SVC-035 | `logging.options` with `max-size: 50m` and `max-file: 3`: the container has the driver `local`, `max-size` `50m`, `max-file` `3` and `compress` `true`. |
| SVC-035-2 | SVC-035 | `logging: { driver: json-file }`: `config validate` ends with exit class 3 and states that `max-size` is required. |
| SVC-035-3 | SVC-035 | `logging: { driver: syslog }`: `config validate` ends with exit class 3 and lists the supported drivers. |
| SVC-035-4 | SVC-035 | `logging: { driver: engine-default }`: the plan contains the notice that `starshift` does not bound the log size of the service. |
| SVC-036-1 | SVC-036 | `mem_limit: 512MiB` and `cpus: 1.5`: the container has a memory limit of 536870912 bytes and a processor limit of 1.5. |
| SVC-036-2 | SVC-036 | `mem_limit: 64MiB` and a process that allocates 200 MiB: after the kernel ended it, `status` reports the service as ended for lack of memory with the limit of 64 MiB. |
| SVC-036-3 | SVC-036 | `cpus: 8` and a targeted server with 4 processors: `deploy` ends with exit class 4 in the preflight phase, names the server and both numbers, and nothing on the server has changed. |
| SVC-036-4 | SVC-036 | A service without limits: the plan shows its memory and processor time as `unlimited`. |
| SVC-037-1 | SVC-037 | A server with 1 GiB of memory, 300 MiB available, and a running service with `mem_limit: 600MiB`: `deploy` ends with exit class 4 in the preflight phase, the message names the server, the service, 600 MiB needed and 300 MiB available, and no container was created. |
| SVC-037-2 | SVC-037 | The same situation with `deploy --skip-capacity-check`: the message is printed as a warning and the deployment proceeds. |
| SVC-037-3 | SVC-037 | The same server and service with `replacement: stop-first`: no memory check is made for the service. |
| SVC-037-4 | SVC-037 | A service without `mem_limit` whose container uses 500 MiB, on a server with 300 MiB available: a warning names the service and both amounts, and the deployment proceeds. |
| SVC-037-5 | SVC-037 | A server with 500 MiB of free disk space: `deploy` ends with exit class 4 in the preflight phase, before an image is pulled. |
| SVC-038-1 | SVC-038 | An application service without safety keys: its container forbids new privileges, has a process limit of 4,096, all capabilities dropped, a writable root file system, no privileged mode, its own process namespace and no mount of the Docker socket. |
| SVC-038-2 | SVC-038 | A stateful service without safety keys: its container forbids new privileges, has a process limit of 4,096 and the default capabilities of Docker. |
| SVC-038-3 | SVC-038 | An application service with `pids_limit: unlimited` and `no_new_privileges: false`: its container has no process limit and does not forbid new privileges. |
| SVC-038-4 | SVC-038 | A container with the default process limit whose program tries to create 5,000 processes: at the limit further process creation fails inside the container, and other containers on the server are not affected. |
| SVC-039-1 | SVC-039 | `cap_add: [CHOWN, SETUID, SETGID]` on an application service: all capabilities are dropped and exactly these three are added. |
| SVC-039-2 | SVC-039 | `cap_drop: []`: no capability is dropped or added. |
| SVC-039-3 | SVC-039 | An application service with the default settings whose image runs as a user other than root and listens on port 80: it becomes ready. |
| SVC-039-4 | SVC-039 | `cap_add: [SYS_ADMIN]`: `config validate` ends with exit class 3 and lists the permitted set. |
| SVC-040-1 | SVC-040 | `read_only: true` with `tmpfs: [/tmp, { path: /app/tmp/pids, size: 1MiB }]`: writes to `/tmp/x` and `/app/tmp/pids/server.pid` succeed, and a write to `/app/public/x` fails because the file system is read-only. |
| SVC-040-2 | SVC-040 | `tmpfs: [tmp]`: `config validate` ends with exit class 3. |
| SVC-040-3 | SVC-040 | A service without `read_only`: the root file system of its container is writable. |
| SVC-041-1 | SVC-041 | `user: "1000:1000"`: the process runs with user identifier 1000 and group identifier 1000. |
| SVC-041-2 | SVC-041 | An application service with the default capability settings whose image declares no user: the plan contains the notice that the service runs as root with all capabilities dropped, and names `cap_add`. |
| SVC-041-3 | SVC-041 | `user: "app:app:extra"`: `config validate` ends with exit class 3. |
| SVC-042-1 | SVC-042 | A service, application or stateful, with `privileged: true` and no `exceptions`: `config validate` ends with exit class 3 and names the service and the exception `privileged`. |
| SVC-042-2 | SVC-042 | `pid: host` with `exceptions: [host_pid]`: the deployed container shares the process namespace of the server and is not privileged. |
| SVC-042-3 | SVC-042 | A service that declares a mount of the Docker socket and no `exceptions`: `config validate` ends with exit class 3 and names the exception `docker_socket`. |
| SVC-042-4 | SVC-042 | `exceptions: [privileged]` on a service that does not set `privileged`: `config validate` ends with exit class 0 and warns that the exception is unused. |
| SVC-042-5 | SVC-042 | `exceptions: [host_network]`: `config validate` ends with exit class 3 and lists the three exception names. |
| SVC-043-1 | SVC-043 | A service with `cap_add: [NET_RAW]` and a service without safety keys: `config show` lists `cap_add: NET_RAW` under "Safety exceptions" for the first and shows "default safety settings" for the second. |
| SVC-043-2 | SVC-043 | A current release in which `agent` has no exceptions, and a configuration in which it declares `docker_socket`: the plan lists the exception and marks it as a change. |
| SVC-043-3 | SVC-043 | A deployed release with an exception: the definition of the service in its release record contains the exception. |
| SVC-044-1 | SVC-044 | An application service with the default safety settings whose image starts as root and calls `chown` on a directory: the new container exits, the old one keeps serving, the deployment ends with exit class 1, and the report names the service and the server and shows `cap_add: [CHOWN, SETUID, SETGID]` and `cap_drop: []`. |
| SVC-044-2 | SVC-044 | The same service with `cap_add: [CHOWN, SETUID, SETGID]`: it becomes ready. |
| SVC-044-3 | SVC-044 | A new container that exits with the output `syntax error` and no line about permissions: the report lists the safety settings in force and contains no statement about capabilities. |
| SVC-045-1 | SVC-045 | `assets: /app/public/assets`: `config show` shows `assets.path` as `/app/public/assets` and `assets.keep_releases` as `2`. |
| SVC-045-2 | SVC-045 | `assets: public/assets`: `config validate` ends with exit class 3. |
| SVC-045-3 | SVC-045 | A stateful service with `assets`: `config validate` ends with exit class 3. |
| SVC-045-4 | SVC-045 | `assets: /app/public/assets` and an image without that directory: `deploy` ends with exit class 4 in the preflight phase, names the service and the path, and no container was created. |
| SVC-045-5 | SVC-045 | `assets: /app/public/assets` and `deploy: { keep_releases: 1 }`: `config validate` ends with exit class 0, and `config show` gives `assets.keep_releases` as `1`. |
| SVC-046-1 | SVC-046 | A service with `assets` on release 1, whose image contains `app-111.js`, and a release 2 with `app-222.js`: after the deployment of release 2 the new container answers requests for both files. |
| SVC-046-2 | SVC-046 | The same deployment on `app-1` and `app-2`, of one platform, processed one after the other: while `app-1` serves release 2 and `app-2` still serves release 1, a request to `app-2` for `app-222.js` succeeds. |
| SVC-046-3 | SVC-046 | A service with `assets` whose image has no shell and no file utilities: after a deployment the files of the release are in the volume, and the deployment ends with exit class 0. |
| SVC-046-4 | SVC-046 | A process in a container of a service with `assets` tries to create a file in the asset directory: the attempt fails because the directory is read-only. |
| SVC-046-5 | SVC-046 | Releases 1 and 2 both contain `manifest.json` in the asset directory, with different content: while both containers run, each answers with the content of its own release, and the file in the directory of release 1 is byte for byte what it was before. |
| SVC-046-6 | SVC-046 | The mounts of a container of a service with `assets`: the asset volume is mounted read-only at `assets.path`, with the release identifier of the container as its sub-path. |
| SVC-047-1 | SVC-047 | A release whose asset directory holds 3 files: its release record on each server lists 3 entries for the service, each with a relative path, a size and a digest. |
| SVC-047-2 | SVC-047 | Two releases that contain `manifest.json` with different content: after the second deployment the list of each release holds the digest of its own file, the deployment ended with exit class 0, and its output contained the notice that names `manifest.json`. |
| SVC-047-3 | SVC-047 | Two releases that contain `logo-abc123.svg` with the same content: no notice is printed for that file. |
| SVC-047-4 | SVC-047 | A release whose image holds `app-aaa.js` in its variant for `linux/amd64` and `app-bbb.js` in its variant for `linux/arm64`, deployed to one server of each platform: the list on the first names `app-aaa.js` only, the list on the second `app-bbb.js` only. |
| SVC-048-1 | SVC-048 | Default `keep_releases`, releases 1, 2, 3 and 4 deployed in that order, each with its own fingerprinted file: afterwards the volume holds the directories of releases 2, 3 and 4 and none of release 1, and the container of release 4 serves the files of releases 2, 3 and 4 and not that of release 1. |
| SVC-048-2 | SVC-048 | From that state a rollback to release 3 succeeds: the volume holds the directories of releases 3, 4 and 2, and the container of release 3 serves the files of all three. |
| SVC-048-3 | SVC-048 | Releases 2, 3 and 4 retained, and a deployment of release 5 that fails its readiness check: the directories of releases 2, 3, 4 and 5 are in the volume, and the directory of release 4 also holds the file of release 5. |
| SVC-048-4 | SVC-048 | From that state release 6 is deployed successfully: the volume holds the directories of releases 3, 4 and 6, the directory of release 5 is gone, and no directory holds the file of release 5 or of release 2. |
| SVC-048-5 | SVC-048 | `keep_releases: 0`, release 2 replaces release 1: the file of release 1 was available from the container of release 2 until the finalise phase, in which the directory of release 1 is deleted. |
| SVC-048-6 | SVC-048 | `web` with `assets`, whose container release P created, and three later releases Q, R and S that change only `worker`: after S the directory of P is still in the volume, and the container of `web` serves its asset files. |
| SVC-049-1 | SVC-049 | The disk of a server fills up while the files of release 2 are copied: no container of release 2 was started on any server, the containers of release 1 serve all requests, and the deployment ends with exit class 1. |
| SVC-049-2 | SVC-049 | Releases 1 and 2 contain `manifest.json` with different content; the copy of release 2 fails on one server after `manifest.json` was written, or a container of release 2 fails its readiness check: the container of release 1 on every server still answers a request for `manifest.json` with the content of release 1. |
| SVC-049-3 | SVC-049 | `starshift` is ended while a file of release 2 is written into the directory of release 1: the container of release 1 answers that the file does not exist, never with a part of it, and the next deployment of release 2 completes the preparation and removes the temporary file. |
| SVC-049-4 | SVC-049 | A successful rollout and a test Engine that refuses the deletion of old files: the deployment ends with exit class 0, a warning names the server and the service, and the release is recorded as `succeeded`. |
| SVC-049-5 | SVC-049 | A server on which the record of one retained release is unreadable: in the finalise phase no asset file is deleted on that server, and a warning is printed. |
| SVC-049-6 | SVC-049 | `deploy --update-stateful db` in which the update of `db` succeeded and the copying of asset files then fails: no container of the release is started, and the deployment ends with exit class 5, not 1. |
| SVC-050-1 | SVC-050 | A configuration without a service `wrker`: `service stop wrker` ends with exit class 2 and lists the names of the services. |
| SVC-050-2 | SVC-050 | The lock on the server is held by another operation: `service restart web` ends with exit class 4, names the holder and changes nothing. |
| SVC-050-3 | SVC-050 | `web` on `app-1` and `app-2`: after `service stop web --servers app-2` the container on `app-2` is stopped, and the container on `app-1` keeps running and keeps its routes. |
| SVC-050-4 | SVC-050 | A service that was never deployed: `service start` for it ends with exit class 4 and names `deploy`. |
| SVC-050-5 | SVC-050 | A stopped stateful service with provisioned files, and an operator machine on which the source files of these are missing: `service start` creates the container with the recorded files and ends with exit class 0. |
| SVC-050-6 | SVC-050 | `hooks` with a `finally` entry `notify`: `service stop web --skip-hook notify` stops the service, does not run the entry and reports it as `skipped`. |
| SVC-050-7 | SVC-050 | `web` needs the stateful service `db`, whose container does not run: `service restart web` prints a warning that names `db`, is not refused, replaces the container of `web`, and does not start `db`. |
| SVC-050-8 | SVC-050 | `web` on `app-1` and `app-2`, and a record of `web` on `app-2` that cannot be read: `service stop web` ends with exit class 4, names `app-2`, and changes nothing on `app-1`. |
| SVC-050-9 | SVC-050 | An environment with `confirm: true` and no terminal: `service stop web` prints what stops on each server and ends with exit class 4 without a lock and without a change; with `--yes` it stops the service. |
| SVC-050-10 | SVC-050 | `worker` needs `web`, which is stopped on purpose: `service stop worker` prints a warning for each targeted server that names `web`, stops `worker`, and leaves `web` as it is. |
| SVC-050-11 | SVC-050 | `service stop worker --servers web1 --environment staging --config 'my shop.yaml'` that fails, is ended by a signal, or reaches the limit of `--timeout`: the error suggests the same command with the three options, and `starshift status` with the environment and the configuration file. Without the options on the command line, the suggested commands hold none of them. |
| SVC-051-1 | SVC-051 | A worker stopped with `service stop worker`: `status` shows it as `stopped`, with the time of the stop. |
| SVC-051-2 | SVC-051 | A worker that crashed, restart policy `"no"`: `status` shows its container as `exited`, and the service not as `stopped`. |
| SVC-051-3 | SVC-051 | A worker stopped on purpose on release 1, and a release 2 that changes its definition: the deployment ends with exit class 0, the plan showed the action `record`, the result of the worker is `stopped`, the kept container of release 1 is removed, and no container of the worker exists. |
| SVC-051-4 | SVC-051 | From that state `service start worker`: a container of release 2 is created and checked for readiness, and the worker is no longer shown as `stopped`. |
| SVC-051-5 | SVC-051 | A worker stopped on purpose on release 1, and a release 2 that changes only `web`: after the deployment the kept container of the worker still exists, is not running, and `logs worker` shows its log. |
| SVC-051-6 | SVC-051 | `service stop worker` is ended after the stop was recorded and before the container stopped; then `deploy` runs: it is not refused, stops the container of `worker`, starts no container of `worker`, and reports the result `stopped`. |
| SVC-051-7 | SVC-051 | `service stop db` for a stateful service is ended after the stop was recorded and before the container stopped; then `deploy` runs: it stops the container of `db`, starts none, and reports `db` as `stopped`. |
| SVC-051-8 | SVC-051 | `web` needs the stateful service `db`, which is stopped on purpose, and the container of `web` does not run: `service start web` prints a warning that names `db`, is not refused, creates the container of `web`, and `db` stays `stopped`. |
| SVC-052-1 | SVC-052 | A routed service with a request in progress that takes `5s`: during `service stop web` the request completes, the routes answer 503 before the container receives its stop signal, and the command ends with exit class 0. |
| SVC-052-2 | SVC-052 | A request for a host name of the stopped service arrives at the ingress: the answer is 503, and no request reaches the container. |
| SVC-052-3 | SVC-052 | A service already stopped on purpose, its routes answering 503 and its container not running: `service stop` ends with exit class 0 and reports `unchanged`. |
| SVC-052-4 | SVC-052 | A test ingress that refuses the change of the routes: after `service stop web` on one server the container keeps running and serving, the command ends with exit class 5, `status` shows `running while stopped`, and `service stop web` run again with a working ingress completes the stop. |
| SVC-052-5 | SVC-052 | A service recorded as stopped whose container runs, after an interrupted `service stop` or because a person started it with Docker: `service stop` stops the container, ends with exit class 0, and the line for the server does not say `unchanged`. |
| SVC-052-6 | SVC-052 | After `service stop worker`: the container exists and does not run, `logs worker` shows its log, and the container still does not run after a restart of the Docker daemon. |
| SVC-052-7 | SVC-052 | A routed service with `drain_timeout: 5s` and a request in progress that takes `60s`: `service stop web` sends the stop signal `5s` after the routes answer 503. |
| SVC-052-8 | SVC-052 | A routed service whose container cannot be stopped: after `service stop web` the routes answer 503, the command ends with exit class 5 and names the container, and `service stop web` run again completes the stop. |
| SVC-053-1 | SVC-053 | A routed service stopped on purpose, and a new container that answers the probe after `3s`: `service start web` points the routes to the new container after the probe passed, requests succeed again, the kept container no longer exists, the service is no longer `stopped`, and the command ends with exit class 0. |
| SVC-053-2 | SVC-053 | A stopped service with overlap whose new container fails its readiness check: after `service start` the new container is removed and its log tail shown, the kept container still exists, the routes still answer 503, the service is still shown as `stopped`, and the command ends with exit class 1. |
| SVC-053-3 | SVC-053 | A service stopped on purpose whose kept container was removed with `docker container prune`: `service start` creates and starts a container with the image digest and definition of the release recorded for the service. |
| SVC-053-4 | SVC-053 | A service that runs and is ready, with its routes in place: `service start` ends with exit class 0 and reports `unchanged`. |
| SVC-053-5 | SVC-053 | A release Q that changed only `worker`, so that release P created the container of `web`, and `web` stopped on purpose: `service start web` creates a new container of release P, and none for Q. |
| SVC-053-6 | SVC-053 | `service stop web` is ended after the restart policy of the container was set to `no` and before the container stopped: after `service start web` a new container with the configured restart policy is current, and the former container no longer exists. |
| SVC-053-7 | SVC-053 | A stopped service with `replacement: stop-first` whose new container fails its readiness check: after `service start` the service is still shown as `stopped`, has no container on that server, its routes answer 503, and the command ends with exit class 1. |
| SVC-053-8 | SVC-053 | A secret of a stopped service gets a new value at its source: after `service start` the new container has the new value. |
| SVC-053-9 | SVC-053 | A stateful service `db` whose container has exited, and a new container that fails its readiness check: `service start db` ends with exit class 1, and the record and the volumes of `db` are unchanged. |
| SVC-053-10 | SVC-053 | An application service with `replacement: stop-first` that is not stopped on purpose and whose container has exited, and a new container that fails its readiness check: `service start` ends with exit class 1, and the service has no container. |
| SVC-054-1 | SVC-054 | A deployed worker: after `service restart worker` a container with another identifier, the same release and the same image digest runs, the former container no longer exists, and the command ends with exit class 0. |
| SVC-054-2 | SVC-054 | A routed service on `app-1` and `app-2`: during `service restart web` the container on `app-2` is replaced only after the new container on `app-1` is current. |
| SVC-054-3 | SVC-054 | A routed service with overlap whose new container does not become ready on `app-1`: the new container is removed and its log tail shown, the former container on `app-1` keeps serving, the container on `app-2` was not touched, and the command ends with exit class 1. |
| SVC-054-4 | SVC-054 | The `command` of the service was changed in the configuration since the last deployment: the container that `service restart` creates runs the command of the recorded release. |
| SVC-054-5 | SVC-054 | A service stopped on purpose: `service restart` ends with exit class 4 and names `service start`. |
| SVC-054-6 | SVC-054 | A running service with `replacement: stop-first` whose new container fails its readiness check: after `service restart` the service has no container on that server, its routes answer 503, and the command ends with exit class 5. |
| SVC-054-7 | SVC-054 | A routed service with overlap under continuous requests: during `service restart web` no request fails. |
| SVC-054-8 | SVC-054 | A stateful service `db` with a volume: after `service restart db` a new container created from the unchanged record runs with the same volume and its data. |
