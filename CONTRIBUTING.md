# Contributing to StarShift

## How to take part

**Open an issue.** Bug reports, questions about behaviour and feature requests are welcome from everyone. Use the issue templates. For a bug, include the output of `starshift version` and the command that failed.

**Report security vulnerabilities privately.** Do not open a public issue. Follow [SECURITY.md](SECURITY.md).

**Pull requests are accepted only for issues labelled `help wanted`.** This keeps review time on work the project has agreed to take.

1. Find an issue with the [`help wanted`](https://github.com/brmnl/starshift/labels/help%20wanted) label.
2. Comment on the issue to say that you will work on it, and wait until it is assigned to you.
3. Open a pull request that references the issue, for example `Fixes #123`.

A pull request that does not reference an assigned `help wanted` issue is closed without review. This includes small fixes and documentation changes: open an issue instead. If you think an issue should be open to contributions, say so on the issue.

Project members are not bound by this rule.

## For people writing code

The rest of this document is for project members and for contributors working on an assigned `help wanted` issue. It describes how work is organised and the rules that code and text in this repository follow. Rules that a tool can check are enforced in continuous integration (CI). The rest are checked in review.

## How work is organised

| What | Where | Purpose |
|---|---|---|
| Specification | `docs/spec/` | The source of truth for behaviour. One file per area; every requirement has an identifier. |
| Test cases | `docs/cases/` | One line per case, keyed to the requirements. Every requirement has at least one case. |
| Design | `docs/design/` | How the engine achieves the specified behaviour, the threat model and the security design, and the facts about external components that the documents rely on. |
| Proposals | `docs/proposals/NNNN-title.md` | One short document per change in behaviour: the problem, the proposed behaviour, the specification changes, the alternatives considered. A proposal is merged before or together with the code. |
| Decision records | `docs/decisions/NNNN-title.md` | One page per significant technical decision: context, decision, consequences. Never edited after acceptance; a later record supersedes an earlier one. |
| Tasks | Issues, grouped into milestones | One issue per unit of work that can be reviewed on its own. |
| Plans | `docs/plans/NNNN-title.md` | For work that spans several pull requests. A plan states the goal, lists the steps as a checklist, and records progress and decisions as the work proceeds. It is self-contained: someone new to the work can continue from the plan alone. It is removed when the work is complete. |

## Pull requests

A pull request is ready for review when all of the following hold:

1. It has one purpose and, unless a project member opened it, references an assigned `help wanted` issue.
2. `make check` passes locally.
3. New or changed behaviour has tests, and each test names the requirement it covers (see "Testing").
4. If behaviour changes, the specification changes in the same pull request.
5. User-visible changes have an entry under `Unreleased` in [CHANGELOG.md](CHANGELOG.md).
6. Every commit is signed off (see below).

A maintainer reviews and merges. Nothing is pushed directly to the main branch.

### Commits

- Subject line: `area: short description`, in lower case, without a full stop. The area is the package or document concerned, for example `ingress: validate configuration before reload`.
- The body explains why, where the subject is not enough.
- Each commit builds and passes the tests.
- Every commit carries a `Signed-off-by` line (`git commit -s`), certifying the [Developer Certificate of Origin](https://developercertificate.org/). No other trailers or signatures are added.

## Engineering rules

### Go

- The Go version is the one stated in `go.mod`. CI reads it from there.
- The style reference is the [Google Go Style Guide](https://google.github.io/styleguide/go/). [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) is the review checklist. Formatter output is not debated.
- One module for the command-line tool. `cmd/starshift/main.go` is thin; everything else lives under `internal/`. There is no `pkg/` directory and no public Go API. The public interface is the command line, its output, the configuration format and the state format.
- A second module in the folder `caddy/` holds the switch module for Caddy (`caddy/trafficswitch`), its helpers (`caddy/internal`) and the program of the ingress image (`caddy/cmd/caddy`). The two modules share no code and are checked one by one; no workspace file joins them. The module at the root never imports Caddy or the second module. The rules of this document hold in both, with two differences that Caddy requires: the switch module registers itself in an `init` function, and it keeps its table in one usage pool of the process, which outlasts a reload of the configuration.
- Package names are short, lower case, single words. No `util` or `common` packages.
- Errors are never discarded. Wrap with `%w` only where callers may inspect the cause. Compare with `errors.Is` and `errors.As`, never by text. Sentinel errors are named `ErrX`; error types are named `XError`. An error is returned or logged, not both.
- No `panic` for ordinary errors.
- `context.Context` is the first parameter, is never stored in a struct, and every cancel function is called.
- Interfaces are small and defined where they are used. Functions return concrete types.
- Every goroutine has an obvious exit condition, and the code that starts it waits for it.
- No mutable package-level state and no `init` functions, apart from the two places of the switch module named above.

### Naming

| What | Rule | Example |
|---|---|---|
| Repository, module path, binary | One lower-case word, the same in all three places | `github.com/brmnl/starshift`, `starshift` |
| Version tags | `vMAJOR.MINOR.PATCH`; release candidates `v1.0.0-rc.1`; a tag is never moved | `v1.4.0` |
| Release files | Name, version without `v`, operating system, architecture, in Go's terms | `starshift_1.4.0_linux_arm64.tar.gz` |
| Documentation files | Lower case with hyphens | `docs/spec/06-ingress.md` |
| Workflow files | Lower case, named after their purpose | `ci.yml`, `release.yml` |
| Packages | Lower case, one word, same as the directory; the package name is part of every name it exports | `ingress.Route`, not `ingress.IngressRoute` |
| Go files | Lower case; `_test.go`; platform suffixes such as `_linux.go` | `reload_test.go` |
| Identifiers | `MixedCaps`; initialisms keep one case; no `Get` prefix on getters; no upper-case constants with underscores | `serverID`, `parseYAML`, `maxRetries` |
| Receivers | One or two letters, the same for every method of a type | `(c *Client)` |
| Constructors | `New` for a package's one main type, otherwise `NewX` | `engine.New`, `NewPlanner` |
| Errors | Values `ErrX`, types `XError`; messages in lower case without a full stop | `ErrLockHeld`, `ConfigError` |
| Tests | `TestXxx`, with `_` to group cases; subtests named without spaces | `TestParse_EmptyFile` |
| Doc comments | A sentence that starts with the name it documents | `// Planner turns ...` |
| Commands and options | Lower case with hyphens; negative switches as `--no-x` | `server check`, `--dry-run`, `--no-color` |
| Environment variables | Upper case with the tool's prefix | `STARSHIFT_OUTPUT` |
| Configuration keys | Lower case with underscores, following Docker Compose; hook point names are the one exception and use hyphens | `stop_timeout`, `pre-build` |
| Container labels | Reverse-DNS namespace under the project's domain | `dev.starshift.project` |

**Spelling.** Prose is British English: documentation, the specification, comments and commit messages. Everything a program reads is spelt as the Go ecosystem spells it, which is American: identifiers, options, environment variables, configuration keys, output fields and file names. So the documentation says "colour" and "licence", while the option is `--no-color` and the file is `LICENSE`. There are no aliases in the other spelling.

### Rules specific to this project

1. **No value is ever interpolated into a shell command line.** External programs are started with `exec.CommandContext` and an argument slice, an explicit environment, a deadline, and `--` before operands.
2. **A shell is used in exactly three places:** hook entries (`internal/hook`), secret commands (`internal/secret`), and the fixed scripts sent to servers (`internal/script`). Each lives in one package. The constant command line of the shell that reads a fixed script belongs to `internal/script` as well; `internal/remote` sends it and holds no copy. Values reach a script through its environment or standard input, never through its text. The shell that an operator asks for on a server is no fourth place: the command of `server exec --shell` is data that a fixed script hands to `sh`, and `server shell` opens a session without a command line.
3. **Docker is reached in three named places.** Docker Engine on a server is reached only through the interface of `internal/engine`; no other package talks to it. The `docker` program on the operator machine, which `doctor`, the build and the local registry use, is started only by `internal/localdocker`, in the functions that the rule check lists. Test fixtures that start `docker` are the third place, and they are test support only.
4. **Secrets are a distinct type** that redacts itself in logs, formatted output and serialisation. A secret never appears in an argument list, a log line or an error message.
5. **The planner has no side effects.** It turns configuration and observed state into a list of operations and performs no input or output. It uses the types of `internal/config`, whose loader reads the configuration file, so the package `os` is reached from the planner through that package and through no other path, and the planner never calls the loader.
6. **Paths that come from configuration or from a server** are validated with `filepath.IsLocal` and opened through `os.Root`.
7. **Commands that only read or check** contact no server, resolve no secret and run no hook. Their code lies in `internal/cli/static`, a package of its own, so that a test can follow its imports: neither the package nor a package that it reaches starts a program or opens a connection.
8. **Results go to standard output, diagnostics to standard error.** A command ends through the error type that carries the exit class; nothing else calls `os.Exit`.

The tests of the package `internal/rules` check these rules, and the rules of "Go" that can be read from the source, on the code of the module. They read the syntax only: the comment of the package states what each test sees and what it cannot see, and each exception stands in a table of its test with its reason. Some parts of a rule cannot be seen there: of rule 1, whether a deadline is set and whether `--` precedes the operands; of rule 8, the call of `os.Exit`, which the linter forbids instead. A rule that passes there is still a subject of review.

### Dependencies

- The standard library comes first.
- At most eight direct runtime dependencies. An allow-list in the linter configuration enforces the set.
- Adding or replacing a dependency needs a decision record.
- `cmd/starshift/testdata/accepted-modules.txt` lists every module that the binary holds, with its licence and its origin. A test compares the list with the program, so a new module fails `make check` until it has been examined and entered (SEC-030).
- The switch module in `caddy/` imports the standard library, Caddy and the logging package of Caddy, and nothing else ([decision 0024](docs/decisions/0024-caddy-as-the-dependency-of-the-switch-module.md)). The program of the ingress image holds the Go modules of the official program of the same Caddy version and the switch module; gate G5 of `ci.yml` compares the built program with the official program of the signed release of Caddy, module by module. The image is made of the Caddy source, the Go and Alpine images by digest and the switch module, installs no package and is built reproducibly (`.github/ingress-image/build.sh`). A change below `caddy/` passes the gates G4 to G8 of DST-044 among the required checks; an update of Dependabot is merged without a person only when the gates G1 to G3 of `dependabot-merge.yml` pass as well.

### Testing

- Tests are table-driven with `t.Run`, use the standard `testing` package only, and report failures as "got ..., want ...".
- Every requirement in the specification has at least one test that names its identifier in a comment of the form `// Spec: ING-014`. CI fails when a Core requirement has no such test, unless `internal/tools/speccheck/pending.txt` lists it. That file holds the Core requirements that are not complete; an entry is marked `partial` when the requirement has tests and not all of its cases are covered, and is removed when they are. The list only shrinks: CI fails when an entry is added for an existing requirement.
- Every parser has a fuzz test with seed inputs. Failing inputs are committed under `testdata/fuzz`.
- Tests that need SSH, Docker or Caddy carry the build tag `integration` and run against real components.
- Fault-injection tests interrupt an operation at every step boundary and check that the next run converges. The tests of `internal/operation` take about a minute under the race detector, most of it for the start of the shell of the fixed scripts in each scenario; the full set runs on every change.
- Golden files live in `testdata/` and are refreshed with the `-update` flag.

### Command line

The [Command Line Interface Guidelines](https://clig.dev/) apply, in particular:

- every option has a long form, written in lower case with hyphens;
- machine-readable output is requested explicitly and is stable;
- colour and progress animation are off when output is not a terminal or `NO_COLOR` is set;
- nothing prompts without a terminal, and destructive commands need confirmation or `--yes`;
- secrets are never accepted as options.

### Security

- Workflow actions are pinned to a commit hash and run with read-only permissions unless a job needs more.
- `govulncheck` and dependency review run on every pull request.
- Releases are signed and carry build provenance and a software bill of materials.

## Checks

`make check` runs what three jobs of CI run together, at the same time, on amd64 and on arm64: the job `check` runs `make check-static`, every check of the table except the tests; the job `unit tests` runs `make test-rest`, the tests of both modules except the packages that take longest, which `TEST_LONG` in the `Makefile` names (today `internal/operation`); and the job `long unit tests` runs `make test-long`, the tests of those packages. The job `required` needs the three jobs. `make check` runs each check for both Go modules: the module at the root and the module in `caddy/`. The second column gives the command for the root; for the second module the same command runs in the folder `caddy/`, with the linter configuration `caddy/.golangci.yml`.

| Check | Command | In `caddy/` |
|---|---|---|
| Format | `bin/golangci-lint fmt --diff` | `(cd caddy && ../bin/golangci-lint fmt --diff)` |
| Lint and vet | `bin/golangci-lint run` | `(cd caddy && ../bin/golangci-lint run)` |
| Tests | `go test -race ./...` | `go -C caddy test -race ./...` |
| Vulnerabilities | `go tool -modfile=tools/go.mod govulncheck ./...` | `go run ./internal/tools/vulncheck -module caddy -accepted caddy/vulnerabilities-accepted.txt`, which runs the same check and compares its findings with the list of accepted findings of that module |
| Modules | `go mod tidy -diff`, `go mod verify` and `go run ./internal/tools/sumcheck -module .`, for the module and for `tools/`. The last one compares every line of `go.sum` with the public checksum database, which the Go command asks only for a module that the file does not name yet | `go -C caddy mod tidy -diff`, `go -C caddy mod verify` and `go run ./internal/tools/sumcheck -module caddy` |
| Requirement coverage | `go run ./internal/tools/speccheck`, which reads the test files of both modules | |
| Cross-compilation | `make cross`: the program builds for `linux/amd64`, `linux/arm64` and `darwin/arm64`, and `go vet` compiles every package with its tests for `darwin/arm64`, with and without the build tag `integration` | |

One test or one package of the second module: `go -C caddy test -race -run TestName ./trafficswitch`. Its tests run Caddy in the test process and need no Docker. `go -C caddy test -run '^$' -bench . ./...` runs its benchmarks, and `go -C caddy test ./trafficswitch -update` writes the golden files of the answers of the module again.

CI runs five further jobs. The job `macos` builds the program natively on macOS on arm64 and runs the unit tests of the module at the root there with the race detector, on the runner `macos-latest`, the gate for macOS, which the job `required` needs. The tests that run the fixed scripts of a server skip themselves on a system other than Linux (`scripttest.Require` in `internal/script/scripttest`), because the scripts need Bash 4, `flock` and the GNU core utilities, which macOS does not ship; the integration tests do not run there. The job `workflows` checks the workflow files with `make workflows` and with a security check of the workflows. The job `dependency review` examines the dependencies that a pull request adds or changes. The job `integration` runs `make integration-essential`. The job `ingress image` builds the image of the ingress, checks it, runs the short form of the measurement of the traffic switch against it, and runs `make integration-ingress`. A pull request that changes documentation only, that is files under `docs/`, Markdown files outside `.github/`, `LICENSE` and `NOTICE`, skips the job `macos`, the job `integration` and the gates of the image of the ingress: the job `changes` decides it from the list of files that git computes in a checkout of the base commit, and the job `required` reports in every case. A push to the main branch runs every job.

The tools run at pinned versions. `make tools` provides `golangci-lint` as the released binary in `bin/`, checked against the checksums in `tools/golangci-lint-checksums.txt`; `make fmt` formats the code with it. `govulncheck` and `actionlint` are pinned in `tools/go.mod`, a module of its own that holds no code, and run through `go tool`. `make cosign` provides `cosign`, with which the image pipeline of the ingress signs, as the released binary for Linux in `bin/`, checked against the checksums in `tools/cosign-checksums.txt`. `make nfpm` provides nFPM, with which the release pipeline builds the `.deb` and `.rpm` packages, in the same way, checked against `tools/nfpm-checksums.txt`.

`make integration` runs `go test -race -tags integration ./...`. Most integration tests deploy to a test server: a privileged container with an SSH server and a Docker Engine of its own, which the package `internal/testserver` builds, starts and removes. The integration tests need Docker with BuildKit, the right to start a privileged container, the OpenSSH client, and access to the registry and the package repositories from which the images of the tests are built. A test removes the containers, networks, volumes and images that it created when it ends. The base images that were pulled and the build cache of Docker stay on the machine.

`make integration-essential` runs the integration tests of every package except the suite of the setup script in `internal/script`, which takes long. It starts the tests that the files with the build tag `integration` declare; the other tests of the same packages need no Docker and run with `make check`. The tests of `internal/cli` run in two groups side by side, each in a process of its own with a limit of 15 minutes. CI runs this target on every pull request and on the main branch, in the job `integration` on amd64. The measurement of the traffic switch in `internal/ingress/switchtest` runs only when `STARSHIFT_SWITCHTEST_FORM` is set, and this target does not set it.

`make ingress-image` builds the image of the ingress from the folder `caddy/` for the architecture of the machine, under the local name `starshift-ingress:local`. Nothing is published, and the image stays on the machine. The measurement of the traffic switch runs against it with `STARSHIFT_SWITCHTEST_MECHANISM=module`: `STARSHIFT_SWITCHTEST_FORM=short` makes 10 switches and takes about 7 minutes, `full` makes the 100 switches of ING-036 and needs `-timeout 120m`. With `STARSHIFT_SWITCHTEST_IMAGE` the measurement and the checks of the image (`TestIngressImage`) use the named image as it is; without the variable the measurement builds the image itself. CI builds the image and runs the checks and the short form in the job `ingress image`, on amd64 and on arm64.

`make container-suite` runs the container suite of DST-019 on test servers with the userspace of Debian 13, Ubuntu 24.04 and Ubuntu 26.04, each with Docker Engine at the minimum and at the newest supported version, and each reached over IPv4, over IPv6 only and on a dual-stack network. The variables `DISTRIBUTION`, `ENGINE` and `NETWORK` select a part, for example `make container-suite DISTRIBUTION=ubuntu-26.04 ENGINE=newest NETWORK=ipv6`. The suite is being built: today it checks the test servers themselves, also after a stop and a start. `make integration` and `make integration-essential` skip it. It needs a machine with IPv6 on its loopback interface.

`make integration-ingress` builds the image of the ingress as `make ingress-image` does and runs the integration test of the ingress of `starshift` against it (`TestIntegrationIngress` in `internal/cli`): it deploys a web application through the ingress to two test servers, redeploys it under a steady stream of requests, and covers the cases that need the image. The test pushes the image to the registry of the test under the tag of its line. It runs only when `STARSHIFT_INGRESS_IMAGE` names the image, so `make integration-essential` skips it. It takes about 4 minutes after the image is built, and it pulls the official image of Caddy once, as an image without the switch module.

`make host-suite` runs the host suite of DST-019 (`internal/hostsuite`), whose server is a whole machine and not a container. **It destroys what its server holds of Docker, and it is never run against a machine in use.** The workflow `host-suite.yml` runs it on `ubuntu-latest` and `ubuntu-26.04-arm`, with the runner itself as the server: once a week, on request, and for a pull request that changes the suite. Elsewhere the server is a disposable virtual machine. Three steps precede the suite. `.github/host-suite/build.sh DIR` builds the program, the images and a key into a new folder. `.github/host-suite/prepare-server.sh DIR/identity.pub`, run as `root` on the server, removes Docker Engine and adds the two accounts of the suite; with `--loopback` it first limits the SSH service to the loopback addresses. The public Ed25519 host key of the server is copied to `DIR/host_key.pub`. The suite reads `STARSHIFT_HOST_SUITE_ADDRESS`, `STARSHIFT_HOST_SUITE_PORT` and `STARSHIFT_HOST_SUITE_DIR`. The suite and the script that prepares the server refuse to start unless `STARSHIFT_HOST_SUITE_DISPOSABLE` is `yes`, and the suite changes no server without the mark that the script leaves. A build tag of its own, `hostsuite`, keeps the suite out of `make check` and `make integration`.

`make workflows` checks the workflow files, and `make fuzz` runs every fuzz test for a short time. `make fuzz-loader` fuzzes the configuration loader for the time that SEC-032 demands before a release.

## Releases

A release is made by the workflow `release.yml` from a tag `v<version>` on the main branch; nothing is built or uploaded by hand (DST-009). The steps:

1. A pull request turns the section `## Unreleased` of [CHANGELOG.md](CHANGELOG.md) into `## [<version>] - <date>`, with the items of the release notes that the section states (see "Release notes" below).
2. After the merge, an administrator creates the tag `v<version>` on that commit. A tag is never moved or deleted. The version has the major version 0 or 1: the Go command records the version of a tag only when the module path allows its major version (F-1281).
3. The workflow builds the files twice, on amd64 and on arm64, and compares them; runs the gate, in which each package is installed, upgraded and removed in containers of its distributions and the install script `install.sh` installs from the files of the release (DST-045); signs `checksums.txt` with `make cosign`; attests the provenance; verifies the files on each platform, also through the install script; and publishes the release. A run that fails publishes no release. A run that failed after the job `sign` leaves a signature and attestations in the transparency log of Sigstore, and the maintainer deletes its draft release, if one exists, before the run is repeated.
4. For a release without a pre-release identifier, after the release is public, the workflow pushes the formula `Formula/starshift.rb` to the tap `brmnl/homebrew-tap` and `PKGBUILD` and `.SRCINFO` to the package `starshift-bin` of the Arch User Repository, each written again from the signed `checksums.txt` and equal to the files that the jobs `homebrew-test` and `aur-test` tested (DST-010). A channel without its secret in the environment `release` is reported as not configured. A failed channel fails the run and leaves the release published; "Re-run failed jobs" repeats it, and a channel that holds the version already is left as it is.

The workflow also rehearses the pipeline, on a pull request that changes the files of the release and once a week: it runs every job except those that sign, attest and publish, on the files of the commit under the version `0.0.0`, which no release uses and whose binaries record the commit as their revision, with the permission to read the content at most (DST-009). A job that holds more carries the condition of a push of a tag `v*`, which a test in `internal/rules` checks.

`go run ./internal/tools/release dist -version <version> -out DIR -nfpm bin/nfpm` builds the files of a release in a clean checkout of the tag on Linux, as the workflow does, after `make nfpm`, and `go run ./internal/tools/release check -version <version> -dir DIR` checks them. The files of a tag are the same bytes on every machine with the Go version of `go.mod` and the version of nFPM of the `Makefile`. Among them is the source archive, the commit with the folder `vendor/` that `go mod vendor` writes into a temporary folder, so `dist` needs the modules of `go.sum` in the module cache or the module proxy; the job `source` builds the program from it in a container without network. `.github/release/package-test.sh` is the test of one package in a container, which the job `packages` runs, and `.github/release/verify.sh` the verification of DST-008 of the jobs `verify` and `verify unsigned`. `go run ./internal/tools/release formula -version <version> -dir DIR/assets` prints the Homebrew formula, and `go run ./internal/tools/release aur -version <version> -dir DIR/assets -out OUT` writes `PKGBUILD` and `.SRCINFO`; `.github/release/homebrew-test.sh` and `.github/release/aur-test.sh` are their tests, and `.github/release/public-release.sh` checks the published release before a channel is pushed. `make cosign` provides `cosign` as the released binary for Linux in `bin/`, checked against the checksums in `tools/cosign-checksums.txt`.

### Release notes

`go run ./internal/tools/release notes -version <version>` writes the release notes, which the job `tag` of `release.yml` passes to the release. They hold the items of DST-040 in this form:

| Part | Items of DST-040 | Source |
|---|---|---|
| The section `## [<version>]` of `CHANGELOG.md`, without its heading | New capabilities, fixes and security fixes with their advisories; breaking changes and deprecations with their replacements; the image of the local registry and the lines of the ingress image, and whether either changed; the configuration, state and schema versions, and whether the state format changed; the steps to upgrade from the previous minor version; whether a return to the previous version is possible, and how | Written by hand in the changelog, under headings such as `### Added`, `### Changed`, `### Fixed`, `### Security`, `### Upgrade` |
| `## Verification` | The path of the release workflow and the tag reference, with the commands of DST-008 | Written by the tool |
| `## Platforms` | The state of verification of every platform of Tier 1 of servers and of the operator machine, and what runs for each, with the address of the compatibility matrix at the tag | Written by the tool from the table that the function `tier1` of `internal/tools/release/verification.go` returns |

That table gives each platform of Tier 1 one of the three states "verified on a host", "verified in a container userspace" and "not verified", with the jobs of `release.yml` that establish it. A test compares the table with the workflow: a state rests only on jobs that the job `publish` needs, on the runner that the platform names, and a server is verified only through a job that calls the host suite or the container suite. [docs/compatibility.md](docs/compatibility.md) holds the same table, which a test compares as well. A change of the jobs of the gate that changes a state changes the table and the matrix in the same pull request.

## Writing

All text in the repository, including code comments, commit messages, documentation and the specification, follows these rules:

- British English in prose; see "Naming" for the spelling of names.
- Neutral, impersonal wording.
- Short sentences. No filler and no promotional language.
- No em dashes or en dashes.

## Licence

`starshift` is licensed under the Apache License 2.0. Contributions are accepted under the same licence.
