# 06. Ingress

This document defines the shared ingress: its container, the keys under `ingress` and under the `routes` of a service, routing, the traffic switch and the drain, maintenance mode, and the ingress and maintenance commands. TLS, access control, timeouts, logs and metrics of the ingress are in [07-tls-and-request-handling.md](07-tls-and-request-handling.md), networks in [11-networking.md](11-networking.md), locks in [05-state-locking-and-recovery.md](05-state-locking-and-recovery.md). How the configuration of the ingress is changed is in [ingress.md](../design/ingress.md).

## 1. The ingress container

### ING-001 One shared ingress per server
**Tier:** Core
`starshift` shall run at most one ingress container on a server, named `starshift-ingress`, which all projects and environments on the server share, and shall run no other proxy. An operation uses the ingress of a server when its release has a route there or the server holds routes of its project and environment; no other operation creates, needs or checks it. While the ingress is changed, a short-lived container `starshift-ingress-helper` of the ingress image can exist beside it.

| Condition | Finding | Result |
|---|---|---|
| A container named `starshift-ingress`, the edge network or a volume of the ingress exists under its name without the label of ING-008 | `name.collision` ([14-operations.md](14-operations.md), OPR-025) | It is not used, changed or removed; exit class 4 |
| The ingress is installed and its container is absent or does not run, in an operation of a project | `ing.not_running`, naming `starshift ingress setup` | The operation does not create, start or repair the ingress. Exit class 4 in the preflight phase; 5 when the operation had already changed something on the server |

### ING-002 Image, line and supported versions
**Tier:** Core
The ingress container shall be created from an image that is pulled and referenced by digest, never by a tag alone ([03-build-and-images.md](03-build-and-images.md), IMG-008). The default ingress image is an image of the project ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-043) of a line: a line is the series of images whose switch module (ING-049) speaks one interface to `starshift`, and its number changes only when that interface changes incompatibly. A build of `starshift` shall state the lines that it supports ([15-cli-and-output.md](15-cli-and-output.md), CLI-041) and shall hold no version and no digest of an image. Where the configuration fixes no image (ING-003), `starshift` shall use the image that the tag of the highest supported line names at the moment at which an ingress is created (ING-012) or upgraded (ING-042), as the registry answers the Docker Engine of the server, and shall record its digest with the settings in effect (ING-011). From then on the ingress container of that server is created and replaced from the recorded digest, and no command other than `ingress upgrade` changes it. A command that creates or upgrades the ingress on several servers asks once and uses the same digest on all of them. A release of `starshift` that supports a new line shall support the line before it as well, until that support was deprecated and removed as [17-distribution-and-compatibility.md](17-distribution-and-compatibility.md) (DST-025) states. For this version of the specification the supported line is 1 and the minimum supported version of Caddy is 2.11.9. `starshift` shall read the Caddy version, the line and the version of the switch module of the running ingress in the preflight phase of every operation that changes the ingress configuration or makes a traffic switch, and in `ingress status`; a deployment never replaces the ingress image.

| Observed | Finding | Severity |
|---|---|---|
| A Caddy version below the minimum supported version | `ing.version_below_minimum`, naming `starshift ingress upgrade` | `blocking` |
| The image holds no switch module | `ing.module_missing`, naming the module, `starshift ingress upgrade` and the recipe of ING-003 | `blocking` |
| The switch module is of a line that this build of `starshift` does not support | `ing.module_incompatible`, naming the line of the server, the supported lines and the remedy: `starshift ingress upgrade` where a supported line is newer, otherwise a version of `starshift` that supports the line | `blocking` |
| The image of the server follows the line, and the tag of the line names another digest than the recorded one | `ing.image_update_available`, naming both digests and `starshift ingress upgrade` | `info` |
| An ingress is to be created or upgraded, and the registry does not answer the question for the tag | `ing.image_unresolved`, naming the registry and the key `ingress.image` | `blocking`, for that creation or upgrade |
| An image of the project is to be used for a creation or an upgrade, and `cosign` does not confirm its signature | `ing.image_signature_invalid`, naming the image, its digest and the answer of `cosign` | `blocking`, for that creation or upgrade |

`ing.image_update_available` is established by one question to the registry through the Docker Engine of the server, which pulls nothing. It is looked for by `ingress status`, by `server check`, by `doctor` when it examines servers, and by `deploy` and `rollback`, which show it in their final report: there it stands among the warnings, with the identifier of the finding as its code and the server as its scope, because the final report of a command lists warnings and errors and has no list of findings. The question waits for the answer of the registry for at most `10s`. The finding and a question that was not answered never change an exit class and never fail, block or repeat a command. The finding is not looked for on a server whose image is fixed (ING-003).

Before an image of the project is used to create or to upgrade an ingress, `starshift` shall verify the signature of its digest (DST-043) on the operator machine where `cosign` is found there through `PATH`, in the version that [03-build-and-images.md](03-build-and-images.md) (IMG-041) names: it runs `cosign verify` for the reference with the digest, with the identity and the issuer of DST-043. The plan and the output of the command shall state for the image whether its signature was verified. `cosign` is no prerequisite of such a command: where it is not found, the image is used and is stated as not verified. An image that is not of the project carries no signature of the project and is stated as not verified. An image whose signature `cosign` does not confirm within `60s` shall not be used, and nothing is created or replaced. A `cosign` that is found and is older than that version, or whose version it does not state, confirms no signature, so the image is not used either: `cosign` is then updated or removed from `PATH`, and an image is never used unverified on a machine whose `cosign` answered.

### ING-003 A fixed ingress image
**Tier:** Release 1
The key `ingress.image` fixes the image of the ingress: an image of the project by a precise tag ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-043) or by its digest, or another image of Caddy by its digest, for example one with additional modules. A digest has the form `name@sha256:<64 hexadecimal digits>`, optionally with a tag before the `@`. A reference with a tag alone that is no precise tag of the image of the project, the tag of a line among them, makes the configuration invalid (exit class 3). A precise tag is resolved to its digest through the Docker Engine of the server when the ingress is created or upgraded, and the digest is recorded (ING-002). While an image is fixed, `starshift` looks for no other image and reports no `ing.image_update_available`. Every image shall hold the switch module (ING-049) of a supported line: `starshift` has no other mechanism for the traffic switch and never falls back to one. Before an image is used to create or replace the ingress container, `starshift` shall make the checks below in a container of that image that has no network and cannot change the certificates and keys of the server; a finding names the check and the missing item. `starshift` shall not build Caddy images, generate module lists or add modules to a running ingress; its documentation shall contain a recipe for such an image as an ordinary build: Caddy at an exact version with the switch module of the project at an exact version and every further module at an exact version, every base image by digest, and a step that compares `caddy version` and `caddy list-modules --versions` of the built image with the declared versions.

Why: the programs deliver and remove files, read the requests in flight and make readiness probes ([ingress.md](../design/ingress.md), sections 6 and 8).

| Check | Failure |
|---|---|
| The platform of the image matches the operating system and architecture of the server | `ing.image_incompatible`, `blocking` |
| `caddy version` reports the minimum supported version or a later one | `ing.version_below_minimum`, `blocking` |
| `caddy list-modules` lists the switch module | `ing.module_missing`, `blocking` |
| The switch module accepts the line that the generated configuration names | `ing.module_incompatible`, `blocking` |
| `caddy list-modules` lists every module that the generated configuration uses | `ing.image_incompatible`, `blocking` |
| The image contains `cmp`, a `sync` that accepts file operands, a `wget` that can make an HTTP request, and `rm` | `ing.image_incompatible`, `blocking` |
| The image accepts the complete configuration that the ingress would load | `ing.image_incompatible`, `blocking`, with the message of Caddy |

The keys `waf` under `ingress` and `waf` in a route are reserved. A configuration that sets one is invalid (exit class 3); the message states that `starshift` configures no web application firewall and names the recipe and ING-013.

### ING-004 Networks of the ingress container
**Tier:** Core
The ingress container shall be attached to the edge network `starshift-edge` and to the ingress network of every project and environment that has one on the server, and to no other network; it shall never use the network of the server. When it is attached and detached, and how its default route and published ports stay on the edge network, is in [11-networking.md](11-networking.md) (NET-005): it stays attached to an ingress network until `remove` removes the project and environment from the server, also when a release has no route left. An ingress container that is created anew gets its attachments from the ingress networks that exist on the server, not from the routes that the ingress serves (NET-005).

### ING-005 Published ports
**Tier:** Core
With the default settings the ingress container shall publish exactly the ports below, each with one explicit binding per address of `bind` (ING-010). `bind: public` binds `0.0.0.0` and `::`; what is bound on a server without IPv6, and for `bind: loopback` where `::1` cannot be bound, follows [11-networking.md](11-networking.md) (NET-027). Port 2019 shall never be published, and the port of the metrics listener is the only further port that can be: it has its own binding, which `publish` does not affect ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-031). Before the ingress container is created, `starshift` shall check that each binding is free; a port held by another container or by a process outside Docker is the finding `ing.port_in_use` (`blocking`), which names the port, the address and the holder. After a creation or replacement the bindings that the Engine reports shall equal the expected ones; a difference is the finding `net.binding_mismatch` ([11-networking.md](11-networking.md), NET-029) and fails the check of ING-043.

| Server port | Protocol | Container port | Purpose |
|---|---|---|---|
| `http_port`, default 80 | TCP | 80 | HTTP, certificate challenges, redirects |
| `https_port`, default 443 | TCP | 443 | HTTPS with HTTP/1.1 and HTTP/2 |
| `https_port`, default 443 | UDP | 443 | HTTP/3, when `http3` is `true` |

With `publish: false` the container has none of these bindings, for use behind another proxy in a container on the same server. The setting does not isolate the ingress: from where it stays reachable is in [11-networking.md](11-networking.md) (NET-009).

### ING-006 Storage of the ingress container
**Tier:** Core
The ingress container shall have exactly the mounts below; the Docker socket and any other path of the server shall never be mounted. Both volumes are created when the ingress is first created, with the user and group of ING-008 on their root directory, and are kept when the ingress container is replaced or removed (ING-047). A file that `starshift` delivers is never changed, and is deleted after the next successful change of the ingress configuration once no kept generation (ING-014) names it.

| Mount | Kind | Path in the container | Access | Content |
|---|---|---|---|---|
| `starshift-ingress-data` | Named volume | `/data` | Read and write | Certificates and private keys that Caddy obtained, account keys, the internal certificate authority, and the files that `starshift` delivers below `/data/starshift/` ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-011) |
| `starshift-ingress-config` | Named volume | `/config` | Read and write | Working files of Caddy; `starshift` does not depend on them |
| `/var/lib/starshift/ingress` | Directory of the server | `/etc/caddy` | Read-only | The ingress configuration and the pointer files (ING-014) |
| None | Temporary file system | `/tmp` | Read and write | Temporary files |

### ING-007 Restart, stop and log settings
**Tier:** Core
The ingress container shall be created with the settings below, so that after a restart of the Docker Engine or of the server the ingress serves again without `starshift` being run. `starshift` shall set no time limit of its own on requests in progress and offers no key for one: when the ingress container is stopped, requests in progress have until its stop timeout. `starshift` starts an ingress container once; one that has stopped is replaced by `ingress setup` (ING-041).

| Setting | Value |
|---|---|
| Restart policy | `unless-stopped` |
| Stop timeout | `ingress.stop_timeout`, default `30s`, written into the container when it is created |
| Log driver | `local`, with the size and file count of [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-030) |
| Command | `caddy run --config /etc/caddy/live.caddy --adapter caddyfile` |

### ING-008 Safety settings and labels
**Tier:** Core
The ingress container shall be created with the safety settings below, which are not configurable; the capability `NET_ADMIN` shall never be given to it. The ingress container, the edge network and both volumes carry the labels of shared ingress objects ([00-overview.md](00-overview.md), section 4.4). A command shall change or remove one of these objects only after it has found the label `dev.starshift.component` with the value `ingress` on it, and only while it holds the server-wide lock ([16-security.md](16-security.md), SEC-023). Before an ingress container is created or replaced, the preflight phase shall verify that the kernel of the server provides the setting `net.ipv4.tcp_migrate_req`. Where it does not, the finding `ing.kernel_setting_missing` (`blocking`) names the setting and the kernel version, nothing is created or stopped, and the command ends with exit class 4; the ingress container is never created without the setting.

| Setting | Value |
|---|---|
| User and group | `10001:10001`, not root |
| Capabilities | All dropped, none added |
| New privileges | Not allowed (`no-new-privileges`) |
| Root file system | Read-only |
| Process limit | 4,096 |
| Memory limit | `ingress.mem_limit`; none by default |
| Privileged mode, process namespace of the server, devices | Never |
| Kernel settings of the network namespace of the container | `net.ipv4.ip_unprivileged_port_start=0`, so that ports 80 and 443 are bound without root and without a capability; `net.ipv4.tcp_migrate_req=1`, so that connections waiting on a listener that closes during a change of the configuration pass to the new listener; the forwarding settings of [11-networking.md](11-networking.md) (NET-006) |

### ING-009 The administration endpoint stays inside the container
**Tier:** Core
The administration endpoint of Caddy shall listen on the loopback address of the ingress container only (`localhost:2019`), and `starshift` shall reach it only by running a process inside the ingress container through the Engine API. When the ingress is created or replaced, in `ingress status` and in `doctor`, `starshift` shall verify that the container does not use the network of the server, that no binding refers to container port 2019, and that Caddy reports no administration listener other than the loopback address. A violation is the finding `ing.admin_exposed` (`blocking`). The requests of `starshift` to the switch module (ING-049) are served on this endpoint and on no other listener.

Why: the endpoint is then usable only by someone who can use the Docker Engine of the server, which already means full control of the server.

## 2. Settings of the shared ingress

### ING-010 Keys under `ingress`
**Tier:** Core
The top-level key `ingress` shall hold the settings of the shared ingress, which apply to the ingress of a server as a whole and so to every project that uses it. Every key is optional, and the key may be overridden per environment ([01-configuration.md](01-configuration.md), CFG-026). A key that is not listed, a value of the wrong type or outside the allowed values, and `publish: false` together with `bind`, `http_port`, `https_port` or `http3: true` make the configuration invalid (exit class 3); the message names the key. "Reload" means one change of the ingress configuration (ING-016); "Replacement" means that the ingress container is replaced, which interrupts every project on the server (ING-044).

| Key | Type | Default | Allowed values | Takes effect by |
|---|---|---|---|---|
| `image` | string | None: the image follows the supported line (ING-002) | A precise tag of the image of the project, or a reference with a digest (ING-003) | `ingress upgrade` |
| `publish` | boolean | `true` | `true`, `false` (ING-005) | Replacement |
| `bind` | string or list of strings | `public` | `public`, `loopback`, or a list of 1 to 16 IP addresses, with the meaning and rules of the `exposure` of a published port ([11-networking.md](11-networking.md), NET-018; for the check that a listed address is assigned to the server, which does not apply to `0.0.0.0` and `::`, NET-020; for `loopback` without `::1`, NET-027) | Replacement |
| `http_port` | integer | 80 | 1 to 65535 | Replacement |
| `https_port` | integer | 443 | 1 to 65535, different from `http_port` | Replacement |
| `http3` | boolean | `true` when `publish` is `true`, otherwise `false` | `true`, `false` | Replacement |
| `stop_timeout` | duration | `30s` | `1s` to `10m`. The stop timeout of the ingress container; `deploy.stop_timeout` does not apply to it | Replacement |
| `mem_limit` | size | None | `64 MiB` or more | Replacement |
| `stream_close_delay` | duration | `0s` | `0s` to `1h` (ING-034) | Reload |
| `health_host` | string | None | One host name (ING-028) | Reload |
| `log_level` | string | `info` | `debug`, `info`, `warn`, `error`: the level of the messages of the ingress itself | Reload |
| `global_options`, `snippets` | string, map | None | ING-013 | Reload |
| `timeouts`, `max_header_size`, `access_log`, `trusted_proxies`, `acme` | | | [07-tls-and-request-handling.md](07-tls-and-request-handling.md): TLS-024, TLS-028, TLS-018, TLS-004 | Reload |
| `log_max_size`, `log_max_files`, `metrics` | | | [07-tls-and-request-handling.md](07-tls-and-request-handling.md): TLS-030, TLS-031 | Replacement |

### ING-011 Settings change only through ingress commands
**Tier:** Core
The settings of an existing ingress shall be changed only by `ingress setup` and, for the image, by `ingress upgrade`; `deploy`, `rollback`, `maintenance on`, `maintenance off` and `remove` change only the routes and the delivered files of their own project and environment. A configuration without an `ingress` key expresses no settings; one with the key expresses the complete set, each unset key with its default. When a command that uses the ingress runs with a configuration that has an `ingress` key, the preflight phase shall compare its effective settings with the settings in effect on each server, and shall report each difference without applying it and without effect on the exit class. The settings in effect are recorded on the server with references and identifiers of delivered files, never with a secret value; changed content behind an unchanged reference is found only by `ingress setup` (ING-041).

| Difference | Finding | Severity |
|---|---|---|
| Any key other than `image` | `ing.settings_differ`, naming `starshift ingress setup` | `warning` |
| `image` | `ing.image_differs`, naming `starshift ingress upgrade` | `warning` |

The image settings differ when one of the two fixes an image and the other follows the line, or when both fix different images. A server whose image follows the line never differs because a newer image exists: that is the finding `ing.image_update_available` (ING-002). Each finding lists the differing keys with the configured value and the value in effect. A difference is `blocking` only where the deployment cannot work without the configured value: a route that lists a snippet which the server does not have (ING-013), and DNS validation that a host name needs ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-008).

### ING-012 Creation of the ingress
**Tier:** Core
When an operation needs the ingress on a server on which none is installed, `starshift` shall create it, in a deployment in the prepare phase and without a confirmation: the edge network, the two volumes, a configuration without routes, and the container, with the effective settings of the configuration in use, which are the defaults of ING-010 when it has no `ingress` key. The image is the fixed image of that configuration or the image that the tag of the supported line names at that moment (ING-002); its digest is recorded with the settings in effect before the container is created. The checks of ING-002, ING-003, ING-005 and ING-008 run in the preflight phase, before anything is created. A check of the preflight phase that depends on a setting of the shared ingress, such as a snippet that a route lists (ING-013) or DNS validation ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-008), shall use the effective settings with which the ingress will be created where none is installed, and the settings in effect where one is installed. Settings that name delivered files take effect by a change of the ingress configuration that follows the creation. If the new container fails the check of ING-043, it is removed, the ingress stays `not installed`, and the operation ends with exit class 1. A creation that did not end is started again from its beginning by the next operation that needs the ingress or by `ingress setup`. Where an ingress exists, a deployment only attaches its ingress network, changes its own routes and delivers its own files.

### ING-013 Operator-defined global options and snippets
**Tier:** Release 1
The two keys below shall add Caddyfile text that `starshift` does not generate, for example for a module of an operator-supplied image. The text is passed to Caddy as written and is checked with every change (ING-016). A snippet is defined once on a server and imported by name in the handler of each route that lists it in `snippets` (ING-020), in the listed order, before the admission of the request to a container (ING-049) and so before the forwarding; a changed text therefore takes effect for every such route of every project with the change that `ingress setup` makes, and the plan of that command lists those routes. `starshift` gives no guarantee for the behaviour of operator-defined text: the guarantee of [00-overview.md](00-overview.md), section 6.1, holds for a route with snippets only where the test of ING-036 passes with that configuration. Operator-defined text is as trusted as the whole ingress of the server: it acts in the ingress that all projects of the server share, `starshift` does not confine it to the route that imports it, and whoever may deploy to a server is trusted with its ingress ([16-security.md](16-security.md), SEC-003, limit 14, and SEC-004). Text whose braces do not balance shall be refused; a brace is a word `{` or `}` that Caddy reads as the opening or the end of a block, outside quotes, backticks and comments. Text that holds a construct which `starshift` cannot read with certainty as Caddy does, such as a heredoc, is not refused for its braces, and the check of ING-016 still applies to it.

| Key | Type | Default | Allowed values and effect |
|---|---|---|---|
| `ingress.global_options` | string | None | Caddyfile text of at most `16 KiB`, added to the global options after those that `starshift` generates |
| `ingress.snippets` | map of name to string | None | At most 32 named pieces of Caddyfile text of at most `16 KiB` each; a name matches `[a-z][a-z0-9_]{0,31}` |

| Condition | Result |
|---|---|
| A line of `global_options` whose first word is `admin`, `persist_config`, `auto_https`, `servers`, `metrics`, `email`, `acme_ca`, `acme_ca_root`, `acme_dns`, `default_bind`, `http_port`, `https_port`, `storage`, `log`, `debug`, `grace_period`, `shutdown_delay` or `on_demand_tls` | Invalid configuration (exit class 3), naming the option |
| A line of `global_options` or of a snippet whose first word is the directive of the switch module, `starshift`, or an option `order` that names it | Invalid configuration (exit class 3), naming the directive |
| Text of `global_options` or of a snippet with a brace `}` that ends no open block, or with a brace `{` whose block does not end in the text | Invalid configuration (exit class 3), naming the key and the line of the brace |
| A route lists a snippet that is not in effect on the server or, where no ingress is installed, is not among the settings with which it will be created (ING-012) | `ing.snippet_missing` (`blocking`), naming the snippet and `starshift ingress setup` |
| `ingress setup` with a configuration that lacks a snippet which a deployed route imports | `ing.snippet_in_use` (`blocking`), naming the snippet and every project, environment and route that imports it; nothing is changed. The routes are deployed without the snippet first |

```yaml
ingress:
  global_options: |
    order example_filter first
  snippets:
    filter: |
      example_filter {
        mode block
      }
services:
  web:
    routes:
      - hosts: [example.com]
        snippets: [filter]
```

## 3. The ingress configuration and its changes

### ING-014 The configuration on the server
**Tier:** Core
`starshift` shall keep the configuration of the ingress on the server as generated Caddyfile text below `/var/lib/starshift/ingress`, in numbered generations that are never changed after they are written. The active generation, from which the ingress starts, and the 5 generations before it are kept; older ones are deleted after a successful change. A generation holds the settings of the shared ingress and, per project and environment, its routes with a record of them; it holds no secret value, only the paths of delivered files. Two pairs of project and environment whose names join to the same `<project>-<environment>` cannot have routes on one server: the preflight phase ends with `name.collision` ([01-configuration.md](01-configuration.md), CFG-014; [14-operations.md](14-operations.md), OPR-025) and nothing is overwritten. Below the same directory and outside the generations, `starshift` shall keep one pointer file for each service with a route: the file holds the upstream alias of the current container of the service and nothing else, and it is only ever replaced as a whole. A generation names the services of its routes and no container. Layout and formats: [ingress.md](../design/ingress.md), section 2.

### ING-015 The ingress serves the stored configuration
**Tier:** Core
After a restart of the ingress container and after a restart of the server, the ingress shall serve the same routes with the same upstreams, the same maintenance state and the same certificates, without `starshift` being run: it reads the stored configuration and the pointer files when it starts. `starshift` shall change what the ingress serves only by a change of the stored configuration (ING-016) or by the replacement of a pointer file in a traffic switch (ING-030), never through the configuration paths of the administration endpoint, and the ingress shall not resume a configuration that Caddy saved by itself.

### ING-016 A change is loaded as a whole or not at all
**Tier:** Core
Every change of the ingress configuration, by any command, shall produce one complete configuration that Caddy checks in the ingress container and then loads as a whole. A configuration that Caddy rejects, at the check or when it loads, is discarded: what is being served is unchanged, the active generation stays, and the command reports the message of Caddy with file and line; the step has failed (exit class 1 when nothing else was changed). A change that would produce the configuration already in effect is not made, and the ingress is not reloaded. A load that is not answered within `60s` has an unknown outcome (ING-018). A traffic switch (ING-030) is no change of the ingress configuration: it writes no generation, and the ingress loads no configuration for it.

### ING-017 Changes on a server are serialised
**Tier:** Core
Every change of the ingress of a server, by any project, shall be made under the server-wide lock, which a command waits for up to `30s` ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-013). The lock covers the delivery of files, the change of the configuration and the removal of files that are no longer named as one section, so that no operation deletes a file that another has delivered and not yet named. When an operation of a project does not obtain it, the change has not started, and the step fails as in ING-033 and names the operation that holds it.

### ING-018 A change with unknown outcome
**Tier:** Core
When `starshift` cannot establish whether a change of the ingress configuration, a replacement of the ingress container or the detachment of a network by `remove` took effect, for example because the connection was lost, it shall not guess: the ingress container is replaced before the ingress is used again, at once where the operation still holds its locks, otherwise as the first act of the next command that uses the ingress of that server, of whatever project. The one exception is `ingress setup --certificates`, which replaces no container: it refuses on a server whose ingress is not `running`, and an unknown outcome of its own change is left to `ingress setup` (ING-041). The new container starts from the configuration last known to be accepted, and the change counts as made or as not made by what the ingress then serves. Until then the state of the ingress is `activation interrupted` (ING-040), and it serves a complete configuration in which every route points to a container that has passed readiness. The replacement interrupts every project on the server (ING-044), also when the change had in fact completed; a command that ended before it asked the ingress to load anything leaves nothing to settle. A traffic switch has no unknown outcome: the pointer file states the current container, and a command that could not establish whether the ingress has loaded it asks again, which changes nothing where it had (ING-030). A traffic switch therefore never leads to a replacement of the ingress container.

| Situation | Result |
|---|---|
| The operation holds its locks; after the replacement the change is in effect | The operation continues |
| The operation holds its locks; after the replacement the change is not in effect | As a rejected change (ING-016) |
| The connection or a lock was lost | The outcome of the server is `unknown`; exit class 5. Running the command again completes it |
| The new ingress container fails its check, also with the previous configuration (ING-043) | The ingress is `not running` (ING-001) |

### ING-019 Unreadable files of the ingress
**Tier:** Core
A file of the ingress configuration that is missing, cannot be read or was changed outside `starshift` shall never be repaired silently; it has the effect and the repair below, and the message names the file and the repair.

| File | Effect | Repair |
|---|---|---|
| The record of the last change, `activation.json` | The last change counts as one with unknown outcome (ING-018) | The next command that uses the ingress replaces the ingress container and writes the record new |
| `live.caddy`, the configuration that the ingress starts from, on an installed ingress | Operations of projects are refused with `ing.not_running` | `ingress setup` restores it from the generation that the record of the last change names and replaces the ingress container |
| Both of the above | `ingress setup` refuses and lists the generations | The main file of the chosen generation is copied to `live.caddy` by hand; then `ingress setup` |
| The settings of the active generation | The ingress container cannot be created: `not running` | `ingress setup` writes them new from the configuration |
| The routes of a project and environment in the active generation, or their record, also when the two do not agree | As a missing record of a service ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005): a run that handles its services is refused | `deploy`, `rollback` or `recover` of that project and environment, after a confirmation, writes both new |
| The pointer file of a service (ING-014), missing or not exactly one upstream alias | The finding `ing.pointer_unreadable` (`blocking`). A running ingress keeps forwarding to the container that it read last; after a restart of the ingress container the routes of the service answer 503. As a missing record of a service ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-005): a run that handles the service is refused | `deploy`, `rollback` or `recover` of that project and environment, after a confirmation, writes it new |
| A generation that is not active | None | Deleted by the next change |

## 4. Routes

### ING-020 The `routes` key of a service
**Tier:** Core
A service shall receive requests from the ingress when it has a `routes` key: a list of 1 to 64 routes, each a map with the keys below. `routes` may be set on application services and on stateful services (ING-027), not on tasks; a service may have several routes and several services of a project may have routes. A routed service states its `port` ([08-services.md](08-services.md), SVC-008), also where every route has a `port` of its own; a route uses its own `port`, or else that of the service, and needs no `publish` list, because the ingress reaches the container over the ingress network. A violation makes the configuration invalid (exit class 3); the message names the service, the index of the route and the key.

| Key | Type | Default | Allowed values | Effect |
|---|---|---|---|---|
| `hosts` | list of strings | Required | 1 to 32 host names | ING-021 |
| `paths` | list of strings | None: every path | 1 to 32 path prefixes | ING-022 |
| `strip_prefix` | boolean | `false` | `true` only together with `paths` | ING-022 |
| `port` | integer | The `port` of the service | 1 to 65535 | ING-023 |
| `snippets` | list of strings | Empty | Names of snippets | ING-013 |
| `tls`, `redirect_to_https`, `client_certificates`, `access_log` | | | | Settings of the host name ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-002) |
| `basic_auth`, `allow_ips`, `timeouts`, `max_body_size`, `buffering` | | | | Settings of the route ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-002) |

### ING-021 Host names
**Tier:** Core
A host name in `hosts` shall have one of the forms below; any other form makes the configuration invalid (exit class 3). Host names are compared without regard to case and stored in lower case. A host name belongs to exactly one project and environment on a server (ING-025); within it, several routes and services may use the host name with different paths. For a request over HTTPS the ingress shall select the routes of a host name by the server name of the TLS connection and the `Host` header, which shall name the same host name (ING-026); over HTTP by the `Host` header.

| Form | Rules |
|---|---|
| DNS name | At most 253 characters; labels of 1 to 63 letters, digits and hyphens, separated by dots; no label starts or ends with a hyphen; internationalised names in their ASCII form |
| IPv4 or IPv6 address literal | Without brackets and without a port. The route shall have `tls: "off"`: an IP address is served over HTTP only ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-003) |
| Invalid | A host name with a port, a scheme, a path, a trailing dot or a `*`; wildcard host names are not part of Release 1 |

### ING-022 Path prefixes
**Tier:** Core
A route with `paths` shall receive only the requests whose path lies under one of its prefixes; a route without `paths` receives every request for its host names that no route with `paths` receives. A prefix shall start with `/`, shall not be `/` alone, shall not end with `/`, and consists of segments of letters, digits and the characters `-`, `_`, `.` and `~`, separated by `/`, with at most 255 characters in total; any other prefix makes the configuration invalid (exit class 3).

| Subject | Rule |
|---|---|
| Match | The prefix `/api` matches the path `/api` and every path that starts with `/api/`, not `/apix`; matching is without regard to case |
| Several matching prefixes of a host name | The longest prefix wins |
| No route of a known host name receives the request | The ingress answers with status 404 |
| `strip_prefix: false` | The request is forwarded with its path unchanged |
| `strip_prefix: true` | The matched prefix is removed before forwarding; a path that becomes empty is forwarded as `/` |
| Query string | Never changed |

### ING-023 Upstream of a route
**Tier:** Core
Each route shall have exactly one upstream on a server: the current container of its service and the port of the route. The pointer file of the service (ING-014) names the container by its upstream alias on the ingress network, which only this container ever has, and never by its container name or an IP address ([11-networking.md](11-networking.md), NET-012); the ingress configuration names no container. `starshift` shall configure no load balancing between containers and no health checks of Caddy. The ingress shall begin new attempts to open a connection to the container that the request was admitted to (ING-049) for `5s` before it answers with status 502; no attempt goes to another container, an attempt that has begun lasts up to the connect timeout of [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-025), and a request that was sent to the upstream is never sent a second time. `starshift` adds, changes and removes upstreams itself:

| Event | Effect on the routes |
|---|---|
| A service is deployed to the server for the first time | Its routes are added after its container has passed the checks of ING-031 |
| A traffic switch (ING-030) | The upstream of every route of the service changes to the new container |
| A release no longer names a route | The route is removed in the rollout phase, at the place of the traffic switch ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-021), with the drain of ING-032 before a container that served it is stopped. It then no longer exists: requests are answered with 404 where the host name has another route (ING-022) and with 421 where it has none (ING-026) |
| A release has no route left on the server, or the project and environment is removed from it | All its routes are removed, and their host names become free (ING-025) |

### ING-024 Routes that answer 503
**Tier:** Core
A route shall stay configured and answer with status 503 while its service is in one of the states below, so that its host name keeps its certificate and no request reaches a container that has not passed readiness. Maintenance is independent of the other two states: ending one leaves the other in effect. In all three states the answer is given at the place of maintenance mode in the order of [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-023): after certificate challenges and redirects, before access control.

| State of the service | 503 from | Until |
|---|---|---|
| In maintenance (ING-037) | `maintenance on` | `maintenance off` |
| Stopped on purpose ([08-services.md](08-services.md), SVC-051) | `service stop`, before the container is stopped and with the drain of ING-032 in between | `service start` has made a new container current |
| Being replaced: a stop-first replacement, or the update of a stateful service | Before the old container is stopped, with the drain in between | A container of the service has passed the checks of ING-031 and is current. When the new container of an application service fails, that is a new container of the previous release ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-016); when no container becomes ready, the routes keep answering 503 and the service is left without a container (exit class 5) |

### ING-025 Conflicts between routes and between projects
**Tier:** Core
Within one configuration and environment, the validate phase shall reject (exit class 3) two routes with the same host name and the same path prefix, compared without regard to case, and two routes with the same host name and no `paths`. On each server, the preflight phase of every operation that adds host names shall compare them with the host names of all other projects and environments on that server: a host name that another one has is the finding `ing.host_conflict` (`blocking`), which names the host name and that project and environment, and nothing changes on any targeted server. The comparison is repeated under the server-wide lock immediately before the change; a conflict found there fails the step as in ING-033. A host name becomes free on a server when the project and environment that has it is removed from the server or deploys a release that no longer names it.

### ING-026 Unknown host names
**Tier:** Core
A request for a host name that no route on the server names shall never reach a service and shall never be redirected, and the ingress shall obtain no certificate for such a host name.

| Request | Answer of the ingress |
|---|---|
| HTTP with a `Host` header that names no route, or without a `Host` header | Status 421, empty body |
| HTTPS whose TLS server name names no route with TLS, or without a TLS server name | The TLS handshake is not completed with a certificate of another host name. Where a handshake completes, status 421 |
| HTTPS whose TLS server name names a route, with a `Host` header that names a different host | Status 421 |

### ING-027 Routes of stateful services
**Tier:** Release 1
A stateful service may have routes: they are added after the service has passed its readiness check and are left unchanged by a deployment of application services. A change to its routes shall take effect only with `service update` or `deploy --update-stateful` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-010 and DAT-011); when only the routes differ and the service has a route both before and after the change, the update changes the routes and replaces no container. The first route of a service and the loss of its last change the networks of its container ([11-networking.md](11-networking.md), NET-004), so the update then replaces the container as any other change of the definition does. An update that replaces the container follows ING-024, and the guarantee of [00-overview.md](00-overview.md), section 6.1, does not apply: when the update fails or is interrupted, the routes answer 503 until `service update <service>`, `service update <service> --previous` or `service start` has made a container current. The routes of a stateful service that is stopped on purpose answer 503; an update leaves that unchanged until `service start`.

### ING-028 Health-check host name for load balancers
**Tier:** Release 1
When `ingress.health_host` is set, the ingress shall answer every HTTP request on the HTTP port whose `Host` header is that name with status 200 and the body `ok`, for any path. The name is served over HTTP only, no certificate is obtained for it, and the request reaches no service. The value follows ING-021 and shall not be a host name of a route: `ing.host_conflict` applies when a route on the server names it.

Why: unknown host names are answered with 421, and a load balancer in front of several servers needs a request that tells whether the ingress of a server works, independent of any project.

### ING-029 Protocols
**Tier:** Core
The ingress shall serve clients over the protocols below and shall forward to service containers over HTTP/1.1 without TLS on the ingress network. When the buffer limits `net.core.rmem_max` and `net.core.wmem_max` of the server are below 7,500,000 bytes, `starshift` shall report the finding `ing.udp_buffers` (`info`) with the two values; it shall not change kernel settings of the server and shall give the ingress container no capability for this purpose.

| Protocol | Condition |
|---|---|
| HTTP/1.1 | With and without TLS |
| HTTP/2 | Over TLS |
| HTTP/3 over QUIC | When `http3` is `true`, which needs the UDP binding of ING-005. With `http3: false` the UDP port is not published |
| WebSockets and other upgraded connections | Forwarded in both directions without interpretation |
| Server-sent events and other streamed responses | Forwarded as they arrive, without buffering unless the route enables it ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-027) |

## 5. The traffic switch

### ING-030 The traffic switch
**Tier:** Core
In the overlapping replacement of an application service with a route ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-014), the traffic switch shall be the durable replacement of the pointer file of the service (ING-014) by one that names the new container, followed by the request to the ingress to load it. It is made only after the new container is ready (ING-031) and under the server-wide lock (ING-017). It is no change of the ingress configuration: nothing is reloaded, no connection is closed, and no route, listener or certificate of any service or project is touched. The current container of the service changes with the replacement of the file. The switch is complete when the ingress has confirmed the new container as current, and `starshift` reports that time: every request that the ingress admits from then on goes to the new container, and every request that it admitted before stays on the old one until it has ended (ING-049). When the ingress does not confirm within `60s`, `starshift` shall stop neither container, and the command ends as ING-033 states. Every run that handles a service shall ask the ingress to load its pointer file before it retires a container of that service. The old container is never stopped before the switch is complete; it is then drained (ING-032), stopped with its stop timeout and removed, and requests and connections still open on it are cut. The first deployment of a service has no old container: its pointer file is written first, its routes are then added by a change of the ingress configuration (ING-016), and no drain follows. Services that are replaced at the same time on a server each have their own switch. A setting that applies to a host name as a whole changes for all routes of that host name with one change of the ingress configuration; when that is, and which selections of services are refused, is in [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-002).

### ING-031 Readiness is probed from inside the ingress container
**Tier:** Core
For a service with a route, the HTTP readiness check shall be made by a process in the ingress container, addressed to the upstream alias of the new container ([11-networking.md](11-networking.md), NET-012) and the port of the check, with the settings of the key `health` ([08-services.md](08-services.md), SVC-016). In addition `starshift` shall verify from inside the ingress container, for every port that a route of the service uses, that a TCP connection to the new container can be opened; a failure names the port. The requests and the connections are made by the readiness probe of the switch module (ING-049), a subcommand of the program of the ingress that every image of a supported line holds; it never follows a redirect. Probes go to the container directly and pass through no route, so access control, redirects and maintenance mode do not apply to them, and no request of a client reaches the new container before the switch.

Why: the probe covers the path that requests take after the switch: the upstream alias on the ingress network, the connection from the ingress, and the answer of the application.

### ING-032 Drain
**Tier:** Core
After a traffic switch, and after every other change that takes a container out of the routes, `starshift` shall wait until no request that the ingress admitted to that container is left (ING-049), as the ingress reports it, before the container is stopped. The report is exact: the drain ends at the first answer that no such request is left, when the container no longer runs, or when the drain timeout has passed since the change; when the report cannot be read, it lasts the full timeout. A request counts from its admission, also while the ingress still reads its body, and a WebSocket connection and a server-sent event stream count while they are open. A drain that ends by its timeout is no failure: `starshift` reports the number of requests still in flight. A former container that an interrupted run left is drained in the same way by the next run that handles the service, after that run has asked the ingress to load the pointer file (ING-030); where the ingress container was restarted in between, no request is left on it ([00-overview.md](00-overview.md), sections 6.2 and 6.5).

| Key | Type | Default | Allowed values |
|---|---|---|---|
| `drain_timeout` of a service | duration | `deploy.drain_timeout` ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-009), which is `30s` unless set | `0s` to `1h`; `0s` means no drain. Valid only on a service with a route; otherwise the configuration is invalid (exit class 3) |

### ING-033 Failure before or during the switch
**Tier:** Core
If a step up to and including the traffic switch fails, the old container shall keep serving untouched, and the new container is removed and its log tail kept ([04-deployment-and-releases.md](04-deployment-and-releases.md), REL-030, which also states the effect on other services and servers). The report names the failed step, the kept log tail and, for a readiness failure, the last result of the probe. The one exception is a traffic switch that the ingress did not confirm (ING-030): the pointer file names the new container, which is current and is kept, and the old container is not stopped.

| Failure | Ingress configuration | Exit class, when nothing else was changed |
|---|---|---|
| The new container does not become ready within the readiness timeout, exits or restarts | Unchanged | 1 |
| The server-wide lock is not obtained within `30s`, or a host name conflict is found under it (ING-017, ING-025) | Unchanged | 1 |
| Caddy rejects the configuration with the routes of a first deployment or the changed routes of the release (ING-016) | Unchanged | 1 |
| The outcome of such a change of the configuration is unknown | ING-018 | 1 when the change is found not in effect; 5 when the connection or a lock was lost |
| The pointer file cannot be replaced | Unchanged; the old container is current | 1 |
| The ingress does not confirm the traffic switch within `60s` | Unchanged; the pointer file names the new container, and both containers keep running (ING-030) | 5, with the outcome `unknown` for the server |
| The ingress is found `not running` | Unchanged | 4 (ING-001) |

### ING-034 WebSocket connections and `stream_close_delay`
**Tier:** Core
Every change of the ingress configuration on a server shall close the proxied WebSocket connections and other upgraded connections of every route there, of every project, with a close frame to the client and to the container, after the delay `ingress.stream_close_delay`; with the default `0s` they are closed at the change. A traffic switch is no change of the configuration (ING-030) and closes no connection: a deployment that changes no route closes no connection of another service or project. Clients are expected to reconnect, and `starshift` does not promise that such a connection survives a change of the configuration, of its own or of another project, or the replacement of its own service. In the preflight phase `starshift` shall report the finding `ing.close_delay_exceeds_drain` (`info`) for each routed service whose `drain_timeout` is shorter than the delay in effect on the server.

| Connections | At a traffic switch | At a change of the configuration |
|---|---|---|
| Of a service whose container stays in the routes | Not touched | Stay on their container for the delay and are then closed |
| Of a service whose container is taken out of the routes | Stay on the old container and count as requests in flight (ING-032). They are cut when it stops, no later than the drain timeout plus the stop timeout after the switch | Stay on the old container and count as requests in flight (ING-032). With a delay shorter than the drain timeout the ingress closes them with a close frame before the container is stopped; with a longer delay they are cut when it stops |

### ING-035 Limits of the traffic switch
**Tier:** Core
The guarantee for the replacement of a routed service and what it does not cover are in [00-overview.md](00-overview.md), sections 6.1, 6.2 and 6.5. The documentation of `starshift` shall state beside the guarantee the limits below, which concern the ingress.

| No. | Limit | What a user sees |
|---|---|---|
| 1 | Every change of the ingress configuration on a server acts on the connections of every project there: the first deployment of a service, an added or removed route, a changed host name or TLS setting, maintenance mode, a service that is stopped, started or replaced stop-first, a change of settings of the shared ingress. A traffic switch is no such change (ING-030) | WebSocket connections are closed as ING-034 states. Requests in progress, server-sent event streams included, finish under the configuration they started with |
| 2 | The guarantee covers a request from its admission to a container (ING-049). At a traffic switch every request is admitted to the old or to the new container, so none is unprotected. A request that the ingress accepted and had not yet admitted when a change of the configuration was made is not protected, such as a request on a connection that was just opened | At a change of the configuration it can fail, for example with status 502 or with a connection that is closed without a response. The test of ING-036 measures how many such requests fail at a change of the configuration |
| 3 | Requests and long-lived connections still open on the old container when the drain timeout ends, the WebSocket connections of a replaced service among them | They are cut when the container stops |
| 4 | Nothing listens while the ingress container is replaced | Requests to all projects on the server are refused for the time that ING-044 states. After a change with unknown outcome this happens before the next use of the ingress, also when the change had completed (ING-018) |
| 5 | A run that ended after a traffic switch leaves the former container to the next run | The former container keeps running until that run, which drains and retires it (ING-032) |
| 6 | A change of the ingress configuration interrupts a certificate request that is in progress | The ingress starts the request again ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-005) |
| 7 | `starshift` coordinates no load balancer in front of several servers | The `pre-batch` and `post-batch` hooks take servers out of a load balancer and put them back ([13-hooks.md](13-hooks.md), HKS-017) |
| 8 | The configuration that runs inside the ingress is not compared with the recorded one | A change made by hand inside the running ingress is not reported; the next change through `starshift` overwrites it |
| 9 | The ingress counts the requests of a container in its memory | After a restart or a replacement of the ingress container nothing is counted for a former container; its connections were closed with the restart |

### ING-036 Acceptance test of the traffic switch
**Tier:** Core
The test suite of `starshift` shall contain the test below, and an image of the ingress shall be published by the project ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-044) only if the test passes with it on amd64 and on arm64, over IPv4 and over IPv6. The test passes when, in 100 switches, no request to A or B fails and no other failure of the table occurs. A request that fails at a change of the configuration of the table before the ingress admitted it falls under limit 2 of ING-035: it does not fail the test, and the test shall record the number of such requests as a measured value of its result. The result states that number in two parts: the requests that the client library sent again by itself and that were then answered, which a user of a common client does not notice, and the others. The first part is stated and is left out wherever the measured value is judged. The harness is valid only if each negative control records at least one failure.

| Part | Content |
|---|---|
| Arrangement | One server limited to 2 processor cores, which may be a container with a Docker Engine of its own on a hosted runner (DST-019); the ingress; application A, which is replaced; application B of another project, which is not. The load comes from a separate network namespace on the same machine, or from a separate machine, with `20ms` of latency added between the client and the ingress, and addresses nothing outside the test environment. Clients do not retry: the harness sends no request a second time, and a request that the client library sent again by itself has failed, whatever the answer to the later attempt. The result names the image and the kernel of the machine and the versions of the components |
| Load on A | At constant rates that do not depend on response times: 50 requests per second over HTTP/1.1 with TLS and a new connection for each request; 100 over HTTP/1.1 with TLS on 16 connections kept open, where a request that finds none of them idle opens a further one; 100 over HTTP/2; 20 over HTTP/3. 20 % of the requests are POST requests with a body of `16 KiB`, sent in one piece with the request; 5 % of the responses take between `2s` and `10s`. Every request carries a unique identifier, and A and B record the identifier of each request they receive. Every response carries the release identifier of the container that produced it and a checksum of its body |
| Load on B | 20 requests per second for each of the four kinds above, with the same shares of POST requests and of slow responses, and 10 server-sent event streams and 10 WebSocket connections held open for the whole run |
| Switches | 100 consecutive replacements of A, alternating between two images, one every `45s`. The reported time of a switch is the moment at which the step that makes the new container current returns |
| Changes of the configuration | After the switches, 20 changes of the ingress configuration under the same load, one every `45s`: a route of a third application C, which receives no load, is added and removed in turn |
| Failed requests | A request to A or B without a complete and correct 2xx response has failed: a connection error, a TLS error, a reset, a timeout, any 4xx or 5xx status, a truncated body, a wrong checksum. During the switches every failed request fails the test. During the changes of the configuration, a failed request whose identifier A or B recorded fails the test; a failed request that neither recorded counts as failed before its admission only if it was sent between `1s` before and `1s` after the reported time of a change, and fails the test otherwise |
| Requests sent again | A common client sends a request again, without telling its caller, when it can conclude that the server did not process it: when HTTP/2 or HTTP/3 refuses the request, or, for a request that is safe to repeat, when a kept connection fails before any part of the response arrived. The harness records for every request how often the client library wrote it. During the switches such a request fails the test like every failed request. During the changes of the configuration, a failed request that was written more than once, whose later attempt got a complete and correct 2xx response and whose first attempt no application recorded, failed before its admission and is counted in a part of its own. A request of which an application recorded every attempt fails the test |
| Reconnection of a WebSocket connection of B | During the changes of the configuration, the request that opens a connection again is a request to B with an identifier of its own, and one that fails is a failed request by the two rows above: within `1s` of the reported time of a change and not recorded by B, it failed before its admission and is counted with those requests; otherwise it fails the test. The client then opens the connection once more |
| Other failures | A request answered by a new container before its readiness check passed. A new request answered by the old release more than `1s` after the reported time of the switch. A server-sent event stream of B that is closed. A WebSocket connection of B that is closed during the switches. A WebSocket connection of B that ends during the changes of the configuration other than by a close frame of the ingress |
| Negative controls | The old container is stopped before the new one is started. The switch is made before the new container is ready. The old container is stopped immediately after the switch, without drain, while slow responses are in progress |
| Long-lived connections on A | A WebSocket connection and a server-sent event stream to A stay open on the old container until the drain timeout and are closed no later than the drain timeout plus the stop timeout after the switch. A new WebSocket connection to A reaches the new release |

### ING-049 The switch module
**Tier:** Core
The ingress shall contain the switch module of the project ([17-distribution-and-compatibility.md](17-distribution-and-compatibility.md), DST-043). For every request that a route forwards, the module shall choose the current container of the service at one moment, the admission, and the request shall be served by that container alone, whatever changes afterwards. The module shall count the request against that container from the admission until the request has ended completely: until the response was passed on to its last byte, an upgraded connection has closed, the ingress gave up, or the client left. It shall take the current container of a service from the pointer file of the service (ING-014) and from nothing else, and shall read the file when the ingress starts, when the ingress loads a configuration, and when `starshift` asks for it in a traffic switch (ING-030). A pointer file that is missing or does not hold exactly one upstream alias changes nothing in a running ingress; an ingress that has not read the file with success since its start answers the routes of the service with status 503 (ING-019). The module shall read nothing from a disk for a request.

## 6. Maintenance mode

### ING-037 `starshift maintenance on`
**Tier:** Release 1
`starshift maintenance on [--services <selection>] [--message <text>] [--retry-after <duration>] [--drain-timeout <duration>] [--skip-hook <name>]` shall make the ingress answer every request for the routes of the selected services with status 503, a plain text body (`text/plain; charset=utf-8`) and the optional header, without stopping or changing their containers. It acts on every server on which a selected service has a route, or on the servers selected with `--servers` ([15-cli-and-output.md](15-cli-and-output.md), CLI-007). On each server, under the lock, it makes one change of the ingress configuration (ING-016) and then waits as in ING-032 until the containers of the selected services have no request in flight; requests in progress are completed. It prints per server the services now in maintenance and the number of requests still in flight at the end of the drain, is recorded in the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025), and runs the hook points that [13-hooks.md](13-hooks.md) (HKS-004) gives it. The 503 answer comes before access control, and certificate challenges and redirects to HTTPS are not affected ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-023).

| Option | Value | Default | Effect |
|---|---|---|---|
| `--services` | Selection | Every service of the project and environment that has a route | Limits the command to these services |
| `--message` | Text | `Service unavailable.` | Body of the answer: at most 500 printable characters and spaces, without a line break, `{`, `}`, a backslash, a double quote or a backquote |
| `--retry-after` | Duration | No header | Adds the header `Retry-After` with the duration in whole seconds |
| `--drain-timeout` | Duration | The `drain_timeout` of each service | Longest wait for requests in flight |
| `--skip-hook` | Name | | As defined in [13-hooks.md](13-hooks.md) (HKS-019) |

| Outcome | Exit class |
|---|---|
| Maintenance is on for all selected services on all selected servers, including the case that it already was. Another message or header replaces the previous one | 0 |
| A term of the selection selects no service, a selected service has no route, or the message is not allowed; no server is contacted | 2 |
| The lock is held or the ingress does not run (`ing.not_running`), before anything changed | 4 |
| A targeted server could not be reached before anything changed | 4 |
| The change was rejected on the first server; nothing changed | 1 |
| Some servers were changed and another failed | 5 |

### ING-038 `starshift maintenance off`
**Tier:** Release 1
`starshift maintenance off [--services <selection>] [--skip-hook <name>]` shall end maintenance for the selected services, with `--services`, `--skip-hook`, the audit entry and the hook points as in ING-037: on each server one change of the ingress configuration makes their routes forward to the current container of each service. Before the change `starshift` shall verify that the current container of each selected service runs and that a connection to it can be opened from inside the ingress container (ING-031); a service whose container is not available is not restored, is reported and stays in maintenance. A service that is stopped on purpose or being replaced is not checked: its maintenance ends, and its routes keep answering 503 as ING-024 states.

| Outcome | Exit class |
|---|---|
| Maintenance is ended for all selected services, including the case that none was in maintenance, in which nothing is changed | 0 |
| A term of the selection selects no service, or a selected service has no route | 2 |
| The lock is held or the ingress does not run (`ing.not_running`), before anything changed | 4 |
| A targeted server could not be reached before anything changed | 4 |
| Nothing was restored because a container is not available | 4 |
| Nothing was restored because the change was rejected | 1 |
| Some services or servers were restored and others were not | 5 |

### ING-039 Maintenance lasts until it is ended
**Tier:** Release 1
The maintenance state of a service shall be stored with its routes in the ingress configuration and nowhere else, and shall stay in effect until `maintenance off`: across a restart of the ingress container and of the server, across `ingress setup` and `ingress upgrade`, and across deployments, rollbacks and service commands of the same project and environment. A service in maintenance is replaced as usual: the traffic switch changes its upstream while its routes keep answering 503, and after `maintenance off` the routes forward to the container that is current then. `status` and `ingress status` shall show which services are in maintenance, with the message and the time it was turned on. An interrupted `maintenance on` or `maintenance off` is run again.

## 7. Commands

`ingress hash-password` is defined in [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-020). Selection of servers and confirmation follow [15-cli-and-output.md](15-cli-and-output.md) (CLI-007, CLI-014), as does machine-readable output.

### ING-040 `starshift ingress status`
**Tier:** Core
`starshift ingress status [--internal-ca]` shall show, for each server of the selected environment, the items of the first table; it changes nothing and takes no lock. A value that could not be observed is shown as `unknown`, never as a value of an earlier observation. `starshift` does not compare the configuration that runs inside the ingress with the recorded one (ING-035, limit 8). With `--internal-ca` the command instead prints, on standard output and with nothing else, the root certificate of the internal certificate authority ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-012) of each selected server in PEM form, each preceded by a comment line with the server name, and never a private key; for a server without such an authority it prints a message on standard error.

| Item | Content |
|---|---|
| Observation | Whether the server was reached, and the time |
| State | One of the states below, with the start time and restart count of the container |
| Image | The recorded digest; for an image of the project its precise tag; the Caddy version and the minimum supported version; the line and the version of the switch module and the lines that this build of `starshift` supports; the further modules that are not part of the Caddy distribution, with their versions; whether the image is fixed or follows the line; the digest that the tag of the line names now, or `unknown` when the registry did not answer (ING-002); and the digest of the image that the last upgrade replaced |
| Bindings | The port bindings of the ingress container |
| Settings | The settings of the shared ingress in effect and, when the configuration has an `ingress` key, the differences (ING-011) |
| Configuration | The number of the active generation |
| Routes | For every project and environment with routes on the server, its host names. For the project and environment of the configuration, each route with its paths, service, upstream container with its upstream alias, state as `status` names it (`active`, `maintenance`, `unavailable`; [14-operations.md](14-operations.md), OPR-003), TLS mode and certificate state ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-010) |
| Findings | Those of ING-048 and of [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-032) that apply |

| State | Meaning |
|---|---|
| `not installed` | No ingress exists on the server: none was created, a first creation did not end, or it was removed |
| `running` | The ingress container runs and the outcome of the last change is known |
| `not running` | The ingress is installed and its container is absent or does not run. Only `ingress setup` repairs it |
| `activation interrupted` | The outcome of the last change is unknown. The next command that uses the ingress replaces the ingress container first (ING-018) |

| Outcome | Exit class |
|---|---|
| Every selected server was read and no problem was found; findings of severity `info` or `warning` are no problems | 0 |
| Every selected server was read and at least one has a problem: the ingress is `not installed` although the configuration places a route there, it is `not running`, its state is `activation interrupted`, or a `blocking` finding applies | 7 |
| At least one server could not be read, or a value on a server that was reached; the output names what was not read, and shows the rest | 5 |
| With `--internal-ca`: a selected server has no internal certificate authority | 4 |

The observation of one server is limited to `30s` after its connection is established. The engine of the server asks the registry once for the digest that the tag of the line names now, and waits at most `10s`; an answer that does not come leaves that digest `unknown` and is no failure. The container of a route, its alias and the certificate state are read from the running ingress and the pointer files; for a route that answers 503 no container is named. A route whose ingress does not run, or whose pointer file cannot be read, has the state `unknown`.

With `--output json` the document has the kind `ingress-status` and one member besides the common ones, `servers`, with one object for each selected server. It holds the items of the first table. Every member is present: a value that could not be observed is the word `unknown`, a value that does not exist is `null`, and the member `unobserved` names the sources that were not read. With `--internal-ca`, `--output json` is rejected ([15-cli-and-output.md](15-cli-and-output.md), CLI-008).

### ING-041 `starshift ingress setup`
**Tier:** Core
`starshift ingress setup [--yes] [--certificates] [--allow-ipv6-route-hazard] [--skip-hook <name>]` shall create the ingress on each selected server, repair it, or bring it to the settings of the configuration, except for the image. Without a selection it acts on the servers on which the configuration places a service with a route. It always resolves the secrets and reads the files that the settings refer to and establishes on the server whether a delivered file has the same content; changed content is a difference that takes effect by reload. It holds the server-wide lock for its work on a server and is recorded in the audit log ([05-state-locking-and-recovery.md](05-state-locking-and-recovery.md), STA-025); an interrupted run is run again.

| State of the server | Action |
|---|---|
| `not installed` | The ingress is created (ING-012) |
| `not running` or `activation interrupted` | The ingress container is replaced by a new one (ING-043); then as below |
| The configuration has no `ingress` key | No setting is changed |
| No difference from the settings in effect and no changed secret or file | No setting is changed |
| A difference in a key that takes effect by reload (ING-010), or a changed secret or file | One change of the ingress configuration (ING-016) |
| A difference in a key that takes effect by replacement | The ingress container is replaced with the image unchanged (ING-043) |
| A difference in `image` | Not applied; `ing.image_differs` names `starshift ingress upgrade` |

Before it acts, the command shall print a plan per server: each difference with the value in effect and the configured value, or with the words `credentials changed` for a secret and `file changed` for a file and never a value; whether it is applied by reload or by replacement; for each snippet whose text changes, the routes that import it; and the projects and environments with routes on the server. When the plan contains a reload or a replacement on a server that has routes, the command asks for confirmation before it takes the server-wide lock ([15-cli-and-output.md](15-cli-and-output.md), CLI-014); a creation needs none. The plan is computed again under the lock, and a plan that differs from the confirmed one ends the command with exit class 4 and changes nothing.

| Option | Effect |
|---|---|
| `--yes` | Does not ask for confirmation |
| `--certificates` | Applies only changed supplied certificates: the command resolves the certificate and key secrets of the routes of the current release of the project and environment, makes the checks of [07-tls-and-request-handling.md](07-tls-and-request-handling.md) (TLS-009), delivers changed pairs and makes one change of the ingress configuration on each server, under the lock and the server-wide lock. It creates, replaces and stops no container, changes no setting of the shared ingress and asks for no confirmation; a pair that fails a check, or that the ingress rejects, never replaces a working one (TLS-010). It settles no change with unknown outcome (ING-018): where the ingress of a selected server is not `running` (ING-040), the command refuses before it changes anything, with exit class 4 and a message that names the server, the state and `starshift ingress setup`. When the outcome of its own change is unknown, it replaces nothing: the server is left `activation interrupted` with the outcome `unknown`, no further server is changed, and the command ends with exit class 5 and names `starshift ingress setup`, which settles the change |
| `--allow-ipv6-route-hazard` | As defined in [11-networking.md](11-networking.md) (NET-036) |
| `--skip-hook` | As defined in [13-hooks.md](13-hooks.md) (HKS-019); the command runs the hook points of HKS-004 |

| Outcome | Exit class |
|---|---|
| Every selected server has a running ingress with the configured settings, including the case that nothing needed to change | 0 |
| A `blocking` finding, a missing confirmation, a held lock or a plan that differs from the confirmed one, before anything changed | 4 |
| A targeted server could not be reached before anything changed | 4 |
| A change failed and the server serves as before, or again with the previous settings (ING-043) | 1 |
| Servers were changed and a later server failed, or an ingress is left `not running` | 5 |
| With `--certificates`: every server serves the resolved pairs, including the case that nothing changed | 0 |
| With `--certificates`: a check fails, a lock is held, the ingress of a selected server is not `running`, or a targeted server could not be reached, before anything changed | 4 |
| With `--certificates`: the first change of the ingress configuration failed and every server serves as before | 1 |
| With `--certificates`: some servers were changed and another failed, or the outcome of a change is unknown | 5 |

### ING-042 `starshift ingress upgrade`
**Tier:** Release 1
`starshift ingress upgrade [--yes] [--batch-size <n>] [--skip-hook <name>]` shall replace the ingress container by one of another image: the fixed image of `ingress.image` or, when the key is not set, the image that the tag of the highest supported line names when the command starts (ING-002). The command resolves the target once, to one digest for all selected servers, and records that digest with the settings in effect of each server that it upgrades. No other command changes the image, and none does so implicitly; a server whose ingress runs the target digest needs no change. Before it takes the server-wide lock on any server, the command reads the servers, pulls the target image, prints the plan (per server the running and the target image, each with its digest, its Caddy version and the version and line of its switch module, whether the signature of the target was verified (ING-002), a statement where the target is older than the running image, the projects, environments and host names that are interrupted, and the statements of ING-044) and asks for confirmation ([15-cli-and-output.md](15-cli-and-output.md), CLI-014). The checks run again under the server-wide lock, and a server on which more projects, environments or host names would be interrupted than were confirmed ends the command with exit class 4.

| Step on each server | Action |
|---|---|
| 1. Preflight | The server is reachable, the server-wide lock is obtained, the ingress is `running` (otherwise `ing.not_running`, naming `starshift ingress setup`), and the disk has room for the image |
| 2. Pull | The target image is pulled by its digest where the server does not hold it yet |
| 3. Check | The checks of ING-003, with the configuration in effect checked by the target image, before anything is stopped |
| 4. Replace | As ING-043 |

| Option | Value | Default | Effect |
|---|---|---|---|
| `--yes` | | | Does not ask for confirmation |
| `--batch-size` | Integer | 1 | Number of servers replaced at the same time (ING-044) |
| `--skip-hook` | Name | | As defined in [13-hooks.md](13-hooks.md) (HKS-019) |

| Outcome | Exit class |
|---|---|
| Every selected server runs the target image, including the case that nothing needed to change | 0 |
| A `blocking` finding, a failed check of step 1 or 3, a missing confirmation, a held lock or a plan that no longer holds, before any ingress was stopped | 4 |
| The target cannot be resolved because the registry does not answer (`ing.image_unresolved`), before anything changed | 4 |
| A replacement failed and an ingress container of the previous image serves again | 1 |
| A replacement failed and the ingress is left `not running`, or earlier servers were upgraded and a later one failed | 5 |

### ING-043 Replacement of the ingress container
**Tier:** Release 1
A replacement, by `ingress setup` or `ingress upgrade`, shall stop the old ingress container with its stop timeout (ING-007) and remove it, and then create and start a new container with the settings and the image that the command applies, the same two volumes, the edge network and every ingress network on the server, also that of a project and environment that has no route in the ingress yet or none left ([11-networking.md](11-networking.md), NET-005). No second ingress container is kept, and host names are not probed. The replacement has succeeded when the new container runs, has not restarted `5s` after its start, has loaded the stored configuration within `30s`, and has the expected bindings (ING-005). If it fails, the new container is removed and a container with the previous settings and image is created and checked in the same way; the report names the failed check and the last log lines of the failed container, the command continues with no further server, and it ends with exit class 1 when that container passes and with exit class 5, the ingress being `not running`, when it does not. The replaced image is kept on the server until the next successful `ingress upgrade` there. A replacement that was interrupted is completed by running the command again; until then ING-018 applies.

### ING-044 Interruption during a replacement, and batches
**Tier:** Release 1
Replacing the ingress container interrupts every project on the server, because the published ports can be held by one container at a time. `starshift` shall state this in the plan of every replacement and in its documentation in the terms of the table. Its test suite shall measure it: in 50 replacements under the load of ING-036 without the responses that take `2s` or longer and without the streams and WebSocket connections held open, the time in which new connections are refused, from the start of the shutdown of the old container until the new one answers, is at most `5s` in 99 % of the replacements, and no request fails outside that time; with a request that outlasts the stop timeout it is at most the stop timeout plus `5s`. `ingress upgrade` processes the servers in batches of `--batch-size`, replaces the servers of a batch at the same time, runs the `pre-batch` and `post-batch` hooks around each batch and the `on-failure` and `finally` hooks at the end ([13-hooks.md](13-hooks.md), HKS-018), and stops at the first batch in which a server fails, without touching later servers.

| Subject | Statement |
|---|---|
| Start | The interruption starts when the old container begins to shut down: from then on the ingress accepts no new connection, and a connection can be closed without a response at that moment |
| Requests in progress | They have up to the stop timeout of the ingress to finish (`ingress.stop_timeout`, default `30s`). The shutdown ends when the last has finished, at the latest at the stop timeout |
| Connections | All connections through the ingress are then closed, WebSocket connections and streams included |
| Duration | New connections are refused until the new container listens: at most the stop timeout plus `5s`, and at most `5s` when no request is in progress at the moment the old container is stopped |
| Several servers | On a single server the interruption cannot be avoided. Behind a load balancer, servers are upgraded in batches, and the `pre-batch` and `post-batch` hooks take each batch out and put it back |

### ING-045 `starshift ingress logs`
**Tier:** Core
`starshift ingress logs [--tail <n>] [--since <time>] [--until <time>] [--follow] [--no-timestamps]` shall show the log of the ingress container of each selected server, read through the Docker Engine: the messages of Caddy and the access log entries of every project on the server ([07-tls-and-request-handling.md](07-tls-and-request-handling.md), TLS-028). Each line is prefixed with the name of the server and the timestamp of the Engine; lines of different servers are not put into a common order. The command changes nothing and takes no lock. The rules of [14-operations.md](14-operations.md) for the forms and contradictions of the time options (OPR-017), for the end and the limits of following (OPR-019) and for the content of log lines (OPR-021) apply. The log of a stopped ingress container is read as well.

```
web-1 | 2026-12-29T10:15:02.184302117Z {"level":"info","logger":"http.log.access.shop", ...}
```

| Option | Value | Default | Effect |
|---|---|---|---|
| `--tail` | Integer, or `all` | `100`; `all` when `--since` is given | Number of most recent lines per server |
| `--since`, `--until` | Time, in the forms that `logs` accepts ([14-operations.md](14-operations.md), OPR-017) | No limit | Limits the lines by time |
| `-f`, `--follow` | | Off | Keeps printing new lines until interrupted |
| `--no-timestamps` | | Off | Omits the timestamp of the Engine |

| Outcome | Exit class |
|---|---|
| The log of every selected server was read | 0 |
| A server could not be read, also when another one has no ingress container | 1 |
| Every selected server was read, and one has no ingress container; the message names it, and the lines of the other servers are printed | 4 |
| With `--follow`, an interruption by a signal | 130 or 143 |

### ING-046 `starshift ingress remove`
**Tier:** Release 1
`starshift ingress remove [--yes] [--skip-hook <name>]` shall remove an ingress that is no longer used from each selected server, and is the only command that removes the ingress; `--skip-hook` is that of [13-hooks.md](13-hooks.md) (HKS-019). While any project and environment has routes on a server it refuses to act there with the finding `ing.in_use` (`blocking`), which lists them; no option overrides this, and the projects are removed first with `remove`. Otherwise, after a confirmation or with `--yes`, it stops and removes the ingress container, the edge network and the configuration of the ingress on the server; the confirmation is asked before the server-wide lock is taken, and the check for routes runs again under the lock. It deletes no volume: the plan names the two volumes as kept, states that they hold all certificates, keys and the internal certificate authority of the server, and names `starshift volume remove --ingress` ([09-stateful-services-and-storage.md](09-stateful-services-and-storage.md), DAT-043), which deletes them. An interrupted run is run again.

| Outcome | Exit class |
|---|---|
| The ingress is removed from every selected server, including the case that none existed | 0 |
| The ingress is in use, the confirmation is missing or the lock is held | 4 |
| A targeted server could not be reached before anything changed | 4 |
| Removal failed on a server | 5 |

## 8. Protection and findings

### ING-047 Protection of the shared ingress and its state
**Tier:** Core
The ingress belongs to the server, not to a project, and the rules below shall hold for every command.

Why: the volume `starshift-ingress-data` is data, not a cache. Its loss forces every certificate to be obtained again, and the limits of a certificate authority can then leave host names without a certificate for days.

| Command | Rule |
|---|---|
| `remove` of a project and environment | Removes its routes and its ingress network with the attachment of the ingress to it ([14-operations.md](14-operations.md), OPR-034 and OPR-035); its delivered files are deleted as ING-006 states. It does not stop or remove the ingress container or the edge network, even when no other project remains |
| `prune` | Never removes the ingress container, its image, the edge network or the volumes of the ingress ([14-operations.md](14-operations.md), OPR-037) |
| Any operation of a project | Stops, removes or replaces the ingress container only under the server-wide lock and only as ING-018 states |
| `volume remove --ingress` | The only command that deletes the two volumes of the ingress, and only after the ingress was removed from the server. Replacing or removing the ingress container keeps them |
| `ingress remove` | The only command that removes the ingress, and only when no project and environment has routes on the server (ING-046) |

### ING-048 Findings of the ingress
**Tier:** Core
The checks of this document shall be reported as findings ([14-operations.md](14-operations.md), OPR-023) by the preflight phase of every operation that uses the ingress, by `ingress status`, and by `doctor` when it examines servers. Each finding names the server, the observed value, the expected value and a remedy. On a server without an installed ingress, a check that compares with the settings in effect uses the settings of the creation (ING-012). `ing.image_update_available` is reported where ING-002 states, and not by the preflight phase of other operations. `name.collision` (ING-001) and `net.binding_mismatch` (ING-005) are defined by their own documents.

| Identifier | Severity | Defined in |
|---|---|---|
| `ing.not_running` | `blocking` | ING-001 |
| `ing.version_below_minimum` | `blocking` | ING-002 |
| `ing.module_missing` | `blocking` | ING-002, ING-003 |
| `ing.module_incompatible` | `blocking` | ING-002, ING-003 |
| `ing.image_update_available` | `info` | ING-002 |
| `ing.image_unresolved` | `blocking` | ING-002 |
| `ing.image_signature_invalid` | `blocking` | ING-002 |
| `ing.image_incompatible` | `blocking` | ING-003 |
| `ing.port_in_use` | `blocking` | ING-005 |
| `ing.kernel_setting_missing` | `blocking` | ING-008 |
| `ing.admin_exposed` | `blocking` | ING-009 |
| `ing.settings_differ` | `warning` | ING-011 |
| `ing.image_differs` | `warning` | ING-011 |
| `ing.snippet_missing` | `blocking` | ING-013 |
| `ing.snippet_in_use` | `blocking` | ING-013 |
| `ing.pointer_unreadable` | `blocking` | ING-019 |
| `ing.host_conflict` | `blocking` | ING-025 |
| `ing.udp_buffers` | `info` | ING-029 |
| `ing.close_delay_exceeds_drain` | `info` | ING-034 |
| `ing.in_use` | `blocking` | ING-046 |
