# 0003. golang.org/x/term for terminal detection

**Status:** accepted
**Date:** 30 December 2026

## Context

Four requirements depend on whether a standard stream is a terminal. `starshift` is interactive only when standard input and standard error are both terminals (CLI-013). Live progress is shown only when standard error is a terminal (CLI-017), and plain line output is used when it is not (CLI-018). Colour is used on a stream only when that stream is a terminal (CLI-022).

The Go standard library does not answer this question. It can tell that a file is a character device, and devices that are no terminals, such as `/dev/null`, are character devices too. The reliable test asks the kernel for the terminal attributes of the file descriptor, which needs a system call with a request number and a structure that differ between operating systems and architectures.

The project allows at most eight direct runtime dependencies, and each needs a decision record ([CONTRIBUTING.md](../../CONTRIBUTING.md), "Dependencies"). SEC-030 states the conditions for a dependency and asks that the reason for it and a plan for replacing it are recorded. `golang.org/x/term` v0.49.0 provides `IsTerminal` and `GetSize` (F-453).

## Decision

Terminals are detected with `golang.org/x/term`, at v0.49.0 when this record is accepted. It is a direct runtime dependency: with those of the records 0001 and 0002, the third of at most eight. Only the package `internal/output` imports it, and only behind the interface `output.Detector`: every other package receives the answer as a value.

## Consequences

- The reason for the dependency: the alternative is own code that calls the kernel through `syscall` and `unsafe`, with the request numbers of each platform, and that needs tests against a pseudo-terminal. Live progress (CLI-017) will also need the width of the terminal, and that is a second call of the same kind.
- The conditions of SEC-030 hold, as read in the module at v0.49.0 on 30 December 2026. The module is maintained by the Go project, and the version is dated 9 December 2026. Its licence is BSD-3-Clause. It is written in Go without cgo, so the binaries stay statically linked (DST-001).
- It brings one indirect dependency, `golang.org/x/sys` at v0.51.0, of the same project and under the same licence, which requires no further module. Packages of this project do not import it. Importing it would make it a direct dependency and would need a record of its own.
- What would replace it: an implementation of `output.Detector` in `internal/output` that asks for the terminal attributes with the `syscall` package of the standard library, for Linux on amd64 and arm64, the platforms of DST-001. No other package changes, because none imports the module.
- Tests replace the detector through the interface and need no terminal.
- The allow-list of dependencies in `.golangci.yml` names the module. An import of it outside `internal/output` is not prevented by a tool and is checked in review.
- An upgrade of the module is a change of a dependency and is asked for first ([AGENTS.md](../../AGENTS.md)).
