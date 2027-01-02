# Ingress

How `starshift` changes the configuration of the shared ingress, makes the traffic switch through the switch module, and creates, replaces and removes the ingress container. The rules R1 to R4 and the state directory are defined in [design.md](design.md); the server-wide lock in [locking.md](locking.md).

**Guarantee.** `live.caddy` always names one complete generation, and the ingress container starts from it. An activation whose outcome was not recorded is never trusted: the next holder of the server-wide lock replaces the ingress container before it does anything else. A pointer file always holds one complete upstream alias. A traffic switch is the durable replacement of one pointer file, which the switch module confirms: it reloads nothing, closes no connection and fails no request, and every request stays on the container that it was admitted to.

**Limits.** A reload, for whatever project, closes the proxied WebSocket connections on the server (F-310), and clients reconnect. Requests in progress finish under the old configuration (F-620, F-627). A request that the proxy accepted before a reload and that the module has not yet admitted can fail ([design.md](design.md), section 11, limit 2). A traffic switch is no reload, and none of this follows from one. The module counts requests in the memory of the ingress process: after a restart or a replacement of the ingress container nothing is counted for a former container, whose connections ended with the process. While the ingress container is replaced, requests to all projects on the server are refused.

## 1. Principle

A configuration is loaded by `caddy reload`, run by exec in the ingress container. That process is not ended when its client disappears (F-516) and its request has no timeout (F-615), so it can load its generation later, and Caddy offers no way to refuse it. The barrier is the forced removal of the container: it ends every process in it, also one started by exec (F-665, F-701), and an exec created for a removed container cannot start (F-664).

A traffic switch needs no barrier. The truth is the pointer file of the service, which is replaced as a whole under the locks. The one request that changes what the module forwards to, "load", names no container: it makes the module read the file. A "load" that runs late therefore makes the module agree with the file as it then is, and can do no harm (section 3.1).

## 2. State

Files below `/var/lib/starshift/ingress/`, changed under the server-wide lock by the durable procedure of [design.md](design.md), section 3.2.

| File | Content | Changed |
|---|---|---|
| `gen/<n>/Caddyfile` | Main file of generation `n` | Never after the generation is written |
| `gen/<n>/sites/<project>-<environment>.caddy` | Site file of one project and environment | Never |
| `gen/<n>/sites/<project>-<environment>.json` | Site record of that project and environment | Never |
| `gen/<n>/settings.json` | Server-level settings and the definition of the ingress container | Never |
| `live.caddy` | A regular file: a byte copy of the main file of the live generation. Caddy starts from it. | Replaced when an activation was accepted, and in a container change |
| `activation.json` | Marker of the last activation | At every activation and container change |
| `upstreams/<project>-<environment>/<service>` | Pointer file of one service with a route: the upstream alias of its container, followed by one line feed, and nothing else | Replaced as a whole in a traffic switch (4.4), and written before an activation that gives the entry of the service its `upstream` |

`<n>` is the highest number present plus 1. The **live generation** is the one whose number the first line of `live.caddy` states.

Main file and site file, in outline:

```
# starshift generation 42; operation ...; manual changes are overwritten
{
	persist_config off
	auto_https disable_redirects
	skip_install_trust
	servers {
		protocols h1 h2 h3
		strict_sni_host on
		timeouts {
			read_header 1m0s
			read_body_idle 1m0s
			write_idle 1m0s
			idle 5m0s
		}
		max_header_size 16384
	}
	order starshift before reverse_proxy
	starshift {
		line 1
	}
}
import /etc/caddy/gen/42/sites/*.caddy
:80 {
	respond 421
}
```

```
# starshift generation 42; shop production
http://shop.example.com:80 {
	handle {
		starshift shop-production web
		reverse_proxy {starshift.upstream}:8080 {
			lb_try_duration 5s
			transport http {
				dial_timeout 3s
			}
		}
	}
}
```

1. The main file imports the site files of its own generation by absolute path, so the content of `live.caddy` fixes every file of the configuration that Caddy reads. A glob without a match is accepted (F-337).
2. A generation names no container. The handler of a route names its service to the switch module with the directive `starshift`, by the two parts `<project>-<environment>` and `<service>`, and the forwarding takes the upstream alias from the placeholder that the module sets for the request (F-316, F-901) and the port from the configuration. The placeholder is `{starshift.upstream}`. The main file gives the directive its place with the global option `order`, directly before the forwarding (F-893), and names the line of the interface that it expects of the module with the global option `starshift { line <n> }`, which the module requires: a module of another line rejects the configuration, and a configuration without the option is rejected as well. The directory of the pointer files is `/etc/caddy/upstreams` unless that option names another, and one process uses one directory. Generated files contain no environment placeholder, which the adapting process would resolve (F-626).
3. No generation has an `admin` section: the admin endpoint stays on the loopback address of the container (F-329), and no reload moves it. With `persist_config off` and without `--resume`, no saved configuration replaces the file (F-330).
4. What else the main file and a site file hold follows from the requirements: redirects are written for exactly the configured host names, so the automatic ones are off (TLS-014); the root certificate of the internal certificate authority is installed into no trust store (TLS-012); the protocols of a server are those of the setting `http3` (ING-029); a request over HTTP for a host name that no route names is answered with status 421 by a last site that names no host, and one over HTTPS whose `Host` header differs from the server name of its connection by the server option `strict_sni_host` (ING-026, F-1004); the block of a host name holds one `handle` for each route, the longest path prefix first, and the answer 404 where no route without paths exists (ING-022); the forwarding names one upstream, begins new attempts for `5s`, and has no load balancing and no health check (ING-023). The site address names the protocol and the port of the container, `http://<host>:80` or `https://<host>:443`. A host name of the TLS mode auto names the ACME issuer in its block, `tls { issuer acme }`, so that the certificate authority is Let's Encrypt alone, without the second issuer that Caddy adds by default (TLS-003, F-1154); one of the mode internal names `tls internal`. No configuration key names another authority yet (TLS-004). A test of the command names its ACME test server through a hook of the invocation, which the main file writes as the global options `acme_ca` and `acme_ca_root`, and which the issuer of every such block takes (F-1154). Where `access_log` of `settings.json` is `true` and the access log of the host name is not off, every block of the host name begins with a directive `log` that writes JSON to the standard error stream with the filter that deletes `request>headers` and `resp_headers`, masks `request>remote_ip` and `request>client_ip` with `ip_mask` (`ipv4 24`, `ipv6 48`) and removes the query of `request>uri` with `regexp` where the host name asks for it, and every handler appends `project`, `environment` and `service` with `log_append`, and the named headers as `request_header.<name>` from `{http.request.header.<name>}` and `response_header.<name>` from `{http.reverse_proxy.header.<name>}` (TLS-028, TLS-029, F-1152). The last site, which answers 421, writes none. The generated text validates with the Caddy of the image and runs under the settings of the ingress container (F-1000).
5. A pointer file holds the upstream alias of one container, never a container name, because a name of more than 63 characters cannot be resolved (F-728): `<service>-<release>-<suffix>` for an application container, `<service>-<suffix>` for a stateful one ([design.md](design.md), R3, step 1). The module forms the path of a pointer file from the two parts of the directive, below `/etc/caddy/upstreams/`, and refuses a part with a path separator or a dot at its start. A file without the final line feed counts as damaged, so a file that was cut short is recognised. The module accepts only a host name of at most 253 characters and reads at most 256 bytes.

`settings.json`:

```json
{"format": 1, "image": "ghcr.io/brmnl/starshift-ingress@sha256:...", "image_setting": null, "image_line": 1, "image_replaced": null,
 "publish": true, "http_port": 80, "https_port": 443, "http3": true, "bind": "public", "addresses": ["0.0.0.0", "::"], "ipv6": true,
 "stop_timeout": "30s", "mem_limit": 0, "log_level": "info", "log_max_size": 20971520, "log_max_files": 5, "access_log": true,
 "client_limits": {"read_header": "1m0s", "read_body_idle": "1m0s", "write_idle": "1m0s", "idle": "5m0s", "max_header_size": 16384}, "operation": "..."}
```

`access_log` is the setting `ingress.access_log` (TLS-028); a file without the member, as an earlier version wrote it, means `true`. `client_limits` holds the timeouts and the limit for clients (TLS-024), with `0s` for a limit that is turned off; a file without the member means the defaults. `image` is the recorded digest of the image: every creation and replacement of the ingress container uses it (section 7.6). `image_setting` is the value of `ingress.image` that fixed the image, or `null` where the image follows the line, which `image_line` then names. `image_replaced` is the reference of the image that the last upgrade replaced, or `null`. `addresses` holds the addresses of the server that the ports are bound to, as `bind` gave them on the server when the ingress was created, and `ipv6` states whether the server had IPv6 then (NET-006, NET-027): the container is created from the file alone. The settings that a later part of the work applies get members of their own when it is built.

Site record. Together with the pointer files, its entries define the current container of every service with a route ([design.md](design.md), section 4.2):

```json
{"format": 1, "project": "shop", "environment": "production", "operation": "...", "network": "shop-production-ingress",
 "services": {"web": {
   "upstream": {"port": 8080},
   "replacing": false, "stopped": false, "maintenance": null,
   "routes": [{"hosts": ["shop.example.com"], "paths": [], "strip_prefix": false, "port": 8080, "tls": "off", "redirect_to_https": false,
               "connect_timeout": "3s", "response_header_timeout": "0s", "snippets": [], "files": [],
               "access_log": {"off": false, "request_headers": [], "response_headers": [], "mask_client_address": false, "redact_query": false}}]}},
 "sha256": "..."}
```

An entry names no container. The container is the one whose upstream alias the pointer file of the service holds, and `upstream` is `null` while the service has no current container. Every route states the port that it forwards to; `upstream` holds the port of the first route. `sha256` is the digest of the site file that was generated from the record, so a site file and a record that do not agree are recognised (section 10).

Marker `activation.json`:

```json
{"format": 1, "operation": "...", "kind": "reload", "generation": 42, "previous": 41, "state": "started", "written": "..."}
```

`state` is `started` (a reload of `generation` may have been requested, `kind` `reload`, or the container is being created or replaced, `kind` `container`, or a disconnect may have been requested, `kind` `disconnect`, and the outcome was not recorded), `done` (`generation` is live) or `rejected` (`previous` is live).

## 3. Requests to the ingress container

| Request | Lasting effect | Used |
|---|---|---|
| Exec `caddy reload --config /etc/caddy/gen/<n>/Caddyfile --adapter caddyfile` | Loads generation `n`, possibly after its client is gone | Only while the marker is `started` |
| Exec `caddy adapt` | None: it converts and reports errors without provisioning (F-335) | Step A6 |
| Exec `cmp`, `sync` with operands | None that can harm when it runs late | Section 6 |
| Exec `wget` of the request "load" of the switch module for one service, at `http://127.0.0.1:2019` | The module reads the pointer file of the service and makes its content the current target. A "load" that runs late reads the file as it then is | Sections 4.1 and 4.4 |
| Exec `wget` of the requests "idle" and "state" of the switch module, at the same address | None | Sections 4.4, 7.6 and 8 |
| Exec `caddy starshift-probe` with the upstream alias of a new container and a port of it: one HTTP request, or with `--connect` one TCP connection | None in the ingress: the request is a probe of the readiness check (ING-031), and it passes through no route | [design.md](design.md), rule R3, step 5 |
| Exec `caddy version` | None | Section 7.6 |
| Archive upload | A new file under a new identifier | Section 6 |
| Network connect | An attachment | Section 7.5 |
| Network disconnect | Detaches the container, possibly after its client is gone (F-519) | Only while the marker is `started` (section 7.5) |

The request to the admin endpoint names the address `127.0.0.1`, never the name `localhost`: in the container the name also stands for the IPv6 loopback address, the endpoint listens on one address only, and `wget` tries one address (F-884). Every request names the container by identifier (R1). The exit status of an exec is read from its inspection after the stream ended (F-662). If it cannot be read, for example because the record went with the container (F-663), the outcome is unknown.

`wget` is the one of BusyBox, which the image holds (F-691). It ends with the status 1 for a response that is an error, and it then names the status of the response on its standard error; with its option `-S` it writes the status line of every response there. `starshift` reads the status of an answer of the switch module from the first such line (F-1002). The read timeout of `wget` is given in whole seconds, and the deadline of the exec bounds the request beside it.

After an activation that adds a host name of the mode auto, the run waits up to `60s` for its certificate (TLS-005): `caddy starshift-probe --address 127.0.0.1:443 --certificate <host> [--root <file>]` makes one TLS handshake with the HTTPS port of the ingress in its container for the host name, with the verification of the Go library and the host name as the server name, and writes `{"line":1,"certificate":true|false}`, with the expiry where true and the reason of the failed handshake where false. The certificate is held where its chain leads to a root certificate of the system of the container, the bundle of the package `ca-certificates` of the ingress image (F-1155), it names the host name and it is valid now. `--root` names a PEM file whose root certificates the check trusts as well; a file that cannot be read or holds no certificate is an argument that is not accepted. `starshift` gives it only where a test names its ACME test server through the hook `acme` of the invocation with a root file, the file of `acme_ca_root`, which then also holds the root of the certificates that the test server issues (F-1153). Without it a certificate from a public certificate authority is held and no other. A host name that is still pending gives the warning `tls.certificate_pending` with at most 3 errors of the issuance for it from the log of the ingress container.

The probe is no request of `wget`, which follows every redirect and has no option against it (F-1002). It is the subcommand `starshift-probe` that the switch module registers with the command of Caddy, so every image of line 1 holds it (F-1151): `caddy starshift-probe --address <alias>:<port> --method GET|HEAD --path <path> [--header "<name>: <value>"]... --timeout <duration>` sends one request with the client of the Go library, without a proxy and without a kept connection, never follows a redirect and reads no body; a header `Host` sets the host of the request. `--connect` in place of the method and the path opens one TCP connection and closes it. The subcommand writes one line of JSON, `{"line":1,"status":<status>}` with the status of the first response or `0` and `error` where none arrived, or `{"line":1,"connected":true|false}`, and ends with the status 0 whenever the check was made; arguments that it does not accept end it with the status 2 before anything is sent. `--timeout` bounds the whole check, at most `60s`, and the deadline of the exec bounds it beside that.

### 3.1 The switch module

The module is compiled into the program of Caddy (F-361). Caddy is neither changed nor forked. Its interface is stated in the comment of the package `caddy/trafficswitch`, which is the reference where this section says less. The module has two parts.

**The handler** stands in every route that forwards, directly before the forwarding. For each request it does three things.

1. It admits the request: in one short critical section it reads the current target of the service and adds one lease to it. A switch uses the same critical section. Every request is therefore admitted either before a switch or after it, and never to a target that is no longer current.
2. It hands the forwarding the upstream alias of that target, as a value that is fixed for the request. Every attempt to open a connection uses it (F-901). A request never moves to another container: when its container is gone, it ends with status 502 after the time of ING-023.
3. It releases the lease when the rest of the route has returned: after the response was passed on to its last byte, after an upgraded connection has closed, after the forwarding gave up, or when the client left. The release is a deferred step, so it also runs when the forwarding leaves by a panic (F-901).

A **target** is one container of a service as the module knows it: its upstream alias and an identity that the module gives it. The identity is a value that is drawn when the table gains its first service, and a number that counts the switches of the whole process: a service that left the table and returned can then never give an identity a second time.

**The requests on the administration endpoint**, which `starshift` sends by exec as the table above states:

| Request | Effect | Answer |
|---|---|---|
| "load" for one service | The module reads the pointer file of the service and makes its content the current target. Loads of one service run one after the other | The current target, the target that this load replaced, or none where it changed nothing, and every former target that still has a lease (`draining`), each with its identity and its number of leases; the version and the line of the module. Status 422 and no change when the file is missing or damaged. Status 404 with the code `service_unknown` for a service that no loaded configuration names, which a run reads as "nothing to drain" |
| "idle" for one target, by its identity, with a wait of at most `5s` | None | Whether a lease on the target is left, and how many. With a wait, the answer comes when the last lease ends or when the wait is over. An identity of an earlier process, and a service that is not in the table, are answered as idle |
| "state" | None | For every service: the pointer file, the current target, the targets that still have leases, and the last fault. The version and the line of the module |

**The table.** The targets and their leases are kept in the memory of the process, outside any one configuration, so a reload of the configuration keeps them (F-894, F-901). A service stays in the table while a configuration names it or a request holds a lease on one of its targets. The module reads nothing for a request.

**When the module reads a pointer file:** when the ingress starts, when it loads a configuration, and on the request "load". It never watches a file. The switch is therefore a synchronous act with a confirmation.

| Situation | Behaviour |
|---|---|
| Start of the ingress container | Every pointer file of a service that the configuration names is read. Routes forward as the files say, without `starshift` being run. The table starts empty: the connections of the earlier process ended with it |
| Reload of the configuration | The table, the leases and a pending "idle" outlast it. Every pointer file is read again, which changes nothing when no file changed |
| A pointer file is missing or damaged, in a running ingress | Nothing changes. Requests go to the last target that was read with success. "load" answers 422, and the fault appears in the log and in "state" |
| The same, at the start of the ingress | The routes of that service answer 503 until a file is read with success. Other services are not affected |

At a reload Caddy shuts the earlier administration server down and logs an error when a request is still open after 10 seconds (F-895, F-903). The module accepts a wait of at most `5s`, and `starshift` repeats the question, so no request to the module lasts longer than that limit.

| Extension point of Caddy | Used for | How stable it is stated to be |
|---|---|---|
| A handler of the namespace `http.handlers` | Admission and lease | Listed without an experimental mark (F-892) |
| Routes of the namespace `admin.api` | "load", "idle", "state" | Listed without an experimental mark (F-892, F-895) |
| The module lifecycle and `caddy.UsagePool` | The table that outlasts a reload | Documented for this purpose, without a mark (F-894) |
| A value set in the replacer of the request, read by a placeholder in the upstream address | Hands the forwarding the alias of the lease | Placeholders in upstream addresses are documented (F-316, F-326). The namespace of dynamic upstreams is marked experimental (F-892) and is not used |
| A Caddyfile directive, registered with `RegisterHandlerDirective` | The line of the generated configuration that names the service | No mark. The function that gives a directive a default place in the order is marked experimental (F-893) and is not used: the generated configuration states the order itself |

No statement was found that the Go interfaces of Caddy stay compatible within a major version (F-896). The image pipeline answers this: an update of Caddy that breaks the module fails the build or a test, and nothing is published (section 7.6).

## 4. Activation

Every change of the ingress configuration, by any command, is one activation under the server-wide lock. A traffic switch is no activation: it is an operation of its own (4.4), which writes no generation and no marker and loads no configuration.

| Change | Made by |
|---|---|
| The container of a service is replaced with overlap, and its entry forwards before and after | A traffic switch (4.4) |
| The first deployment of a service; an added or removed route; a changed host name, TLS setting or supplied certificate; maintenance mode; a service that is stopped, started or replaced stop-first, and the update of a stateful service; the settings of the shared ingress | An activation (4.2), with the losses of a reload that the top of this document states |

The ingress is behind one internal interface of the engine. Its operations are: settle and read the entries and the pointer files of a project and environment (4.1), attach the ingress to an ingress network (7.5), activate changed entries (4.2), switch a service to a container (4.4), and drain a container (section 8). The procedures of [design.md](design.md) reach the ingress through these operations only, so the mechanism behind them can be replaced without changing its callers.

### 4.1 Settling on obtaining the lock

Every operation that obtains the server-wide lock does this first, in this order:

1. A container named `starshift-ingress-helper` with its label and without a label of a project or environment is removed with force (section 6). A container that fails one of these checks, for example one that has the label from its image, is never removed; one that holds the name is the finding `name.collision`.
2. **Not installed:** if neither `live.caddy` nor a marker exists (nothing was installed), or the marker is `started` with `previous` `null` (a first creation that did not end), nothing is settled. A `live.caddy` that is missing on an existing installation is not this case: section 10 applies. An operation that needs the ingress, and `ingress setup`, create it from step 1 of section 7.2; any other operation proceeds without it.
3. **`ingress setup`** on an installed ingress does not settle either: its own steps (section 7.3) write the settings and the marker new and include the forced removal.
4. **Otherwise**, if the marker is `started` or unreadable, the ingress container is replaced (section 4.3).
5. A project operation that needs the ingress and finds the container absent or not running is refused before any change (`ing.not_running`, exit class 4) and names `ingress setup`.
6. A traffic switch leaves nothing to settle, because no marker is written for one. Instead, an operation that handles a service whose entry forwards sends "load" for it and reads the answer before it clears, drains or retires a container of that service. The module then forwards as the pointer file says, also after a run that died between the rename of the file and its own "load". The answer lists the target that this "load" replaced and every former target of the service that still has a lease, each with its identity, so a run after an interruption finds the identity of the former container also where its own "load" replaced nothing. An answer that the module knows no such service means that nothing is to drain.
7. **`prune`** settles nothing. While a marker is `started` or unreadable it leaves every container of the services with a route in place and names `recover`. Otherwise it takes the server-wide lock only to send "load" for a service of which it clears a leftover. An ingress whose container is absent or has ended forwards nothing, so nothing is sent to it, and the pointer file alone decides.

### 4.2 Sequence

| Step | Action |
|---|---|
| A1 | Settle (4.1). |
| A2 | Compute generation `n`: a copy of the live generation in which only the files of this operation are replaced. If nothing differs, the activation ends here. A host name of another site record refuses it. |
| A3 | Deliver the files that `n` names and the live generation does not (section 6). For every service whose entry gains its `upstream` in `n`, write the pointer file that names its container, durably (4.4, step S1). |
| A4 | Attach the ingress container to an ingress network that `n` names and the container lacks (section 7.5). |
| A5 | Write `gen/<n>/` durably; the directory `gen/` is flushed after the new entry. |
| A6 | Run `caddy adapt` on the main file of `n` by exec. On an error the directory is deleted and the activation fails with nothing changed. |
| A7 | Read the start time of the ingress container (F-121). Write the marker: `started`, `kind` `reload`, `generation` `n`, `previous` the live generation. |
| A8 | Run the reload of section 3 by exec and wait for its exit status, at most `60s`. |
| A9 | Record the outcome (table below). |
| A10 | Delete the files of the generation that left the 5 kept ones below the live one, and the files of a generation that was rejected. If the marker is `done`, remove the delivered files that no kept generation names (section 6). No fixed script removes a directory, so the empty directory of a deleted generation stays, and the number of the next generation is still the highest number present plus 1. |

| Seen in A8 | Meaning | A9 |
|---|---|---|
| Exit status 0 | The instance runs `n`: the command returns after the load completed (F-683, F-616) | `live.caddy` is replaced by a copy of the main file of `n`: the durable point at which an entry gains or loses its `upstream`, and with it a current container ([design.md](design.md), section 4.2). The module read the pointer files when it loaded `n`. Then the container is inspected: same identifier, running, start time of A7: marker `done`. Otherwise unknown, because a container that restarted in between runs the previous generation. |
| Exit status 1 with the message that the instance answered with an error status (F-684) | The instance refused `n` and keeps the previous configuration (F-687) | Marker `rejected`. `live.caddy` was not touched; what is served is unchanged. |
| Anything else | Unknown: every failure has exit status 1 (F-683), and a request that broke off may still be loaded | Replacement (4.3) at once, if the operation still holds its locks. The live generation afterwards decides: `n`, done; otherwise failed. |

The calling procedure continues only after A9: no container is drained, retired or removed while the marker is `started`.

### 4.3 Replacement of the ingress container

Used by the settling, by an unknown outcome and, from step C3, by section 7.

| Step | Action |
|---|---|
| C1 | If the marker is not `started`, or is unreadable, write it: `started`, `kind` `container`, `generation` and `previous` the live generation, as `live.caddy` names it. If `live.caddy` or the `settings.json` of the live generation cannot be read, the replacement ends here with `not running`; `ingress setup` repairs (section 10). |
| C2 | Remove with force every container named `starshift-ingress` that carries the label, by identifier, until the daemon confirms (F-658). No reload of an earlier holder can run or start afterwards (section 1). |
| C3 | Create the container from `settings.json` of the live generation, with the edge network and every ingress network on the server (section 7.1, F-175), and start it. The ingress networks are observed, not read from the site records, so a network that was attached before the first route of its project was activated is attached again. |
| C4 | Check: the container runs; after `5s` its start time is unchanged (F-121); its port bindings equal those that `settings.json` defines; the reload of section 3 for the live generation returns 0, tried for at most `30s`. An unchanged configuration is answered with success (F-683), so status 0 shows that Caddy runs the live generation. |
| C5 | If C4 fails and `previous` of the marker is another generation: the container is removed with force, `live.caddy` is replaced by the main file of `previous`, and C3 and C4 run once more. |
| C6 | Marker: `done` if the live generation is `generation`, otherwise `rejected`. If the last check failed, the marker stays `started` and the ingress is `not running`. |

A project operation that finds `not running` changes nothing further on the server (exit class 5 if it changed anything before, otherwise 4) and names `ingress setup`.

A new ingress container reads every pointer file when it starts (section 3.1), so it forwards as the files say. Its table of leases is empty.

### 4.4 The traffic switch

For a service whose entry forwards and whose new container has passed readiness, under the lock of the project and the server-wide lock, after the settling of 4.1:

| Step | Action |
|---|---|
| S1 | Replace the pointer file of the service by one that names the new container: the content is written to a new file beside it, flushed, and renamed over it, and the directory is flushed ([design.md](design.md), section 3.2). This is the one durable write at which the current container changes. A failure before the rename leaves the old container current, and the switch has failed. |
| S2 | Send "load" for the service and read the answer. The switch is complete when the answer names the new container as the current target, and its time is reported. An answer that does not come is asked for again, for at most `60s`. |
| S3 | Drain the target that "load" named as replaced (section 8). |
| S4 | The caller retires the old container ([design.md](design.md), R4). |

1. No marker is written and nothing is settled afterwards: the pointer file states the current container at every moment, and a repeated "load" changes nothing where the module had already read the file.
2. When S2 gets no confirmation within `60s`, nothing is stopped: the pointer file names the new container, which is current, and both containers keep running. The run ends for this server with the outcome `unknown` (exit class 5), and the next run that handles the service starts with the "load" of 4.1, step 6.
3. A change of the entry of the same service by the same release, such as a changed route, is made by an activation before S1. A rejected activation therefore leaves the old container current and serving, and the new container is cleared. Between that activation and S2 the old container serves under the changed entry.
4. A service whose entry does not forward, because it is in maintenance or stopped on purpose, has no directive in its handler and need not be in the table of the module. Its container is replaced by S1 alone: the module reads the pointer file with the activation that makes the routes forward again. The former container is drained as section 8 states.
5. Services that are replaced at the same time on a server each have their own switch, one after the other under the server-wide lock.
6. The request "load" took 70 to 100 ms in the trial, nearly all of it the start of a process in the ingress container (F-899).

## 5. What the next holder finds after an interruption

| The holder died | Left on the server | The next holder of the server-wide lock |
|---|---|---|
| Before A7 | Perhaps delivered files and a directory that nothing names; perhaps an attachment | Nothing to settle. Its own A10 deletes them. |
| From A7 until `live.caddy` was replaced | Marker `started`; `live.caddy` names `previous`. Caddy runs `previous` or `n`; a reload may run or start. | Replacement from `previous`; marker `rejected`. The container that the dead run created is not current; the next run of its project clears it. |
| After `live.caddy` was replaced, marker still `started` | `live.caddy` names `n`. Caddy runs `n`, or `previous` if the container restarted in between. | Replacement from `n`; marker `done`. The new container is current; the former one is a leftover. |
| After the marker was written | Marker `done` or `rejected` | Nothing |
| In a traffic switch, between the rename of the pointer file and the answer to "load" (4.4) | No marker. The pointer file names the new container, which is current. The module forwards to the old container or to the new one; both run and both passed readiness. | Nothing to settle, and no replacement of the ingress container. The next run that handles the service sends "load" (4.1, step 6), drains the former container and retires it. A restart or a reload of the ingress in between has the effect of "load". |
| In a traffic switch, after "load" was answered | No marker. The new container current and serving; the former one running, with or without leases | The same: "load" changes nothing and lists the former target while it has a lease, and the former container is drained by that answer and retired. |
| In a replacement of the container (4.3, 7.3), or after a disconnect was requested (7.5) | Marker `started`; the container absent, created, running or losing an attachment; `live.caddy` names the generation to start from | Replacement, with the fallback of C5. The new container is attached to every ingress network that exists on the server (C3), also to one whose disconnect was interrupted; `remove`, run again, detaches it and removes the network. |
| In a first creation (7.2) | Marker `started` with `previous` `null`; `live.caddy` present or not; perhaps a container | Not installed: the creation starts from its step 1 |

Until then the ingress serves a complete generation, and every pointer file names a container that has passed readiness.

## 6. Delivered files

Certificates, credentials and password hashes are files in the volume `starshift-ingress-data` under `/data/starshift/`. A file is written once and never changed.

Delivery, in step A3:

1. For content that the live generation already names a file for: `cmp`, run by exec with the content on its standard input, compares both. Equal: the identifier is kept.
2. Otherwise the content is uploaded under a new random identifier, never a derived one, as a tar archive (F-080) into the running container (F-070). A late upload of an earlier attempt therefore never writes a file that a generation names.
3. `sync` with the new files and their directory as operands is run by exec.
4. `cmp` compares each new file with its content. A difference fails the activation before A5.

The official image provides `cmp`, a `sync` with operands and `wget` through BusyBox (F-691), and the image of the project is built on the same base (section 7.6). No digest of a secret value is stored.

Removal, in step A10, by a helper container, so that the deletion is fenced like every container: name `starshift-ingress-helper`, label `dev.starshift.component=ingress-helper`, the image of the ingress, the volume `starshift-ingress-data`, no network, restart policy `no`, and one fixed command `rm -f --` with the listed paths below `/data/starshift/`. It is created, started, waited for at most `30s`, and removed with force whatever the wait returned. Every holder of the server-wide lock removes a container of this name first (4.1); a start that arrives later fails (F-534). A file is listed only while no kept generation names it and only after an activation that ended `done`. The next A10 lists again.

## 7. The ingress container

### 7.1 Definition

Derived from `settings.json` of the live generation, from the constants of the release and, for the ingress networks, from what exists on the server; from nothing else.

| Property | Value |
|---|---|
| Image | The reference `image` of `settings.json`, which holds a digest. No creation and no replacement asks a registry which image a tag names (section 7.6). |
| Name, label | `starshift-ingress`; `dev.starshift.component=ingress` |
| Command | `caddy run --config /etc/caddy/live.caddy --adapter caddyfile`, in place of the command of the image (F-689) |
| Mounts | The directory `ingress/`, read-only, at `/etc/caddy`; the volumes `starshift-ingress-data` at `/data` and `starshift-ingress-config` at `/config` (F-296). The directory is mounted, not the file, so that a restarted container reads the `live.caddy` that was renamed into place (F-703). The pointer files lie below the same directory, so the module reads them at `/etc/caddy/upstreams/` and cannot write them. |
| Networks | `starshift-edge` with the highest gateway priority, and the ingress network of every project and environment that `starshift` manages on the server, whether a site record of the live generation names it or not. They are found by label: a network that carries the labels of a project and environment, which are fixed for its life (F-113), has the name of the ingress network formed from the label values, and is internal. A network without the labels, or one that is not internal, is never attached. These networks are internal (F-183), so the default route and the port bindings stay on the edge network (F-681). |
| Temporary file system | One at `/tmp`, read and write, because the root file system is read-only (ING-006) |
| Safety settings | Those of ING-008, which are constants of the release and not configurable: the user and group, no capability, no new privileges, the read-only root file system, the process limit and the kernel settings of the network namespace; the memory limit is the one setting among them that `settings.json` holds |
| Restart policy | `unless-stopped` |

`starshift` starts an ingress container once. One that stopped is replaced.

### 7.2 Creation

The ingress is not installed in the two cases of section 4.1, step 2. The first operation that needs it, or `ingress setup`, creates it under the server-wide lock, always from step 1:

1. Whatever exists below `ingress/`, and a container named `starshift-ingress` with the label, is left from an earlier attempt and is removed. The edge network and the volumes are created where missing; an existing network name answers 409 (F-677) and an existing volume is returned (F-667), so the labels are checked; a container, network or volume that has a needed name but not the ingress label is `name.collision`. The digest of the image was established in the preflight phase (section 7.6), and the image is pulled by that digest.
2. The first generation is written, under the highest number present plus 1, which is 1 on a server that never had an ingress: a main file with the settings that need no delivered file, no site file, and a `settings.json` that records the digest. The marker is written: `started`, `kind` `container`, that generation, `previous` `null`. `live.caddy` is written.
3. Steps C3 and C4, then marker `done`. If the check fails, the container is removed with force and `live.caddy` is deleted.

Settings that name delivered files, and the site file of the caller, follow by an ordinary activation.

### 7.3 `ingress setup` and `ingress upgrade`

A replacement is needed when the image, the published ports or the bind address change, or when the container does not run. `ingress setup` keeps the recorded image. `ingress upgrade` establishes its target once, before it takes a lock (section 7.6), and writes the new digest and the replaced reference into the `settings.json` of generation `n`. Under the server-wide lock for the whole command:

1. Remove the helper container (4.1, step 1). Pull the target image by its digest where the server does not hold it. The live generation is the one that `live.caddy` names or, if that cannot be read, the one that the marker names (section 10).
2. Write generation `n`: the site files of the live generation, with the main file and `settings.json` from the configuration, so that neither is read from the live generation. A helper container of the target image, as in section 6 but with `ingress/` mounted read-only and the command `caddy adapt` for the main file of `n`, is run and removed with force. On an error the directory is deleted and nothing has changed. Without a change of settings, and with a readable live generation, no generation is written.
3. Write the marker: `started`, `kind` `container`, `generation` `n`, `previous` the live generation. Replace `live.caddy` by the main file of `n`. If the marker was `started` or unreadable before, step 4 is the forced removal of C2 instead of the retirement.
4. Retire the old container ([design.md](design.md), R4, steps 2 to 5). Caddy leaves gracefully on its stop signal (F-300) and has no finite grace period (F-301), so the stop timeout bounds it.
5. Steps C3 to C6. After the fallback of C5 the command has failed (exit class 1); with `not running`, exit class 5.

Nothing listens between step 4 and the start. Other settings and new delivered files are then changed by an ordinary activation, so a replacement never names a file that was not delivered.

### 7.4 Removal

`ingress remove` is refused while the live generation has a site record. Otherwise the container is retired; the marker and then `live.caddy` are deleted durably, after which the ingress is not installed; the edge network and the other files below `ingress/` are removed. The volumes stay. After an interruption the command is run again, or step 1 of section 7.2 removes the rest.

### 7.5 Attachment to ingress networks

1. The ingress container is attached to the ingress network of a project and environment before the first readiness check of a service with a route, and stays attached while that network exists.
2. The connect request names container and network by identifier and gives no gateway priority. It leaves the other endpoints untouched and moves the default route and the port bindings only if the new endpoint becomes the gateway (F-681), which an internal network without priority does not.
3. After the request, answered or not (F-518), `starshift` inspects the container. An existing attachment is answered 403 (F-679); the inspection decides in every case. A failed connect is repeated after the inspection, because the stored settings after a failure differ between engine versions (F-682). A network that is not internal is refused.
4. Only `remove` in the project scope detaches, under the server-wide lock, after the activation that removed the site record. It writes the marker (`started`, `kind` `disconnect`, `generation` and `previous` the live generation), sends the disconnect request (F-519; 500 when not attached, F-680), inspects the container, and writes the marker `done` when the attachment is gone. Then it removes the network, which the daemon refuses while an endpoint is attached (F-678). A disconnect that is not confirmed leaves the marker `started`: the next holder replaces the ingress container before its attachments are used, and a late disconnect then names a container that is gone. The new container is attached to the network while it exists (C3); `remove`, run again, detaches it and removes the network.

### 7.6 The image

**Content.** The image of the project is `ghcr.io/brmnl/starshift-ingress`: Caddy at one exact version, built from its source with the switch module at one exact version, and nothing else in the first release. The program holds the Go modules of the Caddy version, at the versions that this version requires, and the switch module (F-902). Public images of that registry are pulled without an account (F-905).

**Build.** The image is made of four inputs and nothing else: the source of Caddy, which the module files in the folder `caddy/` name and record by the checksum of every module (F-890); the image of the Go toolchain and the image of Alpine, the base of the official image (F-891), both by digest; and the switch module. No package is installed: the Alpine image holds the bundle of certificate authorities (F-1260), the ingress serves no files and needs no table of media types, and the busybox of the base holds the programs of section 6. Nothing is downloaded during the build beyond the modules that `go.sum` records. The image is built for `linux/amd64` and `linux/arm64`, and the final stage runs no command, so one build machine builds both platforms without emulation. The build is reproducible: `SOURCE_DATE_EPOCH` is the release time of the Caddy version at the module proxy of Go (F-1261), BuildKit rewrites the times of the files to it, the program is built with `-trimpath` and `-buildvcs=false`, and the labels follow from the inputs; BuildKit is an input as well. The bytes of the layers depend on the version of BuildKit that writes them (F-1262, F-1263), so `build.sh` does not use the BuildKit of the Docker Engine: it creates a builder of the driver `docker-container` from the image that `caddy/buildkit.Dockerfile` names by tag and digest, builds, and removes the builder. A build machine with another Docker Engine then gives the same digests (F-1267). Dependabot proposes a new BuildKit in that file, and the update passes G2, G6 and G7 like an update of a base image. One file states the Caddy version, and the build does not wait for the official image of a new release. The image holds one program: the build fails when the compressed image is more than 10 % larger than the official image of the same Caddy version (F-902). The program carries no file capability: the ingress container binds its ports through a kernel setting and runs without capabilities (ING-008), so the capability that the official image sets on its program is not needed (F-297).

**Tags.** The line tag `line-<n>` names the newest published image of a line that is not withdrawn. The precise tag, such as `2.11.9-1.0.0-20270104T0915Z`, holds the Caddy version, the version of the module and the time of the commit that last changed what the image is built from; it is never moved and never deleted. The first number of the version of the module is its line. The registry offers no tags that cannot be moved (F-285, F-905), so a server never runs from a tag: it runs from the recorded digest.

**The digest of a server.** `starshift` holds the lines that it supports and no version and no digest of an image.

| Occasion | What happens |
|---|---|
| An ingress is created, or `ingress upgrade` runs, and the configuration fixes no image | In the preflight phase `starshift` asks the Docker Engine of one server which digest the tag of the highest supported line names. The Engine asks the registry and pulls nothing (F-912). The same digest is used on every server of the command. No answer is `ing.image_unresolved`, and nothing is created or replaced |
| The same, with a fixed image | A precise tag is resolved in the same way; a reference with a digest needs no question |
| After the question | Where `cosign` is found on the operator machine, `internal/cosign` reads its version (`cosign version --json`, F-1150) and then runs `cosign verify --certificate-identity <identity> --certificate-oidc-issuer <issuer> -- <repository>@sha256:<digest>`, which verifies the signature of the digest with the identity of the image workflow (F-465, F-466). The limit of `60s` covers both starts. A version older than 3.0.0, or one that is not stated, confirms nothing. The plan and the output state the result. Without `cosign` the image is used and stated as not verified. A signature that is not confirmed within `60s` refuses the image (`ing.image_signature_invalid`; F-467) |
| Then | The image is pulled by the digest, checked as ING-003 states, and the digest is written into `settings.json` before the container is created |
| Every later creation or replacement of the container, by any command | The recorded digest, without a question to a registry |
| `ingress status`, `server check`, `doctor --remote`, and the final report of `deploy` and `rollback`, on a server whose image follows the line | The same question, with a limit of `10s`. Another digest than the recorded one is the finding `ing.image_update_available`. A question without an answer reports nothing and fails nothing |

The checks of ING-003 find a missing module before an image is used: `caddy list-modules` must list the switch module, and the generated configuration, which names the line, must be accepted. Before them the labels of the image are read: one with a reserved label that the containers of the ingress do not set is refused, because each container created from it would inherit the label (SEC-022). The checks are made in helper containers of the image as section 6 describes them, without a network and without a volume of the ingress, one command in each: `caddy list-modules --versions`, whose lines state the two parts of the switch module and, as the version of every module of the Caddy distribution, the version of Caddy (F-1001); and `caddy validate` of the generated main file with one route, extracted into the container before its start, in which the module is provisioned and so states whether it accepts the line (F-1003). On a running ingress the Caddy version is read by `caddy version`, and the module and its line from the answer of "state"; an ingress that answers the request with status 404 holds no module. An image without the module, or with a module of a line that the build does not support, is refused (`ing.module_missing`, `ing.module_incompatible`). There is no second mechanism and no fallback to a reload.

**The image pipeline.** An update of Caddy, of a base image or of the toolchain is proposed by Dependabot daily, once the new version is 3 days old, and reaches the main branch only through the gates of DST-044. G1 to G3 run in `.github/workflows/dependabot-merge.yml` and decide the automatic merge: the origin of every commit (F-1259), the allowed changes as `imagepipeline pins` of the base branch checks them, and the age at the module proxy. G4 to G8 are jobs of `.github/workflows/ci.yml` and required checks of every pull request, through the job `required`: the signed official release of Caddy (F-1264), the comparison of the program with the official program module by module (F-1265), the digests of the base images at the registry (F-1266), the build on a runner of each architecture with equal digests, and the tests against that image. GitHub merges an update only when G1 to G8 have passed; a failed gate leaves it to a person and an issue names the gate. On the main branch the image pipeline builds the image again on a runner of each architecture and requires equal digests. Where the record that G7 kept for the pull request of the content names the tree of `caddy/` of the content, it confirms that its digests equal those of the record. Where the content is another tree, because a second change was merged before the first was published, or where no record is found, it passes G4 to G8 itself on its own image. It runs the tests of DST-044, the acceptance test of ING-036 among them, and publishes exactly those bytes. The record is only ever a reason to test less on the main branch: whatever is not found leaves the gates to the main branch, never an image without gates. A run that finds the image published does nothing. When the build or a test fails, nothing is published and no tag moves. A release of `starshift` builds no image.

**The workflow.** The image pipeline is `.github/workflows/ingress-image.yml`, with the scripts of `.github/ingress-image/` and the decisions of `internal/tools/imagepipeline`. Its jobs:

| Job | What it does |
|---|---|
| `tag` | For a tag `caddy/v<version>`: checks that it names a commit of the main branch whose switch module has that version, and starts a run of the main branch. The run of a tag signs nothing, because its identity names the tag and not the main branch (DST-043) |
| `plan` | Checks that the run is one of the main branch and that an active ruleset protects the tags `caddy/v*`. States the Caddy version, the version of the module, the commit that last changed what the image is built from, its time and the precise tag. An image is built only for a version of the module that its tag names, with the source of the module at that tag; without the tag the run waits and publishes nothing. It then asks the registry: a precise tag that exists with the version label of the content means published, one with another label fails the run, because a precise tag is never moved |
| `tested` | Finds the pull request of the commit of the content and the record `ingress-tested` that its gate G7 kept. `imagepipeline gates` compares the tree of the record with the tree of `caddy/` of the content and states where the gates pass: `pull-request` for the same tree in a well-formed record, `main` otherwise, also where no pull request, no successful run or no record is found |
| `build` | `build.sh` builds the image for both platforms as one OCI archive on a runner of the current Ubuntu LTS release of each architecture, `ubuntu-latest` and `ubuntu-26.04-arm` (F-1250, F-1251). The test jobs and `publish` use the archive of the runner of amd64 |
| `identical` | G7: the digests of both runners are equal; for `pull-request` they also equal the digests of the record |
| `official`, `base-images`, `checks` | Only for `main`: G4 and G5 as in `ci.yml`, G6 for every line `FROM` of both files, and `make check` on each architecture for G8. The checks of the image and the integration test of the ingress of G8 are part of `test`, and the full form of ING-036 in `acceptance` stands for its short form |
| `test` | Loads the archive and checks that the loaded image has the digest of the build. Runs the tests of the switch module with the race detector, compares the compressed size with the official image, runs `TestIngressImage`, and the integration test of the ingress of `starshift` at the main branch and, on amd64, at its newest release |
| `acceptance` | The full form of ING-036 against the loaded archive, on amd64 and arm64, over IPv4 and IPv6 |
| `publish` | After the gates passed, on the pull request or in the run, and every test passed: pushes the image index of the archive unchanged under the precise tag (F-218, F-225) and checks that the registry names the tested digest, signs the digest with `cosign` (the release binary of the version that the `Makefile` names, checked against `tools/cosign-checksums.txt`), attests the provenance and the bill of materials with `actions/attest`, checks that the image is readable without an account, and moves the tag of the line to the newest signed image of the line that `caddy/withdrawn-images.txt` does not name. The bill of materials is written by `imagepipeline sbom` from the build information of the published program. Each part is looked for before it is made, so a later run completes what an earlier run left undone |
| `vulnerabilities` | Once a day and on request: the vulnerability check of SEC-031 for the source at the commit that the provenance of the image of the line names, with the accepted findings of that commit |
| `report` | A failed job opens an issue, or adds to the open one, that names the event, the commit, the failed jobs and steps, and the run |

| Gate | Where | How |
|---|---|---|
| G1 Origin | `dependabot-merge.yml` | The author of the pull request is Dependabot and its head is a branch of the repository (conditions of the job); every commit has the author Dependabot, the committer GitHub (`web-flow`), a verified signature and one parent, as the API of the pull request states it (F-1259) |
| G2 Only allowed changes | `dependabot-merge.yml` | `imagepipeline pins` of the base branch against the commits of the pull request; the lines `FROM` of `caddy/Dockerfile` and of `caddy/buildkit.Dockerfile` may change only in tag and digest |
| G3 Age | `dependabot-merge.yml` | `imagepipeline age`: the time of the new Caddy version in the file `.info` of the module proxy is at least 72 hours old; Dependabot waits 3 days as well |
| G4 Authentic Caddy | `ci.yml`, job `G4 G5 official Caddy` | `official-caddy.sh`: `cosign verify-blob` of the checksum file with its certificate and signature, the identity of the release workflow of Caddy at the version tag, and `sha512sum` of the archive (F-1264) |
| G5 The same modules | the same job | `imagepipeline compare-programs` on the build information of both programs, and `go mod verify` and `sumcheck` for the module of `caddy/` |
| G6 Authentic base images | `ci.yml`, job `G6 base images` | `base-images.sh` for a pull request that changes the build file or `caddy/buildkit.Dockerfile`: the digest of the image index that Docker Hub answers for each tag, the image of BuildKit among them (F-1266) |
| G7 Identical build | `ci.yml`, jobs `G7 build` and `G7 identical build` | `build.sh` on `ubuntu-latest` and `ubuntu-26.04-arm`; the digests must be equal, and they are kept with the tree of `caddy/` as the artifact `ingress-tested` |
| G8 Tests | `ci.yml` | `make check` in the jobs `check`, `unit tests` and `long unit tests`, and the jobs `G8 ingress image` against the archive of G7 on each architecture |

Where no pull request tested the tree of the content, the jobs `official`, `base-images`, `checks`, `identical`, `test` and `acceptance` of `ingress-image.yml` hold G4 to G8 for the image of the main branch.

A merge that the token of a workflow makes may start no run for the event `push` (F-910); the daily run then builds the image.

**Withdrawal.** A pull request adds the precise tag of a faulty image to a list in the repository. The pipeline then moves the line tag back to the newest image that is not listed and never moves it to a listed image again. The precise tag stays, so a server that runs the image stays reproducible, and it receives the notice above.

## 8. Drain

After a traffic switch, after an activation that takes a container out of the routes, and for a former container that an interrupted run left, before that container is retired:

1. The target of the container is taken from the answer of "load" (4.1, step 6): the target that it replaced, or the one among the former targets with a lease, that carries the upstream alias of the container. A container that the module holds no target for has no lease.
2. The module is asked "idle" for that target, by its identity, with a wait of `5s`. The question is repeated.
3. The drain ends at the first answer that no lease is left, when the container no longer runs, or at the drain timeout. If no answer can be read, it lasts the full timeout.

The answer is exact. A request holds its lease from the admission, which stands before the forwarding, so a request whose body the forwarding still reads (F-628) is counted, and so is an upgraded connection until it closes (F-901). An open WebSocket connection or event stream of the replaced service therefore keeps the drain until its timeout. Requests still open at the timeout are cut.

After a restart or a replacement of the ingress container the table is empty: the identity of a target of the earlier process is answered as idle, and nothing needs to be drained, because the restart closed every connection.

At a reload that takes a container out of the routes, a request that the proxy accepted and the module has not yet admitted holds no lease and can fail ([design.md](design.md), section 11, limit 2).

## 9. Upstream and maintenance

`maintenance` of an entry is independent of `upstream` and `stopped`. `stopped` is `true` for a service that is stopped on purpose; its `upstream` then still names the kept container, which stays the current container ([design.md](design.md), section 5.6), but nothing is forwarded to it. The generated handler:

| `maintenance` | `upstream` and `stopped` | Handler |
|---|---|---|
| Set | Any | Status 503 with the message of `maintenance` |
| `null` | `upstream` set, `stopped` `false` | The snippets of the route, then the directive `starshift` for the service, then the forwarding to the upstream alias of the lease and the port of `upstream` |
| `null` | `upstream` `null`, or `stopped` `true` | Status 503 |

The admission stands directly before the forwarding. Operator-defined snippets stand before it, and so would a later web application firewall, whose handler is placed first by the global option `order` (F-898): a request that an earlier handler refuses is never admitted and holds no lease. Operator-defined text may not use the directive `starshift` or give it an order (ING-013).

`maintenance on` and `off` change `maintenance` only; `maintenance off` for a service that is stopped or has no upstream leaves status 503. A replacement with overlap changes no entry: it replaces the pointer file (4.4). A stop-first replacement, `service stop` and `service start` change `upstream`, `replacing` and `stopped` only; a service in maintenance is replaced as usual and stays in maintenance. Route definitions stay in the entry whatever these fields say, so the host names keep their certificates.

## 10. Unreadable files

| File | Effect | Repair |
|---|---|---|
| `activation.json` | Counts as `started` | The replacement of section 4.3 by the next holder, which writes it new from `live.caddy` (step C1) |
| `live.caddy`, unreadable or missing on an existing installation; marker readable | Project operations are refused (`ing.not_running`) | `ingress setup` writes it from the generation that the marker names (`generation` if `done`, otherwise `previous`) and replaces the container. A marker that is `started` with `previous` `null` is a first creation: section 4.1, step 2. |
| `live.caddy` and the marker | `ingress setup` refuses and lists the generations | The operator copies the main file of the chosen generation to `live.caddy`, then runs `ingress setup` |
| `settings.json` of the live generation | The container cannot be created; a settling ends with `not running` | `ingress setup` writes a new generation with the settings of the configuration before it removes the container (7.3) |
| Site file or site record of the live generation (`sha256` does not match) | As a missing service record ([design.md](design.md), section 3.4) | `deploy`, `rollback` or `recover` of that project, after its confirmation, activates a generation in which both are written new and every entry carries the mark, then continues as [design.md](design.md), section 5.7, row 3 |
| The pointer file of a service whose entry has an `upstream`: missing, or not exactly one upstream alias and a line feed | The finding `ing.pointer_unreadable`. A running ingress keeps forwarding to the target that it read last; after a restart of the ingress container the routes of the service answer 503. As a missing service record ([design.md](design.md), section 3.4): a run that handles the service is refused | `deploy`, `rollback` or `recover` of that project, after its confirmation, sets the mark in the entry by an activation and continues as [design.md](design.md), section 5.7, row 3: the pointer file is written new for the container that becomes current |
| A generation that is not live | None | Deleted by the next A10 |

## 11. Invariants

1. A generation directory is not changed after it is written.
2. `live.caddy` is a byte copy of the main file of a generation that a running Caddy accepted, or that a container change under a `started` marker starts from.
3. A reload and a disconnect are requested only while the marker is `started`; a reload by the path of the generation's own main file. It is the only exec in the ingress container whose late arrival could change what is served. The request "load" only makes the module agree with the pointer file and needs no marker.
4. The marker leaves `started` only after the exit status of the reload was seen and the container was found unchanged, or after the container was replaced and checked, or, for the kind `disconnect`, after the inspection confirmed that the attachment is gone. Every holder of the server-wide lock settles a `started` marker first, or creates the ingress anew (4.1).
5. A generation is activated only after every file it names was flushed and compared equal. A delivered file is never changed, no identifier is used twice, and a file is deleted only by the helper container while no kept generation names it.
6. The ingress container is created only from `live.caddy`, the settings of the generation it names and the ingress networks found on the server by label, is started once, and is detached from an ingress network only by `remove`, before the network is removed.
7. A pointer file is only ever replaced as a whole, by a durable rename under the lock of its project and the server-wide lock. It names a container that has passed readiness, or the kept container of a service that is stopped on purpose.
8. The module forwards a request only to the target that it admitted the request to, and learns a target only from a pointer file. `starshift` retires a container of a service whose entry forwards only after "load" was answered for that service in the same run.
9. The image of the ingress container is the recorded digest of `settings.json`, which changes only in `ingress upgrade`.

## 12. What the specification must state

1. The ingress configuration is kept as generations of Caddyfile text. `live.caddy` is a regular file, a copy of the main file of the active generation; the 5 generations before it are kept. A generation names no container: one pointer file for each service with a route holds the upstream alias of its current container.
2. After an interrupted activation, `ingress setup`, `ingress upgrade` or detachment in `remove`, the next command that uses the ingress of that server, of whatever project, replaces the ingress container first; requests to all projects are refused for the seconds this takes, also when the interrupted reload had in fact completed.
3. A deployment creates the ingress on a server that has none. An ingress that does not run is not repaired by a project operation: `ing.not_running`, exit class 4, naming `ingress setup`.
4. Ingress states in `status` and `ingress status`: `running`, `not running`, `not installed`, `activation interrupted`; `ingress status` ends with exit class 7 when an activation was interrupted. The engine does not compare the running configuration with the files.
5. A route answers 503 while its service is in maintenance, stopped or being replaced stop-first; maintenance and the upstream are independent (section 9).
6. Delivered files are in the ingress data volume. The ingress image must contain `cmp`, a `sync` that accepts operands, `wget` and `rm`, and the switch module of a supported line, whose subcommand `starshift-probe` sends the readiness probes. A delivered file that no kept generation names is deleted after the next successful activation.
7. The drain ends at the first answer of the module that no admitted request is left (section 8), also for a former container that an interrupted run left. The ingress stays attached to the ingress network of a project until `remove` removes the network. A container that replaces the ingress container is attached to every ingress network of a project and environment that `starshift` manages on the server, found by label, also to one that no route uses yet.
8. A replacement keeps no previous container; nothing listens from the stop of the old container until the new one listens. A failed replacement creates a container with the previous settings. Probes of host names are not part of it.
9. Operator-defined global options must not contain an `admin` section.
10. The limits stated at the top of this document.
11. A traffic switch is the replacement of a pointer file and its confirmation by the module. It is no change of the configuration, has no unknown outcome and never leads to a replacement of the ingress container. A switch that is not confirmed within `60s` stops no container and ends with exit class 5.
12. The image of the ingress is an image of the project of a supported line, or a fixed image with the switch module. Its digest is established when the ingress is created or upgraded and is recorded on the server; a newer image is reported and applied only by `ingress upgrade`. The signature of an image of the project is verified where `cosign` is installed on the operator machine, and the plan and the output state whether it was.
