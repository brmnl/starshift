# 0014. Stateful services change only through an explicit update, and only one command deletes a volume

**Status:** accepted
**Date:** 30 December 2026

## Context

A deployment replaces an application service whenever its definition or image changed. When a stop-first replacement fails, a container of the previous release is created on the same data. For a service such as a database nothing can return automatically in this way (DAT-001): once a new version has started, it may already have changed the data (DAT-017).

Docker Engine protects data only in part. A volume can be mounted for writing by several containers at once (F-539). A volume path of an image that no mount covers gets an anonymous volume (F-128), and the removal that `starshift` uses deletes the anonymous volumes of a container (F-654).

## Decision

- A service marked `stateful: true` is created by a deployment where it is missing, and is otherwise left as it is by `deploy`, `rollback` and `recover` (DAT-008; [docs/design/design.md](../design/design.md), section 5.4).
- Its container is created from the authorised definition in its record. That definition changes only through an explicit update: `service update`, or `deploy --update-stateful` (section 5.5; section 10, invariant 7).
- An update does everything that can fail without interrupting the service before its point of no return: the checks, the pull of the image, a trial container without the mounts, the `pre_update` entries. Then the old container is removed and the new one created. After a failure no other definition is tried (DAT-014; section 5.5, step 8).
- An update that was interrupted or has failed is completed only by `service update`, `service update --previous` or `service start` (DAT-018).
- Only `volume remove` deletes a volume that `starshift` manages. An external volume is never deleted. `remove` keeps every volume and removes a stateful service only when the command names it (DAT-039; section 10, invariant 8).

## Consequences

- A change of the configuration of a stateful service has no effect until an update is asked for. `status` shows it as a pending change (section 12, item 7).
- An update interrupts the service: its routes answer 503 from the point of no return until the new container is current ([docs/spec/00-overview.md](../spec/00-overview.md), section 6.2).
- No previous container is kept. `service update --previous` returns to the previous definition with a new container and changes no data (DAT-019). `starshift` changes no data and no schema, and a rollback reverts none (DAT-045).
- A deployment leaves a service with an open update as it is and reports it. Services that need it are held back, and the others proceed (section 7.2, rule 6).
- A stateful service is refused when its image declares a volume path that no declared volume or bind mount covers (DAT-030).
- The first creation needs every server of the inventory to be reachable, for the check for a second instance. A server that left the inventory is not checked (DAT-044; section 11, limit 5).
- The check for another writer to a volume is made under the lock of one project. Two projects that declare the same external volume and are deployed at the same moment are not excluded from each other (DAT-028; section 11, limit 11).
- The deletion of an interrupted `volume remove` can be carried out late (DAT-040; section 11, limit 9).
- The trial does not test the mounts ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
