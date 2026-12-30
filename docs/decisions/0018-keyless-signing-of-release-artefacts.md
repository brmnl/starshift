# 0018. Release artefacts are signed with Sigstore keyless signing

**Status:** accepted
**Date:** 30 December 2026

## Context

A release consists of archives, later also packages, and a file `checksums.txt` with the SHA-256 checksum of each (DST-002, DST-003). Artefacts are produced only by the release pipeline, from a tag of the repository; none is built or uploaded by hand (DST-009). A user must be able to verify a download (DST-008).

A release can be signed with a long-lived key that the project holds, or with keyless signing, in which the signature is bound to the identity of the workflow that made it. The specification decides for the second and states that the project shall hold no long-lived signing key (DST-004). It gives no further reason.

The facts about the tooling are F-463 and F-464: the bundle format `*.sigstore.json` is the default of cosign, and a file is signed with `cosign sign-blob` and verified with `cosign verify-blob`, with a certificate identity and an issuer.

## Decision

- The release pipeline signs `checksums.txt` with Sigstore keyless signing. It publishes the signature, the signing certificate and the proof of entry in the public transparency log together as `checksums.txt.sigstore.json` (DST-004).
- The identity of the signing certificate is the release workflow at the tag, `https://github.com/brmnl/starshift/.github/workflows/release.yml@refs/tags/v<version>`, with the issuer `https://token.actions.githubusercontent.com`.
- The project holds no long-lived signing key.
- Archives and packages are verified through the signed checksum file (DST-008). A container image for CI is signed keyless with the same identity (DST-014).

## Consequences

- A signature with this identity comes only from the release workflow at a tag. DST-009 requires the same of every artefact: none is built or uploaded by hand.
- A user verifies in two steps: the signature of the checksum file with `cosign verify-blob`, with the identity and the issuer, then the archive against the checksum file. A check against the repository alone would accept an archive of any other release under the expected file name (DST-008).
- The identity holds the repository, the path of the workflow file and the tag. They are part of the commands that the documentation gives, so a change of any of them changes what users verify.
- From the Release 1 tier on, a software bill of materials and a signed build provenance are published for every archive and package. The documentation may then offer the provenance as a second way to verify (DST-005, DST-006, DST-008).
- A change of the release or signing configuration is asked for first ([AGENTS.md](../../AGENTS.md), "Boundaries").
