# 0025. golang.org/x/crypto for the credential of the local registry

**Status:** accepted
**Date:** 1 January 2027, decided by the maintainer

## Context

A deployment without a registry delivers its images through the local registry on the operator machine, which answers only requests with a random credential of the invocation ([docs/spec/03-build-and-images.md](../spec/03-build-and-images.md), IMG-033). The registry is the official `registry` image of the Distribution project. It checks a credential with its access controller `htpasswd`, whose file holds bcrypt hashes and no other form, and it creates a password of its own and writes it to its log when the file is missing at start-up (F-1100, F-1101). `starshift` must therefore hand the registry the bcrypt hash of the credential of each invocation before the first start.

The Go standard library holds no bcrypt and no Blowfish cipher. The alternatives are an implementation of bcrypt in the project, or the package of the Go team. The project writes no cryptography of its own.

The project allows at most eight direct runtime dependencies, and each needs a decision record ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). SEC-030 states the conditions for a dependency and asks that the reason for it and a plan for replacing it are recorded.

## Decision

The bcrypt hash of the credential is made with `golang.org/x/crypto/bcrypt`, at v0.62.0 when this record is accepted (F-1107), with the lowest cost, `bcrypt.MinCost`. It is a direct runtime dependency: the sixth of at most eight. Only the package `internal/transfer` imports it, and only its package `bcrypt`.

## Consequences

- The reason for the dependency: the registry accepts bcrypt only (F-1100), the standard library holds none, and the module is maintained by the Go team. An implementation in the project would be cryptography of its own.
- The cost: the credential has 256 bits of entropy, so a higher cost adds nothing to its strength, and the registry checks the hash for every request of a pull.
- The conditions of SEC-030 hold, as read in the module at v0.62.0 on 1 January 2027. The module is maintained by the Go project, and the version is dated 15 December 2026. Its licence is BSD-3-Clause. It is written in Go without cgo, so the binaries stay statically linked (DST-001). The package `bcrypt` imports the standard library and the package `blowfish` of the same module.
- The module requires `golang.org/x/sys` and `golang.org/x/term`, which the project requires already, and names `golang.org/x/net` and `golang.org/x/text`, of which no package of this project imports anything; the module graph gains no other module.
- What would replace it: a registry with another access controller, or an implementation of bcrypt behind the function `passwordEntry` of `internal/transfer`. No other package changes, because none imports the module.
- The integration test of the local registry (`internal/transfer`, `TestIntegrationLocalRegistry`) shows that the pinned registry accepts a hash that the package makes.
- The allow-list of dependencies in `.golangci.yml` names the package `golang.org/x/crypto/bcrypt` alone. An import of it outside `internal/transfer` is not prevented by a tool and is checked in review.
- An upgrade of the module is a change of a dependency and is asked for first ([AGENTS.md](../../AGENTS.md)).
