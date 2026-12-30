# 0010. The state directory as the only memory outside Docker

**Status:** accepted
**Date:** 30 December 2026

## Context

Some things that `starshift` has to remember are not in Docker: which release a server runs, the authorised definition of a stateful service, which hook entries completed, the configuration of the ingress, who holds a lock. No program of `starshift` stays on a server (record [0005](0005-no-resident-component-on-servers.md)).

The specification requires that everything remembered about a server outside Docker is on that server, as text files that a person reads with standard tools, and that nothing is kept on the operator machine in its place, so that every operator sees the same state (STA-001).

Every state file is to be replaced durably ([docs/design/design.md](../design/design.md), section 10, invariant 9). The facts about a durable change on Linux: a flush of a file does not make its directory entry durable (F-396); a rename replaces a file atomically (F-408); `sync` flushes the files and directories given as operands from GNU coreutils 8.24 on (F-398, F-400).

## Decision

- Each server has one state directory, `/var/lib/starshift`, with the layout of [docs/design/design.md](../design/design.md), section 3.1. A server stores nothing else outside Docker, and there is no record of steps.
- Records are JSON files that carry a format number. Unknown fields are ignored, and a higher format than the binary supports refuses every changing command (section 3.3).
- A file is changed by a fixed script, after the check of the lock (record [0011](0011-kernel-locks-held-by-ssh-sessions.md)): a temporary file in the same directory is written and flushed, renamed over the final name, and the directory is flushed (section 3.2). Lock files, the audit log and the kept log tail of a run's own task container are the exceptions.
- A file that cannot be parsed is never repaired silently. Each file has a stated effect and a named repair (section 3.4; STA-005).

## Consequences

- Operators with different accounts and machines share one state. It depends on the home directory of no account (STA-003).
- The location is fixed, so that every invocation finds the same locks and records ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- A server needs a `sync` that accepts operands and a local file system for the directory. `server setup` creates it, and every other changing command is refused without it (HST-037, STA-002).
- The state format is a public interface with a version (DST-024). Release 1 has one format and no conversion command (STA-004, DST-027).
- Every account with access to the state directory can change its files, the audit log included ([docs/design/locking.md](../design/locking.md), section 9; STA-027).
- No file holds a secret value. A kept log tail holds what its container printed (STA-001).
- A release record is the source of every creation and never the statement of what runs. What runs is observed (record [0008](0008-convergence-from-observation.md)).
- The durable change covers the state files only. An acknowledgement of Docker is not durable across a power failure of the server ([docs/design/design.md](../design/design.md), section 11, limit 10).
