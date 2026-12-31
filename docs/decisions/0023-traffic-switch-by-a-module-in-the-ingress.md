# 0023. The traffic switch is made by a module of the project in the ingress

**Status:** accepted
**Date:** 31 December 2026

## Context

At the end of a deployment, traffic moves from the old container of a service to the new one. Record [0013](0013-ingress-changes-as-activations-of-generations.md) made this traffic switch one activation of a configuration generation, which Caddy loads by a reload, and put it behind one internal interface so that the mechanism could be replaced.

The requirements, as [proposal 0003](../proposals/0003-traffic-switch-by-a-caddy-module.md) amends them:

- no request fails at a traffic switch, and none is served by two containers (ING-030, ING-049; [docs/spec/00-overview.md](../spec/00-overview.md), section 6.1);
- a traffic switch closes no connection of another service or project (ING-034);
- the old container is stopped when no admitted request is left on it, and the report of that is exact (ING-032);
- an image of the ingress is published only if no request fails in 100 switches of the acceptance test (ING-036).

Three mechanisms were measured with the harness `internal/ingress/switchtest`, in its short form, on one amd64 machine with 4 processors that did other work during the runs, with Caddy 2.11.9 (F-899, F-900).

| Mechanism | Switches | Requests that failed | Connections of the other application that were closed |
|---|---|---|---|
| Reload of the configuration, as record 0013 decides | 10 | 84, before they reached an upstream | 100 WebSocket connections |
| The upstream address of a route is read from a file for each request (F-732 to F-734) | 180 | 0 | 0 |
| A module of the project in Caddy, which admits and counts each request | 200: five runs of 10 switches at about 310 requests per second with slow responses, and three runs of 50 switches with the old container stopped at once | 0 | 0 |

| Cost for each request (F-900) | Written address | Address from a file | Module |
|---|---|---|---|
| Highest rate in the quiet rounds, requests per second | 7,382 to 7,521 | 6,443 to 6,476 | 7,348 to 7,574 |
| Processor time of Caddy for each request, quiet rounds | 175 to 177 µs | 208 µs | 175 to 178 µs |
| Difference to the written address in the same round: median and range of 10 rounds | | 37 µs more (15 to 71) | 6 µs more (17 less to 29 more) |
| Latency at the highest rate, at 50, 90 and 99 % | 3.7 to 3.8, 7.5 to 7.7 and 12.4 ms | 4.4, 8.6 and 13.7 to 14.0 ms | 3.7 to 3.8, 7.4 to 7.7 and 12.2 to 12.7 ms |
| The step that names the upstream, alone | 20 ns | 7.8 to 12.1 µs, 14 allocations | 0.46 to 0.74 µs, 3 allocations |

With the standard load the old container was stopped about 10.0 seconds after the start of the replacement with the module, and after 11.9 seconds with the file and its two readings. The request that makes the module read its file took 70 to 100 ms, nearly all of it the start of a process in the ingress container (F-899).

What the measurements show for each alternative:

- **The reload** loses requests at every switch and closes the WebSocket connections of every project on the server (F-310; [docs/known-issues.md](../known-issues.md), entries 1 and 2).
- **The address from a file** lost no request. It costs processor time for every request: on this machine about 18 % more for each request, and about 13 % of the highest rate (F-775, F-776, F-900). Its drain is two readings of a list one second apart and no exact answer. Nothing proves that a request stays on its container: the read of the file and the count of the request are two steps of the ingress with other work between them.
- **The module** lost no request either, and the harness cannot place a request between the choice of the container and the count (F-899). No cost for each request was resolved (F-900). Its lease provably covers a request: tests halt a request between the admission and the upstream, at the table of the module and through a real Caddy in the test process, and fail when the lease is released early (F-901).

Further facts that bind the decision:

- Caddy is extended by Go modules that are compiled into its program (F-361, F-890). A handler and routes of the administration endpoint are extension points without an experimental mark; a source of dynamic upstreams and the default order of a directive carry that mark (F-892, F-893, F-895).
- A table that a module keeps in a usage pool of Caddy outlasts a reload (F-894, F-901). At a reload Caddy shuts the earlier administration server down with a limit of 10 seconds (F-895, F-903).
- No statement was found that the Go interfaces of Caddy stay compatible within a major version, and a patch release has raised the minimum Go version (F-896).
- A program built with the trial module holds the Go modules of the official program at the same versions, and the module. An image that lays the new program over the old one has 43 MB compressed in place of 25.1 MB (F-891, F-902).
- The container registry of GitHub serves public images without an account and offers no tags that cannot be moved (F-285, F-904 to F-906). The Docker Engine asks a registry for the digest of a tag without a pull (F-912).

Not measured: HTTP/3, IPv6, arm64, the full form of 100 switches, and Caddy under another user than root.

## Decision

The traffic switch is made by a module of the project in Caddy, the switch module, as [docs/design/ingress.md](../design/ingress.md) describes it (sections 3.1, 4.4 and 8).

- The module admits every request to the current container of its service in one short critical section, counts the request until it has ended completely, and hands the forwarding the upstream alias of that container for every attempt. It reads nothing for a request.
- The current container of a service with a route is named by a pointer file on the server. A traffic switch is the durable replacement of that file, followed by the request to the module to read it and by its confirmation.
- A traffic switch is no activation. It writes no generation and no marker, reloads nothing, and has no unknown outcome: the pointer file states the current container, and a repeated request changes nothing. In this point the record changes record [0013](0013-ingress-changes-as-activations-of-generations.md), whose other statements stand: every change of the ingress configuration is still one activation, and the ingress is still behind one internal interface.
- The drain asks the module whether a request that it admitted to the old container is left, and ends at the first answer that none is.
- The module is built into an image of the ingress that the project publishes as `ghcr.io/brmnl/starshift-ingress`: Caddy at one exact version with the module, built from the module files of the repository with recorded checksums, on the same minimal base as the official image. The folder `caddy/` of the repository holds the module as a second Go module.
- There is one mechanism. An ingress image without the module, or with a module of a line that a build of `starshift` does not support, is refused, and nothing falls back to a reload.
- A build of `starshift` states the lines of images that it supports and holds no version and no digest of an image. A server records the digest of its image when its ingress is created or upgraded, and only `ingress upgrade` changes it.
- The image is built, tested, signed and published by a pipeline of its own, without a manual step and without a waiting period for a new release of Caddy, of a base image or of the toolchain. The tests are the gate: an image is published only when no request failed in 100 switches of the acceptance test, on amd64 and arm64, over IPv4 and IPv6. The image is signed as record [0018](0018-keyless-signing-of-release-artefacts.md) decides for release artefacts, under the identity of the image workflow on the main branch (DST-043).
- Where `cosign` is installed on the operator machine, `starshift` verifies that signature before it installs an image, and states in the plan and in the output whether it did.

Not chosen, and not measured: a source of dynamic upstreams as the module, because its namespace is marked experimental and a source chooses an address without knowing when the request has ended; a module that watches the pointer files, because a switch would then have no confirmation; a separate repository for the module, because the harness, the module and the side of `starshift` change together; and a digest of the image as a constant of each release of `starshift`, because every release of Caddy would then need a release of `starshift`.

## Consequences

- A deployment that changes no route fails no request and touches no connection of another service or project. Limit 2 of ING-035 concerns changes of the configuration only.
- An interrupted traffic switch needs no replacement of the ingress container. The next run asks the module to read the pointer file again and drains the former container.
- The changes that remain activations keep the losses of a reload: the first deployment of a service, added and removed routes, host names, TLS settings, maintenance mode, a service that is stopped, started or replaced stop-first, and the settings of the shared ingress ([docs/known-issues.md](../known-issues.md), entries 1 and 2).
- Long-lived connections of the replaced service stay on the old container until the drain timeout and are then cut. A WebSocket client receives no close frame from the ingress at a switch.
- The counts live in the memory of the ingress process. After a restart of the ingress nothing is drained, and nothing needs to be: the restart closed every connection.
- The project maintains code that runs inside Caddy, against interfaces that carry no promise of compatibility (F-896). A release of Caddy can need a change of the module before an image can be built, and that change is work by hand.
- The project publishes and signs an image. The official Caddy image can no longer be used as it is: an image of an operator must hold the switch module, and the documentation gives the recipe (ING-003).
- The image pipeline is the only gate between a release of Caddy and a new server. A fault that the tests do not find reaches new servers, and operators who upgrade, until the image is withdrawn (DST-044). No server changes by itself (SEC-009).
- A new server trusts the registry for the digest behind the line tag unless `cosign` is installed on the operator machine ([docs/design/threat-model.md](../design/threat-model.md), T-59).
- Two servers of one project can run different images when their ingress was created at different times. `ingress status` shows it, and `ingress upgrade` or a fixed image removes it.
- Caddy becomes a dependency of the second Go module, which needs a record of its own ([plan 0003](../plans/0003-switch-module-and-ingress-image.md), step 2). The limit on the dependencies of the binary of `starshift` is not touched (SEC-030).
- The measurements are those of one machine in the short form. The acceptance test of ING-036 on both architectures decides whether the image is published ([plan 0003](../plans/0003-switch-module-and-ingress-image.md), step 6); to watch until then: HTTP/3, IPv6 and arm64.
