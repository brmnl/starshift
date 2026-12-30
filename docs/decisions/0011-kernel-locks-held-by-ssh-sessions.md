# 0011. Locks are kernel locks held by a session of the SSH connection

**Status:** accepted
**Date:** 30 December 2026

## Context

Two operations must not change the same project and environment on a server at once, and changes of the shared ingress of a server take place one after another (STA-008, STA-013). After `starshift` is killed or its connection is lost, the lock has to become free without a command and without a waiting time for the next command (STA-011).

No program of `starshift` stays on a server (record [0005](0005-no-resident-component-on-servers.md)), and neither the process nor the SSH connection is trusted to survive ([docs/design/design.md](../design/design.md), section 1).

The facts about Linux: only one process can hold an exclusive `flock` on a file (F-403), and the lock ends when every descriptor of the open file is closed (F-404). `flock(1)` is part of `util-linux` (F-406, F-407). The `read -t` of Bash 4.0 or later returns after its timeout on a pipe or socket (F-705).

## Decision

The locks are those of [docs/design/locking.md](../design/locking.md). There is no lock service, and a lock has no time limit.

- A lock is an exclusive `flock` on an empty lock file below `locks/` in the state directory. Lock files are never deleted, renamed or replaced (section 2).
- Each lock is held by one session of the SSH connection, which runs a constant script. The lock ends with that session, or with a restart of the server (section 3).
- `starshift` sends a heartbeat every `10s`. The session ends itself when none arrived for `30s` (section 3).
- A step lock orders acquisitions and file changes: a lock is acquired only under the exclusive step lock, and a protected file is changed only under the shared one (sections 3 and 5).
- Every fixed script checks, before it changes a file, that the holder file names its operation and that the kernel lock is held (section 5).
- Whether a lock is held is determined by the kernel lock, never by a holder file or a time (section 10, invariant 2). The holder file names the holder.

## Consequences

- A lock is normally free about `35s` after its holder was killed or cut off. No bound is claimed for a blocked session (section 3; STA-011).
- A file change of an earlier holder can neither overlap with nor follow the acquisition by a new holder.
- The locks protect files in the state directory, not Docker objects. A request that the Docker daemon or Caddy has already received is not held back. A new holder therefore clears every leftover and replaces the ingress container after an activation with unknown outcome (records [0009](0009-one-current-container-changed-by-one-durable-write.md) and [0013](0013-ingress-changes-as-activations-of-generations.md)).
- The locks are advisory. They bind invocations of `starshift` only, and `exec`, `server exec` and `server shell` take none (STA-015; section 9).
- A server needs Bash 4.0 or later, `flock` and a local file system for the state directory. A network file system is refused, because locks are emulated differently there (section 2; STA-002).
- A held lock refuses a command at once and names the holder. `--lock-wait` retries (STA-009, STA-010).
- An operation that holds the lock and the server-wide lock uses two of the 8 sessions of its connection (section 3).
- Eviction is cooperative. The session of another account is not ended by `lock evict` (section 8).
- A fixed script that hangs keeps the shared step lock, and every acquisition then fails after `60s` (section 9).
