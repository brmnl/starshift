# Ingress

How `starshift` changes the configuration of the shared ingress and creates, replaces and removes the ingress container. The rules R1 to R4 and the state directory are defined in [design.md](design.md); the server-wide lock in [locking.md](locking.md).

**Guarantee.** `live.caddy` always names one complete generation, and the ingress container starts from it. An activation whose outcome was not recorded is never trusted: the next holder of the server-wide lock replaces the ingress container before it does anything else.

**Limits.** A reload, for whatever project, closes the proxied WebSocket connections on the server (F-310), and clients reconnect. Requests in progress finish under the old configuration (F-620, F-627). A request that the proxy accepted before a switch and has not yet passed to an upstream can fail ([design.md](design.md), section 11, limit 2). While the ingress container is replaced, requests to all projects on the server are refused.

## 1. Principle

A configuration is loaded by `caddy reload`, run by exec in the ingress container. That process is not ended when its client disappears (F-516) and its request has no timeout (F-615), so it can load its generation later, and Caddy offers no way to refuse it. The barrier is the forced removal of the container: it ends every process in it, also one started by exec (F-665, F-701), and an exec created for a removed container cannot start (F-664).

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

`<n>` is the highest number present plus 1. The **live generation** is the one whose number the first line of `live.caddy` states.

Main file and site file, in outline:

```
# starshift generation 42; operation ...; manual changes are overwritten
{
	persist_config off
}
import /etc/caddy/gen/42/sites/*.caddy
```

```
# starshift generation 42; shop production
shop.example.com {
	reverse_proxy web-20261229-143015-3f9a1c2b-k7q2:8080
}
```

1. The main file imports the site files of its own generation by absolute path, so the content of `live.caddy` fixes every file that Caddy reads. A glob without a match is accepted (F-337).
2. An upstream is the upstream alias of one container and a port, never a container name, because a name of more than 63 characters cannot be resolved (F-728): `<service>-<release>-<suffix>` for an application container, `<service>-<suffix>` for a stateful one ([design.md](design.md), R3, step 1). Generated files contain no environment placeholder, which the adapting process would resolve (F-626).
3. No generation has an `admin` section: the admin endpoint stays on the loopback address of the container (F-329), and no reload moves it. With `persist_config off` and without `--resume`, no saved configuration replaces the file (F-330).

`settings.json`:

```json
{"format": 1, "image": "caddy@sha256:...", "http_port": 80, "https_port": 443, "bind": "public",
 "stop_timeout": "30s", "settings": {}, "operation": "..."}
```

Site record. Its entries define the current container of every service with a route ([design.md](design.md), section 4.2):

```json
{"format": 1, "project": "shop", "environment": "production", "operation": "...", "network": "shop-production-ingress",
 "services": {"web": {
   "upstream": {"id": "...", "alias": "web-20261229-143015-3f9a1c2b-k7q2", "port": 8080},
   "replacing": false, "stopped": false, "maintenance": null,
   "routes": [{"hosts": ["shop.example.com"], "paths": ["/"], "snippets": [], "files": []}]}},
 "sha256": "..."}
```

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
| Exec `cmp`, `sync` with operands, `wget` of `http://127.0.0.1:2019/reverse_proxy/upstreams` | None that can harm when it runs late | Sections 6 and 8 |
| Archive upload | A new file under a new identifier | Section 6 |
| Network connect | An attachment | Section 7.5 |
| Network disconnect | Detaches the container, possibly after its client is gone (F-519) | Only while the marker is `started` (section 7.5) |

The request to the admin endpoint names the address `127.0.0.1`, never the name `localhost`: in the container the name also stands for the IPv6 loopback address, the endpoint listens on one address only, and `wget` tries one address (F-884). Every request names the container by identifier (R1). The exit status of an exec is read from its inspection after the stream ended (F-662). If it cannot be read, for example because the record went with the container (F-663), the outcome is unknown.

## 4. Activation

Every change of the ingress configuration, by any command, is one activation under the server-wide lock.

The traffic switch is behind one internal interface of the engine. Its operations are: settle and read the entries of a project and environment (4.1), attach the ingress to an ingress network (7.5), activate changed entries (4.2), and drain a container (section 8). The procedures of [design.md](design.md) reach the ingress through these operations only, so the mechanism behind them can be replaced without changing its callers.

### 4.1 Settling on obtaining the lock

Every operation that obtains the server-wide lock does this first, in this order:

1. A container named `starshift-ingress-helper` with its label is removed with force (section 6).
2. **Not installed:** if neither `live.caddy` nor a marker exists (nothing was installed), or the marker is `started` with `previous` `null` (a first creation that did not end), nothing is settled. A `live.caddy` that is missing on an existing installation is not this case: section 10 applies. An operation that needs the ingress, and `ingress setup`, create it from step 1 of section 7.2; any other operation proceeds without it.
3. **`ingress setup`** on an installed ingress does not settle either: its own steps (section 7.3) write the settings and the marker new and include the forced removal.
4. **Otherwise**, if the marker is `started` or unreadable, the ingress container is replaced (section 4.3).
5. A project operation that needs the ingress and finds the container absent or not running is refused before any change (`ing.not_running`, exit class 4) and names `ingress setup`.

### 4.2 Sequence

| Step | Action |
|---|---|
| A1 | Settle (4.1). |
| A2 | Compute generation `n`: a copy of the live generation in which only the files of this operation are replaced. If nothing differs, the activation ends here. A host name of another site record refuses it. |
| A3 | Deliver the files that `n` names and the live generation does not (section 6). |
| A4 | Attach the ingress container to an ingress network that `n` names and the container lacks (section 7.5). |
| A5 | Write `gen/<n>/` durably; the directory `gen/` is flushed after the new entry. |
| A6 | Run `caddy adapt` on the main file of `n` by exec. On an error the directory is deleted and the activation fails with nothing changed. |
| A7 | Read the start time of the ingress container (F-121). Write the marker: `started`, `kind` `reload`, `generation` `n`, `previous` the live generation. |
| A8 | Run the reload of section 3 by exec and wait for its exit status, at most `60s`. |
| A9 | Record the outcome (table below). |
| A10 | Delete generation directories more than 5 below the live one, and every directory above it. If the marker is `done`, remove the delivered files that no kept generation names (section 6). |

| Seen in A8 | Meaning | A9 |
|---|---|---|
| Exit status 0 | The instance runs `n`: the command returns after the load completed (F-683, F-616) | `live.caddy` is replaced by a copy of the main file of `n`: the durable point at which current containers change. Then the container is inspected: same identifier, running, start time of A7: marker `done`. Otherwise unknown, because a container that restarted in between runs the previous generation. |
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

## 5. What the next holder finds after an interruption

| The holder died | Left on the server | The next holder of the server-wide lock |
|---|---|---|
| Before A7 | Perhaps delivered files and a directory that nothing names; perhaps an attachment | Nothing to settle. Its own A10 deletes them. |
| From A7 until `live.caddy` was replaced | Marker `started`; `live.caddy` names `previous`. Caddy runs `previous` or `n`; a reload may run or start. | Replacement from `previous`; marker `rejected`. The container that the dead run created is not current; the next run of its project clears it. |
| After `live.caddy` was replaced, marker still `started` | `live.caddy` names `n`. Caddy runs `n`, or `previous` if the container restarted in between. | Replacement from `n`; marker `done`. The new container is current; the former one is a leftover. |
| After the marker was written | Marker `done` or `rejected` | Nothing |
| In a replacement of the container (4.3, 7.3), or after a disconnect was requested (7.5) | Marker `started`; the container absent, created, running or losing an attachment; `live.caddy` names the generation to start from | Replacement, with the fallback of C5. The new container is attached to every ingress network that exists on the server (C3), also to one whose disconnect was interrupted; `remove`, run again, detaches it and removes the network. |
| In a first creation (7.2) | Marker `started` with `previous` `null`; `live.caddy` present or not; perhaps a container | Not installed: the creation starts from its step 1 |

Until then the ingress serves a complete generation whose upstreams have all passed readiness.

## 6. Delivered files

Certificates, credentials and password hashes are files in the volume `starshift-ingress-data` under `/data/starshift/`. A file is written once and never changed.

Delivery, in step A3:

1. For content that the live generation already names a file for: `cmp`, run by exec with the content on its standard input, compares both. Equal: the identifier is kept.
2. Otherwise the content is uploaded under a new random identifier, never a derived one, as a tar archive (F-080) into the running container (F-070). A late upload of an earlier attempt therefore never writes a file that a generation names.
3. `sync` with the new files and their directory as operands is run by exec.
4. `cmp` compares each new file with its content. A difference fails the activation before A5.

The official image provides `cmp`, a `sync` with operands and `wget` through BusyBox (F-691). No digest of a secret value is stored.

Removal, in step A10, by a helper container, so that the deletion is fenced like every container: name `starshift-ingress-helper`, label `dev.starshift.component=ingress-helper`, the image of the ingress, the volume `starshift-ingress-data`, no network, restart policy `no`, and one fixed command `rm -f --` with the listed paths below `/data/starshift/`. It is created, started, waited for at most `30s`, and removed with force whatever the wait returned. Every holder of the server-wide lock removes a container of this name first (4.1); a start that arrives later fails (F-534). A file is listed only while no kept generation names it and only after an activation that ended `done`. The next A10 lists again.

## 7. The ingress container

### 7.1 Definition

Derived from `settings.json` of the live generation and, for the ingress networks, from what exists on the server; from nothing else.

| Property | Value |
|---|---|
| Name, label | `starshift-ingress`; `dev.starshift.component=ingress` |
| Command | `caddy run --config /etc/caddy/live.caddy --adapter caddyfile`, in place of the command of the image (F-689) |
| Mounts | The directory `ingress/`, read-only, at `/etc/caddy`; the volumes `starshift-ingress-data` at `/data` and `starshift-ingress-config` at `/config` (F-296). The directory is mounted, not the file, so that a restarted container reads the `live.caddy` that was renamed into place (F-703). |
| Networks | `starshift-edge` with the highest gateway priority, and the ingress network of every project and environment that `starshift` manages on the server, whether a site record of the live generation names it or not. They are found by label: a network that carries the labels of a project and environment, which are fixed for its life (F-113), has the name of the ingress network formed from the label values, and is internal. A network without the labels, or one that is not internal, is never attached. These networks are internal (F-183), so the default route and the port bindings stay on the edge network (F-681). |
| Restart policy | `unless-stopped` |

`starshift` starts an ingress container once. One that stopped is replaced.

### 7.2 Creation

The ingress is not installed in the two cases of section 4.1, step 2. The first operation that needs it, or `ingress setup`, creates it under the server-wide lock, always from step 1:

1. Whatever exists below `ingress/`, and a container named `starshift-ingress` with the label, is left from an earlier attempt and is removed. The edge network and the volumes are created where missing; an existing network name answers 409 (F-677) and an existing volume is returned (F-667), so the labels are checked; a container, network or volume that has a needed name but not the ingress label is `name.collision`. The image is pulled by digest.
2. Generation 1 is written: a main file with the settings that need no delivered file, and no site file. The marker is written: `started`, `kind` `container`, `generation` 1, `previous` `null`. `live.caddy` is written.
3. Steps C3 and C4, then marker `done`. If the check fails, the container is removed with force and `live.caddy` is deleted.

Settings that name delivered files, and the site file of the caller, follow by an ordinary activation.

### 7.3 `ingress setup` and `ingress upgrade`

A replacement is needed when the image, the published ports or the bind address change, or when the container does not run. Under the server-wide lock for the whole command:

1. Remove the helper container (4.1, step 1). Pull the target image. The live generation is the one that `live.caddy` names or, if that cannot be read, the one that the marker names (section 10).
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

## 8. Drain

After an activation that takes a container out of the routes, and before that container is retired:

1. The upstream list is read every second with the `wget` of section 3. It holds every address with requests in flight, also addresses no longer configured (F-324, F-631).
2. The drain ends when the address of the container, its upstream alias and port, is absent or at zero in two readings at least one second apart, when the container no longer runs, or at the drain timeout. If the list cannot be read, it lasts the full timeout.

A request that still buffers its body or waits in another handler has no upstream yet (F-628, F-631), is not counted and can fail ([design.md](design.md), section 11, limit 2). Requests still open at the timeout are cut.

## 9. Upstream and maintenance

`maintenance` of an entry is independent of `upstream` and `stopped`. `stopped` is `true` for a service that is stopped on purpose; its `upstream` then still names the kept container, which stays the current container ([design.md](design.md), section 5.6), but nothing is forwarded to it. The generated handler:

| `maintenance` | `upstream` and `stopped` | Handler |
|---|---|---|
| Set | Any | Status 503 with the message of `maintenance` |
| `null` | A container, `stopped` `false` | Forwards to it |
| `null` | `upstream` `null`, or `stopped` `true` | Status 503 |

`maintenance on` and `off` change `maintenance` only; `maintenance off` for a service that is stopped or has no upstream leaves status 503. A replacement, `service stop` and `service start` change `upstream`, `replacing` and `stopped` only; a service in maintenance is replaced as usual and stays in maintenance. Route definitions stay in the entry whatever these fields say, so the host names keep their certificates.

## 10. Unreadable files

| File | Effect | Repair |
|---|---|---|
| `activation.json` | Counts as `started` | The replacement of section 4.3 by the next holder, which writes it new from `live.caddy` (step C1) |
| `live.caddy`, unreadable or missing on an existing installation; marker readable | Project operations are refused (`ing.not_running`) | `ingress setup` writes it from the generation that the marker names (`generation` if `done`, otherwise `previous`) and replaces the container. A marker that is `started` with `previous` `null` is a first creation: section 4.1, step 2. |
| `live.caddy` and the marker | `ingress setup` refuses and lists the generations | The operator copies the main file of the chosen generation to `live.caddy`, then runs `ingress setup` |
| `settings.json` of the live generation | The container cannot be created; a settling ends with `not running` | `ingress setup` writes a new generation with the settings of the configuration before it removes the container (7.3) |
| Site file or site record of the live generation (`sha256` does not match) | As a missing service record ([design.md](design.md), section 3.4) | `deploy`, `rollback` or `recover` of that project, after its confirmation, activates a generation in which both are written new and every entry carries the mark, then continues as [design.md](design.md), section 5.7, row 3 |
| A generation that is not live | None | Deleted by the next A10 |

## 11. Invariants

1. A generation directory is not changed after it is written.
2. `live.caddy` is a byte copy of the main file of a generation that a running Caddy accepted, or that a container change under a `started` marker starts from.
3. A reload and a disconnect are requested only while the marker is `started`; a reload by the path of the generation's own main file. It is the only exec with a lasting effect in the ingress container.
4. The marker leaves `started` only after the exit status of the reload was seen and the container was found unchanged, or after the container was replaced and checked, or, for the kind `disconnect`, after the inspection confirmed that the attachment is gone. Every holder of the server-wide lock settles a `started` marker first, or creates the ingress anew (4.1).
5. A generation is activated only after every file it names was flushed and compared equal. A delivered file is never changed, no identifier is used twice, and a file is deleted only by the helper container while no kept generation names it.
6. The ingress container is created only from `live.caddy`, the settings of the generation it names and the ingress networks found on the server by label, is started once, and is detached from an ingress network only by `remove`, before the network is removed.

## 12. What the specification must state

1. The ingress configuration is kept as generations of Caddyfile text. `live.caddy` is a regular file, a copy of the main file of the active generation; the 5 generations before it are kept.
2. After an interrupted activation, `ingress setup`, `ingress upgrade` or detachment in `remove`, the next command that uses the ingress of that server, of whatever project, replaces the ingress container first; requests to all projects are refused for the seconds this takes, also when the interrupted reload had in fact completed.
3. A deployment creates the ingress on a server that has none. An ingress that does not run is not repaired by a project operation: `ing.not_running`, exit class 4, naming `ingress setup`.
4. Ingress states in `status` and `ingress status`: `running`, `not running`, `not installed`, `activation interrupted`; `ingress status` ends with exit class 7 when an activation was interrupted. The engine does not compare the running configuration with the files.
5. A route answers 503 while its service is in maintenance, stopped or being replaced stop-first; maintenance and the upstream are independent (section 9).
6. Delivered files are in the ingress data volume. The ingress image must contain `cmp`, a `sync` that accepts operands, `wget` and `rm`. A delivered file that no kept generation names is deleted after the next successful activation.
7. The drain ends early only on the evidence of section 8. The ingress stays attached to the ingress network of a project until `remove` removes the network. A container that replaces the ingress container is attached to every ingress network of a project and environment that `starshift` manages on the server, found by label, also to one that no route uses yet.
8. A replacement keeps no previous container; nothing listens from the stop of the old container until the new one listens. A failed replacement creates a container with the previous settings. Probes of host names are not part of it.
9. Operator-defined global options must not contain an `admin` section.
10. The limits stated at the top of this document.
