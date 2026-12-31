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
- **The trial build.** It is the first step of issue #27, on a branch that is not merged. Its results are added to this record: the modules of the binary as `go version -m` prints them, each with its licence file at the pinned version (DST-033); the `go.mod` after `go mod tidy`; the output of `govulncheck`; the size of the binary and the time of `starshift version` (DST-001); and that the build with CGO disabled succeeds. The maintainer can ask for these results before the status of this record changes to accepted.
- **Where it lives.** The implementation cannot lie in `internal/engine` itself: `internal/planner` reaches that package through `internal/definition`, and `quietPackages()` in `internal/rules/imports_test.go` allows the planner no other module and no package that opens connections. The implementation lies in `internal/engine/stream`, which `internal/engine` does not import.
- **Entries in the checks.** The allow-list of `.golangci.yml` gains `github.com/moby/moby/client$` and one entry for each imported package of the `api` module, each ending with `$`. `dockerPlaces()` in `internal/rules/docker_test.go` names `internal/engine` and covers the packages below it, and `internal/engine/imports_test.go` allows a client of Docker Engine there: neither needs a new entry. `quietPackages()` needs none. `networkPlaces()` needs an entry only if the package imports `net/http`. The recorded list of accepted modules of SEC-030 gains every module of the binary.
- **Updates.** `govulncheck` runs over every package of the module in `make check`, for every change and every night. Dependabot proposes updates of both modules and of their requirements every week (`.github/dependabot.yml`), and the dependency review runs on every pull request. A minor release of the client can change its Go interface, so an upgrade is asked for first ([AGENTS.md](../../AGENTS.md)) and the contract tests run before it is merged.
- **The plan for replacing it.** A replacement rewrites one package: `internal/engine/stream`, as the client of the project that the context describes, about 2,000 lines. Nothing else changes, for three reasons. The interface, its types and its errors hold no type of the library. No other package imports the modules, which two tests enforce. The model server implements the same interface without the library, and the fault-injection wrapper works on the interface, so every scenario test stays as it is. The contract tests state, request by request, what a real engine answers, and are the acceptance test of the replacement. The `go.mod` then loses both modules and every module that only they require.
- **The signals that start the replacement.** One is enough: the repository is archived, or the client has had no release for 12 months; the licence of one of the two modules, or of a module they bring into the binary, leaves the list of SEC-030; the vulnerability check reports a reachable vulnerability that no version of the modules fixes when the project has to publish its own fix (SEC-029); an upgrade brings a module into the binary that fails a condition of SEC-030; or the client stops speaking an API version that a supported engine serves.

**What stays open.**

- The results of the trial build, and whether they are required before acceptance.
- How the status of an error answer is read: through a hook of the library, or through the classes of `github.com/containerd/errdefs`, which would need a decision of its own.
- Whether the API version is negotiated for each server or fixed for all.
- Whether the project requires v1.47.0 or later of the two OpenTelemetry modules from the start.
- The name of the package, `internal/engine/stream`, is a proposal.
- F-446 to F-448 of the assumptions are brought up to date when this record is accepted. F-448 has the status `unverified`; the version list of the module confirms it.
- [docs/plans/0002-implementation-and-tests.md](../plans/0002-implementation-and-tests.md) counts the client as one dependency and five in all with the parser of image references. With the `api` module they are six.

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
