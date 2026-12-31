# 0024. Caddy as the dependency of the switch module

**Status:** accepted
**Date:** 31 December 2026

## Context

Record [0023](0023-traffic-switch-by-a-module-in-the-ingress.md) decides that the traffic switch is made by a module of the project in Caddy. A module of Caddy is a Go package that is compiled into the program of Caddy (F-361), so its code imports Caddy. The project allows at most eight direct runtime dependencies of the binary of `starshift`, and every dependency needs a record (SEC-030, [CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). The maintainer approved a second Go module that depends on Caddy.

| Subject | Fact |
|---|---|
| Module | `github.com/caddyserver/caddy/v2`, licence Apache-2.0 |
| Version | v2.11.9 of 5 November 2026, the newest release on 31 December 2026 (F-930) |
| What it brings in | 147 Go modules in the program of Caddy with the build tags of its release (F-931). The module file of the folder `caddy/` lists them as indirect requirements, at the versions that Caddy v2.11.9 requires |
| Second direct requirement | `go.uber.org/zap`, the logging package whose logger the interfaces of Caddy hand out. Caddy requires it; the module adds no version of its own |
| Compatibility | No statement was found that the Go interfaces of Caddy stay compatible within a major version (F-896). The module uses the extension points that carry no experimental mark (F-892 to F-895, F-934) |

## Decision

1. **A Go module of its own.** The folder `caddy/` holds the module `github.com/brmnl/starshift/caddy` with its own `go.mod` and `go.sum`: the switch module in `caddy/trafficswitch`, its helpers below `caddy/internal`, and in `caddy/cmd/caddy` the program of the ingress image. Its direct requirements are Caddy and `go.uber.org/zap`, and nothing else.
2. **No part of the binary of `starshift`.** The module at the root requires neither Caddy nor the module of the folder, and no file of it imports either. The limit of SEC-030 counts the binary of `starshift` and is unchanged. No workspace file joins the two modules: a requirement of Caddy must never choose the version of a dependency of the command-line tool.
3. **Nothing is added to the program of Caddy but the module.** The program of the image holds the Go modules of the official program of the same Caddy version, at the same versions and with the same checksums, and the module of the folder. A test compares them with a recorded list.
4. **One statement of the Caddy version.** `caddy/go.mod` names it. The image is built from the module files, with every module checked against its recorded checksum.

## Consequences

- `make check` runs every check for both modules, each with the linter configuration of its own folder. The allow-list of imports of the switch module is the standard library, Caddy and `go.uber.org/zap`.
- Tests of `internal/rules` fail when the root module imports Caddy or the switch module, when the switch module imports anything else, starts a program, opens a connection or names a file by its path, and when the two linter configurations differ in strictness.
- An update of Caddy changes `caddy/go.mod`, `caddy/go.sum` and the recorded list of the modules of the official program together. A release of Caddy that changes an interface that the module uses needs a change of the module before an image can be built.
- A vulnerability in a dependency of Caddy is reported for the module of the folder by the vulnerability check of `make check`, and is corrected by a release of Caddy.
- **Plan for replacing it:** none while record 0023 stands. The switch module exists only inside Caddy.
