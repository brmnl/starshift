# Decision records

One page per significant technical decision. A record states why the project is the way it is, so that the question is not opened again without new facts.

## When a record is needed

- A dependency is added or replaced ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies").
- A choice is made between designs that differ in what they guarantee, cost or exclude.
- A choice binds later work, such as a format, a protocol or a tool of the build.

A change in behaviour needs a proposal in [docs/proposals/](../proposals/README.md), not a decision record. A fact about an external component belongs in [docs/design/assumptions.md](../design/assumptions.md).

## File name

`NNNN-short-title.md`, with a four-digit number in the order of acceptance and a title in lower case with hyphens. A number is never reused.

## Format

```
# NNNN. Title

**Status:** accepted
**Date:** 30 December 2026

## Context

What makes a decision necessary: the requirements, the constraints and the
options that exist. Requirements are named by their identifiers and facts by
their entries in docs/design/assumptions.md.

## Decision

What is decided, in the present tense.

## Consequences

What follows from the decision: what becomes easier, what becomes harder,
what is excluded and what has to be watched.
```

The status is `proposed` while a record is under discussion, `accepted` once it is merged with that status, and `superseded by NNNN` when a later record replaces it.

## Changing a decision

An accepted record is never edited, apart from its status line. A decision is changed by a new record that names the record it supersedes.

## Records

| Record | Decision |
|---|---|
| [0001](0001-cobra-for-the-command-line.md) | The command line is built with cobra |
| [0002](0002-yaml-library.md) | The configuration file is read with `go.yaml.in/yaml/v4`, which only `internal/config` imports |
| [0003](0003-terminal-library.md) | Terminals are detected with `golang.org/x/term`, which only `internal/output` imports |
| [0004](0004-go-and-one-static-binary-per-platform.md) | `starshift` is written in Go and built with CGO disabled, as one static binary per platform |
| [0005](0005-no-resident-component-on-servers.md) | No agent, daemon or helper program is installed on servers |
| [0006](0006-the-system-openssh-client.md) | Servers are reached through the system OpenSSH client, with a generated configuration and enforced options |
| [0007](0007-the-engine-api-over-ssh-and-fixed-scripts.md) | Docker is driven through the Engine API over the SSH connection, and everything else on a server is done by fixed scripts |
| [0008](0008-convergence-from-observation.md) | Every changing command converges from what it observes; there is no journal of steps |
| [0009](0009-one-current-container-changed-by-one-durable-write.md) | A service has one current container, which changes by one durable write; containers are found by label and started once |
| [0010](0010-the-state-directory.md) | The state directory is the only memory outside Docker, and its files are replaced durably |
| [0011](0011-kernel-locks-held-by-ssh-sessions.md) | Locks are kernel locks held by a session of the SSH connection; there is no lock service |
| [0012](0012-one-shared-caddy-container-per-server.md) | The ingress is one shared Caddy container per server |
| [0013](0013-ingress-changes-as-activations-of-generations.md) | Every change of the ingress is one activation of a configuration generation, and the traffic switch is behind one internal interface |
| [0014](0014-stateful-services-change-only-through-an-explicit-update.md) | Stateful services change only through an explicit update, and only `volume remove` deletes a volume |
| [0015](0015-images-by-digest-and-version-tags-never-moved.md) | Images are pulled by digest, and a version tag is never moved |
| [0016](0016-delivery-without-a-registry.md) | Without a registry, images are delivered through a temporary local registry and one reverse forwarding |
| [0017](0017-hook-entries-recorded-in-a-gate.md) | Hook entries are recorded in a gate, and an unknown outcome is settled only by the operator |
| [0018](0018-keyless-signing-of-release-artefacts.md) | Release artefacts are signed with Sigstore keyless signing; the project holds no long-lived signing key |
| [0019](0019-developer-certificate-of-origin.md) | Contributions are accepted under the Developer Certificate of Origin, without a contributor licence agreement |
| [0020](0020-pinned-tools-for-the-checks.md) | The linter runs as the released binary verified against committed checksums; the other tools are pinned in `tools/go.mod` |
| [0021](0021-requirement-coverage-through-a-list-that-only-shrinks.md) | Requirement coverage is enforced through a list of incomplete requirements that only shrinks |
| [0022](0022-moby-client-for-the-engine-api.md) | The Engine API is spoken with the Go client of the Moby project, `github.com/moby/moby/client` with `github.com/moby/moby/api`, which only one package below `internal/engine` imports |
| [0023](0023-traffic-switch-by-a-module-in-the-ingress.md) | The traffic switch is made by a module of the project in Caddy, in an image of the ingress that the project publishes; a traffic switch is no activation |
| [0024](0024-caddy-as-the-dependency-of-the-switch-module.md) | The switch module is a Go module of its own in the folder `caddy/`, whose direct requirements are Caddy and its logging package; the binary of `starshift` gains no dependency |
| [0025](0025-x-crypto-for-the-credential-of-the-local-registry.md) | The bcrypt hash of the credential of the local registry is made with `golang.org/x/crypto/bcrypt`, which only `internal/transfer` imports |
