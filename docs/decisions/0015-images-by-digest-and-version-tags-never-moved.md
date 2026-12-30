# 0015. Images are pulled by digest, and a version tag is never moved

**Status:** accepted
**Date:** 30 December 2026

## Context

A release is one immutable, deployable unit: a version, the image digest and the rendered definition of every application service, and the routes (REL-001). A rollback deploys a release from its record on the servers and builds nothing (REL-038).

An image can be referenced by a tag or by its digest. The specification states that one version shall name one image, and that a second build of the same source can produce another digest (IMG-027). It excludes tags that move ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).

## Decision

- Every pull that `starshift` requests on a server and every container that it creates uses a reference of the form `repository@sha256:<digest>`. Nothing is pulled or run by tag on a server (IMG-008). This includes the ingress and the local registry, whose digests are constants of each release of `starshift` (ING-002, SEC-019).
- A release record holds the digest of every image (REL-001).
- In the repository of an image that it deploys, the only tag that `starshift` writes is the version tag. It looks the tag up before the push and never moves a version tag that it finds. No option overrides this (IMG-025). It creates no `latest` and no tag per environment (IMG-008).
- `starshift` contains no registry client and no registry server. Docker pushes and pulls (IMG-004).

## Consequences

- Servers run images by digest, and release records are the source of truth. A tag for the latest release of an environment does not exist ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- A version that is already published is looked up before a build, so that one version names one image (IMG-027).
- An image is published with its version tag. Publishing by digest without a tag is deferred ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
- `starshift` deletes no tag and no manifest in a registry. The retention rules of the registry must keep the images of the releases that are kept for rollback ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
- On a server an image is deleted by its digest reference, when no kept release record names it ([docs/design/design.md](../design/design.md), section 7.2, rule 5). The tags that `starshift` sets on a server are never moved and never run (IMG-008).
- A new digest of a managed component comes only with a release of `starshift`, is stated in its release notes, and is applied to a running ingress only by `ingress upgrade` (SEC-009).
