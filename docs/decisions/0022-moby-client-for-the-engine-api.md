# 0022. The Go client of the Moby project for the Engine API

**Status:** proposed
**Date:** 31 December 2026

## Context

Record [0007](0007-the-engine-api-over-ssh-and-fixed-scripts.md) decides that Docker is driven through the Engine API over the SSH connection, and names the Go client of the Moby project as the library. It gives neither the reason for that dependency nor a plan for replacing it, which SEC-030 asks for. The maintainer decided that the client gets a record of its own and that the record is approved before the library is added. This is that record. It adds nothing to `go.mod`.

**What the library would stand behind.** The interface `engine.Engine` of `internal/engine` has 27 requests, types of its own and five error types. No type of a library appears in it. The Engine API is HTTP, and a request with streams takes over its connection (F-111). The requests travel over the engine stream: a session of the SSH connection that runs the relay command of HST-032. No TCP port is used.

**The limit.** The project allows at most eight direct runtime dependencies (SEC-030). Three are used (records [0001](0001-cobra-for-the-command-line.md) to [0003](0003-terminal-library.md)). A module counts as direct when a package of the project imports one of its packages.

### The modules

Every fact of this record was read at its source on 31 December 2026. The sources are listed at the end of the record.

| Subject | Fact |
|---|---|
| Module paths | The Moby project publishes two public modules: `github.com/moby/moby/client`, the client, and `github.com/moby/moby/api`, the types that the client and the daemon share. Both are needed: the options of a container creation are types of the `api` module |
| The older path | `github.com/docker/docker` is deprecated since Docker Engine 29 of November 2025 and "won't be updated". Its last version is v28.5.2+incompatible of 5 November 2025. It is not used, because it receives no release and no fix. The root module `github.com/moby/moby/v2` is the daemon and is "not intended to be imported as a Go library" |
| Version to pin | `github.com/moby/moby/client` v0.6.4 of 10 December 2026, which requires `github.com/moby/moby/api` v1.57.1 of 9 December 2026. Both are the latest versions |
| Licence | Apache-2.0, in the file `LICENSE` of each module at the tag `client/v0.6.4` |
| Releases | 14 releases and 10 pre-releases since August 2025. The first release, v0.1.0, is of 10 November 2025. Six minor versions, 0.1 to 0.6, appeared in 13 months. The last four releases are of 1 October, 8 October, 13 November and 10 December 2026 |
| Maintenance | The repository is not archived. The last push to it is of 28 December 2026. Its file `MAINTAINERS` names 10 committers and 13 reviewers. The `docker` program uses this client |
| Stability | The client has major version 0. A minor release may change its Go interface. The `api` module has major version 1, and its minor version follows that of the Engine API |
| API versions | The client speaks the versions 1.40 to 1.57 and negotiates the version by default (F-446). Docker Engine 29.10 serves the same range (F-055) |
| Environment | The client reads environment variables only in the options `FromEnv`, `WithHostFromEnv`, `WithTLSClientConfigFromEnv` and `WithAPIVersionFromEnv` |
| cgo | No file of the two modules imports `C` |
| Known vulnerabilities | The Go vulnerability database has no entry for either module |

### What the client brings in

The `go.mod` of the client at v0.6.4 has 25 requirements, 15 direct and 10 indirect, as F-447 states. Its `go.sum` has 65 lines for 32 modules. The `go.mod` of the `api` module has four requirements, all of which the client requires as well.

The table sorts the 25 requirements by the files of the client that import them. The licences are those that the public record of each repository names.

| Use | Modules | Licences |
|---|---|---|
| Imported by the package `client` itself on Linux, or by a package of the `api` module that it imports: 11 | `github.com/moby/moby/api` v1.57.1, `github.com/containerd/errdefs` v1.0.0, `github.com/containerd/errdefs/pkg` v0.3.0, `github.com/distribution/reference` v0.6.0, `github.com/docker/go-connections` v0.8.2, `github.com/docker/go-units` v0.5.0, `github.com/moby/docker-image-spec` v1.3.1, `github.com/opencontainers/go-digest` v1.0.0, `github.com/opencontainers/image-spec` v1.1.1, `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` v0.60.0, `go.opentelemetry.io/otel/trace` v1.35.0 | Apache-2.0 |
| Indirect, required by the two OpenTelemetry modules above: 6 | `go.opentelemetry.io/otel` v1.35.0, `go.opentelemetry.io/otel/metric` v1.35.0, `go.opentelemetry.io/auto/sdk` v1.1.0, `github.com/felixge/httpsnoop` v1.0.4, `github.com/go-logr/logr` v1.4.2, `github.com/go-logr/stdr` v1.2.2 | Apache-2.0; `httpsnoop` MIT |
| Not imported by the package `client` on Linux: 6 | `github.com/Microsoft/go-winio` v0.6.2 (Windows only), `github.com/moby/term` v0.5.2 and `golang.org/x/time` v0.11.0 (only packages below `pkg/` of the client), `github.com/Azure/go-ansiterm` and `github.com/creack/pty` v1.1.24 (indirect), `golang.org/x/sys` v0.33.0 (the project already has v0.51.0) | MIT, Apache-2.0, BSD-3-Clause |
| Tests of the client only: 2 | `github.com/google/go-cmp` v0.7.0, `gotest.tools/v3` v3.5.2 | Not part of a binary |

Notable among them:

- **OpenTelemetry.** The client wraps its HTTP transport with `otelhttp` in every case; no option removes it. The modules of the first two rows are therefore linked although `starshift` records no traces. The client requires the interface modules of OpenTelemetry and no exporter. SEC-020 forbids telemetry, so the trial build has to show that no exporter is in the binary.
- **Versions with entries in the vulnerability database.** The client requires `go.opentelemetry.io/otel` and `go.opentelemetry.io/otel/trace` at v1.35.0. The current version of the first is v1.48.0. The database lists GO-2026-6975 for the first and GO-2026-6974 for the second, both for v1.35.0 and both fixed in v1.47.0. Whether the vulnerability check reports them as reachable is not known before a trial build. The project can require v1.47.0 or later of both in its own `go.mod`.
- **An archived repository.** `go.opentelemetry.io/auto/sdk` comes from a repository that is archived. The last push to the repository of `github.com/go-logr/stdr` is of July 2022.
- **The parser of image references.** `github.com/distribution/reference` v0.6.0 is the module that F-453 prepares for milestone M5. With the client it is in the build before the project imports it.

**What the linker would include.** The source of the client shows the 11 modules of the first row, and the client itself. The six modules of the second row depend on the import graphs of the OpenTelemetry modules, which were not read. A Linux binary would therefore hold between 12 and 18 new modules. The exact list, the indirect requirements in the `go.mod` of the project, the size of the binary and its start time are known only after a trial build.

**The limit, used.** The package that implements the interface would import packages of both modules, so both are direct: the fourth and the fifth of at most eight. Three places stay free. One of them is planned for the parser of image references.

### The alternative: a client of the project

The alternative is a small client for the 27 requests, written with the standard library: `net/http` with a dialler that returns the engine stream, the JSON forms of the fields that `types.go` holds, the takeover of a connection for an exec, the frames of F-111 and the progress stream of a pull.

The sizes below are estimates from the size of the interface. They are not measured. For comparison: the files of the client for the same 27 requests and its transport have 3,879 lines with comments, and the types of the `api` module for containers, networks, volumes, images and system information have 3,820 lines.

| Subject | The library | A client of the project |
|---|---|---|
| Code to own | About 1,000 lines: the mapping between the types of `internal/engine` and those of the library, the error mapping and the streams | About 2,000 lines: the same, and the transport, the JSON forms, the takeover of a connection, the frames and the progress stream |
| Tests to own | The contract tests against a real engine (issue #29), and unit tests of the mapping | The contract tests, and unit and fuzz tests of the frames, of the takeover and of the error answers |
| API version | Negotiated by the library, or fixed by an option | One fixed version in the path. An engine that stops serving it needs a change of the client |
| Takeover of a connection (exec) | Code of the library. Its release v0.6.4 fixes the error report of a failed takeover, and connection errors on the cancelling of a streaming request with Go 1.27.2 and later | Code of the project, with the same subtleties of `net/http` |
| Frames of logs and exec | The package `api/pkg/stdcopy`, 146 lines | Small and specified (F-111); a parser with a fuzz test |
| Archive upload | One call | One request with a body |
| Error mapping | The library reports the class of an error answer through `github.com/containerd/errdefs` and does not return the status. `ResponseError` needs the status. The conflict reasons come from the text of the message | The status is read directly. The conflict reasons come from the text of the message |
| Security updates | Fixes arrive with releases. Entries for up to 16 further modules have to be judged, most of them for code that `starshift` does not use | No fix arrives from outside. The code that reads answers of a server is the JSON decoder of the standard library and the parser of the frames |
| Changes of the Go interface | Possible with every minor release, absorbed in one package | None |
| Direct dependencies | Five of eight | Three of eight |
| Modules in the binary | 12 to 18 more | None more |

**What the facts rely on.** The interface, its types and its errors cite 91 facts of [docs/design/assumptions.md](../design/assumptions.md). They state what the Engine API and the daemon do, and they hold for any client. Two facts concern the library: F-446 and F-447. The library is developed in the repository of the daemon and its releases follow the API versions, so it follows a change of the API without work of the project.

**The rule on Docker access.** Both ways keep all Docker access in one place below `internal/engine`. They differ in what the tests of `internal/rules` can see. With the library, the code that opens connections lies in another module, which those tests do not read: the library can reach a TCP endpoint and can read `DOCKER_HOST`, and only the options that the project passes prevent it (HST-032). With a client of the project, the transport has one dialler, the engine stream, and the tests read that code. That package would import `net/http` and would need an entry in `networkPlaces()`.

## Decision

The Engine API is spoken with `github.com/moby/moby/client` at v0.6.4 and the types of `github.com/moby/moby/api` at v1.57.1. They are direct runtime dependencies: with those of the records 0001 to 0003, the fourth and the fifth of at most eight.

One package imports them: `internal/engine/stream`, which implements `engine.Engine` over the engine stream. It creates the client with the dialler of the engine stream and with none of the options that read the environment, so that no variable of the operator machine and no TCP endpoint is used (HST-032). Only the package `client` of the first module is imported, none of its packages below `pkg/`.

The record is proposed. Nothing is added before the maintainer approves it.

**The recommendation and its weight.** The library is recommended, because the takeover of a connection and the behaviour of a cancelled request are the parts where a fault stays unseen longest, and the project that defines the API maintains them. The case is not strong: the library saves about 1,000 lines of own code and costs two of the five free places and 12 to 18 modules in the binary.

**What would change it.** Each of these findings of the trial build turns the recommendation to a client of the project:

- A module in the binary fails a condition of SEC-030 and cannot be avoided.
- The vulnerability check reports a reachable vulnerability that a higher version of an indirect requirement does not remove.
- The error mapping needs `github.com/containerd/errdefs` as a third direct dependency.
- The binary fails a bound of DST-001 because of these modules.

A fifth reason needs no trial: the maintainer values two places of the limit higher than about 1,000 lines of own code.

## Consequences

- The reason for the dependency: the alternative is about 2,000 lines of own code for a protocol with streams, which would need unit, fuzz and contract tests of its own.
- The conditions of SEC-030, as read in the modules at v0.6.4 and v1.57.1 on 31 December 2026: the Moby project maintains both, and the versions are dated 10 and 9 December 2026. The licence is Apache-2.0. No file uses cgo, so the binaries stay statically linked (DST-001). The modules that the client brings are listed above; their examination is complete only with the trial build.
- **The trial build.** It is the first step of issue #27, on a branch that is not merged. It was run on 31 December 2026. Its results are in the section "Trial build": the modules of the binary as `go version -m` prints them, each with its licence file at the pinned version (DST-033); the `go.mod` after `go mod tidy`; the output of `govulncheck`; the size of the binary and the time of `starshift version` (DST-001); and that the build with CGO disabled succeeds.
- **Where it lives.** The implementation cannot lie in `internal/engine` itself: `internal/planner` reaches that package through `internal/definition`, and `quietPackages()` in `internal/rules/imports_test.go` allows the planner no other module and no package that opens connections. The implementation lies in `internal/engine/stream`, which `internal/engine` does not import.
- **Entries in the checks.** The allow-list of `.golangci.yml` gains `github.com/moby/moby/client$` and one entry for each imported package of the `api` module, each ending with `$`. `dockerPlaces()` in `internal/rules/docker_test.go` names `internal/engine` and covers the packages below it, and `internal/engine/imports_test.go` allows a client of Docker Engine there: neither needs a new entry. `quietPackages()` needs none. `networkPlaces()` needs an entry only if the package imports `net/http`. The recorded list of accepted modules of SEC-030 gains every module of the binary.
- **Updates.** `govulncheck` runs over every package of the module in `make check`, for every change and every night. Dependabot proposes updates of both modules and of their requirements every week (`.github/dependabot.yml`), and the dependency review runs on every pull request. A minor release of the client can change its Go interface, so an upgrade is asked for first ([AGENTS.md](../../AGENTS.md)) and the contract tests run before it is merged.
- **The plan for replacing it.** A replacement rewrites one package: `internal/engine/stream`, as the client of the project that the context describes, about 2,000 lines. Nothing else changes, for three reasons. The interface, its types and its errors hold no type of the library. No other package imports the modules, which two tests enforce. The model server implements the same interface without the library, and the fault-injection wrapper works on the interface, so every scenario test stays as it is. The contract tests state, request by request, what a real engine answers, and are the acceptance test of the replacement. The `go.mod` then loses both modules and every module that only they require.
- **The signals that start the replacement.** One is enough: the repository is archived, or the client has had no release for 12 months; the licence of one of the two modules, or of a module they bring into the binary, leaves the list of SEC-030; the vulnerability check reports a reachable vulnerability that no version of the modules fixes when the project has to publish its own fix (SEC-029); an upgrade brings a module into the binary that fails a condition of SEC-030; or the client stops speaking an API version that a supported engine serves.

**What stays open.** The trial build settled four points of this list. They are in the section "Trial build", under "Points that the trial settled".

- Whether the API version is negotiated for each server or fixed for all.
- The name of the package, `internal/engine/stream`, is a proposal.
- [docs/plans/0002-implementation-and-tests.md](../plans/0002-implementation-and-tests.md) counts the client as one dependency and five in all with the parser of image references. With the `api` module they are six. Its table of open points counts F-448, which is settled.

### Sources

All read on 31 December 2026.

| Fact | Source |
|---|---|
| Module paths, the older path, the root module | https://raw.githubusercontent.com/moby/moby/master/README.md , section "Go modules" |
| The installation of the client | https://docs.docker.com/reference/api/engine/sdk/ |
| Versions and their dates | https://proxy.golang.org/github.com/moby/moby/client/@v/list and `@latest`; the same for `github.com/moby/moby/api`, `github.com/docker/docker` and `github.com/moby/moby` |
| Requirements | https://proxy.golang.org/github.com/moby/moby/client/@v/v0.6.4.mod ; https://raw.githubusercontent.com/moby/moby/client/v0.6.4/client/go.sum ; https://proxy.golang.org/github.com/moby/moby/api/@v/v1.57.1.mod |
| Licence | https://raw.githubusercontent.com/moby/moby/client/v0.6.4/client/LICENSE and `api/LICENSE` at the same tag |
| Imports, API versions, options, the transport, the size in lines | The source of both modules at these versions: `client.go`, `client_options.go`, `client_windows.go`, `hijack.go`, `request.go`, `internal/httperror/httperror.go`, `container_create_opts.go` |
| The release v0.6.4 | https://api.github.com/repos/moby/moby/releases/tags/client/v0.6.4 |
| State of the repositories and their licences | https://api.github.com/repos/moby/moby and the same record of each repository of the table; https://raw.githubusercontent.com/moby/moby/master/MAINTAINERS |
| Vulnerabilities | https://vuln.go.dev/index/modules.json ; https://vuln.go.dev/ID/GO-2026-6974.json ; https://vuln.go.dev/ID/GO-2026-6975.json |
| The current version of `go.opentelemetry.io/otel` | https://proxy.golang.org/go.opentelemetry.io/otel/@latest |

## Trial build

The trial build was run on 31 December 2026, on a branch that is not merged and not published. It started from commit 542f173 of the main branch, with Go 1.27.5 on linux/amd64. Every binary was built as `make build` builds it, with CGO disabled. The binaries for linux/arm64 and darwin/arm64 were built the same way on that machine.

**What was built.** The two modules were added with `go get` at the versions of this record. A package `internal/engine/stream` implements ten of the 27 requests with the library: `Info`, `ContainerInspect`, `ContainerCreate`, `ContainerStart`, `ContainerWait`, `ContainerRemove`, `ContainerLogs`, `ExecCreate`, `ExecStart` and `ExecInspect`. The creation and the inspection map every field of `ContainerSpec` and of `Container`. The other 17 requests return an error. The client gets a dialler that opens one engine stream for each connection, and none of the options that read the environment.

**How the binary links it.** Every command that contacts servers holds a function that opens the engine of a connection and calls each of the ten requests through the interface. No command calls that function. Without the calls the linker drops the methods as unused, and the binary is 1 MiB smaller than a binary that uses the library. The symbol table of the measured binary holds the ten methods, the request functions of the client, the takeover of a connection and the frame reader of the library.

### The numbers

| Subject | Before | With the library | Difference |
|---|---|---|---|
| Size of the binary, linux/amd64 | 10,133,422 bytes (9.66 MiB) | 16,370,476 bytes (15.61 MiB) | +6,237,054 bytes (+5.95 MiB, +62%) |
| Size of the binary, linux/arm64 | 9,362,214 bytes (8.93 MiB) | 15,078,963 bytes (14.38 MiB) | +5,716,749 bytes (+5.45 MiB, +61%) |
| Size of the binary, darwin/arm64 | 9,433,154 bytes (9.00 MiB) | 15,441,170 bytes (14.73 MiB) | +6,008,016 bytes (+5.73 MiB, +64%) |
| Linking of the Linux binaries | static | static | none |
| Libraries of the binary for darwin/arm64 | `libSystem`, `libresolv` | `libSystem`, `libresolv`, `CoreFoundation`, `Security` | +2 system frameworks |
| Time of `starshift version`, linux/amd64 | 3.3 ms | 4.9 ms | +1.6 ms |
| Modules in the binary | 5 | 23 | +18 |
| Packages in the build | 180 | 313 | +133 |
| Direct runtime dependencies | 3 of 8 | 5 of 8 | +2 |
| Requirements in `go.mod` after `go mod tidy` | 6 | 25 | +19 |
| Lines of `go.sum` | 16 | 73 | +57 |

- **The bounds of DST-001.** The largest binary with the library uses 15.61 MiB of 32 MiB, and `starshift version` takes 4.9 ms of 50 ms on linux/amd64. The time was not measured on linux/arm64 and on macOS: the trial had no such machine. `file` reports the Linux binaries of both architectures as statically linked, before and after, and `ldd` reports "not a dynamic executable" for those of linux/amd64. The build with CGO disabled succeeds for the three platforms.
- **The libraries on macOS.** Before, the binary for darwin/arm64 imports `/usr/lib/libSystem.B.dylib` and `/usr/lib/libresolv.9.dylib` and no other library (F-767). With the library it imports two system frameworks more, `CoreFoundation` and `Security`. The package `crypto/x509` of the standard library, which the HTTP client links, brings them, and the Go toolchain links them into a build without cgo. The binary without the library below, with the HTTP client of the standard library alone, imports the same four. DST-001 allows the system libraries that the toolchain links into such a build, so the bound holds. The list that the release pipeline compares (DST-001-3) has to name the two frameworks, for either way.
- **The time.** It is the wall time of the process, as the median of 20 runs after one warm-up run. The binaries ran in turn. Five such series gave medians of 3.0 to 4.5 ms before and of 4.4 to 6.8 ms with the library; the table holds the median of the five. The slowest single run of all took 15.1 ms. Other work ran on the machine at the same time. The initialisation of the packages takes 0.6 ms before and 1.9 ms with the library. Of the difference, 1.2 ms are `github.com/distribution/reference`, which compiles its patterns when the program starts, and 0.35 ms are `github.com/opencontainers/go-digest`.
- **The requirements.** `go.mod` gains the two modules as direct requirements and 17 indirect ones. One of them, `github.com/Microsoft/go-winio`, is in no binary of the three platforms.

Two further binaries show where the size comes from.

| Binary, linux/amd64 | Size | Difference to "before" | Modules | Packages | Time of `starshift version` |
|---|---|---|---|---|---|
| With the library, and with v1.47.0 of the OpenTelemetry modules (see "Vulnerabilities") | 16,539,883 bytes (15.77 MiB) | +6,406,461 bytes (+6.11 MiB, +63%) | 25 | 320 | 5.1 ms |
| Without the library, with the HTTP client of the standard library | 15,211,028 bytes (14.51 MiB) | +5,077,606 bytes (+4.84 MiB, +50%) | 5 | 249 | 3.4 ms |

The second binary stands in for a client of the project: in the place of the trial package it holds one function that sends a request through `net/http` with a dialler, decodes JSON, takes over a connection and reads frames. It shows that 81% of the growth is the HTTP client of the standard library with what it needs, which both ways link. The library and the modules it brings account for 1.11 MiB, and for 1.27 MiB with the higher versions. The size of the binary does not tell the two ways apart.

### The modules in the binary

`go version -m` lists 23 modules in the place of 5, the same on the three platforms. The 18 new ones are the client and every module of the first two rows of the table "What the client brings in": the upper end of the range of 12 to 18. Of the six modules of its third row, five are not in the binary. The sixth, `golang.org/x/sys`, was in it before and stays at v0.51.0.

Each licence was read in the licence file of the module, in the module cache at the version of the table.

| Module | Version | Licence file | Licence |
|---|---|---|---|
| `github.com/moby/moby/client` | v0.6.4 | `LICENSE` | Apache-2.0 |
| `github.com/moby/moby/api` | v1.57.1 | `LICENSE` | Apache-2.0 |
| `github.com/containerd/errdefs` | v1.0.0 | `LICENSE` | Apache-2.0 |
| `github.com/containerd/errdefs/pkg` | v0.3.0 | `LICENSE` | Apache-2.0 |
| `github.com/distribution/reference` | v0.6.0 | `LICENSE` | Apache-2.0 |
| `github.com/docker/go-connections` | v0.8.2 | `LICENSE` | Apache-2.0 |
| `github.com/docker/go-units` | v0.5.0 | `LICENSE` | Apache-2.0 |
| `github.com/moby/docker-image-spec` | v1.3.1 | `LICENSE` | Apache-2.0 |
| `github.com/opencontainers/go-digest` | v1.0.0 | `LICENSE`, `LICENSE.docs` | Apache-2.0 for the code; CC BY-SA 4.0 for the documentation, of which the binary holds nothing |
| `github.com/opencontainers/image-spec` | v1.1.1 | `LICENSE` | Apache-2.0 |
| `go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp` | v0.60.0 | `LICENSE` | Apache-2.0 |
| `go.opentelemetry.io/otel` | v1.35.0 | `LICENSE` | Apache-2.0 |
| `go.opentelemetry.io/otel/metric` | v1.35.0 | `LICENSE` | Apache-2.0 |
| `go.opentelemetry.io/otel/trace` | v1.35.0 | `LICENSE` | Apache-2.0 |
| `go.opentelemetry.io/auto/sdk` | v1.1.0 | `LICENSE` | Apache-2.0 |
| `github.com/felixge/httpsnoop` | v1.0.4 | `LICENSE.txt` | MIT |
| `github.com/go-logr/logr` | v1.4.2 | `LICENSE` | Apache-2.0 |
| `github.com/go-logr/stdr` | v1.2.2 | `LICENSE` | Apache-2.0 |

- **The licences.** Every licence is on the list of SEC-030: 17 times Apache-2.0 and once MIT. No module has a file `NOTICE`. The notices file of DST-033 takes the 18 licence files.
- **No cgo.** The build links 63 packages of these modules. None of their files imports `C`, and none of the packages holds an assembly or object file.
- **Repositories that are archived or idle.** The two modules that the context names for that are both in the binary: `go.opentelemetry.io/auto/sdk`, whose repository is archived, and `github.com/go-logr/stdr`, whose repository had its last push in July 2022. They cannot be left out, because the client imports `otelhttp` in every case.
- **With v1.47.0 of the OpenTelemetry modules** the binary holds 25 modules. `otel`, `otel/metric` and `otel/trace` are at v1.47.0, `auto/sdk` at v1.2.1 and `logr` at v1.4.4. Two modules are new: `github.com/cespare/xxhash/v2` v2.3.0 (`LICENSE.txt`, MIT) and `go.opentelemetry.io/otel/log` v1.47.0 (`LICENSE`). The file `LICENSE` of the OpenTelemetry modules at v1.47.0 holds the Apache-2.0 text and a BSD-3-Clause text for code taken from the Go project. `xxhash` holds Go assembly for both architectures and no C code; the Linux binaries stay statically linked, and the binary for darwin/arm64 imports the same four libraries.

### Vulnerabilities

`go tool -modfile=tools/go.mod govulncheck ./...` was run on the trial branch.

| Requirements | Result | Exit status |
|---|---|---|
| As the client states them: `otel` and `otel/trace` at v1.35.0 | GO-2026-6974 in `go.opentelemetry.io/otel/trace` is reported as reachable: `stream.Engine.ExecStart` calls `client.Client.ExecAttach`, which reaches `trace.autoSpan.SetAttributes` and `trace.autoTracer.Start`. GO-2026-6975 in `go.opentelemetry.io/otel` is reported as present in an imported package and not called. No other entry is reported for the 24 modules that were scanned | 3 |
| `otel` and `otel/trace` at v1.47.0, as indirect requirements in the `go.mod` of the project | "No vulnerabilities found", for the 26 modules that were scanned | 0 |

With the versions that the client requires, `make check` fails. The reported code is the span of the automatic instrumentation, which records only when a program outside the process switches it on (see "Telemetry"); the check cannot know that. The higher requirement removes both entries. It leaves `otelhttp` at v0.60.0, which states v1.35.0 as its requirement, so the project then runs a combination that the client does not test. The trial package passed its test against the real engine with both sets of requirements.

### Telemetry

The binary holds no exporter and no code that opens a connection for telemetry, and no environment variable can add one. SEC-020 holds. This was established from the source of the 63 linked packages in the module cache, and from the symbols and the strings of the binary.

- **What is linked.** The interface packages of OpenTelemetry for traces, metrics, propagation and baggage, two versions of its naming conventions, `otelhttp` and `auto/sdk`: 459 symbols, and 569 with v1.47.0. No symbol of an exporter, of the OpenTelemetry SDK or of gRPC is in the binary.
- **What it does when nothing configures it.** The client wraps its transport with `otelhttp`, which asks the global providers for a tracer and a meter. Both providers are placeholders: a span records nothing, an instrument counts nothing, and the global propagator writes no header. The first requests of the trial carried the headers `Host` and `User-Agent` and no header of a trace, as read on the stream.
- **What could configure it.** A provider is installed by the functions `otel.SetTracerProvider` and `otel.SetMeterProvider`. Nothing calls them, and the linker left them out of the binary. No variable installs a provider or names an endpoint.
- **Variables that are read.** Nine, all when the program starts, also for `starshift version`: eight limits for the attributes, events and links of a span (`OTEL_SPAN_ATTRIBUTE_COUNT_LIMIT`, `OTEL_ATTRIBUTE_COUNT_LIMIT`, `OTEL_SPAN_ATTRIBUTE_VALUE_LENGTH_LIMIT`, `OTEL_ATTRIBUTE_VALUE_LENGTH_LIMIT`, `OTEL_SPAN_EVENT_COUNT_LIMIT`, `OTEL_EVENT_ATTRIBUTE_COUNT_LIMIT`, `OTEL_SPAN_LINK_COUNT_LIMIT`, `OTEL_LINK_ATTRIBUTE_COUNT_LIMIT`), and `OTEL_SEMCONV_STABILITY_OPT_IN`, which selects the names of attributes. They change numbers and names of data that nothing records.
- **The default client of `otelhttp`.** The package creates an HTTP client over the default transport of the standard library when the program starts. Nothing sends a request through it: its functions `Get`, `Head` and `Post` are not in the binary.
- **The automatic instrumentation.** The placeholder tracer returns a recording span of `auto/sdk` when a flag in the memory of the process is set. Nothing in the binary sets it. It is meant for an instrumentation program that attaches probes to the process from outside. Such a program needs the right to trace the process, with which it can read every request anyway. The span then collects its data in memory and passes them to an empty function, which the outside program observes. The binary opens no connection for that either.
- **The client itself.** The only code of the new modules that dials is that of the client and of `go-connections`, for the socket of an engine. The dialler of the engine stream replaces it. With `DOCKER_HOST`, `DOCKER_API_VERSION`, `DOCKER_TLS_VERIFY`, `DOCKER_CERT_PATH`, `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` and four `OTEL_` variables for an exporter set, a new client still sent its requests through the engine stream and negotiated the same API version. Without the option `WithUserAgent` the client sends the version of its module, the operating system and the architecture of the operator machine as `User-Agent`; the trial sets a fixed text.

What the project takes on is therefore not a connection but code that it does not use: the symbols above, nine variables, and entries of the vulnerability database for that code.

### Errors

The status of an error answer can be obtained without a third direct dependency. Four ways were tried.

| Way | Result |
|---|---|
| The option `WithHTTPResponseHook`: a function that the client calls with every answer | It works, also for a request that takes over its connection. The trial carries a place for the status in the context of each request and leaves out the answer to the version negotiation. It read 400, 404 and 409 and told "not found" and "conflict" apart |
| The classes of `github.com/containerd/errdefs` (`IsNotFound`, `IsConflict`) | They work, and give the class without the status. They need the module as a third direct dependency. This way is not needed |
| `errors.As` with an interface of the project that has the method `NotFound` or `StatusCode` | It does not work: the error of the library answers `errors.Is` for the values of the errdefs module only |
| The text of the error | Not used. Only the error of a failed takeover names the status |

- **The cost of the hook.** Its parameter has the type `*http.Response`, so the package imports `net/http` although it opens no connection (see "The checks").
- **The message of the engine.** It is the innermost error that the library wraps. The library documents no way to it.
- **The conflict reasons** come from the text of the message, as the comparison in the context states for both ways.

### Against the real engine

One test with the build tag `integration` ran the trial package against the engine of the test server of `internal/testserver`, at Docker Engine 29.8.2 and 29.10.2. Each engine stream was a session of the OpenSSH client that runs the relay command of HST-032 in full. The test passed at both versions, also with the race detector. It takes about 25 seconds once the images of the test server are built.

- **API version.** The client and Docker Engine 29.8.2 negotiate 1.56. With 29.10.2 they negotiate 1.57. The negotiation is one request `HEAD /_ping` before the first request of a client.
- **Error answers.** The inspection, the wait and the log of a container that does not exist, and the start of an exec that does not exist: status 404, `NotFoundError`. A creation with an image that the server does not hold: status 404, `NoSuchImageError`. A creation with a host name of 65 bytes: `ResponseError` with the status 400. A creation with a name in use: status 409, `ConflictError` with the reason for a name in use. An exec in a container that does not run: status 409, `ConflictError`.
- **A container.** Created with the properties of a service, among them limits, a file system in memory, a published port and a health check; inspected before its start; started; waited for, with the exit status 7; its log read, one line of each output stream with the timestamp of the engine; inspected again and compared with what it was created from; removed.
- **An exec.** Its process read two lines from its standard input to the end, which the half-closed stream ends, wrote them to its standard output and one line to its standard error, and ended with the status 3, which the inspection returned.
- **Deadlines.** A wait and an exec whose deadline of 2 seconds passed returned a `NoAnswerError` after 2.0 seconds, and the requests after them worked. The library ties a connection that was taken over to the context only until the engine has answered; from there on the trial package closes it when the context ends.
- **Streams.** The client opened 7 engine streams for about 40 requests at each version: it keeps a stream for further requests, and each request that takes over its connection opens one of its own. Every stream was closed after `Close`.
- **Nothing left behind.** The test removes its containers and checks that the engine of the test server holds none. The test server, its image, its network and its volume are removed when the test ends. Afterwards the machine held no object with the prefix of the test server and no process of a session.

Four observations concern the implementation, whichever way is chosen.

- **A second start of an exec.** For an exec that has run or still runs, both engines answer a start that attaches with the status 101 and write their message, "exec command <id> has already run" or "is already running", into the stream, as a frame of the standard output. The request ends without an error, and no client can tell that frame from output of the process. The status 409 that F-664 states for this case reaches only a start that does not attach, which was observed as well.
- **The exit status of an exec.** The library returns it as a number, so `null` (F-662) and 0 look the same. The trial tells them apart by the process identifier, which is 0 until the process has started.
- **The frame reader of the library.** `stdcopy.StdCopy` grows its buffer to the size that the header of a frame states, before it has read the frame. A header of 8 bytes from a server can therefore claim up to 4 GiB of memory on the operator machine. A reader of the project with a bound, about 70 lines, avoids that.
- **Sessions.** Every stream that the client keeps holds one of the eight sessions of a connection. The client keeps at most 6 idle connections for 30 seconds, and requests that run at the same time open a stream each.

### The checks

On the trial branch `make check` fails in three places and passes in the others: the format, every other test, the modules and the requirement coverage.

| Check | What fails | What it needs |
|---|---|---|
| The allow-list of `.golangci.yml` | 8 imports of 5 packages | Five entries: `github.com/moby/moby/client$`, `github.com/moby/moby/api/pkg/stdcopy$`, `github.com/moby/moby/api/types/container$`, `github.com/moby/moby/api/types/mount$` and `github.com/moby/moby/api/types/network$`. With a frame reader of the project the entry for `stdcopy` is not needed. The 17 further requests take their options from the package `client` and are expected to need no further entry, or one or two |
| `TestProductCode_OpensNoConnection` of `internal/rules` | The import of `net/http` in `internal/engine/stream` | One entry in `networkPlaces()`. The exception of that rule is written for a package that opens a connection for a purpose of SEC-020. This package opens none: it names a type of `net/http` for the hook. The wording of the exception has to allow that |
| `govulncheck` | GO-2026-6974 | The two requirements at v1.47.0 |

With the five entries and the one entry, tried and not committed, the linter reports nothing and the tests of `internal/rules` pass. `dockerPlaces()`, `quietPackages()` and `internal/engine/imports_test.go` need no entry, as the consequences state. `TestProductCode_QuietPackagesReachNothingThatActs` passes: the planner still reaches no package that acts and no module of the library. The recorded list of accepted modules of SEC-030 gains the 20 modules.

### Lines of code

- **Measured.** The trial package has 849 lines with comments: 200 for the client, the connection over a stream, the hook and the error mapping; 66 for the dialler over a session; 401 for `Info` and six container requests, of which about 260 map a creation and an inspection; 100 for three exec requests; 82 for the 17 requests that return an error. Its test has 644 lines.
- **Estimated, with the library.** The 17 further requests are small beside a creation and an inspection: 10 to 40 lines each, about 330 together, in the place of the 82. That gives about 1,100 lines (1,000 to 1,300), and about 70 more with a frame reader of the project. The estimate of the context, about 1,000 lines, holds.
- **Estimated, a client of the project.** It keeps the mapping, the connection over a stream and the dialler, and it drops the hook. It adds what the trial had to understand to use the library. The sending of a request and the reading of an error answer: about 120 lines. The JSON forms of the fields that the types of the `api` module hold now: about 400. The takeover of a connection, with its error answers, its buffered reader, its half-close and its end by the context: about 110. The frame reader: about 70. The progress stream of a pull, the archive upload and the path status: about 55 more than with one call each. The API version is fixed in the path. That gives about 1,900 lines (1,600 to 2,300), and further unit and fuzz tests of the frames, of the takeover and of the error answers. The estimate of the context, about 2,000 lines, holds.
- **How sure.** The first estimate rests on ten requests that were built, the two largest among them, and is good to about 15%. The second rests on no code that was built and is good to about 25%. The difference is about 800 lines.

### Points that the trial settled

These points stood under "What stays open" or were stated as unknown in the context.

- **The results of the trial build, and whether they are required before acceptance.** They are in this section.
- **How many of the 12 to 18 modules the linker includes.** All 18, and 20 with the higher versions.
- **Whether the vulnerability check reports the two entries as reachable.** It reports one as reachable and one as imported.
- **Whether the project requires v1.47.0 or later of the two OpenTelemetry modules from the start.** It has to: the check fails without them.
- **How the status of an error answer is read.** Through the response hook of the library. A decision on `github.com/containerd/errdefs` is not needed.
- **F-446 to F-448 of the assumptions.** They are brought up to date with this section. F-448 has the status `documentation`.

### The findings that would reverse the recommendation

| Finding | Occurred |
|---|---|
| A module in the binary fails a condition of SEC-030 and cannot be avoided | No. Every licence is on the list, and no module uses cgo. Two modules from repositories that are archived or idle are in the binary and cannot be avoided. SEC-030 asks that the modules a dependency brings are examined, which the context and this section do; whether their state is acceptable is a judgement of the maintainer |
| The vulnerability check reports a reachable vulnerability that a higher version of an indirect requirement does not remove | No. It reports one, and v1.47.0 removes it |
| The error mapping needs `github.com/containerd/errdefs` as a third direct dependency | No. The response hook gives the status |
| The binary fails a bound of DST-001 because of these modules | No. 15.77 MiB of 32 MiB at most, 5.1 ms of 50 ms on linux/amd64, the Linux binaries statically linked. The binary for macOS gains two system frameworks that the toolchain links, with the library and without it |

The fifth reason needs no trial and is unchanged: the maintainer values two places of the limit higher than the lines of own code.

The trial changed the weight of the reasons in three points. The library saves about 800 lines and not 1,000. It brings 20 modules, above the range of 12 to 18, and their OpenTelemetry part has to be raised from the first day and watched afterwards. Of the takeover of a connection, the reason for the recommendation, the library carries the exchange up to the answer of the engine. The copying of the streams, their end by the context and a frame reader with a bound stay code of the project.

### The recommendation after the trial

None of the four findings occurred, so the recommendation is not reversed: the Engine API is spoken with the library, with v1.47.0 or later of the two OpenTelemetry modules required from the start, the status read through the response hook, and a frame reader of the project in the place of `stdcopy`. The case is weaker than before the trial: the library works over the engine stream and keeps every bound, but it saves about 800 lines at the price of 20 modules in the binary and two of the five free places. The decision therefore rests on the fifth reason, which is the maintainer's.
