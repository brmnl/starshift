# 0009. One current container per service, changed by one durable write

**Status:** accepted
**Date:** 30 December 2026

## Context

A run is continued from what the next command observes (record [0008](0008-convergence-from-observation.md)). That command must be able to tell, for every service, which container counts and which containers an interrupted run left behind. The specification adds that a route points only to a container that has passed its readiness check ([docs/spec/00-overview.md](../spec/00-overview.md), section 6.1) and that no container is started a second time (SVC-025, STA-021).

The behaviour of Docker Engine sets the frame ([docs/design/design.md](../design/design.md), section 2, item 7):

- A create or start request whose client is gone has an indeterminate outcome (F-514, F-513). A stop or restart request runs to completion (F-095, F-510).
- A removal with force kills and removes in one request, and its answer means that the container is gone (F-658). A start that arrives later fails (F-534).
- The daemon starts no container that never ran (F-085), and none with the restart policy `no` (F-535).
- Labels are fixed for the life of a container (F-113).

## Decision

- Each service has at most one current container on a server, defined once: where the live ingress generation has an entry for the service, the container that the entry names as its upstream; otherwise the container that the record of the service names ([docs/design/design.md](../design/design.md), section 4.2).
- The current container changes by one durable write, which is complete before the next step: the replacement of `live.caddy`, or the write of the record. A stop-first replacement has two such writes, the mark and the promotion (section 5; section 10, invariant 5).
- Containers are found by their labels, never by parsing a name. A request names a container by an identifier that the same run received (section 4.3, R1 and R3).
- A container of the service that is neither current nor the successor that the present step created is a leftover. It is never routed to and never started, and it is removed, with force, before anything else is done for the service (R2; section 10, invariant 2).
- A container is started once, by the identifier of its create answer. No container is started a second time, none is renamed, and no stop or restart request is sent (R3, R4).

## Consequences

- After an interruption only the three cases of section 5.7 exist: the current container unchanged, the new container current, or a service that is being replaced.
- Every start creates a new container: in `service start`, in `service restart`, after a failed stop-first replacement and in `recover --abort`. It needs the image and the secret sources of the release. A stopped container is kept only for its log (SVC-025; [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- A container name carries a new suffix at every creation. The ingress addresses a container only by its upstream alias, which belongs to one container and has at most 63 characters (R3, step 1; F-728; NET-012).
- An object that has a needed name without the labels is never taken over. The finding is `name.collision` (SEC-024).
- An overlapping replacement runs two containers side by side until the former one is retired. A server needs the capacity for both ([docs/spec/00-overview.md](../spec/00-overview.md), section 6.2).
- The forced removal is the barrier against late requests. The design assumes that a daemon carries out or rejects a request it has received without unbounded delay, and claims no more (section 11, limit 6).
- An acknowledgement of Docker is not durable across a power failure of the server: a removed container can exist again, or a new one be missing (section 11, limit 10).
