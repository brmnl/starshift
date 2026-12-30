# 0016. Delivery without a registry through a local registry and one reverse forwarding

**Status:** accepted
**Date:** 30 December 2026

## Context

A project may have no registry. Its images are built on the operator machine and have to reach the servers. The specification requires that every such image is delivered without a setting that enables it, and that a server downloads only the layers it does not hold (IMG-032).

The frame is given by other decisions: a server pulls by digest (record [0015](0015-images-by-digest-and-version-tags-never-moved.md)) through the Engine API (record [0007](0007-the-engine-api-over-ssh-and-fixed-scripts.md)), and the SSH connection is opened with all forwardings cleared (record [0006](0006-the-system-openssh-client.md)). `starshift` holds no registry client and no registry server (IMG-004).

The facts about OpenSSH: a control command adds a forwarding to a multiplexed connection and cancels it (F-507). With `-F none` it reads no configuration file and requests this forwarding and no other (F-007, F-003), and the master accepts it whatever its own options say (F-004). An SSH server with `GatewayPorts yes` binds a forwarding to the wildcard address whatever the client asked for (F-503).

The other way that the documents name, streaming an image through the SSH connection, is deferred ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).

## Decision

- The operator machine runs a temporary registry as one container, `starshift-transfer-<operation>`. It listens on `127.0.0.1:<registry.transfer.port>` only, and is read-only before a server can reach it (IMG-033).
- For each server that lacks an image, `starshift` adds one reverse forwarding to the shared connection, from `127.0.0.1:<port>` of the server to the registry. It is the only forwarding that `starshift` ever creates (HST-016; [docs/design/design.md](../design/design.md), section 2, item 6).
- The registry serves no image data through a forwarding before the listener on the server has been verified to be loopback. Otherwise the forwarding is cancelled and the deployment is refused (IMG-034).
- The server pulls `127.0.0.1:<port>/<image>@sha256:<digest>`, and the image gets a stable tag that is never moved (IMG-035).
- All pulls happen in the preflight phase. The forwardings and the registry are removed before the command ends (IMG-037, IMG-038).

## Consequences

- Delivery needs remote forwarding on the SSH server, a Docker Engine on both sides that accepts a registry on `127.0.0.1`, and a connection that lasts for the whole pull. A server that does not meet this is refused in the preflight phase, and a registry is configured instead. `starshift` changes no setting of the Docker daemon or of the SSH server (IMG-036; [docs/spec/00-overview.md](../spec/00-overview.md), section 6.5, limit 13).
- While a forwarding exists, every local user of the server can read the images of the registry through the port. Nothing can be pushed or changed through it. A project whose images must stay confidential from other users of its servers uses a registry (IMG-034, SEC-021).
- Building and deploying happen in one command on one operator machine with Docker. `build` publishes nothing, every `deploy` builds, and `deploy --version` and `rollback` need the images on the targeted servers (IMG-039).
- A restricted key needs the options that permit this one forwarding (IMG-036, SEC-007).
- All servers download through the uplink of the operator machine (IMG-039).
- Signature verification does not cover images that are delivered this way ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
- Two points about external components are watched: [docs/known-issues.md](../known-issues.md), entries 4 and 5.
