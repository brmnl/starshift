# 0006. The system OpenSSH client

**Status:** accepted
**Date:** 30 December 2026

## Context

`starshift` reaches a server only over SSH ([docs/spec/00-overview.md](../spec/00-overview.md), section 1). Two kinds of client exist: the OpenSSH client of the operator machine, started as a program, or an SSH library inside the binary. F-449 records what such a library for Go offers.

The specification decides for the first: `starshift` runs the OpenSSH client of the operator machine, so that its trust and authentication apply, and contains no SSH implementation (HST-009; [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).

The client reads configuration files by itself, and a configuration can run local commands (F-036) and hold forwardings (F-001). Its use therefore needs control over what it reads and does. [docs/design/design.md](../design/design.md), section 2, states how.

## Decision

`starshift` starts the system `ssh`, version 8.9 or later, and holds no SSH implementation.

- The client gets a generated configuration file with `-F`, so that it reads no other file by itself (F-008). With the operator profile the generated file includes the SSH configuration of the operator and the system-wide one. With the isolated profile it includes neither (HST-010).
- Enforced `-o` options win for every single-valued option (F-481): `StrictHostKeyChecking=yes`, `UpdateHostKeys=no`, `ClearAllForwardings=yes`, `PermitLocalCommand=no`, and `BatchMode=yes` only when no terminal is present. HST-012 owns the full list.
- The client is started with a minimal environment, because `SendEnv` cannot be cleared from the command line (F-488, F-489; HST-013).
- There is one multiplexed connection per server. Every remote command is a session of it, and at most 8 sessions are used (F-041).

## Consequences

- Agent keys, key files, certificates and hardware-backed keys work as far as the client supports them, and its questions go to the terminal when one is attached (HST-019). With the operator profile the SSH configuration of the operator applies (HST-010).
- The OpenSSH client is a prerequisite of every command that contacts a server. A missing, older or other client ends the command with exit class 4 (HST-009, DST-017). The tested versions are stated for each release (DST-021, DST-022).
- The design depends on the behaviour of the client. Each statement about it refers to a fact of the section "OpenSSH" of [docs/design/assumptions.md](../design/assumptions.md), which also lists the points that are still open.
- Not every option can be enforced on the command line. A jump server is checked by an `ssh` process of its own, which takes its options from the generated file and not from the command line (F-715, F-716). The generated file therefore sets the enforced options for every hop (HST-011, HST-012).
- A server must permit 8 sessions per connection (HST-037).
- Password authentication, agent forwarding, further forwardings, and a proxy command or raw SSH options in the project configuration are excluded (HST-014, HST-016, HST-019). A proxy command can be set in the SSH configuration of the operator.
