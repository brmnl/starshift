# 0004. Go, and one static binary per platform

**Status:** accepted
**Date:** 30 December 2026

## Context

The specification asks for one executable file per platform that needs no language runtime and no further file of its own at run time, that is statically linked, and that holds the configuration schema and the fixed scripts for servers (DST-001). Installation is unpacking and copying one file (DST-011). The content of a binary depends only on the source at the tag and on the version of the toolchain, and a second build machine must produce the same checksum (DST-007). The platforms of Release 1 are Linux on amd64 and arm64, from kernel 3.2 (DST-001, DST-020).

[docs/design/design.md](../design/design.md), section 1, states that `starshift` is written in Go and built with CGO disabled. The facts behind it:

- Go 1.27 runs on Linux from kernel 3.2 (F-424).
- With CGO disabled, Go builds for another operating system and architecture from any host, without a C toolchain (F-428).
- A build with CGO disabled and `-trimpath` is documented as sufficient for a reproducible build (F-427).

The documents state the language. They do not compare it with another one.

## Decision

`starshift` is written in Go, as one module. It is built with `CGO_ENABLED=0` and `-trimpath`, with the Go version that `go.mod` states. A release holds one binary per platform of DST-001.

The module has no public Go API: everything except `cmd/starshift/main.go` lives under `internal/` ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Go").

## Consequences

- No package of the project uses cgo, and no dependency is accepted that prevents a statically linked build (SEC-030).
- The scripts for servers and the configuration schema are part of the binary. Nothing is installed beside it (DST-001, DST-011).
- The release pipeline fails when a binary is linked against a library, exceeds 32 MiB, or needs more than 50 ms for `starshift version` (DST-001).
- No build time and no path of the build machine is embedded. The version, the commit and the commit time come from the tag (DST-007).
- `starshift` cannot be used as a library. Its public interfaces are the commands, the configuration format, the JSON output and the state format (DST-024; [docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 2).
- With CGO disabled, a macOS binary still makes its system calls through a system library (F-426). "Statically linked" as DST-001 states it holds for Linux, the only operating system of its table. macOS is deferred as a platform of the operator machine ([docs/spec/18-deferred-and-excluded.md](../spec/18-deferred-and-excluded.md), section 1).
