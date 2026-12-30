# 0008. Convergence from observation, without a journal

**Status:** accepted
**Date:** 30 December 2026

## Context

A changing command can end at any point: the process is killed, the connection is lost, the server restarts. The specification requires that a failed deployment leaves the previous release serving, and that running a command again after an interruption completes it ([docs/spec/00-overview.md](../spec/00-overview.md), section 1, principle 4; STA-020, STA-021).

[docs/design/design.md](../design/design.md), section 1, states what cannot be relied on. The `starshift` process is not trusted to survive or to report an outcome after an interruption, and the SSH connection is not trusted to stay up. A request that was sent can take effect after its client is gone (section 2, item 7).

A tool can continue an interrupted run from a journal of the steps it took, or from what it finds on the server.

## Decision

Every changing command converges a server towards a wanted state from what it observes. Nothing records how far a run came ([docs/design/design.md](../design/design.md), "Principle" and section 3.1).

- The wanted state is the release to run, the value `wanted` of each service, and the authorised definition of each stateful service. The observed state is the containers with the labels of the project and environment, the current container of each service, the live ingress generation and the state files (section 4.1).
- Every procedure starts by observing and by clearing leftovers (section 5).
- The plan is computed under the lock from the configuration and the observation of that moment, never from a plan computed earlier (REL-013).
- `recover` has no logic of its own: `--resume` and `--abort` run a deployment or a rollback (section 8).

## Consequences

- After an interruption, the same command run again completes the run. An interrupted run refuses no command, and no command waits for a time to pass (STA-020, STA-021).
- Only two things that a run can leave refuse commands: a hook entry with unknown outcome (record [0017](0017-hook-entries-recorded-in-a-gate.md)) and a missing or unreadable record (STA-005).
- The next run finds one of three cases, and no other, because the current container changes by one durable write (section 5.7; record [0009](0009-one-current-container-changed-by-one-durable-write.md)).
- A container that an interrupted run left is never used, because nothing is known about requests still pending for it (section 4.2). A run that died after a traffic switch leaves the former container to the next run, which retires it without the drain. A new container that a run started before it died runs until the next run removes it ([docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limits 1 and 2).
- A change of the ingress whose outcome is unknown is not guessed. The ingress container is replaced (record [0013](0013-ingress-changes-as-activations-of-generations.md)).
- Plans are not stored and applied later ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2). A journal of an interrupted run is listed there as deferred (section 1).
- Every procedure has to be safe at every step boundary. Fault-injection tests interrupt an operation at each boundary and check that the next run converges ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Testing").
