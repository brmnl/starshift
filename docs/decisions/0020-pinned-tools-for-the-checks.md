# 0020. The linter runs as the released binary, the other tools through `go tool`

**Status:** accepted
**Date:** 30 December 2026

## Context

`make check` runs a formatter, a linter and a vulnerability check, and `make workflows` checks the workflow files. CI runs the same checks, and the tools run at pinned versions ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Checks").

Go offers the `tool` directive of `go.mod` for pinning a tool as a module (F-439). For `golangci-lint`, installation with `go install` or a `tool` directive is not guaranteed to work (F-457); its documentation recommends the released binary.

Tools are not part of the binary of `starshift` and do not count towards its limit of direct runtime dependencies (SEC-030).

## Decision

- `golangci-lint` runs as the released binary of the version that the `Makefile` names. `make tools` downloads it into `bin/` and verifies it against the checksums in `tools/golangci-lint-checksums.txt`, which are committed. It formats and lints.
- `govulncheck` and `actionlint` are pinned in `tools/go.mod`, a module of its own that holds no code. They run through `go tool -modfile=tools/go.mod`.

## Consequences

- The `go.mod` of `starshift` holds no requirement of a tool.
- The first `make check` on a machine downloads the linter. A download that does not match its checksum stops the check.
- The version of `golangci-lint` is raised by hand: the version in the `Makefile` and the checksum file change together.
- `go mod tidy -diff` and `go mod verify` run for `tools/` as they do for the module of `starshift` ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Checks").
- Whether automated updates reach `tools/go.mod` is an open point ([docs/plans/0001-first-release.md](../plans/0001-first-release.md), "Tool updates").
