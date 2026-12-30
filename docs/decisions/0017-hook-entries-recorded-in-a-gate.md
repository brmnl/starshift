# 0017. Hook entries are recorded in a gate, and an unknown outcome is settled by the operator

**Status:** accepted
**Date:** 30 December 2026

## Context

A command that is run again continues from what it observes, and nothing records how far a run came (record [0008](0008-convergence-from-observation.md)). A `pre-switch` entry of a release, or a `pre_update` entry of a stateful update, is a command of the user, such as a database migration. Such an entry must not run a second time unnoticed, and whether it completed cannot always be observed (HKS-015).

The specification therefore requires a record of these entries on the servers, and that an entry with unknown outcome is never run, and never taken as completed, without the answer of the operator (HKS-015, DAT-015, STA-024).

## Decision

The record is the gate of [docs/design/design.md](../design/design.md), section 7.3.

- A gate is a file in the state directory: one per release for the `pre-switch` entries, on every targeted server, and one per stateful service for the `pre_update` entries of its open update, on the server of the service.
- Before an entry starts, it is written as `started`, durably on every server of the gate. When it ended, it is written as `completed` or `failed`. An entry runs only after the one before it is `completed`.
- A run reads the gates of its targeted servers before it changes anything. An entry that is `completed` on any of them is never run a second time.
- An entry that is `started` and `completed` on no server is settled by observing its container: an exited container gives its exit status, and a running one is waited for. Where the container does not exist or is in the state `created`, or the entry ran on the operator machine, the outcome is unknown.
- An entry with unknown outcome is never run automatically. `deploy`, `rollback`, `service update` and `remove` are refused with exit class 4 until `recover --hooks completed` or `recover --hooks rerun` settles it.
- An entry is identified by its name, otherwise by its position in the list of `pre-switch` declarations. That list is part of the manifest of the release, so a changed list is another release (section 3.3).

## Consequences

- A deployment that is continued does not repeat a completed entry (STA-023).
- An entry with unknown outcome is one of the two things an interrupted run can leave that refuse commands (STA-020).
- An entry that ran on the operator machine and is recorded as `started` only has an unknown outcome: no container exists to observe. The operator decides (section 7.3, rules 4 and 5).
- The gate is recorded only on the servers a run targets. A later run that targets only other servers may run `pre-switch` entries a second time, and its plan warns ([docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limit 4).
- An entry that was skipped with `--skip-hook` is recorded as `skipped`. It does not count as completed, and a later run without the option runs it (section 7.3, rule 6).
- A gate that cannot be read counts every entry as `started` with unknown outcome (section 3.4).
- A `pre-switch` gate lasts as long as a server keeps a release record of its release (HKS-015).
