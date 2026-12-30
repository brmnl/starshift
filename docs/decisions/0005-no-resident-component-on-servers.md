# 0005. No resident component on servers

**Status:** accepted
**Date:** 30 December 2026

## Context

A tool that deploys to servers can keep a program of its own on each server, such as an agent or a daemon, which carries out or supervises the work there. Or it can act only while a command runs, from outside.

The principles of the specification decide between the two ([docs/spec/00-overview.md](../spec/00-overview.md), section 1). Docker Engine, BuildKit, OpenSSH and Caddy do the work, and `starshift` adds no proxy, scheduler or control plane of its own. Without `starshift`, everything it deployed keeps running and can be managed with standard Docker and Caddy commands. [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2, lists a resident component on servers as excluded for this reason.

## Decision

`starshift` installs and starts no agent, daemon, helper program or scheduled job on a server, and no resident process on the operator machine (DST-015).

A server is changed only while a command runs, over the SSH connection of that command (records [0006](0006-the-system-openssh-client.md) and [0007](0007-the-engine-api-over-ssh-and-fixed-scripts.md)). What has to outlive a command is held by Docker and by the state directory (record [0010](0010-the-state-directory.md)).

## Consequences

- A server needs an SSH server, Docker Engine, Bash, `flock` and `sync`, and no program of `starshift` (HST-037). Nothing on a server is upgraded when `starshift` is upgraded (DST-015, DST-028).
- Removing `starshift` from the operator machine has no effect on any server (DST-016).
- Nothing cleans up after an interrupted run without a further command. A leftover stays, and may run, until the next command that handles its service removes it ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2; [docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limits 1 and 2).
- Nothing acts between commands. Drift is reported when a command asks for it and is never corrected without one (OPR-013). Health is checked when a container is created, not continuously (SVC-022).
- A lock cannot be held by a program that stays on the server. It is held by a session of the SSH connection (record [0011](0011-kernel-locks-held-by-ssh-sessions.md)).
- A task whose `run` lost its connection, and a process started by `exec`, keep running on the server (TSK-018, TSK-026; [docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limit 7).
- Whatever a command could not finish is found by the next command through observation (record [0008](0008-convergence-from-observation.md)).
