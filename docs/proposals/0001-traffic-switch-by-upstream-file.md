# 0001. Traffic switch by an upstream file

**Status:** rejected
**Issue:** #48

Rejected on 31 December 2026: [proposal 0003](0003-traffic-switch-by-a-caddy-module.md) replaces this proposal, because open decision D-076 was answered with a module of the project for Caddy and not with the upstream file.

## Problem

A deployment replaces the container of a service with a route by a traffic switch. The specification makes the switch one change of the ingress configuration (ING-030), and the design carries it out by a reload ([docs/design/ingress.md](../design/ingress.md), section 4).

The measurement of tasks S1 and S2 ([plan 0002](../plans/0002-implementation-and-tests.md), "Progress and decisions") shows what a reload costs with the tested ingress version, at 310 requests per second with `20ms` of latency:

- About 9 requests fail at each switch before they reach an upstream: on new connections, on kept connections and over HTTP/2.
- Every WebSocket connection through the ingress of the server is closed, of every project (ING-034).
- A WebSocket client that reconnects at once is sometimes reset.

No request that was passed to an upstream failed, so the guarantee of ING-030 to ING-033 holds. The limits of ING-035 are larger than "close to zero", which is the gate of [plan 0001](../plans/0001-first-release.md), step 6. A deployment happens often, and every one of them pays this cost on every server.

## Proposed behaviour

The upstream of a route is no longer written into the ingress configuration. The configuration names a file, one for each service with a route, and the ingress reads the upstream from that file for each request (F-732, F-733). The file holds the upstream alias of the current container and nothing else.

- **A traffic switch** is the durable replacement of that file by rename. Nothing is reloaded.
- **What a user observes at a switch:** no request fails because of the switch, on any kind of connection. Connections of other services and other projects are not touched: no WebSocket connection of another project is closed.
- **Requests in progress** on the old container finish within the drain, as today. The ingress counts them under the address of the old container, so the drain reads the same list (F-733).
- **Long-lived connections of the replaced service** (WebSocket connections, event streams) stay on the old container until the drain timeout and are cut when it stops. Today a WebSocket connection is closed by the ingress with a close frame at the switch.
- **Readiness** is checked from inside the ingress container before the switch, as today (ING-031).
- **A reload remains** for what changes the configuration itself: the first deployment of a service, added and removed routes, host names, TLS settings and certificates, maintenance mode, a service that is stopped or being replaced stop-first, and the settings of the shared ingress. These keep the limits of ING-035 as they are.
- **The current container** of a service with a route is the one that the upstream file names. It changes at one durable point, the rename, which is also the moment at which traffic moves. Today traffic moves at the reload and the current container changes afterwards.
- **After an interruption** nothing needs settling for a switch: before the rename the old container is current and serving, after it the new one. A switch has no change with unknown outcome, so it never leads to the replacement of the ingress container (limit 3 of the overview, section 6.5, then concerns only reloads).

## Specification changes

The wording is written with the maintainer after the decision. In outline:

| Requirement | Change |
|---|---|
| ING-014, ING-015 | The configuration on the server gains the upstream files, which are outside the configuration generations. The ingress serves the stored configuration and the upstream files |
| ING-016, ING-017, ING-018 | Apply to changes of the configuration. A traffic switch is no such change and has no unknown outcome |
| ING-023 | The upstream of a route is the container that the upstream file of its service names |
| ING-030 | The traffic switch is the one durable replacement of the upstream file |
| ING-034 | Only a change of the configuration closes WebSocket connections; a traffic switch closes none. The connections of the replaced service end with the drain |
| ING-035 | Limit 1 (WebSocket connections) and limit 2 (requests accepted and not yet passed on) concern changes of the configuration, not the traffic switch |
| ING-036 | The row on long-lived connections to the replaced application changes; the measured value is expected to be zero |
| Overview, sections 6.1, 6.2 and 6.5 | Follow the requirements above |
| Design | [docs/design/ingress.md](../design/ingress.md), sections 2 to 5 and 8, and [docs/design/design.md](../design/design.md), sections 4.2 and 5.1: the upstream file, its durable change under both locks, and the definition of the current container |

## Open points of the proposal

- The read of the upstream file costs processor time in the ingress for each request (F-775, F-776). Measured with a trivial upstream, without added latency and without a switch, on one amd64 machine with 4 cores that ran other work at the same time: the route with the file used 97 ± 29 microseconds more processor time for each request at 100 requests per second and 55 ± 8 at 1,000 over HTTP/1.1 with kept connections, and 118 ± 62 and 34 ± 10 over HTTP/2 (mean and 95 % interval over 8 to 15 pairs of runs of 30 seconds). That is 6 to 14 % of the processor time of the ingress for such a request: about 1 % of one processor at 100 requests per second and 3 to 6 % at 1,000. At 10,000 requests per second, which the machine could not drive, the same cost for each request would be a third to a half of one processor. The median latency rose by about 0.1 ms at 100 requests per second while the machine was otherwise calm; over all pairs the rise is 0.04 to 0.1 ms and is not resolved from zero. No difference in the 95th and the 99th percentile was resolved, within ± 0.1 to ± 0.8 ms at 100 requests per second and ± 0.6 to ± 1.8 ms at 1,000. Not measured: an application that does work of its own, with which the share falls; upstream files on a disk file system, where the files of the measurement were in memory; arm64; a machine without other work; and the highest rate that the ingress serves, which more processor time for each request lowers.
- The behaviour of long-lived connections of the replaced service is derived from the source of the ingress, not measured.
- The measurement ran in its short form on one amd64 machine, without HTTP/3 and without arm64. The full acceptance test of ING-036 decides.
- The provider of file placeholders has an option in the source that is marked experimental (F-732). Each new ingress version is checked for it with the test `TestUpstreamFile`.
- An upstream file that is missing, empty or malformed answers 502 (F-734). The file must exist before its route is loaded, and it is only ever replaced as a whole.

## Alternatives considered

Measured with the same harness; the numbers are requests that failed before an upstream in 10 switches.

| Alternative | Result | Why not |
|---|---|---|
| The reload, as designed | 86, 90, 91 | The problem above |
| A change of one address through the administration endpoint | 97, 96, 93 | It is a reload of the whole configuration (F-735), and ING-015 keeps the administration paths for the stored configuration |
| The reload with a shutdown delay and a grace period | 83, 89, 93 | The delay is not applied on a reload (F-736) |
| Dynamic upstreams with the name resolution of Docker | Not measured | An alias cannot move without disconnecting the old container, which cuts its requests (F-737, F-739) |
| A second ingress instance in front that sends refused requests again | 1, 3, 0; none with POST requests sent again from buffered bodies | A second container and a second hop for every request; a request that is not idempotent can be sent twice; WebSocket connections are still closed (F-738) |
| To wait for a change of the ingress software | Unknown | [docs/known-issues.md](../known-issues.md), entry 1: open, without a release |
