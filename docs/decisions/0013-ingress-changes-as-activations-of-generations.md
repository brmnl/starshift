# 0013. Every change of the ingress is one activation of a configuration generation

**Status:** accepted
**Date:** 30 December 2026

## Context

The shared ingress (record [0012](0012-one-shared-caddy-container-per-server.md)) is changed by deployments, by maintenance mode and by the ingress commands of every project on a server. The specification requires that:

- the ingress serves the stored configuration after a restart of its container or of the server, without `starshift` (ING-015);
- a change is loaded as a whole or not at all (ING-016);
- a change with unknown outcome is not guessed (ING-018);
- the traffic switch of a replacement is one change of the ingress configuration (ING-030).

The facts about Caddy and Docker Engine: a rejected reload leaves the old configuration active (F-687), and loads never interleave (F-619). A `caddy reload` that is run by exec is not ended when its client disappears (F-516), and its request has no timeout (F-615). It can therefore load its configuration later, and Caddy offers no way to refuse it. A forced removal of the container ends every process in it (F-665, F-701), and an exec for a removed container cannot start (F-664).

## Decision

The mechanism is that of [docs/design/ingress.md](../design/ingress.md).

- The configuration is kept as numbered generations of Caddyfile text in the state directory. A generation is never changed after it is written. `live.caddy` is a regular file, a copy of the main file of the live generation, and the ingress container starts from it (section 2).
- Every change, by any command, is one activation under the server-wide lock: a new generation is computed as a copy of the live one with the files of this operation replaced, written durably, checked with `caddy adapt`, marked as started, and loaded with `caddy reload` by exec (section 4.2).
- When the reload succeeds, `live.caddy` is replaced. This is the durable point at which current containers change (record [0009](0009-one-current-container-changed-by-one-durable-write.md)). When Caddy rejects the generation, nothing has changed.
- Any other outcome is unknown and is never trusted. The ingress container is removed with force and created again from the generation that `live.caddy` names, before the ingress is used again. The forced removal is the barrier against a late reload (sections 1 and 4.3).
- The traffic switch is behind one internal interface of the engine: settle and read the entries, attach the ingress to a network, activate, drain. The procedures reach the ingress through these operations only, so that the mechanism can be replaced without changing its callers (section 4).

## Consequences

- The ingress always serves one complete generation whose upstreams have all passed readiness, also after an interruption (section 5).
- After an activation with unknown outcome, the next command that uses the ingress of that server, of whatever project, replaces the ingress container. Requests to all projects there are refused for some seconds, also when the change had completed (ING-018; [docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limit 3). Settling such a change without a new container is deferred ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
- Every activation is a reload. The limits of a reload are limits of the traffic switch: ING-034 and ING-035 state them, and [docs/known-issues.md](../known-issues.md), entries 1 and 2, name what is watched.
- The acceptance test of ING-036 counts the requests that fail at a switch before they reach an upstream. Before the first public release that number is looked at. If it is not close to zero, the traffic switch gets another mechanism behind its interface ([docs/known-issues.md](../known-issues.md), entry 1).
- The configuration that runs inside the ingress is not compared with the recorded one. A change made by hand there is not reported and is overwritten by the next activation (ING-035, limit 8).
- No generation has an `admin` section, and operator-defined global options must not contain one (section 2, item 3; section 12, item 9).
- The live generation and the 5 generations before it are kept (ING-014).
